package runlog

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

const helperEnv = "RUNLOG_TEST_HELPER_DIR"

// TestHelperAppend is the body of the helper processes of
// TestConcurrentAppend. It does nothing in a normal run.
func TestHelperAppend(t *testing.T) {
	dir := os.Getenv(helperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	n, _ := strconv.Atoi(os.Getenv("RUNLOG_TEST_HELPER_N"))
	name := os.Getenv("RUNLOG_TEST_HELPER_NAME")
	appendMany(t, dir, name, n)
}

// appendMany records n runs through the public recorder, each with a
// distinct argument so the lines differ in size.
func appendMany(t *testing.T, dir, name string, n int) {
	for i := 0; i < n; i++ {
		e := newEnv(t, dir)
		e.opts.Rand = nil // real random ids
		arg := fmt.Sprintf("%s-%d-%0*d", name, i, 100+i%200, 0)
		r := BeginWith(e.opts, []string{"cicada", "check", arg}, "cli")
		r.Finish(0)
	}
}

// Two goroutines and two processes append 500 lines each. Without O_APPEND
// and a single write call the lines would overwrite or interleave and the
// count or the parse would fail.
func TestConcurrentAppend(t *testing.T) {
	root := project(t)
	var cmds []*exec.Cmd
	for _, name := range []string{"procA", "procB"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperAppend$")
		cmd.Env = helperEnvironment(root, name)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"goA", "goB"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			appendMany(t, root, name, 500)
		}(name)
	}
	wg.Wait()
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	store := projectStore(root)
	if _, err := os.Stat(store.File("runs.1.jsonl")); err == nil {
		t.Fatal("the test must stay under the rotation size")
	}
	lines := readLines(t, store.File(RunsFile))
	if len(lines) != 2000 {
		t.Fatalf("lines = %d, want 2000", len(lines))
	}
	log := mustRead(t, store)
	if log.Skipped != 0 || len(log.Entries) != 2000 {
		t.Fatalf("read %d entries, skipped %d; want 2000 and 0", len(log.Entries), log.Skipped)
	}
	ids := map[string]bool{}
	for _, e := range log.Entries {
		ids[e.Line.ID] = true
	}
	if len(ids) != 2000 {
		t.Fatalf("distinct ids = %d, want 2000", len(ids))
	}
}

// A crash can leave a torn last line. The next append starts a new line, so
// the torn one is skipped and the new one reads whole.
func TestTornLastLineGuard(t *testing.T) {
	root := project(t)
	store := projectStore(root)
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.File(RunsFile), []byte(`{"schema":"cicada.run.v1","id":"torn`), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, root)
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
	log := mustRead(t, store)
	if len(log.Entries) != 1 || log.Skipped != 1 {
		t.Fatalf("entries %d, skipped %d; want 1 and 1", len(log.Entries), log.Skipped)
	}
}

func TestStoreWritesOwnGitignore(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
	data, err := os.ReadFile(filepath.Join(projectStore(root).Dir, ".gitignore"))
	if err != nil || string(data) != "*\n" {
		t.Fatalf(".gitignore = %q, %v", data, err)
	}
}
