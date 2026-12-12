//go:build unix

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// playSignals ends its context on Ctrl-C or SIGTERM and names which one came.
func TestPlaySignalsReportWhichSignalEndedIt(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		want int
	}{{syscall.SIGTERM, 143}, {syscall.SIGINT, 0}} {
		ctx, caught, stop := playSignals()
		if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
			stop()
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			stop()
			t.Fatalf("signal %v did not end the context", tc.sig)
		}
		if got := playExitCode(caught()); got != tc.want {
			t.Fatalf("signal %v: exit status %d, want %d", tc.sig, got, tc.want)
		}
		stop()
	}
}

// The child of TestPlaySecondSignalEndsTheProcess: it catches the first signal
// as `play` does, then blocks as a device that is slow to pause would.
func TestPlaySignalsHelperProcess(t *testing.T) {
	if os.Getenv("CICADA_PLAY_SIGNAL_HELPER") != "1" {
		t.Skip("runs only as the child of TestPlaySecondSignalEndsTheProcess")
	}
	ctx, _, _ := playSignals()
	os.Stdout.WriteString("ready\n")
	<-ctx.Done()
	os.Stdout.WriteString("first\n")
	time.Sleep(time.Minute) // the device pausing and the end line being written
	os.Exit(0)
}

// After the first signal the handler is gone, so a second SIGTERM has its
// default effect: the process dies by that signal while the end line is still
// being written.
func TestPlaySecondSignalEndsTheProcess(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^TestPlaySignalsHelperProcess$")
	child.Env = append(os.Environ(), "CICADA_PLAY_SIGNAL_HELPER=1")
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	lines := bufio.NewScanner(out)
	wait := func(want string) {
		t.Helper()
		for lines.Scan() {
			if lines.Text() == want {
				return
			}
		}
		t.Fatalf("the child never wrote %q", want)
	}
	wait("ready")
	_ = child.Process.Signal(syscall.SIGTERM)
	wait("first")
	_ = child.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !exit.Sys().(syscall.WaitStatus).Signaled() || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
			t.Fatalf("the child ended with %v, want death by SIGTERM", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a second SIGTERM did not end the process")
	}
}
