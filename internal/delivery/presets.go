package delivery

import "sort"

// Preset is a named delivery target. A nil LoudnessLUFS means the preset sets
// no loudness target; a nil Rate or Bits keeps the render's own value.
type Preset struct {
	Name         string
	LoudnessLUFS *float64
	TruePeakDBTP float64
	Rate         *int
	Bits         *int
	ToleranceLU  float64
}

func f64(v float64) *float64 { return &v }
func i(v int) *int           { return &v }

// Presets are the built-in delivery targets, keyed by name. Each value cites its
// source. The first three match docs/spec/features.md (lines 178 to 182).
//
//   - streaming: -14 LUFS integrated is the common streaming normalization
//     level (Spotify, YouTube); the -1 dBTP ceiling is the usual headroom
//     before lossy encoding (AES TD1008). Tolerance 0.5 LU is Cicada's
//     existing loudness-search default (cmd/cicada export tests).
//   - apple: -16 LUFS is the Apple Music Sound Check reference level and
//     -1 dBTP is the Apple Digital Masters ceiling (Apple, "Apple Digital
//     Masters" guide).
//   - ebu-r128: -23 LUFS +/- 0.5 LU, true peak at most -1 dBTP (EBU R128 and
//     EBU Tech 3341 / 3343).
//   - atsc-a85: -24 LKFS +/- 2 LU, true peak at most -2 dBTP (ATSC A/85:2013
//     sections 5 and 8; the ATSC dialnorm target is -24 LKFS).
//   - cd: 44,100 Hz and 16 bits are the Red Book (IEC 60908) format. The
//     -1 dBTP ceiling is a mastering convention for inter-sample safety, not
//     part of the standard. A CD has no loudness target.
var Presets = map[string]Preset{
	"streaming": {Name: "streaming", LoudnessLUFS: f64(-14), TruePeakDBTP: -1, ToleranceLU: 0.5},
	"apple":     {Name: "apple", LoudnessLUFS: f64(-16), TruePeakDBTP: -1, ToleranceLU: 0.5},
	"ebu-r128":  {Name: "ebu-r128", LoudnessLUFS: f64(-23), TruePeakDBTP: -1, ToleranceLU: 0.5},
	"atsc-a85":  {Name: "atsc-a85", LoudnessLUFS: f64(-24), TruePeakDBTP: -2, ToleranceLU: 2},
	"cd":        {Name: "cd", TruePeakDBTP: -1, Rate: i(44100), Bits: i(16)},
}

// PresetNames returns the preset names in sorted order.
func PresetNames() []string {
	names := make([]string, 0, len(Presets))
	for n := range Presets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
