//go:build !tinygo

package drum

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestStudioDrumLegacyBitIdentity(t *testing.T) {
	a, err := New(48_000, 42)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(48_000, 42)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetStudio(DefaultStudioParams()); err != nil {
		t.Fatal(err)
	}
	if b.studioActive() {
		t.Fatal("default studio params must leave studio engine inactive")
	}
	a.Hit(BD, 110, false)
	b.Hit(BD, 110, false)
	a.Hit(SD, 96, false)
	b.Hit(SD, 96, false)
	a.Hit(CH, 80, false)
	b.Hit(CH, 80, false)
	for i := 0; i < 4800; i++ {
		al, ar := a.NextStereo()
		bl, br := b.NextStereo()
		if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
			t.Fatalf("sample %d mismatch: legacy=(%v,%v) default-studio=(%v,%v)", i, al, ar, bl, br)
		}
	}
}

func TestStudioDrumKitsFiniteAllocFreeAndDeterministic(t *testing.T) {
	kits := []StudioKit{KitStudio, KitVintage, KitRock, KitTight, KitJazz}
	for _, kitKind := range kits {
		p := DefaultStudioParams()
		p.Kit = kitKind
		k1, err := New(48_000, 1234)
		if err != nil {
			t.Fatal(err)
		}
		k2, err := New(48_000, 1234)
		if err != nil {
			t.Fatal(err)
		}
		if err := k1.SetStudio(p); err != nil {
			t.Fatalf("%s: %v", kitKind, err)
		}
		if err := k2.SetStudio(p); err != nil {
			t.Fatalf("%s: %v", kitKind, err)
		}
		var maxPeak float64
		for lane := Lane(0); lane < LaneCount; lane++ {
			k1.Hit(lane, 108, false)
			k2.Hit(lane, 108, false)
			for i := 0; i < 2400; i++ {
				l1, r1 := k1.NextStereo()
				l2, r2 := k2.NextStereo()
				if math.Float32bits(l1) != math.Float32bits(l2) || math.Float32bits(r1) != math.Float32bits(r2) {
					t.Fatalf("%s lane %s sample %d not deterministic", kitKind, Names[lane], i)
				}
				for _, x := range [...]float32{l1, r1} {
					if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
						t.Fatalf("%s lane %s sample %d non-finite: %v", kitKind, Names[lane], i, x)
					}
					if a := math.Abs(float64(x)); a > maxPeak {
						maxPeak = a
					}
				}
			}
		}
		if maxPeak < 0.05 || maxPeak > 1.05 {
			t.Fatalf("%s peak out of sane range: %.4f", kitKind, maxPeak)
		}
	}

	k, err := New(48_000, 99)
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultStudioParams()
	p.Kit = KitStudio
	if err := k.SetStudio(p); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		k.Hit(BD, 100, false)
		k.Hit(SD, 96, false)
		k.Hit(CH, 80, false)
		for i := 0; i < 128; i++ {
			_, _ = k.NextStereo()
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/run, got %.2f", allocs)
	}
}

func TestStudioDrumVelocityAndStereoImaging(t *testing.T) {
	renderHit := func(lane Lane, vel uint8, room float64) (lRMS, rRMS, corr, tailRMS float64) {
		k, err := New(48_000, 7)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultStudioParams()
		p.Kit = KitStudio
		p.Room = room
		p.Width = 0.85
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		k.Hit(lane, vel, false)
		var sumL, sumR, sumLR, sumTail float64
		n := 44000
		for i := 0; i < n; i++ {
			l, r := k.NextStereo()
			lf, rf := float64(l), float64(r)
			sumL += lf * lf
			sumR += rf * rf
			sumLR += lf * rf
			if i >= 24000 {
				sumTail += 0.5 * (lf*lf + rf*rf)
			}
		}
		lRMS = math.Sqrt(sumL / float64(n))
		rRMS = math.Sqrt(sumR / float64(n))
		if sumL > 0 && sumR > 0 {
			corr = sumLR / math.Sqrt(sumL*sumR)
		}
		tailRMS = math.Sqrt(sumTail / float64(n-24000))
		return lRMS, rRMS, corr, tailRMS
	}

	// Kick & snare stay centered and phase coherent.
	_, _, kickCorr, _ := renderHit(BD, 110, 0.0)
	if kickCorr < 0.95 {
		t.Fatalf("expected kick center correlation > 0.95, got %.3f", kickCorr)
	}
	_, _, snareCorr, _ := renderHit(SD, 110, 0.0)
	if snareCorr < 0.95 {
		t.Fatalf("expected snare center correlation > 0.95, got %.3f", snareCorr)
	}

	// Hats lean left, ride leans right.
	chL, chR, _, _ := renderHit(CH, 100, 0.0)
	if !(chL > chR*1.4) {
		t.Fatalf("expected hi-hat panned left: L=%.5f R=%.5f", chL, chR)
	}
	rbL, rbR, _, _ := renderHit(CB, 100, 0.0)
	if !(rbR > rbL*1.4) {
		t.Fatalf("expected ride panned right: L=%.5f R=%.5f", rbL, rbR)
	}

	// Soft ghost note is significantly quieter than loud snare hit.
	ghostL, _, _, _ := renderHit(SD, 32, 0.0)
	loudL, _, _, _ := renderHit(SD, 120, 0.0)
	if !(loudL > ghostL*3.0) {
		t.Fatalf("expected loud snare > 3x ghost note: ghost=%.5f loud=%.5f", ghostL, loudL)
	}

	// Room mic adds measurable stereo tail energy.
	_, _, _, dryTail := renderHit(SD, 110, 0.0)
	_, _, _, wetTail := renderHit(SD, 110, 0.7)
	if !(wetTail > dryTail*1.8) {
		t.Fatalf("expected room mic tail > 1.8x dry tail: dry=%.6f wet=%.6f", dryTail, wetTail)
	}

	// CH chokes OH cleanly.
	k, _ := New(48_000, 11)
	p := DefaultStudioParams()
	p.Kit = KitStudio
	p.Room = 0
	if err := k.SetStudio(p); err != nil {
		t.Fatal(err)
	}
	k.Hit(OH, 110, false)
	for i := 0; i < 4000; i++ {
		_, _ = k.NextStereo()
	}
	k.Hit(CH, 80, false)
	for i := 0; i < 6000; i++ {
		_, _ = k.NextStereo()
	}
	var afterChoke float64
	for i := 0; i < 2000; i++ {
		l, r := k.NextStereo()
		afterChoke += float64(l)*float64(l) + float64(r)*float64(r)
	}
	kOpen, _ := New(48_000, 11)
	_ = kOpen.SetStudio(p)
	kOpen.Hit(OH, 110, false)
	for i := 0; i < 10000; i++ {
		_, _ = kOpen.NextStereo()
	}
	var withoutChoke float64
	for i := 0; i < 2000; i++ {
		l, r := kOpen.NextStereo()
		withoutChoke += float64(l)*float64(l) + float64(r)*float64(r)
	}
	if !(afterChoke < withoutChoke*0.25) {
		t.Fatalf("expected CH to choke OH: choked=%.6f open=%.6f", afterChoke, withoutChoke)
	}
}

func TestStudioDrumExistingKitsBitIdentity(t *testing.T) {
	hashKit := func(rate int, p StudioParams) uint64 {
		k, err := New(rate, 2026)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		var h uint64 = 14695981039346656037
		mix := func(v uint32) {
			h ^= uint64(v)
			h *= 1099511628211
		}
		for lane := Lane(0); lane < LaneCount; lane++ {
			k.Hit(lane, uint8(70+(int(lane)*5)%55), lane%4 == 0)
			for i := 0; i < 600; i++ {
				l, r := k.NextStereo()
				mix(math.Float32bits(l))
				mix(math.Float32bits(r))
			}
			k.Hit(lane, 112, false)
			for i := 0; i < 1200; i++ {
				l, r := k.NextStereo()
				mix(math.Float32bits(l))
				mix(math.Float32bits(r))
			}
		}
		for i := 0; i < rate; i++ {
			l, r := k.NextStereo()
			mix(math.Float32bits(l))
			mix(math.Float32bits(r))
		}
		return h
	}

	legacyNonDefault := DefaultStudioParams()
	legacyNonDefault.Room = 0.62
	legacyNonDefault.Punch = 0.71

	// Golden hashes recorded against pre-change studio_enabled.go across all 3 rates.
	cases := []struct {
		rate int
		name string
		p    StudioParams
		want uint64
	}{
		{44100, "legacy-default", DefaultStudioParams(), 0x0fd4a2f05264b68b},
		{44100, "legacy-custom", legacyNonDefault, 0x4aa390fe584ffc47},
		{44100, "studio", StudioParams{Kit: KitStudio, Room: 0.35, Punch: 0.45, Width: 0.7, Tightness: 0.5, Tone: 0.5}, 0x890cc41da6035826},
		{44100, "vintage", StudioParams{Kit: KitVintage, Room: 0.45, Punch: 0.55, Width: 0.65, Tightness: 0.4, Tone: 0.45}, 0x68c069bed63d64db},
		{44100, "rock", StudioParams{Kit: KitRock, Room: 0.50, Punch: 0.60, Width: 0.80, Tightness: 0.35, Tone: 0.60}, 0x0fb2fc0c1141c852},
		{44100, "tight", StudioParams{Kit: KitTight, Room: 0.25, Punch: 0.50, Width: 0.60, Tightness: 0.75, Tone: 0.55}, 0x643bb2e0919d8755},
		{44100, "jazz", StudioParams{Kit: KitJazz, Room: 0.48, Punch: 0.35, Width: 0.75, Tightness: 0.42, Tone: 0.52}, 0xa3f038667b41a0c2},

		{48000, "legacy-default", DefaultStudioParams(), 0xfdf9e5bffdb98495},
		{48000, "legacy-custom", legacyNonDefault, 0x63f0b4bfa713ce7e},
		{48000, "studio", StudioParams{Kit: KitStudio, Room: 0.35, Punch: 0.45, Width: 0.7, Tightness: 0.5, Tone: 0.5}, 0xe1e20bb109c676cf},
		{48000, "vintage", StudioParams{Kit: KitVintage, Room: 0.45, Punch: 0.55, Width: 0.65, Tightness: 0.4, Tone: 0.45}, 0x8f0f5cbf7225b60c},
		{48000, "rock", StudioParams{Kit: KitRock, Room: 0.50, Punch: 0.60, Width: 0.80, Tightness: 0.35, Tone: 0.60}, 0x69cf5837385f4735},
		{48000, "tight", StudioParams{Kit: KitTight, Room: 0.25, Punch: 0.50, Width: 0.60, Tightness: 0.75, Tone: 0.55}, 0x5c826ca99dd2066b},
		{48000, "jazz", StudioParams{Kit: KitJazz, Room: 0.48, Punch: 0.35, Width: 0.75, Tightness: 0.42, Tone: 0.52}, 0xbfcd32d52e655e31},

		{96000, "legacy-default", DefaultStudioParams(), 0xe2be2d45d97e5b6b},
		{96000, "legacy-custom", legacyNonDefault, 0xf75ef025c8a4a98d},
		{96000, "studio", StudioParams{Kit: KitStudio, Room: 0.35, Punch: 0.45, Width: 0.7, Tightness: 0.5, Tone: 0.5}, 0xf009e7291999f8a2},
		{96000, "vintage", StudioParams{Kit: KitVintage, Room: 0.45, Punch: 0.55, Width: 0.65, Tightness: 0.4, Tone: 0.45}, 0x8f466bbbc36945c1},
		{96000, "rock", StudioParams{Kit: KitRock, Room: 0.50, Punch: 0.60, Width: 0.80, Tightness: 0.35, Tone: 0.60}, 0x8ff9e9d972cab607},
		{96000, "tight", StudioParams{Kit: KitTight, Room: 0.25, Punch: 0.50, Width: 0.60, Tightness: 0.75, Tone: 0.55}, 0x9db1377ea0fa8e38},
		{96000, "jazz", StudioParams{Kit: KitJazz, Room: 0.48, Punch: 0.35, Width: 0.75, Tightness: 0.42, Tone: 0.52}, 0x2a4cf8b377ada9e4},
	}
	for _, tc := range cases {
		got := hashKit(tc.rate, tc.p)
		if got != tc.want {
			t.Errorf("rate=%d kit=%s bit-identity broken: got 0x%016x want 0x%016x", tc.rate, tc.name, got, tc.want)
		}
	}
}

func TestStudioDrumModernKitsParseAndValidate(t *testing.T) {
	wantNames := []string{"legacy", "studio", "vintage", "rock", "tight", "jazz", "trap", "club", "lofi", "cinematic"}
	if int(KitCount) != len(wantNames) {
		t.Fatalf("KitCount=%d want %d", KitCount, len(wantNames))
	}
	for i, want := range wantNames {
		if StudioKitNames[i] != want {
			t.Fatalf("StudioKitNames[%d]=%q want %q", i, StudioKitNames[i], want)
		}
		got, ok := ParseStudioKit(want)
		if !ok || int(got) != i || got.String() != want {
			t.Fatalf("ParseStudioKit(%q) = (%v, %v, %q)", want, got, ok, got.String())
		}
		p := DefaultStudioParams()
		p.Kit = StudioKit(i)
		if err := p.Validate(); err != nil {
			t.Fatalf("Validate(%q): %v", want, err)
		}
	}
	if _, ok := ParseStudioKit("nonexistent"); ok {
		t.Fatal("expected ParseStudioKit to reject unknown kit name")
	}
	if KitCount.String() != "unknown" {
		t.Fatalf("KitCount.String() = %q want unknown", KitCount.String())
	}
	bad := DefaultStudioParams()
	bad.Kit = KitCount
	if err := bad.Validate(); err == nil {
		t.Fatal("expected Validate to reject KitCount")
	}
}

func TestStudioDrumModernKitsDeterminismResetAndAllocFree(t *testing.T) {
	modernKits := []StudioKit{KitTrap, KitClub, KitLoFi, KitCinematic}
	rates := []int{44100, 48000, 96000}

	for _, kitKind := range modernKits {
		p := DefaultStudioParams()
		p.Kit = kitKind

		for _, rate := range rates {
			k1, err := New(rate, 777)
			if err != nil {
				t.Fatal(err)
			}
			k2, err := New(rate, 777)
			if err != nil {
				t.Fatal(err)
			}
			if err := k1.SetStudio(p); err != nil {
				t.Fatal(err)
			}
			if err := k2.SetStudio(p); err != nil {
				t.Fatal(err)
			}

			runPass := func(k *Kit) ([]uint32, []uint32) {
				nPerLane := rate / 40 // 25 ms per lane hit + retrigger
				outL := make([]uint32, 0, int(LaneCount)*nPerLane*2)
				outR := make([]uint32, 0, int(LaneCount)*nPerLane*2)
				for lane := Lane(0); lane < LaneCount; lane++ {
					k.Hit(lane, 108, lane == BD)
					for i := 0; i < nPerLane; i++ {
						l, r := k.NextStereo()
						outL = append(outL, math.Float32bits(l))
						outR = append(outR, math.Float32bits(r))
					}
					k.Hit(lane, 92, false)
					if lane == OH {
						k.Hit(CH, 84, false)
					}
					for i := 0; i < nPerLane; i++ {
						l, r := k.NextStereo()
						outL = append(outL, math.Float32bits(l))
						outR = append(outR, math.Float32bits(r))
					}
				}
				return outL, outR
			}

			l1, r1 := runPass(k1)
			l2, r2 := runPass(k2)
			for i := range l1 {
				if l1[i] != l2[i] || r1[i] != r2[i] {
					t.Fatalf("%s@%d sample %d not deterministic across instances", kitKind, rate, i)
				}
			}

			// Reset must reproduce exact bits.
			k1.Reset()
			l3, r3 := runPass(k1)
			for i := range l1 {
				if l1[i] != l3[i] || r1[i] != r3[i] {
					t.Fatalf("%s@%d sample %d not bit-identical after Reset()", kitKind, rate, i)
				}
			}
		}

		// 0 allocs/run check for each modern kit.
		k, err := New(48000, 99)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		allocs := testing.AllocsPerRun(50, func() {
			k.Hit(BD, 110, false)
			k.Hit(SD, 100, false)
			k.Hit(CH, 88, false)
			k.Hit(CB, 96, false)
			k.Hit(CP, 98, false)
			k.Hit(LT, 102, false)
			for i := 0; i < 128; i++ {
				_, _ = k.NextStereo()
			}
			k.NoteOff(OH)
		})
		if allocs != 0 {
			t.Fatalf("%s: expected 0 allocs/run, got %.2f", kitKind, allocs)
		}
	}
}

func TestStudioDrumModernKitsHeadroomDCAndSubnormals(t *testing.T) {
	modernKits := []StudioKit{KitTrap, KitClub, KitLoFi, KitCinematic}
	const rate = 48000

	for _, kitKind := range modernKits {
		p := DefaultStudioParams()
		p.Kit = kitKind

		// Check every individual lane for finiteness, sane peak, musical RMS, and low DC.
		for lane := Lane(0); lane < LaneCount; lane++ {
			k, err := New(rate, 404)
			if err != nil {
				t.Fatal(err)
			}
			if err := k.SetStudio(p); err != nil {
				t.Fatal(err)
			}
			k.Hit(lane, 112, false)
			var peak, sumSq, sumL, sumR float64
			n := rate / 2 // 500 ms window
			for i := 0; i < n; i++ {
				l, r := k.NextStereo()
				for _, x := range [...]float32{l, r} {
					if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
						t.Fatalf("%s lane %s sample %d non-finite: %v", kitKind, Names[lane], i, x)
					}
					if subnormal.Is(x) {
						t.Fatalf("%s lane %s sample %d subnormal: %g", kitKind, Names[lane], i, x)
					}
					a := math.Abs(float64(x))
					if a > peak {
						peak = a
					}
				}
				lf, rf := float64(l), float64(r)
				sumSq += 0.5 * (lf*lf + rf*rf)
				sumL += lf
				sumR += rf
			}
			rms := math.Sqrt(sumSq / float64(n))
			dc := max(math.Abs(sumL/float64(n)), math.Abs(sumR/float64(n)))
			t.Logf("%-10s %-2s peak=%.3f rms=%.4f (%.1f dBFS) dc=%.6f", kitKind, Names[lane], peak, rms, 20*math.Log10(max(rms, 1e-9)), dc)
			if peak < 0.05 || peak > 1.05 {
				t.Errorf("%s lane %s peak out of range [0.05, 1.05]: %.4f", kitKind, Names[lane], peak)
			}
			if rms < 0.004 || rms > 0.55 {
				t.Errorf("%s lane %s RMS out of musical range: %.5f", kitKind, Names[lane], rms)
			}
			if dc > 0.005 {
				t.Errorf("%s lane %s DC offset too high: %.6f", kitKind, Names[lane], dc)
			}
		}

		// Extreme parameter combinations & dense simultaneous hits stay bounded.
		extremes := []StudioParams{
			{Kit: kitKind, Room: 0, Punch: 0, Width: 0, Tightness: 0, Tone: 0},
			{Kit: kitKind, Room: 1, Punch: 1, Width: 1, Tightness: 1, Tone: 1},
			{Kit: kitKind, Room: 1, Punch: 0, Width: 1, Tightness: 0, Tone: 1},
		}
		for _, ep := range extremes {
			k, err := New(rate, 505)
			if err != nil {
				t.Fatal(err)
			}
			if err := k.SetStudio(ep); err != nil {
				t.Fatal(err)
			}
			for lane := Lane(0); lane < LaneCount; lane++ {
				k.Hit(lane, 127, true)
			}
			var peak float64
			for i := 0; i < 4800; i++ {
				l, r := k.NextStereo()
				for _, x := range [...]float32{l, r} {
					if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
						t.Fatalf("%s extreme %+v non-finite at %d", kitKind, ep, i)
					}
					if a := math.Abs(float64(x)); a > peak {
						peak = a
					}
				}
			}
			if peak < 0.05 || peak > 1.05 {
				t.Errorf("%s extreme %+v dense peak out of [0.05, 1.05]: %.4f", kitKind, ep, peak)
			}
		}

		// Long 6-second decay tail: zero subnormal float32 outputs!
		k, err := New(rate, 606)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		k.Hit(BD, 118, false)
		k.Hit(SD, 110, false)
		k.Hit(OH, 100, false)
		k.Hit(LT, 108, false)
		k.Hit(CB, 104, false)
		k.Hit(CY, 112, false)
		for i := 0; i < rate*6; i++ {
			l, r := k.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("%s tail sample %d non-finite", kitKind, i)
			}
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("%s tail sample %d produced subnormal float32: (%g, %g)", kitKind, i, l, r)
			}
		}
	}
}

func TestStudioDrumModernKitsAcousticFingerprints(t *testing.T) {
	const rate = 48000

	renderMono := func(p StudioParams, lane Lane, vel uint8, n int) ([]float64, []float64) {
		k, err := New(rate, 909)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		k.Hit(lane, vel, false)
		left := make([]float64, n)
		right := make([]float64, n)
		for i := 0; i < n; i++ {
			l, r := k.NextStereo()
			left[i], right[i] = float64(l), float64(r)
		}
		return left, right
	}

	windowRMS := func(l, r []float64, start, end int) float64 {
		var sum float64
		for i := start; i < end; i++ {
			sum += 0.5 * (l[i]*l[i] + r[i]*r[i])
		}
		return math.Sqrt(sum / float64(end-start))
	}

	// DFT power at frequency fHz over Hann-windowed mono slice.
	bandPower := func(buf []float64, fHz float64) float64 {
		n := len(buf)
		var re, im float64
		for i, x := range buf {
			w := 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
			ang := 2 * math.Pi * fHz * float64(i) / float64(rate)
			re += x * w * math.Cos(ang)
			im += x * w * math.Sin(ang)
		}
		return math.Sqrt(re*re+im*im) / float64(n)
	}

	// Estimate spectral centroid (Hz) over [100 Hz .. 18 kHz] at 100 Hz steps.
	spectralCentroid := func(l, r []float64, start, end int) float64 {
		n := end - start
		mono := make([]float64, n)
		for i := 0; i < n; i++ {
			mono[i] = 0.5 * (l[start+i] + r[start+i])
		}
		var num, den float64
		for f := 100.0; f <= 18000.0; f += 100.0 {
			mag := bandPower(mono, f)
			p := mag * mag
			num += f * p
			den += p
		}
		if den == 0 {
			return 0
		}
		return num / den
	}

	// 1. All 4 modern kicks settle cleanly near 55 Hz (A1).
	for _, kitKind := range []StudioKit{KitTrap, KitClub, KitLoFi, KitCinematic} {
		p := DefaultStudioParams()
		p.Kit = kitKind
		p.Room = 0.0 // dry pitch check
		l, r := renderMono(p, BD, 112, rate/2)
		// Analyze settled body window: 75 ms .. 240 ms.
		start := int(0.075 * rate)
		end := int(0.240 * rate)
		mono := make([]float64, end-start)
		for i := range mono {
			mono[i] = 0.5 * (l[start+i] + r[start+i])
		}
		bestF, bestMag := 0.0, 0.0
		for f := 40.0; f <= 80.0; f += 0.25 {
			mag := bandPower(mono, f)
			if mag > bestMag {
				bestMag = mag
				bestF = f
			}
		}
		t.Logf("kick settled pitch: %-10s peak=%.2f Hz (target 55.00 Hz A1)", kitKind, bestF)
		if math.Abs(bestF-55.0) > 2.5 {
			t.Errorf("%s BD did not settle near 55 Hz A1: got %.2f Hz", kitKind, bestF)
		}
	}

	// 2. Trap BD sustain is significantly longer than Club & Studio BD, scales with tightness,
	// and has warm 2nd (110 Hz) & 3rd (165 Hz) harmonics for laptop translation.
	pTrap := DefaultStudioParams()
	pTrap.Kit = KitTrap
	pClub := DefaultStudioParams()
	pClub.Kit = KitClub
	pStudio := DefaultStudioParams()
	pStudio.Kit = KitStudio

	trapBDL, trapBDR := renderMono(pTrap, BD, 112, rate)
	clubBDL, clubBDR := renderMono(pClub, BD, 112, rate)
	studioBDL, studioBDR := renderMono(pStudio, BD, 112, rate)

	trapSustain := windowRMS(trapBDL, trapBDR, int(0.22*rate), int(0.65*rate))
	clubSustain := windowRMS(clubBDL, clubBDR, int(0.22*rate), int(0.65*rate))
	studioSustain := windowRMS(studioBDL, studioBDR, int(0.22*rate), int(0.65*rate))
	t.Logf("BD sustain RMS (220..650ms): trap=%.5f club=%.5f studio=%.5f", trapSustain, clubSustain, studioSustain)
	if !(trapSustain > clubSustain*2.0 && trapSustain > studioSustain*2.0) {
		t.Errorf("expected trap 808 BD sustain > 2x club & studio: trap=%.5f club=%.5f studio=%.5f", trapSustain, clubSustain, studioSustain)
	}

	pTrapLoose := pTrap
	pTrapLoose.Tightness = 0.1
	pTrapTight := pTrap
	pTrapTight.Tightness = 0.9
	looseL, looseR := renderMono(pTrapLoose, BD, 112, rate)
	tightL, tightR := renderMono(pTrapTight, BD, 112, rate)
	looseSustain := windowRMS(looseL, looseR, int(0.30*rate), int(0.80*rate))
	tightSustain := windowRMS(tightL, tightR, int(0.30*rate), int(0.80*rate))
	t.Logf("Trap BD tightness scaling (300..800ms): loose=%.5f tight=%.5f", looseSustain, tightSustain)
	if !(looseSustain > tightSustain*1.8) {
		t.Errorf("expected trap 808 BD sustain to scale with tightness: loose=%.5f tight=%.5f", looseSustain, tightSustain)
	}

	// Check 2nd & 3rd harmonic presence on Trap 808 BD (60..220 ms).
	trapBody := make([]float64, int(0.16*rate))
	for i := range trapBody {
		idx := int(0.06*rate) + i
		trapBody[i] = 0.5 * (trapBDL[idx] + trapBDR[idx])
	}
	h1 := bandPower(trapBody, 55.0)
	h2 := bandPower(trapBody, 110.0)
	h3 := bandPower(trapBody, 165.0)
	t.Logf("Trap 808 BD harmonics: H1(55Hz)=%.5f H2(110Hz)=%.5f (%.1fdB) H3(165Hz)=%.5f (%.1fdB)",
		h1, h2, 20*math.Log10(h2/max(h1, 1e-9)), h3, 20*math.Log10(h3/max(h1, 1e-9)))
	if !(h1 > h2 && h2 > h1*0.08 && h3 > h1*0.05) {
		t.Errorf("expected trap 808 BD fundamental dominant with audible H2/H3 warmth: H1=%.5f H2=%.5f H3=%.5f", h1, h2, h3)
	}

	// 3. LoFi hat spectral centroid is clearly darker than Club & Trap.
	pLoFi := DefaultStudioParams()
	pLoFi.Kit = KitLoFi
	lofiCHL, lofiCHR := renderMono(pLoFi, CH, 108, int(0.15*rate))
	clubCHL, clubCHR := renderMono(pClub, CH, 108, int(0.15*rate))
	trapCHL, trapCHR := renderMono(pTrap, CH, 108, int(0.15*rate))

	lofiCentroid := spectralCentroid(lofiCHL, lofiCHR, 0, int(0.08*rate))
	clubCentroid := spectralCentroid(clubCHL, clubCHR, 0, int(0.08*rate))
	trapCentroid := spectralCentroid(trapCHL, trapCHR, 0, int(0.08*rate))
	t.Logf("CH spectral centroid: lofi=%.0f Hz, club=%.0f Hz, trap=%.0f Hz", lofiCentroid, clubCentroid, trapCentroid)
	if !(lofiCentroid < clubCentroid*0.72 && lofiCentroid < trapCentroid*0.72) {
		t.Errorf("expected lofi CH centroid much darker than club & trap: lofi=%.0f club=%.0f trap=%.0f", lofiCentroid, clubCentroid, trapCentroid)
	}

	// 4. Cinematic room tail is significantly longer than Trap & LoFi.
	pCine := DefaultStudioParams()
	pCine.Kit = KitCinematic
	pCine.Room = 0.55
	pTrapRoom := pTrap
	pTrapRoom.Room = 0.55
	pLoFiRoom := pLoFi
	pLoFiRoom.Room = 0.55

	cineSDL, cineSDR := renderMono(pCine, SD, 112, 2*rate)
	trapSDL, trapSDR := renderMono(pTrapRoom, SD, 112, 2*rate)
	lofiSDL, lofiSDR := renderMono(pLoFiRoom, SD, 112, 2*rate)

	cineTail := windowRMS(cineSDL, cineSDR, int(0.75*rate), int(1.65*rate))
	trapTail := windowRMS(trapSDL, trapSDR, int(0.75*rate), int(1.65*rate))
	lofiTail := windowRMS(lofiSDL, lofiSDR, int(0.75*rate), int(1.65*rate))
	t.Logf("SD room tail RMS (0.75..1.65s): cinematic=%.6f trap=%.6f lofi=%.6f", cineTail, trapTail, lofiTail)
	if !(cineTail > trapTail*4.0 && cineTail > lofiTail*3.0) {
		t.Errorf("expected cinematic room tail much longer than trap & lofi: cine=%.6f trap=%.6f lofi=%.6f", cineTail, trapTail, lofiTail)
	}

	// 5. Trap CB (tuned 808 cowbell) vs Club CB (bright 909 ride).
	trapCBL, trapCBR := renderMono(pTrap, CB, 110, int(0.25*rate))
	clubCBL, clubCBR := renderMono(pClub, CB, 110, int(0.25*rate))
	trapCBCent := spectralCentroid(trapCBL, trapCBR, 0, int(0.18*rate))
	clubCBCent := spectralCentroid(clubCBL, clubCBR, 0, int(0.18*rate))
	t.Logf("CB spectral centroid: trap(808 cowbell)=%.0f Hz, club(909 ride)=%.0f Hz", trapCBCent, clubCBCent)
	if !(clubCBCent > trapCBCent*2.0) {
		t.Errorf("expected club 909 ride centroid > 2x trap 808 cowbell: trap=%.0f club=%.0f", trapCBCent, clubCBCent)
	}

	// 6. Trap CP has wide stereo width at Width=0.85 and collapses cleanly at Width=0.
	pTrapWide := pTrap
	pTrapWide.Room = 0.0
	pTrapWide.Width = 0.85
	cpWL, cpWR := renderMono(pTrapWide, CP, 112, int(0.25*rate))
	var sumL, sumR, sumLR float64
	for i := range cpWL {
		sumL += cpWL[i] * cpWL[i]
		sumR += cpWR[i] * cpWR[i]
		sumLR += cpWL[i] * cpWR[i]
	}
	wideCorr := sumLR / math.Sqrt(sumL*sumR)

	pTrapMono := pTrapWide
	pTrapMono.Width = 0.0
	cpML, cpMR := renderMono(pTrapMono, CP, 112, int(0.25*rate))
	sumL, sumR, sumLR = 0, 0, 0
	for i := range cpML {
		sumL += cpML[i] * cpML[i]
		sumR += cpMR[i] * cpMR[i]
		sumLR += cpML[i] * cpMR[i]
	}
	monoCorr := sumLR / math.Sqrt(sumL*sumR)
	t.Logf("Trap CP stereo correlation: wide=%.3f mono=%.4f", wideCorr, monoCorr)
	if !(wideCorr < 0.85 && monoCorr > 0.99) {
		t.Errorf("expected wide trap clap (<0.85) collapsing to mono (>0.99): wide=%.3f mono=%.4f", wideCorr, monoCorr)
	}

	// 7. CH cleanly chokes OH on all 4 modern kits.
	for _, kitKind := range []StudioKit{KitTrap, KitClub, KitLoFi, KitCinematic} {
		p := DefaultStudioParams()
		p.Kit = kitKind
		p.Room = 0
		kChoked, _ := New(rate, 17)
		_ = kChoked.SetStudio(p)
		kChoked.Hit(OH, 110, false)
		for i := 0; i < 3600; i++ {
			_, _ = kChoked.NextStereo()
		}
		kChoked.Hit(CH, 82, false)
		for i := 0; i < 6000; i++ {
			_, _ = kChoked.NextStereo()
		}
		var chokedE float64
		for i := 0; i < 2400; i++ {
			l, r := kChoked.NextStereo()
			chokedE += float64(l)*float64(l) + float64(r)*float64(r)
		}

		kOpen, _ := New(rate, 17)
		_ = kOpen.SetStudio(p)
		kOpen.Hit(OH, 110, false)
		for i := 0; i < 9600; i++ {
			_, _ = kOpen.NextStereo()
		}
		var openE float64
		for i := 0; i < 2400; i++ {
			l, r := kOpen.NextStereo()
			openE += float64(l)*float64(l) + float64(r)*float64(r)
		}
		if !(chokedE < openE*0.25) {
			t.Errorf("%s: expected CH to choke OH: choked=%.6f open=%.6f", kitKind, chokedE, openE)
		}
	}

	// 8. Snare voicing: Trap snare is brighter/snappier than LoFi dusty paper-snare.
	pTrapDry := pTrap
	pTrapDry.Room = 0
	pLoFiDry := pLoFi
	pLoFiDry.Room = 0
	trapSDDryL, trapSDDryR := renderMono(pTrapDry, SD, 112, int(0.18*rate))
	lofiSDDryL, lofiSDDryR := renderMono(pLoFiDry, SD, 112, int(0.18*rate))
	trapSDCent := spectralCentroid(trapSDDryL, trapSDDryR, 0, int(0.12*rate))
	lofiSDCent := spectralCentroid(lofiSDDryL, lofiSDDryR, 0, int(0.12*rate))
	t.Logf("SD spectral centroid: trap=%.0f Hz, lofi=%.0f Hz", trapSDCent, lofiSDCent)
	if !(trapSDCent > lofiSDCent*1.4) {
		t.Errorf("expected trap snare brighter than lofi dusty snare: trap=%.0f lofi=%.0f", trapSDCent, lofiSDCent)
	}

	// 9. Cinematic floor taiko / concert tom (LT) sustains much longer than Trap & LoFi LT,
	// and exhibits scoring-stage stereo width at Width=0.85 while collapsing at Width=0.
	pCineDry := pCine
	pCineDry.Room = 0
	pCineDry.Width = 0.85
	cineLTL, cineLTR := renderMono(pCineDry, LT, 112, rate)
	trapLTL, trapLTR := renderMono(pTrapDry, LT, 112, rate)
	lofiLTL, lofiLTR := renderMono(pLoFiDry, LT, 112, rate)
	cineLTSust := windowRMS(cineLTL, cineLTR, int(0.30*rate), int(0.85*rate))
	trapLTSust := windowRMS(trapLTL, trapLTR, int(0.30*rate), int(0.85*rate))
	lofiLTSust := windowRMS(lofiLTL, lofiLTR, int(0.30*rate), int(0.85*rate))
	t.Logf("LT sustain RMS (300..850ms): cinematic=%.5f trap=%.5f lofi=%.5f", cineLTSust, trapLTSust, lofiLTSust)
	if !(cineLTSust > trapLTSust*2.0 && cineLTSust > lofiLTSust*2.0) {
		t.Errorf("expected cinematic LT sustain > 2x trap & lofi: cine=%.5f trap=%.5f lofi=%.5f", cineLTSust, trapLTSust, lofiLTSust)
	}

	// 10. Kick center phase coherence & velocity dynamics across all 4 modern kits.
	for _, kitKind := range []StudioKit{KitTrap, KitClub, KitLoFi, KitCinematic} {
		p := DefaultStudioParams()
		p.Kit = kitKind
		p.Room = 0
		p.Width = 0.85
		bdL, bdR := renderMono(p, BD, 112, rate/2)
		var sL, sR, sLR float64
		for i := range bdL {
			sL += bdL[i] * bdL[i]
			sR += bdR[i] * bdR[i]
			sLR += bdL[i] * bdR[i]
		}
		corr := sLR / math.Sqrt(sL*sR)
		minCorr := 0.98
		if kitKind == KitCinematic {
			minCorr = 0.88 // 55 Hz fundamental centered; upper taiko leather modes gently wide
		}
		if corr < minCorr {
			t.Errorf("%s BD stereo correlation too low: %.3f (want >= %.2f)", kitKind, corr, minCorr)
		}

		// Velocity dynamics: loud SD > 3x soft ghost note.
		gL, gR := renderMono(p, SD, 32, rate/4)
		hL, hR := renderMono(p, SD, 120, rate/4)
		gRMS := windowRMS(gL, gR, 0, len(gL))
		hRMS := windowRMS(hL, hR, 0, len(hL))
		if !(hRMS > gRMS*3.0) {
			t.Errorf("%s expected loud SD > 3x ghost note: ghost=%.5f loud=%.5f", kitKind, gRMS, hRMS)
		}
	}
}

func TestStudioDrumModernKitsGoldenRegression(t *testing.T) {
	hashKit := func(rate int, p StudioParams) uint64 {
		k, err := New(rate, 2026)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStudio(p); err != nil {
			t.Fatal(err)
		}
		var h uint64 = 14695981039346656037
		mix := func(v uint32) {
			h ^= uint64(v)
			h *= 1099511628211
		}
		for lane := Lane(0); lane < LaneCount; lane++ {
			k.Hit(lane, uint8(74+(int(lane)*7)%52), lane%4 == 0)
			for i := 0; i < 600; i++ {
				l, r := k.NextStereo()
				mix(math.Float32bits(l))
				mix(math.Float32bits(r))
			}
			k.Hit(lane, 114, false)
			for i := 0; i < 1200; i++ {
				l, r := k.NextStereo()
				mix(math.Float32bits(l))
				mix(math.Float32bits(r))
			}
		}
		for i := 0; i < rate; i++ {
			l, r := k.NextStereo()
			mix(math.Float32bits(l))
			mix(math.Float32bits(r))
		}
		return h
	}

	cases := []struct {
		rate int
		kit  StudioKit
		want uint64
	}{
		{44100, KitTrap, 0xe6b60c4d8dd89b2f},
		{44100, KitClub, 0x108ed0334fb6c97f},
		{44100, KitLoFi, 0x9aec062e4a119448},
		{44100, KitCinematic, 0x5094b36fa8532c6c},
		{48000, KitTrap, 0x10f40f696471e9e1},
		{48000, KitClub, 0xdf0092178bfc0c9e},
		{48000, KitLoFi, 0xb4506bbb8c0b390a},
		{48000, KitCinematic, 0x3dc1781176128e8c},
		{96000, KitTrap, 0x061f396bfdff5ef8},
		{96000, KitClub, 0x977a85682fe3ad27},
		{96000, KitLoFi, 0xfe70147f114d29f7},
		{96000, KitCinematic, 0x0272e8ef7b422289},
	}
	for _, tc := range cases {
		p := DefaultStudioParams()
		p.Kit = tc.kit
		if got := hashKit(tc.rate, p); got != tc.want {
			t.Errorf("rate=%d kit=%s golden mismatch: got 0x%016x want 0x%016x", tc.rate, tc.kit, got, tc.want)
		}
	}
}
