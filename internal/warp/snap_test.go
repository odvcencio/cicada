package warp

import (
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func TestSnap(t *testing.T) {
	m, _ := Parse("26000:25500,48000:48000", 48000)
	for strength, want := range map[int]int64{50: 11900, 100: 12000} {
		g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
		out, hits, err := g.Snap(m, []int64{0, 11800, 12000, 26000, 35900, 47900}, "1/8", strength)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(out.String(), 48000); err != nil {
			t.Fatal(err)
		}
		if strength == 50 {
			want = (m.Frame(11800) + 12000 + 1) / 2
		}
		if hits[1].Target != want || hits[0].Status != "pinned" || (strength == 100 && hits[2].Status != "skipped") || (strength == 50 && hits[2].Status != "moved") || hits[3].Target != 25500 || hits[3].Status != "pinned" || out.Duration() != 48000 {
			t.Fatal(hits, out)
		}
	}
}

func TestWarpGridDivisions(t *testing.T) {
	for _, v := range Divisions {
		if step, err := gridStep(seq.MeterMap{}, v); err != nil || step < 1 {
			t.Fatal(v, err)
		}
	}
	g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	m, _ := Parse("", 48000)
	for division, want := range map[string]int64{"1/8t": 8000, "1/16.": 9000, "1/64": 9000} {
		_, hits, err := g.Snap(m, []int64{8800}, division, 100)
		if err != nil || hits[0].Target != want {
			t.Fatal(division, hits, err)
		}
	}
}
