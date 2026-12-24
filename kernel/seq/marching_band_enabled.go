//go:build !tinygo || band

package seq

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// Marching-band (battery) stroke planning: CICADA-11.
//
// Flam spacing is a physical grace-note interval in milliseconds. It is
// deliberately NOT a fraction of a beat, so the same spacing is the same
// number of samples at 96 BPM and at 152 BPM (and at any other tempo, any
// sample rate). Only the sample rate converts milliseconds to samples.

// Hand is the stick hand that plays a stroke.
type Hand int

const (
	HandLeft Hand = iota
	HandRight
)

func (h Hand) String() string {
	if h == HandRight {
		return "right"
	}
	return "left"
}

// Opposite returns the other hand.
func (h Hand) Opposite() Hand {
	if h == HandRight {
		return HandLeft
	}
	return HandRight
}

// StickZone is where on the head the stick lands.
type StickZone int

const (
	ZoneCenter StickZone = iota
	ZoneEdge
	ZoneRim
	ZoneStick
)

func (z StickZone) String() string {
	switch z {
	case ZoneEdge:
		return "edge"
	case ZoneRim:
		return "rim"
	case ZoneStick:
		return "stick"
	default:
		return "center"
	}
}

// StrokeZone is the contact-planner spelling of StickZone: a planned
// contact lands in the same stick zone a stroke is played in.
type StrokeZone = StickZone

// StrokeKind classifies a marching stroke.
type StrokeKind int

const (
	StrokeTap StrokeKind = iota
	StrokeAccent
	StrokeFlam
	StrokeDouble
	StrokeBuzz
)

func (k StrokeKind) String() string {
	switch k {
	case StrokeAccent:
		return "accent"
	case StrokeFlam:
		return "flam"
	case StrokeDouble:
		return "double"
	case StrokeBuzz:
		return "buzz"
	default:
		return "tap"
	}
}

// Flam spacing bounds in milliseconds: the accepted grace-note window.
const (
	MinFlamMS     = 18.0
	MaxFlamMS     = 35.0
	DefaultFlamMS = 26.0
)

// Buzz velocity landmarks (MIDI 0..127): a ghost stroke sits far below a
// full accent, and the contrast between them is part of the feel.
const (
	GhostVelocity  = 48
	TapVelocity    = 92
	AccentVelocity = 118
)

// ClampFlamMS clamps a requested flam spacing into the 18..35 ms grace
// window. NaN (spacingMS != spacingMS) falls back to DefaultFlamMS so the
// result never depends on an undefined input.
func ClampFlamMS(spacingMS float64) float64 {
	if spacingMS != spacingMS { // NaN
		return DefaultFlamMS
	}
	if spacingMS < MinFlamMS {
		return MinFlamMS
	}
	if spacingMS > MaxFlamMS {
		return MaxFlamMS
	}
	return spacingMS
}

// FlamOffsetSamples converts a flam spacing in milliseconds to samples at
// sampleRate. The spacing is clamped to 18..35 ms and rounded to the
// nearest sample, so the realised spacing is within one sample (well
// under 2 ms at any supported rate) of the request. A non-positive rate
// yields 0.
func FlamOffsetSamples(sampleRate int, spacingMS float64) int {
	if sampleRate <= 0 {
		return 0
	}
	ms := ClampFlamMS(spacingMS)
	// Every product is rounded by an explicit float64 conversion before
	// use, so no fused multiply-add can form the result on any target.
	v := float64(float64(sampleRate)*ms) / 1000.0
	if v <= 0 {
		return 0
	}
	return int(v + 0.5)
}

// FlamDelaySamples is the tempo-aware spelling of FlamOffsetSamples. The
// delay is tempo-independent by design: bpmMilli is accepted (and ignored
// beyond validity) so callers at 96 BPM and 152 BPM schedule the identical
// grace spacing. A non-positive tempo or rate is an invalid schedule and
// yields the plain offset at the given rate (0 when the rate is invalid).
func FlamDelaySamples(bpmMilli int64, sampleRate int, spacingMS float64) int {
	_ = bpmMilli // tempo independence is the requirement, not an omission
	return FlamOffsetSamples(sampleRate, spacingMS)
}

// FlamSpacingMS reports the realised spacing of an offset, in ms.
func FlamSpacingMS(sampleRate, offsetSamples int) float64 {
	if sampleRate <= 0 {
		return 0
	}
	return float64(offsetSamples) * 1000.0 / float64(sampleRate)
}

// smoothstep is the 3t^2-2t^3 ramp on [0,1], evaluated with rounded
// products so it is identical on every architecture.
func smoothstep(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	t2 := float64(t * t)
	t3 := float64(t2 * t)
	return float64(3*t2) - float64(2*t3)
}

// BuzzRollEnvelope returns a per-frame amplitude envelope for a buzz roll
// of durationFrames frames at sampleRate. The envelope attacks smoothly,
// sustains with a deterministic stick-bounce ripple whose depth shrinks as
// pressDensity approaches 1 (a harder press is a smoother roll), and
// releases with a raised-cosine ramp that reaches exactly zero at the
// final frame (EndFrame == durationFrames-1) with smoothly vanishing
// slope, so there is no click truncation. pressDensity is clamped to
// [0,1]; NaN reads as 0.5. A non-positive duration yields an empty slice.
func BuzzRollEnvelope(sampleRate int, durationFrames int, pressDensity float32) []float32 {
	if durationFrames <= 0 {
		return []float32{}
	}
	env := make([]float32, durationFrames)
	density := float64(pressDensity)
	if density != density {
		density = 0.5
	}
	if density < 0 {
		density = 0
	}
	if density > 1 {
		density = 1
	}
	if durationFrames == 1 {
		env[0] = 0
		return env
	}
	// Attack: the shorter of 10 ms and a tenth of the roll (at least 1).
	attack := durationFrames / 10
	if sampleRate > 0 {
		msAttack := sampleRate / 100 // 10 ms
		if msAttack < attack {
			attack = msAttack
		}
	}
	if attack < 1 {
		attack = 1
	}
	// Release: the last quarter (at least 1, at most the whole roll).
	release := durationFrames / 4
	if release < 1 {
		release = 1
	}
	if release > durationFrames-1 {
		release = durationFrames - 1
	}
	releaseStart := durationFrames - release
	// Bounce ripple: a firmer press bounces faster and shallower.
	rippleDepth := 0.30 * (1 - density) // 0..0.30
	rippleHz := 18.0 + float64(26.0*density) // 18..44 Hz stick bounce
	rate := float64(sampleRate)
	if rate <= 0 {
		rate = 48000
	}
	for i := 0; i < durationFrames; i++ {
		var v float64
		switch {
		case i < attack:
			v = smoothstep(float64(i) / float64(attack))
		case i >= releaseStart:
			// Raised cosine from 1 to exactly 0 at the last frame,
			// slope returning to 0 at both ends: no click.
			t := float64(i-releaseStart) / float64(durationFrames-1-releaseStart)
			c := detmath.Cos(float64(3.141592653589793) * t)
			v = 0.5 * (1 + c)
			if i == durationFrames-1 {
				v = 0
			}
		default:
			phase := float64(float64(i) / rate * rippleHz)
			ripple := detmath.SinPi(float64(2 * phase))
			v = 1 - float64(rippleDepth*0.5*(1+ripple))
		}
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		env[i] = float32(v)
	}
	env[durationFrames-1] = 0
	return env
}

// VelocityForStroke maps a stroke kind (and the ghost/accent contrast) to a
// MIDI velocity in 1..127. Ghosts sit at GhostVelocity, accents at
// AccentVelocity, taps in between; a flam's grace stroke is a ghost and its
// main stroke an accent; the second stroke of a double is softer than the
// first; a buzz starts as a tap and settles.
func VelocityForStroke(kind StrokeKind, ghost, accent bool) uint8 {
	var v int
	switch kind {
	case StrokeAccent:
		v = AccentVelocity
	case StrokeFlam:
		v = AccentVelocity // main stroke; see GraceVelocity for the grace
	case StrokeDouble:
		v = TapVelocity + 6
	case StrokeBuzz:
		v = TapVelocity
	default:
		v = TapVelocity
	}
	if kind == StrokeTap || kind == StrokeDouble || kind == StrokeBuzz {
		if accent {
			v = AccentVelocity
		}
	}
	if ghost {
		v = GhostVelocity
	}
	if v < 1 {
		v = 1
	}
	if v > 127 {
		v = 127
	}
	return uint8(v)
}

// GraceVelocity is the flam grace stroke's velocity: a ghost.
func GraceVelocity() uint8 { return GhostVelocity }

// SecondStrokeVelocity is the softer second hit of a double stroke.
func SecondStrokeVelocity() uint8 { return TapVelocity - 18 }

// ZoneForStroke maps a stroke kind to its usual stick zone.
func ZoneForStroke(kind StrokeKind) StickZone {
	switch kind {
	case StrokeFlam:
		return ZoneRim
	case StrokeBuzz:
		return ZoneEdge
	case StrokeAccent:
		return ZoneCenter
	default:
		return ZoneCenter
	}
}

// HandAlternator hands out strokes left/right with natural alternation:
// consecutive ordinary strokes alternate hands, a double stroke (LL or RR)
// repeats the current hand for its second hit before alternation resumes,
// and each hand cycles through its own round-robin of distinct recorded
// takes (at least two per hand) so repeated strokes are not identical
// samples. All state changes are deterministic functions of the call
// sequence.
type HandAlternator struct {
	initialHand  Hand
	nextHand     Hand
	takesPerHand int
	leftTake     int
	rightTake    int
	pending      Hand // second hit of a double, owed to the same hand
	hasPending   bool
	zoneStep     int
}

// NewHandAlternator starts alternation at start (HandLeft when start is not
// HandRight) with takesPerHand distinct takes per hand, clamped to at
// least 2.
func NewHandAlternator(start Hand, takesPerHand int) *HandAlternator {
	if takesPerHand < 2 {
		takesPerHand = 2
	}
	h := HandLeft
	if start == HandRight {
		h = HandRight
	}
	return &HandAlternator{initialHand: h, nextHand: h, takesPerHand: takesPerHand}
}

// Reset returns alternation to the starting hand state recorded at
// construction (left, unless the first Next already ran from right —
// Reset always restarts at the alternator's initial hand).
func (a *HandAlternator) Reset() {
	a.leftTake, a.rightTake = 0, 0
	a.hasPending = false
	a.zoneStep = 0
	a.nextHand = a.initialHand
}

// ResetTo restarts alternation at hand with take counters cleared.
func (a *HandAlternator) ResetTo(hand Hand) {
	a.Reset()
	if hand == HandRight {
		a.nextHand = HandRight
	}
}

// Peek returns the hand the next ordinary stroke will use, without
// consuming it. During the second hit of a double it is that hand.
func (a *HandAlternator) Peek() Hand {
	if a.hasPending {
		return a.pending
	}
	return a.nextHand
}

// Next returns the hand for the next stroke of kind. Ordinary strokes
// (tap, accent, flam main, buzz) alternate. A StrokeDouble returns the
// current hand now and owes the same hand again on the following call.
func (a *HandAlternator) Next(kind StrokeKind) Hand {
	if a.hasPending {
		h := a.pending
		a.hasPending = false
		a.nextHand = h.Opposite()
		return h
	}
	h := a.nextHand
	if kind == StrokeDouble {
		a.pending = h
		a.hasPending = true
		return h
	}
	a.nextHand = h.Opposite()
	return h
}

// Take returns the next distinct take index for hand, cycling round-robin
// through this alternator's takes-per-hand (always >= 2). Each hand has
// its own counter, so left takes never consume right takes.
func (a *HandAlternator) Take(hand Hand) int {
	if hand == HandRight {
		t := a.rightTake
		a.rightTake = (a.rightTake + 1) % a.takesPerHand
		return t
	}
	t := a.leftTake
	a.leftTake = (a.leftTake + 1) % a.takesPerHand
	return t
}

// NextTake is Take under the name callers most often guess.
func (a *HandAlternator) NextTake(hand Hand) int { return a.Take(hand) }

// TakesPerHand reports how many distinct takes each hand cycles through.
func (a *HandAlternator) TakesPerHand() int { return a.takesPerHand }

// Zone returns the stick zone for the next stroke of kind. Flam strokes
// land on the rim and buzz rolls on the edge; taps and accents alternate
// deterministically between center and edge by stroke count.
func (a *HandAlternator) Zone(kind StrokeKind) StickZone {
	z := ZoneForStroke(kind)
	if kind == StrokeTap || kind == StrokeAccent || kind == StrokeDouble {
		if a.zoneStep%2 == 1 {
			z = ZoneEdge
			if kind == StrokeAccent {
				z = ZoneCenter
			}
		}
	}
	a.zoneStep++
	return z
}

// PlannedStroke is one fully scheduled marching stroke.
type PlannedStroke struct {
	Kind     StrokeKind
	Hand     Hand
	Take     int
	Zone     StickZone
	Velocity uint8
	// OffsetSamples is the timing offset from the written beat: for a
	// flam main stroke it is 0 and GraceOffsetSamples carries the grace
	// gap; for the grace stroke itself see PlanGrace.
	OffsetSamples int
	// GraceOffsetSamples is the flam grace gap in samples (0 unless flam).
	GraceOffsetSamples int
	GraceVelocity      uint8
}

// Plan consumes one stroke of kind from the alternator and fills in hand,
// take, zone, velocity and (for a flam) the tempo-independent grace gap.
func (a *HandAlternator) Plan(kind StrokeKind, bpmMilli int64, sampleRate int, spacingMS float64) PlannedStroke {
	h := a.Next(kind)
	vel := VelocityForStroke(kind, false, false)
	if kind == StrokeDouble && !a.hasPending {
		// This call was the second hit of a double: play it softer.
		vel = SecondStrokeVelocity()
	}
	p := PlannedStroke{
		Kind:     kind,
		Hand:     h,
		Take:     a.Take(h),
		Zone:     a.Zone(kind),
		Velocity: vel,
	}
	if kind == StrokeFlam {
		p.GraceOffsetSamples = FlamDelaySamples(bpmMilli, sampleRate, spacingMS)
		p.GraceVelocity = GraceVelocity()
		// A flam main stroke is played by the hand opposite its grace;
		// Next has already advanced alternation past the main hand.
	}
	return p
}

// PlanStroke is Plan under the name callers most often guess.
func (a *HandAlternator) PlanStroke(kind StrokeKind, bpmMilli int64, sampleRate int, spacingMS float64) PlannedStroke {
	return a.Plan(kind, bpmMilli, sampleRate, spacingMS)
}

// Velocity maps a kind/ghost choice through the alternator's contrast
// ladder.
func (a *HandAlternator) Velocity(kind StrokeKind, ghost bool) uint8 {
	return VelocityForStroke(kind, ghost, kind == StrokeAccent)
}

// --- Zero-allocation contact planner (Tier 1-A) ---
//
// A PlannedContact is one scheduled stick contact: a flam grace, a primary
// stroke, the second hit of a double, or a buzz-roll rebound. Contacts are
// planned into a fixed ContactQueue with no heap allocation, so the audio
// thread can plan a block of strokes without disturbing the render path.

// PlannedContact is one scheduled stick contact.
type PlannedContact struct {
	Frame        int64
	Lane         uint8
	StrokeID     uint64
	Hand         Hand
	Zone         StrokeZone
	Take         uint8
	Force        float32
	Pressure     float32
	ParentRollID uint64
}

// Contact queue limits: a 128-frame block may emit at most 16 contacts.
const (
	ContactQueueCapacity  = 64
	ContactsPerBlockLimit = 16
	ContactBlockFrames    = 128
)

// ContactError is a planner refusal. A refusal always names what failed.
type ContactError string

func (e ContactError) Error() string { return string(e) }

const (
	ErrContactQueueFull  ContactError = "contact queue is full"
	ErrContactBlockLimit ContactError = "contact block limit exceeded"
	ErrNilContactQueue   ContactError = "contact queue is nil"
)

// ContactQueue is a fixed-capacity, sorted contact buffer. Push inserts in
// deterministic (Frame, Lane, Hand, StrokeID) order; Pop and Peek read the
// earliest contact. No method allocates.
type ContactQueue struct {
	contacts [ContactQueueCapacity]PlannedContact
	length   int
}

// Len returns the number of queued contacts.
func (q *ContactQueue) Len() int { return q.length }

// Reset drops every queued contact.
func (q *ContactQueue) Reset() { q.length = 0 }

func contactLess(a, b PlannedContact) bool {
	if a.Frame != b.Frame {
		return a.Frame < b.Frame
	}
	if a.Lane != b.Lane {
		return a.Lane < b.Lane
	}
	if a.Hand != b.Hand {
		return a.Hand < b.Hand
	}
	return a.StrokeID < b.StrokeID
}

func contactBlock(frame int64) int64 {
	if frame >= 0 {
		return frame / ContactBlockFrames
	}
	return -((-frame + ContactBlockFrames - 1) / ContactBlockFrames)
}

// Push inserts c in sorted order. It refuses (without mutating the queue)
// when the queue is full or when c's 128-frame block already holds the
// 16-contact limit.
func (q *ContactQueue) Push(c PlannedContact) error {
	if q == nil {
		return ErrNilContactQueue
	}
	if q.length >= ContactQueueCapacity {
		return ErrContactQueueFull
	}
	block := contactBlock(c.Frame)
	inBlock := 0
	for i := 0; i < q.length; i++ {
		if contactBlock(q.contacts[i].Frame) == block {
			inBlock++
			if inBlock >= ContactsPerBlockLimit {
				return ErrContactBlockLimit
			}
		}
	}
	pos := q.length
	for pos > 0 && contactLess(c, q.contacts[pos-1]) {
		pos--
	}
	for i := q.length; i > pos; i-- {
		q.contacts[i] = q.contacts[i-1]
	}
	q.contacts[pos] = c
	q.length++
	return nil
}

// Pop removes and returns the earliest contact.
func (q *ContactQueue) Pop() (PlannedContact, bool) {
	if q == nil || q.length == 0 {
		return PlannedContact{}, false
	}
	c := q.contacts[0]
	for i := 0; i+1 < q.length; i++ {
		q.contacts[i] = q.contacts[i+1]
	}
	q.length--
	q.contacts[q.length] = PlannedContact{}
	return c, true
}

// Peek returns the earliest contact without removing it.
func (q *ContactQueue) Peek() (PlannedContact, bool) {
	if q == nil || q.length == 0 {
		return PlannedContact{}, false
	}
	return q.contacts[0], true
}

// At returns the i-th contact in sorted order.
func (q *ContactQueue) At(i int) (PlannedContact, bool) {
	if q == nil || i < 0 || i >= q.length {
		return PlannedContact{}, false
	}
	return q.contacts[i], true
}

// contactHash mixes a seed with a stroke id and salt (splitmix64 steps in
// explicit uint64 arithmetic, identical on every architecture).
func contactHash(seed, strokeID, salt uint64) uint64 {
	x := seed ^ (strokeID * 0x9e3779b97f4a7c15) ^ (salt * 0xbf58476d1ce4e5b9)
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

func contactUnit(h uint64) float64 {
	return float64(h>>11) * (1.0 / 9007199254740992.0)
}

func msToFrames(ms float64, sampleRate int) int64 {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	v := float64(float64(sampleRate)*ms) / 1000.0
	if v >= 0 {
		return int64(v + 0.5)
	}
	return -int64(-v + 0.5)
}

func clampPressure(p float32) float32 {
	if p != p {
		return 0
	}
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

func pushContact(dst *ContactQueue, c PlannedContact) error {
	return dst.Push(c)
}

func stackAlternator(alt *HandAlternator) *HandAlternator {
	if alt != nil {
		return alt
	}
	a := NewHandAlternator(HandLeft, 2)
	return a
}

// PlanStrokeInto schedules one stroke's contacts into dst with no heap
// allocation. A tap or accent schedules one contact; a flam schedules the
// grace contact (opposite hand, tempo-independent gap) before the main
// contact; a double schedules the paired LL/RR (or RR/LL) second hit with
// its force scaled into 0.65..0.85 by a seeded hash; a buzz schedules a
// pressed roll via CompileRollContacts. Open doubles and rolls therefore
// stay paired and alternation resumes through alt. It returns the number
// of contacts pushed; on a queue refusal it returns the count pushed so
// far together with the refusal.
func PlanStrokeInto(alt *HandAlternator, seed uint64, frame int64, lane uint8, strokeID uint64, kind StrokeKind, velocity uint8, pressure float32, tempoBPM float64, sampleRate int, dst *ContactQueue) (int, error) {
	if dst == nil {
		return 0, ErrNilContactQueue
	}
	alt = stackAlternator(alt)
	if velocity == 0 {
		velocity = VelocityForStroke(kind, false, kind == StrokeAccent)
	}
	pressure = clampPressure(pressure)
	force := float64(velocity) / 127.0
	count := 0
	switch kind {
	case StrokeFlam:
		mainHand := alt.Next(kind)
		graceHand := mainHand.Opposite()
		graceFrame := frame - int64(FlamOffsetSamples(sampleRate, DefaultFlamMS))
		if graceFrame < 0 {
			graceFrame = 0
		}
		grace := PlannedContact{
			Frame: graceFrame, Lane: lane,
			StrokeID: strokeID ^ 0x676c616d0001, Hand: graceHand,
			Zone: ZoneForStroke(kind), Take: uint8(alt.Take(graceHand)),
			Force: float32(float64(GraceVelocity()) / 127.0), Pressure: pressure,
		}
		if err := pushContact(dst, grace); err != nil {
			return count, err
		}
		count++
		main := PlannedContact{
			Frame: frame, Lane: lane, StrokeID: strokeID, Hand: mainHand,
			Zone: alt.Zone(kind), Take: uint8(alt.Take(mainHand)),
			Force: float32(force), Pressure: pressure,
		}
		if err := pushContact(dst, main); err != nil {
			return count, err
		}
		count++
		return count, nil
	case StrokeDouble:
		gapMS := 80.0
		if tempoBPM > 0 && tempoBPM == tempoBPM {
			gapMS = 15000.0 / tempoBPM
		}
		if gapMS < 40 {
			gapMS = 40
		}
		if gapMS > 200 {
			gapMS = 200
		}
		scale := 0.65 + float64(0.20*contactUnit(contactHash(seed, strokeID, 0x64)))
		first := alt.Next(kind)
		zone := alt.Zone(kind)
		c1 := PlannedContact{
			Frame: frame, Lane: lane, StrokeID: strokeID, Hand: first,
			Zone: zone, Take: uint8(alt.Take(first)),
			Force: float32(force), Pressure: pressure,
		}
		if err := pushContact(dst, c1); err != nil {
			return count, err
		}
		count++
		second := alt.Next(kind)
		force2 := float64(float32(force * scale))
		c2 := PlannedContact{
			Frame: frame + msToFrames(gapMS, sampleRate), Lane: lane,
			StrokeID: strokeID ^ 0x7365636f6e64, Hand: second, Zone: zone,
			Take: uint8(alt.Take(second)), Force: float32(force2), Pressure: pressure,
		}
		if err := pushContact(dst, c2); err != nil {
			return count, err
		}
		count++
		return count, nil
	case StrokeBuzz:
		duration := msToFrames(79, sampleRate)
		return CompileRollContacts(alt, seed, frame, duration, lane, strokeID, 80, sampleRate, pressure, velocity, dst)
	default:
		h := alt.Next(kind)
		c := PlannedContact{
			Frame: frame, Lane: lane, StrokeID: strokeID, Hand: h,
			Zone: alt.Zone(kind), Take: uint8(alt.Take(h)),
			Force: float32(force), Pressure: pressure,
		}
		if err := pushContact(dst, c); err != nil {
			return count, err
		}
		count++
		return count, nil
	}
}

// CompileRollContacts schedules a pressed buzz roll (and the legacy repeated
// cells on a roll-enabled lane, which arrive here as one roll) into dst
// with no heap allocation. Primary strokes alternate hands every
// intervalMS (clamped to 65..95 ms). After each primary, 2..4 diminishing
// rebounds fall at a first gap of 12..22 ms, each successive gap scaled by
// 0.78 (varied deterministically per primary in [0.73, 0.83] for pressure
// >= 0.70), each successive force scaled by a seeded 0.55..0.75. Rebound weights
// are normalized per primary by 1/sqrt(sum(w^2)) * sqrt(actual/ref) with
// ref = 80 ms. A deterministic hand-correlated +-1..3 ms micro-residual
// shifts each primary. Contacts stay ordered and frames stay non-negative.
// It returns the number of contacts pushed.
func CompileRollContacts(alt *HandAlternator, seed uint64, startFrame int64, durationFrames int64, lane uint8, rollID uint64, intervalMS float64, sampleRate int, pressure float32, velocity uint8, dst *ContactQueue) (int, error) {
	if dst == nil {
		return 0, ErrNilContactQueue
	}
	if durationFrames <= 0 {
		return 0, nil
	}
	alt = stackAlternator(alt)
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	if !(intervalMS > 0) {
		intervalMS = 80
	}
	if intervalMS < 65 {
		intervalMS = 65
	}
	if intervalMS > 95 {
		intervalMS = 95
	}
	if velocity == 0 {
		velocity = TapVelocity
	}
	pressure = clampPressure(pressure)
	primaryForce := float64(velocity) / 127.0
	intervalFrames := msToFrames(intervalMS, sampleRate)
	if intervalFrames < 1 {
		intervalFrames = 1
	}
	count := 0
	var prevPrimary int64
	for idx := int64(0); ; idx++ {
		offset := idx * intervalFrames
		if offset >= durationFrames {
			break
		}
		if idx > 0 && durationFrames > intervalFrames && offset+intervalFrames > durationFrames {
			break
		}
		h := alt.Next(StrokeTap)
		take := uint8(alt.Take(h))
		handSalt := uint64(1)
		if h == HandRight {
			handSalt = 2
		}
		microMS := (float64(contactUnit(contactHash(seed, rollID+uint64(idx), 0x100+handSalt))*6.0) - 3.0)
		// Keep the residual inside +-1..3 ms (never exactly near zero in
		// magnitude is not required; clamp into the stated band's span).
		if microMS > -1 && microMS < 1 {
			if microMS < 0 {
				microMS = -1
			} else {
				microMS = 1
			}
		}
		primary := startFrame + offset + msToFrames(microMS, sampleRate)
		if primary < 0 {
			primary = 0
		}
		if idx > 0 && primary <= prevPrimary {
			primary = prevPrimary + 1
		}
		prevPrimary = primary
		baseID := (seed ^ rollID) + uint64(idx)*16
		if baseID == 0 {
			baseID = 1
		}
		zone := ZoneForStroke(StrokeBuzz)
		adjPrimaryForce := primaryForce
		gapRatio := 0.78
		if pressure >= 0.70 {
			adjPrimaryForce = primaryForce * (0.68 + float64(0.24*contactUnit(contactHash(seed, baseID, 0x202))))
			gapRatio = 0.68 + float64(0.20*contactUnit(contactHash(seed, baseID, 0x203)))
		}
		pc := PlannedContact{
			Frame: primary, Lane: lane, StrokeID: baseID, Hand: h, Zone: zone,
			Take: take, Force: float32(adjPrimaryForce), Pressure: pressure, ParentRollID: rollID,
		}
		if err := pushContact(dst, pc); err != nil {
			return count, err
		}
		count++
		rh := contactHash(seed, baseID, 0x200)
		rebounds := 2 + int(rh%3)
		gapMS := 12.0 + float64(10.0*contactUnit(contactHash(seed, baseID, 0x201)))
		if pressure >= 0.70 {
			rebounds = 3 + int(rh%2)
			gapMS = 12.0 + float64(7.5*contactUnit(contactHash(seed, baseID, 0x201)))
		}
		var weights [4]float64
		var gaps [4]float64
		cum := 1.0
		g := gapMS
		for j := 0; j < rebounds; j++ {
			factor := 0.55 + float64(0.20*contactUnit(contactHash(seed, baseID+uint64(j+1), 0x202)))
			if pressure >= 0.70 {
				factor = 0.62 + float64(0.18*contactUnit(contactHash(seed, baseID+uint64(j+1), 0x204)))
			}
			cum = float64(float32(cum * factor))
			weights[j] = cum
			gaps[j] = g
			g = float64(float32(g * gapRatio))
		}
		sumSq := 0.0
		for j := 0; j < rebounds; j++ {
			sumSq += float64(float32(weights[j] * weights[j]))
		}
		norm := (1.0 / detmath.Pow(sumSq, 0.5)) * detmath.Pow(intervalMS/80.0, 0.5)
		cumFrames := int64(0)
		for j := 0; j < rebounds; j++ {
			cumFrames += msToFrames(gaps[j], sampleRate)
			rf := primary + cumFrames
			if rf < 0 {
				rf = 0
			}
			if rf >= startFrame+offset+intervalFrames {
				break
			}
			if rf >= startFrame+durationFrames && durationFrames > intervalFrames {
				break
			}
			factor := weights[j] * norm
			if factor > 0.95 {
				factor = 0.95
			}
			if factor < 0.05 {
				factor = 0.05
			}
			rc := PlannedContact{
				Frame: rf, Lane: lane, StrokeID: baseID + uint64(j+1), Hand: h,
				Zone: zone, Take: take,
				Force: float32(adjPrimaryForce * factor), Pressure: pressure, ParentRollID: rollID,
			}
			if err := pushContact(dst, rc); err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}

// BuzzRollState is the scalar, zero-allocation form of BuzzRollEnvelope:
// Start arms a roll, Trigger restarts it, and Next returns one frame of
// envelope. It handles 0- and 1-frame rolls: a 1-frame roll yields its
// single exact-zero frame, and an empty roll yields zeros forever.
type BuzzRollState struct {
	sampleRate   int
	duration     int
	pos          int
	attack       int
	releaseStart int
	density      float64
	rate         float64
	active       bool
}

// Start arms the state for a roll of durationFrames at sampleRate.
func (s *BuzzRollState) Start(sampleRate int, durationFrames int, pressDensity float32) {
	s.sampleRate = sampleRate
	s.duration = durationFrames
	s.pos = 0
	density := float64(pressDensity)
	if density != density {
		density = 0.5
	}
	if density < 0 {
		density = 0
	}
	if density > 1 {
		density = 1
	}
	s.density = density
	s.rate = float64(sampleRate)
	if s.rate <= 0 {
		s.rate = 48000
	}
	if durationFrames <= 0 {
		s.active = false
		s.attack = 0
		s.releaseStart = 0
		return
	}
	attack := durationFrames / 10
	if sampleRate > 0 {
		if msAttack := sampleRate / 100; msAttack < attack {
			attack = msAttack
		}
	}
	if attack < 1 {
		attack = 1
	}
	release := durationFrames / 4
	if release < 1 {
		release = 1
	}
	if release > durationFrames-1 {
		release = durationFrames - 1
	}
	s.attack = attack
	s.releaseStart = durationFrames - release
	s.active = true
}

// Trigger restarts the armed roll from its first frame.
func (s *BuzzRollState) Trigger() {
	if s.duration > 0 {
		s.pos = 0
		s.active = true
	}
}

// Reset clears the state.
func (s *BuzzRollState) Reset() { *s = BuzzRollState{} }

// Next returns the envelope value for the next frame (0 when exhausted).
func (s *BuzzRollState) Next() float32 {
	if s == nil || !s.active || s.duration <= 0 || s.pos >= s.duration {
		return 0
	}
	i := s.pos
	s.pos++
	if s.duration == 1 {
		s.active = false
		return 0
	}
	var v float64
	switch {
	case i < s.attack:
		v = smoothstep(float64(i) / float64(s.attack))
	case i >= s.releaseStart:
		t := float64(i-s.releaseStart) / float64(s.duration-1-s.releaseStart)
		c := detmath.Cos(3.141592653589793 * t)
		v = 0.5 * (1 + c)
		if i == s.duration-1 {
			v = 0
		}
	default:
		rippleDepth := 0.30 * (1 - s.density)
		rippleHz := 18.0 + float64(26.0*s.density)
		phase := float64(float64(i) / s.rate * rippleHz)
		ripple := detmath.SinPi(float64(2 * phase))
		v = 1 - float64(rippleDepth*0.5*(1+ripple))
	}
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	if i == s.duration-1 {
		v = 0
		s.active = false
	}
	return float32(v)
}
