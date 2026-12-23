package scoreaudition

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
)

const testRate = 48000

// tone is one sine partial: frequency in Hz and level in dB.
type tone struct{ hz, db float64 }

// synth builds a mono signal of the given length from sine partials.
func synth(rate int, seconds float64, tones ...tone) []float32 {
	out := make([]float32, int(seconds*float64(rate)))
	for _, t := range tones {
		amp := 0.1 * math.Pow(10, t.db/20)
		for i := range out {
			out[i] += float32(amp * math.Sin(2*math.Pi*t.hz*float64(i)/float64(rate)))
		}
	}
	return out
}

// addTone adds a sine to sig from second from to second to.
func addTone(sig []float32, from, to float64, t tone) {
	amp := 0.1 * math.Pow(10, t.db/20)
	for i := int(from * testRate); i < int(to*testRate) && i < len(sig); i++ {
		sig[i] += float32(amp * math.Sin(2*math.Pi*t.hz*float64(i)/testRate))
	}
}

func defaultPitchOptions() PitchOptions {
	return PitchOptions{
		Cents: DefaultPitchCents, FundamentalFloorDB: DefaultPitchFundamentalFloorDB, PartialFloorDB: DefaultPitchPartialFloorDB,
		PartialCents: DefaultPitchPartialCents, TailMs: DefaultPitchTailMs, KickCents: DefaultKickCents,
	}
}

func peaksOf(sig []float32) []specPeak {
	var scratch pitchScratch
	return spectrumPeaks(&spectrumPlans{}, sig, 0, len(sig), testRate, pitchLowHz, pitchHighHz, pitchKeepDB, &scratch)
}

// judgeSignal measures a signal as the window of one note and judges it, with
// the written note alone sounding unless a list is given.
func judgeSignal(t *testing.T, sig []float32, written float64, sounding ...float64) pitchVerdict {
	t.Helper()
	return judgeWith(t, sig, written, defaultPitchOptions(), sounding, nil)
}

func judgeWith(t *testing.T, sig []float32, written float64, opts PitchOptions, sounding, ringing []float64) pitchVerdict {
	t.Helper()
	peaks := peaksOf(sig)
	if len(peaks) == 0 {
		t.Fatal("no peaks in the spectrum")
	}
	if len(sounding) == 0 {
		sounding = []float64{written}
	}
	return judge(peaks, written, sounding, ringing, opts)
}

func TestPitchSineAtWrittenPitchPassesAll(t *testing.T) {
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, 0}), 440)
	if !v.sounds || !v.loudestIs || !v.harmonic {
		t.Fatalf("a sine at the written pitch must pass all three: %+v", v)
	}
	if math.Abs(v.offsetCents) > 1 {
		t.Errorf("offset = %.1f cents, want within 1", v.offsetCents)
	}
	if v.writtenVsLoudestDB != 0 {
		t.Errorf("written peak = %.1f dB against the loudest, want 0.0", v.writtenVsLoudestDB)
	}
	if v.loudest.Ratio != 1 || v.loudest.Name != "A4" {
		t.Errorf("loudest = %+v, want ratio 1.000 and A4", v.loudest)
	}
}

func TestPitchSineFortyCentsSharpFailsSoundsWritten(t *testing.T) {
	sharp := 440 * math.Pow(2, 40.0/1200)
	sig := synth(testRate, 0.25, tone{sharp, 0})
	v := judgeSignal(t, sig, 440)
	if v.sounds {
		t.Fatalf("a sine 40 cents sharp must fail pitch.sounds_written: %+v", v)
	}
	if !v.hasWritten || math.Abs(v.offsetCents-40) > 1 {
		t.Errorf("offset = %.1f cents (has peak %v), want 40 within 1", v.offsetCents, v.hasWritten)
	}
	// The same tone passes when the threshold is 45 cents, and fails at 35.
	opts := defaultPitchOptions()
	opts.Cents = 45
	if !judgeWith(t, sig, 440, opts, nil, nil).sounds {
		t.Error("with --cents 45 a tone 40 cents sharp must pass")
	}
	opts.Cents = 35
	if judgeWith(t, sig, 440, opts, nil, nil).sounds {
		t.Error("with --cents 35 a tone 40 cents sharp must fail")
	}
}

// pitch.sounds_written accepts the written note's octaves from one below to two
// above, and no further.
func TestPitchSoundsWrittenAcceptsOctaves(t *testing.T) {
	cases := []struct {
		name string
		hz   float64
		want bool
	}{
		{"an octave below (k = -1)", 220, true},
		{"the written pitch (k = 0)", 440, true},
		{"an octave above (k = 1)", 880, true},
		{"two octaves above (k = 2)", 1760, true},
		{"three octaves above (k = 3)", 3520, false},
		{"two octaves below (k = -2)", 110, false},
	}
	for _, c := range cases {
		v := judgeSignal(t, synth(testRate, 0.25, tone{c.hz, 0}), 440)
		if v.sounds != c.want {
			t.Errorf("%s: sounds_written = %v, want %v", c.name, v.sounds, c.want)
		}
	}
}

// The written pitch itself is preferred over an octave that is louder, and a
// peak more than 30 dB under the loudest does not count as sounding the note.
func TestPitchSoundsWrittenPrefersTheWrittenOctaveAndDropsQuietPeaks(t *testing.T) {
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, -20}, tone{880, 0}), 440)
	if !v.sounds || v.writtenVsLoudestDB != -20 {
		t.Errorf("the 440 Hz peak (-20 dB) is the written one, not the 880 Hz peak: %+v", v)
	}
	if !v.loudestIs || v.writtenVsOwnDB != 0 {
		t.Errorf("the loudest octave of the written note (880 Hz) is the loudest partial of its series, so loudest_is_written passes: %+v", v)
	}
	v = judgeSignal(t, synth(testRate, 0.25, tone{440, -35}, tone{1000, 0}), 440)
	if v.sounds {
		t.Errorf("a peak 35 dB under the loudest does not sound the note: %+v", v)
	}
}

func TestPitchThirdHarmonicLoudestFailsLoudestIsWritten(t *testing.T) {
	// The third harmonic is 13 dB over the fundamental; the second is 7 dB under the
	// third, so no octave of the written note is within 6 dB of it.
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, 0}, tone{880, 6}, tone{1320, 13}), 440)
	if v.loudest.Ratio != 3 {
		t.Fatalf("loudest ratio = %v, want 3.000", v.loudest.Ratio)
	}
	if v.loudestIs {
		t.Errorf("pitch.loudest_is_written must fail: the third harmonic is 13 dB over the written note")
	}
	if v.own == nil || v.own.Ratio != 3 || v.writtenVsOwnDB != -7 {
		t.Errorf("own loudest = %+v, written against it %.1f dB; want the third harmonic and -7.0 (the second harmonic is the loudest octave)", v.own, v.writtenVsOwnDB)
	}
	if !v.harmonic {
		t.Errorf("pitch.harmonic_partials must pass: every partial is a harmonic (stray %+v)", v.stray)
	}
	if !v.sounds {
		t.Error("pitch.sounds_written must pass: the fundamental is 13 dB under the loudest, within 30 dB")
	}
	// A third harmonic 5 dB over the fundamental is within the 6 dB floor.
	if v := judgeSignal(t, synth(testRate, 0.25, tone{440, 0}, tone{1320, 5}), 440); !v.loudestIs {
		t.Errorf("a third harmonic 5 dB over the written note passes: %+v", v.own)
	}
}

// Both floors are read at two values each.
func TestPitchFloorsAtTwoValues(t *testing.T) {
	// A written note 6.2 dB under its own third harmonic.
	sig := synth(testRate, 0.25, tone{440, -6.2}, tone{1320, 0})
	for _, c := range []struct {
		floor float64
		want  bool
	}{{-6, false}, {-7, true}} {
		opts := defaultPitchOptions()
		opts.FundamentalFloorDB = c.floor
		if got := judgeWith(t, sig, 440, opts, nil, nil).loudestIs; got != c.want {
			t.Errorf("--fundamental-floor %v: loudest_is_written = %v, want %v", c.floor, got, c.want)
		}
	}
	// A stray 13 dB under the loudest partial.
	sig = synth(testRate, 0.25, tone{440, 0}, tone{440 * 1.756, -13})
	for _, c := range []struct {
		floor float64
		want  bool
	}{{-12, true}, {-14, false}} {
		opts := defaultPitchOptions()
		opts.PartialFloorDB = c.floor
		if got := judgeWith(t, sig, 440, opts, nil, nil).harmonic; got != c.want {
			t.Errorf("--partial-floor %v: harmonic_partials = %v, want %v", c.floor, got, c.want)
		}
	}
}

func TestPitchPartialAt1756FailsHarmonicPartials(t *testing.T) {
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, 0}, tone{440 * 1.756, 0}), 440)
	if v.harmonic {
		t.Fatal("a partial at 1.756 times the note at 0 dB must fail pitch.harmonic_partials")
	}
	if v.stray == nil || v.stray.Ratio < 1.75 || v.stray.Ratio > 1.76 {
		t.Errorf("stray = %+v, want the partial at ratio 1.756", v.stray)
	}
	if !v.sounds || !v.loudestIs {
		t.Errorf("the written pitch is as loud as the loudest: sounds %v, loudest_is %v", v.sounds, v.loudestIs)
	}
}

// --partial-cents decides how far a peak may stand from a harmonic.
func TestPitchPartialCentsAtTwoValues(t *testing.T) {
	// A third harmonic 50 cents sharp.
	sig := synth(testRate, 0.25, tone{440, 0}, tone{1320 * math.Pow(2, 50.0/1200), -3})
	opts := defaultPitchOptions()
	if judgeWith(t, sig, 440, opts, nil, nil).harmonic {
		t.Error("a harmonic 50 cents off is a stray at --partial-cents 35")
	}
	opts.PartialCents = 60
	if !judgeWith(t, sig, 440, opts, nil, nil).harmonic {
		t.Error("a harmonic 50 cents off is explained at --partial-cents 60")
	}
}

// The series of a note holds the harmonics of the octave below, and 1.5 and 2.5
// times the note.
func TestPitchSeriesOfTheOctaveBelow(t *testing.T) {
	// A note at 220 Hz with partials at 110 and 330 Hz, 3 dB under the loudest.
	v := judgeSignal(t, synth(testRate, 0.4, tone{220, 0}, tone{110, -3}, tone{330, -3}), 220)
	if !v.harmonic {
		t.Errorf("the octave below (110 Hz) and 1.5 times the note (330 Hz) are on the series: stray %+v", v.stray)
	}
	v = judgeSignal(t, synth(testRate, 0.4, tone{220, 0}, tone{220 * 1.756, -3}), 220)
	if v.harmonic {
		t.Error("a partial at 1.756 times the note is on no series")
	}
	v = judgeSignal(t, synth(testRate, 0.4, tone{220, 0}, tone{550, -3}), 220)
	if !v.harmonic {
		t.Errorf("2.5 times the note (550 Hz) is on the series of the octave below: stray %+v", v.stray)
	}
}

func TestPitchMajorThirdTogetherBothPass(t *testing.T) {
	a, e := 440.0, noteHz(73) // A4 and C#5
	sig := synth(testRate, 0.25, tone{a, 0}, tone{e, 0})
	for _, written := range []float64{a, e} {
		v := judgeSignal(t, sig, written, a, e)
		if !v.sounds || !v.loudestIs || !v.harmonic {
			t.Errorf("written %.2f Hz: a major third sounding together must pass all three: %+v", written, v)
		}
	}
	// Judged as if only one note sounded, the other's partial belongs to no series.
	if judgeSignal(t, sig, a, a).harmonic {
		t.Error("with the third missing from the sounding set, pitch.harmonic_partials must fail")
	}
	// A fifth above is 1.5 times the note, which is on the series of the octave below.
	fifth := noteHz(76)
	if v := judgeSignal(t, synth(testRate, 0.25, tone{a, 0}, tone{fifth, 0}), a, a); !v.harmonic {
		t.Errorf("the fifth above is on the series of the octave below: %+v", v.stray)
	}
}

// A chord whose upper note is 10 dB louder than the lower: both pass, because
// each is compared with its own harmonics, not with the loudest partial.
func TestPitchChordWithALouderNoteBothPassLoudestIsWritten(t *testing.T) {
	f3, c4 := noteHz(53), noteHz(60)
	sig := synth(testRate, 0.4, tone{f3, -10}, tone{c4, 0})
	// C4 passes. C4 lies at 1.5 times F3, on F3's half series, and is 10 dB over
	// F3: the strict reading cannot tell F3's own peak from C4's, so F3 is shared.
	if v := judgeSignal(t, sig, c4, f3, c4); !v.loudestIs {
		t.Errorf("C4 must pass in a chord: own %+v, against it %.1f dB", v.own, v.writtenVsOwnDB)
	}
	if v := judgeSignal(t, sig, f3, f3, c4); v.loudestIs || !v.loudestShared {
		t.Errorf("F3 under C4 is shared (C4 is on its series, 10 dB over it): %+v", v)
	}
	// The quieter note fails when it is judged alone, against the louder one's partial.
	if v := judgeSignal(t, sig, f3, f3); v.loudestIs {
		t.Error("with C4 missing from the sounding set, F3 is 10 dB under what looks like its own loudest partial")
	}
}

func TestPitchSemitoneInShortWindowIsUnresolved(t *testing.T) {
	a, b := 440.0, 440*math.Pow(2, 1.0/12)
	if !unresolvedPair(a, []float64{a, b}, 0.080) {
		t.Error("two notes a semitone apart in 80 ms must be unresolved")
	}
	if unresolvedPair(a, []float64{a, b}, 0.300) {
		t.Error("in 300 ms the two peaks are 4 periods of their difference apart: resolved")
	}
	if unresolvedPair(a, []float64{a, a * 2}, 0.080) {
		t.Error("an octave is more than 150 cents: never unresolved")
	}
	if unresolvedPair(a, []float64{a, a}, 0.080) {
		t.Error("the same pitch twice is one peak, not an unresolved pair")
	}
}

func TestPitchRoundingBeforeThreshold(t *testing.T) {
	// A written peak 6.04 dB under its own third harmonic prints as -6.0, which meets the floor of -6.
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, -6.04}, tone{1320, 0}), 440)
	if v.writtenVsOwnDB != -6 {
		t.Fatalf("level = %v, want -6.0 after rounding", v.writtenVsOwnDB)
	}
	if !v.loudestIs {
		t.Error("-6.0 meets a floor of -6: the verdict is taken on the printed number")
	}
	v = judgeSignal(t, synth(testRate, 0.25, tone{440, -6.2}, tone{1320, 0}), 440)
	if v.loudestIs {
		t.Errorf("-6.2 dB must fail a floor of -6 (level %.1f)", v.writtenVsOwnDB)
	}
}

func TestPitchNoteHzIsEqualTemperament(t *testing.T) {
	cases := map[int]float64{69: 440, 57: 220, 81: 880, 60: 261.6255653}
	for note, want := range cases {
		if got := noteHz(note); math.Abs(got-want) > 1e-6*want {
			t.Errorf("noteHz(%d) = %v, want %v", note, got, want)
		}
	}
}

// A peak that has a louder one within 2/T Hz (T is the window in seconds) is not a
// peak, and the side lobes of a sine, 31.5 dB down, stay under the lowest
// --partial-floor of -30 dB.
func TestPitchSideLobesAreNotPartials(t *testing.T) {
	// 7.5 Hz apart in a window of 0.25 s: 2/T is 8 Hz.
	peaks := peaksOf(synth(testRate, 0.25, tone{440, 0}, tone{447.5, -10}))
	near := 0
	for _, p := range peaks {
		if math.Abs(p.hz-440) < 8 {
			near++
		}
	}
	if near != 1 {
		t.Errorf("%d peaks within 8 Hz of the louder tone, want only the tone itself: %+v", near, peaks)
	}
	opts := defaultPitchOptions()
	opts.PartialFloorDB = -30
	if v := judgeWith(t, synth(testRate, 0.25, tone{440, 0}), 440, opts, nil, nil); !v.harmonic {
		t.Errorf("side lobes read as strays at --partial-floor -30: %+v", v.stray)
	}
}

func TestPitchWindow(t *testing.T) {
	cases := []struct {
		name           string
		s0, s1         int
		hz             float64
		wantW0, wantW1 int
	}{
		// 15 ms is 720 samples, 5 ms 240, 60 ms 2880, 400 ms 19200.
		{"a 120 ms note", 0, 5760, 440, 720, 5520},
		{"a note of 2 s is read for 400 ms", 1000, 97000, 440, 1720, 20200},
		{"a 75 ms note is read for 60 ms", 0, 3600, 440, 720, 3600},
		{"a 10 ms note is read for 60 ms", 0, 480, 440, 720, 3600},
		// 20 cycles of 32.7 Hz are 611.9 ms; with the 15 ms start the window ends 627 ms after the start.
		{"a low note is read for 20 cycles", 0, 192000, 32.7, 720, 30078},
		{"a note of 80 Hz still stops at 400 ms", 0, 192000, 80, 720, 19200},
	}
	for _, c := range cases {
		w0, w1 := pitchWindow(c.s0, c.s1, testRate, c.hz)
		if w0 != c.wantW0 || w1 != c.wantW1 {
			t.Errorf("%s: window [%d, %d), want [%d, %d)", c.name, w0, w1, c.wantW0, c.wantW1)
		}
	}
}

// ---- measurePitch on a synthetic track ----

// synthNote is one note of a synthetic track: its pitch, start and gate in seconds.
type synthNote struct {
	pitch      int
	start, end float64
}

type synthTrack struct {
	t     *testing.T
	clock *project.TempoMap
}

func newSynthTrack(t *testing.T) synthTrack {
	t.Helper()
	clock, err := project.NewTempoMap(seq.MeterMap{}, testRate, 120000, nil)
	if err != nil {
		t.Fatal(err)
	}
	return synthTrack{t: t, clock: clock}
}

// tick is the tick that sounds at a time in seconds.
func (s synthTrack) tick(seconds float64) int64 {
	return s.clock.TickAtSample(int64(math.Round(seconds * testRate)))
}

func (s synthTrack) input(left, right []float32, notes []synthNote, opts PitchOptions) pitchInput {
	log := &noteLog{}
	for _, n := range notes {
		start, end := s.tick(n.start), s.tick(n.end)
		log.notes = append(log.notes, loggedNote{track: 0, tick: start, end: end, off: true, gated: true, gateEnd: end, notes: [4]uint8{uint8(n.pitch)}, count: 1})
	}
	return pitchInput{
		opts: opts, ids: []string{"voice"}, kinds: []string{"wavetable"}, pitched: []bool{true}, drums: []bool{false},
		keyOnly: []bool{false}, selected: []bool{true}, stems: []stereo{{L: left, R: right}}, notes: log, clock: s.clock,
		rangeEnd: 1 << 40, rate: testRate, jobs: 1, sustain: []bool{true},
	}
}

func (s synthTrack) measure(sig []float32, notes []synthNote, opts PitchOptions) *PitchReport {
	s.t.Helper()
	report, err := measurePitch(s.input(sig, sig, notes, opts))
	if err != nil {
		s.t.Fatal(err)
	}
	return report
}

func noteAt(t *testing.T, r *PitchReport, index int) PitchNote {
	t.Helper()
	if index >= len(r.Notes) {
		t.Fatalf("the report has %d notes, want at least %d", len(r.Notes), index+1)
	}
	return r.Notes[index]
}

// Note A (A4) ends and decays; note B (C5) starts 100 ms later while A still
// rings 6 dB under B. B passes harmonic_partials because A is ringing; with the
// tail set to 0 it fails.
func TestPitchRingingNoteExplainsItsPartials(t *testing.T) {
	s := newSynthTrack(t)
	sig := make([]float32, int(1.4*testRate))
	addTone(sig, 0, 1.3, tone{440, -6}) // A: sounds to 0.4 s, then decays under B
	addTone(sig, 0, 0.4, tone{440, 6})  // A's gate is louder than its tail
	addTone(sig, 0.5, 1.3, tone{523.2511, 0})
	notes := []synthNote{{69, 0, 0.4}, {72, 0.5, 1.2}}
	opts := defaultPitchOptions()

	b := noteAt(t, s.measure(sig, notes, opts), 1)
	if b.Skip != "" || !b.HarmonicPartials || !b.ExplainedByRinging {
		t.Errorf("with the default tail B passes because A rings: %+v", b)
	}
	opts.TailMs = 0
	b = noteAt(t, s.measure(sig, notes, opts), 1)
	if b.Skip != "" || b.HarmonicPartials {
		t.Errorf("with --tail 0 A's partial is a stray of B: %+v", b)
	}
	if b.Stray == nil || b.Stray.Name != "A4" {
		t.Errorf("the stray is A4, got %+v", b.Stray)
	}
	// A ringing note that ended 1.5 s before the window explains nothing.
	opts.TailMs = 1000
	far := []synthNote{{69, 0, 0.1}, {72, 1.7, 2.2}}
	sig2 := make([]float32, int(2.4*testRate))
	addTone(sig2, 0, 2.3, tone{440, -6})
	addTone(sig2, 1.7, 2.3, tone{523.2511, 0})
	if b := noteAt(t, s.measure(sig2, far, opts), 1); b.HarmonicPartials {
		t.Errorf("a note that ended more than the tail before the window explains nothing: %+v", b)
	}
}

// A tone no note explains makes B fail with any tail.
func TestPitchStrayNoNoteExplainsFailsWithAnyTail(t *testing.T) {
	s := newSynthTrack(t)
	sig := make([]float32, int(1.4*testRate))
	addTone(sig, 0, 0.4, tone{440, 6})
	addTone(sig, 0.5, 1.3, tone{523.2511, 0})
	addTone(sig, 0.5, 1.3, tone{587.33 * 1.03, -6})
	notes := []synthNote{{69, 0, 0.4}, {72, 0.5, 1.2}}
	for _, tail := range []float64{0, 1000, 10000} {
		opts := defaultPitchOptions()
		opts.TailMs = tail
		if b := noteAt(t, s.measure(sig, notes, opts), 1); b.HarmonicPartials {
			t.Errorf("--tail %v: a tone 3 percent off D5 belongs to no note: %+v", tail, b)
		}
	}
}

// The third harmonic of the note is 13 dB over its fundamental. A note that
// ended 3 s earlier (outside the tail) does not take that harmonic away from the
// note, so loudest_is_written still fails. When the other note ended inside the
// tail it explains the harmonic, and the note passes.
func TestPitchOwnSeriesDoesNotLoseAHarmonicToAnOldNote(t *testing.T) {
	s := newSynthTrack(t)
	f := noteHz(57) // A3, 220 Hz; its third harmonic 660 Hz is on the series of E4
	sig := make([]float32, int(4.4*testRate))
	addTone(sig, 3.0, 4.2, tone{f, 0})
	addTone(sig, 3.0, 4.2, tone{2 * f, 6})
	addTone(sig, 3.0, 4.2, tone{3 * f, 13})
	opts := defaultPitchOptions()

	old := []synthNote{{64, 0, 0.2}, {57, 3.0, 4.1}} // E4 ended 2.8 s before the window
	if b := noteAt(t, s.measure(sig, old, opts), 1); b.Skip != "" || b.LoudestIsWritten {
		t.Errorf("a note that ended 3 s earlier does not explain the third harmonic: %+v", b)
	} else if b.OwnLoudest == nil || b.OwnLoudest.Ratio != 3 {
		t.Errorf("the own loudest partial is the third harmonic: %+v", b.OwnLoudest)
	}
	// E4 ended 100 ms before the window opens, but E4 is not in the signal: no
	// peak sits at 330 Hz, so E4 is not heard and explains nothing in the strict
	// reading. The note is shared, not passed.
	recent := []synthNote{{64, 2.5, 2.9}, {57, 3.0, 4.1}}
	if b := noteAt(t, s.measure(sig, recent, opts), 1); b.Skip != "" || b.LoudestIsWritten || b.SkipLoudest != PitchSkipShared {
		t.Errorf("a ringing E4 that is not heard must not excuse the 660 Hz peak: %+v", b)
	}
}

// A note shorter than 15 ms has a window after its own gate; the note is still in
// its own sounding set, so a pure voice passes.
func TestPitchShortNoteIsInItsOwnSoundingSet(t *testing.T) {
	s := newSynthTrack(t)
	sig := synth(testRate, 0.5, tone{523.2511, 0})
	report := s.measure(sig, []synthNote{{72, 0.1, 0.108}}, defaultPitchOptions())
	n := noteAt(t, report, 0)
	if n.Skip != "" || !n.SoundsWritten || !n.LoudestIsWritten || !n.HarmonicPartials {
		t.Errorf("an 8 ms note of a pure voice passes all three: %+v", n)
	}
	// It is in the sounding set whatever the tail is: with --tail 0 no note rings,
	// and the note must still explain its own peak.
	opts := defaultPitchOptions()
	opts.TailMs = 0
	n = noteAt(t, s.measure(sig, []synthNote{{72, 0.1, 0.108}}, opts), 0)
	if n.Skip != "" || !n.SoundsWritten || !n.LoudestIsWritten || !n.HarmonicPartials {
		t.Errorf("an 8 ms note with --tail 0 still explains its own peak: %+v", n)
	}
}

// A window with fewer than eight cycles cannot support the isolated-note check.
func TestPitchShortWindowIsSkipped(t *testing.T) {
	s := newSynthTrack(t)
	sig := synth(testRate, 1, tone{87.31, 0})
	opts := defaultPitchOptions()
	// F2 (87.31 Hz): a 100 ms gate gives a 60 ms window, 5 cycles.
	n := noteAt(t, s.measure(sig, []synthNote{{41, 0.1, 0.2}}, opts), 0)
	if n.Skip != PitchSkipShort {
		t.Errorf("a 60 ms window of F2 holds 5 cycles: skip = %q, want short", n.Skip)
	}
	// A gate of 400 ms gives a 380 ms window, 33 cycles.
	n = noteAt(t, s.measure(sig, []synthNote{{41, 0.1, 0.5}}, opts), 0)
	if n.Skip != "" {
		t.Errorf("a 380 ms window of F2 holds 33 cycles: skip = %q", n.Skip)
	}
}

// The track's signal is left plus right, halved, and a window peak under
// -80 dBFS is silent.
func TestPitchMonoIsHalfTheSumAndSilenceIsMinusEighty(t *testing.T) {
	s := newSynthTrack(t)
	quiet := make([]float32, int(0.6*testRate))
	addTone(quiet, 0, 0.6, tone{440, 0})
	for i := range quiet {
		quiet[i] *= 1.8e-3 // peak 1.8e-4
	}
	silent := make([]float32, len(quiet))
	notes := []synthNote{{69, 0.05, 0.5}}
	opts := defaultPitchOptions()
	both, err := measurePitch(s.input(quiet, quiet, notes, opts))
	if err != nil {
		t.Fatal(err)
	}
	if n := noteAt(t, both, 0); n.Skip != "" {
		t.Errorf("left and right equal, peak 1.8e-4 (-75 dBFS): measured, got skip %q", n.Skip)
	}
	left, err := measurePitch(s.input(quiet, silent, notes, opts))
	if err != nil {
		t.Fatal(err)
	}
	if n := noteAt(t, left, 0); !n.NoSound {
		t.Errorf("a voice only in the left channel reads at half its level, 9e-5 (-81 dBFS): want no sound, got %+v", n)
	}
}

// A sample that is not a number is a failed render, not a silent note.
func TestPitchNotANumberIsAnError(t *testing.T) {
	s := newSynthTrack(t)
	sig := synth(testRate, 0.6, tone{440, 0})
	sig[1000] = float32(math.NaN())
	_, err := measurePitch(s.input(sig, sig, []synthNote{{69, 0.05, 0.5}}, defaultPitchOptions()))
	if err == nil {
		t.Fatal("a NaN sample must fail the measurement")
	}
	if want := "track voice"; len(err.Error()) < len(want) || err.Error()[:len(want)] != want {
		t.Errorf("the error names the track: %v", err)
	}
}

// A track named in Unpitched, or whose voice the binary lists, is left out.
func TestPitchUnpitchedByNameAndByVoice(t *testing.T) {
	s := newSynthTrack(t)
	sig := synth(testRate, 0.6, tone{440, 0})
	notes := []synthNote{{69, 0.05, 0.5}}
	in := s.input(sig, sig, notes, defaultPitchOptions())
	in.kinds = []string{"model_shaker"}
	report, err := measurePitch(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Notes) != 0 || len(report.UnpitchedByVoice) != 1 || report.UnpitchedByVoice[0] != (UnpitchedVoice{Track: "voice", Voice: "model_shaker"}) {
		t.Errorf("model_shaker is left out by its voice: %+v", report)
	}
	in = s.input(sig, sig, notes, defaultPitchOptions())
	in.opts.Unpitched = []string{"voice"}
	report, err = measurePitch(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Notes) != 0 || len(report.UnpitchedByVoice) != 0 {
		t.Errorf("a track named in Unpitched is left out and not listed by voice: %+v", report)
	}
}

// ---- the kick ----

// kickSweep is a sine that sweeps from 200 Hz to end Hz over 100 ms, then holds.
func kickSweep(seconds, end float64) []float32 {
	sig := make([]float32, int(seconds*testRate))
	phase := 0.0
	for i := range sig {
		t := float64(i) / testRate
		hz := end
		if t < 0.1 {
			hz = 200 * math.Pow(end/200, t/0.1)
		}
		phase += 2 * math.Pi * hz / testRate
		sig[i] = float32(0.5 * math.Sin(phase))
	}
	return sig
}

func (s synthTrack) kickInput(sig []float32, hits ...kickAt) pitchInput {
	log := &noteLog{}
	for _, h := range hits {
		tick := s.tick(h.at)
		log.notes = append(log.notes, loggedNote{track: 0, tick: tick, end: tick, notes: [4]uint8{uint8(h.lane)}, count: 1})
	}
	return pitchInput{
		opts: defaultPitchOptions(), ids: []string{"kit"}, kinds: []string{"drums"}, pitched: []bool{false}, drums: []bool{true},
		keyOnly: []bool{false}, selected: []bool{true}, stems: []stereo{{L: sig, R: sig}}, notes: log, clock: s.clock,
		rangeEnd: 1 << 40, rate: testRate, jobs: 1, sustain: []bool{false},
	}
}

type kickAt struct {
	at   float64
	lane drum.Lane
}

func TestPitchKickSettlesWhereItHolds(t *testing.T) {
	s := newSynthTrack(t)
	report, err := measurePitch(s.kickInput(kickSweep(0.6, 49), kickAt{0.05, drum.BD}))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Kicks) != 1 || len(report.KickTracks) != 1 {
		t.Fatalf("one kick on one track: %+v", report)
	}
	k := report.Kicks[0]
	// The sweep starts at the hit, 50 ms in; the window [170 ms, 330 ms) holds the steady 49 Hz.
	if k.Skip != "" || k.Name != "G1" || math.Abs(k.Cents) > 5 {
		t.Errorf("a kick settling at 49 Hz reads G1 within 5 cents: %+v", k)
	}
	// The same sweep settling at 46.25 Hz is F#1.
	report, err = measurePitch(s.kickInput(kickSweep(0.6, 46.25), kickAt{0.05, drum.BD}))
	if err != nil {
		t.Fatal(err)
	}
	if k := report.Kicks[0]; k.Name != "F#1" || math.Abs(k.Cents) > 5 {
		t.Errorf("a kick settling at 46.25 Hz reads F#1 within 5 cents: %+v", k)
	}
}

func TestPitchKickIsCrowdedByAnotherKickOrASnare(t *testing.T) {
	s := newSynthTrack(t)
	sig := kickSweep(1.2, 49)
	cases := []struct {
		name string
		hits []kickAt
		want [2]string // the skip of the first kick, then of the last hit if a kick
	}{
		{"alone", []kickAt{{0.05, drum.BD}}, [2]string{""}},
		{"a kick 250 ms later", []kickAt{{0.05, drum.BD}, {0.30, drum.BD}}, [2]string{PitchSkipCrowded, ""}},
		{"a kick 350 ms later", []kickAt{{0.05, drum.BD}, {0.40, drum.BD}}, [2]string{"", ""}},
		{"a snare 150 ms later", []kickAt{{0.05, drum.BD}, {0.20, drum.SD}}, [2]string{PitchSkipCrowded}},
		{"a snare 50 ms later", []kickAt{{0.05, drum.BD}, {0.10, drum.SD}}, [2]string{""}},
		{"a tom 200 ms later", []kickAt{{0.05, drum.BD}, {0.25, drum.MT}}, [2]string{PitchSkipCrowded}},
		{"a hat 200 ms later", []kickAt{{0.05, drum.BD}, {0.25, drum.CH}}, [2]string{""}},
	}
	for _, c := range cases {
		report, err := measurePitch(s.kickInput(sig, c.hits...))
		if err != nil {
			t.Fatal(err)
		}
		if got := report.Kicks[0].Skip; got != c.want[0] {
			t.Errorf("%s: first kick skip = %q, want %q", c.name, got, c.want[0])
		}
		if c.want[1] == "" && len(report.Kicks) == 2 && report.Kicks[1].Skip != "" {
			t.Errorf("%s: last kick skip = %q, want measured", c.name, report.Kicks[1].Skip)
		}
	}
}

func TestPitchKickInSilenceIsSilent(t *testing.T) {
	s := newSynthTrack(t)
	report, err := measurePitch(s.kickInput(make([]float32, int(0.6*testRate)), kickAt{0.05, drum.BD}))
	if err != nil {
		t.Fatal(err)
	}
	if k := report.Kicks[0]; k.Skip != PitchSkipSilent {
		t.Errorf("an all-zero kick window is silent: %+v", k)
	}
}

// ---- the note log and the voice lists ----

// A note replaced by the next note of its track keeps the release it was given.
func TestNoteLogKeepsTheReleaseOfAReplacedNote(t *testing.T) {
	var log noteLog
	log.tap(0, seq.Event{Kind: seq.NoteOn, NoteID: 1, Tick: 0, Note: 60, Velocity: 100})
	log.tap(0, seq.Event{Kind: seq.NoteOn, NoteID: 2, Tick: 100, Note: 64, Velocity: 100})
	log.tap(0, seq.Event{Kind: seq.NoteOff, NoteID: 1, Tick: 700})
	log.tap(0, seq.Event{Kind: seq.NoteOff, NoteID: 2, Tick: 800})
	first, second := log.notes[0], log.notes[1]
	if first.end != 100 || !first.replaced {
		t.Errorf("audition still reads the replaced note as ending at the next note: end %d replaced %v", first.end, first.replaced)
	}
	if !first.gated || first.gateEnd != 700 || first.gateEndTick(nil, 1000) != 700 {
		t.Errorf("the replaced note's own release (tick 700) is kept for prove: %+v", first)
	}
	if second.end != 800 || second.gateEnd != 800 {
		t.Errorf("an ordinary note: %+v", second)
	}
	// A note with no reported release has no gate end of its own.
	var open noteLog
	open.tap(0, seq.Event{Kind: seq.NoteOn, NoteID: 1, Tick: 0, Note: 60})
	if n := open.notes[0]; n.gated || n.gateEndTick([]bool{true}, 960) != 960 {
		t.Errorf("a pitched note never released lasts to the range end: %+v", n)
	}
}

// Two notes are the same note when their frequencies differ by 1 cent or less.
// A note 17 cents sharp of the written one is another note, and its series
// takes the partials that lie on it away from the own series.
func TestPitchANoteSeventeenCentsAwayIsAnotherNote(t *testing.T) {
	f := noteHz(57)
	sharp := f * 1.01 // 17.2 cents above
	sig := synth(testRate, 0.4, tone{f, 0}, tone{3 * f, 10})
	if v := judgeSignal(t, sig, f, f, sharp); v.loudestIs || !v.loudestShared {
		t.Errorf("the third harmonic lies on the series of the other note, so the note is shared: %+v", v)
	}
	// With no second note the third harmonic is the note's own, 10 dB over it.
	if v := judgeSignal(t, sig, f, f); v.loudestIs {
		t.Errorf("alone, the note is 10 dB under its own third harmonic: %.1f dB", v.writtenVsOwnDB)
	}
	// A note 0.5 cent away is the same note: it takes nothing from the series.
	same := f * 1.0003
	if v := judgeSignal(t, sig, f, f, same); v.loudestIs {
		t.Errorf("a note 0.5 cent away is the same note, so the third harmonic stays: %.1f dB", v.writtenVsOwnDB)
	}
}

// A kick that is loud and high in the 110 ms after the hit and settles at 49 Hz
// reads G1: the window starts 120 ms after the hit, so the high part is outside it.
func TestPitchKickWindowStartsAfterTheHighPart(t *testing.T) {
	s := newSynthTrack(t)
	sig := make([]float32, int(0.6*testRate))
	phase := 0.0
	for i := range sig {
		at := float64(i)/testRate - 0.05 // seconds since the hit
		hz, amp := 49.0, 0.1
		if at >= 0 && at < 0.11 {
			hz, amp = 100, 0.5
		}
		phase += 2 * math.Pi * hz / testRate
		sig[i] = float32(amp * math.Sin(phase))
	}
	report, err := measurePitch(s.kickInput(sig, kickAt{0.05, drum.BD}))
	if err != nil {
		t.Fatal(err)
	}
	if k := report.Kicks[0]; k.Skip != "" || k.Name != "G1" || math.Abs(k.Cents) > 5 {
		t.Errorf("the settled 49 Hz is the kick's note, not the 100 Hz before it: %+v", k)
	}
}

// Two equal tones 8 Hz apart in a window of 0.25 s (2/T is 8 Hz): the side lobes
// that stand within 2/T of a louder or equal peak are not peaks, so the pair
// reads as 3 peaks, not 6. Without the filter the count is 6.
func TestPitchPeaksWithin2OverTOfALargerPeakAreDropped(t *testing.T) {
	peaks := peaksOf(synth(testRate, 0.25, tone{440, 0}, tone{448, 0}))
	near := 0
	for _, p := range peaks {
		if math.Abs(p.hz-444) < 25 {
			near++
		}
	}
	if near > 3 {
		t.Errorf("%d peaks near the two tones, want at most 3: %+v", near, peaks)
	}
}

// pitch.loudest_is_written reads the loudest octave of the written note, not
// the k = 0 peak alone: harmonics 1, 2 and 4 are the written pitch class.
func TestPitchLoudestOctaveOfTheWrittenNoteIsCompared(t *testing.T) {
	// Fundamental 12.7 dB under the third harmonic, second 4 dB under the third.
	v := judgeSignal(t, synth(testRate, 0.25, tone{440, 0}, tone{880, 8.7}, tone{1320, 12.7}), 440)
	if !v.loudestIs || v.own == nil || v.own.Ratio != 3 || v.writtenVsOwnDB != -4 {
		t.Errorf("the second harmonic, 4 dB under the third, is within the floor: pass %v, own %+v, against it %.1f dB", v.loudestIs, v.own, v.writtenVsOwnDB)
	}
	if !v.sounds || v.offsetCents > 1 || v.offsetCents < -1 || v.writtenVsLoudestDB != -12.7 {
		t.Errorf("sounds_written still reads the k = 0 peak: %+v level %.1f", v, v.writtenVsLoudestDB)
	}
	// Fundamental 13 dB under the third, second 8 dB under the third: fails.
	v = judgeSignal(t, synth(testRate, 0.25, tone{440, 0}, tone{880, 5}, tone{1320, 13}), 440)
	if v.loudestIs || v.writtenVsOwnDB != -8 {
		t.Errorf("the loudest octave is 8 dB under the third harmonic: pass %v, %.1f dB", v.loudestIs, v.writtenVsOwnDB)
	}
	// The octave below (k = -1) and the one two above (k = 2) count too.
	for _, hz := range []float64{220, 1760} {
		if v := judgeSignal(t, synth(testRate, 0.25, tone{440, -15}, tone{hz, 9}, tone{1320, 12}), 440); !v.loudestIs {
			t.Errorf("a peak at %.0f Hz, 3 dB under the third harmonic, is an octave of the written note: %.1f dB", hz, v.writtenVsOwnDB)
		}
	}
	// A voice with no fundamental passes through its octave.
	if v := judgeSignal(t, synth(testRate, 0.25, tone{880, 0}, tone{1320, 3}), 440); !v.sounds || !v.loudestIs {
		t.Errorf("no fundamental, an octave within 6 dB of the third: sounds %v, pass %v", v.sounds, v.loudestIs)
	}
}

// A voice with a loud third harmonic (the fundamental 26 dB down): alone it fails
// pitch.loudest_is_written; with another note whose series holds the 3rd harmonic
// it is shared, not passed; once every note of a triad is in the sound it is
// shared too, because the strict reading counts every peak of its own series.
func TestPitchThirdHarmonicVoiceIsFailedAloneAndSharedInAChord(t *testing.T) {
	f := noteHz(60)
	g := noteHz(67) // a fifth above: its fundamental is at 1.5 f, its 2nd harmonic at 3 f
	sig := synth(testRate, 0.4, tone{f, -26}, tone{3 * f, 0}, tone{g, -26}, tone{3 * g, 0})
	if v := judgeSignal(t, sig, f, f); v.loudestIs || v.loudestShared {
		t.Errorf("alone the note fails: %+v", v)
	}
	if v := judgeSignal(t, sig, f, f, g); v.loudestIs || !v.loudestShared {
		t.Errorf("with a fifth above it is shared, not passed: %+v", v)
	}
}

// Partial of the half series: 0.5, 1.5 and 2.5 times the note are on it; 3.5 is not.
func TestPitchHalfSeriesStopsAtTwoAndAHalf(t *testing.T) {
	g := 200.0
	for _, m := range []float64{0.5, 1.5, 2.5, 1, 2, 16} {
		if !onSeries(m*g, g, 35) {
			t.Errorf("%.1f times the note must be on its series", m)
		}
	}
	for _, m := range []float64{3.5, 4.5, 8.5, 15.5} {
		if onSeries(m*g, g, 35) {
			t.Errorf("%.1f times the note must not be on its series", m)
		}
	}
}

// A strict pass needs the note that explains a partial to be heard, and the
// partial may stand no more than 6 dB over the explaining note.
func TestPitchHeardAndSixDBCap(t *testing.T) {
	f, g := noteHz(60), noteHz(64)
	// Third of g (3g) is a stray of f. g is heard at -10 dB, 3g at -4: within 6 dB.
	ok := synth(testRate, 0.4, tone{f, 0}, tone{g, -10}, tone{3 * g, -4})
	if v := judgeSignal(t, ok, f, f, g); !v.harmonic {
		t.Errorf("a heard note explains a partial 6 dB over it: %+v", v)
	}
	loud := synth(testRate, 0.4, tone{f, 0}, tone{g, -20}, tone{3 * g, -8})
	if v := judgeSignal(t, loud, f, f, g); v.harmonic || !v.harmonicShared {
		t.Errorf("a partial 12 dB over the heard note is shared: %+v", v)
	}
	unheard := synth(testRate, 0.4, tone{f, 0}, tone{3 * g, -8})
	if v := judgeSignal(t, unheard, f, f, g); v.harmonic || !v.harmonicShared {
		t.Errorf("a note that cannot be heard explains nothing strictly: %+v", v)
	}
}

// An octave of the other note is not "hearing" it.
func TestPitchHeardUsesTheWrittenPitchOnly(t *testing.T) {
	f, g := noteHz(60), noteHz(64)
	sig := synth(testRate, 0.4, tone{f, 0}, tone{2 * g, -2}, tone{3 * g, -4})
	if v := judgeSignal(t, sig, f, f, g); v.harmonic {
		t.Errorf("a peak at the octave of g does not make g heard: %+v", v)
	}
}

// A steady decaying sine settles: the two halves of the kick's window read the
// same frequency, within 10 cents of each other and of the truth.
func TestPitchKickEstimatorReadsASteadySineInBothHalves(t *testing.T) {
	s := newSynthTrack(t)
	for _, hz := range []float64{41.2, 49} {
		sig := make([]float32, int(0.6*testRate))
		for i := range sig {
			at := float64(i)/testRate - 0.05
			if at >= 0 {
				sig[i] = float32(0.5 * math.Exp(-at/0.25) * math.Sin(2*math.Pi*hz*at))
			}
		}
		report, err := measurePitch(s.kickInput(sig, kickAt{0.05, drum.BD}))
		if err != nil {
			t.Fatal(err)
		}
		k := report.Kicks[0]
		if k.Skip != "" {
			t.Fatalf("%.1f Hz: skipped as %q", hz, k.Skip)
		}
		for _, got := range []float64{k.Hz, k.HzFirst, k.HzSecond} {
			if c := math.Abs(1200 * math.Log2(got/hz)); c > 10 {
				t.Errorf("%.1f Hz read as %.2f Hz (%.1f cents off): %+v", hz, got, c, k)
			}
		}
		if c := math.Abs(1200 * math.Log2(k.HzFirst/k.HzSecond)); c > 10 {
			t.Errorf("%.1f Hz: the halves differ by %.1f cents", hz, c)
		}
	}
}

// A sweep that still moves in the window has no one pitch: unsettled. With
// --kick-cents wide enough to hold the whole sweep it is measured.
func TestPitchKickStillMovingIsUnsettled(t *testing.T) {
	s := newSynthTrack(t)
	sig := make([]float32, int(0.6*testRate))
	phase := 0.0
	for i := range sig {
		at := float64(i)/testRate - 0.05
		hz := 100.0
		if at > 0 {
			hz = 49 + 51*math.Exp(-at/0.12) // still 16 Hz over the end at 280 ms
		}
		phase += 2 * math.Pi * hz / testRate
		sig[i] = float32(0.5 * math.Sin(phase))
	}
	report, err := measurePitch(s.kickInput(sig, kickAt{0.05, drum.BD}))
	if err != nil {
		t.Fatal(err)
	}
	if k := report.Kicks[0]; k.Skip != PitchSkipUnsettled {
		t.Errorf("a sweep still moving: %+v, want unsettled", k)
	}
}

// An octave that another note has on its series is not the written note's own:
// the strict reading does not count it. Written F with a weak F and a loud
// octave that is the third harmonic of a note a fifth under the octave.
func TestPitchStrictWrittenLevelIgnoresAnOctaveAnotherNoteOwns(t *testing.T) {
	f := noteHz(53)
	other := 2 * f / 3
	sig := synth(testRate, 0.4, tone{f, -20}, tone{2 * f, 0})
	v := judgeSignal(t, sig, f, f, other)
	if v.loudestIs || !v.loudestShared {
		t.Errorf("the octave belongs to the other note: %+v, want shared", v)
	}
	// With nobody else, the octave is the note's own: it passes.
	if v := judgeSignal(t, sig, f, f); !v.loudestIs {
		t.Errorf("alone: %+v, want pass", v)
	}
}
