//go:build !tinygo

package engine

import (
	"testing"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/sample"
)

func TestRecordedSectionVoices(t *testing.T) {
	pcm := make([]float32, 512)
	for i := range pcm {
		pcm[i] = float32(i%32-16) / 128
	}
	p := PackFactory{Players: 16, Config: sample.DefaultInstrumentConfig(), Zones: []sample.Zone{{
		Region: sample.Region{Left: pcm, SampleRate: 48000, RootKey: 60, End: len(pcm), Loop: true, LoopEnd: len(pcm)},
		KeyLow: 48, KeyHigh: 72, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Gain: 1}}}
	p.Config.Voices = 32
	raw, err := p.NewStereoVoice(48000)
	if err != nil {
		t.Fatal(err)
	}
	v := raw.(*packVoice)
	a, b := graph.Cohort{NoteID: 1, Generation: 3}, graph.Cohort{NoteID: 2, Generation: 3}
	play := func() [2048][2]float32 {
		v.Reset()
		if err := v.noteOnCohort(60, 92, a, expression.Sustain); err != nil {
			t.Fatal(err)
		}
		if n := v.instrument.ActiveVoices(); n != 16 {
			t.Fatalf("got %d sounding players", n)
		}
		if err := v.setCohortExpression(a, expression.Params{Set: true, Timbre: .5, Pressure: .75, PitchCents: 21}); err != nil {
			t.Fatal(err)
		}
		var buf [2048][2]float32
		stereo := false
		for i := range buf {
			buf[i][0], buf[i][1] = v.NextStereo()
			stereo = stereo || buf[i][0] != buf[i][1]
		}
		if !stereo {
			t.Fatal("all players collapsed into mono")
		}
		if err := v.noteOnCohort(62, 88, b, expression.Legato); err != nil {
			t.Fatal(err)
		}
		v.releaseCohort(a)
		count := 0
		for _, note := range v.notes {
			if note.handle.ID != 0 {
				count++
				if note.owner != b {
					t.Fatal("stale handle")
				}
			}
		}
		if count != 16 {
			t.Fatalf("late release left %d players", count)
		}
		v.releaseCohort(b)
		return buf
	}
	if play() != play() {
		t.Fatal("reset did not reproduce the section")
	}
	if n := testing.AllocsPerRun(10, func() { play() }); n != 0 {
		t.Fatalf("%v allocations", n)
	}
	for _, players := range []int{-1, 17, 33} {
		p.Players = players
		if _, err := p.NewStereoVoice(48000); err == nil {
			t.Fatalf("allowed %d players", players)
		}
	}
}
