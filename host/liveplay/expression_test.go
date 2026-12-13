package liveplay

import (
	"fmt"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
)

func TestSamplerLiveAdmissionAndExpression(t *testing.T) {
	pcm := make([]float32, 512)
	for i := range pcm {
		pcm[i] = .1
	}
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 2, BPMMilli: 120000, Assets: []engine.AudioAsset{{SampleRate: 48000, Left: pcm}}}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceSample, Sample: &engine.SamplerConfig{RootKey: 60, Voices: 2, Loop: true}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{Engine: e, SampleRate: 48000, BPMMilli: 120000, Tracks: []TrackSlots{{ID: "sample", Kind: "sampler", Pitched: true}}}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	if err := p.NoteOwnerID("sample", 127, 100, true, "bad", 1); err == nil {
		t.Fatal("out-of-range live note accepted")
	}
	if err := p.NoteOwnerID("sample", 60, 100, true, "good", 2); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteExpressionOwner("sample", 2, "good", 9600, .8, .5); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteExpressionOwner("sample", 2, "good", 0, .8, .8); err == nil {
		t.Fatal("unsupported timbre accepted")
	}
	if err := p.BindNoteGroupOwner("sample", 2, "good", "channel"); err != nil {
		t.Fatal(err)
	}
	if err := p.GroupExpressionOwner("sample", "channel", -400, .4, .5); err != nil {
		t.Fatal(err)
	}
	var audio [blockFrames * 8]byte
	if _, err := p.Read(audio[:]); err != nil {
		t.Fatal(err)
	}
	if !p.current.Engine.LiveGroupActive(0, 1) {
		t.Fatal("playable live note was not submitted")
	}
}

func TestLiveIdentityNamespacesAndBurstReduction(t *testing.T) {
	for _, voices := range []int{4, 8} {
		cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: voices, BPMMilli: 120000}
		cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceGraph, Polyphony: 4, Graph: graph.Program{Len: 1, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Pressure}}}}
		if voices == 8 {
			cfg.Track[0].Kind = engine.VoiceGraphPoly
			cfg.Track[0].Polyphony = 0
		}
		e, err := engine.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		p, err := New(Score{Engine: e, SampleRate: 48000, BPMMilli: 120000, Tracks: []TrackSlots{{ID: "voice", Kind: "custom", Pitched: true}}}, 48000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		defer p.Close()
		var pcm [blockFrames * 8]byte
		read := func() {
			t.Helper()
			if _, err := p.Read(pcm[:]); err != nil {
				t.Fatal(err)
			}
		}
		for _, owner := range []string{"window-a", "window-b"} {
			if err := p.NoteOwnerID("voice", 60, 100, true, owner, 7); err != nil {
				t.Fatal(err)
			}
		}
		p.NoteExpressionOwner("voice", 7, "window-a", 25, .2, .5)
		p.NoteExpressionOwner("voice", 7, "window-b", -100, .8, .5)
		p.NoteExpressionOwner("voice", 7, "foreign-window", 9600, 1, 1)
		read()
		var idA, idB uint16
		var pA, pB float32
		heldCount := 0
		for i, order := range p.heldOrder {
			if order == 0 {
				continue
			}
			heldCount++
			switch p.heldNotes[i].ID {
			case "window-a":
				idA, pA = p.heldNotes[i].KernelID, p.heldNotes[i].Pressure
			case "window-b":
				idB, pB = p.heldNotes[i].KernelID, p.heldNotes[i].Pressure
			}
		}
		if heldCount != 2 || idA == 0 || idB == 0 || idA == idB {
			t.Fatal("clients shared kernel identity", heldCount, idA, idB)
		}
		if pA != .2 || pB != .8 {
			t.Fatal("controllers crossed session namespaces", pA, pB)
		}
		for range 128 {
			if err := p.NoteExpressionOwner("voice", 7, "window-a", 50, .9, .5); err != nil {
				t.Fatal(err)
			}
		}
		p.NoteOwnerID("voice", 60, 0, false, "window-a", 7)
		read()
		activeAfterRelease := 0
		for _, order := range p.heldOrder {
			if order != 0 {
				activeAfterRelease++
			}
		}
		if activeAfterRelease != 1 {
			t.Fatalf("burst release affected unrelated owner: active=%d", activeAfterRelease)
		}
		p.NoteOwnerID("voice", 60, 0, false, "window-b", 7)
		read()
		// Maximum held ownership remains bounded even when all voices are stolen.
		for i := range 128 {
			owner := fmt.Sprintf("held-%d", i)
			if err := p.NoteOwnerID("voice", 60, 100, true, owner, uint16(i+1)); err != nil {
				t.Fatal(err)
			}
			if err := p.NoteExpressionOwner("voice", uint16(i+1), owner, 0, .3, .5); err != nil {
				t.Fatal(err)
			}
		}
		read()
		for i := range 128 {
			if err := p.NoteOwnerID("voice", 60, 0, false, fmt.Sprintf("held-%d", i), uint16(i+1)); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 128 {
			if err := p.NoteOwnerID("voice", 64, 100, true, fmt.Sprintf("new-%d", i), uint16(i+1)); err != nil {
				t.Fatal(err)
			}
		}
		read()
		heldCount = 0
		for _, order := range p.heldOrder {
			if order != 0 {
				heldCount++
			}
		}
		if heldCount != 128 || p.fault != nil {
			t.Fatal("full ownership turnover was not retained", heldCount, p.fault)
		}
		for i := range 128 {
			p.NoteOwnerID("voice", 64, 0, false, fmt.Sprintf("new-%d", i), uint16(i+1))
		}
		read()
	}
}

func TestPolyLiveExpressionAcceptsOwnedControllers(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 4, BPMMilli: 120000}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceGraph, Polyphony: 4, Graph: graph.Program{Len: 2, Output: 1, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Pitch}, {Op: graph.Sine, A: 0}}}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{Engine: e, SampleRate: 48000, BPMMilli: 120000, Tracks: []TrackSlots{{ID: "keys", Kind: "custom", Pitched: true}}}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	if err := p.NoteWithID("keys", 60, 100, true, 7); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteExpression("keys", 7, 25, .5, .75); err != nil {
		t.Fatal(err)
	}
	var pcm [blockFrames * 8]byte
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}

}

func TestLiveExpressionQueuesIdentityAndFullResolution(t *testing.T) {
	p, err := New(noteScore(t), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	if err := p.NoteWithID("bass", 60, 100, true, 42); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteExpression("bass", 42, 25.125, .500001, .75); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteWithID("bass", 60, 0, false, 42); err != nil {
		t.Fatal(err)
	}
	if got := p.queuedGestureCount(); got != 3 {
		t.Fatalf("live input lost queued events: got %d, want 3", got)
	}
	var pcm [blockFrames * 8]byte
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}
	if p.fault != nil {
		t.Fatal(p.fault)
	}
}

func TestLiveExpressionValidationAndAllocationFreeDrain(t *testing.T) {
	p, err := New(noteScore(t), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	for _, invalid := range []struct {
		track                   string
		id                      uint16
		cents, pressure, timbre float32
	}{
		{"bass", 0, 0, 0, .5}, {"bass", 65535, 0, 0, .5},
		{"missing", 1, 0, 0, .5}, {"drums", 1, 0, 0, .5},
		{"bass", 1, 9601, 0, .5}, {"bass", 1, -9601, 0, .5},
		{"bass", 1, 0, -1, .5}, {"bass", 1, 0, 1.1, .5},
		{"bass", 1, 0, 0, -1}, {"bass", 1, 0, 0, 1.1},
		{"bass", 1, float32(math.NaN()), 0, .5}, {"bass", 1, 0, float32(math.Inf(1)), .5},
	} {
		if err := p.NoteExpression(invalid.track, invalid.id, invalid.cents, invalid.pressure, invalid.timbre); err == nil {
			t.Fatalf("accepted invalid expression %+v", invalid)
		}
	}
	input := noteInput{Track: "bass", NoteID: 1, Expression: true, PitchCents: 23.125, Pressure: .5, Timbre: .75}
	var left, right [blockFrames]float32
	requireNoForeignPlayerWorkers(t, p)
	allocs := testing.AllocsPerRun(100, func() {
		p.gestures.push(1, p.noteEpoch.Load(), input)
		p.queueLiveNotes()
		p.current.Engine.Render(left[:], right[:])
	})
	if allocs != 0 {
		t.Fatalf("expression drain/render allocated %g objects", allocs)
	}
}

func TestLiveExpressionReachesCustomGraphInstrument(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 1, BPMMilli: 120000}
	cfg.Track[0].Kind = engine.VoiceGraph
	cfg.Track[0].Graph = graph.Program{Len: 1, Output: 0, Nodes: [graph.MaxNodes]graph.Node{{Op: graph.Pressure}}}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{Engine: e, SampleRate: 48000, BPMMilli: 120000, Tracks: []TrackSlots{{ID: "lead", Kind: "custom", Pitched: true}}}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	if err := p.NoteWithID("lead", 60, 100, true, 7); err != nil {
		t.Fatal(err)
	}
	if err := p.NoteExpression("lead", 7, 0, .5, .75); err != nil {
		t.Fatal(err)
	}
	var pcm [blockFrames * 8]byte
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}
	var sounded bool
	for _, sample := range pcm {
		sounded = sounded || sample != 0
	}
	if !sounded {
		t.Fatal("custom graph did not receive live pressure")
	}
}
