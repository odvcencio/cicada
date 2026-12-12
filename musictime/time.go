// Package musictime converts exact musical positions and durations to ticks.
// It is shared by the score compiler and browser controls.
package musictime

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
)

// AmbiguousDivisionError reports a division whose numerator or denominator
// carries a leading zero. The arrangement parser once handed whole fractions
// to big.Rat.SetString, which reads a leading-zero component as octal
// (1/010 was 1/8), while the grid parser read the same text as decimal
// (1/010 was 1/10). Such a value is rejected rather than silently retimed:
// LegacyRewrite preserves the old arrangement tick value and
// DecimalRewrite is the plain decimal reading. LegacyRewrite is empty when
// the legacy octal reading was not a valid fraction at all (for example a
// component containing 8 or 9).
type AmbiguousDivisionError struct {
	Value          string
	LegacyRewrite  string
	DecimalRewrite string
}

func (e *AmbiguousDivisionError) Error() string {
	switch {
	case e.LegacyRewrite == "":
		return fmt.Sprintf("ambiguous musical division %q: a leading zero was read as octal by the legacy arrangement parser; write %q for the decimal reading", e.Value, e.DecimalRewrite)
	case e.LegacyRewrite == e.DecimalRewrite:
		return fmt.Sprintf("ambiguous musical division %q: write %q, on which both readings agree", e.Value, e.DecimalRewrite)
	default:
		return fmt.Sprintf("ambiguous musical division %q: write %q to keep the legacy arrangement value or %q for the decimal reading", e.Value, e.LegacyRewrite, e.DecimalRewrite)
	}
}

// ParseDivision parses one exact decimal note division, a fraction of a
// whole note: digits, a slash, digits, and an optional dotted (.) or
// triplet (t or T) suffix. Dotted multiplies by 3/2 and triplet by 2/3, as
// exact integer ratios. It imposes no tick bounds; callers decide what
// resolved tick counts they accept. A component with a leading zero is
// rejected as ambiguous (see AmbiguousDivisionError) instead of being
// reinterpreted, so no existing score changes timing silently.
func ParseDivision(text string) (*big.Rat, error) {
	core, suffix := text, ""
	factor := big.NewRat(1, 1)
	switch {
	case strings.HasSuffix(text, "."):
		core, suffix, factor = text[:len(text)-1], ".", big.NewRat(3, 2)
	case strings.HasSuffix(text, "t"), strings.HasSuffix(text, "T"):
		core, suffix, factor = text[:len(text)-1], text[len(text)-1:], big.NewRat(2, 3)
	}
	parts := strings.Split(core, "/")
	if len(parts) != 2 || !decimalDigits(parts[0]) || !decimalDigits(parts[1]) {
		return nil, fmt.Errorf("invalid musical division %q", text)
	}
	if len(parts[0]) > 1 && parts[0][0] == '0' || len(parts[1]) > 1 && parts[1][0] == '0' {
		decimal := trimLeadingZeros(parts[0]) + "/" + trimLeadingZeros(parts[1]) + suffix
		n, nok := new(big.Int).SetString(parts[0], 10)
		d, dok := new(big.Int).SetString(parts[1], 10)
		if nok && dok && d.Sign() != 0 {
			r := new(big.Rat).SetFrac(n, d)
			decimal = r.Num().String() + "/" + r.Denom().String() + suffix
		}
		legacy := ""
		if r, ok := new(big.Rat).SetString(core); ok {
			legacy = r.Num().String() + "/" + r.Denom().String() + suffix
		}
		return nil, &AmbiguousDivisionError{Value: text, LegacyRewrite: legacy, DecimalRewrite: decimal}
	}
	numerator, _ := new(big.Int).SetString(parts[0], 10)
	denominator, _ := new(big.Int).SetString(parts[1], 10)
	if denominator.Sign() == 0 {
		return nil, fmt.Errorf("musical division %q has a zero denominator", text)
	}
	return new(big.Rat).Mul(new(big.Rat).SetFrac(numerator, denominator), factor), nil
}

func decimalDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func trimLeadingZeros(s string) string {
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return "0"
}

// MusicalTicks accepts exact positions, bars, ticks, or note divisions. A
// position and a bar count come from the meter map; a note division is a
// fraction of a whole note. Values outside the fixed tick resolution fail
// instead of being rounded.
func MusicalTicks(meterMap seq.MeterMap, value string, position bool) (int64, error) {
	if strings.HasPrefix(value, "@") && position {
		parts := strings.Split(value[1:], ".")
		if len(parts) != 3 {
			return 0, fmt.Errorf("expected @bar.beat.step")
		}
		var n [3]int64
		for i, part := range parts {
			v, err := strconv.ParseInt(part, 10, 64)
			if err != nil || v < 1 {
				return 0, fmt.Errorf("invalid musical position %q", value)
			}
			n[i] = v
		}
		// The bar must end by 2^53-1 ticks; a bar is at least one step long.
		if n[0] > (1<<53-1)/seq.TicksPerStep || meterMap.BarStart(n[0]) > 1<<53-1 {
			return 0, fmt.Errorf("position %s is past the last tick a song can reach", value)
		}
		tick, ok := meterMap.PositionTick(n[0], n[1], n[2])
		if !ok {
			beats, beat := meterMap.BeatsInBar(n[0]-1), meterMap.BeatTicks(n[0]-1)
			return 0, fmt.Errorf("%s is outside bar %d, which is in %d/%d (beats 1 to %d, steps 1 to %d)", value, n[0], beats, seq.TicksPerWhole/beat, beats, beat/seq.TicksPerStep)
		}
		return tick, nil
	}
	multiplier := int64(1)
	number := value
	division := false
	switch {
	case strings.HasSuffix(value, "ticks"):
		number = strings.TrimSuffix(value, "ticks")
	case strings.HasSuffix(value, "bars"), strings.HasSuffix(value, "bar"):
		if number = strings.TrimSuffix(value, "bars"); number == value {
			number = strings.TrimSuffix(value, "bar")
		}
		multiplier = meterMap.BarTicks(0)
	case strings.Contains(value, "/") && !position:
		multiplier = seq.TicksPerWhole
		division = true
	default:
		return 0, fmt.Errorf("expected exact ticks, bars, or note division; actual %q", value)
	}
	var r *big.Rat
	if division {
		parsed, err := ParseDivision(value)
		if err != nil {
			return 0, err
		}
		r = parsed
	} else {
		parsed, ok := new(big.Rat).SetString(number)
		if !ok {
			return 0, fmt.Errorf("invalid musical time %q", value)
		}
		r = parsed
	}
	r.Mul(r, big.NewRat(multiplier, 1))
	if !r.IsInt() || !r.Num().IsInt64() || r.Sign() < 0 || r.Num().Int64() > 1<<53-1 || !position && r.Sign() == 0 {
		return 0, fmt.Errorf("expected exact nonnegative musical ticks; actual %q", value)
	}
	return r.Num().Int64(), nil
}
