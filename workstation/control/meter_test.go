package control

import (
	"encoding/base64"
	"reflect"
	"testing"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel/seq"
)

func TestMeterSignaturesTicksAndPositions(t *testing.T) {
	cases := []struct {
		sig       string
		barTicks  int64
		beatTicks int64
		tick      int64
		wantBar   int64
		wantBeat  int64
		wantStep  int64
	}{
		{"4/4", 3840, 960, 3840 + 960 + 240, 2, 2, 2},
		{"3/4", 2880, 960, 2880 + 2*960 + 480, 2, 3, 3},
		{"6/8", 2880, 480, 2880 + 4*480 + 240, 2, 5, 2},
		{"5/4", 4800, 960, 4800 + 4*960 + 720, 2, 5, 4},
		{"7/8", 3360, 480, 3360 + 6*480 + 240, 2, 7, 2},
	}
	for _, tc := range cases {
		t.Run(tc.sig, func(t *testing.T) {
			m := MeterMapForSignature(tc.sig)
			if m.BarTicks(0) != tc.barTicks || m.BeatTicks(0) != tc.beatTicks {
				t.Fatalf("%s: bar=%d beat=%d, want bar=%d beat=%d", tc.sig, m.BarTicks(0), m.BeatTicks(0), tc.barTicks, tc.beatTicks)
			}
			bar, beat, step := GridPositionIn(m, tc.tick)
			if bar != tc.wantBar || beat != tc.wantBeat || step != tc.wantStep {
				t.Fatalf("%s tick %d: got @%d.%d.%d, want @%d.%d.%d", tc.sig, tc.tick, bar, beat, step, tc.wantBar, tc.wantBeat, tc.wantStep)
			}
		})
	}
	if got := MeterMapForSignature("invalid"); got.BarTicks(0) != 3840 || got.BeatTicks(0) != 960 {
		t.Fatalf("invalid meter did not fall back to 4/4: bar=%d beat=%d", got.BarTicks(0), got.BeatTicks(0))
	}
}

func TestSnapOptionsForNonFourFourMeters(t *testing.T) {
	// 4/4 keeps exact classic options.
	want44 := []SnapOption{
		{"3840", "Bar"}, {"960", "Beat"}, {"480", "1/8"}, {"320", "1/8T"},
		{"240", "1/16"}, {"160", "1/16T"}, {"120", "1/32"}, {"1", "Off"},
	}
	if got := SnapOptionsForMeter(3840, 960); !reflect.DeepEqual(got, want44) {
		t.Fatalf("4/4 snap options = %+v, want %+v", got, want44)
	}

	// 6/8 offers Bar (2880), dotted-quarter (1440), eighth Beat (480) without duplicate values.
	opts68 := SnapOptionsForMeter(2880, 480)
	want68 := []SnapOption{
		{"2880", "Bar"}, {"1440", "1/4."}, {"480", "Beat (1/8)"}, {"320", "1/8T"},
		{"240", "1/16"}, {"160", "1/16T"}, {"120", "1/32"}, {"1", "Off"},
	}
	if !reflect.DeepEqual(opts68, want68) {
		t.Fatalf("6/8 snap options = %+v, want %+v", opts68, want68)
	}
	var values68 []string
	for _, o := range opts68 {
		values68 = append(values68, o.Value)
	}
	if got := StepSnap("1440", values68, -1); got != "2880" {
		t.Fatalf("StepSnap wider from 1/4. = %q, want 2880", got)
	}
	if got := StepSnap("1440", values68, 1); got != "480" {
		t.Fatalf("StepSnap narrower from 1/4. = %q, want 480", got)
	}
	if got := NormalizeSnapForMeter("1440", 2880, 480); got != "1440" {
		t.Fatalf("NormalizeSnapForMeter 6/8 dotted-quarter = %q, want 1440", got)
	}
	if got := NormalizeSnapForMeter("3840", 2880, 480); got != "240" {
		t.Fatalf("NormalizeSnapForMeter 4/4 bar in 6/8 = %q, want 240", got)
	}

	// 5/4 has Bar = 4800, Beat = 960.
	if got := NormalizeSnapForMeter("4800", 4800, 960); got != "4800" {
		t.Fatalf("5/4 bar snap = %q, want 4800", got)
	}
	// 7/8 has Bar = 3360, Beat = 480, no duplicate 480.
	opts78 := SnapOptionsForMeter(3360, 480)
	seen := map[string]bool{}
	for _, o := range opts78 {
		if seen[o.Value] {
			t.Fatalf("7/8 snap options contain duplicate value %q: %+v", o.Value, opts78)
		}
		seen[o.Value] = true
	}
	if !seen["3360"] || !seen["480"] {
		t.Fatalf("7/8 snap options missing 3360 or 480: %+v", opts78)
	}
}

func TestVocalRulerNonFourFourMeters(t *testing.T) {
	for _, tc := range []struct {
		sig      string
		barTicks int64
	}{
		{"3/4", 2880},
		{"6/8", 2880},
		{"5/4", 4800},
		{"7/8", 3360},
	} {
		t.Run(tc.sig, func(t *testing.T) {
			m := MeterMapForSignature(tc.sig)
			end := 8 * tc.barTicks
			ticks := VocalRulerTicksIn(m, end, 1260)
			if len(ticks) != 8 {
				t.Fatalf("%s desktop ticks = %v, want 8 bars", tc.sig, ticks)
			}
			for i, tick := range ticks {
				if tick != int64(i)*tc.barTicks {
					t.Fatalf("%s tick[%d] = %d, want %d", tc.sig, i, tick, int64(i)*tc.barTicks)
				}
			}
			narrow := VocalRulerTicksIn(m, end, 244)
			if len(narrow) != 4 || narrow[1] != 2*tc.barTicks {
				t.Fatalf("%s phone ticks = %v, want stride 2*%d", tc.sig, narrow, tc.barTicks)
			}
		})
	}
}

func TestPlayheadNonFourFourWithoutFrameTick(t *testing.T) {
	for _, tc := range []struct {
		sig      string
		bar      int32
		beat     int32
		tick     int32
		wantTick int64
	}{
		{"3/4", 3, 2, 100, 2*2880 + 960 + 100},
		{"6/8", 2, 5, 100, 2880 + 4*480 + 100},
		{"5/4", 2, 5, 120, 4800 + 4*960 + 120},
		{"7/8", 2, 7, 100, 3360 + 6*480 + 100},
	} {
		t.Run(tc.sig, func(t *testing.T) {
			m := MeterMapForSignature(tc.sig)
			frame := liveplay.TransportFrame{Bar: tc.bar, Beat: tc.beat, Tick: tc.tick, TempoMilli: 120000, Playing: true}
			var raw [liveplay.TransportFrameSize]byte
			frame.Encode(raw[:])
			s := PlaybackState{Playing: true, Bar: 1, Step: 1}
			s.Frames.Transport = base64.StdEncoding.EncodeToString(raw[:])
			p := s.Playhead(m)
			if p.Tick != tc.wantTick {
				t.Fatalf("%s Playhead.Tick = %d, want %d", tc.sig, p.Tick, tc.wantTick)
			}
			if got := p.NoteTick(250*time.Millisecond, 120); got != tc.wantTick+int64(seq.PPQ)/2 {
				t.Fatalf("%s NoteTick(250ms) = %d, want %d", tc.sig, got, tc.wantTick+int64(seq.PPQ)/2)
			}
		})
	}
}
