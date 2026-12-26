package elastic

import (
	"math"
	"testing"
)

func TestOverlapKeepsOrder(t *testing.T) {
	for _, h := range []int{1, 2, 3, 4, 5, 6, 7, 80, 441, 480, 1920} {
		window := make([]float64, 4*h)
		ref := make([]float64, 4*h)
		got := make([]float64, 4*h)
		in := make([]float32, 4*h)
		for i := range window {
			window[i] = float64((i*71)%1400) / 1400
		}
		for k := range 7 {
			for i := range in {
				in[i] = float32(((i+941*k)*93)%911-455) / 400
				if i%71 == 0 {
					in[i] = math.Float32frombits(1 << 31)
				}
				if i%37 == 0 {
					in[i] = math.MaxFloat32
				}
				ref[i] += float64(float64(in[i]) * window[i])
			}
			for i := range got[3*h:] {
				got[3*h+i] = math.NaN()
			}
			if !overlap(got, in, window) {
				t.Fatal("finite input refused")
			}
			for i, v := range ref {
				if math.Float64bits(v) != math.Float64bits(got[(i+3*h)%(4*h)]) {
					t.Fatalf("hop %d, grain %d, frame %d: %.17g, want %.17g", h, k, i, got[(i+3*h)%(4*h)], v)
				}
			}
			copy(ref, ref[h:])
			clear(ref[3*h:])
		}
		for _, v := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
			for _, i := range []int{0, h - 1, h, 2 * h, 3 * h, len(in) - 1} {
				in[i] = float32(v)
				if overlap(got, in, window) {
					t.Fatalf("accepted %v at %d", v, i)
				}
				in[i] = 0
			}
		}
	}
}

func TestNormalizeHopKeepsRoundingAndBounds(t *testing.T) {
	const sentinel = 1.71875
	for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 19, 80, 441, 480, 1920} {
		for offset := range 4 {
			size := n + 8
			end := offset + n
			l, r, weight := make([]float64, size), make([]float64, size), make([]float64, size)
			left, right := make([]float32, size), make([]float32, size)
			for i := range l {
				l[i] = float64((i*41)%23-11) / 7
				r[i] = float64((i*61)%19-9) / 9
				weight[i] = float64(2+(i*31)%171) / 83
				switch i % 13 {
				case 0:
					l[i], r[i] = math.Copysign(0, -1), -math.SmallestNonzeroFloat32
				case 1:
					l[i], r[i] = math.SmallestNonzeroFloat32, math.MaxFloat32/128
				case 2:
					l[i], r[i], weight[i] = 1+0x1p-24, 1+0x1p-24+0x1p-51, 1
				}
				left[i], right[i] = sentinel, sentinel
			}
			normalizeHop(l[offset:], r[offset:], weight[offset:], left[offset:end], right[offset:end])
			for i := range left {
				wantL, wantR := float32(sentinel), float32(sentinel)
				if i >= offset && i < end {
					wantL, wantR = float32(l[i]/weight[i]), float32(r[i]/weight[i])
				}
				if math.Float32bits(left[i]) != math.Float32bits(wantL) || math.Float32bits(right[i]) != math.Float32bits(wantR) {
					t.Fatalf("offset %d, n %d, frame %d: got (%g,%g), want (%g,%g)", offset, n, i, left[i], right[i], wantL, wantR)
				}
			}
		}
	}
}

func BenchmarkOverlap(b *testing.B) {
	const n = 4 * 480
	var acc, window [n]float64
	var in [n]float32
	for i := range in {
		in[i] = float32(i%13-6) / 7
		window[i] = float64(i%17+1) / 17
	}
	b.ReportAllocs()
	for b.Loop() {
		if !overlap(acc[:], in[:], window[:]) {
			b.Fatal("non-finite")
		}
	}
}

func BenchmarkNormalizeHop(b *testing.B) {
	const n = 480
	var l, r, weight [n]float64
	var left, right [n]float32
	for i := range l {
		l[i], r[i], weight[i] = float64(i), float64(n-i), float64(i+1)
	}
	b.ReportAllocs()
	for b.Loop() {
		normalizeHop(l[:], r[:], weight[:], left[:], right[:])
	}
}
