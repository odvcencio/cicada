//go:build !tinygo || band

package modeledkit

import (
	"math"
	"sort"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func TestBatteryBandRolesAndParse(t *testing.T) {
	cases := []struct {
		name    string
		role    BandDrumRole
		profile Profile
		grace   bool
	}{
		{"marching_snare", BandDrumSnare, Snare, false},
		{"marching_grace", BandDrumGrace, Snare, true},
		{"marching_rim", BandDrumRim, Rimshot, false},
		{"marching_click", BandDrumClick, CrossStick, false},
		{"marching_quad1", BandDrumQuad1, TomMid, false},
		{"marching_quad2", BandDrumQuad2, TomHigh, false},
		{"marching_quad3", BandDrumQuad3, TomHigh, false},
		{"marching_quad4", BandDrumQuad4, TomHigh, false},
		{"marching_bass1", BandDrumBass1, TomLow, false},
		{"marching_bass2", BandDrumBass2, TomLow, false},
		{"marching_bass3", BandDrumBass3, TomLow, false},
		{"marching_bass4", BandDrumBass4, TomLow, false},
		{"marching_bass5", BandDrumBass5, TomLow, false},
		{"marching_crash", BandDrumCrash, Crash, false},
		{"marching_choke", BandDrumChoke, Crash, false},
		{"concert_snare", BandDrumConcertSnare, Snare, false},
		{"timpani1", BandDrumTimpani1, TomLow, false},
		{"timpani2", BandDrumTimpani2, TomLow, false},
		{"timpani3", BandDrumTimpani3, TomLow, false},
		{"concert_bass", BandDrumConcertBass, TomLow, false},
		{"orch_crash", BandDrumOrchCrash, Crash, false},
	}
	for _, tc := range cases {
		role, ok := BandRoleForName(tc.name)
		if !ok || role != tc.role {
			t.Errorf("BandRoleForName(%q) = %v,%v want %v,true", tc.name, role, ok, tc.role)
		}
		if role.Name() != tc.name {
			t.Errorf("role %v Name() = %q want %q", tc.role, role.Name(), tc.name)
		}
		profile, grace, _, ok := ParseBandModel(tc.name)
		if !ok || profile != tc.profile || grace != tc.grace {
			t.Errorf("ParseBandModel(%q) = %v,%v,%v want %v,%v,true", tc.name, profile, grace, ok, tc.profile, tc.grace)
		}
		if _, err := NewBatteryState(48000, tc.role, 7); err != nil {
			t.Errorf("NewBatteryState(%v): %v", tc.role, err)
		}
	}
	// Existing band names are preserved.
	if p, g, _, ok := ParseBandModel("snare_grace"); !ok || p != Snare || !g {
		t.Errorf("snare_grace = %v,%v,%v", p, g, ok)
	}
	if p, _, c, ok := ParseBandModel("crowd_stand"); !ok || p != HatOpen || c != CrowdStand {
		t.Errorf("crowd_stand = %v,%v,%v", p, c, ok)
	}
	if p, _, c, ok := ParseBandModel("crowd_shout"); !ok || p != HatOpen || c != CrowdShout {
		t.Errorf("crowd_shout = %v,%v,%v", p, c, ok)
	}
	if _, ok := BandRoleForName("marching_unknown"); ok {
		t.Error("unknown marching name resolved to a role")
	}
	for alias, want := range map[string]BandDrumRole{
		"timpani_low":   BandDrumTimpani1,
		"timpani_mid":   BandDrumTimpani2,
		"timpani_high":  BandDrumTimpani3,
		"gran_cassa":    BandDrumConcertBass,
	} {
		if role, ok := BandRoleForName(alias); !ok || role != want {
			t.Errorf("BandRoleForName(%q) = %v,%v want %v,true", alias, role, ok, want)
		}
	}
	if _, err := NewBatteryState(22050, BandDrumSnare, 7); err == nil {
		t.Error("unsupported battery sample rate accepted")
	}
	if _, err := NewBatteryState(48000, BandDrumCount, 7); err == nil {
		t.Error("out-of-range battery role accepted")
	}
}

func TestBatteryDecayRoundTrip(t *testing.T) {
	for drum := 0; drum < 4; drum++ {
		v, err := NewMarchingQuad(drum, 48000, 11)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Params().Validate(); err != nil {
			t.Fatalf("quad %d params %+v do not validate: %v", drum, v.Params(), err)
		}
	}
	for drum := 0; drum < 5; drum++ {
		v, err := NewMarchingBass(drum, 48000, 11)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Params().Validate(); err != nil {
			t.Fatalf("bass %d params %+v do not validate: %v", drum, v.Params(), err)
		}
	}
	if err := (Params{Tune: 1, Decay: .20, Position: .35, Humanize: .015}).Validate(); err != nil {
		t.Fatalf("decay 0.20 rejected: %v", err)
	}
	if err := (Params{Tune: 1, Decay: .19, Position: .35, Humanize: .015}).Validate(); err == nil {
		t.Fatal("decay 0.19 accepted")
	}
}

func TestBandClearResetsGraceSeq(t *testing.T) {
	v, err := NewGraceSnare(48000, 42)
	if err != nil {
		t.Fatal(err)
	}
	v.TriggerGrace(0.8)
	if v.band.graceSeq == 0 {
		t.Fatal("graceSeq did not advance on grace strike")
	}
	v.Reset()
	if v.band.graceSeq != 0 {
		t.Fatalf("graceSeq %d after Reset want 0 (bandClear)", v.band.graceSeq)
	}
	if v.bandActive() {
		t.Fatal("grace strike still active after Reset")
	}
}

func TestBatteryStateNoAlloc(t *testing.T) {
	b, err := NewBatteryState(48000, BandDrumSnare, 1234)
	if err != nil {
		t.Fatal(err)
	}
	contact := seq.PlannedContact{
		Frame: 0, Lane: 0, StrokeID: 777, Hand: seq.HandLeft, Zone: seq.ZoneCenter,
		Take: 0, Force: 0.9, Pressure: 0.7,
	}
	b.ExciteContact(contact)
	count := testing.AllocsPerRun(200, func() {
		b.ExciteContact(contact)
		for i := 0; i < 16; i++ {
			_ = b.Next()
		}
	})
	if count != 0 {
		t.Fatalf("BatteryState excite+next allocated %g times per run", count)
	}
}

func TestBatteryDeterministicAndIdle(t *testing.T) {
	mk := func() *BatteryState {
		b, err := NewBatteryState(48000, BandDrumSnare, 98765)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a, b := mk(), mk()
	for stroke := uint64(0); stroke < 8; stroke++ {
		c := seq.PlannedContact{
			StrokeID: 5000 + stroke, Hand: seq.Hand(stroke % 2), Zone: seq.ZoneEdge,
			Take: uint8(stroke % 4), Force: 0.8, Pressure: 0.6,
		}
		a.ExciteContact(c)
		b.ExciteContact(c)
		for i := 0; i < 480; i++ {
			x, y := a.Next(), b.Next()
			if math.Float32bits(x) != math.Float32bits(y) {
				t.Fatalf("stroke %d frame %d: %v != %v (nondeterministic)", stroke, i, x, y)
			}
			if x != x {
				t.Fatalf("stroke %d frame %d NaN", stroke, i)
			}
		}
	}
	if a.Idle() {
		t.Fatal("battery idle while modes should still ring")
	}
	a.Reset()
	if !a.Idle() {
		t.Fatal("battery not idle after Reset")
	}
	for i := 0; i < 32; i++ {
		if got := a.Next(); got != 0 {
			t.Fatalf("after Reset frame %d = %v want 0", i, got)
		}
	}
}

func batteryBandpass(sig []float32, rate float64) []float32 {
	out := make([]float32, len(sig))
	a2 := 1 - math.Exp(-2*math.Pi*2000/rate)
	a10 := 1 - math.Exp(-2*math.Pi*10000/rate)
	lp2, lp10 := 0.0, 0.0
	for i, x := range sig {
		xf := float64(x)
		lp2 += a2 * (xf - lp2)
		hp := xf - lp2
		lp10 += a10 * (hp - lp10)
		out[i] = float32(lp10)
	}
	return out
}

func batteryLag4Correlation(x []float32) float64 {
	n := len(x) - 4
	if n <= 0 {
		return 0
	}
	var mx, my float64
	for i := 0; i < n; i++ {
		mx += float64(x[i+4])
		my += float64(x[i])
	}
	mx /= float64(n)
	my /= float64(n)
	var num, dx, dy float64
	for i := 0; i < n; i++ {
		a := float64(x[i+4]) - mx
		b := float64(x[i]) - my
		num += a * b
		dx += a * a
		dy += b * b
	}
	if dx == 0 || dy == 0 {
		return 0
	}
	return num / math.Sqrt(dx*dy)
}

func TestBatteryStrokesDistinctAndDecorrelated(t *testing.T) {
	const rate = 48000
	const frames12ms = 576 // 12 ms
	b, err := NewBatteryState(rate, BandDrumSnare, 20240)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[uint64]bool{}
	corrs := make([]float64, 0, 64)
	for stroke := 0; stroke < 64; stroke++ {
		// Equal velocity, hand, zone and take: only the stroke id differs.
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, uint64(9000+stroke))
		sig := make([]float32, frames12ms)
		for i := range sig {
			sig[i] = b.Next()
		}
		h := uint64(1469598103934665603)
		for i := 0; i < 96 && i < len(sig); i++ {
			h ^= uint64(math.Float32bits(sig[i]))
			h *= 1099511628211
		}
		hashes[h] = true
		band := batteryBandpass(sig, rate)
		corrs = append(corrs, math.Abs(batteryLag4Correlation(band)))
	}
	if len(hashes) != 64 {
		t.Fatalf("distinct onset hashes %d want 64", len(hashes))
	}
	sort.Float64s(corrs)
	median := 0.5 * (corrs[31] + corrs[32])
	t.Logf("median abs lag-4 correlation (2..10 kHz, 12 ms) = %.3f", median)
	if median >= 0.80 {
		t.Fatalf("median abs lag-4 correlation %.3f want < 0.80", median)
	}
}

func batteryRMS(sig []float32) float64 {
	var energy float64
	for _, x := range sig {
		energy += float64(x) * float64(x)
	}
	if len(sig) == 0 {
		return 0
	}
	return math.Sqrt(energy / float64(len(sig)))
}

func batteryEnvelopeLine(sig []float32, rate float64, freq float64) float64 {
	window := 240 // 5 ms moving average of |x|
	if window < 1 {
		window = 1
	}
	cum := make([]float64, len(sig)+1)
	for i, x := range sig {
		ax := float64(x)
		if ax < 0 {
			ax = -ax
		}
		cum[i+1] = cum[i] + ax
	}
	env := make([]float64, len(sig))
	for i := range sig {
		lo := i - window + 1
		if lo < 0 {
			lo = 0
		}
		env[i] = (cum[i+1] - cum[lo]) / float64(i+1-lo)
	}
	skip := int(rate) / 4
	if skip*2 >= len(env) {
		skip = 0
	}
	var mean float64
	count := 0
	for i := skip; i < len(env)-skip; i++ {
		mean += env[i]
		count++
	}
	if count == 0 {
		return 0
	}
	mean /= float64(count)
	var sc, ss float64
	for i := skip; i < len(env)-skip; i++ {
		phase := 2 * math.Pi * freq * float64(i) / rate
		v := env[i] - mean
		sc += v * math.Cos(phase)
		ss += v * math.Sin(phase)
	}
	return sc*sc + ss*ss
}

func TestBatteryPressedRollEnvelopeLine(t *testing.T) {
	const rate = 48000
	const primaries = 32
	const intervalFrames = 3750 // 78.125 ms primaries; line measured at 25.6 Hz
	total := primaries * intervalFrames
	persistent := make([]float64, total)
	naive := make([]float64, total)
	type primaryInfo struct {
		hand     seq.Hand
		zone     seq.StrokeZone
		take     uint8
		force    float32
		pressure float32
		id       uint64
	}
	infos := make([]primaryInfo, primaries)
	bP, err := NewBatteryState(rate, BandDrumSnare, 999)
	if err != nil {
		t.Fatal(err)
	}
	alt := seq.NewHandAlternator(seq.HandLeft, 4)
	var q seq.ContactQueue
	for p := 0; p < primaries; p++ {
		segStart := int64(p * intervalFrames)
		q.Reset()
		id := uint64(555000 + p*131)
		n, err := seq.PlanStrokeInto(alt, 4242, segStart+500, 0, id, seq.StrokeBuzz, 100, 0.85, 120, rate, &q)
		if err != nil || n == 0 {
			t.Fatalf("primary %d plan n=%d err=%v", p, n, err)
		}
		first, _ := q.At(0)
		infos[p] = primaryInfo{first.Hand, first.Zone, first.Take, first.Force, first.Pressure, first.StrokeID}
		for f := 0; f < intervalFrames; f++ {
			frame := segStart + int64(f)
			for {
				c, ok := q.Peek()
				if !ok || c.Frame > frame {
					break
				}
				_, _ = q.Pop()
				bP.ExciteContact(c)
			}
			persistent[segStart+int64(f)] = float64(bP.Next())
		}
	}
	bN, err := NewBatteryState(rate, BandDrumSnare, 999)
	if err != nil {
		t.Fatal(err)
	}
	for p := 0; p < primaries; p++ {
		bN.Reset() // naive retrigger: every primary wipes the ringing state
		info := infos[p]
		base := p * intervalFrames
		for f := 0; f < intervalFrames; f++ {
			if f == 500 {
				bN.Excite(info.force, info.pressure, info.hand, info.zone, info.take, info.id)
			}
			naive[base+f] = float64(bN.Next())
		}
	}
	// Matched RMS before comparing envelope lines.
	toF32 := func(sig []float64) []float32 {
		out := make([]float32, len(sig))
		for i, x := range sig {
			out[i] = float32(x)
		}
		return out
	}
	p32, n32 := toF32(persistent), toF32(naive)
	rp, rn := batteryRMS(p32), batteryRMS(n32)
	if rp == 0 || rn == 0 {
		t.Fatalf("roll RMS persistent=%v naive=%v", rp, rn)
	}
	scale := rn / rp
	for i := range p32 {
		p32[i] = float32(float64(p32[i]) * scale)
	}
	lineP := batteryEnvelopeLine(p32, rate, 25.6)
	lineN := batteryEnvelopeLine(n32, rate, 25.6)
	if lineP <= 0 || lineN <= 0 {
		t.Fatalf("envelope lines persistent=%v naive=%v", lineP, lineN)
	}
	reductionDB := 10 * math.Log10(lineN/lineP)
	t.Logf("25.6 Hz envelope line reduction %.2f dB (persistent RMS %.5f naive %.5f)", reductionDB, rp, rn)
	if reductionDB < 6 {
		t.Fatalf("pressed roll reduces 25.6 Hz envelope line by %.2f dB, want >= 6 dB", reductionDB)
	}
}

func batteryCrashSpectrum(sig []float32) []float64 {
	n := len(sig)
	if n > 4096 {
		n = 4096
	}
	if n < 16 {
		return nil
	}
	win := make([]float64, n)
	for i := 0; i < n; i++ {
		w := 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = float64(sig[i]) * w
	}
	bins := n / 2
	out := make([]float64, bins)
	for k := 1; k < bins; k++ {
		w := 2 * math.Pi * float64(k) / float64(n)
		coeff := 2 * math.Cos(w)
		var s0, s1, s2 float64
		for _, x := range win {
			s0 = x + coeff*s1 - s2
			s2 = s1
			s1 = s0
		}
		out[k] = s1*s1 + s2*s2 - coeff*s1*s2
	}
	return out
}

func batteryCrashSpectrumBelowRatio(sig []float32, rate, cutoff float64) float64 {
	spec := batteryCrashSpectrum(sig)
	n := len(sig)
	if n > 4096 {
		n = 4096
	}
	var low, total float64
	for k := 1; k < len(spec); k++ {
		freq := float64(k) * rate / float64(n)
		total += spec[k]
		if freq < cutoff {
			low += spec[k]
		}
	}
	if total == 0 {
		return 0
	}
	return low / total
}

func batteryCrashSpectrumCorrelation(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var ma, mb float64
	for i := range a {
		ma += math.Log(a[i] + 1e-12)
		mb += math.Log(b[i] + 1e-12)
	}
	ma /= float64(len(a))
	mb /= float64(len(b))
	var num, da, db float64
	for i := range a {
		va := math.Log(a[i]+1e-12) - ma
		vb := math.Log(b[i]+1e-12) - mb
		num += va * vb
		da += va * va
		db += vb * vb
	}
	if da == 0 || db == 0 {
		return 0
	}
	return num / math.Sqrt(da*db)
}

func TestBatteryCrashBroadbandAndDecay(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 424242)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 13579)
	dur := int(1.2 * rate)
	sig := make([]float32, dur)
	for i := range sig {
		sig[i] = b.Next()
	}
	below := batteryCrashSpectrumBelowRatio(sig[:4096], rate, 650)
	t.Logf("crash power below 650 Hz = %.4f", below)
	if below >= 0.10 {
		t.Fatalf("crash power below 650 Hz = %.4f want < 0.10", below)
	}
	win := int(0.2 * rate)
	var rms []float64
	for start := 0; start+win <= len(sig); start += win {
		rms = append(rms, batteryRMS(sig[start:start+win]))
	}
	if len(rms) < 6 || rms[0] == 0 {
		t.Fatalf("crash decay windows %v", rms)
	}
	t.Logf("crash 200ms RMS windows %v", rms)
	for i := 1; i < len(rms); i++ {
		if rms[i] > rms[i-1]*1.35+1e-6 {
			t.Fatalf("crash decay not smooth: window %d RMS %.6f after %.6f", i, rms[i], rms[i-1])
		}
	}
	if rms[len(rms)-1] >= rms[0]*0.75 {
		t.Fatalf("crash did not decay over 1.2 s: first %.6f last %.6f", rms[0], rms[len(rms)-1])
	}
}

func TestBatteryConsecutiveCrashTapsDistinctAndNoAlloc(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 777001)
	if err != nil {
		t.Fatal(err)
	}
	render := func(id uint64) []float32 {
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, id)
		sig := make([]float32, 4096)
		for i := range sig {
			sig[i] = b.Next()
		}
		return sig
	}
	s1 := batteryCrashSpectrum(render(21001))
	s2 := batteryCrashSpectrum(render(21002))
	corr := batteryCrashSpectrumCorrelation(s1, s2)
	t.Logf("consecutive crash tap log-spectrum correlation = %.4f", corr)
	if corr > 0.995 {
		t.Fatalf("consecutive crash taps spectra too similar: correlation %.4f", corr)
	}
	contact := seq.PlannedContact{StrokeID: 99, Hand: seq.HandLeft, Zone: seq.ZoneCenter, Force: 0.9, Pressure: 0.7}
	b.ExciteContact(contact)
	count := testing.AllocsPerRun(200, func() {
		b.ExciteContact(contact)
		for i := 0; i < 16; i++ {
			_ = b.Next()
		}
	})
	if count != 0 {
		t.Fatalf("crash excite+next allocated %g times per run", count)
	}
}

func batteryBandPower(spec []float64, rate, lo, hi float64) float64 {
	n := 4096.0
	var sum float64
	for k := 1; k < len(spec); k++ {
		freq := float64(k) * rate / n
		if freq >= lo && freq < hi {
			sum += spec[k]
		}
	}
	return sum
}

func TestBatteryHandTapBrightnessDifference(t *testing.T) {
	const rate = 48000
	hfRatio := func(hand seq.Hand, id uint64) float64 {
		b, err := NewBatteryState(rate, BandDrumSnare, 31337)
		if err != nil {
			t.Fatal(err)
		}
		b.Excite(0.9, 0.6, hand, seq.ZoneCenter, 0, id)
		var total, diff float64
		var prev float32
		for i := 0; i < 2048; i++ {
			x := b.Next()
			total += float64(x * x)
			d := float64(x - prev)
			diff += d * d
			prev = x
		}
		if total == 0 {
			return 0
		}
		return diff / total
	}
	var sumR, sumL float64
	const pairs = 6
	for i := 0; i < pairs; i++ {
		id := uint64(77000 + i*977)
		sumR += hfRatio(seq.HandRight, id)
		sumL += hfRatio(seq.HandLeft, id)
	}
	r, l := sumR/pairs, sumL/pairs
	t.Logf("snare HF (difference) ratio right %.4f left %.4f", r, l)
	if l == 0 || r <= l {
		t.Fatalf("right hand not brighter than left: right %.4f left %.4f", r, l)
	}
	if rel := (r - l) / l; rel < 0.20 {
		t.Fatalf("right vs left brightness difference %.3f want >= 0.20 (right %.4f left %.4f)", rel, r, l)
	}
}

func TestBatteryCrashDarkensOverTime(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 424242)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 13579)
	sig := make([]float32, int(1.25*rate))
	for i := range sig {
		sig[i] = b.Next()
	}
	band := func(startSec float64) (mid, hi float64) {
		start := int(startSec * rate)
		spec := batteryCrashSpectrum(sig[start : start+4096])
		return batteryBandPower(spec, rate, 1400, 3800), batteryBandPower(spec, rate, 4000, 9000)
	}
	midEarly, hiEarly := band(0.15)
	midLate, hiLate := band(1.0)
	if midEarly == 0 || hiEarly == 0 || midLate == 0 || hiLate == 0 {
		t.Fatalf("crash band powers early mid %g hi %g late mid %g hi %g", midEarly, hiEarly, midLate, hiLate)
	}
	ratioEarly := hiEarly / midEarly
	ratioLate := hiLate / midLate
	t.Logf("crash hi/mid early %.4f late %.4f", ratioEarly, ratioLate)
	if ratioEarly < 0.15 {
		t.Fatalf("crash hi/mid early %.4f want >= 0.15 (bright crash shimmer, not bell-only)", ratioEarly)
	}
	if ratioLate >= ratioEarly*0.75 {
		t.Fatalf("crash did not darken: hi/mid early %.4f late %.4f want late < early*0.75", ratioEarly, ratioLate)
	}
}

func TestBatteryChokeSmoothDecayNoAlloc(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 5150)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 2468)
	peakWindow := func(frames int) float64 {
		var peak float64
		for i := 0; i < frames; i++ {
			if x := math.Abs(float64(b.Next())); x > peak {
				peak = x
			}
		}
		return peak
	}
	pre := peakWindow(480)
	if pre == 0 {
		t.Fatal("crash silent before choke")
	}
	if n := testing.AllocsPerRun(100, func() { b.Choke() }); n != 0 {
		t.Fatalf("Choke allocated %g times per run", n)
	}
	b.Choke()
	first := peakWindow(240)
	_ = peakWindow(720) // reach 960 frames after choke
	_ = peakWindow(240)
	if first > pre*1.05+1e-6 {
		t.Fatalf("choke clicked louder than pre-choke peak: first %.6f pre %.6f", first, pre)
	}
	if peak := peakWindow(480); peak >= 1e-4 {
		t.Fatalf("choked crash not below 1e-4 within 960 frames (peak %g)", peak)
	}
	if !b.Idle() {
		t.Fatal("choked crash not idle after 960 frames")
	}
	// A fresh strike clears the choke and sounds again.
	b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 1357)
	if peak := peakWindow(480); peak < 1e-3 {
		t.Fatalf("crash silent after post-choke excite (peak %g)", peak)
	}
}

func TestBatteryTimpaniFundamentalFifthNoWireNoise(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumTimpani1, 2468)
	if err != nil {
		t.Fatal(err)
	}
	if b.noiseLevel != 0 {
		t.Fatalf("timpani noiseLevel = %v want 0 (no wire noise)", b.noiseLevel)
	}
	b.Excite(0.9, 0.6, seq.HandRight, seq.ZoneCenter, 0, 97531)
	sig := make([]float32, 24000)
	for i := range sig {
		sig[i] = b.Next()
	}
	seg := sig[4800 : 4800+8192] // 100 ms..270 ms, contact transient gone
	powerAt := func(freq float64) float64 {
		var re, im float64
		for i, x := range seg {
			phase := 2 * math.Pi * freq * float64(i) / rate
			re += float64(x) * math.Cos(phase)
			im -= float64(x) * math.Sin(phase)
		}
		return re*re + im*im
	}
	fund := powerAt(87.3)
	fifth := powerAt(87.3 * 1.50)
	off := powerAt(230)
	t.Logf("timpani power fund %.4g fifth %.4g off230 %.4g", fund, fifth, off)
	if off == 0 || fund <= off*4 {
		t.Fatalf("timpani fundamental does not resonate: fund %.4g off %.4g", fund, off)
	}
	if fifth <= off*2 {
		t.Fatalf("timpani fifth does not resonate: fifth %.4g off %.4g", fifth, off)
	}
	spec := batteryCrashSpectrum(seg)
	total := batteryBandPower(spec, rate, 20, 20000)
	hf := batteryBandPower(spec, rate, 6000, 12000)
	if total == 0 || hf/total >= 0.01 {
		t.Fatalf("timpani HF (wire-like) power ratio %.5f want < 0.01 (total %g hf %g)", hf/total, total, hf)
	}
	if n := testing.AllocsPerRun(100, func() { b.Excite(0.5, 0.5, seq.HandLeft, seq.ZoneCenter, 0, 42); _ = b.Next() }); n != 0 {
		t.Fatalf("timpani excite+next allocated %g times per run", n)
	}
}

func TestBatteryOrchCrashDarkensAndChokes(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumOrchCrash, 777)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.9, 0.7, seq.HandRight, seq.ZoneCenter, 0, 8642)
	sig := make([]float32, int(1.25*rate))
	for i := range sig {
		sig[i] = b.Next()
	}
	band := func(startSec float64) (mid, hi float64) {
		start := int(startSec * rate)
		spec := batteryCrashSpectrum(sig[start : start+4096])
		return batteryBandPower(spec, rate, 1400, 3800), batteryBandPower(spec, rate, 4000, 9000)
	}
	midEarly, hiEarly := band(0.15)
	midLate, hiLate := band(1.0)
	if midEarly == 0 || hiEarly == 0 || midLate == 0 || hiLate == 0 {
		t.Fatalf("orch crash band powers early mid %g hi %g late mid %g hi %g", midEarly, hiEarly, midLate, hiLate)
	}
	ratioEarly, ratioLate := hiEarly/midEarly, hiLate/midLate
	t.Logf("orch crash hi/mid early %.4f late %.4f", ratioEarly, ratioLate)
	if ratioEarly < 0.15 {
		t.Fatalf("orch crash hi/mid early %.4f want >= 0.15", ratioEarly)
	}
	if ratioLate >= ratioEarly*0.75 {
		t.Fatalf("orch crash did not darken: early %.4f late %.4f", ratioEarly, ratioLate)
	}
	// Smooth choke (fresh state so the spectrum above is undisturbed).
	c, err := NewBatteryState(rate, BandDrumOrchCrash, 778)
	if err != nil {
		t.Fatal(err)
	}
	c.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 1358)
	peakWindow := func(frames int) float64 {
		var peak float64
		for i := 0; i < frames; i++ {
			if x := math.Abs(float64(c.Next())); x > peak {
				peak = x
			}
		}
		return peak
	}
	pre := peakWindow(480)
	if pre == 0 {
		t.Fatal("orch crash silent before choke")
	}
	c.Choke()
	first := peakWindow(240)
	if first > pre*1.05+1e-6 {
		t.Fatalf("orch choke clicked louder than pre-choke peak: first %.6f pre %.6f", first, pre)
	}
	_ = peakWindow(720)
	if peak := peakWindow(240); peak >= 1e-4 {
		t.Fatalf("choked orch crash not below 1e-4 after 960 frames (peak %g)", peak)
	}
	if !c.Idle() {
		t.Fatal("choked orch crash not idle after 960 frames")
	}
}

func TestBatteryContinuousRollFlutter(t *testing.T) {
	const rate = 48000
	const interval = 864 // 18 ms rapid pressed hits
	b, err := NewBatteryState(rate, BandDrumSnare, 1357)
	if err != nil {
		t.Fatal(err)
	}
	var windows []float64
	for hit := 0; hit < 40; hit++ {
		b.Excite(0.85, 0.9, seq.Hand(hit%2), seq.ZoneCenter, 0, uint64(60000+hit))
		var e float64
		for i := 0; i < interval; i++ {
			x := b.Next()
			e += float64(x) * float64(x)
		}
		if hit >= 5 {
			windows = append(windows, math.Sqrt(e/interval))
		}
	}
	var mean, lo, hi float64
	lo = math.Inf(1)
	for _, w := range windows {
		mean += w
		if w < lo {
			lo = w
		}
		if w > hi {
			hi = w
		}
	}
	mean /= float64(len(windows))
	flutter := (hi - lo) / (hi + lo) // +/- flutter about the mean
	t.Logf("continuous roll RMS mean %.5f min %.5f max %.5f flutter %.3f", mean, lo, hi, flutter)
	if mean == 0 || flutter >= 0.12 {
		t.Fatalf("continuous roll flutter %.3f want < 0.12 (mean %.5f min %.5f max %.5f)", flutter, mean, lo, hi)
	}
}

func TestBatteryPressedRollRetainsShellBodyAndDecaysSmoothly(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumSnare, 2468)
	if err != nil {
		t.Fatal(err)
	}
	var rollSig []float32
	for hit := 0; hit < 24; hit++ {
		b.Excite(0.84, 0.90, seq.Hand(hit%2), seq.ZoneCenter, uint8(hit%4), uint64(90000+hit))
		for i := 0; i < 1920; i++ { // 40 ms roll spacing
			rollSig = append(rollSig, b.Next())
		}
	}
	// Let the final buzz bounces and drumhead shell ring out over 350 ms.
	var tail []float32
	for i := 0; i < int(0.350*rate); i++ {
		tail = append(tail, b.Next())
	}
	spec := batteryCrashSpectrum(rollSig[len(rollSig)-4096:])
	var shellE, totalE float64
	for k, e := range spec {
		freq := float64(k) * float64(rate) / float64(2*(len(spec)-1))
		totalE += e
		if freq >= 180 && freq <= 650 {
			shellE += e
		}
	}
	shellRatio := math.Sqrt(shellE / (totalE + 1e-18))
	endRMS := batteryRMS(tail[len(tail)-2400:])
	t.Logf("pressed roll shell (180-650 Hz) RMS share=%.3f tailEndRMS=%.5f", shellRatio, endRMS)
	if shellRatio < 0.15 {
		t.Fatalf("pressed roll lost drum shell body: 180-650 Hz RMS share %.3f, want >= 0.15", shellRatio)
	}
	if endRMS >= 0.01 {
		t.Fatalf("pressed roll did not decay cleanly after stop: endRMS %.5f", endRMS)
	}
}

func TestBatteryCrashDelayedBloomAndChoke(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 31337)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 9753)
	// Immediate crisp hi splash, but mid/lo blooms start low and rise.
	if b.plateHiWashEnv == 0 {
		t.Fatal("crash hi wash not struck immediately")
	}
	if math.Abs(float64(b.plateMidBloomEnv-0.25)) > 1e-6 {
		t.Fatalf("crash mid bloom start = %v want 0.25", b.plateMidBloomEnv)
	}
	if math.Abs(float64(b.plateLoBloomEnv-0.15)) > 1e-6 {
		t.Fatalf("crash lo bloom start = %v want 0.15", b.plateLoBloomEnv)
	}
	sig := make([]float32, int(0.30*rate))
	var mid60, lo60, mid120, lo120 float32
	for i := range sig {
		sig[i] = b.Next()
		if i == int(0.060*rate) {
			mid60, lo60 = b.plateMidBloomEnv, b.plateLoBloomEnv
		}
		if i == int(0.120*rate) {
			mid120, lo120 = b.plateMidBloomEnv, b.plateLoBloomEnv
		}
	}
	// Mid bloom (~55 ms) is well up by 60 ms and nearly full by 120 ms;
	// lo bloom (~85 ms) trails it.
	if mid60 < 0.55 || mid60 > 0.95 {
		t.Fatalf("crash mid bloom at 60ms = %v want in (0.55,0.95)", mid60)
	}
	if mid120 < 0.85 {
		t.Fatalf("crash mid bloom at 120ms = %v want >= 0.85", mid120)
	}
	if lo60 < 0.35 || lo120 <= lo60 || lo120 < 0.65 {
		t.Fatalf("crash lo bloom 60ms %v -> 120ms %v want rising past 0.65", lo60, lo120)
	}
	// The hi/mid balance darkens as the hi splash decays (0.42*t60)
	// while mid blooms up, instead of everything blooming at once.
	hiMid := func(win []float32) float64 {
		spec := batteryCrashSpectrum(win)
		mid := batteryBandPower(spec, rate, 1400, 3800)
		hi := batteryBandPower(spec, rate, 4000, 9000)
		if mid == 0 {
			return 0
		}
		return hi / mid
	}
	early := hiMid(sig[:4096])
	bloomed := hiMid(sig[int(0.210*rate) : int(0.210*rate)+4096])
	t.Logf("crash delayed bloom hi/mid early %.4f bloomed %.4f mid %v->%v lo %v->%v", early, bloomed, mid60, mid120, lo60, lo120)
	if early == 0 || bloomed >= early*0.75 {
		t.Fatalf("crash did not bloom from bright splash to darker mid: early %.4f bloomed %.4f want bloomed < early*0.75", early, bloomed)
	}
	if n := testing.AllocsPerRun(20, func() { _ = b.Next() }); n != 0 {
		t.Fatalf("crash bloom excite+next allocated %g times per run", n)
	}
	// Choke damps the blooms (and washes) smoothly, and Reset clears them.
	c, err := NewBatteryState(rate, BandDrumCrash, 778)
	if err != nil {
		t.Fatal(err)
	}
	c.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 1358)
	for i := 0; i < int(0.150*rate); i++ {
		_ = c.Next()
	}
	preMid, preLo := c.plateMidBloomEnv, c.plateLoBloomEnv
	if preMid < 0.8 || preLo < 0.8 {
		t.Fatalf("crash blooms before choke mid %v lo %v want >= 0.8", preMid, preLo)
	}
	c.Choke()
	for i := 0; i < 240; i++ {
		_ = c.Next()
	}
	if c.plateMidBloomEnv >= preMid*0.5 || c.plateLoBloomEnv >= preLo*0.5 {
		t.Fatalf("crash choke did not damp blooms: mid %v (was %v) lo %v (was %v)", c.plateMidBloomEnv, preMid, c.plateLoBloomEnv, preLo)
	}
	c.Reset()
	if c.plateMidBloomEnv != 0 || c.plateLoBloomEnv != 0 {
		t.Fatalf("crash reset blooms mid %v lo %v want 0", c.plateMidBloomEnv, c.plateLoBloomEnv)
	}
	if !c.Idle() {
		t.Fatal("crash not idle after Reset")
	}
}

func TestBatteryRimshotSharesSnareHeadAndWires(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole) *BatteryState {
		b, err := NewBatteryState(rate, role, 1357)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	snare := mk(BandDrumSnare)
	rim := mk(BandDrumRim)
	// Shared 318 Hz head fundamental; steel rim modes ring longer.
	if math.Abs(float64(rim.modes[0].omega-snare.modes[0].omega)) > 1e-5 {
		t.Fatalf("rim head omega %v != snare %v", rim.modes[0].omega, snare.modes[0].omega)
	}
	if rim.modes[5].weight == 0 || rim.modes[5].radius <= snare.modes[5].radius {
		t.Fatalf("rim steel mode not longer-ringing: rim radius %v snare %v", rim.modes[5].radius, snare.modes[5].radius)
	}
	snare.Excite(0.9, 0.5, seq.HandRight, seq.ZoneCenter, 0, 4242)
	rim.Excite(0.9, 0.5, seq.HandRight, seq.ZoneCenter, 0, 4242)
	if !(rim.stickEnv > snare.stickEnv*1.6) {
		t.Fatalf("rim stick transient not boosted: rim %v snare %v", rim.stickEnv, snare.stickEnv)
	}
	if rim.noiseLevel <= snare.noiseLevel {
		t.Fatalf("rim wire level %v should exceed snare %v", rim.noiseLevel, snare.noiseLevel)
	}
	var peak, wireMax float64
	sig := make([]float32, 4096)
	for i := 0; i < 9600; i++ {
		x := rim.Next()
		_ = snare.Next()
		if i < len(sig) {
			sig[i] = x
		}
		if a := math.Abs(float64(x)); a > peak {
			peak = a
		}
		if float64(rim.wireEnv) > wireMax {
			wireMax = float64(rim.wireEnv)
		}
	}
	if math.IsNaN(peak) || peak < 1e-3 {
		t.Fatalf("rimshot silent or NaN: peak %g", peak)
	}
	if wireMax <= 0 {
		t.Fatal("rimshot wires never sounded")
	}
	if hi := batteryBandPower(batteryCrashSpectrum(sig), rate, 3000, 12000); hi <= 0 {
		t.Fatal("rimshot has no steel/wire high-frequency energy")
	}
	if n := testing.AllocsPerRun(100, func() { _ = rim.Next() }); n != 0 {
		t.Fatalf("rim Next allocated %g times per run", n)
	}
}

func TestMarchingBassBendTracksHeadAcrossSampleRates(t *testing.T) {
	for role := BandDrumBass1; role <= BandDrumBass5; role++ {
		var reference float64
		for _, rate := range []int{44100, 48000, 96000} {
			// Use identical strikes. Changing the export rate must not
			// change the interval swept by the head as it relaxes.
			b, err := NewBatteryState(rate, role, 9753)
			if err != nil {
				t.Fatal(err)
			}
			b.Excite(1, 0.8, seq.HandRight, seq.ZoneCenter, 0, 777)
			fraction := func() float64 {
				m := &b.modes[0]
				return float64(m.bend*b.tension/m.omega + b.strokePitch)
			}
			attack := fraction()
			for i := 0; i < rate/10; i++ {
				b.Next()
			}
			settled := fraction()
			drop := attack - settled
			if drop < 0.05 || drop > 0.17 || math.Abs(settled) > 0.03 {
				t.Errorf("%s at %d Hz: attack offset %.3f, settled %.3f", role.Name(), rate, attack, settled)
			}
			if reference == 0 {
				reference = drop
			} else if math.Abs(reference-drop) > 0.001 {
				t.Errorf("%s at %d Hz: sweep %.4f, want %.4f", role.Name(), rate, drop, reference)
			}
		}
	}
}

func TestMarchingDrumHeadRingsBetweenStrokes(t *testing.T) {
	const rate = 48000
	// A high tenor needs enough sustain to connect a descending run,
	// but must leave room for the next sixteenth at 144 BPM. Check the
	// quieter head sound after the contact has died away.
	for _, tc := range []struct {
		role         BandDrumRole
		startMS      int
		minDB, maxDB float64
	}{
		{BandDrumQuad4, 80, -32, -18},
		{BandDrumBass2, 120, -21, -10},
	} {
		b, err := NewBatteryState(rate, tc.role, 7654)
		if err != nil {
			t.Fatal(err)
		}
		b.Excite(.96, .8, seq.HandRight, seq.ZoneCenter, 0, 477)
		samples := make([]float32, (tc.startMS+20)*rate/1000)
		for i := range samples {
			samples[i] = b.Next()
		}
		attack := batteryRMS(samples[:rate/50])
		body := batteryRMS(samples[tc.startMS*rate/1000:])
		db := 20 * math.Log10(body/attack)
		t.Logf("%s at %d ms: %.2f dB relative to attack", tc.role.Name(), tc.startMS, db)
		if !(db >= tc.minDB && db <= tc.maxDB) {
			t.Errorf("%s late head level %.2f dB outside %.0f to %.0f dB", tc.role.Name(), db, tc.minDB, tc.maxDB)
		}
	}
}

func TestBatteryQuadPitchDropAndNoSnareHiss(t *testing.T) {
	const rate = 48000
	totalRatio := func(sig []float32, lo, hi float64) float64 {
		spec := batteryCrashSpectrum(sig)
		var total float64
		for _, v := range spec {
			total += v
		}
		if total == 0 {
			return 0
		}
		return batteryBandPower(spec, rate, lo, hi) / total
	}
	snare, err := NewBatteryState(rate, BandDrumSnare, 2468)
	if err != nil {
		t.Fatal(err)
	}
	snare.Excite(0.95, 0.5, seq.HandRight, seq.ZoneCenter, 0, 777)
	snareSig := make([]float32, 4096)
	for i := range snareSig {
		snareSig[i] = snare.Next()
	}
	snareHi := totalRatio(snareSig, 6000, 16000)
	cases := []struct {
		role BandDrumRole
		freq float64
	}{
		{BandDrumQuad1, 196}, {BandDrumQuad2, 247}, {BandDrumQuad3, 294}, {BandDrumQuad4, 349},
	}
	for _, tc := range cases {
		b, err := NewBatteryState(rate, tc.role, 9753)
		if err != nil {
			t.Fatal(err)
		}
		wantOmega := float32(2 * math.Pi * tc.freq / rate)
		if math.Abs(float64(b.modes[0].omega-wantOmega)) > 1e-5 {
			t.Fatalf("%s fundamental omega %v want %v", tc.role.Name(), b.modes[0].omega, wantOmega)
		}
		if math.Abs(float64(b.modes[0].bend)-0.18*float64(b.modes[0].omega)) > 1e-6 {
			t.Fatalf("%s fundamental bend %v want ~0.18*omega (%v)", tc.role.Name(), b.modes[0].bend, 0.18*b.modes[0].omega)
		}
		if b.noiseLevel > 0.05 {
			t.Fatalf("%s noiseLevel %v want <= 0.05 (no snare harness hiss)", tc.role.Name(), b.noiseLevel)
		}
		b.Excite(0.95, 0.5, seq.HandRight, seq.ZoneCenter, 0, 777)
		effPitch := func() float64 {
			return float64(b.modes[0].omega) + float64(b.modes[0].bend)*float64(b.tension) + float64(b.strokePitch)*float64(b.modes[0].omega)
		}
		earlyPitch := effPitch()
		sig := make([]float32, 4096)
		var peak float64
		for i := 0; i < 4800; i++ {
			x := b.Next()
			if i < len(sig) {
				sig[i] = x
			}
			if a := math.Abs(float64(x)); a > peak {
				peak = a
			}
		}
		latePitch := effPitch()
		if math.IsNaN(peak) || peak < 1e-3 {
			t.Fatalf("%s silent or NaN: peak %g", tc.role.Name(), peak)
		}
		loudDrop := earlyPitch - latePitch
		soft, err := NewBatteryState(rate, tc.role, 9753)
		if err != nil {
			t.Fatal(err)
		}
		soft.Excite(0.35, 0.5, seq.HandRight, seq.ZoneCenter, 0, 777)
		softEff := func() float64 {
			return float64(soft.modes[0].omega) + float64(soft.modes[0].bend)*float64(soft.tension) + float64(soft.strokePitch)*float64(soft.modes[0].omega)
		}
		softEarly := softEff()
		for i := 0; i < 4800; i++ {
			_ = soft.Next()
		}
		softDrop := softEarly - softEff()
		if !(loudDrop > softDrop && earlyPitch > latePitch*1.02) {
			t.Fatalf("%s no natural pitch drop: early %g late %g loudDrop %g softDrop %g", tc.role.Name(), earlyPitch, latePitch, loudDrop, softDrop)
		}
		if hi := totalRatio(sig, 6000, 16000); hi >= snareHi*0.5 {
			t.Fatalf("%s snare-like hiss: high ratio %g snare %g", tc.role.Name(), hi, snareHi)
		}
		if n := testing.AllocsPerRun(50, func() { _ = b.Next() }); n != 0 {
			t.Fatalf("%s Next allocated %g times per run", tc.role.Name(), n)
		}
	}
}

func TestBatteryCrashDarkeningChestChoke(t *testing.T) {
	const rate = 48000
	b, err := NewBatteryState(rate, BandDrumCrash, 5150)
	if err != nil {
		t.Fatal(err)
	}
	b.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 2468)
	sig := make([]float32, int(0.30*rate))
	for i := range sig {
		sig[i] = b.Next()
	}
	hiMid := func(win []float32) float64 {
		spec := batteryCrashSpectrum(win)
		mid := batteryBandPower(spec, rate, 1400, 3800)
		if mid == 0 {
			return 0
		}
		return batteryBandPower(spec, rate, 4000, 9000) / mid
	}
	early := hiMid(sig[:4096])
	bloomed := hiMid(sig[int(0.210*rate) : int(0.210*rate)+4096])
	if early == 0 || bloomed >= early*0.85 {
		t.Fatalf("crash did not darken: early %g bloomed %g", early, bloomed)
	}
	c, err := NewBatteryState(rate, BandDrumCrash, 778)
	if err != nil {
		t.Fatal(err)
	}
	c.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 1358)
	for i := 0; i < int(0.150*rate); i++ {
		_ = c.Next()
	}
	preHi, preMidWash := c.plateHiWashEnv, c.plateMidWashEnv
	preMidBloom, preLoBloom := c.plateMidBloomEnv, c.plateLoBloomEnv
	if preHi <= 0 || preMidWash <= 0 || preMidBloom < 0.8 || preLoBloom < 0.8 {
		t.Fatalf("crash not bloomed before choke: hi %v midWash %v midBloom %v loBloom %v", preHi, preMidWash, preMidBloom, preLoBloom)
	}
	c.Choke()
	for i := 0; i < 240; i++ {
		_ = c.Next()
	}
	hiRatio := float64(c.plateHiWashEnv) / float64(preHi)
	midRatio := float64(c.plateMidWashEnv) / float64(preMidWash)
	if hiRatio > 0.15 || !(hiRatio < midRatio*0.6) {
		t.Fatalf("hi band did not chest-choke fastest: hi ratio %g mid ratio %g", hiRatio, midRatio)
	}
	if c.plateMidBloomEnv >= preMidBloom*0.5 || c.plateLoBloomEnv >= preLoBloom*0.5 {
		t.Fatalf("chest choke did not damp blooms: mid %v (was %v) lo %v (was %v)", c.plateMidBloomEnv, preMidBloom, c.plateLoBloomEnv, preLoBloom)
	}
	for i := 0; i < 720; i++ {
		_ = c.Next()
	}
	if !c.Idle() {
		t.Fatal("crash not idle after 960-frame choke")
	}
	if n := testing.AllocsPerRun(100, func() { _ = c.Next() }); n != 0 {
		t.Fatalf("crash Next allocated %g times per run", n)
	}
	if n := testing.AllocsPerRun(100, func() { c.Choke() }); n != 0 {
		t.Fatalf("crash Choke allocated %g times per run", n)
	}
}

func TestBatteryV21BuzzRollNo12HzAMAndChestChokePresence(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Balanced L/R buzz-roll RMS at 42 ms spacing: no rigid 12 Hz AM pulse.
	rollRMS := func(hand seq.Hand, seed uint64) float64 {
		b := mk(BandDrumSnare, seed)
		step := int(0.042 * rate)
		sig := make([]float32, 0, rate)
		b.Excite(0.85, 0.85, hand, seq.ZoneCenter, 0, seed)
		for hit := 0; hit < 24; hit++ {
			for i := 0; i < step; i++ {
				sig = append(sig, b.Next())
			}
			b.Excite(0.85, 0.85, hand, seq.ZoneCenter, 0, seed+uint64(hit+1)*7919)
		}
		for i := 0; i < step; i++ {
			sig = append(sig, b.Next())
		}
		return batteryRMS(sig)
	}
	rmsL := rollRMS(seq.HandLeft, 21001)
	rmsR := rollRMS(seq.HandRight, 21002)
	if rmsL == 0 || rmsR == 0 {
		t.Fatalf("buzz-roll RMS zero: L %v R %v", rmsL, rmsR)
	}
	diffDB := math.Abs(20 * math.Log10(rmsR/rmsL))
	t.Logf("buzz-roll RMS L %.5f R %.5f diff %.2f dB", rmsL, rmsR, diffDB)
	if diffDB >= 1.5 {
		t.Fatalf("L/R buzz-roll RMS diff %.2f dB want < 1.5 dB (L %v R %v)", diffDB, rmsL, rmsR)
	}
	// Quad tension excitation is capped cleanly.
	for _, role := range []BandDrumRole{BandDrumQuad1, BandDrumQuad2, BandDrumQuad3, BandDrumQuad4} {
		q := mk(role, 9753)
		for hit := 0; hit < 8; hit++ {
			q.Excite(1.0, 1.0, seq.HandRight, seq.ZoneCenter, 0, uint64(31000+hit))
		}
		if q.tension > 0.44+1e-6 {
			t.Fatalf("%s tension %v want <= 0.44", role.Name(), q.tension)
		}
	}
	// Unmistakable low-body chest-choke energy, even 500 ms post-strike.
	bandEnergy := func(sig []float32) float64 {
		var total float64
		for freq := 80.0; freq <= 300.0; freq += 10.0 {
			var re, im float64
			for i, x := range sig {
				phase := 2 * math.Pi * freq * float64(i) / rate
				re += float64(x) * math.Cos(phase)
				im -= float64(x) * math.Sin(phase)
			}
			total += re*re + im*im
		}
		return total
	}
	c := mk(BandDrumCrash, 5150)
	c.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 2468)
	for i := 0; i < int(0.500*rate); i++ {
		_ = c.Next()
	}
	pre := make([]float32, int(0.015*rate))
	for i := range pre {
		pre[i] = c.Next()
	}
	c.Choke()
	post := make([]float32, int(0.015*rate))
	for i := range post {
		post[i] = c.Next()
	}
	preE, postE := bandEnergy(pre), bandEnergy(post)
	t.Logf("chest-choke 80-300 Hz energy pre %.4g post %.4g ratio %.2f", preE, postE, func() float64 {
		if preE == 0 {
			return math.Inf(1)
		}
		return postE / preE
	}())
	if postE < 3*preE {
		t.Fatalf("chest-choke low-body energy post %v want >= 3x pre %v", postE, preE)
	}
	for i := 0; i < 960; i++ {
		_ = c.Next()
	}
	if !c.Idle() {
		t.Fatal("choked crash not idle after choke limit")
	}
	if n := testing.AllocsPerRun(100, func() { _ = c.Next() }); n != 0 {
		t.Fatalf("Next allocated %g times per run", n)
	}
}

func TestBatteryV20QuadClarityClickAndChokeContact(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	quadTension := map[BandDrumRole]float64{BandDrumQuad1: 15, BandDrumQuad2: 14, BandDrumQuad3: 13, BandDrumQuad4: 12}
	for role, wantTension := range quadTension {
		cfg := batteryConfigFor(role)
		if cfg.t60 > 0.22 {
			t.Fatalf("%s t60 %v want <= 0.22", role.Name(), cfg.t60)
		}
		if cfg.tensionMS != wantTension {
			t.Fatalf("%s tensionMS %v want %v", role.Name(), cfg.tensionMS, wantTension)
		}
		if cfg.stickHP != 1200 || cfg.stickLP != 4600 {
			t.Fatalf("%s stick band %v/%v want 1200/4600", role.Name(), cfg.stickHP, cfg.stickLP)
		}
	}
	if cfg := batteryConfigFor(BandDrumSnare); cfg.stickHP != 2600 || cfg.stickLP != 9800 {
		t.Fatalf("snare stick band %v/%v want 2600/9800", cfg.stickHP, cfg.stickLP)
	}
	stickOf := func(role BandDrumRole, hand seq.Hand) float32 {
		b := mk(role, 4242)
		b.Excite(0.9, 0.5, hand, seq.ZoneCenter, 0, 4242)
		return b.stickEnv
	}
	snareStick := stickOf(BandDrumSnare, seq.HandRight)
	if clickStick := stickOf(BandDrumClick, seq.HandRight); !(clickStick > snareStick) {
		t.Fatalf("click stick transient %v not boosted over snare %v", clickStick, snareStick)
	}
	if rimStick := stickOf(BandDrumRim, seq.HandRight); !(rimStick > snareStick*1.6) {
		t.Fatalf("rim stick transient %v not > snare %v*1.6", rimStick, snareStick)
	}
	if quadStick := stickOf(BandDrumQuad2, seq.HandLeft); !(quadStick > stickOf(BandDrumSnare, seq.HandLeft)) {
		t.Fatalf("quad stick transient %v not boosted over left snare %v", quadStick, stickOf(BandDrumSnare, seq.HandLeft))
	}
	// Dual-rate cymbal: air sizzle decays faster than the hi wash.
	c := mk(BandDrumCrash, 9753)
	c.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 9753)
	hi0, air0 := c.plateHiWashEnv, c.plateAirWashEnv
	if hi0 <= 0 || air0 <= 0 {
		t.Fatalf("crash washes not struck: hi %v air %v", hi0, air0)
	}
	for i := 0; i < 4800; i++ {
		_ = c.Next()
	}
	if c.plateHiWashEnv <= 0 || c.plateAirWashEnv <= 0 {
		t.Fatalf("crash washes died too fast: hi %v air %v", c.plateHiWashEnv, c.plateAirWashEnv)
	}
	if got, want := float64(c.plateAirWashEnv/air0), float64(c.plateHiWashEnv/hi0); !(got < want*0.75) {
		t.Fatalf("air wash did not decay faster than hi: air ratio %g hi ratio %g", got, want)
	}
	// Two-stage chest choke: thud at 0 ms, scrape contact at ~3.2 ms.
	d := mk(BandDrumCrash, 778)
	d.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, 1358)
	for i := 0; i < int(0.150*rate); i++ {
		_ = d.Next()
	}
	var pre float64
	for i := 0; i < 480; i++ {
		if x := math.Abs(float64(d.Next())); x > pre {
			pre = x
		}
	}
	if pre == 0 {
		t.Fatal("crash silent before choke")
	}
	d.Choke()
	if d.chokeThudEnv <= 0 {
		t.Fatal("choke thud stage missing")
	}
	if d.chokeClampDelay <= 0 || d.chokePrePeak <= 0.02 {
		t.Fatalf("choke scrape stage not armed: delay %d prePeak %v", d.chokeClampDelay, d.chokePrePeak)
	}
	var first float64
	for i := 0; i < 240; i++ {
		if x := math.Abs(float64(d.Next())); x > first {
			first = x
		}
	}
	if first > pre*1.05+1e-6 {
		t.Fatalf("choke contact clicked: first %g pre %g", first, pre)
	}
	if d.chokeScrapeEnv <= 1e-3 {
		t.Fatalf("choke scrape stage missing after clamp delay: env %v", d.chokeScrapeEnv)
	}
	for i := 0; i < 720; i++ {
		_ = d.Next()
	}
	var tail float64
	for i := 0; i < 480; i++ {
		if x := math.Abs(float64(d.Next())); x > tail {
			tail = x
		}
	}
	if tail >= 1e-4 {
		t.Fatalf("choked crash not below 1e-4 by 960 frames: peak %g", tail)
	}
	if !d.Idle() {
		t.Fatal("choked crash not idle after 960 frames")
	}
	if n := testing.AllocsPerRun(50, func() { d.Choke(); _ = d.Next() }); n != 0 {
		t.Fatalf("choke-contact Next allocated %g times per run", n)
	}
}

func TestBatteryV22SnareTapCrackAndCymbalScrapePresence(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	bandEnergy := func(sig []float32, lo, hi, step float64) float64 {
		var total float64
		for freq := lo; freq <= hi; freq += step {
			var re, im float64
			for i, x := range sig {
				phase := 2 * math.Pi * freq * float64(i) / rate
				re += float64(x) * math.Cos(phase)
				im -= float64(x) * math.Sin(phase)
			}
			total += re*re + im*im
		}
		return total
	}
	// Single snare tap: crisp Kevlar/wire crack dominates the early
	// spectrum, with no hollow 250-600 Hz shell knock.
	s := mk(BandDrumSnare, 22001)
	s.Excite(0.9, 0.5, seq.HandRight, seq.ZoneCenter, 0, 22001)
	tap := make([]float32, 4096)
	for i := range tap {
		tap[i] = s.Next()
	}
	loE := bandEnergy(tap, 250, 600, 10)
	hiE := bandEnergy(tap, 2000, 10000, 50)
	if loE == 0 {
		t.Fatal("snare tap silent in 250-600 Hz")
	}
	t.Logf("snare tap 2-10 kHz / 250-600 Hz energy ratio %.3f", hiE/loE)
	if hiE/loE < 0.55 {
		t.Fatalf("snare tap crack ratio %g want >= 0.55", hiE/loE)
	}
	// Alternating-hand buzz roll at 42 ms spacing: the hand tilt no longer
	// toggles +-0.22 every hit, so no rigid 11.9 Hz AM line remains.
	b := mk(BandDrumSnare, 22002)
	step := int(0.042 * rate)
	roll := make([]float32, 0, 24*step)
	var tiltL, tiltR float32
	for hit := 0; hit < 24; hit++ {
		hand := seq.HandLeft
		if hit%2 == 1 {
			hand = seq.HandRight
		}
		b.Excite(0.85, 0.85, hand, seq.ZoneCenter, 0, uint64(22002+hit*7919))
		if hit == 0 {
			tiltL = b.pressRollHandTilt
		}
		if hit == 1 {
			tiltR = b.pressRollHandTilt
		}
		for i := 0; i < step; i++ {
			roll = append(roll, b.Next())
		}
	}
	line := batteryEnvelopeLine(roll, rate, 11.9)
	var sumSq float64
	for _, x := range roll {
		sumSq += float64(x) * float64(x)
	}
	normLine := line / (sumSq*float64(len(roll)) + 1e-18)
	t.Logf("buzz roll 11.9 Hz normalized envelope %.5f (raw %.4f) tilts L %.3f R %.3f", normLine, line, tiltL, tiltR)
	if normLine >= 0.01 {
		t.Fatalf("11.9 Hz buzz-roll normalized modulation %g want < 0.01", normLine)
	}
	if math.Abs(float64(tiltL)) > 0.20 || math.Abs(float64(tiltR)) > 0.20 || math.Abs(float64(tiltR-tiltL)) > 0.40 {
		t.Fatalf("press-roll hand tilt still toggles: L %v R %v", tiltL, tiltR)
	}
	// Chest choke 500 ms after a soft strike: the floored thud and scrape
	// stages stay present even as the plate wash has decayed.
	c := mk(BandDrumCrash, 22003)
	c.Excite(0.18, 0.5, seq.HandRight, seq.ZoneCenter, 0, 22003)
	for i := 0; i < int(0.500*rate); i++ {
		_ = c.Next()
	}
	pre := make([]float32, 480)
	for i := range pre {
		pre[i] = c.Next()
	}
	c.Choke()
	if c.chokeThudEnv <= 0 || c.chokeClampDelay <= 0 || c.chokePrePeak <= 0 {
		t.Fatalf("choke stages not armed at 500 ms: thud %v delay %d prePeak %v", c.chokeThudEnv, c.chokeClampDelay, c.chokePrePeak)
	}
	delay := c.chokeClampDelay
	post := make([]float32, 0, 960)
	for i := 0; i < delay; i++ {
		post = append(post, c.Next())
	}
	if c.chokeScrapeEnv <= 0.01 {
		t.Fatalf("bronze scrape stage missing at clamp delay: env %v", c.chokeScrapeEnv)
	}
	for i := 0; i < 480; i++ {
		post = append(post, c.Next())
	}
	lowPre := bandEnergy(pre, 80, 300, 10)
	lowPost := bandEnergy(post[:480], 80, 300, 10)
	midPre := bandEnergy(pre[len(pre)-200:], 800, 2400, 20)
	midPost := bandEnergy(post[delay:delay+200], 800, 2400, 20)
	t.Logf("chest choke low ratio %.2f scrape ratio %.2f", func() float64 {
		if lowPre == 0 {
			return math.Inf(1)
		}
		return lowPost / lowPre
	}(), func() float64 {
		if midPre == 0 {
			return math.Inf(1)
		}
		return midPost / midPre
	}())
	if lowPost <= 0 || (lowPre > 0 && lowPost < 2*lowPre) {
		t.Fatalf("chest knock missing: low post %g pre %g", lowPost, lowPre)
	}
	if midPost <= 0 || (midPre > 0 && midPost < 2*midPre) {
		t.Fatalf("bronze scrape not >= 2x pre-choke 800-2400 Hz: post %g pre %g", midPost, midPre)
	}
	for len(post) < 960 {
		post = append(post, c.Next())
	}
	if !c.Idle() {
		t.Fatal("choked crash not idle by 960 frames")
	}
	if n := testing.AllocsPerRun(100, func() { _ = c.Next() }); n != 0 {
		t.Fatalf("Next allocated %g times per run", n)
	}
}

func TestBatteryV23StatefulRollCoupledPlatesAndVariedChoke(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// (a) 42 ms alternating L/R buzz roll (11.9 Hz hand alternation):
	// 12 Hz AM depth stays bounded (amp < 0.08, power < 0.0064).
	{
		b := mk(BandDrumSnare, 230023)
		const interval = 2016 // 42 ms at 48 kHz; L/R period = 84 ms (~11.9 Hz)
		const primaries = 48
		sig := make([]float32, interval*primaries)
		for p := 0; p < primaries; p++ {
			hand := seq.HandLeft
			if p%2 == 1 {
				hand = seq.HandRight
			}
			b.Excite(0.85, 0.85, hand, seq.ZoneCenter, 0, uint64(230000+p*97))
			for i := 0; i < interval; i++ {
				sig[p*interval+i] = b.Next()
			}
		}
		const window = 240
		env := make([]float64, len(sig))
		var cum float64
		cumArr := make([]float64, len(sig)+1)
		for i, x := range sig {
			ax := float64(x)
			if ax < 0 {
				ax = -ax
			}
			cum += ax
			cumArr[i+1] = cum
		}
		for i := range env {
			lo := i - window + 1
			if lo < 0 {
				lo = 0
			}
			env[i] = (cumArr[i+1] - cumArr[lo]) / float64(i+1-lo)
		}
		skip := rate / 4
		var mean float64
		count := 0
		for i := skip; i < len(env)-skip; i++ {
			mean += env[i]
			count++
		}
		mean /= float64(count)
		var sc, ss float64
		for i := skip; i < len(env)-skip; i++ {
			phase := 2 * math.Pi * 11.9 * float64(i) / rate
			v := env[i] - mean
			sc += v * math.Cos(phase)
			ss += v * math.Sin(phase)
		}
		amp := 2 * math.Sqrt(sc*sc+ss*ss) / (float64(count) * mean)
		power := amp * amp
		t.Logf("V23 roll 11.9 Hz AM amp %.5f power %.6f", amp, power)
		if !(power < 0.0064) {
			t.Fatalf("V23 42ms roll 11.9 Hz AM power %.6f want < 0.0064 (amp %.4f)", power, amp)
		}
	}
	// (b) Coupled plates beat measurably across 0.4..2.0 s, zero allocs.
	{
		b := mk(BandDrumCrash, 230124)
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 230124)
		sig := make([]float32, 2*rate)
		for i := range sig {
			sig[i] = b.Next()
		}
		var rms []float64
		for w := 0; w < 16; w++ {
			start := int(0.4*rate) + w*rate/10 // 100 ms windows, 0.4..2.0 s
			seg := sig[start : start+rate/10]
			rms = append(rms, batteryRMS(seg))
		}
		lo, hi := rms[0], rms[0]
		var sum float64
		for _, v := range rms {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
			sum += v
		}
		mean := sum / float64(len(rms))
		variation := (hi - lo) / mean
		t.Logf("V23 plate window RMS variation %.4f (lo %.5f hi %.5f mean %.5f)", variation, lo, hi, mean)
		if !(variation > 0.05) {
			t.Fatalf("V23 coupled plate beating variation %.4f want > 0.05", variation)
		}
		if n := testing.AllocsPerRun(50, func() {
			for i := 0; i < 480; i++ {
				_ = b.Next()
			}
		}); n != 0 {
			t.Fatalf("V23 plate Next allocated %g times per run", n)
		}
	}
	// (c) Consecutive chokes at 150 ms vs 500 ms differ in contact timing/spectrum.
	{
		b := mk(BandDrumCrash, 230320)
		chokeRender := func(id uint64, waitMS int) (sig []float32, delay int, thudSin, scrape1Sin, scrape2Sin float32) {
			b.Reset()
			b.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, id)
			for i := 0; i < int(float64(waitMS)/1000*rate); i++ {
				_ = b.Next()
			}
			b.Choke()
			delay = b.chokeClampDelay
			thudSin = b.chokeThudSin
			scrape1Sin = b.chokeScrape1Sin
			scrape2Sin = b.chokeScrape2Sin
			sig = make([]float32, 960)
			for i := range sig {
				sig[i] = b.Next()
			}
			if !b.Idle() {
				t.Fatal("V23 choked crash not idle by 960 frames")
			}
			return sig, delay, thudSin, scrape1Sin, scrape2Sin
		}
		sig1, delay1, thud1, scr1a, scr2a := chokeRender(230320, 150)
		sig2, delay2, thud2, scr1b, scr2b := chokeRender(230320, 500)
		t.Logf("V23 choke delays %d/%d thudSin %v/%v scrapeSin %v/%v %v/%v", delay1, delay2, thud1, thud2, scr1a, scr1b, scr2a, scr2b)
		if delay1 < 1 || delay2 < 1 {
			t.Fatalf("V23 choke clamp delays must be >=1: %d %d", delay1, delay2)
		}
		distinct := delay1 != delay2 || thud1 != thud2 || scr1a != scr1b || scr2a != scr2b
		var maxDiff float64
		for i := range sig1 {
			d := math.Abs(float64(sig1[i] - sig2[i]))
			if d > maxDiff {
				maxDiff = d
			}
		}
		corr := batteryCrashSpectrumCorrelation(batteryCrashSpectrum(sig1), batteryCrashSpectrum(sig2))
		t.Logf("V23 consecutive choke maxDiff %.6f spectrumCorr %.4f", maxDiff, corr)
		if !distinct && !(maxDiff > 1e-4) {
			t.Fatal("V23 consecutive chokes are identical clones")
		}
		if corr > 0.999 {
			t.Fatalf("V23 consecutive choke spectra not distinct: corr %.4f", corr)
		}
		if n := testing.AllocsPerRun(50, func() { b.Choke(); _ = b.Next() }); n != 0 {
			t.Fatalf("V23 choke Next allocated %g times per run", n)
		}
	}
}

func TestBatteryV24SoftTapBalanceLateBronzeBeatingAndTimpaniContact(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// (a) Soft non-roll taps: L/R RMS stays balanced (no 9.5 dB stick
	// drop on the left hand) while right remains the brighter hand.
	{
		tapStats := func(hand seq.Hand, id uint64) (rms, hf float64) {
			b := mk(BandDrumSnare, 24001)
			b.Excite(0.25, 0.5, hand, seq.ZoneCenter, 0, id)
			sig := make([]float32, 2048)
			for i := range sig {
				sig[i] = b.Next()
			}
			rms = batteryRMS(sig)
			var total, diff float64
			var prev float32
			for _, x := range sig {
				total += float64(x) * float64(x)
				d := float64(x - prev)
				diff += d * d
				prev = x
			}
			if total > 0 {
				hf = diff / total
			}
			return rms, hf
		}
		var rmsR, rmsL, hfR, hfL float64
		const pairs = 6
		for i := 0; i < pairs; i++ {
			id := uint64(24000 + i*1319)
			r, hr := tapStats(seq.HandRight, id)
			l, hl := tapStats(seq.HandLeft, id)
			rmsR += r
			rmsL += l
			hfR += hr
			hfL += hl
		}
		rmsR /= pairs
		rmsL /= pairs
		hfR /= pairs
		hfL /= pairs
		t.Logf("V24 soft tap RMS R %.5f L %.5f HF R %.4f L %.4f", rmsR, rmsL, hfR, hfL)
		if rmsR == 0 || rmsL == 0 {
			t.Fatal("V24 soft tap silent")
		}
		if ratio := rmsR / rmsL; ratio < 0.60 || ratio > 1.67 {
			t.Fatalf("V24 soft tap L/R RMS unbalanced: R/L %.3f", ratio)
		}
		if hfL == 0 || hfR <= hfL*1.05 {
			t.Fatalf("V24 soft tap right not brighter: HF R %.4f L %.4f", hfR, hfL)
		}
	}
	// (b) Late bronze (1.8..2.4 s) still beats: windowed RMS varies.
	{
		b := mk(BandDrumCrash, 24002)
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 24002)
		sig := make([]float32, int(2.4*rate))
		for i := range sig {
			sig[i] = b.Next()
		}
		const win = rate / 100 // 10 ms windows
		var rms []float64
		for start := int(1.8 * rate); start+win <= len(sig); start += win {
			rms = append(rms, batteryRMS(sig[start:start+win]))
		}
		var mean, varSum float64
		for _, v := range rms {
			mean += v
		}
		mean /= float64(len(rms))
		for _, v := range rms {
			d := v - mean
			varSum += d * d
		}
		sd := math.Sqrt(varSum / float64(len(rms)))
		cv := 0.0
		if mean > 0 {
			cv = sd / mean
		}
		t.Logf("V24 late bronze 1.8-2.4s RMS mean %.6f sd %.6f cv %.4f windows %d", mean, sd, cv, len(rms))
		if mean == 0 || !(cv > 0.08) {
			t.Fatalf("V24 late bronze beating cv %.4f (mean %.6f sd %.6f) want > 0.08", cv, mean, sd)
		}
	}
	// (c) Consecutive plate chokes (bright early vs aged) are distinct
	// waveforms, not clones with the same thud polarity/shape.
	{
		chokeWave := func(id uint64, waitMS int) []float32 {
			b := mk(BandDrumCrash, 24003)
			b.Excite(0.95, 0.7, seq.HandRight, seq.ZoneCenter, 0, id)
			for i := 0; i < int(float64(waitMS)/1000*rate); i++ {
				_ = b.Next()
			}
			b.Choke()
			sig := make([]float32, 960)
			for i := range sig {
				sig[i] = b.Next()
			}
			return sig
		}
		a := chokeWave(9101, 250)
		c := chokeWave(9202, 850)
		var ma, mc, num, da, dc float64
		for i := range a {
			ma += float64(a[i])
			mc += float64(c[i])
		}
		ma /= float64(len(a))
		mc /= float64(len(c))
		for i := range a {
			va := float64(a[i]) - ma
			vc := float64(c[i]) - mc
			num += va * vc
			da += va * va
			dc += vc * vc
		}
		corr := 0.0
		if da > 0 && dc > 0 {
			corr = num / math.Sqrt(da*dc)
		}
		t.Logf("V24 consecutive choke waveform corr %.4f", corr)
		if !(math.Abs(corr) < 0.60) {
			t.Fatalf("V24 consecutive choke waveforms not distinct: corr %.4f", corr)
		}
	}
	// (d) Timpani felt-mallet contact in 1.8..4 kHz with negligible
	// 6..12 kHz, and zero allocations. 
	{
		var contact, hi, total float64
		for hit := 0; hit < 4; hit++ {
			b := mk(BandDrumTimpani2, 24004)
			b.Excite(0.9, 0.6, seq.HandRight, seq.ZoneCenter, 0, uint64(9301+hit*17))
			sig := make([]float32, 4096)
			for i := range sig {
				sig[i] = b.Next()
			}
			spec := batteryCrashSpectrum(sig)
			contact += batteryBandPower(spec, rate, 1800, 4000)
			hi += batteryBandPower(spec, rate, 6000, 12000)
			total += batteryBandPower(spec, rate, 100, 12000)
			if hit == 0 {
				if n := testing.AllocsPerRun(100, func() { _ = b.Next() }); n != 0 {
					t.Fatalf("V24 timpani Next allocated %g times per run", n)
				}
			}
		}
		t.Logf("V24 timpani contact %.6g hi %.6g total %.6g", contact, hi, total)
		if total == 0 || contact == 0 {
			t.Fatal("V24 timpani contact/total silent")
		}
		if hi >= 0.01*total {
			t.Fatalf("V24 timpani 6-12 kHz %.4f of total want < 0.01", hi/total)
		}
		if contact <= hi {
			t.Fatalf("V24 timpani 1.8-4 kHz contact %.6g not above 6-12 kHz %.6g", contact, hi)
		}
	}
}

func TestBatteryV25MultiClusterLateBeatingHighSurvivalAndBuzzSmoothness(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// (a) Late crash tail (1.8..2.5 s): no single 40 Hz window hogs the
	// power, power is spread across the beating clusters, and >3 kHz
	// metallic partials survive without relying on broadband hiss.
	{
		b := mk(BandDrumCrash, 25001)
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 25001)
		sig := make([]float32, int(2.5*rate))
		for i := range sig {
			sig[i] = b.Next()
		}
		late := sig[int(1.8*rate):]
		if batteryRMS(late) == 0 {
			t.Fatal("V25 late crash silent")
		}
		// 4096-sample spectrum (~11.7 Hz/bin); scan 40 Hz windows.
		spec := batteryCrashSpectrum(late)
		n := len(late)
		if n > 4096 {
			n = 4096
		}
		var total float64
		for k := 1; k < len(spec); k++ {
			total += spec[k]
		}
		maxWin := 0.0
		binHz := float64(rate) / float64(n)
		winBins := int(40 / binHz)
		if winBins < 1 {
			winBins = 1
		}
		for start := 1; start+winBins < len(spec); start++ {
			var w float64
			for k := start; k < start+winBins; k++ {
				w += spec[k]
			}
			if total > 0 && w/total > maxWin {
				maxWin = w / total
			}
		}
		hi := batteryBandPower(spec, rate, 3000, 12000)
		band1080 := batteryBandPower(spec, rate, 1040, 1160)
		band1530 := batteryBandPower(spec, rate, 1470, 1590)
		band2150 := batteryBandPower(spec, rate, 2090, 2210)
		band2900 := batteryBandPower(spec, rate, 2840, 2960)
		totalBand := band1080 + band1530 + band2150 + band2900 + hi
		t.Logf("V25 late crash max40Hz %.4f hi3k %.4f clusters %.4g %.4g %.4g %.4g", maxWin, hi/total, band1080/totalBand, band1530/totalBand, band2150/totalBand, band2900/totalBand)
		if total == 0 || hi == 0 {
			t.Fatal("V25 late crash spectrum silent")
		}
		if maxWin > 0.25 {
			t.Fatalf("V25 late crash single 40Hz window %.4f of power want <= 0.25", maxWin)
		}
		if hi/total < 0.005 {
			t.Fatalf("V25 late crash >3kHz survival %.5f want >= 0.005", hi/total)
		}
		// At least four of the five clusters carry a real share.
		clusters := []float64{band1080, band1530, band2150, band2900, hi}
		present := 0
		for _, c := range clusters {
			if totalBand > 0 && c/totalBand > 0.03 {
				present++
			}
		}
		if present < 4 {
			t.Fatalf("V25 late crash only %d/5 clusters present", present)
		}
		// The old ~1.53 kHz whistle must no longer dominate.
		if totalBand > 0 && band1530/totalBand > 0.40 {
			t.Fatalf("V25 late crash 1.53k cluster %.4f want <= 0.40", band1530/totalBand)
		}
		if n := testing.AllocsPerRun(50, func() { _ = b.Next() }); n != 0 {
			t.Fatalf("V25 crash Next allocated %g", n)
		}
	}
	// (b) Buzz roll: <600 Hz envelope is smooth at the stroke rate
	// (42 ms spacing ~ 23.8 Hz fundamental, checked at 12 Hz AM) and
	// 3-8 kHz AM stays low, while roll level stays near tap level.
	{
		rollSig := func() []float32 {
			b := mk(BandDrumSnare, 25002)
			step := int(0.042 * rate)
			sig := make([]float32, 0, rate)
			b.Excite(0.85, 0.85, seq.HandRight, seq.ZoneCenter, 0, 25002)
			for hit := 0; hit < 24; hit++ {
				for i := 0; i < step; i++ {
					sig = append(sig, b.Next())
				}
				b.Excite(0.85, 0.85, seq.HandRight, seq.ZoneCenter, 0, 25002+uint64(hit+1)*7919)
			}
			for i := 0; i < step; i++ {
				sig = append(sig, b.Next())
			}
			return sig
		}
		amDB := func(bandSig []float32) float64 {
			env := make([]float64, len(bandSig))
			cum := 0.0
			// 5 ms moving average of |x| (240 samples at 48 kHz).
			window := 240
			abs := make([]float64, len(bandSig))
			for i, x := range bandSig {
				v := float64(x)
				if v < 0 {
					v = -v
				}
				abs[i] = v
				cum += v
			}
			_ = cum
			prefix := make([]float64, len(abs)+1)
			for i, v := range abs {
				prefix[i+1] = prefix[i] + v
			}
			for i := range env {
				lo := i - window + 1
				if lo < 0 {
					lo = 0
				}
				env[i] = (prefix[i+1] - prefix[lo]) / float64(i+1-lo)
			}
			skip := rate / 4
			var mean float64
			cnt := 0
			for i := skip; i < len(env)-skip; i++ {
				mean += env[i]
				cnt++
			}
			if cnt == 0 || mean == 0 {
				return 0
			}
			mean /= float64(cnt)
			var sc, ss float64
			for i := skip; i < len(env)-skip; i++ {
				phase := 2 * math.Pi * 12 * float64(i) / rate
				v := env[i] - mean
				sc += v * math.Cos(phase)
				ss += v * math.Sin(phase)
			}
			amp := 2 * math.Sqrt(sc*sc+ss*ss) / float64(cnt)
			if mean == 0 || amp == 0 {
				return 0
			}
			return 20 * math.Log10(1 + amp/mean)
		}
		sig := rollSig()
		rollRMS := batteryRMS(sig)
		lowpass600 := func(in []float32) []float32 {
			out := make([]float32, len(in))
			a := 1 - math.Exp(-2*math.Pi*600/rate)
			lp1, lp2 := 0.0, 0.0
			for i, x := range in {
				lp1 += a * (float64(x) - lp1)
				lp2 += a * (lp1 - lp2)
				out[i] = float32(lp2)
			}
			return out
		}
		band38k := func(in []float32) []float32 {
			out := make([]float32, len(in))
			aHP := 1 - math.Exp(-2*math.Pi*3000/rate)
			aLP := 1 - math.Exp(-2*math.Pi*8000/rate)
			hp, lp := 0.0, 0.0
			for i, x := range in {
				hp += aHP * (float64(x) - hp)
				band := float64(x) - hp
				lp += aLP * (band - lp)
				out[i] = float32(lp)
			}
			return out
		}
		lowAM := amDB(lowpass600(sig))
		highAM := amDB(band38k(sig))
		t.Logf("V25 buzz roll RMS %.5f lowAM %.3f dB high3-8kAM %.3f dB", rollRMS, lowAM, highAM)
		if rollRMS == 0 {
			t.Fatal("V25 buzz roll silent")
		}
		if lowAM >= 0.30 {
			t.Fatalf("V25 buzz roll <600Hz 12Hz AM %.3f dB want < 0.30", lowAM)
		}
		if highAM > 0.18 {
			t.Fatalf("V25 buzz roll 3-8kHz 12Hz AM %.3f dB want <= 0.18", highAM)
		}
		// Tap reference at matching force for level comparison.
		tb := mk(BandDrumSnare, 25003)
		tb.Excite(0.85, 0.5, seq.HandRight, seq.ZoneCenter, 0, 25003)
		tap := make([]float32, 2048)
		for i := range tap {
			tap[i] = tb.Next()
		}
		tapRMS := batteryRMS(tap)
		t.Logf("V25 tap RMS %.5f roll/tap %.3f", tapRMS, rollRMS/tapRMS)
		if tapRMS == 0 || rollRMS/tapRMS < 0.35 {
			t.Fatalf("V25 buzz roll too quiet vs tap: roll %.5f tap %.5f", rollRMS, tapRMS)
		}
	}
	// (c) Timpani roll/re-strike: rapid re-excitation trims accumulated
	// <250 Hz mud relative to a single strike, and a single strike
	// still speaks at the fundamental.
	{
		low250 := func(sig []float32) float64 {
			var total float64
			spec := batteryCrashSpectrum(sig)
			total = batteryBandPower(spec, rate, 40, 250)
			return total
		}
		single := mk(BandDrumTimpani2, 25004)
		single.Excite(0.9, 0.6, seq.HandRight, seq.ZoneCenter, 0, 25004)
		ssig := make([]float32, int(0.25*rate))
		for i := range ssig {
			ssig[i] = single.Next()
		}
		roll := mk(BandDrumTimpani2, 25004)
		rsig := make([]float32, 0, int(0.25*rate))
		roll.Excite(0.9, 0.6, seq.HandRight, seq.ZoneCenter, 0, 25004)
		step := int(0.042 * rate)
		for hit := 0; hit < 5; hit++ {
			for i := 0; i < step; i++ {
				rsig = append(rsig, roll.Next())
			}
			roll.Excite(0.9, 0.6, seq.HandRight, seq.ZoneCenter, 0, 25005+uint64(hit))
		}
		t.Logf("V25 timpani single <250 %.4g roll <250 %.4g", low250(ssig), low250(rsig))
		if low250(ssig) == 0 {
			t.Fatal("V25 timpani single silent in <250 Hz")
		}
		// Config trim: re-strike damping keeps the roll's accumulated
		// low end from exceeding roughly twice a single strike's.
		if low250(rsig) > 4*low250(ssig) {
			t.Fatalf("V25 timpani roll <250Hz mud %.4g vs single %.4g exceeds 4x", low250(rsig), low250(ssig))
		}
		if n := testing.AllocsPerRun(50, func() { _ = roll.Next() }); n != 0 {
			t.Fatalf("V25 timpani Next allocated %g", n)
		}
	}
}

// TestBatteryV26TapAccentRangeBronzeUpperReachAndTimpaniFeltScaling covers
// the v26 upgrades: (a) an accented snare tap (pressure 0.66, as the kit
// now sends for StrokeAccent) must not enter press-roll and must separate
// clearly from a vel=94 tap, (b) crash upper bronze modes survive at
// 1.5..2.5 s as discrete modal power without a raised broadband floor or
// a single ~1.53 kHz whistle, (c) timpani felt contact brightens with
// force, and (d) Next still allocates nothing.
func TestBatteryV26TapAccentRangeBronzeUpperReachAndTimpaniFeltScaling(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	peakRMS := func(sig []float32) (float64, float64) {
		peak := 0.0
		for _, x := range sig {
			if v := math.Abs(float64(x)); v > peak {
				peak = v
			}
		}
		return peak, batteryRMS(sig)
	}
	// (a) Accented tap vs vel=94 tap, identical seed/stroke/hand.
	tapSig := func(force, pressure float32, seed uint64) (*BatteryState, []float32) {
		b := mk(BandDrumSnare, 26001)
		b.Excite(force, pressure, seq.HandLeft, seq.ZoneCenter, 0, seed)
		sig := make([]float32, 4800)
		for i := range sig {
			sig[i] = b.Next()
		}
		return b, sig
	}
	accentB, accentSig := tapSig(1.0, 0.66, 26001) // Hit(vel, accent=true) contact
	if accentB.inPressRoll {
		t.Fatal("V26 accented tap entered press roll")
	}
	_, softSig := tapSig(94.0/127.0, 0.5, 26001)
	accentPeak, accentRMS := peakRMS(accentSig)
	softPeak, softRMS := peakRMS(softSig)
	if softPeak == 0 || softRMS == 0 {
		t.Fatal("V26 soft tap silent")
	}
	peakDB := 20 * math.Log10(accentPeak/softPeak)
	rmsDB := 20 * math.Log10(accentRMS/softRMS)
	t.Logf("V26 accent vs vel94: peak %.3f dB RMS %.3f dB (peak %g/%g)", peakDB, rmsDB, accentPeak, softPeak)
	if peakDB < 2.2 || rmsDB < 3.5 {
		t.Fatalf("V26 accent separation too small: peak %.2f dB RMS %.2f dB want >=2.2/3.5", peakDB, rmsDB)
	}
	if n := testing.AllocsPerRun(50, func() { _ = accentB.Next() }); n != 0 {
		t.Fatalf("V26 snare Next allocated %g", n)
	}
	// (b) Crash tail 1.5..2.5 s: discrete 3..12 kHz modal power, low
	// broadband floor (p25 bin), no single-frequency concentration.
	{
		b := mk(BandDrumCrash, 26002)
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 26002)
		sig := make([]float32, int(2.5*rate))
		for i := range sig {
			sig[i] = b.Next()
		}
		late := sig[int(1.5*rate) : int(1.5*rate)+4096]
		spec := batteryCrashSpectrum(late)
		var total float64
		for k := 1; k < len(spec); k++ {
			total += spec[k]
		}
		if total == 0 {
			t.Fatal("V26 crash late tail silent")
		}
		hi := batteryBandPower(spec, rate, 3000, 12000)
		conc153 := batteryBandPower(spec, rate, 1450, 1620) / total
		var hiBins []float64
		for k := 1; k < len(spec); k++ {
			freq := float64(k) * rate / 4096
			if freq >= 3000 && freq < 12000 {
				hiBins = append(hiBins, spec[k])
			}
		}
		sort.Float64s(hiBins)
		p25 := hiBins[len(hiBins)/4]
		floorShare := p25 * float64(len(hiBins)) / hi
		t.Logf("V26 crash late hi3-12k/total %.4f conc1.53k %.3f p25floorShare %.3f hi %.4g", hi/total, conc153, floorShare, hi)
		if hi/total < 0.002 {
			t.Fatalf("V26 crash late 3-12k modal power too low: share %.5f", hi/total)
		}
		if conc153 > 0.25 {
			t.Fatalf("V26 crash late ~1.53k concentration %.3f want <=0.25", conc153)
		}
		if floorShare > 0.60 {
			t.Fatalf("V26 crash late 3-12k dominated by broadband floor: p25 share %.3f", floorShare)
		}
		if n := testing.AllocsPerRun(50, func() { _ = b.Next() }); n != 0 {
			t.Fatalf("V26 crash Next allocated %g", n)
		}
	}
	// (c) Timpani felt: loud strike opens the stick low-pass and raises
	// 2..6 kHz felt power relative to the kettle body vs a soft strike.
	feltContrast := func(force float32) (*BatteryState, float64) {
		b := mk(BandDrumTimpani1, 26003)
		b.Excite(force, 0.6, seq.HandRight, seq.ZoneCenter, 0, 26003)
		sig := make([]float32, 4096)
		for i := range sig {
			sig[i] = b.Next()
		}
		spec := batteryCrashSpectrum(sig)
		felt := batteryBandPower(spec, rate, 2000, 6000)
		body := batteryBandPower(spec, rate, 50, 400)
		if body == 0 {
			t.Fatal("V26 timpani body silent")
		}
		return b, felt / body
	}
	loudB, loudContrast := feltContrast(0.95)
	softB, softContrast := feltContrast(0.55)
	t.Logf("V26 timpani felt/body loud %.5f soft %.5f stickLPAlphaAct loud %.5f soft %.5f", loudContrast, softContrast, loudB.stickLPAlphaAct, softB.stickLPAlphaAct)
	if !(loudB.stickLPAlphaAct > softB.stickLPAlphaAct) {
		t.Fatalf("V26 timpani felt cutoff did not rise with force: loud %g soft %g", loudB.stickLPAlphaAct, softB.stickLPAlphaAct)
	}
	if loudContrast <= softContrast {
		t.Fatalf("V26 timpani loud felt contrast %.5f not above soft %.5f", loudContrast, softContrast)
	}
}

func TestBatteryV27CymbalMultiClusterSnareRollExitAndTimpaniMonotonicFelt(t *testing.T) {
	const rate = 48000
	mk := func(role BandDrumRole, seed uint64) *BatteryState {
		b, err := NewBatteryState(rate, role, seed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// (a) Crash tail 1.5..2.5 s: the extra upper bronze clusters spread
	// 3..12 kHz power so no band hogs it and the broadband floor stays low.
	{
		b := mk(BandDrumCrash, 26002)
		b.Excite(0.9, 0.7, seq.HandLeft, seq.ZoneCenter, 0, 26002)
		sig := make([]float32, int(2.5*rate))
		for i := range sig {
			sig[i] = b.Next()
		}
		late := sig[int(1.5*rate) : int(1.5*rate)+4096]
		spec := batteryCrashSpectrum(late)
		var total float64
		for k := 1; k < len(spec); k++ {
			total += spec[k]
		}
		if total == 0 {
			t.Fatal("V27 crash late tail silent")
		}
		hi := batteryBandPower(spec, rate, 3000, 12000)
		if hi == 0 {
			t.Fatal("V27 crash late 3-12 kHz silent")
		}
		share44 := batteryBandPower(spec, rate, 4400, 5000) / hi
		bands := [][2]float64{{3500, 4400}, {4400, 5000}, {5000, 7000}, {7000, 12000}}
		nStrong := 0
		for _, band := range bands {
			if batteryBandPower(spec, rate, band[0], band[1])/hi >= 0.10 {
				nStrong++
			}
		}
		var hiBins []float64
		for k := 1; k < len(spec); k++ {
			freq := float64(k) * rate / 4096
			if freq >= 3000 && freq < 12000 {
				hiBins = append(hiBins, spec[k])
			}
		}
		sort.Float64s(hiBins)
		p25 := hiBins[len(hiBins)/4]
		floorShare := p25 * float64(len(hiBins)) / hi
		t.Logf("V27 crash late hi/total %.4f share4.4-5k %.3f strongBands %d p25floorShare %.3f", hi/total, share44, nStrong, floorShare)
		if share44 > 0.42 {
			t.Fatalf("V27 crash 4.4-5.0 kHz share %.3f want <=0.42 of 3-12 kHz", share44)
		}
		if nStrong < 3 {
			t.Fatalf("V27 crash only %d of 4 hi bands >=10%% of 3-12 kHz, want >=3", nStrong)
		}
		if hi/total < 0.14 {
			t.Fatalf("V27 crash late 3-12 kHz/total %.4f want >=0.14", hi/total)
		}
		if floorShare > 0.45 {
			t.Fatalf("V27 crash late 3-12 kHz dominated by broadband floor: p25 share %.3f want <=0.45", floorShare)
		}
		if n := testing.AllocsPerRun(50, func() { _ = b.Next() }); n != 0 {
			t.Fatalf("V27 crash Next allocated %g", n)
		}
	}
	// (b) Snare pressed-roll exit: buzzes every 42 ms ramp 66..118/127 at
	// p=0.80, the last ending 80 ms before a 122/127, p=0.66 accent. The
	// <600 Hz level must bridge the gap (trough in the 10 ms just before
	// the accent, accent RMS over its first 10 ms) without a cliff, while
	// an isolated accent still clearly outrings a vel=94 tap.
	{
		segMS := func(ms float64) int { return int(ms * rate / 1000) }
		b := mk(BandDrumSnare, 27001)
		totalSamples := segMS(294+80+120)
		sig := make([]float32, totalSamples)
		idx := 0
		render := func(n int) {
			for j := 0; j < n; j++ {
				sig[idx] = b.Next()
				idx++
			}
		}
		for i := 0; i < 8; i++ {
			vel := 66 + 52*float64(i)/7
			hand := seq.HandLeft
			if i%2 == 1 {
				hand = seq.HandRight
			}
			b.Excite(float32(vel)/127, 0.80, hand, seq.ZoneCenter, 0, uint64(27010+i))
			if i < 7 {
				render(segMS(42))
			} else {
				render(segMS(80))
			}
		}
		accentIdx := idx
		b.Excite(122.0/127.0, 0.66, seq.HandLeft, seq.ZoneCenter, 0, 27020)
		render(segMS(120))
		alpha600 := 1 - math.Exp(-2*math.Pi*600/rate)
		lp := make([]float32, len(sig))
		var lp1, lp2 float64
		for i, x := range sig {
			lp1 += alpha600 * (float64(x) - lp1)
			lp2 += alpha600 * (lp1 - lp2)
			lp[i] = float32(lp2)
		}
		win := segMS(10)
		troughRMS := batteryRMS(lp[accentIdx-win : accentIdx])
		accentRMS := batteryRMS(lp[accentIdx : accentIdx+win])
		if troughRMS == 0 || accentRMS == 0 {
			t.Fatalf("V27 roll-exit trough/accent silent: trough %g accent %g", troughRMS, accentRMS)
		}
		jumpDB := 20 * math.Log10(accentRMS/troughRMS)
		t.Logf("V27 roll-exit <600 Hz trough %.5f accent %.5f jump %.2f dB", troughRMS, accentRMS, jumpDB)
		if jumpDB > 22 {
			t.Fatalf("V27 roll-exit <600 Hz jump %.2f dB want <=22", jumpDB)
		}
		isoRMS := func(force, pressure float32) float64 {
			bb := mk(BandDrumSnare, 27001)
			bb.Excite(force, pressure, seq.HandLeft, seq.ZoneCenter, 0, 27020)
			s := make([]float32, 4800)
			for i := range s {
				s[i] = bb.Next()
			}
			return batteryRMS(s)
		}
		isoAccent := isoRMS(122.0/127.0, 0.66)
		isoTap := isoRMS(94.0/127.0, 0.5)
		if isoTap == 0 {
			t.Fatal("V27 isolated vel94 tap silent")
		}
		isoDB := 20 * math.Log10(isoAccent/isoTap)
		t.Logf("V27 isolated accent vs vel94 RMS %.2f dB (accent %.5f tap %.5f)", isoDB, isoAccent, isoTap)
		if isoDB < 3.5 {
			t.Fatalf("V27 isolated accent vs vel94 RMS %.2f dB want >=3.5", isoDB)
		}
	}
	// (c) Timpani felt: contact/body dB (2.5..5.5 kHz over 0..12 ms vs
	// <155 Hz over 10..45 ms) must rise strictly with force on fresh
	// states, with no dip at mid force.
	{
		bandPower := func(sig []float32, lo, hi float64) float64 {
			n := len(sig)
			var sum float64
			for k := 1; k*2 < n; k++ {
				freq := float64(k) * rate / float64(n)
				if freq < lo || freq >= hi {
					continue
				}
				var re, im float64
				for i, x := range sig {
					w := 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
					v := float64(x) * w
					ang := 2 * math.Pi * float64(k) * float64(i) / float64(n)
					re += v * math.Cos(ang)
					im -= v * math.Sin(ang)
				}
				sum += re*re + im*im
			}
			return sum
		}
		metric := func(role BandDrumRole, f float32) float64 {
			bb := mk(role, 27003)
			bb.Excite(f, 0.5, seq.HandRight, seq.ZoneCenter, 0, 1001)
			sig := make([]float32, 4096)
			for i := range sig {
				sig[i] = bb.Next()
			}
			contact := bandPower(sig[:int(0.012*rate)], 2500, 5500)
			body := bandPower(sig[int(0.010*rate):int(0.045*rate)], 0, 155)
			if contact == 0 || body == 0 {
				t.Fatalf("V27 timpani %v f=%.2f silent contact %g body %g", role, f, contact, body)
			}
			return 10 * math.Log10(contact/body)
		}
		forces := []float32{0.35, 0.55, 0.75, 0.90, 1.00}
		for _, role := range []BandDrumRole{BandDrumTimpani1, BandDrumTimpani2} {
			vals := make([]float64, len(forces))
			for i, f := range forces {
				vals[i] = metric(role, f)
			}
			t.Logf("V27 timpani %v contact-body dB %v", role, vals)
			for i := 1; i < len(vals); i++ {
				if !(vals[i] > vals[i-1]) {
					t.Fatalf("V27 timpani %v felt curve not strictly increasing at step %d: %v", role, i, vals)
				}
			}
			if span := vals[len(vals)-1] - vals[0]; span < 3.0 {
				t.Fatalf("V27 timpani %v felt span %.2f dB want >=3.0: %v", role, span, vals)
			}
		}
	}
}
