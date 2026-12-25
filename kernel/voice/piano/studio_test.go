//go:build !tinygo

package piano

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestStudioPianoLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		a, err := New(rate)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewWithParams(rate, DefaultParams())
		if err != nil {
			t.Fatal(err)
		}
		for _, note := range []uint8{60, 64, 67} {
			if err := a.NoteOn(note, 96); err != nil {
				t.Fatal(err)
			}
			if err := b.NoteOn(note, 96); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 12_000 {
			al, ar := a.NextStereo()
			bl, br := b.NextStereo()
			if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
				t.Fatalf("rate=%d frame=%d legacy mismatch", rate, i)
			}
		}
	}
}

func TestStudioPianoVoicingsFiniteAllocFreeAndDeterministic(t *testing.T) {
	for _, voicing := range []Voicing{VoicingConcert, VoicingFelt, VoicingBright, VoicingUpright} {
		render := func() ([2][16000]float32, float64) {
			p := DefaultParams()
			p.Voicing = voicing
			p.Voices = 16
			inst, err := NewWithParams(48000, p)
			if err != nil {
				t.Fatal(err)
			}
			for _, note := range []uint8{48, 60, 64, 67, 71} {
				if err := inst.NoteOn(note, 96); err != nil {
					t.Fatal(err)
				}
			}
			var out [2][16000]float32
			energy := 0.0
			for i := range 16000 {
				if i == 8000 {
					inst.NoteOff(60)
					inst.NoteOff(64)
				}
				l, r := inst.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("voicing %s frame %d nonfinite", voicing, i)
				}
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("voicing %s frame %d subnormal", voicing, i)
				}
				out[0][i], out[1][i] = l, r
				energy += float64(l)*float64(l) + float64(r)*float64(r)
			}
			return out, energy
		}
		a, e := render()
		b, _ := render()
		if a != b {
			t.Fatalf("voicing %s not deterministic", voicing)
		}
		if e < 1e-4 {
			t.Fatalf("voicing %s energy too low: %g", voicing, e)
		}

		// Zero allocations during NoteOn / NextStereo.
		p := DefaultParams()
		p.Voicing = voicing
		p.Voices = 16
		inst, _ := NewWithParams(48000, p)
		_ = inst.NoteOn(60, 96)
		if allocs := testing.AllocsPerRun(500, func() { inst.NextStereo() }); allocs != 0 {
			t.Fatalf("voicing %s NextStereo allocated %g", voicing, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { _ = inst.NoteOn(64, 80) }); allocs != 0 {
			t.Fatalf("voicing %s NoteOn allocated %g", voicing, allocs)
		}
	}
}

func pianoCentroidAndRMS(t *testing.T, inst *Instrument, note, vel uint8, frames int) (centroidHz, rms float64) {
	t.Helper()
	inst.Reset()
	if err := inst.NoteOn(note, vel); err != nil {
		t.Fatal(err)
	}
	const nFFT = 4096
	buf := make([]float64, nFFT)
	sumSq := 0.0
	for i := range frames {
		l, r := inst.NextStereo()
		m := 0.5 * float64(l+r)
		sumSq += m * m
		if i < nFFT {
			win := 0.5 * (1 - detmath.Cos(2*math.Pi*float64(i)/float64(nFFT-1)))
			buf[i] = m * win
		}
	}
	rms = math.Sqrt(sumSq / float64(frames))
	// Compute spectral centroid over 40 Hz..10 kHz using direct DFT bins spaced smoothly.
	num, den := 0.0, 0.0
	for k := 4; k < 850; k++ {
		hz := float64(k) * 48000.0 / float64(nFFT)
		if hz < 40 || hz > 10000 {
			continue
		}
		re, im := 0.0, 0.0
		step := 2 * math.Pi * float64(k) / float64(nFFT)
		for i := 0; i < nFFT; i += 2 {
			re += buf[i] * detmath.Cos(step*float64(i))
			im -= buf[i] * detmath.Sin(step*float64(i))
		}
		p := re*re + im*im
		num += hz * p
		den += p
	}
	if den > 0 {
		centroidHz = num / den
	}
	return centroidHz, rms
}

func TestStudioPianoWarmthAndVelocityBrightness(t *testing.T) {
	legacy, _ := New(48000)
	legC, legRMS := pianoCentroidAndRMS(t, legacy, 60, 64, 16000)

	concertP := DefaultParams()
	concertP.Voicing = VoicingConcert
	concert, _ := NewWithParams(48000, concertP)
	ppC, ppRMS := pianoCentroidAndRMS(t, concert, 60, 32, 16000)
	mfC, mfRMS := pianoCentroidAndRMS(t, concert, 60, 64, 16000)
	ffC, ffRMS := pianoCentroidAndRMS(t, concert, 60, 120, 16000)

	feltP := DefaultParams()
	feltP.Voicing = VoicingFelt
	felt, _ := NewWithParams(48000, feltP)
	feltC, feltRMS := pianoCentroidAndRMS(t, felt, 60, 64, 16000)

	t.Logf("C4 legacy mf: centroid=%.1f Hz rms=%.5f", legC, legRMS)
	t.Logf("C4 concert pp: centroid=%.1f Hz rms=%.5f | mf: %.1f Hz rms=%.5f | ff: %.1f Hz rms=%.5f", ppC, ppRMS, mfC, mfRMS, ffC, ffRMS)
	t.Logf("C4 felt mf: centroid=%.1f Hz rms=%.5f", feltC, feltRMS)

	if !(ppC < mfC && mfC < ffC) {
		t.Fatalf("concert velocity brightness not monotonic: pp=%.1f mf=%.1f ff=%.1f", ppC, mfC, ffC)
	}
	if !(ppRMS < mfRMS && mfRMS < ffRMS) {
		t.Fatalf("concert velocity RMS not monotonic: pp=%.5f mf=%.5f ff=%.5f", ppRMS, mfRMS, ffRMS)
	}
	if feltC >= mfC {
		t.Fatalf("felt voicing (%.1f Hz) not warmer than concert (%.1f Hz)", feltC, mfC)
	}

	// Check calibration on a C major chord at vel 96.
	chordRMS := func(inst *Instrument) float64 {
		inst.Reset()
		for _, n := range []uint8{48, 55, 60, 64, 67} {
			_ = inst.NoteOn(n, 96)
		}
		sum := 0.0
		for range 24000 {
			l, r := inst.NextStereo()
			sum += 0.5 * (float64(l)*float64(l) + float64(r)*float64(r))
		}
		return math.Sqrt(sum / 24000)
	}
	legChord := chordRMS(legacy)
	conChord := chordRMS(concert)
	diffDB := 20 * math.Log10(conChord/legChord)
	t.Logf("C major chord vel 96: legacy=%.5f concert=%.5f diff=%.2f dB", legChord, conChord, diffDB)
	if math.Abs(diffDB) > 3.5 {
		t.Fatalf("concert chord calibration off by %.2f dB (legacy=%.5f concert=%.5f)", diffDB, legChord, conChord)
	}
}

func TestStudioPianoSixteenAndTwentyFourVoices(t *testing.T) {
	for _, limit := range []int{16, 24} {
		p := DefaultParams()
		p.Voicing = VoicingConcert
		p.Voices = limit
		inst, err := NewWithParams(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = inst.SetSustain(1)
		for i := range limit {
			if err := inst.NoteOn(uint8(40+i*2), 80); err != nil {
				t.Fatal(err)
			}
		}
		if got := inst.ActiveVoices(); got != limit {
			t.Fatalf("voices=%d got ActiveVoices=%d", limit, got)
		}
		for range 4800 {
			l, r := inst.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatal("nonfinite polyphonic piano sample")
			}
		}
	}
}

func TestStudioPianoValidationAndKeyboardSweep(t *testing.T) {
	bad := []func(*Params){
		func(p *Params) { p.Voicing = VoicingCount },
		func(p *Params) { p.Brightness = -0.1 },
		func(p *Params) { p.Felt = 1.1 },
		func(p *Params) { p.Body = math.NaN() },
		func(p *Params) { p.Width = -0.1 },
		func(p *Params) { p.Voices = 7 },
		func(p *Params) { p.Voices = 25 },
	}
	for i, mutate := range bad {
		p := DefaultParams()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d accepted invalid piano params %+v", i, p)
		}
	}
	for _, rate := range []int{44100, 48000, 96000} {
		p := DefaultParams()
		p.Voicing = VoicingConcert
		inst, err := NewWithParams(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		for note := MinNote; note <= MaxNote; note += 3 {
			inst.Reset()
			if err := inst.NoteOn(uint8(note), 110); err != nil {
				t.Fatal(err)
			}
			peak := 0.0
			for range rate / 10 {
				l, r := inst.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("rate=%d note=%d nonfinite", rate, note)
				}
				peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
			}
			if peak < 1e-5 || peak > 2.5 {
				t.Fatalf("rate=%d note=%d peak=%g out of bounds", rate, note, peak)
			}
		}
	}
}
