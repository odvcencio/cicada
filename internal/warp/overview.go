package warp

const OverviewSchema = "cicada.clip_overview.v1"

// Overview is the read-only waveform used to edit a clip or draft group.
// It omits proposed edit envelopes and their per-attack grid calculations.
type Overview struct {
	Schema         string   `json:"schema"`
	Revision       string   `json:"revision"`
	SourceRevision string   `json:"source_revision"`
	Rate           int      `json:"rate_hz"`
	Map            string   `json:"map"`
	Members        []string `json:"members,omitempty"`
	Linkable       []string `json:"linkable,omitempty"`
	Aligned        []string `json:"aligned,omitempty"`
	Attacks        []int64  `json:"attack_frames"`
	Envelope       string   `json:"envelope"`
}

// The waveform stays compact in both server HTML and the WASM draft editor.
func Peaks(peaks []float32) string {
	out := make([]byte, len(peaks))
	for i, p := range peaks {
		out[i] = byte(48 + int(min(37, max(0, p*41))+.5))
	}
	return string(out)
}
