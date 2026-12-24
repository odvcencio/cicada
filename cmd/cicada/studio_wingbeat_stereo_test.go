package main

import (
	"encoding/binary"
	"math"
	"os"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/kernel/seq"
)

func TestWingbeatStereoComp(t *testing.T) {
	s, source, _ := vocalGainFixture(t)
	pass := func(label string, l, r float32) takejournal.Take {
		id, err := s.takes.BeginTimeline("vox", "session", studioRevision(source), 48000, 2, &takejournal.Timeline{Wingbeat: label, TempoMilli: 120000, EndTick: seq.PPQ})
		if err != nil {
			t.Fatal(err)
		}
		left, right := make([]float32, 24000), make([]float32, 24000)
		for i := range left {
			left[i], right[i] = l, r
		}
		if err = s.takes.Write(id, capture.RecordedBlock{Timing: capture.Block{SampleRate: 48000, Frames: len(left)}}, [][]float32{left, right}); err != nil {
			t.Fatal(err)
		}
		if err = s.takes.Finalize(id, false); err != nil {
			t.Fatal(err)
		}
		if err = s.takes.Publish(id); err != nil {
			t.Fatal(err)
		}
		take, _ := s.takes.Get(id)
		return take
	}
	a, b := pass("first", .25, -.25), pass("second", .5, -.5)
	next, err := s.vocalTakeSource(source, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	cross := 10.
	next, err = s.vocalTakeSource(next, b, &studioRecordingSettings{Start: "480ticks", End: "960ticks", CrossfadeMS: &cross})
	if err != nil {
		t.Fatal(err)
	}
	asset, wav := vocalGainPrint(t, s, next)
	if asset.Channels != 2 || len(wav) != 44+24000*8 {
		t.Fatal(asset)
	}
	for _, at := range []int{500, 11760, 12000, 12239, 20000} {
		l := math.Float32frombits(binary.LittleEndian.Uint32(wav[44+at*8:]))
		r := math.Float32frombits(binary.LittleEndian.Uint32(wav[48+at*8:]))
		if l != -r || l < .25 || l > .5 || at <= 11760 && l != .25 || at >= 12239 && l != .5 || at == 12000 && (l < .374 || l > .376) {
			t.Fatalf("frame %d: %f, %f", at, l, r)
		}
	}
	if raw, err := os.ReadFile(takeRoot(s.path) + "/" + a.Asset.Path); err != nil || len(raw) != len(wav) {
		t.Fatal("missing original", err)
	}
}
