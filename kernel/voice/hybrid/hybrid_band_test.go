//go:build !tinygo || band

package hybrid

import (
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/voice/sample"
)

const attackLayerTestRate = 48000

func attackLayerTestMIDIFreq(note uint8) float64 {
	return 440 * detmath.Pow(2, float64(int(note)-69)/12)
}

func attackLayerTestQuantizePCM16(v float64) float32 {
	scaled := v * 32767
	if scaled >= 0 {
		scaled += 0.5
	} else {
		scaled -= 0.5
	}
	q := int32(scaled)
	if q > 32767 {
		q = 32767
	} else if q < -32768 {
		q = -32768
	}
	return float32(q) / 32767
}

// attackLayerTestInstrument builds a deterministic instrument whose single mono zone
// is a PCM16-quantized cosine at note's pitch, looped, so a same-note
// modeled cosine is phase-aligned with the recorded attack.
func attackLayerTestInstrument(t *testing.T, note uint8) *sample.Instrument {
	t.Helper()
	pcm := make([]float32, 2*attackLayerTestRate)
	omega := 2 * hybridPi * attackLayerTestMIDIFreq(note) / attackLayerTestRate
	for i := range pcm {
		pcm[i] = attackLayerTestQuantizePCM16(0.5 * detmath.Cos(omega*float64(i)))
	}
	keyLo := uint8(0)
	if note > 12 {
		keyLo = note - 12
	}
	keyHi := uint8(127)
	if note < 115 {
		keyHi = note + 12
	}
	zone := sample.Zone{
		Region: sample.Region{
			Left: pcm, SampleRate: attackLayerTestRate, RootKey: note,
			Start: 0, End: len(pcm), Loop: true, LoopStart: 0, LoopEnd: len(pcm),
		},
		KeyLow: keyLo, KeyHigh: keyHi, VelocityLow: 1, VelocityHigh: 127,
		Layer: 64, Count: 1, Gain: 1,
	}
	cfg := sample.DefaultInstrumentConfig()
	cfg.Voices = 4
	p, err := sample.NewInstrument(attackLayerTestRate, []sample.Zone{zone}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func attackLayerTestModeledSignal(note uint8, frames int) []float32 {
	omega := 2 * hybridPi * attackLayerTestMIDIFreq(note) / attackLayerTestRate
	model := make([]float32, frames)
	for i := range model {
		model[i] = float32(0.5 * detmath.Cos(omega*float64(i)))
	}
	return model
}

func attackLayerTestConfig() Config {
	return Config{HandoffMS: 45, LowBassHandoffMS: 75, CorrelationRho: 0.99, SlurSkipAttack: true}
}

func attackLayerTestNewLayer(t *testing.T, note uint8, cfg Config) *AttackLayer {
	t.Helper()
	layer, err := NewAttackLayer(attackLayerTestRate, attackLayerTestInstrument(t, note), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return layer
}

// attackLayerTestRenderMixed triggers note and mixes the phase-aligned modeled cosine for
// frames samples, returning the left channel.
func attackLayerTestRenderMixed(t *testing.T, note uint8, cfg Config, frames int) []float32 {
	t.Helper()
	layer := attackLayerTestNewLayer(t, note, cfg)
	used, suppress := layer.Trigger(note, 127, false, 0)
	if !used || !suppress {
		t.Fatalf("Trigger(note=%d) = (%v, %v), want (true, true)", note, used, suppress)
	}
	model := attackLayerTestModeledSignal(note, frames)
	out := make([]float32, frames)
	layer.MixBlock(model, model, out, out)
	return out
}

// attackLayerTestMaxDeviationDB returns the largest short-time RMS deviation, in dB,
// between mix and the phase-aligned modeled reference over windows of
// win samples starting at start. It measures level change across the
// handoff, not absolute level, so it is stable at any pitch.
func attackLayerTestMaxDeviationDB(mix, model []float32, start, win, hop int) float64 {
	maxDev := 0.0
	for s := start; s+win <= len(mix); s += hop {
		var mixSq, modelSq float64
		for i := s; i < s+win; i++ {
			mixSq += float64(mix[i]) * float64(mix[i])
			modelSq += float64(model[i]) * float64(model[i])
		}
		mixRMS := detmath.Pow(mixSq/float64(win), 0.5)
		modelRMS := detmath.Pow(modelSq/float64(win), 0.5)
		if modelRMS < 0.05 || mixRMS == 0 {
			continue
		}
		dev := 20 * detmath.Log10(mixRMS/modelRMS)
		if dev < 0 {
			dev = -dev
		}
		if dev > maxDev {
			maxDev = dev
		}
	}
	return maxDev
}

func TestAttackLayerHandoffRMSDeviationWithin2dB(t *testing.T) {
	// Note 60 (261.6 Hz): 5 ms windows span more than a period.
	frames := int(0.15 * attackLayerTestRate)
	mix := attackLayerTestRenderMixed(t, 60, attackLayerTestConfig(), frames)
	model := attackLayerTestModeledSignal(60, frames)
	// Start after the instrument's 2 ms onset ramp; cover well past the
	// 45 ms handoff boundary.
	dev := attackLayerTestMaxDeviationDB(mix, model, attackLayerTestRate/200, attackLayerTestRate/200, attackLayerTestRate/1000)
	if dev > 2.0 {
		t.Fatalf("handoff RMS deviation = %.3f dB, want <= 2.0 dB", dev)
	}
}

func TestAttackLayerLowBassHandoffLengthened(t *testing.T) {
	// White-box: low notes use (or smoothly approach) LowBassHandoffMS.
	cases := []struct {
		note uint8
		want int // frames at 48 kHz
	}{
		{36, int(75 * attackLayerTestRate / 1000)},
		{45, int(75 * attackLayerTestRate / 1000)},
		{51, int(60 * attackLayerTestRate / 1000)},
		{57, int(45 * attackLayerTestRate / 1000)},
		{69, int(45 * attackLayerTestRate / 1000)},
	}
	for _, tc := range cases {
		layer := attackLayerTestNewLayer(t, tc.note, attackLayerTestConfig())
		if used, _ := layer.Trigger(tc.note, 100, false, 0); !used {
			t.Fatalf("note %d: Trigger did not use attack", tc.note)
		}
		if layer.handoffFrames != tc.want {
			t.Errorf("note %d: handoffFrames = %d, want %d", tc.note, layer.handoffFrames, tc.want)
		}
		if !layer.inHandoff {
			t.Errorf("note %d: not in handoff after Trigger", tc.note)
		}
	}

	// Behavioural: the lengthened handoff still blends within 2 dB across
	// its 75 ms boundary. Note 45 (110 Hz): use 10 ms windows.
	frames := int(0.16 * attackLayerTestRate)
	mix := attackLayerTestRenderMixed(t, 45, attackLayerTestConfig(), frames)
	model := attackLayerTestModeledSignal(45, frames)
	dev := attackLayerTestMaxDeviationDB(mix, model, attackLayerTestRate/200, attackLayerTestRate/100, attackLayerTestRate/1000)
	if dev > 2.0 {
		t.Fatalf("low-bass handoff RMS deviation = %.3f dB, want <= 2.0 dB", dev)
	}
}

func TestAttackLayerSlurSkipsAttackAndMissingZoneFallsBack(t *testing.T) {
	layer := attackLayerTestNewLayer(t, 60, attackLayerTestConfig())

	if used, suppress := layer.Trigger(60, 100, true, 0); used || suppress {
		t.Fatalf("slur Trigger = (%v, %v), want (false, false)", used, suppress)
	}
	if got := layer.Stats().SlursSkipped; got != 1 {
		t.Fatalf("SlursSkipped = %d, want 1", got)
	}
	if layer.inHandoff {
		t.Fatal("slur started a handoff")
	}

	// Velocity 0 has no attack zone mapping (and the instrument itself
	// would treat it as a no-op note-on, so the layer must fall back).
	if used, suppress := layer.Trigger(60, 0, false, 0); used || suppress {
		t.Fatalf("velocity-0 Trigger = (%v, %v), want (false, false)", used, suppress)
	}
	if got := layer.Stats().AttackFallbacks; got != 1 {
		t.Fatalf("AttackFallbacks = %d, want 1", got)
	}

	// A nil instrument always falls back.
	nilLayer, err := NewAttackLayer(attackLayerTestRate, nil, attackLayerTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if used, suppress := nilLayer.Trigger(60, 100, false, 0); used || suppress {
		t.Fatalf("nil-instrument Trigger = (%v, %v), want (false, false)", used, suppress)
	}
	st := nilLayer.Stats()
	if st.AttackFallbacks != 1 || st.AttackHits != 0 {
		t.Fatalf("nil-instrument Stats = %+v, want one fallback and no hits", st)
	}
	// With no attack, MixFrame is the modeled signal bit-exactly.
	if l, r := nilLayer.MixFrame(0.25, -0.5); l != 0.25 || r != -0.5 {
		t.Fatalf("fallback MixFrame = (%v, %v), want modeled signal", l, r)
	}

	// A real instrument with no zone for a velocity falls back the same
	// way through HasAttackZone. Restrict a zone to high velocities only.
	pcm := make([]float32, attackLayerTestRate)
	for i := range pcm {
		pcm[i] = 0.25
	}
	zone := sample.Zone{
		Region: sample.Region{Left: pcm, SampleRate: attackLayerTestRate, RootKey: 60, End: len(pcm), Loop: true, LoopEnd: len(pcm)},
		KeyLow: 60, KeyHigh: 60, VelocityLow: 100, VelocityHigh: 127, Layer: 100, Count: 1, Gain: 1,
	}
	cfg := sample.DefaultInstrumentConfig()
	cfg.Voices = 2
	p, err := sample.NewInstrument(attackLayerTestRate, []sample.Zone{zone}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := NewAttackLayer(attackLayerTestRate, p, attackLayerTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if used, _ := restricted.Trigger(60, 50, false, 0); used {
		t.Fatal("velocity below the only zone used an attack")
	}
	if got := restricted.Stats().AttackFallbacks; got != 1 {
		t.Fatalf("restricted AttackFallbacks = %d, want 1", got)
	}
	if used, suppress := restricted.Trigger(60, 120, false, 0); !used || !suppress {
		t.Fatalf("in-zone Trigger = (%v, %v), want (true, true)", used, suppress)
	}
	if got := restricted.Stats().AttackHits; got != 1 {
		t.Fatalf("AttackHits = %d, want 1", got)
	}
}

func TestAttackLayerHandoffCompletesToModeledSignal(t *testing.T) {
	layer := attackLayerTestNewLayer(t, 60, attackLayerTestConfig())
	if used, _ := layer.Trigger(60, 100, false, 0); !used {
		t.Fatal("Trigger did not use attack")
	}
	frames := int(0.06 * attackLayerTestRate) // past the 45 ms handoff
	model := attackLayerTestModeledSignal(60, frames)
	out := make([]float32, frames)
	layer.MixBlock(model, model, out, out)
	if layer.inHandoff {
		t.Fatal("still in handoff after handoffFrames elapsed")
	}
	// After completion the modeled signal passes through bit-exactly.
	for i := layer.handoffFrames + 10; i < frames; i++ {
		if out[i] != model[i] {
			t.Fatalf("frame %d after handoff = %v, want modeled %v", i, out[i], model[i])
		}
	}
	// NoteOff after completion is harmless and clears state.
	layer.NoteOff()
	if l, r := layer.MixFrame(0.1, 0.2); l != 0.1 || r != 0.2 {
		t.Fatalf("MixFrame after NoteOff = (%v, %v), want modeled", l, r)
	}
}

func TestAttackLayerResetClearsStateAndCounters(t *testing.T) {
	layer := attackLayerTestNewLayer(t, 60, attackLayerTestConfig())
	if used, _ := layer.Trigger(60, 100, false, 0); !used {
		t.Fatal("Trigger did not use attack")
	}
	layer.MixFrame(0.1, 0.1)
	layer.Reset()
	if layer.inHandoff || layer.elapsedFrames != 0 || layer.handoffFrames != 0 {
		t.Fatalf("after Reset: inHandoff=%v elapsed=%d handoff=%d", layer.inHandoff, layer.elapsedFrames, layer.handoffFrames)
	}
	if st := layer.Stats(); st != (Stats{}) {
		t.Fatalf("after Reset Stats = %+v, want zero", st)
	}
	if l, r := layer.MixFrame(0.3, -0.2); l != 0.3 || r != -0.2 {
		t.Fatalf("MixFrame after Reset = (%v, %v), want modeled", l, r)
	}
	// The layer is reusable after Reset.
	if used, _ := layer.Trigger(60, 100, false, 0); !used {
		t.Fatal("Trigger after Reset did not use attack")
	}
}

func TestAttackLayerZeroAllocsOnRuntimePaths(t *testing.T) {
	layer := attackLayerTestNewLayer(t, 60, attackLayerTestConfig())
	model := attackLayerTestModeledSignal(60, 4096)

	// Warm every path (filter banks, voice slots) before measuring.
	layer.Trigger(60, 100, false, 0)
	for i := 0; i < 256; i++ {
		layer.MixFrame(model[i], model[i])
	}
	blockL := make([]float32, 64)
	blockR := make([]float32, 64)
	modelL := make([]float32, 64)
	modelR := make([]float32, 64)
	copy(modelL, model[:64])
	copy(modelR, model[:64])
	layer.MixBlock(modelL, modelR, blockL, blockR)

	if got := testing.AllocsPerRun(100, func() { layer.Trigger(60, 100, false, 0) }); got != 0 {
		t.Fatalf("Trigger allocations per run = %v, want 0", got)
	}

	layer.Trigger(60, 100, false, 0)
	if got := testing.AllocsPerRun(100, func() { layer.MixFrame(0.1, -0.1) }); got != 0 {
		t.Fatalf("MixFrame allocations per run = %v, want 0", got)
	}

	layer.Trigger(60, 100, false, 0)
	if got := testing.AllocsPerRun(20, func() { layer.MixBlock(modelL, modelR, blockL, blockR) }); got != 0 {
		t.Fatalf("MixBlock allocations per run = %v, want 0", got)
	}
}

func TestAttackLayerDeterministicAcrossInstances(t *testing.T) {
	frames := int(0.12 * attackLayerTestRate)
	a := attackLayerTestRenderMixed(t, 60, attackLayerTestConfig(), frames)
	b := attackLayerTestRenderMixed(t, 60, attackLayerTestConfig(), frames)
	for i := range a {
		// Bit-exact for this finite, non-NaN signal: distinct bit patterns
		// (including differing zero signs) compare unequal here except
		// +0/-0, which cannot arise from the sums in MixFrame.
		if a[i] != b[i] {
			t.Fatalf("frame %d differs between instances: %v != %v", i, a[i], b[i])
		}
	}
}

func TestAttackLayerConfigDefaultsAndClamping(t *testing.T) {
	def, err := NewAttackLayer(attackLayerTestRate, nil, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if def.config.HandoffMS != 45 || def.config.LowBassHandoffMS != 75 || def.config.CorrelationRho != 0.25 {
		t.Fatalf("default config = %+v, want 45/75/0.25", def.config)
	}
	if def.rho != 0.25 {
		t.Fatalf("default rho = %v, want 0.25", def.rho)
	}

	clamped, err := NewAttackLayer(attackLayerTestRate, nil, Config{HandoffMS: 5, LowBassHandoffMS: 500, CorrelationRho: 7})
	if err != nil {
		t.Fatal(err)
	}
	if clamped.config.HandoffMS != 30 || clamped.config.LowBassHandoffMS != 90 || clamped.config.CorrelationRho != 0.99 {
		t.Fatalf("clamped config = %+v, want 30/90/0.99", clamped.config)
	}

	neg, err := NewAttackLayer(attackLayerTestRate, nil, Config{HandoffMS: -1, LowBassHandoffMS: -1, CorrelationRho: -1, SlurSkipAttack: true})
	if err != nil {
		t.Fatal(err)
	}
	if neg.config.HandoffMS != 45 || neg.config.LowBassHandoffMS != 75 || neg.config.CorrelationRho != 0.25 || !neg.config.SlurSkipAttack {
		t.Fatalf("negative config = %+v, want defaults with SlurSkipAttack kept", neg.config)
	}

	if _, err := NewAttackLayer(0, nil, Config{}); err == nil {
		t.Fatal("sampleRate 0 accepted, want error")
	}
	if _, err := NewAttackLayer(-48000, nil, Config{}); err == nil {
		t.Fatal("negative sampleRate accepted, want error")
	}
}
