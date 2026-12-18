package vocalstudio

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

func TestVocoderChangesValidation(t *testing.T) {
	s := voiceFixture()
	v := vocoder.Default()
	c := &s.Cues[0]
	c.Vocoder = &v
	c.VocoderChanges = []VocoderChange{{Frame: 1, Patch: v}, {Frame: 2, Patch: v}}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(bytes.NewReader(raw))
	if err != nil || len(got.Cues[0].VocoderChanges) != 2 || got.Cues[0].VocoderChanges[1] != c.VocoderChanges[1] {
		t.Fatalf("round trip: %v", err)
	}
	for _, bad := range []struct{ from, to string }{
		{`"frame":1`, `"frame":0`}, {`"frame":1`, `"frame":-1`},
		{`"frame":2`, `"frame":1`}, {`"frame":2`, `"frame":999999999`},
		{`"frame":2`, `"frame":1.5`}, {`"frame":2`, `"frames":2`},
		{`"root":48`, `"root":85`}, {`"patch":`, `"unknown":`},
	} {
		input := strings.Replace(string(raw), bad.from, bad.to, 1)
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted %s", bad.to)
		}
	}
	remaining := (s.Duration - c.At) * 48
	c.VocoderChanges = []VocoderChange{{Frame: remaining - 1, Patch: v}}
	if err := format.Session(s).Validate(); err != nil {
		t.Fatal(err)
	}
	c.VocoderChanges[0].Frame = remaining
	if err := format.Session(s).Validate(); err == nil {
		t.Fatal("accepted frame at the end of the mix")
	}
	c.VocoderChanges[0].Frame = 1
	c.Vocoder = nil
	if err := format.Session(s).Validate(); err == nil {
		t.Fatal("accepted changes without a base vocoder")
	}
	c.Vocoder = &v
	c.VocoderChanges = make([]VocoderChange, 4095)
	for i := range c.VocoderChanges {
		c.VocoderChanges[i] = VocoderChange{Frame: i + 1, Patch: v}
	}
	if err := format.Session(s).Validate(); err != nil {
		t.Fatal(err)
	}
	c.VocoderChanges = append(c.VocoderChanges, VocoderChange{Frame: 4096, Patch: v})
	if err := format.Session(s).Validate(); err == nil {
		t.Fatal("accepted more than 4095 changes")
	}
}

func TestVocoderChangesAtPreparedFrames(t *testing.T) {
	a, err := recording.DecodeWAV(tone(330))
	if err != nil {
		t.Fatal(err)
	}
	base := vocoder.Default()
	base.Mix, base.Release = 0, 10
	wet := base
	wet.Mix, wet.Release, wet.Root = 100, 180, 60
	last := wet
	last.Root, last.Wave = 55, 1
	c := Cue{Start: 20, End: 160, Length: 120, Vocoder: &base}
	const pitch = 180
	src, err := prepare(t.Context(), a, c, pitch)
	if err != nil {
		t.Fatal(err)
	}
	step := float64(a.Rate) / rate * detmath.Exp2(float64(pitch)/1200)
	speech := int(float64(len(src)) / step)
	c.VocoderChanges = []VocoderChange{{Frame: 1100, Patch: wet}, {Frame: speech + 100, Patch: last}}
	m := mixer{pcm: make([][2]float32, rate)}
	got, err := m.vocode(t.Context(), src, a.Rate, c, pitch)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != speech+4*wet.Release*(rate/1000) {
		t.Fatalf("release tail length %d, speech %d", len(got), speech)
	}
	// Use the same source sampling as the renderer, with an independently
	// controlled processor that is never reinitialized at a change.
	var p vocoder.Processor
	p.Init(rate, base)
	var tail float32
	for i, sample := range got {
		for _, change := range c.VocoderChanges {
			if i == change.Frame {
				p.Configure(change.Patch)
			}
		}
		var input float32
		if i < speech {
			input = interpolate(src, float64(i)*step)
		}
		if want := p.Tick(input); sample != want {
			t.Fatalf("frame %d: got %g, want %g", i, sample, want)
		}
		if i >= speech {
			tail += sample * sample
		}
	}
	if tail < .00001 {
		t.Fatalf("missing release tail: %g", tail)
	}
}

func TestVocoderChangesEnableDryCue(t *testing.T) {
	s := voiceFixture()
	s.Room = 0
	s.Bank["fans"] = s.Bank["fans"][:1]
	base := vocoder.Default()
	base.Mix = 0
	wet := base
	wet.Mix = 100
	s.Cues = []Cue{{Voice: "fans", Gain: -24, Vocoder: &base}}
	render := func() []byte {
		var out bytes.Buffer
		if err := s.Render(t.Context(), func(string) ([]byte, error) { return tone(440), nil }, &out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	dry := render()
	s.Cues[0].VocoderChanges = []VocoderChange{{Frame: 2000, Patch: wet}}
	early := render()
	s.Cues[0].VocoderChanges[0].Frame = 4000
	late := render()
	if bytes.Equal(dry, early) || bytes.Equal(early, late) || !bytes.Equal(late, render()) {
		t.Fatal("expected deterministic, audible automation")
	}
	// The mixer applies a 144-frame fade at the start, and the master
	// guard is inactive at this gain. Both versions have the same prefix.
	if !bytes.Equal(early[:44+6*2000], late[:44+6*2000]) {
		t.Fatal("automation affected audio before its frame")
	}
}
