package sample

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
)

func renderFrames(p *Instrument, n int) float32 {
	var l float32
	for i := 0; i < n; i++ {
		l, _ = p.NextStereo()
	}
	return l
}

// renderTracked renders n frames and returns the last left value plus the
// largest frame-to-frame step seen.
func renderTracked(p *Instrument, n int) (float32, float64) {
	prevL, _ := p.NextStereo()
	maxStep := 0.0
	last := prevL
	for i := 1; i < n; i++ {
		l, _ := p.NextStereo()
		if s := math.Abs(float64(l - prevL)); s > maxStep {
			maxStep = s
		}
		prevL, last = l, l
	}
	return last, maxStep
}

func TestBandChokeClickFreeOnReleasingVoice(t *testing.T) {
	a := mappedZone(.8, 64, 0, 0, 1, false)
	a.ChokeGroup, a.KeyLow, a.KeyHigh = 1, 60, 60
	rel := mappedZone(.4, 64, 0, 0, 1, true)
	rel.ChokeGroup, rel.KeyLow, rel.KeyHigh = 1, 60, 60
	cmd := mappedZone(0, 64, 1, 0, 1, false)
	cmd.ChokeGroup, cmd.KeyLow, cmd.KeyHigh = 1, 61, 61
	p := newMapped(t, []Zone{a, rel, cmd}, DefaultInstrumentConfig())
	h, err := p.NoteOn(60, 127)
	if err != nil {
		t.Fatal(err)
	}
	settled(p)
	p.NoteOff(h)
	renderFrames(p, 480) // deep into the release ramp: stale age would click
	if _, err := p.NoteOn(61, 127); err != nil {
		t.Fatal(err)
	}
	_, maxStep := renderTracked(p, 300)
	if maxStep > .05 {
		t.Fatalf("choke transition stepped %.4g in one frame (click)", maxStep)
	}
	if l, r := p.NextStereo(); l != 0 || r != 0 {
		t.Fatalf("choked voices still audible: %g/%g", l, r)
	}
}

func TestBandChokeDampConfigurable(t *testing.T) {
	a := mappedZone(.8, 64, 0, 0, 1, false)
	a.ChokeGroup, a.KeyLow, a.KeyHigh = 1, 60, 60
	b := mappedZone(.8, 64, 0, 0, 1, false)
	b.ChokeGroup, b.KeyLow, b.KeyHigh, b.Group = 1, 61, 61, 1
	p := newMapped(t, []Zone{a, b}, DefaultInstrumentConfig())
	if err := p.SetBandConfig(BandConfig{ChokeDampMS: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.NoteOn(60, 127); err != nil {
		t.Fatal(err)
	}
	settled(p)
	if _, err := p.NoteOn(61, 127); err != nil {
		t.Fatal(err)
	}
	// 10 ms into a 30 ms damp the choked hat is still clearly ringing
	// under the new hit; the legacy 2 ms choke would already be gone.
	if got := renderFrames(p, 480); got < .9 {
		t.Fatalf("30ms choke damp too fast: level %g after 10ms", got)
	}
	if got := renderFrames(p, 2400); math.Abs(float64(got)-.8) > .05 {
		t.Fatalf("choked hat should be damped by now: %g", got)
	}
	if err := p.SetBandConfig(BandConfig{JoinMS: 10}); err == nil {
		t.Fatal("accepted JoinMS below the 20ms floor")
	}
}

func TestBandProtectedAndPrioritySurviveSaturation(t *testing.T) {
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 3
	chime := mappedZone(.5, 64, 0, 0, 1, false)
	chime.KeyLow, chime.KeyHigh, chime.Protected = 36, 36, true
	bass := mappedZone(.5, 64, 1, 0, 1, false)
	bass.KeyLow, bass.KeyHigh, bass.Protected = 40, 40, true
	fill := mappedZone(.5, 64, 2, 0, 1, false)
	fill.KeyLow, fill.KeyHigh = 60, 72
	p := newMapped(t, []Zone{chime, bass, fill}, cfg)
	hChime, err := p.NoteOn(36, 100)
	if err != nil {
		t.Fatal(err)
	}
	hBass, err := p.NoteOn(40, 100)
	if err != nil {
		t.Fatal(err)
	}
	settled(p)
	p.NoteOff(hBass)
	renderFrames(p, 48) // ringing low-bass release tail
	for _, n := range []uint8{60, 62, 64, 66, 68} {
		if _, err := p.NoteOn(n, 100); err != nil {
			t.Fatal(err)
		}
	}
	renderFrames(p, 48)
	if p.owned(hChime) == nil {
		t.Fatal("protected chime was stolen under saturation")
	}
	if p.owned(hBass) == nil {
		t.Fatal("protected low-bass tail was stolen under saturation")
	}
	if p.StealCount() < 3 {
		t.Fatalf("StealCount = %d, want at least 3 steals", p.StealCount())
	}

	// Priority: a high-priority held note outranks ordinary fillers.
	cfg.Voices = 2
	imp := mappedZone(.5, 64, 1, 0, 1, false)
	imp.KeyLow, imp.KeyHigh, imp.Priority = 73, 73, 10
	p2 := newMapped(t, []Zone{imp, fill}, cfg)
	hImp, err := p2.NoteOn(73, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint8{60, 62, 64} {
		if _, err := p2.NoteOn(n, 100); err != nil {
			t.Fatal(err)
		}
	}
	if p2.owned(hImp) == nil {
		t.Fatal("priority-10 voice was stolen before ordinary fillers")
	}
}

func bandPhraseZones() []Zone {
	a := mappedZone(.5, 64, 0, 0, 1, false)
	a.KeyLow, a.KeyHigh = 48, 59
	rel := mappedZone(.25, 64, 0, 0, 1, true)
	rel.KeyLow, rel.KeyHigh = 48, 59
	b := mappedZone(.5, 64, 1, 0, 1, false)
	b.KeyLow, b.KeyHigh = 60, 72
	return []Zone{a, rel, b}
}

func TestBandCrossZonePhraseLegatoAfterNoteOff(t *testing.T) {
	p := newMapped(t, bandPhraseZones(), DefaultInstrumentConfig())
	h, err := p.NoteOn(57, 127)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 240)
	p.NoteOff(h) // abutting equal-tick release, then legato into next zone
	if !p.voices[h.Slot].releaseStarted {
		t.Fatal("fixture missing release-started state")
	}
	nh, err := p.NoteOnArticulated(62, 127, expression.Legato, h)
	if err != nil {
		t.Fatal(err)
	}
	if nh.ID == 0 || nh.Slot == h.Slot {
		t.Fatalf("legato did not join into new voice: %+v", nh)
	}
	old := p.voices[h.Slot]
	if !old.off || old.amp.stage != 3 {
		t.Fatalf("predecessor not phrase-joined: off=%v stage=%d", old.off, old.amp.stage)
	}
	minAbs, maxStep := math.Inf(1), 0.0
	prev, _ := p.NextStereo()
	for i := 0; i < 1600; i++ {
		l, _ := p.NextStereo()
		if a := math.Abs(float64(l)); a < minAbs {
			minAbs = a
		}
		if s := math.Abs(float64(l - prev)); s > maxStep {
			maxStep = s
		}
		prev = l
	}
	if minAbs < .2 {
		t.Fatalf("phrase legato energy dipped to %g (reattack or hole)", minAbs)
	}
	if maxStep > .05 {
		t.Fatalf("phrase legato stepped %.4g in one frame", maxStep)
	}
	if got := renderFrames(p, 240); math.Abs(float64(got)-.5) > .03 {
		t.Fatalf("joined note level %g, want 0.5", got)
	}
}

func TestBandCrossZoneLegatoAPI(t *testing.T) {
	p := newMapped(t, bandPhraseZones(), DefaultInstrumentConfig())
	h, err := p.NoteOn(57, 90)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 240)
	if err := p.Legato(h, 62, 0); err == nil {
		t.Fatal("explicit Legato accepted a cross-zone jump (legacy behaviour changed)")
	}
	nh, err := p.CrossZoneLegato(h, 62, 5)
	if err != nil {
		t.Fatal(err)
	}
	if nh.ID == 0 || nh.Slot == h.Slot {
		t.Fatalf("CrossZoneLegato returned %+v", nh)
	}
	if !p.voices[h.Slot].off {
		t.Fatal("CrossZoneLegato left predecessor held")
	}
	if got := p.voices[nh.Slot].tuneCents; math.Abs(got-5) > .01 {
		t.Fatalf("CrossZoneLegato tuneCents = %g, want 5", got)
	}
}

func TestBandBreathGap(t *testing.T) {
	p := newMapped(t, bandPhraseZones(), DefaultInstrumentConfig())
	if err := p.SetBandConfig(BandConfig{BreathGapMS: 120}); err != nil {
		t.Fatal(err)
	}
	h, err := p.NoteOn(57, 127)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 240)
	nh, err := p.NoteOnArticulated(62, 127, expression.Breath, h)
	if err != nil {
		t.Fatal(err)
	}
	if nh.ID == 0 {
		t.Fatal("breath note missing")
	}
	// ~100 ms in: predecessor faded, successor still delayed => near quiet.
	if got := renderFrames(p, 4800); math.Abs(float64(got)) > .12 {
		t.Fatalf("breath gap not quiet at 100ms: %g", got)
	}
	// ~150 ms in: successor has attacked after the 120 ms gap.
	if got := renderFrames(p, 2400); math.Abs(float64(got)-.5) > .05 {
		t.Fatalf("note after breath gap level %g, want 0.5", got)
	}
}

func TestBandHeldNoteDynamicMorphAndTimbreNoError(t *testing.T) {
	zones := []Zone{
		mappedZone(.1, 32, 0, 0, 1, false),
		mappedZone(.3, 64, 0, 0, 1, false),
		mappedZone(.6, 96, 0, 0, 1, false),
		mappedZone(.9, 127, 0, 0, 1, false),
	}
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2
	p := newMapped(t, zones, cfg)
	h, err := p.NoteOn(60, 64)
	if err != nil {
		t.Fatal(err)
	}
	if got := renderFrames(p, 240); math.Abs(float64(got)-.3) > .03 {
		t.Fatalf("mf layer level %g, want 0.3", got)
	}
	morph := func(pressure float32, want float64) {
		t.Helper()
		params := expression.Params{Set: true, Pressure: pressure, Timbre: .9}
		if err := p.SetExpression(h, params); err != nil {
			t.Fatalf("band SetExpression(pressure %g, timbre .9): %v", pressure, err)
		}
		got, maxStep := renderTracked(p, 12000)
		if maxStep > .02 {
			t.Fatalf("morph to pressure %g clicked: step %.4g", pressure, maxStep)
		}
		if math.Abs(float64(got)-want) > .03 {
			t.Fatalf("morph to pressure %g level %g, want %g", pressure, got, want)
		}
	}
	morph(1, .9) // held note reaches the ff layer with no new NoteOn
	morph(0, .1) // and returns to the p layer
	if p.owned(h) == nil || p.voices[h.Slot].id != h.ID {
		t.Fatal("morph restarted the note (handle changed)")
	}
}

func TestBandTimbreTilt(t *testing.T) {
	rmsFor := func(timbre float32) float64 {
		t.Helper()
		z := mappedZone(.5, 64, 0, 0, 1, false)
		for i := range z.Region.Left {
			if i%2 == 1 {
				z.Region.Left[i] = -.5
			}
		}
		p := newMapped(t, []Zone{z}, DefaultInstrumentConfig())
		h, err := p.NoteOn(60, 127)
		if err != nil {
			t.Fatal(err)
		}
		renderFrames(p, 240)
		if err := p.SetExpression(h, expression.Params{Set: true, Timbre: timbre}); err != nil {
			t.Fatalf("timbre %g rejected in band build: %v", timbre, err)
		}
		renderFrames(p, 4800)
		sum := 0.0
		for i := 0; i < 4800; i++ {
			l, _ := p.NextStereo()
			sum += float64(l) * float64(l)
		}
		return math.Sqrt(sum / 4800)
	}
	neutral, bright, dark := rmsFor(.5), rmsFor(1), rmsFor(0)
	if !(bright > neutral*1.3) {
		t.Fatalf("bright tilt RMS %g not above neutral %g", bright, neutral)
	}
	if !(dark < neutral*.7) {
		t.Fatalf("dark tilt RMS %g not below neutral %g", dark, neutral)
	}
}

func TestBandReleaseExpressionContinues(t *testing.T) {
	zones := []Zone{
		mappedZone(.5, 64, 0, 0, 1, false),
		mappedZone(.25, 64, 0, 0, 1, true),
	}
	p := newMapped(t, zones, DefaultInstrumentConfig())
	h, err := p.NoteOn(60, 127)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 240)
	p.NoteOff(h)
	renderFrames(p, 48)
	if !p.voices[h.Slot].releaseStarted {
		t.Fatal("fixture missing release layer")
	}
	before := p.voices[h.Slot].release[0].Ratio()
	params := expression.Params{Set: true, PitchCents: 1200, Timbre: .5}
	if err := p.SetExpression(h, params); err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 4)
	after := p.voices[h.Slot].release[0].Ratio()
	if after < before*1.8 {
		t.Fatalf("release pitch bend not forwarded: ratio %g -> %g", before, after)
	}
}

func TestBandEnsembleDesks(t *testing.T) {
	cfg := SectionDeskConfig{Desks: 3, TimingSpreadMS: 10, DetuneCents: 6, PanSpread: .6, AccentTighten: .5, Seed: 42}
	run := func(accent bool) (*Instrument, []Handle) {
		t.Helper()
		p := newMapped(t, []Zone{mappedZone(.5, 64, 0, 0, 1, false)}, DefaultInstrumentConfig())
		handles, err := p.NoteOnEnsemble(60, 100, cfg, accent)
		if err != nil {
			t.Fatal(err)
		}
		if len(handles) != 3 {
			t.Fatalf("ensemble handles = %d, want 3", len(handles))
		}
		return p, handles
	}
	collect := func(p *Instrument, handles []Handle) (delaysMS, detunes []float64) {
		for _, h := range handles {
			bv := p.band.voices[h.Slot]
			delaysMS = append(delaysMS, float64(bv.delayFrames)*1000/float64(p.rate))
			detunes = append(detunes, bv.detuneCents)
		}
		return delaysMS, detunes
	}
	p, handles := run(false)
	delays, detunes := collect(p, handles)
	mean := (delays[0] + delays[1] + delays[2]) / 3
	// Centred offsets: mean-removed residuals clamped at the downbeat, so
	// the mean delay carries no positive spread bias (the legacy law
	// added the full 10 ms spread to every desk).
	if mean < 0 || mean >= 10 {
		t.Fatalf("ensemble mean delay %gms, want centred below the 10ms spread bias", mean)
	}
	minDelay := delays[0]
	for _, d := range delays {
		minDelay = min(minDelay, d)
	}
	if minDelay != 0 {
		t.Fatalf("earliest desk delay %gms, want 0 (on the written downbeat)", minDelay)
	}
	for _, d := range delays {
		if d < 0 || d > 20.01 {
			t.Fatalf("desk delay %gms outside +/-10ms residuals", d)
		}
	}
	if delays[0] == delays[1] && delays[1] == delays[2] {
		t.Fatal("desks share one timing trace (phase-locked)")
	}
	for _, c := range detunes {
		if math.Abs(c) > 6.01 {
			t.Fatalf("desk detune %gct outside +/-6ct", c)
		}
	}
	if detunes[0] == detunes[1] && detunes[1] == detunes[2] {
		t.Fatal("desks share one detune trace")
	}

	// Reproducibility: a fresh instrument with the same seed replays the
	// same persistent per-desk traces; an accent tightens the spread.
	p2, handles2 := run(false)
	delays2, detunes2 := collect(p2, handles2)
	for i := range delays {
		if delays[i] != delays2[i] || detunes[i] != detunes2[i] {
			t.Fatalf("desk %d trace changed with same seed: %g/%g vs %g/%g", i, delays[i], detunes[i], delays2[i], detunes2[i])
		}
	}
	p3, handles3 := run(true)
	delays3, _ := collect(p3, handles3)
	rangeOf := func(ds []float64) float64 {
		lo, hi := ds[0], ds[0]
		for _, d := range ds {
			lo, hi = min(lo, d), max(hi, d)
		}
		return hi - lo
	}
	if !(rangeOf(delays3) < rangeOf(delays)) {
		t.Fatalf("accent did not tighten timing: plain range %gms, accent %gms", rangeOf(delays), rangeOf(delays3))
	}

	// Stability and mono fold loss under 2 LU on the plain ensemble.
	renderFrames(p, 960)
	stereoPower, monoPower, n := 0.0, 0.0, 4800
	for i := 0; i < n; i++ {
		l, r := p.NextStereo()
		if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) {
			t.Fatal("ensemble produced non-finite output")
		}
		stereoPower += (float64(l)*float64(l) + float64(r)*float64(r)) / 2
		m := (float64(l) + float64(r)) / 2
		monoPower += m * m
	}
	if p.ActiveVoices() != 3 {
		t.Fatalf("ActiveVoices = %d, want 3 desks", p.ActiveVoices())
	}
	lossLU := 10 * math.Log10((stereoPower/float64(n))/(monoPower/float64(n)))
	if lossLU > 2 || lossLU < -2 {
		t.Fatalf("mono fold loss %.2f LU outside +/-2", lossLU)
	}
}

func TestBandShortFilter32MultiLayerMorphAndChoke(t *testing.T) {
	// Reset global full sinc bank flag isn't needed if a pitched short-filter
	// voice checks KernelTaps() / interpolates cleanly without panicking even
	// on extra layers and choke releases.
	zones := []Zone{
		mappedZone(.1, 32, 0, 0, 1, false),
		mappedZone(.3, 64, 0, 0, 1, false),
		mappedZone(.6, 96, 0, 0, 1, false),
		mappedZone(.9, 127, 0, 0, 1, false),
	}
	for i := range zones {
		zones[i].KeyLow, zones[i].KeyHigh = 58, 66
		zones[i].ChokeGroup = 1
	}
	rel := mappedZone(.4, 64, 0, 0, 1, true)
	rel.KeyLow, rel.KeyHigh, rel.ChokeGroup = 58, 66, 1
	cmd := mappedZone(0, 64, 1, 0, 1, false)
	cmd.KeyLow, cmd.KeyHigh, cmd.ChokeGroup = 67, 67, 1
	zones = append(zones, rel, cmd)

	cfg := DefaultInstrumentConfig()
	cfg.Voices = 4
	cfg.FilterTaps = FilterTaps32
	cfg.ReleaseOnChoke = true
	cfg.ChokeDampMS = 25
	p := newMapped(t, zones, cfg)

	// Note 62 (ratio != 1) exercises shortBanks32 interpolation across main and
	// extra morph layers as well as pitched choke release samples.
	h, err := p.NoteOn(62, 64)
	if err != nil {
		t.Fatal(err)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = p.NextStereo()
	}); allocs != 0 {
		t.Fatalf("NextStereo allocs = %v, want 0", allocs)
	}
	renderFrames(p, 240)
	if err := p.SetExpression(h, expression.Params{Set: true, Pressure: 1, Timbre: .8, PitchCents: 12}); err != nil {
		t.Fatalf("SetExpression: %v", err)
	}
	got, maxStep := renderTracked(p, 12000)
	if maxStep > .03 {
		t.Fatalf("FilterTaps32 morph clicked: step %.4g", maxStep)
	}
	if math.Abs(float64(got)-.9) > .05 {
		t.Fatalf("FilterTaps32 morph level %g, want ~0.9", got)
	}
	// Verify zero heap allocations on normal pitched NoteOn and NextStereo.
	if allocs := testing.AllocsPerRun(10, func() {
		nh, nerr := p.NoteOn(62, 64)
		if nerr != nil {
			t.Fatal(nerr)
		}
		_, _ = p.NextStereo()
		p.NoteOff(nh)
	}); allocs != 0 {
		t.Fatalf("FilterTaps32 NoteOn/NextStereo allocs = %v, want 0", allocs)
	}
	// Trigger choke release sample with FilterTaps32 at pitched note.
	h2, err := p.NoteOn(62, 80)
	if err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 128)
	if _, err := p.NoteOn(67, 127); err != nil {
		t.Fatal(err)
	}
	renderFrames(p, 2000)
	_ = h2
}

func TestEnsembleFinishesLoopPhaseAfterLastSilentLayer(t *testing.T) {
	soft := mappedZone(.2, 32, 0, 0, 1, false)
	loud := mappedZone(.8, 96, 0, 0, 1, false)
	soft.Region.LoopStart, loud.Region.LoopStart = 256, 1024
	p := newMapped(t, []Zone{soft, loud}, DefaultInstrumentConfig())
	var dst [2]Handle
	notes, err := p.NoteOnEnsembleInto(dst[:], 60, 32, SectionDeskConfig{Desks: 2, Seed: 7}, false)
	if err != nil {
		t.Fatal(err)
	}
	b := p.bandVoiceAt(notes[0].Slot)
	renderFrames(p, 512)
	if !b.loopPhasePend || b.nLayers != 1 || b.layers[0].loopDone {
		t.Fatal("stopped before the quiet layer reached its loop")
	}
	renderFrames(p, 800)
	if b.loopPhasePend || !b.layers[0].loopDone {
		t.Fatal("phase work still pending after both loop starts")
	}
	if err := p.SetExpression(notes[0], expression.Params{Set: true, Pressure: 1, Timbre: .5}); err != nil {
		t.Fatal(err)
	}
	before := b.layers[0].voice.phase
	p.NextStereo()
	if b.layers[0].voice.phase == before {
		t.Fatal("silent reader stopped after phase alignment")
	}
}
