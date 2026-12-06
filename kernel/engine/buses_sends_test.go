//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/acid"
)

// busSendConfig is one acid track on the music bus, sending to group buses.
// The track sounds from tick 0.
func busSendConfig(buses []GroupBusConfig, routing *RoutingConfig) Config {
	step, _ := seq.PackStep(seq.Step{Note: 36, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	patterns := make([]PatternBank, 1)
	patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	patterns[0].Slots[0].Steps[0] = step
	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  4,
		BPMMilli:   120_000,
		Seed:       7,
		Patterns:   patterns,
		Scenes:     []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}},
		Song:       []SongEntry{{Scene: 0, Bars: 1}},
		GroupBuses: buses,
		Routing:    routing,
	}
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainSet: true}
	return cfg
}

// renderBusTaps renders blocks of frames and returns the taps.
func renderBusTaps(t *testing.T, cfg Config, blocks int) []TapFrame {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var taps []TapFrame
	l, r := make([]float32, 128), make([]float32, 128)
	for b := 0; b < blocks; b++ {
		frames := make([]TapFrame, 128)
		e.RenderWithTaps(l, r, frames)
		if e.faulted {
			t.Fatalf("engine faulted in block %d", b)
		}
		taps = append(taps, frames...)
	}
	return taps
}

func busPeak(taps []TapFrame, bus int) float64 {
	var peak float64
	for _, f := range taps {
		for _, s := range []float32{f.GroupBuses[bus].Left, f.GroupBuses[bus].Right} {
			peak = math.Max(peak, math.Abs(float64(s)))
		}
	}
	return peak
}

func auxBuses() []GroupBusConfig {
	return []GroupBusConfig{{Name: "room", GainSet: true, OutMaster: true}}
}

func TestBusSendPostFollowsFaderPreDoesNot(t *testing.T) {
	peaks := map[string]float64{}
	for _, tc := range []struct {
		name   string
		gainDB float64
		pre    bool
	}{{"post0", 0, false}, {"post6", -6.0206, false}, {"pre0", 0, true}, {"pre6", -6.0206, true}} {
		routing := &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .5, Pre: tc.pre}}}}
		cfg := busSendConfig(auxBuses(), routing)
		cfg.Track[0].GainDB = tc.gainDB
		peaks[tc.name] = busPeak(renderBusTaps(t, cfg, 24), 0)
		if peaks[tc.name] < 1e-4 {
			t.Fatalf("%s: aux bus is silent", tc.name)
		}
	}
	if d := math.Abs(peaks["post6"]/peaks["post0"] - .5); d > .001 {
		t.Fatalf("post send: fader down 6.02 dB moved the aux input by ratio %g, want 0.5", peaks["post6"]/peaks["post0"])
	}
	if d := math.Abs(peaks["pre6"]/peaks["pre0"] - 1); d > .001 {
		t.Fatalf("pre send: fader moved the aux input by ratio %g, want 1", peaks["pre6"]/peaks["pre0"])
	}
}

func TestBusSendCarriesTheTrackSamplesAtTheSendLevel(t *testing.T) {
	routing := &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .25}}}}
	cfg := busSendConfig(auxBuses(), routing)
	cfg.Track[0].GainDB = -6
	taps := renderBusTaps(t, cfg, 24)
	// The aux bus applies its own fader and pan law, so the ratio of its
	// input to the track at the send level must be one constant.
	var ratio, worst float64
	for _, f := range taps {
		want := float64(f.Tracks[0].Left) * .25
		if math.Abs(want) < 1e-4 {
			continue
		}
		got := float64(f.GroupBuses[0].Left) / want
		if ratio == 0 {
			ratio = got
		}
		worst = math.Max(worst, math.Abs(got-ratio))
	}
	if ratio == 0 {
		t.Fatal("track is silent")
	}
	if worst > 1e-5 {
		t.Fatalf("aux input is not the track at the send level: ratio varies by %g around %g", worst, ratio)
	}
}

func TestBusSendTargetDeclaredEarlierArrivesOnTheSameFrame(t *testing.T) {
	// Bus 1 (room) is declared before bus 2 (feed), which sends to it. The
	// order must still run feed first, so the send arrives on the frame it
	// leaves feed.
	buses := []GroupBusConfig{
		{Name: "room", GainSet: true, OutMaster: true},
		{Name: "feed", GainSet: true, OutMaster: true, GainDB: 0},
	}
	routing := &RoutingConfig{BusBusSends: [][]BusSendConfig{nil, {{Bus: 1, Gain: 1, Pre: true}}}}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GroupBus = 2
	taps := renderBusTaps(t, cfg, 24)
	first := func(bus int) int {
		for i, f := range taps {
			if f.GroupBuses[bus].Left != 0 || f.GroupBuses[bus].Right != 0 {
				return i
			}
		}
		return -1
	}
	feed, room := first(1), first(0)
	if feed < 0 || room != feed {
		t.Fatalf("feed bus sounds at frame %d, room at frame %d; want the same frame", feed, room)
	}
	for i, f := range taps {
		if f.GroupBuses[0] != f.GroupBuses[1] {
			t.Fatalf("frame %d: room %v differs from a unity pre send of feed %v", i, f.GroupBuses[0], f.GroupBuses[1])
		}
	}
}

func TestBusSendOrderOfNestedBusesWithoutSendsIsUnchanged(t *testing.T) {
	buses := []GroupBusConfig{
		{Name: "a", GainSet: true, OutMaster: true, OutGroupBus: 3},
		{Name: "b", GainSet: true, OutMaster: true, OutGroupBus: 3},
		{Name: "c", GainSet: true, OutMaster: true},
		{Name: "d", GainSet: true, OutMaster: true, OutGroupBus: 1},
	}
	e, err := New(busSendConfig(buses, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := e.groupBusOrder, []int{1, 3, 0, 2}; len(got) != 4 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestBusSendRefusesCyclesAndBadSends(t *testing.T) {
	cycle := []GroupBusConfig{
		{Name: "a", GainSet: true, OutMaster: true, OutGroupBus: 2},
		{Name: "b", GainSet: true, OutMaster: true},
	}
	routing := &RoutingConfig{BusBusSends: [][]BusSendConfig{nil, {{Bus: 1, Gain: .5}}}}
	if _, err := New(busSendConfig(cycle, routing)); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("out edge plus send edge: got %v, want a cycle error", err)
	}
	for name, routing := range map[string]*RoutingConfig{
		"self":      {BusBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .5}}}},
		"range":     {TrackBusSends: [][]BusSendConfig{{{Bus: 2, Gain: .5}}}},
		"twice":     {TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .5}, {Bus: 1, Gain: .2}}}},
		"gain":      {TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: 1.5}}}},
		"nan":       {TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: math.NaN()}}}},
		"too long":  {TrackBusSends: [][]BusSendConfig{make([]BusSendConfig, 9)}},
		"two lists": {TrackBusSends: [][]BusSendConfig{nil, nil}},
	} {
		if _, err := New(busSendConfig(auxBuses(), routing)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := New(busSendConfig(nil, &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .5}}}})); err == nil {
		t.Error("a bus send with no group bus: want an error")
	}
}

func TestMutedBusAndItsSendsAreSilentEvenUnderLevelAutomation(t *testing.T) {
	buses := []GroupBusConfig{
		{Name: "room", GainSet: true, OutMaster: true},
		{Name: "feed", GainSet: true, OutMaster: true, Mute: true},
	}
	routing := &RoutingConfig{BusBusSends: [][]BusSendConfig{nil, {{Bus: 1, Gain: 1}}}}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GroupBus = 2
	cfg.Automation = []cmd.Command{
		{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamMixBusLevel), Tick: 0, Arg0: math.Float32bits(0)},
	}
	cfg.Song = nil
	cfg.Schedule = []ScheduleEvent{{Tick: 0, EndTick: 1920, Kind: ScheduleScene, Scene: 0}}
	taps := renderBusTaps(t, cfg, 24)
	if p := busPeak(taps, 1); p != 0 {
		t.Fatalf("muted bus is not silent: peak %g", p)
	}
	if p := busPeak(taps, 0); p != 0 {
		t.Fatalf("send from a muted bus is not silent: peak %g", p)
	}
	// The same score unmuted sounds, so the silence came from the mute.
	buses[1].Mute = false
	if p := busPeak(renderBusTaps(t, cfg, 24), 0); p < 1e-4 {
		t.Fatalf("unmuted control is silent: peak %g", p)
	}
}

// Pinned output of the bus routing: a track sends post to one bus and pre to
// another, which also sends to the first, and one bus is muted. A change here
// changes the sound of every score that sends to a bus.
func TestBusSendDigest(t *testing.T) {
	buses := []GroupBusConfig{
		{Name: "room", GainSet: true, OutMaster: true, GainDB: -6},
		{Name: "punch", GainSet: true, OutMaster: true, GainDB: -3, Pan: .25},
		{Name: "cut", GainSet: true, OutMaster: true, Mute: true},
	}
	routing := &RoutingConfig{
		TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: .35}, {Bus: 2, Gain: .5, Pre: true}, {Bus: 3, Gain: 1}}},
		BusBusSends:   [][]BusSendConfig{nil, {{Bus: 1, Gain: .2}}, {{Bus: 1, Gain: 1}}},
	}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GainDB = -4
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	h := sha256.New()
	var word [4]byte
	l, r := make([]float32, 128), make([]float32, 128)
	taps := make([]TapFrame, 128)
	for b := 0; b < 48; b++ {
		e.RenderWithTaps(l, r, taps)
		for i := range l {
			for _, v := range []float32{l[i], r[i], taps[i].GroupBuses[0].Left, taps[i].GroupBuses[1].Right} {
				binary.LittleEndian.PutUint32(word[:], math.Float32bits(v))
				h.Write(word[:])
			}
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	const want = "8994299702539ccee38b03697183dab4eb17cdbbfc6a4d34d0fc15ff63f87596"
	if got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}

func firstBusSample(taps []TapFrame, bus int) int {
	for i, f := range taps {
		if f.GroupBuses[bus].Left != 0 || f.GroupBuses[bus].Right != 0 {
			return i
		}
	}
	return -1
}

// A send leaves the track before the track's out bus adds its chain latency,
// so the send is held back by that latency and reaches the parallel bus with
// the dry signal, not before it.
func TestBusSendArrivesWithTheDrySignalOnALatentOutBus(t *testing.T) {
	const partition = 128
	buses := []GroupBusConfig{
		{Name: "drums", GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{convolutionStage("room", 0, partition)}},
		{Name: "par", GainSet: true, OutMaster: true},
	}
	for _, pre := range []bool{false, true} {
		routing := &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 2, Gain: 1, Pre: pre}}}}
		cfg := busSendConfig(buses, routing)
		cfg.Track[0].GroupBus = 1
		taps := renderBusTaps(t, cfg, 24)
		dry, par := firstBusSample(taps, 0), firstBusSample(taps, 1)
		if dry < partition || par != dry {
			t.Fatalf("pre=%v: drums bus sounds at frame %d, par at frame %d; want the same frame, at least %d", pre, dry, par, partition)
		}
	}
	// With no latency on the out bus nothing is delayed.
	plain := []GroupBusConfig{{Name: "drums", GainSet: true, OutMaster: true}, {Name: "par", GainSet: true, OutMaster: true}}
	cfg := busSendConfig(plain, &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 2, Gain: 1}}}})
	cfg.Track[0].GroupBus = 1
	taps := renderBusTaps(t, cfg, 24)
	if a, b := firstBusSample(taps, 0), firstBusSample(taps, 1); a < 0 || a != b {
		t.Fatalf("no latency: drums at %d, par at %d", a, b)
	}
}

// A bus's send is held back by the latency of the buses above the sender.
func TestBusToBusSendArrivesWithTheDrySignalOnALatentOutBus(t *testing.T) {
	const partition = 128
	buses := []GroupBusConfig{
		{Name: "latent", GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{convolutionStage("room", 0, partition)}},
		{Name: "sub", GainSet: true, OutMaster: true, OutGroupBus: 1},
		{Name: "par", GainSet: true, OutMaster: true},
	}
	routing := &RoutingConfig{BusBusSends: [][]BusSendConfig{nil, {{Bus: 3, Gain: 1}}}}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GroupBus = 2
	taps := renderBusTaps(t, cfg, 24)
	dry, par := firstBusSample(taps, 0), firstBusSample(taps, 2)
	if dry < partition || par != dry {
		t.Fatalf("latent bus sounds at frame %d, par at frame %d; want the same frame", dry, par)
	}
}

// level = off and mute stay separate flags in the engine: a lane lifts the
// first and not the second.
func TestMuteIsNotLiftedWhenLevelOffIsAlsoSet(t *testing.T) {
	buses := []GroupBusConfig{{Name: "x", GainSet: true, OutMaster: true, Off: true, Mute: true}}
	cfg := busSendConfig(buses, nil)
	cfg.Track[0].GroupBus = 1
	cfg.Automation = []cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixBusLevel), Tick: 0, Arg0: math.Float32bits(0)}}
	cfg.Schedule = []ScheduleEvent{{Tick: 0, EndTick: 1920, Kind: ScheduleScene, Scene: 0}}
	cfg.Song = nil
	if p := busPeak(renderBusTaps(t, cfg, 24), 0); p != 0 {
		t.Fatalf("muted bus with level off sounds under automation: peak %g", p)
	}
}

// A track that leaves the layer mask and returns keeps draining its delayed
// send, so the aux bus matches the dry path frame for frame and no old audio
// plays on return.
func TestDelayedBusSendDrainsWhileTheTrackIsOffTheLayerMask(t *testing.T) {
	const partition = 128
	buses := []GroupBusConfig{
		{Name: "drums", GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{convolutionStage("room", 0, partition)}},
		{Name: "par", GainSet: true, OutMaster: true},
	}
	// A unity post send to a bus with the same gain and pan: the aux bus must
	// equal the drums bus, which is the dry path through its latency.
	routing := &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 2, Gain: 1}}}}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GroupBus = 1
	cfg.Track[0].GainDB = 0
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	l, r := make([]float32, 64), make([]float32, 64)
	mask := e.layerMask
	sawSound := false
	for block := 0; block < 400; block++ {
		// Off the mask for blocks 5 to 9, which is less than one latency
		// (128 frames) in the middle of a note and then past it.
		if block >= 5 && block < 9 {
			e.layerMask = 0
		} else {
			e.layerMask = mask
		}
		taps := make([]TapFrame, len(l))
		e.RenderWithTaps(l, r, taps)
		for i, f := range taps {
			if f.GroupBuses[0] != f.GroupBuses[1] {
				t.Fatalf("block %d frame %d: drums %v, par %v", block, i, f.GroupBuses[0], f.GroupBuses[1])
			}
			sawSound = sawSound || f.GroupBuses[1].Left != 0
		}
	}
	if !sawSound {
		t.Fatal("the aux bus never sounded")
	}
}

// A send delay beyond the 4096-frame limit is refused with a message that
// names the sender, the target and the delay.
func TestBusSendDelayOverTheLimitNamesTheSend(t *testing.T) {
	stage := convolutionStage("room", 0, 2048)
	buses := []GroupBusConfig{
		{Name: "drums", GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{stage, stage, stage}},
		{Name: "par", GainSet: true, OutMaster: true},
	}
	cfg := busSendConfig(buses, &RoutingConfig{TrackBusSends: [][]BusSendConfig{{{Bus: 2, Gain: 1}}}})
	cfg.Track[0].GroupBus = 1
	_, err := New(cfg)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"track 1", "bus par", "6144 frames"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
}
