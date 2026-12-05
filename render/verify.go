package render

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/loudness"
	"m31labs.dev/cicada/kernel/mix"
)

type VerifyOptions struct {
	SampleRate      int
	Bits            int
	Bars            int
	From            int
	TailSec         float64
	PeakMaxDB       float64
	DCMaxDB         float64
	CheckLUFS       bool
	LUFSTarget      float64
	LUFSTolerance   float64
	CheckTruePeak   bool
	TruePeakMaxDBTP float64
}

type VerifyReport struct {
	SampleRate       int
	Bars             int
	From             int
	Frames           int64
	Peak             float64
	PeakDB           float64
	TruePeakDBTP     float64
	RMSDBFS          float64
	IntegratedLUFS   float64
	LoudnessRange    float64
	MaxMomentaryLUFS float64
	MaxShortTermLUFS float64
	DC               float64
	DCDB             float64
	DCLeft           float64
	DCRight          float64
	ClippedSamples   int64
	CeilingSamples   int64
	// Measured is true once the signal half has read every sample, so the
	// level fields above hold measurements. A report that failed an earlier
	// check (the header, the timing) has Measured false and zero levels.
	Measured bool
}

// VerifyWAV checks the generated WAV container, musical duration, and signal
// ceilings from the file bytes. The trailing cica chunk carries tempo and bars.
func VerifyWAV(path string, opts VerifyOptions) (VerifyReport, error) {
	var report VerifyReport
	if opts.SampleRate != 44_100 && opts.SampleRate != 48_000 && opts.SampleRate != 96_000 {
		return report, fmt.Errorf("unsupported sample rate")
	}
	if opts.Bits != 16 && opts.Bits != 24 && opts.Bits != 32 || opts.Bars < 1 || opts.Bars > 256 || opts.From < 0 || opts.From+opts.Bars > 256 {
		return report, fmt.Errorf("verify-wav requires 16, 24, or 32 float bits and a bar range within 256 bars")
	}
	if err := checkTail(opts.TailSec); err != nil {
		return report, err
	}
	if opts.CheckLUFS && (math.IsNaN(opts.LUFSTarget) || math.IsInf(opts.LUFSTarget, 0) || math.IsNaN(opts.LUFSTolerance) || math.IsInf(opts.LUFSTolerance, 0) || opts.LUFSTolerance < 0) {
		return report, fmt.Errorf("loudness target and tolerance must be finite, with a non-negative tolerance")
	}
	if opts.CheckTruePeak && (math.IsNaN(opts.TruePeakMaxDBTP) || math.IsInf(opts.TruePeakMaxDBTP, 0)) {
		return report, fmt.Errorf("true-peak ceiling must be finite")
	}
	file, err := os.Open(path)
	if err != nil {
		return report, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return report, err
	}
	if info.Size() < 68 {
		return report, fmt.Errorf("WAV is too short")
	}
	var header [44]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return report, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" || string(header[12:16]) != "fmt " || string(header[36:40]) != "data" {
		return report, fmt.Errorf("unsupported WAV chunk layout")
	}
	get16 := func(start int) uint16 { return binary.LittleEndian.Uint16(header[start : start+2]) }
	get32 := func(start int) uint32 { return binary.LittleEndian.Uint32(header[start : start+4]) }
	frameBytes := opts.Bits / 4
	format := uint16(1)
	if opts.Bits == 32 {
		format = 3
	}
	if get32(4) != uint32(info.Size()-8) || get32(16) != 16 || get16(20) != format || get16(22) != 2 || get32(24) != uint32(opts.SampleRate) || get32(28) != uint32(opts.SampleRate*frameBytes) || get16(32) != uint16(frameBytes) || get16(34) != uint16(opts.Bits) {
		return report, fmt.Errorf("WAV header does not match stereo %d-bit format at %d Hz", opts.Bits, opts.SampleRate)
	}
	dataBytes := int64(get32(40))
	if dataBytes%int64(frameBytes) != 0 {
		return report, fmt.Errorf("WAV size or frame alignment is invalid")
	}
	report.Frames = dataBytes / int64(frameBytes)
	report.SampleRate, report.Bars, report.From = opts.SampleRate, opts.Bars, opts.From
	timing, err := readWAVTiming(file, 44+dataBytes, info.Size())
	if err != nil {
		return report, err
	}
	wantTail := uint32(math.Ceil(opts.TailSec * float64(opts.SampleRate)))
	if timing.bars != uint32(opts.Bars) || timing.tailFrames != wantTail {
		return report, fmt.Errorf("WAV bar or tail metadata differs from request")
	}
	wantFrames, err := timing.frames(opts.SampleRate, opts.From)
	if err != nil {
		return report, err
	}
	if !framesMatch(report.Frames, wantFrames, opts.From, timing.changes) {
		return report, fmt.Errorf("WAV duration: got %d frames, want %d", report.Frames, wantFrames)
	}
	if err := measureSignal(file, &report, opts.SampleRate, opts.Bits); err != nil {
		return report, err
	}
	if report.ClippedSamples != 0 {
		return report, fmt.Errorf("WAV contains %d full-scale clipped samples", report.ClippedSamples)
	}
	if report.PeakDB > opts.PeakMaxDB {
		return report, fmt.Errorf("peak %.2f dBFS exceeds %.2f dBFS", report.PeakDB, opts.PeakMaxDB)
	}
	if report.DCDB > opts.DCMaxDB {
		return report, fmt.Errorf("DC %.2f dBFS exceeds %.2f dBFS", report.DCDB, opts.DCMaxDB)
	}
	if opts.CheckTruePeak && report.TruePeakDBTP > opts.TruePeakMaxDBTP {
		return report, fmt.Errorf("true peak %.2f dBTP exceeds %.2f dBTP", report.TruePeakDBTP, opts.TruePeakMaxDBTP)
	}
	if opts.CheckLUFS && (math.IsInf(report.IntegratedLUFS, -1) || math.Abs(report.IntegratedLUFS-opts.LUFSTarget) > opts.LUFSTolerance) {
		if math.IsInf(report.IntegratedLUFS, -1) {
			return report, fmt.Errorf("integrated loudness is unavailable; target is %.2f LUFS", opts.LUFSTarget)
		}
		return report, fmt.Errorf("integrated loudness %.2f LUFS differs from target %.2f LUFS by %.2f LU (tolerance %.2f LU)", report.IntegratedLUFS, opts.LUFSTarget, math.Abs(report.IntegratedLUFS-opts.LUFSTarget), opts.LUFSTolerance)
	}
	return report, nil
}

// MeasureRenderedWAV measures a WAV that cicada render wrote: stereo, at
// sampleRate and bits, in the 44-byte header layout. It reads every sample and
// reports the same levels as VerifyWAV (sample and true peak, loudness, DC,
// clipped and ceiling samples) without checking bars, tail, or any ceiling, so
// it has no limit on the length of the song. The report's Bars and From are
// zero.
func MeasureRenderedWAV(path string, sampleRate, bits int) (VerifyReport, error) {
	var report VerifyReport
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 {
		return report, fmt.Errorf("unsupported sample rate")
	}
	if bits != 16 && bits != 24 && bits != 32 {
		return report, fmt.Errorf("measuring a WAV requires 16, 24, or 32 float bits")
	}
	file, err := os.Open(path)
	if err != nil {
		return report, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return report, err
	}
	if info.Size() < 44 {
		return report, fmt.Errorf("WAV is too short")
	}
	var header [44]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return report, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" || string(header[12:16]) != "fmt " || string(header[36:40]) != "data" {
		return report, fmt.Errorf("unsupported WAV chunk layout")
	}
	get16 := func(start int) uint16 { return binary.LittleEndian.Uint16(header[start : start+2]) }
	get32 := func(start int) uint32 { return binary.LittleEndian.Uint32(header[start : start+4]) }
	frameBytes := bits / 4
	format := uint16(1)
	if bits == 32 {
		format = 3
	}
	if get16(20) != format || get16(22) != 2 || get32(24) != uint32(sampleRate) || get16(32) != uint16(frameBytes) || get16(34) != uint16(bits) {
		return report, fmt.Errorf("WAV header does not match stereo %d-bit format at %d Hz", bits, sampleRate)
	}
	dataBytes := int64(get32(40))
	if dataBytes%int64(frameBytes) != 0 || 44+dataBytes > info.Size() {
		return report, fmt.Errorf("WAV size or frame alignment is invalid")
	}
	report.Frames = dataBytes / int64(frameBytes)
	report.SampleRate = sampleRate
	if err := measureSignal(file, &report, sampleRate, bits); err != nil {
		return report, err
	}
	return report, nil
}

// measureSignal reads report.Frames sample frames from file, which sits at
// the first sample, and fills the level fields of report. It returns an error
// only when the samples cannot be read or the meter rejects them; the callers
// decide which levels are too high.
func measureSignal(file io.Reader, report *VerifyReport, sampleRate, bits int) error {
	frameBytes := bits / 4
	var sums [2]float64
	var peak float64
	meter, err := loudness.New(sampleRate)
	if err != nil {
		return err
	}
	ceiling := detmath.Pow(10, mix.CeilingDB/20)
	ceilingTolerance := math.Ldexp(1, -(bits-1)) / 2
	if bits == 32 {
		ceilingTolerance = 1e-7
	}
	var block [4096 * 8]byte
	for remaining := report.Frames; remaining > 0; {
		frames := min(remaining, 4096)
		buf := block[:int(frames)*frameBytes]
		if _, err := io.ReadFull(file, buf); err != nil {
			return err
		}
		for i := 0; i < len(buf); i += frameBytes {
			var frameSamples [2]float32
			for channel := 0; channel < 2; channel++ {
				j := i + channel*(bits/8)
				var value float64
				if bits == 32 {
					value = float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[j : j+4])))
					if math.IsNaN(value) || math.IsInf(value, 0) {
						return fmt.Errorf("nonfinite float WAV sample")
					}
					if math.Abs(value) >= 1 {
						report.ClippedSamples++
					}
				} else if bits == 16 {
					integer := int16(binary.LittleEndian.Uint16(buf[j : j+2]))
					if integer == 32767 || integer == -32768 {
						report.ClippedSamples++
					}
					value = float64(integer) / 32768
				} else {
					integer := int32(buf[j]) | int32(buf[j+1])<<8 | int32(buf[j+2])<<16
					if integer&0x800000 != 0 {
						integer |= ^int32(0xffffff)
					}
					if integer == 8388607 || integer == -8388608 {
						report.ClippedSamples++
					}
					value = float64(integer) / 8388608
				}
				sums[channel] += value
				peak = max(peak, math.Abs(value))
				frameSamples[channel] = float32(value)
			}
			if !meter.ProcessSample(frameSamples[0], frameSamples[1]) {
				return fmt.Errorf("loudness meter rejected WAV sample")
			}
			if math.Abs(float64(frameSamples[0])) >= ceiling-ceilingTolerance || math.Abs(float64(frameSamples[1])) >= ceiling-ceilingTolerance {
				if math.Abs(float64(frameSamples[0])) >= ceiling-ceilingTolerance {
					report.CeilingSamples++
				}
				if math.Abs(float64(frameSamples[1])) >= ceiling-ceilingTolerance {
					report.CeilingSamples++
				}
			}
		}
		remaining -= frames
	}
	if err := meter.Finish(); err != nil {
		return err
	}
	metrics := meter.Metrics()
	report.Peak = peak
	report.PeakDB = amplitudeDB(peak)
	report.TruePeakDBTP = metrics.TruePeakDBTP
	report.RMSDBFS = metrics.RMSDBFS
	report.IntegratedLUFS = metrics.IntegratedLUFS
	report.LoudnessRange = metrics.LoudnessRange
	report.MaxMomentaryLUFS = metrics.MaxMomentaryLUFS
	report.MaxShortTermLUFS = metrics.MaxShortTermLUFS
	report.DC = max(math.Abs(sums[0]/float64(report.Frames)), math.Abs(sums[1]/float64(report.Frames)))
	report.DCLeft = sums[0] / float64(report.Frames)
	report.DCRight = sums[1] / float64(report.Frames)
	report.DCDB = amplitudeDB(report.DC)
	report.Measured = true
	return nil
}

func amplitudeDB(value float64) float64 {
	if value == 0 {
		return math.Inf(-1)
	}
	return 20 * detmath.Log10(value)
}
