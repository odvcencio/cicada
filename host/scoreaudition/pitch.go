package scoreaudition

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// This file measures, for every note a pitched track plays, which pitch the
// track's own signal sounds in the note's time window, and where every kick
// drum settles (cicada prove). It is off unless Options.Pitch is set, and it
// adds nothing to Report.
//
// The method, in order, for one note:
//
//  1. Window. From the note's start plus 15 ms to the earlier of its end minus
//     5 ms and its start plus the longer of 400 ms and 15 ms plus 20 cycles of
//     the written pitch, at least 60 ms long. Below 16 cycles we require
//     either a stable solo signal or separated, stable chord fundamentals.
//  2. Signal. The track's stem, left plus right, halved (what trackCentroid reads).
//  3. Spectrum. Hann window, zero padding to the next power of two that is at
//     least 8 times the window, magnitudes from 25 Hz to 9 kHz.
//  4. Peaks. A peak is a local maximum; its frequency and level come from a
//     parabola through the logarithms of the bin and its two neighbours. A peak
//     is kept only when it is the largest within 2 divided by the window length
//     (in Hz) on each side, so the side lobes of the window are not peaks.
//  5. Three statements (judge), each on numbers rounded to the printed place.
//     The sounding notes are the notes of the track whose span meets the window,
//     the note itself always among them; the ringing notes ended within the tail
//     before the window opens.

// PitchOptions turns the pitch measurement on and sets its thresholds.
type PitchOptions struct {
	// Unpitched names tracks that are effects, not notes: they are not measured.
	Unpitched []string
	// Unmeasured names tracks that have notes but none the measure can judge
	// (every note is short, say). Analyze checks the names; the caller decides
	// what a name changes.
	Unmeasured []string
	// Cents is how far a peak may lie from the written pitch (pitch.sounds_written).
	Cents float64
	// FundamentalFloorDB is how far under the loudest partial of its own harmonic
	// series the written peak may be (pitch.loudest_is_written); a negative number.
	FundamentalFloorDB float64
	// PartialFloorDB is how far under the loudest partial a peak must be to need
	// no written pitch behind it (pitch.harmonic_partials); a negative number.
	PartialFloorDB float64
	// PartialCents is how far a peak may lie from a harmonic of a written note.
	PartialCents float64
	// TailMs is how long after it ends a note still explains partials.
	TailMs float64
	// KickCents is how far a kick may settle from the note it is nearest to.
	KickCents float64
}

// The defaults of cicada prove.
const (
	DefaultPitchCents              = 25.0
	DefaultPitchFundamentalFloorDB = -6.0
	DefaultPitchPartialFloorDB     = -12.0
	DefaultPitchPartialCents       = 35.0
	DefaultPitchTailMs             = 1000.0
	DefaultKickCents               = 35.0
	// PitchMinCycles is the standard window minimum in cycles of written pitch.
	PitchMinCycles = 16
)

// Skip reasons of the pitch measurement.
const (
	PitchSkipSilent     = "silent"
	PitchSkipSlide      = "slide"
	PitchSkipUnresolved = "unresolved"
	PitchSkipShort      = "short"
	PitchSkipUnstable   = "unstable"
	PitchSkipCrowded    = "crowded"
	PitchSkipShared     = "shared"
	PitchSkipNoSound    = "no_sound" // on the other two statements, for a note that failed sounds_written for want of sound
	PitchSkipPastEnd    = "past_end"
	PitchSkipUnsettled  = "unsettled"
)

const (
	pitchLowHz         = 25.0
	pitchHighHz        = 9000.0
	pitchSilentPeak    = 1e-4 // -80 dBFS
	pitchStartMs       = 15.0
	pitchEndMs         = 5.0
	pitchMaxMs         = 400.0
	pitchMaxCycles     = 20.0
	pitchMinMs         = 60.0
	pitchPadFactor     = 8
	pitchWrittenDropDB = -30.0 // sounds_written: a peak more than this far under the loudest does not count
	pitchSearchCents   = 100.0 // the nearest peak that is reported when none lies within the threshold
	pitchSeriesTop     = 16
	pitchSameNoteCents = 1.0   // two frequencies this close are the same note
	pitchCloseCents    = 150.0 // two notes this close in a short window cannot be told apart
	pitchResolveCycles = 4.0
	// pitchKeepDB drops peaks this far under the loudest partial; the loosest
	// statement looks 40 dB down.
	pitchKeepDB = -40.0
	// lobeWidths is how many window lengths (as 1/T in Hz) a peak must be the
	// largest within, on each side.
	pitchLobeWidths = 2.0

	// The kick: its window runs from 120 ms to 280 ms after the hit.
	kickStartMs = 120.0
	kickEndMs   = 280.0
	kickAloneMs = 300.0 // no other kick starts within this long after the hit
	kickSnareLo = 100.0 // no snare or tom starts from here ...
	kickSnareHi = 280.0 // ... to here after the hit
	kickLowHz   = 30.0
	kickHighHz  = 120.0
)

// Partial is one peak of a note's spectrum.
type Partial struct {
	Hz      float64 `json:"hz"`
	Ratio   float64 `json:"ratio"`    // to the written frequency of the note
	Name    string  `json:"name"`     // nearest note
	Cents   float64 `json:"cents"`    // from that note
	LevelDB float64 `json:"level_db"` // against the loudest partial
}

// PitchNote is the measurement of one note.
type PitchNote struct {
	Track     string
	Tick      int64
	Bar       int     // from 1
	Beat      float64 // from 1, rounded to 0.01
	Pitch     int     // MIDI note number
	Name      string
	WrittenHz float64
	// Skip is "" for a measured note, else one of the PitchSkip reasons: the
	// note is not judged for any statement. SkipLoudest and SkipHarmonic are the
	// reasons for pitch.loudest_is_written and pitch.harmonic_partials alone: they
	// repeat Skip, or are "shared" when the note's partials cannot be told apart
	// from those of other notes, or "silent" for a note with no sound on a track
	// that is not muted.
	Skip         string
	SkipLoudest  string
	SkipHarmonic string
	// NoSound is true when the window of a note on a track that is not muted
	// holds no sound: it fails pitch.sounds_written.
	NoSound bool
	// ShortWindow marks a note verified with fewer than 16 written cycles.
	ShortWindow bool
	// Period is set only for a note verified by waveform repetition and harmonics.
	Period *PitchPeriod
	// Chord records a direct fundamental tracked in three views of a chord.
	Chord *PitchChord
	// PianoResidualDB is the worst half-window error relative to the weakest key.
	PianoResidualDB *float64

	// What was measured (set when Skip is "").
	HasWritten         bool    // a peak stands near the written pitch
	OffsetCents        float64 // of that peak from the written pitch, or from OffsetName
	OffsetName         string  // the written note, or the octave of it that the peak is nearest
	WrittenVsLoudestDB float64 // level of that peak against the loudest partial
	Loudest            Partial
	Stray              *Partial // the loudest peak that belongs to no harmonic series (harmonic_partials fails)

	SoundsWritten    bool
	LoudestIsWritten bool
	HarmonicPartials bool
	// OwnLoudest is the loudest partial of the note's own harmonic series that
	// no other sounding or ringing note explains; nil when there is none.
	// WrittenVsOwnDB is the written peak's level against it.
	OwnLoudest     *Partial
	WrittenVsOwnDB float64
	// ExplainedByRinging is true when a peak within the partial floor lies on the
	// series of a ringing note and on that of no sounding note.
	ExplainedByRinging bool
}

// KickHit is one kick drum hit and where it settles.
type KickHit struct {
	Track string
	Tick  int64
	Bar   int     // from 1
	Beat  float64 // from 1, rounded to 0.01
	// Skip is "" for a measured hit, else crowded, silent or unsettled.
	Skip string
	Hz   float64 // of the loudest peak from 30 to 120 Hz
	// HzFirst and HzSecond are that frequency read in each half of the window.
	HzFirst, HzSecond float64
	Pitch             int // MIDI number of the nearest note
	Name              string
	Cents             float64 // from that note, to 0.1
}

// UnpitchedVoice is a track left out because of its voice.
type UnpitchedVoice struct {
	Track string `json:"track"`
	Voice string `json:"voice"`
}

// PitchReport is the result of the pitch measurement over a render.
type PitchReport struct {
	// Notes lists every note of the measured tracks, in track order then time.
	Notes []PitchNote
	// Tracks lists the tracks that were considered, in score order.
	Tracks []string
	// Unpitched echoes the tracks that were declared not to be notes.
	Unpitched []string
	// UnpitchedByVoice lists the tracks left out because their voice is percussion
	// or an effect (UnpitchedVoiceName).
	UnpitchedByVoice []UnpitchedVoice
	// Kicks lists every kick hit of the drum tracks, in track order then time.
	Kicks []KickHit
	// KickTracks lists the drum tracks that have a kick hit, in score order.
	KickTracks []string
}

// noteHz is the frequency of a MIDI note with A4 at 440 Hz, as the voices of
// the engine compute it (440 * 2^((note-69)/12)). The acid voice also has tune
// and fine settings; the measurement reads the written pitch.
func noteHz(note int) float64 { return 440 * detmath.Exp2(float64(note-69)/12) }

// centsBetween is the distance of a above b in cents.
func centsBetween(a, b float64) float64 { return 1200 * detmath.Log2(a/b) }

// round1 rounds to one decimal, as the verdicts compare it.
func round1(x float64) float64 {
	r := math.Round(x*10) / 10
	if r == 0 {
		return 0
	}
	return r
}

func round3(x float64) float64 {
	r := math.Round(x*1000) / 1000
	if r == 0 {
		return 0
	}
	return r
}

func round2(x float64) float64 {
	r := math.Round(x*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

// noteLabel spells a MIDI note with its octave, middle C being C4.
func noteLabel(note int) string {
	return fmt.Sprintf("%s%d", noteNames[((note%12)+12)%12], note/12-1)
}

// nearestMidi is the equal-tempered note nearest to hz and the cents from it.
func nearestMidi(hz float64) (int, float64) {
	midi := 69 + 12*detmath.Log2(hz/440)
	n := int(math.Round(midi))
	return n, round1(100 * (midi - float64(n)))
}

// NearestMidi is the equal-tempered note nearest to hz and the cents from it, to 0.1.
func NearestMidi(hz float64) (int, float64) { return nearestMidi(hz) }

// NoteLabel spells a MIDI note with its octave, middle C being C4.
func NoteLabel(note int) string { return noteLabel(note) }

// nearestNote names the note nearest to hz and the cents from it.
func nearestNote(hz float64) (string, float64) {
	n, cents := nearestMidi(hz)
	return noteLabel(n), cents
}

// specPeak is one local maximum of a spectrum.
type specPeak struct {
	hz, db float64 // db is the level in dB of the parabola's top
}

// spectrumPlans shares the transform tables between the workers.
type spectrumPlans struct {
	mu    sync.Mutex
	plans map[int]*fftPlan
}

func (s *spectrumPlans) plan(n int) *fftPlan {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plans == nil {
		s.plans = map[int]*fftPlan{}
	}
	p, ok := s.plans[n]
	if !ok {
		p = newPlan(n)
		s.plans[n] = p
	}
	return p
}

// spectrumPeaks returns the peaks of mono[from:to] between lowHz and highHz, in
// order of rising frequency. Peaks more than keepDB under the loudest (keepDB
// is a negative number; -Inf keeps all) are left out, and so is a peak that has
// a louder one within 2 divided by the window length, in Hz, on either side:
// the side lobes of the Hann window are not partials. scratch is scratch space
// of the size the call needs (grown as asked).
func spectrumPeaks(plans *spectrumPlans, mono []float32, from, to, rate int, lowHz, highHz, keepDB float64, scratch *pitchScratch) []specPeak {
	return spectrumPeaksFrom(plans, mono, stereo{}, from, to, rate, lowHz, highHz, keepDB, scratch)
}

// spectrumPeaksFrom can read a stereo stem as a mono view, avoiding a
// song-length copy for each measured track. The view uses the same float32
// addition and division as a materialized mono signal.
func spectrumPeaksFrom(plans *spectrumPlans, mono []float32, stem stereo, from, to, rate int, lowHz, highHz, keepDB float64, scratch *pitchScratch) []specPeak {
	w := to - from
	if w < 8 {
		return nil
	}
	n := 1
	for n < pitchPadFactor*w {
		n <<= 1
	}
	plan := plans.plan(n)
	re, im := scratch.buffers(n)
	denom := float64(w - 1)
	for i := 0; i < w; i++ {
		window := 0.5 - float64(0.5*detmath.Cos(2*math.Pi*float64(i)/denom))
		var sample float32
		if mono != nil {
			sample = mono[from+i]
		} else {
			sample = monoSample(stem, from+i)
		}
		re[i] = float64(sample) * window
	}
	plan.transform(re, im)
	kLo := int(math.Ceil(lowHz * float64(n) / float64(rate)))
	kHi := int(math.Floor(highHz * float64(n) / float64(rate)))
	kLo = max(kLo, 1)
	kHi = min(kHi, n/2-1)
	if kHi <= kLo {
		return nil
	}
	mag := scratch.magnitudes(kHi - kLo + 3)
	for k := kLo - 1; k <= kHi+1; k++ {
		// The explicit conversions keep a machine from fusing the products.
		mag[k-kLo+1] = math.Sqrt(float64(re[k]*re[k]) + float64(im[k]*im[k]))
	}
	binHz := float64(rate) / float64(n)
	peaks := scratch.peaks[:0]
	best := math.Inf(-1)
	for k := kLo; k <= kHi; k++ {
		m := mag[k-kLo+1]
		if !(m > mag[k-kLo] && m >= mag[k-kLo+2]) || m <= 0 {
			continue
		}
		a, b, c := detmath.Log(math.Max(mag[k-kLo], 1e-30)), detmath.Log(m), detmath.Log(math.Max(mag[k-kLo+2], 1e-30))
		offset, top := 0.0, b
		if d := a - 2*b + c; d < 0 {
			offset = 0.5 * (a - c) / d
			top = b - float64(0.25*float64((a-c)*offset))
		}
		hz := (float64(k) + offset) * binHz
		db := 20 * top / math.Ln10
		peaks = append(peaks, specPeak{hz: hz, db: db})
		best = math.Max(best, db)
	}
	scratch.peaks = peaks
	kept := peaks[:0]
	for _, p := range peaks {
		if p.db >= best+keepDB {
			kept = append(kept, p)
		}
	}
	// A peak must be the largest within 2/T Hz on each side (T is the window
	// length in seconds). The peaks are in order of rising frequency.
	lobe := pitchLobeWidths * float64(rate) / float64(w)
	out := scratch.result[:0]
	for i, p := range kept {
		largest := true
		for j := i - 1; j >= 0 && p.hz-kept[j].hz <= lobe; j-- {
			if kept[j].db > p.db {
				largest = false
				break
			}
		}
		for j := i + 1; largest && j < len(kept) && kept[j].hz-p.hz <= lobe; j++ {
			if kept[j].db > p.db {
				largest = false
			}
		}
		if largest {
			out = append(out, p)
		}
	}
	scratch.result = out
	return out
}

// pitchScratch holds one worker's buffers.
type pitchScratch struct {
	re, im, mag   []float64
	peaks, result []specPeak
}

func (s *pitchScratch) buffers(n int) (re, im []float64) {
	if cap(s.re) < n {
		s.re, s.im = make([]float64, n), make([]float64, n)
	}
	re, im = s.re[:n], s.im[:n]
	for i := range re {
		re[i], im[i] = 0, 0
	}
	return re, im
}

func (s *pitchScratch) magnitudes(n int) []float64 {
	if cap(s.mag) < n {
		s.mag = make([]float64, n)
	}
	return s.mag[:n]
}

// pitchVerdict is the judgement of one note's peaks.
type pitchVerdict struct {
	loudest            Partial
	hasWritten         bool
	offsetCents        float64
	offsetName         string // the note, or octave of it, that offsetCents is from
	writtenVsLoudestDB float64
	stray              *Partial
	sounds, loudestIs  bool
	harmonic           bool
	loudestShared      bool // neither reading decides the statement
	harmonicShared     bool
	own                *Partial
	writtenVsOwnDB     float64
	byRinging          bool
}

// onProperSeries reports whether hz lies within cents of n times g for a whole
// n from 1 to 16. The distance is taken to 0.1 cent first.
func onProperSeries(hz, g, cents float64) bool {
	for n := 1; n <= pitchSeriesTop; n++ {
		if math.Abs(round1(centsBetween(hz, float64(n)*g))) <= cents {
			return true
		}
	}
	return false
}

// onSeries reports whether hz lies on the series of a note at g: its proper
// series (n times g, n = 1 to 16) and 0.5, 1.5 and 2.5 times g, which a
// sub-oscillator one octave below adds (its fundamental and its second and
// third harmonics above it). The half harmonics above 2.5 are not on the series:
// with them a third to two thirds of all frequencies above four times the note
// would count.
func onSeries(hz, g, cents float64) bool {
	if onProperSeries(hz, g, cents) {
		return true
	}
	for _, m := range []float64{0.5, 1.5, 2.5} {
		if math.Abs(round1(centsBetween(hz, m*g))) <= cents {
			return true
		}
	}
	return false
}

func onAnySeries(hz float64, notes []float64, cents float64) bool {
	for _, g := range notes {
		if onSeries(hz, g, cents) {
			return true
		}
	}
	return false
}

// judge states the three pitch statements for a note with written frequency
// written, while the notes of sounding (the written one among them) sound and
// the notes of ringing die away. Every number is rounded to the place it is
// printed before it meets a threshold.
//
// pitch.loudest_is_written and pitch.harmonic_partials are each read twice: a
// strict reading, in which no other note explains anything it cannot be heard
// to play, and a lenient one, in which any other note of the track may explain a
// partial. A note passes a statement when the strict reading passes, fails it
// when the lenient reading fails, and is otherwise shared: its partials cannot
// be told apart from those of the other notes.
func judge(peaks []specPeak, written float64, sounding, ringing []float64, th PitchOptions) pitchVerdict {
	var v pitchVerdict
	if len(peaks) == 0 {
		return v
	}
	top := peaks[0]
	for _, p := range peaks {
		if p.db > top.db {
			top = p
		}
	}
	level := func(p specPeak) float64 { return round1(p.db - top.db) }
	partial := func(p specPeak) Partial {
		name, cents := nearestNote(p.hz)
		return Partial{Hz: round2(p.hz), Ratio: round3(p.hz / written), Name: name, Cents: cents, LevelDB: level(p)}
	}
	v.loudest = partial(top)

	// pitch.sounds_written
	type found struct {
		cents float64
		level float64
		k     int
	}
	pick := func(limit float64) (best found, ok bool) {
		for _, k := range []int{-1, 0, 1, 2} {
			target := written * detmath.Exp2(float64(k))
			for _, p := range peaks {
				if level(p) < pitchWrittenDropDB {
					continue
				}
				c := round1(centsBetween(p.hz, target))
				if math.Abs(c) > limit {
					continue
				}
				f := found{cents: c, level: level(p), k: k}
				// k = 0 beats any other octave; then the louder peak wins.
				if !ok || (f.k == 0) != (best.k == 0) && f.k == 0 || (f.k == 0) == (best.k == 0) && f.level > best.level {
					best, ok = f, true
				}
			}
		}
		return best, ok
	}
	// The other notes: those of the track that sound in the window or ended
	// within the tail, other than the written one (more than a cent away).
	type other struct {
		hz      float64
		ringing bool
	}
	var others []other
	var otherHz []float64
	for i, list := range [][]float64{sounding, ringing} {
		for _, g := range list {
			if math.Abs(centsBetween(g, written)) > pitchSameNoteCents {
				others = append(others, other{g, i == 1})
				otherHz = append(otherHz, g)
			}
		}
	}
	// onOctave lists the peaks within --cents of written * 2^k.
	nearOf := func(target float64) []specPeak {
		var out []specPeak
		for _, p := range peaks {
			if level(p) >= pitchWrittenDropDB && math.Abs(round1(centsBetween(p.hz, target))) <= th.Cents {
				out = append(out, p)
			}
		}
		return out
	}
	var writtenLevel float64 // the lenient reading: the loudest octave of the note, whoever owns it
	if best, ok := pick(th.Cents); ok {
		v.sounds = true
		v.hasWritten, v.offsetCents, v.writtenVsLoudestDB = true, best.cents, best.level
		v.offsetName, _ = nearestNote(written * detmath.Exp2(float64(best.k)))
		writtenLevel = best.level
		for _, k := range []int{-1, 0, 1, 2} {
			for _, p := range nearOf(written * detmath.Exp2(float64(k))) {
				writtenLevel = max(writtenLevel, level(p))
			}
		}
	} else if best, ok := pick(pitchSearchCents); ok {
		v.hasWritten, v.offsetCents, v.writtenVsLoudestDB = true, best.cents, best.level
		v.offsetName, _ = nearestNote(written * detmath.Exp2(float64(best.k)))
	}

	// pitch.loudest_is_written.
	if v.sounds {
		// Strict: the written peak (k = 0), or an octave of it that no other note
		// has on its series, against the loudest peak on the note's own series,
		// whoever else could own it.
		wStrict, haveStrict := 0.0, false
		for _, k := range []int{-1, 0, 1, 2} {
			for _, p := range nearOf(written * detmath.Exp2(float64(k))) {
				if k != 0 && onAnySeries(p.hz, otherHz, th.PartialCents) {
					continue
				}
				if !haveStrict || level(p) > wStrict {
					wStrict, haveStrict = level(p), true
				}
			}
		}
		oStrict, haveO := 0.0, false
		for _, p := range peaks {
			if onSeries(p.hz, written, th.PartialCents) && (!haveO || level(p) > oStrict) {
				oStrict, haveO = level(p), true
			}
		}
		strict := haveStrict && (!haveO || round1(wStrict-oStrict) >= th.FundamentalFloorDB)
		// Lenient: the loudest octave against the loudest peak on the note's
		// series that no other note has on its series; none passes.
		var own *specPeak
		for i := range peaks {
			p := peaks[i]
			if !onSeries(p.hz, written, th.PartialCents) || onAnySeries(p.hz, otherHz, th.PartialCents) {
				continue
			}
			if own == nil || level(p) > level(*own) {
				own = &peaks[i]
			}
		}
		lenient := true
		if own != nil {
			o := partial(*own)
			v.own = &o
			v.writtenVsOwnDB = round1(writtenLevel - o.LevelDB)
			lenient = v.writtenVsOwnDB >= th.FundamentalFloorDB
		}
		switch {
		case strict:
			v.loudestIs = true
		case lenient:
			v.loudestShared = true
		}
	}

	// pitch.harmonic_partials. A note Y is heard when a peak lies within --cents
	// of Y's own pitch (not its octaves), no more than 30 dB under the loudest
	// peak, and not on the note's proper series; L is that peak's level. Y owns a
	// partial on its series that is no more than |--fundamental-floor| dB over L.
	type heardNote struct {
		hz      float64
		l       float64
		ringing bool
	}
	var heard []heardNote
	for _, o := range others {
		l, ok := 0.0, false
		for _, p := range nearOf(o.hz) {
			if onProperSeries(p.hz, written, th.PartialCents) {
				continue
			}
			if !ok || level(p) > l {
				l, ok = level(p), true
			}
		}
		if ok {
			heard = append(heard, heardNote{o.hz, l, o.ringing})
		}
	}
	capDB := math.Abs(th.FundamentalFloorDB)
	strictOK, lenientOK := true, true
	var worst *specPeak
	for i := range peaks {
		p := peaks[i]
		if level(p) < th.PartialFloorDB || onSeries(p.hz, written, th.PartialCents) {
			continue
		}
		// Lenient: any other note may own it.
		if onAnySeries(p.hz, otherHz, th.PartialCents) {
			// Strict: only a heard note, and not more than the cap under it.
			bySounding, byRinging := false, false
			for _, h := range heard {
				if onSeries(p.hz, h.hz, th.PartialCents) && level(p) <= round1(h.l+capDB) {
					if h.ringing {
						byRinging = true
					} else {
						bySounding = true
					}
				}
			}
			switch {
			case bySounding:
			case byRinging:
				v.byRinging = true
			default:
				strictOK = false
			}
			continue
		}
		strictOK, lenientOK = false, false
		if worst == nil || p.db > worst.db {
			worst = &peaks[i]
		}
	}
	if !strictOK {
		v.byRinging = false
	}
	switch {
	case strictOK:
		v.harmonic = true
	case lenientOK:
		v.harmonicShared = true
	}
	if worst != nil {
		s := partial(*worst)
		v.stray = &s
	}
	return v
}

// unresolvedPair reports whether another sounding note lies within 150 cents
// of the written one and the window is too short to separate the two peaks:
// shorter than 4 periods of their difference frequency.
func unresolvedPair(written float64, sounding []float64, windowSeconds float64) bool {
	for _, f := range sounding {
		if f == written {
			continue
		}
		if math.Abs(centsBetween(f, written)) <= pitchCloseCents && windowSeconds < pitchResolveCycles/math.Abs(f-written) {
			return true
		}
	}
	return false
}

// pitchWindow is the window of a note of written frequency hz that sounds from
// sample s0 to s1: from 15 ms after it starts to the earlier of 5 ms before it
// ends and the longer of 400 ms and 15 ms plus 20 cycles after it starts, and
// at least 60 ms long.
func pitchWindow(s0, s1, rate int, hz float64) (w0, w1 int) {
	ms := func(m float64) int { return int(math.Round(m * float64(rate) / 1000)) }
	w0 = s0 + ms(pitchStartMs)
	longest := max(ms(pitchMaxMs), ms(pitchStartMs)+int(math.Round(pitchMaxCycles/hz*float64(rate))))
	w1 = min(s1-ms(pitchEndMs), s0+longest)
	if w1-w0 < ms(pitchMinMs) {
		w1 = w0 + ms(pitchMinMs)
	}
	return w0, w1
}

// pitchSpan is one note of one track as the measurement reads it.
type pitchSpan struct {
	velocity   uint8
	tick       int64
	s0, s1     int // samples from the render start: the gate sounds [s0, s1)
	pitch      int
	hz         float64
	slide      bool
	measurable bool
}

// pitchInput is what Analyze hands to measurePitch.
type pitchInput struct {
	opts     PitchOptions
	ids      []string
	kinds    []string // the voice of each track, as the score names it
	pitched  []bool
	drums    []bool
	keyOnly  []bool
	selected []bool
	muted    []bool // the score mutes the track: a silent note is expected
	stems    []stereo
	reader   *stemReader
	notes    *noteLog
	clock    *project.TempoMap
	meter    seq.MeterMap
	base     int64
	fromTick int64
	rangeEnd int64
	rate     int
	jobs     int
	sustain  []bool
}

// pitchJobs is the number of workers for a Jobs option.
func pitchJobs(jobs int) int {
	switch {
	case jobs == render.AutoJobs:
		return max(1, min(runtime.NumCPU(), 8))
	case jobs > 0:
		return jobs
	}
	return 1
}

func monoSample(stem stereo, i int) float32 { return (stem.L[i] + stem.R[i]) / 2 }

// validateMono checks the entire stem, including samples outside note windows.
func validateMono(id string, stem stereo) error {
	for i := range stem.L {
		x := monoSample(stem, i)
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("track %s: the render holds a sample that is not a number (at sample %d)", id, i)
		}
	}
	return nil
}

// runPool calls fn(i, scratch) for every i below count on up to workers goroutines.
func runPool(count, workers int, fn func(i int, scratch *pitchScratch)) {
	workers = min(workers, count)
	if workers <= 1 {
		var scratch pitchScratch
		for i := 0; i < count; i++ {
			fn(i, &scratch)
		}
		return
	}
	work := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var scratch pitchScratch
			for i := range work {
				fn(i, &scratch)
			}
		}()
	}
	for i := 0; i < count; i++ {
		work <- i
	}
	close(work)
	wg.Wait()
}

// measurePitch measures every note of every pitched track and every kick hit.
func measurePitch(in pitchInput) (*PitchReport, error) {
	out := &PitchReport{Notes: []PitchNote{}, Tracks: []string{}, Unpitched: append([]string{}, in.opts.Unpitched...), UnpitchedByVoice: []UnpitchedVoice{}, Kicks: []KickHit{}, KickTracks: []string{}}
	declared := map[string]bool{}
	for _, name := range in.opts.Unpitched {
		declared[name] = true
	}
	plans := &spectrumPlans{}
	if in.reader != nil {
		in.stems = make([]stereo, len(in.ids))
	}
	for ti, id := range in.ids {
		if ti >= len(in.stems) || !in.selected[ti] || in.keyOnly[ti] || declared[id] {
			continue
		}
		switch {
		case in.pitched[ti]:
			if ti < len(in.kinds) && UnpitchedVoiceName(in.kinds[ti]) {
				out.UnpitchedByVoice = append(out.UnpitchedByVoice, UnpitchedVoice{Track: id, Voice: in.kinds[ti]})
				continue
			}
			if in.reader != nil {
				s, err := in.reader.track(ti, id)
				if err != nil {
					return nil, err
				}
				in.stems[ti] = s
			}
			if err := measureNotes(in, ti, id, plans, out); err != nil {
				return nil, err
			}
		case ti < len(in.drums) && in.drums[ti]:
			if in.reader != nil {
				s, err := in.reader.track(ti, id)
				if err != nil {
					return nil, err
				}
				in.stems[ti] = s
			}
			if err := measureKicks(in, ti, id, plans, out); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// measureNotes measures the notes of one pitched track.
func measureNotes(in pitchInput, ti int, id string, plans *spectrumPlans, out *PitchReport) error {
	out.Tracks = append(out.Tracks, id)
	stem := in.stems[ti]
	if err := validateMono(id, stem); err != nil {
		return err
	}
	tail := int(math.Round(in.opts.TailMs * float64(in.rate) / 1000))
	spans := trackSpans(in, ti)
	firstNote := len(out.Notes)
	type job struct {
		index          int // of the note in out.Notes
		short          bool
		periodic       bool
		w0, w1         int
		sound, ringing []float64
	}
	muted := ti < len(in.muted) && in.muted[ti]
	var jobs []job
	for si, sp := range spans {
		if !sp.measurable {
			continue
		}
		bar, offset := in.meter.BarAt(sp.tick)
		note := PitchNote{Track: id, Tick: sp.tick, Bar: int(bar) + 1, Pitch: sp.pitch, Name: noteLabel(sp.pitch), WrittenHz: round2(sp.hz)}
		if bt := in.meter.BeatTicks(bar); bt > 0 {
			note.Beat = round2(1 + float64(offset)/float64(bt))
		}
		w0, w1 := pitchWindow(sp.s0, sp.s1, in.rate, sp.hz)
		// A short measurement cannot borrow a release to fill the 60 ms window.
		// Keep the usual trim for the repeat check. Its independent spectrum
		// uses more of the attack to separate peaks in the shortest notes.
		end := sp.s1 - int(math.Round(pitchEndMs*float64(in.rate)/1000))
		cycles := func(n int) float64 { return float64(n) * sp.hz / float64(in.rate) }
		if cycles(w1-w0) < PitchMinCycles && cycles(end-w0) >= PitchPeriodMinCycles {
			w1 = min(w1, end)
		}
		switch {
		case w0 < 0 || w0 >= stem.Len():
			note.Skip = PitchSkipPastEnd // the window lies outside the rendered signal
		default:
			w1 = min(w1, stem.Len())
			var peak float64
			for i := w0; i < w1; i++ {
				peak = math.Max(peak, math.Abs(float64(monoSample(stem, i))))
			}
			if peak < pitchSilentPeak {
				silentNote(&note, muted)
			}
		}
		var sound, ringing []float64
		if note.Skip == "" && !note.NoSound && sp.slide {
			note.Skip = PitchSkipSlide
		}
		short := cycles(w1-w0) < PitchMinCycles
		periodic := cycles(w1-w0) < PitchSoloMinCycles
		if note.Skip == "" && !note.NoSound && short {
			if cycles(w1-w0) < PitchPeriodMinCycles || w1 > end || periodic && (sp.s0 < 0 || w1 != end) {
				note.Skip = PitchSkipShort
			} else if periodic {
				w0 = sp.s0 + int(math.Round(pitchPeriodStartMs*float64(in.rate)/1000))
				w1 = sp.s1 - int(math.Round(pitchPeriodEndMs*float64(in.rate)/1000))
				if w1 > stem.Len() {
					note.Skip = PitchSkipShort
				}
			}
		}
		if note.Skip == "" && !note.NoSound {
			// The sounding notes: the notes of the track whose span meets the
			// window, and the note itself. The ringing notes: those that ended at
			// or before the window opens and after the tail before it.
			for oi, o := range spans {
				switch {
				case oi == si:
					sound = append(sound, o.hz)
				case o.s0 < w1 && o.s1 > w0:
					sound = append(sound, o.hz)
				case o.s1 <= w0 && o.s1 > w0-tail:
					ringing = append(ringing, o.hz)
				}
			}
			if short && len(sound) != 1 {
				note.Skip = PitchSkipShort
			} else if unresolvedPair(sp.hz, sound, float64(w1-w0)/float64(in.rate)) {
				note.Skip = PitchSkipUnresolved
			}
		}
		if note.NoSound {
			note.SkipLoudest, note.SkipHarmonic = PitchSkipNoSound, PitchSkipNoSound
		} else if note.Skip != "" {
			note.SkipLoudest, note.SkipHarmonic = note.Skip, note.Skip
		}
		out.Notes = append(out.Notes, note)
		if note.Skip == "" && !note.NoSound {
			jobs = append(jobs, job{index: len(out.Notes) - 1, short: short, periodic: periodic, w0: w0, w1: w1, sound: sound, ringing: ringing})
		}
	}
	runPool(len(jobs), pitchJobs(in.jobs), func(i int, scratch *pitchScratch) {
		j := jobs[i]
		spectrum := func(from, to int) []specPeak {
			return spectrumPeaksFrom(plans, nil, stem, from, to, in.rate, pitchLowHz, pitchHighHz, pitchKeepDB, scratch)
		}
		note := &out.Notes[j.index]
		if j.periodic {
			judgePeriodicPitch(note, in.stems[ti], in.rate, j.w0, j.w1, spectrum(j.w0, j.w1), j.sound, j.ringing, in.opts, muted)
			return
		}
		if j.short {
			judgeShortPitch(note, j.w0, j.w1, spectrum, j.sound, j.ringing, in.opts, muted)
			return
		}
		judgeInto(note, spectrum(j.w0, j.w1), j.sound, j.ringing, in.opts, muted)
	})
	measureChords(in, ti, plans, spans, out.Notes[firstNote:])
	return nil
}

// judgeInto records a verdict on a measured note.
func judgeInto(note *PitchNote, peaks []specPeak, sounding, ringing []float64, th PitchOptions, muted bool) {
	if len(peaks) == 0 {
		silentNote(note, muted)
		if note.NoSound {
			note.SkipLoudest, note.SkipHarmonic = PitchSkipNoSound, PitchSkipNoSound
		} else {
			note.SkipLoudest, note.SkipHarmonic = note.Skip, note.Skip
		}
		return
	}
	v := judge(peaks, noteHz(note.Pitch), sounding, ringing, th)
	note.HasWritten, note.OffsetCents, note.OffsetName, note.WrittenVsLoudestDB = v.hasWritten, v.offsetCents, v.offsetName, v.writtenVsLoudestDB
	note.Loudest, note.Stray = v.loudest, v.stray
	note.SoundsWritten, note.LoudestIsWritten, note.HarmonicPartials = v.sounds, v.loudestIs, v.harmonic
	note.OwnLoudest, note.WrittenVsOwnDB, note.ExplainedByRinging = v.own, v.writtenVsOwnDB, v.byRinging
	if v.loudestShared {
		note.SkipLoudest = PitchSkipShared
	}
	if v.harmonicShared {
		note.SkipHarmonic = PitchSkipShared
	}
}

// silentNote records a note with no sound in its window: a skip on a muted
// track, where it is expected, and a failure of pitch.sounds_written anywhere
// else.
func silentNote(note *PitchNote, muted bool) {
	if muted {
		note.Skip = PitchSkipSilent
		return
	}
	note.NoSound = true
}

// trackSpans lists the notes of track ti, one per pitch, in order of start. A
// note sounds from its start to the end of its gate: the release the renderer
// reported, even when a later note of the track started before it.
func trackSpans(in pitchInput, ti int) []pitchSpan {
	var spans []pitchSpan
	for _, n := range in.notes.notes {
		if n.track != ti {
			continue
		}
		end := n.gateEndTick(in.sustain, in.rangeEnd)
		s0 := int(in.clock.SampleAtTick(n.tick) - in.base)
		s1 := int(in.clock.SampleAtTick(end) - in.base)
		for _, pitch := range n.notes[:n.count] {
			spans = append(spans, pitchSpan{tick: n.tick, velocity: n.velocity, s0: s0, s1: s1, pitch: int(pitch), hz: noteHz(int(pitch)), slide: n.slide, measurable: n.tick >= in.fromTick})
		}
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].s0 < spans[j].s0 })
	return spans
}

// kickLane reports whether a drum lane is the kick: the lane that cicada midi
// writes as General MIDI note 35 or 36.
func kickLane(lane uint8) bool {
	if lane >= uint8(drum.LaneCount) {
		return false
	}
	note := drum.MIDINotes[lane]
	return note == 35 || note == 36
}

// snareOrTomLane reports whether a drum lane is a snare or a tom.
func snareOrTomLane(lane uint8) bool {
	if lane >= uint8(drum.LaneCount) {
		return false
	}
	switch drum.Lane(lane) {
	case drum.SD, drum.LT, drum.MT, drum.HT:
		return true
	}
	return false
}

// measureKicks measures where each kick hit of one drum track settles.
func measureKicks(in pitchInput, ti int, id string, plans *spectrumPlans, out *PitchReport) error {
	type hit struct {
		tick   int64
		sample int
		lane   uint8
	}
	var hits []hit
	for _, n := range in.notes.notes {
		if n.track != ti || n.count == 0 {
			continue
		}
		hits = append(hits, hit{tick: n.tick, sample: int(in.clock.SampleAtTick(n.tick) - in.base), lane: n.notes[0]})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].sample < hits[j].sample })
	ms := func(m float64) int { return int(math.Round(m * float64(in.rate) / 1000)) }
	var kicks []int // indexes into hits
	for i, h := range hits {
		if kickLane(h.lane) && h.tick >= in.fromTick {
			kicks = append(kicks, i)
		}
	}
	if len(kicks) == 0 {
		return nil
	}
	out.KickTracks = append(out.KickTracks, id)
	stem := in.stems[ti]
	if err := validateMono(id, stem); err != nil {
		return err
	}
	type job struct{ index, w0, w1 int }
	var jobs []job
	for _, i := range kicks {
		h := hits[i]
		bar, offset := in.meter.BarAt(h.tick)
		kick := KickHit{Track: id, Tick: h.tick, Bar: int(bar) + 1}
		if bt := in.meter.BeatTicks(bar); bt > 0 {
			kick.Beat = round2(1 + float64(offset)/float64(bt))
		}
		for j := i + 1; j < len(hits); j++ {
			d := hits[j].sample - h.sample
			if d > ms(kickAloneMs) {
				break
			}
			if kickLane(hits[j].lane) && d > 0 && d <= ms(kickAloneMs) || snareOrTomLane(hits[j].lane) && d >= ms(kickSnareLo) && d <= ms(kickSnareHi) {
				kick.Skip = PitchSkipCrowded
				break
			}
		}
		w0, w1 := h.sample+ms(kickStartMs), h.sample+ms(kickEndMs)
		if kick.Skip == "" {
			if w0 < 0 || w0 >= stem.Len() {
				kick.Skip = PitchSkipSilent
			} else {
				w1 = min(w1, stem.Len())
				var peak float64
				for i := w0; i < w1; i++ {
					peak = math.Max(peak, math.Abs(float64(monoSample(stem, i))))
				}
				if peak < pitchSilentPeak {
					kick.Skip = PitchSkipSilent
				}
			}
		}
		out.Kicks = append(out.Kicks, kick)
		if kick.Skip == "" {
			jobs = append(jobs, job{index: len(out.Kicks) - 1, w0: w0, w1: w1})
		}
	}
	runPool(len(jobs), pitchJobs(in.jobs), func(i int, scratch *pitchScratch) {
		j := jobs[i]
		peaks := spectrumPeaksFrom(plans, nil, stem, j.w0, j.w1, in.rate, kickLowHz, kickHighHz, math.Inf(-1), scratch)
		kick := &out.Kicks[j.index]
		if len(peaks) == 0 {
			kick.Skip = PitchSkipSilent
			return
		}
		top := peaks[0]
		for _, p := range peaks {
			if p.db > top.db {
				top = p
			}
		}
		kick.Hz = round2(top.hz)
		kick.Pitch, kick.Cents = nearestMidi(top.hz)
		kick.Name = noteLabel(kick.Pitch)
		// The kick must have settled: the two halves of the window must name the
		// same pitch. A sweep that is still moving has no one pitch to name.
		mid := (j.w0 + j.w1) / 2
		var halves [2]float64
		for h, span := range [2][2]int{{j.w0, mid}, {mid, j.w1}} {
			hp := spectrumPeaksFrom(plans, nil, stem, span[0], span[1], in.rate, kickLowHz, kickHighHz, math.Inf(-1), scratch)
			if len(hp) == 0 {
				kick.Skip = PitchSkipUnsettled
				return
			}
			best := hp[0]
			for _, p := range hp {
				if p.db > best.db {
					best = p
				}
			}
			halves[h] = best.hz
		}
		kick.HzFirst, kick.HzSecond = round2(halves[0]), round2(halves[1])
		if math.Abs(round1(centsBetween(halves[0], halves[1]))) > in.opts.KickCents {
			kick.Skip = PitchSkipUnsettled
		}
	})
	return nil
}
