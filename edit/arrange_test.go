package edit

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// arrangeCompiler validates with the notation parser and builds the plan view
// the arrange handlers resolve against: placements, pattern lengths and slides.
type arrangeCompiler struct{ edition int }

func (c arrangeCompiler) Compile(source []byte, files map[string][]byte) (*Plan, error) {
	parse := notation.Parse
	if c.edition != 0 {
		parse = func(src []byte) (*notation.Score, []notation.Diagnostic) {
			return notation.ParseEdition(src, c.edition)
		}
	}
	score, ds := parse(source)
	if hasErrors(ds) {
		var lines []string
		for _, d := range ds {
			if d.Severity == "error" {
				lines = append(lines, d.Message)
			}
		}
		return nil, errors.New(strings.Join(lines, "; "))
	}
	plan := &Plan{Revision: Revision(source), Names: map[string]bool{}}
	for _, pattern := range score.Patterns {
		out := Pattern{ID: pattern.Name, Kind: pattern.Kind, Steps: uint8(len(pattern.Steps))}
		if len(pattern.Steps) == 0 && len(pattern.Lanes) > 0 {
			out.Steps = uint8(len(pattern.Lanes[0].Hits))
		}
		for _, token := range pattern.Steps {
			step := &Step{Slide: strings.HasSuffix(token.Text, "~"), Probability: 100}
			if _, chance, found := strings.Cut(token.Text, "?"); found {
				value, _ := strconv.Atoi(strings.TrimSuffix(chance, "~"))
				step.Probability = uint8(value)
			}
			out.Data = append(out.Data, step)
		}
		plan.Patterns = append(plan.Patterns, out)
		plan.Names[pattern.Name] = true
	}
	for _, scene := range score.Scenes {
		plan.Scenes = append(plan.Scenes, Scene{ID: scene.Name})
		plan.Names[scene.Name] = true
	}
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			plan.Placements = append(plan.Placements, Placement{ID: p.Name, Track: p.Track, Content: p.Content, AtTick: p.AtTick, LengthTicks: p.LengthTicks})
			plan.Names[p.Name] = true
		}
		for _, m := range score.Arrange.Markers {
			plan.Markers = append(plan.Markers, Marker{ID: m.Name, AtTick: m.AtTick})
			plan.Names[m.Name] = true
		}
	}
	return plan, nil
}

func namedScore(t *testing.T) []byte {
	t.Helper()
	source, err := os.ReadFile("../examples/arrangement/named.cicada")
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func applyArrange(source []byte, raw string, opts Options) (*Result, error) {
	if opts.Compiler == nil {
		opts.Compiler = arrangeCompiler{}
	}
	return applyM4Intent(source, raw, opts)
}

func TestFormatMusicalTime(t *testing.T) {
	for _, c := range []struct {
		tick             int64
		position, length string
	}{
		{0, "@1.1.1", "0ticks"},
		{3840, "@2.1.1", "1bar"},
		{5 * 3840, "@6.1.1", "5bars"},
		{960 + 240, "@1.2.2", "1200ticks"},
		{100, "100ticks", "100ticks"},
		{3840 + 250, "4090ticks", "4090ticks"},
		{2 * 3840, "@3.1.1", "2bars"},
	} {
		if got := FormatPosition(seq.MeterMap{}, c.tick); got != c.position {
			t.Errorf("FormatPosition(%d)=%q, want %q", c.tick, got, c.position)
		}
		if got := FormatLength(seq.MeterMap{}, 0, c.tick); got != c.length {
			t.Errorf("FormatLength(%d)=%q, want %q", c.tick, got, c.length)
		}
	}
}

func TestFormatLengthRoundTripsAcrossMeterChanges(t *testing.T) {
	m, err := seq.NewMeterMap([]seq.MeterChange{
		{Bar: 0, Meter: seq.Meter{Beats: 3, Unit: 4}},
		{Bar: 1, Meter: seq.Meter{Beats: 4, Unit: 4}},
		{Bar: 4, Meter: seq.Meter{Beats: 7, Unit: 8}},
		{Bar: 6, Meter: seq.Meter{Beats: 3, Unit: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from, ticks int64
		want        string
	}{
		{0, 2880, "1bar"},
		{0, 6720, "6720ticks"},
		{2880, 3840, "3840ticks"},
		{m.BarStart(4), 6720, "6720ticks"},
		{m.BarStart(6), 5760, "2bars"},
	} {
		if got := FormatLength(m, tc.from, tc.ticks); got != tc.want {
			t.Errorf("%d ticks from %d: got %q, want %q", tc.ticks, tc.from, got, tc.want)
		}
	}
	for bar := range int64(8) {
		for _, offset := range []int64{0, 1, seq.TicksPerStep} {
			start := m.BarStart(bar) + offset
			for n := int64(1); n <= 8; n++ {
				ticks := m.BarsTicks(start, n)
				text := FormatLength(m, start, ticks)
				if got, err := notation.MusicalTicks(m, text, false); err != nil || got != ticks {
					t.Fatalf("%d ticks from %d became %s = %d, %v", ticks, start, text, got, err)
				}
			}
		}
	}
}

func TestMoveClipChangesOnlyAt(t *testing.T) {
	source := namedScore(t)
	got, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:intro","attick":19200}`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Replace(source, []byte("at = @1.2.1"), []byte("at = @6.1.1"), 1)
	if !bytes.Equal(got.Source, want) {
		t.Fatalf("got:\n%s\nwant:\n%s", got.Source, want)
	}
	if got.Label != "Clip intro moved to @6.1.1" {
		t.Fatalf("label %q", got.Label)
	}
	// An off-grid start is a compile error for a step pattern.
	if _, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:intro","attick":100}`, Options{}); err == nil || !strings.Contains(err.Error(), "step pattern placement must start on a step") {
		t.Fatalf("off-grid: %v", err)
	}
	// Bar 3 is occupied by return.
	if _, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:intro","attick":7680}`, Options{}); err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Fatalf("overlap: %v", err)
	}
	if _, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:nope","attick":0}`, Options{}); err == nil || !strings.Contains(err.Error(), `unknown placement "nope"`) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := applyArrange(source, `{"kind":"moveclip","entity":"pattern:pulse","attick":0}`, Options{}); err == nil {
		t.Fatal("non-placement entity accepted")
	}
}

func TestResizeClipChangesOnlyLength(t *testing.T) {
	source := namedScore(t)
	got, err := applyArrange(source, `{"kind":"resizeclip","entity":"placement:return","lengthticks":3840}`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Replace(source, []byte("length = 2bars"), []byte("length = 1bar"), 1)
	if !bytes.Equal(got.Source, want) || got.Label != "Clip return resized to 1bar" {
		t.Fatalf("got %q / %q", got.Source, got.Label)
	}
	if _, err := applyArrange(source, `{"kind":"resizeclip","entity":"placement:return","lengthticks":0}`, Options{}); err == nil {
		t.Fatal("zero length accepted")
	}
}

type fakeCheck struct {
	hashes map[string]string // by substring of the source
	calls  int
}

func (f *fakeCheck) Hash(source []byte) (string, error) {
	f.calls++
	for needle, hash := range f.hashes {
		if bytes.Contains(source, []byte(needle)) {
			return hash, nil
		}
	}
	return "same", nil
}

func (f *fakeCheck) ForSplit() RenderCheck { return f }

type unscopedCheck struct{}

func (unscopedCheck) Hash([]byte) (string, error) { return "same", nil }

func TestSplitRefusesUnscopedRenderCheck(t *testing.T) {
	_, err := applyArrange(namedScore(t), `{"kind":"splitclip","entity":"placement:return","attick":11520}`, Options{RenderCheck: unscopedCheck{}})
	var refusal *RefusalError
	if !errors.As(err, &refusal) || refusal.Cause != ErrSplitRenderCheck.Error() {
		t.Fatalf("expected split scope refusal: %v", err)
	}
}

func TestSplitClipAtPatternBoundary(t *testing.T) {
	source := namedScore(t)
	got, err := applyArrange(source, `{"kind":"splitclip","entity":"placement:return","attick":11520}`, Options{RenderCheck: &fakeCheck{}})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(string(source), "  place return bass pulse {\n    at = @3.1.1\n    length = 2bars\n  }\n",
		"  place return bass pulse {\n    at = @3.1.1\n    length = 1bar\n  }\n  place return-2 bass pulse {\n    at = @4.1.1\n    length = 1bar\n  }\n", 1)
	if string(got.Source) != want || got.Label != "Clip return split at @4.1.1" {
		t.Fatalf("got:\n%s\nlabel %q", got.Source, got.Label)
	}
	// A split on a pattern-length boundary that is not on a bar still works:
	// pulse is 960 ticks, so beat 2 of bar 3 is a boundary.
	if _, err := applyArrange(source, `{"kind":"splitclip","entity":"placement:return","attick":8640}`, Options{RenderCheck: &fakeCheck{}}); err != nil {
		t.Fatal(err)
	}
	var refusal *RefusalError
	_, err = applyArrange(source, `{"kind":"splitclip","entity":"placement:return","attick":8180}`, Options{RenderCheck: &fakeCheck{}})
	if !errors.As(err, &refusal) || refusal.Cause != "split point is not on a pattern-length boundary (pulse is 960 ticks)" {
		t.Fatalf("off boundary: %v", err)
	}
	for _, tick := range []string{"7680", "15360", "0"} {
		if _, err := applyArrange(source, `{"kind":"splitclip","entity":"placement:return","attick":`+tick+`}`, Options{RenderCheck: &fakeCheck{}}); !errors.As(err, &refusal) || refusal.Cause != "split point is outside the placement" {
			t.Fatalf("outside %s: %v", tick, err)
		}
	}
}

func TestSplitClipSlideRunsRenderCheck(t *testing.T) {
	source := bytes.Replace(namedScore(t), []byte("pattern pulse { c3 . c4~ c3 }"), []byte("pattern glide { c3 . c4 c3~ }"), 1)
	source = bytes.ReplaceAll(source, []byte("bass pulse"), []byte("bass glide"))
	raw := `{"kind":"splitclip","entity":"placement:return","attick":11520}`
	if _, err := applyArrange(source, raw, Options{}); !errors.Is(err, ErrNoRenderCheck) {
		t.Fatalf("nil check: %v", err)
	}
	var refusal *RefusalError
	differing := &fakeCheck{hashes: map[string]string{"return-2": "cut"}}
	if _, err := applyArrange(source, raw, Options{RenderCheck: differing}); !errors.As(err, &refusal) || refusal.Cause != "splitting glide at bar 4 cuts a slide" {
		t.Fatalf("differing: %v", err)
	}
	if got, err := applyArrange(source, raw, Options{RenderCheck: &fakeCheck{}}); err != nil || !bytes.Contains(got.Source, []byte("place return-2 bass glide")) {
		t.Fatalf("equal: %v", err)
	}
	// A plain pattern is checked too: equal hashes split, differing hashes refuse with the general cause.
	plain := &fakeCheck{}
	if _, err := applyArrange(namedScore(t), raw, Options{RenderCheck: plain}); err != nil || plain.calls != 2 {
		t.Fatalf("plain equal: %v calls=%d", err, plain.calls)
	}
	if _, err := applyArrange(namedScore(t), raw, Options{}); !errors.Is(err, ErrNoRenderCheck) {
		t.Fatalf("plain without a check: %v", err)
	}
	cut := &fakeCheck{hashes: map[string]string{"return-2": "cut"}}
	if _, err := applyArrange(namedScore(t), raw, Options{RenderCheck: cut}); !errors.As(err, &refusal) || refusal.Cause != "splitting pulse at bar 4 changes the render" {
		t.Fatalf("plain differing: %v", err)
	}
}

func TestDuplicateClip(t *testing.T) {
	source := namedScore(t)
	got, err := applyArrange(source, `{"kind":"duplicateclip","entity":"placement:return"}`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(string(source), "  marker chorus", "  place return-2 bass pulse {\n    at = @5.1.1\n    length = 2bars\n  }\n  marker chorus", 1)
	if string(got.Source) != want || got.Label != "Clip return duplicated as return-2" {
		t.Fatalf("got:\n%s\nlabel %q", got.Source, got.Label)
	}
	// intro ends at bar 2 beat 2, so the copy would overlap return.
	if _, err := applyArrange(source, `{"kind":"duplicateclip","entity":"placement:intro"}`, Options{}); err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Fatalf("overlap: %v", err)
	}
	// A taken name is skipped.
	twice, err := applyArrange(got.Source, `{"kind":"duplicateclip","entity":"placement:return"}`, Options{})
	if err != nil || !bytes.Contains(twice.Source, []byte("place return-3 bass pulse")) {
		// the third copy lands on the second at bar 5, so it overlaps; the name is what is checked
		if err == nil || !strings.Contains(err.Error(), "overlapping") {
			t.Fatalf("second copy: %v", err)
		}
	}
}

func TestDeleteClipRemovesAttachedComments(t *testing.T) {
	source := []byte(strings.Replace(string(namedScore(t)), "  place intro", "  // lead-in\n  // keep short\n  place intro", 1))
	source = bytes.Replace(source, []byte("  place return"), []byte("\n  // standalone\n\n  // attached\n  place return"), 1)
	got, err := applyArrange(source, `{"kind":"deleteclip","entity":"placement:intro"}`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got.Source, []byte("lead-in")) || bytes.Contains(got.Source, []byte("place intro")) || !bytes.Contains(got.Source, []byte("// standalone")) || !bytes.Contains(got.Source, []byte("place return")) {
		t.Fatalf("intro delete:\n%s", got.Source)
	}
	got, err = applyArrange(source, `{"kind":"deleteclip","entity":"placement:return"}`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got.Source, []byte("// attached")) || !bytes.Contains(got.Source, []byte("// standalone")) || bytes.Contains(got.Source, []byte("place return")) {
		t.Fatalf("return delete:\n%s", got.Source)
	}
	// The last placement cannot be deleted.
	one := []byte("cicada 2\ntrack bass acid {}\npattern pulse { c3 . c4 c3 }\narrange {\n  place only bass pulse { at = @1.1.1 length = 1bar }\n}\n")
	if _, err := applyArrange(one, `{"kind":"deleteclip","entity":"placement:only"}`, Options{}); err == nil || !strings.Contains(err.Error(), "arrange needs at least one placement") {
		t.Fatalf("last placement: %v", err)
	}
}

func TestArrangeIntentsRoundTripJSON(t *testing.T) {
	for _, raw := range []string{
		`{"kind":"moveclip","entity":"placement:a","attick":240}`,
		`{"kind":"resizeclip","entity":"placement:a","lengthticks":3840}`,
		`{"kind":"splitclip","entity":"placement:a","attick":3840}`,
		`{"kind":"duplicateclip","entity":"placement:a"}`,
		`{"kind":"deleteclip","entity":"placement:a"}`,
		`{"kind":"convertsongtoarrange"}`,
	} {
		intent, err := decodeIntent([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		encoded, err := encodeIntent(intent)
		var a, b any
		if err != nil || json.Unmarshal(encoded, &a) != nil || json.Unmarshal([]byte(raw), &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("%s -> %s, %v", raw, encoded, err)
		}
	}
}

func TestMoveClipRepairsAScoreThatDoesNotCompile(t *testing.T) {
	source := bytes.Replace(namedScore(t), []byte("at = @1.2.1"), []byte("at = 100ticks"), 1)
	if _, err := (arrangeCompiler{}).Compile(source, nil); err == nil {
		t.Fatal("fixture compiles")
	}
	got, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:intro","attick":0}`, Options{})
	if err != nil || !bytes.Contains(got.Source, []byte("at = @1.1.1")) {
		t.Fatalf("got %v", err)
	}
	if _, err := applyArrange(source, `{"kind":"moveclip","entity":"placement:nope","attick":0}`, Options{}); err == nil {
		t.Fatal("unknown placement accepted")
	}
}

func TestSplitClipOnDrumsIsRenderChecked(t *testing.T) {
	source := []byte("cicada 2\ntrack drums drums {}\npattern beat drums {\n  bd: X... .... X... ....\n}\narrange {\n  place run drums beat { at = @1.1.1 length = 4bars }\n}\n")
	raw := `{"kind":"splitclip","entity":"placement:run","attick":7680}`
	if _, err := applyArrange(source, raw, Options{}); !errors.Is(err, ErrNoRenderCheck) {
		t.Fatalf("nil check: %v", err)
	}
	var refusal *RefusalError
	differing := &fakeCheck{hashes: map[string]string{"run-2": "cut"}}
	if _, err := applyArrange(source, raw, Options{RenderCheck: differing}); !errors.As(err, &refusal) || refusal.Cause != "splitting beat at bar 3 changes the render" {
		t.Fatalf("differing: %v", err)
	}
	if got, err := applyArrange(source, raw, Options{RenderCheck: &fakeCheck{}}); err != nil || !bytes.Contains(got.Source, []byte("place run-2 drums beat")) {
		t.Fatalf("equal: %v", err)
	}
}

// The review's repro: a probabilistic pattern restarts its chance iteration in
// the second placement, which changes the render without any slide or drum.
func TestSplitClipOnChancePatternRefusesWhenTheRenderChanges(t *testing.T) {
	source := []byte("cicada 2\ntrack bass acid {}\npattern chance { c3?50 . c4?50 c3?50 }\narrange {\n  place run bass chance { at = @1.1.1 length = 4bars }\n}\n")
	raw := `{"kind":"splitclip","entity":"placement:run","attick":7680}`
	if _, err := applyArrange(source, raw, Options{}); !errors.Is(err, ErrNoRenderCheck) {
		t.Fatalf("nil check: %v", err)
	}
	var refusal *RefusalError
	differing := &fakeCheck{hashes: map[string]string{"run-2": "cut"}}
	if _, err := applyArrange(source, raw, Options{RenderCheck: differing}); !errors.As(err, &refusal) || refusal.Cause != "splitting chance at bar 3 restarts its chance steps" {
		t.Fatalf("differing: %v", err)
	}
}

// snapshotCheck is a SnapshotRenderCheck whose comparison identity and
// failure a test controls.
type snapshotCheck struct {
	fakeCheck
	identity string
	fail     error
	current  string // what PairIdentity reports; identity when empty
	seen     []string
}

func (f *snapshotCheck) ForSplit() RenderCheck { return f }

func (f *snapshotCheck) HashWith(source []byte, _ map[string][]byte) (string, error) {
	return f.Hash(source)
}

func (f *snapshotCheck) Compare(before, after []byte, _ map[string][]byte) (bool, string, error) {
	f.seen = append(f.seen, string(before), string(after))
	if f.fail != nil {
		return false, "", f.fail
	}
	a, _ := f.Hash(before)
	b, _ := f.Hash(after)
	return a == b, f.identity, nil
}

func (f *snapshotCheck) PairIdentity(before, after []byte, _ map[string][]byte) (string, bool) {
	f.seen = append(f.seen, string(before), string(after))
	if f.current != "" {
		return f.current, true
	}
	return f.identity, f.identity != ""
}

func TestRenderComparisonRefusesWhenTheSnapshotCannotBeUsed(t *testing.T) {
	split := `{"kind":"splitclip","entity":"placement:return","attick":11520}`
	convertSource := templateHead + templateScenes + "song { main*2 break*2 }\n"
	for _, c := range []struct {
		name, kind string
		source     []byte
	}{{"split", split, namedScore(t)}, {"convert", `{"kind":"convertsongtoarrange"}`, []byte(convertSource)}} {
		t.Run(c.name, func(t *testing.T) {
			var refusal *RefusalError
			_, err := applyArrange(c.source, c.kind, Options{RenderCheck: &snapshotCheck{fail: ErrProjectChanged}})
			if !errors.As(err, &refusal) || refusal.Cause != "the project changed during the render check; try again" {
				t.Fatalf("unusable snapshot: %v", err)
			}
			stable := &snapshotCheck{identity: "verified"}
			got, err := applyArrange(c.source, c.kind, Options{RenderCheck: stable})
			if err != nil || got.RenderIdentity != "verified" || !got.RenderChecked || got.RenderRecheck == nil {
				t.Fatalf("stable: %v identity=%q", err, got.RenderIdentity)
			}
			if identity, ok := got.RenderRecheck(); !ok || identity != "verified" {
				t.Fatalf("recheck: %q %v", identity, ok)
			}
			stable.current = "changed"
			if identity, _ := got.RenderRecheck(); identity == "verified" {
				t.Fatal("the recheck ignored the project's current state")
			}
		})
	}
}

func TestGeneratedPlacementNamesStayWithinTheIdentifierLimit(t *testing.T) {
	long := strings.Repeat("p", 64)
	source := "cicada 2\ntrack bass acid {}\npattern pulse { c3 . c4 c3 }\narrange {\n  place " + long + " bass pulse { at = @1.1.1 length = 2bars }\n}\n"
	got, err := applyArrange([]byte(source), `{"kind":"duplicateclip","entity":"placement:`+long+`"}`, Options{})
	if err != nil || !bytes.Contains(got.Source, []byte("place "+strings.Repeat("p", 62)+"-2 bass")) {
		t.Fatalf("duplicate of a 64-character name: %v", err)
	}
	split, err := applyArrange([]byte(source), `{"kind":"splitclip","entity":"placement:`+long+`","attick":3840}`, Options{RenderCheck: &fakeCheck{}})
	if err != nil || !bytes.Contains(split.Source, []byte("place "+strings.Repeat("p", 62)+"-2 bass")) {
		t.Fatalf("split of a 64-character name: %v", err)
	}
	// Suffix growth: names -2 to -9 are taken, so -10 needs one more character of room.
	taken := map[string]bool{}
	base := strings.Repeat("q", 64)
	for n := 2; n <= 9; n++ {
		taken[strings.Repeat("q", 62)+"-"+strconv.Itoa(n)] = true
	}
	name := boundedName(base, func(candidate string) bool { return taken[candidate] })
	if name != strings.Repeat("q", 61)+"-10" || len(name) != 64 {
		t.Fatalf("got %q (%d)", name, len(name))
	}
	if name := boundedName("short", func(string) bool { return false }); name != "short-2" {
		t.Fatalf("short base: %q", name)
	}
	// Conversion: 32-character scene and track names would give 67 characters.
	scene, track := strings.Repeat("s", 32), strings.Repeat("t", 32)
	song := "title \"t\"\ntrack " + track + " acid {}\npattern hits { c3 . c4 . }\nscene " + scene + " { " + track + " = hits }\nsong { " + scene + "*2 }\n"
	converted, err := convertScore(t, song, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(converted.Source), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "place "); ok {
			if name := strings.Fields(rest)[0]; len(name) != 64 || !strings.Contains(name, "-1-") {
				t.Fatalf("name %q (%d)", name, len(name))
			}
		}
	}
}

// The identity names what was rendered: the working source after earlier
// intents, not the entry Apply was called with.
func TestRenderIdentityIsTakenFromTheWorkingSource(t *testing.T) {
	original := "title \"original\"\ntrack bass acid {}\npattern hits { c3 . c4 . }\nscene a { bass = hits }\nsong { a*2 }\n"
	working := strings.Replace(original, "original", "working", 1)
	check := &snapshotCheck{identity: "stable"}
	raw := `{"version":1,"intents":[{"kind":"replacetext","source":` + strconv.Quote(working) + `},{"kind":"convertsongtoarrange"}]}`
	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	got, err := Apply([]byte(original), env, Options{Compiler: arrangeCompiler{}, RenderCheck: check})
	if err != nil || got.RenderIdentity == "" || got.RenderRecheck == nil {
		t.Fatalf("apply: %v", err)
	}
	got.RenderRecheck()
	if len(check.seen) != 4 {
		t.Fatalf("saw %d sources, want 4 (compare and recheck)", len(check.seen))
	}
	for _, source := range check.seen {
		if strings.Contains(source, "original") {
			t.Fatalf("the original entry was used:\n%s", source)
		}
	}
}

func TestSplitNameIndexMatchesInsertedSource(t *testing.T) {
	// An inserted name may contain another member's candidate, even
	// when both its base and number are shorter.
	idx := make(splitNameIndex)
	const source = "room-kick rack-room-kick-21 scène-4"
	names := "room-kick-20\nrack-room-kick-21-330\nscène-4-123\n"
	for _, name := range strings.Fields(names) {
		idx.add(name)
	}
	for _, base := range []string{"kick", "room-kick", "ick-21", "scène", "scène-4", "ène-4", "overheads"} {
		for i := 2; i <= 400; i++ {
			candidate := base + "-" + strconv.Itoa(i)
			got := strings.Contains(source, candidate) || idx.contains(candidate)
			if want := strings.Contains(source+"\n"+names, candidate); got != want {
				t.Fatalf("candidate %s: collision %t, want %t", candidate, got, want)
			}
		}
	}
}
