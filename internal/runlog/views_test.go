package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

var utc = TextOptions{UTC: true}

func renderString(f func(*bytes.Buffer)) string {
	var b bytes.Buffer
	f(&b)
	return b.String()
}

// viewFixture builds a project store with song-42 (and one older segment),
// a user store with runs outside any project and two inferred sessions, and
// an edit log with a Studio edit. It also holds a line with an unknown schema
// and a line that is not JSON.
func viewFixture(t *testing.T) (project, user Store) {
	t.Helper()
	root := project_(t)
	project = projectStore(root)
	user = Store{Dir: filepath.Join(t.TempDir(), "telemetry"), User: true}

	score := func(rev, after string) func(*Line) {
		return func(l *Line) {
			l.Score = &Score{Path: "main.cicada", Revision: rev, RevisionAfter: after}
		}
	}
	mod := func(fs ...func(*Line)) func(*Line) {
		return func(l *Line) {
			for _, f := range fs {
				f(l)
			}
		}
	}
	session := func(l *Line) { l.Session = "song-42" }
	res := func(gate string, passed bool, fields map[string]any) func(*Line) {
		return func(l *Line) {
			r := map[string]any{"gate": gate, "passed": passed}
			for k, v := range fields {
				r[k] = v
			}
			l.Result = r
		}
	}
	cmd := func(name string, exit int, wall float64) func(*Line) {
		return func(l *Line) { l.Command, l.Exit, l.WallMS = name, exit, wall }
	}

	// Older segment.
	writeFixture(t, project, "runs.1.jsonl",
		fixtureLine("5f0c11112222aaaa", "2026-12-08T14:02:40.000Z", mod(session, cmd("check", 0, 58), score("a41f09c2e5", ""), res("check", true, map[string]any{"valid": true}))),
		fixtureLine("c41e07aa9d135b20", "2026-12-08T14:02:44.000Z", mod(session, cmd("theory", 3, 71), score("a41f09c2e5", ""), res("theory", false, map[string]any{"warn": 2, "codes": []any{"bass_off_chord", "note_outside_key"}}))),
	)
	writeFixture(t, project, RunsFile,
		fixtureLine("aa00000000000001", "2026-12-08T14:03:30.000Z", mod(session, cmd("apply", 0, 49), score("a41f09c2e5", "7be210d4aa"), res("apply", true, map[string]any{"written": true, "intents": 2, "refused": []any{}}))),
		fixtureLine("aa00000000000002", "2026-12-08T14:03:33.000Z", mod(session, cmd("check", 0, 55), score("7be210d4aa", ""), res("check", true, map[string]any{"valid": true}))),
		fixtureLine("5f0c9a1e7b2d4c63", "2026-12-08T14:03:41.000Z", mod(session, cmd("prove", 3, 2214), score("7be210d4aa", ""), res("prove", false, map[string]any{"failing": []any{"pitch.loudest_is_written"}}))),
		fixtureLine("aa00000000000003", "2026-12-08T14:05:12.000Z", mod(session, cmd("apply", 3, 31), score("7be210d4aa", ""), func(l *Line) {
			l.ErrorCode = "intent_refused"
			l.Result = map[string]any{"gate": "apply", "passed": false, "written": false, "refused": []any{map[string]any{"index": 0, "kind": "setparam"}}}
		})),
		`{"schema":"cicada.run.v9","id":"ffff","at":"2026-12-08T14:06:00.000Z"}`,
		`{"schema":"cicada.run.v1","id":"not json`,
	)
	// A Studio edit between the runs, and the edit apply wrote (the run
	// line already covers it).
	logPath := editlog.Path(filepath.Join(root, "main.cicada"))
	for _, rec := range []editlog.Record{
		{Parent: "a41f09c2e5", Revision: "7be210d4aa", Author: "claude", Session: "song-42", At: time.Date(2026, 12, 8, 14, 3, 30, 0, time.UTC)},
		{Parent: "7be210d4aa", Revision: "c09d5e11bb", Author: "studio", Session: "song-42", Label: "nudge bass", At: time.Date(2026, 12, 8, 14, 4, 0, 0, time.UTC), Intents: []json.RawMessage{json.RawMessage(`{}`)}},
	} {
		if rec.Intents == nil {
			rec.Intents = []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(`{}`)}
		}
		if err := editlog.AppendCommit(logPath, rec); err != nil {
			t.Fatal(err)
		}
	}
	// The user store: no session, so the reader infers them. 16:00 and 16:10
	// are one session; 17:00 is 50 minutes later and starts another.
	writeFixture(t, user, RunsFile,
		fixtureLine("bb00000000000001", "2026-12-08T16:00:00.000Z", mod(cmd("agents", 0, 6), func(l *Line) { l.Actor = "cli" })),
		fixtureLine("bb00000000000002", "2026-12-08T16:10:00.000Z", mod(cmd("new", 0, 11), func(l *Line) { l.Actor = "cli" })),
		fixtureLine("bb00000000000003", "2026-12-08T17:00:00.000Z", mod(cmd("check", 1, 40), func(l *Line) { l.Actor = "cli"; l.ErrorCode = "score_unreadable" })),
	)
	return project, user
}

// project_ is project() under a name that does not clash with the result
// variable in viewFixture.
func project_(t *testing.T) string { return project(t) }

func TestRunsView(t *testing.T) {
	p, u := viewFixture(t)
	log := mustRead(t, p, u)
	if log.Skipped != 2 {
		t.Fatalf("skipped = %d, want 2 (unknown schema and torn line)", log.Skipped)
	}
	doc := Runs(log, RunsQuery{})
	if doc.Schema != "cicada.log.runs.v1" || !doc.OK || doc.Total != 9 || doc.Skipped != 2 {
		t.Fatalf("doc %+v", doc)
	}
	got := renderString(func(b *bytes.Buffer) { RenderRuns(b, doc, utc) })
	want := `runs: 9 shown of 9; 2 lines skipped

  time                 id        command  score        rev       exit  result                   ms
  2026-12-08 14:02:40  5f0c1111  check    main.cicada  a41f09c2  0     PASS                     58
  2026-12-08 14:02:44  c41e07aa  theory   main.cicada  a41f09c2  3     FAIL                     71
  2026-12-08 14:03:30  aa000000  apply    main.cicada  a41f09c2  0     PASS                     49
  2026-12-08 14:03:33  aa000000  check    main.cicada  7be210d4  0     PASS                     55
  2026-12-08 14:03:41  5f0c9a1e  prove    main.cicada  7be210d4  3     FAIL                     2214
  2026-12-08 14:05:12  aa000000  apply    main.cicada  7be210d4  3     FAIL intent_refused      31
  2026-12-08 16:00:00  bb000000  agents   -            -         0     ok                       6
  2026-12-08 16:10:00  bb000000  new      -            -         0     ok                       11
  2026-12-08 17:00:00  bb000000  check    -            -         1     exit 1 score_unreadable  40
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	now := time.Date(2026, 12, 8, 17, 30, 0, 0, time.UTC)
	if d := Runs(log, RunsQuery{Command: "check"}); d.Total != 3 {
		t.Fatalf("command filter: %d", d.Total)
	}
	if d := Runs(log, RunsQuery{Failed: true}); d.Total != 4 {
		t.Fatalf("failed filter: %d", d.Total)
	}
	if d := Runs(log, RunsQuery{Last: 2}); len(d.Runs) != 2 || d.Total != 9 || d.Runs[1].ID != "bb00000000000003" {
		t.Fatalf("last: %+v", d)
	}
	if d := Runs(log, RunsQuery{Since: time.Hour, Now: now}); d.Total != 1 {
		t.Fatalf("since 1h: %d", d.Total)
	}
	if d := Runs(log, RunsQuery{Since: 90 * time.Minute, Now: now}); d.Total != 3 {
		t.Fatalf("since 90m (a run exactly at the cutoff counts): %d", d.Total)
	}
	empty := Runs(&Log{}, RunsQuery{})
	data, _ := json.Marshal(empty)
	if string(data) != `{"schema":"cicada.log.runs.v1","ok":true,"skipped":0,"total":0,"runs":[]}` {
		t.Fatalf("empty doc: %s", data)
	}
}

func TestShowByIDPrefixAndLast(t *testing.T) {
	p, u := viewFixture(t)
	log := mustRead(t, p, u)
	e, err := Show(log, "5f0c9a1e7b2d4c63")
	if err != nil || e.Line.Command != "prove" {
		t.Fatalf("full id: %v", err)
	}
	var stored Line
	if json.Unmarshal(e.Raw, &stored) != nil || stored.ID != "5f0c9a1e7b2d4c63" {
		t.Fatalf("Raw is not the stored line: %s", e.Raw)
	}
	if e, err = Show(log, "5f0c9"); err != nil || e.Line.ID != "5f0c9a1e7b2d4c63" {
		t.Fatalf("unique prefix: %v", err)
	}
	_, err = Show(log, "5f0c")
	if !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("ambiguous prefix: %v", err)
	}
	var typed *Error
	errors.As(err, &typed)
	if typed.Message != `id prefix "5f0c" matches 2 runs: 5f0c11112222aaaa, 5f0c9a1e7b2d4c63` {
		t.Fatalf("message: %s", typed.Message)
	}
	if _, err = Show(log, "zzzz"); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("unknown: %v", err)
	}
	if e, err = Show(log, "last"); err != nil || e.Line.ID != "bb00000000000003" {
		t.Fatalf("last: %v %s", err, e.Line.ID)
	}
	if _, err = Show(&Log{}, "last"); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("last on empty: %v", err)
	}
}

func TestSessionView(t *testing.T) {
	p, u := viewFixture(t)
	log := mustRead(t, p, u)
	doc, err := Session(log, SessionQuery{ID: "song-42"})
	if err != nil {
		t.Fatal(err)
	}
	got := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	want := `session song-42  actor claude  2026-12-08 14:02:40 to 14:05:12  6 runs, 2 edits written, 1 edit refused; 2 lines skipped
binary 58f19b05a1c2, sound revision 2

  time      command  score rev  result                                                                      ms
  14:02:40  check    a41f09c2   PASS valid=true                                                             58
  14:02:44  theory   a41f09c2   FAIL codes=bass_off_chord,note_outside_key warn=2                           71
  14:03:30  apply    a41f09c2   PASS intents=2 written=true -> 7be210d4                                     49
  14:03:33  check    7be210d4   PASS valid=true                                                             55
  14:03:41  prove    7be210d4   FAIL failing=pitch.loudest_is_written                                       2214
  14:04:00  edit     7be210d4   edit by studio -> c09d5e11, 1 intent written (nudge bass)                   -
  14:05:12  apply    7be210d4   FAIL refused=index:0,kind:setparam written=false error_code=intent_refused  31

gates: check 2 of 2, theory 0 of 1, apply 1 of 2, prove 0 of 1
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if len(doc.Gates) != 4 || doc.Session.EditsWritten != 2 || doc.Session.EditsRefused != 1 {
		t.Fatalf("doc %+v", doc.Session)
	}
	data, _ := json.Marshal(doc)
	var back map[string]any
	if json.Unmarshal(data, &back) != nil || back["schema"] != "cicada.log.session.v1" || back["ok"] != true || back["skipped"].(float64) != 2 {
		t.Fatalf("json: %s", data)
	}
}

func TestInferredSessions(t *testing.T) {
	p, u := viewFixture(t)
	log := mustRead(t, p, u)
	// No id: the session with the newest run is the second inferred one.
	doc, err := Session(log, SessionQuery{})
	if err != nil {
		t.Fatal(err)
	}
	got := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	want := `session inferred-bb00000000000003 (inferred)  actor cli  2026-12-08 17:00:00 to 17:00:00  1 run, 0 edits written, 0 edits refused; 2 lines skipped
binary 58f19b05a1c2, sound revision 2

  time      command  score rev  result                              ms
  17:00:00  check    -          exit 1 error_code=score_unreadable  40
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if doc.Session.ID != "inferred-bb00000000000003" || !doc.Session.Inferred || doc.Session.Runs != 1 {
		t.Fatalf("session %+v\n%s", doc.Session, got)
	}
	// The first inferred session joins 16:00 and 16:10 (10 minutes apart).
	var ids []string
	for _, g := range groupSessions(log) {
		if g.inferred {
			ids = append(ids, g.id+":"+strconv.Itoa(len(g.entries)))
		}
	}
	if len(ids) != 2 || ids[0] != "inferred-bb00000000000001:2" || ids[1] != "inferred-bb00000000000003:1" {
		t.Fatalf("inferred groups %v", ids)
	}
	if _, err := Session(log, SessionQuery{ID: "nope"}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("unknown session: %v", err)
	}
	// An empty store is an empty document, not an error.
	empty, err := Session(&Log{}, SessionQuery{})
	if err != nil || !empty.OK || empty.Session.ID != "" || len(empty.Timeline) != 0 {
		t.Fatalf("empty log: %+v, %v", empty, err)
	}
	if got := renderString(func(b *bytes.Buffer) { RenderSession(b, empty, utc) }); got != "no sessions\n" {
		t.Fatalf("empty text: %q", got)
	}
	if _, err := Session(&Log{}, SessionQuery{ID: "x"}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("named session on an empty log: %v", err)
	}
	// --since keeps the newest session only.
	now := time.Date(2026, 12, 8, 17, 30, 0, 0, time.UTC)
	recent, err := Session(log, SessionQuery{Since: time.Hour, Now: now})
	if err != nil || recent.Session.Runs != 1 {
		t.Fatalf("since: %+v, %v", recent.Session, err)
	}
	if _, err := Session(log, SessionQuery{ID: "song-42", Since: time.Hour, Now: now}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("a session wholly older than --since: %v", err)
	}
}
