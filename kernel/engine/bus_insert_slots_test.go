//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"fmt"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// busSlotConfig plays seconds of noise through one track that feeds group bus 1,
// whose insert chain is the given one; the track has no inserts of its own.
func busSlotConfig(seconds float64, chain []TrackEffectConfig, block int, automation ...cmd.Command) Config {
	cfg := slotTrackConfig(seconds, nil, block)
	cfg.Track[0].GroupBus = 1
	cfg.GroupBuses = []GroupBusConfig{{InsertChain: chain, OutMaster: true}}
	cfg.Automation = automation
	return cfg
}

func busPoint(stage, control int, tick int64, value float32) cmd.Command {
	id, _ := InsertBusSlotParam(stage, control)
	return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Tick: tick, Arg0: math.Float32bits(value)}
}

func busState(e *Engine) string {
	if len(e.groupBuses) == 0 {
		return ""
	}
	return slotState(e.groupBuses[0].chain)
}

// First step of R1-4: a bus-scoped row whose track byte is the bus's index
// reaches setGroupBusParam, validBusAutomation and the scene and macro checks.
func TestBusInsertSlotReachesTheBusPaths(t *testing.T) {
	id, _ := InsertBusSlotParam(1, 0)
	if kernel.Params[id].Scope != "bus" || !kernel.Params[id].Live || !kernel.Params[id].Automatable {
		t.Fatalf("row %d is %+v", id, kernel.Params[id])
	}
	chain := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq")}
	cfg := busSlotConfig(1, chain, 128, busPoint(1, 0, 0, 500))
	e := newSlotEngine(t, cfg)
	if !e.validBusAutomation(&cfg, cfg.Automation[0]) {
		t.Fatal("validBusAutomation refuses a bus slot lane")
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 8)
	if got := e.groupBuses[0].chain.stages[1].eqBand.FrequencyHz; got != 500 {
		t.Fatalf("setGroupBusParam left stage 1 at %g Hz, want 500", got)
	}
	// A scene setting and a macro mapping reach it too.
	scene := busSlotConfig(1, chain, 128)
	scene.Schedule, scene.Clips, scene.Assets = nil, nil, nil
	scene.Track[0].Kind = VoiceAcid
	scene.Scenes = []Scene{{Settings: []SceneSetting{{Track: 0, ID: id, Value: 700}}}}
	scene.Song = []SongEntry{{Scene: 0, Bars: 1}}
	if _, err := New(scene); err != nil {
		t.Errorf("a bus slot scene setting: %v", err)
	}
	macro := busSlotConfig(1, chain, 128)
	macro.MacroMappings = []MacroMapping{{Macro: 0, Track: 0, Param: uint16(id), Min: 100, Max: 2000}}
	if _, err := New(macro); err != nil {
		t.Errorf("a bus slot macro mapping: %v", err)
	}
}

// A slot moves only the stage at its position in the bus's chain: with two EQs
// and a compressor the third stage moves, the others and the track's own chain
// do not.
func TestBusInsertSlotSetsItsStage(t *testing.T) {
	tone := slotKindConfig("eq")
	tone.EQ.Type, tone.EQ.FrequencyHz = pro.HighShelf, 6000
	sweep := slotKindConfig("eq")
	sweep.EQ.Type, sweep.EQ.FrequencyHz = pro.Lowpass, 18000
	glue := slotKindConfig("comp")
	e := newSlotEngine(t, busSlotConfig(1, []TrackEffectConfig{tone, glue, sweep}, 128, busPoint(2, 0, 0, 400)))
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 200)
	chain := e.groupBuses[0].chain
	if got := chain.stages[2].eqBand.FrequencyHz; got != 400 {
		t.Errorf("stage 2 frequency %g, want 400", got)
	}
	if got := chain.stages[0].eqBand.FrequencyHz; got != 6000 {
		t.Errorf("stage 0 moved to %g", got)
	}
	if got := chain.stages[1].comp.Params(); got != *glue.Comp {
		t.Errorf("the compressor moved: %+v", got)
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
	for _, c := range []cmd.Command{busPoint(2, 4, 0, 1), busPoint(4, 0, 0, 1), busPoint(0, 3, 0, 1)} {
		f := newSlotEngine(t, busSlotConfig(1, []TrackEffectConfig{tone, glue, sweep}, 128))
		f.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		f.Push(c)
		compRenderBlocks(f, 2)
		if !f.faulted {
			t.Errorf("command %+v did not fault the engine", c)
		}
	}
}

// What the engine accepts at load for the bus's slots, and says when it refuses.
func TestBusInsertSlotLoadRules(t *testing.T) {
	chain := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("comp")}
	ok := func(cfg Config, what string) {
		t.Helper()
		if _, err := New(cfg); err != nil {
			t.Errorf("%s was refused: %v", what, err)
		}
	}
	refused := func(cfg Config, what, text string) {
		t.Helper()
		_, err := New(cfg)
		if err == nil {
			t.Errorf("%s was accepted", what)
		} else if !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %q lacks %q", what, err, text)
		}
	}
	ok(busSlotConfig(1, chain, 128, busPoint(0, 0, 0, 500)), "a lane on the bus's EQ")
	ok(busSlotConfig(1, chain, 128, busPoint(1, 0, 0, -26)), "a lane on the bus's compressor threshold (no older row on a bus)")
	refused(busSlotConfig(1, chain, 128, busPoint(2, 0, 0, 500)), "a lane on a stage that is not there", "needs a stage")
	refused(busSlotConfig(1, chain, 128, busPoint(0, 3, 0, 1)), "a lane on a control the EQ lacks", "does not have")
	refused(busSlotConfig(1, chain, 128, busPoint(0, 0, 0, 20000)), "a lane value above the EQ's range", "eq.frequency = 20000Hz is outside 10Hz to 19845Hz")
	refused(busSlotConfig(1, nil, 128, busPoint(0, 0, 0, 500)), "a lane on a bus with no inserts", "needs a stage")
	bad := busSlotConfig(1, chain, 128, busPoint(0, 0, 0, 500))
	bad.Automation[0].Track = 1
	refused(bad, "a lane on a bus that does not exist", "")
	macro := func(lo, hi float32) Config {
		id, _ := InsertBusSlotParam(0, 0)
		cfg := busSlotConfig(1, chain, 128)
		cfg.MacroMappings = []MacroMapping{{Macro: 0, Track: 0, Param: uint16(id), Min: lo, Max: hi}}
		return cfg
	}
	ok(macro(100, 2000), "a macro on the bus's EQ frequency")
	refused(macro(100, 25000), "a macro whose top is outside the EQ's range", "outside 10Hz to 19845Hz")
	id, _ := InsertBusSlotParam(0, 0)
	if RouteSupported(id) {
		t.Error("a modulator route may target a bus slot")
	}
}

// A lane on a bus slot renders to one SHA-256 at every block size (G5), and
// the digest is pinned.
func TestBusInsertSlotBlockSizeIndependent(t *testing.T) {
	tone := slotKindConfig("eq")
	sweep := slotKindConfig("eq")
	sweep.EQ.Type, sweep.EQ.FrequencyHz = pro.Lowpass, 18000
	lane := []cmd.Command{busPoint(2, 0, 0, 400), busPoint(1, 0, 480, -24), busPoint(2, 0, 960, 9000), busPoint(1, 5, 1500, .3)}
	var want [32]byte
	for _, block := range []int{32, 128, 1024, 4096} {
		e := newSlotEngine(t, busSlotConfig(1, []TrackEffectConfig{tone, slotKindConfig("comp"), sweep}, block, lane...))
		e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		h := sha256.New()
		l, r := make([]float32, block), make([]float32, block)
		for rendered := 0; rendered < 32768; rendered += block {
			e.Render(l, r)
			for i := range l {
				fmt.Fprintf(h, "%08x%08x", math.Float32bits(l[i]), math.Float32bits(r[i]))
			}
		}
		if e.faulted {
			t.Fatalf("block %d: engine faulted", block)
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		if block == 32 {
			want = sum
			t.Logf("digest %x", sum)
			if got := fmt.Sprintf("%x", sum); got != busSlotLaneDigest {
				t.Errorf("the bus lane renders to %s, pinned %s", got, busSlotLaneDigest)
			}
		} else if sum != want {
			t.Errorf("block %d renders to %x, block 32 to %x", block, sum, want)
		}
	}
}

// busSlotLaneDigest is the SHA-256 of the frames the test above renders (amd64).
const busSlotLaneDigest = "be8ff8951f8a7760084e8216f10418e3bcbdc631ab7f7f51a368f8841398b5c6"

// Every control of every kind on a bus is put back to the state of a fresh
// engine by a song start and a loop restart, by lane and by scene setting, with
// the stage under test third in the chain.
func TestEveryBusInsertSlotRestoresLikeAFreshEngine(t *testing.T) {
	cases := 0
	for _, kind := range paramdefs.InsertKinds() {
		for i, control := range kind.Controls {
			for _, variant := range []string{"lane", "scene"} {
				t.Run(fmt.Sprintf("%s.%s/%s", kind.Kind, control.Name, variant), func(t *testing.T) {
					chain := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("drive"), slotKindConfig(kind.Kind)}
					value := float32(control.Min + .31*(control.Max-control.Min))
					id, _ := InsertBusSlotParam(2, i)
					cfg := busSlotConfig(1, chain, 128)
					if variant == "lane" {
						cfg.Automation = []cmd.Command{busPoint(2, i, 0, value)}
					} else {
						cfg.Schedule, cfg.Clips, cfg.Assets = nil, nil, nil
						cfg.Track[0].Kind = VoiceAcid
						cfg.Scenes = []Scene{{Settings: []SceneSetting{{Track: 0, ID: id, Value: value}}}}
						cfg.Song = []SongEntry{{Scene: 0, Bars: 1}}
					}
					fresh := newSlotEngine(t, cfg)
					want := busState(fresh)
					e := newSlotEngine(t, cfg)
					e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
					compRenderBlocks(e, 8)
					if busState(e) == want {
						t.Fatal("the control never moved")
					}
					if !e.restoreSceneDefaults() {
						t.Fatal("restoreSceneDefaults failed")
					}
					if got := busState(e); got != want {
						t.Fatalf("a song start left\n got %.500s\nwant %.500s", got, want)
					}
					if variant == "lane" {
						e.Push(busPoint(2, i, 0, value))
						compRenderBlocks(e, 2)
						if busState(e) == want {
							t.Fatal("the control did not move again")
						}
						if !e.restartAutomationLanes() {
							t.Fatal("restartAutomationLanes failed")
						}
						if got := busState(e); got != want {
							t.Fatalf("a loop restart left\n got %.500s\nwant %.500s", got, want)
						}
					}
					if e.faulted {
						t.Fatal("engine faulted")
					}
				})
				cases++
			}
		}
	}
	if cases != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("%d cases", cases)
	}
}

// A compressor's makeup written as automatic on a bus goes back to automatic
// at a loop restart and a song start, as on a track.
func TestBusInsertSlotMakeupReturnsToAutomatic(t *testing.T) {
	auto := slotKindConfig("comp")
	auto.Comp.MakeupAuto = true
	e := newSlotEngine(t, busSlotConfig(1, []TrackEffectConfig{slotKindConfig("eq"), auto}, 128, busPoint(1, 4, 0, 6)))
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 4)
	if p := e.groupBuses[0].chain.stages[1].comp.Params(); p.MakeupAuto || p.MakeupDB != 6 {
		t.Fatalf("the lane left makeup %+v", p)
	}
	if !e.restartAutomationLanes() {
		t.Fatal("restartAutomationLanes failed")
	}
	if p := e.groupBuses[0].chain.stages[1].comp.Params(); !p.MakeupAuto {
		t.Fatalf("a loop restart left makeup %+v, want automatic", p)
	}
	e.Push(busPoint(1, 4, 0, 6))
	compRenderBlocks(e, 2)
	if !e.restoreSceneDefaults() {
		t.Fatal("restoreSceneDefaults failed")
	}
	if p := e.groupBuses[0].chain.stages[1].comp.Params(); !p.MakeupAuto {
		t.Fatalf("a song start left makeup %+v, want automatic", p)
	}
}

// The bus validators (prepared and from the engine) check a value with the
// stage's own Validate and refuse a stage or control that is not there; the
// compressor's automatic makeup is refused as a preview and accepted as a score
// value; the sentence names the setting, the value and the range.
func TestBusInsertSlotPreviewValidator(t *testing.T) {
	auto := slotKindConfig("comp")
	auto.Comp.MakeupAuto = true
	cfg := busSlotConfig(1, []TrackEffectConfig{slotKindConfig("eq"), auto}, 128)
	prepared := PrepareBusValidators(&cfg)[0]
	e := newSlotEngine(t, cfg)
	live := e.BusPreviewValidator(0)
	for name, v := range map[string]PreviewParamValidator{"prepared": prepared, "engine": live} {
		id := func(stage, control int) kernel.ParamID { x, _ := InsertBusSlotParam(stage, control); return x }
		if err := v.Validate(id(0, 0), 500); err != nil {
			t.Errorf("%s: a good frequency was refused: %v", name, err)
		}
		if err := v.Validate(id(0, 0), 25000); err == nil {
			t.Errorf("%s: a frequency above the range was accepted", name)
		}
		if got := v.InsertSlotRefusal(id(0, 0), 25000, "cut"); got != "cut.frequency = 25000Hz is outside 10Hz to 19845Hz" {
			t.Errorf("%s: sentence %q", name, got)
		}
		if err := v.Validate(id(0, 3), 1); err == nil {
			t.Errorf("%s: a control the EQ lacks was accepted", name)
		}
		if err := v.Validate(id(5, 0), 1); err == nil {
			t.Errorf("%s: a stage that is not there was accepted", name)
		}
		if err := v.Validate(id(1, 4), 3); err == nil {
			t.Errorf("%s: a preview of automatic makeup was accepted", name)
		}
		if err := v.ValidateAuthored(id(1, 4), 3); err != nil {
			t.Errorf("%s: the score's own makeup was refused: %v", name, err)
		}
		// A bus has no older row for a setting: a lone EQ's slot is the address.
		if v.InsertSlotHasOlderRow(id(0, 0)) {
			t.Errorf("%s: a bus slot claims an older row", name)
		}
		if got := v.InsertSlotKind(id(1, 0)); got != "comp" {
			t.Errorf("%s: kind %q", name, got)
		}
	}
}

// A loop wrap during playback, lanes on a bus's EQ and its compressor: each
// lane moves its control away from the authored value at 0.5 s, the song ends
// at 1.5 s and starts again, and the second pass opens with both controls at
// their authored values until the lanes move them again. The engine keeps
// playing, with energy, after the wrap.
func TestBusInsertLanesRestartOnSongLoop(t *testing.T) {
	eq := slotKindConfig("eq")
	eq.EQ.Type, eq.EQ.FrequencyHz, eq.EQ.GainDB = pro.Lowpass, 9000, 0
	comp := slotKindConfig("comp")
	comp.Comp.Threshold = -6
	cfg := busSlotConfig(1.5, []TrackEffectConfig{eq, comp}, 128, busPoint(0, 0, 960, 300), busPoint(1, 0, 960, -30))
	cfg.LoopSong = true
	e := newSlotEngine(t, cfg)
	chain := e.groupBuses[0].chain
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	var energy float64
	block := func(seconds float64) {
		for range int(seconds * masterTestRate / 128) {
			e.Render(l[:], r[:])
			for _, v := range l {
				energy += float64(v) * float64(v)
			}
		}
	}
	expect := func(when string, freq, threshold float64) {
		t.Helper()
		if got := chain.stages[0].eqBand.FrequencyHz; got != freq {
			t.Errorf("%s: the EQ is at %g Hz, want %g", when, got, freq)
		}
		if got := chain.stages[1].comp.Params().Threshold; got != threshold {
			t.Errorf("%s: the threshold is %g dB, want %g", when, got, threshold)
		}
	}
	block(.45)
	expect("before the lanes move", 9000, -6)
	block(.9) // 1.35 s
	expect("late in the first pass", 300, -30)
	block(.3) // 1.65 s: the loop wrapped at 1.5 s
	energy = 0
	expect("early in the second pass", 9000, -6)
	block(.9) // 2.55 s
	expect("late in the second pass", 300, -30)
	block(.45)
	if !e.Playing() || e.faulted || energy == 0 {
		t.Fatalf("after the wrap: playing %v faulted %v energy %g", e.Playing(), e.faulted, energy)
	}
}

// A lane whose first point is at tick 0 holds that value from the first
// sample of each pass: at the wrap the control returns to the authored value
// and the point at tick 0 moves it at once.
func TestBusInsertLaneWithAPointAtTickZeroOpensEachPassAtIt(t *testing.T) {
	eq := slotKindConfig("eq")
	eq.EQ.Type, eq.EQ.FrequencyHz, eq.EQ.GainDB = pro.Lowpass, 9000, 0
	cfg := busSlotConfig(1.5, []TrackEffectConfig{eq, slotKindConfig("eq")}, 128, busPoint(0, 0, 0, 300), busPoint(0, 0, 2880, 6000))
	cfg.LoopSong = true
	e := newSlotEngine(t, cfg)
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	render := func(seconds float64) {
		for range int(seconds * masterTestRate / 128) {
			e.Render(l[:], r[:])
		}
	}
	freq := func() float64 { return e.groupBuses[0].chain.stages[0].eqBand.FrequencyHz }
	render(.2)
	if freq() != 300 {
		t.Fatalf("first pass, 0.2 s in: %g Hz, want 300", freq())
	}
	render(1.3 + .2) // 0.2 s into the second pass
	if freq() != 300 {
		t.Fatalf("second pass, 0.2 s in: %g Hz, want the lane's first value 300", freq())
	}
}
