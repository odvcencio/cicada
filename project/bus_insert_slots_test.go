package project

import (
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const busChain = `
fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }
fx glue comp { threshold = -20dB ratio = 3 }
fx sweep eq { type = lowpass frequency = 18kHz q = 0.7 }
fx other eq {}
bus first { insert = other }
bus drums { insert = tone -> glue -> sweep }
track bass fm_bass { out = drums }
track pad poly_keys {}
pattern line { 1 . 1 5 }
scene main { bass = line pad = line }
song { main }
`

func busSlotID(t *testing.T, stage, control int) kernel.ParamID {
	t.Helper()
	id, ok := kernel.FindParam(paramdefs.InsertBusSlotID(stage, control))
	if !ok {
		t.Fatalf("no kernel row for bus stage %d control %d", stage, control)
	}
	return id
}

// An effect on exactly one group bus resolves to the bus's slot row by its
// position in the bus's chain, with the bus's index in the track byte and the
// setting's own unit and range.
func TestBusInsertSlotResolves(t *testing.T) {
	p := trackCompProject(t, busChain)
	got, err := ResolveParameterPath(p, "sweep.frequency")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != busSlotID(t, 2, 0) || got.Track != 1 || got.OwnerKind != "bus" || got.Owner != "drums" {
		t.Errorf("sweep.frequency resolved to %+v", got)
	}
	if d := got.Descriptor; d.Scope != "bus" || d.Unit != "Hz" || d.Min != 10 || d.Max != 19845 || !d.Live || !d.Automatable {
		t.Errorf("descriptor %+v", d)
	}
	for path, want := range map[string]struct {
		id  kernel.ParamID
		bus uint8
	}{"tone.frequency": {busSlotID(t, 0, 0), 1}, "glue.mix": {busSlotID(t, 1, 5), 1}, "glue.threshold": {busSlotID(t, 1, 0), 1}, "other.gain": {busSlotID(t, 0, 2), 0}} {
		r, err := ResolveParameterPath(p, path)
		if err != nil || r.ID != want.id || r.Track != want.bus {
			t.Errorf("%s: %+v err %v, want id %d bus %d", path, r, err, want.id, want.bus)
		}
	}
	// A slot row has no path of its own, on a bus or under the music bus.
	for _, path := range []string{"drums.insert_s2_c0", "music.insert_s2_c0", "drums.insert.bus.s2.c0"} {
		if r, err := ResolveParameterPath(p, path); err == nil {
			t.Errorf("%s resolved: %+v", path, r)
		}
	}
	if _, err := parseParameterValue(got.Descriptor, "400Hz"); err != nil {
		t.Errorf("400Hz: %v", err)
	}
	if _, err := parseParameterValue(got.Descriptor, "25000Hz"); err == nil {
		t.Error("25000Hz was accepted for an EQ frequency")
	}
}

// The refusals say what failed and what to write: one code, the effect named.
func TestBusInsertSlotRefusals(t *testing.T) {
	check := func(source, path string, want ...string) {
		t.Helper()
		p := trackCompProject(t, source)
		_, err := ResolveParameterPath(p, path)
		if err == nil {
			t.Errorf("%s resolved", path)
			return
		}
		if pe, ok := err.(*PathError); !ok || pe.Code != "CICADA-UNSUPPORTED" {
			t.Errorf("%s: code of %v", path, err)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", path, err, w)
			}
		}
	}
	tail := "track bass fm_bass { out = a }\npattern line { 1 . 1 5 }\nscene main { bass = line }\nsong { main }\n"
	check("fx tone eq {}\nbus a { insert = tone }\nbus b { insert = tone }\n"+tail, "tone.frequency", "effect tone is inserted on buses a and b; a live control needs one owner")
	check("fx tone eq {}\nbus a { insert = tone }\ntrack bass fm_bass { out = a insert = tone }\npattern line { 1 . 1 5 }\nscene main { bass = line }\nsong { main }\n", "tone.frequency", "effect tone is inserted on bus a and on track bass")
	check("fx chop gate {}\nbus a { insert = chop }\n"+tail, "chop.threshold", "effect chop is a gate, which has no live controls yet")
	check("fx sweep eq {}\nbus a { insert = sweep }\n"+tail, "sweep.type", "sweep.type cannot change while the score plays", "the live eq settings are frequency, q and gain of band 1")
	check("fx duck eq { dyn_range = 6dB dyn_thresh = -24dB }\nbus a { insert = duck }\n"+tail, "duck.frequency", "no live controls")
	// The master has no slots: one sentence, with the way out.
	check("fx lim limiter {}\nbus a {}\n"+tail+"master { insert = lim }\n", "lim.ceiling", paramdefs.MasterEffectRefusal("lim"))
}

// ParamAddresses lists each live setting of a bus effect by the effect's name,
// as the bus's row with no track and the value the score writes (a compressor's
// automatic makeup lists none), for every kind, two of a kind on a bus.
func TestBusInsertSlotAddressesCarryTheAuthoredValues(t *testing.T) {
	var source strings.Builder
	var chain []string
	for _, kind := range paramdefs.InsertKinds() {
		for _, copy := range []string{"1", "2"} {
			name := kind.Kind + copy
			source.WriteString("fx " + name + " " + kind.Kind + " {")
			for i, c := range kind.Controls {
				v := c.Min + (.3+.1*float64(copy[0]-'1'))*(c.Max-c.Min)
				source.WriteString(" " + c.Name + " = " + busText(c, v, i))
			}
			source.WriteString(" }\n")
			chain = append(chain, name)
		}
	}
	// A bus holds eight stages: split the 14 effects over two buses.
	source.WriteString("bus one { insert = " + strings.Join(chain[:7], " -> ") + " }\nbus two { insert = " + strings.Join(chain[7:], " -> ") + " }\n")
	source.WriteString("track a poly_keys { out = one }\ntrack b poly_keys { out = two }\npattern line { 1 . 1 5 }\nscene main { a = line b = line }\nsong { main }\n")
	p := trackCompProject(t, source.String())
	values := map[string]ParamAddress{}
	for _, a := range ParamAddresses(p) {
		values[a.Address] = a
	}
	checked := 0
	for position, name := range chain {
		stage := position
		if position >= 7 {
			stage = position - 7
		}
		kind := strings.TrimRight(name, "12")
		for control, c := range paramdefs.InsertKindControls(kind) {
			address := name + "." + c.Name
			got, ok := values[address]
			if !ok {
				t.Errorf("no address %s", address)
				continue
			}
			resolved, err := ResolveParameterPath(p, address)
			if err != nil || resolved.Descriptor.ID != got.Param || got.Param != paramdefs.InsertBusSlotID(stage, control) || got.Track != "" || resolved.Track != uint8(position/7) {
				t.Errorf("%s: %+v resolves to %+v bus %d (%v), want row %s", address, got, resolved.Descriptor.ID, resolved.Track, err, paramdefs.InsertBusSlotID(stage, control))
			}
			if got.Value == nil {
				t.Errorf("%s lists no number", address)
			}
			checked++
		}
	}
	if checked != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("checked %d settings", checked)
	}
	// No bus slot row is listed under the music or sfx bus.
	for _, a := range ParamAddresses(p) {
		if strings.HasPrefix(a.Param, "insert.bus.") && (strings.HasPrefix(a.Address, "music.") || strings.HasPrefix(a.Address, "sfx.")) {
			t.Errorf("a slot row is listed under a standard bus: %+v", a)
		}
	}
}

func busText(c paramdefs.InsertControl, v float64, _ int) string {
	switch c.Unit {
	case "Hz", "ms", "dB":
		return strings.TrimRight(strings.TrimRight(formatBusNumber(v), "0"), ".") + c.Unit
	}
	return formatBusNumber(v)
}

func formatBusNumber(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }

// A lane, a scene setting and a macro on a bus effect reach the compiled
// engine configuration, on the bus's index.
func TestBusInsertSlotLaneSceneAndMacroCompile(t *testing.T) {
	source := strings.Replace(busChain, "song { main }", `scene drop { bass = line pad = line glue.mix = 0.5 }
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
	lane := 0
	for _, c := range cfg.Automation {
		if kernel.ParamID(c.Index) == busSlotID(t, 2, 0) {
			lane++
			if c.Track != 1 {
				t.Errorf("lane on bus %d, want 1", c.Track)
			}
		}
	}
	if lane < 2 {
		t.Errorf("%d points for the sweep lane", lane)
	}
	found := false
	for _, scene := range cfg.Scenes {
		for _, s := range scene.Settings {
			found = found || s.ID == busSlotID(t, 1, 5) && s.Track == 1 && s.Value == .5
		}
	}
	if !found {
		t.Errorf("scene setting missing: %+v", cfg.Scenes)
	}
	macro := false
	for _, m := range cfg.MacroMappings {
		macro = macro || kernel.ParamID(m.Param) == busSlotID(t, 2, 2) && m.Track == 1 && m.Min == -12 && m.Max == 6
	}
	if !macro {
		t.Errorf("macro mapping missing: %+v", cfg.MacroMappings)
	}
	if n, _ := engine.InsertSlotControls(cfg.GroupBuses[1].InsertChain[2]); n != 3 {
		t.Errorf("stage 2 of the drums bus has %d controls", n)
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	for range 48_000 * 4 / 128 {
		e.Render(l[:], r[:])
	}
	var m cmd.Message
	for e.Poll(&m) {
		if m.Kind == cmd.Fault {
			t.Fatalf("fault %d", m.A)
		}
	}
}

// A route to a bus slot is refused by name.
func TestBusInsertSlotRouteIsRefused(t *testing.T) {
	score := strings.Replace(busChain, "song { main }", "lfo drift { rate = 1/4 }\nmod drift -> sweep.frequency depth = 100Hz\nsong { main }", 1)
	parsed, _ := notation.Parse([]byte("cicada 2\ntempo 120\n" + score))
	_, ds := FromScore(parsed)
	for _, d := range ds {
		if d.Severity == "error" && d.Code == "CICADA-ROUTE" && strings.Contains(d.Message, "a route cannot move sweep.frequency yet; lanes, scene settings and macros can") {
			return
		}
	}
	t.Fatalf("a route to a bus slot was not refused by name: %+v", ds)
}

// A looping play of a score with a lane on a bus EQ and one on a bus
// compressor keeps playing, with energy, through two wraps (a one-pass render
// never reaches the wrap). That the lanes' values return at the wrap is tested
// on the engine, in TestBusInsertLanesRestartOnSongLoop.
func TestBusInsertLanesSurviveTheLoopWrap(t *testing.T) {
	source := `
fx cut eq { type = lowpass frequency = 9kHz q = 0.7 }
fx squash comp { threshold = -10dB ratio = 4 makeup = 0dB }
bus mix { insert = cut -> squash }
track chords poly_keys { octave = 3 out = mix }
track kit drums { out = mix }
pattern held notes { [1 3 5] - - - - - - - }
pattern beat drums {
  bd: x . . . x . . .
  ch: x x x x x x x x
}
scene main { chords = held kit = beat }
automate cut.frequency {
  @1.1.1 300Hz
  @2.4.4 9kHz smooth
}
automate squash.threshold {
  @1.1.1 -30dB
  @2.4.4 -10dB smooth
}
song { main*2 }
`
	p := trackCompProject(t, strings.Replace(source, "tempo 120", "tempo 240", 1))
	p.TempoMilli = 240_000
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LoopSong = true
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	const second = 48_000 // two bars at 240 BPM last two seconds
	rms := func(from, to int, samples []float32) float64 {
		var sum float64
		for _, v := range samples[from:to] {
			sum += float64(v) * float64(v)
		}
		return sum / float64(to-from)
	}
	var all []float32
	for len(all) < 5*second {
		e.Render(l[:], r[:])
		all = append(all, l[:]...)
		var m cmd.Message
		for e.Poll(&m) {
			if m.Kind == cmd.Fault {
				t.Fatalf("fault %d after %d frames", m.A, len(all))
			}
		}
		if !e.Playing() {
			t.Fatalf("stopped after %d frames", len(all))
		}
	}
	for pass := 0; pass < 2; pass++ {
		at := (2*pass + 2) * second
		if energy := rms(at, at+second/2, all); energy < 1e-6 {
			t.Fatalf("pass %d opens with energy %g", pass+2, energy)
		}
	}
	_ = rms
}
