//go:build linux

package runlog

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const peakChildEnv = "CICADA_RUNLOG_PEAK_CHILD"

// A cicada started by a large parent (an editor, an agent harness, the go
// command) reports its own peak, not the parent's: on Linux ru_maxrss keeps the
// peak of the image the child replaced at exec.
func TestPeakRSSExcludesTheParentImage(t *testing.T) {
	if os.Getenv(peakChildEnv) == "1" {
		_, _, rss, ok := processUsage()
		if !ok {
			t.Fatal("no usage in the child")
		}
		os.Stdout.WriteString("peak=" + strconv.FormatInt(rss, 10) + "\n")
		return
	}
	held := make([]byte, 256<<20)
	for i := 0; i < len(held); i += 4096 {
		held[i] = 1
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPeakRSSExcludesTheParentImage$", "-test.count=1")
	cmd.Env = append(os.Environ(), peakChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	runtime.KeepAlive(held)
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	_, after, found := strings.Cut(string(out), "peak=")
	if !found {
		t.Fatalf("child printed no peak:\n%s", out)
	}
	rss, err := strconv.ParseInt(strings.Fields(after)[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if rss <= 0 || rss >= 128<<20 {
		t.Fatalf("child peak %d bytes while the parent holds 256 MiB; want the child's own peak", rss)
	}
}

func TestParseVmHWM(t *testing.T) {
	const fallback = -1
	for status, want := range map[string]int64{
		"Name:\tcicada\nVmPeak:\t  20000 kB\nVmHWM:\t   10120 kB\nVmRSS:\t 9000 kB\n": 10120 * 1024,
		"Name:\tcicada\nVmHWM: 1 kB":                     1024,
		"Name:\tcicada\nVmRSS:\t 9000 kB\n":              fallback,
		"VmHWM:\t 10120 kB\n":                            fallback, // never the first line
		"Name:\tcicada\nVmHWM:\t kB\n":                   fallback,
		"Name:\tcicada\nVmHWM:\t 0 kB\n":                 fallback,
		"Name:\tcicada\nVmHWM:\t 10120 MB\n":             fallback,
		"Name:\tcicada\nVmHWM:\t 10120":                  fallback,
		"Name:\tcicada\nVmHWM:\t 99999999999999999 kB\n": fallback,
		"": fallback,
	} {
		if got := parseVmHWM([]byte(status), fallback); got != want {
			t.Errorf("parseVmHWM(%q) = %d, want %d", status, got, want)
		}
	}
}

func TestOwnPeakRSSAllocatesLittle(t *testing.T) {
	if got := ownPeakRSS(-1); got <= 0 {
		t.Fatalf("ownPeakRSS = %d; /proc/self/status has no VmHWM", got)
	}
	if n := testing.AllocsPerRun(20, func() { ownPeakRSS(-1) }); n > 1 {
		t.Errorf("ownPeakRSS allocates %v times, want at most 1", n)
	}
}
