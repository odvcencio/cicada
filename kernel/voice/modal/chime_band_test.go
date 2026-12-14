//go:build !tinygo || band

package modal

import (
	"math"
	"testing"
)

func renderChime(v *ChimeVoice, frames int) []float32 {
	out := make([]float32, frames)
	for i := range out {
		out[i] = v.Next()
	}
	return out
}

func chimeRMS(data []float32) float64 {
	var power float64
	for _, x := range data {
		power += float64(x) * float64(x)
	}
	return math.Sqrt(power / float64(len(data)))
}

func findChimeSlot(v *ChimeVoice, note int) int {
	for i := range v.slots {
		if v.slots[i].active && v.slots[i].note == note {
			return i
		}
	}
	return -1
}

func TestChimeBellRatiosAndLongTail(t *testing.T) {
	if maxChimeSlots != 8 {
		t.Fatalf("maxChimeSlots = %d, want 8 protected slots", maxChimeSlots)
	}
	wantRatios := []float64{1.0, 2.76, 5.40, 8.93}
	for i, want := range wantRatios {
		if chimeRatios[i] != want {
			t.Fatalf("chimeRatios[%d] = %v, want tubular-bell ratio %v", i, chimeRatios[i], want)
		}
	}
	maxT60 := 0.0
	for _, t60 := range chimeT60 {
		if t60 > maxT60 {
			maxT60 = t60
		}
	}
	if maxT60 != 6.0 {
		t.Fatalf("longest chime T60 = %v s, want 6.0 s", maxT60)
	}
	v := NewChimeVoice(48000)
	v.Trigger(60, 0.9, 0)
	early := chimeRMS(renderChime(v, 4800))
	late := chimeRMS(renderChime(v, 48000))
	if early <= 0 {
		t.Fatal("struck chime is silent")
	}
	if late <= 0 || late >= early {
		t.Fatalf("6 s tail did not decay smoothly: early RMS %v, after 1 s %v", early, late)
	}
}

func TestChimeRingsUninterruptedThroughChangingHarmony(t *testing.T) {
	solo := NewChimeVoice(48000)
	solo.Trigger(60, 0.9, 0)
	ensemble := NewChimeVoice(48000)
	ensemble.Trigger(60, 0.9, 0)
	renderChime(solo, 4800)
	renderChime(ensemble, 4800)
	// Change harmony under the ringing C4, up to the full eight slots.
	for _, note := range []int{64, 67, 71, 72, 76, 79, 83} {
		ensemble.Trigger(note, 0.7, 0)
		renderChime(ensemble, 1200)
		renderChime(solo, 1200)
	}
	if got := ensemble.ActiveVoices(); got != 8 {
		t.Fatalf("ensemble active voices = %d, want 8 concurrent strikes", got)
	}
	si, ei := findChimeSlot(solo, 60), findChimeSlot(ensemble, 60)
	if si < 0 || ei < 0 {
		t.Fatalf("C4 slot missing: solo=%d ensemble=%d", si, ei)
	}
	ss, es := &solo.slots[si], &ensemble.slots[ei]
	if ss.count != es.count {
		t.Fatalf("mode counts diverged: %d vs %d", ss.count, es.count)
	}
	for m := 0; m < ss.count; m++ {
		if ss.modes[m].x != es.modes[m].x || ss.modes[m].y != es.modes[m].y {
			t.Fatalf("mode %d of the struck C4 was disturbed by harmony changes", m)
		}
	}
	// And it is still audibly ringing after the harmony settled.
	if rms := chimeRMS(renderChime(ensemble, 4800)); rms <= 0 {
		t.Fatal("ensemble fell silent while chimes should still ring")
	}
	if findChimeSlot(ensemble, 60) < 0 {
		t.Fatal("struck C4 was stolen before all eight slots were full")
	}
}

func TestChimeStealsOnlyQuietestAfterEightFullStrikes(t *testing.T) {
	v := NewChimeVoice(48000)
	notes := []int{60, 64, 67, 71, 72, 76, 79, 83}
	for _, note := range notes {
		v.Trigger(note, 0.9, 0)
	}
	renderChime(v, 2400)
	if got := v.ActiveVoices(); got != 8 {
		t.Fatalf("active voices = %d, want 8", got)
	}
	// The loudest ringing slot must be protected from the ninth strike.
	loudestNote, loudestEnergy := -1, -1.0
	for i := range v.slots {
		if e := v.slots[i].energy(); e > loudestEnergy {
			loudestEnergy, loudestNote = e, v.slots[i].note
		}
	}
	v.Trigger(84, 0.9, 0)
	if got := v.ActiveVoices(); got != 8 {
		t.Fatalf("active voices after ninth strike = %d, want 8 (one stolen)", got)
	}
	renderChime(v, 480)
	if findChimeSlot(v, loudestNote) < 0 {
		t.Fatalf("loudest ringing chime (note %d) was stolen by the ninth strike", loudestNote)
	}
	if findChimeSlot(v, 84) < 0 {
		t.Fatal("ninth strike did not sound")
	}
	// A re-strike of a ringing note replaces only its own slot.
	before := v.ActiveVoices()
	v.Trigger(84, 0.9, 0)
	if got := v.ActiveVoices(); got != before {
		t.Fatalf("same-note re-strike changed polyphony: %d -> %d", before, got)
	}
}

func TestChimeDelayedSofterOnset(t *testing.T) {
	crisp := NewChimeVoice(48000)
	crisp.Trigger(69, 0.9, 0)
	crispEarly := chimeRMS(renderChime(crisp, 240))

	soft := NewChimeVoice(48000)
	soft.Trigger(69, 0.9, 120)
	softEarly := chimeRMS(renderChime(soft, 240))
	if crispEarly <= 0 {
		t.Fatal("crisp strike is silent")
	}
	if softEarly >= 0.3*crispEarly {
		t.Fatalf("120 ms ramp onset RMS %v not well below crisp onset %v", softEarly, crispEarly)
	}
	renderChime(soft, 5760) // through the rest of the 120 ms ramp
	renderChime(crisp, 5760)
	softLate := chimeRMS(renderChime(soft, 4800))
	crispLate := chimeRMS(renderChime(crisp, 4800))
	if softLate <= 0.4*crispLate {
		t.Fatalf("soft chime never arrived: soft RMS %v vs crisp %v", softLate, crispLate)
	}
}

func TestChimeConductorCutoffIsSmoothAndComplete(t *testing.T) {
	v := NewChimeVoice(48000)
	v.Trigger(69, 0.95, 0)
	before := renderChime(v, 2400)
	maxStepBefore := 0.0
	for i := 1; i < len(before); i++ {
		if step := math.Abs(float64(before[i] - before[i-1])); step > maxStepBefore {
			maxStepBefore = step
		}
	}
	v.ConductorCutoff(60) // 60 ms raised-cosine damp
	damped := renderChime(v, 2880+480)
	maxStepDuring := 0.0
	for i := 1; i < len(damped); i++ {
		if step := math.Abs(float64(damped[i] - damped[i-1])); step > maxStepDuring {
			maxStepDuring = step
		}
	}
	if maxStepBefore <= 0 {
		t.Fatal("ringing chime before cutoff is silent")
	}
	if maxStepDuring > 4*maxStepBefore {
		t.Fatalf("cutoff clicked: max step %v during damp vs %v ringing", maxStepDuring, maxStepBefore)
	}
	if tail := chimeRMS(damped[len(damped)-480:]); tail != 0 {
		t.Fatalf("chime tails not silent after cutoff window: RMS %v", tail)
	}
	if !v.Idle() {
		t.Fatalf("voice not idle after cutoff completed: %d active", v.ActiveVoices())
	}
	// A second, shorter cutoff while the first is running must also be
	// click-free and complete.
	v.Trigger(72, 0.9, 0)
	renderChime(v, 1200)
	v.ConductorCutoff(120)
	renderChime(v, 1200)
	previous := v.Next()
	v.ConductorCutoff(30)
	maxStep := 0.0
	for i := 0; i < 4800; i++ {
		x := v.Next()
		if step := math.Abs(float64(x - previous)); step > maxStep {
			maxStep = step
		}
		previous = x
	}
	if maxStep > 4*maxStepBefore {
		t.Fatalf("second cutoff clicked: max step %v", maxStep)
	}
	if !v.Idle() {
		t.Fatal("voice not idle after second cutoff")
	}
}

func TestChimeNextAllocatesNothingAndValidatesInput(t *testing.T) {
	v := NewChimeVoice(48000)
	v.Trigger(60, 0.9, 0)
	renderChime(v, 4800)
	if allocs := testing.AllocsPerRun(100, func() { _ = v.Next() }); allocs != 0 {
		t.Fatalf("Next() allocated %.0f times per run, want 0", allocs)
	}
	quiet := NewChimeVoice(0)
	if quiet.rate != 48000 {
		t.Fatalf("fallback sample rate = %v, want 48000", quiet.rate)
	}
	quiet.Trigger(60, 0, 0)
	quiet.Trigger(60, -1, 0)
	if quiet.ActiveVoices() != 0 {
		t.Fatal("zero/negative velocity struck a chime")
	}
	quiet.Trigger(999, 2, 0) // clamped to note 127, velocity 1
	if findChimeSlot(quiet, 127) < 0 {
		t.Fatal("out-of-range note was not clamped and struck")
	}
	quiet.Reset()
	if !quiet.Idle() {
		t.Fatal("Reset did not silence the voice")
	}
}

func chimeMaxStep(data []float32) float64 {
	maxStep := 0.0
	for i := 1; i < len(data); i++ {
		if step := math.Abs(float64(data[i] - data[i-1])); step > maxStep {
			maxStep = step
		}
	}
	return maxStep
}

func TestChimeEightProtectedSlotsNoEarlySteal(t *testing.T) {
	v := NewChimeVoice(48000)
	// Eight overlapping strikes under changing harmony, with rendering
	// between strikes: no slot may be stolen before all eight are full.
	notes := []int{60, 64, 67, 71, 72, 76, 79, 83}
	for i, note := range notes {
		v.Trigger(note, 0.9, 0)
		renderChime(v, 600)
		if got := v.ActiveVoices(); got != i+1 {
			t.Fatalf("after strike %d (note %d): active voices = %d, want %d", i+1, note, got, i+1)
		}
		if got := v.StealCount(); got != 0 {
			t.Fatalf("early steal after strike %d: StealCount = %d, want 0", i+1, got)
		}
	}
	for _, note := range notes {
		if findChimeSlot(v, note) < 0 {
			t.Fatalf("protected slot for note %d was stolen before the ninth strike", note)
		}
	}
	if rms := chimeRMS(renderChime(v, 4800)); rms <= 0 {
		t.Fatal("eight ringing chimes fell silent")
	}
	if got := v.StealCount(); got != 0 {
		t.Fatalf("StealCount = %d after eight strikes, want 0", got)
	}
}

func TestChimeNinthStrikeStealsOnceSmoothly(t *testing.T) {
	v := NewChimeVoice(48000)
	for _, note := range []int{60, 64, 67, 71, 72, 76, 79, 83} {
		v.Trigger(note, 0.9, 0)
	}
	before := renderChime(v, 2400)
	maxStepBefore := chimeMaxStep(before)
	if maxStepBefore <= 0 {
		t.Fatal("ringing chimes before ninth strike are silent")
	}
	if got := v.StealCount(); got != 0 {
		t.Fatalf("StealCount = %d before ninth strike, want 0", got)
	}
	v.Trigger(84, 0.9, 0) // ninth distinct strike: must steal exactly once
	if got := v.StealCount(); got != 1 {
		t.Fatalf("StealCount = %d after ninth strike, want 1", got)
	}
	if v.stealLeft != stealFadeSamples {
		t.Fatalf("steal crossfade left = %d, want %d samples", v.stealLeft, stealFadeSamples)
	}
	if got := v.ActiveVoices(); got != 8 {
		t.Fatalf("active voices after ninth strike = %d, want 8 (one stolen)", got)
	}
	after := renderChime(v, 480)
	for i, x := range after {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			t.Fatalf("non-finite sample %d (%v) during steal ramp", i, x)
		}
	}
	joinStep := math.Abs(float64(after[0] - before[len(before)-1]))
	if step := chimeMaxStep(after); step > 4*maxStepBefore || joinStep > 4*maxStepBefore {
		t.Fatalf("steal ramp clicked: max step %v (join %v) vs %v ringing", step, joinStep, maxStepBefore)
	}
	if v.stealLeft != 0 {
		t.Fatalf("steal crossfade still pending after %d samples: stealLeft = %d", len(after), v.stealLeft)
	}
	if findChimeSlot(v, 84) < 0 {
		t.Fatal("ninth strike did not sound")
	}
	// A same-note re-strike reuses its own slot and must not count as a steal.
	v.Trigger(84, 0.9, 0)
	if got := v.StealCount(); got != 1 {
		t.Fatalf("StealCount = %d after same-note re-strike, want still 1", got)
	}
	if got := v.ActiveVoices(); got != 8 {
		t.Fatalf("active voices after same-note re-strike = %d, want 8", got)
	}
}

func TestChimeMalletTakeVariationDistinctAndDeterministic(t *testing.T) {
	for take := uint32(0); take < 64; take++ {
		contactScale, tilt := chimeTakeVariation(take)
		if contactScale < 0.92 || contactScale > 1.08 {
			t.Fatalf("take %d contact scale %v outside +-8%%", take, contactScale)
		}
		if tilt < -0.08 || tilt > 0.08 {
			t.Fatalf("take %d upper-mode tilt %v outside +-8%%", take, tilt)
		}
	}
	// Pick the maximally distinct pair of takes in [0,32) so the audio
	// comparison below cannot pass or fail by rounding luck.
	var takeA, takeB uint32
	bestDist := 0.0
	for a := uint32(0); a < 32; a++ {
		ca, ta := chimeTakeVariation(a)
		for b := a + 1; b < 32; b++ {
			cb, tb := chimeTakeVariation(b)
			if dist := math.Abs(ca-cb) + math.Abs(ta-tb); dist > bestDist {
				bestDist, takeA, takeB = dist, a, b
			}
		}
	}
	if bestDist <= 0 {
		t.Fatal("mallet take variation never changes between takes")
	}
	strikeTake := func(take uint32) (*ChimeVoice, int, float64, float64, int) {
		voice := NewChimeVoice(48000)
		voice.TriggerTake(69, 0.9, 0, take)
		idx := findChimeSlot(voice, 69)
		if idx < 0 {
			t.Fatalf("take %d strike did not sound", take)
		}
		s := &voice.slots[idx]
		return voice, idx, s.contactScale, s.tilt, s.contact
	}
	voiceA, _, scaleA, tiltA, contactA := strikeTake(takeA)
	voiceB, _, scaleB, tiltB, contactB := strikeTake(takeB)
	if scaleA == scaleB && tiltA == tiltB && contactA == contactB {
		t.Fatalf("takes %d and %d %v produce identical mallet contact", takeA, takeB, []float64{scaleA, tiltA})
	}
	dataA := renderChime(voiceA, 4800)
	dataB := renderChime(voiceB, 4800)
	diffs := 0
	for i := range dataA {
		if dataA[i] != dataB[i] {
			diffs++
		}
	}
	if diffs == 0 {
		t.Fatalf("repeated same-note strikes with takes %d/%d render identical audio", takeA, takeB)
	}
	// The same explicit take is bit-identical on a fresh voice (its slot
	// sequence also starts at the same place).
	voiceC, _, _, _, _ := strikeTake(takeA)
	dataC := renderChime(voiceC, 4800)
	for i := range dataA {
		if dataA[i] != dataC[i] {
			t.Fatalf("same take %d rendered different audio at sample %d: %v vs %v", takeA, i, dataA[i], dataC[i])
		}
	}
	// Automatic Trigger advances the take cleanly per successful strike.
	auto := NewChimeVoice(48000)
	for want := uint32(0); want < 3; want++ {
		auto.Trigger(69, 0.9, 0)
		idx := findChimeSlot(auto, 69)
		if idx < 0 {
			t.Fatalf("automatic strike %d did not sound", want)
		}
		if got := auto.slots[idx].take; got != want {
			t.Fatalf("automatic strike %d used take %d, want %d", want, got, want)
		}
	}
	if auto.take != 3 {
		t.Fatalf("automatic take counter = %d after three strikes, want 3", auto.take)
	}
	// An explicit take moves the automatic counter to take+1.
	explicit := NewChimeVoice(48000)
	explicit.TriggerTake(69, 0.9, 0, 7)
	if explicit.take != 8 {
		t.Fatalf("take counter = %d after TriggerTake(7), want 8", explicit.take)
	}
	explicit.Trigger(69, 0.9, 0)
	idx := findChimeSlot(explicit, 69)
	if idx < 0 {
		t.Fatal("Trigger after TriggerTake(7) did not sound")
	}
	if got := explicit.slots[idx].take; got != 8 {
		t.Fatalf("Trigger after TriggerTake(7) used take %d, want 8", got)
	}
	// A rejected strike (zero velocity) does not advance the counter.
	quiet := NewChimeVoice(48000)
	quiet.TriggerTake(69, 0, 0, 5)
	if quiet.take != 0 || quiet.ActiveVoices() != 0 {
		t.Fatalf("zero-velocity TriggerTake advanced take to %d with %d active voices", quiet.take, quiet.ActiveVoices())
	}
}

func TestChimeConductorCutoffDampsAllSlotsToIdle(t *testing.T) {
	v := NewChimeVoice(48000)
	for _, note := range []int{60, 64, 67, 72} {
		v.Trigger(note, 0.9, 0)
	}
	renderChime(v, 1200)
	if got := v.ActiveVoices(); got != 4 {
		t.Fatalf("active voices before cutoff = %d, want 4", got)
	}
	v.ConductorCutoff(40) // 40 ms at 48 kHz is exactly 1920 frames
	renderChime(v, 1920)
	if !v.Idle() || v.ActiveVoices() != 0 {
		t.Fatalf("after exactly 40 ms of damping: idle=%v active=%d, want idle with 0 active", v.Idle(), v.ActiveVoices())
	}
	if rms := chimeRMS(renderChime(v, 480)); rms != 0 {
		t.Fatalf("damped chimes are not silent after cutoff: RMS %v", rms)
	}
	// A pending steal crossfade must also finish inside a short damp
	// window instead of holding Idle() false past it.
	w := NewChimeVoice(48000)
	for _, note := range []int{60, 64, 67, 71, 72, 76, 79, 83} {
		w.Trigger(note, 0.9, 0)
	}
	renderChime(w, 480)
	w.Trigger(84, 0.9, 0)
	if w.StealCount() != 1 {
		t.Fatalf("StealCount = %d, want 1 after ninth strike", w.StealCount())
	}
	renderChime(w, 10)
	w.ConductorCutoff(1) // 48 frames, shorter than the 128-sample steal fade
	renderChime(w, 48)
	if !w.Idle() {
		t.Fatalf("not idle exactly 1 ms after cutoff with pending steal: active=%d stealLeft=%d", w.ActiveVoices(), w.stealLeft)
	}
	if x := w.Next(); x != 0 {
		t.Fatalf("sample after cutoff completion = %v, want 0", x)
	}
}

func TestChimeTriggerTakeNextProcessBlockZeroAllocs(t *testing.T) {
	v := NewChimeVoice(48000)
	v.TriggerTake(60, 0.9, 0, 0)
	renderChime(v, 2400)
	if allocs := testing.AllocsPerRun(100, func() { v.TriggerTake(60, 0.9, 0, 1) }); allocs != 0 {
		t.Fatalf("TriggerTake allocated %.0f times per run, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = v.Next() }); allocs != 0 {
		t.Fatalf("Next allocated %.0f times per run, want 0", allocs)
	}
	dst := make([]float32, 128)
	if allocs := testing.AllocsPerRun(100, func() { v.ProcessBlock(dst) }); allocs != 0 {
		t.Fatalf("ProcessBlock allocated %.0f times per run, want 0", allocs)
	}
	// ProcessBlock mixes Next() into dst; it does not overwrite it.
	blockVoice := NewChimeVoice(48000)
	blockVoice.TriggerTake(69, 0.9, 0, 3)
	nextVoice := NewChimeVoice(48000)
	nextVoice.TriggerTake(69, 0.9, 0, 3)
	mixed := make([]float32, 256)
	blockVoice.ProcessBlock(mixed)
	want := renderChime(nextVoice, 256)
	for i := range mixed {
		if mixed[i] != want[i] {
			t.Fatalf("ProcessBlock sample %d = %v, want Next() sample %v", i, mixed[i], want[i])
		}
	}
	idle := NewChimeVoice(48000)
	preset := []float32{0.5, -0.25}
	idle.ProcessBlock(preset)
	if preset[0] != 0.5 || preset[1] != -0.25 {
		t.Fatalf("silent ProcessBlock overwrote dst: %v", preset)
	}
}
