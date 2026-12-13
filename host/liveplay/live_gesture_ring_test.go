package liveplay

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
)

func liveGesturePeak(pcm []byte) float32 {
	var peak float32
	for i := 0; i < len(pcm); i += 4 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(pcm[i:]))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	return peak
}

func TestLiveGestureRingPreservesShortTapsAcrossFamilies(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 3, MaxVoices: 32, BPMMilli: 120000}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceDrums}
	cfg.Track[1] = engine.TrackConfig{Kind: engine.VoicePiano}
	cfg.Track[2] = engine.TrackConfig{Kind: engine.VoiceGraph, Polyphony: 4, Graph: graph.Program{Len: 2, Output: 1, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Gate}, {Op: graph.Gate}}}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{
		Engine:     e,
		SampleRate: 48000,
		BPMMilli:   120000,
		Tracks: []TrackSlots{
			{ID: "drums", Kind: "drums"},
			{ID: "piano", Kind: "piano"},
			{ID: "mpe", Kind: "custom", Pitched: true},
		},
	}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()

	baseTS := time.Now().UnixNano()
	ms2 := int64(2 * time.Millisecond)
	epoch := p.noteEpoch.Load()

	// Enqueue 2 ms taps for drums, piano, and MPE before one Read.
	for i, tc := range []struct {
		id, track string
		note      int
	}{
		{"tap-drum", "drums", 36},
		{"tap-piano", "piano", 60},
		{"tap-mpe", "mpe", 64},
	} {
		ts := baseTS + int64(i)*ms2
		p.gestures.push(ts, epoch, noteInput{ID: tc.id, Track: tc.track, Note: uint8(tc.note), Velocity: 120, On: true, NoteID: uint16(i + 1)})
		p.gestures.push(ts+ms2, epoch, noteInput{ID: tc.id, Track: tc.track, Note: uint8(tc.note), Velocity: 0, On: false, NoteID: uint16(i + 1)})
	}

	var pcm [blockFrames * 8]byte
	var peak float32
	for block := 0; block < 4; block++ {
		if _, err := p.Read(pcm[:]); err != nil {
			t.Fatal(err)
		}
		if v := liveGesturePeak(pcm[:]); v > peak {
			peak = v
		}
	}
	if peak == 0 {
		t.Fatal("2 ms same-block live taps produced silence")
	}
	for _, order := range p.heldOrder {
		if order != 0 {
			t.Fatal("2 ms live tap left a held owner behind")
		}
	}
}

func TestLiveGestureRingPreservesDrumFlamsAndAliasesAndMonoTrills(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 2, MaxVoices: 8, BPMMilli: 120000}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceDrums}
	cfg.Track[1] = engine.TrackConfig{Kind: engine.VoiceGraph, Graph: graph.Program{Len: 1, Output: 0, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Pitch}}}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{
		Engine:     e,
		SampleRate: 48000,
		BPMMilli:   120000,
		Tracks: []TrackSlots{
			{ID: "drums", Kind: "drums"},
			{ID: "lead", Kind: "graph", Pitched: true},
		},
	}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()

	baseTS := time.Now().UnixNano()
	epoch := p.noteEpoch.Load()
	// 5 ms flam + GM drum alias pairs (41/43, 45/47, 48/50, 49/57).
	aliases := [][2]uint8{{41, 43}, {45, 47}, {48, 50}, {49, 57}}
	var offset int64
	var events int
	for _, pair := range aliases {
		p.gestures.push(baseTS+offset, epoch, noteInput{ID: "flam-a", Track: "drums", Note: pair[0], Velocity: 100, On: true})
		p.gestures.push(baseTS+offset+int64(time.Millisecond), epoch, noteInput{ID: "flam-a", Track: "drums", Note: pair[0], On: false})
		offset += int64(5 * time.Millisecond)
		p.gestures.push(baseTS+offset, epoch, noteInput{ID: "flam-b", Track: "drums", Note: pair[1], Velocity: 115, On: true})
		p.gestures.push(baseTS+offset+int64(time.Millisecond), epoch, noteInput{ID: "flam-b", Track: "drums", Note: pair[1], On: false})
		offset += int64(time.Millisecond)
		events += 4
	}
	// Mono cross-pitch trill before final release.
	p.gestures.push(baseTS+offset, epoch, noteInput{ID: "trill-a", Track: "lead", Note: 60, Velocity: 100, On: true})
	p.gestures.push(baseTS+offset+int64(time.Millisecond), epoch, noteInput{ID: "trill-b", Track: "lead", Note: 67, Velocity: 110, On: true})
	events += 2

	if got := p.queuedGestureCount(); got != events {
		t.Fatalf("ring queued %d events, want %d", got, events)
	}
	var pcm [blockFrames * 8]byte
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}
	drained := 0
	for len(p.events) > 0 {
		ev := <-p.events
		if ev.Kind == "note-on" || ev.Kind == "note-off" {
			drained++
		}
	}
	if drained != events {
		t.Fatalf("collapsed events during drain: emitted %d note events, want %d", drained, events)
	}
	// Second held trill note must remain active while release of trill-a keeps trill-b sounding.
	p.gestures.push(baseTS+offset+int64(2*time.Millisecond), epoch, noteInput{ID: "trill-a", Track: "lead", Note: 60, On: false})
	p.queueLiveNotes()
	heldNote := uint8(0)
	for i, order := range p.heldOrder {
		if order != 0 && p.heldNotes[i].Track == "lead" {
			heldNote = p.heldNotes[i].Note
		}
	}
	if heldNote != 67 {
		t.Fatalf("mono cross-pitch trill lost held pitch 67: got %d", heldNote)
	}
}

func TestLiveGestureRingKeepsExpressionAndVibratoIndependentAndZeroAlloc(t *testing.T) {
	pcmBuf := make([]float32, 512)
	for i := range pcmBuf {
		pcmBuf[i] = 0.25
	}
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 4, BPMMilli: 120000, Assets: []engine.AudioAsset{{SampleRate: 48000, Left: pcmBuf}}}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceGraph, Polyphony: 4, Graph: graph.Program{Len: 1, Output: 0, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Pressure}}}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{Engine: e, SampleRate: 48000, BPMMilli: 120000, Tracks: []TrackSlots{{ID: "lead", Kind: "graph", Pitched: true}}}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()

	requireNoForeignPlayerWorkers(t, p)
	epoch := p.noteEpoch.Load()
	p.gestures.push(1, epoch, noteInput{ID: "mpe-1", Track: "lead", Note: 60, Velocity: 100, On: true, NoteID: 5})
	p.queueLiveNotes()

	// Consecutive OpNoteExpression updates on the same block preserve latest controls
	// without allocating, and OpNoteVibrato formats independently from expression state.
	p.gestures.push(2_000_000, epoch, noteInput{ID: "mpe-1", Track: "lead", NoteID: 5, Expression: true, PitchCents: 35, Pressure: 0.72, Timbre: 0.85})
	p.queueLiveNotes()

	var found *noteInput
	for i, order := range p.heldOrder {
		if order != 0 && p.heldNotes[i].ID == "mpe-1" {
			found = &p.heldNotes[i]
			break
		}
	}
	if found == nil || found.PitchCents != 35 || found.Pressure != 0.72 || found.Timbre != 0.85 || found.Vibrato {
		t.Fatalf("unexpected expression state: %+v", found)
	}
	exprCmd := liveExpressionCommand(0, &noteInput{KernelID: 5, PitchCents: 35, Pressure: 0.72, Timbre: 0.85})
	vibCmd := liveExpressionCommand(0, &noteInput{KernelID: 5, Vibrato: true, VibratoDepth: 25, VibratoRate: 6})
	if exprCmd.Op == vibCmd.Op || exprCmd.Index != 5 || vibCmd.Index != 5 {
		t.Fatalf("expression and vibrato commands collided: expr=%+v vib=%+v", exprCmd, vibCmd)
	}

	var out [blockFrames * 8]byte
	on := noteInput{ID: "alloc", Track: "lead", Note: 62, Velocity: 90, On: true, NoteID: 9}
	expr := noteInput{ID: "alloc", Track: "lead", NoteID: 9, Expression: true, PitchCents: 12, Pressure: 0.5, Timbre: 0.5}
	off := noteInput{ID: "alloc", Track: "lead", Note: 62, On: false, NoteID: 9}
	allocs := testing.AllocsPerRun(50, func() {
		p.gestures.push(1_000_000, epoch, on)
		p.gestures.push(2_000_000, epoch, expr)
		p.gestures.push(3_000_000, epoch, off)
		if _, err := p.Read(out[:]); err != nil {
			panic(err)
		}
		for len(p.events) > 0 {
			<-p.events
		}
	})
	if allocs != 0 {
		t.Fatalf("gesture ring steady state allocated %v times", allocs)
	}
}
