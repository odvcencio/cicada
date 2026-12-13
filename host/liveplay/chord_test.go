package liveplay

import (
	"encoding/binary"
	"math"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"testing"
)

func TestPolyLiveNotesUseOwnedKernelCommands(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 4}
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
	for _, note := range []int{60, 64} {
		if err := p.Note("keys", note, 100, true); err != nil {
			t.Fatal(err)
		}
	}
	var pcm [blockFrames * 8]byte
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}
	ids := map[uint16]bool{}
	for i, order := range p.heldOrder {
		if order != 0 && p.heldNotes[i].KernelID != 0 {
			ids[p.heldNotes[i].KernelID] = true
		}
	}
	if len(ids) != 2 {
		t.Fatalf("poly notes collapsed: held identities=%v", ids)
	}
	hasAudio := false
	for i := 0; i < len(pcm); i += 4 {
		if math.Float32frombits(binary.LittleEndian.Uint32(pcm[i:])) != 0 {
			hasAudio = true
			break
		}
	}
	if !hasAudio {
		t.Fatal("poly chord produced silence")
	}
	for _, note := range []int{60, 64} {
		if err := p.Note("keys", note, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Read(pcm[:]); err != nil {
		t.Fatal(err)
	}
}
