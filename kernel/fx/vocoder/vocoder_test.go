package vocoder

import (
	"math"
	"testing"
)

func TestSettings(t *testing.T) {
	s := Default()
	if !s.Valid() {
		t.Fatal("invalid defaults")
	}
	for _, test := range []struct {
		field  *int
		lo, hi int
	}{
		{&s.Root, 24, 84}, {&s.Chord, 0, 6}, {&s.Wave, 0, 3}, {&s.Mix, 0, 100},
		{&s.Attack, 1, 80}, {&s.Release, 10, 600}, {&s.Brightness, 0, 100}, {&s.Clarity, 0, 100},
	} {
		for _, n := range []int{test.lo - 1, test.lo, test.hi, test.hi + 1} {
			*test.field = n
			if s.Valid() != (n >= test.lo && n <= test.hi) {
				t.Fatalf("incorrect validation for %+v", s)
			}
		}
		s = Default()
	}
}

func tone(hz, rate, i int) float32 {
	return float32(.15 * math.Sin(2*math.Pi*float64(hz*i)/float64(rate)))
}

func TestSilenceDryAndReset(t *testing.T) {
	var p Processor
	for _, rate := range []int{16000, 24000, 44100, 48000, 96000, 192000} {
		s := Default()
		p.Init(rate, s)
		for i := range 512 {
			if y := p.Tick(0); y != 0 {
				t.Fatalf("leaked carrier at %d Hz, frame %d", rate, i)
			}
		}
		s.Mix = 0
		p.Init(rate, s)
		for i := range 512 {
			x := tone(290, rate, i)
			if y := p.Tick(x); y != x {
				t.Fatalf("dry %g != %g", x, y)
			}
		}
		s.Mix = 100
		for wave := range 4 {
			s.Wave = wave
			p.Init(rate, s)
			var take [4096]float32
			for i := range take {
				take[i] = p.Tick(tone(305, rate, i))
			}
			p.Init(rate, s)
			var level float32
			for i, want := range take {
				y := p.Tick(tone(305, rate, i))
				if y != want || y < -1 || y > 1 {
					t.Fatalf("unstable at %d Hz, wave %d", rate, wave)
				}
				level += y * y
			}
			if level < .01 {
				t.Fatalf("missing output at %d Hz, wave %d", rate, wave)
			}
		}
	}
}

// Measure the carrier partials when only the analysis frequency changes.
// No dry signal or added consonants can satisfy this check.
func TestEnvelopeTransfer(t *testing.T) {
	for _, rate := range []int{24000, 44100, 48000} {
		s := Default()
		s.Root, s.Chord, s.Wave, s.Clarity = 57, 0, 0, 0
		var p Processor
		for _, hz := range []int{231, 1361} {
			p.Init(rate, s)
			freq := [3]int{220, 1320, hz}
			var real, imag [3]float64
			for i := range rate / 2 {
				y := float64(p.Tick(tone(hz, rate, i)))
				if i < rate/4 {
					continue
				}
				for j, f := range freq {
					a := 2 * math.Pi * float64(i*f) / float64(rate)
					real[j] += y * math.Cos(a)
					imag[j] += y * math.Sin(a)
				}
			}
			low, high, dry := math.Hypot(real[0], imag[0]), math.Hypot(real[1], imag[1]), math.Hypot(real[2], imag[2])
			if hz == 1361 {
				low, high = high, low
			}
			if !(low > 4*high && low > 4*dry && low > float64(rate)*.0008) {
				t.Fatalf("weak transfer %d Hz at %d Hz: selected %g, opposite %g, dry %g", hz, rate, low, high, dry)
			}
		}
	}
}

func TestEnvelopeTimes(t *testing.T) {
	measure := func(attack, release int) (start, tail float64) {
		var p Processor
		s := Default()
		s.Attack, s.Release, s.Clarity = attack, release, 0
		p.Init(48000, s)
		for i := range 24000 {
			y := float64(p.Tick(tone(401, 48000, i)))
			if i < 1200 {
				start += y * y
			}
		}
		for i := range 9600 {
			y := float64(p.Tick(0))
			if i >= 4800 {
				tail += y * y
			}
		}
		return
	}
	fast, short := measure(1, 10)
	slow, long := measure(80, 600)
	if !(fast > 4*slow && long > 100*short && long > .01) {
		t.Fatalf("attack %g/%g release %g/%g", fast, slow, short, long)
	}
}

func TestLiveChanges(t *testing.T) {
	var p Processor
	s := Default()
	p.Init(48000, s)
	for i := range 4096 {
		p.Tick(tone(174, 48000, i))
	}
	up := p
	up.Configure(Settings{})
	if up != p {
		t.Fatal("invalid control change altered state")
	}
	s.Wave, s.Chord, s.Root, s.Brightness, s.Clarity, s.Mix = 3, 6, 84, 0, 0, 0
	up.Configure(s)
	if abs := math.Abs(float64(up.Tick(.1) - p.Tick(.1))); abs > .015 {
		t.Fatalf("instantaneous step on reconfiguration: %g", abs)
	}
	for i := range 8000 {
		up.Tick(tone(261, 48000, i))
	}
	if got := up.Tick(.1); got != .1 {
		t.Fatalf("did not settle on dry, got %g", got)
	}
	for _, v := range []float64{math.Inf(-1), math.Inf(1), math.NaN()} {
		if y := up.Tick(float32(v)); y != 0 {
			t.Fatalf("invalid input produced %g", y)
		}
	}
	s.Mix = 100
	up.Configure(s)
	for i := range 8000 {
		y := up.Tick(tone(264, 48000, i))
		if !(y >= -1 && y <= 1) {
			t.Fatalf("unstable reconfiguration: %g", y)
		}
	}
}

func TestRealtimeAllocations(t *testing.T) {
	var p Processor
	s := Default()
	p.Init(48000, s)
	if got := testing.AllocsPerRun(30, func() {
		s.Chord = (s.Chord + 1) % 7
		p.Configure(s)
		for i := range 128 {
			p.Tick(float32(i-64) / 128)
		}
	}); got != 0 {
		t.Fatalf("allocations per 128 frames: %g", got)
	}
}

func BenchmarkVocoder128(b *testing.B) {
	var p Processor
	p.Init(48000, Default())
	b.ReportAllocs()
	for b.Loop() {
		for i := range 128 {
			p.Tick(float32(i-64) / 128)
		}
	}
}

func TestStereoWidthFollowsLiveMix(t *testing.T) {
	var p Processor
	s := Default()
	s.Mix = 0
	p.Init(48000, s)
	if l, r := p.TickStereo(.36, -.121); l != .36 || r != -.121 {
		t.Fatalf("dry bypass changed stereo samples %g %g", l, r)
	}
	s.Mix = 100
	p.Configure(s)
	prev := float32(.5)
	for range 2048 {
		l, r := p.TickStereo(.25, -.25)
		width := l - r
		if width > prev || width < 0 || prev-width > .01 {
			t.Fatalf("stereo width jumped %g -> %g", prev, width)
		}
		prev = width
	}
	if prev != 0 {
		t.Fatalf("stereo width never settled %g", prev)
	}
}
