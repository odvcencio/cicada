// Package mastercheck measures stereo WAV masters and reports a conservative
// static gain recommendation. It never modifies the input.
package mastercheck

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/loudness"
)

const Schema = "cicada.mastercheck.v1"

const (
	blockFrames    = 4096
	maxSections    = 120
	sectionSeconds = 5
)

// Warning describes a condition that may need a change to the mix or master.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Section measures a contiguous part of the file. Peak is the sample peak.
// Mono loss compares the average stereo channel power with the power of (L+R)/2.
type Section struct {
	StartSeconds     float64  `json:"start_seconds"`
	EndSeconds       float64  `json:"end_seconds"`
	RMSDBFS          *float64 `json:"rms_dbfs"`
	SamplePeakDBFS   *float64 `json:"sample_peak_dbfs"`
	PhaseCorrelation *float64 `json:"phase_correlation"`
	MonoLossDB       *float64 `json:"mono_loss_db"`
}

// Report uses null for measurements that cannot be made, including silence
// and integrated loudness of audio shorter than the meter's 400 ms gate.
// Gain values predict a linear gain change. Measure the resulting file again.
type Report struct {
	Bands            []Band    `json:"bands,omitempty"`
	Schema           string    `json:"schema"`
	SampleRate       int       `json:"sample_rate"`
	BitDepth         int       `json:"bit_depth"`
	Encoding         string    `json:"encoding"`
	Channels         int       `json:"channels"`
	Frames           int64     `json:"frames"`
	DurationSeconds  float64   `json:"duration_seconds"`
	TargetLUFS       float64   `json:"target_lufs"`
	CeilingDBTP      float64   `json:"ceiling_dbtp"`
	Silent           bool      `json:"silent"`
	IntegratedLUFS   *float64  `json:"integrated_lufs"`
	LoudnessRangeLU  *float64  `json:"loudness_range_lu"`
	LRAStable        bool      `json:"lra_stable"`
	TruePeakDBTP     *float64  `json:"true_peak_dbtp"`
	SamplePeakDBFS   *float64  `json:"sample_peak_dbfs"`
	RMSDBFS          *float64  `json:"rms_dbfs"`
	CrestFactorDB    *float64  `json:"crest_factor_db"`
	PLRDB            *float64  `json:"plr_db"`
	HeadroomDB       *float64  `json:"headroom_db"`
	CeilingMarginDB  *float64  `json:"ceiling_margin_db"`
	PhaseCorrelation *float64  `json:"phase_correlation"`
	MidRMSDBFS       *float64  `json:"mid_rms_dbfs"`
	SideRMSDBFS      *float64  `json:"side_rms_dbfs"`
	SideToMidDB      *float64  `json:"side_to_mid_db"`
	MonoLossDB       *float64  `json:"mono_loss_db"`
	ClippedSamples   int64     `json:"clipped_samples"`
	RequestedGainDB  *float64  `json:"requested_gain_db"`
	SafeGainDB       *float64  `json:"safe_gain_db"`
	TargetReachable  *bool     `json:"target_reachable"`
	Warnings         []Warning `json:"warnings"`
	Sections         []Section `json:"sections"`
}

func ptr[T any](v T) *T { return &v }

func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func amplitudeDB(v float64) *float64 {
	if v <= 0 {
		return nil
	}
	return finite(20 * detmath.Log10(v))
}

// stats tracks unweighted channel power and the mid/side fold. The
// uncentered correlation measures waveform similarity, including any DC.
type stats struct {
	frames                        int64
	left, right, cross, mid, side float64
	peak                          float64
}

func (s *stats) add(l, r float64) {
	s.frames++
	s.left += float64(l * l)
	s.right += float64(r * r)
	s.cross += float64(l * r)
	m, d := (l+r)*0.5, (l-r)*0.5
	s.mid += float64(m * m)
	s.side += float64(d * d)
	s.peak = max(s.peak, math.Abs(l), math.Abs(r))
}

func (s stats) rms() *float64 {
	if s.frames == 0 {
		return nil
	}
	return amplitudeDB(math.Sqrt((s.left + s.right) / (2 * float64(s.frames))))
}

func (s stats) correlation() *float64 {
	if s.left <= 0 || s.right <= 0 {
		return nil
	}
	return finite(max(-1, min(1, s.cross/math.Sqrt(s.left*s.right))))
}

// The 120 dB floor gives fully cancelling channels a finite loss.
func (s stats) monoLoss() *float64 {
	power := s.mid + s.side
	if power <= 0 {
		return nil
	}
	ratio := max(1e-12, min(1, s.mid/power))
	return finite(-10 * detmath.Log10(ratio))
}

func (s stats) section(start, rate int64) Section {
	return Section{
		StartSeconds: float64(start) / float64(rate),
		EndSeconds:   float64(start+s.frames) / float64(rate),
		RMSDBFS:      s.rms(), SamplePeakDBFS: amplitudeDB(s.peak),
		PhaseCorrelation: s.correlation(), MonoLossDB: s.monoLoss(),
	}
}

// Analyze reads a stereo RIFF WAV at 44.1, 48, or 96 kHz. PCM 16/24/32 and
// IEEE float32, including supported extensible headers, are accepted. Both
// target and ceiling must be finite and in [-120, 0] dB. The reader is
// repositioned during analysis and is left at the end of the audio payload.
func Analyze(ctx context.Context, r io.ReadSeeker, targetLUFS, ceilingDBTP float64) (Report, error) {
	return analyze(ctx, r, targetLUFS, ceilingDBTP, true)
}

// Levels skips frequency analysis for latency-sensitive playback matching.
func Levels(ctx context.Context, r io.ReadSeeker, targetLUFS, ceilingDBTP float64) (Report, error) {
	return analyze(ctx, r, targetLUFS, ceilingDBTP, false)
}

func analyze(ctx context.Context, r io.ReadSeeker, targetLUFS, ceilingDBTP float64, withBands bool) (Report, error) {
	var empty Report
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if math.IsNaN(targetLUFS) || math.IsInf(targetLUFS, 0) || targetLUFS < -120 || targetLUFS > 0 ||
		math.IsNaN(ceilingDBTP) || math.IsInf(ceilingDBTP, 0) || ceilingDBTP < -120 || ceilingDBTP > 0 {
		return empty, fmt.Errorf("target LUFS and ceiling dBTP must be finite and between -120 and 0")
	}
	h, err := audioasset.ReadWAVHeader(r)
	if err != nil {
		return empty, fmt.Errorf("invalid WAV: %w", err)
	}
	if h.Channels != 2 {
		return empty, fmt.Errorf("master analysis requires stereo WAV, got %d channels", h.Channels)
	}
	meter, err := loudness.New(h.RateHz)
	if err != nil {
		return empty, fmt.Errorf("unsupported sample rate %d Hz: %w", h.RateHz, err)
	}
	if _, err := r.Seek(h.DataOffset, io.SeekStart); err != nil {
		return empty, fmt.Errorf("seek to WAV data: %w", err)
	}

	report := Report{
		Schema: Schema, SampleRate: h.RateHz, BitDepth: h.BitDepth, Encoding: h.Encoding,
		Channels: h.Channels, Frames: h.Frames, DurationSeconds: float64(h.Frames) / float64(h.RateHz),
		TargetLUFS: targetLUFS, CeilingDBTP: ceilingDBTP,
		Warnings: []Warning{}, Sections: []Section{},
	}
	// Increase the window in 5-second increments for long files.
	base := int64(h.RateHz) * sectionSeconds
	window := base * max(int64(1), (h.Frames+base*maxSections-1)/(base*maxSections))
	width := h.BitDepth / 8
	align := width * 2
	buf := make([]byte, align*blockFrames)
	var spectrum *bandMeter
	if withBands {
		spectrum, err = newBandMeter(h.RateHz)
		if err != nil {
			return empty, err
		}
	}
	var all, part stats
	var sectionStart int64
	for remaining := h.Frames; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		n := min(int64(blockFrames), remaining)
		block := buf[:int(n)*align]
		if _, err := io.ReadFull(r, block); err != nil {
			return empty, fmt.Errorf("read WAV data: %w", err)
		}
		for i := int64(0); i < n; i++ {
			frame := block[int(i)*align:]
			l, cl := decode(frame, h.Encoding, h.BitDepth)
			rv, cr := decode(frame[width:], h.Encoding, h.BitDepth)
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(rv) || math.IsInf(rv, 0) {
				return empty, fmt.Errorf("non-finite sample at frame %d", all.frames)
			}
			if cl {
				report.ClippedSamples++
			}
			if cr {
				report.ClippedSamples++
			}
			if !meter.ProcessSample(float32(l), float32(rv)) {
				return empty, fmt.Errorf("loudness meter rejected frame %d", all.frames)
			}
			if spectrum != nil {
				spectrum.add(l, rv)
			}
			all.add(l, rv)
			part.add(l, rv)
			if part.frames == window {
				report.Sections = append(report.Sections, part.section(sectionStart, int64(h.RateHz)))
				sectionStart += part.frames
				part = stats{}
			}
		}
		remaining -= n
	}
	if part.frames > 0 {
		report.Sections = append(report.Sections, part.section(sectionStart, int64(h.RateHz)))
	}
	if err := meter.Finish(); err != nil {
		return empty, fmt.Errorf("finish loudness measurement: %w", err)
	}
	result := meter.Metrics()
	report.Silent = all.peak == 0
	report.IntegratedLUFS = finite(result.IntegratedLUFS)
	if report.IntegratedLUFS != nil && h.Frames >= int64(h.RateHz)*3 {
		report.LoudnessRangeLU = finite(result.LoudnessRange)
		report.LRAStable = result.LRAStable
	}
	report.TruePeakDBTP = finite(result.TruePeakDBTP)
	report.SamplePeakDBFS = amplitudeDB(all.peak)
	report.RMSDBFS = all.rms()
	report.PhaseCorrelation = all.correlation()
	report.MonoLossDB = all.monoLoss()
	report.MidRMSDBFS = amplitudeDB(math.Sqrt(all.mid / float64(all.frames)))
	report.SideRMSDBFS = amplitudeDB(math.Sqrt(all.side / float64(all.frames)))
	if all.mid > 0 && all.side > 0 {
		report.SideToMidDB = finite(10 * detmath.Log10(all.side/all.mid))
	}
	if report.SamplePeakDBFS != nil && report.RMSDBFS != nil {
		report.CrestFactorDB = ptr(*report.SamplePeakDBFS - *report.RMSDBFS)
	}
	if report.TruePeakDBTP != nil {
		report.HeadroomDB = ptr(-*report.TruePeakDBTP)
		report.CeilingMarginDB = ptr(ceilingDBTP - *report.TruePeakDBTP)
		if report.IntegratedLUFS != nil {
			report.PLRDB = ptr(*report.TruePeakDBTP - *report.IntegratedLUFS)
			requested := targetLUFS - *report.IntegratedLUFS
			allowed := *report.CeilingMarginDB
			report.RequestedGainDB = ptr(requested)
			report.SafeGainDB = ptr(min(requested, allowed))
			report.TargetReachable = ptr(requested <= allowed)
		}
	}
	warn := func(code, message string) {
		report.Warnings = append(report.Warnings, Warning{Code: code, Message: message})
	}
	if report.Silent {
		warn("silent", "The file contains only zero samples. Check the source and routing.")
	} else if report.IntegratedLUFS == nil {
		warn("loudness_unavailable", "Integrated loudness could not be measured. Check the duration and level before setting gain.")
	}
	if report.ClippedSamples > 0 {
		warn("clipped_samples", "Samples reach or exceed full scale. Reduce levels before the final output and check for distortion.")
	}
	if report.CeilingMarginDB != nil && *report.CeilingMarginDB < 0 {
		warn("ceiling_exceeded", "True peak exceeds the ceiling. Reduce output gain or control peaks before delivery.")
	}
	if report.TargetReachable != nil && !*report.TargetReachable {
		warn("target_limited", "Static gain cannot reach the target within the peak ceiling. Reduce peaks or accept a quieter target, then measure again.")
	}
	if report.MonoLossDB != nil && *report.MonoLossDB > 6 {
		warn("mono_cancellation", "The mono fold loses substantial level. Check stereo effects and polarity on a mono monitor.")
	}
	if spectrum != nil {
		report.Bands = spectrum.finish()
		for _, b := range report.Bands {
			if b.SharePercent != nil && *b.SharePercent >= 1 && b.MonoLossDB != nil && *b.MonoLossDB > 6 {
				warn("band_mono_loss", fmt.Sprintf("The %d–%d Hz range loses %.1f dB in mono. Check the stereo width and polarity of parts in this range.", b.LowHz, b.HighHz, *b.MonoLossDB))
			}
		}
	}
	return report, nil
}

// decode returns the sample and whether its source code is at full scale.
func decode(b []byte, encoding string, bits int) (float64, bool) {
	if encoding == "float" {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
		return v, v >= 1 || v <= -1
	}
	switch bits {
	case 16:
		v := int16(binary.LittleEndian.Uint16(b))
		return float64(v) / 32768, v == math.MinInt16 || v == math.MaxInt16
	case 24:
		v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
		return float64(v) / 8388608, v == -8388608 || v == 8388607
	default:
		v := int32(binary.LittleEndian.Uint32(b))
		return float64(v) / 2147483648, v == math.MinInt32 || v == math.MaxInt32
	}
}
