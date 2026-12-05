//go:build !tinygo

package granular

import (
	"math"
	"math/cmplx"
	"testing"
)

var tuningRates = []int{44100, 48000, 96000}

// TestReadIncrementFormula checks the grain read increment for A4 against
// noteHz / sourceHz * (48000 / sampleRate) at every supported rate.
func TestReadIncrementFormula(t *testing.T) {
	const sourceHz = 179.0 * 48000.0 / 32768.0
	for _, rate := range tuningRates {
		p := DefaultParams()
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.NoteOn(69, 100, false); err != nil {
			t.Fatal(err)
		}
		v.NextStereo() // spawns the first grain
		var got float64 = -1
		for i := range v.grains {
			if v.grains[i].active {
				got = v.grains[i].readInc
				break
			}
		}
		if got < 0 {
			t.Fatalf("rate %d: no grain spawned", rate)
		}
		want := 440.0 / sourceHz * (48000.0 / float64(rate))
		if math.Abs(got-want) > 1e-12 {
			t.Errorf("rate %d: readInc = %.15f, want %.15f", rate, got, want)
		}
		// Octave up doubles the increment.
		v2, _ := New(rate, p)
		_ = v2.NoteOn(81, 100, false)
		v2.NextStereo()
		for i := range v2.grains {
			if v2.grains[i].active {
				if r := v2.grains[i].readInc / want; math.Abs(r-2) > 1e-12 {
					t.Errorf("rate %d: A5/A4 increment ratio = %.15f, want 2", rate, r)
				}
				break
			}
		}
	}
}

func fftInPlace(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		w := cmplx.Rect(1, -2*math.Pi/float64(l))
		for i := 0; i < n; i += l {
			wn := complex(1, 0)
			for k := 0; k < l/2; k++ {
				u, x := a[i+k], a[i+k+l/2]*wn
				a[i+k], a[i+k+l/2] = u+x, u-x
				wn *= w
			}
		}
	}
}

// estimateHz returns the strongest spectral peak (input already Hann-gated by
// the grain; parabolic interpolation on log magnitude) in the range lo..hi Hz.
func estimateHz(x []float64, rate, lo, hi float64) float64 {
	n := len(x)
	a := make([]complex128, n)
	for i, s := range x {
		_ = i
		a[i] = complex(s, 0)
	}
	fftInPlace(a)
	bin := rate / float64(n)
	best, bi := -1.0, 0
	for k := int(lo / bin); k <= int(hi/bin) && k < n/2; k++ {
		if m := cmplx.Abs(a[k]); m > best {
			best, bi = m, k
		}
	}
	l := math.Log(cmplx.Abs(a[bi-1]))
	c := math.Log(cmplx.Abs(a[bi]))
	r := math.Log(cmplx.Abs(a[bi+1]))
	d := 0.5 * (l - r) / (l - 2*c + r)
	return (float64(bi) + d) * bin
}

func renderFundamental(t *testing.T, rate int, note uint8, src SourcePreset) float64 {
	t.Helper()
	p := DefaultParams()
	p.Source = src
	p.Spray = 0 // jitter 0
	p.Spread = 0
	p.Position = 0
	p.Density = 1 // one grain at a time: no grain-rate comb in the spectrum
	p.GrainMS = 400
	p.Attack = 0.001
	v, err := New(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	_ = v.NoteOn(note, 110, false)
	// Capture the first grain (0.4 s), zero-padded to 2^17 samples.
	const n = 1 << 17
	grain := rate * 4 / 10
	x := make([]float64, n)
	for i := 0; i < grain; i++ {
		l, _ := v.NextStereo()
		x[i] = float64(l)
	}
	nominal := 440 * math.Pow(2, float64(int(note)-69)/12)
	return estimateHz(x, float64(rate), nominal*0.4, nominal*2.5)
}

func TestGranularFundamentalInTune(t *testing.T) {
	for _, rate := range tuningRates {
		for _, src := range []SourcePreset{SourceShimmer, SourceWarm} {
			for _, note := range []uint8{57, 69, 81} {
				got := renderFundamental(t, rate, note, src)
				nominal := 440 * math.Pow(2, float64(int(note)-69)/12)
				cents := 1200 * math.Log2(got/nominal)
				t.Logf("rate %d source %s note %d: %.3f Hz, %+.2f cents", rate, SourceNames[src], note, got, cents)
				if math.Abs(cents) > 5 {
					t.Errorf("rate %d source %s note %d: %.2f cents off (%.3f Hz)", rate, SourceNames[src], note, cents, got)
				}
			}
		}
	}
}

func TestNextStereoAllocsZero(t *testing.T) {
	for _, rate := range tuningRates {
		p := DefaultParams()
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(60, 100, false)
		_ = v.NoteOn(67, 100, false)
		for i := 0; i < 4800; i++ {
			v.NextStereo()
		}
		if a := testing.AllocsPerRun(1000, func() { v.NextStereo() }); a != 0 {
			t.Errorf("rate %d: NextStereo allocates %v per call", rate, a)
		}
	}
}
