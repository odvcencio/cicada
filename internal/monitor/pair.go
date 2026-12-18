// Package monitor describes the in-memory, two-WAV transport between Studio
// and its browser monitor. It has no dependencies on the audio engine.
package monitor

const (
	Header       = "X-Cicada-Monitor"
	Schema       = "cicada.monitor.v1"
	MaxWaveBytes = 8 << 20
)

// Pair accompanies a body of two complete stereo WAVs, A then B. Lengths
// include the RIFF headers. Trims are playback gains in dB, never boosts.
type Pair struct {
	Schema      string   `json:"schema"`
	ABytes      int      `json:"a_bytes"`
	BBytes      int      `json:"b_bytes"`
	ALUFS       *float64 `json:"a_lufs"`
	BLUFS       *float64 `json:"b_lufs"`
	PeakA       *float64 `json:"peak_a_dbtp"`
	PeakB       *float64 `json:"peak_b_dbtp"`
	MatchedLUFS *float64 `json:"matched_lufs"`
	TrimA       float64  `json:"trim_a_db"`
	TrimB       float64  `json:"trim_b_db"`
	Identical   bool     `json:"identical"`
}

func (p Pair) Valid() bool {
	return p.Schema == Schema && p.ABytes >= 44 && p.ABytes <= MaxWaveBytes &&
		p.BBytes >= 44 && p.BBytes <= MaxWaveBytes && p.TrimA <= 0 && p.TrimB <= 0
}
