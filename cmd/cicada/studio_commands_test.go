package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioTransportResumeFromPausedCursorAndPlacement(t *testing.T) {
	s := listeningStudio(t)

	// Start from placement pickup (at @2.2.1 = 4800 ticks) cleanly without looping.
	w := listeningCall(t, s, studioTransportInput{Action: "resume", Placement: "pickup"})
	if w.Code != http.StatusOK {
		t.Fatalf("resume placement HTTP %d: %s", w.Code, w.Body.String())
	}
	var snap transportSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Playing || snap.Listening == nil || snap.Listening.StartTick != 4800 || snap.Listening.Loop {
		t.Fatalf("unexpected resume snapshot: %+v", snap)
	}

	// Pause and then resume with no position arguments -> keeps active stream and resumes cleanly.
	if p := listeningCall(t, s, studioTransportInput{Action: "pause"}); p.Code != http.StatusOK {
		t.Fatalf("pause HTTP %d: %s", p.Code, p.Body.String())
	}
	resumed := listeningCall(t, s, studioTransportInput{Action: "resume"})
	if resumed.Code != http.StatusOK {
		t.Fatalf("resume after pause HTTP %d: %s", resumed.Code, resumed.Body.String())
	}
	var after transportSnapshot
	if err := json.Unmarshal(resumed.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if !after.Playing || after.Listening == nil || after.Listening.StartTick != 4800 {
		t.Fatalf("expected resumed stream from paused state, got %+v", after)
	}
}

func TestStudioCommandsConsolidateGroupAndRenameBusUndo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	orig := `cicada 2
tempo 120
track bass acid {}
track lead piano {}
pattern p1 { c3 . e3 . }
pattern p2 { g3 . c4 . }
arrange {
  place c1 bass p1 { at = @1.1.1 length = 1bar }
  place c2 bass p2 { at = @2.1.1 length = 1bar }
}
`
	if err := os.WriteFile(path, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}
	s := newStudioForTest(t, path, orig)
	postIntent := func(payload string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/intents", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cicada-Source-Revision", studioProjectReceipt(t, path))
		w := httptest.NewRecorder()
		s.intents(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("intents HTTP %d: %s", w.Code, w.Body.String())
		}
	}

	rev0 := studioRevision([]byte(orig))
	// 1. Consolidate placements in one Undo step.
	postIntent(`{"version":1,"revision":` + jsonString(rev0) + `,"intents":[{"kind":"consolidateplacements","placements":["c1","c2"],"name":"c1-c2"}]}`)
	afterConsolidate, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(afterConsolidate), "pattern c1-c2") || strings.Contains(string(afterConsolidate), "place c2 ") {
		t.Fatalf("unexpected source after consolidate:\n%s", afterConsolidate)
	}

	// 2. Atomic group (AddBus + SetParam out) in one Undo step.
	rev1 := studioRevision(afterConsolidate)
	postIntent(`{"version":1,"revision":` + jsonString(rev1) + `,"intents":[{"kind":"addbus","name":"grp-1","out":"music"},{"kind":"setparam","entity":"param:bass.out","value":"grp-1"},{"kind":"setparam","entity":"param:lead.out","value":"grp-1"}]}`)
	afterGroup, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(afterGroup), "bus grp-1") || strings.Count(string(afterGroup), "out = grp-1") != 2 {
		t.Fatalf("unexpected source after group:\n%s", afterGroup)
	}

	// 3. RenameEntity on the new bus in one Undo step.
	rev2 := studioRevision(afterGroup)
	postIntent(`{"version":1,"revision":` + jsonString(rev2) + `,"intents":[{"kind":"renameentity","entity":"bus:grp-1","name":"synths-grp"}]}`)
	afterRename, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(afterRename), "bus synths-grp") || strings.Count(string(afterRename), "out = synths-grp") != 2 {
		t.Fatalf("unexpected source after rename:\n%s", afterRename)
	}

	// Single-step Undo checks across rename -> group -> consolidate -> original.
	handler := s.routes()
	undoExpect := func(cur, want []byte, step string) {
		t.Helper()
		resp := studioCall(t, handler, "/api/undo", studioEdit{Revision: studioRevision(cur)})
		if resp.Code != http.StatusOK {
			t.Fatalf("undo %s HTTP %d: %s", step, resp.Code, resp.Body.String())
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("undo %s did not restore expected score: err=%v\ngot:\n%s\nwant:\n%s", step, err, got, want)
		}
	}
	undoExpect(afterRename, afterGroup, "rename")
	undoExpect(afterGroup, afterConsolidate, "group")
	undoExpect(afterConsolidate, []byte(orig), "consolidate")
}

func newStudioForTest(t *testing.T, path, source string) *studio {
	t.Helper()
	s := &studio{path: path, transport: newStudioTransport(path), history: newStudioHistory([]byte(source))}
	s.transport.audioNull, s.transport.history = true, s.history
	t.Cleanup(s.transport.close)
	return s
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
