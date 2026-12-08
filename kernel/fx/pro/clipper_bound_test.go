//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/internal/bitdigest"
)

func detmathPow10(x float64) float64 { return detmath.Pow(10, x) }

// fuzzSignal is one input of the overshoot fuzz, scaled by the ceiling.
type fuzzSignal struct {
	name string
	gen  func(i int, scale float64) float64
}

func clipperFuzzSignals(rate int) []fuzzSignal {
	var signals []fuzzSignal
	for _, level := range []float64{1.2, 2, 4, 16, 64, 256} {
		level := level
		signals = append(signals, fuzzSignal{"pulse", func(i int, scale float64) float64 {
			if i%977 == 300 {
				return level * scale
			}
			return 0
		}})
	}
	for _, f := range []float64{1000, 5000, 12000, 16000, 18000, 20000, 21000, 22000, 23000, .45 * float64(rate), .47 * float64(rate), .49 * float64(rate)} {
		for _, level := range []float64{1.2, 2, 4, 16} {
			f, level := f, level
			signals = append(signals, fuzzSignal{"sine", func(i int, scale float64) float64 {
				return level * scale * math.Sin(2*math.Pi*f*float64(i)/float64(rate))
			}})
		}
	}
	for _, level := range []float64{2, 4, 16} {
		for seed := uint32(1); seed <= 3; seed++ {
			level, seed := level, seed
			noise := bitdigest.NewNoise(seed * 7919)
			var cache []float64
			signals = append(signals, fuzzSignal{"noise", func(i int, scale float64) float64 {
				for len(cache) <= i {
					cache = append(cache, 2*float64(noise.Next(0))*level)
				}
				return cache[i] * scale
			}})
		}
	}
	return signals
}

// plainConstruction is the clipper built the plain way: clip at twice the
// rate and filter down, with the same filters and the same alignment as the
// clipper. It is the reference the overshoot margin is derived from.
func plainConstruction(c *Clipper, in []float64) []float64 {
	var s clipperChannel
	out := make([]float64, len(in))
	for i, x := range in {
		first, second := s.upsample(c, x)
		out[i] = s.downsample(c, c.shape(first), c.shape(second))
	}
	return out
}

func overshootDB(out []float64, skip int, ceiling float64) float64 {
	peak := 0.0
	for i := skip; i < len(out); i++ {
		peak = math.Max(peak, math.Abs(out[i]))
	}
	return 20 * math.Log10(peak/ceiling)
}

// The margin of the output limit is derived here. Every sample of the plain
// construction's cut signal is at most the ceiling, so its output is at most
// the ceiling times the sum of the absolute taps: 5.494 dB. The fuzz finds
// 5.469 dB at worst (a lone pulse of 256 times the ceiling). ClipperOvershootDB
// is that figure rounded up to a tenth of a dB.
func TestClipperOvershootMarginIsDerived(t *testing.T) {
	h := clipperKernel()
	l1 := 0.0
	for _, v := range h {
		l1 += math.Abs(v)
	}
	bound := 20 * math.Log10(l1)
	if bound > ClipperOvershootDB || bound < ClipperOvershootDB-.1 {
		t.Fatalf("the L1 norm of the kernel is %.4f dB; ClipperOvershootDB is %g, not that figure rounded up to a tenth", bound, ClipperOvershootDB)
	}
	worst := -100.0
	for _, rate := range []int{44100, 48000, 96000} {
		for _, shape := range []ClipShape{ClipHard, ClipSoft} {
			for _, ceilingDB := range []float64{-24, -6, 0, 12} {
				c, err := NewClipper(rate, ClipperParams{CeilingDB: ceilingDB, Shape: shape, KneeDB: 3, Oversample: true, Mix: 1})
				if err != nil {
					t.Fatal(err)
				}
				for _, sig := range clipperFuzzSignals(rate) {
					in := make([]float64, 6000)
					for i := range in {
						in[i] = float64(float32(sig.gen(i, c.tT)))
					}
					worst = math.Max(worst, overshootDB(plainConstruction(c, in), 100, c.tT))
				}
			}
		}
	}
	t.Logf("worst overshoot of the plain construction over the fuzz: %.3f dB (bound %.3f dB, margin %g dB)", worst, bound, ClipperOvershootDB)
	if worst > ClipperOvershootDB || worst < ClipperOvershootDB-.2 {
		t.Fatalf("worst %.3f dB does not match the margin %g dB rounded up", worst, ClipperOvershootDB)
	}
}

// With oversampling on and mix 1 the output never passes the ceiling times
// the margin, for either shape, at every rate, over the fuzz. The construction
// without the limit does pass it (content above the filters' cutoff is not
// cut at all), so this fails when the limit is removed.
func TestClipperOvershootBound(t *testing.T) {
	passed := 0
	for _, rate := range []int{44100, 48000, 96000} {
		for _, shape := range []ClipShape{ClipHard, ClipSoft} {
			for _, ceilingDB := range []float64{-24, -6, -0.4, 0, 12} {
				p := ClipperParams{CeilingDB: ceilingDB, Shape: shape, KneeDB: 3, Oversample: true, Mix: 1}
				c, err := NewClipper(rate, p)
				if err != nil {
					t.Fatal(err)
				}
				limit := detmathPow10(ceilingDB/20) * detmathPow10(ClipperOvershootDB/20)
				for _, sig := range clipperFuzzSignals(rate) {
					c.Reset()
					for i := 0; i < 6000; i++ {
						x := float32(sig.gen(i, c.tT))
						l, r := c.Process(x, -x)
						if math.Abs(float64(l)) > limit || math.Abs(float64(r)) > limit {
							t.Fatalf("rate %d shape %d ceiling %g %s frame %d: output %v passes %.9g (ceiling + %g dB)", rate, shape, ceilingDB, sig.name, i, l, limit, ClipperOvershootDB)
						}
						if c.Fault() {
							t.Fatalf("fault at frame %d", i)
						}
					}
					if c.limited {
						passed++
						c.limited = false
					}
				}
			}
		}
	}
	if passed == 0 {
		t.Fatal("no input in the fuzz reached the limit, so the test would not notice a missing limit")
	}
	t.Logf("%d fuzz runs were held by the limit", passed)
}

// With oversampling off and mix 1 the output never passes the ceiling, to the
// last bit, also at ceilings where the float32 nearest the ceiling is above it
// (-0.4 dB is one: float32(T) > T). This fails without below32.
func TestClipperDirectNeverPassesTheCeilingExactly(t *testing.T) {
	above := 0
	for _, ceilingDB := range []float64{-0.4, -4, -9, -1.5, 0, 3.7, 12} {
		for _, shape := range []ClipShape{ClipHard, ClipSoft} {
			c, err := NewClipper(48000, ClipperParams{CeilingDB: ceilingDB, Shape: shape, KneeDB: 3, Oversample: false, Mix: 1})
			if err != nil {
				t.Fatal(err)
			}
			limit := detmathPow10(ceilingDB / 20)
			if float64(float32(limit)) > limit {
				above++
			}
			for k := 0; k < 4000; k++ {
				x := float32(.1 * math.Pow(1.004, float64(k)) * detmathPow10(ceilingDB/20)) // from far below to far above
				for _, in := range []float32{x, -x} {
					if l, r := c.Process(in, in); math.Abs(float64(l)) > limit || math.Abs(float64(r)) > limit {
						t.Fatalf("ceiling %g dB shape %d: input %v gave %v, above %.17g", ceilingDB, shape, in, l, limit)
					}
				}
			}
		}
	}
	if above == 0 {
		t.Fatal("no ceiling in the test has float32(T) above T")
	}
}

// The up- and down-sampling pair passes 100 Hz to 20 kHz flat: the ripple is
// logged, and bounded here.
func TestClipperFilterPassband(t *testing.T) {
	c, err := NewClipper(48000, DefaultClipperParams())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []float64{100, 1000, 4000, 8000, 12000, 16000, 18000, 19000, 20000} {
		var s clipperChannel
		var power float64
		n := 0
		for i := 0; i < 9600; i++ {
			first, second := s.upsample(c, math.Sin(2*math.Pi*f*float64(i)/48000))
			y := s.downsample(c, first, second)
			if i > 400 {
				power += float64(y * y)
				n++
			}
		}
		// The amplitude from the rms over whole cycles, so that the phase of
		// the sampling does not matter.
		d := 20 * math.Log10(math.Sqrt(2*power/float64(n)))
		t.Logf("%6.0f Hz: %+.4f dB", f, d)
		if f <= 16000 && math.Abs(d) > .02 || f <= 20000 && math.Abs(d) > 1 {
			t.Errorf("%g Hz: %+.4f dB", f, d)
		}
	}
}

// The shortcut that skips the down filter after silence gives the bits of the
// full filter.
func TestClipperQuietShortcutMatchesTheFullFilter(t *testing.T) {
	p := ClipperParams{CeilingDB: -12, Shape: ClipSoft, KneeDB: 4, Oversample: true, Mix: .8}
	a, _ := NewClipper(48000, p)
	b, _ := NewClipper(48000, p)
	b.noSkip = true
	noise := bitdigest.NewNoise(5)
	for i := 0; i < 20000; i++ {
		var x float32
		if i%4000 < 300 {
			x = 3 * noise.Next(0)
		}
		al, ar := a.Process(x, -x)
		bl, br := b.Process(x, -x)
		if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
			t.Fatalf("frame %d differs", i)
		}
	}
}

// The overshoot figures the manual gives, for a hard clip at -6 dB, 48 kHz,
// oversampling on, mix 1.
func TestClipperManualFigures(t *testing.T) {
	ceiling := math.Pow(10, -6.0/20)
	for _, c := range []struct {
		name string
		want float64
		gen  func(i int) float32
	}{
		{"1 kHz sine at full scale", .04, func(i int) float32 { return clipperSine(1000, 1, 48000, i) }},
		{"5 kHz sine at full scale", .64, func(i int) float32 { return clipperSine(5000, 1, 48000, i) }},
		{"12 kHz sine at full scale", 1.64, func(i int) float32 { return clipperSine(12000, 1, 48000, i) }},
		{"lone pulse of full scale", 3.23, func(i int) float32 {
			if i%480 == 0 {
				return 1
			}
			return 0
		}},
		{"23 kHz sine at 4 times full scale", ClipperOvershootDB, func(i int) float32 { return clipperSine(23000, 4, 48000, i) }},
		{"lone pulse of 4 times full scale", ClipperOvershootDB, func(i int) float32 {
			if i%480 == 0 {
				return 4
			}
			return 0
		}},
	} {
		clipper, err := NewClipper(48000, ClipperParams{CeilingDB: -6, Shape: ClipHard, KneeDB: 3, Oversample: true, Mix: 1})
		if err != nil {
			t.Fatal(err)
		}
		peak := 0.0
		for i := 0; i < 9600; i++ {
			l, _ := clipper.Process(c.gen(i), 0)
			if i > 100 {
				peak = math.Max(peak, math.Abs(float64(l)))
			}
		}
		if got := 20 * math.Log10(peak/ceiling); math.Abs(got-c.want) > .02 {
			t.Errorf("%s: %+.3f dB over the ceiling, the manual says %+.2f", c.name, got, c.want)
		}
	}
}

// A sample just under the limit can round up to the float32 above it. The
// first case is one found by a scan: -13 dB, hard, 48 kHz, a lone pulse of
// 0.984922111 (bits 3f7c23db) gave 0.4216965139 against a limit of
// 0.4216965034. The scan walks amplitudes finely enough to find such cases
// without being told where they are.
func TestClipperOvershootBoundIsExactToTheLastBit(t *testing.T) {
	run := func(c *Clipper, amplitude float32) {
		t.Helper()
		limit := detmathPow10(c.params.CeilingDB/20) * detmathPow10(ClipperOvershootDB/20)
		c.Reset()
		for i := 0; i < 90; i++ {
			x := float32(0)
			if i == 5 {
				x = amplitude
			}
			if l, r := c.Process(x, -x); math.Abs(float64(l)) > limit || math.Abs(float64(r)) > limit {
				t.Fatalf("ceiling %g dB, pulse %.9g (%#x): output %.10g passes the limit %.10g", c.params.CeilingDB, amplitude, math.Float32bits(amplitude), l, limit)
			}
		}
	}
	c, err := NewClipper(48000, ClipperParams{CeilingDB: -13, Shape: ClipHard, KneeDB: 3, Oversample: true, Mix: 1})
	if err != nil {
		t.Fatal(err)
	}
	run(c, math.Float32frombits(0x3f7c23db))
	// The limit acts on a lone pulse of about 4.4 times a hard ceiling. Walk the
	// consecutive float32 amplitudes around that level, 20,000 either side for
	// -13 dB (which holds the case above, which this walk finds by itself) and
	// 10,000 for the other ceilings, hard and soft.
	for _, ceilingDB := range []float64{-13, -6, -0.4, 5} {
		for _, shape := range []ClipShape{ClipHard, ClipSoft} {
			c, err := NewClipper(48000, ClipperParams{CeilingDB: ceilingDB, Shape: shape, KneeDB: 3, Oversample: true, Mix: 1})
			if err != nil {
				t.Fatal(err)
			}
			half := uint32(10000)
			if ceilingDB == -13 {
				half = 20000
			}
			centre := math.Float32bits(float32(4.4 * detmathPow10(ceilingDB/20)))
			for b := centre - half; b < centre+half; b++ {
				run(c, math.Float32frombits(b))
			}
		}
	}
}
