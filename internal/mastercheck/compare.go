package mastercheck

// Comparison reports A minus B. The monitoring gains affect playback only.
// A is the candidate, B the reference. Null means the respective quantity
// could not be measured for both inputs.
type Comparison struct {
	IntegratedLU     *float64 `json:"integrated_lu"`
	TruePeakDB       *float64 `json:"true_peak_db"`
	PLRDB            *float64 `json:"plr_db"`
	MonoLossDB       *float64 `json:"mono_loss_db"`
	LoudnessRangeLU  *float64 `json:"loudness_range_lu"`
	PhaseCorrelation *float64 `json:"phase_correlation"`
	MatchedLUFS      *float64 `json:"matched_lufs"`
	TrimADB          float64  `json:"trim_a_db"`
	TrimBDB          float64  `json:"trim_b_db"`
}

// Compare attenuates to the quieter programme, with additional attenuation
// on both signals if necessary to respect their true peak ceilings. A
// silent or ungated file disables matching, while retaining peak protection.
func Compare(a, b Report) Comparison {
	delta := func(a, b *float64) *float64 {
		if a == nil || b == nil {
			return nil
		}
		return finite(*a - *b)
	}
	trim := func(r Report) float64 {
		if r.TruePeakDBTP == nil {
			return 0
		}
		return min(0, r.CeilingDBTP-*r.TruePeakDBTP)
	}
	c := Comparison{
		IntegratedLU:     delta(a.IntegratedLUFS, b.IntegratedLUFS),
		TruePeakDB:       delta(a.TruePeakDBTP, b.TruePeakDBTP),
		PLRDB:            delta(a.PLRDB, b.PLRDB),
		MonoLossDB:       delta(a.MonoLossDB, b.MonoLossDB),
		PhaseCorrelation: delta(a.PhaseCorrelation, b.PhaseCorrelation),
		TrimADB:          trim(a), TrimBDB: trim(b),
	}
	if a.LRAStable && b.LRAStable {
		c.LoudnessRangeLU = delta(a.LoudnessRangeLU, b.LoudnessRangeLU)
	}
	if c.IntegratedLU != nil {
		level := min(*a.IntegratedLUFS+c.TrimADB, *b.IntegratedLUFS+c.TrimBDB)
		c.MatchedLUFS = ptr(level)
		c.TrimADB, c.TrimBDB = level-*a.IntegratedLUFS, level-*b.IntegratedLUFS
	}
	return c
}
