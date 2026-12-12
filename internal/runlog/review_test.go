package runlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

// Finding 1: an empty command name must not panic.
func TestSetCommandEmptyDoesNotPanic(t *testing.T) {
	for _, name := range []string{"", "   "} {
		e := newEnv(t, project(t))
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		r.SetCommand(name) // a panic here fails the test
	}
}

// Finding 2: a NaN or infinity becomes null and the line is still written.
func TestNonFiniteNumbersBecomeNull(t *testing.T) {
	type typed struct {
		Lufs float64 `json:"lufs"`
	}
	cases := map[string]func(r *Run){
		"result -Inf":    func(r *Run) { r.SetResult("render", bptr(true), map[string]any{"integrated_lufs": math.Inf(-1)}) },
		"result nested":  func(r *Run) { r.SetResult("render", nil, map[string]any{"a": []any{math.NaN()}}) },
		"result struct":  func(r *Run) { r.SetResult("render", nil, typed{Lufs: math.Inf(1)}) },
		"result []float": func(r *Run) { r.SetResult("render", nil, map[string]any{"v": []float64{1, math.NaN()}}) },
		"stage NaN":      func(r *Run) { r.AddStage("inspect", 0, math.NaN(), nil) },
		"stage +Inf":     func(r *Run) { r.AddStage("inspect", math.Inf(1), 1, nil) },
		"lanes NaN":      func(r *Run) { r.SetLanes(Lanes{WaitMS: Num(math.NaN()), Tracks: []LaneTrack{{"a", Num(math.Inf(1))}}}) },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			root := project(t)
			e := newEnv(t, root)
			r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
			set(r)
			r.Finish(0)
			lines := readLines(t, projectStore(root).File(RunsFile))
			if len(lines) != 1 {
				t.Fatalf("%d lines", len(lines))
			}
			if bytes.Contains(lines[0], []byte("NaN")) || bytes.Contains(lines[0], []byte("Inf")) {
				t.Fatalf("a non-finite value leaked: %s", lines[0])
			}
			if !bytes.Contains(lines[0], []byte("null")) {
				t.Fatalf("want a null: %s", lines[0])
			}
			if mustRead(t, projectStore(root)).Skipped != 0 {
				t.Fatal("the line must read back")
			}
		})
	}
	// A value encoding cannot handle at all still gives a line.
	root := project(t)
	e := newEnv(t, root)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.line.Result = map[string]any{"bad": make(chan int)}
	r.Finish(2)
	log := mustRead(t, projectStore(root))
	if len(log.Entries) != 1 || !log.Entries[0].Line.Truncated || log.Entries[0].Line.Exit != 2 {
		t.Fatalf("minimal line: %+v", log.Entries)
	}
}

// Finding 4: command, session and actor are capped, and a line that cannot
// be shrunk by dropping lists becomes a minimal line.
func TestNameCapsAndMinimalLine(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	e.env["CICADA_SESSION"] = strings.Repeat("s", 30000)
	e.env["CICADA_ACTOR"] = strings.Repeat("a", 30000)
	BeginWith(e.opts, []string{"cicada", strings.Repeat("S", 20000)}, "cli").Finish(0)
	lines := readLines(t, projectStore(root).File(RunsFile))
	if len(lines[0]) > MaxLineBytes {
		t.Fatalf("line is %d bytes", len(lines[0]))
	}
	l := mustRead(t, projectStore(root)).Entries[0].Line
	if len(l.Command) > MaxNameBytes || len(l.Session) > MaxNameBytes || len(l.Actor) > MaxNameBytes || !l.Truncated {
		t.Fatalf("command %d session %d actor %d truncated %v", len(l.Command), len(l.Session), len(l.Actor), l.Truncated)
	}
	// Setters cap too.
	r := BeginWith(e.opts, []string{"cicada"}, "cli")
	r.SetCommand(strings.Repeat("c", 999))
	r.SetSession(strings.Repeat("z", 999))
	if len(r.line.Command) > MaxNameBytes || len(r.line.Session) > MaxNameBytes {
		t.Fatal("setters must cap")
	}
	// Still over the cap after every drop step: free text in a field we do
	// not cut by name, such as the error code.
	line := fixtureLine("a000000000000001", "2026-12-08T10:00:00.000Z", func(l *Line) {
		l.ErrorCode = strings.Repeat("e", 20000)
		l.Command = "check"
	})
	data, err := line.encode()
	if err != nil || len(data) > MaxLineBytes {
		t.Fatalf("encode: %d bytes, %v", len(data), err)
	}
	var back map[string]any
	if json.Unmarshal(data, &back) != nil || back["truncated"] != true || back["command"] != "check" || back["schema"] != RunSchema {
		t.Fatalf("minimal line: %s", data)
	}
}

// Finding 3 and decision 6: two scores in one folder share one edit log; a
// Studio edit carries Studio's own session id; a record outside the window
// is left out; an edit that an apply run covers shows once.
func TestSessionMergesEditLogOnceAndShowsStudioEdits(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	mk := func(id, at, score, rev, after, cmd string) Line {
		return fixtureLine(id, at, func(l *Line) {
			l.Session, l.Command = "s1", cmd
			l.Score = &Score{Path: score, Revision: rev, RevisionAfter: after}
			if cmd == "apply" {
				l.Result = map[string]any{"gate": "apply", "passed": true, "written": true}
			}
		})
	}
	writeFixture(t, s, RunsFile,
		mk("a000000000000001", "2026-12-08T14:00:00.000Z", "main.cicada", "r1", "r2", "apply"),
		mk("a000000000000002", "2026-12-08T14:01:00.000Z", "other.cicada", "o1", "", "check"),
	)
	logPath := editlog.Path(filepath.Join(root, "main.cicada"))
	if logPath != editlog.Path(filepath.Join(root, "other.cicada")) {
		t.Fatal("the two scores must share one edit log")
	}
	for _, rec := range []editlog.Record{
		{Parent: "r1", Revision: "r2", Author: "claude", Session: "s1", At: time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)},
		{Parent: "r2", Revision: "r3", Author: "studio", Session: "9f3a1c0e7d224b10", Label: "nudge", At: time.Date(2026, 12, 8, 14, 0, 30, 0, time.UTC)},
		{Parent: "r3", Revision: "r4", Author: "studio", Session: "9f3a1c0e7d224b10", At: time.Date(2026, 12, 8, 14, 30, 0, 0, time.UTC)},
	} {
		rec.Intents = []json.RawMessage{json.RawMessage(`{}`)}
		if err := editlog.AppendCommit(logPath, rec); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := Session(mustRead(t, s), SessionQuery{ID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	var edits []SessionItem
	for _, it := range doc.Timeline {
		if it.Kind == "edit" {
			edits = append(edits, it)
		}
	}
	if len(edits) != 1 || edits[0].Revision != "r3" || edits[0].EditSession != "9f3a1c0e7d224b10" {
		t.Fatalf("edit rows: %+v", edits)
	}
	// r2 is the session's own apply. r3 came from Studio's session, so it is
	// shown and counted as another's, and r4 is outside the window.
	if doc.Session.EditsWritten != 1 || doc.Session.EditsOther != 1 {
		t.Fatalf("edits_written = %d, edits_other = %d, want 1 and 1", doc.Session.EditsWritten, doc.Session.EditsOther)
	}
	text := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	if !strings.Contains(text, "edit by studio [session 9f3a1c0e7d224b10] -> r3, 1 intent written (nudge)") {
		t.Fatalf("text:\n%s", text)
	}
}

// Decision 1: a score stored as ~/... is found again when the home folder is
// given.
func TestSessionFindsEditLogOfHomeScore(t *testing.T) {
	home := t.TempDir()
	user := Store{Dir: filepath.Join(t.TempDir(), "telemetry"), User: true}
	writeFixture(t, user, RunsFile,
		fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
			l.Session = "s1"
			l.Score = &Score{Path: "~/songs/main.cicada", Revision: "r1"}
		}),
		fixtureLine("a000000000000002", "2026-12-08T14:10:00.000Z", func(l *Line) {
			l.Session = "s1"
			l.Score = &Score{Path: "~/songs/main.cicada", Revision: "r2"}
		}))
	if err := editlog.AppendCommit(editlog.Path(filepath.Join(home, "songs", "main.cicada")), editlog.Record{
		Parent: "r1", Revision: "r2", Author: "studio", Session: "x", At: time.Date(2026, 12, 8, 14, 5, 0, 0, time.UTC), Intents: []json.RawMessage{},
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := Session(mustRead(t, user), SessionQuery{ID: "s1", Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Session.EditsOther != 1 || doc.Session.EditsWritten != 0 || len(doc.Timeline) != 3 {
		t.Fatalf("timeline %+v", doc.Timeline)
	}
	if got := ExpandHome("~/a/b", "/h"); got != filepath.Join("/h", "a", "b") || ExpandHome("~", "/h") != "/h" || ExpandHome("/x", "/h") != "/x" || ExpandHome("~x", "/h") != "~x" {
		t.Fatalf("ExpandHome: %s", got)
	}
}

// Decision 1: no stored path holds the home folder; the cases around it.
func TestUserStorePathsHideTheHomeFolder(t *testing.T) {
	read := func(t *testing.T, e *testEnv, setup func(*Run)) Line {
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		setup(r)
		r.Finish(0)
		u, _ := UserStore(e.opts)
		return mustRead(t, u).Entries[0].Line
	}
	t.Run("under home", func(t *testing.T) {
		e := newEnv(t, "/"+"home/nobody-test-home/songs")
		l := read(t, e, func(r *Run) { r.SetScore("x.cicada", "r") })
		if l.Cwd != "~/songs" || l.Score.Path != "~/songs/x.cicada" {
			t.Fatalf("cwd %q score %q", l.Cwd, l.Score.Path)
		}
	})
	t.Run("home itself", func(t *testing.T) {
		e := newEnv(t, "/"+"home/nobody-test-home")
		if l := read(t, e, func(*Run) {}); l.Cwd != "~" {
			t.Fatalf("cwd %q", l.Cwd)
		}
	})
	t.Run("outside home stays absolute", func(t *testing.T) {
		e := newEnv(t, "/srv/music")
		if l := read(t, e, func(*Run) {}); l.Cwd != "/srv/music" {
			t.Fatalf("cwd %q", l.Cwd)
		}
	})
	t.Run("a sibling with the same prefix is not under home", func(t *testing.T) {
		e := newEnv(t, "/"+"home/nobody-test-home2/x")
		if l := read(t, e, func(*Run) {}); strings.HasPrefix(l.Cwd, "~") {
			t.Fatalf("cwd %q", l.Cwd)
		}
	})
	t.Run("home unknown", func(t *testing.T) {
		e := newEnv(t, "/"+"home/alice/songs")
		e.opts.Home = func() (string, error) { return "", os.ErrNotExist }
		if l := read(t, e, func(*Run) {}); l.Cwd != "/"+"home/alice/songs" {
			t.Fatalf("cwd %q: store the path as given", l.Cwd)
		}
	})
	t.Run("no working folder", func(t *testing.T) {
		e := newEnv(t, "")
		e.opts.Getwd = func() (string, error) { return "", os.ErrNotExist }
		l := read(t, e, func(r *Run) { r.SetScore("main.cicada", "r") })
		if l.Cwd != "" || l.Score.Path != "main.cicada" {
			t.Fatalf("cwd %q score %q: keep what was given, never a guess", l.Cwd, l.Score.Path)
		}
	})
	t.Run("project store, working folder outside the project", func(t *testing.T) {
		root := project(t)
		e := newEnv(t, "/"+"home/nobody-test-home/other")
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		r.SetScore(filepath.Join(root, "main.cicada"), "r")
		r.Finish(0)
		l := mustRead(t, projectStore(root)).Entries[0].Line
		if l.Cwd != "~/other" {
			t.Fatalf("cwd %q", l.Cwd)
		}
	})
}

// Decision 2: a symbolic link in the store is never followed.
func TestStoreDoesNotFollowSymlinks(t *testing.T) {
	victimFile := func(t *testing.T) string {
		p := filepath.Join(t.TempDir(), "victim.txt")
		if err := os.WriteFile(p, []byte("precious\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	same := func(t *testing.T, p string) {
		t.Helper()
		if data, _ := os.ReadFile(p); string(data) != "precious\n" {
			t.Fatalf("the link target changed: %q", data)
		}
	}
	t.Run("runs.jsonl", func(t *testing.T) {
		if noFollow == 0 {
			t.Skip("no O_NOFOLLOW here")
		}
		root := project(t)
		s := projectStore(root)
		os.MkdirAll(s.Dir, 0o700)
		victim := victimFile(t)
		if err := os.Symlink(victim, s.File(RunsFile)); err != nil {
			t.Skip(err)
		}
		e := newEnv(t, root)
		e.env["CICADA_TELEMETRY"] = "debug"
		finishOne(t, e)
		same(t, victim)
		if e.err.Len() == 0 {
			t.Fatal("debug should say the write failed")
		}
	})
	t.Run("off marker", func(t *testing.T) {
		if noFollow == 0 {
			t.Skip("no O_NOFOLLOW here")
		}
		s := projectStore(project(t))
		os.MkdirAll(s.Dir, 0o700)
		victim := victimFile(t)
		if err := os.Symlink(victim, s.File(offMarker)); err != nil {
			t.Skip(err)
		}
		if err := SetOff(s, true); err == nil {
			t.Fatal("SetOff must refuse to write through a link")
		}
		same(t, victim)
		if on, reason := s.Status(newEnv(t, t.TempDir()).opts); on || reason != ReasonMarker {
			t.Fatalf("a link named off should count as off: %v %q", on, reason)
		}
	})
	t.Run(".gitignore", func(t *testing.T) {
		if noFollow == 0 {
			t.Skip("no O_NOFOLLOW here")
		}
		s := projectStore(project(t))
		os.MkdirAll(s.Dir, 0o700)
		victim := victimFile(t)
		if err := os.Symlink(victim, s.File(gitignore)); err != nil {
			t.Skip(err)
		}
		_ = prepare(s)
		same(t, victim)
	})
	t.Run("crash file", func(t *testing.T) {
		if noFollow == 0 {
			t.Skip("no O_NOFOLLOW here")
		}
		root := project(t)
		s := projectStore(root)
		os.MkdirAll(filepath.Join(s.Dir, crashFolder), 0o700)
		victim := victimFile(t)
		e := newEnv(t, root)
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		if err := os.Symlink(victim, filepath.Join(s.Dir, crashFolder, r.ID()+".txt")); err != nil {
			t.Skip(err)
		}
		if got := r.WriteCrash("boom"); got != "" {
			t.Fatalf("wrote through a link: %s", got)
		}
		same(t, victim)
	})
}

// Minor: an empty .gitignore, left by a process that stopped midway, is
// filled in on the next append.
func TestEmptyGitignoreIsRepaired(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	os.MkdirAll(s.Dir, 0o700)
	os.WriteFile(s.File(gitignore), nil, 0o600)
	finishOne(t, newEnv(t, root))
	if data, _ := os.ReadFile(s.File(gitignore)); string(data) != "*\n" {
		t.Fatalf(".gitignore = %q", data)
	}
	// A .gitignore someone edited is left alone.
	os.WriteFile(s.File(gitignore), []byte("*\n!keep\n"), 0o600)
	finishOne(t, newEnv(t, root))
	if data, _ := os.ReadFile(s.File(gitignore)); string(data) != "*\n!keep\n" {
		t.Fatalf(".gitignore = %q", data)
	}
}

// Minor: a lock replaced by another process is not ours to remove, and not
// a licence to rotate. This uses the real sequence: take, remove, take again.
// (ext4 gives the new file the old inode number, so the check reads a token
// from the file.)
func TestLockOwnership(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir}
	e := newEnv(t, dir)
	lock := s.File(rotateLock)
	first, err := s.takeLock(e.opts, lock)
	if err != nil || len(first) != 16 || !holdsLock(lock, first) {
		t.Fatalf("take: %q %v", first, err)
	}
	// Another process finds our lock stale, removes it and takes its own.
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	second, err := s.takeLock(e.opts, lock)
	if err != nil || second == first {
		t.Fatalf("second take: %q %v", second, err)
	}
	if holdsLock(lock, first) {
		t.Fatal("the first holder still believes it owns the lock")
	}
	releaseLock(lock, first)
	if !holdsLock(lock, second) {
		t.Fatal("the first holder released the second holder's lock")
	}
	// A fresh lock that is not ours reads as held.
	if _, err := s.takeLock(e.opts, lock); err != errLockHeld {
		t.Fatalf("a fresh foreign lock must read as held: %v", err)
	}
	releaseLock(lock, second)
	if _, err := os.Lstat(lock); err == nil {
		t.Fatal("the owner could not release its lock")
	}
	// A rotation that finds its lock replaced does not rename.
	fillRuns(t, s)
	token, _ := s.takeLock(e.opts, lock)
	os.WriteFile(lock, []byte("someone else"), 0o600)
	if holdsLock(lock, token) {
		t.Fatal("replaced lock counted as ours")
	}
}

// Minor: Prune on a read-only store says so, not "busy".
func TestPruneReadOnlyMessage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	root := project(t)
	s := projectStore(root)
	writeFixture(t, s, RunsFile, fixtureLine("a000000000000001", "2026-01-01T00:00:00.000Z", nil))
	os.Chmod(s.Dir, 0o500)
	t.Cleanup(func() { os.Chmod(s.Dir, 0o700) })
	_, err := Prune(newEnv(t, root).opts, s, 1)
	var typed *Error
	if err == nil || !asError(err, &typed) || strings.Contains(typed.Message, "busy") || typed.Err == nil {
		t.Fatalf("prune: %v", err)
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

// Minor: typed lists are dropped one at a time, not with the whole result.
func TestTypedResultListsAreDroppedAlone(t *testing.T) {
	e := newEnv(t, project(t))
	r := BeginWith(e.opts, []string{"cicada", "apply"}, "cli")
	type refusal struct {
		Index int    `json:"index"`
		Kind  string `json:"kind"`
	}
	r.SetResult("apply", bptr(false), map[string]any{"refused": make([]refusal, 2000), "written": false})
	line := r.line
	data, _ := line.encode()
	if len(data) > MaxLineBytes || line.Result["gate"] != "apply" || line.Result["passed"] != false || line.Result["written"] != false {
		t.Fatalf("gate and passed must survive: %v (%d bytes)", line.Result, len(data))
	}
	if _, ok := line.Result["refused"]; ok {
		t.Fatal("the long list should go")
	}
}

// Minor: stage attrs and lane tracks are copied, not kept by reference.
func TestStageAttrsAreCopied(t *testing.T) {
	e := newEnv(t, project(t))
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	attrs := map[string]int64{"frames": 1}
	r.AddStage("inspect", 0, 1, attrs)
	attrs["frames"] = 99
	tracks := []LaneTrack{{"a", 1}}
	r.SetLanes(Lanes{Tracks: tracks})
	tracks[0].MS = 99
	if r.line.Stages[0].Attrs["frames"] != 1 || r.line.Lanes.Tracks[0].MS != 1 {
		t.Fatal("the run kept the caller's data by reference")
	}
}

// Finding 7: crash files.
func TestCrashFiles(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	s := projectStore(root)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	path := r.WriteCrash("panic: boom\n" + strings.Repeat("frame\n", 20000))
	if path != filepath.Join(s.Dir, "crashes", r.ID()+".txt") {
		t.Fatalf("path %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > MaxCrashBytes || !strings.HasPrefix(string(data), "panic: boom") || !strings.Contains(string(data), "[cut") {
		t.Fatalf("crash file: %d bytes, %v", len(data), err)
	}
	r.SetPanic("boom", nil, "")
	r.SetErrorCode("internal_error")
	r.Finish(1)
	l := mustRead(t, s).Entries[0].Line
	if l.Panic == nil || l.Panic.CrashFile != "crashes/"+r.ID()+".txt" {
		t.Fatalf("panic %+v: the line should name the crash file relative to the store", l.Panic)
	}
	// Keep the newest 20.
	dir := filepath.Join(s.Dir, "crashes")
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 25; i++ {
		name := filepath.Join(dir, fmt.Sprintf("%016x.txt", i+1))
		os.WriteFile(name, []byte("x"), 0o600)
		mod := base.Add(time.Duration(i) * time.Minute)
		os.Chtimes(name, mod, mod)
	}
	r2 := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	if r2.WriteCrash("again") == "" {
		t.Fatal("no path")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != KeepCrashes {
		t.Fatalf("%d crash files, want %d", len(entries), KeepCrashes)
	}
	if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("%016x.txt", 1))); err == nil {
		t.Fatal("the oldest file should be gone")
	}
	if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("%016x.txt", 25))); err != nil {
		t.Fatal("a newer file was removed")
	}
	// Off: nothing written.
	e2 := newEnv(t, project(t))
	e2.env["CICADA_TELEMETRY"] = "off"
	if got := BeginWith(e2.opts, []string{"cicada"}, "cli").WriteCrash("x"); got != "" {
		t.Fatalf("wrote while off: %s", got)
	}
	var nilRun *Run
	if nilRun.WriteCrash("x") != "" {
		t.Fatal("nil run")
	}
}

// Finding 7: the catalog is pinned. Renaming a stage breaks trends across
// binaries, so this list changes only on purpose.
func TestStageCatalogIsPinned(t *testing.T) {
	want := []string{
		"inspect", "inspect.read", "inspect.parse", "inspect.semantic", "inspect.compile",
		"theory.read", "analyze.compile", "analyze.stems", "analyze.measure", "analyze.pitch",
		"prove.judge", "audition.pictures", "render.synthesize", "render.measure",
		"render.normalize.preview", "render.normalize.final",
		"render.pass.N.synthesize", "render.pass.N.replay", "render.pass.N.measure",
		"render.copy_best", "render.stems", "describe", "deliver", "fidelity.hash",
		"apply.plan", "apply.write", "apply.render_check", "apply.log",
	}
	if strings.Join(StageNames, "|") != strings.Join(want, "|") {
		t.Fatalf("stage catalog changed:\n got %v\nwant %v", StageNames, want)
	}
	wantSources := "engine_overload|late_command|device_dropout|device_late|browser_underrun|stream_missing|engine_fault"
	if strings.Join(GlitchSources, "|") != wantSources {
		t.Fatalf("glitch sources changed: %v", GlitchSources)
	}
	seen := map[string]bool{}
	for _, n := range StageNames {
		if seen[n] || n != strings.ToLower(n) && !strings.Contains(n, ".N.") || strings.Contains(n, " ") {
			t.Errorf("bad or repeated name %q", n)
		}
		seen[n] = true
	}
	for name, ok := range map[string]bool{
		"render.pass.2.replay": true, "render.pass.12.measure": true, "render.pass.x.replay": false,
		"render.pass.2": false, "inspect.parse": true, "inspect.nope": false,
	} {
		if KnownStage(name) != ok {
			t.Errorf("KnownStage(%q) = %v", name, !ok)
		}
	}
	if !KnownGlitchSource("late_command") || KnownGlitchSource("late") {
		t.Fatal("KnownGlitchSource")
	}
}

// finishWithin runs Finish and fails fast, without waiting for the test
// timeout, when it does not return in limit.
func finishWithin(t *testing.T, r *Run, limit time.Duration) time.Duration {
	t.Helper()
	done := make(chan struct{})
	start := time.Now()
	go func() { r.Finish(0); close(done) }()
	select {
	case <-done:
		return time.Since(start)
	case <-time.After(limit):
		t.Fatalf("Finish did not return within %v", limit)
		return 0
	}
}

// Concurrent writers across the rotation size: nothing is lost. The folder
// starts 200 KiB under the limit, and the writers add about 700 KiB.
func TestConcurrentAppendAcrossRotation(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	os.MkdirAll(s.Dir, 0o700)
	line := fixtureLine("0000000000000000", "2026-12-07T10:00:00.000Z", nil)
	raw, _ := (&line).encode()
	raw = append(raw, '\n')
	n := (RotateBytes - 200<<10) / len(raw)
	var buf bytes.Buffer
	for i := 0; i < n; i++ {
		buf.Write(raw)
	}
	if err := os.WriteFile(s.File(RunsFile), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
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
		go func(name string) { defer wg.Done(); appendMany(t, root, name, 500) }(name)
	}
	wg.Wait()
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(s.File("runs.1.jsonl")); err != nil {
		t.Fatalf("the writers should have crossed the rotation size: %v", err)
	}
	log := mustRead(t, s)
	if len(log.Entries) != n+2000 || log.Skipped != 0 {
		t.Fatalf("entries %d skipped %d; want %d and 0", len(log.Entries), log.Skipped, n+2000)
	}
	if _, err := os.Stat(s.File(rotateLock)); err == nil {
		t.Fatal("rotate.lock left behind")
	}
}
