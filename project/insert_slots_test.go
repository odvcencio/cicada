package project

import (
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const slotChain = `
fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }
fx glue comp { threshold = -20dB ratio = 3 }
fx sweep eq { type = lowpass frequency = 18kHz q = 0.7 }
track pad poly_keys { insert = tone -> glue -> sweep }
track bass fm_bass {}
pattern line { 1 . 1 5 }
scene main { pad = line bass = line }
song { main }
`

func slotID(t *testing.T, stage, control int) kernel.ParamID {
	t.Helper()
	id, ok := kernel.FindParam(paramdefs.InsertSlotID(stage, control))
	if !ok {
		t.Fatalf("no kernel row for stage %d control %d", stage, control)
	}
	return id
}

// The second EQ of a chain has no by-kind row, so the effect's position in the
// chain picks the slot, with the unit and range of an EQ's frequency.
func TestInsertSlotResolves(t *testing.T) {
	p := trackCompProject(t, slotChain)
	got, err := ResolveParameterPath(p, "sweep.frequency")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != slotID(t, 2, 0) || got.Track != 0 || got.OwnerKind != "track" || got.Owner != "pad" {
		t.Errorf("sweep.frequency resolved to %+v", got)
	}
	d := got.Descriptor
	if d.Unit != "Hz" || d.Min != 10 || d.Max != 19845 || !d.Live || !d.Automatable {
		t.Errorf("descriptor %+v", d)
	}
	for path, want := range map[string]kernel.ParamID{"sweep.q": slotID(t, 2, 1), "sweep.gain": slotID(t, 2, 2), "tone.frequency": slotID(t, 0, 0), "glue.mix": slotID(t, 1, 5)} {
		r, err := ResolveParameterPath(p, path)
		if err != nil || r.ID != want {
			t.Errorf("%s: id %d err %v, want %d", path, r.ID, err, want)
		}
	}
	// A slot row has no path of its own.
	for _, path := range []string{"pad.insert_s2_c0", "pad.insert.track.s2.c0"} {
		if r, err := ResolveParameterPath(p, path); err == nil {
			t.Errorf("%s resolved: %+v", path, r)
		}
	}
	// The value is checked in the control's unit and range.
	if _, err := parseParameterValue(d, "400Hz"); err != nil {
		t.Errorf("400Hz: %v", err)
	}
	if _, err := parseParameterValue(d, "25000Hz"); err == nil {
		t.Error("25000Hz was accepted for an EQ frequency")
	}
	if _, err := parseParameterValue(d, "3dB"); err == nil {
		t.Error("3dB was accepted for an EQ frequency")
	}
}

// Every path that resolved before resolves to the same row as before.
func TestInsertSlotLegacyPathsUnchanged(t *testing.T) {
	p := trackCompProject(t, `
fx tone eq {}
fx glue comp {}
fx grit drive {}
fx amp1 ampcab {}
fx wide chorus {}
track pad poly_keys { insert = tone -> glue -> grit -> amp1 -> wide }
track bass fm_bass { insert = boost }
fx boost drive {}
pattern line { 1 . 1 5 }
scene main { pad = line bass = line }
song { main }
`)
	for path, want := range map[string]kernel.ParamID{
		"glue.threshold":    kernel.ParamTrackCompThreshold,
		"glue.makeup":       kernel.ParamTrackCompGain,
		"pad.comp_ratio":    kernel.ParamTrackCompRatio,
		"tone.frequency":    kernel.ParamTrackEqFrequency,
		"tone.gain":         kernel.ParamTrackEqGain,
		"pad.eq_q":          kernel.ParamTrackEqQ,
		"grit.gain":         kernel.ParamTrackDriveGain,
		"pad.drive_mix":     kernel.ParamTrackDriveMix,
		"amp1.tone":         kernel.ParamAmpTone,
		"pad.amp_output":    kernel.ParamAmpOutput,
		"wide.rate":         kernel.ParamChorusRate,
		"pad.chorus_spread": kernel.ParamChorusSpread,
		"boost.gain":        kernel.ParamFxDriveGain, // a track's only insert, a drive: the global drive rows
	} {
		got, err := ResolveParameterPath(p, path)
		if err != nil || got.ID != want {
			t.Errorf("%s: id %d (%s) err %v, want %d (%s)", path, got.ID, kernel.Params[got.ID].Name, err, want, kernel.Params[want].Name)
		}
	}
	if !SameParameterPath(p, "pad.comp_threshold", "glue.threshold") {
		t.Error("pad.comp_threshold and glue.threshold are not one control")
	}
	if !SameParameterPath(p, "pad.amp_drive", "amp1.drive") {
		t.Error("pad.amp_drive and amp1.drive are not one control")
	}
}

// Two effects of one kind on a track: each is addressable by its own name.
func TestInsertSlotTwoOfOneKind(t *testing.T) {
	p := trackCompProject(t, `
fx glue comp { threshold = -14dB }
fx peak comp { threshold = -6dB }
fx lo eq { frequency = 200Hz }
fx hi eq { frequency = 5kHz }
track pad poly_keys { insert = lo -> glue -> hi -> peak }
pattern line { 1 . 1 5 }
scene main { pad = line }
song { main }
`)
	for path, want := range map[string]kernel.ParamID{
		"lo.frequency": slotID(t, 0, 0), "glue.threshold": slotID(t, 1, 0), "hi.frequency": slotID(t, 2, 0), "peak.threshold": slotID(t, 3, 0), "peak.makeup": slotID(t, 3, 4),
	} {
		got, err := ResolveParameterPath(p, path)
		if err != nil || got.ID != want {
			t.Errorf("%s: id %d err %v, want %d", path, got.ID, err, want)
		}
	}
	// The by-kind spelling of a track with two of a kind stays refused.
	if _, err := ResolveParameterPath(p, "pad.eq_frequency"); err == nil {
		t.Error("pad.eq_frequency resolved with two EQs on the track")
	}
	values := map[string]any{}
	for _, a := range ParamAddresses(p) {
		values[a.Address] = a.Value
		if strings.HasPrefix(a.Address, "peak.") && (a.Track != "pad" || a.Param != paramdefs.InsertSlotID(3, mapIndex(a.Address))) {
			t.Errorf("address %+v", a)
		}
	}
	if values["glue.threshold"] != -14.0 || values["peak.threshold"] != -6.0 || values["lo.frequency"] != 200.0 || values["hi.frequency"] != 5000.0 {
		t.Errorf("authored values: %v", values)
	}
}

func mapIndex(address string) int {
	index, _ := paramdefs.InsertControlIndex("comp", strings.TrimPrefix(address, "peak."))
	return index
}

// The refusals say what failed and what to write.
func TestInsertSlotRefusals(t *testing.T) {
	check := func(name string, p *Project, path string, want ...string) {
		t.Helper()
		_, err := ResolveParameterPath(p, path)
		if err == nil {
			t.Errorf("%s: %s resolved", name, path)
			return
		}
		pe, ok := err.(*PathError)
		if !ok || pe.Code != "CICADA-UNSUPPORTED" {
			t.Errorf("%s: code of %v", name, err)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", name, err, w)
			}
		}
	}
	shared := trackCompProject(t, `
fx tone eq {}
track chords poly_keys { insert = tone }
track bass fm_bass { insert = tone }
pattern line { 1 . 1 5 }
scene main { chords = line bass = line }
song { main }
`)
	check("shared", shared, "tone.frequency", "effect tone is inserted on tracks chords and bass; a live control needs one owner. Declare one effect for each track", "chords.eq_frequency")
	gate := trackCompProject(t, `
fx chop gate {}
fx sweep eq {}
track chords poly_keys { insert = chop -> sweep }
pattern line { 1 . 1 5 }
scene main { chords = line }
song { main }
`)
	check("gate", gate, "chop.threshold", "effect chop is a gate, which has no live controls yet", "lookahead", "the live kinds are eq, drive, comp, ampcab, chorus, delay and reverb")
	check("type", gate, "sweep.type", "sweep.type cannot change while the score plays", "the live eq settings are frequency, q and gain of band 1")
	check("band two", gate, "sweep.band2_gain", "only band 1 of an EQ is live")
	master := trackCompProject(t, `
fx lim limiter {}
track chords poly_keys {}
pattern line { 1 . 1 5 }
scene main { chords = line }
song { main }
master { insert = lim }
`)
	check("master", master, "lim.ceiling", "master effect controls are fixed until the score is recompiled")
	// A dynamic EQ and an EQ on the mid channel have no live controls.
	dyn := trackCompProject(t, `
fx duck eq { dyn_range = 6dB dyn_thresh = -24dB }
fx other eq {}
track chords poly_keys { insert = duck -> other }
pattern line { 1 . 1 5 }
scene main { chords = line }
song { main }
`)
	check("dynamic EQ", dyn, "duck.frequency", "no live controls")
}

// A modulator route to a slot is refused by name.
func TestInsertSlotRouteIsRefused(t *testing.T) {
	score := "cicada 2\ntempo 120\nlfo wander { rate = 1/4 }\n" + slotChain[:strings.Index(slotChain, "song")] + "mod wander -> sweep.frequency depth = 300Hz\nsong { main }\n"
	parsed, _ := notation.Parse([]byte(score))
	_, ds := FromScore(parsed)
	for _, d := range ds {
		if d.Severity == "error" && d.Code == "CICADA-ROUTE" && strings.Contains(d.Message, "a route cannot move sweep.frequency yet; lanes, scene settings and macros can") {
			return
		}
	}
	t.Fatalf("a route to sweep.frequency was not refused by name: %+v", ds)
}

// Every kind's table, by name: ParamAddresses lists each live setting under the
// effect's name with the value the score writes, on the slot or the by-kind
// row, so a host restores the right control after a preview. Two effects of
// each kind on a track put every kind on slots.
func TestInsertSlotAddressesCarryTheAuthoredValues(t *testing.T) {
	type setting struct {
		name, text string
		want       float64
	}
	byKind := map[string][]setting{
		"eq":     {{"frequency", "3kHz", 3000}, {"q", "2.5", 2.5}, {"gain", "-4dB", -4}},
		"drive":  {{"gain", "9dB", 9}, {"tone", "5kHz", 5000}, {"mix", "0.6", .6}},
		"comp":   {{"threshold", "-33dB", -33}, {"ratio", "6", 6}, {"attack", "22ms", 22}, {"release", "330ms", 330}, {"makeup", "3dB", 3}, {"mix", "0.7", .7}},
		"ampcab": {{"drive", "0.45", .45}, {"tone", "0.65", .65}, {"output", "-3dB", -3}},
		"chorus": {{"rate", "1.5Hz", 1.5}, {"depth", "4ms", 4}, {"spread", "0.8", .8}, {"mix", "0.35", .35}},
		"delay":  {{"feedback", "0.55", .55}, {"mix", "0.45", .45}, {"damp", "7kHz", 7000}, {"width", "0.9", .9}},
		"reverb": {{"mix", "0.4", .4}, {"decay", "3000ms", 3000}, {"damp", "9kHz", 9000}, {"size", "1.2", 1.2}, {"predelay", "30ms", 30}, {"highpass", "200Hz", 200}},
	}
	var source strings.Builder
	var chains = map[string][]string{"a": nil, "b": nil, "c": nil}
	where := map[string]string{"eq": "a", "drive": "a", "comp": "a", "delay": "a", "ampcab": "b", "chorus": "b", "reverb": "c"}
	for kind, settings := range byKind {
		for _, copy := range []string{"1", "2"} {
			name := kind + copy
			source.WriteString("fx " + name + " " + kind + " {")
			for _, s := range settings {
				source.WriteString(" " + s.name + " = " + s.text)
			}
			source.WriteString(" }\n")
			chains[where[kind]] = append(chains[where[kind]], name)
		}
	}
	// Eight stages at most on a track: a holds eq, drive, comp and delay (8).
	for _, track := range []string{"a", "b", "c"} {
		source.WriteString("track " + track + " poly_keys { insert = " + strings.Join(chains[track], " -> ") + " }\n")
	}
	source.WriteString("pattern line { 1 . 1 5 }\nscene main { a = line b = line c = line }\nsong { main }\n")
	p := trackCompProject(t, source.String())
	values := map[string]ParamAddress{}
	for _, a := range ParamAddresses(p) {
		values[a.Address] = a
	}
	checked := 0
	for track, names := range chains {
		for stage, name := range names {
			kind := strings.TrimRight(name, "12")
			for control, s := range byKind[kind] {
				address := name + "." + s.name
				got, ok := values[address]
				if !ok {
					t.Errorf("no address %s", address)
					continue
				}
				if got.Track != track || got.Param != paramdefs.InsertSlotID(stage, control) || got.Value != s.want {
					t.Errorf("%s: %+v, want track %s row %s value %g", address, got, track, paramdefs.InsertSlotID(stage, control), s.want)
				}
				resolved, err := ResolveParameterPath(p, address)
				if err != nil || resolved.Descriptor.ID != got.Param {
					t.Errorf("%s resolves to %+v (%v), not the address's row", address, resolved.Descriptor.ID, err)
				}
				// The score writes the value in the unit and range of the row.
				if _, err := parseParameterValue(resolved.Descriptor, s.text); err != nil {
					t.Errorf("%s = %s: %v", address, s.text, err)
				}
				checked++
			}
		}
	}
	if checked != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("checked %d settings", checked)
	}
	// No global effect row stands for an effect inserted on a track.
	for _, a := range ParamAddresses(p) {
		if strings.HasPrefix(a.Param, "fx.") && a.Track == "" {
			for _, names := range chains {
				for _, name := range names {
					if strings.HasPrefix(a.Address, name+".") {
						t.Errorf("a global row stands for %s: %+v", a.Address, a)
					}
				}
			}
		}
	}
}

// A lane, a scene setting and a macro on a slot reach the compiled engine
// configuration, on the track of the effect.
func TestInsertSlotLaneSceneAndMacroCompile(t *testing.T) {
	source := strings.Replace(slotChain, "song { main }", `scene drop { pad = line bass = line glue.mix = 0.5 }
automate sweep.frequency {
  @1.1.1 400Hz
  @5.1.1 18kHz smooth
}
live { macro air -> sweep.gain -12dB..6dB }
song { main*4 drop*4 }`, 1)
	p := trackCompProject(t, source)
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	want := slotID(t, 2, 0)
	lane := 0
	for _, c := range cfg.Automation {
		if kernel.ParamID(c.Index) == want {
			lane++
			if c.Track != 0 {
				t.Errorf("lane on track %d", c.Track)
			}
		}
	}
	if lane < 2 {
		t.Errorf("%d points for the sweep lane", lane)
	}
	found := false
	for _, scene := range cfg.Scenes {
		for _, s := range scene.Settings {
			if s.ID == slotID(t, 1, 5) && s.Track == 0 && s.Value == .5 {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("scene setting missing: %+v", cfg.Scenes)
	}
	macro := false
	for _, m := range cfg.MacroMappings {
		if kernel.ParamID(m.Param) == slotID(t, 2, 2) && m.Min == -12 && m.Max == 6 {
			macro = true
		}
	}
	if !macro {
		t.Errorf("macro mapping missing: %+v", cfg.MacroMappings)
	}
	if got, _ := engine.InsertSlotControls(cfg.Track[0].InsertChain[2]); got != 3 {
		t.Errorf("stage 2 has %d controls", got)
	}
}

// Every setting that cicada params claims is live plays: a scene
// setting on each of the 58 settings of two effects of each of seven kinds, a
// lane on the second effect's 29 and a macro on 16 of them, compile, run for four bars
// and fault nothing.
func TestInsertSlotEveryClaimedSettingPlays(t *testing.T) {
	chains := map[string][]string{"a": nil, "b": nil, "c": nil}
	where := map[string]string{"eq": "a", "drive": "a", "comp": "a", "delay": "a", "ampcab": "b", "chorus": "b", "reverb": "c"}
	var effects, lanes, scene, macros strings.Builder
	macroCount := 0
	text := func(unit string, v float64) string {
		switch unit {
		case "Hz", "ms", "dB":
			return fmt.Sprintf("%.6g%s", v, unit)
		}
		return fmt.Sprintf("%.6g", v)
	}
	for _, kind := range paramdefs.InsertKinds() {
		for _, copy := range []string{"1", "2"} {
			name := kind.Kind + copy
			effects.WriteString("fx " + name + " " + kind.Kind + " {}\n")
			chains[where[kind.Kind]] = append(chains[where[kind.Kind]], name)
			for _, c := range kind.Controls {
				low, high := c.Min+.2*(c.Max-c.Min), c.Min+.7*(c.Max-c.Min)
				if copy == "2" { // a score holds at most 32 lanes
					fmt.Fprintf(&lanes, "automate %s.%s {\n  @1.1.1 %s\n  @3.1.1 %s smooth\n}\n", name, c.Name, text(c.Unit, low), text(c.Unit, high))
				}
				fmt.Fprintf(&scene, "  %s.%s = %s\n", name, c.Name, text(c.Unit, high))
				if copy == "2" && macroCount < 16 {
					fmt.Fprintf(&macros, "  macro m%d -> %s.%s %s..%s\n", macroCount, name, c.Name, text(c.Unit, low), text(c.Unit, high))
					macroCount++
				}
			}
		}
	}
	var source strings.Builder
	source.WriteString(effects.String())
	for _, track := range []string{"a", "b", "c"} {
		source.WriteString("track " + track + " poly_keys { insert = " + strings.Join(chains[track], " -> ") + " }\n")
	}
	source.WriteString("pattern line { [1 3 5] - - - . . 1 . }\nscene main { a = line b = line c = line }\nscene drop {\n a = line b = line c = line\n" + scene.String() + "}\n")
	source.WriteString(lanes.String())
	source.WriteString("live {\n" + macros.String() + "}\nsong { main*2 drop*2 }\n")
	p := trackCompProject(t, source.String())
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.MacroMappings) != 16 {
		t.Fatalf("%d macro mappings", len(cfg.MacroMappings))
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	for range 48_000 * 8 / 128 { // four bars at 120 BPM
		e.Render(l[:], r[:])
	}
	var m cmd.Message
	for e.Poll(&m) {
		if m.Kind == cmd.Fault {
			t.Fatalf("fault %d", m.A)
		}
	}
	if !e.Playing() {
		t.Fatal("playback stopped")
	}
}

// An inserted delay or reverb that writes no mix plays at 0.25, not at the
// kind's own default of 1: the address and the restore value are the compiled
// 0.25, so a preview that ends puts back what plays. This is the one derived
// default among the live kinds; a compressor's automatic makeup is the other
// automatic value, and it lists no number.
func TestInsertSlotDerivedDefaultsAreTheCompiledOnes(t *testing.T) {
	p := trackCompProject(t, `
fx echo delay {}
fx echo2 delay { mix = 0.6 }
fx room reverb {}
fx room2 reverb {}
fx glue comp { makeup = auto }
fx glue2 comp { makeup = 3dB }
track a poly_keys { insert = echo -> echo2 -> glue -> glue2 }
track b poly_keys { insert = room -> room2 }
pattern line { 1 . 1 5 }
scene main { a = line b = line }
song { main }
`)
	values := map[string]any{}
	for _, a := range ParamAddresses(p) {
		values[a.Address] = a.Value
	}
	if values["echo.mix"] != 0.25 || values["echo2.mix"] != 0.6 || values["room.mix"] != 0.25 {
		t.Errorf("mix values: %v %v %v", values["echo.mix"], values["echo2.mix"], values["room.mix"])
	}
	if v, ok := values["glue.makeup"]; !ok || v != nil {
		t.Errorf("automatic makeup lists %v (present %v), want no number", v, ok)
	}
	if values["glue2.makeup"] != 3.0 {
		t.Errorf("written makeup lists %v", values["glue2.makeup"])
	}
}

// What a route to each kind of inserted setting is told, word for word: the
// legacy sentence belongs to a send return only.
func TestRouteToInsertedSettingsSaysWhyItIsRefused(t *testing.T) {
	const head = "cicada 2\ntempo 120\nlfo drift { rate = 1/4 }\nfx tone eq {}\nfx sweep eq {}\nfx glue comp {}\nfx echo delay {}\nfx room reverb {}\nfx hall reverb {}\nfx cab ampcab {}\nfx wide chorus {}\n"
	const tail = "pattern line { 1 . 1 5 }\nscene main { bass = line b2 = line }\nsong { main }\n"
	score := head + "track bass fm_bass { insert = tone -> sweep -> glue -> echo -> room -> cab -> wide }\ntrack b2 fm_bass { send hall = -12dB }\n" + tail
	cases := []struct{ route, want string }{
		{"glue.threshold depth = 3dB", "comp_threshold is not a row the engine routes yet; routes reach track level, pan, sends and the acid voice"},
		{"cab.drive depth = 0.1", "amp_drive is not a row the engine routes yet; routes reach track level, pan, sends and the acid voice"},
		{"glue.mix depth = 0.1", "a route cannot move glue.mix yet; lanes, scene settings and macros can"},
		{"sweep.frequency depth = 100Hz", "a route cannot move sweep.frequency yet; lanes, scene settings and macros can"},
		{"echo.mix depth = 0.1", "a route cannot move echo.mix yet; lanes, scene settings and macros can"},
		{"room.decay depth = 100ms", "a route cannot move room.decay yet; lanes, scene settings and macros can"},
		{"hall.mix depth = 0.1", "hall.mix is a legacy reverb setting; every change rebuilds the effect, so a route to it is refused"},
		{"wide.mix depth = 0.1", ""},
	}
	for _, tc := range cases {
		parsed, _ := notation.Parse([]byte(strings.Replace(score, "song { main }", "mod drift -> "+tc.route+"\nsong { main }", 1)))
		_, ds := FromScore(parsed)
		got := ""
		for _, d := range ds {
			if d.Severity == "error" {
				got = d.Message
				break
			}
		}
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("mod drift -> %s: %q, want %q", tc.route, got, tc.want)
		}
	}
}

const laneBaseScore = `cicada 2
tempo 120
seed 3
fx tone eq { type = peak frequency = 1kHz q = 1 gain = 6dB }
fx glue comp { threshold = -20dB ratio = 3 makeup = 2dB }
fx grit drive { gain = 6dB tone = 8kHz }
fx sweep eq { type = peak frequency = 3kHz gain = 0dB }
fx glue2 comp { threshold = -20dB ratio = 3 mix = 0 }
fx grit2 drive { gain = 6dB mix = 0 }
track pad poly_keys { octave = 4 insert = tone -> glue -> grit }
track other poly_keys { octave = 3 insert = sweep -> glue2 -> grit2 }
pattern hold { [1 3 5] - - - - - - - [6, 1 3] - - - - - - - }
scene main { pad = hold other = stop }
automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }
song { main*4 }
`

const laneCompAfterScore = `cicada 2
tempo 120
seed 3
fx tone eq { type = peak frequency = 1kHz q = 1 gain = 6dB }
fx glue comp { threshold = -20dB ratio = 3 makeup = 2dB }
fx grit drive { gain = 6dB tone = 8kHz }
fx sweep eq { type = peak frequency = 3kHz gain = 0dB }
fx glue2 comp { threshold = -20dB ratio = 3 mix = 0 }
fx grit2 drive { gain = 6dB mix = 0 }
track pad poly_keys { octave = 4 insert = tone -> glue -> glue2 -> grit }
track other poly_keys { octave = 3 insert = sweep -> glue2 -> grit2 }
pattern hold { [1 3 5] - - - - - - - [6, 1 3] - - - - - - - }
scene main { pad = hold other = stop }
automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }
song { main*4 }
`

// A compressor lane compiles to the same controls whether the compressor is
// the track's only one (the by-kind row) or one of two (a slot): the frozen
// step range of the compressor's threshold, ratio and attack applies to both.
func TestCompressorLaneCompilesAlikeThroughASlot(t *testing.T) {
	compile := func(source string) []cmd.Command {
		p := trackCompProject(t, strings.SplitN(source, "\n", 3)[2]) // the helper writes the first two lines
		controls, err := CompileAutomation(p)
		if err != nil {
			t.Fatal(err)
		}
		return controls
	}
	for _, setting := range []string{"threshold", "ratio", "attack"} {
		lane := map[string]string{
			"threshold": "automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }",
			"ratio":     "automate glue.ratio { @1.1.1 2 @3.1.1 12 smooth }",
			"attack":    "automate glue.attack { @1.1.1 1ms @3.1.1 60ms smooth }",
		}[setting]
		one := compile(strings.Replace(laneBaseScore, "automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }", lane, 1))
		two := compile(strings.Replace(laneCompAfterScore, "automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }", lane, 1))
		if len(one) == 0 || len(one) != len(two) {
			t.Errorf("%s: %d controls with one compressor, %d with two", setting, len(one), len(two))
			continue
		}
		for i := range one {
			if one[i].Tick != two[i].Tick || one[i].Arg0 != two[i].Arg0 {
				t.Errorf("%s: control %d differs: tick %d value %#x against tick %d value %#x", setting, i, one[i].Tick, one[i].Arg0, two[i].Tick, two[i].Arg0)
				break
			}
		}
	}
}
