package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/project"
)

type cic04RecordingState struct {
	Recording *struct {
		ID            string                    `json:"id"`
		State         string                    `json:"state"`
		Recovery      string                    `json:"recovery"`
		RecoveryError string                    `json:"recoveryError"`
		RecoveryPath  string                    `json:"recoveryPath"`
		Points        []recordedAutomationPoint `json:"points"`
	} `json:"recording"`
	Recovery *struct {
		State string `json:"state"`
		Path  string `json:"path"`
		Error string `json:"error"`
	} `json:"recovery"`
}

func cic04State(t *testing.T, s *studio) cic04RecordingState {
	t.Helper()
	r := studioCall(t, s.routes(), "/api/automation/recording", nil)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	var state cic04RecordingState
	if err := json.Unmarshal(r.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

// cic04AdvanceToTick plays in small slices until the transport snapshot
// reports the target (step-quantised) tick, so recorded points land on
// exact ticks regardless of the player's scheduling lag.
func cic04AdvanceToTick(t *testing.T, s *studio, player *liveplay.Player, target int64) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if got := s.transport.snapshot().Tick; got >= target {
			if got != target {
				t.Fatalf("transport tick overshot %d: %d", target, got)
			}
			return
		}
		if _, err := io.CopyN(io.Discard, player, int64(liveSampleRate/100*8)); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("transport never reached tick %d (at %d)", target, s.transport.snapshot().Tick)
}

func cic04Value(t *testing.T, s *studio, source []byte, id string, value float64) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"number": value})
	r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "value", Revision: studioRevision(source), Name: id, Value: raw})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

// The middle peak must survive resolving the repeated tick at 480:
// (0,0) (240,0.5) (480,1) (480,0) keeps as a peak, through a checkpoint
// restart and one Undo.
func TestCIC04AutomationPeakSurvivesRepeatedTickRestartKeepUndo(t *testing.T) {
	s, source, player := automationRecordStudio(t)
	id := beginAutomation(t, s, "bass.pan", false)
	cic04Value(t, s, source, id, 0)
	cic04AdvanceToTick(t, s, player, 240)
	cic04Value(t, s, source, id, 0.5)
	cic04AdvanceToTick(t, s, player, 480)
	cic04Value(t, s, source, id, 1)
	// Same tick again: the transport has not advanced, so 480 is still mutable.
	cic04Value(t, s, source, id, 0)
	want := []recordedAutomationPoint{{0, 0}, {240, 0.5}, {480, 0}}
	if got := s.automationRecording.Points; len(got) != len(want) {
		t.Fatalf("recorded points = %v, want %v (peak lost)", got, want)
	}
	for i, p := range want {
		if s.automationRecording.Points[i] != p {
			t.Fatalf("recorded points = %v, want %v (peak lost)", s.automationRecording.Points, want)
		}
	}
	s.automationRecording.Active = false
	if err := s.persistAutomationRecording(true); err != nil {
		t.Fatal(err)
	}
	if err := s.shutdown(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newStudio(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.shutdown()
	state := cic04State(t, reopened)
	if state.Recovery == nil || state.Recovery.State != "recovered" {
		t.Fatalf("recovery = %+v, want recovered", state.Recovery)
	}
	if reopened.automationRecording == nil || len(reopened.automationRecording.Points) != len(want) || reopened.automationRecording.Points[1] != want[1] {
		t.Fatalf("checkpoint lost the peak: %+v", reopened.automationRecording)
	}
	r := studioCall(t, reopened.routes(), "/api/automation/recording", studioEdit{Action: "keep", Revision: studioRevision(source), Name: id})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	after, _ := os.ReadFile(s.path)
	p, err := compileStudioSource(s.path, after)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, lane := range p.Automation {
		if lane.Path == "bass.pan" {
			found = true
			if len(lane.Points) != len(want) {
				t.Fatalf("kept lane = %v points, want %v", lane.Points, want)
			}
			for i, wp := range want {
				if lane.Points[i].Tick != wp.Tick || *lane.Points[i].Value.Number != wp.Value {
					t.Fatalf("kept lane point %d = %+v, want %v", i, lane.Points[i], wp)
				}
			}
		}
	}
	if !found {
		t.Fatalf("kept lane missing:\n%s", after)
	}
	r = studioCall(t, reopened.routes(), "/api/undo", studioEdit{Revision: studioRevision(after)})
	if r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	restored, _ := os.ReadFile(s.path)
	if !bytes.Equal(source, restored) {
		t.Fatal("one Undo did not restore exact original source")
	}
}

func cic04AttemptStart(t *testing.T, s *studio, source []byte) int {
	t.Helper()
	revision, err := project.ReadScoreRevision(s.path)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := json.Marshal(map[string]any{"replace": false})
	r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "start", Path: "bass.pan", Revision: studioRevision(source), SourceRevision: revision, Value: v})
	if r.Code == 409 && !strings.Contains(r.Body.String(), "automation-take.json") {
		t.Fatalf("blocked start did not name recovery location: %s", r.Body.String())
	}
	return r.Code
}

// Damaged drafts are distinguished, never overwritten by a new pass, and
// only an explicit archive or discard clears the block.
func TestCIC04DamagedAutomationDraftPreservedUntilResolved(t *testing.T) {
	valid := `{"id":"0123456789abcdef0123456789abcdef","path":"bass.pan","revision":"x","sourceRevision":"y","unit":"","active":false,"end":3840,"epoch":0,"points":[{"tick":0,"value":0},{"tick":240,"value":0.5}]}`
	cases := []struct {
		name     string
		body     []byte // nil means a directory stands in for an unreadable draft
		recovery string
		action   string
	}{
		{"truncated", []byte(valid[:len(valid)/2]), "invalid", "archive-recovery"},
		{"unsupported field", []byte(strings.Replace(valid, `"epoch":0`, `"epoch":0,"future":true`, 1)), "invalid", "archive-recovery"},
		{"invalid ticks", []byte(strings.Replace(valid, `"tick":240`, `"tick":241`, 1)), "invalid", "discard"},
		{"inaccessible", nil, "inaccessible", "archive-recovery"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, source, _ := automationRecordStudio(t)
			// Missing is its own state before any draft exists.
			if state := cic04State(t, s); state.Recording != nil || state.Recovery == nil || state.Recovery.State != "missing" {
				t.Fatalf("before draft: %+v, want missing", state)
			}
			draftPath := s.automationDraftPath()
			if err := os.MkdirAll(filepath.Dir(draftPath), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.body == nil {
				if err := os.Mkdir(draftPath, 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(draftPath, tc.body, 0600); err != nil {
				t.Fatal(err)
			}
			state := cic04State(t, s)
			if state.Recovery == nil || state.Recovery.State != tc.recovery || state.Recovery.Error == "" || !strings.Contains(state.Recovery.Path, "automation-take.json") {
				t.Fatalf("recovery = %+v, want state %q with cause and path", state.Recovery, tc.recovery)
			}
			if state.Recording == nil || state.Recording.State != "damaged" || state.Recording.Recovery != tc.recovery || state.Recording.RecoveryError == "" {
				t.Fatalf("recording projection = %+v, want damaged %q", state.Recording, tc.recovery)
			}
			if code := cic04AttemptStart(t, s, source); code != 409 {
				t.Fatalf("start over damaged draft = %d, want 409", code)
			}
			if tc.body != nil {
				got, err := os.ReadFile(draftPath)
				if err != nil || !bytes.Equal(got, tc.body) {
					t.Fatalf("damaged draft not preserved byte-for-byte: %v %q", err, got)
				}
			} else if info, err := os.Stat(draftPath); err != nil || !info.IsDir() {
				t.Fatalf("inaccessible draft was replaced: %v %v", info, err)
			}
			// Keep must not consume the damaged draft either.
			r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "keep", Revision: studioRevision(source)})
			if r.Code != 409 {
				t.Fatalf("keep over damaged draft = %d, want 409", r.Code)
			}
			r = studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: tc.action, Revision: studioRevision(source)})
			if r.Code != 200 {
				t.Fatalf("%s = %d %s", tc.action, r.Code, r.Body.String())
			}
			if tc.action == "archive-recovery" {
				matches, _ := filepath.Glob(filepath.Join(filepath.Dir(draftPath), "automation-take.damaged-*.json"))
				if len(matches) != 1 {
					t.Fatalf("archived drafts = %v, want one", matches)
				}
				if tc.body != nil {
					got, err := os.ReadFile(matches[0])
					if err != nil || !bytes.Equal(got, tc.body) {
						t.Fatalf("archived draft bytes differ: %v %q", err, got)
					}
				}
				if _, err := os.Stat(draftPath); !os.IsNotExist(err) {
					t.Fatalf("draft still at original path after archive: %v", err)
				}
			} else if _, err := os.Stat(draftPath); !os.IsNotExist(err) {
				t.Fatalf("discarded draft remained: %v", err)
			}
			// Resolution enables a new pass.
			beginAutomation(t, s, "bass.pan", false)
			if s.automationRecording == nil || !s.automationRecording.Active {
				t.Fatal("new pass did not start after recovery resolution")
			}
		})
	}
}
