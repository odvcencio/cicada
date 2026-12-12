package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoretheory"
	"m31labs.dev/cicada/internal/styles"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// styleKeyNames are the key roots in the spelling a card's starter.key uses.
var styleKeyNames = [12]string{"c", "c#", "d", "d#", "e", "f", "f#", "g", "g#", "a", "a#", "b"}

// provedScore is a score a prove test wrote into a project folder.
type provedScore struct {
	path    string
	score   *notation.Score
	project *project.Project
}

// writeProvedProject writes source as main.cicada of a new project in a
// temporary folder, makes that folder the working directory, pins imports
// the way cicada lib update does when pin is true, and loads the score. A starter project is
// created through newProjectFilesWithTemplate, the call cicada new makes; its
// default main.cicada is then replaced with the source under test.
func writeProvedProject(t *testing.T, source string, pin bool) provedScore {
	t.Helper()
	t.Chdir(t.TempDir())
	if _, err := newProjectFilesWithTemplate("proof", "", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Chdir("proof")
	path := "main.cicada"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	if pin {
		var out bytes.Buffer
		if err := libCommand([]string{"update"}, &out); err != nil {
			t.Fatalf("lib update: %v\n%s", err, out.String())
		}
	}
	score, diagnostics, err := project.LoadScore(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("%s: %s %s", path, d.Code, d.Message)
		}
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatalf("compile: %+v", diagnostics)
	}
	return provedScore{path: path, score: score, project: p}
}

// styleRequireValid runs check in process and requires every score to be valid.
func styleRequireValid(t *testing.T, path string) {
	t.Helper()
	document, err := runCheckJSON(t, path)
	if err != nil || !document.Valid {
		t.Fatalf("check %s: valid=%v err=%v diagnostics=%+v", path, document.Valid, err, document.Scores)
	}
}

// compiledLaneSwing returns the lane swing of the compiled starter in whole
// percent, by lane name, over every pattern. A lane swing that is not a whole
// percent, or that two patterns give differently, is reported as an error.
func compiledLaneSwing(p *project.Project) (map[string]int, error) {
	out := map[string]int{}
	for _, pattern := range p.Patterns {
		for lane, feel := range pattern.LaneFeel {
			if feel.SwingPercent100 == 0 {
				continue
			}
			if feel.SwingPercent100%100 != 0 {
				return nil, fmt.Errorf("pattern %s lane %s swing %d/100 %% is not a whole percent", pattern.ID, lane, feel.SwingPercent100)
			}
			percent := int(feel.SwingPercent100) / 100
			if other, ok := out[lane]; ok && other != percent {
				return nil, fmt.Errorf("lane %s has swing %d %% in one pattern and %d %% in another", lane, other, percent)
			}
			out[lane] = percent
		}
	}
	return out, nil
}

// requireStarterFields compares the card's starter fields with the compiled
// score: tempo, key, the swing of every pattern, and lane swing.
func requireStarterFields(t *testing.T, card styles.StyleCard, p *project.Project) {
	t.Helper()
	s := card.Starter
	if p.TempoMilli != s.TempoBPM*1000 {
		t.Errorf("tempo %d milli-BPM, card says %d BPM", p.TempoMilli, s.TempoBPM)
	}
	if got := fmt.Sprintf("%s %s", styleKeyNames[p.Key.Root%12], p.Key.Scale); got != s.Key {
		t.Errorf("key %q, card says %q", got, s.Key)
	}
	if len(p.Patterns) == 0 {
		t.Error("the starter has no patterns")
	}
	for _, pattern := range p.Patterns {
		if int(pattern.SwingPercent100) != s.SwingPercent*100 {
			t.Errorf("pattern %s swing %d/100 %%, card says %d %%", pattern.ID, pattern.SwingPercent100, s.SwingPercent)
		}
	}
	got, err := compiledLaneSwing(p)
	if err != nil {
		t.Error(err)
	}
	// Both directions: a starter with lane swing under a card that declares
	// none fails, and a card that declares lane swing over a plain starter fails.
	if len(got) == 0 && len(s.LaneSwingPercent) == 0 {
		return
	}
	if !reflect.DeepEqual(got, s.LaneSwingPercent) {
		t.Errorf("compiled lane swing %v, card says %v", got, s.LaneSwingPercent)
	}
}

// styleRenderedSamples renders bars bars of the score as 32-bit float WAV and
// returns the samples and the render report.
func styleRenderedSamples(t *testing.T, score *notation.Score, bars int) ([]float32, render.Report) {
	t.Helper()
	var wav bytes.Buffer
	report, err := render.WAV(score, render.Options{SampleRate: 48000, Bits: 32, Bars: bars, TailSec: 0}, &wav)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	return styleFloatWAVSamples(t, wav.Bytes()), report
}

// styleFloatWAVSamples reads the samples of a 32-bit IEEE float WAV.
func styleFloatWAVSamples(t *testing.T, data []byte) []float32 {
	t.Helper()
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		t.Fatal("render did not write a WAV")
	}
	float := false
	for at := 12; at+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[at+4 : at+8]))
		body := data[at+8:]
		if size > len(body) {
			size = len(body)
		}
		switch string(data[at : at+4]) {
		case "fmt ":
			float = size >= 2 && binary.LittleEndian.Uint16(body[:2]) == 3
		case "data":
			if !float {
				t.Fatal("render did not write 32-bit float samples")
			}
			samples := make([]float32, size/4)
			for i := range samples {
				samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(body[i*4:]))
			}
			return samples
		}
		at += 8 + size + size%2
	}
	t.Fatal("WAV has no data chunk")
	return nil
}

func requireFiniteAbove(t *testing.T, samples []float32, floorDBFS float64) {
	t.Helper()
	if len(samples) == 0 {
		t.Fatal("render wrote no samples")
	}
	peak := 0.0
	for i, sample := range samples {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
			t.Fatalf("sample %d is not finite", i)
		}
		peak = math.Max(peak, math.Abs(float64(sample)))
	}
	if db := 20 * math.Log10(peak); !(db > floorDBFS) {
		t.Fatalf("peak %.1f dBFS is not above %.0f dBFS", db, floorDBFS)
	}
}

// Each style's starter passes check, compiles to the tempo, key and feel its
// card states, and renders audio.
func TestStyleStartersProve(t *testing.T) {
	for _, card := range styles.Styles() {
		t.Run(card.ID, func(t *testing.T) {
			source, ok := styles.StarterSource(card.ID)
			if !ok {
				t.Fatal("no starter source")
			}
			proved := writeProvedProject(t, string(source), false)
			styleRequireValid(t, proved.path)
			requireStarterFields(t, card, proved.project)
			// Render the whole song, so the bar count is measured, not requested.
			samples, report := styleRenderedSamples(t, proved.score, 0)
			if report.Bars != card.Starter.Bars {
				t.Errorf("rendered %d bars, card says %d", report.Bars, card.Starter.Bars)
			}
			requireFiniteAbove(t, samples, -40)
		})
	}
}

// Each technique snippet passes check once its imports are pinned, and a
// snippet that proves render renders its whole song (the seed snippet is one
// bar, so a 4-bar range does not fit it) as audible audio.
func TestTechniqueSnippetsProve(t *testing.T) {
	for _, card := range styles.Techniques() {
		// Every setting a card lists appears as name = value in at least one of
		// its snippets: a snippet that uses a library name cannot write the
		// library's numbers.
		var all []string
		for _, snippet := range card.Snippets {
			if source, ok := styles.SnippetSource(card.ID, snippet.File); ok {
				all = append(all, string(source))
			}
		}
		for _, setting := range card.Settings {
			want := setting.Name + " = " + setting.Value
			found := false
			for _, source := range all {
				found = found || strings.Contains(source, want)
			}
			if !found {
				t.Errorf("technique %s: setting %q is in none of its snippets", card.ID, want)
			}
		}
		for _, snippet := range card.Snippets {
			t.Run(card.ID+"/"+snippet.File, func(t *testing.T) {
				source, ok := styles.SnippetSource(card.ID, snippet.File)
				if !ok {
					t.Fatal("no snippet source")
				}
				proved := writeProvedProject(t, string(source), len(snippet.Imports) > 0)
				styleRequireValid(t, proved.path)
				if snippet.Proves == "render" {
					samples, _ := styleRenderedSamples(t, proved.score, 0)
					requireFiniteAbove(t, samples, -60)
				}
			})
		}
	}
}

// styleBrowserRefuses reports whether the browser profile refuses the
// project: a portable feature it lacks, or a refusal while building its image
// (a master insert, too many tracks or voices, an image over the size limit).
func styleBrowserRefuses(t *testing.T, p *project.Project) bool {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	features, _ := portableFeatureRefusals(p)
	_, refusal := checkBrowser(p, root)
	return len(features) > 0 || refusal != nil
}

// native_only is measured: it is true exactly when the browser profile refuses
// the score.
func TestCardNativeOnlyMatchesBrowserProfile(t *testing.T) {
	// The helper sees both kinds of refusal: a feature the image lacks, and a
	// master chain, which only the image build refuses.
	for name, tc := range map[string]struct {
		source  string
		refused bool
	}{
		"plain":          {"cicada 2\ntempo 120\nkey a minor\ntrack kick drums {}\npattern four drums { bd: X... X... X... X... }\nscene main { kick = four }\nsong { main }\n", false},
		"master limiter": {"cicada 2\ntempo 120\nkey a minor\ntrack kick drums {}\nfx ceiling limiter { ceiling = -1dBTP }\nmaster { insert = ceiling }\npattern four drums { bd: X... X... X... X... }\nscene main { kick = four }\nsong { main }\n", true},
		"tape echo":      {"cicada 2\ntempo 120\nkey a minor\nfx echo tape { time = 1/8 }\ntrack lead acid { send echo = 0.2 }\npattern line acid { 1 . 3 . }\nscene main { lead = line }\nsong { main }\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			proved := writeProvedProject(t, tc.source, false)
			if got := styleBrowserRefuses(t, proved.project); got != tc.refused {
				t.Fatalf("styleBrowserRefuses = %v, want %v", got, tc.refused)
			}
		})
	}
	for _, card := range styles.Styles() {
		source, _ := styles.StarterSource(card.ID)
		proved := writeProvedProject(t, string(source), false)
		if got := styleBrowserRefuses(t, proved.project); got != card.Starter.NativeOnly {
			t.Errorf("style %s: native_only is %v, the browser profile refuses it: %v", card.ID, card.Starter.NativeOnly, got)
		}
	}
	for _, card := range styles.Techniques() {
		for _, snippet := range card.Snippets {
			source, _ := styles.SnippetSource(card.ID, snippet.File)
			proved := writeProvedProject(t, string(source), len(snippet.Imports) > 0)
			if got := styleBrowserRefuses(t, proved.project); got != snippet.NativeOnly {
				t.Errorf("technique %s snippet %s: native_only is %v, the browser profile refuses it: %v", card.ID, snippet.File, snippet.NativeOnly, got)
			}
		}
	}
}

// TestStyleStartersProveTheory holds every starter to the rows of its card's
// theory block: the reading with the card's profile and style finds the
// pattern and lane of each row, and the row holds exactly. The reading has no
// finding of severity warn. A card with no block is not held to anything.
func TestStyleStartersProveTheory(t *testing.T) {
	proved := 0
	for _, card := range styles.Styles() {
		if card.Theory == nil {
			continue
		}
		source, ok := styles.StarterSource(card.ID)
		if !ok {
			t.Fatalf("%s: no starter", card.ID)
		}
		score, ds := notation.Parse(source)
		for _, d := range ds {
			if d.Severity == "error" {
				t.Fatalf("%s: %s", card.ID, d.Message)
			}
		}
		report, err := scoretheory.Read(score, scoretheory.Options{Profile: card.Theory.Profile, Style: card.ID})
		if err != nil {
			t.Fatalf("%s: %v", card.ID, err)
		}
		if report.Profile != card.Theory.Profile {
			t.Errorf("%s: read with profile %s, card says %s", card.ID, report.Profile, card.Theory.Profile)
		}
		for _, row := range card.Theory.Rows {
			found := false
			for _, x := range report.Rhythms {
				if x.Pattern != row.Pattern || x.Lane != row.Lane {
					continue
				}
				found = true
				if !scoretheory.CardRowHolds(x, row.Is) {
					t.Errorf("%s: %s/%s is %s (row %s, class %s), the card says %s", card.ID, row.Pattern, row.Lane, x.Cell, x.Row, x.Class, row.Is)
				}
			}
			if !found {
				t.Errorf("%s: the starter has no pattern %s with lane %q", card.ID, row.Pattern, row.Lane)
			}
			proved++
		}
		for _, tl := range card.Theory.Timelines {
			declared := false
			for _, d := range report.Declared.Timelines {
				declared = declared || d.Lane == tl.Lane && d.Timeline == tl.Timeline && d.From == scoretheory.FromStyle
			}
			if !declared {
				t.Errorf("%s: the card's timeline %s on %s is not declared", card.ID, tl.Timeline, tl.Lane)
			}
		}
		for _, f := range report.Findings {
			if f.Severity == scoretheory.SeverityWarn {
				t.Errorf("%s: warn %s: %s", card.ID, f.Code, f.Message)
			}
		}
	}
	if proved == 0 {
		t.Error("no row was proved")
	}
}

// TestTheoryStyleDeclaresTimelines: the afrobeats starter with its rim row
// bent reports timeline_broken under --style afrobeats, and nothing without
// it. A flag for the same lane wins over the card.
func TestTheoryStyleDeclaresTimelines(t *testing.T) {
	source, _ := styles.StarterSource("afrobeats")
	bent := strings.Replace(string(source), "rs: x..x ..x. ..x. x...", "rs: x..x ..x. x..x ....", 1)
	if bent == string(source) {
		t.Fatal("the starter's rim row is not as the test expects")
	}
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(bent), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := func(args ...string) []string {
		code, out, errs := runTheory(append([]string{path, "--json"}, args...)...)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errs)
		}
		var doc struct {
			Findings []struct {
				Code     string `json:"code"`
				Severity string `json:"severity"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		var codes []string
		for _, f := range doc.Findings {
			if f.Code == "timeline_broken" || f.Code == "timeline_rotated" {
				codes = append(codes, f.Code+":"+f.Severity)
			}
		}
		return codes
	}
	if got := broken("--style", "afrobeats"); len(got) != 1 || got[0] != "timeline_broken:warn" {
		t.Errorf("with --style: %v", got)
	}
	if got := broken(); len(got) != 0 {
		t.Errorf("without --style: %v", got)
	}
	// A flag for the same lane wins over the card: still one finding.
	if got := broken("--style", "afrobeats", "--timeline", "clave/rs=son-clave-3-2"); len(got) != 1 {
		t.Errorf("flag and card: %v", got)
	}
}
