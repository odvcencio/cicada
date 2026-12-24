package capture

import (
	"errors"
	"fmt"
	"sync/atomic"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// Loopback calibration measures the physical round-trip latency of a duplex
// device by playing a known maximum-length sequence (MLS) out of one channel
// and cross-correlating it in the captured channel. The measured peak is then
// fed to Calibrate so that Place can remove the residual offset that the
// device's own timestamps / reported latencies did not already account for.
//
// All trigonometric and logarithmic work on this path goes through
// kernel/dsp/detmath, whose results are bit-identical on amd64, arm64 and
// WebAssembly. (detmath has no Sqrt; detmath.Pow(x, 0.5) is used where a
// square root is needed, only a handful of times per analysis.) The audio
// thread methods on LoopbackRunner lock nothing and allocate nothing in
// steady state: every buffer is preallocated by NewLoopbackRunner.

const (
	loopbackDefaultOrder       = 14
	loopbackDefaultAmplitude   = float32(0.25118864) // -12 dBFS
	loopbackDefaultLeadInMS    = 50
	loopbackDefaultTailMS      = 250
	loopbackDefaultMinSNRDB    = 18
	loopbackDefaultMaxLagMS    = 500
	loopbackMinPeakDBFS        = -50
	loopbackPi                 = 3.141592653589793
	loopbackMaxRunnerBlocks    = 8192
)

// ErrLoopbackNotDetected is returned when no reliable probe peak exists in
// the recording (silence, level too low, or peak-to-sidelobe SNR too poor).
var ErrLoopbackNotDetected = errors.New("loopback signal not detected")

// mlsFeedbackMask returns, for orders 10..15, the primitive polynomial terms
// as bits over the current window a[m]..a[m+n-1]: bit k set means a[m+k]
// feeds the next bit. Bit 0 (the constant term) is always set. The
// polynomials (x^n + ... + 1) are the standard maximal-length ones:
//
//	10: x^10+x^3+1            13: x^13+x^4+x^3+x+1
//	11: x^11+x^2+1            14: x^14+x^5+x^3+x+1
//	12: x^12+x^6+x^4+x+1      15: x^15+x+1
func mlsFeedbackMask(order int) uint32 {
	switch order {
	case 10:
		return (1 << 3) | 1
	case 11:
		return (1 << 2) | 1
	case 12:
		return (1 << 6) | (1 << 4) | (1 << 1) | 1
	case 13:
		return (1 << 4) | (1 << 3) | (1 << 1) | 1
	case 14:
		return (1 << 5) | (1 << 3) | (1 << 1) | 1
	default: // 15
		return (1 << 1) | 1
	}
}

func normalizeMLSOrder(order int) int {
	if order < 10 || order > 15 {
		return loopbackDefaultOrder
	}
	return order
}

// GenerateMLS returns a deterministic bipolar maximum-length sequence of
// length 2^order-1 for orders 10..15 (any other order, including 0, selects
// the default order 14, giving 16383 samples). Samples are ±amplitude; a
// non-positive amplitude selects the default 0.25118864 (~-12 dBFS).
func GenerateMLS(order int, amplitude float32) []float32 {
	order = normalizeMLSOrder(order)
	if amplitude <= 0 {
		amplitude = loopbackDefaultAmplitude
	}
	length := (1 << uint(order)) - 1
	out := make([]float32, length)
	mask := mlsFeedbackMask(order)
	// Window bits: bit i holds a[m+i]. Starting from a single 1 (any nonzero
	// state lies on the same maximal cycle) gives a fixed m-sequence.
	state := uint32(1)
	top := uint32(1) << uint(order-1)
	for i := range out {
		if state&1 != 0 {
			out[i] = amplitude
		} else {
			out[i] = -amplitude
		}
		fb := state & mask
		feedback := false
		for fb != 0 {
			feedback = !feedback
			fb &= fb - 1
		}
		state >>= 1
		if feedback {
			state |= top
		}
	}
	return out
}

// LoopbackConfig configures a loopback measurement. Zero fields take the
// documented defaults: Order 14, LeadInMS 50, TailMS 250, MinSNRDB 18,
// MaxLagMS 500, Amplitude 0.25118864, Channel 0 (left).
type LoopbackConfig struct {
	SampleRate int
	Order      int
	LeadInMS   int
	TailMS     int
	MinSNRDB   float64
	MaxLagMS   int
	Amplitude  float32
	Channel    int
}

func normalizeLoopbackConfig(cfg LoopbackConfig) (LoopbackConfig, error) {
	if cfg.SampleRate <= 0 {
		return cfg, errors.New("loopback sample rate must be positive")
	}
	if cfg.Channel < 0 {
		return cfg, errors.New("loopback channel must not be negative")
	}
	cfg.Order = normalizeMLSOrder(cfg.Order)
	if cfg.LeadInMS <= 0 {
		cfg.LeadInMS = loopbackDefaultLeadInMS
	}
	if cfg.TailMS <= 0 {
		cfg.TailMS = loopbackDefaultTailMS
	}
	if cfg.MinSNRDB <= 0 {
		cfg.MinSNRDB = loopbackDefaultMinSNRDB
	}
	if cfg.MaxLagMS <= 0 {
		cfg.MaxLagMS = loopbackDefaultMaxLagMS
	}
	if cfg.Amplitude <= 0 {
		cfg.Amplitude = loopbackDefaultAmplitude
	}
	return cfg, nil
}

func loopbackMSFrames(ms, rate int) int {
	if ms <= 0 || rate <= 0 {
		return 0
	}
	return int(int64(ms) * int64(rate) / 1000)
}

// LoopbackResult is the JSON-documented outcome of one loopback measurement.
//
// TotalFrames is the measured round-trip delay in frames relative to
// probeStartEngineFrame: (containing block EngineFrame + peak offset) minus
// the probe start (or the integer peak lag itself when no block covers it).
// ReportedRTLFrames is the part of that total already accounted for by the
// block's clock mapping (EngineFrame - MappedEngineFrame, from timestamps or
// reported latencies). RemainingFrames = TotalFrames - ReportedRTLFrames is
// the residual offset, identical to Calibration.RemainingFrames when a
// calibration could be derived; it is what Place subtracts from captures.
// SubSampleFrames is the parabolic refinement of the integer peak, and the
// millisecond fields include it.
type LoopbackResult struct {
	SampleRate         int             `json:"sampleRate"`
	TotalFrames        int64           `json:"totalFrames"`
	TotalMS            float64         `json:"totalMS"`
	SubSampleFrames    float64         `json:"subSampleFrames"`
	ReportedRTLFrames  int64           `json:"reportedRTLFrames"`
	RemainingFrames    int64           `json:"remainingFrames"`
	RemainingMS        float64         `json:"remainingMS"`
	Calibration       Calibration      `json:"calibration"`
	Confidence        TimingConfidence `json:"confidence"`
	SNRDB              float64         `json:"snrDB"`
	PeakDBFS           float64         `json:"peakDBFS"`
	Inverted           bool            `json:"inverted"`
	AcousticWarning    bool            `json:"acousticWarning"`
}

func loopbackDBFS(amp float64) float64 {
	if amp <= 0 {
		return -300
	}
	return float64(20) * detmath.Log10(amp)
}

func loopbackAbs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// lbxSqrt is a square root through detmath (detmath has no Sqrt export).
func lbxSqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	return detmath.Pow(x, 0.5)
}

// lbxCrossCorrelation returns the linear cross-correlation
// R[tau] = sum_n recorded[n+tau]*probe[n] for tau = 0..N-1 (only the first
// maxLag+1 entries are meaningful to callers), computed exactly as specified:
// radix-2 FFTs zero-padded to N >= len(recorded)+len(probe), cross-power
// spectrum X*conj(Y), inverse FFT.
func lbxCrossCorrelation(probe, recorded []float32) []float64 {
	n := 1
	for n < len(recorded)+len(probe) {
		n <<= 1
	}
	rev := make([]int, n)
	bitsCount := 0
	for (1 << uint(bitsCount)) < n {
		bitsCount++
	}
	for i := range rev {
		r := 0
		for b := 0; b < bitsCount; b++ {
			if i&(1<<uint(b)) != 0 {
				r |= 1 << uint(bitsCount-1-b)
			}
		}
		rev[i] = r
	}
	cosT := make([]float64, n/2)
	sinT := make([]float64, n/2)
	for i := 0; i < n/2; i++ {
		ang := float64(2) * loopbackPi * float64(i) / float64(n)
		cosT[i] = detmath.Cos(ang)
		sinT[i] = detmath.Sin(ang)
	}
	reX, imX := make([]float64, n), make([]float64, n)
	reY, imY := make([]float64, n), make([]float64, n)
	for i, v := range recorded {
		reX[i] = float64(v)
	}
	for i, v := range probe {
		reY[i] = float64(v)
	}
	lbxFFT(reX, imX, rev, cosT, sinT, false)
	lbxFFT(reY, imY, rev, cosT, sinT, false)
	for i := range reX {
		ac := float64(reX[i] * reY[i])
		bd := float64(imX[i] * imY[i])
		bc := float64(imX[i] * reY[i])
		ad := float64(reX[i] * imY[i])
		reX[i] = ac + bd
		imX[i] = bc - ad
	}
	lbxFFT(reX, imX, rev, cosT, sinT, true)
	return reX
}

func lbxFFT(re, im []float64, rev []int, cosT, sinT []float64, inverse bool) {
	n := len(re)
	for i, j := range rev {
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		step := n / size
		for start := 0; start < n; start += size {
			for k := 0; k < half; k++ {
				wr := cosT[k*step]
				wi := sinT[k*step]
				if !inverse {
					wi = -wi
				}
				a := start + k
				b := start + k + half
				br, bi := re[b], im[b]
				p1 := float64(br * wr)
				p2 := float64(bi * wi)
				tr := p1 - p2
				p3 := float64(br * wi)
				p4 := float64(bi * wr)
				ti := p3 + p4
				re[b] = re[a] - tr
				im[b] = im[a] - ti
				re[a] += tr
				im[a] += ti
			}
		}
	}
	if inverse {
		scale := float64(1) / float64(n)
		for i := range re {
			re[i] = float64(re[i] * scale)
			im[i] = float64(im[i] * scale)
		}
	}
}

// lbxBlockForPeak finds the recorded block containing peak (an index into the
// flat recorded slice) and its offset inside that block. Contiguity is asked
// of the cumulative Timing.Frames first, then of RawFrame, then (for a single
// block) of the whole recording.
func lbxBlockForPeak(blocks []RecordedBlock, peak int) (RecordedBlock, int, bool) {
	start := 0
	for _, blk := range blocks {
		frames := blk.Timing.Frames
		if frames > 0 && peak >= start && peak < start+frames {
			return blk, peak - start, true
		}
		start += frames
	}
	for _, blk := range blocks {
		frames := blk.Timing.Frames
		if frames <= 0 {
			continue
		}
		raw := int(blk.RawFrame)
		if peak >= raw && peak < raw+frames {
			return blk, peak - raw, true
		}
	}
	if len(blocks) == 1 {
		return blocks[0], peak, true
	}
	return RecordedBlock{}, 0, false
}

// AnalyzeLoopback correlates recorded against probe, refines the peak to
// sub-sample precision, scores it, and maps the peak through its containing
// block into a calibration. probeStartEngineFrame is the engine frame at
// which the first probe sample was rendered.
func AnalyzeLoopback(cfg LoopbackConfig, probe, recorded []float32, blocks []RecordedBlock, probeStartEngineFrame int64) (LoopbackResult, error) {
	cfg, err := normalizeLoopbackConfig(cfg)
	if err != nil {
		return LoopbackResult{}, err
	}
	res := LoopbackResult{SampleRate: cfg.SampleRate}
	if len(probe) == 0 || len(recorded) == 0 {
		return res, ErrLoopbackNotDetected
	}

	peakAmp := float32(0)
	for _, v := range recorded {
		if v != v { // NaN guard: treat as silence rather than propagate.
			continue
		}
		a := v
		if a < 0 {
			a = -a
		}
		if a > peakAmp {
			peakAmp = a
		}
	}
	res.PeakDBFS = loopbackDBFS(float64(peakAmp))
	if peakAmp == 0 || res.PeakDBFS < loopbackMinPeakDBFS {
		res.SNRDB = -300
		return res, ErrLoopbackNotDetected
	}

	maxLag := loopbackMSFrames(cfg.MaxLagMS, cfg.SampleRate)
	if maxLag > len(recorded)-1 {
		maxLag = len(recorded) - 1
	}
	if maxLag < 0 {
		maxLag = 0
	}

	corr := lbxCrossCorrelation(probe, recorded)

	peakTau := 0
	peakVal := corr[0]
	peakMag := loopbackAbs(peakVal)
	for tau := 1; tau <= maxLag; tau++ {
		m := loopbackAbs(corr[tau])
		if m > peakMag {
			peakMag = m
			peakVal = corr[tau]
			peakTau = tau
		}
	}
	res.Inverted = peakVal < 0

	// SNR: peak magnitude against sidelobe RMS outside ±16 samples.
	var sumSq float64
	count := 0
	for tau := 0; tau <= maxLag; tau++ {
		d := tau - peakTau
		if d < 0 {
			d = -d
		}
		if d <= 16 {
			continue
		}
		v := corr[tau]
		sumSq += float64(v * v)
		count++
	}
	if peakMag == 0 {
		res.SNRDB = -300
		return res, ErrLoopbackNotDetected
	}
	if count == 0 || sumSq == 0 {
		res.SNRDB = 300
	} else {
		rms := lbxSqrt(sumSq / float64(count))
		res.SNRDB = float64(20) * detmath.Log10(peakMag/rms)
	}

	// Acoustic warning: any secondary peak outside ±32 samples above -12 dB
	// relative to the main peak suggests a real echo/reflection path.
	threshold := peakMag * detmath.Pow(10, -12.0/20.0)
	for tau := 0; tau <= maxLag; tau++ {
		d := tau - peakTau
		if d < 0 {
			d = -d
		}
		if d <= 32 {
			continue
		}
		if loopbackAbs(corr[tau]) > threshold {
			res.AcousticWarning = true
			break
		}
	}

	if res.SNRDB < cfg.MinSNRDB {
		return res, ErrLoopbackNotDetected
	}

	// Parabolic 3-point refinement on the polarity-corrected peak, clamped
	// to [-0.5, 0.5]; boundary peaks get no refinement.
	sub := float64(0)
	if peakTau > 0 && peakTau+1 < len(corr) && peakTau < maxLag {
		sign := float64(1)
		if peakVal < 0 {
			sign = -1
		}
		y0 := float64(sign * corr[peakTau-1])
		y1 := float64(sign * corr[peakTau])
		y2 := float64(sign * corr[peakTau+1])
		denom := y0 - float64(float64(2)*y1) + y2
		if denom != 0 {
			sub = float64(0.5) * (y0 - y2) / denom
		}
		if sub > 0.5 {
			sub = 0.5
		}
		if sub < -0.5 {
			sub = -0.5
		}
	}
	res.SubSampleFrames = sub

	// Map the integer peak through its containing block.
	total := int64(peakTau)
	var reported int64
	remaining := total
	if blk, offset, ok := lbxBlockForPeak(blocks, peakTau); ok {
		p := Place(blk.Timing)
		res.Confidence = p.Confidence
		reported = blk.Timing.EngineFrame - p.MappedEngineFrame
		total = blk.Timing.EngineFrame + int64(offset) - probeStartEngineFrame
		remaining = total - reported
		if p.Confidence != TimingUnavailable && blk.Timing.DeviceEpoch != 0 {
			if cal, cerr := Calibrate(blk.Timing, offset, probeStartEngineFrame); cerr == nil {
				res.Calibration = cal
				remaining = cal.RemainingFrames
			}
		}
	}
	res.TotalFrames = total
	res.ReportedRTLFrames = reported
	res.RemainingFrames = remaining
	rate := float64(cfg.SampleRate)
	res.TotalMS = (float64(total) + sub) * float64(1000) / rate
	res.RemainingMS = (float64(remaining) + sub) * float64(1000) / rate
	return res, nil
}

// LoopbackRunner plays the probe on a duplex timeline and retains the
// captured probe channel. Capture and Render run on the audio thread: they
// lock nothing (only atomic counters) and allocate nothing in steady state;
// all storage is preallocated by NewLoopbackRunner. A runner is single-use.
type LoopbackRunner struct {
	cfg         LoopbackConfig
	probe       []float32
	recorded    []float32 // flat mono, preallocated to totalFrames
	blocks      []RecordedBlock
	totalFrames int
	leadFrames  int

	renderPos  atomic.Int64
	capturePos atomic.Int64
	blockCount atomic.Int64
	done       atomic.Bool
}

// NewLoopbackRunner preallocates the probe, the flat mono recording
// (lead-in + probe + tail) and the recorded-block metadata.
func NewLoopbackRunner(cfg LoopbackConfig) (*LoopbackRunner, error) {
	cfg, err := normalizeLoopbackConfig(cfg)
	if err != nil {
		return nil, err
	}
	probe := GenerateMLS(cfg.Order, cfg.Amplitude)
	lead := loopbackMSFrames(cfg.LeadInMS, cfg.SampleRate)
	tail := loopbackMSFrames(cfg.TailMS, cfg.SampleRate)
	total := lead + len(probe) + tail
	if total <= 0 {
		return nil, fmt.Errorf("loopback duration must be positive")
	}
	blockCap := total
	if blockCap > loopbackMaxRunnerBlocks {
		blockCap = loopbackMaxRunnerBlocks
	}
	if blockCap < 64 {
		blockCap = 64
	}
	return &LoopbackRunner{
		cfg:         cfg,
		probe:       probe,
		recorded:    make([]float32, total),
		blocks:      make([]RecordedBlock, blockCap),
		totalFrames: total,
		leadFrames:  lead,
	}, nil
}

func (r *LoopbackRunner) lbxCheckDone() {
	if r.renderPos.Load() >= int64(r.totalFrames) && r.capturePos.Load() >= int64(r.totalFrames) {
		r.done.Store(true)
	}
}

// Capture copies the configured channel of one device period into the flat
// recording. Audio thread: no locks, no allocation in steady state.
func (r *LoopbackRunner) Capture(b Block, input [][]float32) {
	if r == nil || r.done.Load() {
		return
	}
	pos64 := r.capturePos.Load()
	if pos64 >= int64(r.totalFrames) {
		r.lbxCheckDone()
		return
	}
	frames := b.Frames
	var src []float32
	if r.cfg.Channel >= 0 && r.cfg.Channel < len(input) {
		src = input[r.cfg.Channel]
	}
	if frames <= 0 {
		frames = len(src)
	}
	if frames <= 0 {
		return
	}
	pos := int(pos64)
	remaining := r.totalFrames - pos
	adv := frames
	if adv > remaining {
		adv = remaining
	}
	n := adv
	if len(src) < n {
		n = len(src)
	}
	if n > 0 {
		copy(r.recorded[pos:pos+n], src[:n])
	}
	for i := pos + n; i < pos+adv; i++ {
		r.recorded[i] = 0
	}
	idx := int(r.blockCount.Load())
	if idx < len(r.blocks) {
		timing := b
		timing.Frames = adv
		r.blocks[idx] = RecordedBlock{Timing: timing, Placement: Place(timing), RawFrame: uint64(pos)}
		r.blockCount.Store(int64(idx + 1))
	}
	r.capturePos.Store(int64(pos + adv))
	r.lbxCheckDone()
}

// Render writes lead-in silence, the MLS probe, then tail silence into every
// output channel. Audio thread: no locks, no allocation in steady state.
func (r *LoopbackRunner) Render(output [][]float32) {
	if r == nil || r.done.Load() || len(output) == 0 {
		return
	}
	pos64 := r.renderPos.Load()
	if pos64 >= int64(r.totalFrames) {
		r.lbxCheckDone()
		return
	}
	frames := len(output[0])
	if frames <= 0 {
		return
	}
	pos := int(pos64)
	remaining := r.totalFrames - pos
	adv := frames
	if adv > remaining {
		adv = remaining
	}
	for ci := range output {
		ch := output[ci]
		limit := adv
		if len(ch) < limit {
			limit = len(ch)
		}
		for i := 0; i < limit; i++ {
			rp := pos + i
			var s float32
			if rp >= r.leadFrames {
				if pi := rp - r.leadFrames; pi < len(r.probe) {
					s = r.probe[pi]
				}
			}
			ch[i] = s
		}
	}
	r.renderPos.Store(int64(pos + adv))
	r.lbxCheckDone()
}

// Done reports whether both render and capture have covered the full
// lead-in + probe + tail timeline.
func (r *LoopbackRunner) Done() bool {
	return r != nil && r.done.Load()
}

// Result analyzes the retained recording. It must be called after Done.
func (r *LoopbackRunner) Result() (LoopbackResult, error) {
	if r == nil {
		return LoopbackResult{}, errors.New("loopback runner is nil")
	}
	if !r.done.Load() {
		return LoopbackResult{}, errors.New("loopback capture not complete")
	}
	recN := int(r.capturePos.Load())
	if recN > len(r.recorded) {
		recN = len(r.recorded)
	}
	if recN < 0 {
		recN = 0
	}
	blkN := int(r.blockCount.Load())
	if blkN > len(r.blocks) {
		blkN = len(r.blocks)
	}
	if blkN < 0 {
		blkN = 0
	}
	var probeStart int64
	if blkN > 0 {
		probeStart = r.blocks[0].Timing.EngineFrame + int64(r.leadFrames)
	}
	cfg := r.cfg
	if cfg.MaxLagMS <= 0 {
		cfg.MaxLagMS = loopbackDefaultMaxLagMS
	}
	if cfg.LeadInMS <= 0 {
		cfg.LeadInMS = loopbackDefaultLeadInMS
	}
	cfg.MaxLagMS += cfg.LeadInMS
	return AnalyzeLoopback(cfg, r.probe, r.recorded[:recN], r.blocks[:blkN], probeStart)
}
