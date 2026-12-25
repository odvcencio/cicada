//go:build !tinygo

package fx

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestReverbStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		a, err := NewReverb(rate)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewReverb(rate)
		if err != nil {
			t.Fatal(err)
		}
		def := DefaultReverbParams()
		st := DefaultReverbStudioParams()
		def.Studio = &st
		if err := b.SetParams(def); err != nil {
			t.Fatal(err)
		}
		a.Reset()
		b.Reset()
		for i := range 24_000 {
			inL, inR := float32(0), float32(0)
			if i == 0 {
				inL, inR = 0.8, -0.6
			} else if i == 4000 {
				inL, inR = 0.5, 0.5
			}
			al, ar := a.Process(inL, inR)
			bl, br := b.Process(inL, inR)
			if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
				t.Fatalf("rate=%d frame=%d legacy mismatch: (%x,%x) vs (%x,%x)",
					rate, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
			}
		}
	}
}

func TestReverbStudioModesFiniteAllocFreeAndDeterministic(t *testing.T) {
	for mode := ReverbHall; mode < ReverbModeCount; mode++ {
		render := func() ([2][24000]float32, float64, float64) {
			r, err := NewReverb(48_000)
			if err != nil {
				t.Fatal(err)
			}
			p := DefaultReverbParams()
			st := DefaultReverbStudioParams()
			st.Mode = mode
			st.Early = 0.45
			st.Diffusion = 0.8
			st.Mod = 0.5
			st.Width = 1.2
			if mode == ReverbShimmer {
				st.Shimmer = 0.4
			}
			p.Studio = &st
			if err := r.SetParams(p); err != nil {
				t.Fatal(err)
			}
			r.Reset()
			var out [2][24000]float32
			energy, diffEnergy := 0.0, 0.0
			for i := range 24000 {
				inL, inR := float32(0), float32(0)
				if i == 0 {
					inL, inR = 0.9, 0.9
				} else if i == 8000 {
					inL, inR = -0.4, 0.4
				}
				l, rr := r.Process(inL, inR)
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(rr)) || math.IsInf(float64(rr), 0) {
					t.Fatalf("mode %s frame %d nonfinite", mode, i)
				}
				if subnormal.Is(l) || subnormal.Is(rr) {
					t.Fatalf("mode %s frame %d subnormal", mode, i)
				}
				out[0][i], out[1][i] = l, rr
				energy += float64(l)*float64(l) + float64(rr)*float64(rr)
				d := float64(l - rr)
				diffEnergy += d * d
			}
			if r.Fault() {
				t.Fatalf("mode %s faulted", mode)
			}
			return out, energy, diffEnergy
		}
		a, energy, diffEnergy := render()
		b, _, _ := render()
		if a != b {
			t.Fatalf("mode %s not deterministic", mode)
		}
		if energy < 0.01 {
			t.Fatalf("mode %s energy too low: %g", mode, energy)
		}
		if diffEnergy < 0.001 {
			t.Fatalf("mode %s lacks stereo decorrelation: %g", mode, diffEnergy)
		}

		// Verify zero heap allocations during Process and SetParams.
		r, _ := NewReverb(48_000)
		p := DefaultReverbParams()
		st := DefaultReverbStudioParams()
		st.Mode = mode
		st.Early = 0.5
		p.Studio = &st
		_ = r.SetParams(p)
		if allocs := testing.AllocsPerRun(500, func() { r.Process(0.2, -0.2) }); allocs != 0 {
			t.Fatalf("mode %s Process allocated %g", mode, allocs)
		}
		if allocs := testing.AllocsPerRun(200, func() { _ = r.SetParams(p) }); allocs != 0 {
			t.Fatalf("mode %s SetParams allocated %g", mode, allocs)
		}
	}
}

func TestReverbStudioEarlyReflectionsMonotonic(t *testing.T) {
	prev := -1.0
	for _, early := range []float64{0, 0.35, 0.7, 1.0} {
		r, _ := NewReverb(48_000)
		p := DefaultReverbParams()
		p.PredelayMs = 5
		st := DefaultReverbStudioParams()
		st.Mode = ReverbHall
		st.Early = early
		p.Studio = &st
		if err := r.SetParams(p); err != nil {
			t.Fatal(err)
		}
		r.Reset()
		earlyEnergy := 0.0
		// 5..65 ms window after unit impulse.
		for i := range 3200 {
			in := float32(0)
			if i == 0 {
				in = 1
			}
			l, rr := r.Process(in, in)
			if i >= 240 && i < 3120 {
				earlyEnergy += float64(l)*float64(l) + float64(rr)*float64(rr)
			}
		}
		if earlyEnergy <= prev {
			t.Fatalf("early=%g energy=%g did not increase above %g", early, earlyEnergy, prev)
		}
		prev = earlyEnergy
	}
}

func TestReverbStudioBassDecayEffect(t *testing.T) {
	measureLowTail := func(bassDecay float64) float64 {
		r, _ := NewReverb(48_000)
		p := DefaultReverbParams()
		p.DecaySec = 1.5
		p.HighpassHz = 40
		p.DampHz = 8000
		st := DefaultReverbStudioParams()
		st.Mode = ReverbHall
		st.BassDecay = bassDecay
		p.Studio = &st
		if err := r.SetParams(p); err != nil {
			t.Fatal(err)
		}
		r.Reset()
		tail := 0.0
		// Excite with 100 Hz burst (well below 250 Hz crossover).
		for i := range 48_000 * 2 {
			in := float32(0)
			if i < 4800 {
				in = float32(0.5 * detmath.Sin(2*math.Pi*100*float64(i)/48_000))
			}
			l, rr := r.Process(in, in)
			if i >= 36_000 && i < 72_000 {
				tail += float64(l)*float64(l) + float64(rr)*float64(rr)
			}
		}
		return tail
	}
	short := measureLowTail(0.35)
	long := measureLowTail(1.9)
	if long <= short*1.5 {
		t.Fatalf("bass_decay did not lengthen low tail enough: short=%g long=%g", short, long)
	}
}

func TestReverbStudioWidthMonoAndWide(t *testing.T) {
	measureSide := func(width float64) (midE, sideE float64) {
		r, _ := NewReverb(48_000)
		p := DefaultReverbParams()
		st := DefaultReverbStudioParams()
		st.Mode = ReverbPlate
		st.Width = width
		st.Early = 0.5
		p.Studio = &st
		if err := r.SetParams(p); err != nil {
			t.Fatal(err)
		}
		r.Reset()
		for i := range 16_000 {
			in := float32(0)
			if i == 0 {
				in = 1
			}
			l, rr := r.Process(in, in)
			m := 0.5 * float64(l+rr)
			s := 0.5 * float64(l-rr)
			midE += m * m
			sideE += s * s
		}
		return midE, sideE
	}
	_, side0 := measureSide(0)
	if side0 > 1e-12 {
		t.Fatalf("width=0 not mono: sideE=%g", side0)
	}
	_, side1 := measureSide(1)
	_, side2 := measureSide(2)
	if !(side1 > 0.001 && side2 > side1*3.5) {
		t.Fatalf("width scaling wrong: side1=%g side2=%g", side1, side2)
	}
}

func TestReverbStudioShimmerOctaveUpEnergy(t *testing.T) {
	measureOctave := func(shimmer float64) float64 {
		r, _ := NewReverb(48_000)
		p := DefaultReverbParams()
		p.DecaySec = 2.4
		p.DampHz = 10_000
		st := DefaultReverbStudioParams()
		st.Mode = ReverbHall
		st.Shimmer = shimmer
		p.Studio = &st
		if err := r.SetParams(p); err != nil {
			t.Fatal(err)
		}
		r.Reset()
		// Drive with pure 440 Hz tone for 0.25s, measure octave-up energy
		// around 880 Hz (850..910 Hz band, allowing for tank modulation) in tail.
		tail := make([]float64, 24_000)
		for i := range 48_000 {
			in := float32(0)
			if i < 12_000 {
				in = float32(0.4 * detmath.Sin(2*math.Pi*440*float64(i)/48_000))
			}
			l, rr := r.Process(in, in)
			if i >= 19_200 && i < 43_200 {
				tail[i-19_200] = 0.5 * float64(l+rr)
			}
		}
		power := 0.0
		for hz := 850.0; hz <= 910.0; hz += 5.0 {
			c, s := 0.0, 0.0
			for i, v := range tail {
				ang := 2 * math.Pi * hz * float64(i) / 48_000
				c += v * detmath.Cos(ang)
				s += v * detmath.Sin(ang)
			}
			power += c*c + s*s
		}
		return power
	}
	dry := measureOctave(0)
	wet := measureOctave(0.6)
	if wet <= dry*10+1e-6 {
		t.Fatalf("shimmer did not produce significant octave-up energy: dry=%g wet=%g", dry, wet)
	}
}

func TestReverbStudioValidationAndLongStability(t *testing.T) {
	bad := []func(*ReverbStudioParams){
		func(s *ReverbStudioParams) { s.Mode = ReverbModeCount },
		func(s *ReverbStudioParams) { s.Early = -0.1 },
		func(s *ReverbStudioParams) { s.Early = 1.1 },
		func(s *ReverbStudioParams) { s.Diffusion = 1.1 },
		func(s *ReverbStudioParams) { s.Mod = -0.1 },
		func(s *ReverbStudioParams) { s.BassDecay = 0.2 },
		func(s *ReverbStudioParams) { s.BassDecay = 2.1 },
		func(s *ReverbStudioParams) { s.Width = 2.1 },
		func(s *ReverbStudioParams) { s.Shimmer = 1.1 },
		func(s *ReverbStudioParams) { s.Shimmer = math.NaN() },
	}
	for i, mutate := range bad {
		p := DefaultReverbParams()
		st := DefaultReverbStudioParams()
		mutate(&st)
		p.Studio = &st
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d accepted invalid studio reverb params %+v", i, st)
		}
	}
	// Stress shimmer=1, decay=12s, bass_decay=2 for 5 seconds.
	r, _ := NewReverb(48_000)
	p := DefaultReverbParams()
	p.DecaySec = 12
	p.Size = 1.5
	st := DefaultReverbStudioParams()
	st.Mode = ReverbShimmer
	st.Shimmer = 1
	st.BassDecay = 2
	st.Mod = 1
	st.Early = 1
	st.Diffusion = 1
	st.Width = 2
	p.Studio = &st
	if err := r.SetParams(p); err != nil {
		t.Fatal(err)
	}
	r.Reset()
	for i := range 240_000 {
		l, rr := r.Process(0.5, -0.5)
		if !finite(float64(l)) || !finite(float64(rr)) || math.Abs(float64(l)) > 16 || math.Abs(float64(rr)) > 16 {
			t.Fatalf("studio shimmer stress unstable at %d: (%g, %g)", i, l, rr)
		}
	}
}
