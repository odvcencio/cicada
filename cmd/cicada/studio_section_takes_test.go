package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/project"
)

func TestNamedSectionPassesAndCodeCompKeepRawTakes(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	s := newTakeStudio(t, dir)
	part := filepath.Join(dir, "arrangement.cicada")
	write := func(path, source string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write(filepath.Join(dir, "cicada.mod"), "project section-takes\ncicada 2\nentry \"main.cicada\"\nsource \"arrangement.cicada\"\n")
	entry := "cicada 2\ntempo 120\ntrack vox audio {}\ntrack bass acid {}\npattern pulse acid steps=4 { 1 . 5 . }\n"
	write(s.path, entry)
	write(part, "arrange {\n  marker intro { at=@1.1.1 }\n  marker chorus { at=@2.1.1 }\n  marker outro { at=@3.1.1 }\n  place bed bass pulse { at=@1.1.1 length=3bars }\n}\n")
	priorTake := fakeTimelineTake(t, s, 3840, 7680, 192000, .07)
	if err := s.commitTake(priorTake.ID, studioRevision([]byte(entry)), nil); err != nil {
		t.Fatal(err)
	}
	// The existing vocal can be the only placement defining the loop's end.
	// Muting it for capture must keep the clock for that whole section.
	write(part, strings.ReplaceAll(string(read(part)), "  place bed bass pulse { at=@1.1.1 length=3bars }\n", ""))
	original, originalPart := read(s.path), read(part)
	receipt := func() string {
		t.Helper()
		value, err := project.ReadScoreRevision(s.path)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	handler := s.routes()
	request := studioEdit{Action: "record", Track: "vox", Revision: studioRevision(original), SourceRevision: receipt(),
		Recording: &studioRecordingSettings{Section: "chorus", Passes: 3}}
	write(part, string(originalPart)+"// newer marker source\n")
	r := studioCall(t, handler, "/api/takes", request)
	if r.Code != http.StatusConflict || s.captureID != "" {
		t.Fatalf("stale section opened capture: %d %s", r.Code, r.Body.String())
	}
	write(part, string(originalPart))

	s.transport.sampleRate = 48000
	s.transport.audioNull = true
	s.transport.audioOptions.InputEnabled = true
	audio, _ := simulatedCaptureAudio(1024, zeroAudioSource{})
	audio.actual.CaptureChannels = 1
	s.transport.takeInputOpener = func(io.Reader, studioAudioOptions, string, int) (studioAudioDevice, error) { return audio, nil }
	r = studioCall(t, handler, "/api/takes", request)
	if r.Code != http.StatusOK {
		t.Fatalf("record section: %d %s", r.Code, r.Body.String())
	}
	f := &recordingTransportFixture{studio: s, audio: audio, id: s.captureID, recorder: s.captureRecorder,
		countIn: s.captureRecorder.Snapshot().CountInFrames, input: [][]float32{make([]float32, 1024)}, output: [][]float32{make([]float32, 1024), make([]float32, 1024)}}
	listening := s.transport.snapshot().Listening
	if listening == nil || listening.Name != "chorus" || !listening.Loop || listening.StartTick != 3840 || listening.EndTick != 7680 {
		t.Fatalf("wrong loop on a named punch: %+v", listening)
	}
	vocalLoopAdvance(t, f, uint64(f.countIn+3*96000))
	r = studioCall(t, handler, "/api/takes", studioEdit{Action: "stop", Revision: studioRevision(original)})
	if r.Code != http.StatusOK || !bytes.Equal(read(s.path), original) || !bytes.Equal(read(part), originalPart) {
		t.Fatalf("retaining passes changed the existing comp: %d %s", r.Code, r.Body.String())
	}
	takes := s.takes.Takes()
	if len(takes) != 4 {
		t.Fatalf("expected original take and three passes, got %d", len(takes))
	}
	raw := map[string][]byte{priorTake.Asset.Path: read(filepath.Join(dir, priorTake.Asset.Path))}
	for i, take := range takes[1:] {
		loop := take.Timeline.Loop
		if take.Stage != takejournal.Published || loop == nil || loop.Marker != "chorus" || loop.Pass != i+1 || loop.Group != takes[1].ID {
			var order []string
			for _, each := range takes {
				pass, group := 0, ""
				if each.Timeline != nil && each.Timeline.Loop != nil {
					pass, group = each.Timeline.Loop.Pass, each.Timeline.Loop.Group
				}
				order = append(order, fmt.Sprintf("%s created %s pass %d group %s", each.ID, each.Created.Format("15:04:05.000000000"), pass, group))
			}
			t.Fatalf("lost pass identity at position %d: %+v\ntakes in the order returned:\n%s", i+1, take, strings.Join(order, "\n"))
		}
		countIn := uint64(0)
		if i == 0 {
			countIn = uint64(f.countIn)
		}
		raw[take.Asset.Path] = assertLoopTake(t, s, take, countIn, countIn+96000, float32(i+1)/10)
	}

	for i, take := range takes[1:3] {
		start, end := 3840+i*1920, 5760+i*1920
		r = studioCall(t, handler, "/api/takes", studioEdit{Action: "comp", TakeID: take.ID, Revision: studioRevision(read(s.path)), SourceRevision: receipt(), Recording: &studioRecordingSettings{
			Start: fmt.Sprintf("%dticks", start), End: fmt.Sprintf("%dticks", end),
		}})
		if r.Code != http.StatusOK {
			t.Fatalf("comp pass %d: %d %s", i+1, r.Code, r.Body.String())
		}
	}
	before, beforePart := read(s.path), read(part)
	comps, err := vocalComps(before)
	if err != nil || len(comps) != 1 || len(comps[0].Segments) != 2 {
		t.Fatalf("comping did not save two phrases: %+v %v", comps, err)
	}
	oldPin, oldPCM := vocalGainPrint(t, s, before)
	code := comps[0]
	code.Segments[0].End = 5280
	code.Segments[1].Start = 5280
	code.Segments[1].Take = takes[3].ID
	code.Segments[1].GainDB = -6
	crossfade := 20.0
	code.Segments[1].CrossfadeMS = &crossfade
	writeCode := func(comp vocalComp) *studioEdit {
		t.Helper()
		data, err := json.Marshal(comp)
		if err != nil {
			t.Fatal(err)
		}
		var prior string
		for _, line := range strings.Split(string(before), "\n") {
			if strings.HasPrefix(line, vocalCompPrefix) {
				prior = line
			}
		}
		return &studioEdit{File: "main.cicada", Revision: studioRevision(before), SourceRevision: receipt(), Source: strings.Replace(string(before), prior, vocalCompPrefix+string(data), 1)}
	}

	// Missing PCM refuses the Code save while the old pinned comp can still play.
	missing := filepath.Join(dir, takes[3].Asset.Path)
	if err := os.Rename(missing, missing+".held"); err != nil {
		t.Fatal(err)
	}
	r = studioCall(t, handler, "/api/files", writeCode(code))
	if err := os.Rename(missing+".held", missing); err != nil {
		t.Fatal(err)
	}
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), takes[3].ID) ||
		!bytes.Equal(read(s.path), before) || !bytes.Equal(read(part), beforePart) {
		t.Fatalf("missing take published a draft: %d %s", r.Code, r.Body.String())
	}
	overlap := code
	overlap.Segments = append([]vocalSegment(nil), code.Segments...)
	overlap.Segments[1].Start--
	r = studioCall(t, handler, "/api/files", writeCode(overlap))
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), "overlaps") || !bytes.Equal(read(s.path), before) {
		t.Fatalf("overlapping phrases published a draft: %d %s", r.Code, r.Body.String())
	}
	r = studioCall(t, handler, "/api/files", writeCode(code))
	if r.Code != http.StatusOK {
		t.Fatalf("Code save: %d %s", r.Code, r.Body.String())
	}
	after, afterPart := read(s.path), read(part)
	pin, pcm := vocalGainPrint(t, s, after)
	saved, err := vocalComps(after)
	if err != nil || pin.Name == oldPin.Name || saved[0].Asset != pin.Name || saved[0].Segments[1].Take != takes[3].ID ||
		saved[0].Segments[1].Start != 5280 || math.Abs(float64(vocalGainSample(pcm, 60000))-.3*math.Pow(10, -.3)) > 1e-6 {
		t.Fatalf("Code recipe did not reach playback audio: %+v %v", saved, err)
	}
	for _, step := range []struct {
		action string
		main   []byte
		arr    []byte
	}{{"undo", before, beforePart}, {"redo", after, afterPart}} {
		r = studioCall(t, handler, "/api/"+step.action, studioEdit{Revision: studioRevision(read(s.path)), SourceRevision: receipt()})
		if r.Code != http.StatusOK || !bytes.Equal(read(s.path), step.main) || !bytes.Equal(read(part), step.arr) {
			t.Fatalf("%s did not restore the recipe and pin: %d %s", step.action, r.Code, r.Body.String())
		}
	}
	raw[oldPin.Path] = oldPCM
	for path, original := range raw {
		if !bytes.Equal(read(filepath.Join(dir, path)), original) {
			t.Fatalf("comp edits changed retained PCM %s", path)
		}
	}
	if err := s.shutdown(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newStudio(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.shutdown()
	if err := reopened.openTakes(); err != nil {
		t.Fatal(err)
	}
	for _, take := range takes[1:] {
		restored, err := reopened.takes.Get(take.ID)
		if err != nil || restored.Timeline == nil || restored.Timeline.Loop == nil || *restored.Timeline.Loop != *take.Timeline.Loop {
			t.Fatalf("take group lost after reopening: %+v %v", restored, err)
		}
	}
}
