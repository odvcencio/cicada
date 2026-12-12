package notation

import (
	"errors"
	"fmt"
	"math/big"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/musictime"
)

// GridTicks resolves a note division without rounding at 960 PPQ. Parsing
// (including dotted and triplet suffixes and the rejection of ambiguous
// leading-zero fractions) is musictime.ParseDivision; the grid bounds of
// 30..3840 ticks are this caller's own.
func GridTicks(text string) (uint16, error) {
	r, err := musictime.ParseDivision(text)
	if err != nil {
		var ambiguous *musictime.AmbiguousDivisionError
		if errors.As(err, &ambiguous) {
			return 0, err
		}
		return 0, fmt.Errorf("step %q must resolve exactly to 30..3840 ticks at 960 PPQ", text)
	}
	ticks := new(big.Rat).Mul(r, big.NewRat(seq.TicksPerWhole, 1))
	if !ticks.IsInt() || ticks.Num().Cmp(big.NewInt(30)) < 0 || ticks.Num().Cmp(big.NewInt(seq.TicksPerWhole)) > 0 {
		return 0, fmt.Errorf("step %q must resolve exactly to 30..3840 ticks at 960 PPQ", text)
	}
	return uint16(ticks.Num().Int64()), nil
}
