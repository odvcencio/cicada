//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/internal/bitdigest"
)

func clipperSine(freq, amp float64, rate, i int) float32 {
	return float32(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
}

func newTestClipper(t *testing.T, p ClipperParams) *Clipper {
	t.Helper()
	c, err := NewClipper(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClipperHardCeiling(t *testing.T) {
	c := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, KneeDB: 3, Oversample: false, Mix: 1})
	ceiling := math.Pow(10, -6.0/20)
	for i := 0; i < 4800; i++ {
		x := clipperSine(1000, 1, 48000, i)
		l, r := c.Process(x, -x)
		if math.Abs(float64(l)) > 0.5011873 || math.Abs(float64(r)) > 0.5011873 {
			t.Fatalf("frame %d: output %v passes the ceiling", i, l)
		}
		if math.Abs(float64(x)) <= 0.5011872 && (l != x || r != -x) {
			t.Fatalf("frame %d: %v under the ceiling came out as %v", i, x, l)
		}
		if math.Abs(float64(x)) > ceiling && math.Abs(float64(l)) < 0.5011872-1e-7 {
			t.Fatalf("frame %d: %v over the ceiling came out as %v, not at it", i, x, l)
		}
	}
}

func TestClipperSoftKnee(t *testing.T) {
	c := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipSoft, KneeDB: 6, Oversample: false, Mix: 1})
	for _, in := range []float32{0.2, 0.25, -0.2} {
		if l, _ := c.Process(in, 0); l != in {
			t.Fatalf("input %v under the knee came out as %v", in, l)
		}
	}
	// 0.2511886 + 0.2499986 * tanh(1), the curve at an input equal to the ceiling.
	if l, _ := c.Process(0.5011872, 0); math.Abs(float64(l)-0.4415861) > 1e-6 {
		t.Fatalf("input at the ceiling gave %v, want 0.4415861", l)
	}
	if l, _ := c.Process(-0.5011872, 0); math.Abs(float64(l)+0.4415861) > 1e-6 {
		t.Fatalf("negative input at the ceiling gave %v, want -0.4415861", l)
	}
	for _, in := range []float32{10, -10, 1e6} {
		if l, _ := c.Process(in, 0); math.Abs(float64(l)) > 0.5011873 || l == 0 {
			t.Fatalf("input %v gave %v, which is not under the ceiling", in, l)
		}
	}
	// The curve rises with the input and leaves the line with slope 1.
	prev := float32(0)
	for x := float32(0.2511); x < 8; x *= 1.05 {
		l, _ := c.Process(x, 0)
		if l < prev {
			t.Fatalf("the soft curve falls at input %v", x)
		}
		prev = l
	}
	a, _ := c.Process(0.2511886, 0)
	b, _ := c.Process(0.2511886+0.001, 0)
	if slope := float64(b-a) / 0.001; math.Abs(slope-1) > 0.01 {
		t.Fatalf("slope at the knee is %v, want 1", slope)
	}
}

func TestClipperKneeZeroIsHard(t *testing.T) {
	soft := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipSoft, KneeDB: 0, Mix: 1})
	hard := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, KneeDB: 0, Mix: 1})
	for i := 0; i < 2000; i++ {
		x := clipperSine(777, 1.2, 48000, i)
		sl, sr := soft.Process(x, x/3)
		hl, hr := hard.Process(x, x/3)
		if sl != hl || sr != hr {
			t.Fatalf("frame %d: soft with knee 0 gave %v, hard %v", i, sl, hl)
		}
	}
}

func TestClipperOneDecibel(t *testing.T) {
	// Sine of amplitude 0.5 with the ceiling 1 dB under it: drum peaks cut by 1 dB.
	c := newTestClipper(t, ClipperParams{CeilingDB: -6.0206 - 1, Shape: ClipHard, Mix: 1})
	var peak, maxRed float64
	for i := 0; i < 48000; i++ {
		l, _ := c.Process(clipperSine(997, 0.5, 48000, i), 0)
		peak = math.Max(peak, math.Abs(float64(l)))
		maxRed = math.Max(maxRed, c.ReductionDB())
	}
	if math.Abs(maxRed-1) > 0.01 {
		t.Fatalf("largest reduction %.4f dB, want 1.00", maxRed)
	}
	if math.Abs(peak-0.4456) > 0.0001 {
		t.Fatalf("output peak %.5f, want 0.4456", peak)
	}
	// Nothing over the ceiling reads 0.
	quiet := newTestClipper(t, ClipperParams{CeilingDB: -6, Mix: 1})
	for i := 0; i < 1000; i++ {
		quiet.Process(clipperSine(997, 0.4, 48000, i), 0)
		if quiet.ReductionDB() != 0 {
			t.Fatalf("a signal under the ceiling reads %v dB", quiet.ReductionDB())
		}
	}
}

// With nothing over the ceiling the output is the input, bit for bit: at once
// with oversampling off, and LatencyFrames late with it on.
func TestClipperTransparentUnderTheCeiling(t *testing.T) {
	for _, shape := range []ClipShape{ClipHard, ClipSoft} {
		for _, mix := range []float64{1, .5, .3} {
			off := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: shape, KneeDB: 3, Oversample: false, Mix: mix})
			on := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: shape, KneeDB: 3, Oversample: true, Mix: mix})
			if on.LatencyFrames() != ClipperLatencyFrames || off.LatencyFrames() != 0 {
				t.Fatalf("latency on=%d off=%d", on.LatencyFrames(), off.LatencyFrames())
			}
			// 0.2 stays under the soft knee at -12 dB (0.25) and its 2x
			// reconstruction stays under it with room.
			var in [][2]float32
			for i := 0; i < 3000; i++ {
				in = append(in, [2]float32{clipperSine(433, 0.2, 48000, i), clipperSine(1900, 0.19, 48000, i)})
			}
			for i, x := range in {
				l, r := off.Process(x[0], x[1])
				if math.Float32bits(l) != math.Float32bits(x[0]) || math.Float32bits(r) != math.Float32bits(x[1]) {
					t.Fatalf("off, frame %d: input %v came out as %v", i, x, [2]float32{l, r})
				}
				l, r = on.Process(x[0], x[1])
				if j := i - ClipperLatencyFrames; j >= 0 {
					if math.Float32bits(l) != math.Float32bits(in[j][0]) || math.Float32bits(r) != math.Float32bits(in[j][1]) {
						t.Fatalf("on, frame %d: input %v came out as %v", i, in[j], [2]float32{l, r})
					}
				} else if l != 0 || r != 0 {
					t.Fatalf("on, frame %d: the first %d frames are not silent", i, ClipperLatencyFrames)
				}
			}
		}
	}
	// The default settings pass a quiet signal untouched.
	d := newTestClipper(t, DefaultClipperParams())
	for i := 0; i < 600; i++ {
		x := clipperSine(1000, 0.5, 48000, i)
		l, _ := d.Process(x, x)
		if j := i - ClipperLatencyFrames; j >= 0 && l != clipperSine(1000, 0.5, 48000, j) {
			t.Fatalf("defaults changed frame %d", j)
		}
	}
}

// A clipper at the transparent setting leaves the sign of a zero alone.
func TestClipperKeepsNegativeZero(t *testing.T) {
	negZero := float32(math.Copysign(0, -1))
	for _, over := range []bool{false, true} {
		for _, mix := range []float64{0, .5, 1} {
			c := newTestClipper(t, ClipperParams{CeilingDB: -6, Oversample: over, Mix: mix})
			for i := 0; i < 100; i++ {
				c.Process(negZero, negZero)
			}
			// Every frame is a -0, so the output is a -0 too.
			l, r := c.Process(negZero, negZero)
			if math.Float32bits(l) != math.Float32bits(negZero) || math.Float32bits(r) != math.Float32bits(negZero) {
				t.Fatalf("over=%v mix=%v: -0 came out as (%v, %v)", over, mix, l, r)
			}
		}
	}
}

func TestClipperOversampleLatency(t *testing.T) {
	c := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, Oversample: true, Mix: 1})
	// A burst of a 100 Hz sine at 0.4, which stays under the ceiling.
	for i := 0; i < 2000; i++ {
		x := clipperSine(100, 0.4, 48000, i)
		l, _ := c.Process(x, x)
		if i >= ClipperLatencyFrames && l != clipperSine(100, 0.4, 48000, i-ClipperLatencyFrames) {
			t.Fatalf("frame %d is not the input of frame %d", i, i-ClipperLatencyFrames)
		}
	}
}

// The cut lands where the peak is: a lone over-ceiling pulse is cut on the
// frame LatencyFrames after the input, and the neighbours stay close to the
// delayed dry signal.
func TestClipperCorrectionIsAlignedWithTheDelayedDry(t *testing.T) {
	c := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, Oversample: true, Mix: 1})
	const at = 300
	out := make([]float32, 600)
	for i := range out {
		x := float32(0)
		if i == at {
			x = 1
		}
		out[i], _ = c.Process(x, 0)
	}
	best, most := -1, 0.0
	for i, v := range out {
		if cut := 1*boolToFloat(i == at+ClipperLatencyFrames) - float64(v); i >= at && cut > most {
			best, most = i, cut
		}
	}
	if best != at+ClipperLatencyFrames {
		t.Fatalf("the largest cut is on frame %d, want %d", best, at+ClipperLatencyFrames)
	}
	if !(out[at+ClipperLatencyFrames] < 0.9 && out[at+ClipperLatencyFrames] > 0.3) {
		t.Fatalf("the pulse came out at %v", out[at+ClipperLatencyFrames])
	}
}

func boolToFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// With oversampling on, the output stays close to the plain clipped signal
// delayed by the latency: the oversampled cut only rounds off the corner.
func TestClipperOversampledHardClipTracksTheDirectClip(t *testing.T) {
	over := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, Oversample: true, Mix: 1})
	direct := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, Oversample: false, Mix: 1})
	var want []float32
	var worst, peak float64
	for i := 0; i < 9600; i++ {
		x := clipperSine(1000, 1, 48000, i)
		y, _ := direct.Process(x, x)
		want = append(want, y)
		l, _ := over.Process(x, x)
		if j := i - ClipperLatencyFrames; j >= 0 {
			worst = math.Max(worst, math.Abs(float64(l-want[j])))
		}
		if i > 200 {
			peak = math.Max(peak, math.Abs(float64(l)))
		}
	}
	t.Logf("oversampled vs direct hard clip of a 1 kHz sine: largest difference %.5f, output peak %.5f (ceiling 0.50119)", worst, peak)
	if worst > 0.02 {
		t.Fatalf("the oversampled clip differs from the direct clip by %v", worst)
	}
	if peak > 0.5011872*1.03 {
		t.Fatalf("the oversampled output peak %v rings more than 3%% over the ceiling", peak)
	}
}

// largestNonHarmonic returns the level, in dB below the strongest component,
// of the largest spectral line that is not a multiple of f0 (a DFT at the
// bins of a whole number of periods).
func largestNonHarmonic(x []float32, rate int, f0 float64) float64 {
	n := len(x)
	var strongest, other float64
	for k := 1; k < n/2; k++ {
		var re, im float64
		w := 2 * math.Pi * float64(k) / float64(n)
		for i, v := range x {
			re += float64(v) * math.Cos(w*float64(i))
			im -= float64(v) * math.Sin(w*float64(i))
		}
		m := math.Hypot(re, im)
		freq := float64(k) * float64(rate) / float64(n)
		ratio := freq / f0
		harmonic := math.Abs(ratio-math.Round(ratio)) < 0.02
		if k < n/2 && harmonic && ratio < 1.5 {
			strongest = math.Max(strongest, m)
		}
		if !harmonic {
			other = math.Max(other, m)
		}
	}
	return 20 * math.Log10(other/strongest)
}

func TestClipperOversampleLowersAliasing(t *testing.T) {
	// A 5 kHz sine 12 dB over the ceiling; 4800 frames hold 500 periods and
	// 5000 Hz falls on bin 500 of a 4800-point DFT.
	const frames = 4800
	measure := func(over bool) float64 {
		c := newTestClipper(t, ClipperParams{CeilingDB: -12, Shape: ClipHard, Oversample: over, Mix: 1})
		var out []float32
		for i := 0; i < frames+ClipperLatencyFrames; i++ {
			l, _ := c.Process(clipperSine(5000, 1, 48000, i), 0)
			if i >= ClipperLatencyFrames {
				out = append(out, l)
			}
		}
		return largestNonHarmonic(out, 48000, 5000)
	}
	off, on := measure(false), measure(true)
	t.Logf("largest component that is not a harmonic of 5 kHz, 12 dB over the ceiling: oversample off %.1f dB, on %.1f dB (relative to the fundamental)", off, on)
	// The manual gives these two figures.
	if off > -15.9 || off < -16.3 || on > -37.4 || on < -38 {
		t.Fatalf("aliasing is %.1f dB with oversampling off and %.1f dB on; the manual says -16.1 and -37.7", off, on)
	}
	if off-on < 20 {
		t.Fatalf("oversampling lowers aliasing by %.1f dB, want at least 20", off-on)
	}
}

func TestClipperMixZeroIsDelayedDry(t *testing.T) {
	for _, over := range []bool{false, true} {
		c := newTestClipper(t, ClipperParams{CeilingDB: -12, Shape: ClipSoft, KneeDB: 6, Oversample: over, Mix: 0})
		delay := c.LatencyFrames()
		var in []float32
		for i := 0; i < 3000; i++ {
			x := clipperSine(1234, 1.5, 48000, i)
			in = append(in, x)
			l, r := c.Process(x, x*.5)
			if i < delay {
				continue
			}
			want := in[i-delay]
			if math.Float32bits(l) != math.Float32bits(want) || math.Float32bits(r) != math.Float32bits(float32(in[i-delay]*.5)) {
				t.Fatalf("over=%v frame %d: mix 0 gave %v, want the dry %v", over, i, l, want)
			}
		}
	}
}

func TestClipperMixBlendsDryAndClipped(t *testing.T) {
	half := newTestClipper(t, ClipperParams{CeilingDB: -6, Shape: ClipHard, Mix: .5})
	for _, x := range []float32{0.2, 1, -1, 0.9} {
		l, _ := half.Process(x, 0)
		clipped := math.Copysign(math.Min(math.Abs(float64(x)), math.Pow(10, -6.0/20)), float64(x))
		want := 0.5*float64(x) + 0.5*clipped
		if math.Abs(float64(l)-want) > 1e-6 {
			t.Fatalf("mix 0.5 of %v gave %v, want %v", x, l, want)
		}
	}
}

func TestClipperNaNFaults(t *testing.T) {
	for _, over := range []bool{false, true} {
		c := newTestClipper(t, ClipperParams{CeilingDB: -6, Oversample: over, Mix: 1})
		if l, r := c.Process(float32(math.NaN()), 0); l != 0 || r != 0 || !c.Fault() {
			t.Fatalf("NaN gave (%v,%v) fault=%v", l, r, c.Fault())
		}
		if l, r := c.Process(0.5, 0.5); l != 0 || r != 0 {
			t.Fatalf("after a fault the output is (%v,%v), want 0", l, r)
		}
		c.Reset()
		if c.Fault() {
			t.Fatal("Reset kept the fault")
		}
		if l, _ := c.Process(float32(math.Inf(1)), 0); l != 0 || !c.Fault() {
			t.Fatal("+Inf did not fault")
		}
	}
}

func TestClipperParams(t *testing.T) {
	good := DefaultClipperParams()
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []ClipperParams{
		{CeilingDB: -24.1, Mix: 1}, {CeilingDB: 12.1, Mix: 1}, {CeilingDB: math.NaN(), Mix: 1},
		{KneeDB: -.1, Mix: 1}, {KneeDB: 12.1, Mix: 1}, {KneeDB: math.Inf(1), Mix: 1},
		{Mix: -.1}, {Mix: 1.1}, {Mix: 1, Shape: 2},
	} {
		if _, err := NewClipper(48000, p); err != ErrParams {
			t.Fatalf("%+v: got %v, want ErrParams", p, err)
		}
	}
	for _, p := range []ClipperParams{{CeilingDB: -24, Mix: 0}, {CeilingDB: 12, KneeDB: 12, Mix: 1, Shape: ClipSoft}} {
		if _, err := NewClipper(48000, p); err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	if _, err := NewClipper(22050, good); err != ErrSampleRate {
		t.Fatalf("rate 22050: got %v", err)
	}
}

func TestClipperCeilingGlides(t *testing.T) {
	c := newTestClipper(t, ClipperParams{CeilingDB: 0, Mix: 1})
	if err := c.SetParams(ClipperParams{CeilingDB: -12, Mix: 1}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetParams(ClipperParams{CeilingDB: -12, Oversample: true, Mix: 1}); err == nil {
		t.Fatal("SetParams turned oversampling on")
	}
	target := math.Pow(10, -12.0/20)
	var prev float32 = 1.1
	for i := 0; i < 48000; i++ {
		l, _ := c.Process(1, 0)
		if l > prev {
			t.Fatalf("frame %d: the ceiling moved up", i)
		}
		if i == 0 && l < 0.99 {
			t.Fatalf("the ceiling jumped to %v on the first frame", l)
		}
		prev = l
	}
	if math.Abs(float64(prev)-target) > 1e-6 {
		t.Fatalf("after 1 s the ceiling is %v, want %v", prev, target)
	}
	im := newTestClipper(t, ClipperParams{CeilingDB: 0, Mix: 1})
	if err := im.SetParamsImmediate(ClipperParams{CeilingDB: -12, Mix: 1}); err != nil {
		t.Fatal(err)
	}
	if l, _ := im.Process(1, 0); math.Abs(float64(l)-target) > 1e-6 {
		t.Fatalf("immediate change gave %v", l)
	}
}

func TestClipperResetEqualsFresh(t *testing.T) {
	p := ClipperParams{CeilingDB: -9, Shape: ClipSoft, KneeDB: 4, Oversample: true, Mix: .8}
	used := newTestClipper(t, p)
	for i := 0; i < 777; i++ {
		used.Process(clipperSine(300, 1.5, 48000, i), clipperSine(5000, 1, 48000, i))
	}
	_ = used.SetParams(ClipperParams{CeilingDB: -20, Shape: ClipSoft, KneeDB: 4, Oversample: true, Mix: .8})
	used.SetParamsImmediate(p)
	used.Reset()
	fresh := newTestClipper(t, p)
	for i := 0; i < 3000; i++ {
		x, y := clipperSine(1100, 1.4, 48000, i), clipperSine(70, 1.1, 48000, i)
		ul, ur := used.Process(x, y)
		fl, fr := fresh.Process(x, y)
		if math.Float32bits(ul) != math.Float32bits(fl) || math.Float32bits(ur) != math.Float32bits(fr) {
			t.Fatalf("frame %d differs after Reset", i)
		}
	}
}

func TestClipperDoesNotAllocate(t *testing.T) {
	c := newTestClipper(t, DefaultClipperParams())
	if allocs := testing.AllocsPerRun(100, func() {
		for i := 0; i < 128; i++ {
			c.Process(clipperSine(1000, 1.5, 48000, i), 0.3)
		}
	}); allocs != 0 {
		t.Fatalf("allocations=%g", allocs)
	}
}

// A change to any digest below changes the sound of every score that uses the
// clipper. Change one only for a stated reason. These were re-pinned in
// follow-up 1 of R1-1 for the reason "clipper oversampling filter replaced
// before first release": no release has the clipper, so no committed output
// changes. The soft cases and the mix 0.3 cases fail if a float32(...) or
// float64(...) around a product that feeds a sum is removed and a compiler
// fuses it (the knee curve, the ceiling glide, the mix blend, the correction,
// the filter sums). A default amd64 build does not fuse, but GOAMD64=v3 and
// arm64 do; the digests were pinned on amd64, and scripts/check-fma.sh checks
// the other modes statically.
func TestClipperDigest(t *testing.T) {
	for _, c := range []struct {
		name string
		rate int
		p    ClipperParams
		gain float32
		want string
	}{
		{"hard -6 dB direct", 48000, ClipperParams{-6, ClipHard, 3, false, 1}, 1, "a0e5fdd0dd1b05bbe78e719fc2e1c3585da04718bb778431f0d3bbb9fbd8576b"},
		{"soft -6 dB knee 6 direct", 48000, ClipperParams{-6, ClipSoft, 6, false, 1}, 1, "6dbf2f8e9545db5e34996b084d59706d78726238dde78492b939357e7ef6d47b"},
		{"soft -3 dB knee 3 direct mix 0.3 at 44100", 44100, ClipperParams{-3, ClipSoft, 3, false, .3}, 2, "4f1b9fc8b4d4cc15f6df0df245fc6d3141a28f254dc39ebae27ce6d081f6c125"},
		{"hard -6 dB oversampled", 48000, ClipperParams{-6, ClipHard, 3, true, 1}, 1, "da4a060ce5fc9e9fa9fca83084c869b9194649a2fd1b9804b96c517dc10f387e"},
		{"soft -9 dB knee 5 oversampled mix 0.7", 48000, ClipperParams{-9, ClipSoft, 5, true, .7}, 1, "9ee1b66058ed6f2dc461bbc845a0ff3b9d0a17a072ca3f064d35429494bc5436"},
		{"hard -12 dB oversampled, input x8 (output limit acts)", 44100, ClipperParams{-12, ClipHard, 3, true, 1}, 8, "ccdd00f9fff2270081d06c3b9d45737a09dca7b4c99acc6f09f486cc4d545bba"},
		{"soft -1.5 dB knee 12 oversampled at 96000", 96000, ClipperParams{-1.5, ClipSoft, 12, true, 1}, 2, "0430b97713047505f1c3113778fc1a6c315bcb5b076ccc3e5df4648e32972fac"},
	} {
		x, err := NewClipper(c.rate, c.p)
		if err != nil {
			t.Fatal(err)
		}
		d := bitdigest.New()
		feedProgram(d, x.Process, 4800, 73, c.gain, nil)
		// The float32 output rounds away a fused multiply-add in the float64
		// arithmetic, so the curve and the two blends are digested unrounded.
		left := bitdigest.NewNoise(79)
		for i := 0; i < 2000; i++ {
			v := 4 * float64(left.Next(0)) * float64(c.gain)
			cut := c.p.CeilingDB / 10 * v
			free, _ := x.blendOversampled(float32(v), cut, 1e9)
			held, _ := x.blendOversampled(float32(v), cut, .3)
			d.Float64(x.shape(v), x.blendDirect(v, x.shape(v)), free, held)
		}
		// The filters' sums and the kernel, unrounded: a fused multiply-add in
		// them is hidden by the float32 output.
		if c.p.Oversample {
			var ch clipperChannel
			filterNoise := bitdigest.NewNoise(83)
			d.Float64(x.h[:]...)
			for i := 0; i < 600; i++ {
				first, second := ch.upsample(x, 2*float64(filterNoise.Next(0))*float64(c.gain))
				d.Float64(first, second, ch.downsample(x, x.shape(first)-first, x.shape(second)-second))
			}
		}
		if got := d.Hex(); got != c.want {
			t.Errorf("%s: digest = %q, want %q", c.name, got, c.want)
		}
	}
}

// The glide runs its arithmetic on every frame of a move, so it gets its own
// digest: a fused multiply-add in the one-pole changes these bits.
func TestClipperGlideDigest(t *testing.T) {
	x, err := NewClipper(48000, ClipperParams{CeilingDB: 0, Shape: ClipSoft, KneeDB: 3, Oversample: true, Mix: 1})
	if err != nil {
		t.Fatal(err)
	}
	d := bitdigest.New()
	left, right := bitdigest.NewNoise(81), bitdigest.NewNoise(81^0x5bd1e995)
	for i := 0; i < 6000; i++ {
		if i == 1000 {
			_ = x.SetParams(ClipperParams{CeilingDB: -10, Shape: ClipSoft, KneeDB: 6, Oversample: true, Mix: 1})
		}
		l, r := bitdigest.Program(left, right, i)
		d.Float32(x.Process(l*2, r*2))
		d.Float64(x.t, x.a)
	}
	if got, want := d.Hex(), "2da499fe4917ee629621e383c0d4ac8abfa8ddcbd9a8e98a97a67c3446d3e25f"; got != want {
		t.Errorf("glide digest = %q, want %q", got, want)
	}
}
