package phrase

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestSeedFixturesAndReferenceTrace(t *testing.T) {
	for seed := uint64(0); seed < 24; seed++ {
		// The 24 checked-in fixtures are the acid reference set. They keep their
		// sound and their frozen baseline; `cicada gen --voice acid` writes them.
		params := DefaultParams()
		params.Seed, params.Key, params.Scale, params.Voice = seed, 9, Minor, "acid"
		result, err := Generate(params)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		path := filepath.Join("..", "examples", "gen", fmt.Sprintf("seed-%04d.cicada", seed))
		fixture, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal([]byte(result.Notation), fixture) {
			t.Fatalf("seed %d changed from its checked-in source fixture", seed)
		}
		// The default voice writes the same score with only the track line changed.
		params.Voice = ""
		byDefault, err := Generate(params)
		if err != nil {
			t.Fatalf("seed %d default voice: %v", seed, err)
		}
		if !strings.Contains(string(fixture), "track bass acid {}\n") {
			t.Fatalf("seed %d fixture does not name the acid voice", seed)
		}
		wantDefault := strings.Replace(string(fixture), "track bass acid {}\n", "track bass "+DefaultVoice+" {}\n", 1)
		if byDefault.Notation != wantDefault {
			t.Fatalf("seed %d: the default voice changed more than the track line:\n%s\nwant:\n%s", seed, byDefault.Notation, wantDefault)
		}
		if !reflect.DeepEqual(byDefault.Bars, result.Bars) || !reflect.DeepEqual(byDefault.Trace, result.Trace) {
			t.Fatalf("seed %d: the voice changed the bars or the draw trace", seed)
		}
	}
	params := DefaultParams()
	params.Seed, params.Key, params.Scale = 4242, 9, Minor
	result, err := Generate(params)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("..", "examples", "gen", "seed-4242.trace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var trace []Draw
	if err := json.Unmarshal(data, &trace); err != nil {
		t.Fatal(err)
	}
	if len(trace) < 8 || !reflect.DeepEqual(trace, result.Trace) {
		t.Fatal("seed 4242 draw trace changed")
	}
	wantRaw := [...]uint32{744572222, 3209802928, 3019347011, 1444383813, 3602554767, 1236057910, 546096739, 2432106775}
	for index, raw := range wantRaw {
		if trace[index].Raw != raw {
			t.Fatalf("PCG draw %d: got %d want %d", index, trace[index].Raw, raw)
		}
	}
}

func TestGenerateStructuresCompileBackToSameBars(t *testing.T) {
	for _, structure := range []Structure{A, AABA, ABAB, ABAC, AAAB} {
		for scale := Minor; scale <= MajorPent; scale++ {
			for seed := uint64(0); seed < 20; seed++ {
				params := DefaultParams()
				params.Structure, params.Scale, params.Seed = structure, scale, seed
				result, err := Generate(params)
				if err != nil {
					t.Fatalf("structure=%d scale=%d seed=%d: %v", structure, scale, seed, err)
				}
				score, diagnostics := notation.Parse([]byte(result.Notation))
				if score == nil || score.Version != 2 {
					t.Fatalf("generated source did not select edition 2: structure=%d scale=%d seed=%d\n%s", structure, scale, seed, result.Notation)
				}
				for _, diagnostic := range diagnostics {
					if diagnostic.Severity == "error" {
						t.Fatalf("generated source invalid: structure=%d scale=%d seed=%d: %+v\n%s", structure, scale, seed, diagnostic, result.Notation)
					}
				}
				if compiled, diagnostics := project.FromScore(score); compiled == nil {
					t.Fatalf("generated project invalid: structure=%d scale=%d seed=%d: %+v\n%s", structure, scale, seed, diagnostics, result.Notation)
				}
				if len(score.Song) != len(result.Bars) {
					t.Fatalf("song has %d entries for %d bars", len(score.Song), len(result.Bars))
				}
				for index, entry := range score.Song {
					actual, err := compiledScenePattern(score, entry.Scene)
					if err != nil || !reflect.DeepEqual(actual, result.Bars[index]) {
						t.Fatalf("bar %d parity: structure=%d scale=%d seed=%d error=%v\n%s", index, structure, scale, seed, err, result.Notation)
					}
				}
				if structure == AABA {
					if !reflect.DeepEqual(result.Bars[0], result.Bars[1]) || !reflect.DeepEqual(result.Bars[0], result.Bars[3]) {
						t.Fatalf("repeated A changed: structure=%d scale=%d seed=%d", structure, scale, seed)
					}
				} else if structure != A && !reflect.DeepEqual(result.Bars[0], result.Bars[2]) {
					t.Fatalf("repeated A changed: structure=%d scale=%d seed=%d", structure, scale, seed)
				}
			}
		}
	}
}

func compiledScenePattern(score *notation.Score, sceneName string) (seq.Pattern, error) {
	for _, scene := range score.Scenes {
		if scene.Name != sceneName {
			continue
		}
		for _, binding := range scene.Bindings {
			if binding.Track != "bass" {
				continue
			}
			for _, pattern := range score.Patterns {
				if pattern.Name == binding.Pattern {
					compiled, err := project.CompilePattern(score, pattern, score.Tracks[0])
					if err != nil {
						return seq.Pattern{}, err
					}
					return compiled[0].Pattern, nil
				}
			}
		}
	}
	return seq.Pattern{}, seq.Error("missing generated scene pattern")
}

func TestGenerateDefaultSeedPopulation(t *testing.T) {
	// One parallel subtest per scale, each over all 10,000 seeds. Run one
	// after another, the scales took 388 to 418 s on CI runners and over the
	// 600 s test limit on a slow one (12 December).
	tallies := make([]onsetTally, int(MajorPent)+1)
	t.Run("scales", func(t *testing.T) {
		for scale := Minor; scale <= MajorPent; scale++ {
			t.Run(scaleNames[scale], func(t *testing.T) {
				t.Parallel()
				tallies[scale] = seedPopulation(t, scale)
			})
		}
	})
	if t.Failed() {
		return
	}
	rootOnsets, totalOnsets := 0, 0
	for _, tally := range tallies {
		rootOnsets += tally.root
		totalOnsets += tally.total
	}
	rootShare := float64(rootOnsets) / float64(totalOnsets)
	if rootShare < .30 || rootShare > .45 {
		t.Fatalf("root class share %.3f outside 30–45%% over %d onsets", rootShare, totalOnsets)
	}
	t.Logf("root-class share: %.3f; all %d bars have 2–6 accents", rootShare, 4*10_000*len(tallies))
}

// onsetTally counts root-class onsets and all onsets.
type onsetTally struct{ root, total int }

// seedPopulation checks every default-parameter phrase of one scale and
// returns its onset counts.
func seedPopulation(t *testing.T, scale Scale) onsetTally {
	t.Helper()
	rootOnsets, totalOnsets := 0, 0
	for seed := uint64(0); seed < 10_000; seed++ {
		params := DefaultParams()
		params.Scale, params.Seed = scale, seed
		p, err := normalize(params)
		if err != nil {
			t.Fatal(err)
		}
		result, err := Generate(params)
		if err != nil {
			t.Fatalf("scale=%d seed=%d: %v", scale, seed, err)
		}
		if len(result.Bars) != 4 || result.Notation == "" || len(result.Trace) == 0 {
			t.Fatalf("incomplete result: scale=%d seed=%d", scale, seed)
		}
		for index := range result.Bars {
			if err := result.Bars[index].Validate(); err != nil {
				t.Fatalf("invalid bar %d: scale=%d seed=%d: %v", index, scale, seed, err)
			}
			bar := result.Bars[index]
			activeCells, accents, rootSeen := 0, 0, false
			previousPitch := -1
			for stepIndex := uint8(0); stepIndex < bar.Len; stepIndex++ {
				step, err := seq.UnpackStep(bar.Steps[stepIndex])
				if err != nil {
					t.Fatalf("bar %d step %d: %v", index, stepIndex, err)
				}
				if step.Slide {
					next, err := seq.UnpackStep(bar.Steps[(stepIndex+1)%bar.Len])
					if err != nil || !next.Gate {
						t.Fatalf("slide into rest: scale=%d seed=%d bar=%d step=%d", scale, seed, index, stepIndex)
					}
				}
				if !step.Gate {
					continue
				}
				activeCells++
				if step.Tie {
					continue
				}
				if step.Accent {
					accents++
				}
				if step.Note%12 == params.Key {
					rootSeen = true
				}
				if previousPitch >= 0 && abs(int(step.Note)-previousPitch) > 12 {
					t.Fatalf("wide interval: scale=%d seed=%d bar=%d step=%d", scale, seed, index, stepIndex)
				}
				previousPitch = int(step.Note)
			}
			if delta := activeCells - onsetTarget(int(p.Steps), int(p.density)); delta < -1 || delta > 1 || !rootSeen {
				t.Fatalf("distribution gate: scale=%d seed=%d bar=%d active cells=%d root=%t", scale, seed, index, activeCells, rootSeen)
			}
			if accents < 2 || accents > 6 {
				t.Fatalf("accent distribution: scale=%d seed=%d bar=%d accents=%d", scale, seed, index, accents)
			}
		}
		base, _, err := buildBaseBar(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, note := range base {
			if note.active && !note.tie {
				totalOnsets++
				if note.class == classRoot {
					rootOnsets++
				}
			}
		}
	}
	return onsetTally{root: rootOnsets, total: totalOnsets}
}

func TestDefaultStructureAccentRepairPreservesDrawTrace(t *testing.T) {
	params := DefaultParams()
	params.Seed, params.Scale = 97, Minor
	p, err := normalize(params)
	if err != nil {
		t.Fatal(err)
	}
	base, baseTrace, err := buildBaseBar(p)
	if err != nil {
		t.Fatal(err)
	}
	rawB, mutateTrace, err := mutateNotes(base, p.Seed^0xB, []Op{{Kind: NudgeDegree}, {Kind: ToggleAccent}, {Kind: ToggleSlide}}, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	rawAccents := 0
	for _, note := range rawB {
		if note.active && !note.tie && note.accent {
			rawAccents++
		}
	}
	if rawAccents != 1 {
		t.Fatalf("seed 97 raw B accents = %d, want 1", rawAccents)
	}
	result, err := Generate(params)
	if err != nil {
		t.Fatal(err)
	}
	wantTrace := append(baseTrace, mutateTrace...)
	if !reflect.DeepEqual(result.Trace, wantTrace) {
		t.Fatal("accent repair changed the seeded draw trace")
	}
	accents := 0
	for stepIndex := uint8(0); stepIndex < result.Bars[2].Len; stepIndex++ {
		step, err := seq.UnpackStep(result.Bars[2].Steps[stepIndex])
		if err != nil {
			t.Fatal(err)
		}
		if step.Gate && !step.Tie && step.Accent {
			accents++
		}
	}
	if accents != 2 {
		t.Fatalf("seed 97 repaired B accents = %d, want 2", accents)
	}
}
