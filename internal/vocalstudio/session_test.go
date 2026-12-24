package vocalstudio

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/vocalstudio/format"
)

func voiceFixture() Session {
	return Session{Schema: format.Schema, Seed: 2112, Duration: 850, Room: 70, Bank: map[string][]Take{"fans": {{File: "a.wav"}, {File: "b.wav"}}}, Cues: []Cue{{Voice: "fans", At: 30, People: 32, Width: 80, Spread: 120, Detune: 280}}}
}

func tone(hz float64) []byte {
	x := make([]float32, 4800)
	for i := range x {
		x[i] = float32(.5 * math.Sin(2*math.Pi*hz*float64(i)/24000))
	}
	return recording.EncodeWAV(x, 24000)
}

func TestChoir(t *testing.T) {
	s := voiceFixture()
	render := func(s Session) []byte {
		var b bytes.Buffer
		reads := 0
		err := s.Render(t.Context(), func(k string) ([]byte, error) {
			reads++
			if k == "a.wav" {
				return tone(220), nil
			}
			return tone(270), nil
		}, &b)
		if err != nil || reads != 2 {
			t.Fatal(err, reads)
		}
		return b.Bytes()
	}
	wav := render(s)
	if !bytes.Equal(wav, render(s)) {
		t.Fatal("seed drift")
	}
	s.Seed++
	if bytes.Equal(wav, render(s)) {
		t.Fatal("seed ignored")
	}
	a, err := recording.DecodeWAV(wav)
	if err != nil || a.Rate != 48000 || len(a.PCM) != 850*48 {
		t.Fatal(err, len(a.PCM))
	}
	if int(binary.LittleEndian.Uint32(wav[4:]))+8 != len(wav) || binary.LittleEndian.Uint16(wav[34:]) != 24 || binary.LittleEndian.Uint16(wav[22:]) != 2 {
		t.Fatal("invalid WAV")
	}
	var peak float32
	for i, v := range a.PCM {
		peak = max(peak, v, -v)
		if i < 30*48 && abs(int(v*10000)) > 0 {
			t.Fatal("early entrance")
		}
	}
	if peak < .05 || peak > .81 {
		t.Fatal("bad peak", peak)
	}
}

func TestTakeSelection(t *testing.T) {
	bank := []Take{
		{File: "low.wav", Root: 50, Velocity: 80},
		{File: "quiet.wav", Root: 60, Velocity: 30},
		{File: "a.wav", Root: 60, Velocity: 90},
		{File: "b.wav", Root: 60, Velocity: 90},
	}
	z := zone(bank, Cue{Note: 61, Velocity: 96})
	if len(z) != 2 || z[0].File != "a.wav" || z[1].File != "b.wav" {
		t.Fatal(z)
	}
	s := voiceFixture()
	s.Bank["fans"] = bank
	s.Room = 0
	s.Cues = []Cue{{Voice: "fans", Note: 60, Velocity: 96}, {Voice: "fans", Note: 60, Velocity: 96, At: 240}}
	var buf bytes.Buffer
	err := s.Render(t.Context(), func(k string) ([]byte, error) {
		if k == "b.wav" {
			return tone(0), nil
		}
		return tone(440), nil
	}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	a, err := recording.DecodeWAV(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(float64(a.PCM[500])) < .01 || math.Abs(float64(a.PCM[240*48+500])) > .001 {
		t.Fatal("unexpected round robin")
	}
}

func TestPhraseTiming(t *testing.T) {
	a, err := recording.DecodeWAV(tone(330))
	if err != nil {
		t.Fatal(err)
	}
	c := Cue{Start: 40, End: 160, Length: 120}
	for _, p := range []int{-180, 0, 180} {
		x, err := prepare(t.Context(), a, c, p)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(float64(len(x))/math.Exp2(float64(p)/1200)-3456) > 1 {
			t.Fatal(len(x))
		}
	}
}

func TestInvalidSession(t *testing.T) {
	if _, err := Parse(strings.NewReader(`{"surprise":1}`)); err == nil {
		t.Fatal("unknown field")
	}
	for _, change := range []func(*Session){
		func(s *Session) { s.Cues[0].People = 513 },
		func(s *Session) { s.Bank["fans"][0].File = "../take.wav" },
		func(s *Session) { s.Duration = 60001 },
		func(s *Session) { s.Cues[0].Voice = "missing" },
	} {
		s := voiceFixture()
		change(&s)
		if s.Render(t.Context(), nil, io.Discard) == nil {
			t.Fatal("invalid session accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := voiceFixture().Render(ctx, func(string) ([]byte, error) { return tone(440), nil }, io.Discard); err != context.Canceled {
		t.Fatal(err)
	}
}
