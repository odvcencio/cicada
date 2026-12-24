//go:build !tinygo || band

package modeledkit

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/seq"
)

// The band extensions (independent grace snare, Hz tom tuning, crowd
// formants) live only in non-tinygo builds, or in tinygo builds made with
// the `band` tag. Core cicada-kernel.wasm builds compile band_disabled.go
// instead, where modeledKitBandEnabled is the constant false and every call
// gated on it in voice.go dead-code-eliminates to zero extra bytes.
const modeledKitBandEnabled = true

// CrowdKind selects a crowd formant preset: a low, diffuse stand bus or a
// brighter, raised shout bus.
type CrowdKind int

const (
	CrowdStand CrowdKind = iota
	CrowdShout
)

// bandState is the zero-allocation secondary state: one independent grace
// strike (fixed mode array), three formant resonators, and their cached
// coefficients. It never allocates and never grows polyphony beyond the
// single grace strike.
type bandState struct {
	grace     strike
	graceSeq  uint32
	formantOn bool
	crowd     CrowdKind
	centers   [3]float64
	coeff     [3]float64
	radius    [3]float64
	y1, y2    [3]float64
}

// BaseFreq returns the nominal fundamental of a profile in Hz, the value
// SetTomTuneHz and <lane>_tune_hz divide by. Existing profiles keep their
// recipe frequencies bit-identically.
func BaseFreq(profile Profile) float64 {
	if profile >= ProfileCount {
		return 0
	}
	return recipes[profile].frequency
}

func tomBaseHz(v *Voice) float64 {
	if v.profile >= ProfileCount {
		return 0
	}
	return recipes[v.profile].frequency
}

// SetTomTuneHz tunes a voice to an absolute fundamental in Hz by setting
// Tune = hz / baseFreq, clamped to the Params range (0.5..2). The mapping
// is monotonic in hz for any fixed profile. Non-positive or non-finite hz
// leaves the current tuning untouched.
func (v *Voice) SetTomTuneHz(hz float32) {
	if v == nil || !(hz > 0) || hz > 1e9 {
		return
	}
	base := tomBaseHz(v)
	if base <= 0 {
		return
	}
	tune := float64(hz) / base
	if tune < .5 {
		tune = .5
	}
	if tune > 2 {
		tune = 2
	}
	v.params.Tune = tune
}

// TomTuneHz returns the voice's current fundamental in Hz: its Tune times
// the profile base frequency.
func (v *Voice) TomTuneHz() float32 {
	return float32(v.params.Tune * tomBaseHz(v))
}

// GraceSnareParams are the crisp, high-head, short ghost-note settings a
// grace strike wants, independent of the main snare's params.
func GraceSnareParams() Params {
	return Params{Tune: 1.33, Decay: .42, Position: .22, Humanize: .012}
}

// NewMarchingSnare builds a high-tension Kevlar-head marching snare voice
// with crisp wire snap and tight head decay (~240 Hz fundamental).
func NewMarchingSnare(sampleRate int, seed uint32) (*Voice, error) {
	v, err := NewVoice(Snare, sampleRate, seed)
	if err != nil {
		return nil, err
	}
	v.params = Params{Tune: 1.33, Decay: .34, Position: .22, Humanize: .015}
	return v, nil
}

// MarchingQuadHz returns the four ordered tenor frequencies (196, 247, 294, 349 Hz).
var MarchingQuadHz = [4]float32{196, 247, 294, 349}

// NewMarchingQuad builds one drum (index 0..3 low-to-high) of a four-drum
// marching tenor line with crisp attack bend and short punchy decay.
func NewMarchingQuad(drum int, sampleRate int, seed uint32) (*Voice, error) {
	if drum < 0 {
		drum = 0
	}
	if drum >= len(MarchingQuadHz) {
		drum = len(MarchingQuadHz) - 1
	}
	profile := TomHigh
	if drum == 0 {
		profile = TomMid
	}
	v, err := NewVoice(profile, sampleRate, seed^uint32(drum+1)*0x85ebca6b)
	if err != nil {
		return nil, err
	}
	v.SetTomTuneHz(MarchingQuadHz[drum])
	v.params.Decay = 0.28 - float64(0.02*float64(drum))
	v.params.Position = 0.45
	v.params.Humanize = 0.012
	return v, nil
}

// MarchingBassHz returns the five ordered marching bass drum pitches (50, 65, 82, 103, 130 Hz).
var MarchingBassHz = [5]float32{50, 65, 82, 103, 130}

// NewMarchingBass builds one drum (index 0..4 low-to-high) of a five-drum
// tonal marching bass line with controlled low-end decay and clear attack.
func NewMarchingBass(drum int, sampleRate int, seed uint32) (*Voice, error) {
	if drum < 0 {
		drum = 0
	}
	if drum >= len(MarchingBassHz) {
		drum = len(MarchingBassHz) - 1
	}
	v, err := NewVoice(TomLow, sampleRate, seed^uint32(drum+1)*0xc2b2ae35)
	if err != nil {
		return nil, err
	}
	v.SetTomTuneHz(MarchingBassHz[drum])
	v.params.Decay = 0.30 - float64(0.02*float64(drum))
	v.params.Position = 0.35
	v.params.Humanize = 0.012
	return v, nil
}

// CrowdParams are the modeled-lane settings for a crowd bus lane.
func CrowdParams(kind CrowdKind) Params {
	if kind == CrowdShout {
		return Params{Tune: 1.18, Decay: 1.4, Position: .35, Humanize: .02}
	}
	return Params{Tune: .85, Decay: 1.2, Position: .35, Humanize: .02}
}

// CrowdFormants returns the three formant center frequencies (Hz) of a
// crowd preset: vowel-like F1/F2/F3, low for stand, raised for shout.
func CrowdFormants(kind CrowdKind) [3]float32 {
	if kind == CrowdShout {
		return [3]float32{730, 2100, 3400}
	}
	return [3]float32{500, 1500, 2500}
}

// ParseBandModel resolves the band-only model names accepted in kit lanes:
// snare_grace (a crisp grace voicing of the snare profile), crowd_stand and
// crowd_shout (crowd buses on the hat-open noise body), and the marching
// battery names (marching_snare, marching_grace, marching_rim,
// marching_click, marching_quad1..4, marching_bass1..5, marching_crash,
// marching_choke), which resolve to their underlying profiles; use
// BandRoleForName for the full battery role. It reports the underlying
// profile plus the band flavor so the caller can set params; ok is false
// for anything else, including the plain profile names, which
// ParseProfile already handles.
func ParseBandModel(name string) (profile Profile, grace bool, crowd CrowdKind, ok bool) {
	switch name {
	case "snare_grace":
		return Snare, true, CrowdStand, true
	case "crowd_stand":
		return HatOpen, false, CrowdStand, true
	case "crowd_shout":
		return HatOpen, false, CrowdShout, true
	case "marching_snare":
		return Snare, false, CrowdStand, true
	case "marching_grace":
		return Snare, true, CrowdStand, true
	case "marching_rim":
		return Rimshot, false, CrowdStand, true
	case "marching_click":
		return CrossStick, false, CrowdStand, true
	case "marching_quad1":
		return TomMid, false, CrowdStand, true
	case "marching_quad2", "marching_quad3", "marching_quad4":
		return TomHigh, false, CrowdStand, true
	case "marching_bass1", "marching_bass2", "marching_bass3", "marching_bass4", "marching_bass5":
		return TomLow, false, CrowdStand, true
	case "marching_crash", "marching_choke":
		return Crash, false, CrowdStand, true
	case "concert_snare":
		return Snare, false, CrowdStand, true
	case "timpani1", "timpani_low", "timpani2", "timpani_mid", "timpani3", "timpani_high":
		return TomLow, false, CrowdStand, true
	case "concert_bass", "gran_cassa":
		return TomLow, false, CrowdStand, true
	case "orch_crash":
		return Crash, false, CrowdStand, true
	}
	return 0, false, CrowdStand, false
}

// BandDrumRole identifies one drum of the persistent marching battery.
type BandDrumRole int

const (
	BandDrumSnare BandDrumRole = iota
	BandDrumGrace
	BandDrumRim
	BandDrumClick
	BandDrumQuad1
	BandDrumQuad2
	BandDrumQuad3
	BandDrumQuad4
	BandDrumBass1
	BandDrumBass2
	BandDrumBass3
	BandDrumBass4
	BandDrumBass5
	BandDrumCrash
	BandDrumChoke
	BandDrumConcertSnare
	BandDrumTimpani1
	BandDrumTimpani2
	BandDrumTimpani3
	BandDrumConcertBass
	BandDrumOrchCrash
	BandDrumCount
)

var bandDrumNames = [BandDrumCount]string{
	"marching_snare", "marching_grace", "marching_rim", "marching_click",
	"marching_quad1", "marching_quad2", "marching_quad3", "marching_quad4",
	"marching_bass1", "marching_bass2", "marching_bass3", "marching_bass4", "marching_bass5",
	"marching_crash", "marching_choke",
	"concert_snare", "timpani1", "timpani2", "timpani3", "concert_bass", "orch_crash",
}

// Name returns the canonical marching model name for the role.
func (r BandDrumRole) Name() string {
	if r < 0 || r >= BandDrumCount {
		return ""
	}
	return bandDrumNames[r]
}

// BandRoleForName resolves a marching battery model name to its role.
func BandRoleForName(name string) (BandDrumRole, bool) {
	switch name {
	case "timpani_low":
		return BandDrumTimpani1, true
	case "timpani_mid":
		return BandDrumTimpani2, true
	case "timpani_high":
		return BandDrumTimpani3, true
	case "gran_cassa":
		return BandDrumConcertBass, true
	}
	for role, candidate := range bandDrumNames {
		if name == candidate {
			return BandDrumRole(role), true
		}
	}
	return BandDrumSnare, false
}

// NewGraceSnare builds a snare voice preset for grace notes. TriggerGrace
// on any snare voice rings the grace strike independently of the main
// strike; this constructor just presets the main params to match.
func NewGraceSnare(sampleRate int, seed uint32) (*Voice, error) {
	v, err := NewVoice(Snare, sampleRate, seed)
	if err != nil {
		return nil, err
	}
	v.params = GraceSnareParams()
	return v, nil
}

// NewCrowdVoice builds a crowd bus voice: a long noise body (the hat-open
// recipe) ringing through the three-band crowd formant bank preset for
// kind, so stand and shout round the same excitation differently.
func NewCrowdVoice(kind CrowdKind, sampleRate int, seed uint32) (*Voice, error) {
	v, err := NewVoice(HatOpen, sampleRate, seed^uint32(kind+1)*0x9e3779b9)
	if err != nil {
		return nil, err
	}
	v.params = CrowdParams(kind)
	centers := CrowdFormants(kind)
	v.SetCrowdFormant(kind, centers[0])
	return v, nil
}

func (v *Voice) configureFormant(centers [3]float64, bw float64) {
	if v.rate <= 0 {
		return
	}
	if bw < 0 {
		bw = 0
	}
	if bw > 1 {
		bw = 1
	}
	radius := detmath.Exp(-(.05 + float64(.35*bw)))
	for i, f := range centers {
		if f < 20 {
			f = 20
		}
		if maxF := .45 * v.rate; f > maxF {
			f = maxF
		}
		v.band.centers[i] = f
		v.band.radius[i] = radius
		v.band.coeff[i] = 2 * radius * detmath.Cos(2*math.Pi*f/v.rate)
	}
	if v.band.formantOn {
		v.band.y1, v.band.y2 = [3]float64{}, [3]float64{}
	}
	v.band.formantOn = true
}

// SetFormant turns on the three-band formant bank at centers
// 0.55*freq, freq, 1.9*freq Hz with bandwidth control bw (0..1).
func (v *Voice) SetFormant(freqHz, bw float32) {
	if v == nil || !(freqHz > 0) || freqHz > 1e6 {
		return
	}
	f := float64(freqHz)
	v.configureFormant([3]float64{.55 * f, f, 1.9 * f}, float64(bw))
}

// SetCrowdFormant turns on the crowd formant bank for kind, scaled so the
// first center lands on freqHz. A non-positive freqHz uses the preset.
func (v *Voice) SetCrowdFormant(kind CrowdKind, freqHz float32) {
	if v == nil {
		return
	}
	v.band.crowd = kind
	preset := CrowdFormants(kind)
	scale := 1.0
	if freqHz > 0 && preset[0] > 0 {
		scale = float64(freqHz) / float64(preset[0])
	}
	bw := .3
	if kind == CrowdShout {
		bw = .22
	}
	v.configureFormant([3]float64{float64(preset[0]) * scale, float64(preset[1]) * scale, float64(preset[2]) * scale}, bw)
}

func (v *Voice) formantNext(input float64) float64 {
	sum := 0.0
	for i := range v.band.centers {
		r := v.band.radius[i]
		y := float64(input*(1-r)) + float64(v.band.coeff[i]*v.band.y1[i]) - float64(r*r*v.band.y2[i])
		v.band.y2[i] = v.band.y1[i]
		v.band.y1[i] = y
		sum += y
	}
	return float64(.55*input) + float64(.45*(sum/3)*1.5)
}

// TriggerGrace strikes the independent secondary grace pipeline with a
// unit velocity (clamped to 0..1). It never touches the main strike: a
// main Hit straight after a grace note keeps the grace ringing, and vice
// versa, because the grace lives in bandState, outside the current/old
// 1 ms fade pair. Only a new TriggerGrace re-voices the grace slot itself.
func (v *Voice) TriggerGrace(velocity float32) {
	if v == nil || !(velocity > 0) {
		return
	}
	if velocity > 1 {
		velocity = 1
	}
	vel127 := uint8(float32(velocity*127) + .5)
	if vel127 == 0 {
		vel127 = 1
	}
	v.initGrace(vel127)
}

func (v *Voice) initGrace(velocity uint8) {
	s := &v.band.grace
	*s = strike{active: true}
	v.band.graceSeq++
	// The grace voicing is derived from the snare recipe whatever the main
	// profile is, so a grace on a snare lane always reads as a crisp,
	// high, short ghost note; other profiles keep their own body recipe
	// with the same crisp shortening applied.
	r := &recipes[Snare]
	if v.profile != Snare && v.profile != Rimshot {
		r = &recipes[v.profile]
	}
	variation := v.band.graceSeq & 3
	s.noise = v.seed ^ uint32(v.profile+1)*0x67726163 ^ (variation+1)*0x85ebca6b
	vel := float64(min(velocity, 127)) / 127
	strength := vel * math.Sqrt(vel)
	hardness := vel * vel
	// Crisp head: higher fundamental than the main params, much shorter
	// contact and ring, more wire noise relative to body.
	tune := v.params.Tune * 1.12
	s.contact = max(2, int(r.contact*.55*(1.7-float64(1.1*hardness))*v.rate))
	s.remaining = int(max(r.t60, r.noiseT60)*.55*v.params.Decay*3*v.rate) + s.contact
	s.noiseAmp = r.noise * strength * 1.15 * (.4 + float64(.6*hardness))
	s.noisePole = detmath.Exp(-detmath.Log(1000) / (r.noiseT60 * .62 * v.params.Decay * v.rate))
	s.filter.configure(r.low*1.25, r.high, v.rate)
	s.followerA = 1 - detmath.Exp(-1/(.0008*v.rate))
	s.bendAlpha = 1 - detmath.Exp(-1/(.024*v.rate))
	s.bodyCoupling = .65 * vel * vel
	weightSum := 0.0
	for i := 0; i < r.count; i++ {
		if r.frequency*tune*membraneRatios[i] < .45*v.rate {
			weightSum += membraneWeights[i]
		}
	}
	if weightSum == 0 {
		weightSum = 1
	}
	level := r.level * strength
	for i := 0; i < r.count; i++ {
		frequency := r.frequency * tune * membraneRatios[i]
		if frequency >= .45*v.rate {
			continue
		}
		m := &s.modes[s.count]
		decay := r.t60 * .55 * v.params.Decay / (1 + float64(.24*float64(i)))
		radius := detmath.Exp(-detmath.Log(1000) / (decay * v.rate))
		_, c := detmath.Sincos(2 * math.Pi * frequency / v.rate)
		sn, _ := detmath.Sincos(2 * math.Pi * frequency / v.rate)
		m.s, m.c = sn*radius, c*radius
		m.targetS, m.targetC = m.s, m.c
		brightness := 1.0
		if i > 0 {
			brightness = .35 + float64(.65*hardness)
		}
		gain := level * membraneWeights[i] / weightSum * brightness
		m.x = gain
		s.count++
	}
}

// nextBand adds the independent grace strike to the main output and, when
// a formant bank is configured, rounds the sum through it. Called from
// Next only under `if modeledKitBandEnabled`.
func (v *Voice) nextBand(input float64) float64 {
	output := input
	if v.band.grace.active {
		output += v.nextStrike(&v.band.grace)
	}
	if v.band.formantOn {
		output = v.formantNext(output)
	}
	return output
}

func (v *Voice) bandActive() bool { return v.band.grace.active }

func (v *Voice) bandChoke() { v.band.grace.active = false }

func (v *Voice) bandClear() {
	v.band.grace = strike{}
	v.band.graceSeq = 0
	v.band.y1, v.band.y2 = [3]float64{}, [3]float64{}
}

// --- Persistent battery (Tier 1-A) ---
//
// BatteryState is one marching drum whose modal resonators keep ringing
// across hits: a roll never resets running phase or energy. Each mode is an
// explicit rounded float32 phasor recurrence
//
//	z_i[n+1] = r_i * exp(j*omega_i) * z_i[n] + g_i(hand, zone, take) * pulse[n]
//
// driven only through a short shaped contact pulse and a smooth excitation
// limiter. A short head-tension state bends the poles slightly after a hit,
// a continuous band-limited wire-noise follower (rectified head velocity
// above a tension threshold) keeps wire memory across strokes, per-contact
// noise is seeded from the full 64-bit stroke id, and a persistent 20 Hz DC
// blocker cleans the output. Every method is allocation-free.

const batteryModes = 12

const batteryMaxModes = 16

type batteryMode struct {
	re, im float32
	cosB   float32
	sinB   float32
	omega  float32
	radius float32
	weight float32
	bend   float32
}

var bronzePlateRatios = [batteryMaxModes]float64{1.000, 1.008, 1.405, 1.417, 1.955, 1.970, 2.750, 2.772, 3.710, 3.742, 5.920, 5.968, 4.58, 6.94, 8.62, 10.68}

var bronzePlateWeights = [batteryMaxModes]float64{0.22, 0.20, 0.34, 0.31, 0.38, 0.35, 0.54, 0.50, 0.50, 0.47, 0.56, 0.52, 0.60, 0.62, 0.58, 0.56}

// timpaniRatios are the harmonic kettle-coupled mode ratios of a timpani:
// the fundamental (1.0) and the fifth (1.50) carry the pitch, the upper
// ratios are the kettle modes above them.
var timpaniRatios = [batteryModes]float64{1.0, 1.50, 1.98, 2.44, 2.91, 3.39, 3.88, 4.38, 4.90, 5.42, 6.0, 6.6}

var timpaniWeights = [batteryModes]float64{0.36, 0.30, 0.16, 0.12, 0.09, 0.07, 0.05, 0.04, 0.03, 0.025, 0.02, 0.015}

// rimshotRatios/rimshotWeights are the steel rim + shared snare head modes
// of a unified rimshot: inharmonic rim partials above a membrane-like low
// head, with the steel modes (i >= 5) ringing longest in NewBatteryState.
var rimshotRatios = [batteryModes]float64{1.0, 1.593, 2.136, 2.296, 2.653, 3.52, 5.18, 6.84, 8.95, 11.4, 14.2, 17.6}

var rimshotWeights = [batteryModes]float64{0.34, 0.26, 0.20, 0.16, 0.14, 0.22, 0.20, 0.18, 0.15, 0.12, 0.09, 0.07}

// A marching bass has two coupled heads. The close second mode gives
// their low resonance a beating tail. The single-headed quads carry
// more of the inharmonic upper modes under the stick.
var bassHeadRatios = [batteryModes]float64{1, 1.116, 1.58, 2.132, 2.32, 2.66, 3.07, 3.63, 4.72, 6.58, 8.62, 10.8}
var bassHeadWeights = [batteryModes]float64{.685, .252, .375, .28, .25, .26, .20, .194, .17, .127, .116, .106}
var quadHeadRatios = [batteryModes]float64{1, 1.593, 2.136, 2.296, 2.655, 2.93, 3.65, 4.057, 5.14, 6.21, 8.07, 9.85}
var quadHeadWeights = [batteryModes]float64{.58, .39, .47, .36, .32, .34, .315, .29, .224, .206, .188, .17}

func isMarchingBass(role BandDrumRole) bool {
	return role >= BandDrumBass1 && role <= BandDrumBass5
}

func isMarchingQuad(role BandDrumRole) bool {
	return role >= BandDrumQuad1 && role <= BandDrumQuad4
}

func isPlateRole(role BandDrumRole) bool {
	return role == BandDrumCrash || role == BandDrumChoke || role == BandDrumOrchCrash
}

func isTimpaniRole(role BandDrumRole) bool {
	return role >= BandDrumTimpani1 && role <= BandDrumTimpani3
}

// BatteryState is a persistent marching-battery drum. Construct it with
// NewBatteryState; the zero value is an idle, silent drum.
type BatteryState struct {
	sampleRate   int
	role         BandDrumRole
	seed         uint64
	noiseSeed    uint32
	initialNoise uint32
	modes        [batteryMaxModes]batteryMode
	modeGain     [batteryMaxModes]float32
	modeQuad     [batteryMaxModes]float32
	modeCount    int
	tension      float32
	tensionDecay float32
	contactLen   int
	contactPos   int
	contactForce float32
	contactRNG   uint32
	limiter      float32
	level        float32
	noiseLevel   float32
	threshold    float32
	wireEnv      float32
	wireLP       float32
	wireLP2      float32
	wireHP       float32
	wireLPAlpha  float32
	wireHPAlpha  float32
	wireAtkAlpha float32
	wireRelAlpha float32
	inPressRoll  bool
	pressRollEnv float32
	pressRollTarget float32
	pressRollAtkAlpha float32
	pressRollRelAlpha float32
	pressRollAtkAlphaFast float32
	pressRollRelAlphaFast float32
	pressRollRelAlphaL float32
	pressRollRelAlphaR float32
	pressRollHandTilt float32
	pressRollHand        seq.Hand
	rollRunLen           int
	rollForceAvg         float32
	prevRollHand         seq.Hand
	chokeSeq             uint32
	platePeakEnv float32
	platePeakAtkAlpha float32
	platePeakRelAlpha float32
	pressRollDense bool
	wireBuzzSeed uint32
	wireBuzzLP   float32
	wireBuzzLP2  float32
	wireBuzzHP   float32
	wireBuzzLPAlpha float32
	wireBuzzLPAlphaDark float32
	wireBuzzLPAlphaBright float32
	wireBuzzHPAlpha float32
	prevModal    float32
	dcPrevX      float32
	dcPrevY      float32
	dcCoeff      float32
	framesSinceHit int
	stickEnv        float32
	stickDecay      float32
	stickTapDecay   float32
	stickLP         float32
	stickHP         float32
	stickLPAlpha    float32
	stickLPAlphaAct float32
	stickHPAlpha    float32
	plateLoWashEnv float32
	plateMidWashEnv float32
	plateHiWashEnv  float32
	plateAirWashEnv float32
	plateLoWashDecay float32
	plateMidWashDecay float32
	plateHiWashDecay  float32
	plateAirWashDecay float32
	plateBloomEnv   float32
	plateBloomAlpha float32
	plateMidBloomEnv float32
	plateLoBloomEnv  float32
	plateMidBloomAlpha float32
	plateLoBloomAlpha  float32
	plateShimmer1Re float32
	plateShimmer1Im float32
	plateShimmer1Cos float32
	plateShimmer1Sin float32
	plateShimmer2Re float32
	plateShimmer2Im float32
	plateShimmer2Cos float32
	plateShimmer2Sin float32
	plateShimmer3Re float32
	plateShimmer3Im float32
	plateShimmer3Cos float32
	plateShimmer3Sin float32
	platePrevWhite float32
	plateLoLP   float32
	plateLoLP2  float32
	plateLoHP   float32
	plateMidLP   float32
	plateMidLP2  float32
	plateMidHP   float32
	plateHiLP    float32
	plateHiLP2   float32
	plateHiHP    float32
	plateAirLP   float32
	plateAirLP2  float32
	plateAirHP   float32
	plateLoLPAlpha float32
	plateLoHPAlpha float32
	plateMidLPAlpha float32
	plateMidHPAlpha float32
	plateHiLPAlpha  float32
	plateHiHPAlpha  float32
	plateAirLPAlpha float32
	plateAirHPAlpha float32
	apBuf0 [23]float32
	apBuf1 [37]float32
	apBuf2 [59]float32
	apBuf3 [89]float32
	apIdx  [4]int
	strokePitch  float32
	strokeHeadScale float32
	strokeWireScale float32
	strokeStickScale float32
	strokeWireRelAlpha float32
	reboundCount int
	reboundWait  [8]int
	reboundForce [8]float32
	reboundHand  [8]seq.Hand
	reboundZone  [8]seq.StrokeZone
	reboundSeed  [8]uint64
	choking      bool
	rapidMode    bool
	chokeDecay   float32
	chokeHiDecay float32
	chokeMidDecay float32
	chokeLoDecay float32
	chokeThudEnv float32
	chokeThudLP float32
	chokeThudDecay float32
	chokeThudAlpha float32
	chokeClampDelay int
	chokeScrapeEnv float32
	chokeScrapeDecay float32
	chokeScrapeLP float32
	chokeScrapeHP float32
	chokeScrapeLPAlpha float32
	chokeScrapeHPAlpha float32
	chokePrePeak float32
	chokeThudRe float32
	chokeThudIm float32
	chokeThudSign float32
	chokeScrapeBend float32
	chokeThudCos float32
	chokeThudSin float32
	chokeScrape1Re float32
	chokeScrape1Im float32
	chokeScrape1Cos float32
	chokeScrape1Sin float32
	chokeScrape2Re float32
	chokeScrape2Im float32
	chokeScrape2Cos float32
	chokeScrape2Sin float32
	chokeFrames  int
	chokeLimit   int
}

type batteryRoleConfig struct {
	baseFreq   float64
	t60        float64
	level      float32
	noiseLevel float32
	tensionMS  float64
	contactMS  float64
	threshold  float32
	wireHPHz   float64
	wireLPHz   float64
	stickHP    float64
	stickLP    float64
}

func batteryConfigFor(role BandDrumRole) batteryRoleConfig {
	switch role {
	case BandDrumGrace:
		return batteryRoleConfig{300, .18, .8, .40, 22, .8, .012, 1800, 5200, 2200, 7500}
	case BandDrumRim:
		return batteryRoleConfig{318, 0.185, 1.0, 0.66, 25, 0.36, 0.0018, 1500, 6800, 2200, 7500}
	case BandDrumClick:
		return batteryRoleConfig{1320, 0.038, 1.68, 0.08, 16, 0.38, 0.02, 1600, 5400, 1800, 6200}
	case BandDrumQuad1:
		return batteryRoleConfig{196, .220, 1.05, .025, 15, .72, .035, 1200, 3800, 1200, 4600}
	case BandDrumQuad2:
		return batteryRoleConfig{247, .212, 1.05, .025, 14, .72, .035, 1200, 3800, 1200, 4600}
	case BandDrumQuad3:
		return batteryRoleConfig{294, .202, 1.05, .025, 13, .72, .035, 1200, 3800, 1200, 4600}
	case BandDrumQuad4:
		return batteryRoleConfig{349, .192, 1.05, .025, 12, .72, .035, 1200, 3800, 1200, 4600}
	case BandDrumBass1:
		return batteryRoleConfig{50, .46, 1.0, .10, 40, 1.6, .02, 600, 2600, 600, 3100}
	case BandDrumBass2:
		return batteryRoleConfig{65, .44, 1.0, .10, 40, 1.5, .02, 600, 2600, 600, 3100}
	case BandDrumBass3:
		return batteryRoleConfig{82, .42, 1.0, .10, 40, 1.4, .02, 600, 2600, 600, 3100}
	case BandDrumBass4:
		return batteryRoleConfig{103, .40, 1.0, .10, 38, 1.3, .02, 600, 2600, 600, 3100}
	case BandDrumBass5:
		return batteryRoleConfig{130, .38, 1.0, .10, 38, 1.3, .02, 600, 2600, 600, 3100}
	case BandDrumCrash:
		return batteryRoleConfig{780, 2.8, .80, .58, 45, .38, .01, 2000, 4800, 2200, 7500}
	case BandDrumChoke:
		return batteryRoleConfig{780, 2.2, .80, .58, 45, .38, .01, 2000, 4800, 2200, 7500}
	case BandDrumConcertSnare:
		return batteryRoleConfig{195, .42, 1.0, .62, 25, 1.0, .0013, 1600, 8200, 2200, 7500}
	case BandDrumTimpani1:
		return batteryRoleConfig{87.3, 1.45, 1.65, 0.0, 40, 1.65, .02, 600, 2600, 2200, 7500}
	case BandDrumTimpani2:
		return batteryRoleConfig{116.5, 1.30, 1.65, 0.0, 40, 1.65, .02, 600, 2600, 2200, 7500}
	case BandDrumTimpani3:
		return batteryRoleConfig{174.6, 1.12, 1.65, 0.0, 40, 1.65, .02, 600, 2600, 2200, 7500}
	case BandDrumConcertBass:
		return batteryRoleConfig{42, 1.12, 1.0, .05, 40, 1.6, .02, 600, 2600, 2200, 7500}
	case BandDrumOrchCrash:
		return batteryRoleConfig{640, 3.4, .80, .64, 45, .42, .01, 2000, 4800, 2200, 7500}
	default: // BandDrumSnare: high-tension Kevlar marching snare
		return batteryRoleConfig{318, .165, 1.0, .58, 25, 1.0, .0012, 1500, 9500, 2600, 9800}
	}
}

func batteryMix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

func batteryUnit(h uint64) float64 {
	return float64(float64(h>>11) * (1.0 / 9007199254740992.0))
}

func batteryNextRand(state *uint32) float32 {
	x := *state
	if x == 0 {
		x = 0x9e3779b9
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*state = x
	return float32(float64(int32(x)) / 2147483648.0)
}

// NewBatteryState builds a persistent battery drum for role at sampleRate.
func NewBatteryState(sampleRate int, role BandDrumRole, seed uint64) (*BatteryState, error) {
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 {
		return nil, Error("battery sample rate must be 44100, 48000, or 96000")
	}
	if role < 0 || role >= BandDrumCount {
		return nil, Error("battery drum role is out of range")
	}
	rate := float64(sampleRate)
	cfg := batteryConfigFor(role)
	b := &BatteryState{
		sampleRate: sampleRate, role: role, seed: seed,
		level: cfg.level, noiseLevel: cfg.noiseLevel, threshold: cfg.threshold,
		limiter: 1,
	}
	b.noiseSeed = uint32(batteryMix64(seed ^ 0x62617474))
	if b.noiseSeed == 0 {
		b.noiseSeed = 0x9e3779b9
	}
	b.initialNoise = b.noiseSeed
	b.tensionDecay = float32(detmath.Exp(-1.0 / (cfg.tensionMS / 1000.0 * rate)))
	b.dcCoeff = float32(detmath.Exp(-2 * math.Pi * 20 / rate))
	b.wireLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*cfg.wireLPHz/rate))
	b.wireHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*cfg.wireHPHz/rate))
	b.wireAtkAlpha = float32(1 - detmath.Exp(-1.0/(0.0012*rate)))
	b.wireRelAlpha = float32(1 - detmath.Exp(-1.0/(0.035*rate)))
	b.wireBuzzSeed = uint32(batteryMix64(seed ^ 0x77697265))
	if b.wireBuzzSeed == 0 {
		b.wireBuzzSeed = 0x9e3779b9
	}
	b.pressRollAtkAlpha = float32(1 - detmath.Exp(-1.0/(0.014 * rate)))
	b.pressRollRelAlpha = float32(1 - detmath.Exp(-1.0/(0.085 * rate)))
	b.pressRollAtkAlphaFast = float32(1 - detmath.Exp(-1.0/(0.016 * rate)))
	b.pressRollRelAlphaFast = float32(1 - detmath.Exp(-1.0/(0.044 * rate)))
	b.pressRollRelAlphaL = float32(1 - detmath.Exp(-1.0/(0.048 * rate)))
	b.pressRollRelAlphaR = float32(1 - detmath.Exp(-1.0/(0.048 * rate)))
	b.platePeakAtkAlpha = float32(1 - detmath.Exp(-1.0/(0.001 * rate)))
	b.platePeakRelAlpha = float32(1 - detmath.Exp(-1.0/(0.045 * rate)))
	b.pressRollDense = true
	b.wireBuzzLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*7600/rate))
	b.wireBuzzLPAlphaDark = float32(1 - detmath.Exp(-2*math.Pi*4600/rate))
	b.wireBuzzLPAlphaBright = float32(1 - detmath.Exp(-2*math.Pi*8200/rate))
	b.wireBuzzHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*2000/rate))
	b.stickDecay = float32(detmath.Exp(-1.0 / (0.0025 * rate)))
	b.stickTapDecay = float32(detmath.Exp(-1.0 / (0.0020 * rate)))
	{
		stickLPHz := cfg.stickLP
		if stickLPHz <= 0 {
			stickLPHz = 7500
		}
		stickHPHz := cfg.stickHP
		if stickHPHz <= 0 {
			stickHPHz = 2200
		}
		b.stickLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*stickLPHz/rate))
		b.stickHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*stickHPHz/rate))
	}
	if isMarchingBass(role) {
		b.stickDecay = float32(detmath.Exp(-1.0 / (0.013 * rate)))
	} else if isMarchingQuad(role) {
		b.stickDecay = float32(detmath.Exp(-1.0 / (0.009 * rate)))
	} else if isTimpaniRole(role) {
		b.stickLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*2150/rate))
		b.stickHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*820/rate))
		b.stickDecay = float32(detmath.Exp(-1.0 / (0.0105 * rate)))
		b.stickTapDecay = b.stickDecay
	}
	b.stickLPAlphaAct = b.stickLPAlpha
	b.plateLoWashDecay = float32(detmath.Exp(-detmath.Log(1000) / (1.50 * cfg.t60 * rate)))
	b.plateMidWashDecay = float32(detmath.Exp(-detmath.Log(1000) / (1.16 * cfg.t60 * rate)))
	b.plateHiWashDecay = float32(detmath.Exp(-detmath.Log(1000) / (0.48 * cfg.t60 * rate)))
	b.plateAirWashDecay = float32(detmath.Exp(-detmath.Log(1000) / (0.24 * cfg.t60 * rate)))
	b.plateBloomAlpha = float32(1 - detmath.Exp(-1.0/(0.012*rate)))
	b.plateMidBloomAlpha = float32(1 - detmath.Exp(-1.0/(0.055*rate)))
	b.plateLoBloomAlpha = float32(1 - detmath.Exp(-1.0/(0.085*rate)))
	{
		s1, c1 := detmath.Sincos(2 * math.Pi * 165 / rate)
		b.chokeThudSin, b.chokeThudCos = float32(s1), float32(c1)
		s2, c2 := detmath.Sincos(2 * math.Pi * 1150 / rate)
		b.chokeScrape1Sin, b.chokeScrape1Cos = float32(s2), float32(c2)
		s3, c3 := detmath.Sincos(2 * math.Pi * 1820 / rate)
		b.chokeScrape2Sin, b.chokeScrape2Cos = float32(s3), float32(c3)
	}
	{
		s1, c1 := detmath.Sincos(2 * math.Pi * 0.73 / rate)
		b.plateShimmer1Sin, b.plateShimmer1Cos = float32(s1), float32(c1)
		b.plateShimmer1Re = 1
		s2, c2 := detmath.Sincos(2 * math.Pi * 1.89 / rate)
		b.plateShimmer2Sin, b.plateShimmer2Cos = float32(s2), float32(c2)
		b.plateShimmer2Re = 1
		s3, c3 := detmath.Sincos(2 * math.Pi * 3.17 / rate)
		b.plateShimmer3Sin, b.plateShimmer3Cos = float32(s3), float32(c3)
		b.plateShimmer3Re = 1
	}
	b.chokeDecay = float32(detmath.Exp(-1.0 / (0.0024 * rate)))
	b.chokeHiDecay = float32(detmath.Exp(-1.0 / (0.0013 * rate)))
	b.chokeMidDecay = float32(detmath.Exp(-1.0 / (0.0026 * rate)))
	b.chokeLoDecay = float32(detmath.Exp(-1.0 / (0.0046 * rate)))
	b.chokeThudDecay = float32(detmath.Exp(-1.0 / (0.0032 * rate)))
	b.chokeThudAlpha = float32(1 - detmath.Exp(-2*math.Pi*320/rate))
	b.chokeScrapeDecay = float32(detmath.Exp(-1.0 / (0.0028 * rate)))
	b.chokeScrapeLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*2800/rate))
	b.chokeScrapeHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*800/rate))
	b.chokeLimit = int(float64(0.020*rate) + 0.5)
	if b.chokeLimit < 1 {
		b.chokeLimit = 1
	}
	b.strokeHeadScale = 1
	b.strokeWireScale = 1
	b.strokeStickScale = 1
	b.strokeWireRelAlpha = b.wireRelAlpha
	b.plateLoLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*1600/rate))
	b.plateLoHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*550/rate))
	b.plateMidLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*2350/rate))
	b.plateMidHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*1200/rate))
	b.plateHiLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*8600/rate))
	b.plateHiHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*4100/rate))
	b.plateAirLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*11000/rate))
	b.plateAirHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*6200/rate))
	plate := isPlateRole(role)
	timpani := isTimpaniRole(role)
	b.modeCount = batteryModes
	if plate {
		b.modeCount = batteryMaxModes
	}
	for i := 0; i < b.modeCount; i++ {
		var ratio, weight float64
		if plate {
			ratio = bronzePlateRatios[i]
			weight = bronzePlateWeights[i]
		} else if role == BandDrumRim || role == BandDrumClick {
			// Unified snare rimshot; the click reuses the dry hoop ratios
			// at its own short t60, so it stays a dry stick click.
			ratio = rimshotRatios[i]
			weight = rimshotWeights[i]
		} else if timpani {
			ratio = timpaniRatios[i]
			weight = timpaniWeights[i]
			if i == 0 {
				weight *= 1.75 // fundamental carries the kettle pitch
			} else if i == 1 {
				weight *= 1.55 // fifth carries the kettle pitch
			} else if i >= 4 {
				weight *= 0.62 // soften upper kettle modes so the pitch sings
			}
		} else if isMarchingBass(role) {
			ratio, weight = bassHeadRatios[i], bassHeadWeights[i]
		} else if isMarchingQuad(role) {
			ratio, weight = quadHeadRatios[i], quadHeadWeights[i]
		} else if i < 10 {
			ratio = membraneRatios[i]
			weight = membraneWeights[i]
		} else if i == 10 {
			ratio = 5.2
			weight = .05
		} else {
			ratio = 7.8
			weight = .04
		}
		freq := cfg.baseFreq * ratio
		m := &b.modes[i]
		if freq >= .45*rate {
			m.radius = float32(detmath.Exp(-detmath.Log(1000) / (0.01 * rate)))
			m.weight = 0
			continue
		}
		sn, cs := detmath.Sincos(2 * math.Pi * freq / rate)
		m.cosB = float32(cs)
		m.sinB = float32(sn)
		m.omega = float32(2 * math.Pi * freq / rate)
		var t60 float64
		if plate {
			// Spread t60 across the paired beating clusters so no
			// single partial owns the late tail and the >3 kHz
			// metallic partials survive past 1.5 s.
			switch i {
			case 0, 1:
				t60 = 0.48 * cfg.t60
			case 2:
				t60 = 0.96 * cfg.t60
			case 3:
				t60 = 0.90 * cfg.t60
			case 4:
				t60 = 0.94 * cfg.t60
			case 5:
				t60 = 0.89 * cfg.t60
			case 6:
				t60 = 1.04 * cfg.t60
			case 7:
				t60 = 0.98 * cfg.t60
			case 8:
				t60 = 1.04 * cfg.t60
			case 9:
				t60 = 0.98 * cfg.t60
			case 10:
				t60 = 1.18 * cfg.t60
			case 11:
				t60 = 1.12 * cfg.t60
			case 12:
				t60 = 1.24 * cfg.t60
			case 13:
				t60 = 1.24 * cfg.t60
			case 14:
				t60 = 1.22 * cfg.t60
			default:
				t60 = 1.20 * cfg.t60
			}
		} else if timpani {
			// Fundamental and fifth ring longest; kettle modes decay faster.
			if i == 0 {
				t60 = cfg.t60
			} else if i == 1 {
				t60 = 0.92 * cfg.t60
			} else {
				t60 = cfg.t60 / (1 + float64(.18*float64(i)))
			}
		} else if role == BandDrumRim && i >= 5 {
			t60 = 0.90 * cfg.t60 // steel rim modes ring longest
		} else if role == BandDrumSnare && i == 0 {
			t60 = 0.34 * cfg.t60
		} else if role == BandDrumSnare && i == 1 {
			t60 = 0.42 * cfg.t60
		} else if isMarchingBass(role) {
			t60 = cfg.t60 / (1 + float64(.146*float64(i)))
		} else if isMarchingQuad(role) {
			t60 = cfg.t60 / (1 + float64(.11*float64(i)))
		} else {
			t60 = cfg.t60 / (1 + float64(.18*float64(i)))
		}
		m.radius = float32(detmath.Exp(-detmath.Log(1000) / (t60 * rate)))
		if role == BandDrumSnare {
			switch i {
			case 0:
				weight *= 0.50
			case 1:
				weight *= 0.60
			}
		}
		if role == BandDrumSnare && i >= 3 && i <= 6 {
			weight *= 1.25
		}
		m.weight = float32(weight)
		if plate {
			m.bend = 0
		} else if timpani {
			m.bend = 0.008
		} else if isMarchingBass(role) {
			// Tension changes the pitch by a fraction of each mode.
			// A fixed increment in radians per sample doubled the
			// offset in Hz when exporting at 96 kHz instead of 48 kHz.
			m.bend = float32((.185 - float64(.008*float64(i))) * float64(m.omega))
		} else if isMarchingQuad(role) {
			m.bend = float32((0.18 + float64(0.015*float64(i))) * float64(m.omega))
		} else {
			m.bend = float32(.012 + float64(.002*float64(i)))
		}
	}
	return b, nil
}

// ExciteContact excites the drum from a planned contact.
func (b *BatteryState) ExciteContact(c seq.PlannedContact) {
	if b == nil {
		return
	}
	b.Excite(c.Force, c.Pressure, c.Hand, c.Zone, c.Take, c.StrokeID)
}

// Excite strikes (or softly re-strikes) the persistent drum with one shaped
// contact pulse. It never resets the running modes: repeated hits add to
// the ringing energy through a smooth excitation limiter.
func (b *BatteryState) Excite(force, pressure float32, hand seq.Hand, zone seq.StrokeZone, take uint8, strokeID uint64) {
	if b == nil {
		return
	}
	f := float64(force)
	if f != f || f <= 0 {
		return
	}
	if f > 1 {
		f = 1
	}
	p := float64(pressure)
	if p != p {
		p = .5
	}
	if p < 0 {
		p = 0
	}
	if p > 1 {
		p = 1
	}
	impulse := float32(float64(f) * (0.75 + float64(0.45*p)))
	b.choking = false
	b.chokeFrames = 0
	b.chokeThudEnv, b.chokeThudLP = 0, 0
	b.chokeThudRe, b.chokeThudIm = 0, 0
	b.chokeScrape1Re, b.chokeScrape1Im, b.chokeScrape2Re, b.chokeScrape2Im = 0, 0, 0, 0
	b.chokeScrapeEnv, b.chokeScrapeLP, b.chokeScrapeHP, b.chokePrePeak = 0, 0, 0, 0
	b.chokeClampDelay = 0
	plate := isPlateRole(b.role)
	rapidHit := b.framesSinceHit > 0 && b.framesSinceHit < int(0.065*float64(b.sampleRate))
	highPressSnare := p >= 0.72 && (b.role == BandDrumSnare || b.role == BandDrumGrace || b.role == BandDrumConcertSnare)
	buzzSuppress := rapidHit || highPressSnare
	buzzRoll := !plate && highPressSnare
	rapidPressed := rapidHit && highPressSnare
	b.rapidMode = rapidPressed && b.framesSinceHit < int(0.026*float64(b.sampleRate))
	wasRoll := b.inPressRoll || b.pressRollEnv > 0.05
	prevFramesSinceHit := b.framesSinceHit
	b.inPressRoll = buzzRoll
	b.stickLPAlphaAct = b.stickLPAlpha // timpani hits override below (v26)
	densePress := rapidPressed && b.framesSinceHit < int(0.026*float64(b.sampleRate))
	b.pressRollDense = densePress
	prevRollHand := b.prevRollHand
	if buzzRoll {
		if b.framesSinceHit > 0 && b.framesSinceHit < int(0.140*float64(b.sampleRate)) {
			b.rollRunLen++
		} else {
			b.rollRunLen = 1
		}
		b.prevRollHand = hand
	}
	pressHandBias := float32(1)
	if buzzRoll {
		b.pressRollHand = hand
		if b.rollRunLen >= 2 {
			pressHandBias = float32(0.992 + float64(0.016*batteryUnit(batteryMix64(b.seed^uint64(b.rollRunLen)^0x5053))))
			slow := float32((float64(2*batteryUnit(batteryMix64(uint64(b.rollRunLen>>2)^b.seed^0x7773))) - 1) * 0.045)
			wristSlow := float32((float64(2*batteryUnit(batteryMix64(uint64(b.rollRunLen>>3)^b.seed^0x7772))) - 1) * 0.030)
			b.pressRollHandTilt = slow + wristSlow
		} else if densePress {
			pressHandBias = 1.0
			b.pressRollHandTilt = 0
		} else {
			pressHandBias = 1.0
			wrist := float32((float64(2*batteryUnit(batteryMix64((strokeID>>3)^b.seed^0x7772))) - 1) * 0.045)
			b.pressRollHandTilt = wrist
		}
	} else {
		b.pressRollHandTilt = 0
	}
	if buzzRoll && !densePress {
		liveEnergy := b.wireEnv + b.pressRollEnv
		if liveEnergy > 1 {
			liveEnergy = 1
		}
		if liveEnergy < 0 {
			liveEnergy = 0
		}
		damp := float32(0.92) - float32(0.03*liveEnergy)
		if damp < 0.85 {
			damp = 0.85
		}
		b.modes[0].re *= damp
		b.modes[0].im *= damp
		b.modes[1].re *= damp
		b.modes[1].im *= damp
	} else if highPressSnare {
		// Stick-tip pressure gently damps the fundamental shell modes;
		// the diffuse wire-buzz carpet in Next carries the roll instead.
		b.modes[0].re *= 0.91
		b.modes[0].im *= 0.91
		b.modes[1].re *= 0.94
		b.modes[1].im *= 0.94
	}
	if !buzzRoll {
		b.reboundCount = 0
	}
	// Head tension: T = min(1, T + k*impulse^2), decaying in Next.
	{
		tensionK := 0.55
		if buzzSuppress {
			tensionK = 0.14
		}
		isQuad := isMarchingQuad(b.role)
		if isQuad {
			tensionK = 0.24
		}
		t := float32(float64(b.tension) + float64(float64(float32(impulse*impulse))*tensionK))
		if t > 1 {
			t = 1
		}
		if isQuad && t > 0.44 {
			t = 0.44
		}
		b.tension = t
	}
	energy := 0.0
	for i := 0; i < b.modeCount; i++ {
		energy += float64(float32(float64(b.modes[i].re) * float64(b.modes[i].re)))
		energy += float64(float32(float64(b.modes[i].im) * float64(b.modes[i].im)))
	}
	limiter := 1.0 / detmath.Pow(1+float64(0.12*energy), 0.5)
	minLim := 0.50
	if rapidPressed || buzzRoll {
		minLim = 0.68
		limiter = 1.0 / detmath.Pow(1+float64(0.20*energy), 0.5)
	}
	if limiter < minLim {
		limiter = minLim
	}
	b.limiter = float32(limiter)
	// Contact pulse length in the 0.3..1.5 ms band.
	zoneMS := 1.1
	switch zone {
	case seq.ZoneEdge:
		zoneMS = .85
	case seq.ZoneRim:
		zoneMS = .5
	case seq.ZoneStick:
		zoneMS = .35
	}
	ms := zoneMS * (1.15 - float64(.5*f))
	if ms < .3 {
		ms = .3
	}
	if ms > 1.5 {
		ms = 1.5
	}
	cfg := batteryConfigFor(b.role)
	ms *= cfg.contactMS
	if ms < .3 {
		ms = .3
	}
	if ms > 1.5 {
		ms = 1.5
	}
	length := int(float64(b.sampleRate)*ms/1000.0 + 0.5)
	if length < 1 {
		length = 1
	}
	b.contactLen = length
	b.contactPos = 0
	b.contactForce = impulse
	if b.role == BandDrumSnare && !buzzRoll {
		b.contactForce = float32(float64(impulse) * (0.96 + float64(0.08*f*f)))
	}
	if rapidPressed {
		b.contactForce = float32(float64(impulse) * 0.82)
	}
	if buzzRoll && b.rollRunLen == 1 {
		b.rollForceAvg = impulse
	}
	if buzzRoll && b.rollRunLen >= 2 {
		b.rollForceAvg = float32(float64(0.65*float64(b.rollForceAvg)) + float64(0.35*float64(impulse)))
		b.contactForce = float32(float64(0.55*float64(b.rollForceAvg))+float64(0.45*float64(impulse))) * 0.82
	}
	crng := uint32(batteryMix64(strokeID ^ b.seed ^ uint64(hand+1)<<40 ^ uint64(take+1)<<16 ^ uint64(zone+1)<<8))
	if crng == 0 {
		crng = 0x9e3779b9
	}
	b.contactRNG = crng
	h := batteryMix64(strokeID ^ b.seed ^ uint64(hand+1)<<56 ^ uint64(take)<<20 ^ uint64(zone)<<8)
	if buzzRoll {
		handBias := pressHandBias
		jit := float32(0.94 + float64(0.12*batteryUnit(batteryMix64(h^0x5052))))
		basePress := impulse * (0.55 + float32(0.38*float32(p)))
		if basePress > 1 {
			basePress = 1
		}
		if basePress < 0 {
			basePress = 0
		}
		cand := basePress * handBias * jit
		if b.rollRunLen >= 2 && b.framesSinceHit < int(0.065*float64(b.sampleRate)) && b.pressRollTarget > 0 {
			b.pressRollTarget = float32(b.pressRollTarget*0.72) + float32(cand*0.28)
		} else {
			b.pressRollTarget = cand
		}
	}
	{
		headScale := 1 + float64((float64(2*batteryUnit(batteryMix64(h^0xa0e57a11)))-1)*0.18)
		wireScale := 1 + float64((float64(2*batteryUnit(batteryMix64(h^0xb12e57a22)))-1)*0.22)
		stickScale := 1 + float64((float64(2*batteryUnit(batteryMix64(h^0xc53a57a33)))-1)*0.32)
		wireTau := 0.025 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.048-0.025))
		if rapidPressed || (buzzRoll && b.role == BandDrumSnare) {
			// Hand-neutral scales during a snare buzz roll: no HandRight
			// branch on head/wire/stick scale or wireTau (v26). The dense
			// (18 ms) vs non-dense (42 ms) press distinction is preserved
			// by rapidPressed/densePress elsewhere.
			headScale = 1 + float64((2*batteryUnit(batteryMix64(h^0xa0e57a11))-1)*0.04)
			wireScale = 1 + float64((2*batteryUnit(batteryMix64(h^0xb12e57a22))-1)*0.04)
			stickScale = 1 + float64((2*batteryUnit(batteryMix64(h^0xc53a57a33))-1)*0.10)
		} else if !plate && hand == seq.HandRight {
			headScale *= 0.95
			wireScale *= 1.07
			stickScale *= 1.12
			wireTau = 0.024 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.036-0.024))
		} else if !plate {
			headScale *= 1.03
			wireScale *= 0.95
			stickScale *= 0.92
			wireTau = 0.034 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.052-0.034))
		}
		if b.role == BandDrumSnare && !buzzRoll {
			// Velocity-squared dynamic separation on taps: accented
			// strokes gain crisp stick/wire/head pop over soft ones so
			// 8-tap range lands near ~5.2 dB.
			dyn := float32(0.90 + float64(0.20*f*f))
			headScale *= 0.98 + float64(0.04*f*f)
			wireScale *= float64(dyn)
			stickScale *= float64(0.86 + float64(0.32*f*f))
		}
		if buzzRoll {
			// Natural snare-wire release for a pressed buzz, seeded per
			// stroke and bridged by overlapping stick bounces (see the
			// role range below, which overrides this for snare roles).
			wireTau = 0.085 + float64(batteryUnit(batteryMix64(h^0xe57a57a55))*(0.125-0.085))
		}
		// Consistent natural wire release: marching snare wires stay live
		// 40..64 ms and the looser concert snare 55..82 ms, for taps and
		// rolls alike, instead of receding between roll strokes.
		if b.role == BandDrumConcertSnare {
			wireTau = 0.055 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.082-0.055))
		} else if b.role == BandDrumSnare || b.role == BandDrumGrace {
			if buzzRoll {
				wireTau = 0.088 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.128-0.088))
			} else {
				wireTau = 0.032 + float64(batteryUnit(batteryMix64(h^0xd64b57a44))*(0.048-0.032))
			}
		}
		b.strokeHeadScale = float32(headScale)
		b.strokeWireScale = float32(wireScale)
		b.strokeStickScale = float32(stickScale)
		rate := float64(b.sampleRate)
		if rate <= 0 {
			rate = 48000
		}
		b.strokeWireRelAlpha = float32(1 - detmath.Exp(-1.0/(wireTau*rate)))
	}
	if plate {
		{
			ph1 := 2 * math.Pi * batteryUnit(batteryMix64(h^0x5348494d))
			sn1, cs1 := detmath.Sincos(ph1)
			b.plateShimmer1Re, b.plateShimmer1Im = float32(cs1), float32(sn1)
			ph2 := 2 * math.Pi * batteryUnit(batteryMix64(h^0x5348494d2))
			sn2, cs2 := detmath.Sincos(ph2)
			b.plateShimmer2Re, b.plateShimmer2Im = float32(cs2), float32(sn2)
			ph3 := 2 * math.Pi * batteryUnit(batteryMix64(h^0x5348494d3))
			sn3, cs3 := detmath.Sincos(ph3)
			b.plateShimmer3Re, b.plateShimmer3Im = float32(cs3), float32(sn3)
		}
		b.strokePitch = 0
		b.stickEnv = 0
		if b.plateLoWashEnv < 1e-4 && b.plateMidWashEnv < 1e-4 && b.plateHiWashEnv < 1e-4 && b.plateAirWashEnv < 1e-4 {
			b.plateBloomEnv = 0
			// Delayed metallic bloom: the hi wash below strikes at full
			// impulse immediately, while mid/lo bloom up from 0.25/0.15
			// toward 1 over ~55/~85 ms in Next.
			b.plateMidBloomEnv = 0.25
			b.plateLoBloomEnv = 0.15
		}
		if impulse > b.plateLoWashEnv {
			b.plateLoWashEnv = impulse
		}
		if impulse > b.plateMidWashEnv {
			b.plateMidWashEnv = impulse
		}
		if impulse > b.plateHiWashEnv {
			b.plateHiWashEnv = impulse
		}
		{
			airAdd := impulse * 0.85
			if airAdd > 1 {
				airAdd = 1
			}
			if airAdd < 0 {
				airAdd = 0
			}
			b.plateAirWashEnv += airAdd
			if b.plateAirWashEnv > 1 {
				b.plateAirWashEnv = 1
			}
		}
	} else {
		if isTimpaniRole(b.role) {
			b.strokePitch = 0
		} else {
			b.strokePitch = float32((float64(2*batteryUnit(batteryMix64(h^0x7374726b))) - 1) * 0.024)
			if buzzRoll {
				b.strokePitch = float32((2*batteryUnit(batteryMix64(h^0x7374726b)) - 1) * 0.014)
			} else if hand == seq.HandRight {
				b.strokePitch += 0.018
			} else {
				b.strokePitch -= 0.018
			}
		}
		handBias := 0.0
		if hand == seq.HandRight {
			handBias = 1.0
		}
		if isTimpaniRole(b.role) {
			energy := 0.0
			for i := 0; i < 4; i++ {
				energy += float64(float64(b.modes[i].re)*float64(b.modes[i].re)) + float64(float64(b.modes[i].im)*float64(b.modes[i].im))
			}
			headMoving := detmath.Pow(energy, 0.5) * 0.6
			if headMoving < 0 {
				headMoving = 0
			}
			if headMoving > 1 {
				headMoving = 1
			}
			b.stickEnv = float32(f * f * (0.45 + float64(1.35*f)) * (1.0 + float64(0.30*headMoving)))
			{
				// Velocity-scaled felt cutoff: soft strikes stay dark,
				// loud strikes open up toward ~3.1 kHz (v26).
				rateF := float64(b.sampleRate)
				if rateF <= 0 {
					rateF = 48000
				}
				b.stickLPAlphaAct = float32(1 - detmath.Exp(-2*math.Pi*(900+float64(2100*f*f))/rateF))
			}
			b.modes[0].re *= 0.25
			b.modes[0].im *= 0.25
			b.modes[1].re *= 0.25
			b.modes[1].im *= 0.25
			b.modes[2].re *= 0.34
			b.modes[2].im *= 0.34
			b.modes[3].re *= 0.34
			b.modes[3].im *= 0.34
		} else {
			if rapidPressed && buzzRoll {
				b.stickEnv = float32(f * 0.22)
			} else {
				b.stickEnv = float32(f * (0.28 + float64(0.14*handBias)))
			}
			if b.role == BandDrumRim {
				b.stickEnv *= 3.0
			}
			if b.role == BandDrumClick {
				b.stickEnv *= 2.35
			}
			if isMarchingBass(b.role) {
				b.stickEnv *= 5.4
				b.strokePitch *= 0.30
			} else if isMarchingQuad(b.role) {
				b.stickEnv *= 3.85
				b.strokePitch *= 0.55
			}
			if b.role == BandDrumSnare && !buzzRoll {
				handStick := float32(0.93)
				if hand == seq.HandRight {
					handStick = 1.07
				}
				b.stickEnv *= 1.38 * handStick
			}
			if buzzRoll && !densePress && b.role == BandDrumSnare {
				if bump := 0.22 * impulse * pressHandBias; bump > b.stickEnv {
					b.stickEnv = bump
				}
			}
		}
	}
	base := float64(b.contactForce) * float64(b.limiter) * (2.60 / float64(length))
	tunedHead := isMarchingBass(b.role) || isMarchingQuad(b.role)
	for i := 0; i < b.modeCount; i++ {
		h = batteryMix64(h + 0x9e3779b97f4a7c15)
		gain := .45 + float64(1.05*batteryUnit(h))
		if buzzRoll {
			// Pressed buzz impact: keep modes 0..1 warm but non-boomy
			// (0.30..0.48) and upper shell modes strong (0.65..1.05) so
			// taps and rolls sound like one drum without a motor growl.
			// and overlapping strokes never cancel destructively.
			gain = 0.64 + float64(0.22*batteryUnit(h))
			if i <= 1 {
				gain = 0.40 + float64(0.05*batteryUnit(h))
			}
		}
		// L/R contact bias: even modes favour one hand, odd the other (softened
		// in ultra-rapid rolls so L/R alternation doesn't pump RMS at 28 Hz).
		lrDepth := 0.18
		if buzzRoll && (b.rollRunLen >= 2 || b.role == BandDrumSnare) {
			lrDepth = 0
		} else if rapidPressed {
			lrDepth = 0.015
		}
		if hand == seq.HandRight {
			if i%2 == 0 {
				gain *= 1 + lrDepth
			} else {
				gain *= 1 - lrDepth
			}
		} else {
			if i%2 == 0 {
				gain *= 1 - lrDepth
			} else {
				gain *= 1 + lrDepth
			}
		}
		if !plate && !rapidPressed {
			if hand == seq.HandRight {
				if i >= 4 {
					gain *= 1.12
				}
				if i == 0 {
					gain *= 0.92
				}
			} else if i >= 1 && i <= 3 {
				gain *= 1.08
			}
		}
		// Take bias: rotate a gentle emphasis across the modes.
		gain *= .9 + float64(.05*float64((i+int(take))%4))
		// Zone bias.
		switch zone {
		case seq.ZoneCenter:
			if i == 0 {
				gain *= 1.3
			} else if i >= 6 {
				gain *= .7
				gain *= .85 // stronger center-vs-edge spectral shift
			}
		case seq.ZoneEdge:
			if b.role >= BandDrumQuad1 && b.role <= BandDrumQuad4 {
				if i == 0 {
					gain *= 0.80
				} else if i >= 3 && i <= 6 {
					gain *= 1.25
				}
			}
			if i >= 3 && i <= 7 {
				gain *= 1.25
				gain *= 1.15 // stronger center-vs-edge spectral shift
			}
		case seq.ZoneRim, seq.ZoneStick:
			if i >= 6 {
				gain *= 1.5
			} else {
				gain *= .55
			}
		}
		h2 := batteryMix64(h ^ 0x7132)
		b.modeQuad[i] = float32(-.35 + float64(.70*batteryUnit(h2)))
		if tunedHead {
			// Stabilize the head between hands and let the higher
			// partials start at a wider range of phases.
			gain = float64(0.62*gain) + 0.38
			if i >= 3 {
				b.modeQuad[i] *= 2.25
			}
		}
		if b.modes[i].weight == 0 {
			gain = 0
		}
		b.modeGain[i] = float32(base * gain)
	}
	if b.role == BandDrumSnare && !buzzRoll {
		tapDry := float32(0.50 + float64(0.50*f*f))
		if tapDry < 0.50 {
			tapDry = 0.50
		}
		if tapDry > 1 {
			tapDry = 1
		}
		b.modeGain[0] *= tapDry
		b.modeGain[1] *= tapDry
		if wasRoll && prevFramesSinceHit < int(0.150*float64(b.sampleRate)) {
			b.contactForce *= 0.85
			b.modeGain[0] *= 0.58
			b.modeGain[1] *= 0.58
		}
	}
	if buzzRoll {
		rate := float64(b.sampleRate)
		if rate <= 0 {
			rate = 48000
		}
		// Append into the 8-slot queue (never wipe surviving in-flight
		// bounces): tail bounces from the previous stroke interleave
		// with this stroke's bounces and break any single motor period.
		// When the queue is full only the farthest-future bounce drops.
		dense := rapidPressed && b.framesSinceHit < int(0.026*rate)
		rhBase := batteryMix64(strokeID ^ b.seed ^ uint64(hand+1)<<56 ^ uint64(zone+1)<<8)
		count := 5
		if dense {
			count = 1
		}
		cadenceMS := [5]float64{5.8, 7.6, 9.2, 10.6, 12.0}
		factors := [5]float32{0.46, 0.42, 0.38, 0.34, 0.28}
		cumMS := 0.0
		for j := 0; j < count; j++ {
			rh := batteryMix64(rhBase ^ uint64(j+1)*0x9e3779b97f4a7c15)
			var wait int
			var force float32
			if dense {
				// Ultra-dense pressed roll (<26 ms spacing): keep one
				// consistent smooth mid-gap rebound at 7..10 ms.
				waitMS := 7.0 + float64(3.0*batteryUnit(rh))
				wait = int(float64(waitMS/1000.0*rate) + 0.5)
				force = impulse * 0.38
			} else {
				// Pressed roll at >=26 ms spacing: 4-5 cumulative irregular
				// micro-bounces spanning the inter-stroke gap at hand-specific
				// spacings, avoiding periodic motor pulses.
				gap := cadenceMS[j]
				gap += float64((batteryUnit(rh) - 0.5) * 1.4)
				histU := batteryUnit(batteryMix64(rhBase ^ uint64(b.rollRunLen)*0x9e3779b97f4a7c15 ^ uint64(int(prevRollHand)+1)<<56 ^ uint64(float64(b.pressRollEnv)*4096)))
				gap *= 0.84 + float64(0.32*histU)
				if gap < 3.2 {
					gap = 3.2
				}
				cumMS += gap
				wait = int(float64(cumMS/1000.0*rate) + 0.5)
				force = impulse * factors[j]
			}
			if wait < 1 {
				wait = 1
			}
			if b.reboundCount >= 8 {
				far := 0
				for k := 1; k < b.reboundCount; k++ {
					if b.reboundWait[k] > b.reboundWait[far] {
						far = k
					}
				}
				last := b.reboundCount - 1
				if far != last {
					b.reboundWait[far] = b.reboundWait[last]
					b.reboundForce[far] = b.reboundForce[last]
					b.reboundHand[far] = b.reboundHand[last]
					b.reboundZone[far] = b.reboundZone[last]
					b.reboundSeed[far] = b.reboundSeed[last]
				}
				b.reboundCount--
			}
			idx := b.reboundCount
			b.reboundWait[idx] = wait
			b.reboundForce[idx] = force
			b.reboundHand[idx] = hand
			b.reboundZone[idx] = zone
			b.reboundSeed[idx] = batteryMix64(rh ^ 0x7265626f756e64)
			b.reboundCount++
		}
	}
	b.framesSinceHit = 0
}

// fireRebound fires one queued buzz-roll stick bounce: a short contact
// pulse with fresh seeded modal gains and a subtle stick transient. It
// never resets or mutes the running mode phasors, so overlapping bounces
// keep the head shell ringing and naturally drive wireEnv through
// rectified head velocity. Allocation-free.
func (b *BatteryState) fireRebound(force float32, hand seq.Hand, zone seq.StrokeZone, seed uint64) {
	if b == nil || b.choking || !(force > 0) {
		return
	}
	rate := float64(b.sampleRate)
	if rate <= 0 {
		rate = 48000
	}
	ms := 0.30 + float64(0.25*batteryUnit(batteryMix64(seed^0x626f756e63)))
	lenR := int(float64(ms/1000.0*rate) + 0.5)
	if lenR < 1 {
		lenR = 1
	}
	b.contactLen = lenR
	b.contactPos = 0
	b.contactForce = force
	crng := uint32(batteryMix64(seed ^ b.seed ^ 0x7265626f756e64))
	if crng == 0 {
		crng = 0x9e3779b9
	}
	b.contactRNG = crng
	lim := float64(b.limiter)
	if !(lim > 0) || lim > 1 {
		lim = 1
	}
	base := float64(force) * lim * (2.60 / float64(lenR))
	h := seed ^ b.seed
	for i := 0; i < b.modeCount; i++ {
		h = batteryMix64(h + 0x9e3779b97f4a7c15)
		if b.modes[i].weight == 0 {
			b.modeGain[i] = 0
			b.modeQuad[i] = 0
			continue
		}
		gain := 0.66 + float64(0.22*batteryUnit(h))
		if i <= 1 {
			gain = 0.26 + float64(0.04*batteryUnit(h))
		}
		gain *= 0.97 + float64(0.06*batteryUnit(batteryMix64(h^0x44)))
		if zone == seq.ZoneEdge && i >= 3 && i <= 7 {
			gain *= 1.08
		}
		b.modeGain[i] = float32(base * gain)
		h2 := batteryMix64(h ^ 0x7132)
		b.modeQuad[i] = float32(-.35 + float64(.70*batteryUnit(h2)))
	}
	if bump := 0.22 * force; bump > b.wireEnv {
		b.wireEnv = bump
	}
	if bump := 0.18 * force; bump > b.stickEnv {
		b.stickEnv = bump
	}
	t := float64(b.tension) + float64(0.18*float64(force)*float64(force))
	if t > 1 {
		t = 1
	}
	if b.role >= BandDrumQuad1 && b.role <= BandDrumQuad4 && t > 0.44 {
		t = 0.44
	}
	b.tension = float32(t)
}

// plateAllpassDisperse runs one sample through the zero-allocation
// 4-stage Schroeder allpass dispersive shimmer (delays 23/37/59/89,
// g=0.62) used only by plate roles. Its magnitude response is flat, so
// it smears bronze modal phase without changing the wash spectrum.
func (b *BatteryState) plateAllpassDisperse(x float32) float32 {
	y := x
	delayed := b.apBuf0[b.apIdx[0]]
	out := float32(float64(float64(-0.62)*float64(y)) + float64(delayed))
	b.apBuf0[b.apIdx[0]] = float32(float64(y) + float64(float64(0.62)*float64(out)))
	b.apIdx[0]++
	if b.apIdx[0] >= 23 {
		b.apIdx[0] = 0
	}
	y = out
	delayed = b.apBuf1[b.apIdx[1]]
	out = float32(float64(float64(-0.62)*float64(y)) + float64(delayed))
	b.apBuf1[b.apIdx[1]] = float32(float64(y) + float64(float64(0.62)*float64(out)))
	b.apIdx[1]++
	if b.apIdx[1] >= 37 {
		b.apIdx[1] = 0
	}
	y = out
	delayed = b.apBuf2[b.apIdx[2]]
	out = float32(float64(float64(-0.62)*float64(y)) + float64(delayed))
	b.apBuf2[b.apIdx[2]] = float32(float64(y) + float64(float64(0.62)*float64(out)))
	b.apIdx[2]++
	if b.apIdx[2] >= 59 {
		b.apIdx[2] = 0
	}
	y = out
	delayed = b.apBuf3[b.apIdx[3]]
	out = float32(float64(float64(-0.62)*float64(y)) + float64(delayed))
	b.apBuf3[b.apIdx[3]] = float32(float64(y) + float64(float64(0.62)*float64(out)))
	b.apIdx[3]++
	if b.apIdx[3] >= 89 {
		b.apIdx[3] = 0
	}
	return subnormal.Flush(out)
}

// Next renders one frame. It never allocates and never resets the modes.
func (b *BatteryState) Next() float32 {
	if b == nil {
		return 0
	}
	if b.framesSinceHit < 1<<30 {
		b.framesSinceHit++
	}
	if b.choking {
		b.chokeFrames++
		limit := b.chokeLimit
		if limit < 1 {
			limit = 960
		}
		if b.chokeFrames >= limit {
			for i := 0; i < b.modeCount; i++ {
				b.modes[i].re, b.modes[i].im = 0, 0
			}
			b.wireEnv, b.stickEnv = 0, 0
			b.plateLoWashEnv, b.plateMidWashEnv, b.plateHiWashEnv, b.plateBloomEnv = 0, 0, 0, 0
			b.plateAirWashEnv = 0
			b.plateAirLP, b.plateAirLP2, b.plateAirHP = 0, 0, 0
			b.plateMidBloomEnv, b.plateLoBloomEnv = 0, 0
			b.tension = 0
			b.contactLen, b.contactPos, b.contactForce = 0, 0, 0
			b.dcPrevX, b.dcPrevY = 0, 0
			b.prevModal = 0
			b.choking = false
			b.chokeFrames = 0
			b.reboundCount = 0
			b.inPressRoll = false
			b.pressRollEnv = 0
			b.pressRollTarget = 0
			b.chokeThudEnv, b.chokeThudLP = 0, 0
			b.chokeThudRe, b.chokeThudIm = 0, 0
			b.chokeScrape1Re, b.chokeScrape1Im, b.chokeScrape2Re, b.chokeScrape2Im = 0, 0, 0, 0
			b.platePeakEnv = 0
			b.chokeClampDelay, b.chokeScrapeEnv, b.chokePrePeak = 0, 0, 0
			b.chokeThudSign, b.chokeScrapeBend = 0, 0
			b.chokeScrapeLP, b.chokeScrapeHP = 0, 0
			b.wireBuzzLP, b.wireBuzzLP2, b.wireBuzzHP = 0, 0, 0
			b.apBuf0 = [23]float32{}
			b.apBuf1 = [37]float32{}
			b.apBuf2 = [59]float32{}
			b.apBuf3 = [89]float32{}
			b.apIdx = [4]int{}
		}
	}
	b.tension = subnormal.Flush(float32(float64(b.tension) * float64(b.tensionDecay)))
	if !b.choking && b.reboundCount > 0 {
		// Advance pending buzz bounces; swap-remove expired entries
		// and fire them before this frame's contact pulse is read,
		// without disturbing running mode phase.
		for i := 0; i < b.reboundCount; {
			b.reboundWait[i]--
			if b.reboundWait[i] <= 0 {
				force := b.reboundForce[i]
				hand := b.reboundHand[i]
				zone := b.reboundZone[i]
				seed := b.reboundSeed[i]
				last := b.reboundCount - 1
				if i != last {
					b.reboundWait[i] = b.reboundWait[last]
					b.reboundForce[i] = b.reboundForce[last]
					b.reboundHand[i] = b.reboundHand[last]
					b.reboundZone[i] = b.reboundZone[last]
					b.reboundSeed[i] = b.reboundSeed[last]
				}
				b.reboundCount--
				b.fireRebound(force, hand, zone, seed)
			} else {
				i++
			}
		}
	}
	var pulse float32
	if b.contactPos < b.contactLen {
		u := float64(b.contactPos) / float64(b.contactLen)
		env := float64(float32((1 - u) * (1 - u)))
		noise := float64(batteryNextRand(&b.contactRNG))
		pulse = float32(float64(b.contactForce) * env * (0.85 + float64(0.30*noise)))
		b.contactPos++
	}
	modal := 0.0
	var shRe [3]float32
	if isPlateRole(b.role) {
		{
			re1 := float32(float64(float32(b.plateShimmer1Cos*b.plateShimmer1Re)) - float64(float32(b.plateShimmer1Sin*b.plateShimmer1Im)))
			im1 := float32(float64(float32(b.plateShimmer1Sin*b.plateShimmer1Re)) + float64(float32(b.plateShimmer1Cos*b.plateShimmer1Im)))
			b.plateShimmer1Re, b.plateShimmer1Im = re1, im1
			re2 := float32(float64(float32(b.plateShimmer2Cos*b.plateShimmer2Re)) - float64(float32(b.plateShimmer2Sin*b.plateShimmer2Im)))
			im2 := float32(float64(float32(b.plateShimmer2Sin*b.plateShimmer2Re)) + float64(float32(b.plateShimmer2Cos*b.plateShimmer2Im)))
			b.plateShimmer2Re, b.plateShimmer2Im = re2, im2
			re3 := float32(float64(float32(b.plateShimmer3Cos*b.plateShimmer3Re)) - float64(float32(b.plateShimmer3Sin*b.plateShimmer3Im)))
			im3 := float32(float64(float32(b.plateShimmer3Sin*b.plateShimmer3Re)) + float64(float32(b.plateShimmer3Cos*b.plateShimmer3Im)))
			b.plateShimmer3Re, b.plateShimmer3Im = re3, im3
		}
		shRe = [3]float32{b.plateShimmer1Re, b.plateShimmer2Re, b.plateShimmer3Re}
	}
	for i := 0; i < b.modeCount; i++ {
		m := &b.modes[i]
		d := float32(float64(float64(m.bend)*float64(b.tension)) + float64(float64(b.strokePitch)*float64(m.omega)))
		if isPlateRole(b.role) {
			drift := float32(0.0046) * m.omega * shRe[i%3]
			if i%2 == 1 {
				drift = -drift
			}
			d += drift
		}
		bc := float32(1 - float64(float64(float32(d*d))*0.5))
		bs := d
		cosEff := float32(float64(float32(m.cosB*bc)) - float64(float32(m.sinB*bs)))
		sinEff := float32(float64(float32(m.sinB*bc)) + float64(float32(m.cosB*bs)))
		rotRe := float32(float64(float32(cosEff*m.re)) - float64(float32(sinEff*m.im)))
		rotIm := float32(float64(float32(sinEff*m.re)) + float64(float32(cosEff*m.im)))
		if b.choking && isPlateRole(b.role) {
			rotRe *= 0.996
		}
		exRe := float32(float64(pulse) * float64(b.modeGain[i]))
		exIm := float32(float64(float32(pulse*b.modeGain[i])) * float64(b.modeQuad[i]))
		if b.rapidMode && pulse != 0 {
			magSq := float64(float64(rotRe)*float64(rotRe)) + float64(float64(rotIm)*float64(rotIm))
			if magSq > 1e-8 {
				invMag := 1.0 / detmath.Pow(magSq, 0.5)
				uRe := float64(rotRe) * invMag
				uIm := float64(rotIm) * invMag
				amp := float64(pulse) * float64(b.modeGain[i])
				exRe = float32(amp * (float64(0.45*uRe) - float64(0.89*uIm)))
				exIm = float32(amp * (float64(0.89*uRe) + float64(0.45*uIm)))
			}
		}
		rad := m.radius
		if !b.choking && b.role == BandDrumSnare && i <= 1 {
			if b.inPressRoll && b.framesSinceHit >= int(0.020*float64(b.sampleRate)) {
				// Let-off release ring (v27): once the pressed buzz
				// releases into a roll-exit gap (>20 ms since last hit),
				// let fundamental shell modes carry across the gap to the
				// exit accent instead of bottoming out at -52 dB.
				rad = float32(detmath.Pow(float64(rad), 0.32))
			} else if b.inPressRoll && !b.pressRollDense && b.framesSinceHit < int(0.020*float64(b.sampleRate)) {
				rad = float32(float64(rad) * 0.9988)
			}
		}
		if b.choking {
			chokeRad := b.chokeDecay
			if i >= 6 && b.chokeHiDecay > 0 {
				chokeRad = b.chokeHiDecay
			} else if i >= 2 && b.chokeMidDecay > 0 {
				chokeRad = b.chokeMidDecay
			} else if i < 2 && b.chokeLoDecay > 0 {
				chokeRad = b.chokeLoDecay
			}
			if chokeRad > 0 {
				rad = float32(float64(rad) * float64(chokeRad))
			}
		}
		m.re = subnormal.Flush(float32(float64(float32(rad*rotRe)) + float64(exRe)))
		m.im = subnormal.Flush(float32(float64(float32(rad*rotIm)) + float64(exIm)))
		modal += float64(float32(m.weight * m.re))
	}
	if isPlateRole(b.role) {
		for k := 0; k < 5; k++ {
			c := float32(0.00058) * shRe[k%3]
			f := float32(1 - float32(0.5*c*c))
			a := &b.modes[2*k]
			bb := &b.modes[2*k+1]
			are, aim := a.re, a.im
			bre, bim := bb.re, bb.im
			a.re = float32(f*are) - float32(c*bre)
			a.im = float32(f*aim) - float32(c*bim)
			bb.re = float32(c*are) + float32(f*bre)
			bb.im = float32(c*aim) + float32(f*bim)
		}
	}
	modalF := float32(modal)
	headVel := modalF - b.prevModal
	if headVel < 0 {
		headVel = -headVel
	}
	b.prevModal = modalF
	excess := float32(float64(headVel) - float64(b.threshold))
	if excess < 0 {
		excess = 0
	}
	target := float32(float64(excess) * 28)
	if target > 0.95 {
		target = 0.95
	}
	wireAlpha := b.wireRelAlpha
	if b.strokeWireRelAlpha > 0 {
		wireAlpha = b.strokeWireRelAlpha
	}
	if target > b.wireEnv {
		wireAlpha = b.wireAtkAlpha
	}
	b.wireEnv = subnormal.Flush(float32(float64(b.wireEnv) + float64(float32(float64(wireAlpha)*(float64(target)-float64(b.wireEnv))))))
	if b.choking && b.chokeDecay > 0 {
		b.wireEnv = float32(float64(b.wireEnv) * float64(b.chokeDecay))
	}
	white := batteryNextRand(&b.noiseSeed)
	b.wireLP = float32(float64(b.wireLP) + float64(float32(float64(b.wireLPAlpha)*(float64(white)-float64(b.wireLP)))))
	b.wireLP2 = float32(float64(b.wireLP2) + float64(float32(float64(b.wireLPAlpha)*(float64(b.wireLP)-float64(b.wireLP2)))))
	b.wireHP = float32(float64(b.wireHP) + float64(float32(float64(b.wireHPAlpha)*(float64(b.wireLP2)-float64(b.wireHP)))))
	wireBP := b.wireLP2 - b.wireHP
	headScale := b.strokeHeadScale
	if headScale == 0 {
		headScale = 1
	}
	wireScale := b.strokeWireScale
	if wireScale == 0 {
		wireScale = 1
	}
	if b.inPressRoll && !b.choking && b.framesSinceHit < int(0.130*float64(b.sampleRate)) {
		atkA := b.pressRollAtkAlpha
		if !b.pressRollDense && b.pressRollAtkAlphaFast > 0 {
			atkA = b.pressRollAtkAlphaFast
		}
		b.pressRollEnv = subnormal.Flush(float32(float64(b.pressRollEnv) + float64(float32(float64(atkA)*(float64(b.pressRollTarget)-float64(b.pressRollEnv))))))
	} else {
		relA := b.pressRollRelAlpha
		if !b.pressRollDense {
			if b.pressRollHand == seq.HandRight && b.pressRollRelAlphaR > 0 {
				relA = b.pressRollRelAlphaR
			} else if b.pressRollHand != seq.HandRight && b.pressRollRelAlphaL > 0 {
				relA = b.pressRollRelAlphaL
			} else if b.pressRollRelAlphaFast > 0 {
				relA = b.pressRollRelAlphaFast
			}
		}
		if relA > 0 {
			b.pressRollEnv = subnormal.Flush(float32(float64(b.pressRollEnv) * (1 - float64(relA))))
		}
		if b.framesSinceHit >= int(0.130*float64(b.sampleRate)) {
			b.inPressRoll = false
		}
		if b.pressRollEnv < 1e-4 {
			b.pressRollEnv = 0
		}
	}
	plate := isPlateRole(b.role)
	out := float32(float64(modalF) * float64(b.level) * float64(headScale))
	if plate {
		// Ring-modulated plate: the discrete modes are bronze clang color,
		// balanced with the broadband bronze shimmer wash.
		out = float32(float64(modalF) * float64(b.level) * 0.62)
	}
	if !plate {
		out = float32(float64(out) + float64(float32(wireBP*b.wireEnv*b.noiseLevel*1.15*wireScale)))
	}
	if !plate && b.pressRollEnv > 1e-4 {
		buzzWhite := batteryNextRand(&b.wireBuzzSeed)
		lpPress := b.pressRollTarget + b.pressRollHandTilt
		if lpPress > 1 {
			lpPress = 1
		}
		if lpPress < 0 {
			lpPress = 0
		}
		lpA := b.wireBuzzLPAlphaDark + float32(lpPress*(b.wireBuzzLPAlphaBright-b.wireBuzzLPAlphaDark))
		b.wireBuzzLP = subnormal.Flush(float32(float64(b.wireBuzzLP) + float64(float32(float64(lpA)*(float64(buzzWhite)-float64(b.wireBuzzLP))))))
		b.wireBuzzLP2 = subnormal.Flush(float32(float64(b.wireBuzzLP2) + float64(float32(float64(lpA)*(float64(b.wireBuzzLP)-float64(b.wireBuzzLP2))))))
		b.wireBuzzHP = subnormal.Flush(float32(float64(b.wireBuzzHP) + float64(float32(float64(b.wireBuzzHPAlpha)*(float64(b.wireBuzzLP2)-float64(b.wireBuzzHP))))))
		wireBuzzBP := b.wireBuzzLP2 - b.wireBuzzHP
		buzzMag := 0.0
		for i := 3; i <= 7; i++ {
			magSq := float64(float64(b.modes[i].re)*float64(b.modes[i].re)) + float64(float64(b.modes[i].im)*float64(b.modes[i].im))
			buzzMag += detmath.Pow(magSq, 0.5)
		}
		buzzMod := 0.72 + float64(0.56*buzzMag)
		if buzzMod > 1.28 {
			buzzMod = 1.28
		}
		if buzzMod < 0.72 {
			buzzMod = 0.72
		}
		carpetWeight := 0.36
		if b.pressRollDense {
			carpetWeight = 0.62
		} else if b.rollRunLen >= 2 {
			carpetWeight = 0.58
		}
		out = float32(float64(out) + float64(float32(float64(wireBuzzBP)*float64(b.pressRollEnv)*float64(b.noiseLevel)*carpetWeight*buzzMod)))
	}
	if !plate && b.stickEnv != 0 {
		stickLPAlphaAct := b.stickLPAlphaAct
		if stickLPAlphaAct == 0 {
			stickLPAlphaAct = b.stickLPAlpha
		}
		b.stickLP = float32(float64(b.stickLP) + float64(float32(float64(stickLPAlphaAct)*(float64(white)-float64(b.stickLP)))))
		b.stickHP = float32(float64(b.stickHP) + float64(float32(float64(b.stickHPAlpha)*(float64(b.stickLP)-float64(b.stickHP)))))
		stickBP := b.stickLP - b.stickHP
		stickScale := b.strokeStickScale
		if stickScale == 0 {
			stickScale = 1
		}
		stickCoeff := float32(0.48)
		if b.noiseLevel <= 0.05 {
			stickCoeff = 0.34 // crisp mallet attack without wire hiss
		}
		if b.role >= BandDrumQuad1 && b.role <= BandDrumQuad4 {
			stickCoeff = 0.74
		}
		if isTimpaniRole(b.role) {
			stickCoeff = float32(0.70 + float64(0.55*float64(b.contactForce)))
		}
		if b.role == BandDrumSnare && !b.inPressRoll {
			cf := float64(b.contactForce)
			if cf < 0 {
				cf = 0
			}
			if cf > 1.25 {
				cf = 1.25
			}
			stickCoeff = float32(0.82 * (0.86 + float64(0.28*cf*cf)))
		}
		out = float32(float64(out) + float64(float32(stickBP*b.stickEnv*stickCoeff*stickScale)))
		stickDecayCoeff := b.stickDecay
		if b.role == BandDrumSnare && !b.inPressRoll && b.stickTapDecay > 0 {
			stickDecayCoeff = b.stickTapDecay
		}
		b.stickEnv = subnormal.Flush(float32(float64(b.stickEnv) * float64(stickDecayCoeff)))
		if b.choking && b.chokeDecay > 0 {
			b.stickEnv = float32(float64(b.stickEnv) * float64(b.chokeDecay))
		}
		if b.stickEnv < 1e-4 {
			b.stickEnv = 0
		}
	}
	if plate && (b.plateLoWashEnv != 0 || b.plateMidWashEnv != 0 || b.plateHiWashEnv != 0 || b.plateAirWashEnv != 0) {
		wLP := float32(0.5 * (float64(white) + float64(b.platePrevWhite)))
		b.platePrevWhite = white
		b.plateLoLP = float32(float64(b.plateLoLP) + float64(float32(float64(b.plateLoLPAlpha)*(float64(wLP)-float64(b.plateLoLP)))))
		b.plateLoLP2 = float32(float64(b.plateLoLP2) + float64(float32(float64(b.plateLoLPAlpha)*(float64(b.plateLoLP)-float64(b.plateLoLP2)))))
		b.plateLoHP = float32(float64(b.plateLoHP) + float64(float32(float64(b.plateLoHPAlpha)*(float64(b.plateLoLP2)-float64(b.plateLoHP)))))
		b.plateMidLP = float32(float64(b.plateMidLP) + float64(float32(float64(b.plateMidLPAlpha)*(float64(wLP)-float64(b.plateMidLP)))))
		b.plateMidLP2 = float32(float64(b.plateMidLP2) + float64(float32(float64(b.plateMidLPAlpha)*(float64(b.plateMidLP)-float64(b.plateMidLP2)))))
		b.plateMidHP = float32(float64(b.plateMidHP) + float64(float32(float64(b.plateMidHPAlpha)*(float64(b.plateMidLP2)-float64(b.plateMidHP)))))
		b.plateHiLP = float32(float64(b.plateHiLP) + float64(float32(float64(b.plateHiLPAlpha)*(float64(wLP)-float64(b.plateHiLP)))))
		b.plateHiLP2 = float32(float64(b.plateHiLP2) + float64(float32(float64(b.plateHiLPAlpha)*(float64(b.plateHiLP)-float64(b.plateHiLP2)))))
		b.plateHiHP = float32(float64(b.plateHiHP) + float64(float32(float64(b.plateHiHPAlpha)*(float64(b.plateHiLP2)-float64(b.plateHiHP)))))
		b.plateAirLP = float32(float64(b.plateAirLP) + float64(float32(float64(b.plateAirLPAlpha)*(float64(wLP)-float64(b.plateAirLP)))))
		b.plateAirLP2 = float32(float64(b.plateAirLP2) + float64(float32(float64(b.plateAirLPAlpha)*(float64(b.plateAirLP)-float64(b.plateAirLP2)))))
		b.plateAirHP = float32(float64(b.plateAirHP) + float64(float32(float64(b.plateAirHPAlpha)*(float64(b.plateAirLP2)-float64(b.plateAirHP)))))
		loBP := b.plateLoLP2 - b.plateLoHP
		midBP := b.plateMidLP2 - b.plateMidHP
		hiBP := b.plateHiLP2 - b.plateHiHP
		airBP := b.plateAirLP2 - b.plateAirHP
		if b.plateBloomAlpha > 0 {
			b.plateBloomEnv = float32(float64(b.plateBloomEnv) + float64(float32(float64(b.plateBloomAlpha)*(1-float64(b.plateBloomEnv)))))
			if b.plateBloomEnv > 1 {
				b.plateBloomEnv = 1
			}
		} else {
			b.plateBloomEnv = 1
		}
		// Delayed per-band bloom: mid rises 0.25->1 over ~55 ms and lo
		// 0.15->1 over ~85 ms (the starters are set in Excite); the hi
		// wash is not gated by any bloom and strikes immediately.
		if b.plateMidWashEnv > 0 {
			if b.plateMidBloomAlpha > 0 {
				b.plateMidBloomEnv = float32(float64(b.plateMidBloomEnv) + float64(float32(float64(b.plateMidBloomAlpha)*(1-float64(b.plateMidBloomEnv)))))
				if b.plateMidBloomEnv > 1 {
					b.plateMidBloomEnv = 1
				}
			} else {
				b.plateMidBloomEnv = 1
			}
		}
		if b.plateLoWashEnv > 0 {
			if b.plateLoBloomAlpha > 0 {
				b.plateLoBloomEnv = float32(float64(b.plateLoBloomEnv) + float64(float32(float64(b.plateLoBloomAlpha)*(1-float64(b.plateLoBloomEnv)))))
				if b.plateLoBloomEnv > 1 {
					b.plateLoBloomEnv = 1
				}
			} else {
				b.plateLoBloomEnv = 1
			}
		}
		// Ring-modulate with the fundamental bronze mode (decays 0.35*t60)
		// so early attack shimmers metallically without creating HF
		// sideband spill in the 1.0 s darker tail.
		m0 := b.modes[0].weight * b.modes[0].re
		m3 := b.modes[3].weight * b.modes[3].re
		plateMod := 0.82 + float64(0.18*detmath.Tanh(float64(m0)*3.5)) + float64(0.18*detmath.Tanh(float64(m3)*3.5))
		s1 := float64(0.55*float64(b.plateShimmer1Re)) + float64(0.45*float64(b.plateShimmer2Re))
		s2 := float64(0.55*float64(b.plateShimmer2Re)) + float64(0.45*float64(b.plateShimmer3Re))
		s3 := float64(0.55*float64(b.plateShimmer3Re)) - float64(0.45*float64(b.plateShimmer1Re))
		flexA := s1 * s2
		flexB := float64(s2*s3) - float64(s1*s3)
		m5 := float64(b.modes[5].weight * b.modes[5].re)
		m7 := float64(b.modes[7].weight * b.modes[7].re)
		loGain := 0.78 * (1 + float64(0.22*s1) - float64(0.14*flexA))
		midGain := 1.10 * (1 + float64(0.24*s2) + float64(0.16*flexB) + float64(0.12*detmath.Tanh(m5*4.0)))
		hiGain := 2.25 * (1 - float64(0.22*s3) + float64(0.14*flexA) + float64(0.10*detmath.Tanh(m7*4.0)))
		washLoMid := float32(plateMod * (float64(float64(loBP)*loGain*float64(b.plateLoWashEnv)*float64(b.plateLoBloomEnv)) + float64(float64(midBP)*midGain*float64(b.plateMidWashEnv)*float64(b.plateMidBloomEnv))))
		washHi := float32(plateMod * (float64(hiBP) * hiGain * float64(b.plateHiWashEnv)))
		m8 := float64(b.modes[8].weight * b.modes[8].re)
		airMod := 0.88 + float64(0.12*detmath.Tanh(m8*3.5))
		airGain := 1.65 * (1 + float64(0.20*s3) - float64(0.15*flexB))
		washAir := float32(airMod * (float64(airBP) * airGain * float64(b.plateAirWashEnv)))
		pre := float32(float64(out) + float64(float32(washLoMid*b.noiseLevel*1.35)) + float64(float32(0.45*washHi*b.noiseLevel*1.35)) + float64(float32(0.30*washAir*b.noiseLevel*1.35)))
		dispersed := b.plateAllpassDisperse(pre)
		mixed := float32(float64(float32(pre*0.35)) + float64(float32(dispersed*0.65)))
		out = float32(float64(mixed) + float64(float32(0.55*washHi*b.noiseLevel*1.35)) + float64(float32(0.70*washAir*b.noiseLevel*1.35)))
		b.plateLoWashEnv = subnormal.Flush(float32(float64(b.plateLoWashEnv) * float64(b.plateLoWashDecay)))
		b.plateMidWashEnv = subnormal.Flush(float32(float64(b.plateMidWashEnv) * float64(b.plateMidWashDecay)))
		b.plateHiWashEnv = subnormal.Flush(float32(float64(b.plateHiWashEnv) * float64(b.plateHiWashDecay)))
		if b.plateAirWashDecay > 0 {
			b.plateAirWashEnv = subnormal.Flush(float32(float64(b.plateAirWashEnv) * float64(b.plateAirWashDecay)))
		} else {
			b.plateAirWashEnv = subnormal.Flush(float32(float64(b.plateAirWashEnv) * float64(b.plateHiWashDecay)))
		}
		if b.choking {
			hiDecay := b.chokeDecay
			if b.chokeHiDecay > 0 {
				hiDecay = b.chokeHiDecay
			}
			midDecay := b.chokeDecay
			if b.chokeMidDecay > 0 {
				midDecay = b.chokeMidDecay
			}
			loDecay := b.chokeDecay
			if b.chokeLoDecay > 0 {
				loDecay = b.chokeLoDecay
			}
			if hiDecay > 0 {
				b.plateHiWashEnv = float32(float64(b.plateHiWashEnv) * float64(hiDecay))
				b.plateAirWashEnv = float32(float64(b.plateAirWashEnv) * float64(hiDecay))
				b.plateBloomEnv = float32(float64(b.plateBloomEnv) * float64(hiDecay))
			}
			if midDecay > 0 {
				b.plateMidWashEnv = float32(float64(b.plateMidWashEnv) * float64(midDecay))
				b.plateMidBloomEnv = float32(float64(b.plateMidBloomEnv) * float64(midDecay))
			}
			if loDecay > 0 {
				b.plateLoWashEnv = float32(float64(b.plateLoWashEnv) * float64(loDecay))
				b.plateLoBloomEnv = float32(float64(b.plateLoBloomEnv) * float64(loDecay))
			}
		}
		if b.plateLoWashEnv < 1e-4 {
			b.plateLoWashEnv = 0
		}
		if b.plateMidWashEnv < 1e-4 {
			b.plateMidWashEnv = 0
		}
		if b.plateHiWashEnv < 1e-4 {
			b.plateHiWashEnv = 0
		}
		if b.plateAirWashEnv < 1e-4 {
			b.plateAirWashEnv = 0
		}
		if b.plateMidWashEnv == 0 {
			b.plateMidBloomEnv = 0
		}
		if b.plateLoWashEnv == 0 {
			b.plateLoBloomEnv = 0
		}
	}
	if b.choking && b.chokeClampDelay > 0 {
		b.chokeClampDelay--
		if b.chokeClampDelay == 0 {
			var v float32
			if b.plateLoWashEnv+b.plateMidWashEnv <= 0.45 {
				v = 1.05 * b.chokePrePeak
				if v < 0.34 {
					v = 0.34
				}
				if v > 0.44 {
					v = 0.44
				}
			} else {
				v = 0.48 * b.chokePrePeak
				if v < 0.08 {
					v = 0.08
				}
				if v > 0.17 {
					v = 0.17
				}
			}
			b.chokeScrapeEnv = v
			b.chokeScrape1Re, b.chokeScrape1Im = 1, 0
			b.chokeScrape2Re, b.chokeScrape2Im = 1, 0
			b.chokeScrapeLP, b.chokeScrapeHP = 0, 0
		}
	}
	if b.choking && plate && b.chokeThudEnv > 1e-4 {
		thudIn := float32(float64(float64(white)*0.65) + float64(float64(out)*0.45))
		b.chokeThudLP = subnormal.Flush(float32(float64(b.chokeThudLP) + float64(float32(float64(b.chokeThudAlpha)*(float64(thudIn)-float64(b.chokeThudLP))))))
		{
			re := float32(b.chokeThudCos*b.chokeThudRe) - float32(b.chokeThudSin*b.chokeThudIm)
			im := float32(b.chokeThudSin*b.chokeThudRe) + float32(b.chokeThudCos*b.chokeThudIm)
			b.chokeThudRe, b.chokeThudIm = subnormal.Flush(re), subnormal.Flush(im)
		}
		thudSign := b.chokeThudSign
		if thudSign == 0 {
			thudSign = 1
		}
		out = float32(float64(out) + float64(float32(b.chokeThudRe*thudSign*b.chokeThudEnv*1.05)) + float64(float32(b.chokeThudLP*thudSign*b.chokeThudEnv*0.40)))
		b.chokeThudEnv = subnormal.Flush(b.chokeThudEnv * b.chokeThudDecay)
		if b.chokeThudEnv < 1e-4 {
			b.chokeThudEnv = 0
			b.chokeThudRe, b.chokeThudIm = 0, 0
		}
	}
	if b.choking && plate && b.chokeScrapeEnv > 1e-4 {
		scrapeIn := float32(float64(float64(white)*0.55) + float64(float64(out)*0.35))
		b.chokeScrapeLP = subnormal.Flush(float32(float64(b.chokeScrapeLP) + float64(float32(float64(b.chokeScrapeLPAlpha)*(float64(scrapeIn)-float64(b.chokeScrapeLP))))))
		b.chokeScrapeHP = subnormal.Flush(float32(float64(b.chokeScrapeHP) + float64(float32(float64(b.chokeScrapeHPAlpha)*(float64(b.chokeScrapeLP)-float64(b.chokeScrapeHP))))))
		{
			if b.chokeScrapeBend != 0 {
				bend := b.chokeScrapeBend
				bc := float32(1 - float64(0.5*float64(bend)*float64(bend)))
				bs := bend
				re1b := float32(bc*b.chokeScrape1Re) - float32(bs*b.chokeScrape1Im)
				im1b := float32(bs*b.chokeScrape1Re) + float32(bc*b.chokeScrape1Im)
				b.chokeScrape1Re, b.chokeScrape1Im = subnormal.Flush(re1b), subnormal.Flush(im1b)
				re2b := float32(bc*b.chokeScrape2Re) - float32(bs*b.chokeScrape2Im)
				im2b := float32(bs*b.chokeScrape2Re) + float32(bc*b.chokeScrape2Im)
				b.chokeScrape2Re, b.chokeScrape2Im = subnormal.Flush(re2b), subnormal.Flush(im2b)
			}
			re1 := float32(b.chokeScrape1Cos*b.chokeScrape1Re) - float32(b.chokeScrape1Sin*b.chokeScrape1Im)
			im1 := float32(b.chokeScrape1Sin*b.chokeScrape1Re) + float32(b.chokeScrape1Cos*b.chokeScrape1Im)
			b.chokeScrape1Re, b.chokeScrape1Im = subnormal.Flush(re1), subnormal.Flush(im1)
			re2 := float32(b.chokeScrape2Cos*b.chokeScrape2Re) - float32(b.chokeScrape2Sin*b.chokeScrape2Im)
			im2 := float32(b.chokeScrape2Sin*b.chokeScrape2Re) + float32(b.chokeScrape2Cos*b.chokeScrape2Im)
			b.chokeScrape2Re, b.chokeScrape2Im = subnormal.Flush(re2), subnormal.Flush(im2)
		}
		scrapeOsc := (float32(b.chokeScrape1Re*0.55) + float32(b.chokeScrape2Re*0.65)) * (0.45 + float32(0.65*white))
		out = float32(float64(out) + float64(float32(scrapeOsc*b.chokeScrapeEnv*1.95)) + float64(float32((b.chokeScrapeLP-b.chokeScrapeHP)*b.chokeScrapeEnv*1.55)))
		if b.chokeScrapeDecay > 0 {
			b.chokeScrapeEnv = subnormal.Flush(b.chokeScrapeEnv * b.chokeScrapeDecay)
		}
		if b.chokeScrapeEnv < 1e-4 {
			b.chokeScrapeEnv = 0
			b.chokeScrape1Re, b.chokeScrape1Im, b.chokeScrape2Re, b.chokeScrape2Im = 0, 0, 0, 0
		}
	}
	if plate {
		a := out
		if a < 0 {
			a = -a
		}
		alpha := b.platePeakRelAlpha
		if a > b.platePeakEnv {
			alpha = b.platePeakAtkAlpha
		}
		if alpha > 0 {
			b.platePeakEnv = subnormal.Flush(float32(float64(b.platePeakEnv) + float64(float32(float64(alpha)*(float64(a)-float64(b.platePeakEnv))))))
		} else if a > b.platePeakEnv {
			b.platePeakEnv = a
		}
	}
	out = float32(0.58 * detmath.Tanh(float64(out)*1.50))
	// Persistent 20 Hz DC blocker.
	y := float32(float64(float32(out-b.dcPrevX)) + float64(float32(b.dcCoeff*b.dcPrevY)))
	b.dcPrevX = out
	b.dcPrevY = y
	return subnormal.Flush(y)
}

// Choke smoothly damps the drum: modes and the wire, wash and bloom
// envelopes decay with the ~2.4 ms choke time constant inside Next,
// reaching silence within 20 ms (960 frames at 48 kHz) with no click.
// It allocates nothing; Excite and Reset clear the choke.
func (b *BatteryState) Choke() {
	b.damp(true)
}

// Damp releases the remaining sound without playing the contact of a
// musician grabbing the plate. A transport stop is not a new stroke.
func (b *BatteryState) Damp() {
	if b != nil && !b.choking {
		b.damp(false)
	}
}

func (b *BatteryState) damp(contact bool) {
	if b == nil {
		return
	}
	if b.chokeDecay == 0 && b.sampleRate > 0 {
		b.chokeDecay = float32(detmath.Exp(-1.0 / (0.0024 * float64(b.sampleRate))))
	}
	if b.chokeHiDecay == 0 && b.sampleRate > 0 {
		b.chokeHiDecay = float32(detmath.Exp(-1.0 / (0.0013 * float64(b.sampleRate))))
	}
	if b.chokeMidDecay == 0 && b.sampleRate > 0 {
		b.chokeMidDecay = float32(detmath.Exp(-1.0 / (0.0026 * float64(b.sampleRate))))
	}
	if b.chokeLoDecay == 0 && b.sampleRate > 0 {
		b.chokeLoDecay = float32(detmath.Exp(-1.0 / (0.0046 * float64(b.sampleRate))))
	}
	if b.chokeThudDecay == 0 && b.sampleRate > 0 {
		b.chokeThudDecay = float32(detmath.Exp(-1.0 / (0.0026 * float64(b.sampleRate))))
	}
	if b.chokeThudAlpha == 0 && b.sampleRate > 0 {
		b.chokeThudAlpha = float32(1 - detmath.Exp(-2*math.Pi*320/float64(b.sampleRate)))
	}
	if b.chokeScrapeDecay == 0 && b.sampleRate > 0 {
		b.chokeScrapeDecay = float32(detmath.Exp(-1.0 / (0.0025 * float64(b.sampleRate))))
	}
	if b.chokeScrapeLPAlpha == 0 && b.sampleRate > 0 {
		b.chokeScrapeLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*1500/float64(b.sampleRate)))
	}
	if b.chokeScrapeHPAlpha == 0 && b.sampleRate > 0 {
		b.chokeScrapeHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*550/float64(b.sampleRate)))
	}
	if b.chokeLimit < 1 && b.sampleRate > 0 {
		b.chokeLimit = int(float64(0.020*float64(b.sampleRate)) + 0.5)
	}
	b.choking = true
	b.chokeFrames = 0
	b.reboundCount = 0
	b.inPressRoll = false
	if b.pressRollEnv > 0 && b.chokeDecay > 0 {
		b.pressRollEnv = subnormal.Flush(float32(float64(b.pressRollEnv) * float64(b.chokeDecay)))
	}
	if contact && isPlateRole(b.role) && (b.plateLoWashEnv > 0.01 || b.plateMidWashEnv > 0.01 || b.platePeakEnv > 0.01) {
		b.chokeSeq++
		var hC uint64
		clampDelayMS := 0.0028
		if b.sampleRate > 0 {
			rateF := float64(b.sampleRate)
			hiRatio := float64(b.plateHiWashEnv) / (float64(b.plateLoWashEnv) + float64(b.plateMidWashEnv) + 0.05)
			if hiRatio < 0 {
				hiRatio = 0
			}
			if hiRatio > 1 {
				hiRatio = 1
			}
			hC = batteryMix64(b.seed ^ uint64(b.chokeSeq)*0x63686f6b ^ uint64(b.framesSinceHit))
			thudHz := 98.0 + float64(98.0*hiRatio) + float64(18.0*batteryUnit(hC))
			thudTau := 0.0044 - float64(0.0020*hiRatio)
			hotStop := (b.plateLoWashEnv+b.plateMidWashEnv) > 0.52 || hiRatio > 0.11
			if hotStop {
				b.chokeThudSign = -1
				b.chokeThudRe, b.chokeThudIm = -0.85, 0.52
				thudHz = 185.0 + float64(35.0*batteryUnit(hC))
				thudTau = 0.0022
			} else {
				b.chokeThudSign = 1
				b.chokeThudRe, b.chokeThudIm = 0, 1
			}
			b.chokeThudDecay = float32(detmath.Exp(-1.0 / (thudTau * rateF)))
			s, c := detmath.Sincos(2 * math.Pi * thudHz / rateF)
			b.chokeThudSin, b.chokeThudCos = float32(s), float32(c)
			scrape1Hz := 1350.0 + float64(550.0*batteryUnit(batteryMix64(hC^0x53435231)))
			s, c = detmath.Sincos(2 * math.Pi * scrape1Hz / rateF)
			b.chokeScrape1Sin, b.chokeScrape1Cos = float32(s), float32(c)
			scrape2Hz := 2900.0 + float64(1300.0*batteryUnit(batteryMix64(hC^0x53435232)))
			s, c = detmath.Sincos(2 * math.Pi * scrape2Hz / rateF)
			b.chokeScrape2Sin, b.chokeScrape2Cos = float32(s), float32(c)
			b.chokeScrapeLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*4800/rateF))
			b.chokeScrapeHPAlpha = float32(1 - detmath.Exp(-2*math.Pi*1100/rateF))
			b.chokeScrapeDecay = float32(detmath.Exp(-1.0 / (0.0034 * rateF)))
			b.chokeScrapeBend = -0.00018
			clampDelayMS = 0.0018 + float64(0.0032*batteryUnit(batteryMix64(hC^0x11)))
		} else if b.chokeThudCos == 0 && b.chokeThudSin == 0 && b.sampleRate > 0 {
			s, c := detmath.Sincos(2 * math.Pi * 165 / float64(b.sampleRate))
			b.chokeThudSin, b.chokeThudCos = float32(s), float32(c)
			s, c = detmath.Sincos(2 * math.Pi * 1150 / float64(b.sampleRate))
			b.chokeScrape1Sin, b.chokeScrape1Cos = float32(s), float32(c)
			s, c = detmath.Sincos(2 * math.Pi * 1820 / float64(b.sampleRate))
			b.chokeScrape2Sin, b.chokeScrape2Cos = float32(s), float32(c)
		}
		refAmp := b.platePeakEnv
		if washRef := 0.30 * (b.plateLoWashEnv + b.plateMidWashEnv); washRef > refAmp {
			refAmp = washRef
		}
		if refAmp > 0.34 {
			refAmp = 0.34
		}
		floor := float32(0.20)
		thudGain := float32(0.68)
		if b.plateLoWashEnv+b.plateMidWashEnv > 0.45 {
			floor = 0.08
			thudGain = 0.56
		}
		if refAmp < floor {
			refAmp = floor
		}
		if b.chokeThudRe == 0 && b.chokeThudIm == 0 {
			b.chokeThudRe, b.chokeThudIm = 0, 1
		}
		b.chokeThudLP = 0
		b.chokeThudEnv = thudGain * refAmp
		rate := b.sampleRate
		if rate <= 0 {
			rate = 48000
		}
		b.chokeClampDelay = int(clampDelayMS * float64(rate))
		if b.chokeClampDelay < 1 {
			b.chokeClampDelay = 1
		}
		_ = hC
		b.chokePrePeak = refAmp
		b.chokeScrapeEnv = 0
		b.chokeScrape1Re, b.chokeScrape1Im, b.chokeScrape2Re, b.chokeScrape2Im = 0, 0, 0, 0
		b.chokeScrapeLP, b.chokeScrapeHP = 0, 0
	}
}

// Reset silences the drum and restarts its deterministic noise sequence.
func (b *BatteryState) Reset() {
	if b == nil {
		return
	}
	for i := 0; i < b.modeCount; i++ {
		b.modes[i].re, b.modes[i].im = 0, 0
		b.modeGain[i], b.modeQuad[i] = 0, 0
	}
	b.tension = 0
	b.contactLen, b.contactPos = 0, 0
	b.contactForce = 0
	b.limiter = 1
	b.wireEnv, b.wireLP, b.wireLP2, b.wireHP = 0, 0, 0, 0
	b.inPressRoll = false
	b.pressRollEnv = 0
	b.pressRollTarget = 0
	b.pressRollHandTilt = 0
	b.pressRollHand = seq.HandLeft
	b.rollRunLen = 0
	b.rollForceAvg = 0
	b.prevRollHand = seq.HandLeft
	b.chokeSeq = 0
	b.platePeakEnv = 0
	b.pressRollDense = true
	b.chokeThudEnv, b.chokeThudLP = 0, 0
	b.chokeThudRe, b.chokeThudIm = 0, 0
	b.chokeThudSign, b.chokeScrapeBend = 0, 0
	b.chokeScrape1Re, b.chokeScrape1Im, b.chokeScrape2Re, b.chokeScrape2Im = 0, 0, 0, 0
	b.chokeClampDelay, b.chokeScrapeEnv, b.chokePrePeak = 0, 0, 0
	b.chokeScrapeLP, b.chokeScrapeHP = 0, 0
	b.wireBuzzLP, b.wireBuzzLP2, b.wireBuzzHP = 0, 0, 0
	b.wireBuzzSeed = uint32(batteryMix64(b.seed ^ 0x77697265))
	if b.wireBuzzSeed == 0 {
		b.wireBuzzSeed = 0x9e3779b9
	}
	b.framesSinceHit = 0
	b.stickEnv, b.stickLP, b.stickHP = 0, 0, 0
	b.stickLPAlphaAct = b.stickLPAlpha
	b.plateLoWashEnv, b.plateMidWashEnv, b.plateHiWashEnv = 0, 0, 0
	b.plateAirWashEnv = 0
	b.plateAirLP, b.plateAirLP2, b.plateAirHP = 0, 0, 0
	b.plateBloomEnv = 0
	b.plateMidBloomEnv, b.plateLoBloomEnv = 0, 0
	b.plateShimmer1Re, b.plateShimmer1Im = 1, 0
	b.plateShimmer2Re, b.plateShimmer2Im = 1, 0
	b.plateShimmer3Re, b.plateShimmer3Im = 1, 0
	b.reboundCount = 0
	b.strokeHeadScale, b.strokeWireScale, b.strokeStickScale = 1, 1, 1
	b.strokeWireRelAlpha = b.wireRelAlpha
	b.choking = false
	b.chokeFrames = 0
	b.platePrevWhite = 0
	b.plateLoLP, b.plateLoLP2, b.plateLoHP, b.plateMidLP, b.plateMidLP2, b.plateMidHP, b.plateHiLP, b.plateHiLP2, b.plateHiHP = 0, 0, 0, 0, 0, 0, 0, 0, 0
	b.apBuf0 = [23]float32{}
	b.apBuf1 = [37]float32{}
	b.apBuf2 = [59]float32{}
	b.apBuf3 = [89]float32{}
	b.apIdx = [4]int{}
	b.strokePitch = 0
	b.prevModal = 0
	b.dcPrevX, b.dcPrevY = 0, 0
	b.noiseSeed = b.initialNoise
	if b.noiseSeed == 0 {
		b.noiseSeed = 0x9e3779b9
	}
}

// Idle reports whether no mode, wire noise, or contact pulse is live.
func (b *BatteryState) Idle() bool {
	if b == nil {
		return true
	}
	if b.reboundCount > 0 || b.contactPos < b.contactLen || b.tension > 1e-4 || b.wireEnv > 1e-4 || b.pressRollEnv > 1e-4 || b.stickEnv > 1e-4 || b.plateLoWashEnv > 1e-4 || b.plateMidWashEnv > 1e-4 || b.plateHiWashEnv > 1e-4 || b.plateAirWashEnv > 1e-4 || b.plateMidBloomEnv > 1e-4 || b.plateLoBloomEnv > 1e-4 || b.chokeThudEnv > 1e-4 || b.chokeScrapeEnv > 1e-4 || b.chokeThudRe > 1e-4 || b.chokeThudRe < -1e-4 || b.chokeThudIm > 1e-4 || b.chokeThudIm < -1e-4 || b.chokeScrape1Re > 1e-4 || b.chokeScrape1Re < -1e-4 || b.chokeScrape2Re > 1e-4 || b.chokeScrape2Re < -1e-4 {
		return false
	}
	for i := 0; i < b.modeCount; i++ {
		if b.modes[i].re > 1e-5 || b.modes[i].re < -1e-5 || b.modes[i].im > 1e-5 || b.modes[i].im < -1e-5 {
			return false
		}
	}
	return true
}
