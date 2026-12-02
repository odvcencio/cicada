package control

import (
	"strconv"
	"strings"
	"sync/atomic"

	"m31labs.dev/cicada/kernel/seq"
)

var activeGridMeter atomic.Pointer[seq.MeterMap]

// ParseMeter parses an "N/D" time-signature string into a validated seq.Meter.
func ParseMeter(signature string) (seq.Meter, bool) {
	beatsText, unitText, ok := strings.Cut(strings.TrimSpace(signature), "/")
	if !ok {
		return seq.Meter{}, false
	}
	beats, err1 := strconv.ParseInt(beatsText, 10, 64)
	unit, err2 := strconv.ParseInt(unitText, 10, 64)
	if err1 != nil || err2 != nil || !seq.ValidMeter(beats, unit) {
		return seq.Meter{}, false
	}
	return seq.Meter{Beats: beats, Unit: unit}, true
}

// FourFourMeterMap returns an explicit 4/4 single-segment meter map.
func FourFourMeterMap() seq.MeterMap {
	m, _ := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: 4, Unit: 4}}})
	return m
}

// MeterMapForSignature builds the single-segment seq.MeterMap for an "N/D"
// signature, falling back to an explicit 4/4 map when empty or invalid.
func MeterMapForSignature(signature string) seq.MeterMap {
	meter, ok := ParseMeter(signature)
	if !ok {
		return FourFourMeterMap()
	}
	m, err := seq.NewMeterMap([]seq.MeterChange{{Meter: meter}})
	if err != nil {
		return FourFourMeterMap()
	}
	return m
}

// SetGridMeterMap updates the engine's active grid meter map.
func SetGridMeterMap(m seq.MeterMap) {
	copyMap := m
	activeGridMeter.Store(&copyMap)
}

// SetGridMeter parses an "N/D" signature, updates the active grid meter map,
// and returns the resulting seq.MeterMap.
func SetGridMeter(signature string) seq.MeterMap {
	m := MeterMapForSignature(signature)
	SetGridMeterMap(m)
	return m
}

// GridMeterMap returns the engine's active meter map (4/4 zero map by default).
func GridMeterMap() seq.MeterMap {
	if p := activeGridMeter.Load(); p != nil {
		return *p
	}
	return seq.MeterMap{}
}

// GridBarTicks is the length of one bar of the grid.
func GridBarTicks() int64 { return GridMeterMap().BarTicks(0) }

// GridBeatTicks is the length of one beat of the grid.
func GridBeatTicks() int64 { return GridMeterMap().BeatTicks(0) }

// GridPosition returns the one-based bar, beat and step (a sixteenth note
// within the beat) of a tick of zero or more on the active grid.
func GridPosition(tick int64) (bar, beat, step int64) {
	return GridPositionIn(GridMeterMap(), tick)
}

// GridPositionIn returns the one-based bar, beat and step (a sixteenth note
// within the beat) of a tick of zero or more on m.
func GridPositionIn(m seq.MeterMap, tick int64) (bar, beat, step int64) {
	bar, beat, step, _ = m.Position(tick)
	return bar, beat, step
}
