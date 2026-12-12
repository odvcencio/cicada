package runlog

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/buildinfo"
)

// stepClock returns base, base+step, base+2*step, ... so wall times are
// predictable.
type stepClock struct {
	mu   sync.Mutex
	next time.Time
	step time.Duration
}

func (c *stepClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.next
	c.next = c.next.Add(c.step)
	return t
}

// counterRand yields 1, 2, 3, ... as 8-byte values.
type counterRand struct {
	mu sync.Mutex
	n  uint64
}

func (r *counterRand) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	for i := range p {
		p[i] = byte(r.n >> (8 * (i % 8)))
	}
	return len(p), nil
}

type testEnv struct {
	opts  Options
	cwd   string
	state string
	env   map[string]string
	err   *bytes.Buffer
}

// newEnv builds Options for a test: a fixed clock, a counter for ids, the
// given working folder, a state folder inside the test's temporary folder
// and an environment map. Nothing reaches outside t.TempDir().
func newEnv(t *testing.T, cwd string) *testEnv {
	t.Helper()
	e := &testEnv{cwd: cwd, state: filepath.Join(t.TempDir(), "state"), env: map[string]string{}, err: &bytes.Buffer{}}
	clock := &stepClock{next: time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC), step: 10 * time.Millisecond}
	e.opts = Options{
		Now:      clock.now,
		Rand:     &counterRand{},
		Getwd:    func() (string, error) { return e.cwd, nil },
		Getenv:   func(k string) string { return e.env[k] },
		StateDir: func() (string, error) { return e.state, nil },
		Home:     func() (string, error) { return "/home/nobody-test-home", nil },
		Build: func() buildinfo.Info {
			return buildinfo.Info{Version: "dev", Revision: "58f19b05a1c2deadbeef", Modified: true, SoundRevision: 2}
		},
		Usage:  usageStub(),
		Stderr: e.err,
		Wait:   10 * time.Second,
	}
	return e
}

// project makes a folder with a cicada.mod and returns it.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cicada.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func projectStore(root string) Store {
	return Store{Dir: filepath.Join(root, ".cicada", "telemetry"), Root: root}
}

func mustRead(t *testing.T, stores ...Store) *Log {
	t.Helper()
	log, err := Read(stores...)
	if err != nil {
		t.Fatal(err)
	}
	return log
}

func readLines(t *testing.T, path string) [][]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, l := range bytes.Split(data, []byte("\n")) {
		if len(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}

func bptr(b bool) *bool { return &b }

// fixtureLine builds a run line with defaults, then applies mod.
func fixtureLine(id, at string, mod func(*Line)) Line {
	l := Line{
		Schema: RunSchema, ID: id, At: at, Actor: "claude", Via: "cli",
		Binary:  Binary{Version: "dev", Revision: "58f19b05a1c2", SoundRevision: 2},
		Host:    Host{OS: "linux", Arch: "amd64", CPUs: 8},
		Command: "check", Args: []string{}, Cwd: ".", Stages: []Stage{},
	}
	if mod != nil {
		mod(&l)
	}
	return l
}

// writeFixture writes lines (Line values or raw strings) to a store file.
func writeFixture(t *testing.T, s Store, name string, lines ...any) {
	t.Helper()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, l := range lines {
		switch v := l.(type) {
		case string:
			buf.WriteString(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(raw)
		}
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(s.File(name), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// scrubbed are the variables a test must not inherit from the shell: the
// Makefile and CI export CICADA_TELEMETRY=off, and a developer may have the
// others set.
var scrubbed = []string{"CICADA_TELEMETRY", "CICADA_SESSION", "CICADA_ACTOR", "CICADA_STATE_DIR"}

// TestMain removes those variables and points HOME at an empty folder, so no
// test reads the real environment or the real home folder. Tests pass their
// own environment through Options; this covers the code that falls back to
// the process environment, and the helper processes, which inherit it.
func TestMain(m *testing.M) {
	for _, k := range scrubbed {
		os.Unsetenv(k)
	}
	home, err := os.MkdirTemp("", "runlog-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// helperEnvironment is the explicit environment of a helper process: the
// current one without the telemetry variables, plus the helper's own.
func helperEnvironment(root, name string) []string {
	var env []string
	for _, kv := range os.Environ() {
		drop := false
		for _, k := range scrubbed {
			if strings.HasPrefix(kv, k+"=") {
				drop = true
			}
		}
		if !drop {
			env = append(env, kv)
		}
	}
	return append(env, helperEnv+"="+root, "RUNLOG_TEST_HELPER_N=500", "RUNLOG_TEST_HELPER_NAME="+name)
}

// usageStub reads 100 ms user and 50 ms system time at the first call (Begin)
// and 12.3456 ms and 4.5 ms more at every later call (Finish).
func usageStub() func() (float64, float64, int64, bool) {
	var n atomic.Int32
	return func() (float64, float64, int64, bool) {
		if n.Add(1) == 1 {
			return 100, 50, 1 << 20, true
		}
		return 112.3456, 54.5, 1 << 20, true
	}
}
