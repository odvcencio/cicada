//go:build !tinygo

package ampcab

import (
	"math"
	"testing"
	"unsafe"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

func TestAmpCabStudioEnumsAndValidation(t *testing.T) {
	if !StudioEnabled {
		t.Fatal("StudioEnabled should be true in native builds")
	}
	for m := AmpModel(0); m < AmpModelCount; m++ {
		name := m.String()
		got, ok := ParseAmpModel(name)
		if !ok || got != m {
			t.Fatalf("ParseAmpModel(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParseAmpModel("invalid"); ok {
		t.Fatal("ParseAmpModel accepted invalid model name")
	}
	if got := AmpModelCount.String(); got != "unknown" {
		t.Fatalf("out-of-range AmpModel.String() = %q, want unknown", got)
	}

	def := DefaultStudioParams()
	if def.Model != AmpLegacy || def.Presence != 0.5 || def.Spring != 0 || def.Mic != 0.5 {
		t.Fatalf("unexpected DefaultStudioParams(): %+v", def)
	}
	if !def.IsLegacy() {
		t.Fatalf("DefaultStudioParams().IsLegacy() = false")
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultStudioParams().Validate() = %v", err)
	}

	nonLegacy := []StudioParams{
		{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpTweed, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpBritish, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpModern, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpSVT, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpLegacy, Presence: 0.8, Spring: 0, Mic: 0.5},
		{Model: AmpLegacy, Presence: 0.5, Spring: 0.3, Mic: 0.5},
		{Model: AmpLegacy, Presence: 0.5, Spring: 0, Mic: 0.2},
	}
	for _, sp := range nonLegacy {
		if sp.IsLegacy() {
			t.Fatalf("expected IsLegacy()=false for %+v", sp)
		}
		if err := sp.Validate(); err != nil {
			t.Fatalf("unexpected Validate error for %+v: %v", sp, err)
		}
	}

	bad := []StudioParams{
		{Model: AmpModelCount, Presence: 0.5, Spring: 0, Mic: 0.5},
		{Model: AmpTwin, Presence: -0.01, Spring: 0, Mic: 0.5},
		{Model: AmpTwin, Presence: 1.01, Spring: 0, Mic: 0.5},
		{Model: AmpTwin, Presence: 0.5, Spring: -0.01, Mic: 0.5},
		{Model: AmpTwin, Presence: 0.5, Spring: 1.01, Mic: 0.5},
		{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: -0.01},
		{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: 1.01},
		{Model: AmpModern, Presence: math.NaN(), Spring: 0, Mic: 0.5},
		{Model: AmpModern, Presence: 0.5, Spring: math.Inf(1), Mic: 0.5},
		{Model: AmpModern, Presence: 0.5, Spring: 0, Mic: math.Inf(-1)},
	}
	p, err := New(48_000, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	for i, sp := range bad {
		if err := p.SetStudio(sp); err == nil {
			t.Fatalf("case %d accepted invalid StudioParams %+v", i, sp)
		}
	}

	// Ensure Processor remains well inside kernel/engine's 16 KiB fixedEffectAllowance.
	if sz := unsafe.Sizeof(Processor{}); sz > 16<<10 {
		t.Fatalf("Processor struct size %d exceeds 16 KiB budget", sz)
	}
}

func TestAmpCabStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, cab := range []int{0, 1, 2} {
			params := Params{Drive: 0.65, Tone: 0.45, Output: -2.5, Cabinet: cab}
			a, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			b, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			c, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}

			if err := b.SetStudio(DefaultStudioParams()); err != nil {
				t.Fatal(err)
			}
			// Engage studio mode on c, process audio, then revert to legacy.
			if err := c.SetStudio(StudioParams{Model: AmpModern, Presence: 0.85, Spring: 0.7, Mic: 0.15}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 512; i++ {
				c.Process(0.45, -0.35)
			}
			if err := c.SetStudio(DefaultStudioParams()); err != nil {
				t.Fatal(err)
			}

			a.Reset()
			b.Reset()
			c.Reset()

			for i := 0; i < 6_000; i++ {
				if i == 3_000 {
					next := Params{Drive: 0.2, Tone: 0.85, Output: 3.0, Cabinet: (cab + 1) % 3}
					_ = a.SetParams(next)
					_ = b.SetParams(next)
					_ = c.SetParams(next)
				}
				var inL, inR float32
				if i < 2_000 || i > 2_500 {
					inL = float32(0.45 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
					inR = float32(0.35 * detmath.Sin(2*math.Pi*495*float64(i)/float64(rate)))
				}
				al, ar := a.Process(inL, inR)
				bl, br := b.Process(inL, inR)
				cl, cr := c.Process(inL, inR)
				if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
					t.Fatalf("rate=%d cab=%d frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, cab, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
				}
				if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
					t.Fatalf("rate=%d cab=%d frame=%d studio->legacy revert mismatch: (%x,%x) vs (%x,%x)",
						rate, cab, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
				}
			}
		}
	}
}

func TestAmpCabStudioModesFiniteAllocFreeLatencyResetAndDeterminism(t *testing.T) {
	configs := []StudioParams{
		{Model: AmpTwin, Presence: 0.65, Spring: 0.35, Mic: 0.4},
		{Model: AmpTweed, Presence: 0.45, Spring: 0.25, Mic: 0.6},
		{Model: AmpBritish, Presence: 0.70, Spring: 0.15, Mic: 0.3},
		{Model: AmpModern, Presence: 0.60, Spring: 0.0, Mic: 0.2},
		{Model: AmpSVT, Presence: 0.40, Spring: 0.0, Mic: 0.7},
		{Model: AmpLegacy, Presence: 0.75, Spring: 0.40, Mic: 0.35},
	}

	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(p *Processor) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1200 {
						inL = float32(0.35 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						inR = float32(0.30 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
					}
					l, r := p.Process(inL, inR)
					if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) ||
						math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
						t.Fatalf("rate=%d model=%s frame=%d non-finite (%g,%g)", rate, sp.Model, i, l, r)
					}
					if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
						t.Fatalf("rate=%d model=%s frame=%d float32 subnormal (%g,%g)", rate, sp.Model, i, l, r)
					}
					if math.Abs(float64(l)) > 8 || math.Abs(float64(r)) > 8 {
						t.Fatalf("rate=%d model=%s frame=%d out of bounds (%g,%g)", rate, sp.Model, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				return out
			}

			params := Params{Drive: 0.6, Tone: 0.55, Output: 0, Cabinet: 0}
			p1, err := New(rate, DefaultParams())
			if err != nil {
				t.Fatal(err)
			}
			p2, err := New(rate, DefaultParams())
			if err != nil {
				t.Fatal(err)
			}

			_ = p1.SetParams(params)
			_ = p1.SetStudio(sp)
			// Reverse configuration order on p2.
			_ = p2.SetStudio(sp)
			_ = p2.SetParams(params)
			p1.Reset()
			p2.Reset()

			if p1.LatencyFrames() != Latency {
				t.Fatalf("LatencyFrames() = %d, want %d", p1.LatencyFrames(), Latency)
			}
			if p1.Studio() != sp {
				t.Fatalf("Studio() = %+v, want %+v", p1.Studio(), sp)
			}

			out1 := render(p1)
			out2 := render(p2)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d model=%s frame=%d nondeterministic across instances", rate, sp.Model, i)
				}
			}

			p1.Reset()
			out3 := render(p1)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d model=%s frame=%d Reset() nondeterministic", rate, sp.Model, i)
				}
			}

			// Multiple SetStudio calls before audio starts (frames == 0) snap cleanly.
			p3, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			_ = p3.SetStudio(StudioParams{Model: AmpSVT, Presence: 0.1, Spring: 0.9, Mic: 0.9})
			_ = p3.SetStudio(sp)
			out4 := render(p3)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out4[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out4[1][i]) {
					t.Fatalf("rate=%d model=%s frame=%d pre-run SetStudio snap mismatch", rate, sp.Model, i)
				}
			}
		}

		// Verify exact 31-frame dry latency alignment in studio mode when Bypass=true.
		bp := DefaultParams()
		bp.Bypass = true
		p, err := New(rate, bp)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Model: AmpTwin, Presence: 0.8, Spring: 0.6, Mic: 0.8}); err != nil {
			t.Fatal(err)
		}
		p.Reset()
		for i := 0; i < Latency+8; i++ {
			var x float32
			if i == 0 {
				x = 0.5
			}
			l, r := p.Process(x, 0)
			if r != 0 {
				t.Fatalf("rate=%d frame=%d studio bypass coupled channels: r=%g", rate, i, r)
			}
			if (i == Latency && l != 0.5) || (i != Latency && l != 0) {
				t.Fatalf("rate=%d frame=%d studio bypass latency mismatch: l=%g", rate, i, l)
			}
		}
	}

	// Zero heap allocations on all hot audio & control paths.
	p, err := New(48_000, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	sp := StudioParams{Model: AmpModern, Presence: 0.7, Spring: 0.4, Mic: 0.35}
	params := Params{Drive: 0.8, Tone: 0.6, Output: -1, Cabinet: 1}
	_ = p.SetParams(params)
	_ = p.SetStudio(sp)
	p.Reset()

	if allocs := testing.AllocsPerRun(1_000, func() { p.Process(0.3, -0.25) }); allocs != 0 {
		t.Fatalf("studio Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetParams(params) }); allocs != 0 {
		t.Fatalf("SetParams in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetParamsImmediate(params) }); allocs != 0 {
		t.Fatalf("SetParamsImmediate in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { p.Reset() }); allocs != 0 {
		t.Fatalf("Reset in studio mode allocated %g", allocs)
	}
}

func TestAmpCabStudioZeroSubnormalsSixSecondTails(t *testing.T) {
	models := []AmpModel{AmpLegacy, AmpTwin, AmpTweed, AmpBritish, AmpModern, AmpSVT}
	for _, rate := range []int{48_000, 96_000} {
		for _, model := range models {
			params := Params{Drive: 0.75, Tone: 0.55, Output: 0, Cabinet: 0}
			p, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.SetStudio(StudioParams{Model: model, Presence: 0.85, Spring: 0.75, Mic: 0.85}); err != nil {
				t.Fatal(err)
			}
			p.Reset()

			noise := subnormaltest.Noise(71 + uint32(model)*13 + uint32(rate/1000))
			burstFrames := rate / 4
			totalFrames := 6 * rate
			for frame := 0; frame < totalFrames; frame++ {
				if frame == burstFrames {
					// Glide Drive, Cabinet weights, Presence, Spring, and Mic all toward zero.
					next := Params{Drive: 0, Tone: 0.5, Output: 0, Cabinet: 1}
					if err := p.SetParams(next); err != nil {
						t.Fatal(err)
					}
					if err := p.SetStudio(StudioParams{Model: model, Presence: 0, Spring: 0, Mic: 0}); err != nil {
						t.Fatal(err)
					}
				}
				var inL, inR float32
				if frame < burstFrames {
					inL = float32(noise() * 0.35)
					inR = float32(noise() * 0.35)
				}
				l, r := p.Process(inL, inR)
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) ||
					math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("rate=%d model=%s frame=%d non-finite (%g,%g)", rate, model, frame, l, r)
				}
				if subnormal.Enabled {
					if subnormal.Is(l) || subnormal.Is(r) {
						t.Fatalf("rate=%d model=%s frame=%d emitted float32 subnormal (%g,%g)", rate, model, frame, l, r)
					}
					if p.frames%(64*subnormal.SweepFrames) == 0 {
						if found := subnormaltest.Find(p, 8); len(found) > 0 {
							t.Fatalf("rate=%d model=%s frame=%d holds subnormals after sweep: %v", rate, model, frame, found)
						}
					}
				}
			}
		}
	}

	// Also verify a ringing spring reverb kept open (Spring=0.6) over a 6 s silent tail.
	const rate = 48_000
	p, err := New(rate, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetStudio(StudioParams{Model: AmpTwin, Presence: 0.7, Spring: 0.6, Mic: 0.7}); err != nil {
		t.Fatal(err)
	}
	p.Reset()
	noise := subnormaltest.Noise(99)
	for frame := 0; frame < 6*rate; frame++ {
		var x float32
		if frame < rate/8 {
			x = float32(noise() * 0.4)
		}
		l, r := p.Process(x, x)
		if subnormal.Enabled {
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("open-spring frame %d emitted float32 subnormal (%g,%g)", frame, l, r)
			}
			if p.frames%(64*subnormal.SweepFrames) == 0 {
				if found := subnormaltest.Find(p, 8); len(found) > 0 {
					t.Fatalf("open-spring frame %d holds subnormals: %v", frame, found)
				}
			}
		}
	}
}

func TestAmpCabStudioDistinctAmpAndCabinetIdentities(t *testing.T) {
	const rate = 48_000

	measureToneRMS := func(model AmpModel, drive, freqHz, amp float64) float64 {
		p, err := New(rate, Params{Drive: drive, Tone: 0.65, Output: 0, Cabinet: 0})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Model: model, Presence: 0.5, Spring: 0, Mic: 0.5}); err != nil {
			t.Fatal(err)
		}
		p.Reset()
		const warmup = 4_000
		const n = 4_800
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			l, _ := p.Process(in, in)
			if i >= warmup {
				pow += float64(l) * float64(l)
			}
		}
		return math.Sqrt(pow / n)
	}

	measureHarmonics := func(model AmpModel, drive float64) (h1, h2, h3, thd, dc float64) {
		p, err := New(rate, Params{Drive: drive, Tone: 0.75, Output: 0, Cabinet: 0})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Model: model, Presence: 0.5, Spring: 0, Mic: 0.5}); err != nil {
			t.Fatal(err)
		}
		p.Reset()
		const freq = 300.0 // exact divisor of 48000 (160 samples/cycle)
		const warmup = 8_000
		const n = 9_600
		var re [6]float64
		var im [6]float64
		var sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.28 * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			l, _ := p.Process(in, in)
			if i >= warmup {
				v := float64(l)
				sum += v
				k := float64(i - warmup)
				for h := 1; h <= 5; h++ {
					s, c := detmath.Sincos(2 * math.Pi * float64(h) * freq * k / rate)
					re[h] += v * c
					im[h] += v * s
				}
			}
		}
		var mag [6]float64
		for h := 1; h <= 5; h++ {
			mag[h] = 2 * math.Hypot(re[h], im[h]) / n
		}
		h1, h2, h3 = mag[1], mag[2], mag[3]
		harmPow := mag[2]*mag[2] + mag[3]*mag[3] + mag[4]*mag[4] + mag[5]*mag[5]
		thd = math.Sqrt(harmPow) / (h1 + 1e-12)
		dc = math.Abs(sum / n)
		return
	}

	// 1. Spectral profile measurements at quiet linear probe level (amp=0.04, Drive=0.25)
	// so cabinet + tone-stack EQ voicings are measured cleanly.
	studioModels := []AmpModel{AmpTwin, AmpTweed, AmpBritish, AmpModern, AmpSVT}
	freqs := []float64{80, 110, 450, 580, 710, 1850, 2650, 5000}
	resp := map[AmpModel]map[float64]float64{}
	for _, m := range studioModels {
		resp[m] = map[float64]float64{}
		for _, f := range freqs {
			resp[m][f] = measureToneRMS(m, 0.25, f, 0.04)
		}
		t.Logf("%-7s EQ RMS: 80=%.4f 110=%.4f 450=%.4f 580=%.4f 710=%.4f 1.85k=%.4f 2.65k=%.4f 5k=%.4f",
			m, resp[m][80], resp[m][110], resp[m][450], resp[m][580], resp[m][710], resp[m][1850], resp[m][2650], resp[m][5000])
	}

	// SVT has the deepest low end (80 Hz both relative to 1.85 kHz and absolutely vs all guitar amps)
	// and rolls off 5 kHz smoothly below Twin.
	for _, m := range []AmpModel{AmpTwin, AmpTweed, AmpBritish, AmpModern} {
		svtLowRatio := resp[AmpSVT][80] / resp[AmpSVT][1850]
		otherLowRatio := resp[m][80] / resp[m][1850]
		if resp[AmpSVT][80] <= resp[m][80]*1.35 || svtLowRatio <= otherLowRatio*1.5 {
			t.Fatalf("AmpSVT 80Hz weight not deepest vs %s: svt80=%.4f (%s=%.4f), svtRatio=%.2f (%sRatio=%.2f)",
				m, resp[AmpSVT][80], m, resp[m][80], svtLowRatio, m, otherLowRatio)
		}
	}
	if resp[AmpSVT][710] <= resp[AmpSVT][450]*1.15 {
		t.Fatalf("AmpSVT lacks ~700 Hz midrange punch: 710Hz=%.4f 450Hz=%.4f", resp[AmpSVT][710], resp[AmpSVT][450])
	}
	if resp[AmpSVT][5000]/resp[AmpSVT][110] >= (resp[AmpTwin][5000]/resp[AmpTwin][110])*0.40 {
		t.Fatalf("AmpSVT lacks smooth 3.5-5 kHz rolloff vs AmpTwin: svt=%.3f twin=%.3f",
			resp[AmpSVT][5000]/resp[AmpSVT][110], resp[AmpTwin][5000]/resp[AmpTwin][110])
	}

	// Twin has classic Blackface ~450 Hz scoop relative to Tweed's woody ~580 Hz mid push.
	twinScoop := resp[AmpTwin][450] / resp[AmpTwin][2650]
	tweedMid := resp[AmpTweed][580] / resp[AmpTweed][2650]
	if tweedMid <= twinScoop*2.2 {
		t.Fatalf("Twin scoop vs Tweed woody mid not distinct: twin(450/2.65k)=%.3f tweed(580/2.65k)=%.3f", twinScoop, tweedMid)
	}

	// British has assertive ~1.85 kHz bite vs Tweed & SVT; Modern has tight V30 ~2.65 kHz bite & scooped 450 Hz.
	britBite := resp[AmpBritish][1850] / resp[AmpBritish][450]
	tweedBite := resp[AmpTweed][1850] / resp[AmpTweed][450]
	if britBite <= tweedBite*1.6 {
		t.Fatalf("AmpBritish lacks 1.85 kHz bite vs Tweed: british=%.3f tweed=%.3f", britBite, tweedBite)
	}
	modernV30 := resp[AmpModern][2650] / resp[AmpModern][450]
	if modernV30 <= tweedBite*2.0 {
		t.Fatalf("AmpModern lacks V30 2.65 kHz bite & mid scoop: modern=%.3f tweed=%.3f", modernV30, tweedBite)
	}

	// 2. Harmonic & progressive overdrive signatures at Drive=0.55.
	thds := map[AmpModel]float64{}
	for _, m := range studioModels {
		h1, h2, h3, thd, dc := measureHarmonics(m, 0.55)
		thds[m] = thd
		t.Logf("%-7s Drive=0.55: H1=%.4f H2/H1=%.3f H3/H1=%.3f THD=%.3f DC=%.2e", m, h1, h2/h1, h3/h1, thd, dc)
		if dc > 5e-4 {
			t.Fatalf("model %s leaked DC offset: %.2e", m, dc)
		}
		if m == AmpTweed && h2/h1 < 0.12 {
			t.Fatalf("AmpTweed lacks creamy asymmetric 2nd harmonic: H2/H1=%.3f", h2/h1)
		}
	}
	// Progressive distortion: Twin cleanest < Tweed < British < Modern.
	if !(thds[AmpTwin] < thds[AmpTweed] && thds[AmpTweed] < thds[AmpBritish] && thds[AmpBritish] < thds[AmpModern]) {
		t.Fatalf("expected progressive THD Twin < Tweed < British < Modern, got twin=%.3f tweed=%.3f british=%.3f modern=%.3f",
			thds[AmpTwin], thds[AmpTweed], thds[AmpBritish], thds[AmpModern])
	}

	// 3. Pairwise waveform distinctness across all 5 studio models on a harmonically rich chordal riff.
	const nCmp = 12_000
	waves := make([][]float32, len(studioModels))
	for idx, m := range studioModels {
		p, _ := New(rate, Params{Drive: 0.55, Tone: 0.55, Output: 0, Cabinet: 0})
		_ = p.SetStudio(StudioParams{Model: m, Presence: 0.5, Spring: 0, Mic: 0.5})
		p.Reset()
		waves[idx] = make([]float32, nCmp)
		for i := 0; i < nCmp; i++ {
			tSec := float64(i) / rate
			in := float32(0.22*detmath.Sin(2*math.Pi*110*tSec) +
				0.18*detmath.Sin(2*math.Pi*330*tSec) +
				0.14*detmath.Sin(2*math.Pi*660*tSec))
			waves[idx][i], _ = p.Process(in, in)
		}
	}
	for i := range studioModels {
		for j := i + 1; j < len(studioModels); j++ {
			var diff float64
			for k := 2000; k < nCmp; k++ {
				d := float64(waves[i][k] - waves[j][k])
				diff += d * d
			}
			rmsDiff := math.Sqrt(diff / (nCmp - 2000))
			if rmsDiff < 0.04 {
				t.Fatalf("models %s and %s too similar: rmsDiff=%.4f", studioModels[i], studioModels[j], rmsDiff)
			}
		}
	}
}

func TestAmpCabStudioModernHighGainAliasing(t *testing.T) {
	const rate = 48_000
	// Worst-case high-gain alias probe: AmpModern at Drive=0.9, Tone=1.0, Mic=0 (brightest on-axis).
	for _, probeHz := range []int{5000, 7000} {
		p, err := New(rate, Params{Drive: 0.9, Tone: 1.0, Output: 0, Cabinet: 0})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Model: AmpModern, Presence: 0.5, Spring: 0, Mic: 0.0}); err != nil {
			t.Fatal(err)
		}
		p.Reset()

		const warmup = 8_000
		const n = 48_000 // exact 1 Hz bin spacing for integer probeHz
		buf := make([]float64, n)
		for i := 0; i < warmup+n; i++ {
			in := float32(0.45 * detmath.Sin(2*math.Pi*float64(probeHz)*float64(i)/rate))
			y, _ := p.Process(in, in)
			if i >= warmup {
				buf[i-warmup] = float64(y)
			}
		}

		// Measure fundamental + true in-band harmonics vs foldback alias frequencies
		// (every alias of k*probeHz modulo 48000 that lands in 200..20000 Hz, k=1..40).
		binEnergy := func(hz int) float64 {
			var re, im float64
			step := 2 * math.Pi * float64(hz) / rate
			for i, v := range buf {
				s, c := detmath.Sincos(step * float64(i))
				re += v * c
				im += v * s
			}
			mag := 2 * math.Hypot(re, im) / n
			return mag * mag
		}

		trueBins := map[int]bool{}
		var sigPow float64
		for k := 1; k*probeHz < rate/2; k++ {
			hz := k * probeHz
			trueBins[hz] = true
			sigPow += binEnergy(hz)
		}

		aliasBins := map[int]bool{}
		for k := 2; k <= 40; k++ {
			f := (k * probeHz) % rate
			if f > rate/2 {
				f = rate - f
			}
			if f >= 200 && f <= 20_000 && !trueBins[f] {
				aliasBins[f] = true
			}
		}

		var aliasPow, worstAliasPow float64
		worstHz := 0
		for hz := range aliasBins {
			e := binEnergy(hz)
			aliasPow += e
			if e > worstAliasPow {
				worstAliasPow = e
				worstHz = hz
			}
		}
		aliasDB := 10 * math.Log10((aliasPow+1e-24)/(sigPow+1e-24))
		worstDB := 10 * math.Log10((worstAliasPow+1e-24)/(sigPow+1e-24))
		t.Logf("AmpModern Drive=0.9 probe=%d Hz: total foldback alias = %.1f dB (worst bin %d Hz: %.1f dB)",
			probeHz, aliasDB, worstHz, worstDB)
		if aliasDB > -48.0 {
			t.Fatalf("AmpModern Drive=0.9 probe=%d Hz excessive foldback aliasing: %.1f dB (want <= -48 dB)", probeHz, aliasDB)
		}
	}
}

func TestAmpCabStudioPresenceMicAndSpring(t *testing.T) {
	const rate = 48_000

	measureRMS := func(sp StudioParams, freqHz float64) float64 {
		p, err := New(rate, Params{Drive: 0.35, Tone: 0.75, Output: 0, Cabinet: 0})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		p.Reset()
		const warmup = 4_000
		const n = 4_800
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.15 * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			l, _ := p.Process(in, in)
			if i >= warmup {
				pow += float64(l) * float64(l)
			}
		}
		return math.Sqrt(pow / n)
	}

	// 1. Presence shifts 3.8 kHz shimmer monotonically while leaving 200 Hz stable.
	presLow0 := measureRMS(StudioParams{Model: AmpBritish, Presence: 0.0, Spring: 0, Mic: 0.5}, 200)
	presLow1 := measureRMS(StudioParams{Model: AmpBritish, Presence: 1.0, Spring: 0, Mic: 0.5}, 200)
	presHi0 := measureRMS(StudioParams{Model: AmpBritish, Presence: 0.0, Spring: 0, Mic: 0.5}, 3800)
	presHi5 := measureRMS(StudioParams{Model: AmpBritish, Presence: 0.5, Spring: 0, Mic: 0.5}, 3800)
	presHi1 := measureRMS(StudioParams{Model: AmpBritish, Presence: 1.0, Spring: 0, Mic: 0.5}, 3800)
	presSpanDB := 20 * math.Log10(presHi1/presHi0)
	presLowDriftDB := math.Abs(20 * math.Log10(presLow1/presLow0))
	t.Logf("Presence 3.8kHz: 0=%.4f 0.5=%.4f 1.0=%.4f (span +%.2f dB); 200Hz drift=%.2f dB",
		presHi0, presHi5, presHi1, presSpanDB, presLowDriftDB)
	if !(presHi5 > presHi0*1.25 && presHi1 > presHi5*1.35 && presSpanDB >= 6.0) {
		t.Fatalf("Presence brightness shift too weak: 0=%.4f 0.5=%.4f 1.0=%.4f (+%.2f dB)", presHi0, presHi5, presHi1, presSpanDB)
	}
	if presLowDriftDB > 1.2 {
		t.Fatalf("Presence overly shifted 200 Hz low end: %.2f dB", presLowDriftDB)
	}

	// 2. Mic placement shifts 3.5 kHz monotonically from bright on-axis (0) -> balanced (0.5) -> warm off-axis (1.0).
	mic0 := measureRMS(StudioParams{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: 0.0}, 3500)
	mic5 := measureRMS(StudioParams{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: 0.5}, 3500)
	mic1 := measureRMS(StudioParams{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: 1.0}, 3500)
	micShiftDB := 20 * math.Log10(mic0/mic1)
	t.Logf("Mic 3.5kHz: on-axis(0)=%.4f mid(0.5)=%.4f off-axis(1)=%.4f (bright->warm %.2f dB)",
		mic0, mic5, mic1, micShiftDB)
	if !(mic0 > mic5*1.20 && mic5 > mic1*1.35 && micShiftDB >= 6.0) {
		t.Fatalf("Mic brightness tilt ineffective: 0=%.4f 0.5=%.4f 1.0=%.4f (%.2f dB)", mic0, mic5, mic1, micShiftDB)
	}

	// Verify subtle studio cab air adds measurable stereo room ambience at Mic=1 vs Mic=0 on a mono burst.
	measureCabAirSide := func(mic float64) float64 {
		p, _ := New(rate, Params{Drive: 0.3, Tone: 0.7, Output: 0, Cabinet: 0})
		_ = p.SetStudio(StudioParams{Model: AmpTwin, Presence: 0.5, Spring: 0, Mic: mic})
		p.Reset()
		var sidePow float64
		for i := 0; i < 4_000; i++ {
			var in float32
			if i < 2_000 {
				in = float32(0.25 * detmath.Sin(2*math.Pi*1200*float64(i)/rate))
			}
			l, r := p.Process(in, in)
			s := 0.5 * (float64(l) - float64(r))
			sidePow += s * s
		}
		return math.Sqrt(sidePow / 4_000)
	}
	airSide0 := measureCabAirSide(0.0)
	airSide1 := measureCabAirSide(1.0)
	t.Logf("Mic cab air stereo side RMS: Mic=0 %.2e | Mic=1 %.5f", airSide0, airSide1)
	if airSide0 > 1e-7 || airSide1 < 0.002 {
		t.Fatalf("Mic studio cab air mismatch: Mic=0 %.2e, Mic=1 %.5f", airSide0, airSide1)
	}

	// 3. Mechanical Spring Reverb: zero bleed at Spring=0, measurable stereo tail at Spring>0,
	// and cleanly HPF'd so bass stays tight.
	measureSpringTail := func(spring, burstHz float64) (tailRMS, sideRMS float64) {
		p, _ := New(rate, Params{Drive: 0.3, Tone: 0.65, Output: 0, Cabinet: 0})
		_ = p.SetStudio(StudioParams{Model: AmpTwin, Presence: 0.5, Spring: spring, Mic: 0.0})
		p.Reset()
		const burst = 2_400 // 50 ms
		const gap = 3_600   // wait 75 ms after burst so dry cab decays cleanly
		const tail = 19_200 // measure 400 ms reverb tail
		var pow, sidePow float64
		for i := 0; i < burst+gap+tail; i++ {
			var in float32
			if i < burst {
				in = float32(0.35 * detmath.Sin(2*math.Pi*burstHz*float64(i)/rate))
			}
			l, r := p.Process(in, in)
			if i >= burst+gap {
				fl, fr := float64(l), float64(r)
				pow += 0.5 * (fl*fl + fr*fr)
				s := 0.5 * (fl - fr)
				sidePow += s * s
			}
		}
		return math.Sqrt(pow / tail), math.Sqrt(sidePow / tail)
	}

	tail0, side0 := measureSpringTail(0.0, 1100)
	tail5, side5 := measureSpringTail(0.5, 1100)
	tail1, side1 := measureSpringTail(1.0, 1100)
	tailBass, _ := measureSpringTail(0.8, 60)
	tailMid, _ := measureSpringTail(0.8, 1100)
	t.Logf("Spring tail 1.1kHz: s=0 rms=%.2e | s=0.5 rms=%.4f side=%.4f | s=1.0 rms=%.4f side=%.4f | 60Hz bass tail=%.5f",
		tail0, tail5, side5, tail1, side1, tailBass)

	if tail0 > 1e-6 || side0 > 1e-6 {
		t.Fatalf("Spring=0 bled tail energy: tail=%.2e side=%.2e", tail0, side0)
	}
	if tail5 < 0.008 || tail1 <= tail5*1.5 {
		t.Fatalf("Spring reverb tail too weak or non-monotonic: s=0.5 %.5f, s=1.0 %.5f", tail5, tail1)
	}
	if side5 < tail5*0.25 {
		t.Fatalf("Spring reverb lacks stereo tank reflection spread: side=%.5f tail=%.5f", side5, tail5)
	}
	if tailBass >= tailMid*0.20 {
		t.Fatalf("Spring reverb not cleanly HPF'd on 60 Hz bass: bass=%.5f mid=%.5f", tailBass, tailMid)
	}
}

func TestAmpCabStudioSmoothAutomationAndHotPeakBounds(t *testing.T) {
	const rate = 48_000

	// Live control & model automation: verify smooth, click-free transitions.
	p, err := New(rate, Params{Drive: 0.45, Tone: 0.6, Output: 0, Cabinet: 0})
	if err != nil {
		t.Fatal(err)
	}
	seq := []StudioParams{
		{Model: AmpTwin, Presence: 0.5, Spring: 0.0, Mic: 0.5},
		{Model: AmpTwin, Presence: 1.0, Spring: 0.8, Mic: 0.0},
		{Model: AmpTweed, Presence: 0.2, Spring: 0.4, Mic: 1.0},
		{Model: AmpBritish, Presence: 0.85, Spring: 0.2, Mic: 0.25},
		{Model: AmpModern, Presence: 0.65, Spring: 0.0, Mic: 0.15},
		{Model: AmpSVT, Presence: 0.35, Spring: 0.1, Mic: 0.75},
		DefaultStudioParams(),
	}
	var prevL, prevR float32
	for stage, sp := range seq {
		if err := p.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 1_500; i++ {
			idx := stage*1_500 + i
			in := float32(0.25 * detmath.Sin(2*math.Pi*220*float64(idx)/rate))
			l, r := p.Process(in, in)
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) ||
				math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("stage %d frame %d non-finite (%g,%g)", stage, i, l, r)
			}
			if idx > 0 && stage < len(seq)-1 {
				if math.Abs(float64(l-prevL)) > 0.65 || math.Abs(float64(r-prevR)) > 0.65 {
					t.Fatalf("stage %d frame %d abrupt jump: (%g,%g) -> (%g,%g)", stage, i, prevL, prevR, l, r)
				}
			}
			prevL, prevR = l, r
		}
	}

	// Bounded peaks under hot slammed input + NaN/Inf resilience across all studio models.
	for _, model := range []AmpModel{AmpTwin, AmpTweed, AmpBritish, AmpModern, AmpSVT} {
		q, err := New(rate, Params{Drive: 1.0, Tone: 1.0, Output: 12, Cabinet: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.SetStudio(StudioParams{Model: model, Presence: 1.0, Spring: 1.0, Mic: 0.0}); err != nil {
			t.Fatal(err)
		}
		q.Reset()
		var peak float64
		for i := 0; i < 12_000; i++ {
			inL := float32(2.0 * detmath.Sin(2*math.Pi*110*float64(i)/rate))
			inR := float32(-2.0 * detmath.Sin(2*math.Pi*165*float64(i)/rate))
			if i == 500 {
				inL, inR = float32(math.NaN()), float32(math.Inf(1))
			} else if i == 501 {
				inL, inR = float32(math.Inf(-1)), float32(math.NaN())
			}
			l, r := q.Process(inL, inR)
			fl, fr := math.Abs(float64(l)), math.Abs(float64(r))
			if math.IsNaN(fl) || math.IsInf(fl, 0) || math.IsNaN(fr) || math.IsInf(fr, 0) {
				t.Fatalf("model=%s frame=%d non-finite under hot/NaN input: (%g,%g)", model, i, l, r)
			}
			if fl > peak {
				peak = fl
			}
			if fr > peak {
				peak = fr
			}
		}
		t.Logf("model=%-7s hot (+12 dB out, 2.0 in, max Drive/Pres/Spring) peak = %.3f", model, peak)
		if peak > 24.0 || peak < 0.5 {
			t.Fatalf("model=%s unexpected hot peak %.3f", model, peak)
		}
	}
}
