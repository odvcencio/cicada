//go:build !tinygo

package fx

import (
	"math"
	"math/cmplx"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestDriveStudioEnumsAndValidation(t *testing.T) {
	if !DriveStudioEnabled {
		t.Fatal("DriveStudioEnabled should be true in native builds")
	}
	for m := DriveMode(0); m < DriveModeCount; m++ {
		name := m.String()
		got, ok := ParseDriveMode(name)
		if !ok || got != m {
			t.Fatalf("ParseDriveMode(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParseDriveMode("invalid"); ok {
		t.Fatal("ParseDriveMode accepted invalid name")
	}
	if got := DriveModeCount.String(); got != "unknown" {
		t.Fatalf("out-of-range mode String() = %q, want unknown", got)
	}

	def := DefaultDriveStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultDriveStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultDriveStudioParams().Validate() = %v", err)
	}

	nonLegacy := []DriveStudioParams{
		{Mode: DriveTape, Air: 0.5},
		{Mode: DriveConsole, Air: 0.5},
		{Mode: DriveTube, Air: 0.5},
		{Mode: DriveLegacy, HeadBump: 0.3, Air: 0.5},
		{Mode: DriveLegacy, Bias: 0.2, Air: 0.5},
		{Mode: DriveLegacy, Air: 0.8},
		{Mode: DriveLegacy, Air: 0.0},
	}
	for _, p := range nonLegacy {
		if p.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", p, err)
		}
	}

	bad := []DriveStudioParams{
		{Mode: DriveModeCount, Air: 0.5},
		{Mode: DriveTape, HeadBump: -0.01, Air: 0.5},
		{Mode: DriveTape, HeadBump: 1.01, Air: 0.5},
		{Mode: DriveTape, Bias: -0.01, Air: 0.5},
		{Mode: DriveTape, Bias: 1.01, Air: 0.5},
		{Mode: DriveTape, Air: -0.01},
		{Mode: DriveTape, Air: 1.01},
		{Mode: DriveTape, HeadBump: math.NaN(), Air: 0.5},
		{Mode: DriveTape, Bias: math.Inf(1), Air: 0.5},
	}
	d, err := NewDrive(48_000)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range bad {
		if err := d.SetStudio(p); err == nil {
			t.Fatalf("case %d accepted invalid DriveStudioParams %+v", i, p)
		}
	}
}

func TestDriveStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, static := range []bool{false, true} {
			a, err := NewDrive(rate)
			if err != nil {
				t.Fatal(err)
			}
			b, err := NewDrive(rate)
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewDrive(rate)
			if err != nil {
				t.Fatal(err)
			}

			p := DriveParams{Shape: Diode, GainDB: 18, ToneHz: 11_000, Mix: 1}
			if !static {
				p.Mix = 0.75
			}
			for _, d := range []*Drive{a, b, c} {
				if err := d.SetParamsImmediate(p); err != nil {
					t.Fatal(err)
				}
				d.SetStaticShape(static)
			}

			if err := b.SetStudio(DefaultDriveStudioParams()); err != nil {
				t.Fatal(err)
			}
			// Engage studio mode on c, process frames, then revert to legacy.
			if err := c.SetStudio(DriveStudioParams{Mode: DriveTape, HeadBump: 0.7, Bias: 0.5, Air: 0.8}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 512; i++ {
				c.Process(0.4, -0.3)
			}
			if err := c.SetStudio(DefaultDriveStudioParams()); err != nil {
				t.Fatal(err)
			}

			a.Reset()
			b.Reset()
			c.Reset()

			for i := 0; i < 6_000; i++ {
				var inL, inR float32
				if i < 2000 || i > 2600 {
					inL = float32(0.55 * detmath.Sin(2*math.Pi*440*float64(i)/float64(rate)))
					inR = float32(0.45 * detmath.Sin(2*math.Pi*660*float64(i)/float64(rate)))
				}
				al, ar := a.Process(inL, inR)
				bl, br := b.Process(inL, inR)
				cl, cr := c.Process(inL, inR)
				if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
					t.Fatalf("rate=%d static=%v frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, static, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
				}
				if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
					t.Fatalf("rate=%d static=%v frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, static, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
				}
			}
		}
	}
}

func TestDriveStudioBypassesStaticFastPath(t *testing.T) {
	legacy, _ := NewDrive(48_000)
	studio, _ := NewDrive(48_000)
	p := DriveParams{Shape: Soft, GainDB: 18, ToneHz: 14_000, Mix: 1}
	_ = legacy.SetParamsImmediate(p)
	_ = studio.SetParamsImmediate(p)
	legacy.SetStaticShape(true)
	studio.SetStaticShape(true)
	legacy.Reset()
	studio.Reset()

	if !studio.staticFastPath() {
		t.Fatal("expected static fast path active in legacy mode")
	}
	if err := studio.SetStudio(DriveStudioParams{Mode: DriveTube, HeadBump: 0.4, Bias: 0.3, Air: 0.6}); err != nil {
		t.Fatal(err)
	}
	if studio.staticFastPath() {
		t.Fatal("studio mode failed to bypass static legacy fast path")
	}

	diffEnergy := 0.0
	for i := 0; i < 2048; i++ {
		in := float32(0.45 * detmath.Sin(2*math.Pi*330*float64(i)/48_000))
		ll, _ := legacy.Process(in, in)
		sl, _ := studio.Process(in, in)
		d := float64(ll - sl)
		diffEnergy += d * d
	}
	if diffEnergy < 0.01 {
		t.Fatalf("studio mode produced nearly identical output to static legacy path: diffEnergy=%g", diffEnergy)
	}

	if err := studio.SetStudio(DefaultDriveStudioParams()); err != nil {
		t.Fatal(err)
	}
	if !studio.staticFastPath() {
		t.Fatal("reverting to legacy did not re-enable static fast path")
	}
}

func TestDriveStudioModesFiniteAllocFreeLatencyAndResetDeterminism(t *testing.T) {
	configs := []DriveStudioParams{
		{Mode: DriveExciter, Bias: 0.2, Air: 0.5},
		{Mode: DriveTape, HeadBump: 0.5, Bias: 0.3, Air: 0.4},
		{Mode: DriveConsole, HeadBump: 0.2, Bias: 0.2, Air: 0.65},
		{Mode: DriveTube, HeadBump: 0.3, Bias: 0.5, Air: 0.5},
		{Mode: DriveLegacy, HeadBump: 0.5, Bias: 0.2, Air: 0.7},
	}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(d *Drive) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1200 {
						inL = float32(0.5 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						inR = float32(0.4 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
					}
					l, r := d.Process(inL, inR)
					if !finite(float64(l)) || !finite(float64(r)) {
						t.Fatalf("rate=%d mode=%s frame=%d nonfinite (%g,%g)", rate, sp.Mode, i, l, r)
					}
					if subnormal.Is(l) || subnormal.Is(r) {
						t.Fatalf("rate=%d mode=%s frame=%d subnormal (%g,%g)", rate, sp.Mode, i, l, r)
					}
					if math.Abs(float64(l)) > 8 || math.Abs(float64(r)) > 8 {
						t.Fatalf("rate=%d mode=%s frame=%d out of bounds (%g,%g)", rate, sp.Mode, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				if d.Fault() {
					t.Fatalf("rate=%d mode=%s faulted", rate, sp.Mode)
				}
				return out
			}

			d1, _ := NewDrive(rate)
			d2, _ := NewDrive(rate)
			p := DriveParams{Shape: Soft, GainDB: 18, ToneHz: 14_000, Mix: 0.9}
			_ = d1.SetParams(p)
			_ = d1.SetStudio(sp)
			// Reverse setup order on d2.
			_ = d2.SetStudio(sp)
			_ = d2.SetParams(p)
			d1.Reset()
			d2.Reset()

			if !d1.Silent() {
				t.Fatalf("rate=%d mode=%s not silent after Reset", rate, sp.Mode)
			}
			if d1.LatencyFrames() != DriveLatencyFrames {
				t.Fatalf("latency = %d, want %d", d1.LatencyFrames(), DriveLatencyFrames)
			}

			out1 := render(d1)
			out2 := render(d2)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d nondeterministic across instances", rate, sp.Mode, i)
				}
			}

			// Reset determinism on same instance.
			d1.Reset()
			if !d1.Silent() {
				t.Fatalf("rate=%d mode=%s not silent after second Reset", rate, sp.Mode)
			}
			out3 := render(d1)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d Reset() nondeterministic", rate, sp.Mode, i)
				}
			}
		}
	}

	// Verify exact 21-frame dry latency when studio is active and Mix = 0.
	d, _ := NewDrive(48_000)
	_ = d.SetParams(DriveParams{Shape: Soft, GainDB: 12, ToneHz: 12_000, Mix: 0})
	_ = d.SetStudio(DriveStudioParams{Mode: DriveTape, HeadBump: 0.5, Bias: 0.4, Air: 0.5})
	d.Reset()
	for i := 0; i < 30; i++ {
		in := float32(0)
		if i == 0 {
			in = 0.625
		}
		l, r := d.Process(in, -in)
		if i == DriveLatencyFrames {
			if l != 0.625 || r != -0.625 {
				t.Fatalf("dry impulse in studio mode arrived as (%g, %g)", l, r)
			}
		} else if l != 0 || r != 0 {
			t.Fatalf("dry impulse leaked at frame %d: (%g, %g)", i, l, r)
		}
	}

	// Zero heap allocations on hot paths.
	sp := DriveStudioParams{Mode: DriveTape, HeadBump: 0.6, Bias: 0.4, Air: 0.7}
	p := DriveParams{Shape: Soft, GainDB: 18, ToneHz: 14_000, Mix: 1}
	_ = d.SetParams(p)
	_ = d.SetStudio(sp)
	d.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { d.Process(0.3, -0.25) }); allocs != 0 {
		t.Fatalf("studio Drive.Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = d.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("Drive.SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = d.SetParams(p) }); allocs != 0 {
		t.Fatalf("Drive.SetParams in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { d.Reset() }); allocs != 0 {
		t.Fatalf("Drive.Reset in studio mode allocated %g", allocs)
	}
}

func TestDriveStudioDistinctHarmonicSignatures(t *testing.T) {
	const rate = 48_000
	const freq = 480.0            // exact divisor of 48000 (100 samples/cycle)
	const amp = 0.251188643150958 // -12 dBFS

	measure := func(sp DriveStudioParams, gainDB float64) (h1, h2, h3, dc float64) {
		d, err := NewDrive(rate)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetParams(DriveParams{Shape: Soft, GainDB: gainDB, ToneHz: 20_000, Mix: 1}); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		d.Reset()

		const warmup = 16_000
		const n = 12_000
		var re1, im1, re2, im2, re3, im3, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			out, _ := d.Process(in, in)
			if i >= warmup {
				v := float64(out)
				sum += v
				k := float64(i - warmup)
				s1, c1 := detmath.Sincos(2 * math.Pi * freq * k / rate)
				s2, c2 := detmath.Sincos(2 * math.Pi * 2 * freq * k / rate)
				s3, c3 := detmath.Sincos(2 * math.Pi * 3 * freq * k / rate)
				re1 += v * c1
				im1 += v * s1
				re2 += v * c2
				im2 += v * s2
				re3 += v * c3
				im3 += v * s3
			}
		}
		h1 = 2 * math.Sqrt(re1*re1+im1*im1) / n
		h2 = 2 * math.Sqrt(re2*re2+im2*im2) / n
		h3 = 2 * math.Sqrt(re3*re3+im3*im3) / n
		dc = math.Abs(sum / n)
		return
	}

	t1, t2, t3, tDC := measure(DriveStudioParams{Mode: DriveTape, Air: 0.5}, 14)
	c1, c2, c3, cDC := measure(DriveStudioParams{Mode: DriveConsole, Air: 0.5}, 14)
	u1, u2, u3, uDC := measure(DriveStudioParams{Mode: DriveTube, Air: 0.5}, 14)
	tb1, tb2, tb3, tbDC := measure(DriveStudioParams{Mode: DriveTape, Bias: 0.8, Air: 0.5}, 14)

	t.Logf("Tape (bias=0):    h1=%.4f h2/h1=%.5f (%.1fdBc) h3/h1=%.5f (%.1fdBc) dc=%.2e",
		t1, t2/t1, 20*math.Log10(t2/t1+1e-12), t3/t1, 20*math.Log10(t3/t1+1e-12), tDC)
	t.Logf("Tape (bias=0.8):  h1=%.4f h2/h1=%.5f (%.1fdBc) h3/h1=%.5f (%.1fdBc) dc=%.2e",
		tb1, tb2/tb1, 20*math.Log10(tb2/tb1+1e-12), tb3/tb1, 20*math.Log10(tb3/tb1+1e-12), tbDC)
	t.Logf("Console (bias=0): h1=%.4f h2/h1=%.5f (%.1fdBc) h3/h1=%.5f (%.1fdBc) dc=%.2e",
		c1, c2/c1, 20*math.Log10(c2/c1+1e-12), c3/c1, 20*math.Log10(c3/c1+1e-12), cDC)
	t.Logf("Tube (bias=0):    h1=%.4f h2/h1=%.5f (%.1fdBc) h3/h1=%.5f (%.1fdBc) dc=%.2e",
		u1, u2/u1, 20*math.Log10(u2/u1+1e-12), u3/u1, 20*math.Log10(u3/u1+1e-12), uDC)

	// 1. Tape at Bias=0 is symmetric odd-dominant: H3 >> H2.
	if t3/t1 < 0.015 {
		t.Fatalf("Tape lacks warm 3rd harmonic: h3/h1=%.5f", t3/t1)
	}
	if t2 > t3*0.05 {
		t.Fatalf("Tape at Bias=0 should be odd-dominant (H3 >> H2): h2=%.6f h3=%.6f", t2, t3)
	}

	// 2. Increasing Bias on Tape adds strong DC-blocked 2nd harmonic.
	if tb2/tb1 < 0.03 || tb2 <= t2*25 {
		t.Fatalf("Tape Bias=0.8 did not introduce strong 2nd harmonic: bias0=%.6f bias0.8=%.6f", t2/t1, tb2/tb1)
	}

	// 3. Console has subtle, refined even-harmonic dominance (H2 > H3) and lower THD than Tube.
	if c2 <= c3 {
		t.Fatalf("Console should be even-harmonic warm (H2 > H3): h2=%.6f h3=%.6f", c2, c3)
	}
	consoleTHD := math.Hypot(c2, c3) / c1
	tubeTHD := math.Hypot(u2, u3) / u1
	if !(consoleTHD > 0.01 && tubeTHD > consoleTHD*2.0) {
		t.Fatalf("Console should be subtler than Tube: consoleTHD=%.4f tubeTHD=%.4f", consoleTHD, tubeTHD)
	}

	// 4. Tube has bold asymmetric 2nd harmonic dominance (H2 > H3 and H2 >> Tape H2).
	if u2 <= u3*1.5 || u2/u1 < 0.08 {
		t.Fatalf("Tube lacks bold asymmetric 2nd harmonic: h2/h1=%.4f h3/h1=%.4f", u2/u1, u3/u1)
	}

	// 5. All modes keep DC blocked cleanly.
	for name, dc := range map[string]float64{"tape": tDC, "tapeBias": tbDC, "console": cDC, "tube": uDC} {
		if dc > 5e-4 {
			t.Fatalf("%s leaked DC offset: %.2e", name, dc)
		}
	}
}

func TestDriveStudioHeadBumpAirAndTapeDynamicHF(t *testing.T) {
	const rate = 48_000
	measureRMS := func(sp DriveStudioParams, gainDB, freqHz, amp float64) float64 {
		d, _ := NewDrive(rate)
		_ = d.SetParams(DriveParams{Shape: Soft, GainDB: gainDB, ToneHz: 20_000, Mix: 1})
		_ = d.SetStudio(sp)
		d.Reset()
		const warmup = 8_000
		const n = 8_000
		power := 0.0
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			out, _ := d.Process(in, in)
			if i >= warmup {
				power += float64(out) * float64(out)
			}
		}
		return math.Sqrt(power / n)
	}

	// 1. HeadBump boosts 85 Hz monotonically while leaving 1 kHz flat.
	low0 := measureRMS(DriveStudioParams{Mode: DriveTape, HeadBump: 0.0, Air: 0.5}, 0, 85, 0.15)
	low5 := measureRMS(DriveStudioParams{Mode: DriveTape, HeadBump: 0.5, Air: 0.5}, 0, 85, 0.15)
	low10 := measureRMS(DriveStudioParams{Mode: DriveTape, HeadBump: 1.0, Air: 0.5}, 0, 85, 0.15)
	mid0 := measureRMS(DriveStudioParams{Mode: DriveTape, HeadBump: 0.0, Air: 0.5}, 0, 1000, 0.15)
	mid10 := measureRMS(DriveStudioParams{Mode: DriveTape, HeadBump: 1.0, Air: 0.5}, 0, 1000, 0.15)
	boostDB := 20 * math.Log10(low10/low0)
	midDriftDB := math.Abs(20 * math.Log10(mid10/mid0))
	t.Logf("HeadBump 85Hz: 0=%.4f 0.5=%.4f 1.0=%.4f (+%.2fdB); 1kHz drift=%.3fdB", low0, low5, low10, boostDB, midDriftDB)
	if !(low5 > low0*1.15 && low10 > low5*1.15 && boostDB >= 4.0 && boostDB <= 6.5) {
		t.Fatalf("HeadBump 85 Hz boost out of range: +%.2f dB", boostDB)
	}
	if midDriftDB > 0.3 {
		t.Fatalf("HeadBump colored 1 kHz midband by %.3f dB", midDriftDB)
	}

	// 2. Air tilts high frequencies smoothly: Air=0 rolls off, Air=1 boosts.
	hfDark := measureRMS(DriveStudioParams{Mode: DriveTape, Air: 0.0}, 0, 10_000, 0.10)
	hfFlat := measureRMS(DriveStudioParams{Mode: DriveTape, Air: 0.5}, 0, 10_000, 0.10)
	hfBright := measureRMS(DriveStudioParams{Mode: DriveTape, Air: 1.0}, 0, 10_000, 0.10)
	t.Logf("Air 10kHz: dark=%.4f flat=%.4f bright=%.4f", hfDark, hfFlat, hfBright)
	if !(hfDark < hfFlat*0.75 && hfBright > hfFlat*1.25) {
		t.Fatalf("Air high-shelf ineffective: dark=%.4f flat=%.4f bright=%.4f", hfDark, hfFlat, hfBright)
	}

	// 3. Console adds subtle HF sheen at neutral Air=0.5 compared to Tube.
	consoleHF := measureRMS(DriveStudioParams{Mode: DriveConsole, Air: 0.5}, 0, 10_000, 0.08)
	tubeHF := measureRMS(DriveStudioParams{Mode: DriveTube, Air: 0.5}, 0, 10_000, 0.08)
	if consoleHF <= tubeHF*1.08 {
		t.Fatalf("Console lacks gentle HF sheen: console=%.4f tube=%.4f", consoleHF, tubeHF)
	}

	// 4. Magnetic tape dynamic HF softening: hot peaks soften 9 kHz more than quiet signals.
	quietRatio := measureRMS(DriveStudioParams{Mode: DriveTape, Air: 0.5}, 12, 9_000, 0.03) / 0.03
	hotRatio := measureRMS(DriveStudioParams{Mode: DriveTape, Air: 0.5}, 12, 9_000, 0.45) / 0.45
	t.Logf("Tape dynamic HF 9kHz gain ratio: quiet=%.3f hot=%.3f (drop=%.2fdB)",
		quietRatio, hotRatio, 20*math.Log10(quietRatio/hotRatio))
	if hotRatio >= quietRatio*0.80 {
		t.Fatalf("Tape dynamic HF softening too weak: quietRatio=%.3f hotRatio=%.3f", quietRatio, hotRatio)
	}
}

func TestDriveStudioLevelCompensationAliasRejectionAndStress(t *testing.T) {
	const rate = 48_000
	const amp = 0.251188643150958
	inputRMS := amp / math.Sqrt2

	// Musical level compensation across 0..36 dB for all studio modes.
	for _, mode := range []DriveMode{DriveTape, DriveConsole, DriveTube} {
		for _, gainDB := range []float64{0, 12, 24, 36} {
			d, _ := NewDrive(rate)
			_ = d.SetParams(DriveParams{Shape: Soft, GainDB: gainDB, ToneHz: 20_000, Mix: 1})
			_ = d.SetStudio(DriveStudioParams{Mode: mode, Air: 0.5})
			d.Reset()
			power := 0.0
			for i := 0; i < rate/2; i++ {
				in := float32(amp * detmath.Sin(2*math.Pi*1000*float64(i)/rate))
				out, _ := d.Process(in, -in)
				if i >= rate/4 {
					power += float64(out) * float64(out)
				}
			}
			rms := math.Sqrt(power / (rate / 4))
			diffDB := math.Abs(20 * math.Log10(rms/inputRMS))
			if diffDB > 3.5 {
				t.Errorf("mode %s gain=%g dB: RMS drift %.2f dB (rms=%.4f, in=%.4f)", mode, gainDB, diffDB, rms, inputRMS)
			}
		}
	}

	// Verify 2x oversampling suppresses 9 kHz -> 3 kHz 5th-harmonic aliasing on Tube/Tape.
	for _, mode := range []DriveMode{DriveTape, DriveTube} {
		d, _ := NewDrive(rate)
		_ = d.SetParams(DriveParams{Shape: Soft, GainDB: 18, ToneHz: 20_000, Mix: 1})
		_ = d.SetStudio(DriveStudioParams{Mode: mode, Bias: 0.4, Air: 0.5})
		d.Reset()
		var actualAlias, actualTone complex128
		for frame := 0; frame < 5_800; frame++ {
			in := amp * detmath.Sin(2*math.Pi*9_000*float64(frame)/rate)
			out, _ := d.Process(float32(in), 0)
			if frame < 1_000 {
				continue
			}
			alias := cmplx.Rect(1, -2*math.Pi*3_000*float64(frame)/rate)
			tone := cmplx.Rect(1, -2*math.Pi*9_000*float64(frame)/rate)
			actualAlias += complex(float64(out), 0) * alias
			actualTone += complex(float64(out), 0) * tone
		}
		aliasDBc := 20 * math.Log10(cmplx.Abs(actualAlias)/cmplx.Abs(actualTone))
		t.Logf("mode %s 9kHz -> 3kHz alias: %.2f dBc", mode, aliasDBc)
		if aliasDBc > -40 {
			t.Fatalf("mode %s excessive aliasing: %.2f dBc", mode, aliasDBc)
		}
	}

	// Extreme stress + fault recovery.
	d, _ := NewDrive(rate)
	_ = d.SetParams(DriveParams{Shape: Fold, GainDB: 36, ToneHz: 20_000, Mix: 1})
	_ = d.SetStudio(DriveStudioParams{Mode: DriveTube, HeadBump: 1, Bias: 1, Air: 1})
	d.Reset()
	for i := 0; i < 10_000; i++ {
		in := float32(0.95 * detmath.Sin(2*math.Pi*85*float64(i)/rate))
		l, r := d.Process(in, -in)
		if !finite(float64(l)) || !finite(float64(r)) || math.Abs(float64(l)) > 16 || math.Abs(float64(r)) > 16 {
			t.Fatalf("studio stress unstable at %d: (%g,%g)", i, l, r)
		}
	}
	d.Process(float32(math.NaN()), 0)
	if !d.Fault() {
		t.Fatal("studio drive did not fault on NaN")
	}
	d.Reset()
	if d.Fault() {
		t.Fatal("Reset did not clear fault")
	}
}

func isSubnormal64(v float64) bool {
	bits := math.Float64bits(v)
	return bits&0x7ff0000000000000 == 0 && bits&0x7fffffffffffffff != 0
}

func TestDriveStudioAirAndControlsNeverSubnormal(t *testing.T) {
	if !subnormal.Enabled {
		t.Skip("subnormal flushing disabled")
	}
	const rate = 48_000
	d, err := NewDrive(rate)
	if err != nil {
		t.Fatal(err)
	}
	p := DriveParams{Shape: Soft, GainDB: 14, ToneHz: 1_000, Mix: 1}
	if err := d.SetParams(p); err != nil {
		t.Fatal(err)
	}
	if err := d.SetStudio(DriveStudioParams{Mode: DriveTape, HeadBump: 0.8, Bias: 0.7, Air: 1.0}); err != nil {
		t.Fatal(err)
	}
	d.Reset()

	for frame := 0; frame < 6*rate; frame++ {
		if frame == rate/4 {
			// Glide Air, HeadBump, Bias, and Mix all to 0.
			p.Mix = 0
			if err := d.SetParams(p); err != nil {
				t.Fatal(err)
			}
			if err := d.SetStudio(DriveStudioParams{Mode: DriveTape, HeadBump: 0, Bias: 0, Air: 0}); err != nil {
				t.Fatal(err)
			}
		}
		var x float32
		if frame < rate/2 {
			x = float32(0.35 * detmath.Sin(2*math.Pi*220*float64(frame)/rate))
		}
		l, r := d.Process(x, -x)
		if subnormal.Is(l) || subnormal.Is(r) {
			t.Fatalf("frame %d emitted subnormal float32 (%g, %g)", frame, l, r)
		}
		if d.frames%subnormal.SweepFrames == 0 {
			s := &d.studio
			checks := []struct {
				name string
				val  float64
			}{
				{"air", s.air},
				{"headBump", s.headBump},
				{"bias", s.bias},
				{"sheen", s.sheen},
				{"tapeEnv.left", s.tapeEnv.left},
				{"tapeHFState.left", s.tapeHFState.left},
				{"dcOut.left", s.dcOut.left},
				{"airLP.left", s.airLP.left},
				{"toneState.left", s.toneState.left},
				{"bumpBPF.z1[0]", s.bumpBPF.z1[0]},
				{"bumpBPF.z2[0]", s.bumpBPF.z2[0]},
			}
			for _, ck := range checks {
				if isSubnormal64(ck.val) {
					t.Fatalf("frame %d studio.%s stalled as float64 subnormal: %g", frame, ck.name, ck.val)
				}
			}
		}
	}
	if d.studio.air != 0 {
		t.Fatalf("studio.air did not settle to exact 0 after Air->0 automation: %g", d.studio.air)
	}
}

func TestDriveExciterHarmonics(t *testing.T) {
	// A single test tone isolates new harmonics from the latency-aligned dry signal.
	const rate = 48000
	measure := func(hz int, mix float64) (float64, float64) {
		t.Helper()
		d, err := NewDrive(rate)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultDriveParams()
		p.GainDB, p.ToneHz, p.Mix = 15, 18000, mix
		if err = d.SetParamsImmediate(p); err != nil {
			t.Fatal(err)
		}
		if err = d.SetStudio(DriveStudioParams{Mode: DriveExciter, Air: 0.5}); err != nil {
			t.Fatal(err)
		}
		var bins [2]complex128
		input := func(i int) float32 { return float32(0.2 * math.Sin(2*math.Pi*float64(hz*i)/rate)) }
		for i := 0; i < rate/2; i++ {
			l, r := d.Process(input(i), 0)
			if r != 0 || d.Fault() {
				t.Fatal("channel leak or fault")
			}
			if i < rate/4 {
				continue
			}
			delta := float64(l) - float64(input(i-DriveLatencyFrames))
			if mix == 0 && delta != 0 {
				t.Fatalf("dry changed at frame %d", i)
			}
			for k := range bins {
				bins[k] += complex(delta, 0) * cmplx.Rect(1, -2*math.Pi*float64((k+1)*hz*i)/rate)
			}
		}
		return 8 * cmplx.Abs(bins[0]) / rate, 8 * cmplx.Abs(bins[1]) / rate
	}
	measure(4000, 0)
	fundamental, harmonic := measure(4000, 1)
	_, bass := measure(100, 1)
	t.Logf("4 kHz residual %.7f, 8 kHz harmonic %.7f, 200 Hz harmonic %.7f", fundamental, harmonic, bass)
	if !(harmonic > 0.005 && fundamental < 0.0001 && bass < 0.00001) {
		t.Fatal("expected isolated high-band excitation")
	}
}
