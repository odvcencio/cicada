package scoretheory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/project"
)

// rhythmOf finds the entry of one pattern and lane in a report.
func rhythmOf(t testing.TB, r *Report, pattern, lane string) Rhythm {
	t.Helper()
	for _, x := range r.Rhythms {
		if x.Pattern == pattern && x.Lane == lane {
			return x
		}
	}
	t.Fatalf("no rhythm for %s/%s in %d entries", pattern, lane, len(r.Rhythms))
	return Rhythm{}
}

func wantEuclid(t testing.TB, label string, got EuclidFact, want EuclidFact) {
	t.Helper()
	if got != want {
		t.Errorf("%s: euclid = %+v, want %+v", label, got, want)
	}
}

func intp(x *int) int {
	if x == nil {
		return -1
	}
	return *x
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestDemoRhythms holds the four rows of the demo to their numbers.
func TestDemoRhythms(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})

	bd := rhythmOf(t, r, "beat", "bd")
	if bd.Class != "pulse" || bd.PeriodSteps != 4 || bd.Row != "x...x...x...x..." || bd.Repeats != 4 {
		t.Errorf("bd = %+v", bd)
	}
	wantEuclid(t, "bd", bd.Euclid, EuclidFact{K: 4, N: 16, Is: true})
	if bd.Syncopation != 0 || intp(bd.EvennessPermille) != 1000 || intp(bd.BalancePermille) != 1000 {
		t.Errorf("bd syncopation %d, evenness %d, balance %d", bd.Syncopation, intp(bd.EvennessPermille), intp(bd.BalancePermille))
	}
	if !bd.Home {
		t.Errorf("bd of the only pattern of kit is home")
	}

	sd := rhythmOf(t, r, "beat", "sd")
	if sd.Class != "pulse" || sd.PeriodSteps != 8 || intp(sd.Offset) != 4 {
		t.Errorf("sd = %+v", sd)
	}
	wantEuclid(t, "sd", sd.Euclid, EuclidFact{K: 2, N: 16, Is: true, Rotation: 4})
	if sd.Syncopation != 3 || intp(sd.SyncopationKit) != 0 {
		t.Errorf("sd syncopation %d, kit %d; want 3 and 0", sd.Syncopation, intp(sd.SyncopationKit))
	}

	rs := rhythmOf(t, r, "son", "rs")
	if rs.Class != "timeline" || rs.Timeline == nil || rs.Timeline.ID != "son-clave-3-2" || rs.Timeline.Rotation != 0 {
		t.Errorf("rs = %+v", rs)
	}
	wantEuclid(t, "rs", rs.Euclid, EuclidFact{K: 5, N: 16, Is: false, Distance: 1})
	if !sameInts(rs.IOI, []int{3, 3, 4, 2, 4}) || rs.DensityPermille != 312 || intp(rs.EvennessPermille) != 987 || intp(rs.BalancePermille) != 984 {
		t.Errorf("rs ioi %v density %d evenness %d balance %d", rs.IOI, rs.DensityPermille, intp(rs.EvennessPermille), intp(rs.BalancePermille))
	}
	if rs.Deep || rs.Oddity == nil || !*rs.Oddity || rs.Syncopation != 4 || rs.SyncopationBars != 1 {
		t.Errorf("rs deep %v oddity %v syncopation %d bars %d", rs.Deep, rs.Oddity, rs.Syncopation, rs.SyncopationBars)
	}

	low := rhythmOf(t, r, "low", "")
	if low.PeriodSteps != 8 || low.Cell != "x..x..x." || low.Class != "timeline" || low.Timeline.ID != "tresillo" || low.Timeline.Rotation != 0 {
		t.Errorf("low = %+v", low)
	}
	wantEuclid(t, "low", low.Euclid, EuclidFact{K: 6, N: 16, Is: true, Rotation: 3})
	if low.CellEuclid == nil {
		t.Fatalf("low has no cell_euclid")
	}
	wantEuclid(t, "low cell", *low.CellEuclid, EuclidFact{K: 3, N: 8, Is: true})
	if low.Syncopation != 4 || low.SyncopationKit != nil {
		t.Errorf("low syncopation %d, kit %v", low.Syncopation, low.SyncopationKit)
	}
}

// TestDemoRhythmText holds the demo's text lines to the transcript. The
// source reference is the table's, not a short key.
func TestDemoRhythmText(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	var out strings.Builder
	r.WriteText(&out)
	text := out.String()
	for _, want := range []string{
		"kit/beat   bd  x...x...x...x...  E(4,16); a hit every 4 steps; syncopation 0\n",
		"kit/beat   sd  ....x.......x...  E(2,16) delayed 4; a hit every 8 steps from step 5; syncopation 3 alone, 0 with the kit\n",
		"clave/son  rs  x..x..x...x.x...  son clave 3-2 [sourced: Toussaint 2005, Euclidean rhythms]; not Euclidean, 1 step from E(5,16); syncopation 4\n",
		"bass/low       x..x..x.x..x..x.  tresillo twice [sourced: Toussaint 2005, Euclidean rhythms]; syncopation 4\n",
	} {
		if !strings.Contains(text, "  "+want) {
			t.Errorf("the text lacks %q in\n%s", want, text)
		}
	}
	// Only the lanes the score wrote have a row: bd and sd of beat, rs of son.
	for _, x := range r.Rhythms {
		if x.Pattern == "beat" && x.Lane != "bd" && x.Lane != "sd" || x.Pattern == "son" && x.Lane != "rs" {
			t.Errorf("a lane the score did not write has a row: %s/%s", x.Pattern, x.Lane)
		}
	}
}

// TestTresilloFourier holds the tresillo to hand-worked numbers.
func TestTresilloFourier(t *testing.T) {
	balance, evenness, ok := balanceEvenness(8, []int{0, 3, 6})
	if !ok || evenness != 977 || balance != 862 {
		t.Errorf("tresillo: evenness %d, balance %d; want 977 and 862", evenness, balance)
	}
	if _, _, ok := balanceEvenness(16, nil); ok {
		t.Errorf("a row with no onset has no balance")
	}
}

// fourierGolden is the table that must come out the same on amd64 and arm64:
// the 37 rows of the built-in timelines and three more.
var fourierGolden = []struct {
	row               string
	balance, evenness int
}{
	{"x.x.x.x.x", 894, 980},
	{"x.x.x.x..", 867, 981},
	{"x.x.x.xx.xx.", 896, 983},
	{"x.xx.x.xx.x.", 962, 988},
	{"x.xx.x.x.xx.", 962, 988},
	{"x.x.xx.x.x.x", 962, 988},
	{"xx.x.xx.x.x.", 962, 988},
	{"x.xxxxxx", 858, 975},
	{"x..x..x...x..x..", 930, 993},
	{"x.xx.xx.", 918, 975},
	{"x.xx", 667, 910},
	{"...x..x.", 618, 923},
	{"x..x..x...x...x.", 859, 975},
	{"x..xx.x.", 809, 943},
	{"x.x..", 691, 951},
	{"x.xx.xx", 911, 968},
	{"x.x.x..", 816, 970},
	{"x.x..x.x.x..", 947, 989},
	{"..x.x...x..x...x", 906, 981},
	{"x..x...x..x.x...", 906, 981},
	{"x.x..x.x.x..x.x.", 972, 993},
	{"x.x.xx.x.x.x.xx.", 978, 993},
	{"x..x.x.x..x.x.x.", 972, 993},
	{"x...x.x...x.x...", 918, 975},
	{"x.x.x.x.xx.x", 896, 983},
	{"x.x.x..x.x..", 947, 989},
	{"..x.x...x..x..x.", 984, 987},
	{"x..x..x...x.x...", 984, 987},
	{"xxx.x.x.x.x.", 858, 972},
	{"x..x..x...xx....", 918, 957},
	{"x..x..xx..x.x..x", 989, 981},
	{"x.x.x.xx.x.x", 962, 988},
	{"x.xx.xx.x.x.", 896, 983},
	{"x..x..x.", 862, 977},
	{"x.........x.....", 618, 923},
	{"x..x.x..x.x.", 947, 989},
	{"x.x.xx.x.xx.", 962, 988},
	{"x...x...x...x...", 1000, 1000},
	{"x...............", 0, 1000},
	{"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", 1000, 1000},
}

// TestFourierSameOnEveryPlatform checks 40 rows against a golden table (the CI
// matrix runs it on amd64 and arm64: the tables are whole numbers from the
// deterministic sine and cosine) and, apart from that, against the plain
// definition worked with the standard library's real numbers, to one permille.
func TestFourierSameOnEveryPlatform(t *testing.T) {
	if len(fourierGolden) != 40 {
		t.Fatalf("the golden table has %d rows, want 40", len(fourierGolden))
	}
	for _, g := range fourierGolden {
		row, err := musicmath.ParseRow(g.row)
		if err != nil {
			t.Fatal(err)
		}
		balance, evenness, ok := balanceEvenness(row.N, row.Onsets())
		if !ok || balance != g.balance || evenness != g.evenness {
			t.Errorf("%s: balance %d evenness %d, golden %d %d", g.row, balance, evenness, g.balance, g.evenness)
		}
		wb, we := floatBalanceEvenness(row)
		if math.Abs(wb-float64(balance)) > 1.001 || math.Abs(we-float64(evenness)) > 1.001 {
			t.Errorf("%s: whole-number balance %d evenness %d, plain definition %.3f %.3f", g.row, balance, evenness, wb, we)
		}
	}
}

// floatBalanceEvenness is the definition of balance and evenness (Milne, Bulger and Herff 2017), in permille.
func floatBalanceEvenness(r musicmath.Rhythm) (balance, evenness float64) {
	on := r.Onsets()
	k, n := float64(len(on)), float64(r.N)
	var bx, by, ex, ey float64
	for j, p := range on {
		a := 2 * math.Pi * float64(p) / n
		bx += math.Cos(a)
		by += math.Sin(a)
		e := a - 2*math.Pi*float64(j)/k
		ex += math.Cos(e)
		ey += math.Sin(e)
	}
	return 1000 * (1 - math.Hypot(bx, by)/k), 1000 * math.Hypot(ex, ey) / k
}

// TestFourierLargeRows runs rows of up to 64 onsets, where the sums pass the
// range of a 64-bit square.
func TestFourierLargeRows(t *testing.T) {
	for _, row := range []string{
		strings.Repeat("x", 64),
		strings.Repeat("x.", 32),
		strings.Repeat("x...", 16),
		strings.Repeat("x", 63) + ".",
		"x" + strings.Repeat(".", 63),
	} {
		r, _ := musicmath.ParseRow(row)
		balance, evenness, ok := balanceEvenness(r.N, r.Onsets())
		wb, we := floatBalanceEvenness(r)
		if !ok || math.Abs(wb-float64(balance)) > 1.001 || math.Abs(we-float64(evenness)) > 1.001 || balance < 0 || evenness > 1000 {
			t.Errorf("%s: %d %d against %.3f %.3f", row, balance, evenness, wb, we)
		}
	}
}

// TestNearestCell: a free row is nearest to a pulse, a timeline or a Euclidean
// cell, and the report says which steps differ.
func TestNearestCell(t *testing.T) {
	row, _ := musicmath.ParseRow("x.......x.....x.")
	n := nearestCell(row, row.Period())
	if n == nil || n.Class != "pulse" || n.Cell != "x......." || !sameInts(n.Extra, []int{14}) || len(n.Missing) != 0 || n.Distance != 1 {
		t.Errorf("nearest = %+v", n)
	}
	// One step from the tresillo, written twice: the timeline is nearest, and
	// the step that differs is the one the row has and the tresillo lacks.
	row, _ = musicmath.ParseRow("x..x..xxx..x..x.")
	if n = nearestCell(row, row.Period()); n == nil || n.Distance != 1 || !sameInts(n.Extra, []int{7}) {
		t.Errorf("nearest of a row one step from tresillo twice = %+v", n)
	}
	// The distance is always the number of extra plus missing steps.
	for _, s := range []string{"xx..x.x...x..x.x", "x.x.xx.x.xx.x..", "xxx.", "x..x.x.x", "x.xxx..x.x.xx.xxx...x.x.x.x..x.."} {
		row, _ := musicmath.ParseRow(s)
		n := nearestCell(row, row.Period())
		if n == nil || n.Distance != len(n.Extra)+len(n.Missing) {
			t.Errorf("%s: nearest = %+v", s, n)
		}
	}
}

// TestNearestTieBreak: of the cells that are equally near, fewer extra steps
// win, then a pulse before a timeline before a Euclidean cell.
func TestNearestTieBreak(t *testing.T) {
	// x.x.x... is 1 step from the pulse x. (it lacks step 6) and 1 step from
	// x.x.x.x. no matter how it is read; the pulse of period 2 is the only
	// cell at distance 1 and has no extra step.
	row, _ := musicmath.ParseRow("x.x.x...")
	n := nearestCell(row, 8)
	if n == nil || n.Distance != 1 || n.Class != "pulse" || n.Cell != "x." || !sameInts(n.Missing, []int{6}) || len(n.Extra) != 0 {
		t.Errorf("nearest = %+v", n)
	}
}

// crossScore writes a score with two drum tracks that play patterns pa and pb
// in one scene.
func crossScore(a, b string) string {
	return "cicada 2\ntempo 100\nkey a minor\ntrack one drums {}\ntrack two drums {}\n" + a + "\n" + b +
		"\nscene s { one = pa two = pb }\nsong { s*4 }\n"
}

// TestCrossRhythm: 3 against 2 (two patterns with different steps), 4 against
// 3, and two 12-step rows.
func TestCrossRhythm(t *testing.T) {
	cases := []struct {
		name, a, b, ratio string
		cycle             int64
	}{
		{"3 against 2", "pattern pa drums { step = 1/4 bd: x.. }", "pattern pb drums { step = 1/8 sd: x... }", "3:2", 5760},
		{"4 against 3", "pattern pa drums { bd: x..x..x..x.. }", "pattern pb drums { sd: x...x...x... }", "4:3", 2880},
		{"two 12-step rows", "pattern pa drums { bd: x..x..x..x.. }", "pattern pb drums { sd: x.x.x.x.x.x. }", "3:2", 2880},
		// 2:1 is no cross-rhythm.
		{"2 against 1", "pattern pa drums { bd: x...x...x...x... }", "pattern pb drums { sd: x.......x....... }", "", 0},
	}
	for _, c := range cases {
		r := mustRead(t, writeScore(t, crossScore(c.a, c.b)), Options{})
		if c.ratio == "" {
			if len(r.CrossRhythms) != 0 {
				t.Errorf("%s: cross_rhythms = %+v", c.name, r.CrossRhythms)
			}
			continue
		}
		if len(r.CrossRhythms) != 1 {
			t.Errorf("%s: cross_rhythms = %+v", c.name, r.CrossRhythms)
			continue
		}
		x := r.CrossRhythms[0]
		if x.Ratio != c.ratio || x.CycleTicks != c.cycle || x.Scene != "s" {
			t.Errorf("%s: %+v, want ratio %s cycle %d", c.name, x, c.ratio, c.cycle)
		}
	}
}

// TestCrossRhythmText prints a cross-rhythm with its cycle in bars; the row
// with more hits comes first.
func TestCrossRhythmText(t *testing.T) {
	r := mustRead(t, writeScore(t, crossScore("pattern pa drums { step = 1/4 bd: x.. }", "pattern pb drums { step = 1/8 sd: x... }")), Options{})
	var out strings.Builder
	r.WriteText(&out)
	if !strings.Contains(out.String(), "cross-rhythm in scene s: two/pb sd against one/pa bd, 3:2; they meet again after 1.5 bars\n") {
		t.Errorf("the text has no cross-rhythm line:\n%s", out.String())
	}
}

// TestPolymetre: a 12-step bell against a 16-step kick realigns after 3 bars.
func TestPolymetre(t *testing.T) {
	score := crossScore("pattern pa drums { bd: x...x...x...x... }", "pattern pb drums { cb: x.x.xx.x.x.x }")
	r := mustRead(t, writeScore(t, score), Options{})
	if len(r.Polymetre) != 1 {
		t.Fatalf("polymetre = %+v", r.Polymetre)
	}
	x := r.Polymetre[0]
	if x.RealignBars != 3 || x.SceneBars != 4 || x.Scene != "s" || x.A.Pattern != "pa" || x.B.Pattern != "pb" {
		t.Errorf("polymetre = %+v", x)
	}
	if len(r.CrossRhythms) != 0 {
		t.Errorf("a bell is no pulse: cross_rhythms = %+v", r.CrossRhythms)
	}
	var out strings.Builder
	r.WriteText(&out)
	if !strings.Contains(out.String(), "polymetre in scene s: one/pa against two/pb; they meet again after 3 bars, and the scene runs 4 bars\n") {
		t.Errorf("the text has no polymetre line:\n%s", out.String())
	}
	// Lengths that divide one another are no polymetre.
	r = mustRead(t, writeScore(t, crossScore("pattern pa drums { bd: x...x...x...x... }", "pattern pb drums { sd: x...x... }")), Options{})
	if len(r.Polymetre) != 0 {
		t.Errorf("8 against 16 steps: polymetre = %+v", r.Polymetre)
	}
}

func starterPath(style string) string {
	return filepath.Join(repoRoot(), "internal", "styles", "cards", "styles", style, "starter.cicada")
}

// TestReggaetonStarter: the dembow kick is E(4,16); the snare is the dembow
// snare timeline; the stabs are the tresillo.
func TestReggaetonStarter(t *testing.T) {
	r := mustRead(t, starterPath("reggaeton"), Options{})
	bd := rhythmOf(t, r, "dembow", "bd")
	wantEuclid(t, "dembow bd", bd.Euclid, EuclidFact{K: 4, N: 16, Is: true})
	sd := rhythmOf(t, r, "dembow", "sd")
	if sd.Class != "timeline" || sd.Timeline == nil || sd.Timeline.ID != "dembow-snare" || sd.Timeline.Rotation != 0 || sd.Timeline.Source != "derived" {
		t.Errorf("dembow sd = %+v", sd)
	}
	stabs := rhythmOf(t, r, "tresillo-stabs", "")
	if stabs.Class != "timeline" || stabs.Timeline == nil || stabs.Timeline.ID != "tresillo" || stabs.Timeline.Rotation != 0 {
		t.Errorf("tresillo-stabs = %+v", stabs)
	}
}

// TestDeepHouseBass: the root line is the tresillo delayed 2.
func TestDeepHouseBass(t *testing.T) {
	r := mustRead(t, starterPath("deep-house"), Options{})
	root := rhythmOf(t, r, "root", "")
	if root.Cell != "x.x..x.." || root.Class != "timeline" || root.Timeline.ID != "tresillo" || root.Timeline.Rotation != 2 {
		t.Errorf("root = %+v", root)
	}
	if root.CellEuclid == nil {
		t.Fatalf("no cell_euclid")
	}
	wantEuclid(t, "root cell", *root.CellEuclid, EuclidFact{K: 3, N: 8, Is: true, Rotation: 2})
	bd := rhythmOf(t, r, "beat", "bd")
	wantEuclid(t, "deep-house kick", bd.Euclid, EuclidFact{K: 4, N: 16, Is: true})
}

// TestTiesChanceRatchetsGhosts: the rule for what an onset is, and the counts.
func TestTiesChanceRatchetsGhosts(t *testing.T) {
	score := `cicada 2
tempo 100
key a minor
track kit drums {}
track lead acid { octave = 4 }
pattern beat drums {
  bd: x... x?50... x*3... x3...
  sd: .... X... .... X...
}
pattern tune { 1 - . 3 . 5 5 - 1 . . . 3~ 5 . . }
scene a { kit = beat lead = tune }
song { a*2 }
`
	r := mustRead(t, writeScore(t, score), Options{})
	bd := rhythmOf(t, r, "beat", "bd")
	if bd.Row != "x...x...x...x..." || bd.ChanceHits != 1 || bd.RatchetHits != 1 || bd.GhostHits != 1 {
		t.Errorf("bd = %s chance %d ratchet %d ghost %d", bd.Row, bd.ChanceHits, bd.RatchetHits, bd.GhostHits)
	}
	// A tied step is not an onset (steps 1 and 7); a slid step is.
	if tune := rhythmOf(t, r, "tune", ""); tune.Row != "x..x.xx.x...xx.." {
		t.Errorf("tune row %s", tune.Row)
	}
}

// TestMIDIEffectPatternHasNoWrittenRhythm: a pattern whose notes arp, chord or
// strum make has no entry; scale_lock alone keeps its entry.
func TestMIDIEffectPatternHasNoWrittenRhythm(t *testing.T) {
	r := mustRead(t, filepath.Join(repoRoot(), "examples", "midi-fx.cicada"), Options{})
	seen := map[string]bool{}
	for _, x := range r.Rhythms {
		seen[x.Pattern] = true
	}
	generated, kept := 0, 0
	for _, e := range r.Events {
		if strings.HasPrefix(e.Origin, "generated by") {
			generated++
			if seen[e.Pattern] && !strings.Contains(e.Origin, "scale_lock") {
				t.Errorf("pattern %s is made by %s and still has a written rhythm", e.Pattern, e.Origin)
			}
			if seen[e.Pattern] {
				kept++
			}
		}
	}
	if generated == 0 {
		t.Fatalf("the example makes no generated events")
	}
	t.Logf("generated events %d, of patterns with scale_lock alone %d", generated, kept)
}

// rhythmCorpus reads every score under examples and every starter once.
func rhythmCorpus(t *testing.T, each func(path string, p *project.Project, r *Report)) int {
	t.Helper()
	read := 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		read++
		each(path, p, r)
	}
	return read
}

func countSteps(steps []*project.Step, n int) []int {
	out := []int{}
	for i := 0; i < n && i < len(steps); i++ {
		if steps[i] != nil && !steps[i].Tie {
			out = append(out, i)
		}
	}
	return out
}

// TestRhythmCorpus runs the section over every example and starter and holds
// every entry to the invariants of its definition.
func TestRhythmCorpus(t *testing.T) {
	classes := map[string]int{}
	entries, crosses, polys := 0, 0, 0
	read := rhythmCorpus(t, func(path string, p *project.Project, r *Report) {
		rel, _ := filepath.Rel(repoRoot(), path)
		patterns := map[string]*project.Pattern{}
		for i := range p.Patterns {
			patterns[p.Patterns[i].ID] = &p.Patterns[i]
		}
		for _, x := range r.Rhythms {
			entries++
			classes[x.Class]++
			label := rel + " " + x.Track + "/" + x.Pattern + "/" + x.Lane
			proj := patterns[x.Pattern]
			if proj == nil || proj.Performance != nil {
				t.Errorf("%s: no pattern, or a performance pattern", label)
				continue
			}
			// The onset count equals the onset steps of the pattern's data.
			var want []int
			if x.Lane != "" {
				want = countSteps(proj.Lanes[x.Lane], int(proj.Steps))
			} else {
				want = countSteps(proj.Data, int(proj.Steps))
			}
			if !sameInts(x.Onsets, want) {
				t.Errorf("%s: onsets %v, the data has %v", label, x.Onsets, want)
			}
			row, err := musicmath.ParseRow(x.Row)
			if err != nil || row.N != x.Steps || row.K() != len(x.Onsets) || !sameInts(row.Onsets(), x.Onsets) {
				t.Errorf("%s: row %q does not hold the onsets", label, x.Row)
				continue
			}
			if x.Steps != int(proj.Steps) || x.Repeats*x.PeriodSteps != x.Steps || row.Cell().String() != x.Cell {
				t.Errorf("%s: steps %d period %d repeats %d cell %s", label, x.Steps, x.PeriodSteps, x.Repeats, x.Cell)
			}
			if x.DensityPermille != 1000*len(x.Onsets)/x.Steps {
				t.Errorf("%s: density %d", label, x.DensityPermille)
			}
			// Every Euclidean claim is re-checked by IsEuclidean.
			ok, rot := row.IsEuclidean()
			if x.Euclid.Is != ok || x.Euclid.K != row.K() || x.Euclid.N != row.N {
				t.Errorf("%s: euclid %+v, IsEuclidean %v", label, x.Euclid, ok)
			}
			if ok && (x.Euclid.Rotation != rot || x.Euclid.Distance != 0 || musicmath.Euclid(row.K(), row.N).Rotate(x.Euclid.Rotation) != row) {
				t.Errorf("%s: euclid rotation %d is wrong", label, x.Euclid.Rotation)
			}
			if !ok {
				if d, r2 := row.EuclidDistance(); d != x.Euclid.Distance || r2 != x.Euclid.Rotation || d < 1 {
					t.Errorf("%s: euclid distance %d rotation %d, want %d %d", label, x.Euclid.Distance, x.Euclid.Rotation, d, r2)
				}
			}
			if (x.CellEuclid != nil) != (x.Repeats > 1) {
				t.Errorf("%s: cell_euclid present %v with %d repeats", label, x.CellEuclid != nil, x.Repeats)
			} else if x.CellEuclid != nil {
				cell := row.Cell()
				if cok, _ := cell.IsEuclidean(); cok != x.CellEuclid.Is || x.CellEuclid.K != cell.K() || x.CellEuclid.N != cell.N {
					t.Errorf("%s: cell_euclid %+v", label, *x.CellEuclid)
				}
			}
			// Every named match is re-checked by necklace equality.
			if x.Class == "timeline" {
				tl, found := musicmath.TimelineByID(x.Timeline.ID)
				cell := row.Cell()
				if !found || tl.Rhythm().Necklace() != cell.Necklace() || tl.Rhythm().Rotate(x.Timeline.Rotation) != cell {
					t.Errorf("%s: timeline %+v does not match cell %s", label, x.Timeline, x.Cell)
				}
				if tl.Basis == musicmath.BasisDerived && x.Timeline.Rotation != 0 {
					t.Errorf("%s: a derived timeline matched at rotation %d", label, x.Timeline.Rotation)
				}
				if x.Timeline.Source != tl.Basis || x.Timeline.SourceRef != tl.SourceRef {
					t.Errorf("%s: source %+v", label, x.Timeline)
				}
			} else if x.Timeline != nil {
				t.Errorf("%s: class %s holds a timeline", label, x.Class)
			}
			switch x.Class {
			case "silent":
				if len(x.Onsets) != 0 || x.EvennessPermille != nil {
					t.Errorf("%s: silent with onsets", label)
				}
			case "pulse":
				if row.Cell().K() != 1 || x.Offset == nil || *x.Offset != row.Cell().Onsets()[0] {
					t.Errorf("%s: pulse with cell %s", label, x.Cell)
				}
			case "euclidean":
				if !x.Euclid.Is {
					t.Errorf("%s: euclidean class on a row that is not", label)
				}
			case "timeline":
			case "free":
				n := x.Nearest
				if n == nil || n.Distance != len(n.Extra)+len(n.Missing) || n.Distance < 1 {
					t.Errorf("%s: free row with nearest %+v", label, n)
				}
				if _, _, found := musicmath.MatchTimeline(row.Cell()); found || x.Euclid.Is {
					t.Errorf("%s: free row that a timeline or E(k,n) names", label)
				}
			default:
				t.Errorf("%s: class %q", label, x.Class)
			}
			if x.Class != "free" && x.Nearest != nil {
				t.Errorf("%s: nearest on class %s", label, x.Class)
			}
			if (x.Class == "silent") != (len(x.Onsets) == 0) {
				t.Errorf("%s: class %s with %d onsets", label, x.Class, len(x.Onsets))
			}
			total := 0
			for _, d := range x.PairDistances {
				total += d.Count
			}
			if k := len(x.Onsets); total != k*(k-1)/2 {
				t.Errorf("%s: pair distances hold %d pairs of %d onsets", label, total, k)
			}
			if x.Deep != row.Deep() || x.Syncopation < 0 {
				t.Errorf("%s: deep %v syncopation %d", label, x.Deep, x.Syncopation)
			}
			if (x.Lane != "") != (x.SyncopationKit != nil) {
				t.Errorf("%s: syncopation_kit %v", label, x.SyncopationKit)
			}
			if x.Home && x.Lane == "" {
				t.Errorf("%s: a pitched pattern is home", label)
			}
			if x.EvennessPermille != nil && (*x.EvennessPermille < 0 || *x.EvennessPermille > 1000 || *x.BalancePermille < 0 || *x.BalancePermille > 1000) {
				t.Errorf("%s: evenness %d balance %d", label, *x.EvennessPermille, *x.BalancePermille)
			}
			if x.ChanceHits > len(x.Onsets) || x.RatchetHits > len(x.Onsets) || x.GhostHits > len(x.Onsets) {
				t.Errorf("%s: counts %d %d %d of %d onsets", label, x.ChanceHits, x.RatchetHits, x.GhostHits, len(x.Onsets))
			}
		}
		for _, x := range r.CrossRhythms {
			crosses++
			var a, b int
			if _, err := fmt.Sscanf(x.Ratio, "%d:%d", &a, &b); err != nil || b < 2 || a <= b || musicmath.GCD(a, b) != 1 || x.CycleTicks <= 0 {
				t.Errorf("%s: cross-rhythm %+v", rel, x)
			}
		}
		for _, x := range r.Polymetre {
			polys++
			if x.RealignBars < 2 || x.SceneBars < 1 {
				t.Errorf("%s: polymetre %+v", rel, x)
			}
		}
	})
	t.Logf("%d scores read, %d entries (%v), %d cross-rhythms, %d polymetres", read, entries, classes, crosses, polys)
	if read < 200 || entries == 0 {
		t.Errorf("the corpus read %d scores and %d entries", read, entries)
	}
}

// TestRhythmDeterministic reads every score twice and compares the rhythm
// parts of the document, and the text, byte for byte: no map order reaches
// the output.
func TestRhythmDeterministic(t *testing.T) {
	render := func(r *Report) []byte {
		var buf bytes.Buffer
		doc := struct {
			R []Rhythm
			C []CrossRhythm
			P []Polymetre
			L []string
		}{r.Rhythms, r.CrossRhythms, r.Polymetre, r.Limits}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(data)
		var text strings.Builder
		r.WriteText(&text)
		buf.WriteString(text.String())
		return buf.Bytes()
	}
	var first [][]byte
	rhythmCorpus(t, func(path string, p *project.Project, r *Report) { first = append(first, render(r)) })
	i := 0
	rhythmCorpus(t, func(path string, p *project.Project, r *Report) {
		if !bytes.Equal(first[i], render(r)) {
			t.Errorf("%s: two reads differ", path)
		}
		i++
	})
}

// TestRhythmJSONLists: every list of a rhythm entry is a list, never null.
func TestRhythmJSONLists(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	data, err := json.Marshal(r.Rhythms)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"onsets":null`, `"ioi":null`, `"pair_distances":null`} {
		if strings.Contains(string(data), bad) {
			t.Errorf("the rhythms hold %s", bad)
		}
	}
}

// TestSyncopationNotMeasured: a step that does not divide the bar gives no
// syncopation and a limit that says so (a triplet grid in 7/8).
func TestSyncopationNotMeasured(t *testing.T) {
	score := `cicada 2
tempo 100
key a minor
meter 7/8
track kit drums {}
pattern trip drums { step = 1/12 bd: x..x..x..x.. }
scene a { kit = trip }
song { a*2 }
`
	r := mustRead(t, writeScore(t, score), Options{})
	x := rhythmOf(t, r, "trip", "bd")
	if x.Syncopation != 0 || x.SyncopationBars != 0 || x.StepTicks != 320 {
		t.Errorf("trip = syncopation %d bars %d step %d", x.Syncopation, x.SyncopationBars, x.StepTicks)
	}
	want := "syncopation of pattern trip is not measured: its step of 320 ticks does not divide a bar"
	found := 0
	for _, l := range r.Limits {
		if l == want {
			found++
		}
	}
	if found != 1 {
		t.Errorf("limits = %q", r.Limits)
	}
}
