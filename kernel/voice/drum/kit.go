// Package drum implements Cicada's eleven synthesized drum lanes. Each lane
// owns one bounded voice and one deterministic noise stream.
package drum

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"

	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

type Lane uint8

const (
	BD Lane = iota
	SD
	CH
	OH
	CP
	RS
	LT
	MT
	HT
	CB
	CY
	LaneCount
)

var Names = [LaneCount]string{"bd", "sd", "ch", "oh", "cp", "rs", "lt", "mt", "ht", "cb", "cy"}

// MIDINotes are the fixed drum trigger pitches used by source pattern lowering.
var MIDINotes = [LaneCount]uint8{36, 38, 42, 46, 39, 37, 45, 47, 50, 56, 49}

// The synthesis recipes have different native amplitudes. These fixed
// trims put a full-velocity hit with default params in the same pre-master
// peak range at each supported sample rate, before authored lane level/pan.
var nominalTrim = [LaneCount]float64{1.6, 1.7, 4.9, 4.9, 5.7, 1.5, 1, 1, 1, 1, 1}

type Error string

func (e Error) Error() string { return string(e) }

type Params struct {
	Tune, Decay, Sweep, SweepTime, Click, Drive float64
	Tone, Mix, Snappy, Spread                   float64
	Metal                                       bool
	LevelDB, Pan                                float64
}

func DefaultParams(lane Lane) Params {
	p := Params{LevelDB: -6, Pan: 0}
	switch lane {
	case BD:
		p.Tune, p.Decay, p.Sweep, p.SweepTime, p.Click, p.Drive = 55, .4, 4, .03, .3, .2
	case SD:
		p.Tune, p.Tone, p.Mix, p.Snappy, p.Decay = 1, 1, .6, .18, .09
	case CH:
		p.Tune, p.Tone, p.Decay = 1, 7500, .06
	case OH:
		p.Tune, p.Tone, p.Decay = 1, 7500, .4
	case CP:
		p.Tune, p.Tone, p.Decay, p.Spread = 1, 1100, .12, .01
	case RS:
		p.Tune, p.Decay = 1, .012
	case LT, MT, HT:
		p.Tune, p.Decay, p.Sweep = 1, .25, .4
	case CB:
		p.Tune, p.Decay = 1, .12
	case CY:
		p.Tune, p.Decay, p.Tone = 1, 1.5, 1
	}
	return p
}

func (p Params) Validate(lane Lane) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	for _, value := range [...]float64{p.Tune, p.Decay, p.Sweep, p.SweepTime, p.Click, p.Drive, p.Tone, p.Mix, p.Snappy, p.Spread, p.LevelDB, p.Pan} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return validationError("drum parameter must be finite")
		}
	}
	if (p.LevelDB != -1000 && p.LevelDB < -60) || p.LevelDB > 6 || p.Pan < -1 || p.Pan > 1 {
		return validationError("drum level or pan is out of range")
	}
	switch lane {
	case BD:
		if p.Tune < 40 || p.Tune > 120 || p.Decay < .08 || p.Decay > 1.5 || p.Sweep < 1 || p.Sweep > 8 || p.SweepTime < .01 || p.SweepTime > .08 || p.Click < 0 || p.Click > 1 || p.Drive < 0 || p.Drive > 1 {
			return validationError("bass drum parameter is out of range")
		}
	case SD:
		if p.Tune < .7 || p.Tune > 1.4 || p.Tone < .5 || p.Tone > 2 || p.Mix < 0 || p.Mix > 1 || p.Snappy < .06 || p.Snappy > .4 || p.Decay < .04 || p.Decay > .3 {
			return validationError("snare parameter is out of range")
		}
	case CH:
		if p.Tune < .8 || p.Tune > 1.25 || p.Tone < 5000 || p.Tone > 10000 || p.Decay < .02 || p.Decay > .15 {
			return validationError("closed hat parameter is out of range")
		}
	case OH:
		if p.Tune < .8 || p.Tune > 1.25 || p.Tone < 5000 || p.Tone > 10000 || p.Decay < .15 || p.Decay > 1.2 {
			return validationError("open hat parameter is out of range")
		}
	case CP:
		if p.Tune < .5 || p.Tune > 2 || p.Tone < 700 || p.Tone > 2000 || p.Decay < .06 || p.Decay > .4 || p.Spread < .006 || p.Spread > .016 {
			return validationError("clap parameter is out of range")
		}
	case RS:
		if p.Tune < .7 || p.Tune > 1.4 || p.Decay < .004 || p.Decay > .05 {
			return validationError("rimshot parameter is out of range")
		}
	case LT, MT, HT:
		if p.Tune < detmath.Exp2(-7.0/12) || p.Tune > detmath.Exp2(7.0/12) || p.Decay < .08 || p.Decay > 1 || p.Sweep < 0 || p.Sweep > 2 {
			return validationError("tom parameter is out of range")
		}
	case CB:
		if p.Tune < .7 || p.Tune > 1.4 || p.Decay < .04 || p.Decay > .4 {
			return validationError("cowbell parameter is out of range")
		}
	case CY:
		if p.Tune < .8 || p.Tune > 1.25 || p.Decay < .5 || p.Decay > 4 || p.Tone < .5 || p.Tone > 2 {
			return validationError("cymbal parameter is out of range")
		}
	}
	return nil
}

type filter struct {
	a1, a2, a3, k float64
	ic1, ic2      float64
}

func (f *filter) configure(cutoff, q, rate float64) {
	cutoff = min(cutoff, .45*rate)
	g := detmath.Tan(math.Pi * cutoff / rate)
	f.k = 1 / q
	f.a1 = 1 / (1 + float64(g*(g+f.k)))
	f.a2 = g * f.a1
	f.a3 = g * f.a2
	f.ic1, f.ic2 = 0, 0
}

func (f *filter) next(input float64) (band, high float64) {
	v3 := float64(input) - float64(f.ic2)
	v1 := float64(f.a1*f.ic1) + float64(f.a2*v3)
	v2 := f.ic2 + float64(f.a2*f.ic1) + float64(f.a3*v3)
	f.ic1 = float64(2*v1) - f.ic1
	f.ic2 = float64(2*v2) - f.ic2
	return v1, float64(input) - float64(f.k*v1) - v2
}

type state struct {
	active                              bool
	age                                 int
	phase                               [6]float64
	amp, sweep, click                   float64
	velocity, noiseVelocity, accentGain float64
	noise                               uint32
	band, high1                         filter
	chokeRemaining                      int
	sweepDecay, ampDecay                float64
}

type laneVoice struct {
	params                              Params
	targetParams                        Params
	paramAlpha                          float64
	current, old                        state
	fadeRemaining                       int
	panL, panR, level                   float64
	targetPanL, targetPanR, targetLevel float64
	recipe                              Lane
	enabled                             bool
	custom, customOld                   *graph.Voice
	customActive                        bool
	customChoke                         int
	customAccent                        float64
	customOldAccent                     float64
	modeled                             *modeledkit.Voice
	modeledProfile                      modeledkit.Profile
	modeledAccent                       float64
	sampler                             *samplerLane
	bandLane
}

type Kit struct {
	rate       float64
	clickDecay float64
	seed       uint32
	lanes      [LaneCount]laneVoice
	banks      []*SamplerBank
	kitBandDC
	studio studioKit
	fault  bool
	frames uint32 // NextStereo calls since New or Reset, for flushControls
}

func New(sampleRate int, seed uint32) (*Kit, error) {
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 {
		return nil, validationError("drum sample rate must be 44100, 48000, or 96000")
	}
	k := &Kit{rate: float64(sampleRate), seed: seed, clickDecay: detmath.Exp(-1 / (.002 * float64(sampleRate)))}
	if drumBandEnabled {
		k.bandInitDC()
	}
	for lane := Lane(0); lane < LaneCount; lane++ {
		k.lanes[lane].recipe = lane
		k.lanes[lane].enabled = true
		if err := k.SetParams(lane, DefaultParams(lane)); err != nil {
			return nil, err
		}
		k.lanes[lane].current.noise = seed ^ uint32(lane+1)*0x9e3779b9
	}
	return k, nil
}

func (k *Kit) SetParams(lane Lane, params Params) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	if err := params.Validate(k.lanes[lane].recipe); err != nil {
		return err
	}
	v := &k.lanes[lane]
	v.params, v.targetParams, v.paramAlpha = params, params, 0
	v.updateDecays(k.rate)
	angle := (params.Pan + 1) * math.Pi / 4
	v.panL, v.panR = detmath.Cos(angle), detmath.Sin(angle)
	v.targetPanL, v.targetPanR = v.panL, v.panR
	if params.LevelDB == -1000 {
		v.level = 0
	} else {
		v.level = detmath.Pow(10, params.LevelDB/20)
	}
	v.targetLevel = v.level
	return nil
}

// updateDecays preserves the per-sample formulas while reusing unchanged inputs.
// The current and retrigger-fade states share the lane's live parameters.
func (v *laneVoice) updateDecays(rate float64) {
	if v.recipe != BD {
		return
	}
	sweep := detmath.Exp(-1 / (v.params.SweepTime * rate))
	amp := detmath.Exp(-1 / (v.params.Decay * rate))
	v.current.sweepDecay, v.old.sweepDecay = sweep, sweep
	v.current.ampDecay, v.old.ampDecay = amp, amp
}

// LiveParamValidator is a detached copy of a prepared lane's validation context.
// It contains no reference to the kit or its render state.
type LiveParamValidator struct {
	recipe  Lane
	modeled bool
	params  Params
}

// LiveParamValidator returns the lane's current validation context.
// Hosts must capture it before rendering starts; the render owner may call it.
func (k *Kit) LiveParamValidator(lane Lane) LiveParamValidator {
	if lane >= LaneCount {
		return LiveParamValidator{recipe: LaneCount}
	}
	v := &k.lanes[lane]
	return LiveParamValidator{recipe: v.recipe, modeled: v.modeled != nil, params: v.params}
}

func (v LiveParamValidator) Validate(params Params) error {
	if err := params.Validate(v.recipe); err != nil {
		return err
	}
	if v.modeled {
		controls := params
		controls.LevelDB, controls.Pan = v.params.LevelDB, v.params.Pan
		if controls != v.params {
			return validationError("modeled kit synthesis controls require prepared lane bindings")
		}
	}
	return nil
}

// SetParamsTarget smooths live lane controls in NextStereo without allocating.
func (k *Kit) SetParamsTarget(lane Lane, params Params, alpha float64) error {
	if lane >= LaneCount || math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha > 1 {
		return validationError("drum parameter smoothing is out of range")
	}
	if err := k.LiveParamValidator(lane).Validate(params); err != nil {
		return err
	}
	v := &k.lanes[lane]
	v.targetParams, v.paramAlpha = params, alpha
	angle := (params.Pan + 1) * math.Pi / 4
	v.targetPanL, v.targetPanR = detmath.Cos(angle), detmath.Sin(angle)
	if params.LevelDB == -1000 {
		v.targetLevel = 0
	} else {
		v.targetLevel = detmath.Pow(10, params.LevelDB/20)
	}
	return nil
}

// SetRecipe binds a source lane to a built-in drum recipe. Call this while
// configuring the kit, before audio rendering starts. Each source lane keeps
// its own voice and noise state even when multiple lanes share one recipe.
func (k *Kit) SetRecipe(lane, recipe Lane) error {
	if lane >= LaneCount || recipe >= LaneCount {
		return validationError("unsupported drum lane")
	}
	v := &k.lanes[lane]
	v.recipe = recipe
	v.enabled = true
	v.custom, v.customOld = nil, nil
	v.modeled = nil
	if drumBandEnabled {
		v.clearBand()
	}
	v.customActive = false
	v.customChoke = 0
	v.current = state{noise: k.seed ^ uint32(lane+1)*0x9e3779b9}
	v.old = state{}
	v.fadeRemaining = 0
	return k.SetParams(lane, DefaultParams(recipe))
}

// SetGraph binds one compiled mono graph to a source lane. A drum hit gives
// the graph that lane's fixed MIDI trigger pitch and velocity; authors can
// ignore or shape pitch in their instrument code. The lane retains one current
// voice and a single old state for the 1 ms retrigger fade.
func (k *Kit) SetGraph(lane Lane, program graph.Program) error {
	return k.SetGraphFromProgram(lane, &program)
}

// SetGraphFromProgram prepares both retrigger voices without copying the node array.
func (k *Kit) SetGraphFromProgram(lane Lane, program *graph.Program) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	current, err := graph.NewVoiceFromProgram(program, int(k.rate))
	if err != nil {
		return err
	}
	old, err := graph.NewVoiceFromProgram(program, int(k.rate))
	if err != nil {
		return err
	}
	v := &k.lanes[lane]
	v.modeled = nil
	if drumBandEnabled {
		v.clearBand()
	}
	v.recipe = lane
	v.custom, v.customOld = current, old
	v.customActive = false
	v.customChoke = 0
	v.current.active, v.old.active = false, false
	v.fadeRemaining = 0
	v.enabled = true
	p := DefaultParams(lane)
	return k.SetParams(lane, p)
}

// SetModeled prepares one modal drum voice before rendering begins. Source
// lanes may select any articulation; hat choking follows the selected models.
func (k *Kit) SetModeled(lane Lane, profile modeledkit.Profile, params modeledkit.Params, levelDB, pan float64) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	voice, err := modeledkit.NewVoice(profile, int(k.rate), k.seed^uint32(lane+1)*0x9e3779b9)
	if err != nil {
		return err
	}
	if err := voice.SetParams(params); err != nil {
		return err
	}
	p := DefaultParams(lane)
	p.LevelDB, p.Pan = levelDB, pan
	if err := p.Validate(lane); err != nil {
		return err
	}
	v := &k.lanes[lane]
	v.recipe, v.enabled = lane, true
	v.custom, v.customOld = nil, nil
	if drumBandEnabled {
		v.clearBand()
	}
	v.customActive, v.customChoke, v.fadeRemaining = false, 0, 0
	v.current, v.old = state{}, state{}
	v.modeled, v.modeledProfile, v.modeledAccent = voice, profile, 1
	v.sampler = nil
	return k.SetParams(lane, p)
}

// Disable silences an omitted source lane without affecting other lanes.
// Like SetRecipe, this configures the kit outside the audio callback.
func (k *Kit) Disable(lane Lane) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	v := &k.lanes[lane]
	v.enabled = false
	v.sampler = nil
	if drumBandEnabled {
		v.clearBand()
	}
	v.current.active = false
	v.old.active = false
	v.customActive = false
	v.customChoke = 0
	v.fadeRemaining = 0
	if v.modeled != nil {
		v.modeled.Reset()
	}
	return nil
}

func (k *Kit) Params(lane Lane) Params { return k.lanes[lane].params }
func (k *Kit) Fault() bool             { return k.fault }

func (k *Kit) Reset() {
	k.fault = false
	for lane := Lane(0); lane < LaneCount; lane++ {
		v := &k.lanes[lane]
		v.current = state{noise: k.seed ^ uint32(lane+1)*0x9e3779b9, sweepDecay: v.current.sweepDecay, ampDecay: v.current.ampDecay}
		v.old = state{}
		v.fadeRemaining = 0
		v.customActive = false
		v.customChoke = 0
		if v.custom != nil {
			v.custom.Reset()
			v.customOld.Reset()
		}
		if v.modeled != nil {
			v.modeled.Reset()
			v.modeledAccent = 1
		}
		if drumBandEnabled {
			v.bandReset()
		}
	}
	if drumBandEnabled {
		k.bandResetDC()
	}
	if samplerLanesEnabled {
		for _, bank := range k.banks {
			bank.reset()
		}
	}
	if drumStudioEnabled {
		k.studioReset()
	}
	k.frames = 0
}

// flushControls replaces a subnormal smoothed control with a zero of the same
// sign (kernel/dsp/subnormal) in every lane. A lane's level glides to exactly
// zero when it is set to -1000 dB, and its right pan gain when it is panned
// hard left (sin 0); there each stalls at a subnormal number and slows every
// frame. Each reaches the output only through the lane's sum with the others
// and the float32 conversion, which absorb it. Tune and decay never glide to
// zero.
func (k *Kit) flushControls() {
	for lane := range k.lanes {
		v := &k.lanes[lane]
		v.level = subnormal.Flush64(v.level)
		v.panL, v.panR = subnormal.Flush64(v.panL), subnormal.Flush64(v.panR)
	}
	if drumStudioEnabled && k.studioActive() {
		k.studioFlushSubnormals()
	}
}

func (k *Kit) Hit(lane Lane, velocity uint8, accent bool) {
	if lane >= LaneCount {
		return
	}
	if !k.lanes[lane].enabled {
		return
	}
	if drumBandEnabled && k.bandHitLane(lane, velocity, accent) {
		return
	}
	if v := &k.lanes[lane]; samplerLanesEnabled && v.sampler != nil {
		// Velocity zero starts nothing. An accent plays at full velocity.
		if velocity == 0 {
			return
		}
		if accent {
			velocity = 127
		}
		velocity = min(max(velocity, v.sampler.velLow), v.sampler.velHigh)
		if err := v.sampler.bank.noteOn(v.sampler.note, velocity, v.sampler.gainL, v.sampler.gainR); err != nil {
			k.fault = true
		}
		return
	}
	if drumStudioEnabled && k.studioActive() {
		k.studioHit(lane, velocity, accent)
		return
	}
	if lane == CH && k.lanes[lane].modeled == nil {
		k.NoteOff(OH)
	}
	v := &k.lanes[lane]
	if v.modeled != nil {
		if velocity == 0 {
			return
		}
		if modeledkit.IsHat(v.modeledProfile) {
			for i := range k.lanes {
				other := &k.lanes[i]
				if i != int(lane) && other.modeled != nil && modeledkit.IsHat(other.modeledProfile) {
					other.modeled.Choke()
				}
			}
		}
		v.modeledAccent = 1
		if accent {
			velocity, v.modeledAccent = 127, math.Sqrt2
		}
		v.modeled.Hit(velocity)
		return
	}
	if v.custom != nil {
		if v.customActive {
			v.customOld.CopyStateFrom(v.custom)
			v.customOldAccent = v.customAccent
			v.fadeRemaining = max(1, int(k.rate/1000))
		}
		if accent {
			velocity = 127
			v.customAccent = math.Sqrt2
		} else {
			v.customAccent = 1
		}
		v.custom.NoteOn(MIDINotes[lane], velocity, false)
		v.customActive = true
		v.customChoke = 0
		return
	}
	recipe := v.recipe
	if v.current.active {
		v.old = v.current
		v.fadeRemaining = max(1, int(k.rate/1000))
	}
	noise := v.current.noise
	v.current = state{active: true, noise: noise, amp: 1, sweep: 1, click: 1, sweepDecay: v.current.sweepDecay, ampDecay: v.current.ampDecay}
	if accent {
		velocity = 127
		v.current.accentGain = math.Sqrt2
	} else {
		v.current.accentGain = 1
	}
	v.current.velocity = float64(velocity) / 127
	v.current.noiseVelocity = detmath.Pow(v.current.velocity, 1.5)
	v.current.band.configure(k.bandCutoff(recipe, v.params), k.bandQ(recipe), k.rate)
	if recipe == CY {
		v.current.high1.configure(9000*v.params.Tone, 2, k.rate)
	} else {
		v.current.high1.configure(8000, 0.707, k.rate)
	}
}

func (k *Kit) NoteOff(lane Lane) {
	k.release(lane, true)
}

// ReleaseAll drops pending strokes and releases the kit at transport
// boundaries. Only an explicit note-off plays a cymbal choke gesture.
func (k *Kit) ReleaseAll() {
	for lane := Lane(0); lane < LaneCount; lane++ {
		k.release(lane, false)
	}
}

func (k *Kit) release(lane Lane, contact bool) {
	if lane >= LaneCount {
		return
	}
	if drumBandEnabled && k.bandNoteOffLane(lane, contact) {
		return
	}
	if v := &k.lanes[lane]; samplerLanesEnabled && v.sampler != nil {
		v.sampler.bank.noteOff(v.sampler.note)
		return
	}
	if drumStudioEnabled && k.studioActive() {
		k.studioRelease(lane)
		return
	}
	if v := &k.lanes[lane]; v.modeled != nil {
		v.modeled.Choke()
		return
	}
	if v := &k.lanes[lane]; v.custom != nil {
		if v.customActive {
			v.custom.NoteOff()
			v.customChoke = max(1, int(k.rate*.005))
		}
		return
	}
	v := &k.lanes[lane].current
	if v.active {
		v.chokeRemaining = max(1, int(k.rate*.005))
	}
}

func (k *Kit) NextStereo() (left, right float32) {
	if k.fault {
		return 0, 0
	}
	k.frames++
	if k.frames%subnormal.SweepFrames == 0 {
		k.flushControls()
	}
	if drumStudioEnabled && k.studioActive() {
		return k.studioNextStereo()
	}
	var l, r float64
	var bandL, bandR float64
	for lane := Lane(0); lane < LaneCount; lane++ {
		v := &k.lanes[lane]
		if v.paramAlpha > 0 {
			alpha := v.paramAlpha
			v.params.Tune += float64((v.targetParams.Tune - v.params.Tune) * alpha)
			decay := v.params.Decay
			v.params.Decay += float64((v.targetParams.Decay - v.params.Decay) * alpha)
			if v.recipe == BD && v.params.Decay != decay {
				coefficient := detmath.Exp(-1 / (v.params.Decay * k.rate))
				v.current.ampDecay, v.old.ampDecay = coefficient, coefficient
			}
			v.level += float64((v.targetLevel - v.level) * alpha)
			v.panL += float64((v.targetPanL - v.panL) * alpha)
			v.panR += float64((v.targetPanR - v.panR) * alpha)
		}
		if !v.enabled || samplerLanesEnabled && v.sampler != nil {
			continue
		}
		if drumBandEnabled && v.bandActive() {
			out := v.bandNext(k)
			bandL += float64(out * v.panL)
			bandR += float64(out * v.panR)
			continue
		}
		if v.modeled != nil {
			output := float64(v.modeled.Next()) * v.modeledAccent * v.level
			l += float64(output * v.panL)
			r += float64(output * v.panR)
			continue
		}
		if v.custom != nil {
			output := 0.0
			if v.customActive {
				output = float64(v.custom.Next()) * v.customAccent
			}
			if v.customActive && v.customChoke > 0 {
				output *= float64(v.customChoke) / max(1, k.rate*.005)
				v.customChoke--
				if v.customChoke == 0 {
					v.customActive = false
				}
			}
			if v.fadeRemaining > 0 {
				output += float64(float64(v.customOld.Next()) * v.customOldAccent * float64(v.fadeRemaining) / max(1, k.rate/1000))
				v.fadeRemaining--
			}
			l += float64(output * v.level * v.panL)
			r += float64(output * v.level * v.panR)
			continue
		}
		output := k.nextState(v.recipe, &v.current, v.params)
		if v.fadeRemaining > 0 {
			old := k.nextState(v.recipe, &v.old, v.params)
			output += float64(old * float64(v.fadeRemaining) / max(1, k.rate/1000))
			v.fadeRemaining--
		}
		output *= nominalTrim[v.recipe] * v.level
		l += float64(output * v.panL)
		r += float64(output * v.panR)
	}
	if samplerLanesEnabled {
		for _, bank := range k.banks {
			bl, br := bank.instrument.NextStereo()
			l += float64(bl)
			r += float64(br)
		}
	}
	if drumBandEnabled {
		l, r = k.bandFinish(l, r, bandL, bandR)
	}
	if math.IsNaN(l) || math.IsNaN(r) || math.IsInf(l, 0) || math.IsInf(r, 0) {
		k.fault = true
		return 0, 0
	}
	return float32(l), float32(r)
}

func (k *Kit) bandCutoff(lane Lane, p Params) float64 {
	switch lane {
	case SD:
		return 1800 * p.Tone
	case CH, OH:
		return p.Tone
	case CP:
		return p.Tone * p.Tune
	case RS:
		return 1700 * p.Tune
	case LT, MT, HT:
		return 2800
	case CB:
		return 2600
	case CY:
		return 3500 * p.Tone
	}
	return 1000
}
func (k *Kit) bandQ(lane Lane) float64 {
	switch lane {
	case CH, OH:
		return 2
	case CP, SD:
		return 1.2
	case LT, MT, HT:
		return 1.2
	case CB:
		return 3
	case CY:
		return 1.5
	}
	return 1
}

func (k *Kit) nextState(lane Lane, s *state, p Params) float64 {
	if !s.active {
		return 0
	}
	age := float64(s.age) / k.rate
	var output float64
	switch lane {
	case BD:
		frequency := p.Tune * (1 + float64(p.Sweep*s.sweep))
		s.phase[0] = wrap(s.phase[0] + frequency/k.rate)
		body := detmath.SinPi(2*s.phase[0]) * s.amp * s.velocity
		click := nextNoise(&s.noise) * s.click * p.Click * s.noiseVelocity
		output = fastmath.Tanh((float64(body)+float64(click))*(1+float64(p.Drive*3))) / (1 + float64(p.Drive*.7))
		s.sweep *= s.sweepDecay
		s.amp *= s.ampDecay
		s.click *= k.clickDecay
	case SD:
		sweep := 1 + detmath.Exp(-age/.008)
		s.phase[0] = wrap(s.phase[0] + 180*p.Tune*sweep/k.rate)
		s.phase[1] = wrap(s.phase[1] + 330*p.Tune*sweep/k.rate)
		body := (float64(detmath.SinPi(2*s.phase[0])*detmath.Exp(-age/p.Decay)) + float64(.6*detmath.SinPi(2*s.phase[1])*detmath.Exp(-age/.06))) * s.velocity
		band, _ := s.band.next(nextNoise(&s.noise))
		noise := band * detmath.Exp(-age/p.Snappy) * s.noiseVelocity
		output = fastmath.Tanh(float64(body*(1-p.Mix)) + float64(noise*p.Mix*1.6))
	case CH, OH:
		bank := 0.0
		if p.Metal {
			s.phase[0] = wrap(s.phase[0] + 6000*p.Tune/k.rate)
			s.phase[1] = wrap(s.phase[1] + 8400*p.Tune/k.rate)
			bank = detmath.Sin(float64(2*math.Pi*s.phase[0]) + float64(8*detmath.SinPi(2*s.phase[1])))
		} else {
			for i, frequency := range [...]float64{205.3, 304.4, 369.6, 522.7, 540, 800} {
				s.phase[i] = wrap(s.phase[i] + frequency*p.Tune/k.rate)
				if s.phase[i] < .5 {
					bank += 1
				} else {
					bank -= 1
				}
			}
			bank /= 6
		}
		band, _ := s.band.next(bank)
		_, high := s.high1.next(band)
		output = high * detmath.Exp(-age/p.Decay) * s.velocity
	case CP:
		band, _ := s.band.next(nextNoise(&s.noise))
		bursts := 0.0
		for i := 0; i < 4; i++ {
			// Round the burst time before subtraction. FMA can otherwise make
			// delta negative at the exact onset and omit a whole clap burst.
			delta := age - float64(float64(i)*p.Spread)
			if delta >= 0 {
				bursts += detmath.Exp(-delta / .006)
			}
		}
		tail := 0.0
		if age >= 3*p.Spread {
			tail = .3981071705534972 * detmath.Exp(-(age-float64(3*p.Spread))/p.Decay)
		}
		output = band * (bursts + tail) * s.noiseVelocity * .4
	case RS:
		s.phase[0] = wrap(s.phase[0] + 1700*p.Tune/k.rate)
		s.phase[1] = wrap(s.phase[1] + 440*p.Tune/k.rate)
		triangle := float64(4*math.Abs(s.phase[0]-.5)) - 1
		_, high := s.high1.next(nextNoise(&s.noise))
		body := (float64(triangle*detmath.Exp(-age/.004)) + float64(detmath.SinPi(2*s.phase[1])*detmath.Exp(-age/p.Decay))) * s.velocity
		noise := high * detmath.Exp(-age/.001) * s.noiseVelocity
		output = (float64(body) + float64(noise)) * .45
	case LT, MT, HT:
		base := 90.0
		if lane == MT {
			base = 130
		} else if lane == HT {
			base = 190
		}
		frequency := base * p.Tune * (1 + float64(p.Sweep*detmath.Exp(-age/.04)))
		s.phase[0] = wrap(s.phase[0] + frequency/k.rate)
		body := detmath.SinPi(2*s.phase[0]) * detmath.Exp(-age/p.Decay) * s.velocity
		band, _ := s.band.next(nextNoise(&s.noise))
		noise := band * detmath.Exp(-age/.005) * s.noiseVelocity
		output = float64(body) + float64(noise*.3)
	case CB:
		s.phase[0] = wrap(s.phase[0] + 540*p.Tune/k.rate)
		s.phase[1] = wrap(s.phase[1] + 800*p.Tune/k.rate)
		bank := -1.0
		if s.phase[0] < .5 {
			bank += 1
		}
		if s.phase[1] < .5 {
			bank += 1
		}
		band, _ := s.band.next(bank)
		attack := 1 - detmath.Exp(-age/.002)
		output = band * attack * detmath.Exp(-age/p.Decay) * s.velocity
	case CY:
		bank := 0.0
		for i, frequency := range [...]float64{205.3, 304.4, 369.6, 522.7, 540, 800} {
			s.phase[i] = wrap(s.phase[i] + 1.3*frequency*p.Tune/k.rate)
			if s.phase[i] < .5 {
				bank += 1
			} else {
				bank -= 1
			}
		}
		bank /= 6
		low, _ := s.band.next(bank)
		high, _ := s.high1.next(bank)
		output = (low + float64(high*(.5+detmath.Exp(-age/.06)))) * detmath.Exp(-age/p.Decay) * s.velocity
	}
	if s.chokeRemaining > 0 {
		output *= float64(s.chokeRemaining) / max(1, k.rate*.005)
		s.chokeRemaining--
		if s.chokeRemaining == 0 {
			s.active = false
		}
	}
	output *= s.accentGain
	s.age++
	// Retire only after every recipe component has decayed. A fixed four-
	// second ceiling cuts a long kick or open hat while it is still audible;
	// a snare's wire tail is independent of its shorter shell decay.
	lifetime := float64(12 * p.Decay)
	switch lane {
	case SD:
		lifetime = 12 * max(p.Decay, p.Snappy, .06)
	case CP:
		lifetime += float64(3 * p.Spread)
	}
	if lane == BD && s.amp < 1e-6 || age > lifetime {
		s.active = false
	}
	return output
}

func nextNoise(seed *uint32) float64 {
	x := *seed
	if x == 0 {
		x = 0x6d2b79f5
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*seed = x
	return float64(int32(x)) / 2147483648
}

func wrap(value float64) float64 {
	if value >= 1 {
		return value - 1
	}
	return value
}
