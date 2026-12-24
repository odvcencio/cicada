//go:build linux || windows || darwin

package audiobackend

import (
	"math"
	"runtime"
	"testing"

	"m31labs.dev/tymbal"
)

func testBridge(in, out, channels int) *rateBridge {
	return newRateBridge(tymbal.Actual{SampleRate: in, Period: in / 100, InChannels: channels}, tymbal.Actual{SampleRate: out, Period: out / 100, OutChannels: 2})
}

func TestRateBridgeFilter(t *testing.T) {
	b := testBridge(48000, 44100, 2)
	input := [][]float32{make([]float32, 480), make([]float32, 480)}
	for i := range input[0] {
		input[0][i] = .25
		// A component above the output Nyquist limit must not alias.
		input[1][i] = float32(1 - 2*(i%2))
	}
	var stamp tymbal.Time
	for i := range 4 {
		b.capture(tymbal.Time{InputNano: 1e9 + int64(i)*1e7, Dropouts: 3}, input, nil)
	}
	b.read(&stamp)
	if stamp.Dropouts != 3 || stamp.Discontinuity || stamp.InputNano != 1e9+448*int64(1e9)/48000 {
		t.Fatalf("wrong input clock: %+v", stamp)
	}
	for i, v := range b.samples[0] {
		if math.Abs(float64(v)-.25) > 1e-6 || math.Abs(float64(b.samples[1][i])) > 1e-3 {
			t.Fatalf("sample %d: %v, %v", i, v, b.samples[1][i])
		}
	}
	if n := testing.AllocsPerRun(100, func() {
		b.capture(tymbal.Time{}, input, nil)
		stamp = tymbal.Time{}
		b.read(&stamp)
	}); n != 0 || stamp.Dropouts != 0 {
		t.Fatalf("allocations %v, dropouts %d", n, stamp.Dropouts)
	}
}

func TestRateBridgeDrift(t *testing.T) {
	for _, rates := range [][2]int{{48000, 44100}, {44100, 48000}} {
		for _, ppm := range []int64{-500, 500} {
			b := testBridge(rates[0], rates[1], 1)
			input := [][]float32{make([]float32, rates[0]/100)}
			var sent, last int64
			// Caller clocks differ by two input periods over 40 seconds.
			for i := int64(0); i < 4000; i++ {
				for sent < 4+i*(1e6+ppm)/1e6 {
					b.capture(tymbal.Time{InputNano: 1e9 + sent*1e7}, input, nil)
					sent++
				}
				var stamp tymbal.Time
				b.read(&stamp)
				if stamp.Dropouts != 0 || stamp.Discontinuity || stamp.InputNano <= last {
					t.Fatalf("%v ppm %d block %d: %+v", rates, ppm, i, stamp)
				}
				last = stamp.InputNano
			}
			if delta := float64(b.written.Load()) - b.position + filterTaps/2 + float64(len(input[0])) - b.target; math.Abs(delta) > float64(len(input[0])) {
				t.Fatalf("%v ppm %d: queue drifted by %.1f frames", rates, ppm, delta)
			}
		}
	}
}

func TestRateBridgeDiscontinuity(t *testing.T) {
	b := testBridge(48000, 44100, 1)
	input := [][]float32{make([]float32, 480)}
	for i := range input[0] {
		input[0][i] = .5
	}
	for range 4 {
		b.capture(tymbal.Time{}, input, nil)
	}
	var stamp tymbal.Time
	for range 4 {
		b.read(&stamp)
	}
	if !stamp.Discontinuity || stamp.Dropouts == 0 {
		t.Fatal("missed starvation")
	}
	for _, v := range b.samples[0] {
		if v != 0 {
			t.Fatal("replayed stale input")
		}
	}
	for range 30 {
		b.capture(tymbal.Time{}, input, nil)
	}
	stamp = tymbal.Time{}
	b.read(&stamp)
	if !stamp.Discontinuity || stamp.Dropouts < 2 || !b.primed {
		t.Fatal("did not flag and recover from overflow")
	}
}

func TestRateBridgeConcurrent(t *testing.T) {
	b := testBridge(48000, 44100, 1)
	input := [][]float32{make([]float32, 480)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 64 {
			for b.written.Load()-b.free.Load() > int64(b.target)+480 {
				runtime.Gosched()
			}
			b.capture(tymbal.Time{}, input, nil)
		}
	}()
	for range 60 {
		// Once the producer finishes the queue can sit just below the
		// target due to the fractional drift correction. Let read check
		// actual filter headroom instead of waiting for a nonexistent write.
		for b.written.Load()-b.free.Load() < int64(b.target) && b.written.Load() < 64*480 {
			runtime.Gosched()
		}
		var stamp tymbal.Time
		b.read(&stamp)
		if stamp.Dropouts != 0 {
			t.Fatal("concurrent underrun")
		}
	}
	<-done
}
