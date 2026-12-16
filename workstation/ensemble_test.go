package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

const ensembleFixture = `cicada 2
title "Afterglow"
tempo 102
instrument tine { voice poly { out = sine(pitch)*env(gate,300ms) } }
track keys tine {}
track bells tine {}
pattern phrase performance length=3840ticks {
 note 60 at=40ticks length=705ticks velocity=80;
 note 64 at=40ticks length=709ticks velocity=87;
 note 67 at=925ticks length=1200ticks velocity=91;
}
arrange {
 place intro keys phrase { at = @1.1.1 length = 2bars }
 place outro keys phrase { at = @3.1.1 length = 2bars }
}
`

func ensembleProject(t *testing.T, src []byte) *project.Project {
	t.Helper()
	score, ds := notation.Parse(src)
	if score == nil {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	return p
}

func applyEnsemble(t *testing.T, src []byte, form string) []byte {
	t.Helper()
	fields, err := url.ParseQuery("pattern=phrase&placement=intro&" + form)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := ensemblePlan(ensembleProject(t, src), fields)
	if err != nil {
		t.Fatal(err)
	}
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: edit.Revision(src), Intents: ops}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var decoded edit.Envelope
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	result, err := edit.Apply(src, decoded, edit.Options{Compiler: planCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	return result.Source
}

func TestEnsembleEnvelope(t *testing.T) {
	for _, tc := range []struct {
		form, want string
		added      int
	}{
		{"mode=touch&start=61&end=107&accent=0&looseness=0&seed=1", "velocity=57", 0},
		{"mode=motif&operation=answer&semitones=12&delay=0", "note 72", 0},
		{"mode=guitar&preset=bridge-pick&spacing=21&mute=15&direction=alternate&drive=45&bend=30", "ampcab", 1},
		{"mode=voice&lyrics=ah-ee&harmony=7&glide=21", "bend=-21ct", 1},
		{"mode=section&players=2&spread=90&preset=bow-desk", "bow-desk-2", 2},
		{"mode=section&players=4&spread=200&preset=cane-reed", "cane-reed-4", 4},
		{"mode=conductor&first=1&last=4&start=102&end=86&low=-9&high=-4&curve=smooth&part=keys", "keys.level", 0},
		{"mode=stage&part=keys&part=bells&room=hall&center=0&width=125&depth=45", "seat_hall", 0},
	} {
		t.Run(tc.form, func(t *testing.T) {
			out := applyEnsemble(t, []byte(ensembleFixture), tc.form)
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("missing %q in %s", tc.want, out)
			}
			p := ensembleProject(t, out)
			if len(p.Tracks) != 2+tc.added || len(p.Arrange.Placements) != 2+tc.added || p.Arrange.Placements[1].Content != "phrase" {
				t.Fatal("lost source or failed to layer")
			}
			if tc.added > 0 {
				for _, pat := range p.Patterns {
					if pat.ID == "phrase" && (len(pat.Performance.Notes[0].Expressions) > 0 || pat.Performance.Notes[1].Tick != 40) {
						t.Fatal("changed shared source")
					}
				}
			}
		})
	}
}

func TestSeatingPlanRooms(t *testing.T) {
	for _, room := range []string{"booth", "studio", "hall", "stadium"} {
		t.Run(room, func(t *testing.T) {
			form := "mode=stage&part=keys&part=bells&room=" + room + "&center=0&width=120&depth=40"
			src := applyEnsemble(t, []byte(ensembleFixture), form)
			p := ensembleProject(t, src)
			if len(p.Effects) != 1 || p.Tracks[0].Mixer.Pan != -.6 || p.Tracks[1].Mixer.Pan != .6 {
				t.Fatal(string(src))
			}
			again := ensembleProject(t, applyEnsemble(t, src, form))
			if *again.Tracks[0].Mixer.Level.Number != *p.Tracks[0].Mixer.Level.Number {
				t.Fatal("repeated seating reduced the level")
			}
			ops, err := seatingPlan(p, []string{"keys", "bells"}, room, 0, 120, 40)
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range ops {
				if _, newReturn := op.(*edit.AddEffect); newReturn {
					t.Fatal("duplicate return")
				}
			}
		})
	}
}

func TestEnsembleRosterSharedSampler(t *testing.T) {
	p := &project.Project{
		Samplers: []project.Sampler{{Name: "raw", Asset: "one"}, {Name: "wood", Pack: "wind", Voices: 6}, {Name: "bows", Pack: "violin", Players: 16, Voices: 32}, {Name: "idle", Pack: "low", Players: 8, Voices: 16}},
		Tracks:   []project.Track{{ID: "solo", Kind: "wood"}, {ID: "firsts", Kind: "bows"}, {ID: "seconds", Kind: "bows"}, {ID: "other", Kind: "raw"}},
	}
	initial, _ := ensembleRoster(p, "", "/studio", "")
	if initial.Name != "wood" {
		t.Fatalf("default sampler = %s", initial.Name)
	}
	selected, roster := ensembleRoster(p, "bows", "/studio", "")
	html := gosx.RenderHTML(roster)
	if selected.Players != 16 || selected.Voices != 32 || !strings.Contains(html, "33 virtual players") || !strings.Contains(html, "Unassigned") || strings.Count(html, "aria-current=\"true\"") != 2 || strings.Contains(html, "other") {
		t.Fatalf("unexpected shared roster %s", html)
	}
}

func TestEnsembleRecordedPhrasing(t *testing.T) {
	src := []byte(strings.Replace(ensembleFixture, "instrument tine { voice poly { out = sine(pitch)*env(gate,300ms) } }", `sampler tine { pack="packs/tine/manifest.json" sha256="`+strings.Repeat("a", 64)+`" root=c4 voices=8 // keep me
 breath=0.36 }`, 1))
	form := "mode=recorded&sampler=tine&players=2&voices=8"
	out := applyEnsemble(t, src, form+"&pressure_depth=0.78&breath=0&independence=0.48")
	s := ensembleProject(t, out).Samplers[0]
	if s.Players != 2 || s.PressureDepth != .78 || s.Breath != 0 || s.Independence != .48 || !strings.Contains(string(out), "// keep me") {
		t.Fatalf("lost patch: %s", out)
	}
	again := applyEnsemble(t, out, form+"&breath=0.2")
	s = ensembleProject(t, again).Samplers[0]
	if s.PressureDepth != .78 || s.Breath != .2 || s.Independence != .48 || strings.Count(string(again), "breath") != 1 {
		t.Fatalf("lost partial edit: %s", again)
	}
	for _, bad := range []string{"2", "-0.1", "NaN", ""} {
		fields, _ := url.ParseQuery(form + "&breath=" + bad)
		if _, err := ensemblePlan(ensembleProject(t, src), fields); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
