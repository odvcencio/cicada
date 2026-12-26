package edit

import (
	"fmt"

	"m31labs.dev/cicada/kernel/seq"
)

// FormatPosition spells a tick as "@bar.beat.step" on the meter map when it
// lies on the step grid, and as "<n>ticks" otherwise, so an off-grid value is
// still exact.
func FormatPosition(meterMap seq.MeterMap, tick int64) string {
	if tick < 0 || tick%seq.TicksPerStep != 0 {
		return fmt.Sprintf("%dticks", tick)
	}
	bar, beat, step, _ := meterMap.Position(tick)
	return fmt.Sprintf("@%d.%d.%d", bar, beat, step)
}

// FormatLength prefers whole bars only when the literal reads back as the
// requested duration. A bar literal uses the opening meter even after a
// meter change, so some whole-bar selections need an exact tick count.
func FormatLength(meterMap seq.MeterMap, from, ticks int64) string {
	bars, whole := meterMap.WholeBars(from, ticks)
	first := meterMap.BarTicks(0)
	if ticks <= 0 || !whole || ticks%first != 0 || ticks/first != bars {
		return fmt.Sprintf("%dticks", ticks)
	}
	if bars == 1 {
		return "1bar"
	}
	return fmt.Sprintf("%dbars", bars)
}
