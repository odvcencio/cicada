package elastic

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

// Include the first grain, the very last 25 ms and clips barely longer
// than one bass cycle. An interior-only pitch test misses all three.
func TestWarpSustain(t *testing.T) {
	for _, tc := range []struct {
		rate, ms  int
		hz, ratio float64
	}{
		{48000, 1000, 440, 2}, {48000, 1000, 41.2034, .9}, {44100, 100, 65.405, .99}, {44100, 300, 440, 1.5}, {96000, 100, 110, 1.25},
		{48000, 30, 41.2034, 8}, {44100, 50, 65.405, 4}, {96000, 30, 110, 8},
		{8000, 50, 440, 2}, {22050, 50, 41.2034, 2.1}, {192000, 80, 41.2034, 1.5},
	} {
		t.Run(fmt.Sprintf("%dHz/%dms/%gHz/%gx", tc.rate, tc.ms, tc.hz, tc.ratio), func(t *testing.T) {
			rate := float64(tc.rate)
			slope := 2 * math.Pi * tc.hz / rate
			pcm := make([]float32, tc.rate*tc.ms/1000)
			for i := range pcm {
				pcm[i] = float32(.4 * math.Sin(slope*float64(i)))
			}
			m := warp.Map{{}, {Source: int64(len(pcm)), Target: int64(float64(len(pcm)) * tc.ratio)}}
			y := groupAudio(t, tc.rate, m, 0, m.Duration(), pcm)[0]
			var cycles int
			var crossing, speed float64
			for i := 1; i < len(y); i++ {
				a, b := float64(y[i-1]), float64(y[i])
				speed = max(speed, math.Abs(b-a))
				if a < 0 && b >= 0 {
					cycles++
					crossing = float64(i) - b/(b-a)
				}
			}
			cents := 1200 * math.Log2(float64(cycles)*rate/crossing/tc.hz)
			if cycles == 0 || math.IsNaN(cents) || math.Abs(cents) > 5 || speed > 1.12*.4*slope {
				t.Errorf("pitch %+.2f cents, peak slope %.3fx", cents, speed/(.4*slope))
			}
			span := tc.rate / 40
			for end := len(y); end >= span; end -= span / 2 {
				level := toneLevel(y[end-span : end])
				if !(level >= .94 && level <= 1.06) {
					t.Fatalf("level %.3fx at frame %d", level, end)
				}
			}
		})
	}
}

func toneLevel(samples []float32) float64 {
	var power float64
	for _, v := range samples {
		power += float64(v) * float64(v)
	}
	return math.Sqrt(2*power/float64(len(samples))) / .4
}

func TestWarpReleaseAndSoloSeek(t *testing.T) {
	const rate = 48000
	for _, ms := range []int{10, 50, 200} {
		pcm := make([]float32, rate/2+193)
		inverse := make([]float32, len(pcm))
		for i := range pcm {
			amp := min(1., float64(len(pcm)-i)/float64(ms*48))
			pcm[i] = float32(.4 * amp * math.Sin(2*math.Pi*440*float64(i)/rate))
			inverse[i] = -pcm[i]
		}
		tracks := []Track{{Read: groupSamples(pcm)}, {Read: groupSamples(inverse)}}
		idx, err := IndexGroup(t.Context(), rate, int64(len(pcm)), tracks, 16)
		if err != nil {
			t.Fatal(err)
		}
		for _, ratio := range []float64{.9, 1.5, 2, 8} {
			m := warp.Map{{}, {Source: int64(len(pcm)), Target: int64(float64(len(pcm)) * ratio)}}
			n := m.Duration()
			full := groupAudio(t, rate, m, 0, n, pcm, inverse)
			for i, x := range full[0] {
				if x != -full[1][i] {
					t.Fatal("phase drift", ms, ratio, i)
				}
			}
			// RMS of a linear release over its last five milliseconds.
			want := 5 / math.Sqrt(3) / float64(ms) / ratio
			if level := toneLevel(full[0][n-rate/200:]); !(level > .5*want && level < 1.5*want) {
				t.Fatalf("%d ms release, %gx: level %.4f, expected about %.4f", ms, ratio, level, want)
			}
			start := n - 977
			plan, err := idx.Prepare(m)
			if err != nil {
				t.Fatal(err)
			}
			for _, from := range []int64{0, start} {
				written := from
				tracks[1].Write = func(_ context.Context, at int64, l, r []float32) error {
					if at != written || !slices.Equal(l, full[1][at:at+int64(len(l))]) {
						t.Fatalf("solo differed at %d, %d ms, %gx", at, ms, ratio)
					}
					written += int64(len(l))
					return nil
				}
				if err := plan.RenderSolo(t.Context(), from, n, tracks, 1); err != nil || written != n {
					t.Fatal(written, err)
				}
			}
		}
	}
}

func TestTruncatedWindow(t *testing.T) {
	for _, hop := range []int{16, 31, 199, 441, 480, 1920} {
		g := grainGroup{window: grainWindow(hop)}
		for size := len(g.window); size >= hop; size -= max(1, hop/64) {
			w := g.weights(size)
			for i, v := range w {
				want := 0.
				if i < size {
					want = g.window[(2*i+1)*len(g.window)/(2*size)]
				}
				if v != want {
					t.Fatalf("hop %d, size %d, index %d: %g, want %g", hop, size, i, v, want)
				}
			}
		}
	}
}

// Pinned input uses only integer arithmetic. Exercise a short analysis
// window, fractional hops, a silent guide and the very last fade samples.
func TestWarpTailReference(t *testing.T) {
	const rate, frames = 44100, 2381
	x := make([]float32, frames)
	for i := range x {
		tri := int64(68) - absFrame(int64(i+68)%272-136)
		x[i] = float32(tri*int64(min(777, frames-i))) / 65536
	}
	m := warp.Map{{}, {Source: frames, Target: 14222}}
	y := groupAudio(t, rate, m, 0, m.Duration(), make([]float32, frames), x)[1]
	sum := sha256.New()
	for _, sample := range y {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], math.Float32bits(sample))
		sum.Write(b[:])
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil)); got != "37ae25e1bab61ea7ffae3602eca6953edd8714779503166e9d0c5ed826a600ac" {
		t.Fatalf("short release reference: %s", got)
	}
}

func TestWarpMonoAndStereoAgree(t *testing.T) {
	const rate = 48000
	for _, at := range []int{0, 1, 11, 19, 83, 2400} {
		pcm := make([]float32, 9601)
		pcm[at] = .4
		// A quiet pickup must not move the leading impulse to zero.
		if at > 2 {
			pcm[1] = .00075
		}
		m := warp.Map{{}, {Source: int64(len(pcm)), Target: 31217}}
		hits, err := Detect(t.Context(), rate, int64(len(pcm)), groupSamples(pcm), 4)
		if err != nil || !slices.Equal(hits, []int64{int64(at)}) {
			t.Fatal(at, hits, err)
		}
		mono := renderPCM(t, pcm, rate, int(m.Duration()), []Anchor{{}, Anchor(m[1])})
		stereo := make([]float32, m.Duration())
		err = Warp(t.Context(), rate, m, func(_ context.Context, off int64, l, r []float32) error {
			copy(l, pcm[off:])
			copy(r, l)
			return nil
		}, func(_ context.Context, off int64, l, r []float32) error {
			copy(stereo[off:], l)
			return nil
		})
		if err != nil || !slices.Equal(mono, stereo) {
			t.Fatal("mono timing differs", at, err)
		}
		for i, v := range mono {
			if (v > .01) != (int64(i) == m.Frame(int64(at))) {
				t.Fatal("misplaced attack", at, i, v)
			}
		}
	}
}
