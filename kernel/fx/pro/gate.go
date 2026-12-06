//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// GateParams configures the gate and expander insert. A ratio of 100 makes a
// gate, a ratio of 2 a gentle expander. A key filter frequency of 0 means the
// filter is off.
type GateParams struct {
	ThresholdDB, RangeDB, Ratio, HysteresisDB float64
	AttackMS, HoldMS, ReleaseMS, LookaheadMS  float64
	KeyHighpassHz, KeyLowpassHz               float64 // 0 means off
}

// DefaultGateParams returns the documented defaults: a -40 dB gate with
// 60 dB of cut.
func DefaultGateParams() GateParams {
	return GateParams{
		ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3,
		AttackMS: 1, HoldMS: 50, ReleaseMS: 120,
	}
}

// Validate checks every field against its documented range.
func (p GateParams) Validate() error {
	for _, v := range []float64{p.ThresholdDB, p.RangeDB, p.Ratio, p.HysteresisDB, p.AttackMS, p.HoldMS, p.ReleaseMS, p.LookaheadMS, p.KeyHighpassHz, p.KeyLowpassHz} {
		if !finite(v) {
			return ErrParams
		}
	}
	if p.ThresholdDB < -80 || p.ThresholdDB > 0 ||
		p.RangeDB < 0 || p.RangeDB > 90 ||
		p.Ratio < 1 || p.Ratio > 100 ||
		p.HysteresisDB < 0 || p.HysteresisDB > 12 ||
		p.AttackMS < .05 || p.AttackMS > 250 ||
		p.HoldMS < 0 || p.HoldMS > 2000 ||
		p.ReleaseMS < 5 || p.ReleaseMS > 4000 ||
		p.LookaheadMS < 0 || p.LookaheadMS > 10 {
		return ErrParams
	}
	if p.KeyHighpassHz != 0 && (p.KeyHighpassHz < 20 || p.KeyHighpassHz > 2000) {
		return ErrParams
	}
	if p.KeyLowpassHz != 0 && (p.KeyLowpassHz < 200 || p.KeyLowpassHz > 20000) {
		return ErrParams
	}
	return nil
}

// The detector is the largest |key| over the last gateDetectWindowMS, which
// then falls with a time constant of gateDetectDecayMS. The window is longer
// than half a cycle of 30 Hz (16.7 ms), so a steady sine of 30 Hz or more
// always has a peak inside it and reads at its peak level, whatever its
// period in samples.
const (
	gateDetectWindowMS = 20
	gateDetectDecayMS  = 8
)

const gateDBPerLog2 = 20 / (math.Log2E * math.Ln10)
const gateLog2PerDB = math.Log2E * math.Ln10 / 20

// Gate is a downward expander with hysteresis, hold, an optional key filter
// and an optional lookahead delay. Process and ProcessSidechain allocate no
// memory.
type Gate struct {
	threshold, rng, slope, hysteresis float64
	attack, release                   float64
	holdFrames                        int
	hpAlpha, lpAlpha                  float64
	hpOn, lpOn                        bool

	// The detector is a sliding maximum of |key| over detectWindow frames
	// (a monotonic deque in a fixed ring: dqIdx holds frame numbers, dqVal
	// decreasing values), then a release decay of detectDecay per frame.
	env          float64
	detectWindow int
	detectDecay  float64
	dqIdx        []uint64
	dqVal        []float64
	dqHead, dqN  int
	frame        uint64

	open   bool
	hold   int
	gainDB float64
	hp, lp [2][2]float64 // [channel][stage]
	audio  [2][]float32
	write  int
	delay  int
	fault  bool

	// An external key can be delayed so that it lines up with the audio the
	// gate sees (set once by the engine, before any audio).
	keyRing  [2][]float32
	keyWrite int
	keyDelay int
}

// NewGate builds a gate at a supported sample rate.
func NewGate(rate int, p GateParams) (*Gate, error) {
	if !validRate(rate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	sr := float64(rate)
	g := &Gate{
		threshold:  p.ThresholdDB,
		rng:        p.RangeDB,
		slope:      p.Ratio - 1,
		hysteresis: p.HysteresisDB,
		attack:     1 - detmath.Exp(-1/(p.AttackMS*.001*sr)),
		release:    1 - detmath.Exp(-1/(p.ReleaseMS*.001*sr)),
		holdFrames: int(float64(p.HoldMS*.001*sr) + .5),
		delay:      p.LookaheadFrames(rate),
	}
	if p.KeyHighpassHz > 0 {
		g.hpOn = true
		g.hpAlpha = 1 - detmath.Exp(-2*math.Pi*p.KeyHighpassHz/sr)
	}
	if p.KeyLowpassHz > 0 {
		g.lpOn = true
		g.lpAlpha = 1 - detmath.Exp(-2*math.Pi*p.KeyLowpassHz/sr)
	}
	g.detectWindow = int(float64(gateDetectWindowMS*.001*sr) + .5)
	g.dqIdx = make([]uint64, g.detectWindow)
	g.dqVal = make([]float64, g.detectWindow)
	g.detectDecay = detmath.Exp(-1 / (gateDetectDecayMS * .001 * sr))
	if g.delay > 0 {
		for c := range g.audio {
			g.audio[c] = make([]float32, g.delay+1)
		}
	}
	g.Reset()
	return g, nil
}

// Process gates the input by its own level.
func (g *Gate) Process(l, r float32) (float32, float32) {
	return g.run(l, r, l, r, false)
}

// ProcessSidechain gates the input by the level of the key signal.
func (g *Gate) ProcessSidechain(l, r, keyL, keyR float32) (float32, float32) {
	return g.run(l, r, keyL, keyR, true)
}

func (g *Gate) keyFilter(c int, x float64) float64 {
	if g.hpOn {
		for s := 0; s < 2; s++ {
			g.hp[c][s] = subnormal.Flush64(g.hp[c][s] + float64((x-g.hp[c][s])*g.hpAlpha))
			x -= g.hp[c][s]
		}
	}
	if g.lpOn {
		for s := 0; s < 2; s++ {
			g.lp[c][s] = subnormal.Flush64(g.lp[c][s] + float64((x-g.lp[c][s])*g.lpAlpha))
			x = g.lp[c][s]
		}
	}
	return x
}

// slidingMax pushes x and returns the largest value of the last detectWindow
// frames. It allocates nothing.
func (g *Gate) slidingMax(x float64) float64 {
	n := len(g.dqIdx)
	for g.dqN > 0 {
		back := g.dqHead + g.dqN - 1
		if back >= n {
			back -= n
		}
		if g.dqVal[back] > x {
			break
		}
		g.dqN--
	}
	for g.dqN > 0 && g.dqIdx[g.dqHead]+uint64(n) <= g.frame {
		g.dqHead++
		if g.dqHead == n {
			g.dqHead = 0
		}
		g.dqN--
	}
	tail := g.dqHead + g.dqN
	if tail >= n {
		tail -= n
	}
	g.dqIdx[tail], g.dqVal[tail] = g.frame, x
	g.dqN++
	g.frame++
	return g.dqVal[g.dqHead]
}

func (g *Gate) run(left, right, keyL, keyR float32, external bool) (float32, float32) {
	if g.fault {
		return 0, 0
	}
	l, r := float64(left), float64(right)
	if external && g.keyDelay > 0 {
		g.keyRing[0][g.keyWrite], g.keyRing[1][g.keyWrite] = keyL, keyR
		read := g.keyWrite + 1
		if read == len(g.keyRing[0]) {
			read = 0
		}
		keyL, keyR = g.keyRing[0][read], g.keyRing[1][read]
		g.keyWrite = read
	}
	kl, kr := float64(keyL), float64(keyR)
	if !finite(l) || !finite(r) || !finite(kl) || !finite(kr) {
		g.fault = true
		return 0, 0
	}
	kl, kr = g.keyFilter(0, kl), g.keyFilter(1, kr)
	level := math.Max(math.Abs(kl), math.Abs(kr))
	level = g.slidingMax(level)
	g.env = math.Max(level, subnormal.Flush64(float64(g.env*g.detectDecay)))
	level = g.env
	if level < 1e-9 {
		level = 1e-9
	}
	levelDB := float64(gateDBPerLog2 * fastmath.Log2(level))

	if g.open {
		if levelDB < g.threshold-g.hysteresis {
			g.open = false
			g.hold = g.holdFrames
		}
	} else if levelDB >= g.threshold {
		g.open = true
	}
	target := 0.0
	switch {
	case g.open:
	case g.hold > 0:
		g.hold--
	default:
		target = float64((levelDB - g.threshold) * g.slope)
		if target > 0 {
			target = 0
		}
		if target < -g.rng {
			target = -g.rng
		}
	}
	coeff := g.release
	if target > g.gainDB {
		coeff = g.attack
	}
	g.gainDB += float64((target - g.gainDB) * coeff)
	if target == 0 && g.gainDB > -0.0001 {
		g.gainDB = 0
	}
	g.gainDB = subnormal.Flush64(g.gainDB)

	outL, outR := left, right
	if g.delay > 0 {
		g.audio[0][g.write], g.audio[1][g.write] = left, right
		read := g.write + 1
		if read == len(g.audio[0]) {
			read = 0
		}
		outL, outR = g.audio[0][read], g.audio[1][read]
		g.write = read
	}
	if g.gainDB != 0 {
		gain := fastmath.Exp2(float64(g.gainDB * gateLog2PerDB))
		outL = float32(float64(outL) * gain)
		outR = float32(float64(outR) * gain)
	}
	return outL, outR
}

// AddAudioDelay lengthens the audio delay by n frames. The engine uses it to
// give a gate keyed from another track the delay that lines the key up with
// the audio. Call it before any audio.
func (g *Gate) AddAudioDelay(n int) {
	if n <= 0 {
		return
	}
	g.delay += n
	for c := range g.audio {
		g.audio[c] = make([]float32, g.delay+1)
	}
	g.write = 0
}

// SetKeyDelay delays an external key by n frames. Call it before any audio.
func (g *Gate) SetKeyDelay(n int) {
	g.keyDelay = max(n, 0)
	g.keyWrite = 0
	if g.keyDelay > 0 {
		for c := range g.keyRing {
			g.keyRing[c] = make([]float32, g.keyDelay+1)
		}
	}
}

// LatencyFrames is the lookahead delay in frames.
func (g *Gate) LatencyFrames() int { return g.delay }

// GainReductionDB is the present cut in dB (zero or positive).
func (g *Gate) GainReductionDB() float64 { return 0 - g.gainDB }

// Reset clears all state. The gate starts open with no cut, so the first
// sample of a score passes unchanged.
func (g *Gate) Reset() {
	g.open, g.hold, g.gainDB, g.fault = true, 0, 0, false
	g.env, g.dqHead, g.dqN, g.frame = 0, 0, 0, 0
	g.hp, g.lp = [2][2]float64{}, [2][2]float64{}
	for c := range g.audio {
		clear(g.audio[c])
	}
	g.write = 0
	for c := range g.keyRing {
		clear(g.keyRing[c])
	}
	g.keyWrite = 0
}

// Fault reports that a non-finite sample reached the gate.
func (g *Gate) Fault() bool { return g.fault }

// LookaheadFrames is the lookahead delay in frames at the given sample rate.
func (p GateParams) LookaheadFrames(rate int) int {
	return int(float64(p.LookaheadMS*float64(rate)/1000) + .5)
}
