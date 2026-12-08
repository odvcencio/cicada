package scoretheory

// Every number that decides a finding lives in this file, so one file can be
// tuned. Each comment gives the basis of its number: sourced,
// derived or a Cicada convention. A sourced number
// is never changed by a worker; a convention is changed only by moving it one step at a time
// and measuring again (the steps are listed with each number).
const (
	// leapSemitones is the smallest interval that is a skip or a leap, in
	// semitones. Convention; von Hippel and Huron's word, their boundary is
	// not confirmed (von Hippel and Huron 2000).
	leapSemitones = 3

	// clashMinTactus is how many tactus a free scale tone must be held before
	// a semitone against a chord tone is a clash_semitone finding. Convention
	// for the length; the direction is derived: interval class 1 has the
	// lowest weight, -1.428 (Harrison's incon package, after Huron 1994). Steps: 1, 2, then one bar.
	clashMinTactus = 1

	// lowMinTactus is how many tactus two close low notes must sound together
	// before voicing_low_close is a finding. Convention. Steps: 1, 2, then
	// one bar.
	lowMinTactus = 1

	// spacingMax is the widest gap, in semitones, between neighbouring upper
	// voices of a chord (spacing_wide, voices profile). Convention (textbook).
	spacingMax = 12

	// repairReach is how far from the written pitch a repair looks, in
	// semitones. Convention.
	repairReach = 6

	// repairKeep is the most repairs one finding carries.
	repairKeep = 2

	// bassMedianMax is the median pitch (MIDI) under which the lowest pitched
	// track is taken for the bass. Convention.
	bassMedianMax = 48

	// ghostVelocityMax is the loudest velocity of a ghost hit.
	// Derived: ghost notes sit near velocity 75 against 100 (a Native Instruments page on ghost notes); x5 is 70, the nearest written level under 75.
	ghostVelocityMax = 70

	// minHitsOutside is how many hits with reason none one lane row may hold
	// before hit_outside_cell is a finding. Convention. Steps: 2,
	// 3, 4, 5.
	minHitsOutside = 2

	// pickupSteps is how many steps before a justified hit a pickup may lie
	//. Convention.
	pickupSteps = 2
)

// jumpExcess is the excess, in semitones, at which connected chords that move
// more than they need would become a voicing_jump finding. Derived for the
// measure (Tymoczko 2006); the number is a convention. Steps: 6, 8, 10, 12.
//
// Measured over the 212 corpus scores in profile loop (8 December 2026): step 6 fired on 41 scores (19.3 %), step 8 on 41 (19.3 %), step 10 on
// 39 (18.3 %), step 12 on 33 (15.5 %). The limit for an info code is 15 %, and
// the adjusting rule allows three steps, so the code is removed from the
// findings (its row in codes.go is off in every profile). The measure stays as
// a fact: progressions[].excess, and the revoicechords intent remains. The
// variable holds the last step tried; tests that exercise the finding set it
// to 6 and turn the row on. It is a variable only for that and for the sweep
// (CICADA_THEORY_SWEEP); nothing else writes it.
var jumpExcess = 12

// lowIntervalLimits is a table of the lowest pitch (MIDI number) at which a
// close interval, in semitones, still sounds clear.
//
// CONVENTION, not a sourced number: no published table with a stated origin
// was found. The direction follows from the critical band being wider at low
// frequencies (Sethares 2005). It is data in this one place; a close interval whose lower note is
// under the limit for its size is muddy.
var lowIntervalLimits = map[int]int{1: 52, 2: 50, 3: 48, 4: 46, 5: 46, 6: 47, 7: 34}

// lowIntervalLimit returns the limit for an interval of 1 to 7 semitones.
func lowIntervalLimit(semitones int) (limit int, ok bool) {
	limit, ok = lowIntervalLimits[semitones]
	return limit, ok
}

// The drum reach.
const (
	// drumReachTwice sets how far a free drum row may lie from its nearest
	// cell and still have that cell for a reason: twice the distance (steps
	// that differ) is at most the number of hits. A row further away is a free
	// lane, which is a fact and no finding. Convention. Steps: 2, 3, 4.
	drumReachTwice = 2
)
