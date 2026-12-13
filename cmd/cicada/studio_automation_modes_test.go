package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"testing"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/project"
)

func modeAdvanceSteps(t *testing.T, player *liveplay.Player, steps int) {
	t.Helper()
	for i := 0; i < steps; i++ {
		if _, err := io.CopyN(io.Discard, player, int64(liveSampleRate/8*8)); err != nil {
			t.Fatal(err)
		}
	}
}

func modeStartAutomation(t *testing.T, s *studio, path, mode string, compress, replace bool) string {
	t.Helper()
	source, _ := os.ReadFile(s.path)
	revision, err := project.ReadScoreRevision(s.path)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := json.Marshal(map[string]any{"replace": replace, "mode": mode, "compress": compress})
	r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "start", Path: path, Revision: studioRevision(source), SourceRevision: revision, Value: value})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if s.automationRecording == nil {
		t.Fatal("no recording started")
	}
	return s.automationRecording.ID
}

func modeRecordingCall(t *testing.T, s *studio, action, id string, value any) int {
	t.Helper()
	source, _ := os.ReadFile(s.path)
	var raw json.RawMessage
	if value != nil {
		b, _ := json.Marshal(value)
		raw = b
	}
	r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: action, Revision: studioRevision(source), Name: id, Value: raw})
	return r.Code
}

func modeValue(t *testing.T, s *studio, id string, number float64) {
	t.Helper()
	source, _ := os.ReadFile(s.path)
	value, _ := json.Marshal(map[string]any{"number": number})
	r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "value", Revision: studioRevision(source), Name: id, Value: value})
	if r.Code != 200 {
		t.Fatalf("value %v: %d %s", number, r.Code, r.Body.String())
	}
}

func modeLane(t *testing.T, s *studio, path string) []project.AutomationPoint {
	t.Helper()
	after, _ := os.ReadFile(s.path)
	p, err := compileStudioSource(s.path, after)
	if err != nil {
		t.Fatal(err)
	}
	for _, lane := range p.Automation {
		if lane.Path == path {
			return lane.Points
		}
	}
	return nil
}

func TestTouchModePunchInWithoutReplaceAndBoundaryReturn(t *testing.T) {
	s, source, player := automationRecordStudio(t)
	id := modeStartAutomation(t, s, "bass.cutoff", "touch", false, false)
	if len(s.automationRecording.Points) != 0 {
		t.Fatal("touch armed with pre-seeded points")
	}
	modeAdvanceSteps(t, player, 4)
	if code := modeRecordingCall(t, s, "touch-start", id, map[string]any{"number": 800}); code != 200 {
		t.Fatal("touch-start", code)
	}
	if !s.automationRecording.Touched {
		t.Fatal("touch-start did not set touched")
	}
	modeValue(t, s, id, 800)
	modeAdvanceSteps(t, player, 4)
	modeValue(t, s, id, 1200)
	if code := modeRecordingCall(t, s, "touch-end", id, map[string]any{"number": 1200}); code != 200 {
		t.Fatal("touch-end", code)
	}
	if s.automationRecording.Touched {
		t.Fatal("touch-end did not clear touched")
	}
	if code := modeRecordingCall(t, s, "keep", id, nil); code != 200 {
		t.Fatal("keep", code)
	}
	points := modeLane(t, s, "bass.cutoff")
	if len(points) < 3 || points[0].Tick != 0 || points[0].Value.Number == nil || *points[0].Value.Number != 400 {
		t.Fatalf("pre-touch curve not preserved: %+v", points)
	}
	found1200 := false
	for _, pt := range points {
		if pt.Value.Number != nil && math.Abs(*pt.Value.Number-1200) < 1 {
			found1200 = true
		}
	}
	if !found1200 {
		t.Fatalf("punched value missing: %+v", points)
	}
	// Boundary return: a point after the gesture sits on the original
	// 400Hz -> 1600Hz curve before the final 1600Hz point.
	if len(points) < 4 {
		t.Fatalf("no boundary return point: %+v", points)
	}
	after, _ := os.ReadFile(s.path)
	if r := studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(after)}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	restored, _ := os.ReadFile(s.path)
	if !bytes.Equal(source, restored) {
		t.Fatal("one Undo did not restore original after touch keep")
	}
}

func TestLatchModeHoldUntilKeep(t *testing.T) {
	s, _, player := automationRecordStudio(t)
	id := modeStartAutomation(t, s, "bass.cutoff", "latch", false, false)
	modeAdvanceSteps(t, player, 2)
	if code := modeRecordingCall(t, s, "touch-start", id, map[string]any{"number": 500}); code != 200 {
		t.Fatal("touch-start", code)
	}
	modeValue(t, s, id, 500)
	modeAdvanceSteps(t, player, 4)
	modeValue(t, s, id, 900)
	lastTick := s.automationRecording.Points[len(s.automationRecording.Points)-1].Tick
	if code := modeRecordingCall(t, s, "touch-end", id, map[string]any{"number": 900}); code != 200 {
		t.Fatal("touch-end", code)
	}
	modeAdvanceSteps(t, player, 4)
	if code := modeRecordingCall(t, s, "keep", id, nil); code != 200 {
		t.Fatal("keep", code)
	}
	held := false
	for _, pt := range modeLane(t, s, "bass.cutoff") {
		if pt.Tick > lastTick && pt.Value.Number != nil && math.Abs(*pt.Value.Number-900) < 1 {
			held = true
		}
	}
	if !held {
		t.Fatalf("latch hold point missing after last value tick %d: %+v", lastTick, modeLane(t, s, "bass.cutoff"))
	}
}

func TestTrimModeAdditiveDeltaAndClamp(t *testing.T) {
	s, _, player := automationRecordStudio(t)
	id := modeStartAutomation(t, s, "bass.cutoff", "trim", false, false)
	modeAdvanceSteps(t, player, 4)
	if code := modeRecordingCall(t, s, "touch-start", id, map[string]any{"number": 400}); code != 200 {
		t.Fatal("touch-start", code)
	}
	modeValue(t, s, id, 600) // delta +200
	tick := s.automationRecording.Points[len(s.automationRecording.Points)-1].Tick
	orig, _ := os.ReadFile(s.path)
	p, err := compileStudioSource(s.path, orig)
	if err != nil {
		t.Fatal(err)
	}
	var base []project.AutomationPoint
	for _, lane := range p.Automation {
		if lane.Path == "bass.cutoff" {
			base = append(base, lane.Points...)
		}
	}
	baseVal, ok := project.AutomationValue(p, project.AutomationLane{Path: "bass.cutoff", Points: base}, tick)
	if !ok {
		t.Fatal("no base value")
	}
	if code := modeRecordingCall(t, s, "touch-end", id, nil); code != 200 {
		t.Fatal("touch-end", code)
	}
	if code := modeRecordingCall(t, s, "keep", id, nil); code != 200 {
		t.Fatal("keep", code)
	}
	found := false
	for _, pt := range modeLane(t, s, "bass.cutoff") {
		if pt.Tick == tick && pt.Value.Number != nil && math.Abs(*pt.Value.Number-(baseVal+200)) < 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("trim delta not added at tick %d (base %v): %+v", tick, baseVal, modeLane(t, s, "bass.cutoff"))
	}
	// Clamp: the merge itself clamps base+delta to the parameter range.
	resolved, err := project.ResolveParameterPath(p, "bass.cutoff")
	if err != nil {
		t.Fatal(err)
	}
	huge := resolved.Descriptor.Max
	merged := project.MergeAutomationWindow(p, "bass.cutoff", base, "trim", 0, 3840, []project.AutomationPoint{{Tick: 960, Value: project.SceneValue{Unit: "unit", Number: &huge}, Shape: "linear"}})
	for _, pt := range merged {
		if pt.Value.Number != nil && *pt.Value.Number > resolved.Descriptor.Max {
			t.Fatalf("trim exceeded max: %+v", merged)
		}
	}
}

func TestDenseSweepCompressSingleUndo(t *testing.T) {
	s, source, player := automationRecordStudio(t)
	id := modeStartAutomation(t, s, "bass.cutoff", "write", true, true)
	for i := 0; i <= 16; i++ {
		modeAdvanceSteps(t, player, 1)
		u := float64(i) / 16
		smooth := u * u * (3 - 2*u)
		modeValue(t, s, id, 400+1200*smooth)
	}
	recorded := len(s.automationRecording.Points)
	if code := modeRecordingCall(t, s, "keep", id, nil); code != 200 {
		t.Fatal("keep", code)
	}
	points := modeLane(t, s, "bass.cutoff")
	if len(points) >= recorded {
		t.Fatalf("dense sweep not compressed: %d recorded, %d kept (%+v)", recorded, len(points), points)
	}
	after, _ := os.ReadFile(s.path)
	if r := studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(after)}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	restored, _ := os.ReadFile(s.path)
	if !bytes.Equal(source, restored) {
		t.Fatal("one Undo did not restore after compressed keep")
	}
}

func TestAutomationSpliceEndpointSingleUndo(t *testing.T) {
	s, source, _ := automationRecordStudio(t)
	splice, _ := json.Marshal(map[string]any{
		"startAt": "@2.1.1", "endAt": "@3.1.1", "replace": false,
		"points": []map[string]any{
			{"at": "@2.1.1", "value": "900Hz", "shape": "linear"},
			{"at": "@3.1.1", "value": "1200Hz", "shape": "linear"},
		},
	})
	r := studioCall(t, s.routes(), "/api/automation", studioEdit{Revision: studioRevision(source), Action: "automation-splice", Path: "bass.cutoff", Value: splice})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	points := modeLane(t, s, "bass.cutoff")
	var vals []float64
	for _, pt := range points {
		if pt.Value.Number != nil {
			vals = append(vals, *pt.Value.Number)
		}
	}
	want := []float64{400, 900, 1200, 1600}
	if len(vals) != len(want) {
		t.Fatalf("splice values %v, want %v (%+v)", vals, want, points)
	}
	for i := range want {
		if vals[i] != want[i] {
			t.Fatalf("splice values %v, want %v", vals, want)
		}
	}
	after, _ := os.ReadFile(s.path)
	// Unknown operations still refuse with the established message.
	bad := studioCall(t, s.routes(), "/api/automation", studioEdit{Revision: studioRevision(after), Action: "bogus", Path: "bass.cutoff"})
	if bad.Code != 400 || !bytes.Contains(bad.Body.Bytes(), []byte("choose an automation operation")) {
		t.Fatalf("unknown action: %d %s", bad.Code, bad.Body.String())
	}
	if r := studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(after)}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	restored, _ := os.ReadFile(s.path)
	if !bytes.Equal(source, restored) {
		t.Fatal("one Undo did not restore after splice")
	}
}
