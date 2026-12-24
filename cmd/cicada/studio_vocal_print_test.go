package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"m31labs.dev/cicada/host/sampleasset"
)

func TestVocalPrintLargeStereo(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	const frames = (1 << 23) + 257
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	asset, err := s.printPCM("comps", 48000, 2, frames, func(p *vocalPrint) error {
		if err := p.write(frames-2, []float32{.1, .2}, []float32{-.1, -.2}); err != nil {
			return err
		}
		return p.write(frames-2, []float32{.5}, []float32{-.5})
	})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("%d PCM bytes, %d bytes allocated during print", frames*8, allocated)
	if allocated >= 16<<20 {
		t.Fatalf("print allocated %d bytes", allocated)
	}
	stream, err := sampleasset.OpenStream(takeRoot(s.path), asset)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var left, right [3]float32
	if err = stream.ReadFrames(context.Background(), frames-3, left[:], right[:]); err != nil || left != [3]float32{0, .5, .2} || right != [3]float32{0, -.5, -.2} {
		t.Fatalf("late stereo block %v %v: %v", left, right, err)
	}
}

func TestVocalPrintInterrupted(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	stop := errors.New("interrupted")
	_, err := s.printPCM("comps", 48000, 1, 1<<24, func(p *vocalPrint) error {
		if err := p.write(0, []float32{0}, nil); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(takeRoot(s.path), "audio", "comps"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial print %v: %v", entries, err)
	}
}
