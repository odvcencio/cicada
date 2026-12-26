package warp

import (
	"slices"
	"testing"
)

func TestMovePin(t *testing.T) {
	m, _ := Parse("12000:16000,48000:48000", 48000)
	if m.Source(16000) != 12000 || m.Source(32000) != 30000 || m.Source(0) != 0 || m.Source(48001) != 48000 {
		t.Fatal("inverse map")
	}
	for _, source := range []int64{-1, 0, 48000, 48001} {
		if _, err := m.Pin(source, 0, false); err == nil {
			t.Fatal(source)
		}
	}
	n, err := m.Pin(24000, -1, false)
	if err != nil || n.Frame(24000) != 16001 {
		t.Fatal(n, err)
	}
	n, err = n.Pin(24000, 48000, false)
	if err != nil || n.Frame(24000) != 47999 {
		t.Fatal(n, err)
	}
	n, err = n.Pin(24000, 0, true)
	if err != nil || !slices.Equal(m, n) || m.String() != "12000:16000,48000:48000" {
		t.Fatal(n, err)
	}
}

func TestFit(t *testing.T) {
	m, _ := Parse("12000:16000,48000:48000", 48000)
	n, err := m.Fit(60000)
	if err != nil || n.String() != "12000:20000,48000:60000" {
		t.Fatal(n, err)
	}
	for _, frames := range []int64{3, 3000, 24000, 96000, 480000, MaxFrames} {
		if n, err := m.Fit(frames); err != nil || n.Duration() != frames {
			t.Fatal(frames, n, err)
		}
	}
	for _, frames := range []int64{-1, 0, 1, MaxFrames + 1} {
		if _, err := m.Fit(frames); err == nil {
			t.Fatal(frames)
		}
	}
	if m.String() != "12000:16000,48000:48000" {
		t.Fatal("mutated source")
	}
}
