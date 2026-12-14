//go:build !tinygo || band

package engine

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/brass"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

func bandTestConfig(stage bool) Config {
	pack := func(note, vel uint8, slide, accent bool) uint32 {
		v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel, Slide: slide, Accent: accent})
		if err != nil {
			panic(err)
		}
		return v
	}

	var patBrass, patChimes seq.Pattern
	patBrass.Len = 4
	patBrass.StepTicks = 120
	patBrass.GatePercent = 80
	patBrass.Steps[0] = pack(48, 110, false, true)
	patBrass.Chords[0] = seq.ChordStep{Notes: [4]uint8{48, 55, 60, 64}, Count: 4}
	patBrass.Steps[1] = pack(50, 100, true, false)
	patBrass.Steps[2] = pack(52, 100, false, false)

	patChimes.Len = 4
	patChimes.StepTicks = 120
	patChimes.GatePercent = 80
	patChimes.Steps[0] = pack(72, 100, false, false)
	patChimes.Chords[0] = seq.ChordStep{Notes: [4]uint8{72, 76, 79}, Count: 3}
	patChimes.Steps[2] = pack(84, 105, false, false)

	drums := new([16][drum.LaneCount]seq.Pattern)
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		drums[0][lane].Len = 4
		drums[0][lane].StepTicks = 120
		drums[0][lane].GatePercent = 80
	}
	drums[0][drum.BD].Steps[0] = pack(uint8(drum.BD), 110, false, false)
	drums[0][drum.BD].Steps[3] = pack(uint8(drum.BD), 100, false, false)
	drums[0][drum.SD].Steps[1] = pack(uint8(drum.SD), 110, false, false)
	drums[0][drum.SD].Steps[2] = pack(uint8(drum.SD), 100, false, false)

	kit := &[drum.LaneCount]KitLaneBinding{}
	kit[drum.SD] = KitLaneBinding{Kind: KitLaneBattery, BatteryRole: modeledkit.BandDrumSnare, BatteryLevelDB: -6, BatteryPan: 0, BatteryRollEnabled: true}
	kit[drum.BD] = KitLaneBinding{Kind: KitLaneBattery, BatteryRole: modeledkit.BandDrumBass1, BatteryLevelDB: -6, BatteryPan: 0, BatteryRollEnabled: false}

	cfg := Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     3,
		MaxVoices:  64,
		BPMMilli:   120000,
		Seed:       4242,
		Track: [MaxTracks]TrackConfig{
			{Kind: VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &BrassSectionConfig{
				Profile: uint8(brass.ProfileTrumpet), Desks: 4, Spread: 0.7, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankLead), Dynamic: uint8(brass.DynamicF),
			}},
			{Kind: VoiceBandChimes, GainDB: -9, GainSet: true, Brass: &BrassSectionConfig{
				RankGroup: uint8(spatial.RankBattery),
			}},
			{Kind: VoiceDrums, GainDB: -6, GainSet: true, Kit: kit},
		},
		Patterns: []PatternBank{
			{Slots: [16]seq.Pattern{patBrass}},
			{Slots: [16]seq.Pattern{patChimes}},
			{Slots: [16]seq.Pattern{{Len: 4, StepTicks: 120, GatePercent: 80}}, Drums: drums},
		},
		Scenes: []Scene{
			{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}}},
		},
		Song: []SongEntry{{Scene: 0, Bars: 1}},
	}
	if stage {
		cfg.BandStage = &BandStageConfig{
			Enabled: true,
			Seats: [4]spatial.SeatConfig{
				{Group: spatial.RankLead},
				{Group: spatial.RankInner},
				{Group: spatial.RankLow},
				{Group: spatial.RankBattery},
			},
			Field: spatial.DefaultFieldConfig(spatial.FieldViewNearStand),
		}
	}
	return cfg
}

func renderBandBlocks(t *testing.T, e *Engine, blocks int) []float32 {
	t.Helper()
	out := make([]float32, 0, blocks*128*2)
	var left, right [128]float32
	for b := 0; b < blocks; b++ {
		e.Render(left[:], right[:])
		out = append(out, left[:]...)
		out = append(out, right[:]...)
	}
	if e.faulted {
		t.Fatal("band engine faulted during render")
	}
	return out
}

func bandFloatsBytes(samples []float32) []byte {
	var buf bytes.Buffer
	for _, s := range samples {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], math.Float32bits(s))
		buf.Write(b[:])
	}
	return buf.Bytes()
}

func TestBandVoicesEngineRenderDeterministic(t *testing.T) {
	cfg := bandTestConfig(true)

	e1, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e1.TrackPolyphonic(0) || !e1.TrackPolyphonic(1) {
		t.Fatal("expected brass and chime tracks to report polyphonic")
	}
	if !e1.bandStageActive() {
		t.Fatal("expected band stage to be active")
	}
	if got := e1.trackBandRank(2); got != uint8(spatial.RankBattery) {
		t.Fatalf("drum track bandRank = %d, want RankBattery (%d)", got, spatial.RankBattery)
	}
	if !e1.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	first := renderBandBlocks(t, e1, 96)

	energy := 0.0
	for _, s := range first {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			t.Fatal("non-finite sample in band render")
		}
		energy += float64(s) * float64(s)
	}
	if energy < 0.001 {
		t.Fatalf("expected non-zero band render energy, got %v", energy)
	}

	// A second engine from the same config renders bit-identical audio.
	e2, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e2.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	second := renderBandBlocks(t, e2, 96)
	if !bytes.Equal(bandFloatsBytes(first), bandFloatsBytes(second)) {
		t.Fatal("two band engines from one config diverged")
	}

	// Reset restores bit-identical rendering of the same run.
	e1.Reset()
	if !e1.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to restart playback after Reset")
	}
	afterReset := renderBandBlocks(t, e1, 96)
	if !bytes.Equal(bandFloatsBytes(first), bandFloatsBytes(afterReset)) {
		for i := range first {
			if first[i] != afterReset[i] {
				t.Fatalf("band render after Reset diverged at sample %d (frame %d): %v vs %v", i, i/2, first[i], afterReset[i])
			}
		}
		t.Fatal("band render after Reset diverged from the first run")
	}
}

func TestBandVoicesWithoutStageRender(t *testing.T) {
	// A nil BandStage leaves the plain mix path in charge; the band voices
	// themselves still sound.
	e, err := New(bandTestConfig(false))
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if e.bandStageActive() {
		t.Fatal("band stage must be inactive without a BandStage config")
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	out := renderBandBlocks(t, e, 48)
	energy := 0.0
	for _, s := range out {
		energy += float64(s) * float64(s)
	}
	if energy < 0.001 {
		t.Fatalf("expected non-zero band render energy without stage, got %v", energy)
	}

	// Stage-enabled RMS must not double dry signal relative to stage-disabled.
	withStage, err := New(bandTestConfig(true))
	if err != nil {
		t.Fatalf("engine.New stage: %v", err)
	}
	if !withStage.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start stage playback")
	}
	stageOut := renderBandBlocks(t, withStage, 48)
	var stageEnergy float64
	for _, s := range stageOut {
		stageEnergy += float64(s) * float64(s)
	}
	rmsRatio := math.Sqrt(stageEnergy / energy)
	if rmsRatio > 1.6 || rmsRatio < 0.4 {
		t.Fatalf("band stage RMS ratio vs plain mix = %.3f, want in [0.4, 1.6] (no doubled dry)", rmsRatio)
	}
}

func TestBandBrassDynamicFloorAndStepExpression(t *testing.T) {
	renderRMS := func(dyn brass.DynamicLevel, vel uint8, accent bool, pressure float32) float64 {
		var pat seq.Pattern
		pat.Len = 4
		pat.StepTicks = 120
		pat.GatePercent = 95
		step, err := seq.PackStep(seq.Step{Note: 55, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel, Accent: accent})
		if err != nil {
			t.Fatal(err)
		}
		pat.Steps[0] = step
		if pressure > 0 {
			pat.Expression = new([64]seq.Expression)
			pat.Expression[0] = seq.Expression{Pressure: pressure, Timbre: 0.5, Set: true}
		}
		cfg := Config{
			SampleRate: 48000,
			MaxBlock:   128,
			Tracks:     1,
			MaxVoices:  32,
			BPMMilli:   120000,
			Seed:       1911,
			Track: [MaxTracks]TrackConfig{
				{Kind: VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &BrassSectionConfig{
					Profile: uint8(brass.ProfileTrumpet), Desks: 4, Spread: 0.7, CorrelationRho: 0.35,
					RankGroup: uint8(spatial.RankLead), Dynamic: uint8(dyn),
				}},
			},
			Patterns: []PatternBank{{Slots: [16]seq.Pattern{pat}}},
			Scenes:   []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}},
			Song:     []SongEntry{{Scene: 0, Bars: 1}},
		}
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
			t.Fatal("failed to start playback")
		}
		samples := renderBandBlocks(t, e, 48)
		var sumSq float64
		for _, s := range samples {
			sumSq += float64(s) * float64(s)
		}
		return math.Sqrt(sumSq / float64(len(samples)))
	}

	soft := renderRMS(brass.DynamicP, 50, false, 0)
	loud := renderRMS(brass.DynamicFF, 120, true, 0)
	if !(soft > 0 && loud > soft*1.35) {
		t.Fatalf("expected DynamicP soft (%.5f) measurably quieter than DynamicFF loud (%.5f)", soft, loud)
	}
	swelled := renderRMS(brass.DynamicP, 50, false, 0.95)
	if !(swelled > soft*1.25) {
		t.Fatalf("expected step pressure expression (%.5f) to lift soft brass (%.5f)", swelled, soft)
	}
}

func TestBandVoicesRenderAllocations(t *testing.T) {
	e, err := New(bandTestConfig(true))
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	var left, right [128]float32
	// Warm every path (pattern onsets, chords, slide and stage) first:
	// 48 blocks pass the step-1 slide at 6000 frames.
	for b := 0; b < 48; b++ {
		e.Render(left[:], right[:])
	}
	if e.faulted {
		t.Fatal("band engine faulted during warmup")
	}
	allocs := testing.AllocsPerRun(64, func() {
		e.Render(left[:], right[:])
	})
	if allocs != 0 {
		t.Fatalf("band Render allocated %v per 128-frame block, want 0", allocs)
	}
}

func TestBandBrassMidPhrasePressureOscillationSmoothRMS(t *testing.T) {
	// One tied MF phrase whose step pressure oscillates between 0.38 and
	// 0.68. Neither value crosses the strong-swell threshold around the
	// MF baseline (0.5+0.25), so the dynamic tier must stay put and the
	// gently blended pressure/edge contour should breathe in RMS terms
	// without abrupt per-block discontinuities.
	var pat seq.Pattern
	pat.Len = 8
	pat.StepTicks = 120
	pat.GatePercent = 95
	pat.Expression = new([64]seq.Expression)
	for i := 0; i < 8; i++ {
		pressure := float32(0.38)
		if i%2 == 1 {
			pressure = 0.68
		}
		pat.Expression[i] = seq.Expression{Pressure: pressure, Timbre: 0.5, Set: true}
		step, err := seq.PackStep(seq.Step{
			Note: 55, Gate: true, Tie: i > 0, Ratchet: 1, Probability: 100, Velocity: 90,
		})
		if err != nil {
			t.Fatal(err)
		}
		pat.Steps[i] = step
	}
	cfg := Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  32,
		BPMMilli:   120000,
		Seed:       1911,
		Track: [MaxTracks]TrackConfig{
			{Kind: VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &BrassSectionConfig{
				Profile: uint8(brass.ProfileTrumpet), Desks: 4, Spread: 0.7, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankLead), Dynamic: uint8(brass.DynamicMF),
			}},
		},
		Patterns: []PatternBank{{Slots: [16]seq.Pattern{pat}}},
		Scenes:   []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}},
		Song:     []SongEntry{{Scene: 0, Bars: 1}},
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}

	const blocks = 180
	const window = 8
	const skipBlocks = 32 // past the attack/edge rise of the opening note
	var blockRMS [blocks]float64
	var left, right [128]float32
	for b := 0; b < blocks; b++ {
		e.Render(left[:], right[:])
		var sumSq float64
		for i := range left {
			sumSq += float64(left[i])*float64(left[i]) + float64(right[i])*float64(right[i])
		}
		blockRMS[b] = math.Sqrt(sumSq / (2 * float64(len(left))))
	}
	if e.faulted {
		t.Fatal("band engine faulted during oscillation render")
	}
	allocs := testing.AllocsPerRun(32, func() {
		e.Render(left[:], right[:])
	})
	if allocs != 0 {
		t.Fatalf("oscillating band Render allocated %v per 128-frame block, want 0", allocs)
	}

	// Smooth over a trailing window (about four periods of the note) so
	// waveform phase does not masquerade as loudness movement.
	minRMS, maxRMS := math.Inf(1), 0.0
	maxJump := 0.0
	prev := 0.0
	for b := window - 1; b < blocks; b++ {
		var sumSq float64
		for w := b - window + 1; w <= b; w++ {
			sumSq += blockRMS[w] * blockRMS[w]
		}
		rms := math.Sqrt(sumSq / window)
		if !(rms > 0) || math.IsInf(rms, 0) || math.IsNaN(rms) {
			t.Fatalf("non-positive or non-finite smoothed RMS at block %d: %v", b, rms)
		}
		if b < skipBlocks {
			continue
		}
		if rms < minRMS {
			minRMS = rms
		}
		if rms > maxRMS {
			maxRMS = rms
		}
		if prev > 0 {
			if jump := math.Abs(rms-prev) / prev; jump > maxJump {
				maxJump = jump
			}
		}
		prev = rms
	}
	if maxRMS/minRMS < 1.03 {
		t.Fatalf("expected oscillating pressure to vary RMS, max/min smoothed RMS = %.3f (min %.5f, max %.5f)", maxRMS/minRMS, minRMS, maxRMS)
	}
	if maxJump >= 0.20 {
		t.Fatalf("oscillating pressure caused abrupt RMS discontinuity: max per-block smoothed jump %.3f", maxJump)
	}
}

func TestOrchestraVoicesEngineRenderDeterministicAndZeroAlloc(t *testing.T) {
	pack := func(note, vel uint8, slide, accent bool) uint32 {
		v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel, Slide: slide, Accent: accent})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	var patViolin, patCello, patHorn seq.Pattern
	for _, pat := range []*seq.Pattern{&patViolin, &patCello, &patHorn} {
		pat.Len = 4
		pat.StepTicks = 120
		pat.GatePercent = 90
	}
	patViolin.Steps[0] = pack(69, 100, false, false)
	patViolin.Chords[0] = seq.ChordStep{Notes: [4]uint8{69, 72, 76}, Count: 3}
	patViolin.Steps[1] = pack(71, 104, true, false)
	patViolin.Steps[2] = pack(72, 110, false, true)

	patCello.Steps[0] = pack(48, 98, false, false)
	patCello.Steps[2] = pack(52, 102, true, false)

	patHorn.Steps[0] = pack(55, 96, false, false)
	patHorn.Steps[2] = pack(57, 108, false, true)

	drums := new([16][drum.LaneCount]seq.Pattern)
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		drums[0][lane].Len = 4
		drums[0][lane].StepTicks = 120
		drums[0][lane].GatePercent = 80
	}
	drums[0][drum.BD].Steps[0] = pack(uint8(drum.BD), 112, false, true)
	drums[0][drum.SD].Steps[1] = pack(uint8(drum.SD), 92, false, false)
	drums[0][drum.CY].Steps[2] = pack(uint8(drum.CY), 110, false, true)

	kit := &[drum.LaneCount]KitLaneBinding{}
	kit[drum.BD] = KitLaneBinding{Kind: KitLaneBattery, BatteryRole: modeledkit.BandDrumTimpani1, BatteryLevelDB: -4, BatteryPan: -0.25, BatteryRollEnabled: true}
	kit[drum.SD] = KitLaneBinding{Kind: KitLaneBattery, BatteryRole: modeledkit.BandDrumConcertSnare, BatteryLevelDB: -6, BatteryPan: -0.15, BatteryRollEnabled: true}
	kit[drum.CY] = KitLaneBinding{Kind: KitLaneBattery, BatteryRole: modeledkit.BandDrumOrchCrash, BatteryLevelDB: -6, BatteryPan: 0.20}

	cfg := Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     4,
		MaxVoices:  64,
		BPMMilli:   96000,
		Seed:       7719,
		Track: [MaxTracks]TrackConfig{
			{Kind: VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &BrassSectionConfig{
				Profile: 16, Desks: 6, Spread: 0.72, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankLead), Dynamic: uint8(brass.DynamicMF),
			}},
			{Kind: VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &BrassSectionConfig{
				Profile: 18, Desks: 4, Spread: 0.65, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankInner), Dynamic: uint8(brass.DynamicMF),
			}},
			{Kind: VoiceBrassSection, GainDB: -7, GainSet: true, Brass: &BrassSectionConfig{
				Profile: uint8(brass.ProfileFrenchHorn), Desks: 4, Spread: 0.62, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankInner), Dynamic: uint8(brass.DynamicMF),
			}},
			{Kind: VoiceDrums, GainDB: -5, GainSet: true, Kit: kit},
		},
		Patterns: []PatternBank{
			{Slots: [16]seq.Pattern{patViolin}},
			{Slots: [16]seq.Pattern{patCello}},
			{Slots: [16]seq.Pattern{patHorn}},
			{Slots: [16]seq.Pattern{{Len: 4, StepTicks: 120, GatePercent: 80}}, Drums: drums},
		},
		Scenes: []Scene{
			{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}}},
		},
		Song: []SongEntry{{Scene: 0, Bars: 1}},
		BandStage: &BandStageConfig{
			Enabled: true,
			Seats:   spatial.DefaultOrchestraSeats(),
			Field:   spatial.DefaultConcertHallConfig(),
		},
	}

	e1, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	e2, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New(2): %v", err)
	}
	if !e1.TrackPolyphonic(0) || !e1.TrackPolyphonic(1) || !e1.TrackPolyphonic(2) {
		t.Fatal("expected bowed/horn tracks to report polyphonic")
	}
	if !e1.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) || !e2.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	out1 := renderBandBlocks(t, e1, 48)
	out2 := renderBandBlocks(t, e2, 48)
	var energy float64
	for _, s := range out1 {
		energy += float64(s) * float64(s)
	}
	if energy == 0 {
		t.Fatal("orchestra engine rendered silence")
	}
	if !bytes.Equal(bandFloatsBytes(out1), bandFloatsBytes(out2)) {
		t.Fatal("orchestra engine render was not bit-identical")
	}
	var left, right [128]float32
	allocs := testing.AllocsPerRun(32, func() {
		e1.Render(left[:], right[:])
	})
	if allocs != 0 {
		t.Fatalf("orchestra Render allocated %v per block, want 0", allocs)
	}
}

func TestBandNotePressureVelocityNuanceAndZeroAlloc(t *testing.T) {
	dyns := []brass.DynamicLevel{brass.DynamicP, brass.DynamicMF, brass.DynamicF, brass.DynamicFF}
	vels := []float32{-0.5, 0, 96.0 / 127, 110.0 / 127, 118.0 / 127, 1, 1.5}
	for _, dyn := range dyns {
		prev := float32(0)
		for _, vel := range vels {
			for _, accent := range []bool{false, true} {
				p := bandNotePressure(dyn, vel, accent)
				if p < 0.20 || p > 1 {
					t.Fatalf("bandNotePressure(%v, %v, %v) = %v, want clamped to [0.20, 1.0]", dyn, vel, accent, p)
				}
				if accent {
					plain := bandNotePressure(dyn, vel, false)
					if p < plain {
						t.Fatalf("accented pressure %v below unaccented %v at dyn %v vel %v", p, plain, dyn, vel)
					}
				}
			}
			p := bandNotePressure(dyn, vel, false)
			if prev != 0 && p < prev {
				t.Fatalf("bandNotePressure not monotonic at dyn %v vel %v: %v < previous %v", dyn, vel, p, prev)
			}
			prev = p
		}
	}
	// Strict nuance in the unclamped interior, including the 96..118
	// velocity band, and out-of-range velocities clamp to the endpoints.
	lo := bandNotePressure(brass.DynamicMF, 96.0/127, false)
	hi := bandNotePressure(brass.DynamicMF, 118.0/127, false)
	if !(hi > lo) {
		t.Fatalf("expected velocity nuance at DynamicMF: vel 118 pressure %v <= vel 96 pressure %v", hi, lo)
	}
	if p := bandNotePressure(brass.DynamicMF, 110.0/127, true); !(p > bandNotePressure(brass.DynamicMF, 110.0/127, false)) {
		t.Fatalf("expected accent to raise unclamped MF pressure, got %v", p)
	}
	if got, want := bandNotePressure(brass.DynamicMF, -1, false), bandNotePressure(brass.DynamicMF, 0, false); got != want {
		t.Fatalf("negative velocity not clamped to 0: %v vs %v", got, want)
	}
	if got, want := bandNotePressure(brass.DynamicMF, 2, false), bandNotePressure(brass.DynamicMF, 1, false); got != want {
		t.Fatalf("velocity above 1 not clamped: %v vs %v", got, want)
	}
	if p := bandNotePressure(brass.DynamicFF, 1, true); p != 1 {
		t.Fatalf("expected ceiling clamp at 1.0, got %v", p)
	}
	if p := bandNotePressure(brass.DynamicP, 0, false); p < 0.20 {
		t.Fatalf("expected floor clamp at 0.20, got %v", p)
	}

	// Zero allocations on a direct brass note-on plus a render block.
	e, err := New(bandTestConfig(true))
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}
	var left, right [128]float32
	noteOnAndRender := func() {
		_ = e.noteOnBandVoice(&e.voices[0], 60, 110, false, false)
		e.Render(left[:], right[:])
	}
	for i := 0; i < 8; i++ {
		noteOnAndRender()
	}
	if e.faulted {
		t.Fatal("band engine faulted during note-on warmup")
	}
	allocs := testing.AllocsPerRun(32, noteOnAndRender)
	if allocs != 0 {
		t.Fatalf("band note-on + Render allocated %v per run, want 0", allocs)
	}
}
