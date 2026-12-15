// Package wavmeter measures loudness, peaks, level and DC of any PCM or float
// WAV file and any FLAC file. It streams the samples in blocks into
// kernel/loudness, so memory use does not depend on the file length.
//
// Measurement code never feeds audio back, so it uses the math package.
package wavmeter

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/mewkiz/flac"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/loudness"
)

// Schema names the report document.
const Schema = "cicada.measure.v1"

// Error codes carried by *Error.
const (
	CodeNotFound              = "file_not_found"
	CodeUnknownFormat         = "unknown_format"
	CodeInvalidWAV            = "invalid_wav"
	CodeInvalidFLAC           = "invalid_flac"
	CodeUnsupportedSampleRate = "unsupported_sample_rate"
	CodeUnsupportedChannels   = "unsupported_channels"
	CodeNonFinite             = "non_finite_sample"
	CodeReadFailed            = "read_failed"
	CodeInvalidRegion         = "invalid_region"
)

// Error is a measurement failure with a stable code.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func fail(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Report is the cicada.measure.v1 result for one file. Every measurement is a
// pointer: a value that cannot be measured is null, never 0.
type Report struct {
	Path              string     `json:"path"`
	Format            string     `json:"format,omitempty"`
	Encoding          string     `json:"encoding,omitempty"`
	SampleRate        int        `json:"sample_rate,omitempty"`
	BitDepth          int        `json:"bit_depth,omitempty"`
	Channels          int        `json:"channels,omitempty"`
	Frames            *int64     `json:"frames"`
	DurationSeconds   *float64   `json:"duration_seconds"`
	IntegratedLUFS    *float64   `json:"integrated_lufs"`
	LoudnessRangeLU   *float64   `json:"loudness_range_lu"`
	MaxMomentaryLUFS  *float64   `json:"max_momentary_lufs"`
	MaxShortTermLUFS  *float64   `json:"max_short_term_lufs"`
	TruePeakDBTP      *float64   `json:"true_peak_dbtp"`
	SamplePeakDBFS    *float64   `json:"sample_peak_dbfs"`
	RMSDBFS           *float64   `json:"rms_dbfs"`
	PLRDB             *float64   `json:"plr_db"`
	CrestFactorDB     *float64   `json:"crest_factor_db"`
	MaxBurstDB        *float64   `json:"max_burst_db"`
	BurstAtSeconds    *float64   `json:"burst_at_seconds"`
	BurstRMSDBFS      *float64   `json:"burst_rms_dbfs"`
	MaxMonoLossDB     *float64   `json:"max_mono_loss_db"`
	MonoLossAtSeconds *float64   `json:"mono_loss_at_seconds"`
	MonoLossRMSDBFS   *float64   `json:"mono_loss_rms_dbfs"`
	DCDBFS            []*float64 `json:"dc_dbfs"`
	ClippedSamples    *int64     `json:"clipped_samples"`
	Silent            *bool      `json:"silent"`
	Error             *Error     `json:"error,omitempty"`
}

const blockFrames = 4096

// accumulator collects the per-file statistics that the loudness meter does
// not report: per-channel DC, clipped samples and the all-zero test.
type accumulator struct {
	meter    *loudness.Meter
	dynamics dynamics
	channels int
	left     []float32
	right    []float32
	n        int
	sum      [2]float64
	sumSq    float64
	frames   int64
	clipped  int64
	nonZero  bool
	bad      bool
}

func newAccumulator(rate, channels int) (*accumulator, error) {
	m, err := loudness.New(rate)
	if err != nil {
		return nil, fail(CodeUnsupportedSampleRate, "sample rate %d Hz is not supported: the meter reads 44100, 48000 and 96000 Hz", rate)
	}
	return &accumulator{meter: m, dynamics: dynamics{hop: rate / 20}, channels: channels, left: make([]float32, blockFrames), right: make([]float32, blockFrames)}, nil
}

// add takes one frame. clipped says that a channel sample sits at full scale.
func (a *accumulator) add(l, r float32, clipL, clipR bool) error {
	if !finite(l) || !finite(r) {
		return fail(CodeNonFinite, "the file holds a non-finite sample at frame %d", a.frames)
	}
	a.left[a.n], a.right[a.n] = l, r
	a.n++
	a.frames++
	a.sum[0] += float64(l)
	leftPower := float64(float64(l) * float64(l))
	a.sumSq += leftPower
	d := &a.dynamics
	if clipL {
		a.clipped++
	}
	if a.channels == 2 {
		a.sum[1] += float64(r)
		rightPower := float64(float64(r) * float64(r))
		a.sumSq += rightPower
		// Sum the pair first. Identical channels then accumulate exactly
		// twice the folded power, even for a zero-dB mono loss limit.
		d.stereo += leftPower + rightPower
		fold := (float64(l) + float64(r)) * .5
		d.mono += float64(fold * fold)
		if clipR {
			a.clipped++
		}
	} else {
		d.stereo += leftPower
	}
	d.frames++
	if d.frames == d.hop {
		d.finishHop(a.channels)
	}
	if l != 0 || (a.channels == 2 && r != 0) {
		a.nonZero = true
	}
	if a.n == blockFrames {
		return a.flush()
	}
	return nil
}

func finite(x float32) bool { return !math.IsNaN(float64(x)) && !math.IsInf(float64(x), 0) }

func (a *accumulator) flush() error {
	if a.n == 0 {
		return nil
	}
	err := a.meter.ProcessBlock(a.left[:a.n], a.right[:a.n])
	a.n = 0
	if err != nil {
		return fail(CodeNonFinite, "%v", err)
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

// db converts a linear amplitude; zero or non-finite is unmeasurable.
func dbOrNil(x float64) *float64 {
	if x <= 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return ptr(20 * detmath.Log10(x))
}

func finiteOrNil(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return ptr(x)
}

func (a *accumulator) finish(rep *Report) error {
	if err := a.flush(); err != nil {
		return err
	}
	// Finish drains the meter's true-peak detector with trailing zeros, so
	// a peak in the file's last frames is measured against the silence
	// after the file instead of being skipped; duration and RMS are the
	// file's own, unaffected by the drain.
	if err := a.meter.Finish(); err != nil {
		return fail(CodeNonFinite, "%v", err)
	}
	rep.Frames = ptr(a.frames)
	rep.DurationSeconds = ptr(float64(a.frames) / float64(rep.SampleRate))
	rep.ClippedSamples = ptr(a.clipped)
	rep.Silent = ptr(!a.nonZero)
	rep.DCDBFS = make([]*float64, a.channels)
	if a.frames == 0 || !a.nonZero {
		return nil
	}
	rep.MaxBurstDB, rep.BurstAtSeconds, rep.BurstRMSDBFS = a.dynamics.burst.report()
	rep.MaxMonoLossDB, rep.MonoLossAtSeconds, rep.MonoLossRMSDBFS = a.dynamics.loss.report()
	res := a.meter.Metrics()
	rate := float64(rep.SampleRate)
	// Integrated loudness needs one 400 ms block; the range and the
	// short-term maximum need 3 s. Shorter files report null.
	rep.IntegratedLUFS = finiteOrNil(res.IntegratedLUFS)
	rep.MaxMomentaryLUFS = finiteOrNil(res.MaxMomentaryLUFS)
	rep.MaxShortTermLUFS = finiteOrNil(res.MaxShortTermLUFS)
	if float64(a.frames) >= 3*rate && rep.IntegratedLUFS != nil {
		rep.LoudnessRangeLU = finiteOrNil(res.LoudnessRange)
	}
	rep.TruePeakDBTP = finiteOrNil(res.TruePeakDBTP)
	rep.SamplePeakDBFS = finiteOrNil(res.SamplePeakDBFS)
	rms := math.Sqrt(a.sumSq / (float64(a.channels) * float64(a.frames)))
	rep.RMSDBFS = dbOrNil(rms)
	if rep.TruePeakDBTP != nil && rep.IntegratedLUFS != nil {
		rep.PLRDB = ptr(*rep.TruePeakDBTP - *rep.IntegratedLUFS)
	}
	if rep.SamplePeakDBFS != nil && rep.RMSDBFS != nil {
		rep.CrestFactorDB = ptr(*rep.SamplePeakDBFS - *rep.RMSDBFS)
	}
	for ch := 0; ch < a.channels; ch++ {
		rep.DCDBFS[ch] = dbOrNil(math.Abs(a.sum[ch] / float64(a.frames)))
	}
	return nil
}

// MeasureFile measures one WAV or FLAC file. On failure the returned Report
// holds the path and any fields read before the failure, and the error is an
// *Error with a stable code.
func MeasureFile(path string) (Report, error) {
	return measureCut(path, nil)
}

// region is a half-open range of frames, [start, end).
type region struct{ start, end int64 }

// MeasureRegion measures the half-open frame range [start, end) of one WAV or
// FLAC file, as MeasureFile measures a file cut to that range: the report's
// frame count and duration are those of the range, and the meter sees only its
// samples. A range that is empty, negative or past the file's end fails with
// code invalid_region.
func MeasureRegion(path string, start, end int64) (Report, error) {
	return measureCut(path, &region{start, end})
}

func (r *region) check(frames int64) error {
	if r != nil && (r.start < 0 || r.end <= r.start || r.end > frames) {
		return fail(CodeInvalidRegion, "the frame range %d to %d is not inside the file's %d frames", r.start, r.end, frames)
	}
	return nil
}

func measureCut(path string, cut *region) (Report, error) {
	rep := Report{Path: path, DCDBFS: []*float64{}}
	f, err := os.Open(path)
	if err != nil {
		e := fail(CodeNotFound, "cannot open %s: %v", path, err)
		rep.Error = e
		return rep, e
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		e := fail(CodeUnknownFormat, "%s is shorter than 4 bytes; expected a WAV or FLAC file", path)
		rep.Error = e
		return rep, e
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		e := fail(CodeReadFailed, "%v", err)
		rep.Error = e
		return rep, e
	}
	switch string(magic[:]) {
	case "RIFF":
		err = measureWAV(f, &rep, cut)
	case "fLaC":
		err = measureFLAC(f, &rep, cut)
	default:
		err = fail(CodeUnknownFormat, "%s is neither a WAV (RIFF) nor a FLAC file", path)
	}
	if err != nil {
		var me *Error
		if !errors.As(err, &me) {
			me = fail(CodeReadFailed, "%v", err)
		}
		rep.Error = me
		return rep, me
	}
	return rep, nil
}

func measureWAV(f *os.File, rep *Report, cut *region) error {
	h, err := audioasset.ReadWAVHeader(f)
	if err != nil {
		return fail(CodeInvalidWAV, "%v", err)
	}
	rep.Format, rep.Encoding = "wav", h.Encoding
	rep.SampleRate, rep.BitDepth, rep.Channels = h.RateHz, h.BitDepth, h.Channels
	acc, err := newAccumulator(h.RateHz, h.Channels)
	if err != nil {
		return err
	}
	width := h.BitDepth / 8
	align := width * h.Channels
	first, count := int64(0), h.Frames
	if err := cut.check(h.Frames); err != nil {
		return err
	}
	if cut != nil {
		first, count = cut.start, cut.end-cut.start
	}
	if _, err := f.Seek(h.DataOffset+first*int64(align), io.SeekStart); err != nil {
		return fail(CodeReadFailed, "%v", err)
	}
	r := bufio.NewReaderSize(f, 1<<16)
	buf := make([]byte, align*blockFrames)
	sample := func(b []byte) (float32, bool) {
		switch {
		case h.Encoding == "float":
			v := math.Float32frombits(binary.LittleEndian.Uint32(b))
			return v, v >= 1 || v <= -1
		case h.BitDepth == 16:
			v := int16(binary.LittleEndian.Uint16(b))
			return float32(v) / 32768, v == math.MaxInt16 || v == math.MinInt16
		case h.BitDepth == 24:
			v := int32(b[0])<<8 | int32(b[1])<<16 | int32(int8(b[2]))<<24
			v >>= 8
			return float32(v) / 8388608, v == 8388607 || v == -8388608
		default:
			v := int32(binary.LittleEndian.Uint32(b))
			return float32(float64(v) / 2147483648), v == math.MaxInt32 || v == math.MinInt32
		}
	}
	for remaining := count; remaining > 0; {
		n := int64(blockFrames)
		if remaining < n {
			n = remaining
		}
		chunk := buf[:int(n)*align]
		if _, err := io.ReadFull(r, chunk); err != nil {
			return fail(CodeReadFailed, "the data chunk ends early: %v", err)
		}
		for i := 0; i < int(n); i++ {
			frame := chunk[i*align:]
			l, cl := sample(frame)
			var rv float32
			var cr bool
			if h.Channels == 2 {
				rv, cr = sample(frame[width:])
			}
			if err := acc.add(l, rv, cl, cr); err != nil {
				return err
			}
		}
		remaining -= n
	}
	return acc.finish(rep)
}

func measureFLAC(f *os.File, rep *Report, cut *region) error {
	stream, err := flac.New(f)
	if err != nil {
		return fail(CodeInvalidFLAC, "%v", err)
	}
	info := stream.Info
	rep.Format, rep.Encoding = "flac", "flac"
	rep.SampleRate, rep.BitDepth, rep.Channels = int(info.SampleRate), int(info.BitsPerSample), int(info.NChannels)
	if rep.Channels < 1 || rep.Channels > 2 {
		return fail(CodeUnsupportedChannels, "the file has %d channels; the meter reads 1 or 2", rep.Channels)
	}
	if info.BitsPerSample < 4 || info.BitsPerSample > 32 {
		return fail(CodeInvalidFLAC, "bits per sample %d is outside 4 to 32", info.BitsPerSample)
	}
	if cut != nil && info.NSamples > 0 {
		if err := cut.check(int64(info.NSamples)); err != nil {
			return err
		}
	}
	acc, err := newAccumulator(rep.SampleRate, rep.Channels)
	if err != nil {
		return err
	}
	var index int64 // the frame number of the next sample
	bits := int(info.BitsPerSample)
	denominator := math.Ldexp(1, bits-1)
	maxCode, minCode := int32(int64(denominator)-1), int32(-int64(denominator))
	for {
		frame, err := stream.ParseNext()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(CodeInvalidFLAC, "%v", err)
		}
		// A frame header may say "from STREAMINFO" (0 for the rate or the depth).
		frameRate, frameBits := int(frame.SampleRate), int(frame.BitsPerSample)
		if frameRate == 0 {
			frameRate = rep.SampleRate
		}
		if frameBits == 0 {
			frameBits = bits
		}
		if len(frame.Subframes) != rep.Channels || frameBits != bits || frameRate != rep.SampleRate {
			return fail(CodeInvalidFLAC, "a frame changes the channel count, bit depth or sample rate")
		}
		n := len(frame.Subframes[0].Samples)
		for ch := 1; ch < rep.Channels; ch++ {
			if len(frame.Subframes[ch].Samples) != n {
				return fail(CodeInvalidFLAC, "channel lengths differ inside a frame")
			}
		}
		for i := 0; i < n; i++ {
			at := index
			index++
			if cut != nil && at < cut.start {
				continue
			}
			if cut != nil && at >= cut.end {
				break
			}
			lv := frame.Subframes[0].Samples[i]
			var rv int32
			if rep.Channels == 2 {
				rv = frame.Subframes[1].Samples[i]
			}
			if err := acc.add(float32(float64(lv)/denominator), float32(float64(rv)/denominator),
				lv == maxCode || lv == minCode, rep.Channels == 2 && (rv == maxCode || rv == minCode)); err != nil {
				return err
			}
		}
		if cut != nil && index > cut.end {
			break
		}
	}
	if cut != nil && index < cut.end {
		return fail(CodeInvalidRegion, "the frame range %d to %d is not inside the file's %d frames", cut.start, cut.end, index)
	}
	return acc.finish(rep)
}
