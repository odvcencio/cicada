package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/notation"
)

func trackCompProject(t *testing.T, body string) *Project {
	t.Helper()
	score, ds := notation.Parse([]byte("cicada 2\ntempo 120\n" + body))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("notation: %+v", d)
		}
	}
	p, ds := FromScore(score)
	if p == nil {
		t.Fatalf("FromScore: %+v", ds)
	}
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("project: %+v", d)
		}
	}
	if err := ValidateProject(p); err != nil {
		t.Fatal(err)
	}
	return p
}

const trackCompBase = `
fx glue comp { threshold = -14dB ratio = 3 attack = 20ms release = 200ms makeup = 2dB }
track bass fm_bass { insert = glue }
track pad poly_keys {}
pattern line { 1 . 1 5 }
scene main { bass = line pad = line }
song { main }
`

// A compressor inserted on exactly one track resolves its five controls by the
// effect's name, to that track's own control, and by the track's name.
func TestTrackCompressorControlsResolveByEffectName(t *testing.T) {
	p := trackCompProject(t, trackCompBase)
	for _, tc := range []struct {
		path  string
		id    kernel.ParamID
		value float64
	}{
		{"glue.threshold", kernel.ParamTrackCompThreshold, -14},
		{"glue.ratio", kernel.ParamTrackCompRatio, 3},
		{"glue.attack", kernel.ParamTrackCompAttack, 20},
		{"glue.release", kernel.ParamTrackCompRelease, 200},
		{"glue.makeup", kernel.ParamTrackCompGain, 2},
	} {
		got, err := ResolveParameterPath(p, tc.path)
		if err != nil || got.ID != tc.id || got.Track != 0 || got.OwnerKind != "track" || !got.Descriptor.Live || !got.Descriptor.Automatable {
			t.Errorf("%s: %+v err=%v", tc.path, got, err)
		}
		byTrack, err := ResolveParameterPath(p, "bass."+got.Descriptor.Path)
		if err != nil || byTrack.ID != tc.id {
			t.Errorf("bass.%s: %+v err=%v", got.Descriptor.Path, byTrack, err)
		}
		found := false
		for _, a := range ParamAddresses(p) {
			if a.Address == "bass."+got.Descriptor.Path {
				found = a.Value == tc.value
			}
		}
		if !found {
			t.Errorf("bass.%s: no address with the authored value %g", got.Descriptor.Path, tc.value)
		}
	}
	if !SameParameterPath(p, "bass.comp_threshold", "glue.threshold") {
		t.Error("bass.comp_threshold and glue.threshold do not resolve alike")
	}
	// A setting that stays fixed says so, and says which are live.
	if _, err := ResolveParameterPath(p, "glue.knee"); err == nil || !strings.Contains(err.Error(), "glue.knee cannot change while the score plays") || !strings.Contains(err.Error(), "the live comp settings are threshold, ratio, attack, release, makeup and mix") {
		t.Errorf("glue.knee: %v", err)
	}
	// A track without the compressor has no control for it.
	if _, err := ResolveParameterPath(p, "pad.comp_threshold"); err == nil {
		t.Error("pad.comp_threshold resolved for a track without a compressor")
	}
}

// A compressor on two tracks, two compressors on one track, and a compressor on
// a bus keep the refusal, now naming the tracks and what to write instead.
func TestTrackCompressorControlRefusals(t *testing.T) {
	const old = "track insert controls are saved and recompiled; live automation is unavailable"
	two := trackCompProject(t, `
fx glue comp {}
track bass fm_bass { insert = glue }
track pad poly_keys { insert = glue }
pattern line { 1 . 1 5 }
scene main { bass = line pad = line }
song { main }
`)
	_, err := ResolveParameterPath(two, "glue.threshold")
	if err == nil || !strings.Contains(err.Error(), old) || !strings.Contains(err.Error(), "tracks bass, pad") || !strings.Contains(err.Error(), "declare one compressor for each track") {
		t.Errorf("a compressor on two tracks: %v", err)
	}
	both := trackCompProject(t, `
fx glue comp {}
fx peak comp { threshold = -6dB }
track bass fm_bass { insert = glue -> peak }
pattern line { 1 . 1 5 }
scene main { bass = line }
song { main }
`)
	// Two compressors on one track used to have no live control. Each now has
	// its own: the effect's position in the chain picks the slot row.
	for _, tc := range []struct {
		path  string
		stage int
		ctl   int
	}{{"glue.threshold", 0, 0}, {"peak.ratio", 1, 1}, {"glue.mix", 0, 5}} {
		got, err := ResolveParameterPath(both, tc.path)
		want, _ := kernel.FindParam(paramdefs.InsertSlotID(tc.stage, tc.ctl))
		if err != nil || got.ID != want || got.Track != 0 || got.OwnerKind != "track" {
			t.Errorf("two compressors on one track, %s: %+v err=%v, want id %d", tc.path, got, err, want)
		}
	}
	if _, err := ResolveParameterPath(both, "bass.comp_threshold"); err == nil || !strings.Contains(err.Error(), "exactly one comp insert") {
		t.Errorf("bass.comp_threshold with two compressors: %v", err)
	}
	bus := trackCompProject(t, `
fx comp comp { threshold = -10dB }
track bass fm_bass {}
pattern line { 1 . 1 5 }
scene main { bass = line }
song { main }
bus music { insert = comp }
`)
	got, err := ResolveParameterPath(bus, "comp.threshold")
	if err != nil || got.ID != kernel.ParamFxCompThreshold || got.OwnerKind != "effect" {
		t.Errorf("the music bus compressor: %+v err=%v", got, err)
	}
}

// A lane on a track compressor compiles into the engine's automation for the
// track, and the engine config carries the one compressor stage it moves.
func TestTrackCompressorLaneCompilesForTheTrack(t *testing.T) {
	p := trackCompProject(t, strings.Replace(trackCompBase, "song { main }", "automate glue.threshold {\n  @1.1.1 -6dB\n  @2.1.1 -24dB\n}\nsong { main*2 }", 1))
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	moved := 0
	for _, c := range cfg.Automation {
		if kernel.ParamID(c.Index) == kernel.ParamTrackCompThreshold {
			moved++
			if c.Track != 0 {
				t.Fatalf("lane point for track %d, want 0", c.Track)
			}
		}
	}
	if moved == 0 {
		t.Fatal("no automation points for track.comp.threshold")
	}
}

// A modulator route to a track compressor control is refused by name, in every
// build: routes reach only the rows the engine routes.
func TestTrackCompressorControlIsNotRoutable(t *testing.T) {
	score, _ := notation.Parse([]byte("cicada 2\ntempo 120\nlfo wander { rate = 1/4 }\n" + trackCompBase[:strings.Index(trackCompBase, "song")] + "mod wander -> glue.threshold depth = 3dB\nsong { main }\n"))
	_, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" && d.Code == "CICADA-ROUTE" && strings.Contains(d.Message, "comp_threshold is not a row the engine routes yet") {
			return
		}
	}
	t.Fatalf("a route to glue.threshold was not refused: diagnostics %+v", ds)
}

// A scene setting on a compressor that has no live control says why, with the
// same detail a lane or a macro gets: the tracks, or the two compressors, and
// what to write instead.
func TestSceneSettingOnAnUnusableTrackCompressorNamesWhatFailed(t *testing.T) {
	const old = "insert effect controls are fixed until the score is recompiled"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"two tracks", `
fx glue comp {}
track bass fm_bass { insert = glue }
track pad poly_keys { insert = glue }
pattern line { 1 . 1 5 }
scene main { bass = line pad = line }
scene loud { bass = line pad = line glue.threshold = -20dB }
song { main loud }
`, []string{"tracks bass, pad", "declare one compressor for each track", "bass.comp_threshold"}},
		{"a setting that stays fixed", `
fx glue comp {}
track bass fm_bass { insert = glue }
pattern line { 1 . 1 5 }
scene main { bass = line }
scene loud { bass = line glue.knee = 3dB }
song { main loud }
`, []string{"glue.knee cannot change while the score plays", "the live comp settings are threshold, ratio, attack, release, makeup and mix"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ds := notation.Parse([]byte("cicada 2\ntempo 120\n" + tc.body))
			var got string
			for _, d := range ds {
				if d.Severity == "error" {
					got += d.Message + "\n"
				}
			}
			if tc.name != "a setting that stays fixed" && !strings.Contains(got, old) {
				t.Fatalf("no refusal with %q in:\n%s", old, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("refusal lacks %q:\n%s", want, got)
				}
			}
		})
	}
}

// A compressor inserted on a track and on the music bus gets a sentence that
// names the bus.
func TestTrackCompressorAlsoOnTheMusicBusNamesTheBus(t *testing.T) {
	p := trackCompProject(t, `
fx glue comp {}
track bass fm_bass { insert = glue }
pattern line { 1 . 1 5 }
scene main { bass = line }
song { main }
bus music { insert = glue }
`)
	_, err := ResolveParameterPath(p, "glue.threshold")
	if err == nil || !strings.Contains(err.Error(), "also inserted on the music bus") {
		t.Fatalf("glue.threshold: %v", err)
	}
}

// An authored instrument that declares comp_threshold (or eq_gain) keeps the
// name as its own parameter when the track has no such insert, as before the
// compressor rows existed; with a compressor inserted, the registry row wins.
func TestInstrumentParameterShadowsInsertRowOnlyWithoutTheInsert(t *testing.T) {
	const instrument = `
instrument squeezer {
  octave = 2
  param comp_threshold = 0.5
  param eq_gain = 0.3
  voice mono { out = sine(pitch) * env(gate, 0.2s) * velocity * comp_threshold }
}
`
	plain := trackCompProject(t, instrument+`track lead squeezer {}
pattern line { 1 . 3 . 5 . 3 . }
scene main { lead = line }
automate lead.comp_threshold {
  @1.1.1 0.2
  @2.1.1 0.9
}
song { main*2 }
`)
	for _, path := range []string{"lead.comp_threshold", "lead.eq_gain"} {
		got, err := ResolveParameterPath(plain, path)
		if err != nil || strings.HasPrefix(got.Descriptor.ID, "track.") {
			t.Errorf("%s: %+v err=%v, want the instrument's own parameter", path, got, err)
		}
	}
	withInsert := trackCompProject(t, instrument+`fx glue comp {}
track lead squeezer { insert = glue }
pattern line { 1 . 3 . 5 . 3 . }
scene main { lead = line }
song { main }
`)
	got, err := ResolveParameterPath(withInsert, "lead.comp_threshold")
	if err != nil || got.ID != kernel.ParamTrackCompThreshold {
		t.Errorf("with a compressor inserted: %+v err=%v, want the track row", got, err)
	}
}

// Automatic makeup is not a number: the track's gain address reports no value
// for it instead of 0 dB, which a host would hand back as a committed value.
func TestAutomaticMakeupHasNoCommittedGainValue(t *testing.T) {
	auto := trackCompProject(t, strings.Replace(trackCompBase, "makeup = 2dB", "makeup = auto", 1))
	fixed := trackCompProject(t, trackCompBase)
	value := func(p *Project) any {
		for _, a := range ParamAddresses(p) {
			if a.Address == "bass.comp_gain" {
				return a.Value
			}
		}
		t.Fatal("no bass.comp_gain address")
		return nil
	}
	if got := value(auto); got != nil {
		t.Errorf("automatic makeup is reported as %v, want no value", got)
	}
	if got := value(fixed); got != 2.0 {
		t.Errorf("a written makeup of 2 dB is reported as %v", got)
	}
}
