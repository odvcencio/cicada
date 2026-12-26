package warp

import (
	"slices"
	"testing"
)

func TestMap(t *testing.T) {
	for _, text := range []string{"0:0", "30:15,200:200", "120:100,100:150", "80:40,100:40", "42:20,100:10", "100:0", "100:1073741825", "-1:1", "1:1,", "100:1:2", "1:20,100:20", "100:99999999999999999999999999"} {
		if _, err := Parse(text, 100); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	for _, text := range []string{"1:20,100:100", "1:1,100:2", "100:1", "100:1073741824", "99:1,100:1073741824"} {
		m, err := Parse(text, 100)
		if err != nil || m.String() != text || m.Frame(100) != m.Duration() || m.Source(m.Duration()) != 100 {
			t.Fatal(text, m, err)
		}
	}
	m, err := Parse("30:15,100:130", 100)
	if err != nil || m.String() != "30:15,100:130" || m.Frame(20) != 10 || m.Frame(30) != 15 || m.Frame(100) != 130 {
		t.Fatal(m, err)
	}
}

func TestWarpDenseMap(t *testing.T) {
	m := make(Map, MaxPoints)
	for i := range m {
		m[i] = Point{int64(i) << 40, int64(i) << 18}
	}
	m[len(m)-1] = Point{1 << 52, MaxFrames}
	points, err := Parse(m.String(), 1<<52)
	if err != nil || !slices.Equal(points, m) {
		t.Fatal("dense map did not round trip", err)
	}
	for _, bad := range []Map{nil, {{}, {Source: 4}}, {{Source: 1}, {Source: 2, Target: 5}}, {{}, {Source: 8, Target: 7}, {Source: 7, Target: 8}}} {
		if _, err := bad.Fit(64); err == nil {
			t.Error("fitted malformed map")
		}
	}
}

func BenchmarkMapEdit(b *testing.B) {
	const frames = 1 << 28
	m := make(Map, MaxPoints)
	for i := range m {
		m[i] = Point{int64(i) << 15, int64(i) << 14}
	}
	m[len(m)-1] = Point{frames, frames}
	text := m.String()
	b.ReportAllocs()
	for b.Loop() {
		points, err := Parse(text, frames)
		if err != nil {
			b.Fatal(err)
		}
		fit, err := points.Fit(frames + 211)
		if err != nil || len(fit.String()) == 0 {
			b.Fatal(err)
		}
	}
}
