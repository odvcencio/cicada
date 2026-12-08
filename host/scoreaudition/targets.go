package scoreaudition

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// TargetError reports an unknown genre target or conflicting options (Against and Target).
type TargetError struct {
	Code  string
	Valid []string
	Err   error
}

func (e *TargetError) Error() string { return e.Err.Error() }
func (e *TargetError) Unwrap() error { return e.Err }

// GenreTarget holds calibrated loudness, dynamic range, spectral centroid,
// stereo width, and 7-band relative tonal tilt targets for a built-in genre.
type GenreTarget struct {
	Name              string
	Summary           string
	IntegratedLUFS    float64
	LoudnessRangeLU   float64
	TruePeakDBTP      float64
	CentroidHz        float64
	StereoCorrelation float64
	MonoVsStereoDB    float64
	// BandsRelativeDB stores band level minus overall mix RMS in dB,
	// ordered [sub, low, bass, low_mid, mid, presence, air].
	BandsRelativeDB [numBands]float64
}

var genreTargets = map[string]GenreTarget{
	"ukg": {
		Name:              "ukg",
		Summary:           "UK Garage / 2-step",
		IntegratedLUFS:    -10.0,
		LoudnessRangeLU:   5.0,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1350,
		StereoCorrelation: 0.62,
		MonoVsStereoDB:    -0.9,
		BandsRelativeDB:   [numBands]float64{-9.6, -4.9, -6.2, -8.9, -9.6, -12.6, -17.0},
	},
	"jungle": {
		Name:              "jungle",
		Summary:           "Jungle / Drum & Bass",
		IntegratedLUFS:    -8.5,
		LoudnessRangeLU:   4.0,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1850,
		StereoCorrelation: 0.58,
		MonoVsStereoDB:    -1.0,
		BandsRelativeDB:   [numBands]float64{-8.9, -4.8, -7.4, -10.0, -9.2, -10.7, -14.0},
	},
	"neosoul": {
		Name:              "neosoul",
		Summary:           "Neo-Soul / R&B",
		IntegratedLUFS:    -12.5,
		LoudnessRangeLU:   6.5,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1050,
		StereoCorrelation: 0.60,
		MonoVsStereoDB:    -1.0,
		BandsRelativeDB:   [numBands]float64{-11.5, -6.6, -5.9, -6.8, -8.0, -13.0, -18.2},
	},
	"house": {
		Name:              "house",
		Summary:           "Classic / Deep House",
		IntegratedLUFS:    -9.5,
		LoudnessRangeLU:   4.5,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1450,
		StereoCorrelation: 0.65,
		MonoVsStereoDB:    -0.8,
		BandsRelativeDB:   [numBands]float64{-10.5, -5.1, -6.0, -8.5, -9.4, -12.6, -16.0},
	},
	"ambient": {
		Name:              "ambient",
		Summary:           "Ambient / Atmospheric",
		IntegratedLUFS:    -16.0,
		LoudnessRangeLU:   9.0,
		TruePeakDBTP:      -1.5,
		CentroidHz:        1250,
		StereoCorrelation: 0.40,
		MonoVsStereoDB:    -1.6,
		BandsRelativeDB:   [numBands]float64{-12.2, -8.0, -6.8, -6.2, -6.8, -11.2, -15.2},
	},
	"lofi": {
		Name:              "lofi",
		Summary:           "Lo-Fi Beats / Boom-Bap",
		IntegratedLUFS:    -13.5,
		LoudnessRangeLU:   6.0,
		TruePeakDBTP:      -1.0,
		CentroidHz:        950,
		StereoCorrelation: 0.68,
		MonoVsStereoDB:    -0.8,
		BandsRelativeDB:   [numBands]float64{-10.9, -6.0, -5.5, -7.0, -8.8, -14.5, -19.8},
	},
	"trap": {
		Name:              "trap",
		Summary:           "Trap / 808 Hip-Hop",
		IntegratedLUFS:    -9.0,
		LoudnessRangeLU:   4.5,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1400,
		StereoCorrelation: 0.66,
		MonoVsStereoDB:    -0.8,
		BandsRelativeDB:   [numBands]float64{-7.5, -4.7, -8.0, -10.8, -10.0, -11.8, -13.8},
	},
	"techno": {
		Name:              "techno",
		Summary:           "Acid / Warehouse Techno",
		IntegratedLUFS:    -9.0,
		LoudnessRangeLU:   4.0,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1550,
		StereoCorrelation: 0.64,
		MonoVsStereoDB:    -0.9,
		BandsRelativeDB:   [numBands]float64{-9.5, -4.9, -6.8, -9.5, -9.0, -12.0, -15.5},
	},
	"synthpop": {
		Name:              "synthpop",
		Summary:           "Synthpop / Dreamy Electronic",
		IntegratedLUFS:    -10.5,
		LoudnessRangeLU:   5.5,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1500,
		StereoCorrelation: 0.54,
		MonoVsStereoDB:    -1.1,
		BandsRelativeDB:   [numBands]float64{-11.3, -6.1, -6.3, -7.7, -8.1, -11.6, -15.0},
	},
	"acoustic": {
		Name:              "acoustic",
		Summary:           "Acoustic / Organic Chill",
		IntegratedLUFS:    -14.5,
		LoudnessRangeLU:   7.5,
		TruePeakDBTP:      -1.0,
		CentroidHz:        1150,
		StereoCorrelation: 0.62,
		MonoVsStereoDB:    -0.9,
		BandsRelativeDB:   [numBands]float64{-13.8, -7.7, -6.1, -5.9, -7.1, -12.7, -17.8},
	},
}

// ValidTargetGenres returns the sorted list of built-in genre target names.
func ValidTargetGenres() []string {
	names := make([]string, 0, len(genreTargets))
	for name := range genreTargets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// LookupTarget returns the built-in genre target for name (case-insensitive).
func LookupTarget(name string) (GenreTarget, bool) {
	t, ok := genreTargets[strings.ToLower(strings.TrimSpace(name))]
	return t, ok
}

// ValidateTargetOptions checks that Against and Target are not both set and
// that any non-empty Target names a known built-in genre.
func ValidateTargetOptions(against, target string) error {
	if strings.TrimSpace(against) != "" && strings.TrimSpace(target) != "" {
		return &TargetError{
			Code: "usage",
			Err:  fmt.Errorf("Against and Target cannot be used together"),
		}
	}
	if strings.TrimSpace(target) != "" {
		if _, ok := LookupTarget(target); !ok {
			valid := ValidTargetGenres()
			return &TargetError{
				Code:  "unknown_target",
				Valid: valid,
				Err:   fmt.Errorf("unknown target genre %q; valid genres: %s", target, strings.Join(valid, ", ")),
			}
		}
	}
	return nil
}

func compareTarget(mix stereo, rate int, songLoudness *LoudnessReport, targetName string, proc mixProcessing) (*ReferenceComparison, error) {
	target, ok := LookupTarget(targetName)
	if !ok {
		valid := ValidTargetGenres()
		return nil, &TargetError{
			Code:  "unknown_target",
			Valid: valid,
			Err:   fmt.Errorf("unknown target genre %q; valid genres: %s", targetName, strings.Join(valid, ", ")),
		}
	}

	songProf, err := measureSignalProfile(mix, rate, songLoudness)
	if err != nil {
		return nil, err
	}

	comp := &ReferenceComparison{
		Path:              "builtin:" + target.Name,
		SampleRate:        rate,
		DurationS:         0,
		IntegratedLUFS:    diffMetric(songProf.integratedLUFS, &target.IntegratedLUFS, "LUFS", 1),
		LoudnessRangeLU:   diffMetric(songProf.lraLU, &target.LoudnessRangeLU, "LU", 1),
		TruePeakDBTP:      diffMetric(&songProf.truePeakDBTP, &target.TruePeakDBTP, "dBTP", 1),
		CentroidHz:        diffMetric(songProf.centroidHz, &target.CentroidHz, "Hz", 0),
		StereoCorrelation: diffMetric(songProf.corr, &target.StereoCorrelation, "", 2),
		MonoVsStereoDB:    diffMetric(&songProf.monoVsStereoDB, &target.MonoVsStereoDB, "dB", 1),
		Bands:             make([]ReferenceBandDelta, numBands),
	}

	for b := 0; b < numBands; b++ {
		songRel := songProf.bandsDB[b] - songProf.rmsDB
		refRel := target.BandsRelativeDB[b]
		refDBFS := target.IntegratedLUFS + refRel
		comp.Bands[b] = ReferenceBandDelta{
			Band:                bandNames[b],
			LowHz:               bandEdgesHz[b],
			HighHz:              bandEdgesHz[b+1],
			SongDBFS:            round(songProf.bandsDB[b], 1),
			ReferenceDBFS:       round(refDBFS, 1),
			DeltaDB:             round(songProf.bandsDB[b]-refDBFS, 1),
			SongRelativeDB:      round(songRel, 1),
			ReferenceRelativeDB: round(refRel, 1),
			TiltDeltaDB:         round(songRel-refRel, 1),
		}
	}

	comp.Notes = buildTargetNotes(comp, target, proc)
	return comp, nil
}

// buildTargetNotes states how a mix differs from a target. A note says only
// what the measures show, and names an action only when the score holds the
// thing to act on: a limiter, a compressor. Where the measures cannot tell the
// cause of a difference, the note gives the difference and stops. Two notes
// never push one band in opposite directions.
//
// Templates and the condition for each (c is the comparison, d a delta):
//
//	loudness, quieter   |integrated delta| >= 1.5 LU, song under the target
//	loudness, louder    |integrated delta| >= 1.5 LU, song over; action only with a master limiter
//	true peak           delta > 0.5 dB; action only with a master limiter
//	range, narrower     LRA delta <= -2.0 LU; action only with a compressor or a master limiter
//	range, wider        LRA delta >= 2.5 LU; action only with a compressor
//	low weight          sub and low average tilt minus presence and air average tilt, 3 dB or more either way;
//	                    left out when sub or low is 3 dB or more the other way in tilt
//	band tilt           the two bands with the largest |tilt| of 3 dB or more
//	centroid            more than 35% above (and 400 Hz over) or 35% below (and 350 Hz under) the target
//	stereo              |correlation delta| >= 0.15
//	close match         none of the above
func buildTargetNotes(c *ReferenceComparison, target GenreTarget, proc mixProcessing) []string {
	var notes []string
	if c.IntegratedLUFS.Delta != nil && math.Abs(*c.IntegratedLUFS.Delta) >= 1.5 {
		d := *c.IntegratedLUFS.Delta
		if d < 0 {
			notes = append(notes, fmt.Sprintf("Mix is %.1f LU quieter than the %s target (%s vs %s LUFS); raise the track levels, or render with --loudness.", -d, target.Name, lufsText(c.IntegratedLUFS.Song), lufsText(c.IntegratedLUFS.Reference)))
		} else {
			note := fmt.Sprintf("Mix is %.1f LU louder than the %s target (%s vs %s LUFS)", d, target.Name, lufsText(c.IntegratedLUFS.Song), lufsText(c.IntegratedLUFS.Reference))
			if len(proc.Limiters) > 0 {
				note += fmt.Sprintf("; ease the input of master limiter %s to keep headroom", strings.Join(proc.Limiters, ", "))
			}
			notes = append(notes, note+".")
		}
	}
	if c.TruePeakDBTP.Delta != nil && *c.TruePeakDBTP.Delta > 0.5 {
		note := fmt.Sprintf("True peak (%s dBTP) exceeds the %s ceiling (%s dBTP)", lufsText(c.TruePeakDBTP.Song), target.Name, lufsText(c.TruePeakDBTP.Reference))
		if len(proc.Limiters) > 0 {
			note += fmt.Sprintf("; lower the ceiling of master limiter %s", strings.Join(proc.Limiters, ", "))
		} else {
			note += "; the score has no master limiter"
		}
		notes = append(notes, note+".")
	}
	if c.LoudnessRangeLU.Delta != nil {
		d := *c.LoudnessRangeLU.Delta
		if d <= -2.0 {
			note := fmt.Sprintf("Loudness range is %.1f LU narrower than the %s target (%s vs %s LU)", -d, target.Name, lufsText(c.LoudnessRangeLU.Song), lufsText(c.LoudnessRangeLU.Reference))
			if what := proc.describe(); what != "" {
				note += "; the score's " + what + " can narrow it, and easing them can widen it"
			}
			notes = append(notes, note+".")
		} else if d >= 2.5 {
			note := fmt.Sprintf("Loudness range is %.1f LU wider than the %s target (%s vs %s LU)", d, target.Name, lufsText(c.LoudnessRangeLU.Song), lufsText(c.LoudnessRangeLU.Reference))
			if len(proc.Compressors) > 0 {
				label := "compressor"
				if len(proc.Compressors) > 1 {
					label = "compressors"
				}
				note += fmt.Sprintf("; the score's %s %s can narrow it", label, strings.Join(proc.Compressors, ", "))
			}
			notes = append(notes, note+".")
		}
	}

	if len(c.Bands) == numBands {
		lowWeightTilt := (c.Bands[0].TiltDeltaDB + c.Bands[1].TiltDeltaDB) / 2
		upperTilt := (c.Bands[4].TiltDeltaDB + c.Bands[5].TiltDeltaDB) / 2
		lowVsUpper := lowWeightTilt - upperTilt
		// The sub and low bands each carry their own note below. A weight note
		// that points the other way for the same bands would contradict it.
		leanerBand := c.Bands[0].TiltDeltaDB <= -3.0 || c.Bands[1].TiltDeltaDB <= -3.0
		hotterBand := c.Bands[0].TiltDeltaDB >= 3.0 || c.Bands[1].TiltDeltaDB >= 3.0
		if lowVsUpper <= -3.0 && !hotterBand {
			notes = append(notes, fmt.Sprintf("Sub and low weigh %.1f dB less against mid and presence than in the %s target.", -lowVsUpper, target.Name))
		} else if lowVsUpper >= 3.0 && !leanerBand {
			notes = append(notes, fmt.Sprintf("Sub and low weigh %.1f dB more against mid and presence than in the %s target.", lowVsUpper, target.Name))
		}
	}

	bands := append([]ReferenceBandDelta(nil), c.Bands...)
	sort.SliceStable(bands, func(i, j int) bool {
		return math.Abs(bands[i].TiltDeltaDB) > math.Abs(bands[j].TiltDeltaDB)
	})
	addedBand := 0
	for _, b := range bands {
		if math.Abs(b.TiltDeltaDB) < 3.0 || addedBand >= 2 {
			continue
		}
		if b.TiltDeltaDB < 0 {
			notes = append(notes, fmt.Sprintf("Tonal balance: %s (%.0f-%.0f Hz) is %.1f dB leaner than the %s target.", b.Band, b.LowHz, b.HighHz, -b.TiltDeltaDB, target.Name))
		} else {
			notes = append(notes, fmt.Sprintf("Tonal balance: %s (%.0f-%.0f Hz) is %.1f dB hotter than the %s target.", b.Band, b.LowHz, b.HighHz, b.TiltDeltaDB, target.Name))
		}
		addedBand++
	}

	if c.CentroidHz.Song != nil && c.CentroidHz.Reference != nil && *c.CentroidHz.Reference > 0 {
		songC, refC := *c.CentroidHz.Song, *c.CentroidHz.Reference
		if songC > refC*1.35 && songC-refC >= 400 {
			notes = append(notes, fmt.Sprintf("Spectral centroid is %.0f Hz, above the %.0f Hz of the %s target.", songC, refC, target.Name))
		} else if songC < refC*0.65 && refC-songC >= 350 {
			notes = append(notes, fmt.Sprintf("Spectral centroid is %.0f Hz, below the %.0f Hz of the %s target.", songC, refC, target.Name))
		}
	}

	if c.StereoCorrelation.Delta != nil && math.Abs(*c.StereoCorrelation.Delta) >= 0.15 {
		d := *c.StereoCorrelation.Delta
		if d > 0 {
			notes = append(notes, fmt.Sprintf("Stereo image is narrower than the %s target (correlation %.2f vs %.2f).", target.Name, *c.StereoCorrelation.Song, *c.StereoCorrelation.Reference))
		} else {
			notes = append(notes, fmt.Sprintf("Stereo image is wider than the %s target (correlation %.2f vs %.2f).", target.Name, *c.StereoCorrelation.Song, *c.StereoCorrelation.Reference))
		}
	}

	if len(notes) == 0 {
		notes = append(notes, fmt.Sprintf("Close overall match to the %s target in loudness, dynamics, tonal balance, and stereo width.", target.Name))
	}
	return notes
}
