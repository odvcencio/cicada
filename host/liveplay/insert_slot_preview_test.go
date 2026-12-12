package liveplay

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/project"
)

// slotChain builds a stage of a kind with settings that sound.
func slotStage(kind string) engine.TrackEffectConfig {
	switch kind {
	case "eq":
		band := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 6}
		return engine.TrackEffectConfig{Kind: engine.TrackEffectEQ, EQ: &band}
	case "drive":
		p := fx.DefaultDriveParams()
		p.GainDB = 12
		return engine.TrackEffectConfig{Kind: engine.TrackEffectDrive, Drive: &p}
	case "comp":
		p := fx.DefaultCompParams()
		p.Threshold, p.MakeupAuto = -30, false
		return engine.TrackEffectConfig{Kind: engine.TrackEffectComp, Comp: &p}
	case "ampcab":
		p := ampcab.DefaultParams()
		return engine.TrackEffectConfig{Kind: engine.TrackEffectAmpCab, AmpCab: &p}
	case "chorus":
		p := chorus.DefaultParams()
		return engine.TrackEffectConfig{Kind: engine.TrackEffectChorus, Chorus: &p}
	case "delay":
		p := fx.DefaultDelayParams()
		p.Mix = .5
		c := engine.TrackEffectConfig{Kind: engine.TrackEffectDelay}
		c.Delay = &p
		return c
	case "reverb":
		p := fx.DefaultReverbParams()
		p.Mix = .5
		c := engine.TrackEffectConfig{Kind: engine.TrackEffectReverb}
		c.Reverb = &p
		return c
	}
	panic(kind)
}

func slotScoreFor(t *testing.T, kinds []string, names []string, bassKinds ...string) Score {
	t.Helper()
	program := graph.Program{Len: 2, Output: 1}
	program.Nodes[0] = graph.Node{Op: graph.Constant, Value: 375}
	program.Nodes[1] = graph.Node{Op: graph.Sine, A: 0}
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 2, MaxVoices: 4, BPMMilli: 120_000}
	for i := range 2 {
		cfg.Track[i].Kind, cfg.Track[i].Graph, cfg.Track[i].Pan, cfg.Track[i].BusSFX = engine.VoiceGraph, program, -1, true
	}
	for _, kind := range kinds {
		cfg.Track[0].InsertChain = append(cfg.Track[0].InsertChain, slotStage(kind))
	}
	bassNames := make([]string, len(bassKinds))
	for i, kind := range bassKinds {
		cfg.Track[1].InsertChain = append(cfg.Track[1].InsertChain, slotStage(kind))
		bassNames[i] = "b" + kind
	}
	created, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return Score{Engine: created, SampleRate: 48_000, BPMMilli: 120_000, Name: "slots",
		Tracks: []TrackSlots{{ID: "pad", Inserts: names}, {ID: "bass", Inserts: bassNames}}, HasSFX: true}
}

// slotOracleAccepts sends a value through the engine's own command path on a
// fresh engine built from the same chain, as the real play would.
func slotOracleAccepts(t *testing.T, kinds []string, id kernel.ParamID, value float32) bool {
	t.Helper()
	e := slotScoreFor(t, kinds, nil).Engine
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

// A preview of every live control of every kind takes its bounds from the kind
// table, not from the slot row's placeholder range: each bound the project
// compiles is accepted by the player and by the engine, a value just outside
// is refused by both, and the refusal names the setting, the value, the unit
// and the range. Two chains hold the second effect of every live kind, the
// only place an older by-kind row does not also move the control.
func TestPreviewInsertSlotBoundsFollowTheKindTable(t *testing.T) {
	chains := [][]string{
		{"eq", "eq", "drive", "drive", "comp", "comp", "delay", "delay"},
		{"ampcab", "ampcab", "chorus", "chorus", "reverb", "reverb"},
	}
	checked := 0
	for _, kinds := range chains {
		names := make([]string, len(kinds))
		for i, k := range kinds {
			names[i] = k + string(rune('1'+i%2))
		}
		p, err := New(slotScoreFor(t, kinds, names), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		for stage := 1; stage < len(kinds); stage += 2 {
			for control, c := range paramdefs.InsertKindControls(kinds[stage]) {
				id, _ := engine.InsertSlotParam(stage, control)
				label := names[stage] + "." + c.Name
				d, _ := paramdefs.InsertSlotDescriptor(kinds[stage], stage, control)
				for _, bound := range []float64{c.Min, c.Max} {
					compiled, err := project.ParameterFloat32Value(d.Min, d.Max, bound)
					if err != nil {
						t.Errorf("%s: the project refuses its own bound %g: %v", label, bound, err)
						continue
					}
					if !slotOracleAccepts(t, kinds, id, compiled) {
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
					if slotOracleAccepts(t, kinds, id, value) {
						t.Errorf("%s: the engine accepts %g, outside %g to %g", label, out, c.Min, c.Max)
					}
					_, err := p.SetInsertPreview(0, id, value, names[stage])
					want := label + " = "
					if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "is outside") {
						t.Errorf("%s: preview of %g gives %v, want a sentence that starts %q and gives the range", label, out, err, want)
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

// A preview of 30 kHz on an EQ's frequency gets the sentence with the value and
// the range; a score with no names falls back to the kind.
func TestPreviewInsertSlotRefusalSentence(t *testing.T) {
	p, err := New(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	id, _ := engine.InsertSlotParam(1, 0)
	_, err = p.SetInsertPreview(0, id, 30000, "sweep")
	if err == nil || err.Error() != "sweep.frequency = 30000Hz is outside 10Hz to 19845Hz" {
		t.Fatalf("got %v", err)
	}
}

// A preview under the slot id of a control that an older row also moves is
// refused, naming the older row; the older row previews and, once cancelled,
// its committed value comes back.
func TestPreviewSlotOfUniqueComp(t *testing.T) {
	score := slotScoreFor(t, []string{"comp"}, []string{"glue"})
	score.Parameters = []ParameterValue{{Track: 0, ID: kernel.ParamTrackCompThreshold, Value: -30}}
	p, err := New(score, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	slot, _ := engine.InsertSlotParam(0, 0)
	_, err = p.SetInsertPreview(0, slot, -40, "glue")
	if err == nil || !strings.Contains(err.Error(), "track.comp.threshold") || !strings.Contains(err.Error(), "older row") {
		t.Fatalf("the slot id of a lone compressor's threshold: %v", err)
	}
	version, err := p.SetPreview(0, kernel.ParamTrackCompThreshold, -40)
	if err != nil {
		t.Fatalf("the by-kind row was refused: %v", err)
	}
	if v, ok := p.OverrideValue(0, kernel.ParamTrackCompThreshold); !ok || v != -40 {
		t.Fatalf("override %g %v", v, ok)
	}
	if err := p.CancelPreview(version); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8*blockFrames*8)
	for range 20 {
		if _, err := p.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := p.OverrideValue(0, kernel.ParamTrackCompThreshold); ok {
		t.Fatal("the preview stayed after cancel")
	}
	for len(p.Events()) > 0 {
		if e := <-p.Events(); e.Kind == "preview-error" {
			t.Fatalf("restore failed: %+v", e)
		}
	}
	if v, ok := p.CommittedValue(0, kernel.ParamTrackCompThreshold); !ok || v != -30 {
		t.Fatalf("committed value %g %v", v, ok)
	}
}

// A preview left on a slot follows its effect, not its position, through a
// chain edit: when the stage holds another effect (another name or another
// kind) after the engine is rebuilt, the preview is retired (the new engine
// already holds the committed values) and the client gets a preview-ended
// event with the score address and the reason; when the same effect still sits
// at the stage, or the edit is on another track, the preview survives.
func TestPreviewFollowsStageAcrossChainEdit(t *testing.T) {
	cases := []struct {
		name                 string
		from, to             []string
		fromNames, toNames   []string
		bass                 []string
		preview              float32
		address, detail      string
		survives             bool
		effectNamedInPreview string
	}{
		{"an effect added in front", []string{"eq", "eq"}, []string{"eq", "eq", "eq"}, []string{"tone", "sweep"}, []string{"lo", "tone", "sweep"}, nil, 300, "sweep.frequency", "moved", false, "sweep"},
		{"the effect removed", []string{"eq", "eq"}, []string{"eq"}, []string{"tone", "sweep"}, []string{"tone"}, nil, 300, "sweep.frequency", "removed", false, "sweep"},
		{"the effect moved later", []string{"eq", "eq"}, []string{"eq", "eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "lo", "sweep"}, nil, 300, "sweep.frequency", "moved", false, "sweep"},
		{"replaced by one of the same kind with another name", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "other"}, nil, 300, "sweep.frequency", "replaced", false, "sweep"},
		{"the same name becomes another kind", []string{"eq", "delay"}, []string{"eq", "reverb"}, []string{"tone", "echo"}, []string{"tone", "echo"}, nil, .5, "echo.feedback", "replaced", false, "echo"},
		{"the effect becomes the only one of its kind", []string{"eq", "eq"}, []string{"comp", "eq"}, []string{"tone", "sweep"}, []string{"glue", "sweep"}, nil, 300, "sweep.frequency", "older-row", false, "sweep"},
		{"a chain edit on another track", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "sweep"}, []string{"reverb"}, 300, "", "", true, "sweep"},
		{"the same chain rebuilt", []string{"eq", "eq"}, []string{"eq", "eq"}, []string{"tone", "sweep"}, []string{"tone", "sweep"}, nil, 300, "", "", true, "sweep"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(slotScoreFor(t, tc.from, tc.fromNames), 48_000)
			if err != nil {
				t.Fatal(err)
			}
			registerTestPlayer(t, p)
			defer p.Close()
			id, _ := engine.InsertSlotParam(1, 0)
			renderPreview(t, p, 4096)
			if _, err := p.SetInsertPreview(0, id, tc.preview, tc.effectNamedInPreview); err != nil {
				t.Fatal(err)
			}
			renderPreview(t, p, 4096)
			if err := p.Offer(slotScoreFor(t, tc.to, tc.toNames, tc.bass...)); err != nil {
				t.Fatal(err)
			}
			renderPreview(t, p, 100096)
			_, active := p.OverrideValue(0, id)
			if active != tc.survives {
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
			if len(ended) != 1 || ended[0].Name != tc.address || ended[0].Detail != tc.detail || ended[0].Track != "pad" {
				t.Fatalf("events %+v, want one preview-ended for %s on pad with detail %q", ended, tc.address, tc.detail)
			}
		})
	}
}

// A preview sent between an edit and its activation names the effect the host
// resolved from the score. The playing score holds another effect at that
// stage, so the player refuses it, and stores the name of one it accepts.
func TestPreviewBeforeActivationNamesItsEffect(t *testing.T) {
	p, err := New(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	renderPreview(t, p, 4096)
	if err := p.Offer(slotScoreFor(t, []string{"eq", "eq", "eq"}, []string{"lo", "tone", "sweep"})); err != nil {
		t.Fatal(err)
	}
	id, _ := engine.InsertSlotParam(1, 0) // B's tone.frequency; A's stage 1 is sweep
	before := p.overrides.Load()
	_, err = p.SetInsertPreview(0, id, 300, "tone")
	if err == nil || err.Error() != "tone is not at that position in the playing score yet; the edit lands at the next bar" {
		t.Fatalf("a preview that names B's effect: %v", err)
	}
	if p.overrides.Load() != before {
		t.Fatal("the refused preview was published")
	}
	if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
		t.Fatalf("a preview that names the playing effect: %v", err)
	}
	// A slot preview with no effect name is refused: the name is the gate.
	if _, err := p.SetPreview(0, id, 300); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("a slot preview with no name: %v", err)
	}
}

// The render thread allocates nothing when an edit lands with a slot preview
// that survives the edit, that is retired by it, or that is retired because
// the control gained an older row: the Read in which the new engine takes over
// makes no more allocations than the same landing Read of a player with no
// preview, and that control total is itself zero (the fixture isolates the
// landing window, so an allocation on every landing is caught), with the
// meter ring available and saturated alike. Allocations are
// summed over independent isolated fixtures (see allocation_fixture_test.go),
// never averaged over runs of one player, and the swap is asserted to have
// happened inside the measured Read.
func TestPreviewRetireDoesNotAllocateOnTheRenderThread(t *testing.T) {
	for _, tc := range []struct {
		name        string
		to, toNames []string
	}{
		{"survives", []string{"eq", "eq"}, []string{"tone", "sweep"}},
		{"retired by the name", []string{"eq", "eq", "eq"}, []string{"lo", "tone", "sweep"}},
		{"retired by an older row", []string{"comp", "eq"}, []string{"glue", "sweep"}},
	} {
		for _, saturated := range []bool{false, true} {
			ring := "available ring"
			if saturated {
				ring = "saturated ring"
			}
			t.Run(tc.name+" "+ring, func(t *testing.T) {
				measure := func(preview bool) uint64 {
					return landingAllocTotal(t, landingAllocFixtures, func(t *testing.T) *callbackAllocFixture {
						f := newCallbackAllocFixture(t, slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}))
						p := f.player
						renderPreview(t, p, 4096)
						if preview {
							id, _ := engine.InsertSlotParam(1, 0)
							if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
								t.Fatal(err)
							}
						}
						renderPreview(t, p, 4096)
						if err := p.Offer(slotScoreFor(t, tc.to, tc.toNames)); err != nil {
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
