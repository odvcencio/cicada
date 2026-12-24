package sample

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
)

// auditZone builds a zone whose first 480 frames carry a distinct attack
// value before a constant sustain value, so tests can hear a replayed or
// skipped attack. Release zones never loop.
func auditZone(sustain, attack float32, layer, group, position, count uint8, release bool) Zone {
	pcm := make([]float32, 8192)
	for i := range pcm {
		pcm[i] = sustain
		if i < 480 {
			pcm[i] = attack
		}
	}
	loopStart := 480
	if release {
		loopStart = 0
	}
	return Zone{
		Region: Region{
			Left: pcm, SampleRate: 48000, RootKey: 60, End: len(pcm),
			Loop: !release, LoopStart: loopStart, LoopEnd: len(pcm),
		},
		KeyLow: 48, KeyHigh: 72, VelocityLow: 1, VelocityHigh: 127,
		Layer: layer, Group: group, Position: position, Count: count,
		Release: release, Gain: 1,
	}
}

func auditRender(p *Instrument, n int) (last float32, maxStep, maxAbs float64) {
	prev, _ := p.NextStereo()
	last = prev
	for i := 1; i < n; i++ {
		l, _ := p.NextStereo()
		if s := math.Abs(float64(l - prev)); s > maxStep {
			maxStep = s
		}
		if a := math.Abs(float64(l)); a > maxAbs {
			maxAbs = a
		}
		prev, last = l, l
	}
	return last, maxStep, maxAbs
}

func TestAuditVoiceNoteOffCustomReleaseNoGainJump(t *testing.T) {
	pcm := make([]float32, 8192)
	for i := range pcm {
		pcm[i] = .1
	}
	v, err := New(48000, Region{Left: pcm, SampleRate: 48000, RootKey: 60, End: len(pcm), Loop: true, LoopEnd: len(pcm)})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.NoteOn(60, 127); err != nil {
		t.Fatal(err)
	}
	// 90 ms at 48 kHz is 4,320 frames. The latched release total must
	// normalise the fade: start at the sampled 0.1, never jump to 4.5.
	v.SetReleaseMS(90)
	v.NoteOff()
	prev := math.Inf(1)
	for i := 0; i < 4320; i++ {
		l, _ := v.NextStereo()
		if float64(l) > .11 {
			t.Fatalf("frame %d overshoot %g, want <= 0.1", i, l)
		}
		if float64(l) > prev+1e-9 {
			t.Fatalf("frame %d non-monotonic release %g after %g", i, l, prev)
		}
		if i == 0 && math.Abs(float64(l)-.1) > 1e-6 {
			t.Fatalf("first release frame %g, want 0.1", l)
		}
		if i == 2159 && math.Abs(float64(l)-.05) > .002 {
			t.Fatalf("midpoint release frame %g, want ~0.05", l)
		}
		if i == 4319 && l <= 0 {
			t.Fatalf("last release frame %g, want still positive", l)
		}
		prev = float64(l)
	}
	if l, _ := v.NextStereo(); l != 0 {
		t.Fatalf("frame after 4320-frame release = %g, want 0", l)
	}
}

type auditSweepCase struct {
	centers []uint8
	amps    []float32
}

// auditSweepZones builds two RR takes per centre: take 0 sounds at amps,
// take 1 is 0.02 louder, so a settled level identifies the intended take.
func auditSweepZones(c auditSweepCase) []Zone {
	var zones []Zone
	for ci, layer := range c.centers {
		zones = append(zones, auditZone(c.amps[ci], .95, layer, 0, 0, 2, false))
		zones = append(zones, auditZone(c.amps[ci]+.02, .95, layer, 0, 1, 2, false))
	}
	return zones
}

func TestAuditPressureSweepsFromExactCenters(t *testing.T) {
	cases := []auditSweepCase{
		{centers: []uint8{32, 96}, amps: []float32{.2, .8}},
		{centers: []uint8{32, 64, 96}, amps: []float32{.1, .3, .6}},
		{centers: []uint8{32, 64, 96, 127}, amps: []float32{.1, .3, .6, .9}},
	}
	pressureAt := func(c auditSweepCase, value float64) float32 {
		lo, hi := float64(c.centers[0]), float64(c.centers[len(c.centers)-1])
		return float32((value - lo) / (hi - lo))
	}
	for _, c := range cases {
		for start := range c.centers {
			for _, target := range []float32{0, 1} {
				cfg := DefaultInstrumentConfig()
				cfg.Voices = 2
				p := newMapped(t, auditSweepZones(c), cfg)
				h, err := p.NoteOn(60, c.centers[start])
				if err != nil {
					t.Fatal(err)
				}
				if got := renderFrames(p, 960); math.Abs(float64(got)-float64(c.amps[start])) > .01 {
					t.Fatalf("%d centres start %d: settled %g, want take-0 amp %g",
						len(c.centers), c.centers[start], got, c.amps[start])
				}
				sweep := func(pressure float32, want float64) {
					t.Helper()
					params := expression.Params{Set: true, Pressure: pressure, Timbre: .5}
					if err := p.SetExpression(h, params); err != nil {
						t.Fatal(err)
					}
					got, maxStep, maxAbs := auditRender(p, 12000)
					// No replayed recorded attack: the 0.95 attack segment
					// must never re-enter above the loudest sustain amp.
					if maxAbs > float64(c.amps[len(c.amps)-1])+.02 {
						t.Fatalf("%d centres start %d pressure %g: level %g replays attack",
							len(c.centers), c.centers[start], pressure, maxAbs)
					}
					// No gain discontinuity above 0.5 dB in one frame.
					level := math.Abs(want)
					if level > .05 && maxStep > level*.059 {
						t.Fatalf("%d centres start %d pressure %g: step %.4g exceeds 0.5dB at level %g",
							len(c.centers), c.centers[start], pressure, maxStep, level)
					}
					if math.Abs(float64(got)-want) > .01 {
						t.Fatalf("%d centres start %d pressure %g: level %g, want %g (intended RR take)",
							len(c.centers), c.centers[start], pressure, got, want)
					}
				}
				wantTarget := float64(c.amps[len(c.amps)-1])
				if target == 0 {
					wantTarget = float64(c.amps[0])
				}
				sweep(target, wantTarget)
				// Both neighbours of the first two centres sound together
				// at their midpoint pressure: the level is their average.
				mid := (float64(c.centers[0]) + float64(c.centers[1])) / 2
				sweep(pressureAt(c, mid), float64(c.amps[0]+c.amps[1])/2)
				// Explicit Pressure == 0 return reaches the softest layer.
				sweep(0, float64(c.amps[0]))
				// A cleared expression restores the triggered velocity.
				if err := p.SetExpression(h, expression.Params{}); err != nil {
					t.Fatal(err)
				}
				if got := renderFrames(p, 480); math.Abs(float64(got)-float64(c.amps[start])) > .01 {
					t.Fatalf("%d centres start %d: reset level %g, want triggered amp %g",
						len(c.centers), c.centers[start], got, c.amps[start])
				}
				_ = pressureAt
			}
		}
	}
}

func TestAuditExplicitZeroPressureEngagesMorph(t *testing.T) {
	c := auditSweepCase{centers: []uint8{32, 64, 127}, amps: []float32{.1, .3, .9}}
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	p := newMapped(t, auditSweepZones(c), cfg)
	h, err := p.NoteOn(60, 127)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 960)
	// The very first expression is an explicit Pressure == 0: it must
	// morph to the softest layer instead of being ignored.
	if err := p.SetExpression(h, expression.Params{Set: true, Pressure: 0, Timbre: .5}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := auditRender(p, 12000)
	if math.Abs(float64(got)-.1) > .01 {
		t.Fatalf("explicit zero pressure level %g, want softest amp 0.1", got)
	}
}

func TestAuditEnsembleIntoCenteredPanAttackAndAllocs(t *testing.T) {
	zone := auditZone(.2, .9, 64, 0, 0, 1, false)
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 8
	p := newMapped(t, []Zone{zone}, cfg)
	section := SectionDeskConfig{Desks: 4, TimingSpreadMS: 8, DetuneCents: 5, PanSpread: .6, Seed: 7}
	var dst [16]Handle
	handles, err := p.NoteOnEnsembleInto(dst[:], 60, 100, section, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) != 4 {
		t.Fatalf("ensemble handles = %d, want 4", len(handles))
	}
	norm := 1 / math.Sqrt(4+.5*4*3)
	meanMS, minMS, maxMS := 0.0, math.Inf(1), 0.0
	for _, h := range handles {
		bv := p.band.voices[h.Slot]
		delayMS := float64(bv.delayFrames) * 1000 / float64(p.rate)
		meanMS += delayMS
		minMS = min(minMS, delayMS)
		maxMS = max(maxMS, delayMS)
		v := &p.voices[h.Slot]
		// Attacks preserved: no desk was seeked past its recorded attack.
		if v.attack[0].phase != float64(v.attack[0].region.Start) {
			t.Fatalf("desk phase %g, want region start %d (attack skipped)", v.attack[0].phase, v.attack[0].region.Start)
		}
		if !bv.loopPhasePend {
			t.Fatal("desk loop phase offset not pending post-attack")
		}
		// Verified pan sign: positive pan seats right, negative seats left.
		switch {
		case bv.pan > 0:
			if math.Abs(v.mixR-norm) > 1e-9 || !(v.mixL < v.mixR) {
				t.Fatalf("right desk pan %g mixL %g mixR %g, want mixR norm %g above mixL", bv.pan, v.mixL, v.mixR, norm)
			}
		case bv.pan < 0:
			if math.Abs(v.mixL-norm) > 1e-9 || !(v.mixR < v.mixL) {
				t.Fatalf("left desk pan %g mixL %g mixR %g, want mixL norm %g above mixR", bv.pan, v.mixL, v.mixR, norm)
			}
		}
	}
	meanMS /= 4
	if minMS != 0 || meanMS < 0 || meanMS >= 8 || maxMS > 16.01 {
		t.Fatalf("centred delays min %g mean %g max %g ms, want min 0 and no +8ms bias", minMS, meanMS, maxMS)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = p.NoteOnEnsembleInto(dst[:], 60, 100, section, false)
	}); allocs != 0 {
		t.Fatalf("NoteOnEnsembleInto allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = p.NextStereo()
	}); allocs != 0 {
		t.Fatalf("NextStereo allocs = %v, want 0", allocs)
	}
	// A too-small destination is rejected before any round-robin advance.
	before := p.rr[0]
	if _, err := p.NoteOnEnsembleInto(dst[:2], 60, 100, section, false); err == nil {
		t.Fatal("accepted undersized ensemble destination")
	}
	if p.rr[0] != before {
		t.Fatal("rejected ensemble advanced the round-robin counter")
	}
	// The allocating-free legacy entry point still returns every desk.
	legacy, err := p.NoteOnEnsemble(60, 100, section, false)
	if err != nil || len(legacy) != 4 {
		t.Fatalf("NoteOnEnsemble = %d handles, err %v", len(legacy), err)
	}
}

func TestAuditSetExpressionZeroAllocsWithMorphLayers(t *testing.T) {
	c := auditSweepCase{centers: []uint8{32, 64, 96}, amps: []float32{.1, .3, .6}}
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	p := newMapped(t, auditSweepZones(c), cfg)
	h, err := p.NoteOn(60, 64)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 240)
	params := expression.Params{Set: true, Pressure: .5, Timbre: .8, PitchCents: 30}
	if allocs := testing.AllocsPerRun(20, func() {
		_ = p.SetExpression(h, params)
		_, _ = p.NextStereo()
	}); allocs != 0 {
		t.Fatalf("SetExpression+NextStereo allocs = %v, want 0", allocs)
	}
}

func TestAuditShortFilterBendClampCounterNoAlloc(t *testing.T) {
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	cfg.FilterTaps = FilterTaps32
	p := newMapped(t, []Zone{mappedZone(.5, 64, 0, 0, 1, false)}, cfg)
	h, err := p.NoteOn(60, 127)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 120)
	before := p.RatioClampCount()
	// +2400 cents from ratio 1 asks for ratio 4; the short family admits
	// at most 2, so live frames clamp and count instead of falling back.
	if err := p.SetExpression(h, expression.Params{Set: true, PitchCents: 2400, Timbre: .5}); err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 200)
	if p.RatioClampCount() <= before {
		t.Fatalf("RatioClampCount = %d, want > %d after >2x bend", p.RatioClampCount(), before)
	}
	if ratio := p.voices[h.Slot].attack[0].Ratio(); ratio > 2 {
		t.Fatalf("clamped ratio %g exceeds short family maximum 2", ratio)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = p.NextStereo()
	}); allocs != 0 {
		t.Fatalf("clamped NextStereo allocs = %v, want 0", allocs)
	}
}

func TestAuditTooManyCentersRejectedAtLoad(t *testing.T) {
	var zones []Zone
	for i := 0; i <= maxBandVelocityLayers; i++ {
		zones = append(zones, mappedZone(.5, uint8(i+1), 0, 0, 1, false))
	}
	if _, err := NewInstrument(48000, zones, DefaultInstrumentConfig()); err == nil {
		t.Fatal("accepted more than the supported velocity centres")
	}
}

func TestBandExtendedVelocityCenters(t *testing.T) {
	for _, count := range []int{5, 8, maxBandVelocityLayers} {
		var zones []Zone
		for i := 0; i < count; i++ {
			layer := uint8(1 + i*126/(count-1))
			zones = append(zones, mappedZone(float32(i+1)/float32(count), layer, 0, 0, 1, false))
		}
		cfg := DefaultInstrumentConfig()
		cfg.Voices = 2
		p := newMapped(t, zones, cfg)
		h, err := p.NoteOn(60, 64)
		if err != nil {
			t.Fatal(err)
		}
		b := p.bandVoiceAt(h.Slot)
		if b.nCenters != count || b.nLayers < count-2 {
			t.Fatalf("%d centers: got %d centers and %d extra readers", count, b.nCenters, b.nLayers)
		}
		for _, pressure := range []float32{0, .25, .5, .75, 1, 0} {
			if err := p.SetExpression(h, expression.Params{Set: true, Pressure: pressure, Timbre: .5}); err != nil {
				t.Fatal(err)
			}
			got := renderFrames(p, 12000)
			want := float64(1)/float64(count) + float64(pressure)*float64(count-1)/float64(count)
			if math.Abs(float64(got)-want) > .015 {
				t.Fatalf("%d centers pressure %g: got %g, want %g", count, pressure, got, want)
			}
		}
		p.Reset()
		h, err = p.NoteOn(60, 64)
		if err != nil || p.bandVoiceAt(h.Slot).nCenters != count {
			t.Fatalf("%d centers lost after reset: %v", count, err)
		}
	}
}

func extendedReleaseInstrument(t *testing.T) *Instrument {
	t.Helper()
	var zones []Zone
	for i := 0; i < maxBandVelocityLayers; i++ {
		layer := uint8(1 + i*126/(maxBandVelocityLayers-1))
		for _, release := range []bool{false, true} {
			zones = append(zones, mappedZone(.2, layer, 0, 0, 1, release))
		}
	}
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	return newMapped(t, zones, cfg)
}

func TestBandExtendedVelocityZeroAllocs(t *testing.T) {
	p := extendedReleaseInstrument(t)
	if allocs := testing.AllocsPerRun(20, func() {
		p.Reset()
		h, err := p.NoteOn(60, 64)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetExpression(h, expression.Params{Set: true, Pressure: 1, Timbre: .5}); err != nil {
			t.Fatal(err)
		}
		renderFrames(p, 128)
		p.NoteOff(h)
		renderFrames(p, 128)
	}); allocs != 0 {
		t.Fatalf("extended velocity attack, morph and release allocated %v times, want 0", allocs)
	}
}

func TestBandExtendedReleaseCenters(t *testing.T) {
	p := extendedReleaseInstrument(t)
	h, err := p.NoteOn(60, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetExpression(h, expression.Params{Set: true, Pressure: 1, Timbre: .5}); err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 100)
	p.NoteOff(h)
	b := p.bandVoiceAt(h.Slot)
	for i := 0; i < b.nLayers; i++ {
		layer := &b.bandLayers()[i]
		if !layer.hasRel || layer.relZone < 0 || !p.zones[layer.relZone].Release ||
			p.zones[layer.relZone].Layer != layer.layer {
			t.Fatalf("center %d lost its matching release", layer.layer)
		}
	}
}

func TestAuditExplicitRecordedDynamicsOverridesInference(t *testing.T) {
	off := false
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	cfg.RecordedDynamics = &off
	zones := []Zone{mappedZone(.5, 32, 0, 0, 1, false), mappedZone(.5, 96, 0, 0, 1, false)}
	p := newMapped(t, zones, cfg)
	if _, err := p.NoteOn(60, 64); err != nil {
		t.Fatal(err)
	}
	// Explicit legacy law: gain shapes against velocity/127, so the
	// midpoint blend of two 0.5 takes sounds at 0.5 * 64/127, not 0.5.
	if got := renderFrames(p, 480); math.Abs(float64(got)-.5*64.0/127.0) > .01 {
		t.Fatalf("explicit non-recorded level %g, want %g", got, .5*64.0/127.0)
	}
}
