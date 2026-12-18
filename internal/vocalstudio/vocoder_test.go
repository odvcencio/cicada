package vocalstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

func TestVocoderSession(t *testing.T) {
	s := voiceFixture()
	c := &s.Cues[0]
	marshal := func() []byte {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if bytes.Contains(marshal(), []byte("vocoder")) {
		t.Fatal("an untouched cue must not acquire a vocoder")
	}
	for _, p := range format.VocoderPresets {
		c.Vocoder = &p.Settings
		got, err := Parse(bytes.NewReader(marshal()))
		if err != nil || got.Cues[0].Vocoder == nil || *got.Cues[0].Vocoder != p.Settings {
			t.Fatalf("%s failed round trip: %v", p.Name, err)
		}
	}
	v := vocoder.Settings{Root: 48, Chord: 3, Wave: 2, Mix: 100, Attack: 5, Release: 65, Brightness: 50, Clarity: 45}
	c.Vocoder = &v
	raw := marshal()
	for _, bad := range [][2]string{
		{`"root":48`, `"root":85`}, {`"chord":3`, `"chord":7`}, {`"wave":2`, `"wave":4`},
		{`"mix":100`, `"mix":-1`}, {`"attack":5`, `"attack":0`}, {`"release":65`, `"release":601`},
		{`"brightness":50`, `"brightness":101`}, {`"clarity":45`, `"clarity":-1`}, {`"mix":100`, `"wet":100`},
	} {
		in := strings.Replace(string(raw), bad[0], bad[1], 1)
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("accepted %s", bad[1])
		}
	}
}

func TestVocoderCueMix(t *testing.T) {
	s := voiceFixture()
	s.Room = 0
	s.Bank["fans"] = s.Bank["fans"][:1]
	// Leave headroom so the shared master peak guard does not rescale cue 1.
	s.Cues = []Cue{{Voice: "fans", At: 25}, {Voice: "fans", At: 470, Gain: -6}}
	render := func() []byte {
		var out bytes.Buffer
		err := s.Render(t.Context(), func(string) ([]byte, error) { return tone(440), nil }, &out)
		if err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	dry := render()
	v := vocoder.Default()
	s.Cues[1].Vocoder = &v
	v.Mix = 0
	if !bytes.Equal(dry, render()) {
		t.Fatal("bypass changed the dry recording")
	}
	v.Mix = 100
	wet := render()
	if bytes.Equal(dry, wet) || !bytes.Equal(wet, render()) {
		t.Fatal("expected reproducible wet output distinct from dry")
	}
	const onset = 470 * 48
	if !bytes.Equal(dry[:44+6*onset], wet[:44+6*onset]) {
		t.Fatal("effect leaked into an earlier dry cue")
	}
	audio, err := recording.DecodeWAV(wet)
	if err != nil {
		t.Fatal(err)
	}
	var body, tail float64
	for i, x := range audio.PCM[onset:] {
		if i < 200*48 {
			body += math.Abs(float64(x))
		} else {
			tail += math.Abs(float64(x))
		}
	}
	if body < 1 || tail < .1 {
		t.Fatalf("missing vocoder or release: body %g, tail %g", body, tail)
	}
	v.Root += 12
	if bytes.Equal(wet, render()) {
		t.Fatal("carrier root had no effect")
	}
}

func TestVocoderWorkLimits(t *testing.T) {
	v := vocoder.Default()
	c := Cue{Vocoder: &v}
	m := mixer{pcm: make([][2]float32, rate)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.vocode(ctx, []float32{1}, rate, c, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("render ignored cancellation: %v", err)
	}
	m.vocoderFrames = 24 << 20
	if _, err := m.vocode(t.Context(), []float32{1}, rate, c, 0); err == nil {
		t.Fatal("vocoder exceeded the session work limit")
	}
}
