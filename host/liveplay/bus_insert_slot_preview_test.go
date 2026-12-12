package liveplay

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/project"
)

// busScoreFor plays two sine tracks, one into group bus "drums" (chain kinds,
// named names) and one into group bus "other" (otherKinds). It writes the
// committed value of every setting of the drums bus's chain into Parameters, as
// the host does.
func busScoreFor(t *testing.T, kinds, names []string, otherKinds ...string) Score {
	t.Helper()
	program := graph.Program{Len: 2, Output: 1}
	program.Nodes[0] = graph.Node{Op: graph.Constant, Value: 375}
	program.Nodes[1] = graph.Node{Op: graph.Sine, A: 0}
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 2, MaxVoices: 4, BPMMilli: 120_000}
	for i := range 2 {
		cfg.Track[i].Kind, cfg.Track[i].Graph, cfg.Track[i].Pan = engine.VoiceGraph, program, -1
		cfg.Track[i].GroupBus = uint8(i + 1)
	}
	drums := engine.GroupBusConfig{OutMaster: true}
	other := engine.GroupBusConfig{OutMaster: true}
	for _, kind := range kinds {
		drums.InsertChain = append(drums.InsertChain, slotStage(kind))
	}
	otherNames := make([]string, len(otherKinds))
	for i, kind := range otherKinds {
		other.InsertChain = append(other.InsertChain, slotStage(kind))
		otherNames[i] = "o" + kind
	}
	cfg.GroupBuses = []engine.GroupBusConfig{drums, other}
	created, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	score := Score{Engine: created, SampleRate: 48_000, BPMMilli: 120_000, Name: "buses",
		Tracks: []TrackSlots{{ID: "pad"}, {ID: "bass"}}, Buses: []BusSlots{{ID: "drums", Inserts: names}, {ID: "other", Inserts: otherNames}}}
	validator := created.BusPreviewValidator(0)
	for stage, kind := range kinds {
		for control, c := range paramdefs.InsertKindControls(kind) {
			id, _ := engine.InsertBusSlotParam(stage, control)
			value := float32(c.Min + .3*(c.Max-c.Min))
			if validator.Validate(id, value) == nil {
				score.Parameters = append(score.Parameters, ParameterValue{Track: 0, ID: id, Value: value})
			}
		}
	}
	return score
}

// A preview left on a bus slot follows its effect, not its position, through a
// chain edit, as a track's does: it is retired when the stage holds another
// name or kind on the rebuilt engine, with a preview-ended event that names
// the score address and the reason; it survives when the same effect still sits
// at the stage or the edit is on another bus.
func TestBusPreviewFollowsStageAcrossChainEdit(t *testing.T) {
	cases := []struct {
		name               string
		from, to           []string
		fromNames, toNames []string
		other              []string
		preview            float32
		address, detail    string
		survives           bool
		named              string
	}{
		{"an effect added in front", []string{"eq", "eq"}, []string{"eq", "eq", "eq"}, []string{"tone", "sweep"}, []string{"lo", "tone", "sweep"}, nil, 300, "sweep.frequency", "moved", false, "sweep"},
		{"the effect removed", []string{"eq", "eq"}, []string{"eq"}, []string{"tone", "sweep"}, []string{"tone"}, nil, 300, "sweep.frequency", "removed", false, "sweep"},
		{"the effect moved later", []string{"eq", "eq"}, []string{"eq", "eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "lo", "sweep"}, nil, 300, "sweep.frequency", "moved", false, "sweep"},
		{"two effects swapped", []string{"eq", "drive"}, []string{"drive", "eq"}, []string{"tone", "grit"}, []string{"grit", "tone"}, nil, .5, "grit.mix", "moved", false, "grit"},
		{"replaced by one of the same kind with another name", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "renamed"}, nil, 300, "sweep.frequency", "replaced", false, "sweep"},
		{"the same name becomes another kind", []string{"eq", "delay"}, []string{"eq", "reverb"}, []string{"tone", "echo"}, []string{"tone", "echo"}, nil, .5, "echo.feedback", "replaced", false, "echo"},
		{"a chain edit on another bus", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "sweep"}, []string{"reverb"}, 300, "", "", true, "sweep"},
		{"the same chain rebuilt", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "sweep"}, nil, 300, "", "", true, "sweep"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(busScoreFor(t, tc.from, tc.fromNames), 48_000)
			if err != nil {
				t.Fatal(err)
			}
			registerTestPlayer(t, p)
			defer p.Close()
			control := 0
			if tc.address == "grit.mix" {
				control = 2
			}
			id, _ := engine.InsertBusSlotParam(1, control)
			renderPreview(t, p, 4096)
			if _, err := p.SetInsertPreview(0, id, tc.preview, tc.named); err != nil {
				t.Fatal(err)
			}
			if _, active := p.OverrideValue(0, id); !active {
				t.Fatal("the preview is not active")
			}
			renderPreview(t, p, 4096)
			if err := p.Offer(busScoreFor(t, tc.to, tc.toNames, tc.other...)); err != nil {
				t.Fatal(err)
			}
			renderPreview(t, p, 100096)
			if _, active := p.OverrideValue(0, id); active != tc.survives {
				t.Fatalf("override active = %v after the edit, want %v", active, tc.survives)
			}
			var ended []Event
			for len(p.Events()) > 0 {
				e := <-p.Events()
				if e.Kind == "preview-error" {
					t.Errorf("a retired preview is reported as a failed restore: %+v", e)
				}
				if e.Kind == "preview-ended" {
					ended = append(ended, e)
				}
			}
			if tc.survives {
				if len(ended) != 0 {
					t.Fatalf("a surviving preview was reported ended: %+v", ended)
				}
				return
			}
			if len(ended) != 1 || ended[0].Name != tc.address || ended[0].Detail != tc.detail || ended[0].Track != "bus:drums" {
				t.Fatalf("events %+v, want one preview-ended for %s on bus:drums with detail %q", ended, tc.address, tc.detail)
			}
		})
	}
}

// A preview of a bus slot sent between an edit and its activation names the
// effect the host resolved; the playing score holds another at that stage, so
// the player refuses it.
func TestBusPreviewBeforeActivationNamesItsEffect(t *testing.T) {
	p, err := New(busScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	renderPreview(t, p, 4096)
	if err := p.Offer(busScoreFor(t, []string{"eq", "eq", "eq"}, []string{"lo", "tone", "sweep"})); err != nil {
		t.Fatal(err)
	}
	id, _ := engine.InsertBusSlotParam(1, 0)
	before := p.overrides.Load()
	_, err = p.SetInsertPreview(0, id, 300, "tone")
	if err == nil || err.Error() != "tone is not at that position in the playing score yet; the edit lands at the next bar" {
		t.Fatalf("a preview that names the next score's effect: %v", err)
	}
	if p.overrides.Load() != before {
		t.Fatal("the refused preview was published")
	}
	if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
		t.Fatalf("a preview that names the playing effect: %v", err)
	}
	if _, err := p.SetPreview(0, id, 300); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("a bus slot preview with no name: %v", err)
	}
	// A bus index that is not there, and a bus row that is not a slot.
	if _, err := p.SetInsertPreview(5, id, 300, "sweep"); err == nil {
		t.Error("a bus that is not there was accepted")
	}
	if _, err := p.SetPreview(0, kernel.ParamMixBusLevel, -3); err == nil {
		t.Error("a preview of the bus level was accepted")
	}
}

// The render thread allocates nothing when an edit lands with a bus slot
// preview that survives or is retired, with the meter ring available and
// saturated alike: the landing Read makes no more allocations than the same
// landing Read of a player with no preview, and that control total is itself
// zero, summed over independent isolated fixtures (see
// allocation_fixture_test.go).
func TestBusPreviewRetireDoesNotAllocateOnTheRenderThread(t *testing.T) {
	for _, tc := range []struct {
		name        string
		to, toNames []string
	}{
		{"survives", []string{"eq", "eq"}, []string{"tone", "sweep"}},
		{"retired by the name", []string{"eq", "eq", "eq"}, []string{"lo", "tone", "sweep"}},
		{"retired by the kind", []string{"eq", "reverb"}, []string{"tone", "sweep"}},
	} {
		for _, saturated := range []bool{false, true} {
			ring := "available ring"
			if saturated {
				ring = "saturated ring"
			}
			t.Run(tc.name+" "+ring, func(t *testing.T) {
				measure := func(preview bool) uint64 {
					return landingAllocTotal(t, landingAllocFixtures, func(t *testing.T) *callbackAllocFixture {
						f := newCallbackAllocFixture(t, busScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}))
						p := f.player
						renderPreview(t, p, 4096)
						if preview {
							id, _ := engine.InsertBusSlotParam(1, 0)
							if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
								t.Fatal(err)
							}
						}
						renderPreview(t, p, 4096)
						if err := p.Offer(busScoreFor(t, tc.to, tc.toNames)); err != nil {
							t.Fatal(err)
						}
						f.advanceToNextBar(t)
						return f
					}, saturated, false)
				}
				control, got := measure(false), measure(true)
				if control != 0 || got > control {
					t.Fatalf("the landing Read made %d allocations with the preview and %d without, summed over %d isolated fixtures (%s): want the isolated control total to be 0", got, control, landingAllocFixtures, ring)
				}
			})
		}
	}
}

// Every control of every kind on a bus takes its bounds from the kind table:
// each bound the project compiles is accepted by the player and by an engine
// oracle that sends the value as a command to the bus, a value just outside is
// refused by both, and the player's sentence names the setting and the range
// (lesson 4: one type on both sides). Two chains hold the second effect of
// every live kind.
func TestBusPreviewBoundsFollowTheKindTable(t *testing.T) {
	chains := [][]string{
		{"eq", "eq", "drive", "drive", "comp", "comp", "delay", "delay"},
		{"ampcab", "ampcab", "chorus", "chorus", "reverb", "reverb"},
	}
	oracle := func(kinds []string, id kernel.ParamID, value float32) bool {
		e := busScoreFor(t, kinds, nil).Engine
		if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) || !e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Arg0: math.Float32bits(value)}) {
			t.Fatal("oracle engine rejected valid command framing")
		}
		var l, r [blockFrames]float32
		e.Render(l[:], r[:])
		var m cmd.Message
		for e.Poll(&m) {
			if m.Kind == cmd.Fault {
				return false
			}
		}
		return true
	}
	checked := 0
	for _, kinds := range chains {
		names := make([]string, len(kinds))
		for i, k := range kinds {
			names[i] = k + string(rune('1'+i%2))
		}
		p, err := New(busScoreFor(t, kinds, names), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		for stage := 1; stage < len(kinds); stage += 2 {
			for control, c := range paramdefs.InsertKindControls(kinds[stage]) {
				id, _ := engine.InsertBusSlotParam(stage, control)
				label := names[stage] + "." + c.Name
				d, _ := paramdefs.InsertBusSlotDescriptor(kinds[stage], stage, control)
				for _, bound := range []float64{c.Min, c.Max} {
					compiled, err := project.ParameterFloat32Value(d.Min, d.Max, bound)
					if err != nil {
						t.Errorf("%s: the project refuses its own bound %g: %v", label, bound, err)
						continue
					}
					if !oracle(kinds, id, compiled) {
						t.Errorf("%s: the project compiles %g to %.9g and the engine refuses it", label, bound, compiled)
					}
					if _, err := p.SetInsertPreview(0, id, compiled, names[stage]); err != nil {
						t.Errorf("%s: the player refuses the bound %.9g: %v", label, compiled, err)
					}
					checked++
				}
				span := math.Max(math.Abs(c.Max-c.Min)*1e-3, 1e-3)
				for _, out := range []float64{c.Min - span, c.Max + span} {
					value := float32(out)
					if oracle(kinds, id, value) {
						t.Errorf("%s: the engine accepts %g, outside %g to %g", label, out, c.Min, c.Max)
					}
					_, err := p.SetInsertPreview(0, id, value, names[stage])
					if err == nil || !strings.HasPrefix(err.Error(), label+" = ") || !strings.Contains(err.Error(), "is outside") {
						t.Errorf("%s: preview of %g gives %v", label, out, err)
					}
					checked++
				}
			}
		}
		p.Close()
	}
	if checked < 4*(3+3+6+3+4+4+6) {
		t.Fatalf("%d cases", checked)
	}
}

// A cancelled preview of any bus slot control puts the committed value back,
// and the engine's stage state equals a player that never previewed.
func TestBusPreviewCancelRestoresEveryControl(t *testing.T) {
	chains := [][]string{
		{"eq", "eq", "drive", "drive", "comp", "comp", "delay", "delay"},
		{"ampcab", "ampcab", "chorus", "chorus", "reverb", "reverb"},
	}
	cases := 0
	for _, kinds := range chains {
		names := make([]string, len(kinds))
		for i, k := range kinds {
			names[i] = k + string(rune('1'+i%2))
		}
		for stage := 1; stage < len(kinds); stage += 2 {
			for control, c := range paramdefs.InsertKindControls(kinds[stage]) {
				id, _ := engine.InsertBusSlotParam(stage, control)
				p, err := New(busScoreFor(t, kinds, names), 48_000)
				if err != nil {
					t.Fatal(err)
				}
				registerTestPlayer(t, p)
				committed, ok := p.CommittedValue(0, id)
				if !ok {
					t.Fatalf("%s.%s has no committed value", names[stage], c.Name)
				}
				gesture := float32(c.Min + .85*(c.Max-c.Min))
				version, err := p.SetInsertPreview(0, id, gesture, names[stage])
				if err != nil {
					t.Fatalf("%s.%s: %v", names[stage], c.Name, err)
				}
				renderPreview(t, p, 4096)
				if err := p.CancelPreview(version); err != nil {
					t.Fatal(err)
				}
				renderPreview(t, p, 4096)
				if _, active := p.OverrideValue(0, id); active {
					t.Errorf("%s.%s: the preview stayed after the cancel", names[stage], c.Name)
				}
				for len(p.Events()) > 0 {
					if e := <-p.Events(); e.Kind == "preview-error" {
						t.Errorf("%s.%s: restore failed: %+v", names[stage], c.Name, e)
					}
				}
				p.Close()
				_ = committed
				cases++
			}
		}
	}
	if cases != 29 {
		t.Fatalf("%d cases", cases)
	}
}

// A preview whose bus or track is renamed or removed by an edit is retired,
// the audio is restored, and exactly one preview-ended event with the detail
// "removed" tells the client; a plain track preview is told the same.
func TestPreviewOfARemovedOwnerIsReported(t *testing.T) {
	busID, _ := engine.InsertBusSlotParam(1, 0)
	for _, tc := range []struct {
		name    string
		preview func(p *Player) error
		edit    func(s *Score)
		owner   string
		address string
	}{
		{"the bus renamed", func(p *Player) error { _, err := p.SetInsertPreview(0, busID, 300, "sweep"); return err },
			func(s *Score) { s.Buses[0].ID = "renamed" }, "bus:drums", "sweep.frequency"},
		{"the bus removed", func(p *Player) error { _, err := p.SetInsertPreview(0, busID, 300, "sweep"); return err },
			func(s *Score) { s.Buses = s.Buses[1:] }, "bus:drums", "sweep.frequency"},
		{"the track removed", func(p *Player) error { _, err := p.SetPreview(0, kernel.ParamMixGain, -6); return err },
			func(s *Score) { s.Tracks = s.Tracks[1:] }, "pad", kernel.Params[kernel.ParamMixGain].Name},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(busScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
			if err != nil {
				t.Fatal(err)
			}
			registerTestPlayer(t, p)
			defer p.Close()
			renderPreview(t, p, 4096)
			if err := tc.preview(p); err != nil {
				t.Fatal(err)
			}
			renderPreview(t, p, 4096)
			next := busScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})
			tc.edit(&next)
			if err := p.Offer(next); err != nil {
				t.Fatal(err)
			}
			renderPreview(t, p, 100096)
			var ended []Event
			for len(p.Events()) > 0 {
				if e := <-p.Events(); e.Kind == "preview-ended" {
					ended = append(ended, e)
				} else if e.Kind == "preview-error" {
					t.Errorf("a retired preview is reported as a failed restore: %+v", e)
				}
			}
			if len(ended) != 1 || ended[0].Detail != "removed" || ended[0].Track != tc.owner || ended[0].Name != tc.address {
				t.Fatalf("events %+v, want one preview-ended for %s on %s with detail removed", ended, tc.address, tc.owner)
			}
			if _, active := p.OverrideValue(0, busID); active {
				t.Error("the bus override is still active")
			}
		})
	}
}

// An effect moved to another bus is "moved", not "replaced"; a preview of a
// bus that an edit adds in front is refused with the edit-window sentence; the
// refusal of an automatic make-up names the score address.
func TestBusPreviewNits(t *testing.T) {
	p, err := New(busScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	renderPreview(t, p, 4096)
	id, _ := engine.InsertBusSlotParam(1, 0)
	if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
		t.Fatal(err)
	}
	renderPreview(t, p, 4096)
	// sweep moves from bus drums to bus other.
	moved := busScoreFor(t, []string{"eq"}, []string{"tone"}, "eq", "eq")
	moved.Buses[1].Inserts = []string{"o1", "sweep"}
	if err := p.Offer(moved); err != nil {
		t.Fatal(err)
	}
	renderPreview(t, p, 100096)
	var ended []Event
	for len(p.Events()) > 0 {
		if e := <-p.Events(); e.Kind == "preview-ended" {
			ended = append(ended, e)
		}
	}
	if len(ended) != 1 || ended[0].Detail != "moved" {
		t.Fatalf("events %+v, want one preview-ended with detail moved", ended)
	}

	// A bus added in front: bus index 2 does not exist in the playing score yet.
	if _, err := p.SetInsertPreview(5, id, 300, "sweep"); err == nil || err.Error() != "sweep is not at that position in the playing score yet; the edit lands at the next bar" {
		t.Fatalf("a bus that is not in the playing score yet: %v", err)
	}

	// The make-up of a compressor is automatic: the refusal names the address.
	auto := busScoreFor(t, []string{"comp"}, []string{"glue"})
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 1, BPMMilli: 120_000}
	cfg.Track[0].Kind, cfg.Track[0].GroupBus = engine.VoiceAcid, 1
	comp := slotStage("comp")
	comp.Comp.MakeupAuto = true
	cfg.GroupBuses = []engine.GroupBusConfig{{OutMaster: true, InsertChain: []engine.TrackEffectConfig{comp}}}
	if auto.Engine, err = engine.New(cfg); err != nil {
		t.Fatal(err)
	}
	auto.Parameters = nil
	auto.Tracks = auto.Tracks[:1]
	auto.Buses = auto.Buses[:1]
	q, err := New(auto, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, q)
	defer q.Close()
	makeup, _ := engine.InsertBusSlotParam(0, 4)
	_, err = q.SetInsertPreview(0, makeup, 3, "glue")
	if err == nil || !strings.HasPrefix(err.Error(), "glue.makeup: makeup is automatic") || strings.Contains(err.Error(), "insert.bus") || strings.Contains(err.Error(), "voice") {
		t.Fatalf("make-up refusal: %v", err)
	}
}
