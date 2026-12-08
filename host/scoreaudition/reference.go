package scoreaudition

import (
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strings"

	"m31labs.dev/cicada/kernel/loudness"
)

// ReferenceError reports an unreadable or unsupported reference WAV passed to Options.Against.
type ReferenceError struct{ Err error }

func (e *ReferenceError) Error() string { return e.Err.Error() }
func (e *ReferenceError) Unwrap() error { return e.Err }

// ReferenceMetric compares one scalar metric between the song and a reference WAV.
type ReferenceMetric struct {
	Song      *float64 `json:"song"`
	Reference *float64 `json:"reference"`
	Delta     *float64 `json:"delta"` // song - reference
	Unit      string   `json:"unit,omitempty"`
}

// ReferenceBandDelta compares one frequency band between song and reference.
// TiltDeltaDB removes overall loudness offset so tonal balance can be compared directly.
type ReferenceBandDelta struct {
	Band                string  `json:"band"`
	LowHz               float64 `json:"low_hz"`
	HighHz              float64 `json:"high_hz"`
	SongDBFS            float64 `json:"song_dbfs"`
	ReferenceDBFS       float64 `json:"reference_dbfs"`
	DeltaDB             float64 `json:"delta_db"`
	SongRelativeDB      float64 `json:"song_relative_db"`
	ReferenceRelativeDB float64 `json:"reference_relative_db"`
	TiltDeltaDB         float64 `json:"tilt_delta_db"`
}

// ReferenceComparison describes how the rendered song compares against an external reference WAV.
type ReferenceComparison struct {
	Path              string               `json:"path"`
	SampleRate        int                  `json:"sample_rate"`
	DurationS         float64              `json:"duration_s"`
	IntegratedLUFS    ReferenceMetric      `json:"integrated_lufs"`
	LoudnessRangeLU   ReferenceMetric      `json:"loudness_range_lu"`
	TruePeakDBTP      ReferenceMetric      `json:"true_peak_dbtp"`
	CentroidHz        ReferenceMetric      `json:"centroid_hz"`
	StereoCorrelation ReferenceMetric      `json:"stereo_correlation"`
	MonoVsStereoDB    ReferenceMetric      `json:"mono_vs_stereo_db"`
	Bands             []ReferenceBandDelta `json:"bands"`
	Notes             []string             `json:"notes,omitempty"`
}

type signalProfile struct {
	integratedLUFS *float64
	lraLU          *float64
	truePeakDBTP   float64
	centroidHz     *float64
	corr           *float64
	monoVsStereoDB float64
	bandsDB        [numBands]float64
	rmsDB          float64
}

func compareReference(mix stereo, rate int, songLoudness *LoudnessReport, refPath string) (*ReferenceComparison, error) {
	refSig, refRate, err := readAnyWAV(refPath)
	if err != nil {
		return nil, &ReferenceError{Err: err}
	}
	if refSig.Len() == 0 {
		return nil, &ReferenceError{Err: fmt.Errorf("%s: reference WAV is empty", refPath)}
	}

	songProf, err := measureSignalProfile(mix, rate, songLoudness)
	if err != nil {
		return nil, err
	}
	refProf, err := measureSignalProfile(refSig, refRate, nil)
	if err != nil {
		return nil, err
	}

	comp := &ReferenceComparison{
		Path:              refPath,
		SampleRate:        refRate,
		DurationS:         round(float64(refSig.Len())/float64(refRate), 2),
		IntegratedLUFS:    diffMetric(songProf.integratedLUFS, refProf.integratedLUFS, "LUFS", 1),
		LoudnessRangeLU:   diffMetric(songProf.lraLU, refProf.lraLU, "LU", 1),
		TruePeakDBTP:      diffMetric(&songProf.truePeakDBTP, &refProf.truePeakDBTP, "dBTP", 1),
		CentroidHz:        diffMetric(songProf.centroidHz, refProf.centroidHz, "Hz", 0),
		StereoCorrelation: diffMetric(songProf.corr, refProf.corr, "", 2),
		MonoVsStereoDB:    diffMetric(&songProf.monoVsStereoDB, &refProf.monoVsStereoDB, "dB", 1),
		Bands:             make([]ReferenceBandDelta, numBands),
	}

	for b := 0; b < numBands; b++ {
		songRel := songProf.bandsDB[b] - songProf.rmsDB
		refRel := refProf.bandsDB[b] - refProf.rmsDB
		comp.Bands[b] = ReferenceBandDelta{
			Band:                bandNames[b],
			LowHz:               bandEdgesHz[b],
			HighHz:              bandEdgesHz[b+1],
			SongDBFS:            round(songProf.bandsDB[b], 1),
			ReferenceDBFS:       round(refProf.bandsDB[b], 1),
			DeltaDB:             round(songProf.bandsDB[b]-refProf.bandsDB[b], 1),
			SongRelativeDB:      round(songRel, 1),
			ReferenceRelativeDB: round(refRel, 1),
			TiltDeltaDB:         round(songRel-refRel, 1),
		}
	}

	comp.Notes = buildReferenceNotes(comp)
	return comp, nil
}

func measureSignalProfile(sig stereo, rate int, existing *LoudnessReport) (signalProfile, error) {
	prof := signalProfile{
		rmsDB: rmsDB(sig),
	}
	if existing != nil {
		prof.integratedLUFS = existing.IntegratedLUFS
		prof.lraLU = existing.LoudnessRangeLU
		prof.truePeakDBTP = existing.TruePeakDBTP
	} else {
		if m, err := loudness.New(rate); err == nil {
			const block = 4096
			for pos := 0; pos < sig.Len(); pos += block {
				end := min(sig.Len(), pos+block)
				if err := m.ProcessBlock(sig.L[pos:end], sig.R[pos:end]); err != nil {
					return prof, err
				}
			}
			metrics := m.Metrics()
			if metrics.IntegratedLUFS != math.Inf(-1) {
				prof.integratedLUFS = loudnessValue(metrics.IntegratedLUFS)
			}
			if sig.Len() >= shortTermS*rate {
				prof.lraLU = loudnessValue(metrics.LoudnessRange)
			}
			prof.truePeakDBTP = dbFloor(metrics.TruePeakDBTP)
		}
	}

	if st := measureStereo(sig); st != nil {
		prof.corr = st.ChannelCorrelation
		prof.monoVsStereoDB = st.MonoVsStereoDB
	}

	plan := newPlan(specFFT)
	nFrames := sig.Len()/specHopSize + 1
	binHz := float64(rate) / float64(specFFT)
	bandBin := make([]int, specFFT/2+1)
	for k := range bandBin {
		bandBin[k] = -1
		f := float64(k) * binHz
		for b := 0; b < numBands; b++ {
			if f >= bandEdgesHz[b] && (f < bandEdgesHz[b+1] || (b == numBands-1 && f <= bandEdgesHz[b+1])) {
				bandBin[k] = b
				break
			}
		}
	}

	var centNum, centDen float64
	var bandPower [numBands]float64
	var frameCount int
	var sumSq float64
	for i := range plan.window {
		w := plan.window[i]
		sumSq += float64(w * w)
	}
	norm := float64(specFFT) * sumSq
	if norm <= 0 {
		norm = 1
	}

	magFrames(sig, plan, nFrames, func(i int) int { return i*specHopSize - specFFT/2 }, func(_ int, mag []float64) {
		frameCount++
		for k, m := range mag {
			freq := float64(k) * binHz
			centNum += float64(m * freq)
			centDen += m
			if b := bandBin[k]; b >= 0 {
				weight := 2.0
				if k == 0 || k == specFFT/2 {
					weight = 1.0
				}
				pow := float64(m * m)
				bandPower[b] += float64(weight * pow)
			}
		}
	})

	if centDen > 0 {
		c := round(centNum/centDen, 0)
		prof.centroidHz = &c
	}
	if frameCount > 0 {
		scale := 1.0 / float64(float64(frameCount)*norm)
		for b := 0; b < numBands; b++ {
			meanPow := float64(bandPower[b] * scale)
			prof.bandsDB[b] = db(math.Sqrt(math.Max(1e-24, meanPow)))
		}
	} else {
		for b := 0; b < numBands; b++ {
			prof.bandsDB[b] = -120
		}
	}
	return prof, nil
}

func diffMetric(song, ref *float64, unit string, places int) ReferenceMetric {
	m := ReferenceMetric{Unit: unit}
	if song != nil {
		v := round(*song, places)
		m.Song = &v
	}
	if ref != nil {
		v := round(*ref, places)
		m.Reference = &v
	}
	if m.Song != nil && m.Reference != nil {
		d := round(*m.Song-*m.Reference, places)
		m.Delta = &d
	}
	return m
}

func buildReferenceNotes(c *ReferenceComparison) []string {
	var notes []string
	if c.IntegratedLUFS.Delta != nil && math.Abs(*c.IntegratedLUFS.Delta) >= 1.5 {
		d := *c.IntegratedLUFS.Delta
		if d < 0 {
			notes = append(notes, fmt.Sprintf("Song is %.1f LU quieter than the reference (%s vs %s LUFS).", -d, lufsText(c.IntegratedLUFS.Song), lufsText(c.IntegratedLUFS.Reference)))
		} else {
			notes = append(notes, fmt.Sprintf("Song is %.1f LU louder than the reference (%s vs %s LUFS).", d, lufsText(c.IntegratedLUFS.Song), lufsText(c.IntegratedLUFS.Reference)))
		}
	}
	if c.LoudnessRangeLU.Delta != nil && math.Abs(*c.LoudnessRangeLU.Delta) >= 2.0 {
		d := *c.LoudnessRangeLU.Delta
		if d < 0 {
			notes = append(notes, fmt.Sprintf("Song has %.1f LU less dynamic range than the reference.", -d))
		} else {
			notes = append(notes, fmt.Sprintf("Song has %.1f LU wider dynamic range than the reference.", d))
		}
	}

	bands := append([]ReferenceBandDelta(nil), c.Bands...)
	sort.Slice(bands, func(i, j int) bool {
		return math.Abs(bands[i].TiltDeltaDB) > math.Abs(bands[j].TiltDeltaDB)
	})
	addedBand := 0
	for _, b := range bands {
		if math.Abs(b.TiltDeltaDB) < 3.0 || addedBand >= 2 {
			continue
		}
		if b.TiltDeltaDB < 0 {
			notes = append(notes, fmt.Sprintf("Tonal balance: %s (%.0f-%.0f Hz) is %.1f dB leaner than the reference.", b.Band, b.LowHz, b.HighHz, -b.TiltDeltaDB))
		} else {
			notes = append(notes, fmt.Sprintf("Tonal balance: %s (%.0f-%.0f Hz) is %.1f dB hotter than the reference.", b.Band, b.LowHz, b.HighHz, b.TiltDeltaDB))
		}
		addedBand++
	}

	if c.StereoCorrelation.Delta != nil && math.Abs(*c.StereoCorrelation.Delta) >= 0.15 {
		d := *c.StereoCorrelation.Delta
		if d > 0 {
			notes = append(notes, fmt.Sprintf("Stereo image is narrower than the reference (correlation %.2f vs %.2f).", *c.StereoCorrelation.Song, *c.StereoCorrelation.Reference))
		} else {
			notes = append(notes, fmt.Sprintf("Stereo image is wider than the reference (correlation %.2f vs %.2f).", *c.StereoCorrelation.Song, *c.StereoCorrelation.Reference))
		}
	}

	if len(notes) == 0 {
		notes = append(notes, "Close overall match to the reference in loudness, tonal balance, and stereo width.")
	}
	return notes
}

func (r *Report) writeReference(w io.Writer) {
	c := r.Reference
	if c == nil {
		return
	}
	if genre, ok := strings.CutPrefix(c.Path, "builtin:"); ok {
		if t, found := LookupTarget(genre); found {
			fmt.Fprintf(w, "\ntarget comparison (%s — %s):\n", t.Name, t.Summary)
			if ts := r.TargetStyle; ts != nil {
				fmt.Fprintf(w, "  target %s (%s fit for style %s)\n", ts.MixTarget, ts.Fit, ts.Style)
			}
		} else {
			fmt.Fprintf(w, "\ntarget comparison (%s):\n", genre)
		}
	} else {
		fmt.Fprintf(w, "\nreference comparison (%s, %d Hz, %.2f s):\n", filepath.Base(c.Path), c.SampleRate, c.DurationS)
	}
	fmt.Fprintf(w, "  integrated: %s vs %s LUFS (delta %s LU)  LRA: %s vs %s LU  true peak: %s vs %s dBTP\n",
		lufsText(c.IntegratedLUFS.Song), lufsText(c.IntegratedLUFS.Reference), lufsText(c.IntegratedLUFS.Delta),
		lufsText(c.LoudnessRangeLU.Song), lufsText(c.LoudnessRangeLU.Reference),
		lufsText(c.TruePeakDBTP.Song), lufsText(c.TruePeakDBTP.Reference))
	fmt.Fprintf(w, "  centroid: %s vs %s Hz  stereo correlation: %s vs %s  mono vs stereo: %s vs %s dB\n",
		lufsText(c.CentroidHz.Song), lufsText(c.CentroidHz.Reference),
		corrText(c.StereoCorrelation.Song), corrText(c.StereoCorrelation.Reference),
		lufsText(c.MonoVsStereoDB.Song), lufsText(c.MonoVsStereoDB.Reference))
	fmt.Fprintf(w, "  %-10s %10s %7s %7s %7s %7s\n", "band", "Hz", "song", "ref", "delta", "tilt")
	for _, b := range c.Bands {
		fmt.Fprintf(w, "  %-10s %4.0f-%-5.0f %7.1f %7.1f %+7.1f %+7.1f\n", b.Band, b.LowHz, b.HighHz, b.SongDBFS, b.ReferenceDBFS, b.DeltaDB, b.TiltDeltaDB)
	}
	for _, note := range c.Notes {
		fmt.Fprintf(w, "  note: %s\n", note)
	}
}

func corrText(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", *v)
}
