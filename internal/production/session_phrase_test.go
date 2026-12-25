package production

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestSessionPhraseOptInEnvelope(t *testing.T) {
	p := Presets[0]
	p.Notes = []Note{{Step: 0, Length: 3, MIDI: 60, Velocity: 110}, {Step: 8, Length: 2, MIDI: 67, Velocity: 80}}
	input := []byte(sessionFixture)
	apply := func(keep bool) (string, error) {
		t.Helper()
		env, err := SessionEdit(p, Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: keep})
		if err != nil {
			return "", err
		}
		env.Revision = edit.Revision(input)
		data, err := json.Marshal(env)
		if err != nil {
			return "", err
		}
		var decoded edit.Envelope
		if err := json.Unmarshal(data, &decoded); err != nil {
			return "", err
		}
		result, err := edit.Apply(input, decoded, edit.Options{Compiler: sessionCompiler{}})
		if err != nil {
			return "", err
		}
		return string(result.Source), nil
	}
	for _, keep := range []bool{false, true} {
		src, err := apply(keep)
		if err != nil {
			t.Fatal(err)
		}
		for _, retained := range []string{"level = -9dB", "pan = 0.2", "insert = existing", "first*4", "master { insert = safety }"} {
			if !strings.Contains(src, retained) {
				t.Fatalf("keep phrase=%t lost %q:\n%s", keep, retained, src)
			}
		}
		for _, copied := range []string{"track layer mine_" + p.Instrument, "level = " + number(p.LevelDB) + "dB", "pan = " + number(p.Pan)} {
			if !strings.Contains(src, copied) {
				t.Fatalf("keep phrase=%t failed to retain patch mix %q:\n%s", keep, copied, src)
			}
		}
		phrase := strings.Contains(src, "pattern mine_phrase")
		if phrase != keep || strings.Contains(src, "master-glue") {
			t.Fatalf("phrase opt-in changed unexpectedly (keep=%t):\n%s", keep, src)
		}
		if keep && (!strings.Contains(src, "scene mine_phrase_scene") || !strings.Contains(src, "mine_phrase_scene*2")) {
			t.Fatalf("opt-in phrase was not added to the song:\n%s", src)
		}
	}
	if _, err := SessionEdit(p, Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: true, Meter: "3/3"}); err == nil {
		t.Fatal("accepted phrase transfer in an invalid meter")
	}
	p.Notes = []Note{{Step: 0, Length: 4, MIDI: 60, Velocity: 90}, {Step: 3, Length: 2, MIDI: 64, Velocity: 80}}
	poly, err := SessionEdit(p, Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: true})
	if err != nil {
		t.Fatal(err)
	}
	poly.Revision = edit.Revision(input)
	result, err := edit.Apply(input, poly, edit.Options{Compiler: sessionCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.ParseEdition(result.Source, 2)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	var found bool
	for _, pattern := range score.Patterns {
		if pattern.Name == "mine_phrase" && pattern.Performance != nil {
			found = true
			notes := pattern.Performance.Notes
			if len(notes) != 2 || notes[0].Note != 60 || notes[0].Velocity != 90 || notes[0].Tick != 0 || notes[0].EndTick != 960 || notes[1].Note != 64 || notes[1].Tick != 720 || notes[1].EndTick != 1200 || notes[1].Velocity != 80 {
				t.Fatalf("phrase changed: %+v", notes)
			}
		}
	}
	if !found {
		t.Fatal("missing performed phrase")
	}
	conflict := strings.Replace(sessionFixture, "pattern motif", "pattern mine_phrase { c4 . }\npattern motif", 1)
	conflictPatch := Presets[0]
	env, err := SessionEdit(conflictPatch, Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: true})
	if err != nil {
		t.Fatal(err)
	}
	env.Revision = edit.Revision([]byte(conflict))
	if _, err := edit.Apply([]byte(conflict), env, edit.Options{Compiler: sessionCompiler{}}); err == nil {
		t.Fatal("accepted phrase name conflict")
	}
	trackConflict, err := SessionEdit(Presets[0], Target{Mode: "new", Track: "keys", Prefix: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	trackConflict.Revision = edit.Revision([]byte(sessionFixture))
	if _, err := edit.Apply([]byte(sessionFixture), trackConflict, edit.Options{Compiler: sessionCompiler{}}); err == nil {
		t.Fatal("accepted existing track name conflict")
	}
}

func TestSessionMasterChainSurvivesRackEnvelope(t *testing.T) {
	p := Presets[0]
	env, err := SessionEdit(p, Target{Mode: "rack", Track: "keys", Prefix: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	env.Revision = edit.Revision([]byte(sessionFixture))
	result, err := edit.Apply([]byte(sessionFixture), env, edit.Options{Compiler: sessionCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.Source), "master { insert = safety }") {
		t.Fatalf("session transfer lost the pre-existing master chain:\n%s", result.Source)
	}
}

func TestSessionMasterOptInAppendsWithoutReplacing(t *testing.T) {
	for _, mode := range []string{"new", "voice", "rack"} {
		for _, keep := range []bool{false, true} {
			track := "keys"
			if mode == "new" {
				track = "layer"
			}
			env, err := SessionEdit(Presets[0], Target{Mode: mode, Track: track, Prefix: "mine", KeepMaster: keep})
			if err != nil {
				t.Fatal(err)
			}
			env.Revision = edit.Revision([]byte(sessionFixture))
			result, err := edit.Apply([]byte(sessionFixture), env, edit.Options{Compiler: sessionCompiler{}})
			if err != nil {
				t.Fatalf("%s master=%t: %v", mode, keep, err)
			}
			src := string(result.Source)
			chain := "safety -> mine_master_glue -> mine_master_width -> mine_master_clip -> mine_master_limiter"
			if strings.Contains(src, chain) != keep || !keep && !strings.Contains(src, "master { insert = safety }") {
				t.Fatalf("%s master=%t: unexpected master chain:\n%s", mode, keep, src)
			}
		}
	}
}

func TestSessionPhraseAppendsToArrangementWithLeadingSilence(t *testing.T) {
	input := strings.Replace(sessionFixture, "song { first*4 }", "arrange { place intro keys motif { at = @1.1.1 length = 4bars } }", 1)
	p := Presets[0]
	p.Notes = []Note{{Step: 19, Length: 2, MIDI: 60, Velocity: 87}}
	env, err := SessionEdit(p, Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: true, Arrangement: true, ArrangementEnd: 15360})
	if err != nil {
		t.Fatal(err)
	}
	env.Revision = edit.Revision([]byte(input))
	result, err := edit.Apply([]byte(input), env, edit.Options{Compiler: sessionCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.ParseEdition(result.Source, 2)
	if len(ds) != 0 || score.Arrange == nil {
		t.Fatalf("invalid arrangement: %v", ds)
	}
	var placed, played bool
	for _, placement := range score.Arrange.Placements {
		if placement.Content == "mine_phrase" && placement.Track == "layer" && placement.AtTick == 15360 && placement.LengthTicks == 7680 {
			placed = true
		}
	}
	for _, pattern := range score.Patterns {
		if pattern.Name == "mine_phrase" && pattern.Performance != nil {
			played = pattern.Performance.LengthTicks == 7680 && len(pattern.Performance.Notes) == 1 && pattern.Performance.Notes[0].Tick == 4560 && pattern.Performance.Notes[0].Velocity == 87
		}
	}
	if !placed || !played {
		t.Fatalf("phrase placement or timing changed:\n%s", result.Source)
	}
}

func TestSessionPhraseUsesDestinationMeter(t *testing.T) {
	for _, tc := range []struct {
		meter string
		bar   int64
	}{{"3/4", 2880}, {"6/8", 2880}, {"5/4", 4800}, {"4/4", 3840}} {
		for _, arrangement := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/arrangement=%t", tc.meter, arrangement), func(t *testing.T) {
				source := strings.Replace(sessionFixture, "tempo 108\n", "tempo 108\nmeter "+tc.meter+"\n", 1)
				if arrangement {
					source = strings.Replace(source, "song { first*4 }", "arrange { place intro keys motif { at = 0ticks length = 1000ticks } }", 1)
				}
				score, ds := notation.ParseEdition([]byte(source), 2)
				for _, d := range ds {
					if d.Severity == "error" {
						t.Fatal(d)
					}
				}
				proj, ds := project.FromScore(score)
				if proj == nil {
					t.Fatalf("project: %v", ds)
				}
				target := Target{Mode: "new", Track: "layer", Prefix: "mine", KeepPhrase: true}
				target.SetSessionProject(proj)
				if arrangement && target.ArrangementEnd != tc.bar {
					t.Fatalf("boundary %d, want %d", target.ArrangementEnd, tc.bar)
				}
				patch := Presets[0]
				// The first occupied bar is the second one, exercising the
				// restoration of leading silence after RecordTake.
				patch.Notes = []Note{
					{Step: 19, Length: 2, MIDI: 60, Velocity: 87},
					{Step: 20, Length: 3, MIDI: 64, Velocity: 99},
					{Step: 31, Length: 1, MIDI: 72, Velocity: 110},
				}
				env, err := SessionEdit(patch, target)
				if err != nil {
					t.Fatal(err)
				}
				env.Revision = edit.Revision([]byte(source))
				result, err := edit.Apply([]byte(source), env, edit.Options{Compiler: sessionCompiler{}})
				if err != nil {
					t.Fatal(err)
				}
				// The entire transfer is one commit and restores the exact input.
				scorePath := filepath.Join(t.TempDir(), "main.cicada")
				if err := editlog.RecordApply(scorePath, []byte(source), result.Source, result.Label, "studio", "", time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				_, undone, err := editlog.PeekUndo(scorePath, result.Source)
				if err != nil || string(undone) != source {
					t.Fatalf("Undo did not restore the source: %v", err)
				}
				out, ds := notation.ParseEdition(result.Source, 2)
				for _, d := range ds {
					if d.Severity == "error" {
						t.Fatal(d)
					}
				}
				found := false
				for _, pattern := range out.Patterns {
					if pattern.Name != "mine_phrase" || pattern.Performance == nil {
						continue
					}
					found = true
					if pattern.Performance.LengthTicks != 2*tc.bar || len(pattern.Performance.Notes) != len(patch.Notes) {
						t.Fatalf("performance: %+v", pattern.Performance)
					}
					for i, n := range pattern.Performance.Notes {
						want := patch.Notes[i]
						at := (int64(want.Step)*240*tc.bar + 1920) / 3840
						end := (int64(want.Step+want.Length)*240*tc.bar + 1920) / 3840
						if n.Tick != at || n.EndTick != end || int(n.Note) != want.MIDI || int(n.Velocity) != want.Velocity {
							t.Fatalf("note %d: %+v, want %+v at %d–%d", i, n, want, at, end)
						}
					}
				}
				if !found {
					t.Fatal("missing phrase")
				}
				if arrangement {
					found := false
					for _, place := range out.Arrange.Placements {
						if place.Content == "mine_phrase" && place.AtTick == tc.bar && place.LengthTicks == 2*tc.bar {
							found = true
						}
					}
					if !found {
						t.Fatalf("missing placement: %s", result.Source)
					}
				} else if !strings.Contains(string(result.Source), "mine_phrase_scene*2") {
					t.Fatalf("missing two-bar scene: %s", result.Source)
				}
			})
		}
	}
}

func TestSessionPhraseRejectsIncompatibleArrangement(t *testing.T) {
	for _, target := range []Target{
		{Mode: "new", Track: "layer", KeepPhrase: true, Meter: "6/8", Arrangement: true, ArrangementEnd: 1000},
		{Mode: "new", Track: "layer", KeepPhrase: true, Meter: "5/4", Arrangement: true, ArrangementEnd: -1},
		{Mode: "new", Track: "layer", KeepPhrase: true, Meter: "4/3"},
	} {
		if _, err := SessionEdit(Presets[0], target); err == nil {
			t.Fatalf("accepted incompatible target %+v", target)
		}
	}
	target := Target{Mode: "rack", Track: "drum", KeepPhrase: true}
	target.SetSessionProject(&project.Project{Tracks: []project.Track{{ID: "drum", Kind: "drums"}}})
	if _, err := SessionEdit(Presets[0], target); err == nil {
		t.Fatal("accepted a drum track for pitched phrase")
	}
}
