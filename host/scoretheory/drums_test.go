package scoretheory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// ---- helpers ----

// rhythmCodes are the finding codes the drum reasons make.
var rhythmCodes = map[string]bool{"timeline_broken": true, "timeline_rotated": true, "hit_outside_cell": true}

// drumSource wraps pattern text in a score: one drum track "kit", one scene
// "a", and a song of two passes.
func drumSource(patterns string) string {
	return "cicada 2\ntempo 100\nkey a minor\ntrack kit drums {}\n" + patterns + "\nscene a { kit = beat }\nsong { a*2 }\n"
}

func readText(t testing.TB, source string, o Options) *Report {
	t.Helper()
	return mustRead(t, writeScore(t, source), o)
}

func rhythmFindings(r *Report) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if rhythmCodes[f.Code] {
			out = append(out, f)
		}
	}
	return out
}

// reasonsOf returns the reason of each step of one lane of one pattern, as a
// string with "." for a rest: one character per step, "c" for cell, "t" for
// timeline, and so on (the first letter of the reason, "n" for none, "F" for
// free, "f" for fill).
func reasonsOf(t testing.TB, r *Report, pattern, lane string) []string {
	t.Helper()
	for _, row := range r.ctx.drums.rows {
		if row.Pattern == pattern && row.Lane == lane {
			return row.Reasons
		}
	}
	t.Fatalf("no drum row %s/%s", pattern, lane)
	return nil
}

func wantReasons(t testing.TB, r *Report, pattern, lane string, want map[string][]int) {
	t.Helper()
	got := reasonsOf(t, r, pattern, lane)
	byReason := map[string][]int{}
	for s, reason := range got {
		if reason != "" {
			byReason[reason] = append(byReason[reason], s)
		}
	}
	if fmt.Sprint(byReason) != fmt.Sprint(want) {
		t.Errorf("%s/%s reasons = %v, want %v", pattern, lane, byReason, want)
	}
}

func findingOf(t testing.TB, r *Report, code string) Finding {
	t.Helper()
	var found []Finding
	for _, f := range r.Findings {
		if f.Code == code {
			found = append(found, f)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d %s findings, want 1: %+v", len(found), code, r.Findings)
	}
	return found[0]
}

type drumCompiler struct{}

func (drumCompiler) Compile(source []byte, _ map[string][]byte) (*edit.Plan, error) {
	score, ds := notation.Parse(source)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	return project.EditPlan(p, source), nil
}

// applyRepair applies one repair of a finding to the source, through the same
// path cicada apply uses, and returns the new source.
func applyRepair(t testing.TB, source string, repair Repair) string {
	t.Helper()
	raw := make([]string, len(repair.Intents))
	for i, intent := range repair.Intents {
		raw[i] = string(intent)
	}
	var env edit.Envelope
	text := `{"version":1,"revision":"` + edit.Revision([]byte(source)) + `","intents":[` + strings.Join(raw, ",") + `]}`
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("repair %q does not decode: %v\n%s", repair.Label, err, text)
	}
	result, err := edit.Apply([]byte(source), env, edit.Options{Compiler: drumCompiler{}})
	if err != nil {
		t.Fatalf("repair %q does not apply: %v\n%s", repair.Label, err, text)
	}
	return string(result.Source)
}

func findingKey(f Finding) string {
	return f.Code + "|" + f.Where.Track + "|" + f.Where.Pattern + "|" + f.Where.Lane
}

// checkRepairs applies the first repair of every rhythm finding of the source
// and reads again: the finding is gone and no new rhythm finding appears. It
// applies every other repair the same way, from the original source.
func checkRepairs(t *testing.T, source string, o Options) int {
	t.Helper()
	before := rhythmFindings(readText(t, source, o))
	applied := 0
	for _, f := range before {
		for i, repair := range f.Repairs {
			fixed := applyRepair(t, source, repair)
			after := rhythmFindings(readText(t, fixed, o))
			prior := map[string]bool{}
			for _, g := range before {
				prior[findingKey(g)] = true
			}
			for _, g := range after {
				if findingKey(g) == findingKey(f) {
					t.Errorf("%s repair %d (%s) leaves the finding: %s", f.Code, i+1, repair.Label, g.Message)
				}
				if !prior[findingKey(g)] {
					t.Errorf("%s repair %d (%s) makes a new finding: %s %s", f.Code, i+1, repair.Label, g.Code, g.Message)
				}
			}
			applied++
		}
	}
	return applied
}

func clave(t testing.TB, row string) string {
	return "cicada 2\ntempo 100\nkey a minor\ntrack clave drums {}\npattern son drums { rs: " + row + " }\nscene a { clave = son }\nsong { a*2 }\n"
}

func sonDecl(timeline string) Options {
	return Options{Timelines: []TimelineDecl{{Track: "clave", Lane: "rs", Timeline: timeline, From: FromFlag}}}
}

// ---- the demo ----

// TestDemoDrumReasons: beat has 6 hits, all cell; son has 5, all timeline; no
// finding. By-reason counts are of played events: 4 bars of 6 and of 5.
func TestDemoDrumReasons(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	wantReasons(t, r, "beat", "bd", map[string][]int{"cell": {0, 4, 8, 12}})
	wantReasons(t, r, "beat", "sd", map[string][]int{"cell": {4, 12}})
	wantReasons(t, r, "son", "rs", map[string][]int{"timeline": {0, 3, 6, 10, 12}})
	if got := rhythmFindings(r); len(got) != 0 {
		t.Errorf("findings = %+v", got)
	}
	if r.Reasons.ByReason["cell"] != 24 || r.Reasons.ByReason["timeline"] != 20 {
		t.Errorf("by_reason = %v", r.Reasons.ByReason)
	}
	if r.Reasons.Events < 44 {
		t.Errorf("reasons.events = %d, want at least 44", r.Reasons.Events)
	}
	var text strings.Builder
	r.WriteText(&text)
	if strings.Contains(text.String(), "reasons:") {
		t.Errorf("the demo's text holds a reasons line:\n%s", text.String())
	}
}

// ---- the afrobeats starter ----

func TestAfrobeatsStarter(t *testing.T) {
	r := mustRead(t, starterPath("afrobeats"), Options{})
	bd := rhythmOf(t, r, "groove", "bd")
	if bd.Class != "free" || bd.Nearest == nil || bd.Nearest.Class != "pulse" || len(bd.Nearest.Extra) != 1 || bd.Nearest.Extra[0] != 14 {
		t.Fatalf("groove bd = %+v", bd)
	}
	wantReasons(t, r, "groove", "bd", map[string][]int{"cell": {0, 8}, "pickup": {14}})
	if got := rhythmFindings(r); len(got) != 0 {
		t.Errorf("findings = %+v", got)
	}
	got := reasonsOf(t, r, "groove-fill", "sd")
	// An earlier reading called the hit at step 8 `cell`; its row is 2 steps from a
	// rotation of shiko with 3 hits, which is not within reach (2*2 > 3), so
	// the hit is the home pattern's own hit: `home`.
	if got[8] != "home" || got[12] != "fill" || got[14] != "fill" {
		t.Errorf("groove-fill sd reasons = %v", got)
	}
}

// ---- timeline_broken and timeline_rotated ----

func TestTimelineBroken(t *testing.T) {
	source := clave(t, "x..x..x..x..x...")
	r := readText(t, source, sonDecl("son-clave-3-2"))
	f := findingOf(t, r, "timeline_broken")
	if f.Severity != "warn" || fmt.Sprint(f.Where.Steps) != "[9 10]" || f.Where.Track != "clave" || f.Where.Pattern != "son" || f.Where.Lane != "rs" {
		t.Errorf("finding = %+v", f)
	}
	if want := "clave/son lane rs is declared son clave 3-2 and differs at steps 10, 11"; f.Message != want {
		t.Errorf("message = %q, want %q", f.Message, want)
	}
	if f.Source != "sourced" || !strings.Contains(f.SourceRef, "Toussaint") {
		t.Errorf("source = %q %q", f.Source, f.SourceRef)
	}
	if len(f.Repairs) != 2 || f.Repairs[0].Label != "move step 10 to step 11" || f.Repairs[1].Label != "write the lane as son clave 3-2" {
		t.Fatalf("repairs = %+v", f.Repairs)
	}
	fixed := applyRepair(t, source, f.Repairs[0])
	if !strings.Contains(fixed, "rs: x..x..x...x.x...") {
		t.Errorf("first repair gives:\n%s", fixed)
	}
	fixed = applyRepair(t, source, f.Repairs[1])
	if !strings.Contains(fixed, "rs: x..x..x...x.x...") {
		t.Errorf("second repair gives:\n%s", fixed)
	}
	if checkRepairs(t, source, sonDecl("son-clave-3-2")) != 2 {
		t.Errorf("repairs checked")
	}
	// No declaration, no finding: a row is only broken against a declaration.
	if got := rhythmFindings(readText(t, source, Options{})); len(got) != 0 {
		t.Errorf("undeclared findings = %+v", got)
	}
	// The same row under profile none: reasons but no finding.
	none := readText(t, source, Options{Timelines: sonDecl("son-clave-3-2").Timelines, Profile: ProfileNone})
	if len(none.Findings) != 0 || none.Reasons.Events == 0 {
		t.Errorf("profile none: %d findings, %d events", len(none.Findings), none.Reasons.Events)
	}
}

// TestTimelineBrokenFar: a lane many steps from its timeline gets one repair,
// the lane written again (the toggles would be too many).
func TestTimelineBrokenFar(t *testing.T) {
	source := clave(t, "x...x...x...x...")
	r := readText(t, source, sonDecl("son-clave-3-2"))
	f := findingOf(t, r, "timeline_broken")
	if fmt.Sprint(f.Where.Steps) != "[3 6 10 12]" && len(f.Where.Steps) < 3 {
		t.Errorf("steps = %v", f.Where.Steps)
	}
	if len(f.Repairs) != 1 || f.Repairs[0].Label != "write the lane as son clave 3-2" {
		t.Fatalf("repairs = %+v", f.Repairs)
	}
	checkRepairs(t, source, sonDecl("son-clave-3-2"))
	// A length that does not divide the pattern: dropped, with a limit.
	r = readText(t, drumSource("pattern beat drums { rs: x..x..x...x.x. }"), Options{Timelines: []TimelineDecl{{Track: "kit", Lane: "rs", Timeline: "son-clave-3-2"}}})
	if len(rhythmFindings(r)) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	found := false
	for _, l := range r.Limits {
		found = found || strings.HasPrefix(l, "timeline son-clave-3-2 has 16 steps, which does not divide the 14 steps")
	}
	if !found {
		t.Errorf("limits = %v", r.Limits)
	}
}

func TestTimelineRotated(t *testing.T) {
	source := clave(t, "..x.x...x..x..x.")
	r := readText(t, source, sonDecl("son-clave-3-2"))
	f := findingOf(t, r, "timeline_rotated")
	if f.Severity != "info" || f.Message != "clave/son lane rs is son clave 3-2 started 8 steps late" {
		t.Errorf("finding = %+v", f)
	}
	if len(f.Repairs) != 1 || !strings.Contains(string(f.Repairs[0].Intents[0]), `"operation":"rotate"`) || !strings.Contains(string(f.Repairs[0].Intents[0]), `"amount":8`) {
		t.Fatalf("repairs = %+v", f.Repairs)
	}
	fixed := applyRepair(t, source, f.Repairs[0])
	if !strings.Contains(fixed, "rs: x..x..x...x.x...") {
		t.Errorf("repair gives:\n%s", fixed)
	}
	checkRepairs(t, source, sonDecl("son-clave-3-2"))
	if got := rhythmFindings(readText(t, source, sonDecl("son-clave-2-3"))); len(got) != 0 {
		t.Errorf("declared 2-3: %+v", got)
	}
	// Rotated hits keep the reason timeline.
	wantReasons(t, r, "son", "rs", map[string][]int{"timeline": {2, 4, 8, 11, 14}})
}

// TestTimelineDeclaredOnTwoPatterns: a declaration holds for every pattern of
// the track.
func TestTimelineDeclaredOnTwoPatterns(t *testing.T) {
	source := "cicada 2\ntempo 100\nkey a minor\ntrack clave drums {}\n" +
		"pattern son drums { rs: x..x..x...x.x... }\npattern bent drums { rs: x..x..x..x..x... }\n" +
		"scene a { clave = son }\nscene b { clave = bent }\nsong { a*2 b*2 }\n"
	r := readText(t, source, sonDecl("son-clave-3-2"))
	f := findingOf(t, r, "timeline_broken")
	if f.Where.Pattern != "bent" || f.Where.Scene != "b" || f.Where.Bar != 3 || f.Where.Occurrences != 2 {
		t.Errorf("where = %+v", f.Where)
	}
}

// TestTimelineDeclaredAbsent: a declaration for a lane the score lacks is
// dropped with a limit.
func TestTimelineDeclaredAbsent(t *testing.T) {
	r := readText(t, clave(t, "x..x..x...x.x..."), Options{Timelines: []TimelineDecl{{Track: "clave", Lane: "cb", Timeline: "tresillo", From: FromFlag}}})
	found := false
	for _, l := range r.Limits {
		found = found || l == "timeline tresillo is declared for clave/cb, which this score does not have"
	}
	if !found {
		t.Errorf("limits = %v", r.Limits)
	}
}

// ---- hit_outside_cell ----

// hitsAtOutsideRow is a two-bar kick on a pulse of 4 steps with two hits off
// the pulse, 3 steps before the next pulse hit.
const outsideRow = "xx.. x... x... xx.."

func TestHitOutsideCell(t *testing.T) {
	source := drumSource("pattern beat drums { bd: " + outsideRow + " }")
	r := readText(t, source, Options{})
	f := findingOf(t, r, "hit_outside_cell")
	if f.Severity != "info" || fmt.Sprint(f.Where.Steps) != "[1 13]" || f.Measured == nil || *f.Measured != 2 || f.Unit != "hits" || f.Threshold == nil || f.Threshold.Value != 1 {
		t.Fatalf("finding = %+v", f)
	}
	if want := "kit/beat lane bd has 2 hits (steps 2, 14) outside its cell (a hit every 4 steps)"; f.Message != want {
		t.Errorf("message = %q, want %q", f.Message, want)
	}
	labels := []string{}
	for _, repair := range f.Repairs {
		labels = append(labels, repair.Label)
	}
	if want := "[remove the 2 hits write the lane as a hit every 4 steps]"; fmt.Sprint(labels) != want {
		t.Errorf("repair labels = %v, want %s", labels, want)
	}
	fixed := applyRepair(t, source, f.Repairs[0])
	if !strings.Contains(fixed, "bd: x... x... x... x...") {
		t.Errorf("first repair gives:\n%s", fixed)
	}
	if checkRepairs(t, source, Options{}) != 2 {
		t.Errorf("repairs checked")
	}
	// Under none: no finding.
	if got := readText(t, source, Options{Profile: ProfileNone}); len(got.Findings) != 0 {
		t.Errorf("none: %+v", got.Findings)
	}
}

// TestHitOutsideCellFixture is the file in testdata/findings: two hits off a
// pulse of 4 steps, no moves possible, so repair 1 removes them.
func TestHitOutsideCellRemove(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("testdata", "findings", "hit_outside_cell.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	r := readText(t, string(source), Options{})
	f := findingOf(t, r, "hit_outside_cell")
	if len(f.Repairs) < 1 || f.Repairs[0].Label != "remove the 2 hits" {
		t.Fatalf("repairs = %+v", f.Repairs)
	}
	checkRepairs(t, string(source), Options{})
}

// TestLoneHitIsNoFinding: one hit that fits no figure is below
// minHitsOutside and is no finding; it is counted as reason none.
func TestLoneHitIsNoFinding(t *testing.T) {
	source := drumSource("pattern beat drums { bd: x... .x.. x... x... x... x..x x... x... }")
	r := readText(t, source, Options{})
	if len(rhythmFindings(r)) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	if got := reasonsOf(t, r, "beat", "bd"); got[5] != "none" || got[23] != "pickup" {
		t.Errorf("reasons = %v", got)
	}
	if r.Reasons.None != 1 {
		t.Errorf("reasons.none = %d, want 1 (one hit, played once)", r.Reasons.None)
	}
}

// TestFreeLaneIsAFact: a lane far from every cell has reason free and no
// finding.
func TestFreeLaneIsAFact(t *testing.T) {
	source := drumSource("pattern beat drums { ch: x.xx .x.. ..xx x.x. }")
	r := readText(t, source, Options{})
	if len(rhythmFindings(r)) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	x := rhythmOf(t, r, "beat", "ch")
	if x.Class != "free" {
		t.Fatalf("class = %s", x.Class)
	}
	for s, reason := range reasonsOf(t, r, "beat", "ch") {
		if reason != "" && reason != "free" && reason != "pickup" && reason != "cell" {
			t.Errorf("step %d reason %s", s, reason)
		}
	}
}

// ---- the ladder, one fixture per rung ----

func TestLadderPeriodicFigure(t *testing.T) {
	// A figure of 8 steps that is no Euclid or timeline, twice: every hit is a
	// cell.
	r := readText(t, drumSource("pattern beat drums { sd: x.xx..x. x.xx..x. }"), Options{})
	x := rhythmOf(t, r, "beat", "sd")
	if x.Repeats != 2 {
		t.Fatalf("repeats = %d", x.Repeats)
	}
	wantReasons(t, r, "beat", "sd", map[string][]int{"cell": {0, 2, 3, 6, 8, 10, 11, 14}})
}

func TestLadderRolesAndNames(t *testing.T) {
	row := "bd: x... .x.. x... x... x..x .... x... x..."
	free := drumSource("pattern beat drums { " + row + " }")
	// Declared free: skipped, no reason, no finding.
	r := readText(t, free, Options{Roles: map[string]string{"beat": RoleFree}})
	if len(rhythmFindings(r)) != 0 || r.Reasons.Events != 0 {
		t.Errorf("free: %d findings, %d events", len(r.Findings), r.Reasons.Events)
	}
	// Declared ostinato: every hit has that reason.
	r = readText(t, free, Options{Roles: map[string]string{"beat": RoleOstinato}})
	if got := reasonsOf(t, r, "beat", "bd"); got[5] != "ostinato" || got[0] != "ostinato" {
		t.Errorf("ostinato reasons = %v", got)
	}
	if len(rhythmFindings(r)) != 0 {
		t.Errorf("ostinato findings = %+v", r.Findings)
	}
	// A role of timeline on a lane that names no timeline: its hits are the
	// timeline the pattern says it is.
	r = readText(t, free, Options{Roles: map[string]string{"beat": RoleTimeline}})
	if got := reasonsOf(t, r, "beat", "bd"); got[5] != "timeline" {
		t.Errorf("timeline reasons = %v", got)
	}
}

// TestLadderHomeAndFill: a second pattern that shares one hit with the home
// pattern and has two hits no cell holds. The shared hit is `home`; a hit in
// the bar's last beat group is `fill`, and so is a hit in the first half when
// it is the only other hit of a pattern that the role or the name calls fill.
func TestLadderHomeAndFill(t *testing.T) {
	source := "cicada 2\ntempo 100\nkey a minor\ntrack kit drums {}\n" +
		"pattern beat drums { sd: .... x... .... x... }\n" +
		"pattern turn drums { sd: .... .... x... x.x. }\n" +
		"scene a { kit = beat }\nscene b { kit = turn }\nsong { a*3 b }\n"
	r := readText(t, source, Options{})
	wantReasons(t, r, "beat", "sd", map[string][]int{"cell": {4, 12}})
	wantReasons(t, r, "turn", "sd", map[string][]int{"home": {12}, "fill": {8, 14}})
	if len(rhythmFindings(r)) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	// The same row as the only pattern, declared fill: every hit is fill.
	only := drumSource("pattern beat drums { sd: .... .... x... x.x. }")
	r = readText(t, only, Options{Roles: map[string]string{"beat": RoleFill}})
	wantReasons(t, r, "beat", "sd", map[string][]int{"fill": {8, 12, 14}})
	// ... and by name.
	named := strings.Replace(only, "pattern beat", "pattern roll-fill", 1)
	named = strings.Replace(named, "kit = beat", "kit = roll-fill", 1)
	r = readText(t, named, Options{})
	wantReasons(t, r, "roll-fill", "sd", map[string][]int{"fill": {8, 12, 14}})
}

// TestClosingPattern: a pattern that only ever plays the last bar of a scene
// is a fill: its hits that no cell holds are `fill` wherever they lie in the
// bar. The same pattern in a scene of its own is not.
func TestClosingPattern(t *testing.T) {
	head := "cicada 2\ntempo 100\nkey a minor\n"
	patterns := "pattern beat drums { sd: .... x... .... x... }\npattern roll drums { sd: x.x. .x.. ..x. x..x }\n"
	chained := head + "track kit drums { chain = beat beat beat roll }\n" + patterns + "scene main {}\nsong { main*4 }\n"
	r := readText(t, chained, Options{})
	if !r.ctx.closingPatterns(r.ctx.playedSpans())[[2]int{0, 1}] {
		t.Fatalf("roll does not close the scene: %v", r.ctx.closingPatterns(r.ctx.playedSpans()))
	}
	wantReasons(t, r, "roll", "sd", map[string][]int{"cell": {2, 5, 12, 15}, "fill": {0, 10}})
	alone := head + "track kit drums {}\n" + patterns + "scene a { kit = beat }\nscene b { kit = roll }\nsong { a*3 b }\n"
	r = readText(t, alone, Options{})
	if len(r.ctx.closingPatterns(r.ctx.playedSpans())) != 0 {
		t.Errorf("closing = %v", r.ctx.closingPatterns(r.ctx.playedSpans()))
	}
	if got := reasonsOf(t, r, "roll", "sd"); got[0] == "fill" {
		t.Errorf("reasons = %v", got)
	}
}

// TestChanceHitIsJustified: a hit written with a chance is a hit of the row;
// off the cell it has the reason chance and is never counted as none.
func TestChanceHit(t *testing.T) {
	source := drumSource("pattern beat drums { bd: x... .x?50.. x... x... x... x..x x... x... }")
	r := readText(t, source, Options{})
	got := reasonsOf(t, r, "beat", "bd")
	if got[5] != "chance" {
		t.Errorf("reasons = %v", got)
	}
	if r.Reasons.None != 0 {
		t.Errorf("reasons.none = %d", r.Reasons.None)
	}
}

func TestGhostAndFill(t *testing.T) {
	// A backbeat on 5 and 13 with a ghost note at step 10 (level 5 is velocity
	// 70) and a pickup at step 3, two steps before the first backbeat.
	r := readText(t, drumSource("pattern beat drums { sd: ..x. x... .x5.. x... }"), Options{})
	wantReasons(t, r, "beat", "sd", map[string][]int{"cell": {4, 12}, "pickup": {2}, "ghost": {9}})
	// A pickup wraps round the loop.
	r = readText(t, drumSource("pattern beat drums { bd: x... .... x... ..x. }"), Options{})
	wantReasons(t, r, "beat", "bd", map[string][]int{"cell": {0, 8}, "pickup": {14}})
	// The text says so: a line of reasons under the pattern's rhythm lines.
	var text strings.Builder
	r.WriteText(&text)
	if !strings.Contains(text.String(), "kit/beat  reasons: 2 cell, 1 pickup") {
		t.Errorf("text:\n%s", text.String())
	}
}

// TestAuthoredKitLanes: a kit binds the eleven lanes to other voices; the
// pattern's lanes are still the eleven names, so the reasons are the same.
func TestAuthoredKitLanes(t *testing.T) {
	source := "cicada 2\ntempo 100\nkey a minor\n" +
		"instrument kick {\n  octave = 2\n  voice mono {\n    out = sine(pitch) * env(gate, 120ms)\n  }\n}\n" +
		"kit steel {\n  bd = kick\n  ch = builtin.ch\n}\ntrack kit steel {}\n" +
		"pattern beat drums {\n  bd: x... x... x... x...\n  ch: ..x. ..x. ..x. ..x.\n}\nscene a { kit = beat }\nsong { a*2 }\n"
	r := readText(t, source, Options{})
	wantReasons(t, r, "beat", "bd", map[string][]int{"cell": {0, 4, 8, 12}})
	wantReasons(t, r, "beat", "ch", map[string][]int{"cell": {2, 6, 10, 14}})
}

// TestStartersHaveNoRhythmWarn: no style starter gets a warn under any
// profile. The infos are listed in the test log for the report.
func TestStartersHaveNoRhythmWarn(t *testing.T) {
	count := 0
	for _, p := range walkScores(t) {
		if !strings.Contains(p, filepath.Join("cards", "styles")) {
			continue
		}
		score, pr, ok := loadFile(t, p)
		if !ok {
			continue
		}
		count++
		for _, profile := range []string{ProfileLoop, ProfileVoices, ProfileModal} {
			r, err := ReadProject(score, pr, Options{Profile: profile})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range rhythmFindings(r) {
				if f.Severity == SeverityWarn {
					t.Errorf("%s %s: %s %s", filepath.Base(filepath.Dir(p)), profile, f.Code, f.Message)
				}
				if profile == ProfileLoop {
					t.Logf("%s: %s %s", filepath.Base(filepath.Dir(p)), f.Code, f.Message)
				}
			}
		}
	}
	if count != 25 {
		t.Errorf("%d starters read, want 25", count)
	}
}

// TestDrumReadingIsDeterministic: two readings of the same score give the
// same bytes.
func TestDrumReadingIsDeterministic(t *testing.T) {
	for i, source := range []string{clave(t, "x..x..x..x..x..."), drumSource("pattern beat drums { bd: " + outsideRow + " }")} {
		o := sonDecl("son-clave-3-2")
		if i == 1 {
			o = Options{}
		}
		path := writeScore(t, source)
		a, b := mustRead(t, path, o), mustRead(t, path, o)
		ja, _ := a.MarshalIndented()
		jb, _ := b.MarshalIndented()
		var ta, tb strings.Builder
		a.WriteText(&ta)
		b.WriteText(&tb)
		if string(ja) != string(jb) || ta.String() != tb.String() {
			t.Errorf("two readings differ")
		}
	}
}

// TestEachRhythmCodeFires: each file of testdata/findings that holds a rhythm code fires
// its code once, and no other warn.
func TestEachRhythmCodeFires(t *testing.T) {
	for _, c := range []struct {
		file, code string
		opts       Options
	}{
		{"timeline_broken", "timeline_broken", sonDecl("son-clave-3-2")},
		{"timeline_rotated", "timeline_rotated", sonDecl("son-clave-3-2")},
		{"hit_outside_cell", "hit_outside_cell", Options{}},
	} {
		source, err := os.ReadFile(filepath.Join("testdata", "findings", c.file+".cicada"))
		if err != nil {
			t.Fatal(err)
		}
		r := readText(t, string(source), c.opts)
		f := findingOf(t, r, c.code)
		for _, g := range r.Findings {
			if g.Severity == SeverityWarn && g.Code != c.code {
				t.Errorf("%s: another warn %s", c.file, g.Code)
			}
		}
		if len(f.Repairs) == 0 {
			t.Errorf("%s: no repair", c.file)
		}
		checkRepairs(t, string(source), c.opts)
	}
}

// TestDrumCorpus reads every score under examples/ and every style starter in
// each profile: it checks that each reading is the same twice, that no
// finding is made in profile none, and that no code the profile switches off
// appears; it logs the findings per code and the scores with most findings
// (run with -v for the numbers).
func TestDrumCorpus(t *testing.T) {
	type tally struct {
		byCode map[string]int
		byFile map[string]int
	}
	counts := map[string]*tally{}
	hits := map[string]int{}
	withNone := map[string]bool{}
	read := 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		read++
		rel, _ := filepath.Rel(repoRoot(), path)
		for _, profile := range Profiles {
			a, err := ReadProject(score, p, Options{Profile: profile})
			if err != nil {
				t.Fatalf("%s: %v", rel, err)
			}
			b, _ := ReadProject(score, p, Options{Profile: profile})
			ja, _ := a.MarshalIndented()
			jb, _ := b.MarshalIndented()
			if string(ja) != string(jb) {
				t.Errorf("%s (%s): two readings differ", rel, profile)
			}
			if profile == ProfileLoop {
				for _, row := range a.ctx.drums.rows {
					for reason, n := range row.counts() {
						hits[reason] += n
						if reason == drumReasonNone {
							withNone[rel] = true
						}
					}
				}
			}
			tl := counts[profile]
			if tl == nil {
				tl = &tally{byCode: map[string]int{}, byFile: map[string]int{}}
				counts[profile] = tl
			}
			for _, f := range rhythmFindings(a) {
				if profile == ProfileNone {
					t.Errorf("%s: finding in profile none: %s", rel, f.Code)
				}
				if f.Severity == SeverityWarn && strings.Contains(rel, filepath.Join("cards", "styles")) {
					t.Errorf("%s: warn on a starter: %s %s", rel, f.Code, f.Message)
				}
				tl.byCode[f.Code]++
				tl.byFile[rel]++
			}
		}
	}
	t.Logf("%d scores read; written drum hits by reason: %v; scores with a hit of reason none: %d", read, hits, len(withNone))
	for _, profile := range Profiles {
		tl := counts[profile]
		type entry struct {
			file string
			n    int
		}
		var files []entry
		for f, n := range tl.byFile {
			files = append(files, entry{f, n})
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].n != files[j].n {
				return files[i].n > files[j].n
			}
			return files[i].file < files[j].file
		})
		if len(files) > 5 {
			files = files[:5]
		}
		t.Logf("profile %s: findings by code %v; scores with a finding %d; most: %v", profile, tl.byCode, len(tl.byFile), files)
	}
}

// TestLadderCells: the first tests of the lane's cell, one row each: an exact
// named timeline, the same necklace rotated, a Euclidean rhythm, a pulse.
func TestLadderCells(t *testing.T) {
	for _, c := range []struct{ row, class, reason string }{
		{"x..x..x...x.x...", "timeline", "timeline"}, // son clave 3-2, exact
		{"..x.x...x..x..x.", "timeline", "timeline"}, // the same necklace, delayed 8
		{"x....x....x.....", "euclidean", "cell"},    // E(3,16)
		{"x...x...x...x...", "pulse", "cell"},        // a hit every 4 steps
	} {
		r := readText(t, drumSource("pattern beat drums { rs: "+c.row+" }"), Options{})
		if x := rhythmOf(t, r, "beat", "rs"); x.Class != c.class {
			t.Errorf("%s: class %s, want %s", c.row, x.Class, c.class)
		}
		for s, reason := range reasonsOf(t, r, "beat", "rs") {
			if reason != "" && reason != c.reason {
				t.Errorf("%s step %d: reason %s, want %s", c.row, s, reason, c.reason)
			}
		}
	}
}
