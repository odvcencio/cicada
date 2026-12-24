//go:build !tinygo || band

package graph

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// Crowd synthesis is heavy (16 simulated voices per node), so it lives
// behind this build tag: the tinygo kernel without the band tag gets the
// zero stub in crowd_band_disabled.go and adds no crowd code. All
// transcendentals go through kernel/dsp/detmath so the same score renders
// to the same bits on every architecture; no heap allocation in Next.
const crowdEnabled = true

const crowdVoices = 16

type crowdVoiceState struct {
	phase     float32
	sylPhase  float32
	slowPhase float32
	gain      float32
	detune    float32
	sylRate   float32
	slowRate  float32
	sylAlpha  float32
	noise     uint32
}

type crowdNodeState struct {
	voices [crowdVoices]crowdVoiceState
}

type bandpassState struct {
	b0, a1, a2 float32
	freq, q    float32
}

type crowdState struct {
	nodes []crowdNodeState
	bp    []bandpassState
}

// crowdHash is a splitmix-style integer hash: pure integer arithmetic, so
// seeds are identical on every architecture.
func crowdHash(x uint32) uint32 {
	x ^= x >> 16
	x *= 0x7feb352d
	x ^= x >> 15
	x *= 0x846ca68b
	x ^= x >> 16
	return x
}

func crowdUnit(x uint32) float32 {
	return float32(float32(x>>8) / 16777216.0)
}

func (v *Voice) seedCrowdNode(ordinal int) {
	if v.crowd == nil || ordinal < 0 || ordinal >= len(v.crowd.nodes) {
		return
	}
	node := &v.crowd.nodes[ordinal]
	sr := v.sampleRate
	if sr <= 0 {
		sr = 48000
	}
	for i := range node.voices {
		voice := &node.voices[i]
		base := uint32(0x9e3779b9) ^ uint32(ordinal+1)*0x85ebca6b ^ uint32(i+1)*0xc2b2ae35
		cents := (crowdUnit(crowdHash(base^0x27d4eb2f)) - 0.5) * 90
		voice.detune = detmath.Exp2F32(cents / 1200)
		voice.phase = crowdUnit(crowdHash(base ^ 0x165667b1))
		voice.sylPhase = crowdUnit(crowdHash(base ^ 0x9fb21c65))
		voice.slowPhase = crowdUnit(crowdHash(base ^ 0x2545f491))
		voice.sylRate = 1.6 + float32(2.2*crowdUnit(crowdHash(base^0x4f6cd03d)))
		voice.slowRate = 0.07 + float32(0.16*crowdUnit(crowdHash(base^0x6a09e667)))
		voice.sylAlpha = detmath.OneMinusExpNeg2Pi32((voice.sylRate * 2.5) / sr)
		voice.gain = 0.5
		voice.noise = crowdHash(base ^ 0xbb67ae85) | 1
	}
}

func (v *Voice) initCrowdStates(program *Program) {
	count, bpCount := 0, 0
	for i := 0; i < int(program.Len); i++ {
		switch program.Nodes[i].Op {
		case Crowd:
			v.states[i].neural = uint8(count)
			count++
		case Bandpass:
			v.states[i].neural = uint8(bpCount)
			bpCount++
		}
	}
	if count == 0 && bpCount == 0 {
		return
	}
	cs := &crowdState{}
	if count > 0 {
		cs.nodes = make([]crowdNodeState, count)
	}
	if bpCount > 0 {
		cs.bp = make([]bandpassState, bpCount)
	}
	v.crowd = cs
	for i := range v.crowd.nodes {
		v.seedCrowdNode(i)
	}
}

func (v *Voice) resetCrowdNode(s *nodeState) {
	v.seedCrowdNode(int(s.neural))
}

func (v *Voice) resetAllCrowd() {
	if v.crowd == nil {
		return
	}
	for i := range v.crowd.nodes {
		v.seedCrowdNode(i)
	}
}

func (v *Voice) copyCrowdFrom(source *Voice) {
	if v.crowd == nil || source.crowd == nil {
		return
	}
	copy(v.crowd.nodes, source.crowd.nodes)
	copy(v.crowd.bp, source.crowd.bp)
}

func (v *Voice) flushCrowdNode(s *nodeState) {
	if v.crowd == nil || int(s.neural) >= len(v.crowd.nodes) {
		return
	}
	node := &v.crowd.nodes[s.neural]
	for i := range node.voices {
		node.voices[i].gain = subnormal.Flush(node.voices[i].gain)
	}
}

func triangleBump(phase float32) float32 {
	d := 2*phase - 1
	if d < 0 {
		d = -d
	}
	return 1 - d
}

// nextCrowd renders one sample of the 16-voice crowd at fundamental hz.
// size (0..1) fades voices in one by one; effort (0..1) raises the level,
// hardens the glottal waveshaping (more second harmonic, more tanh drive),
// thins the breath noise and shortens the pauses. Allocation-free.
func (v *Voice) nextCrowd(s *nodeState, hz, size, effort float32) float32 {
	if v.crowd == nil || int(s.neural) >= len(v.crowd.nodes) {
		return 0
	}
	sr := v.sampleRate
	if sr <= 0 {
		return 0
	}
	fundamental := finiteClamp(hz, 20, sr*0.45)
	sizeC := finiteClamp(size, 0, 1)
	effortC := finiteClamp(effort, 0, 1)
	drive := 1.1 + float32(2.4*effortC)
	tanhNorm := detmath.Tanh32(drive)
	if tanhNorm == 0 {
		return 0
	}
	harmAmt := 0.08 + float32(0.30*effortC)
	breathAmt := 0.22 - float32(0.14*effortC)
	nodeGain := 0.30 + float32(0.70*effortC)
	continuity := float32(0.30 * effortC)
	node := &v.crowd.nodes[s.neural]
	var sum float32
	for i := range node.voices {
		voice := &node.voices[i]
		weight := clamp(float32(sizeC*crowdVoices)-float32(i), 0, 1)
		frequency := finiteClamp(fundamental*voice.detune, 20, sr*0.45)
		voice.phase = frac(voice.phase + frequency/sr)
		voice.sylPhase = frac(voice.sylPhase + voice.sylRate/sr)
		voice.slowPhase = frac(voice.slowPhase + voice.slowRate/sr)
		sylBump := triangleBump(voice.sylPhase)
		slowBump := triangleBump(voice.slowPhase)
		active := sylBump * sylBump
		target := (0.15 + float32(0.85*active)) * (0.30 + float32(0.70*slowBump))
		target = float32(target*(1-continuity)) + continuity
		voice.gain += float32(voice.sylAlpha * (target - voice.gain))
		if weight == 0 {
			continue
		}
		phase := float64(voice.phase)
		carrier := float32(detmath.SinPi(2 * phase))
		harm := float32(detmath.SinPi(4 * phase))
		shaped := float32(detmath.Tanh32((carrier+float32(harmAmt*harm))*drive) / tanhNorm)
		x := voice.noise
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		voice.noise = x
		breath := float32(float32(int32(x)) / 2147483648 * breathAmt * (0.4 + float32(0.6*active)))
		sum += float32(weight * voice.gain * (shaped + breath))
	}
	return sum * nodeGain / crowdVoices
}

func (v *Voice) nextBandpass(s *nodeState, a, b, c float32) float32 {
	if v.crowd == nil || int(s.neural) >= len(v.crowd.bp) {
		return 0
	}
	bp := &v.crowd.bp[s.neural]
	frequency := finiteClamp(b, 20, v.sampleRate*0.45)
	q := finiteClamp(c, 0.5, 40)
	if frequency != bp.freq || q != bp.q {
		u := float64(frequency / v.sampleRate)
		alpha := float32(detmath.SinPi(2*u) / (2 * float64(q)))
		cosW := float32(detmath.SinPi(2*u + 0.5))
		a0 := 1 + alpha
		bp.b0 = alpha / a0
		bp.a1 = -2 * cosW / a0
		bp.a2 = (1 - alpha) / a0
		bp.freq = frequency
		bp.q = q
	}
	y := float32(bp.b0*(a-s.filter[1])) - float32(bp.a1*s.filter[2]) - float32(bp.a2*s.filter[3])
	s.filter[1] = s.filter[0]
	s.filter[0] = a
	s.filter[3] = s.filter[2]
	s.filter[2] = y
	return y
}
