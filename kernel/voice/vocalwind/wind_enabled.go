//go:build !tinygo

package vocalwind

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// WindMaxVoices is the maximum number of simultaneous woodwind voices.
const (
	WindMaxVoices = 4

	windMaxHarmonics    = 20
	windFormantCount    = 4
	windControlInterval = 32
	windRoomMaxDelay    = 128
	windRoomDelayMask   = windRoomMaxDelay - 1
)

// WindModel selects the solo woodwind physical model.
type WindModel uint8

const (
	WindFlute WindModel = iota
	WindClarinet
	WindOboe
	WindAltoSax
	WindTenorSax
	WindModelCount
)

// WindModelNames lists valid woodwind model names in enum order.
var WindModelNames = [WindModelCount]string{
	"flute", "clarinet", "oboe", "alto_sax", "tenor_sax",
}

// ParseWindModel parses a woodwind model name.
func ParseWindModel(name string) (WindModel, bool) {
	for i, candidate := range WindModelNames {
		if candidate == name {
			return WindModel(i), true
		}
	}
	return 0, false
}

func (m WindModel) String() string {
	if m < WindModelCount {
		return WindModelNames[m]
	}
	return "unknown"
}

// WindParams configures the native studio solo woodwind engine.
type WindParams struct {
	Model      WindModel `json:",omitempty"`
	Breath     float64   `json:",omitempty"` // 0..1 breath halo, chiff, subtone air
	Vibrato    float64   `json:",omitempty"` // 0..1 delayed singing vibrato depth
	Brightness float64   `json:",omitempty"` // 0..1 embouchure/reed spectral brilliance
	GlideMs    float64   `json:",omitempty"` // 0..300 ms legato pitch glide time
	Spread     float64   `json:",omitempty"` // 0..1 stereo studio mic/room width
}

// DefaultWindParams returns the default solo woodwind parameters.
func DefaultWindParams() WindParams {
	return WindParams{
		Model:      WindFlute,
		Breath:     0.40,
		Vibrato:    0.45,
		Brightness: 0.55,
		GlideMs:    28,
		Spread:     0.25,
	}
}

// Validate checks bounds and finiteness for all woodwind parameters.
func (p WindParams) Validate() error {
	if p.Model >= WindModelCount {
		return validationError("woodwind model is invalid")
	}
	for _, x := range [...]float64{p.Breath, p.Vibrato, p.Brightness, p.Spread} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("woodwind parameter must be finite and between 0 and 1")
		}
	}
	if math.IsNaN(p.GlideMs) || math.IsInf(p.GlideMs, 0) || p.GlideMs < 0 || p.GlideMs > 300 {
		return validationError("woodwind glide_ms must be finite and between 0 and 300")
	}
	return nil
}

type windModelProfile struct {
	attackSec    float64
	releaseSec   float64
	vibRateHz    float64
	vibDelaySec  float64
	vibMaxCents  float64
	vibTremDepth float64
	chiffDecayS  float64
	chiffGain    float64
	chiffFreqHz  float64
	chiffBWHz    float64
	breathGain   float64
	breathFreqHz float64
	breathBWHz   float64
	directMix    float64
	formantMix   float64
	formFreq     [windFormantCount]float64
	formBW       [windFormantCount]float64
	formGain     [windFormantCount]float64
	formBright   [windFormantCount]float64 // extra brightness/effort sensitivity
	satDrive     float64                   // reed/bell soft nonlinearity
	satAsym      float64                   // subtle 2nd-harmonic reed asymmetry
	outLPBaseHz  float64
	outTrim      float64
}

var windProfiles = [WindModelCount]windModelProfile{
	WindFlute: {
		attackSec: 0.042, releaseSec: 0.095,
		vibRateHz: 5.40, vibDelaySec: 0.175, vibMaxCents: 24.0, vibTremDepth: 0.095,
		chiffDecayS: 0.036, chiffGain: 0.52, chiffFreqHz: 2350, chiffBWHz: 1100,
		breathGain: 0.24, breathFreqHz: 2650, breathBWHz: 1850,
		directMix: 0.80, formantMix: 0.26,
		formFreq:   [4]float64{460, 1120, 2250, 3850},
		formBW:     [4]float64{240, 360, 560, 950},
		formGain:   [4]float64{0.65, 0.35, 0.26, 0.15},
		formBright: [4]float64{0.0, 0.15, 0.45, 0.65},
		satDrive: 0.0, satAsym: 0.0,
		outLPBaseHz: 9200, outTrim: 0.268,
	},
	WindClarinet: {
		attackSec: 0.034, releaseSec: 0.088,
		vibRateHz: 5.05, vibDelaySec: 0.235, vibMaxCents: 15.0, vibTremDepth: 0.055,
		chiffDecayS: 0.018, chiffGain: 0.28, chiffFreqHz: 1550, chiffBWHz: 780,
		breathGain: 0.13, breathFreqHz: 1850, breathBWHz: 1350,
		directMix: 0.60, formantMix: 0.46,
		formFreq:   [4]float64{390, 1180, 2520, 3950},
		formBW:     [4]float64{170, 270, 440, 820},
		formGain:   [4]float64{0.72, 0.58, 0.34, 0.16},
		formBright: [4]float64{0.0, 0.15, 0.55, 0.70},
		satDrive: 0.20, satAsym: 0.0,
		outLPBaseHz: 7600, outTrim: 0.290,
	},
	WindOboe: {
		attackSec: 0.024, releaseSec: 0.075,
		vibRateHz: 5.65, vibDelaySec: 0.195, vibMaxCents: 22.0, vibTremDepth: 0.085,
		chiffDecayS: 0.020, chiffGain: 0.44, chiffFreqHz: 1850, chiffBWHz: 950,
		breathGain: 0.12, breathFreqHz: 2450, breathBWHz: 1400,
		directMix: 0.12, formantMix: 0.96,
		// Authentic double-reed nasal formant pair at ~1.1 kHz and ~2.7 kHz.
		formFreq:   [4]float64{520, 1100, 2700, 4250},
		formBW:     [4]float64{195, 195, 310, 560},
		formGain:   [4]float64{0.26, 1.48, 1.12, 0.30},
		formBright: [4]float64{0.0, 0.18, 0.72, 0.85},
		satDrive: 0.35, satAsym: 0.04,
		outLPBaseHz: 9800, outTrim: 0.535,
	},
	WindAltoSax: {
		attackSec: 0.032, releaseSec: 0.100,
		vibRateHz: 5.30, vibDelaySec: 0.210, vibMaxCents: 24.0, vibTremDepth: 0.090,
		chiffDecayS: 0.024, chiffGain: 0.28, chiffFreqHz: 1400, chiffBWHz: 820,
		breathGain: 0.17, breathFreqHz: 1180, breathBWHz: 860,
		directMix: 0.40, formantMix: 0.68,
		formFreq:   [4]float64{520, 960, 2150, 3400},
		formBW:     [4]float64{210, 300, 480, 780},
		formGain:   [4]float64{1.08, 0.90, 0.40, 0.14},
		formBright: [4]float64{0.0, 0.45, 0.85, 0.80},
		satDrive: 0.68, satAsym: 0.075,
		outLPBaseHz: 6000, outTrim: 0.320,
	},
	WindTenorSax: {
		attackSec: 0.038, releaseSec: 0.115,
		vibRateHz: 4.95, vibDelaySec: 0.225, vibMaxCents: 22.0, vibTremDepth: 0.085,
		chiffDecayS: 0.028, chiffGain: 0.30, chiffFreqHz: 1100, chiffBWHz: 740,
		breathGain: 0.20, breathFreqHz: 940, breathBWHz: 760,
		directMix: 0.40, formantMix: 0.68,
		formFreq:   [4]float64{340, 740, 1650, 2750},
		formBW:     [4]float64{165, 250, 400, 680},
		formGain:   [4]float64{1.14, 0.92, 0.38, 0.12},
		formBright: [4]float64{0.0, 0.42, 0.82, 0.78},
		satDrive: 0.74, satAsym: 0.085,
		outLPBaseHz: 5200, outTrim: 0.305,
	},
}

// Voice stereo seating offsets: solo voice 0 stays centered; polyphonic voices fan subtly.
var windVoicePan = [WindMaxVoices]float64{0.0, +0.26, -0.26, +0.42}

type windVoice struct {
	active       bool
	held         bool
	note         int
	age          uint64
	order        uint64
	currentMidi  float64
	targetMidi   float64
	velNorm      float64
	velAmp       float64
	accent       bool
	env          float64
	chiffEnv     float64
	scoopCents   float64
	phase        float64
	vibPhase     float64
	vibTime      float64
	driftPhase   float64
	driftTarget  float64
	driftVal     float64
	tickRem      int
	maxHarm      int
	harmGain     [windMaxHarmonics + 1]float64
	harmStep     [windMaxHarmonics + 1]float64
	formants     [windFormantCount]formantBandpass
	fGain        [windFormantCount]float64
	chiffBP      formantBandpass
	breathBP     formantBandpass
	haloBP       formantBandpass
	asymDCIn     float64
	asymDCOut    float64
	panL, panR   float64
	panTargetL   float64
	panTargetR   float64
	lastL, lastR float64
	rng          uint32
}

// Wind is Cicada's native studio solo woodwind physical-modeling synthesizer.
type Wind struct {
	sampleRate     float64
	seed           uint32
	params         WindParams
	pressureTarget float64
	pressureSmooth float64
	breathSmooth   float64
	vibratoSmooth  float64
	brightSmooth   float64
	spreadSmooth   float64
	paramAlpha     float64
	pressAlpha     float64
	glideAlpha     float64
	attackAlpha    float64
	releaseAlpha   float64
	chiffDecay     float64
	scoopDecay     float64
	asymDCR        float64
	outLPAlpha     float64
	outLP1L        float64
	outLP1R        float64
	// Subtle stereo studio mic-pair room width (keeps low end mono-coherent).
	sideHPAlpha   float64
	sideHPPrev    float64
	sideHPOut     float64
	roomBuf       [windRoomMaxDelay]float64
	roomIdx       int
	roomDelaySamp int
	tailL, tailR  float64
	tailDecay     float64
	tailFrames    int
	stealFrames   int
	dc            dcBlocker15
	voices        [WindMaxVoices]windVoice
	noteSeq       uint64
	frames        uint64
	rng           uint32
}

// NewWind constructs a deterministic native studio solo woodwind synthesizer.
func NewWind(sampleRate int, seed uint32, p WindParams) (*Wind, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("woodwind sample rate is out of range")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	prepareTables()
	fs := float64(sampleRate)
	delaySamp := int(0.00075 * fs)
	if delaySamp < 8 {
		delaySamp = 8
	} else if delaySamp >= windRoomMaxDelay-1 {
		delaySamp = windRoomMaxDelay - 2
	}
	w := &Wind{
		sampleRate:    fs,
		seed:          seed,
		params:        p,
		paramAlpha:    timeConstAlpha64(0.012, fs),
		pressAlpha:    timeConstAlpha64(0.016, fs),
		scoopDecay:    detmath.Exp(-1.0 / (0.018 * fs)),
		asymDCR:       detmath.Exp(-2 * math.Pi * 25.0 / fs),
		sideHPAlpha:   detmath.Exp(-2 * math.Pi * 320.0 / fs),
		roomDelaySamp: delaySamp,
		stealFrames:   max(32, int(0.006*fs)),
		tailDecay:     detmath.Exp(-5.5 / max(32.0, 0.006*fs)),
		dc:            newDCBlocker15(fs),
	}
	w.Reset()
	w.applyDerivedParams()
	return w, nil
}

// SetParams validates and smoothly updates the woodwind parameters.
func (w *Wind) SetParams(p WindParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	modelChanged := p.Model != w.params.Model
	w.params = p
	w.applyDerivedParams()
	for i := range w.voices {
		v := &w.voices[i]
		if v.active {
			w.configureVoicePan(v, i, false)
			if modelChanged {
				w.initVoiceFilters(v)
			}
			v.tickRem = 0
		}
	}
	return nil
}

func (w *Wind) applyDerivedParams() {
	fs := w.sampleRate
	prof := &windProfiles[w.params.Model]
	w.attackAlpha = timeConstAlpha64(prof.attackSec*0.45, fs)
	w.releaseAlpha = timeConstAlpha64(prof.releaseSec*0.35, fs)
	w.chiffDecay = detmath.Exp(-1.0 / (prof.chiffDecayS * fs))
	if w.params.GlideMs <= 0.1 {
		w.glideAlpha = 1.0
	} else {
		// Smooth exponential pitch glide reaching ~98% in GlideMs.
		w.glideAlpha = timeConstAlpha64(w.params.GlideMs*0.001*0.25, fs)
	}
	w.updateOutLPAlpha()
}

func (w *Wind) updateOutLPAlpha() {
	prof := &windProfiles[w.params.Model]
	dynLPCut := prof.outLPBaseHz * detmath.Exp2(float64(0.80*(w.brightSmooth-0.5))+float64(0.65*(w.pressureSmooth-0.5)))
	dynLPCut = clampRange(dynLPCut, 1800.0, 0.42*w.sampleRate)
	w.outLPAlpha = onePoleAlpha64(dynLPCut, w.sampleRate)
}

// Reset clears all active voices, filters, room buffer, and RNG state deterministically.
func (w *Wind) Reset() {
	s := w.seed
	if s == 0 {
		s = 0x85ebca6b
	}
	w.rng = s
	w.pressureTarget = defaultPressure
	w.pressureSmooth = defaultPressure
	w.breathSmooth = w.params.Breath
	w.vibratoSmooth = w.params.Vibrato
	w.brightSmooth = w.params.Brightness
	w.spreadSmooth = w.params.Spread
	w.outLP1L, w.outLP1R = 0, 0
	w.sideHPPrev, w.sideHPOut = 0, 0
	clear(w.roomBuf[:])
	w.roomIdx = 0
	w.tailL, w.tailR = 0, 0
	w.tailFrames = 0
	w.noteSeq = 0
	w.frames = 0
	w.updateOutLPAlpha()
	w.dc.reset()
	for i := range w.voices {
		w.voices[i] = windVoice{}
	}
}

// SetPressure sets expressive blowing pressure in [0, 1] (modulates both
// amplitude and spectral brilliance).
func (w *Wind) SetPressure(p float64) {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return
	}
	w.pressureTarget = clamp01(p)
}

// AllNotesOff releases all held woodwind voices smoothly.
func (w *Wind) AllNotesOff() {
	for i := range w.voices {
		w.voices[i].held = false
	}
}

// NoteOff releases held woodwind voices matching midiNote, or all voices when midiNote < 0.
func (w *Wind) NoteOff(midiNote int) {
	if midiNote < 0 {
		w.AllNotesOff()
		return
	}
	for i := range w.voices {
		if w.voices[i].active && w.voices[i].note == midiNote {
			w.voices[i].held = false
		}
	}
}

// NoteOn triggers or legato-glides a woodwind voice.
func (w *Wind) NoteOn(midiNote int, vel uint8, slide, accent bool) {
	if vel == 0 {
		w.NoteOff(midiNote)
		return
	}
	if midiNote < 0 {
		midiNote = 0
	} else if midiNote > 127 {
		midiNote = 127
	}
	if vel > 127 {
		vel = 127
	}
	velNorm := float64(vel) / 127.0
	w.noteSeq++

	// Smooth legato pitch glide on slide when a voice is already sounding.
	if slide {
		bestIdx := -1
		var bestOrder uint64
		for i := range w.voices {
			v := &w.voices[i]
			if v.active && v.held && v.order >= bestOrder {
				bestOrder = v.order
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			for i := range w.voices {
				v := &w.voices[i]
				if v.active && v.order >= bestOrder {
					bestOrder = v.order
					bestIdx = i
				}
			}
		}
		if bestIdx >= 0 {
			v := &w.voices[bestIdx]
			v.note = midiNote
			v.targetMidi = float64(midiNote)
			v.velNorm = velNorm
			v.accent = accent
			v.velAmp = windVelAmp(velNorm, accent)
			v.held = true
			v.order = w.noteSeq
			// Subtle finger-transition breath articulation without hard attack click.
			v.chiffEnv = max(v.chiffEnv, 0.14*velNorm)
			v.tickRem = 0
			return
		}
	}

	// Slot allocation: retrigger same note, else free slot, else steal oldest released/active.
	idx := -1
	for i := range w.voices {
		if w.voices[i].active && w.voices[i].note == midiNote {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i := range w.voices {
			if !w.voices[i].active {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		idx = 0
		for i := 1; i < WindMaxVoices; i++ {
			cand, best := &w.voices[i], &w.voices[idx]
			if (!cand.held && best.held) || (cand.held == best.held && cand.age > best.age) {
				idx = i
			}
		}
	}

	v := &w.voices[idx]
	retrigger := v.active && v.note == midiNote
	if v.active && !retrigger {
		w.tailL += v.lastL
		w.tailR += v.lastR
		w.tailFrames = w.stealFrames
		*v = windVoice{}
	}

	v.active = true
	v.held = true
	v.note = midiNote
	v.age = 0
	v.order = w.noteSeq
	v.targetMidi = float64(midiNote)
	v.velNorm = velNorm
	v.accent = accent
	v.velAmp = windVelAmp(velNorm, accent)

	if !retrigger {
		v.currentMidi = float64(midiNote)
		v.env = 0
		v.phase = 0
		v.vibTime = 0
		v.asymDCIn, v.asymDCOut = 0, 0
		s := w.rng ^ uint32(midiNote*1315423911) ^ uint32((idx+1)*2654435761) ^ uint32(w.noteSeq*2246822519)
		if s == 0 {
			s = 0x27d4eb2d ^ uint32(idx+1)
		}
		v.rng = s
		_ = xorshiftNoise(&w.rng)
		v.vibPhase = 0.5 + float64(0.5*xorshiftNoise(&v.rng))
		v.driftPhase = 0.5 + float64(0.5*xorshiftNoise(&v.rng))
		v.driftVal = 0
		v.driftTarget = xorshiftNoise(&v.rng)
		w.initVoiceFilters(v)
	}

	// Embouchure / reed onset transient.
	v.chiffEnv = 0.35 + float64(0.65*velNorm)
	if accent {
		v.chiffEnv = v.chiffEnv * 1.38
	}
	// Subtle brief pitch scoop on fresh flute/sax onset (decays in ~18 ms so sustained pitch is exact).
	switch w.params.Model {
	case WindFlute:
		v.scoopCents = -10.0 * (0.4 + float64(0.6*velNorm))
	case WindAltoSax, WindTenorSax:
		v.scoopCents = -7.0 * (0.4 + float64(0.6*velNorm))
	default:
		v.scoopCents = 0
	}

	w.configureVoicePan(v, idx, !retrigger)
	v.tickRem = 0
	w.updateVoiceHarmonics(v, true)
}

func windVelAmp(velNorm float64, accent bool) float64 {
	a := 0.32 + float64(0.72*detmath.Pow(velNorm, 1.10))
	if accent {
		a = float64(a * 1.15)
	}
	return a
}

func (w *Wind) configureVoicePan(v *windVoice, idx int, snap bool) {
	pan := float64(windVoicePan[idx] * w.params.Spread * 0.85)
	if pan == 0 {
		const invSqrt2 = 0.7071067811865476
		v.panTargetL = invSqrt2
		v.panTargetR = invSqrt2
	} else {
		angle := (pan + 1.0) * (math.Pi * 0.25)
		v.panTargetL = detmath.Cos(angle)
		v.panTargetR = detmath.Sin(angle)
	}
	if snap {
		v.panL = v.panTargetL
		v.panR = v.panTargetR
	}
}

func (w *Wind) initVoiceFilters(v *windVoice) {
	prof := &windProfiles[w.params.Model]
	for f := 0; f < windFormantCount; f++ {
		v.formants[f].reset()
		v.formants[f].set(prof.formFreq[f], prof.formBW[f], w.sampleRate)
	}
	v.chiffBP.reset()
	v.chiffBP.set(prof.chiffFreqHz, prof.chiffBWHz, w.sampleRate)
	v.breathBP.reset()
	v.breathBP.set(prof.breathFreqHz, prof.breathBWHz, w.sampleRate)
	v.haloBP.reset()
	v.haloBP.set(880.0, 260.0, w.sampleRate)
}

func (w *Wind) updateVoiceHarmonics(v *windVoice, snap bool) {
	prof := &windProfiles[w.params.Model]
	fs := w.sampleRate
	freq := 440.0 * fastmath.Exp2((v.currentMidi-69.0)/12.0)
	if freq < 20.0 {
		freq = 20.0
	} else if freq > 0.40*fs {
		freq = 0.40 * fs
	}

	// Combined blowing effort driven by velocity, pressure, accent, and Brightness.
	effort := clamp01(float64(0.32*v.velNorm) + float64(0.76*w.pressureSmooth) - 0.08)
	if v.accent {
		effort = clamp01(effort + 0.12)
	}
	brightEff := clamp01(float64(0.55*effort) + float64(0.55*w.brightSmooth) - 0.08)

	// Strictly bandlimited upper harmonic bound.
	maxK := int(0.42 * fs / freq)
	if maxK > windMaxHarmonics {
		maxK = windMaxHarmonics
	}
	if maxK < 1 {
		maxK = 1
	}
	v.maxHarm = maxK

	var target [windMaxHarmonics + 1]float64
	nyqFadeStart := float64(0.35 * fs)
	nyqFadeSpan := float64(0.07 * fs)

	for k := 1; k <= maxK; k++ {
		kf := float64(k)
		hkHz := float64(freq * kf)
		nyqW := 1.0
		if hkHz > nyqFadeStart {
			u := (hkHz - nyqFadeStart) / nyqFadeSpan
			if u >= 1.0 {
				nyqW = 0.0
			} else {
				nyqW = float64(0.5 * (1.0 + detmath.Cos(math.Pi*u)))
			}
		}

		var a float64
		switch w.params.Model {
		case WindFlute:
			// Pure warm fundamental + gentle 2nd/3rd harmonics blooming with pressure/brightness.
			switch k {
			case 1:
				a = 1.00
			case 2:
				a = 0.09 + float64(0.28*brightEff)
			case 3:
				a = 0.025 + float64(0.12*brightEff*brightEff)
			case 4:
				a = 0.008 + float64(0.048*brightEff*brightEff)
			default:
				a = float64(0.032*brightEff*brightEff) / detmath.Pow(kf/4.0, 2.6)
			}

		case WindClarinet:
			// Cylindrical stopped pipe: dominant odd harmonics (1,3,5,7...), suppressed even
			// harmonics in chalumeau/mid register opening naturally in upper clarion register.
			regOpen := clamp01((v.currentMidi - 61.0) / 22.0)
			evenFactor := 0.06 + float64(0.38*regOpen)
			kCut := 3.2 + float64(5.6*brightEff)
			rolloff := 1.0 / (1.0 + detmath.Pow(kf/kCut, 2.25))
			if k == 1 {
				a = 1.00
			} else {
				env := (1.0 / (0.58 + float64(0.42*detmath.Pow(kf, 1.05)))) * rolloff
				if k%2 == 0 {
					a = env * evenFactor
				} else {
					a = env
				}
			}

		case WindOboe:
			// Rich conical double-reed overtone series (shaped by ~1.1 & ~2.7 kHz formants).
			kCut := 2.8 + float64(6.2*brightEff)
			if k == 1 {
				a = 0.62
			} else {
				a = 0.96 / (1.0 + detmath.Pow((kf-1.0)/kCut, 1.32))
			}

		case WindAltoSax, WindTenorSax:
			// Conical single reed: velvety subtone (fundamental+2nd) at low effort,
			// blooming into warm horn-body upper harmonics at high pressure/velocity
			// without harsh nasal upper-mid edge.
			kCut := 1.4 + float64(5.2*brightEff)
			edge := float64(brightEff * brightEff)
			switch k {
			case 1:
				a = 1.00
			case 2:
				a = 0.34 + float64(0.50*brightEff)
			case 3:
				a = 0.08 + float64(0.56*brightEff)
			default:
				a = (0.012 + float64(0.56*edge)) / (1.0 + detmath.Pow((kf-2.0)/kCut, 1.92))
			}
		}

		// Alternating signs keep waveform crest factor low and natural.
		if k%2 == 0 {
			a = -a
		}
		target[k] = a * nyqW
	}

	// Keep peak crest factor well inside linear headroom at extreme ff+bright settings.
	sumAbs := 0.0
	for k := 1; k <= maxK; k++ {
		sumAbs += math.Abs(target[k])
	}
	if sumAbs > 3.2 {
		scale := 3.2 / sumAbs
		for k := 1; k <= maxK; k++ {
			target[k] = target[k] * scale
		}
	}

	// Update formant gains & pitch-tracked flute/chiff resonators.
	for f := 0; f < windFormantCount; f++ {
		v.fGain[f] = prof.formGain[f] * (1.0 + float64(prof.formBright[f]*(brightEff-0.5)))
	}
	if w.params.Model == WindFlute {
		// Flute air-jet halo tracks the pipe fundamental + octave.
		haloHz := clampRange(freq*1.95, 420.0, 0.36*fs)
		v.haloBP.set(haloHz, max(160.0, haloHz*0.35), fs)
		chiffHz := clampRange(freq*2.35, 1200.0, 4200.0)
		v.chiffBP.set(chiffHz, max(450.0, chiffHz*0.48), fs)
	}

	invTick := 1.0 / float64(windControlInterval)
	for k := 1; k <= windMaxHarmonics; k++ {
		if snap {
			v.harmGain[k] = target[k]
			v.harmStep[k] = 0
		} else {
			v.harmStep[k] = (target[k] - v.harmGain[k]) * invTick
		}
	}
}

// NextStereo renders one stereo audio frame of the solo woodwind synthesizer.
func (w *Wind) NextStereo() (float32, float32) {
	w.pressureSmooth += float64(w.pressAlpha * (w.pressureTarget - w.pressureSmooth))
	w.breathSmooth += float64(w.paramAlpha * (w.params.Breath - w.breathSmooth))
	w.vibratoSmooth += float64(w.paramAlpha * (w.params.Vibrato - w.vibratoSmooth))
	w.brightSmooth += float64(w.paramAlpha * (w.params.Brightness - w.brightSmooth))
	w.spreadSmooth += float64(w.paramAlpha * (w.params.Spread - w.spreadSmooth))
	if w.frames&(windControlInterval-1) == 0 {
		w.updateOutLPAlpha()
	}

	prof := &windProfiles[w.params.Model]
	fs := w.sampleRate
	invFS := 1.0 / fs
	isSax := w.params.Model == WindAltoSax || w.params.Model == WindTenorSax
	isFlute := w.params.Model == WindFlute

	// Expressive pressure scales amplitude cleanly (~-7 dB to +4 dB across 0..1).
	pressAmp := 0.42 + float64(1.12*w.pressureSmooth)
	vibDepthCents := prof.vibMaxCents * w.vibratoSmooth
	vibTremScale := prof.vibTremDepth * w.vibratoSmooth
	lpAlpha := w.outLPAlpha

	var sumL, sumR float64
	for i := range w.voices {
		v := &w.voices[i]
		if !v.active {
			continue
		}
		v.panL += float64(w.paramAlpha * (v.panTargetL - v.panL))
		v.panR += float64(w.paramAlpha * (v.panTargetR - v.panR))

		// Smooth log-pitch legato glide.
		if v.currentMidi != v.targetMidi {
			diff := v.targetMidi - v.currentMidi
			if w.glideAlpha >= 0.9999 || math.Abs(diff) < 1e-4 {
				v.currentMidi = v.targetMidi
			} else {
				v.currentMidi += float64(w.glideAlpha * diff)
			}
		}

		// Attack / release breath envelope.
		if v.held {
			att := w.attackAlpha
			if v.accent {
				att = min(1.0, att*1.55)
			}
			v.env += float64(att * (1.0 - v.env))
		} else {
			v.env += float64(w.releaseAlpha * (0.0 - v.env))
		}
		v.chiffEnv = v.chiffEnv * w.chiffDecay
		v.scoopCents = v.scoopCents * w.scoopDecay
		if math.Abs(v.scoopCents) < 1e-4 {
			v.scoopCents = 0
		}
		v.vibTime += invFS
		v.age++

		if !v.held && v.env < 1e-5 {
			v.active = false
			v.env = 0
			v.lastL, v.lastR = 0, 0
			continue
		}

		if v.tickRem <= 0 {
			w.updateVoiceHarmonics(v, false)
			v.tickRem = windControlInterval
		}
		v.tickRem--

		// Natural delayed singing vibrato.
		vibEnv := 0.0
		if v.vibTime > prof.vibDelaySec {
			t := (v.vibTime - prof.vibDelaySec) / 0.28
			if t >= 1.0 {
				vibEnv = 1.0
			} else {
				vibEnv = float64(t*t) * (3.0 - float64(2.0*t))
			}
		}
		v.vibPhase += float64(prof.vibRateHz * invFS)
		if v.vibPhase >= 1.0 {
			v.vibPhase -= 1.0
		}
		vibSin := sinLookup(v.vibPhase)

		// Subtle organic breath pitch micro-drift (~+-1.0 cents).
		v.driftPhase += float64(0.35 * invFS)
		if v.driftPhase >= 1.0 {
			v.driftPhase -= 1.0
			v.driftTarget = xorshiftNoise(&v.rng)
		}
		v.driftVal += float64(0.0005 * (v.driftTarget - v.driftVal))

		cents := float64(vibDepthCents*vibEnv*vibSin) + v.scoopCents + float64(1.0*v.driftVal)
		midiEff := v.currentMidi + float64(cents*(1.0/100.0))
		freq := 440.0 * fastmath.Exp2((midiEff-69.0)/12.0)
		if freq > 0.42*fs {
			freq = 0.42 * fs
		}

		v.phase += float64(freq * invFS)
		if v.phase >= 1.0 {
			v.phase -= 1.0
		}

		// Bandlimited harmonic synthesis with smooth per-sample amplitude ramping.
		// Separate low harmonics (strictly <= 0.045*fs so gentle reed saturation stays
		// completely alias-free) from upper harmonics (purely bandlimited).
		lowTone, hiTone := 0.0, 0.0
		lowCutHz := float64(0.045 * fs)
		for k := 1; k <= v.maxHarm; k++ {
			v.harmGain[k] += v.harmStep[k]
			g := v.harmGain[k]
			if g == 0 {
				continue
			}
			p := float64(v.phase * float64(k))
			p -= float64(int(p))
			s := float64(g * sinLookup(p))
			if k <= 3 && float64(freq*float64(k)) <= lowCutHz {
				lowTone += s
			} else {
				hiTone += s
			}
		}

		// Gentle alias-free reed warmth in low/mid registers; upper registers rely
		// cleanly on the strictly bandlimited harmonic spectrum for brilliance.
		effort := clamp01(float64(0.35*v.velNorm) + float64(0.75*w.pressureSmooth) - 0.10)
		tone := lowTone + hiTone
		if prof.satDrive > 0 && lowTone != 0 {
			satTaper := clamp01((lowCutHz - freq) / float64(0.025*fs))
			if satTaper > 0 {
				drive := 1.0 + float64(0.45*prof.satDrive*satTaper*effort*(0.45+float64(0.75*w.brightSmooth)))
				bias := float64(0.65 * prof.satAsym * satTaper * effort)
				inSat := float64(0.55 * lowTone)
				shaped := float64((fastmath.Tanh(float64(inSat*drive)+bias) / drive) * (1.0 / 0.55))
				// Remove tiny bias DC immediately.
				dcFree := (shaped - v.asymDCIn) + float64(w.asymDCR*v.asymDCOut)
				v.asymDCIn = shaped
				v.asymDCOut = dcFree
				tone = dcFree + hiTone
			} else {
				v.asymDCIn = float64(v.asymDCIn * w.asymDCR)
				v.asymDCOut = float64(v.asymDCOut * w.asymDCR)
			}
		}

		// Bore & bell parallel peak-normalized formant bank.
		var formOut float64
		for f := 0; f < windFormantCount; f++ {
			y := v.formants[f].next(tone)
			formOut += float64(v.fGain[f] * y)
		}
		voiced := float64(prof.directMix*tone) + float64(prof.formantMix*formOut)

		// Embouchure attack chiff + continuous breath halo / sax velvety subtone.
		nRaw := xorshiftNoise(&v.rng)
		chiff := float64(v.chiffBP.next(nRaw) * v.chiffEnv * prof.chiffGain * (0.35 + float64(0.95*w.breathSmooth)))
		breathLevel := prof.breathGain * w.breathSmooth
		if isSax {
			// Velvety subtone breath rises at soft velocity/pressure and recedes cleanly at ff.
			breathLevel = breathLevel * (0.65 + float64(1.15*(1.0-effort)))
		}
		breath := float64(v.breathBP.next(nRaw) * breathLevel)
		if isFlute {
			breath += float64(float64(0.55*breathLevel) * v.haloBP.next(nRaw))
		}

		// Diaphragm vibrato tremolo + velocity & pressure dynamics.
		vibTrem := 1.0 + float64(vibTremScale*vibEnv*vibSin)
		sig := (float64(voiced*v.env) + float64(breath*v.env) + chiff) * v.velAmp * pressAmp * vibTrem * prof.outTrim

		vl := float64(sig * v.panL)
		vr := float64(sig * v.panR)
		v.lastL = vl
		v.lastR = vr
		sumL += vl
		sumR += vr
	}

	// Click-free voice-steal decay tail.
	if w.tailFrames > 0 {
		sumL += w.tailL
		sumR += w.tailR
		w.tailL = w.tailL * w.tailDecay
		w.tailR = w.tailR * w.tailDecay
		w.tailFrames--
	}

	// Subtle studio mic-pair stereo air width (zero effect when Spread == 0, sub-320 Hz stays mono).
	// Smoothly crossfades via spreadSmooth so live transitions to/from Spread=0 never click.
	if w.spreadSmooth > 1e-6 || w.params.Spread > 0 {
		mid := float64(0.5 * (sumL + sumR))
		hp := (mid - w.sideHPPrev) + float64(w.sideHPAlpha*w.sideHPOut)
		w.sideHPPrev = mid
		w.sideHPOut = hp
		readIdx := (w.roomIdx - w.roomDelaySamp) & windRoomDelayMask
		delayed := w.roomBuf[readIdx]
		const apG = 0.42
		apIn := hp - float64(apG*delayed)
		apOut := delayed + float64(apG*apIn)
		w.roomBuf[w.roomIdx] = apIn
		w.roomIdx = (w.roomIdx + 1) & windRoomDelayMask
		sideAmt := float64(0.24 * w.spreadSmooth)
		sumL += float64(sideAmt * apOut)
		sumR -= float64(sideAmt * apOut)
	}

	// Dynamic tone polish lowpass, soft headroom limiter, and 15 Hz DC blocker.
	w.outLP1L += float64(lpAlpha * (sumL - w.outLP1L))
	w.outLP1R += float64(lpAlpha * (sumR - w.outLP1R))
	limL := softCeiling(w.outLP1L)
	limR := softCeiling(w.outLP1R)
	dcL, dcR := w.dc.process(limL, limR)

	w.frames++
	if w.frames%subnormal.SweepFrames == 0 {
		w.flushSubnormals()
	}
	return subnormal.Flush(float32(dcL)), subnormal.Flush(float32(dcR))
}

func (w *Wind) flushSubnormals() {
	w.pressureSmooth = subnormal.Flush64(w.pressureSmooth)
	w.breathSmooth = subnormal.Flush64(w.breathSmooth)
	w.vibratoSmooth = subnormal.Flush64(w.vibratoSmooth)
	w.brightSmooth = subnormal.Flush64(w.brightSmooth)
	w.spreadSmooth = subnormal.Flush64(w.spreadSmooth)
	w.outLP1L = subnormal.Flush64(w.outLP1L)
	w.outLP1R = subnormal.Flush64(w.outLP1R)
	w.sideHPPrev = subnormal.Flush64(w.sideHPPrev)
	w.sideHPOut = subnormal.Flush64(w.sideHPOut)
	w.tailL = subnormal.Flush64(w.tailL)
	w.tailR = subnormal.Flush64(w.tailR)
	w.dc.flush()
	for i := range w.roomBuf {
		w.roomBuf[i] = subnormal.Flush64(w.roomBuf[i])
	}
	for i := range w.voices {
		v := &w.voices[i]
		if !v.active {
			continue
		}
		v.env = subnormal.Flush64(v.env)
		v.chiffEnv = subnormal.Flush64(v.chiffEnv)
		v.panL = subnormal.Flush64(v.panL)
		v.panR = subnormal.Flush64(v.panR)
		v.asymDCIn = subnormal.Flush64(v.asymDCIn)
		v.asymDCOut = subnormal.Flush64(v.asymDCOut)
		v.chiffBP.flush()
		v.breathBP.flush()
		v.haloBP.flush()
		for f := 0; f < windFormantCount; f++ {
			v.formants[f].flush()
		}
	}
}
