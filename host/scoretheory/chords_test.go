package scoretheory

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/musicmath"
)

func chordNamed(r *Report, track, pattern string, step int) *Chord {
	for i := range r.Chords {
		c := &r.Chords[i]
		if c.Track == track && c.Pattern == pattern && c.Step == step {
			return c
		}
	}
	return nil
}

func TestDemoChords(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	if len(r.Chords) != 2 {
		t.Fatalf("%d chord entries, want 2", len(r.Chords))
	}
	a := chordNamed(r, "keys", "pad", 0)
	if a == nil || !reflect.DeepEqual(a.Pitches, []int{57, 60, 64}) || !reflect.DeepEqual(a.Prime, []int{0, 3, 7}) ||
		a.IntervalVector != [6]int{0, 0, 1, 1, 1, 0} || a.HuronMilli != 2220 || a.Written != "[1 3 5]" {
		t.Fatalf("Am entry %+v", a)
	}
	if a.Reading == nil || a.Reading.Name != "Am" || a.Reading.Numeral != "i" || a.Reading.Root != 9 || !a.InKey || len(a.Modes) != 0 {
		t.Errorf("Am reading %+v", a.Reading)
	}
	f := chordNamed(r, "keys", "pad", 2)
	if f == nil || !reflect.DeepEqual(f.Pitches, []int{53, 57, 60}) || f.Reading == nil || f.Reading.Name != "F" || f.Reading.Numeral != "bVI" || !f.InKey {
		t.Errorf("F entry %+v", f)
	}
}

// TestDemoHarmony: the chord spans the whole of its half bar. The bar is 3840
// ticks (960 per beat), so Am holds 0 to 1920 and F 1920 to 3840.
func TestDemoHarmony(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	if len(r.Harmony) != 8 {
		t.Fatalf("%d segments, want 8", len(r.Harmony))
	}
	want := []struct {
		from, to int64
		name     string
	}{{0, 1920, "Am"}, {1920, 3840, "F"}}
	for i, w := range want {
		s := r.Harmony[i]
		if s.FromTick != w.from || s.ToTick != w.to || s.Reading == nil || s.Reading.Name != w.name || s.Bar != 1 || !reflect.DeepEqual(s.Tracks, []string{"keys"}) {
			t.Errorf("segment %d: %+v", i, s)
		}
	}
	if r.Score.BarsWithoutChord != 0 {
		t.Errorf("bars without chord %d", r.Score.BarsWithoutChord)
	}
}

func TestKeyReadingDemo(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	k := r.Key.Reading
	if k == nil || k.Relation != "same" || k.Key != "a minor" || k.InKeyPermille != 990 {
		t.Fatalf("key reading %+v", k)
	}
}

// TestReadingTable: every template on every root reads back when the bass or
// the lowest note is the root, and every reading of any bass equals the set.
func TestReadingTable(t *testing.T) {
	seen := map[string]bool{}
	for _, tpl := range chordTemplates {
		if seen[tpl.Quality] {
			t.Errorf("quality %q is in the table twice", tpl.Quality)
		}
		seen[tpl.Quality] = true
		for root := 0; root < 12; root++ {
			set := tpl.set(root)
			if set.Len() != len(tpl.Offsets) {
				t.Fatalf("%s template repeats a pitch class", tpl.Quality)
			}
			for _, args := range [][2]int{{root, -1}, {-1, root}, {root, (root + 1) % 12}} {
				r, q, ok := readPCSet(set, args[0], args[1])
				if !ok || r != root || q != tpl.Quality {
					t.Errorf("%s on %d (bass %d, lowest %d) read as %d%s ok=%v", tpl.Quality, root, args[0], args[1], r, q, ok)
				}
			}
			r, q, ok := readPCSet(set, -1, -1)
			tp, _ := templateByQuality(q)
			if !ok || tp.set(r) != set {
				t.Errorf("%s on %d with no bass read as %d%s", tpl.Quality, root, r, q)
			}
		}
	}
	if len(chordTemplates) != 28 {
		t.Errorf("%d templates, the table has 28", len(chordTemplates))
	}
	// No reading for one or two pitch classes unless a fifth.
	for a := 0; a < 12; a++ {
		if _, _, ok := readPCSet(musicmath.PCSetOf(a), -1, -1); ok {
			t.Errorf("single pitch class %d reads", a)
		}
		for b := 0; b < 12; b++ {
			if a == b {
				continue
			}
			_, q, ok := readPCSet(musicmath.PCSetOf(a, b), -1, -1)
			isFifth := (b-a+12)%12 == 7 || (a-b+12)%12 == 7
			if ok != isFifth || ok && q != "5" {
				t.Errorf("dyad %d %d: ok=%v quality %q", a, b, ok, q)
			}
		}
	}
}

func TestAmbiguousRoot(t *testing.T) {
	set := musicmath.PCSetOf(0, 4, 7, 9)
	cases := []struct {
		bass, lowest int
		want         string
	}{{9, 0, "Am7"}, {0, 9, "C6"}, {-1, 9, "Am7"}, {-1, 0, "C6"}, {-1, -1, "Am7"}, {2, 0, "C6"}}
	for _, c := range cases {
		r, q, ok := readPCSet(set, c.bass, c.lowest)
		if got := upperName(r) + q; !ok || got != c.want {
			t.Errorf("bass %d lowest %d: %s, want %s", c.bass, c.lowest, got, c.want)
		}
	}
	// Symmetric sets: dim7 has four roots, aug three; the bass picks, else the lowest note.
	r, q, _ := readPCSet(musicmath.PCSetOf(0, 3, 6, 9), 6, -1)
	if r != 6 || q != "dim7" {
		t.Errorf("dim7 with bass 6: %d %s", r, q)
	}
	// A suspended fourth is the suspended second a fifth below.
	r, q, _ = readPCSet(musicmath.PCSetOf(0, 5, 7), -1, 5)
	if upperName(r)+q != "Fsus2" {
		t.Errorf("{0,5,7} with lowest F reads %s%s", upperName(r), q)
	}
}

func TestNumeralNames(t *testing.T) {
	cases := []struct {
		root    int
		quality string
		tonic   int
		want    string
	}{
		{9, "m", 9, "i"}, {5, "", 9, "bVI"}, {0, "", 9, "bIII"}, {4, "", 0, "III"}, {7, "", 9, "bVII"}, {7, "", 0, "V"},
		{2, "m7", 0, "ii7"}, {11, "m7b5", 0, "vii7b5"}, {10, "", 0, "bVII"}, {1, "", 0, "bII"}, {6, "dim", 0, "#ivdim"},
		{5, "maj7", 0, "IVmaj7"}, {0, "5", 0, "I5"}, {4, "mMaj7", 0, "iiiMaj7"}, {0, "sus4", 0, "Isus4"},
	}
	for _, c := range cases {
		if got := numeralOf(c.root, c.quality, c.tonic); got != c.want {
			t.Errorf("numeralOf(%d, %q, %d) = %s, want %s", c.root, c.quality, c.tonic, got, c.want)
		}
	}
}

func chordScore(key, extra, pattern string) string {
	return fmt.Sprintf(`cicada 2
tempo 100
key %s
track keys poly_keys { octave = 3 }
%s
pattern pad notes { step = 1/4 gate = 100%% %s }
scene a { keys = pad %s}
song { a*2 }
`, key, extra, pattern, "")
}

func TestDorianReadings(t *testing.T) {
	r := mustRead(t, writeScore(t, chordScore("a dorian", "", "[1 3 7 2'] - [5 7 2' 4'] -")), Options{})
	if len(r.Chords) != 2 {
		t.Fatalf("%d chords: %+v", len(r.Chords), r.Chords)
	}
	if got := r.Chords[0].Reading; got == nil || got.Name != "Am9(no5)" {
		t.Errorf("first chord %+v", got)
	}
	if got := r.Chords[1].Reading; got == nil || got.Name != "Em7" || got.Numeral != "v7" {
		t.Errorf("second chord %+v", got)
	}
}

func TestBorrowedModes(t *testing.T) {
	r := mustRead(t, writeScore(t, chordScore("c major", "", "[6b 1' 3b'] - [2 4# 6] -")), Options{})
	if len(r.Chords) != 2 {
		t.Fatalf("%d chords: %+v", len(r.Chords), r.Chords)
	}
	ab := r.Chords[0]
	if ab.Reading == nil || ab.Reading.Name != "G#" || ab.Reading.Numeral != "bVI" || ab.InKey || !reflect.DeepEqual(ab.Outside, []int{3, 8}) {
		t.Errorf("Ab chord %+v", ab)
	}
	// The note sets are the audio reading's: harmonic and melodic minor hold
	// every note of the natural minor and its raised degrees, and locrian holds
	// Ab too, so the list is longer than "minor and phrygian" alone.
	if !reflect.DeepEqual(ab.Modes, []string{"minor", "phrygian", "locrian", "harmonic", "melodic"}) {
		t.Errorf("Ab modes %v", ab.Modes)
	}
	d := r.Chords[1]
	if d.Reading == nil || d.Reading.Name != "D" || d.Reading.Numeral != "II" || !reflect.DeepEqual(d.Modes, []string{"lydian"}) {
		t.Errorf("D chord %+v modes %v", d.Reading, d.Modes)
	}
}

func TestBassDecidesRoot(t *testing.T) {
	score := func(bassNote string) string {
		return fmt.Sprintf(`cicada 2
tempo 100
key a minor
track bass acid { octave = 1 }
track keys poly_keys { octave = 3 }
pattern low { %s . . . }
pattern pad notes { step = 1/4 gate = 100%% [1 3 5 7] - - - }
scene a { bass = low keys = pad }
song { a*2 }
`, bassNote)
	}
	if r := mustRead(t, writeScore(t, score("1")), Options{}); r.Chords[0].Reading == nil || r.Chords[0].Reading.Name != "Am7" {
		t.Errorf("bass on A: %+v", r.Chords[0].Reading)
	}
	r := mustRead(t, writeScore(t, score("3")), Options{})
	if r.Chords[0].Reading == nil || r.Chords[0].Reading.Name != "C6" {
		t.Errorf("bass on C: %+v", r.Chords[0].Reading)
	}
	if r.Harmony[0].Reading == nil || r.Harmony[0].Reading.Name != "C6" {
		t.Errorf("harmony with bass on C: %+v", r.Harmony[0].Reading)
	}
}

func TestNoChordBars(t *testing.T) {
	// A pattern whose chord sounds in bar 1 only: the track's pattern changes in bar 2.
	src := `cicada 2
tempo 100
key a minor
track keys poly_keys { octave = 3 }
track lead acid { octave = 4 }
pattern pad notes { step = 1/4 gate = 100% [1 3 5] - - - }
pattern tune { 1 . 3 . }
scene a { keys = pad lead = tune }
scene b { keys = off lead = tune }
song { a*1 b*2 }
`
	r := mustRead(t, writeScore(t, src), Options{})
	if r.Score.BarsWithoutChord != 2 {
		t.Errorf("bars without chord %d, want 2", r.Score.BarsWithoutChord)
	}
	found := false
	for _, l := range r.Limits {
		if l == fmt.Sprintf(limitNoChordBars, 2, 3) {
			found = true
		}
	}
	if !found {
		t.Errorf("limit missing: %v", r.Limits)
	}
	if len(r.Harmony) != 1 || r.Harmony[0].ToTick != 3840 {
		t.Errorf("harmony %+v", r.Harmony)
	}
}

// TestCorpusChordFacts reads every score and checks each chord fact against the
// notes and the key, and that two runs give identical bytes.
func TestCorpusChordFacts(t *testing.T) {
	scores, chords, segments, named, unnamed := 0, 0, 0, 0, 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		r1, err := ReadProject(score, p, Options{})
		if err != nil {
			continue
		}
		r2, err := ReadProject(score, p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := r1.MarshalIndented()
		b, _ := r2.MarshalIndented()
		if !bytes.Equal(a, b) {
			t.Errorf("%s: two readings differ", rel(path))
		}
		scores++
		tonic := r1.ctx.key.Root
		checkReading := func(label string, pcs []int, rd *ChordReading, scene string) {
			if rd == nil {
				unnamed++
				return
			}
			named++
			tp, ok := templateByQuality(rd.Quality)
			if !ok || tp.set(rd.Root) != musicmath.PCSetOf(pcs...) {
				t.Errorf("%s: %s reads %s but holds %v", rel(path), label, rd.Name, pcs)
			}
			tn, _ := r1.ctx.sceneTonicSet(scene)
			if want := rederiveNumeral(rd.Root, tp.Offsets, tn); rd.Numeral != want {
				t.Errorf("%s: %s numeral %s, want %s", rel(path), label, rd.Numeral, want)
			}
		}
		_ = tonic
		for _, ch := range r1.Chords {
			chords++
			if !reflect.DeepEqual(ch.PCs, musicmath.PCSetOf(ch.Pitches...).Members()) {
				t.Errorf("%s: chord %s/%s step %d pcs %v for pitches %v", rel(path), ch.Track, ch.Pattern, ch.Step, ch.PCs, ch.Pitches)
			}
			// The pitches are the pitches of an event that plays that step.
			found := false
			for _, e := range r1.Events {
				if e.TrackID == ch.Track && e.Pattern == ch.Pattern && e.Step == ch.Step && reflect.DeepEqual(e.Pitches, ch.Pitches) {
					found = true
					checkReading(fmt.Sprintf("chord %s/%s step %d", ch.Track, ch.Pattern, ch.Step), ch.PCs, ch.Reading, e.Scene)
					break
				}
			}
			if !found {
				t.Errorf("%s: chord %s/%s step %d has no event", rel(path), ch.Track, ch.Pattern, ch.Step)
			}
		}
		for _, seg := range r1.Harmony {
			segments++
			var union musicmath.PCSet
			for _, id := range seg.Tracks {
				var latest *Event
				for i := range r1.Events {
					e := &r1.Events[i]
					if e.TrackID == id && r1.ctx.isWrittenChord(*e) && e.Tick <= seg.FromTick {
						latest = e
					}
				}
				if latest != nil && latest.Tick+0 <= seg.FromTick {
					union |= musicmath.PCSetOf(latest.Pitches...)
				}
			}
			if seg.Tracks == nil || union&musicmath.PCSetOf(seg.PCs...) != musicmath.PCSetOf(seg.PCs...) {
				t.Errorf("%s: segment at %d holds %v but its tracks' latest chords hold %v", rel(path), seg.FromTick, seg.PCs, union.Members())
			}
			checkReading(fmt.Sprintf("segment at %d", seg.FromTick), seg.PCs, seg.Reading, seg.Scene)
			if seg.FromTick >= seg.ToTick {
				t.Errorf("%s: empty segment %+v", rel(path), seg)
			}
		}
		for i := 1; i < len(r1.Harmony); i++ {
			if r1.Harmony[i].FromTick < r1.Harmony[i-1].ToTick {
				t.Errorf("%s: segments overlap at %d", rel(path), r1.Harmony[i].FromTick)
			}
		}
		if r1.Score.BarsWithoutChord < 0 || r1.Score.BarsWithoutChord > r1.Score.BarsRead {
			t.Errorf("%s: bars without chord %d of %d", rel(path), r1.Score.BarsWithoutChord, r1.Score.BarsRead)
		}
	}
	t.Logf("%d scores, %d chord entries, %d harmony segments, %d readings named, %d unnamed sets", scores, chords, segments, named, unnamed)
	if scores < 100 {
		t.Errorf("only %d scores read", scores)
	}
}

// rederiveNumeral builds a numeral another way: from the letter of the scale
// degree and an accidental, not from the table of names.
func rederiveNumeral(root int, offsets []int, tonic int) string {
	type degree struct {
		roman string
		flat  int // -1 flat, 0 natural, +1 sharp
	}
	degrees := map[int]degree{0: {"I", 0}, 1: {"II", -1}, 2: {"II", 0}, 3: {"III", -1}, 4: {"III", 0}, 5: {"IV", 0},
		6: {"IV", 1}, 7: {"V", 0}, 8: {"VI", -1}, 9: {"VI", 0}, 10: {"VII", -1}, 11: {"VII", 0}}
	d := degrees[((root-tonic)%12+12)%12]
	has := func(n int) bool {
		for _, o := range offsets {
			if o == n {
				return true
			}
		}
		return false
	}
	roman := d.roman
	minor := has(3) && !has(4)
	if minor {
		roman = strings.ToLower(roman)
	}
	accidental := map[int]string{-1: "b", 0: "", 1: "#"}[d.flat]
	// The suffix is the quality text; find it by matching the offsets.
	for _, tpl := range chordTemplates {
		if reflect.DeepEqual(tpl.Offsets, offsets) {
			suffix := tpl.Quality
			if minor {
				suffix = strings.TrimPrefix(suffix, "m")
			}
			return accidental + roman + suffix
		}
	}
	return "?"
}
