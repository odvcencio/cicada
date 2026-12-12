//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/internal/bitdigest"
)

// toneGainDB feeds a sine of the given frequency and amplitude 1 to the key
// filter and returns the level of the settled output in dB against the input.
func toneGainDB(t *testing.T, rate int, p KeyFilterParams, hz float64) float64 {
	t.Helper()
	k, err := NewKeyFilter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	var peak float64
	for i := 0; i < rate*2; i++ {
		x := float32(math.Sin(2 * math.Pi * hz * float64(i) / float64(rate)))
		l, r := k.Process(x, x)
		if l != r {
			t.Fatalf("channels differ at frame %d: %v %v", i, l, r)
		}
		if i >= rate && math.Abs(float64(l)) > peak {
			peak = math.Abs(float64(l))
		}
	}
	return 20 * math.Log10(peak)
}

func TestKeyFilterHighpass(t *testing.T) {
	p := KeyFilterParams{HighpassHz: 200}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		if got := toneGainDB(t, rate, p, 60); math.Abs(got+20.9) > .5 {
			t.Errorf("rate %d: 60 Hz through a 200 Hz high-pass = %.2f dB, want -20.9 within 0.5", rate, got)
		}
		if got := toneGainDB(t, rate, p, 1000); math.Abs(got) > .1 {
			t.Errorf("rate %d: 1 kHz through a 200 Hz high-pass = %.3f dB, want within 0.1 of 0", rate, got)
		}
		// A second-order Butterworth is 3 dB down at its corner.
		if got := toneGainDB(t, rate, p, 200); math.Abs(got+3.01) > .1 {
			t.Errorf("rate %d: 200 Hz at the corner = %.2f dB, want -3.01 within 0.1", rate, got)
		}
	}
}

func TestKeyFilterLowpass(t *testing.T) {
	p := KeyFilterParams{LowpassHz: 800}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		if got := toneGainDB(t, rate, p, 3200); math.Abs(got+24.1) > .6 {
			t.Errorf("rate %d: 3.2 kHz through an 800 Hz low-pass = %.2f dB, want -24.1 within 0.6", rate, got)
		}
		if got := toneGainDB(t, rate, p, 100); math.Abs(got) > .1 {
			t.Errorf("rate %d: 100 Hz through an 800 Hz low-pass = %.3f dB, want within 0.1 of 0", rate, got)
		}
	}
}

func TestKeyFilterBand(t *testing.T) {
	p := KeyFilterParams{HighpassHz: 100, LowpassHz: 2000}
	if got := toneGainDB(t, 48_000, p, 450); math.Abs(got) > .3 {
		t.Errorf("450 Hz inside the band = %.2f dB, want within 0.3 of 0", got)
	}
	if got := toneGainDB(t, 48_000, p, 25); got > -20 {
		t.Errorf("25 Hz under the band = %.2f dB, want under -20", got)
	}
	if got := toneGainDB(t, 48_000, p, 9000); got > -20 {
		t.Errorf("9 kHz over the band = %.2f dB, want under -20", got)
	}
}

func TestKeyFilterValidate(t *testing.T) {
	good := []KeyFilterParams{{}, {HighpassHz: 20}, {HighpassHz: 2000}, {LowpassHz: 200}, {LowpassHz: 20000}, {HighpassHz: 100, LowpassHz: 200}}
	for _, p := range good {
		if err := p.Validate(); err != nil {
			t.Errorf("%+v refused: %v", p, err)
		}
	}
	bad := []KeyFilterParams{{HighpassHz: 19.9}, {HighpassHz: 2000.1}, {LowpassHz: 199.9}, {LowpassHz: 20000.1},
		{HighpassHz: 500, LowpassHz: 500}, {HighpassHz: math.NaN()}, {LowpassHz: math.Inf(1)}, {HighpassHz: -20}}
	for _, p := range bad {
		if err := p.Validate(); err == nil {
			t.Errorf("%+v accepted", p)
		}
	}
	if _, err := NewKeyFilter(8000, KeyFilterParams{HighpassHz: 100}); err == nil {
		t.Error("unsupported rate accepted")
	}
}

func TestKeyFilterResetClearsState(t *testing.T) {
	k, err := NewKeyFilter(48_000, KeyFilterParams{HighpassHz: 300, LowpassHz: 5000})
	if err != nil {
		t.Fatal(err)
	}
	var first [64][2]float32
	for i := range first {
		first[i][0], first[i][1] = k.Process(float32(i%7)/7, float32(i%5)/5)
	}
	k.Reset()
	for i := range first {
		l, r := k.Process(float32(i%7)/7, float32(i%5)/5)
		if l != first[i][0] || r != first[i][1] {
			t.Fatalf("frame %d after Reset differs", i)
		}
	}
}

func TestKeyFilterAllocatesNothing(t *testing.T) {
	k, err := NewKeyFilter(48_000, KeyFilterParams{HighpassHz: 200, LowpassHz: 8000})
	if err != nil {
		t.Fatal(err)
	}
	if n := testing.AllocsPerRun(100, func() { k.Process(.25, -.25) }); n != 0 {
		t.Fatalf("Process allocates %v", n)
	}
}

const keyFilterDigest = "62ec3e1fe9b3da0ae7a669edf5e1c36d8fd4743b91938779b37e141f4caf978a"

func TestKeyFilterDigest(t *testing.T) {
	d := bitdigest.New()
	for i, p := range []KeyFilterParams{
		{HighpassHz: 200},
		{LowpassHz: 800},
		{HighpassHz: 60, LowpassHz: 12_000},
	} {
		k, err := NewKeyFilter([]int{48_000, 44_100, 96_000}[i], p)
		if err != nil {
			t.Fatal(err)
		}
		feedProgram(d, k.Process, 40_000, uint32(i)+71, 1, func() []float64 {
			return []float64{k.hp.z1[0], k.hp.z2[1], k.lp.z1[0], k.lp.z2[1]}
		})
	}
	checkProDigest(t, "key filter", d, keyFilterDigest)
}
