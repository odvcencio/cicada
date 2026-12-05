package sample

import (
	"fmt"
	"math"
	"testing"
)

// shortTone renders a source tone at frequency f (cycles per source frame)
// through a voice of the given filter family at playback ratio ratio, 48 kHz
// both ways, and returns the voice and the output after a 1024 frame guard.
func shortTone(t *testing.T, taps int, ratio, f float64, frames int) (*Voice, []float32) {
	return shortToneAt(t, taps, 48000, ratio, f, frames)
}

func shortToneAt(t *testing.T, taps int, sourceRate int, ratio, f float64, frames int) (*Voice, []float32) {
	t.Helper()
	const guard = 1024
	length := int(math.Ceil(float64(frames+guard)*ratio)) + 2048
	r := Region{Left: make([]float32, length), SampleRate: sourceRate, RootKey: 60, End: length}
	for i := range r.Left {
		r.Left[i] = float32(.5 * math.Sin(2*math.Pi*f*float64(i)+.31))
	}
	v, err := New(48000, r)
	if err != nil {
		t.Fatal(err)
	}
	v.taps = taps
	prepareFamily(taps)
	if err := v.SetParams(Params{Gain: 1, FineTuneCents: 1200 * math.Log2(ratio*48000/float64(sourceRate))}); err != nil {
		t.Fatal(err)
	}
	trigger(t, v, 60, 127)
	for i := 0; i < guard; i++ {
		v.NextStereo()
	}
	out := make([]float32, frames)
	for i := range out {
		out[i], _ = v.NextStereo()
	}
	return v, out
}

// TestShortFamilyQuality measures the short filter families against the full
// one: passband gain at the top of what a band instrument holds, and the
// rejection of source content that would fold back when a note plays higher.
// Frequencies are cycles per source frame; at 48 kHz, .25 is 12 kHz.
func TestShortFamilyQuality(t *testing.T) {
	for _, taps := range []int{FilterTapsFull, FilterTaps48, FilterTaps32} {
		for _, ratio := range []float64{1, math.Pow(2, 3.0/12), math.Pow(2, 7.0/12)} {
			var gains []string
			var worstRipple float64
			for _, f := range []float64{.05, .15, .20, .25, .30, .33} {
				v, out := shortTone(t, taps, ratio, f, 8192)
				if v.taps != taps {
					t.Fatal("family not applied")
				}
				a, _ := toneResidual(out, f*v.Ratio())
				db := 20 * math.Log10(a/.5)
				gains = append(gains, fmt.Sprintf("%.0fHz=%.2f", f*48000, db))
				if f <= .20 {
					worstRipple = max(worstRipple, math.Abs(db))
				}
			}
			// Source tones above .5/ratio fold to a lower output frequency;
			// the total output power relative to a full-scale tone is the
			// leak. Test from the fold edge to just under Nyquist.
			leak := math.Inf(-1)
			if ratio > 1 {
				start := .5 / ratio
				for k := 0; k <= 16; k++ {
					f := start + (.4999-start)*float64(k)/16
					_, out := shortTone(t, taps, ratio, f, 4096)
					var power float64
					for _, x := range out {
						power += float64(x) * float64(x)
					}
					leak = max(leak, 10*math.Log10(power/float64(len(out))/.125))
				}
			}
			fmt.Printf("METRIC SHORT taps=%d ratio=%.4f gain_db[%v] alias_rejection_db=%.1f\n", taps, ratio, gains, -leak)
			if floor := map[int]float64{FilterTaps48: 90, FilterTaps32: 75}[taps]; ratio > 1 && -leak < floor {
				t.Errorf("taps %d ratio %.3f: alias rejection %.1f dB, want at least %.0f", taps, ratio, -leak, floor)
			}
			if taps != FilterTapsFull && worstRipple > .5 {
				t.Errorf("taps %d ratio %.3f: gain off by %.2f dB at or under 9.6 kHz", taps, ratio, worstRipple)
			}
		}
	}
}

// TestShortFamilyOnThirtyTwoKilohertzSource measures the band's own case: the
// 32 kHz recordings of the school bands played at 48 kHz, one note at the
// root (playback ratio 2/3) and one a fourth up (ratio .89). Frequencies are
// in kHz of the source.
func TestShortFamilyOnThirtyTwoKilohertzSource(t *testing.T) {
	for _, taps := range []int{FilterTapsFull, FilterTaps48, FilterTaps32} {
		for _, semis := range []float64{0, 5} {
			ratio := 2.0 / 3 * math.Pow(2, semis/12)
			var gains []string
			for _, khz := range []float64{4, 8, 10, 11, 12, 13, 14, 15} {
				f := khz * 1000 / 32000
				v, out := shortToneAt(t, taps, 32000, ratio, f, 8192)
				a, _ := toneResidual(out, f*v.Ratio())
				gains = append(gains, fmt.Sprintf("%.0fk=%.2f", khz, 20*math.Log10(a/.5)))
			}
			fmt.Printf("METRIC BAND taps=%d ratio=%.3f gain_db[%v]\n", taps, ratio, gains)
		}
	}
}

func TestShortFamilyRefusesWhatItCannotFilter(t *testing.T) {
	r := Region{Left: make([]float32, 4096), SampleRate: 48000, RootKey: 60, End: 4096}
	zone := Zone{KeyLow: 40, KeyHigh: 90, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Gain: 1, Region: r}
	if _, err := NewInstrument(48000, []Zone{zone}, InstrumentConfig{Voices: 2, Amp: Envelope{Attack: 2, Sustain: 1, Release: 20}, Filter: Envelope{Sustain: 1}, Gain: 1, FilterTaps: FilterTaps32}); err == nil {
		t.Fatal("a pack that plays 30 semitones above its root (ratio above 2) was admitted with a short filter")
	}
	zone.KeyHigh = 71 // 11 semitones up: ratio 1.89
	if _, err := NewInstrument(48000, []Zone{zone}, InstrumentConfig{Voices: 2, Amp: Envelope{Attack: 2, Sustain: 1, Release: 20}, Filter: Envelope{Sustain: 1}, Gain: 1, FilterTaps: FilterTaps32}); err != nil {
		t.Fatalf("a ratio of 1.89 was refused: %v", err)
	}
	if _, err := NewInstrument(48000, []Zone{zone}, InstrumentConfig{Voices: 2, Gain: 1, FilterTaps: 40}); err == nil {
		t.Fatal("an unknown filter family was admitted")
	}
}
