package main

import (
	"math"
	"time"
)

const (
	meterFloor    = -60.0 // dBFS at the bottom of a strip meter
	meterCeiling  = 6.0   // dBFS at the top
	meterHoldFor  = time.Second
	meterHoldFall = 20.0 // dB per second after the hold
	meterClipFor  = 3 * time.Second
	meterSilent   = -96.0 // dBFS reported for "no signal" and for missing meters
)

func meterFraction(db float64) float64 {
	return math.Max(0, math.Min(1, (db-meterFloor)/(meterCeiling-meterFloor)))
}

func finiteDB(db float64) float64 {
	if math.IsNaN(db) || math.IsInf(db, 0) {
		return meterSilent
	}
	return db
}

// meterState is the peak-hold tick and clip latch of one meter. It is pure
// timestamp arithmetic: painting and accessible labels live in
// strip_meters_js.go and only read what update returns.
type meterState struct {
	holdDB    float64
	holdUntil time.Time // when the hold on holdDB expires
	last      time.Time // the previous update
	clipUntil time.Time
	seen      bool
}

func (s *meterState) reset() {
	*s = meterState{}
}

// update folds one frame's peak at now into the state and returns the hold
// tick's level and whether the clip lamp is lit. Decay accrues only for the
// interval after the later of the previous update and the hold deadline, so
// a scheduling stall that straddles the deadline cannot drop the tick by
// more than the time actually spent past it.
func (s *meterState) update(now time.Time, peak float64) (holdDB float64, clipped bool) {
	peak = finiteDB(peak)
	switch {
	case !s.seen:
		s.seen = true
		s.holdDB = peak
		s.holdUntil = now.Add(meterHoldFor)
	case peak >= s.holdDB:
		s.holdDB = peak
		s.holdUntil = now.Add(meterHoldFor)
	case now.After(s.holdUntil):
		decayFrom := s.last
		if s.holdUntil.After(decayFrom) {
			decayFrom = s.holdUntil
		}
		if now.After(decayFrom) {
			s.holdDB = math.Max(peak, s.holdDB-meterHoldFall*now.Sub(decayFrom).Seconds())
		}
	}
	if now.After(s.last) {
		s.last = now
	}
	if peak >= 0 {
		s.clipUntil = now.Add(meterClipFor)
	}
	return s.holdDB, now.Before(s.clipUntil)
}
