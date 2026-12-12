package scoretheory

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/musicmath"
)

func findProgression(t *testing.T, r *Report, track, from, to string) Progression {
	t.Helper()
	for _, p := range r.Progressions {
		if p.Track == track && p.From.Name == from && p.To.Name == to {
			return p
		}
	}
	t.Fatalf("no progression %s %s to %s in %+v", track, from, to, r.Progressions)
	return Progression{}
}

func findLine(t *testing.T, r *Report, track, pattern string) Line {
	t.Helper()
	for _, l := range r.Lines {
		if l.Track == track && l.Pattern == pattern {
			return l
		}
	}
	t.Fatalf("no line %s/%s in %+v", track, pattern, r.Lines)
	return Line{}
}

// TestDemoProgressions: the numbers for the demo, Am to F and back.
func TestDemoProgressions(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	if len(r.Progressions) != 2 {
		t.Fatalf("progressions = %d, want 2: %+v", len(r.Progressions), r.Progressions)
	}
	af := findProgression(t, r, "keys", "Am", "F")
	if af.WrittenMotion != 11 || af.MinimalMotion != 1 || af.Excess != 10 || af.CommonTones != 2 ||
		af.LargestMotion != 4 || !af.Connected || af.Planing || af.Count != 4 || af.FirstBar != 1 {
		t.Errorf("Am to F = %+v", af)
	}
	if af.Tonnetz == nil || af.Tonnetz.Path != "L" || af.Tonnetz.Distance != 1 {
		t.Errorf("Am to F tonnetz = %+v, want L 1", af.Tonnetz)
	}
	fa := findProgression(t, r, "keys", "F", "Am")
	if fa.WrittenMotion != 11 || fa.MinimalMotion != 1 || fa.Excess != 10 || fa.CommonTones != 2 ||
		fa.LargestMotion != 4 || !fa.Connected || fa.Planing || fa.Count != 3 {
		t.Errorf("F to Am = %+v", fa)
	}
	if fa.Tonnetz == nil || fa.Tonnetz.Path != "L" {
		t.Errorf("F to Am tonnetz = %+v", fa.Tonnetz)
	}
	if af.From.Pattern != "pad" || af.From.Step != 0 || af.To.Step != 2 {
		t.Errorf("Am to F refs = %+v %+v", af.From, af.To)
	}
}

// TestDemoLines: the numbers for tune and low.
func TestDemoLines(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	tune := findLine(t, r, "lead", "tune")
	if tune.Notes != 8 {
		t.Fatalf("tune notes = %d", tune.Notes)
	}
	want := []IntervalCount{{-6, 1}, {-2, 3}, {2, 2}, {3, 1}, {5, 1}}
	if len(tune.Intervals) != len(want) {
		t.Fatalf("intervals = %+v", tune.Intervals)
	}
	for i := range want {
		if tune.Intervals[i] != want[i] {
			t.Errorf("interval %d = %+v, want %+v", i, tune.Intervals[i], want[i])
		}
	}
	if *tune.StepsPermille != 625 || *tune.LeapsPermille != 375 || *tune.RepeatsPermille != 0 ||
		*tune.LargestLeap != 6 || *tune.Leaps != 3 || *tune.LeapsWithoutTurn != 1 ||
		tune.Lowest != 67 || tune.Highest != 76 || tune.Range != 9 || tune.Median != 71 {
		t.Errorf("tune = %+v", tune)
	}
	if tune.QuartileLow != 69 || tune.QuartileHigh != 74 {
		t.Errorf("tune quartiles = %d %d, want 69 74", tune.QuartileLow, tune.QuartileHigh)
	}
	if tune.RootOnDownbeatPermille != nil || tune.Downbeats != nil {
		t.Errorf("a line role has no downbeat fields: %+v", tune)
	}
	low := findLine(t, r, "bass", "low")
	if low.Notes != 6 {
		t.Errorf("low notes = %d", low.Notes)
	}
	if low.Downbeats == nil || *low.Downbeats != 4 || low.RootOnDownbeatPermille == nil || *low.RootOnDownbeatPermille != 1000 {
		t.Errorf("low downbeats = %v root = %v", low.Downbeats, low.RootOnDownbeatPermille)
	}
	if len(r.Lines) != 2 {
		t.Errorf("lines = %d, want 2 (the pad is a chord track)", len(r.Lines))
	}
	var text bytes.Buffer
	r.WriteText(&text)
	for _, want := range []string{
		"progressions\n  keys/pad  Am to F: written motion 11 semitones, least possible 1, 2 common tones, largest move 4, Tonnetz L, 4 times",
		"lead/tune  8 notes: steps 62.5 %, repeats 0 %, leaps 37.5 %, largest leap 6, range 9 semitones (g4 to e5), median b4, 1 leap with no turn",
		"the chord root on 100 % of 4 downbeats",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
}

func TestPlaning(t *testing.T) {
	if !isPlaning([]int{57, 60, 64, 67}, []int{55, 58, 62, 65}) {
		t.Error("[57,60,64,67] to [55,58,62,65] is planing")
	}
	for _, c := range [][2][]int{
		{{57, 60, 64}, {57, 60, 64}},     // no motion
		{{57, 60, 64}, {55, 58, 63}},     // not one amount
		{{57, 60, 64}, {53, 57}},         // sizes differ
		{{}, {}},                         // nothing
		{{60, 64, 67}, {62, 66, 69, 71}}, // sizes differ
	} {
		if isPlaning(c[0], c[1]) {
			t.Errorf("%v to %v is not planing", c[0], c[1])
		}
	}
}

// TestNotConnected: the reggaeton starter's tresillo-stabs have a rest
// between every pair of chords.
func TestNotConnected(t *testing.T) {
	r := mustRead(t, filepath.Join(repoRoot(), "internal/styles/cards/styles/reggaeton/starter.cicada"), Options{})
	n := 0
	for _, p := range r.Progressions {
		if p.From.Pattern != "tresillo-stabs" {
			continue
		}
		n++
		if p.Connected {
			t.Errorf("connected = true for %+v", p)
		}
	}
	if n == 0 {
		t.Fatal("no progression of tresillo-stabs")
	}
}

// TestDoublings: bass and lead hold C2 together for 4 beats; the keys play C3, an octave above, for 4 beats.
func TestDoublings(t *testing.T) {
	path := writeScore(t, `cicada 2
tempo 120
key c major
track bass acid { octave = 2 }
track lead acid { octave = 2 }
track keys acid { octave = 3 }
track quiet acid { octave = 5 }
pattern held { gate = 100% 1 - - - - - - - - - - - - - - - }
pattern high { gate = 100% 1 - - - - - - - - - - - - - - - }
pattern other { gate = 100% 2 - - - - - - - - - - - - - - - }
scene a { bass = held lead = held keys = high quiet = other }
song { a*2 }
`)
	r := mustRead(t, path, Options{})
	got := map[[2]string]Doubling{}
	for _, d := range r.Doublings {
		got[d.Tracks] = d
	}
	bl, ok := got[[2]string{"bass", "lead"}]
	if !ok || bl.Ticks != 2*3840 || bl.OctaveTicks != 0 {
		t.Errorf("bass and lead = %+v (all %+v)", bl, r.Doublings)
	}
	bk := got[[2]string{"bass", "keys"}]
	if bk.Ticks != 0 || bk.OctaveTicks < 4*960 {
		t.Errorf("bass and keys = %+v", bk)
	}
	if _, ok := got[[2]string{"bass", "quiet"}]; ok {
		t.Errorf("quiet plays another note: %+v", got)
	}
}

func TestLineFactsTable(t *testing.T) {
	cases := []struct {
		name    string
		pitches []int
		steps   int
		repeats int
		leaps   int
		noTurn  int
		largest int
		med     int
		qlo     int
		qhi     int
	}{
		// 60 64 62 -> +4 -2 -2: the leap 60 to 64 is followed by -2 (turn); wrap 62 to 60 is -2 (step)
		{"turn after leap", []int{60, 64, 62}, 2, 0, 1, 0, 4, 62, 60, 64},
		// 60 64 67 -> +4 +3 -7: the leap +4 has +3 after it (no turn); +3 has -7 (turn); -7 has +4 (turn)
		{"climb", []int{60, 64, 67}, 0, 0, 3, 1, 7, 64, 60, 67},
		// repeats: 60 60 60 -> 0 0 0
		{"repeats", []int{60, 60, 60}, 0, 3, 0, 0, 0, 60, 60, 60},
		// a repeat after a leap is a turn: 60 67 67 -> +7 0 -7
		{"repeat after leap", []int{60, 67, 67}, 0, 1, 2, 0, 7, 67, 60, 67},
		// two notes: 60 62 -> +2 -2
		{"two notes", []int{60, 62}, 2, 0, 0, 0, 0, 60, 60, 62},
	}
	for _, c := range cases {
		l := lineFacts(c.pitches)
		n := len(c.pitches)
		total := 0
		for _, iv := range l.Intervals {
			total += iv.Count
		}
		if total != n {
			t.Errorf("%s: intervals sum %d, want %d", c.name, total, n)
		}
		steps, repeats, leaps := 1000*c.steps/n, 1000*c.repeats/n, 1000*c.leaps/n
		if *l.StepsPermille != steps || *l.RepeatsPermille != repeats || *l.LeapsPermille != leaps ||
			*l.LeapsWithoutTurn != c.noTurn || *l.LargestLeap != c.largest {
			t.Errorf("%s: %+v steps %d repeats %d leaps %d", c.name, l, steps, repeats, leaps)
		}
		if l.Median != c.med || l.QuartileLow != c.qlo || l.QuartileHigh != c.qhi {
			t.Errorf("%s: median %d quartiles %d %d, want %d %d %d", c.name, l.Median, l.QuartileLow, l.QuartileHigh, c.med, c.qlo, c.qhi)
		}
	}
	one := lineFacts([]int{60})
	if one.StepsPermille != nil || one.Range != 0 || one.Median != 60 || one.QuartileLow != 60 || len(one.Intervals) != 0 {
		t.Errorf("one note = %+v", one)
	}
	if lineFacts(nil).Notes != 0 {
		t.Error("no notes")
	}
}

// TestMotionPairsMatchMotion: the pairing behind largest_motion costs
// exactly what musicmath.Motion says, on random chords of different sizes.
func TestMotionPairsMatchMotion(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 3000; i++ {
		a, b := 1+rng.Intn(5), 1+rng.Intn(5)
		if a == b {
			continue
		}
		u, v := make([]int, a), make([]int, b)
		for j := range u {
			u[j] = 36 + rng.Intn(48)
		}
		for j := range v {
			v[j] = 36 + rng.Intn(48)
		}
		sort.Ints(u)
		sort.Ints(v)
		sum, largest := 0, 0
		covered := [2]map[int]bool{{}, {}}
		for _, pair := range motionPairs(u, v) {
			d := absInt(pair[0] - pair[1])
			sum += d
			largest = max(largest, d)
			_ = covered
		}
		if sum != musicmath.Motion(u, v) {
			t.Fatalf("%v to %v: pairs sum %d, Motion %d", u, v, sum, musicmath.Motion(u, v))
		}
		if largestMotion(u, v) != largest {
			t.Fatalf("largest mismatch")
		}
		// Excess is never negative.
		if min, _ := musicmath.VoiceLeading(u, v); min >= 0 && sum < min {
			t.Fatalf("%v to %v: written %d under minimal %d", u, v, sum, min)
		}
	}
}

func TestDifferentSizes(t *testing.T) {
	// C major triad to a C major seventh: written (60 64 67) to (60 64 67 71).
	u, v := []int{60, 64, 67}, []int{60, 64, 67, 71}
	if m := musicmath.Motion(u, v); m != 4 {
		t.Fatalf("Motion = %d", m)
	}
	if got := largestMotion(u, v); got != 4 {
		t.Errorf("largest = %d, want 4", got)
	}
}

func TestLowIntervalTable(t *testing.T) {
	want := map[int]int{1: 52, 2: 50, 3: 48, 4: 46, 5: 46, 6: 47, 7: 34}
	for k, v := range want {
		if got, ok := lowIntervalLimit(k); !ok || got != v {
			t.Errorf("limit(%d) = %d %v, want %d", k, got, ok, v)
		}
	}
	if _, ok := lowIntervalLimit(8); ok {
		t.Error("8 semitones has no limit")
	}
	if len(lowIntervalLimits) != 7 {
		t.Error("the table holds 1 to 7 only")
	}
	src, err := os.ReadFile("thresholds.go")
	if err != nil || !strings.Contains(string(src), "CONVENTION, not a sourced number") {
		t.Error("the table must carry its CONVENTION label")
	}
}

// TestLowClosePairs: a chord with a minor second low down is found, a wide
// one and a high one are not.
func TestLowClosePairs(t *testing.T) {
	path := writeScore(t, `cicada 2
tempo 120
key c major
track low poly_keys { octave = 2 }
track hi poly_keys { octave = 5 }
pattern cl { step = 1/4 gate = 100% [1 2b] - - - }
pattern ch { step = 1/4 gate = 100% [1 2b] - - - }
scene a { low = cl hi = ch }
song { a }
`)
	r := mustRead(t, path, Options{})
	pairs := lowClosePairs(r, 1)
	if len(pairs) == 0 {
		t.Fatalf("no pair found; events %+v", r.Events)
	}
	for _, p := range pairs {
		if p.LowPitch >= 52 || p.Semitones != 1 || r.Tracks[p.Lower.Track].ID != "low" {
			t.Errorf("pair %+v", p)
		}
	}
}

// corpusReports reads every score that reads, once.
var corpusCache []*Report

func corpus(t *testing.T) []*Report {
	t.Helper()
	if corpusCache != nil {
		return corpusCache
	}
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			continue
		}
		r.Score.Path = path
		corpusCache = append(corpusCache, r)
	}
	return corpusCache
}

// TestCorpusLineInvariants checks, over every score that reads: the interval
// histogram sums to the note count; steps, repeats and leaps add up; each
// range is re-derived from the played events; the largest leap and the
// no-turn count agree with the histogram; progression numbers are ordered.
func TestCorpusLineInvariants(t *testing.T) {
	reports := corpus(t)
	if len(reports) < 200 {
		t.Fatalf("only %d scores read", len(reports))
	}
	lines, progressions, doublings := 0, 0, 0
	for _, r := range reports {
		name := rel(r.Score.Path)
		for _, l := range r.Lines {
			lines++
			// Re-derive the notes from the events: the earliest event of each step.
			first := map[int]Event{}
			for _, e := range r.Events {
				if e.TrackID != l.Track || e.Pattern != l.Pattern || e.Drum || e.Chord || !e.Named || e.Step < 0 || e.Origin != "" || len(e.Pitches) != 1 {
					continue
				}
				if _, ok := first[e.Step]; !ok {
					first[e.Step] = e
				}
			}
			if len(first) != l.Notes {
				t.Errorf("%s %s/%s: notes %d, events give %d", name, l.Track, l.Pattern, l.Notes, len(first))
				continue
			}
			lo, hi := 1000, -1
			for _, e := range first {
				lo, hi = min(lo, e.Pitches[0]), max(hi, e.Pitches[0])
			}
			if l.Lowest != lo || l.Highest != hi || l.Range != hi-lo {
				t.Errorf("%s %s/%s: range %d..%d (%d), events give %d..%d", name, l.Track, l.Pattern, l.Lowest, l.Highest, l.Range, lo, hi)
			}
			if l.Notes < 2 {
				if l.StepsPermille != nil || len(l.Intervals) != 0 {
					t.Errorf("%s %s/%s: one note has interval fields", name, l.Track, l.Pattern)
				}
				continue
			}
			total, steps, repeats, leaps := 0, 0, 0, 0
			for _, iv := range l.Intervals {
				total += iv.Count
				switch s := absInt(iv.Semitones); {
				case s == 0:
					repeats += iv.Count
				case s <= 2:
					steps += iv.Count
				default:
					leaps += iv.Count
				}
			}
			if total != l.Notes || steps+repeats+leaps != l.Notes {
				t.Errorf("%s %s/%s: histogram %d, steps+repeats+leaps %d, notes %d", name, l.Track, l.Pattern, total, steps+repeats+leaps, l.Notes)
			}
			if *l.StepsPermille != 1000*steps/l.Notes || *l.RepeatsPermille != 1000*repeats/l.Notes || *l.LeapsPermille != 1000*leaps/l.Notes || *l.Leaps != leaps {
				t.Errorf("%s %s/%s: permille fields disagree with the histogram", name, l.Track, l.Pattern)
			}
			if *l.LeapsWithoutTurn > *l.Leaps || (*l.Leaps == 0) != (*l.LargestLeap == 0) {
				t.Errorf("%s %s/%s: leaps %d, no-turn %d, largest %d", name, l.Track, l.Pattern, *l.Leaps, *l.LeapsWithoutTurn, *l.LargestLeap)
			}
			if l.Median < l.Lowest || l.Median > l.Highest || l.QuartileLow > l.Median || l.QuartileHigh < l.Median {
				t.Errorf("%s %s/%s: order of median and quartiles", name, l.Track, l.Pattern)
			}
		}
		for _, p := range r.Progressions {
			progressions++
			if p.MinimalMotion >= 0 && (p.Excess != p.WrittenMotion-p.MinimalMotion || p.Excess < 0) {
				t.Errorf("%s %s %s to %s: written %d minimal %d excess %d", name, p.Track, p.From.Name, p.To.Name, p.WrittenMotion, p.MinimalMotion, p.Excess)
			}
			if p.LargestMotion > p.WrittenMotion || p.Count < 1 || p.Voices == nil {
				t.Errorf("%s %s: largest %d written %d count %d", name, p.Track, p.LargestMotion, p.WrittenMotion, p.Count)
			}
			if p.Planing && p.WrittenMotion == 0 {
				t.Errorf("%s %s: planing with no motion", name, p.Track)
			}
		}
		for _, d := range r.Doublings {
			doublings++
			if d.Ticks < 0 || d.OctaveTicks < 0 || d.Tracks[0] == d.Tracks[1] {
				t.Errorf("%s: doubling %+v", name, d)
			}
		}
	}
	t.Logf("%d scores: %d lines, %d progressions, %d doublings", len(reports), lines, progressions, doublings)
}

// TestCorpusMotionIsDeterministic: two reads give the same progression, line
// and doubling bytes, and the text report.
func TestCorpusMotionIsDeterministic(t *testing.T) {
	for i, path := range walkScores(t) {
		if i%3 != 0 {
			continue
		}
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		var out [2]string
		for k := range out {
			r, err := ReadProject(score, p, Options{})
			if err != nil {
				break
			}
			data, _ := marshalIndented(struct {
				P []Progression
				L []Line
				D []Doubling
			}{r.Progressions, r.Lines, r.Doublings})
			var text bytes.Buffer
			r.WriteText(&text)
			out[k] = string(data) + text.String()
		}
		if out[0] != out[1] {
			t.Errorf("%s: two reads differ", rel(path))
		}
	}
}
