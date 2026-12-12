//go:build !tinygo

package pro

import (
	"math"
	"testing"
)

// keyedLowShelf is a low-shelf dynamic band whose detector is a 2nd-order
// low-pass at 300 Hz: it hears the key's low end flat.
func keyedLowShelf(t *testing.T, rate int, opts DynamicOptions) *DynamicEQ {
	t.Helper()
	var bands [4]DynamicBand
	bands[0] = DynamicBand{Band: Band{Enabled: true, Type: LowShelf, FrequencyHz: 300, Q: 0.707}, DynThreshDB: -40, DynRangeDB: -24}
	d, err := NewDynamicEQWith(rate, bands, opts)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func dynSine(i, rate int, hz, amp float64) float32 {
	return float32(amp * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
}

// After the key stops, the envelope falls as exp(-t/release): in one release
// time it is 1/e of its value, within 10 %, for 80, 300 and 1000 ms. The band's
// cut in dB is not that curve: it is 0.75 times the envelope's level above the
// threshold, so it falls by a fixed number of dB per second (the test records
// both and checks the cut is smaller after one release than at the start).
func TestDynamicEQRelease(t *testing.T) {
	const rate = 48000
	for _, releaseMS := range []float64{80, 300, 1000} {
		opts := DefaultDynamicOptions()
		opts.ReleaseMS = releaseMS
		d := keyedLowShelf(t, rate, opts)
		// Drive the envelope to its steady value with a 100 Hz key, then stop it.
		for i := 0; i < rate; i++ {
			d.ProcessSidechain(0, 0, dynSine(i, rate, 100, 0.5), dynSine(i, rate, 100, 0.5))
		}
		// The detector's own filter rings for a few ms after the key stops; let
		// it settle before the clock starts.
		settle := rate / 100
		for i := 0; i < settle; i++ {
			d.ProcessSidechain(0, 0, 0, 0)
		}
		start := d.bands[0].env
		cutStart := d.bands[0].curGainDB
		n := int(releaseMS / 1000 * rate)
		for i := 0; i < n; i++ {
			d.ProcessSidechain(0, 0, 0, 0)
		}
		ratio := d.bands[0].env / start
		cutEnd := d.bands[0].curGainDB
		t.Logf("release %4.0f ms: envelope after one release = %.4f of its start (1/e = %.4f); band cut %.2f dB -> %.2f dB", releaseMS, ratio, 1/math.E, cutStart, cutEnd)
		if math.Abs(ratio-1/math.E) > 0.1/math.E {
			t.Errorf("release %g ms: envelope fell to %.4f of its start in one release, want 1/e = %.4f within 10 %%", releaseMS, ratio, 1/math.E)
		}
		if !(cutEnd > cutStart) {
			t.Errorf("release %g ms: the cut did not shrink (%.2f dB to %.2f dB)", releaseMS, cutStart, cutEnd)
		}
	}
}

// The attack is the envelope's time constant: after a step in the key, the
// envelope covers 1 - 1/e (63.2 %) of its way in one attack time, within 10 %
// of that time plus 1 ms (the detector's own filter adds 0.75 ms: 5.75, 20.75
// and 50.77 ms were measured). A key
// that is a constant 0.5 passes the low-shelf detector's low-pass at unity.
func TestDynamicEQAttack(t *testing.T) {
	const rate = 48000
	for _, attackMS := range []float64{5, 20, 50} {
		opts := DefaultDynamicOptions()
		opts.AttackMS = attackMS
		d := keyedLowShelf(t, rate, opts)
		for i := 0; i < 5*rate; i++ { // find the steady envelope
			d.ProcessSidechain(0, 0, 0.5, 0.5)
		}
		steady := d.bands[0].env
		d.Reset()
		reach := -1
		for i := 0; i < rate; i++ {
			d.ProcessSidechain(0, 0, 0.5, 0.5)
			if d.bands[0].env >= (1-1/math.E)*steady {
				reach = i + 1
				break
			}
		}
		got := float64(reach) / rate * 1000
		t.Logf("attack %4.0f ms: the envelope covers 63.2 %% of its way after %.2f ms", attackMS, got)
		if reach < 0 || math.Abs(got-attackMS) > 0.1*attackMS+1 {
			t.Errorf("attack %g ms: the envelope reached 63.2 %% after %.2f ms, want %g within 10 %% and 1 ms", attackMS, got, attackMS)
		}
	}
}

// With key_highpass the key's low end no longer ducks the band: a 50 Hz key
// reaches the detector 24 dB lower through a 200 Hz second-order high-pass
// (2 octaves at 12 dB per octave, 24.1 dB by the Butterworth formula), within
// 1 dB. The filter acts on an external key only: the same input through
// Process (keyed from itself) is bit for bit unchanged by the setting.
func TestDynamicEQKeyHighpass(t *testing.T) {
	const rate = 48000
	level := func(opts DynamicOptions) float64 {
		d := keyedLowShelf(t, rate, opts)
		var peak float64
		for i := 0; i < rate; i++ {
			d.ProcessSidechain(0, 0, dynSine(i, rate, 50, 0.5), dynSine(i, rate, 50, 0.5))
			if i > rate/2 && d.bands[0].env > peak {
				peak = d.bands[0].env
			}
		}
		return 20 * math.Log10(peak)
	}
	plain := level(DefaultDynamicOptions())
	filtered := DefaultDynamicOptions()
	filtered.KeyHighpassHz = 200
	hp := level(filtered)
	drop := plain - hp
	want := 10 * math.Log10(1+math.Pow(200.0/50.0, 4))
	t.Logf("50 Hz key: envelope %.2f dB without the filter, %.2f dB with key_highpass = 200 Hz: %.2f dB lower (formula %.2f dB)", plain, hp, drop, want)
	if math.Abs(drop-want) > 1 {
		t.Errorf("the 200 Hz key high-pass lowered a 50 Hz key by %.2f dB, want %.2f within 1 dB", drop, want)
	}
	// Own-input keying ignores the filter.
	a, b := keyedLowShelf(t, rate, DefaultDynamicOptions()), keyedLowShelf(t, rate, filtered)
	for i := 0; i < 20000; i++ {
		x := dynSine(i, rate, 50, 0.5) + dynSine(i, rate, 3000, 0.1)
		la, ra := a.Process(x, x)
		lb, rb := b.Process(x, x)
		if la != lb || ra != rb {
			t.Fatalf("frame %d: Process differs with a key filter set: (%v, %v) against (%v, %v)", i, la, ra, lb, rb)
		}
	}
}

func TestDynamicOptionsValidate(t *testing.T) {
	ok := func(o DynamicOptions) bool { return o.Validate() == nil }
	d := DefaultDynamicOptions()
	if !ok(d) {
		t.Fatal("defaults refused")
	}
	for name, mut := range map[string]func(*DynamicOptions){
		"attack 0.1":   func(o *DynamicOptions) { o.AttackMS = 0.1 },
		"attack 100":   func(o *DynamicOptions) { o.AttackMS = 100 },
		"release 10":   func(o *DynamicOptions) { o.ReleaseMS = 10 },
		"release 1000": func(o *DynamicOptions) { o.ReleaseMS = 1000 },
		"key off":      func(o *DynamicOptions) { o.KeyHighpassHz = 0 },
		"key 20":       func(o *DynamicOptions) { o.KeyHighpassHz = 20 },
		"key 2000":     func(o *DynamicOptions) { o.KeyHighpassHz = 2000 },
	} {
		o := d
		mut(&o)
		if !ok(o) {
			t.Errorf("%s refused", name)
		}
	}
	for name, mut := range map[string]func(*DynamicOptions){
		"attack 0.0999":   func(o *DynamicOptions) { o.AttackMS = 0.0999 },
		"attack 100.001":  func(o *DynamicOptions) { o.AttackMS = 100.001 },
		"release 9.999":   func(o *DynamicOptions) { o.ReleaseMS = 9.999 },
		"release 1000.01": func(o *DynamicOptions) { o.ReleaseMS = 1000.01 },
		"key 19":          func(o *DynamicOptions) { o.KeyHighpassHz = 19 },
		"key 2001":        func(o *DynamicOptions) { o.KeyHighpassHz = 2001 },
		"attack NaN":      func(o *DynamicOptions) { o.AttackMS = math.NaN() },
	} {
		o := d
		mut(&o)
		if ok(o) {
			t.Errorf("%s accepted", name)
		}
	}
}

// The audio thread allocates nothing: a Read with the key filter on, in the
// middle of a duck (the coefficient redesign runs on gain steps), costs no
// allocation.
func TestDynamicEQOptionsAllocateNothing(t *testing.T) {
	const rate = 48000
	opts := DefaultDynamicOptions()
	opts.KeyHighpassHz = 100
	d := keyedLowShelf(t, rate, opts)
	i := 0
	allocs := testing.AllocsPerRun(2000, func() {
		k := dynSine(i, rate, 80, 0.7)
		if (i/4000)%2 == 1 {
			k = 0
		}
		d.ProcessSidechain(0.1, 0.1, k, k)
		i++
	})
	if allocs != 0 {
		t.Fatalf("ProcessSidechain allocates %.1f times per frame", allocs)
	}
}

// A key filter that still holds state keeps the dynamic EQ from reporting
// silence, so an all-zero frame does not skip the filter and freeze its memory.
func TestDynamicEQSilentCountsTheKeyFilter(t *testing.T) {
	opts := DefaultDynamicOptions()
	opts.KeyHighpassHz = 100
	d := keyedLowShelf(t, 48000, opts)
	if !d.Silent() {
		t.Fatal("a fresh dynamic EQ is not silent")
	}
	d.key.hp.z1 = [2]float64{1e-3, 0}
	if d.Silent() {
		t.Fatal("Silent ignores the state of the key filter")
	}
	d.Reset()
	if !d.Silent() {
		t.Fatal("Reset left the key filter's state")
	}
}

// What a user hears on release: the cut is 0.75 times the envelope's level over
// the threshold, in dB, and the envelope falls 20*log10(e) = 8.69 dB per release
// time, so once the cut is no longer held at dyn_range it shrinks by 0.75 * 8.69
// = 6.5 dB for each release time, whatever the release.
func TestDynamicEQCutShrinksByAboutSixPointFiveDBPerRelease(t *testing.T) {
	const rate = 48000
	for _, releaseMS := range []float64{80, 300, 1000} {
		opts := DefaultDynamicOptions()
		opts.ReleaseMS = releaseMS
		d := keyedLowShelf(t, rate, opts)
		for i := 0; i < rate; i++ {
			d.ProcessSidechain(0, 0, dynSine(i, rate, 100, 0.5), dynSine(i, rate, 100, 0.5))
		}
		// Wait until the cut leaves dyn_range, then measure over one release.
		for i := 0; i < 10*rate && d.bands[0].curGainDB < -22; i++ {
			d.ProcessSidechain(0, 0, 0, 0)
		}
		start := d.bands[0].curGainDB
		for i := 0; i < int(releaseMS/1000*rate); i++ {
			d.ProcessSidechain(0, 0, 0, 0)
		}
		shrink := d.bands[0].curGainDB - start
		t.Logf("release %4.0f ms: the cut went from %.2f dB to %.2f dB in one release time: %.2f dB", releaseMS, start, d.bands[0].curGainDB, shrink)
		if math.Abs(shrink-6.5) > 0.3 {
			t.Errorf("release %g ms: the cut shrank by %.2f dB in one release time, want 6.5 within 0.3", releaseMS, shrink)
		}
	}
}
