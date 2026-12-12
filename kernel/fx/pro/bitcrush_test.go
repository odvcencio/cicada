//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/internal/bitdigest"
)

func testSine(i int) float32 {
	return float32(0.8 * math.Sin(float64(i)*0.0577))
}

func TestBitcrushQuantizes(t *testing.T) {
	x, err := NewBitcrush(48000, BitcrushParams{Bits: 16, RateHz: 48000, Mix: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4800; i++ {
		in := testSine(i)
		l, r := x.Process(in, -in)
		if math.Abs(float64(l-in)) > 1.0/65536 || math.Abs(float64(r+in)) > 1.0/65536 {
			t.Fatalf("frame %d: out (%v,%v) differs from %v by more than 1/65536", i, l, r, in)
		}
	}
	y, err := NewBitcrush(48000, BitcrushParams{Bits: 4, RateHz: 48000, Mix: 1})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[float32]bool{}
	for i := 0; i < 4800; i++ {
		l, _ := y.Process(testSine(i), 0)
		seen[l] = true
	}
	if len(seen) > 16 || len(seen) < 8 {
		t.Fatalf("4 bits gave %d distinct values, want 8 to 16", len(seen))
	}
}

func TestBitcrushClamps(t *testing.T) {
	x, _ := NewBitcrush(48000, BitcrushParams{Bits: 8, RateHz: 48000, Mix: 1})
	l, r := x.Process(5, -5)
	if l != 127.0/128 || r != -1 {
		t.Fatalf("clamp gave (%v,%v), want (127/128,-1)", l, r)
	}
}

func TestBitcrushHoldsSamples(t *testing.T) {
	x, err := NewBitcrush(48000, BitcrushParams{Bits: 16, RateHz: 12000, Mix: 1})
	if err != nil {
		t.Fatal(err)
	}
	var out, in []float32
	for i := 0; i < 400; i++ {
		v := testSine(i) // off the 16-bit grid: mix 1 returns the held sample exactly
		l, _ := x.Process(v, 0)
		in, out = append(in, v), append(out, l)
	}
	probe, _ := NewBitcrush(48000, BitcrushParams{Bits: 16, RateHz: 48000, Mix: 1})
	for run := 0; run+4 <= len(out); run += 4 {
		want, _ := probe.Process(in[run], 0) // the capture at the start of the hold
		for k := 0; k < 4; k++ {
			if out[run+k] != want {
				t.Fatalf("frame %d = %v, want the sample captured at frame %d (%v)", run+k, out[run+k], run, want)
			}
		}
		for k := 1; k < 4; k++ {
			probe.Process(in[run+k], 0)
		}
	}
}

func TestBitcrushFourBitsHasSixteenValues(t *testing.T) {
	x, _ := NewBitcrush(48000, BitcrushParams{Bits: 4, RateHz: 2000, Mix: 1})
	seen := map[float32]bool{}
	for i := 0; i < 96000; i++ {
		l, _ := x.Process(float32(0.95*math.Sin(float64(i)*0.001)), 0)
		seen[l] = true
		if k := l * 8; k != float32(int32(k)) || l < -1 || l > 7.0/8 {
			t.Fatalf("output %v is not on the 4-bit grid", l)
		}
	}
	t.Logf("distinct values at 4 bits, 2000 Hz: %d", len(seen))
	if len(seen) > 16 {
		t.Fatalf("%d distinct values, want at most 16", len(seen))
	}
}

func TestBitcrushMixOneIsHeldExactly(t *testing.T) {
	x, _ := NewBitcrush(48000, BitcrushParams{Bits: 12, RateHz: 12000, Mix: 1})
	for i := 0; i < 2000; i++ {
		in := float32(3 * math.Sin(float64(i)*0.0137))
		l, _ := x.Process(in, 0)
		if l < -1 || l > 2047.0/2048 {
			t.Fatalf("frame %d: %v is outside the clamp", i, l)
		}
	}
	for _, in := range []float32{513, -513, 3e7, -3e7} {
		y, _ := NewBitcrush(48000, BitcrushParams{Bits: 16, RateHz: 48000, Mix: 1})
		l, _ := y.Process(in, in)
		if want := float32(32767.0 / 32768); in > 0 && l != want || in < 0 && l != -1 {
			t.Fatalf("input %v gave %v", in, l)
		}
	}
}

func TestBitcrushHalfwayRoundsAwayFromZero(t *testing.T) {
	x, _ := NewBitcrush(48000, BitcrushParams{Bits: 8, RateHz: 48000, Mix: 1})
	for _, c := range []struct{ in, want float32 }{
		{math.Float32frombits(math.Float32bits(0.5)-1) / 128, 0},
		{0.5 / 128, 1.0 / 128}, {1.5 / 128, 2.0 / 128}, {-0.5 / 128, -1.0 / 128}, {-1.5 / 128, -2.0 / 128},
		{-math.Float32frombits(math.Float32bits(0.5)-1) / 128, 0},
	} {
		if l, _ := x.Process(c.in, 0); l != c.want {
			t.Errorf("%v rounded to %v, want %v", c.in, l, c.want)
		}
	}
}

func TestBitcrushMixZeroIsDry(t *testing.T) {
	x, err := NewBitcrush(48000, BitcrushParams{Bits: 4, RateHz: 2000, Mix: 0})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		in := testSine(i)
		l, r := x.Process(in, in*0.5)
		if math.Float32bits(l) != math.Float32bits(in) || math.Float32bits(r) != math.Float32bits(in*0.5) {
			t.Fatalf("frame %d: mix 0 changed the input", i)
		}
	}
	negZero := float32(math.Copysign(0, -1))
	if l, r := x.Process(negZero, negZero); math.Float32bits(l) != math.Float32bits(negZero) || math.Float32bits(r) != math.Float32bits(negZero) {
		t.Fatal("mix 0 turned -0 into +0")
	}
}

func TestBitcrushNaNFaults(t *testing.T) {
	x, _ := NewBitcrush(48000, DefaultBitcrushParams())
	if l, r := x.Process(float32(math.NaN()), 0); l != 0 || r != 0 || !x.Fault() {
		t.Fatalf("NaN gave (%v,%v) fault=%v", l, r, x.Fault())
	}
	if l, r := x.Process(0.5, 0.5); l != 0 || r != 0 {
		t.Fatalf("after a fault the output is (%v,%v), want 0", l, r)
	}
	x.Reset()
	if x.Fault() {
		t.Fatal("Reset kept the fault")
	}
}

func TestBitcrushParams(t *testing.T) {
	for _, p := range []BitcrushParams{{3, 26040, 1}, {17, 26040, 1}, {12, 1999, 1}, {12, 48001, 1}, {12, 26040, -.1}, {12, 26040, 1.1}, {12, math.NaN(), 1}} {
		if _, err := NewBitcrush(48000, p); err != ErrParams {
			t.Fatalf("%+v: got %v, want ErrParams", p, err)
		}
	}
	if _, err := NewBitcrush(0, DefaultBitcrushParams()); err != ErrSampleRate {
		t.Fatalf("rate 0: got %v", err)
	}
}

// A change to any digest below changes the sound of every score that uses the
// bitcrush effect. Change one only for a stated reason. The mix 0.5 case is
// the one that fails if the float32(...) around the mix product is removed and
// a compiler fuses it; amd64 never fuses, so these were pinned on amd64 and the
// case guards arm64 (the PCM24 parity job runs the same digests there).
func TestBitcrushDigest(t *testing.T) {
	for _, c := range []struct {
		name string
		rate int
		p    BitcrushParams
		gain float32
		want string
	}{
		{"12 bits 26040 Hz mix 1", 48000, BitcrushParams{12, 26040, 1}, 1, "78359592df5ce251491a53d345066977e386dee2fd07180b246da5b2c77cb2df"},
		{"12 bits 26040 Hz mix 0.5", 48000, BitcrushParams{12, 26040, .5}, 1, "3d0019b243e716c52edf715f08ab104c2b9e7e582a5f0a4bc5b4dcc1405aaa02"},
		{"4 bits 11025 Hz at 44100", 44100, BitcrushParams{4, 11025, 1}, 1, "3cebe61712a01fb72e63b49374ef51be11dd1ed5a6b4705a4223d323a563b8d2"},
		{"16 bits 7333.3 Hz at 96000", 96000, BitcrushParams{16, 7333.3, 1}, 1, "9468a088b24a9bc414e8f54acb70c482bee0faceec1e8cda4650d66a3cc68da6"},
		{"8 bits 12000 Hz input x2 clamps", 48000, BitcrushParams{8, 12000, 1}, 2, "a466f68e210744ad07918c83c05e9e10d0fbad229550b096ff4ab4af99afca1d"},
	} {
		x, err := NewBitcrush(c.rate, c.p)
		if err != nil {
			t.Fatal(err)
		}
		d := bitdigest.New()
		feedProgram(d, x.Process, 4800, 71, c.gain, nil)
		if got := d.Hex(); got != c.want {
			t.Errorf("%s: digest = %q, want %q", c.name, got, c.want)
		}
	}
}
