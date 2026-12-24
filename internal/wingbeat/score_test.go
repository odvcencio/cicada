package wingbeat

import (
	"crypto/sha256"
	"os"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func sideStreet(t *testing.T) (*Score, *notation.Score) {
	t.Helper()
	data, err := os.ReadFile("../../examples/detail/side-street.cicada")
	if err != nil {
		t.Fatal(err)
	}
	song, d := notation.Parse(data)
	if song == nil {
		t.Fatal(d)
	}
	p, d := project.FromScore(song)
	if p == nil {
		t.Fatal(d)
	}
	s, err := Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	return s, song
}

func TestScoreAndSeek(t *testing.T) {
	s, _ := sideStreet(t)
	f := s.Frame(2715, nil)
	t.Log(s.Title, s.End, s.Notes, f.Voices, f.Bar, f.Beat)
	if f.Bar != 1 || f.Beat != 3 || len(f.Voices) < 3 || f.bass == 0 || len(f.hits) == 0 {
		t.Fatal(f)
	}
	if muted := s.Frame(2715, []string{"keys", "bass", "kit", "shaker"}); len(muted.Voices) != 0 || len(muted.hits) > 0 {
		t.Fatal(muted)
	}
	c := NewCanvas(640)
	draw := func(tick int64, m Mix) [32]byte { return sha256.Sum256(c.Draw(s.Frame(tick, nil), m).Pix) }
	m := DefaultMix()
	a := draw(2715, m)
	if draw(0, m) == a || draw(2715, m) != a {
		t.Fatal("seek depends on playback history")
	}
	m.Position = .5
	mid := draw(2715, m)
	m.Position = 1
	b := draw(2715, m)
	if mid == a || mid == b || a == b || draw(2715, Mix{m.B, m.A, 0}) != b {
		t.Fatal("morph endpoints or midpoint")
	}
	for _, m := range []Mix{{"bad", "Halo", 0}, {"Iris", "Halo", 1.01}, {"Halo", "", -1}} {
		if m.Validate() == nil {
			t.Fatal(m)
		}
	}
}

func TestSceneTempoAndLongSong(t *testing.T) {
	data, err := os.ReadFile("../../examples/scene-tempo.cicada")
	if err != nil {
		t.Fatal(err)
	}
	song, d := notation.Parse(data)
	if song == nil {
		t.Fatal(d)
	}
	p, d := project.FromScore(song)
	if p == nil {
		t.Fatal(d)
	}
	s, err := Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Two 120 BPM bars (4 s) and one 100 BPM bar (2.4 s). These are
	// exact frame boundaries at 30 fps and exact samples at 48 kHz.
	for frame, bar := range map[int64]int64{119: 2, 120: 3, 191: 3, 192: 4} {
		tick := s.tempo.TickAtSample(frame * frameSamples)
		if got := s.Frame(tick, nil); got.Bar != bar {
			t.Fatalf("frame %d: bar %d, want %d", frame, got.Bar, bar)
		}
	}
	p.Song[0].Bars = 257
	long, err := Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	if long.End != p.MeterMap().BarStart(261) || long.Notes <= s.Notes {
		t.Fatalf("timeline cut short at %d", long.End)
	}
}
