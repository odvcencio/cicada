package runlog

import (
	"crypto/rand"
	"io"
	"os"
	"time"

	"m31labs.dev/cicada/internal/appdirs"
	"m31labs.dev/cicada/internal/buildinfo"
)

// File is the part of an open file the store uses. *os.File satisfies it; a
// test can replace it to simulate a full disk.
type File interface {
	io.Writer
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

// Options lets a test replace every outside input. The zero value uses the
// real clock, random source, working folder, environment, state folder, file
// system and standard error.
type Options struct {
	Now      func() time.Time
	Rand     io.Reader
	Getwd    func() (string, error)
	Getenv   func(string) string
	StateDir func() (string, error)
	// Home returns the user's home folder. It replaces os.UserHomeDir.
	Home  func() (string, error)
	Build func() buildinfo.Info
	// Open opens the run log for appending. It replaces os.OpenFile.
	Open   func(name string, flag int, perm os.FileMode) (File, error)
	Stderr io.Writer
	// Wait is how long Finish waits for the append. Zero means 50 ms.
	Wait time.Duration
	// Usage reports CPU time and peak memory. It replaces getrusage.
	Usage func() (userMS, sysMS float64, peakRSS int64, ok bool)
	// CrashWait is how long WriteCrash waits for the file. Zero means 200 ms.
	CrashWait time.Duration
}

// DefaultWait is how long Finish waits for the append.
const DefaultWait = 50 * time.Millisecond

// DefaultCrashWait is how long WriteCrash waits for its file.
const DefaultCrashWait = 200 * time.Millisecond

func (o Options) fill() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Rand == nil {
		o.Rand = rand.Reader
	}
	if o.Getwd == nil {
		o.Getwd = os.Getwd
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.StateDir == nil {
		o.StateDir = appdirs.StateDir
	}
	if o.Home == nil {
		o.Home = os.UserHomeDir
	}
	if o.Build == nil {
		o.Build = buildinfo.Current
	}
	if o.Open == nil {
		o.Open = func(name string, flag int, perm os.FileMode) (File, error) {
			f, err := os.OpenFile(name, flag, perm)
			if err != nil {
				return nil, err
			}
			return f, nil
		}
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Wait <= 0 {
		o.Wait = DefaultWait
	}
	if o.Usage == nil {
		o.Usage = processUsage
	}
	if o.CrashWait <= 0 {
		o.CrashWait = DefaultCrashWait
	}
	return o
}
