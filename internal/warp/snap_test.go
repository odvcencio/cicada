package warp

import "testing"

func TestSnap(t *testing.T) {
	m, _ := Parse("26000:25500,48000:48000", 48000)
	for strength, want := range map[int]int64{50: 11900, 100: 12000} {
		out, hits, err := m.Snap([]int64{0, 11800, 12000, 26000, 35900, 47900}, 48000, 120000, 8, strength)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(out.String(), 48000); err != nil {
			t.Fatal(err)
		}
		if strength == 50 {
			want = (m.Frame(11800) + 12000 + 1) / 2
		}
		if hits[1].Target != want || hits[0].Status != "pinned" || hits[2].Status != "skipped" || hits[3].Target != 25500 || hits[3].Status != "pinned" || out.Duration() != 48000 {
			t.Fatal(hits, out)
		}
	}
}
