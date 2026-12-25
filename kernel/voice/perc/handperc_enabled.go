//go:build !tinygo

package perc

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const (
	handLaneCount = 11
	handMaxModes  = 6

	// Studio wood room early reflections & 4-line Hadamard FDN buffer sizes.
	// Sized cleanly to handle sample rates up to 192 kHz with zero heap allocs.
	handEarlyMax  = 6144
	handEarlyTaps = 8
	handFDNMax    = 8192
)

// HandKit selects the acoustic hand percussion kit profile.
type HandKit uint8

const (
	HandStudio HandKit = iota
	HandLatin
	HandAcoustic
	HandCinematic
	HandKitCount
)

// HandKitNames lists valid hand percussion kit names in enum order.
var HandKitNames = [HandKitCount]string{
	"studio",
	"latin",
	"acoustic",
	"cinematic",
}

// ParseHandKit parses a hand percussion kit name.
func ParseHandKit(name string) (HandKit, bool) {
	for i, candidate := range HandKitNames {
		if candidate == name {
			return HandKit(i), true
		}
	}
	return 0, false
}

// String returns the canonical hand percussion kit name.
func (k HandKit) String() string {
	if k < HandKitCount {
		return HandKitNames[k]
	}
	return "unknown"
}

// HandParams configures the native studio acoustic hand percussion kit.
type HandParams struct {
	Kit       HandKit `json:",omitempty"`
	Room      float64 `json:",omitempty"` // 0..1 studio wood room early reflections + short FDN
	Tightness float64 `json:",omitempty"` // 0..1 decay tightness
	Tone      float64 `json:",omitempty"` // 0..1 high-shelf brightness
	Width     float64 `json:",omitempty"` // 0..1 stereo placement & room spread
}

// DefaultHandParams returns the default studio acoustic hand percussion parameters.
func DefaultHandParams() HandParams {
	return HandParams{
		Kit:       HandStudio,
		Room:      0.35,
		Tightness: 0.5,
		Tone:      0.5,
		Width:     0.75,
	}
}

// Validate checks finiteness and range bounds for all hand percussion controls.
func (p HandParams) Validate() error {
	if p.Kit >= HandKitCount {
		return validationError("handperc kit is invalid")
	}
	for _, x := range [...]float64{p.Room, p.Tightness, p.Tone, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("handperc parameter must be finite and between 0 and 1")
		}
	}
	return nil
}

// Studio stereo stage placement per lane (0..10 matching kernel/voice/drum.Lane:
// bd, sd, ch, oh, cp, rs, lt, mt, ht, cb, cy).
var handLanePan = [handLaneCount]float64{
	0:  0.00,  // bd: Cajon Bass / Surdo / Bodhran / Low Frame Drum
	1:  -0.06, // sd: Cajon Snare / Timbale Rim / Djembe Slap / Anvil-Wood
	2:  -0.42, // ch: 16th-note Acoustic Shaker (forward/back alternating)
	3:  -0.36, // oh: Cabasa / Expressive Shaker Swell
	4:  0.34,  // cp: Brass-Jingle Tambourine
	5:  0.20,  // rs: Hardwood Clave / Woodblock
	6:  0.46,  // lt: Low Conga Open Tone
	7:  0.14,  // mt: Mid Conga / Djembe Open Tone
	8:  -0.24, // ht: High Bongo Finger Pop
	9:  0.38,  // cb: Latin Cowbell / Agogo Bell
	10: -0.50, // cy: Finger Cymbal / Mark-Tree Wind Chime
}

// Studio wood room send per lane (bass stays tight; shakers, tambourine, congas, chimes bloom).
var handRoomSend = [handLaneCount]float64{
	0:  0.26,
	1:  0.72,
	2:  0.54,
	3:  0.64,
	4:  0.82,
	5:  0.76,
	6:  0.74,
	7:  0.74,
	8:  0.70,
	9:  0.68,
	10: 0.90,
}

// Per-lane calibrated gain trims for balanced acoustic groove headroom.
var handLaneTrim = [handLaneCount]float64{
	0:  0.66, // bd
	1:  0.64, // sd
	2:  0.62, // ch
	3:  0.52, // oh
	4:  0.64, // cp
	5:  0.62, // rs
	6:  0.62, // lt
	7:  0.60, // mt
	8:  0.62, // ht
	9:  0.58, // cb
	10: 0.44, // cy
}

// Early reflection tap delays (ms) and gains for the studio wood room.
var handEarlyMs = [handEarlyTaps]float64{
	4.7, 7.3, 10.9, 13.8, 17.2, 20.6, 23.4, 26.8,
}

var handEarlyGain = [handEarlyTaps]float64{
	0.34, 0.29, 0.25, 0.22, 0.19, 0.16, 0.13, 0.11,
}

// Prime-like FDN delay lengths in ms for short woody studio room ambience.
var handFDNMs = [4]float64{18.7, 24.3, 30.9, 38.3}

type handKitSpec struct {
	bdHz       float64
	bdDrop     float64
	bdDecay    float64
	sdHz       float64
	sdWireMix  float64
	sdMetalMix float64
	shakerHz   float64
	claveHz    float64
	ltHz       float64
	mtHz       float64
	htHz       float64
	cbHz       float64
	cbRatio    float64
	chimeTree  bool // true: staggered mark-tree chime cascade; false: finger cymbal zill
	roomSec    float64
	roomDampHz float64
	roomMixMax float64
	outTrim    float64
}

var handKitSpecs = [HandKitCount]handKitSpec{
	HandStudio: {
		// Birch Cajon Bass + Cajon Snare + Studio Shaker + Rosewood Clave + Oak Congas + Zill
		bdHz: 68, bdDrop: 0.56, bdDecay: 0.22,
		sdHz: 242, sdWireMix: 0.82, sdMetalMix: 0.0,
		shakerHz: 4600, claveHz: 2180,
		ltHz: 158, mtHz: 212, htHz: 345,
		cbHz: 560, cbRatio: 1.495,
		chimeTree: false,
		roomSec:   0.52, roomDampHz: 9200, roomMixMax: 0.56, outTrim: 1.00,
	},
	HandLatin: {
		// Deep Surdo + Timbale Rim + Bright Maraca + Son Clave + Tumba/Quinto/Macho + Campana + Mark-Tree
		bdHz: 58, bdDrop: 0.42, bdDecay: 0.36,
		sdHz: 330, sdWireMix: 0.14, sdMetalMix: 0.78,
		shakerHz: 5500, claveHz: 2480,
		ltHz: 168, mtHz: 234, htHz: 388,
		cbHz: 640, cbRatio: 1.508,
		chimeTree: true,
		roomSec:   0.46, roomDampHz: 10500, roomMixMax: 0.52, outTrim: 0.98,
	},
	HandAcoustic: {
		// Warm Bodhran + Djembe Slap + Organic Seed Shaker + Maple Woodblock + Djembe Tones + Agogo + Zill
		bdHz: 76, bdDrop: 0.58, bdDecay: 0.28,
		sdHz: 308, sdWireMix: 0.0, sdMetalMix: 0.0,
		shakerHz: 3500, claveHz: 1220,
		ltHz: 142, mtHz: 196, htHz: 318,
		cbHz: 510, cbRatio: 1.490,
		chimeTree: false,
		roomSec:   0.44, roomDampHz: 7800, roomMixMax: 0.50, outTrim: 1.02,
	},
	HandCinematic: {
		// Massive Low Frame Drum + Anvil-Wood Accent + Taut Shaker + Temple Block + Deep Frame Drums + Anvil Bell + Mark-Tree
		bdHz: 49, bdDrop: 0.65, bdDecay: 0.52,
		sdHz: 510, sdWireMix: 0.10, sdMetalMix: 0.92,
		shakerHz: 3900, claveHz: 820,
		ltHz: 112, mtHz: 162, htHz: 292,
		cbHz: 440, cbRatio: 1.580,
		chimeTree: true,
		roomSec:   0.78, roomDampHz: 8400, roomMixMax: 0.68, outTrim: 0.96,
	},
}

// 4-way organic micro-variation tables (pitch, decay, tone filter shift).
var microPitch4 = [4]float64{1.000, 1.012, 0.989, 1.006}
var microDecay4 = [4]float64{1.000, 0.955, 1.045, 0.978}
var microTone4 = [4]float64{1.000, 1.045, 0.958, 1.022}

type handMode struct {
	x, y      float64
	c, s, r   float64
	gain      float64
	delay     int // onset delay samples (used for mark-tree chime cascade)
	panOffset float64
	active    bool
}

type handStrike struct {
	active      bool
	lane        uint8
	age         int
	maxAge      int
	chokeLeft   int
	chokeFrames int
	vel         float64
	accentGain  float64
	rng         uint32

	// Resonant membrane / wood / bell modal bank.
	modes     [handMaxModes]handMode
	modeCount int
	bendEnv   float64
	bendDec   float64

	// Shaped noise / shaker / cabasa / cajon wire / slap bursts.
	noiseAmp   float64
	noiseDec   float64
	noiseRise  int
	noiseGain  float64
	grainPhase float64
	grainStep  float64
	grainDepth float64
	bp0, bp1   percBiquad
	bp2        percBiquad
	bpMix0     float64
	bpMix1     float64
	bpMix2     float64

	// Contact click / palm slap / stick transient.
	clickAmp   float64
	clickDec   float64
	clickHP    float64
	clickHPAlp float64
	clickLP    float64
	clickLPAlp float64
	clickGain  float64

	// Tambourine brass jingle cluster (bandlimited FM pairs + staggered zill rattles).
	jingleAmp   float64
	jingleDec   float64
	jinglePhase [6]float64
	jingleStep  [6]float64
	rattleTime  [4]int
	rattleGain  [4]float64
	hpState     float64
	hpAlpha     float64
	useJingles  bool

	// Saturation drive for crisp wooden slap / metallic cowbell bite.
	drive     float64
	attackLen int
}

// HandPerc is Cicada's native studio acoustic hand percussion kit engine,
// mapping directly onto Cicada's 11 standard drum lanes (0..10).
type HandPerc struct {
	sr     float64
	seed   uint32
	params HandParams
	spec   handKitSpec

	strikes    [handLaneCount]handStrike
	oldStrikes [handLaneCount]handStrike
	fadeLeft   [handLaneCount]int
	fadeFrames int
	hitCount   [handLaneCount]uint32
	hitSeq     uint64
	frames     uint64

	// Smoothed continuous parameters (~12 ms).
	ctrlAlpha   float64
	roomSmooth  float64
	tightSmooth float64
	toneSmooth  float64
	widthSmooth float64
	toneApplied float64
	ctrlTick    int

	// Studio wood room: sub-135 Hz input HPF, 8-tap early reflections, 4-line Hadamard FDN.
	roomHPPole float64
	roomHPInL  float64
	roomHPOutL float64
	roomHPInR  float64
	roomHPOutR float64

	earlyBufL [handEarlyMax]float64
	earlyBufR [handEarlyMax]float64
	earlyTaps [handEarlyTaps]int
	earlyPos  int

	fdnBuf   [4][handFDNMax]float64
	fdnLen   [4]int
	fdnPos   [4]int
	fdnLP    [4]float64
	fdnGain  [4]float64
	fdnDampA float64

	// Output tone high-shelf, headroom limiter, and 15 Hz DC blocker.
	toneL, toneR percBiquad
	outNorm      float64
	dcPole       float64
	dcInL, dcInR float64
	dcOutL       float64
	dcOutR       float64
}

// NewHandPerc constructs a deterministic studio acoustic hand percussion engine.
func NewHandPerc(sampleRate int, seed uint32, p HandParams) (*HandPerc, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("handperc sample rate must be between 8000 and 192000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	h := &HandPerc{
		sr:     float64(sampleRate),
		seed:   seed,
		params: p,
	}
	h.initFixed()
	h.Reset()
	return h, nil
}

func (h *HandPerc) initFixed() {
	h.ctrlAlpha = onePoleAlpha64(13.5, h.sr) // ~12 ms
	h.fadeFrames = max(32, int(float64(0.005*h.sr)))
	h.roomHPPole = detmath.Exp(-twoPi64 * 135.0 / h.sr)
	for i := range handEarlyTaps {
		d := int(float64(handEarlyMs[i]*0.001) * h.sr)
		if d < 1 {
			d = 1
		} else if d >= handEarlyMax-1 {
			d = handEarlyMax - 2
		}
		h.earlyTaps[i] = d
	}
	for i := range 4 {
		l := int(float64(handFDNMs[i]*0.001) * h.sr)
		if l < 32 {
			l = 32
		} else if l >= handFDNMax {
			l = handFDNMax - 1
		}
		h.fdnLen[i] = l
	}
	h.outNorm = 0.92
	h.dcPole = detmath.Exp(-twoPi64 * 15.0 / h.sr)
}

func (h *HandPerc) applyKit(kit HandKit) {
	h.spec = handKitSpecs[kit]
	h.fdnDampA = onePoleAlpha64(h.spec.roomDampHz, h.sr)
	for i := range 4 {
		tLoop := float64(h.fdnLen[i]) / h.sr
		g := detmath.Exp(-6.907755 * tLoop / h.spec.roomSec)
		if g > 0.92 {
			g = 0.92
		}
		h.fdnGain[i] = g
	}
	h.updateToneShelf(h.toneSmooth)
}

func (h *HandPerc) updateToneShelf(tone float64) {
	// Smooth +/- 6.0 dB high-shelf around 2.4 kHz.
	gainDB := float64((tone - 0.5) * 12.0)
	h.toneL.setHighShelf(2400.0, gainDB, h.sr)
	h.toneR.setHighShelf(2400.0, gainDB, h.sr)
	h.toneApplied = tone
}

// SetParams updates hand percussion kit parameters with validation.
// Continuous controls smooth cleanly without clicks.
func (h *HandPerc) SetParams(p HandParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	kitChanged := p.Kit != h.params.Kit
	h.params = p
	if kitChanged {
		h.applyKit(p.Kit)
	}
	return nil
}

// Reset clears all active strikes, room buffers, filters, and performance state,
// restoring bit-identical post-construction state while keeping sampleRate,
// seed, and current Params.
func (h *HandPerc) Reset() {
	for i := range handLaneCount {
		h.strikes[i] = handStrike{}
		h.oldStrikes[i] = handStrike{}
		h.fadeLeft[i] = 0
		h.hitCount[i] = 0
	}
	h.hitSeq = 0
	h.frames = 0
	h.ctrlTick = 0

	h.roomSmooth = h.params.Room
	h.tightSmooth = h.params.Tightness
	h.toneSmooth = h.params.Tone
	h.widthSmooth = h.params.Width

	h.roomHPInL, h.roomHPOutL = 0, 0
	h.roomHPInR, h.roomHPOutR = 0, 0
	for i := range handEarlyMax {
		h.earlyBufL[i] = 0
		h.earlyBufR[i] = 0
	}
	h.earlyPos = 0
	for c := range 4 {
		for i := range handFDNMax {
			h.fdnBuf[c][i] = 0
		}
		h.fdnPos[c] = 0
		h.fdnLP[c] = 0
	}
	h.toneL.reset()
	h.toneR.reset()
	h.dcInL, h.dcInR = 0, 0
	h.dcOutL, h.dcOutR = 0, 0

	h.applyKit(h.params.Kit)
}

// Release smoothly damps an active ringing percussion lane (e.g., hand-muting
// a tambourine, open shaker, cowbell, chime, or conga).
func (h *HandPerc) Release(lane uint8) {
	if lane >= handLaneCount {
		return
	}
	st := &h.strikes[lane]
	if st.active && st.chokeLeft == 0 {
		choke := max(24, int(float64(0.022*h.sr)))
		st.chokeFrames = choke
		st.chokeLeft = choke
	}
}

// Hit triggers an acoustic hand percussion strike on drum lane 0..10.
func (h *HandPerc) Hit(lane uint8, velocity uint8, accent bool) {
	if lane >= handLaneCount || velocity == 0 {
		return
	}
	if velocity > 127 {
		velocity = 127
	}

	// Lane 2 (ch: closed shaker) smoothly chokes Lane 3 (oh: cabasa/open shaker swell).
	if lane == 2 {
		oh := &h.strikes[3]
		if oh.active && oh.chokeLeft == 0 {
			choke := max(16, int(float64(0.012*h.sr)))
			oh.chokeFrames = choke
			oh.chokeLeft = choke
		}
	}

	// Preserve existing ringing hit on this lane for a smooth 5 ms retrigger crossfade.
	if h.strikes[lane].active {
		h.oldStrikes[lane] = h.strikes[lane]
		h.fadeLeft[lane] = h.fadeFrames
	}

	hitIdx := h.hitCount[lane]
	h.hitCount[lane] = hitIdx + 1
	h.hitSeq++

	st := &h.strikes[lane]
	*st = handStrike{}
	st.active = true
	st.lane = lane

	vNorm := float64(velocity) / 127.0
	st.vel = 0.18 + float64(0.82*detmath.Pow(vNorm, 1.30))
	st.accentGain = 1.0
	if accent {
		st.accentGain = 1.18
	}

	rng := h.seed ^ 0x517cc1b7 ^ uint32(h.hitSeq)*0x9e3779b1 ^ uint32(lane)*0x85ebca6b ^ hitIdx*0x27d4eb2d
	if rng == 0 {
		rng = 0x2468ace1
	}
	st.rng = rng

	// 4-way organic micro-variation per lane.
	v4 := hitIdx & 3
	pVar := microPitch4[v4]
	dVar := microDecay4[v4]
	tVar := microTone4[v4]

	// Tightness scales decay times smoothly: Tightness=0 -> 1.55x open, 0.5 -> 1.0x, 1.0 -> 0.52x dry.
	tightScale := float64(detmath.Exp2(float64((0.5-h.tightSmooth)*1.45)) * dVar)
	// Velocity & Tone timbre brightness factor (unity at Tone=0.5).
	velBright := 0.72 + float64(0.46*vNorm)
	if accent {
		velBright = float64(velBright * 1.12)
	}
	toneFactor := 0.76 + float64(0.48*h.toneSmooth)
	brightMul := float64(float64(velBright*tVar) * toneFactor)

	spec := &h.spec
	switch lane {
	case 0: // bd: Cajon Bass / Surdo / Bodhran / Low Frame Drum
		h.initLaneBD(st, spec, vNorm, pVar, tightScale, brightMul)
	case 1: // sd: Cajon Snare Slap / Timbale Rim / Djembe Slap / Anvil-Wood Accent
		h.initLaneSD(st, spec, vNorm, pVar, tightScale, brightMul)
	case 2: // ch: 16th-note Acoustic Shaker with forward/back stroke alternation!
		h.initLaneCH(st, spec, hitIdx, vNorm, tightScale, brightMul)
	case 3: // oh: Cabasa / Long Expressive Shaker Swell
		h.initLaneOH(st, spec, vNorm, tightScale, brightMul)
	case 4: // cp: Brass-Jingle Tambourine Strike + Shimmering Jingle Decay
		h.initLaneCP(st, spec, vNorm, pVar, tightScale, brightMul)
	case 5: // rs: Hardwood Clave / Woodblock
		h.initLaneRS(st, spec, vNorm, pVar, tightScale, brightMul)
	case 6: // lt: Low Conga Open Tone
		h.initLaneConga(st, float64(spec.ltHz*pVar), 0.28, 0.13, vNorm, tightScale, brightMul, 1.0)
	case 7: // mt: Mid Conga / Djembe Open Tone
		h.initLaneConga(st, float64(spec.mtHz*pVar), 0.24, 0.15, vNorm, tightScale, brightMul, 1.05)
	case 8: // ht: High Bongo Crisp Finger Pop
		h.initLaneConga(st, float64(spec.htHz*pVar), 0.145, 0.20, vNorm, tightScale, brightMul, 1.25)
	case 9: // cb: Latin Cowbell / Agogo Bell
		h.initLaneCB(st, spec, vNorm, pVar, tightScale, brightMul)
	case 10: // cy: Finger Cymbal / Mark-Tree Wind Chime Shimmer
		h.initLaneCY(st, spec, vNorm, pVar, tightScale, brightMul)
	}
}

func (h *HandPerc) addHandMode(st *handStrike, freqHz, amp, t60Sec float64, delaySamp int, panOffset float64) {
	if st.modeCount >= handMaxModes || amp <= 1e-6 {
		return
	}
	maxHz := float64(0.40 * h.sr)
	if freqHz <= 18.0 || freqHz >= maxHz {
		return
	}
	taperStart := float64(0.33 * h.sr)
	if freqHz > taperStart {
		amp = float64(amp * ((maxHz - freqHz) / (maxHz - taperStart)))
	}
	if t60Sec < 0.012 {
		t60Sec = 0.012
	}
	w := twoPi64 * (freqHz / h.sr)
	sn, cs := detmath.Sincos(w)
	r := detmath.Exp(-6.907755 / float64(t60Sec*h.sr))
	st.modes[st.modeCount] = handMode{
		x:         0,
		y:         1.0,
		c:         cs,
		s:         sn,
		r:         r,
		gain:      amp,
		delay:     delaySamp,
		panOffset: panOffset,
		active:    true,
	}
	st.modeCount++
}

func (h *HandPerc) initLaneBD(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	f0 := float64(spec.bdHz * pVar)
	t60 := float64(spec.bdDecay * tightScale)
	// Warm resonant bass fundamental + Helmholtz birch box / calfskin cavity overtones.
	h.addHandMode(st, f0, float64(0.96*st.vel), t60, 0, 0.0)
	h.addHandMode(st, float64(f0*1.54), float64(0.28*float64(st.vel*brightMul)), float64(t60*0.52), 0, 0.0)
	h.addHandMode(st, float64(f0*2.18), float64(0.18*float64(st.vel*brightMul)), float64(t60*0.36), 0, 0.0)
	h.addHandMode(st, float64(f0*3.15), float64(0.08*float64(st.vel*brightMul)), float64(t60*0.22), 0, 0.0)

	// Authentic palm/mallet skin deflection drop.
	st.bendEnv = float64(spec.bdDrop * (0.65 + float64(0.45*vNorm)))
	st.bendDec = detmath.Exp(-1.0 / float64(0.011*h.sr))

	// Warm palm-on-birch / beater contact slap.
	st.clickAmp = float64(0.42 * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0055*h.sr))
	st.clickHPAlp = onePoleAlpha64(240.0, h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.36*h.sr), float64(1150.0*brightMul)), h.sr)
	st.clickGain = 0.72

	st.drive = 1.25
	st.attackLen = max(10, int(float64(0.0012*h.sr)))
	st.maxAge = int(float64(min(2.2, max(0.35, float64(t60*1.8))) * h.sr))
}

func (h *HandPerc) initLaneSD(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	f0 := float64(spec.sdHz * pVar)
	t60 := float64(0.15 * tightScale)

	if spec.sdMetalMix > 0.5 {
		// Latin Timbale Rimshot or Cinematic Anvil-Wood Accent.
		h.addHandMode(st, f0, float64(0.62*st.vel), float64(t60*1.15), 0, 0.0)
		h.addHandMode(st, float64(f0*2.12), float64(0.46*float64(st.vel*brightMul)), float64(t60*0.95), 0, -0.15)
		h.addHandMode(st, float64(f0*3.76), float64(0.34*float64(st.vel*brightMul)), float64(t60*0.65), 0, 0.18)
		h.addHandMode(st, float64(f0*5.34), float64(0.20*float64(st.vel*brightMul)), float64(t60*0.42), 0, -0.18)
		st.bendEnv = 0.14
		st.bendDec = detmath.Exp(-1.0 / float64(0.005*h.sr))
	} else {
		// Studio Cajon Snare Slap or Acoustic Djembe Slap.
		h.addHandMode(st, f0, float64(0.68*st.vel), t60, 0, 0.0)
		h.addHandMode(st, float64(f0*1.88), float64(0.38*float64(st.vel*brightMul)), float64(t60*0.58), 0, 0.0)
		h.addHandMode(st, float64(f0*3.12), float64(0.22*float64(st.vel*brightMul)), float64(t60*0.34), 0, 0.0)
		st.bendEnv = float64(0.24 * (0.7 + float64(0.4*vNorm)))
		st.bendDec = detmath.Exp(-1.0 / float64(0.006*h.sr))
	}

	// Internal cajon snare wire sizzle (or dry djembe skin slap noise).
	if spec.sdWireMix > 0.05 {
		st.noiseAmp = float64(float64(0.95*spec.sdWireMix) * float64(st.vel*brightMul))
		st.noiseDec = detmath.Exp(-1.0 / float64(float64(0.048*tightScale)*h.sr))
		st.noiseRise = max(4, int(float64(0.0008*h.sr)))
		st.bp0.setBandpass(min(float64(0.36*h.sr), float64(2500.0*brightMul)), 1.6, h.sr)
		st.bp1.setBandpass(min(float64(0.38*h.sr), float64(5400.0*brightMul)), 1.8, h.sr)
		st.bpMix0 = 0.72
		st.bpMix1 = 0.88
		st.noiseGain = 1.15
	} else {
		// Dry acoustic djembe cupped-hand skin crack.
		st.noiseAmp = float64(0.68 * float64(st.vel*brightMul))
		st.noiseDec = detmath.Exp(-1.0 / float64(float64(0.022*tightScale)*h.sr))
		st.noiseRise = max(4, int(float64(0.0006*h.sr)))
		st.bp0.setBandpass(min(float64(0.36*h.sr), float64(1950.0*brightMul)), 2.0, h.sr)
		st.bp1.setBandpass(min(float64(0.38*h.sr), float64(3600.0*brightMul)), 2.2, h.sr)
		st.bpMix0 = 0.85
		st.bpMix1 = 0.65
		st.noiseGain = 0.95
	}

	// Crisp front-plate / rim crack transient.
	st.clickAmp = float64(0.75 * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0028*h.sr))
	st.clickHPAlp = onePoleAlpha64(1200.0, h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), float64(5200.0*brightMul)), h.sr)
	st.clickGain = 0.92

	st.drive = 1.32
	st.attackLen = max(6, int(float64(0.0006*h.sr)))
	st.maxAge = int(float64(min(1.2, max(0.22, float64(t60*2.4))) * h.sr))
}

func (h *HandPerc) initLaneCH(st *handStrike, spec *handKitSpec, hitIdx uint32, vNorm, tightScale, brightMul float64) {
	// Forward/back acoustic shaker stroke alternation on even/odd hits!
	// Even hits = forward stroke (crisper, brighter, louder, sharper attack).
	// Odd hits  = back stroke    (warmer, softer, gentler brushed rise, slightly broader).
	isBack := (hitIdx & 1) == 1

	var ampScale, freqScale, riseMs, decMs float64
	if !isBack {
		ampScale = 1.12
		freqScale = 1.13
		riseMs = 3.8
		decMs = 34.0
	} else {
		ampScale = 0.72
		freqScale = 0.86
		riseMs = 10.5
		decMs = 46.0
	}

	fLo := min(float64(0.34*h.sr), float64(float64(spec.shakerHz*freqScale)*brightMul))
	fHi := min(float64(0.38*h.sr), float64(fLo*1.68))

	st.noiseAmp = float64(float64(1.45*ampScale) * st.vel)
	st.noiseRise = max(12, int(float64(riseMs*0.001)*h.sr))
	st.noiseDec = detmath.Exp(-1.0 / float64(float64(decMs*0.001*tightScale)*h.sr))
	st.grainStep = float64((48.0 + float64(18.0*vNorm)) / h.sr)
	st.grainDepth = 0.24
	st.bp0.setBandpass(fLo, 2.3, h.sr)
	st.bp1.setBandpass(fHi, 2.6, h.sr)
	st.bpMix0 = 0.82
	st.bpMix1 = 0.95
	st.noiseGain = 1.25

	// Subtle bead-cluster front wall impact on forward strokes.
	if !isBack {
		st.clickAmp = float64(0.45 * float64(st.vel*brightMul))
		st.clickDec = detmath.Exp(-1.0 / float64(0.0045*h.sr))
		st.clickHPAlp = onePoleAlpha64(min(float64(0.30*h.sr), 3200.0), h.sr)
		st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), float64(8200.0*brightMul)), h.sr)
		st.clickGain = 0.72
	}

	st.drive = 1.05
	st.attackLen = max(8, int(float64(0.0008*h.sr)))
	st.maxAge = int(float64(min(0.8, max(0.14, float64(decMs*0.008*tightScale))) * h.sr))
}

func (h *HandPerc) initLaneOH(st *handStrike, spec *handKitSpec, vNorm, tightScale, brightMul float64) {
	// Cabasa / long expressive beaded shaker swell (smoothly choked by ch).
	fLo := min(float64(0.33*h.sr), float64(float64(spec.shakerHz*0.95)*brightMul))
	fHi := min(float64(0.38*h.sr), float64(fLo*1.74))
	fMid := min(float64(0.28*h.sr), float64(fLo*0.58))

	decSec := float64(0.165 * tightScale)
	st.noiseAmp = float64(1.38 * st.vel)
	st.noiseRise = max(48, int(float64((0.026-float64(0.008*vNorm))*h.sr)))
	st.noiseDec = detmath.Exp(-1.0 / float64(decSec*h.sr))
	// Expressive steel-bead chain rotation ripple (~26 Hz).
	st.grainStep = 26.0 / h.sr
	st.grainDepth = 0.30

	st.bp0.setBandpass(fLo, 2.2, h.sr)
	st.bp1.setBandpass(fHi, 2.5, h.sr)
	st.bp2.setBandpass(fMid, 2.4, h.sr)
	st.bpMix0 = 0.85
	st.bpMix1 = 0.92
	st.bpMix2 = 0.35
	st.noiseGain = 1.18

	st.drive = 1.05
	st.attackLen = max(12, int(float64(0.0015*h.sr)))
	st.maxAge = int(float64(min(1.6, max(0.32, float64(decSec*5.2))) * h.sr))
}

func (h *HandPerc) initLaneCP(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	// Authentic Brass-Jingle Tambourine Strike + Shimmering Jingle Decay.
	// 1) Warm wooden frame / calfskin palm thump.
	frameHz := float64(255.0 * pVar)
	h.addHandMode(st, frameHz, float64(0.46*st.vel), float64(0.036*tightScale), 0, 0.0)
	h.addHandMode(st, float64(frameHz*2.18), float64(0.24*st.vel), float64(0.022*tightScale), 0, 0.0)

	// 2) Bandlimited brass-jingle pairwise FM metallic shimmer (strictly < 0.38*fs).
	st.useJingles = true
	jingleDecay := float64(0.145 * tightScale)
	if h.params.Kit == HandCinematic {
		jingleDecay = float64(jingleDecay * 1.45)
	}
	st.jingleAmp = float64(0.68 * float64(st.vel*brightMul))
	st.jingleDec = detmath.Exp(-1.0 / float64(jingleDecay*h.sr))
	// 3 carrier/modulator pairs tuned to brass zill overtones (kept well below Nyquist).
	baseFreqs := [6]float64{3420, 910, 4870, 1340, 6180, 1690}
	for i := range 6 {
		f := min(float64(0.34*h.sr), float64(baseFreqs[i]*pVar))
		st.jingleStep[i] = f / h.sr
		st.jinglePhase[i] = float64(i) * 0.17
	}
	st.hpAlpha = onePoleAlpha64(min(float64(0.26*h.sr), 2800.0), h.sr)

	// 3) Multi-burst zill-pair collision rattle shimmer envelope.
	st.rattleTime = [4]int{
		0,
		int(float64(0.014 * h.sr)),
		int(float64(0.031 * h.sr)),
		int(float64(0.052 * h.sr)),
	}
	st.rattleGain = [4]float64{1.0, 0.68, 0.44, 0.26}

	st.noiseAmp = float64(0.95 * float64(st.vel*brightMul))
	st.noiseRise = max(6, int(float64(0.001*h.sr)))
	st.noiseDec = detmath.Exp(-1.0 / float64(float64(jingleDecay*0.92)*h.sr))
	st.bp0.setBandpass(min(float64(0.35*h.sr), float64(5400.0*brightMul)), 2.2, h.sr)
	st.bp1.setBandpass(min(float64(0.38*h.sr), float64(8600.0*brightMul)), 2.4, h.sr)
	st.bpMix0 = 0.78
	st.bpMix1 = 0.92
	st.noiseGain = 1.05

	st.drive = 1.12
	st.attackLen = max(6, int(float64(0.0006*h.sr)))
	st.maxAge = int(float64(min(1.6, max(0.30, float64(jingleDecay*6.0))) * h.sr))
}

func (h *HandPerc) initLaneRS(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	// Hardwood Clave / Woodblock: crisp two-mode resonant rosewood click.
	f1 := min(float64(0.34*h.sr), float64(spec.claveHz*pVar))
	f2 := float64(f1 * 2.66)
	t60 := float64(0.052 * tightScale)
	if h.params.Kit == HandCinematic {
		t60 = float64(t60 * 1.65)
	}

	h.addHandMode(st, f1, float64(0.92*st.vel), t60, 0, 0.0)
	h.addHandMode(st, f2, float64(0.34*float64(st.vel*brightMul)), float64(t60*0.46), 0, 0.0)
	// Subtle lower hollow wood-cavity mode.
	h.addHandMode(st, float64(f1*0.58), float64(0.14*st.vel), float64(t60*0.38), 0, 0.0)

	// Crisp wood-on-wood strike click (~1.5 ms).
	st.clickAmp = float64(0.72 * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0014*h.sr))
	st.clickHPAlp = onePoleAlpha64(min(float64(0.24*h.sr), float64(f1*0.65)), h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), float64(f1*2.8)), h.sr)
	st.clickGain = 0.78

	st.drive = 1.18
	st.attackLen = max(4, int(float64(0.00035*h.sr)))
	st.maxAge = int(float64(min(0.6, max(0.10, float64(t60*4.0))) * h.sr))
}

func (h *HandPerc) initLaneConga(st *handStrike, f0, baseDecay, bendAmt, vNorm, tightScale, brightMul, crispScale float64) {
	// Calfskin membrane + oak barrel resonance (Low Conga, Mid Conga/Djembe, High Bongo).
	t60 := float64(baseDecay * tightScale)
	if h.params.Kit == HandCinematic {
		t60 = float64(t60 * 1.45)
	}
	h.addHandMode(st, f0, float64(0.92*st.vel), t60, 0, 0.0)
	h.addHandMode(st, float64(f0*1.56), float64(0.32*float64(st.vel*brightMul)), float64(t60*0.54), 0, -0.10)
	h.addHandMode(st, float64(f0*2.18), float64(0.19*float64(st.vel*brightMul)), float64(t60*0.36), 0, 0.12)
	h.addHandMode(st, float64(f0*2.94), float64(0.09*float64(st.vel*brightMul)), float64(t60*0.24), 0, 0.0)

	// Natural calfskin strike pitch swoop.
	st.bendEnv = float64(bendAmt * (0.65 + float64(0.50*vNorm)))
	st.bendDec = detmath.Exp(-1.0 / float64(0.009*h.sr))

	// Finger/palm skin contact pop.
	st.clickAmp = float64(float64(0.48*crispScale) * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0038*h.sr))
	st.clickHPAlp = onePoleAlpha64(min(float64(0.24*h.sr), float64(f0*2.4)), h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), float64(2800.0*crispScale)), h.sr)
	st.clickGain = 0.78

	st.drive = 1.24
	st.attackLen = max(6, int(float64(0.0007*h.sr)))
	st.maxAge = int(float64(min(1.6, max(0.24, float64(t60*2.2))) * h.sr))
}

func (h *HandPerc) initLaneCB(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	// Latin Cowbell / Agogo Bell: damped metallic modal pair + upper steel clank.
	f1 := float64(spec.cbHz * pVar)
	f2 := float64(f1 * spec.cbRatio)
	t60 := float64(0.16 * tightScale)
	if h.params.Kit == HandCinematic {
		t60 = float64(t60 * 1.9)
	}

	h.addHandMode(st, f1, float64(0.76*st.vel), t60, 0, -0.10)
	h.addHandMode(st, f2, float64(0.68*st.vel), float64(t60*0.92), 0, 0.12)
	h.addHandMode(st, float64(f1*2.36), float64(0.26*float64(st.vel*brightMul)), float64(t60*0.42), 0, -0.18)
	h.addHandMode(st, float64(f2*2.14), float64(0.18*float64(st.vel*brightMul)), float64(t60*0.34), 0, 0.18)
	h.addHandMode(st, float64(f1*3.82), float64(0.10*float64(st.vel*brightMul)), float64(t60*0.20), 0, 0.0)

	// Wooden drumstick-on-steel strike attack.
	st.clickAmp = float64(0.64 * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0022*h.sr))
	st.clickHPAlp = onePoleAlpha64(1600.0, h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), 6200.0), h.sr)
	st.clickGain = 0.80

	// Authentic damped steel bell bite via gentle nonlinearity.
	st.drive = 1.48
	st.attackLen = max(4, int(float64(0.0004*h.sr)))
	st.maxAge = int(float64(min(1.6, max(0.24, float64(t60*2.6))) * h.sr))
}

func (h *HandPerc) initLaneCY(st *handStrike, spec *handKitSpec, vNorm, pVar, tightScale, brightMul float64) {
	// Finger Cymbal (zill) OR Mark-Tree Wind Chime Shimmer cascade!
	baseT60 := float64(0.88 * tightScale)
	if h.params.Kit == HandCinematic {
		baseT60 = float64(baseT60 * 1.45)
	}

	if spec.chimeTree {
		// Staggered 6-bar sparkling mark-tree wind chime cascade sweeping across stereo!
		chimeHz := [6]float64{2489, 3136, 3951, 4699, 5588, 6645}
		chimeMs := [6]float64{0, 19, 40, 64, 90, 120}
		chimePan := [6]float64{-0.65, -0.38, -0.10, 0.18, 0.44, 0.68}
		for i := range 6 {
			f := float64(chimeHz[i] * pVar)
			dSamp := int(float64(chimeMs[i]*0.001) * h.sr)
			amp := float64(float64(0.36*(0.88+float64(0.18*brightMul))) * st.vel)
			h.addHandMode(st, f, amp, float64(baseT60*(1.0-float64(0.07*float64(i)))), dSamp, chimePan[i])
		}
	} else {
		// Authentic Finger Cymbal (Zill): crystalline beating bronze partials (< 0.40*fs).
		zillHz := [6]float64{3120, 3129, 4860, 4872, 6940, 9180}
		zillGain := [6]float64{0.44, 0.34, 0.30, 0.22, 0.18, 0.12}
		zillDec := [6]float64{1.0, 0.94, 0.72, 0.68, 0.48, 0.32}
		zillPan := [6]float64{-0.22, 0.24, 0.30, -0.30, -0.35, 0.35}
		for i := range 6 {
			f := float64(zillHz[i] * pVar)
			amp := float64(float64(zillGain[i]*st.vel) * brightMul)
			h.addHandMode(st, f, amp, float64(baseT60*zillDec[i]), 0, zillPan[i])
		}
	}

	// Delicate bronze/aluminum strike ping transient.
	st.clickAmp = float64(0.42 * float64(st.vel*brightMul))
	st.clickDec = detmath.Exp(-1.0 / float64(0.0032*h.sr))
	st.clickHPAlp = onePoleAlpha64(min(float64(0.28*h.sr), 3600.0), h.sr)
	st.clickLPAlp = onePoleAlpha64(min(float64(0.38*h.sr), 10500.0), h.sr)
	st.clickGain = 0.72

	st.drive = 1.04
	st.attackLen = max(6, int(float64(0.0006*h.sr)))
	st.maxAge = int(float64(min(2.8, max(0.6, float64(baseT60*2.4))) * h.sr))
}

func (h *HandPerc) stepStrike(st *handStrike, widthSmooth float64) (float64, float64) {
	if !st.active {
		return 0, 0
	}

	// Modal pitch bend (cajon/surdo/bodhran/conga/bongo skin deflection).
	bend := 1.0
	if st.bendEnv > 1e-5 {
		bend = 1.0 + st.bendEnv
		st.bendEnv = float64(st.bendEnv * st.bendDec)
	} else {
		st.bendEnv = 0
	}

	var modL, modR float64
	for i := 0; i < st.modeCount; i++ {
		m := &st.modes[i]
		if !m.active {
			continue
		}
		if st.age < m.delay {
			continue
		}
		c := m.c
		sn := m.s
		if bend > 1.0001 {
			snB := min(0.995, float64(sn*bend))
			cB := math.Sqrt(max(0.0, 1.0-float64(snB*snB)))
			if c < 0 {
				cB = -cB
			}
			c, sn = cB, snB
		}
		nx := float64(c*m.x) + float64(sn*m.y)
		ny := float64(c*m.y) - float64(sn*m.x)
		m.x = float64(nx * m.r)
		m.y = float64(ny * m.r)
		if math.Abs(m.x)+math.Abs(m.y) < 1e-9 {
			m.x, m.y = 0, 0
			m.active = false
			continue
		}
		v := float64(m.x * m.gain)
		// Soft onset ramp for delayed mark-tree chime bars.
		if m.delay > 0 {
			dAge := st.age - m.delay
			if dAge < 16 {
				v = float64(v * (float64(dAge+1) / 16.0))
			}
		}
		if m.panOffset != 0 && widthSmooth > 1e-5 {
			off := float64(float64(m.panOffset*0.42) * widthSmooth)
			modL += float64(v * (1.0 - off))
			modR += float64(v * (1.0 + off))
		} else {
			modL += v
			modR += v
		}
	}

	// Bandpassed granular noise bed (shaker, cabasa, cajon wires, djembe slap, tambourine shimmer).
	var noiseOut float64
	if st.noiseAmp > 1e-6 {
		env := st.noiseAmp
		if st.age < st.noiseRise {
			u := float64(st.age+1) / float64(st.noiseRise)
			env = float64(env * float64(0.5*(1.0-detmath.Cos(float64(math.Pi*u)))))
		}
		if st.grainDepth > 0 {
			st.grainPhase += st.grainStep
			if st.grainPhase >= 1.0 {
				st.grainPhase -= 1.0
			}
			mod := 1.0 + float64(st.grainDepth*detmath.SinPi(float64(2.0*st.grainPhase)))
			env = float64(env * mod)
		}
		// Tambourine staggered zill-pair micro-rattle bursts.
		if st.useJingles {
			var rattle float64
			for i := range 4 {
				d := st.age - st.rattleTime[i]
				if d >= 0 {
					tSec := float64(d) / h.sr
					if tSec < 0.080 {
						rattle += float64(st.rattleGain[i] * detmath.Exp(-tSec/0.008))
					}
				}
			}
			env = float64(env * (0.45 + float64(0.65*rattle)))
		}
		n := float64(percRand(&st.rng) * env)
		var sum float64
		if st.bpMix0 > 0 {
			sum += float64(st.bp0.process(n) * st.bpMix0)
		}
		if st.bpMix1 > 0 {
			sum += float64(st.bp1.process(n) * st.bpMix1)
		}
		if st.bpMix2 > 0 {
			sum += float64(st.bp2.process(n) * st.bpMix2)
		}
		noiseOut = float64(sum * st.noiseGain)
		st.noiseAmp = float64(st.noiseAmp * st.noiseDec)
	} else {
		st.noiseAmp = 0
	}

	// Tambourine brass-jingle pairwise FM shimmer cluster.
	var jingleOut float64
	if st.useJingles && st.jingleAmp > 1e-6 {
		var jSum float64
		for i := 0; i < 6; i += 2 {
			p0 := st.jinglePhase[i] + st.jingleStep[i]
			if p0 >= 1.0 {
				p0 -= 1.0
			}
			p1 := st.jinglePhase[i+1] + st.jingleStep[i+1]
			if p1 >= 1.0 {
				p1 -= 1.0
			}
			st.jinglePhase[i] = p0
			st.jinglePhase[i+1] = p1
			mod := detmath.SinPi(float64(2.0 * p1))
			arg := float64(twoPi64*p0) + float64(0.85*mod)
			jSum += detmath.Sin(arg)
		}
		rawJ := float64(jSum * float64(st.jingleAmp*0.24))
		st.hpState += float64(st.hpAlpha * (rawJ - st.hpState))
		jingleOut = rawJ - st.hpState
		st.jingleAmp = float64(st.jingleAmp * st.jingleDec)
	} else {
		st.jingleAmp = 0
	}

	// Contact click / palm slap / stick impact transient.
	var clickOut float64
	if st.clickAmp > 1e-6 {
		cn := float64(percRand(&st.rng) * st.clickAmp)
		st.clickHP += float64(st.clickHPAlp * (cn - st.clickHP))
		hp := cn - st.clickHP
		st.clickLP += float64(st.clickLPAlp * (hp - st.clickLP))
		clickOut = float64(st.clickLP * st.clickGain)
		st.clickAmp = float64(st.clickAmp * st.clickDec)
	} else {
		st.clickAmp = 0
	}

	common := noiseOut + jingleOut + clickOut
	sigL := modL + common
	sigR := modR + common

	if st.drive > 1.01 {
		invD := 1.0 / st.drive
		sigL = float64(fastmath.Tanh(float64(sigL*st.drive)) * invD)
		sigR = float64(fastmath.Tanh(float64(sigR*st.drive)) * invD)
	}

	// Smooth onset ramp prevents sample-0 clicks.
	if st.age < st.attackLen {
		u := float64(st.age+1) / float64(st.attackLen)
		g := float64(0.5 * (1.0 - detmath.Cos(float64(math.Pi*u))))
		sigL = float64(sigL * g)
		sigR = float64(sigR * g)
	}

	// Smooth choke envelope (e.g. ch choking oh, or Release).
	if st.chokeLeft > 0 {
		g := float64(st.chokeLeft) / float64(st.chokeFrames)
		sigL = float64(sigL * g)
		sigR = float64(sigR * g)
		st.chokeLeft--
		if st.chokeLeft == 0 {
			st.active = false
		}
	}

	sigL = float64(sigL * st.accentGain)
	sigR = float64(sigR * st.accentGain)

	st.age++
	if st.age >= st.maxAge {
		st.active = false
	}
	return sigL, sigR
}

// NextStereo renders one deterministic stereo frame of the acoustic hand percussion kit.
func (h *HandPerc) NextStereo() (float32, float32) {
	ca := h.ctrlAlpha
	h.roomSmooth += float64(ca * (h.params.Room - h.roomSmooth))
	h.tightSmooth += float64(ca * (h.params.Tightness - h.tightSmooth))
	h.toneSmooth += float64(ca * (h.params.Tone - h.toneSmooth))
	h.widthSmooth += float64(ca * (h.params.Width - h.widthSmooth))

	if h.ctrlTick == 0 {
		if math.Abs(h.toneSmooth-h.toneApplied) > 1e-4 {
			h.updateToneShelf(h.toneSmooth)
		}
		h.ctrlTick = 64
	}
	h.ctrlTick--

	var dryL, dryR float64
	var roomInL, roomInR float64

	for lane := 0; lane < handLaneCount; lane++ {
		sL, sR := h.stepStrike(&h.strikes[lane], h.widthSmooth)
		if h.fadeLeft[lane] > 0 {
			oL, oR := h.stepStrike(&h.oldStrikes[lane], h.widthSmooth)
			fade := float64(h.fadeLeft[lane]) / float64(h.fadeFrames)
			sL += float64(oL * fade)
			sR += float64(oR * fade)
			h.fadeLeft[lane]--
			if h.fadeLeft[lane] == 0 {
				h.oldStrikes[lane].active = false
			}
		}
		if sL == 0 && sR == 0 {
			continue
		}

		trim := handLaneTrim[lane]
		sL = float64(sL * trim)
		sR = float64(sR * trim)

		// Equal-power stereo stage placement scaled smoothly by Width (Width=0 -> pure mono).
		pan := float64(handLanePan[lane] * h.widthSmooth)
		if pan < -0.95 {
			pan = -0.95
		} else if pan > 0.95 {
			pan = 0.95
		}
		ang := float64((pan + 1.0) * (math.Pi * 0.25))
		pR, pL := detmath.Sincos(ang)
		// Scale by sqrt(2) so centered pan=0 gives unity (1.0, 1.0).
		pL = float64(pL * math.Sqrt2)
		pR = float64(pR * math.Sqrt2)

		outL := float64(sL * pL)
		outR := float64(sR * pR)
		dryL += outL
		dryR += outR

		rSend := handRoomSend[lane]
		roomInL += float64(outL * rSend)
		roomInR += float64(outR * rSend)
	}

	// Sub-135 Hz HPF into the studio wood room keeps bass drums focused and mono.
	rInL := (roomInL - h.roomHPInL) + float64(h.roomHPPole*h.roomHPOutL)
	rInR := (roomInR - h.roomHPInR) + float64(h.roomHPPole*h.roomHPOutR)
	h.roomHPInL, h.roomHPOutL = roomInL, rInL
	h.roomHPInR, h.roomHPOutR = roomInR, rInR

	// 8-tap cross-coupled studio wood room early reflections.
	ep := h.earlyPos
	h.earlyBufL[ep] = rInL
	h.earlyBufR[ep] = rInR
	var earlyL, earlyR float64
	for i := range handEarlyTaps {
		idx := ep - h.earlyTaps[i]
		if idx < 0 {
			idx += handEarlyMax
		}
		g := handEarlyGain[i]
		if i&1 == 0 {
			earlyL += float64(h.earlyBufL[idx] * g)
			earlyR += float64(h.earlyBufR[idx] * float64(g*0.84))
		} else {
			earlyR += float64(h.earlyBufR[idx] * g)
			earlyL += float64(h.earlyBufL[idx] * float64(g*0.84))
		}
	}
	ep++
	if ep >= handEarlyMax {
		ep = 0
	}
	h.earlyPos = ep

	// 4-line Hadamard FDN short wooden studio room tail.
	var t [4]float64
	for i := range 4 {
		p := h.fdnPos[i]
		v := h.fdnBuf[i][p]
		h.fdnLP[i] += float64(h.fdnDampA * (v - h.fdnLP[i]))
		t[i] = float64(h.fdnLP[i] * h.fdnGain[i])
	}
	halfSum := float64((t[0] + t[1] + t[2] + t[3]) * 0.5)
	h0 := halfSum - t[0]
	h1 := halfSum - t[1]
	h2 := halfSum - t[2]
	h3 := halfSum - t[3]
	injL := float64(rInL * 0.62)
	injR := float64(rInR * 0.62)
	inputs := [4]float64{
		h0 + injL + float64(earlyL*0.26),
		h1 + injR + float64(earlyR*0.26),
		h2 - injL + float64(earlyL*0.22),
		h3 - injR + float64(earlyR*0.22),
	}
	for i := range 4 {
		p := h.fdnPos[i]
		h.fdnBuf[i][p] = inputs[i]
		p++
		if p >= h.fdnLen[i] {
			p = 0
		}
		h.fdnPos[i] = p
	}
	tailL := float64((t[0] + t[2]) * 0.5)
	tailR := float64((t[1] + t[3]) * 0.5)
	wetL := float64(earlyL*0.56) + float64(tailL*0.84)
	wetR := float64(earlyR*0.56) + float64(tailR*0.84)

	// Scale room stereo side width by widthSmooth so Width=0 stays strictly mono.
	wMid := float64((wetL + wetR) * 0.5)
	wSide := float64(float64((wetL-wetR)*0.5) * h.widthSmooth)
	wetL = wMid + wSide
	wetR = wMid - wSide

	roomMix := float64(h.roomSmooth * h.spec.roomMixMax)
	mixL := dryL + float64(wetL*roomMix)
	mixR := dryR + float64(wetR*roomMix)

	// High-shelf tone brightness tilt.
	mixL = h.toneL.process(mixL)
	mixR = h.toneR.process(mixR)

	// Calibrated trim -> 15 Hz DC blocker -> transparent soft-knee limiter (peak < 0.92).
	trimL := float64(mixL * h.spec.outTrim)
	trimR := float64(mixR * h.spec.outTrim)
	dcL := (trimL - h.dcInL) + float64(h.dcPole*h.dcOutL)
	dcR := (trimR - h.dcInR) + float64(h.dcPole*h.dcOutR)
	h.dcInL, h.dcInR = trimL, trimR
	h.dcOutL, h.dcOutR = dcL, dcR

	limL := softLimit64(dcL, 0.68, h.outNorm)
	limR := softLimit64(dcR, 0.68, h.outNorm)

	h.frames++
	if h.frames%subnormal.SweepFrames == 0 {
		h.flushSubnormals()
	}

	return subnormal.Flush(float32(limL)), subnormal.Flush(float32(limR))
}

func (h *HandPerc) flushSubnormals() {
	h.roomSmooth = subnormal.Flush64(h.roomSmooth)
	h.tightSmooth = subnormal.Flush64(h.tightSmooth)
	h.toneSmooth = subnormal.Flush64(h.toneSmooth)
	h.widthSmooth = subnormal.Flush64(h.widthSmooth)

	h.roomHPInL = subnormal.Flush64(h.roomHPInL)
	h.roomHPOutL = subnormal.Flush64(h.roomHPOutL)
	h.roomHPInR = subnormal.Flush64(h.roomHPInR)
	h.roomHPOutR = subnormal.Flush64(h.roomHPOutR)

	// Sweep recently written early reflection slots.
	for k := range subnormal.SweepFrames {
		idx := h.earlyPos - 1 - k
		for idx < 0 {
			idx += handEarlyMax
		}
		h.earlyBufL[idx] = subnormal.Flush64(h.earlyBufL[idx])
		h.earlyBufR[idx] = subnormal.Flush64(h.earlyBufR[idx])
	}

	// Sweep FDN LP states and recently written FDN delay slots.
	for c := range 4 {
		h.fdnLP[c] = subnormal.Flush64(h.fdnLP[c])
		fLen := h.fdnLen[c]
		sweep := min(subnormal.SweepFrames, fLen)
		for k := range sweep {
			idx := h.fdnPos[c] - 1 - k
			for idx < 0 {
				idx += fLen
			}
			h.fdnBuf[c][idx] = subnormal.Flush64(h.fdnBuf[c][idx])
		}
	}

	h.toneL.flush()
	h.toneR.flush()
	h.dcInL = subnormal.Flush64(h.dcInL)
	h.dcInR = subnormal.Flush64(h.dcInR)
	h.dcOutL = subnormal.Flush64(h.dcOutL)
	h.dcOutR = subnormal.Flush64(h.dcOutR)

	for i := range handLaneCount {
		flushHandStrike(&h.strikes[i])
		flushHandStrike(&h.oldStrikes[i])
	}
}

func flushHandStrike(st *handStrike) {
	if !st.active {
		return
	}
	st.bendEnv = subnormal.Flush64(st.bendEnv)
	st.noiseAmp = subnormal.Flush64(st.noiseAmp)
	st.clickAmp = subnormal.Flush64(st.clickAmp)
	st.clickHP = subnormal.Flush64(st.clickHP)
	st.clickLP = subnormal.Flush64(st.clickLP)
	st.jingleAmp = subnormal.Flush64(st.jingleAmp)
	st.hpState = subnormal.Flush64(st.hpState)
	st.bp0.flush()
	st.bp1.flush()
	st.bp2.flush()
	for i := 0; i < st.modeCount; i++ {
		st.modes[i].x = subnormal.Flush64(st.modes[i].x)
		st.modes[i].y = subnormal.Flush64(st.modes[i].y)
	}
}
