//go:build !tinygo

package pro

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// attackRow is one band of the manual's table of detector delay.
type attackRow struct {
	label string
	kind  EQType
	hz    float64
	q     float64
	// key is the signal that reaches the detector: a constant (keyHz 0), or a
	// sine at keyHz, both of amplitude 0.5.
	keyHz float64
}

var attackRows = []attackRow{
	{"low shelf at 100 Hz", LowShelf, 100, 0.707, 0},
	{"low shelf at 300 Hz", LowShelf, 300, 0.707, 0},
	{"peak at 100 Hz, Q 1", Peak, 100, 1, 100},
	{"peak at 1 kHz, Q 1", Peak, 1000, 1, 1000},
	{"high shelf at 2 kHz", HighShelf, 2000, 0.707, 7919},
	{"high shelf at 8 kHz", HighShelf, 8000, 0.707, 15877},
}

// reachMS returns the time, in ms, after which the envelope of one band's
// detector first covers 1 - 1/e of its steady value, when the key starts at
// frame 0. The steady value is the largest envelope after 3 s. With
// bare set, the key goes to the envelope without the detector's filter: that is
// the reference, which has the same rectifier and the same time constants, so
// that the difference is the delay of the filter alone.
func reachMS(t *testing.T, r attackRow, attackMS float64, bare bool) float64 {
	t.Helper()
	const rate = 48000
	var bands [4]DynamicBand
	bands[0] = DynamicBand{Band: Band{Enabled: true, Type: r.kind, FrequencyHz: r.hz, Q: r.q}, DynThreshDB: -60, DynRangeDB: -12}
	opts := DefaultDynamicOptions()
	opts.AttackMS = attackMS
	key := func(i int) float32 {
		if r.keyHz == 0 {
			return 0.5
		}
		return float32(0.5 * math.Sin(2*math.Pi*r.keyHz*float64(i)/rate))
	}
	att := detmath.Exp(-1.0 / ((attackMS / 1000) * rate))
	rel := detmath.Exp(-1.0 / ((opts.ReleaseMS / 1000) * rate))
	run := func(n int, stop func(env float64) bool) (int, float64) {
		d, err := NewDynamicEQWith(rate, bands, opts)
		if err != nil {
			t.Fatal(err)
		}
		var peak, bareEnv float64
		for i := 0; i < n; i++ {
			k := key(i)
			d.ProcessSidechain(0, 0, k, k)
			env := d.bands[0].env
			if bare {
				x := math.Abs(float64(k))
				if x > bareEnv {
					bareEnv = att*bareEnv + (1-att)*x
				} else {
					bareEnv = rel*bareEnv + (1-rel)*x
				}
				env = bareEnv
			}
			if env > peak {
				peak = env
			}
			if stop != nil && stop(env) {
				return i + 1, peak
			}
		}
		return n, peak
	}
	_, steady := run(3*rate, nil)
	frames, _ := run(3*rate, func(env float64) bool { return env >= (1-1/math.E)*steady })
	return float64(frames) / rate * 1000
}

// extraMS is how much later than the reference the band's envelope reaches 63 %.
func extraMS(t *testing.T, r attackRow, attackMS float64) float64 {
	return reachMS(t, r, attackMS, false) - reachMS(t, r, attackMS, true)
}

func attackRowText(t *testing.T, r attackRow) string {
	key := "a constant"
	if r.keyHz != 0 {
		key = fmt.Sprintf("a %g Hz tone", r.keyHz)
	}
	return fmt.Sprintf("| %s | %s | %.2f ms | %.2f ms |", r.label, key, extraMS(t, r, 20), reachMS(t, r, 0.1, false))
}

// The manual's table of the detector's own delay is measured: for each band
// the envelope reaches 63 % of its steady value this much later than the
// attack time says (attack 20 ms), and in this long after a key starts when the
// attack is 0.1 ms. The test reads docs/audio/mix-chain.md.
func TestDynamicEQAttackDetectorDelayTableIsMeasured(t *testing.T) {
	data, err := os.ReadFile("../../../docs/audio/mix-chain.md")
	if err != nil {
		t.Fatal(err)
	}
	manual := string(data)
	for _, r := range attackRows {
		row := attackRowText(t, r)
		t.Log(row)
		if !strings.Contains(manual, row) {
			t.Errorf("the manual has no row\n%s", row)
		}
	}
}
