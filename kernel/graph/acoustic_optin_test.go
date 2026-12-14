package graph

import (
	"math"
	"testing"
)

// acousticSineProgram is a sine through a very long envelope, so the
// envelope itself barely decays during a test and release shapes are
// dominated by the pool fade under test.
func acousticSineProgram(flags uint8) Program {
	return Program{Len: 6, Output: 5, Flags: flags, Nodes: [MaxNodes]Node{
		{Op: Pitch}, {Op: Sine, A: 0}, {Op: Gate},
		{Op: Constant, Value: 10000}, {Op: Envelope, A: 2, B: 3},
		{Op: Multiply, A: 1, B: 4},
	}}
}

// acousticSineNoiseProgram mixes a sine carrier with seeded noise under
// the same long envelope, for phase/noise independence checks.
func acousticSineNoiseProgram() Program {
	return Program{Len: 9, Output: 8, Flags: FlagAcousticMode, Nodes: [MaxNodes]Node{
		{Op: Pitch},
		{Op: Sine, A: 0},
		{Op: Noise},
		{Op: Constant, Value: 0.2},
		{Op: Mix, A: 1, B: 2, C: 3},
		{Op: Gate},
		{Op: Constant, Value: 10000},
		{Op: Envelope, A: 5, B: 6},
		{Op: Multiply, A: 4, B: 7},
	}}
}

func sameBits(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return false
		}
	}
	return true
}

func renderFrames(p *Pool, out []float32) {
	for i := range out {
		out[i] = p.Next()
	}
}

func TestAcousticZeroFlagBitExactLegacy(t *testing.T) {
	// Default zero-value program (Flags == 0) versus an explicit
	// Flags == 0 program must render bit-for-bit identical PCM through
	// chords, a carried slide, steals and releases.
	render := func(p *Pool) []float32 {
		var out []float32
		chunk := make([]float32, 500)
		notes := [4]uint8{60, 64, 67, 0}
		if _, err := p.NoteOn(notes, 3, 100, false, Cohort{NoteID: 1, Generation: 1}); err != nil {
			t.Fatal(err)
		}
		renderFrames(p, chunk)
		out = append(out, chunk...)
		// Carried slide on the newest gated slot.
		if _, err := p.NoteOn([4]uint8{62, 0, 0, 0}, 1, 100, true, Cohort{NoteID: 2, Generation: 1}); err != nil {
			t.Fatal(err)
		}
		renderFrames(p, chunk)
		out = append(out, chunk...)
		// Steal: fresh 4-note cohort while existing voices are gated.
		if _, err := p.NoteOn([4]uint8{65, 69, 72, 76}, 4, 110, false, Cohort{NoteID: 3, Generation: 1}); err != nil {
			t.Fatal(err)
		}
		renderFrames(p, chunk)
		out = append(out, chunk...)
		p.Release(Cohort{NoteID: 3, Generation: 1})
		long := make([]float32, 3000)
		renderFrames(p, long)
		out = append(out, long...)
		if _, err := p.NoteOn([4]uint8{60, 0, 0, 0}, 1, 90, false, Cohort{NoteID: 4, Generation: 1}); err != nil {
			t.Fatal(err)
		}
		short := make([]float32, 200)
		renderFrames(p, short)
		out = append(out, short...)
		p.ReleaseAll()
		renderFrames(p, long)
		out = append(out, long...)
		return out
	}

	def, err := NewPool(poolProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	explicitProg := poolProgram()
	explicitProg.Flags = 0
	explicitProg.AcousticReleaseMS = 0
	explicit, err := NewPool(explicitProg, 48000)
	if err != nil {
		t.Fatal(err)
	}
	want := render(def)
	got := render(explicit)
	if !sameBits(want, got) {
		for i := range want {
			if math.Float32bits(want[i]) != math.Float32bits(got[i]) {
				t.Fatalf("Flags == 0 differs from default at sample %d: %v vs %v", i, got[i], want[i])
			}
		}
		t.Fatal("length mismatch")
	}

	// Independent legacy oracle: a single gated pool voice must match a
	// standalone Voice sample-for-sample, bit for bit.
	voice, err := NewVoice(poolProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	solo, err := NewPool(poolProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	voice.NoteOn(60, 100, false)
	if _, err := solo.NoteOn([4]uint8{60, 0, 0, 0}, 1, 100, false, Cohort{NoteID: 9, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		if math.Float32bits(solo.Next()) != math.Float32bits(voice.Next()) {
			t.Fatalf("legacy pool/voice divergence at sample %d", i)
		}
	}
}

func TestAcousticSlotPhaseAndNoiseIndependence(t *testing.T) {
	p, err := NewPool(acousticSineNoiseProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.NoteOn([4]uint8{60, 64, 67, 72}, 4, 100, false, Cohort{NoteID: 7, Generation: 3}); err != nil {
		t.Fatal(err)
	}
	phases := make([]float32, 4)
	noises := make([]uint32, 4)
	seeds := make([]uint64, 4)
	anyPhase := false
	for i := 0; i < 4; i++ {
		v := p.slots[i].voice
		phases[i] = v.states[1].phase
		noises[i] = v.states[2].noise
		seeds[i] = v.acousticSeed
		if phases[i] != 0 {
			anyPhase = true
		}
	}
	if !anyPhase {
		t.Fatal("acoustic chord seeded every carrier phase to zero (legacy lock)")
	}
	for i := 0; i < 4; i++ {
		for j := i + 1; j < 4; j++ {
			if phases[i] == phases[j] {
				t.Fatalf("slots %d and %d share carrier phase %v", i, j, phases[i])
			}
			if noises[i] == noises[j] {
				t.Fatalf("slots %d and %d share noise seed %d", i, j, noises[i])
			}
			if seeds[i] == seeds[j] {
				t.Fatalf("slots %d and %d share acoustic seed", i, j)
			}
		}
	}

	// Legacy contrast: a default-flag chord still starts every carrier
	// at phase zero.
	legacy, err := NewPool(poolProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.NoteOn([4]uint8{60, 64, 67, 72}, 4, 100, false, Cohort{NoteID: 7, Generation: 3}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if got := legacy.slots[i].voice.states[1].phase; got != 0 {
			t.Fatalf("legacy slot %d phase = %v, want 0", i, got)
		}
	}
}

func acousticRMS(samples []float32) float64 {
	var sum float64
	for _, s := range samples {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func TestAcousticReleaseSmoothNoDoubleFadeCliff(t *testing.T) {
	p, err := NewPool(acousticSineProgram(FlagAcousticMode), 48000)
	if err != nil {
		t.Fatal(err)
	}
	handles, err := p.NoteOn([4]uint8{60, 0, 0, 0}, 1, 100, false, Cohort{NoteID: 1, Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	head := make([]float32, 4800)
	renderFrames(p, head)
	before := acousticRMS(head[len(head)-480:])
	if before == 0 {
		t.Fatal("silent before release")
	}
	if !p.NoteOff(handles[0]) {
		t.Fatal("NoteOff rejected")
	}
	release := make([]float32, 4080) // 85 ms at 48 kHz
	activeAt40ms := false
	for i := range release {
		release[i] = p.Next()
		if i == 1919 {
			activeAt40ms = p.ActiveVoices() > 0
		}
	}
	if !activeAt40ms {
		t.Fatal("acoustic voice retired before 40 ms; legacy 30 ms fade still in charge")
	}
	at30to40 := acousticRMS(release[1440:1920])
	if ratio := at30to40 / before; ratio < 0.35 {
		t.Fatalf("release level at 30-40 ms is %.3f of gate level; double-fade cliff", ratio)
	}
	tail := acousticRMS(release[len(release)-480:])
	if ratio := tail / before; ratio > 0.08 {
		t.Fatalf("release tail level %.3f of gate level; fade did not close", ratio)
	}
	maxDelta := float64(0)
	prev := head[len(head)-1]
	for _, s := range release {
		if d := math.Abs(float64(s - prev)); d > maxDelta {
			maxDelta = d
		}
		prev = s
	}
	if maxDelta > 0.1 {
		t.Fatalf("release has a %v sample-to-sample step; not smooth", maxDelta)
	}
	// Eventual clean idle including DC-blocker settling.
	idle := false
	for i := 0; i < 48000; i++ {
		p.Next()
		if p.Idle() {
			idle = true
			break
		}
	}
	if !idle {
		t.Fatal("pool never became idle after acoustic release + DC settle")
	}
	if p.ActiveVoices() != 0 {
		t.Fatal("voices still active after idle")
	}
}

func TestAcousticStressOverlapStealing10s(t *testing.T) {
	p, err := NewPool(acousticSineNoiseProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	chords := []struct {
		notes [4]uint8
		count uint8
	}{
		{[4]uint8{60, 64, 67, 72}, 4},
		{[4]uint8{62, 65, 69, 74}, 4},
		{[4]uint8{59, 63, 66, 0}, 3},
		{[4]uint8{64, 67, 71, 76}, 4},
		{[4]uint8{57, 60, 64, 0}, 3},
		{[4]uint8{65, 69, 72, 77}, 4},
	}
	const segment = 4800 // 100 ms
	var sum float64
	var count int64
	id := int64(0)
	collect := func(n int) {
		for i := 0; i < n; i++ {
			y := p.Next()
			if math.IsNaN(float64(y)) || math.IsInf(float64(y), 0) {
				t.Fatalf("non-finite sample at %d", count)
			}
			sum += float64(y)
			count++
		}
	}
	// 10 s fixture: fresh cohorts every 100 ms, usually stealing or
	// overlapping still-gated voices, occasionally releasing all.
	for step := 0; count < 480000; step++ {
		c := chords[step%len(chords)]
		id++
		if step%7 == 6 {
			p.ReleaseAll()
		}
		if _, err := p.NoteOn(c.notes, c.count, 105, false, Cohort{NoteID: id, Generation: 1}); err != nil {
			t.Fatal(err)
		}
		if p.ActiveVoices() > MaxPolyphony {
			t.Fatalf("pool exceeded %d voices", MaxPolyphony)
		}
		collect(segment)
	}
	p.ReleaseAll()
	idle := false
	for i := 0; i < 96000 && !idle; i++ {
		y := p.Next()
		if math.IsNaN(float64(y)) || math.IsInf(float64(y), 0) {
			t.Fatalf("non-finite settle sample %d", i)
		}
		sum += float64(y)
		count++
		idle = p.Idle()
	}
	if !idle {
		t.Fatal("pool never idle after 10 s stress + settle")
	}
	mean := sum / float64(count)
	meanDB := math.Inf(-1)
	if mean != 0 {
		meanDB = 20 * math.Log10(math.Abs(mean))
	}
	if meanDB >= -65 {
		t.Fatalf("sustained DC mean %.3g = %.1f dBFS, want < -65 dBFS", mean, meanDB)
	}
}

func TestAcousticAllocationFreeAndCopyState(t *testing.T) {
	p, err := NewPool(acousticSineNoiseProgram(), 48000)
	if err != nil {
		t.Fatal(err)
	}
	id := int64(100)
	if got := testing.AllocsPerRun(20, func() {
		id++
		if _, err := p.NoteOn([4]uint8{60, 64, 67, 72}, 4, 100, false, Cohort{NoteID: id, Generation: 1}); err != nil {
			t.Error(err)
			return
		}
		for range 256 {
			p.Next()
		}
		p.Release(Cohort{NoteID: id, Generation: 1})
		for range 256 {
			p.Next()
		}
	}); got != 0 {
		t.Fatalf("acoustic pool callback allocated: %g", got)
	}

	// CopyStateFrom carries acoustic seeding/phase state: the copy must
	// continue bit-identically.
	prog := acousticSineProgram(FlagAcousticMode)
	src, err := NewVoice(prog, 48000)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := NewVoice(prog, 48000)
	if err != nil {
		t.Fatal(err)
	}
	src.NoteOn(60, 100, false)
	for range 128 {
		src.Next()
	}
	dst.CopyStateFrom(src)
	for i := 0; i < 256; i++ {
		if math.Float32bits(src.Next()) != math.Float32bits(dst.Next()) {
			t.Fatalf("copied acoustic voice diverged at sample %d", i)
		}
	}
	// Carried slide must not reseed the carrier phase.
	phaseBefore := src.states[1].phase
	src.NoteOn(64, 100, true)
	if src.states[1].phase != phaseBefore {
		t.Fatalf("slide reseeded carrier phase: %v -> %v", phaseBefore, src.states[1].phase)
	}
}

func TestAcousticValidationAndReleaseResolution(t *testing.T) {
	base := effProgram()
	if got := (&Program{Flags: FlagAcousticMode}).EffectiveAcousticReleaseMS(); got != 85 {
		t.Fatalf("default acoustic release = %v, want 85", got)
	}
	if got := (&Program{Flags: FlagAcousticMode, AcousticReleaseMS: 10}).EffectiveAcousticReleaseMS(); got != 55 {
		t.Fatalf("clamped low release = %v, want 55", got)
	}
	if got := (&Program{Flags: FlagAcousticMode, AcousticReleaseMS: 500}).EffectiveAcousticReleaseMS(); got != 120 {
		t.Fatalf("clamped high release = %v, want 120", got)
	}
	if got := (&Program{}).EffectiveAcousticReleaseMS(); got != 0 {
		t.Fatalf("legacy release = %v, want 0", got)
	}
	bad := base
	bad.Flags = 0x80
	if err := ValidateProgram(&bad, 48000); err == nil {
		t.Fatal("unknown performance flag accepted")
	}
	negative := base
	negative.Flags = FlagAcousticMode
	negative.AcousticReleaseMS = -1
	if err := ValidateProgram(&negative, 48000); err == nil {
		t.Fatal("negative acoustic release accepted")
	}
	nanProg := base
	nanProg.Flags = FlagAcousticMode
	nanProg.AcousticReleaseMS = float32(math.NaN())
	if err := ValidateProgram(&nanProg, 48000); err == nil {
		t.Fatal("NaN acoustic release accepted")
	}
	// Smoothstep endpoints and midpoint are exact.
	if acousticReleaseGain(0) != 1 || acousticReleaseGain(1) != 0 {
		t.Fatal("acoustic release gain endpoints wrong")
	}
	if math.Abs(float64(acousticReleaseGain(0.5)-0.5)) > 1e-7 {
		t.Fatal("acoustic release gain midpoint wrong")
	}
}

func effProgram() Program { return acousticSineProgram(0) }
