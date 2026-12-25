//go:build !tinygo

package drum

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// StudioEnabled reports whether the native studio acoustic drum engine is compiled in.
const (
	StudioEnabled     = true
	drumStudioEnabled = StudioEnabled
)

// StudioKit selects the acoustic studio drum kit profile.
type StudioKit uint8

const (
	KitLegacy StudioKit = iota
	KitStudio
	KitVintage
	KitRock
	KitTight
	KitJazz
	KitTrap
	KitClub
	KitLoFi
	KitCinematic
	KitCount
)

// StudioKitNames lists valid studio kit names in enum order.
var StudioKitNames = [KitCount]string{"legacy", "studio", "vintage", "rock", "tight", "jazz", "trap", "club", "lofi", "cinematic"}

// ParseStudioKit parses a studio kit name.
func ParseStudioKit(name string) (StudioKit, bool) {
	for i, candidate := range StudioKitNames {
		if candidate == name {
			return StudioKit(i), true
		}
	}
	return 0, false
}

func (k StudioKit) String() string {
	if k < KitCount {
		return StudioKitNames[k]
	}
	return "unknown"
}

// StudioParams configures the native-only studio acoustic drum engine.
type StudioParams struct {
	Kit       StudioKit `json:",omitempty"`
	Room      float64   `json:",omitempty"` // 0..1 stereo overhead/wood room mic send
	Punch     float64   `json:",omitempty"` // 0..1 parallel transient lift & console warmth
	Width     float64   `json:",omitempty"` // 0..1 drummer-perspective stereo spread
	Tightness float64   `json:",omitempty"` // 0..1 shell/cymbal decay tightness
	Tone      float64   `json:",omitempty"` // 0..1 overhead brightness tilt
}

// DefaultStudioParams returns the neutral defaults matching legacy drums.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Kit:       KitLegacy,
		Room:      0.35,
		Punch:     0.45,
		Width:     0.7,
		Tightness: 0.5,
		Tone:      0.5,
	}
}

// IsLegacy reports whether p matches the default legacy drum configuration.
func (p StudioParams) IsLegacy() bool {
	return p == DefaultStudioParams()
}

// Validate checks finiteness and bounds for all studio drum controls.
func (p StudioParams) Validate() error {
	if p.Kit >= KitCount {
		return validationError("studio drum kit is invalid")
	}
	for _, x := range [...]float64{p.Room, p.Punch, p.Width, p.Tightness, p.Tone} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("studio drum parameter must be finite and between 0 and 1")
		}
	}
	return nil
}

type studioKitProfile struct {
	kickHz      float64
	kickDecay   float64
	kickClick   float64
	snareHz     float64
	snareDecay  float64
	snareWire   float64
	snareRing   float64
	hatBright   float64
	hatDecay    float64
	tomScale    float64
	tomDecay    float64
	rideBright  float64
	crashDecay  float64
	roomSec     float64
	roomDampHz  float64
	roomMixBase float64
	outTrim     float64
}

var studioKitProfiles = [KitCount]studioKitProfile{
	KitLegacy: {
		kickHz: 55, kickDecay: 0.22, kickClick: 0.65,
		snareHz: 192, snareDecay: 0.10, snareWire: 0.72, snareRing: 0.25,
		hatBright: 1.0, hatDecay: 1.0, tomScale: 1.0, tomDecay: 1.0,
		rideBright: 1.0, crashDecay: 1.6, roomSec: 0.90, roomDampHz: 11500, roomMixBase: 0.56, outTrim: 1.05,
	},
	KitStudio: {
		kickHz: 55, kickDecay: 0.22, kickClick: 0.68,
		snareHz: 192, snareDecay: 0.088, snareWire: 0.80, snareRing: 0.20,
		hatBright: 1.04, hatDecay: 1.0, tomScale: 1.0, tomDecay: 1.0,
		rideBright: 1.02, crashDecay: 1.65, roomSec: 0.90, roomDampHz: 12000, roomMixBase: 0.56, outTrim: 1.05,
	},
	KitVintage: {
		kickHz: 50, kickDecay: 0.25, kickClick: 0.42,
		snareHz: 172, snareDecay: 0.085, snareWire: 0.56, snareRing: 0.12,
		hatBright: 0.78, hatDecay: 1.05, tomScale: 0.94, tomDecay: 0.85,
		rideBright: 0.82, crashDecay: 1.45, roomSec: 0.48, roomDampHz: 8500, roomMixBase: 0.42, outTrim: 1.08,
	},
	KitRock: {
		kickHz: 55, kickDecay: 0.25, kickClick: 0.82,
		snareHz: 188, snareDecay: 0.13, snareWire: 0.82, snareRing: 0.36,
		hatBright: 1.12, hatDecay: 1.15, tomScale: 1.0, tomDecay: 1.18,
		rideBright: 1.08, crashDecay: 2.15, roomSec: 1.15, roomDampHz: 13000, roomMixBase: 0.64, outTrim: 1.00,
	},
	KitTight: {
		kickHz: 50, kickDecay: 0.16, kickClick: 0.72,
		snareHz: 208, snareDecay: 0.072, snareWire: 0.68, snareRing: 0.14,
		hatBright: 1.06, hatDecay: 0.68, tomScale: 1.06, tomDecay: 0.68,
		rideBright: 0.96, crashDecay: 1.15, roomSec: 0.38, roomDampHz: 9500, roomMixBase: 0.34, outTrim: 1.08,
	},
	KitJazz: {
		kickHz: 62, kickDecay: 0.26, kickClick: 0.46,
		snareHz: 198, snareDecay: 0.115, snareWire: 0.78, snareRing: 0.30,
		hatBright: 0.96, hatDecay: 1.12, tomScale: 1.12, tomDecay: 1.12,
		rideBright: 1.22, crashDecay: 1.85, roomSec: 0.88, roomDampHz: 11000, roomMixBase: 0.56, outTrim: 1.06,
	},
	KitTrap: {
		kickHz: 55, kickDecay: 0.68, kickClick: 0.42,
		snareHz: 215, snareDecay: 0.068, snareWire: 0.92, snareRing: 0.10,
		hatBright: 1.14, hatDecay: 0.58, tomScale: 0.90, tomDecay: 0.72,
		rideBright: 1.05, crashDecay: 1.25, roomSec: 0.28, roomDampHz: 9200, roomMixBase: 0.24, outTrim: 1.04,
	},
	KitClub: {
		kickHz: 55, kickDecay: 0.21, kickClick: 0.92,
		snareHz: 185, snareDecay: 0.082, snareWire: 0.95, snareRing: 0.14,
		hatBright: 1.20, hatDecay: 0.92, tomScale: 1.04, tomDecay: 0.85,
		rideBright: 1.24, crashDecay: 1.55, roomSec: 0.44, roomDampHz: 12500, roomMixBase: 0.30, outTrim: 1.04,
	},
	KitLoFi: {
		kickHz: 55, kickDecay: 0.24, kickClick: 0.34,
		snareHz: 168, snareDecay: 0.072, snareWire: 0.54, snareRing: 0.08,
		hatBright: 0.66, hatDecay: 0.85, tomScale: 0.92, tomDecay: 0.72,
		rideBright: 0.68, crashDecay: 1.25, roomSec: 0.46, roomDampHz: 5200, roomMixBase: 0.42, outTrim: 1.04,
	},
	KitCinematic: {
		kickHz: 55, kickDecay: 0.46, kickClick: 0.58,
		snareHz: 158, snareDecay: 0.145, snareWire: 0.88, snareRing: 0.34,
		hatBright: 0.98, hatDecay: 1.10, tomScale: 0.78, tomDecay: 1.55,
		rideBright: 0.92, crashDecay: 2.65, roomSec: 1.70, roomDampHz: 9800, roomMixBase: 0.84, outTrim: 0.96,
	},
}

const modernKitCount = int(KitCount - KitTrap)

var modernLanePan = [modernKitCount][LaneCount]float64{
	// KitTrap
	{
		BD: 0.00, SD: 0.00, CH: -0.30, OH: -0.28, CP: 0.00, RS: 0.16,
		LT: 0.36, MT: 0.06, HT: -0.28, CB: 0.28, CY: -0.44,
	},
	// KitClub
	{
		BD: 0.00, SD: 0.00, CH: -0.34, OH: -0.32, CP: 0.00, RS: -0.14,
		LT: 0.40, MT: 0.08, HT: -0.30, CB: 0.40, CY: -0.48,
	},
	// KitLoFi
	{
		BD: 0.00, SD: 0.00, CH: -0.28, OH: -0.26, CP: 0.04, RS: -0.10,
		LT: 0.32, MT: 0.06, HT: -0.24, CB: 0.32, CY: -0.38,
	},
	// KitCinematic
	{
		BD: 0.00, SD: 0.00, CH: -0.42, OH: -0.40, CP: 0.00, RS: 0.22,
		LT: 0.54, MT: -0.16, HT: -0.48, CB: 0.46, CY: -0.52,
	},
}

var modernRoomSend = [modernKitCount][LaneCount]float64{
	// KitTrap: keep 808 sub tight and dry while upper perc gets controlled air
	{
		BD: 0.06, SD: 0.52, CH: 0.28, OH: 0.40, CP: 0.68, RS: 0.48,
		LT: 0.45, MT: 0.45, HT: 0.45, CB: 0.42, CY: 0.62,
	},
	// KitClub: tight four-on-the-floor kick, energetic tops & claps
	{
		BD: 0.08, SD: 0.65, CH: 0.38, OH: 0.52, CP: 0.72, RS: 0.55,
		LT: 0.58, MT: 0.58, HT: 0.58, CB: 0.60, CY: 0.72,
	},
	// KitLoFi: intimate warm wooden room
	{
		BD: 0.20, SD: 0.68, CH: 0.42, OH: 0.52, CP: 0.62, RS: 0.58,
		LT: 0.62, MT: 0.62, HT: 0.62, CB: 0.55, CY: 0.65,
	},
	// KitCinematic: scoring-stage wood/stone room bloom across percussion
	{
		BD: 0.52, SD: 0.94, CH: 0.70, OH: 0.78, CP: 0.90, RS: 0.88,
		LT: 0.95, MT: 0.95, HT: 0.95, CB: 0.96, CY: 0.98,
	},
}

var modernLaneTrim = [modernKitCount][LaneCount]float64{
	// KitTrap
	{
		BD: 1.16, SD: 0.96, CH: 1.05, OH: 0.88, CP: 0.82, RS: 0.82,
		LT: 0.92, MT: 0.90, HT: 0.88, CB: 0.82, CY: 0.74,
	},
	// KitClub
	{
		BD: 1.16, SD: 0.95, CH: 0.92, OH: 0.86, CP: 0.80, RS: 0.80,
		LT: 0.92, MT: 0.90, HT: 0.88, CB: 0.88, CY: 0.76,
	},
	// KitLoFi
	{
		BD: 1.10, SD: 0.94, CH: 0.92, OH: 0.84, CP: 0.78, RS: 0.80,
		LT: 0.92, MT: 0.90, HT: 0.88, CB: 0.86, CY: 0.76,
	},
	// KitCinematic
	{
		BD: 1.10, SD: 0.94, CH: 0.86, OH: 0.80, CP: 0.76, RS: 0.80,
		LT: 0.96, MT: 0.94, HT: 0.92, CB: 0.74, CY: 0.74,
	},
}

var modernRoomEarlyScale = [modernKitCount]float64{
	0.72, // KitTrap: tight modern studio
	0.85, // KitClub: controlled club room
	0.80, // KitLoFi: warm intimate wood room
	1.42, // KitCinematic: expansive scoring stage
}

var modernRoomFDNBase = [modernKitCount][4]int{
	{787, 1031, 1327, 1693},  // KitTrap
	{941, 1237, 1597, 2017},  // KitClub
	{883, 1181, 1523, 1907},  // KitLoFi
	{1549, 2053, 2677, 3301}, // KitCinematic
}

var modernRoomHPHz = [modernKitCount]float64{
	165.0, // KitTrap
	150.0, // KitClub
	135.0, // KitLoFi
	85.0,  // KitCinematic
}

// Drummer-perspective base pan positions (scaled by Width).
var studioLanePan = [LaneCount]float64{
	BD: 0.00,
	SD: 0.00,
	CH: -0.38,
	OH: -0.36,
	CP: 0.00,
	RS: -0.08,
	LT: 0.44,
	MT: 0.08,
	HT: -0.32,
	CB: 0.42, // Ride cymbal
	CY: -0.52,
}

// Room mic send per lane (kick stays tighter/mono, snare/toms/overheads bloom).
var studioRoomSend = [LaneCount]float64{
	BD: 0.22,
	SD: 0.85,
	CH: 0.48,
	OH: 0.62,
	CP: 0.75,
	RS: 0.72,
	LT: 0.78,
	MT: 0.78,
	HT: 0.78,
	CB: 0.70,
	CY: 0.85,
}

// Studio lane level trims so balanced acoustic grooves sit cleanly near legacy RMS.
var studioLaneTrim = [LaneCount]float64{
	BD: 1.15,
	SD: 0.90,
	CH: 0.56,
	OH: 0.54,
	CP: 0.68,
	RS: 0.76,
	LT: 0.95,
	MT: 0.92,
	HT: 0.90,
	CB: 0.58,
	CY: 0.56,
}

type studioBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func (b *studioBiquad) reset() { b.z1, b.z2 = 0, 0 }

func (b *studioBiquad) setBandpass(fc, q, rate float64) {
	if fc < 20 {
		fc = 20
	}
	maxF := float64(0.43 * rate)
	if fc > maxF {
		fc = maxF
	}
	if q < 0.25 {
		q = 0.25
	}
	w0 := float64(float64(2*math.Pi) * (fc / rate))
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha)
	b.b0 = float64(alpha * invA0)
	b.b1 = 0
	b.b2 = -b.b0
	b.a1 = float64(float64(-2*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *studioBiquad) setPeaking(fc, q, gainDB, rate float64) {
	if fc < 20 {
		fc = 20
	}
	maxF := float64(0.43 * rate)
	if fc > maxF {
		fc = maxF
	}
	A := detmath.Pow(10.0, gainDB/40.0)
	w0 := float64(float64(2*math.Pi) * (fc / rate))
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha/A)
	b.b0 = float64((1.0 + float64(alpha*A)) * invA0)
	b.b1 = float64(float64(-2*cs) * invA0)
	b.b2 = float64((1.0 - float64(alpha*A)) * invA0)
	b.a1 = b.b1
	b.a2 = float64((1.0 - alpha/A) * invA0)
}

func (b *studioBiquad) setHighShelf(fc, gainDB, rate float64) {
	if fc < 20 {
		fc = 20
	}
	maxF := float64(0.43 * rate)
	if fc > maxF {
		fc = maxF
	}
	A := detmath.Pow(10.0, gainDB/40.0)
	w0 := float64(float64(2*math.Pi) * (fc / rate))
	sn, cs := detmath.Sincos(w0)
	twoSqrtAAlpha := float64(float64(2*math.Sqrt(A)) * (sn / math.Sqrt2))
	aPlus := A + 1.0
	aMinus := A - 1.0
	aPlusCs := float64(aPlus * cs)
	aMinusCs := float64(aMinus * cs)
	a0 := aPlus - aMinusCs + twoSqrtAAlpha
	invA0 := 1.0 / a0
	b.b0 = float64(float64(A*(aPlus+aMinusCs+twoSqrtAAlpha)) * invA0)
	b.b1 = float64(float64(-2*A*(aMinus+aPlusCs)) * invA0)
	b.b2 = float64(float64(A*(aPlus+aMinusCs-twoSqrtAAlpha)) * invA0)
	b.a1 = float64(float64(2*(aMinus-aPlusCs)) * invA0)
	b.a2 = float64((aPlus - aMinusCs - twoSqrtAAlpha) * invA0)
}

func (b *studioBiquad) setLowpass(fc, q, rate float64) {
	if fc < 20 {
		fc = 20
	}
	maxF := float64(0.43 * rate)
	if fc > maxF {
		fc = maxF
	}
	if q < 0.25 {
		q = 0.25
	}
	w0 := float64(float64(2*math.Pi) * (fc / rate))
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha)
	oneMinusCs := 1.0 - cs
	b.b0 = float64(float64(oneMinusCs*0.5) * invA0)
	b.b1 = float64(oneMinusCs * invA0)
	b.b2 = b.b0
	b.a1 = float64(float64(-2*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *studioBiquad) next(x float64) float64 {
	y := float64(b.b0*x) + b.z1
	b.z1 = float64(b.b1*x) - float64(b.a1*y) + b.z2
	b.z2 = float64(b.b2*x) - float64(b.a2*y)
	return y
}

type studioMode struct {
	x, y, c, s, r float64
}

type studioStrike struct {
	active      bool
	age         int
	maxAge      int
	chokeLeft   int
	chokeFrames int
	vel         float64
	hardness    float64
	accentGain  float64
	rng         uint32
	variation   uint32
	// Membrane / shell modal bank (kick, snare, toms, rimshot).
	modes     [5]studioMode
	modeCount int
	// Kick dual-stage pitch envelope & body.
	phase0    float64
	phase1    float64
	freqBase  float64
	pitchFast float64
	pitchSlow float64
	fastDec   float64
	slowDec   float64
	bodyAmp   float64
	bodyDec   float64
	knockAmp  float64
	knockDec  float64
	clickAmp  float64
	clickDec  float64
	// Snare membrane bend + 3-band sympathetic wire bed.
	bendEnv     float64
	bendDec     float64
	wireEnv     float64
	wireDec     float64
	wireFollow  float64
	wireFollowA float64
	wireGain    float64
	stickAmp    float64
	stickDec    float64
	// B20 bronze partial bank (hats, ride, crash).
	metalPhase [10]float64
	metalFreq  [10]float64
	metalAmp   float64
	metalDec   float64
	washAmp    float64
	washDec    float64
	pingAmp    float64
	pingDec    float64
	hpState1   float64
	hpState2   float64
	hpA        float64
	// Clap stagger state.
	clapTime [5]int
	clapGain [5]float64
	clapTail float64
	clapDec  float64
	// Filters per strike.
	bp0, bp1, bp2 studioBiquad
	notch         studioBiquad
	// Modern kit extensions (unused by KitLegacy..KitJazz).
	phase2        float64
	harm2Amp      float64
	harm2Dec      float64
	harm3Amp      float64
	harm3Dec      float64
	bdDrive       float64
	sdDrive       float64
	sdWire2Weight float64
	fmIndex       float64
	useSkinModes  bool
	cbMode        bool
	cbFreq0       float64
	cbFreq1       float64
	cbSnapAmp     float64
	cbSnapDec     float64
	cbHarm3Mask0  float64
	cbHarm5Mask0  float64
	cbHarm3Mask1  float64
	cbHarm5Mask1  float64
	useLP         bool
	lpState1      float64
	lpState2      float64
	lpA           float64
	cymTapeSat    float64
	bloomFrames   int
	fadeOutFrames int
	sideGain      float64
}

// Early reflections: 10 stereo cross-coupled wood room taps (ms at 48 kHz).
const studioRoomTapCount = 10

var studioRoomTapMS = [studioRoomTapCount]float64{5.3, 8.1, 11.7, 14.9, 18.2, 20.6, 23.1, 25.4, 28.8, 32.3}
var studioRoomTapGain = [studioRoomTapCount]float64{0.42, -0.36, 0.31, -0.27, 0.25, -0.22, 0.19, -0.17, 0.15, -0.13}

// 4-line Hadamard FDN wooden room tail (prime delays in samples @ 48 kHz).
var studioRoomFDNBase = [4]int{1123, 1487, 1933, 2417}

const (
	studioRoomEarlyMax = 4800 // covers up to 50 ms at 96 kHz + headroom
	studioRoomFDNMax   = 6800 // covers cinematic 3301 * 96/48 + headroom
)

type studioKit struct {
	active     bool
	modern     bool
	lofiBusLP  bool
	params     StudioParams
	profile    studioKitProfile
	rate       float64
	strikes    [LaneCount]studioStrike
	oldStrikes [LaneCount]studioStrike
	fadeLeft   [LaneCount]int
	fadeFrames int
	seq        [LaneCount]uint32
	// Overhead/room bus HPF (keeps sub-120 Hz tight & mono).
	roomHPInL, roomHPInR   float64
	roomHPOutL, roomHPOutR float64
	roomHPPole             float64
	// 10-tap stereo early reflections ring buffer.
	earlyBufL [studioRoomEarlyMax]float64
	earlyBufR [studioRoomEarlyMax]float64
	earlyPos  int
	earlyTaps [studioRoomTapCount]int
	// 4-line Hadamard FDN room tail.
	fdnBuf   [4][studioRoomFDNMax]float64
	fdnLen   [4]int
	fdnPos   [4]int
	fdnGain  [4]float64
	fdnLP    [4]float64
	fdnDampA float64
	roomMix  float64
	// Parallel bus transient punch & console saturation.
	punchFastL, punchFastR float64
	punchSlowL, punchSlowR float64
	punchFastA, punchSlowA float64
	punchMix               float64
	satDrive, satNorm      float64
	// Overhead brightness tilt shelf.
	toneL, toneR studioBiquad
	// Lo-fi vintage bus warmth LPF (KitLoFi only).
	lofiLPL, lofiLPR studioBiquad
	// 15 Hz DC blocker.
	dcPole                       float64
	dcInL, dcInR, dcOutL, dcOutR float64
	// Overhead bleed cross-mix.
	bleedCross float64
	outTrim    float64
}

func studioRand(seed *uint32) float64 {
	x := *seed
	if x == 0 {
		x = 0x6d2b79f5
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*seed = x
	return float64(int32(x)) / 2147483648.0
}

// SetStudio enables or disables the native studio acoustic drum engine.
// DefaultStudioParams keeps the legacy drum engine bit-for-bit identical.
func (k *Kit) SetStudio(p StudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.IsLegacy() {
		k.studio = studioKit{}
		return nil
	}
	s := &k.studio
	*s = studioKit{}
	s.active = true
	s.params = p
	prof := p.Kit
	if prof == KitLegacy {
		prof = KitStudio
	}
	s.profile = studioKitProfiles[prof]
	s.rate = k.rate
	s.fadeFrames = max(1, int(k.rate/1000.0))

	fs := k.rate
	if prof >= KitTrap {
		s.modern = true
		mk := int(prof - KitTrap)
		s.roomHPPole = detmath.Exp(float64(-2*math.Pi) * (modernRoomHPHz[mk] / fs))
		eScale := modernRoomEarlyScale[mk]
		for i, ms := range studioRoomTapMS {
			tap := int(float64(float64(ms*eScale)*fs) / 1000.0)
			if tap < 1 {
				tap = 1
			}
			if tap >= studioRoomEarlyMax {
				tap = studioRoomEarlyMax - 1
			}
			s.earlyTaps[i] = tap
		}
		tightScale := 1.45 - float64(0.85*p.Tightness)
		roomDecay := float64(s.profile.roomSec * (0.65 + float64(0.75*p.Room)))
		if roomDecay < 0.14 {
			roomDecay = 0.14
		}
		for i, base := range modernRoomFDNBase[mk] {
			ln := int(float64(float64(base)*fs) / 48000.0)
			if ln < 64 {
				ln = 64
			}
			if ln >= studioRoomFDNMax {
				ln = studioRoomFDNMax - 1
			}
			s.fdnLen[i] = ln
			s.fdnGain[i] = detmath.Pow(10.0, float64(-3*float64(ln))/float64(roomDecay*fs))
		}
		dampCut := float64(s.profile.roomDampHz * (0.65 + float64(0.70*p.Tone)))
		s.fdnDampA = 1.0 - detmath.Exp(float64(-2*math.Pi)*(min(dampCut, float64(0.42*fs))/fs))
		s.roomMix = float64(s.profile.roomMixBase * float64(p.Room*1.9))

		s.punchFastA = 1.0 - detmath.Exp(-1.0/float64(0.0025*fs))
		s.punchSlowA = 1.0 - detmath.Exp(-1.0/float64(0.032*fs))
		s.punchMix = float64(p.Punch * 0.55)
		s.satDrive = 1.15 + float64(0.85*p.Punch)
		if prof == KitLoFi {
			s.satDrive += 0.25
		}
		s.satNorm = min(0.95, 0.88/detmath.Tanh(s.satDrive))

		shelfDB := float64((p.Tone - 0.5) * 9.0)
		s.toneL.setHighShelf(3200.0, shelfDB, fs)
		s.toneR.setHighShelf(3200.0, shelfDB, fs)

		if prof == KitLoFi {
			s.lofiBusLP = true
			lpHz := 7400.0 + float64(2400.0*(p.Tone-0.5))
			if lpHz < 5200.0 {
				lpHz = 5200.0
			}
			if lpHz > 9600.0 {
				lpHz = 9600.0
			}
			s.lofiLPL.setLowpass(lpHz, 0.7071067811865476, fs)
			s.lofiLPR.setLowpass(lpHz, 0.7071067811865476, fs)
		}

		s.dcPole = detmath.Exp(float64(-2*math.Pi) * (15.0 / fs))
		s.bleedCross = float64(0.18 * (1.0 - float64(0.60*p.Width)))
		if prof == KitTrap || prof == KitClub {
			s.bleedCross = float64(0.10 * (1.0 - float64(0.75*p.Width)))
		}
		s.outTrim = float64(s.profile.outTrim * (0.94 + float64(0.12*tightScale)))
		return nil
	}
	// Room HPF at 120 Hz removes sub energy from room mics so kick stays tight & mono.
	s.roomHPPole = detmath.Exp(float64(-2*math.Pi) * (120.0 / fs))
	for i, ms := range studioRoomTapMS {
		tap := int(float64(ms*fs) / 1000.0)
		if tap < 1 {
			tap = 1
		}
		if tap >= studioRoomEarlyMax {
			tap = studioRoomEarlyMax - 1
		}
		s.earlyTaps[i] = tap
	}
	tightScale := 1.45 - float64(0.85*p.Tightness)
	roomDecay := s.profile.roomSec * (0.65 + float64(0.75*p.Room))
	if roomDecay < 0.14 {
		roomDecay = 0.14
	}
	for i, base := range studioRoomFDNBase {
		ln := int(float64(float64(base)*fs) / 48000.0)
		if ln < 64 {
			ln = 64
		}
		if ln >= studioRoomFDNMax {
			ln = studioRoomFDNMax - 1
		}
		s.fdnLen[i] = ln
		s.fdnGain[i] = detmath.Pow(10.0, float64(-3*float64(ln))/float64(roomDecay*fs))
	}
	dampCut := s.profile.roomDampHz * (0.65 + float64(0.70*p.Tone))
	s.fdnDampA = 1.0 - detmath.Exp(float64(-2*math.Pi)*(min(dampCut, float64(0.42*fs))/fs))
	s.roomMix = float64(s.profile.roomMixBase * float64(p.Room*1.9))

	// Parallel transient lift & console warmth.
	s.punchFastA = 1.0 - detmath.Exp(-1.0/float64(0.0025*fs))
	s.punchSlowA = 1.0 - detmath.Exp(-1.0/float64(0.032*fs))
	s.punchMix = float64(p.Punch * 0.55)
	s.satDrive = 1.15 + float64(0.85*p.Punch)
	s.satNorm = 0.88 / detmath.Tanh(s.satDrive)

	// Overhead brightness high-shelf tilt around 3.2 kHz.
	shelfDB := float64((p.Tone - 0.5) * 9.0)
	s.toneL.setHighShelf(3200.0, shelfDB, fs)
	s.toneR.setHighShelf(3200.0, shelfDB, fs)

	s.dcPole = detmath.Exp(float64(-2*math.Pi) * (15.0 / fs))
	s.bleedCross = 0.22 * (1.0 - float64(0.55*p.Width))
	// Slight trim adjustment so tight kits remain punchy without losing headroom.
	s.outTrim = s.profile.outTrim * (0.94 + float64(0.12*tightScale))
	return nil
}

func (k *Kit) studioActive() bool {
	return k.studio.active
}

func (k *Kit) studioReset() {
	s := &k.studio
	s.strikes = [LaneCount]studioStrike{}
	s.oldStrikes = [LaneCount]studioStrike{}
	s.fadeLeft = [LaneCount]int{}
	s.seq = [LaneCount]uint32{}
	s.roomHPInL, s.roomHPInR, s.roomHPOutL, s.roomHPOutR = 0, 0, 0, 0
	clear(s.earlyBufL[:])
	clear(s.earlyBufR[:])
	s.earlyPos = 0
	for i := range s.fdnBuf {
		clear(s.fdnBuf[i][:])
		s.fdnPos[i] = 0
		s.fdnLP[i] = 0
	}
	s.punchFastL, s.punchFastR, s.punchSlowL, s.punchSlowR = 0, 0, 0, 0
	s.toneL.reset()
	s.toneR.reset()
	s.lofiLPL.reset()
	s.lofiLPR.reset()
	s.dcInL, s.dcInR, s.dcOutL, s.dcOutR = 0, 0, 0, 0
}

func (k *Kit) studioChokeStrike(lane Lane) {
	st := &k.studio.strikes[lane]
	if st.active && st.chokeLeft == 0 {
		choke := max(1, int(float64(0.008*k.studio.rate)))
		st.chokeFrames = choke
		st.chokeLeft = choke
	}
}

func (k *Kit) studioRelease(lane Lane) {
	if lane >= LaneCount {
		return
	}
	k.studioChokeStrike(lane)
}

func (k *Kit) studioHit(lane Lane, velocity uint8, accent bool) {
	if velocity == 0 || lane >= LaneCount {
		return
	}
	if k.studio.modern {
		k.studioHitModern(lane, velocity, accent)
		return
	}
	s := &k.studio
	prof := &s.profile
	v := &k.lanes[lane]
	def := DefaultParams(lane)
	fs := s.rate

	// Smoothly choke open hat on closed hat strike.
	if lane == CH {
		k.studioChokeStrike(OH)
	}

	if s.strikes[lane].active {
		s.oldStrikes[lane] = s.strikes[lane]
		s.fadeLeft[lane] = s.fadeFrames
	}

	variation := s.seq[lane] & 3
	s.seq[lane]++
	jitter := [4]float64{-0.75, 0.25, 0.75, -0.25}[variation]

	st := &s.strikes[lane]
	*st = studioStrike{active: true, variation: variation}
	st.rng = k.seed ^ uint32(lane+1)*0x9e3779b9 ^ (variation+1)*0x85ebca6b ^ s.seq[lane]*0x27d4eb2d
	if st.rng == 0 {
		st.rng = 0x6d2b79f5
	}

	st.accentGain = 1.0
	if accent {
		velocity = 127
		st.accentGain = 1.25
	}
	vel := float64(min(velocity, 127)) / 127.0
	st.vel = detmath.Pow(vel, 1.35)
	st.hardness = vel * vel

	// Compute authored per-lane tune and decay ratios relative to defaults.
	tuneRatio := v.params.Tune / def.Tune
	decayRatio := v.params.Decay / def.Decay
	tightScale := 1.45 - float64(0.85*s.params.Tightness)
	pitchJitter := 1.0 + float64(0.004*jitter)
	tuneEff := float64(tuneRatio * pitchJitter)
	decEff := float64(decayRatio * tightScale)
	if decEff < 0.22 {
		decEff = 0.22
	}

	switch lane {
	case BD:
		f0 := float64(prof.kickHz * tuneEff)
		if f0 < 36 {
			f0 = 36
		}
		if f0 > 130 {
			f0 = 130
		}
		st.freqBase = f0
		st.pitchFast = 2.6 + float64(1.0*st.hardness)
		st.pitchSlow = 0.42
		st.fastDec = detmath.Exp(-1.0 / float64(0.015*fs))
		st.slowDec = detmath.Exp(-1.0 / float64(0.048*fs))
		st.bodyAmp = 0.92 * st.vel
		bTau := float64(prof.kickDecay * decEff)
		st.bodyDec = detmath.Exp(-1.0 / float64(bTau*fs))
		// Shell knock around 110 Hz adds chest punch.
		st.knockAmp = 0.24 * st.vel
		st.knockDec = detmath.Exp(-1.0 / float64(0.028*fs))
		// Dual-band leather/wood beater transient.
		st.clickAmp = float64(prof.kickClick*st.vel) * (0.35 + float64(0.65*st.hardness))
		st.clickDec = detmath.Exp(-1.0 / float64(0.0055*fs))
		clickHz := 1800.0 + float64(2400.0*st.hardness)
		st.bp0.setBandpass(clickHz, 0.95, fs)
		st.bp1.setBandpass(3800.0+float64(1800.0*st.hardness), 1.2, fs)
		// Subtle 300 Hz mud scoop keeps kick clean and modern.
		st.notch.setPeaking(300.0, 1.4, -4.5, fs)
		st.maxAge = int(float64(bTau*7.0) * fs)

	case SD:
		f0 := float64(prof.snareHz * tuneEff)
		// 5 resonant maple/brass shell + membrane modes.
		ratios := [5]float64{1.0, 1.5933, 2.1355, 2.6531, 3.155}
		weights := [5]float64{0.52, 0.30, 0.20 * (0.5 + float64(0.5*prof.snareRing)), 0.14, 0.10}
		baseTau := float64(prof.snareDecay * decEff)
		st.modeCount = 5
		for i := 0; i < 5; i++ {
			freq := float64(f0 * ratios[i])
			if freq >= float64(0.42*fs) {
				continue
			}
			tau := baseTau / (1.0 + float64(0.42*float64(i)))
			if i == 0 {
				tau = baseTau * 0.78
			}
			rho := detmath.Exp(-1.0 / float64(tau*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{
				x: float64(weights[i] * st.vel),
				y: 0,
				c: cs,
				s: sn,
				r: rho,
			}
		}
		st.bendEnv = 0.08 + float64(0.08*st.hardness)
		st.bendDec = detmath.Exp(-1.0 / float64(0.009*fs))
		// Crisp 1.1 ms hickory stick-head crack impulse.
		st.stickAmp = 0.62 * st.vel * (0.35 + float64(0.65*st.hardness))
		st.stickDec = detmath.Exp(-1.0 / float64(0.0011*fs))
		// 3-band sympathetic bottom snare-wire bed.
		wireScale := float64(prof.snareWire*st.vel) * (0.28 + float64(0.72*st.hardness))
		st.wireEnv = wireScale
		wireTau := float64(0.088*decEff) * (0.72 + float64(0.35*prof.snareWire))
		st.wireDec = detmath.Exp(-1.0 / float64(wireTau*fs))
		st.wireFollowA = 1.0 - detmath.Exp(-1.0/float64(0.0012*fs))
		st.wireGain = float64(0.28*prof.snareWire) * (0.35 + float64(0.65*st.hardness))
		st.bp0.setBandpass(1850.0, 0.9, fs)
		st.bp1.setBandpass(4650.0, 0.85, fs)
		st.bp2.setBandpass(8800.0+float64(1400.0*st.hardness), 0.75, fs)
		st.maxAge = int(float64(max(baseTau, wireTau)*7.5) * fs)

	case CH, OH, CB, CY:
		// B20 bronze partial ratios (10 non-harmonic metallic pairs).
		var bronzeBase float64
		var tauMetal, tauWash float64
		var hpCut, bodyHz, airHz float64
		var bright float64
		switch lane {
		case CH:
			bronzeBase = 520.0 * tuneEff
			tauMetal = 0.036 * prof.hatDecay * decEff
			tauWash = 0.044 * prof.hatDecay * decEff
			hpCut = 3200.0
			bodyHz = 5400.0
			airHz = 10400.0
			bright = prof.hatBright
			st.pingAmp = 0.28 * st.vel * (0.4 + float64(0.6*st.hardness))
			st.pingDec = detmath.Exp(-1.0 / float64(0.0012*fs))
			st.metalAmp = 0.26 * st.vel
			st.washAmp = 0.62 * st.vel * (0.35 + float64(0.65*st.hardness))
		case OH:
			bronzeBase = 485.0 * tuneEff
			tauMetal = 0.26 * prof.hatDecay * decEff
			tauWash = 0.34 * prof.hatDecay * decEff
			hpCut = 2600.0
			bodyHz = 4800.0
			airHz = 9600.0
			bright = prof.hatBright
			st.pingAmp = 0.24 * st.vel * (0.4 + float64(0.6*st.hardness))
			st.pingDec = detmath.Exp(-1.0 / float64(0.0015*fs))
			st.metalAmp = 0.28 * st.vel
			st.washAmp = 0.56 * st.vel * (0.35 + float64(0.65*st.hardness))
		case CB: // Ride bow / bell articulation
			bronzeBase = 420.0 * tuneEff
			tauMetal = 0.85 * decEff
			tauWash = 0.58 * decEff
			hpCut = 2200.0
			bodyHz = 3650.0
			airHz = 8200.0
			bright = prof.rideBright
			st.pingAmp = 0.56 * st.vel * (0.45 + float64(0.55*st.hardness))
			st.pingDec = detmath.Exp(-1.0 / float64(0.0055*fs))
			st.metalAmp = 0.32 * st.vel
			st.washAmp = 0.34 * st.vel * (0.35 + float64(0.65*st.hardness))
		case CY: // Crash cymbal
			bronzeBase = 370.0 * tuneEff
			tauMetal = prof.crashDecay * 0.85 * decEff
			tauWash = prof.crashDecay * decEff
			hpCut = 1850.0
			bodyHz = 3400.0
			airHz = 8800.0
			bright = (prof.hatBright + prof.rideBright) * 0.5
			st.pingAmp = 0.22 * st.vel
			st.pingDec = detmath.Exp(-1.0 / float64(0.003*fs))
			st.metalAmp = 0.28 * st.vel
			st.washAmp = 0.68 * st.vel * (0.35 + float64(0.65*st.hardness))
		}
		bronzeRatios := [10]float64{6.17, 7.83, 9.41, 11.27, 13.09, 15.63, 18.17, 21.43, 24.89, 28.91}
		for i := 0; i < 10; i++ {
			freq := float64(bronzeBase * bronzeRatios[i])
			maxF := float64(0.42 * fs)
			for freq > maxF {
				freq *= 0.6180339887
			}
			st.metalFreq[i] = freq / fs
			st.metalPhase[i] = float64(float64(i)*0.173) + float64(0.09*jitter)
		}
		st.metalDec = detmath.Exp(-1.0 / float64(tauMetal*fs))
		st.washDec = detmath.Exp(-1.0 / float64(tauWash*fs))
		st.hpA = 1.0 - detmath.Exp(float64(-2*math.Pi)*(min(hpCut, float64(0.35*fs))/fs))
		st.bp0.setBandpass(min(bodyHz*bright, float64(0.39*fs)), 0.78, fs)
		st.bp1.setBandpass(min(airHz*bright, float64(0.41*fs)), 0.68, fs)
		if lane == CB {
			st.bp2.setBandpass(min(3400.0*bright, float64(0.39*fs)), 3.2, fs) // ride stick-tip ping
		} else {
			st.bp2.setBandpass(min(4200.0*bright, float64(0.39*fs)), 2.8, fs) // stick tip ping
		}
		st.maxAge = int(float64(max(tauMetal, tauWash)*6.8) * fs)

	case RS:
		// Cross-stick / woody maple rim click.
		rimHz := [3]float64{660.0, 1520.0, 3350.0}
		rimW := [3]float64{0.58, 0.44, 0.28}
		rimTau := [3]float64{0.022, 0.015, 0.009}
		st.modeCount = 3
		for i := 0; i < 3; i++ {
			freq := float64(rimHz[i] * tuneEff)
			rho := detmath.Exp(-1.0 / float64(float64(rimTau[i]*decEff)*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{x: float64(rimW[i] * st.vel), y: 0, c: cs, s: sn, r: rho}
		}
		st.stickAmp = 0.55 * st.vel
		st.stickDec = detmath.Exp(-1.0 / float64(0.0009*fs))
		st.bp0.setBandpass(2400.0, 1.4, fs)
		st.maxAge = int(float64(0.18*decEff) * fs)

	case CP:
		// 5 micro-staggered natural hand-slap bursts + tight palm room tail.
		delaysMS := [5]float64{0.0, 8.2, 16.9, 24.4, 32.8}
		gains := [5]float64{0.82, 0.94, 0.88, 0.72, 0.62}
		for i := 0; i < 5; i++ {
			ms := delaysMS[i] + float64(1.1*jitter)
			if ms < 0 {
				ms = 0
			}
			st.clapTime[i] = int(float64(ms*fs) / 1000.0)
			st.clapGain[i] = float64(gains[i] * st.vel)
		}
		st.clapTail = 0.52 * st.vel
		st.clapDec = detmath.Exp(-1.0 / float64(float64(0.072*decEff)*fs))
		st.bp0.setBandpass(1180.0*tuneEff, 1.05, fs)
		st.bp1.setBandpass(2250.0*tuneEff, 1.1, fs)
		st.maxAge = int(float64(0.55*decEff) * fs)

	case LT, MT, HT:
		baseHz := 126.0
		if lane == LT {
			baseHz = 88.0
		} else if lane == HT {
			baseHz = 176.0
		}
		f0 := float64(baseHz*prof.tomScale) * tuneEff
		ratios := [5]float64{1.0, 1.5933, 2.1355, 2.6531, 2.9173}
		weights := [5]float64{0.66, 0.38, 0.26, 0.17, 0.11}
		baseTau := float64(0.32*prof.tomDecay) * decEff
		if lane == LT {
			baseTau *= 1.25
		} else if lane == HT {
			baseTau *= 0.82
		}
		st.modeCount = 5
		for i := 0; i < 5; i++ {
			freq := float64(f0 * ratios[i])
			if freq >= float64(0.42*fs) {
				continue
			}
			tau := baseTau / (1.0 + float64(0.35*float64(i)))
			rho := detmath.Exp(-1.0 / float64(tau*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{x: float64(weights[i] * st.vel), y: 0, c: cs, s: sn, r: rho}
		}
		st.bendEnv = 0.11 + float64(0.08*st.hardness)
		st.bendDec = detmath.Exp(-1.0 / float64(0.018*fs))
		st.stickAmp = 0.32 * st.vel * (0.4 + float64(0.6*st.hardness))
		st.stickDec = detmath.Exp(-1.0 / float64(0.0028*fs))
		st.wireEnv = 0.26 * st.vel * (0.35 + float64(0.65*st.hardness))
		st.wireDec = detmath.Exp(-1.0 / float64(0.016*fs))
		st.bp0.setBandpass(2100.0+float64(900.0*st.hardness), 1.1, fs)
		st.bp1.setBandpass(750.0+float64(350.0*st.hardness), 0.9, fs)
		st.notch.setPeaking(340.0, 1.3, -3.5, fs)
		st.maxAge = int(float64(baseTau*7.0) * fs)
	}
}

func (k *Kit) studioStepStrike(lane Lane, st *studioStrike) float64 {
	if !st.active {
		return 0
	}
	fs := k.studio.rate
	var out float64

	switch lane {
	case BD:
		freq := float64(st.freqBase * (1.0 + st.pitchFast + st.pitchSlow))
		st.phase0 = wrap(st.phase0 + freq/fs)
		st.phase1 = wrap(st.phase1 + float64(freq+freq)/fs)
		st.pitchFast = float64(st.pitchFast * st.fastDec)
		st.pitchSlow = float64(st.pitchSlow * st.slowDec)
		s1 := detmath.SinPi(float64(2 * st.phase0))
		s2 := float64(0.16 * detmath.SinPi(float64(2*st.phase1)))
		body := float64((s1 + s2) * st.bodyAmp)
		st.bodyAmp = float64(st.bodyAmp * st.bodyDec)
		// 110 Hz shell knock (second harmonic chest punch).
		knock := float64(detmath.SinPi(float64(2*st.phase1)) * st.knockAmp)
		st.knockAmp = float64(st.knockAmp * st.knockDec)
		// Dual-band leather/wood beater click.
		click := 0.0
		if st.clickAmp > 1e-6 {
			n := studioRand(&st.rng) * st.clickAmp
			click = float64(st.bp0.next(n)*0.65) + float64(st.bp1.next(n)*0.48)
			st.clickAmp = float64(st.clickAmp * st.clickDec)
		}
		raw := body + knock + float64(click*0.85)
		out = fastmath.Tanh(float64(st.notch.next(raw) * 1.25))

	case SD:
		var shell float64
		bend := 1.0 + st.bendEnv
		st.bendEnv = float64(st.bendEnv * st.bendDec)
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			// Apply gentle upward stick pitch bend on initial ~9 ms attack.
			c := m.c
			sn := m.s
			if st.age < 600 && bend > 1.001 {
				// Slight phase advance for crisp maple attack pitch drop.
				snBend := min(0.99, float64(sn*bend))
				x := float64(c*m.x) - float64(snBend*m.y)
				y := float64(snBend*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			} else {
				x := float64(c*m.x) - float64(sn*m.y)
				y := float64(sn*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			}
			shell += m.y
		}
		// Hickory stick-head crack impulse.
		var stick float64
		if st.stickAmp > 1e-6 {
			stick = studioRand(&st.rng) * st.stickAmp
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		// Nonlinear membrane envelope drives sympathetic bottom snare wires.
		absShell := math.Abs(shell)
		st.wireFollow += float64(st.wireFollowA * (absShell - st.wireFollow))
		wireDrive := st.wireEnv + float64(st.wireGain*st.wireFollow)
		st.wireEnv = float64(st.wireEnv * st.wireDec)
		var wires float64
		if wireDrive > 1e-6 {
			n := studioRand(&st.rng) * wireDrive
			w0 := st.bp0.next(n)
			w1 := st.bp1.next(n)
			w2 := st.bp2.next(n)
			wires = float64(w0*0.44) + float64(w1*0.92) + float64(w2*0.68)
		}
		out = fastmath.Tanh(float64((float64(shell*0.60) + float64(stick*0.46) + float64(wires*1.12)) * 1.15))

	case CH, OH, CB, CY:
		var metal float64
		if st.metalAmp > 1e-6 {
			// Pairwise FM/ring-mod bronze partial cluster (no square buzzer!).
			for i := 0; i < 10; i += 2 {
				p0 := st.metalPhase[i] + st.metalFreq[i]
				if p0 >= 1.0 {
					p0 -= 1.0
				}
				p1 := st.metalPhase[i+1] + st.metalFreq[i+1]
				if p1 >= 1.0 {
					p1 -= 1.0
				}
				st.metalPhase[i] = p0
				st.metalPhase[i+1] = p1
				mod := detmath.SinPi(float64(2 * p1))
				carArg := float64(2*math.Pi*p0) + float64(1.35*mod)
				metal += detmath.Sin(carArg)
			}
			metal = float64(metal * float64(st.metalAmp*0.22))
			st.metalAmp = float64(st.metalAmp * st.metalDec)
		}
		var wash float64
		if st.washAmp > 1e-6 {
			n := studioRand(&st.rng) * st.washAmp
			w0 := st.bp0.next(n)
			w1 := st.bp1.next(n)
			wash = float64(w0*0.48) + float64(w1*0.82)
			st.washAmp = float64(st.washAmp * st.washDec)
		}
		var ping float64
		if st.pingAmp > 1e-6 {
			ping = st.bp2.next(studioRand(&st.rng) * st.pingAmp)
			st.pingAmp = float64(st.pingAmp * st.pingDec)
		}
		sum := metal + wash + ping
		// 2-pole HPF removes low-mid honk so bronze cymbals shimmer cleanly.
		st.hpState1 += float64(st.hpA * (sum - st.hpState1))
		h1 := sum - st.hpState1
		st.hpState2 += float64(st.hpA * (h1 - st.hpState2))
		out = h1 - st.hpState2

	case RS:
		var wood float64
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			x := float64(m.c*m.x) - float64(m.s*m.y)
			y := float64(m.s*m.x) + float64(m.c*m.y)
			m.x = float64(x * m.r)
			m.y = float64(y * m.r)
			wood += m.y
		}
		var click float64
		if st.stickAmp > 1e-6 {
			click = st.bp0.next(studioRand(&st.rng) * st.stickAmp)
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		out = fastmath.Tanh(float64((float64(wood*0.85) + float64(click*0.65)) * 1.1))

	case CP:
		var env float64
		for i := 0; i < 5; i++ {
			d := st.age - st.clapTime[i]
			if d >= 0 && d < 900 {
				tSec := float64(d) / fs
				env += float64(st.clapGain[i] * detmath.Exp(-tSec/0.0045))
			}
		}
		if st.age >= st.clapTime[2] {
			env += st.clapTail
			st.clapTail = float64(st.clapTail * st.clapDec)
		}
		n := studioRand(&st.rng) * env
		c0 := st.bp0.next(n)
		c1 := st.bp1.next(n)
		out = fastmath.Tanh(float64((float64(c0*0.62) + float64(c1*0.68)) * 0.95))

	case LT, MT, HT:
		var shell float64
		bend := 1.0 + st.bendEnv
		st.bendEnv = float64(st.bendEnv * st.bendDec)
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			c := m.c
			sn := m.s
			if st.age < 1800 && bend > 1.001 {
				snBend := min(0.99, float64(sn*bend))
				x := float64(c*m.x) - float64(snBend*m.y)
				y := float64(snBend*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			} else {
				x := float64(c*m.x) - float64(sn*m.y)
				y := float64(sn*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			}
			shell += m.y
		}
		var stick float64
		if st.stickAmp > 1e-6 {
			stick = st.bp0.next(studioRand(&st.rng) * st.stickAmp)
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		headNoise := 0.0
		if st.wireEnv > 1e-6 {
			headNoise = st.bp1.next(studioRand(&st.rng) * st.wireEnv)
			st.wireEnv = float64(st.wireEnv * st.wireDec)
		}
		raw := float64(shell*0.80) + float64(stick*0.58) + float64(headNoise*0.45)
		out = fastmath.Tanh(float64(st.notch.next(raw) * 1.15))
	}

	// Smooth 1.2 ms click-free attack ramp (skip for clap stagger which handles its own).
	if lane != CP && st.age < 24 {
		out = float64(out * (float64(st.age+1) / 24.0))
	}
	if st.chokeLeft > 0 {
		out = float64(out * (float64(st.chokeLeft) / float64(st.chokeFrames)))
		st.chokeLeft--
		if st.chokeLeft == 0 {
			st.active = false
		}
	}
	out = float64(out * st.accentGain)
	st.age++
	if st.age >= st.maxAge {
		st.active = false
	}
	return out
}

func (k *Kit) studioNextStereo() (float32, float32) {
	if k.studio.modern {
		return k.studioNextStereoModern()
	}
	s := &k.studio
	var dryL, dryR float64
	var roomInL, roomInR float64

	for lane := Lane(0); lane < LaneCount; lane++ {
		v := &k.lanes[lane]
		// Preserve live level/pan smoothing on every lane.
		if v.paramAlpha > 0 {
			alpha := v.paramAlpha
			v.params.Tune += float64((v.targetParams.Tune - v.params.Tune) * alpha)
			v.params.Decay += float64((v.targetParams.Decay - v.params.Decay) * alpha)
			v.level += float64((v.targetLevel - v.level) * alpha)
			v.panL += float64((v.targetPanL - v.panL) * alpha)
			v.panR += float64((v.targetPanR - v.panR) * alpha)
		}
		if !v.enabled || samplerLanesEnabled && v.sampler != nil {
			continue
		}
		sig := k.studioStepStrike(lane, &s.strikes[lane])
		if s.fadeLeft[lane] > 0 {
			old := k.studioStepStrike(lane, &s.oldStrikes[lane])
			fade := float64(s.fadeLeft[lane]) / float64(s.fadeFrames)
			sig += float64(old * fade)
			s.fadeLeft[lane]--
			if s.fadeLeft[lane] == 0 {
				s.oldStrikes[lane].active = false
			}
		}
		if sig == 0 {
			continue
		}
		scaled := float64(float64(sig*studioLaneTrim[lane]) * v.level)
		// Drummer-perspective pan scaled by Width plus any authored lane pan offset.
		pan := float64(studioLanePan[lane]*s.params.Width) + v.params.Pan
		if pan < -0.95 {
			pan = -0.95
		} else if pan > 0.95 {
			pan = 0.95
		}
		ang := float64((pan + 1.0) * (math.Pi * 0.25))
		pL, pR := detmath.Cos(ang), detmath.Sin(ang)
		sl := float64(scaled * pL)
		sr := float64(scaled * pR)
		dryL += sl
		dryR += sr
		rSend := studioRoomSend[lane]
		roomInL += float64(sl * rSend)
		roomInR += float64(sr * rSend)
	}

	// Subtle overhead stereo cross-bleed for glued acoustic coherence.
	bL := dryL + float64(dryR*s.bleedCross)
	bR := dryR + float64(dryL*s.bleedCross)

	// Sub-120 Hz HPF on stereo room mic inputs keeps kick low end punchy and mono.
	rInL := roomInL - s.roomHPInL + float64(s.roomHPPole*s.roomHPOutL)
	rInR := roomInR - s.roomHPInR + float64(s.roomHPPole*s.roomHPOutR)
	s.roomHPInL, s.roomHPOutL = roomInL, rInL
	s.roomHPInR, s.roomHPOutR = roomInR, rInR

	// 10-tap cross-coupled wooden room early reflections.
	ep := s.earlyPos
	s.earlyBufL[ep] = rInL
	s.earlyBufR[ep] = rInR
	var earlyL, earlyR float64
	for i := 0; i < studioRoomTapCount; i++ {
		idx := ep - s.earlyTaps[i]
		if idx < 0 {
			idx += studioRoomEarlyMax
		}
		g := studioRoomTapGain[i]
		if i&1 == 0 {
			earlyL += float64(s.earlyBufL[idx] * g)
			earlyR += float64(s.earlyBufR[idx] * float64(g*0.85))
		} else {
			earlyR += float64(s.earlyBufR[idx] * g)
			earlyL += float64(s.earlyBufL[idx] * float64(g*0.85))
		}
	}
	ep++
	if ep >= studioRoomEarlyMax {
		ep = 0
	}
	s.earlyPos = ep

	// 4-line Hadamard FDN wooden room tail.
	var t [4]float64
	for i := 0; i < 4; i++ {
		p := s.fdnPos[i]
		v := s.fdnBuf[i][p]
		s.fdnLP[i] += float64(s.fdnDampA * (v - s.fdnLP[i]))
		t[i] = float64(s.fdnLP[i] * s.fdnGain[i])
	}
	sumAll := t[0] + t[1] + t[2] + t[3]
	halfSum := float64(sumAll * 0.5)
	h0 := halfSum - t[0]
	h1 := halfSum - t[1]
	h2 := halfSum - t[2]
	h3 := halfSum - t[3]
	injL := float64(rInL * 0.65)
	injR := float64(rInR * 0.65)
	inputs := [4]float64{
		h0 + injL + float64(earlyL*0.28),
		h1 + injR + float64(earlyR*0.28),
		h2 - injL + float64(earlyL*0.24),
		h3 - injR + float64(earlyR*0.24),
	}
	for i := 0; i < 4; i++ {
		p := s.fdnPos[i]
		s.fdnBuf[i][p] = inputs[i]
		p++
		if p >= s.fdnLen[i] {
			p = 0
		}
		s.fdnPos[i] = p
	}
	tailL := float64((t[0] + t[2]) * 0.5)
	tailR := float64((t[1] + t[3]) * 0.5)
	wetL := float64(earlyL*0.58) + float64(tailL*0.90)
	wetR := float64(earlyR*0.58) + float64(tailR*0.90)

	mixL := bL + float64(wetL*s.roomMix)
	mixR := bR + float64(wetR*s.roomMix)

	// Parallel transient lift & gentle console tape warmth.
	absL, absR := math.Abs(mixL), math.Abs(mixR)
	s.punchFastL += float64(s.punchFastA * (absL - s.punchFastL))
	s.punchSlowL += float64(s.punchSlowA * (absL - s.punchSlowL))
	s.punchFastR += float64(s.punchFastA * (absR - s.punchFastR))
	s.punchSlowR += float64(s.punchSlowA * (absR - s.punchSlowR))
	transL := max(0.0, s.punchFastL-s.punchSlowL)
	transR := max(0.0, s.punchFastR-s.punchSlowR)
	liftL := 1.0 + float64(s.punchMix*min(1.5, float64(transL*4.0)))
	liftR := 1.0 + float64(s.punchMix*min(1.5, float64(transR*4.0)))
	mixL = float64(mixL * liftL)
	mixR = float64(mixR * liftR)

	// Overhead brightness tilt shelf.
	mixL = s.toneL.next(mixL)
	mixR = s.toneR.next(mixR)

	// Trim + soft console saturation.
	outL := float64(fastmath.Tanh(float64(mixL*s.outTrim*s.satDrive)) * s.satNorm)
	outR := float64(fastmath.Tanh(float64(mixR*s.outTrim*s.satDrive)) * s.satNorm)

	// 15 Hz DC blocker.
	dcL := outL - s.dcInL + float64(s.dcPole*s.dcOutL)
	dcR := outR - s.dcInR + float64(s.dcPole*s.dcOutR)
	s.dcInL, s.dcInR, s.dcOutL, s.dcOutR = outL, outR, dcL, dcR

	return float32(subnormal.Flush64(dcL)), float32(subnormal.Flush64(dcR))
}

func (k *Kit) studioFlushSubnormals() {
	s := &k.studio
	s.roomHPOutL = subnormal.Flush64(s.roomHPOutL)
	s.roomHPOutR = subnormal.Flush64(s.roomHPOutR)
	s.dcOutL = subnormal.Flush64(s.dcOutL)
	s.dcOutR = subnormal.Flush64(s.dcOutR)
	for i := 0; i < 4; i++ {
		s.fdnLP[i] = subnormal.Flush64(s.fdnLP[i])
	}
	s.punchFastL = subnormal.Flush64(s.punchFastL)
	s.punchFastR = subnormal.Flush64(s.punchFastR)
	s.punchSlowL = subnormal.Flush64(s.punchSlowL)
	s.punchSlowR = subnormal.Flush64(s.punchSlowR)
	if s.modern {
		k.studioFlushModernSubnormals()
	}
}

func (k *Kit) studioHitModern(lane Lane, velocity uint8, accent bool) {
	s := &k.studio
	prof := &s.profile
	kitKind := s.params.Kit
	v := &k.lanes[lane]
	def := DefaultParams(lane)
	fs := s.rate

	// Smoothly choke open hat on closed hat strike.
	if lane == CH {
		k.studioChokeStrike(OH)
	}

	if s.strikes[lane].active {
		s.oldStrikes[lane] = s.strikes[lane]
		s.fadeLeft[lane] = s.fadeFrames
	}

	variation := s.seq[lane] & 3
	s.seq[lane]++
	jitter := [4]float64{-0.75, 0.25, 0.75, -0.25}[variation]

	st := &s.strikes[lane]
	*st = studioStrike{active: true, variation: variation}
	st.rng = k.seed ^ uint32(lane+1)*0x9e3779b9 ^ (variation+1)*0x85ebca6b ^ s.seq[lane]*0x27d4eb2d
	if st.rng == 0 {
		st.rng = 0x6d2b79f5
	}

	st.accentGain = 1.0
	if accent {
		velocity = 127
		st.accentGain = 1.25
	}
	vel := float64(min(velocity, 127)) / 127.0
	st.vel = detmath.Pow(vel, 1.35)
	st.hardness = float64(vel * vel)
	st.fadeOutFrames = max(1, int(float64(0.016*fs)))

	tuneRatio := v.params.Tune / def.Tune
	decayRatio := v.params.Decay / def.Decay
	tightScale := 1.45 - float64(0.85*s.params.Tightness)
	jitterScale := 0.004
	if lane == BD {
		if kitKind == KitTrap || kitKind == KitClub {
			jitterScale = 0.0008
		} else {
			jitterScale = 0.0022
		}
	}
	pitchJitter := 1.0 + float64(jitterScale*jitter)
	tuneEff := float64(tuneRatio * pitchJitter)
	decEff := float64(decayRatio * tightScale)
	if decEff < 0.22 {
		decEff = 0.22
	}

	switch lane {
	case BD:
		f0 := float64(prof.kickHz * tuneEff)
		if f0 < 36 {
			f0 = 36
		}
		if f0 > 130 {
			f0 = 130
		}
		st.freqBase = f0
		bTau := float64(prof.kickDecay * decEff)
		if kitKind == KitTrap {
			// Give 808 sub sustain an expressive, wide tightness control range.
			bdTight := 1.65 - float64(1.20*s.params.Tightness)
			bdDecEff := float64(decayRatio * bdTight)
			if bdDecEff < 0.22 {
				bdDecEff = 0.22
			}
			bTau = float64(prof.kickDecay * bdDecEff)
		}
		st.bodyDec = detmath.Exp(-1.0 / float64(bTau*fs))
		st.maxAge = int(float64(bTau*7.8) * fs)

		switch kitKind {
		case KitTrap:
			// Deep musical 808 sub-boom with punchy attack & warm 2nd/3rd harmonics.
			st.pitchFast = 2.4 + float64(0.95*st.hardness)
			st.pitchSlow = 0.28
			st.fastDec = detmath.Exp(-1.0 / float64(0.0085*fs))
			st.slowDec = detmath.Exp(-1.0 / float64(0.025*fs))
			st.bodyAmp = float64(0.94 * st.vel)
			st.harm2Amp = float64(float64(0.24*st.vel) * (0.75 + float64(0.35*st.hardness)))
			st.harm2Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.78)*fs))
			st.harm3Amp = float64(float64(0.14*st.vel) * (0.65 + float64(0.45*st.hardness)))
			st.harm3Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.62)*fs))
			st.knockAmp = float64(0.28 * st.vel)
			st.knockDec = detmath.Exp(-1.0 / float64(0.018*fs))
			st.clickAmp = float64(float64(prof.kickClick*st.vel) * (0.35 + float64(0.65*st.hardness)))
			st.clickDec = detmath.Exp(-1.0 / float64(0.0028*fs))
			st.bp0.setBandpass(1350.0+float64(900.0*st.hardness), 0.95, fs)
			st.bp1.setBandpass(3100.0+float64(1100.0*st.hardness), 1.15, fs)
			st.notch.setPeaking(280.0, 1.3, -2.5, fs)
			st.bdDrive = 1.48

		case KitClub:
			// Punchy 909-style club kick: assertive fast pitch drop + crisp click transient.
			st.pitchFast = 4.2 + float64(1.25*st.hardness)
			st.pitchSlow = 0.52
			st.fastDec = detmath.Exp(-1.0 / float64(0.0095*fs))
			st.slowDec = detmath.Exp(-1.0 / float64(0.028*fs))
			st.bodyAmp = float64(0.94 * st.vel)
			st.harm2Amp = float64(0.14 * st.vel)
			st.harm2Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.65)*fs))
			st.harm3Amp = float64(0.06 * st.vel)
			st.harm3Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.45)*fs))
			st.knockAmp = float64(0.30 * st.vel)
			st.knockDec = detmath.Exp(-1.0 / float64(0.022*fs))
			st.clickAmp = float64(float64(prof.kickClick*st.vel) * (0.40 + float64(0.60*st.hardness)))
			st.clickDec = detmath.Exp(-1.0 / float64(0.0032*fs))
			st.bp0.setBandpass(2350.0+float64(1600.0*st.hardness), 1.0, fs)
			st.bp1.setBandpass(4900.0+float64(1600.0*st.hardness), 1.2, fs)
			st.notch.setPeaking(265.0, 1.35, -4.5, fs)
			st.bdDrive = 1.42

		case KitLoFi:
			// Warm woody muted vintage kick with soft felt beater & low-mid warmth.
			st.pitchFast = 1.65 + float64(0.55*st.hardness)
			st.pitchSlow = 0.32
			st.fastDec = detmath.Exp(-1.0 / float64(0.016*fs))
			st.slowDec = detmath.Exp(-1.0 / float64(0.040*fs))
			st.bodyAmp = float64(0.90 * st.vel)
			st.harm2Amp = float64(0.22 * st.vel)
			st.harm2Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.72)*fs))
			st.harm3Amp = float64(0.08 * st.vel)
			st.harm3Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.50)*fs))
			st.knockAmp = float64(0.32 * st.vel)
			st.knockDec = detmath.Exp(-1.0 / float64(0.032*fs))
			st.clickAmp = float64(float64(prof.kickClick*st.vel) * (0.45 + float64(0.55*st.hardness)))
			st.clickDec = detmath.Exp(-1.0 / float64(0.0085*fs))
			st.bp0.setBandpass(880.0+float64(550.0*st.hardness), 0.85, fs)
			st.bp1.setBandpass(1850.0+float64(700.0*st.hardness), 1.0, fs)
			st.notch.setPeaking(175.0, 1.1, 1.8, fs)
			st.bdDrive = 1.32

		case KitCinematic:
			// Massive deep taiko / concert bass drum with leather skin overtones & heavy mallet thud.
			st.pitchFast = 1.15 + float64(0.45*st.hardness)
			st.pitchSlow = 0.20
			st.fastDec = detmath.Exp(-1.0 / float64(0.024*fs))
			st.slowDec = detmath.Exp(-1.0 / float64(0.055*fs))
			st.bodyAmp = float64(0.88 * st.vel)
			st.harm2Amp = float64(0.16 * st.vel)
			st.harm2Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.60)*fs))
			st.harm3Amp = float64(0.08 * st.vel)
			st.harm3Dec = detmath.Exp(-1.0 / float64(float64(bTau*0.42)*fs))
			st.useSkinModes = true
			st.modeCount = 3
			skinRatios := [3]float64{1.5933, 2.1355, 2.6531}
			skinWeights := [3]float64{0.26, 0.18, 0.12}
			skinTauScale := [3]float64{0.58, 0.42, 0.30}
			for i := 0; i < 3; i++ {
				freq := float64(f0 * skinRatios[i])
				if freq >= float64(0.42*fs) {
					continue
				}
				tau := float64(bTau * skinTauScale[i])
				rho := detmath.Exp(-1.0 / float64(tau*fs))
				sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
				st.modes[i] = studioMode{
					x: float64(skinWeights[i] * st.vel),
					y: 0,
					c: cs,
					s: sn,
					r: rho,
				}
			}
			st.sideGain = float64(0.28 * s.params.Width)
			st.knockAmp = float64(0.26 * st.vel)
			st.knockDec = detmath.Exp(-1.0 / float64(0.042*fs))
			st.clickAmp = float64(float64(prof.kickClick*st.vel) * (0.45 + float64(0.55*st.hardness)))
			st.clickDec = detmath.Exp(-1.0 / float64(0.013*fs))
			st.bp0.setBandpass(420.0+float64(260.0*st.hardness), 0.80, fs)
			st.bp1.setBandpass(1220.0+float64(550.0*st.hardness), 0.95, fs)
			st.notch.setPeaking(260.0, 1.2, -2.0, fs)
			st.bdDrive = 1.28
		}

	case SD:
		f0 := float64(prof.snareHz * tuneEff)
		ratios := [5]float64{1.0, 1.5933, 2.1355, 2.6531, 3.155}
		weights := [5]float64{0.52, 0.30, 0.20, 0.14, 0.10}
		baseTau := float64(prof.snareDecay * decEff)
		var wireTau, bendTau, stickTau float64
		var bp0Hz, bp1Hz, bp2Hz float64
		st.sdWire2Weight = 0.68

		switch kitKind {
		case KitTrap:
			ratios = [5]float64{1.0, 1.56, 2.08, 2.62, 3.12}
			weights = [5]float64{0.66, 0.28, 0.14, 0.10, 0.07}
			st.bendEnv = 0.14 + float64(0.10*st.hardness)
			bendTau = 0.0065
			st.stickAmp = float64(float64(0.72*st.vel) * (0.35 + float64(0.65*st.hardness)))
			stickTau = 0.00085
			wireTau = float64(0.064 * decEff)
			bp0Hz, bp1Hz, bp2Hz = 2100.0, 5400.0, 9800.0+float64(1200.0*st.hardness)
			st.sdDrive = 1.24

		case KitClub:
			ratios = [5]float64{1.0, 1.827, 2.34, 2.91, 3.45}
			weights = [5]float64{0.60, 0.34, 0.16, 0.10, 0.06}
			st.bendEnv = 0.12 + float64(0.09*st.hardness)
			bendTau = 0.0070
			st.stickAmp = float64(float64(0.68*st.vel) * (0.35 + float64(0.65*st.hardness)))
			stickTau = 0.00095
			wireTau = float64(0.105 * decEff)
			bp0Hz, bp1Hz, bp2Hz = 1950.0, 4900.0, 9400.0+float64(1200.0*st.hardness)
			st.sdDrive = 1.22

		case KitLoFi:
			ratios = [5]float64{1.0, 1.54, 2.02, 2.52, 2.98}
			weights = [5]float64{0.72, 0.32, 0.12, 0.06, 0.04}
			st.bendEnv = 0.07 + float64(0.06*st.hardness)
			bendTau = 0.010
			st.stickAmp = float64(float64(0.46*st.vel) * (0.45 + float64(0.55*st.hardness)))
			stickTau = 0.0020
			wireTau = float64(0.068 * decEff)
			bp0Hz, bp1Hz, bp2Hz = 1150.0, 2750.0, 5200.0+float64(600.0*st.hardness)
			st.sdWire2Weight = 0.34
			st.sdDrive = 1.38

		case KitCinematic:
			weights = [5]float64{0.58, 0.36, 0.28, 0.20, 0.14}
			st.bendEnv = 0.09 + float64(0.08*st.hardness)
			bendTau = 0.011
			st.stickAmp = float64(float64(0.60*st.vel) * (0.35 + float64(0.65*st.hardness)))
			stickTau = 0.0014
			wireTau = float64(0.135 * decEff)
			bp0Hz, bp1Hz, bp2Hz = 1600.0, 4100.0, 8200.0+float64(1100.0*st.hardness)
			st.sdDrive = 1.18
			st.sideGain = float64(0.16 * s.params.Width)
		}

		st.modeCount = 5
		for i := 0; i < 5; i++ {
			freq := float64(f0 * ratios[i])
			if freq >= float64(0.42*fs) {
				continue
			}
			tau := baseTau / (1.0 + float64(0.42*float64(i)))
			if i == 0 {
				tau = float64(baseTau * 0.80)
			}
			rho := detmath.Exp(-1.0 / float64(tau*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{
				x: float64(weights[i] * st.vel),
				y: 0,
				c: cs,
				s: sn,
				r: rho,
			}
		}
		st.bendDec = detmath.Exp(-1.0 / float64(bendTau*fs))
		st.stickDec = detmath.Exp(-1.0 / float64(stickTau*fs))
		wireScale := float64(float64(prof.snareWire*st.vel) * (0.28 + float64(0.72*st.hardness)))
		st.wireEnv = wireScale
		st.wireDec = detmath.Exp(-1.0 / float64(wireTau*fs))
		st.wireFollowA = 1.0 - detmath.Exp(-1.0/float64(0.0012*fs))
		st.wireGain = float64(float64(0.28*prof.snareWire) * (0.35 + float64(0.65*st.hardness)))
		st.bp0.setBandpass(min(bp0Hz, float64(0.40*fs)), 0.9, fs)
		st.bp1.setBandpass(min(bp1Hz, float64(0.40*fs)), 0.85, fs)
		st.bp2.setBandpass(min(bp2Hz, float64(0.41*fs)), 0.75, fs)
		st.maxAge = int(float64(max(baseTau, wireTau)*7.5) * fs)

	case CH, OH, CB, CY:
		// KitTrap CB: tuned 808-style pitched metallic cowbell / perk (alias-free odd harmonics).
		if kitKind == KitTrap && lane == CB {
			st.cbMode = true
			f0 := float64(540.0 * tuneEff)
			f1 := float64(800.0 * tuneEff)
			maxF := float64(0.41 * fs)
			if f0 > maxF {
				f0 = maxF
			}
			if f1 > maxF {
				f1 = maxF
			}
			st.cbFreq0 = f0 / fs
			st.cbFreq1 = f1 / fs
			if float64(3.0*f0) < maxF {
				st.cbHarm3Mask0 = 0.3333333333333333
			}
			if float64(5.0*f0) < maxF {
				st.cbHarm5Mask0 = 0.20
			}
			if float64(3.0*f1) < maxF {
				st.cbHarm3Mask1 = 0.3333333333333333
			}
			if float64(5.0*f1) < maxF {
				st.cbHarm5Mask1 = 0.20
			}
			st.cbSnapAmp = float64(0.72 * st.vel)
			st.cbSnapDec = detmath.Exp(-1.0 / float64(0.012*fs))
			tauTail := float64(0.15 * decEff)
			st.metalAmp = float64(0.56 * st.vel)
			st.metalDec = detmath.Exp(-1.0 / float64(tauTail*fs))
			st.bp0.setBandpass(min(float64(740.0*tuneEff), float64(0.39*fs)), 2.2, fs)
			st.bp1.setBandpass(min(float64(2400.0*tuneEff), float64(0.40*fs)), 1.6, fs)
			st.maxAge = int(float64(tauTail*7.5) * fs)
			return
		}

		var bronzeBase float64
		var tauMetal, tauWash float64
		var hpCut, bodyHz, airHz, pingHz, pingQ float64
		st.fmIndex = 1.18
		pingQ = 2.8

		switch kitKind {
		case KitTrap:
			st.fmIndex = 0.94
			switch lane {
			case CH:
				bronzeBase = float64(590.0 * tuneEff)
				tauMetal = float64(0.022 * decEff)
				tauWash = float64(0.026 * decEff)
				hpCut, bodyHz, airHz, pingHz = 4800.0, 6800.0, 11200.0, 5200.0
				st.pingAmp = float64(float64(0.30*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0008*fs))
				st.metalAmp = float64(0.28 * st.vel)
				st.washAmp = float64(float64(0.62*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case OH:
				bronzeBase = float64(550.0 * tuneEff)
				tauMetal = float64(0.16 * decEff)
				tauWash = float64(0.21 * decEff)
				hpCut, bodyHz, airHz, pingHz = 3900.0, 6200.0, 10800.0, 4800.0
				st.pingAmp = float64(float64(0.24*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0012*fs))
				st.metalAmp = float64(0.30 * st.vel)
				st.washAmp = float64(float64(0.58*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case CY:
				bronzeBase = float64(410.0 * tuneEff)
				tauMetal = float64(1.05 * decEff)
				tauWash = float64(1.25 * decEff)
				hpCut, bodyHz, airHz, pingHz = 2600.0, 4200.0, 10200.0, 4400.0
				st.pingAmp = float64(0.22 * st.vel)
				st.pingDec = detmath.Exp(-1.0 / float64(0.0025*fs))
				st.metalAmp = float64(0.28 * st.vel)
				st.washAmp = float64(float64(0.66*st.vel) * (0.35 + float64(0.65*st.hardness)))
			}

		case KitClub:
			st.fmIndex = 1.28
			switch lane {
			case CH:
				bronzeBase = float64(580.0 * tuneEff)
				tauMetal = float64(0.034 * decEff)
				tauWash = float64(0.042 * decEff)
				hpCut, bodyHz, airHz, pingHz = 4200.0, 6200.0, 11400.0, 4800.0
				st.pingAmp = float64(float64(0.32*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0011*fs))
				st.metalAmp = float64(0.34 * st.vel)
				st.washAmp = float64(float64(0.64*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case OH:
				bronzeBase = float64(530.0 * tuneEff)
				tauMetal = float64(0.25 * decEff)
				tauWash = float64(0.32 * decEff)
				hpCut, bodyHz, airHz, pingHz = 3500.0, 5800.0, 11200.0, 4500.0
				st.fmIndex = 1.32
				st.pingAmp = float64(float64(0.26*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0014*fs))
				st.metalAmp = float64(0.38 * st.vel)
				st.washAmp = float64(float64(0.62*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case CB: // Bright 909 club ride
				bronzeBase = float64(470.0 * tuneEff)
				tauMetal = float64(0.72 * decEff)
				tauWash = float64(0.50 * decEff)
				hpCut, bodyHz, airHz, pingHz = 2800.0, 4400.0, 9800.0, 4200.0
				pingQ = 3.0
				st.pingAmp = float64(float64(0.58*st.vel) * (0.45 + float64(0.55*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0048*fs))
				st.metalAmp = float64(0.36 * st.vel)
				st.washAmp = float64(float64(0.38*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case CY: // Bright driving 909 crash
				bronzeBase = float64(400.0 * tuneEff)
				tauMetal = float64(1.30 * decEff)
				tauWash = float64(1.55 * decEff)
				hpCut, bodyHz, airHz, pingHz = 2400.0, 4100.0, 10200.0, 4300.0
				st.pingAmp = float64(0.24 * st.vel)
				st.pingDec = detmath.Exp(-1.0 / float64(0.0028*fs))
				st.metalAmp = float64(0.32 * st.vel)
				st.washAmp = float64(float64(0.68*st.vel) * (0.35 + float64(0.65*st.hardness)))
			}

		case KitLoFi:
			// Dark, brushed/dusty bronze cymbals with vintage ~7.4 kHz rolloff & warm tape saturation.
			st.fmIndex = 1.04
			st.useLP = true
			st.lpA = 1.0 - detmath.Exp(float64(-2*math.Pi)*(min(7400.0, float64(0.38*fs))/fs))
			st.cymTapeSat = 1.28
			switch lane {
			case CH:
				bronzeBase = float64(440.0 * tuneEff)
				tauMetal = float64(0.032 * decEff)
				tauWash = float64(0.038 * decEff)
				hpCut, bodyHz, airHz, pingHz = 2100.0, 3400.0, 6100.0, 3100.0
				st.pingAmp = float64(float64(0.16*st.vel) * (0.45 + float64(0.55*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0018*fs))
				st.metalAmp = float64(0.24 * st.vel)
				st.washAmp = float64(float64(0.60*st.vel) * (0.40 + float64(0.60*st.hardness)))
			case OH:
				bronzeBase = float64(410.0 * tuneEff)
				tauMetal = float64(0.21 * decEff)
				tauWash = float64(0.26 * decEff)
				hpCut, bodyHz, airHz, pingHz = 1750.0, 3100.0, 5800.0, 2850.0
				st.pingAmp = float64(float64(0.14*st.vel) * (0.45 + float64(0.55*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0022*fs))
				st.metalAmp = float64(0.26 * st.vel)
				st.washAmp = float64(float64(0.56*st.vel) * (0.40 + float64(0.60*st.hardness)))
			case CB:
				bronzeBase = float64(360.0 * tuneEff)
				tauMetal = float64(0.68 * decEff)
				tauWash = float64(0.46 * decEff)
				hpCut, bodyHz, airHz, pingHz = 1500.0, 2850.0, 5600.0, 2600.0
				pingQ = 2.6
				st.pingAmp = float64(float64(0.42*st.vel) * (0.45 + float64(0.55*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0065*fs))
				st.metalAmp = float64(0.30 * st.vel)
				st.washAmp = float64(float64(0.34*st.vel) * (0.40 + float64(0.60*st.hardness)))
			case CY:
				bronzeBase = float64(320.0 * tuneEff)
				tauMetal = float64(1.05 * decEff)
				tauWash = float64(1.25 * decEff)
				hpCut, bodyHz, airHz, pingHz = 1400.0, 2700.0, 5700.0, 2700.0
				st.pingAmp = float64(0.16 * st.vel)
				st.pingDec = detmath.Exp(-1.0 / float64(0.0040*fs))
				st.metalAmp = float64(0.26 * st.vel)
				st.washAmp = float64(float64(0.62*st.vel) * (0.40 + float64(0.60*st.hardness)))
			}

		case KitCinematic:
			st.fmIndex = 1.24
			switch lane {
			case CH:
				bronzeBase = float64(490.0 * tuneEff)
				tauMetal = float64(0.042 * decEff)
				tauWash = float64(0.052 * decEff)
				hpCut, bodyHz, airHz, pingHz = 3000.0, 5000.0, 9600.0, 4100.0
				st.pingAmp = float64(float64(0.26*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0014*fs))
				st.metalAmp = float64(0.28 * st.vel)
				st.washAmp = float64(float64(0.58*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case OH:
				bronzeBase = float64(455.0 * tuneEff)
				tauMetal = float64(0.30 * decEff)
				tauWash = float64(0.38 * decEff)
				hpCut, bodyHz, airHz, pingHz = 2400.0, 4500.0, 9100.0, 3800.0
				st.pingAmp = float64(float64(0.22*st.vel) * (0.4 + float64(0.6*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.0018*fs))
				st.metalAmp = float64(0.30 * st.vel)
				st.washAmp = float64(float64(0.56*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case CB: // Expansive orchestral suspended cymbal wash
				bronzeBase = float64(350.0 * tuneEff)
				tauMetal = float64(1.45 * decEff)
				tauWash = float64(1.75 * decEff)
				hpCut, bodyHz, airHz, pingHz = 1450.0, 3100.0, 7800.0, 3000.0
				pingQ = 2.0
				st.bloomFrames = max(1, int(float64(0.018*fs)))
				st.sideGain = float64(0.38 * s.params.Width)
				st.pingAmp = float64(float64(0.24*st.vel) * (0.45 + float64(0.55*st.hardness)))
				st.pingDec = detmath.Exp(-1.0 / float64(0.014*fs))
				st.metalAmp = float64(0.34 * st.vel)
				st.washAmp = float64(float64(0.64*st.vel) * (0.35 + float64(0.65*st.hardness)))
			case CY: // Expansive orchestral crash / piatti bloom
				bronzeBase = float64(320.0 * tuneEff)
				tauMetal = float64(2.25 * decEff)
				tauWash = float64(2.65 * decEff)
				hpCut, bodyHz, airHz, pingHz = 1350.0, 2850.0, 8400.0, 3200.0
				st.fmIndex = 1.28
				st.bloomFrames = max(1, int(float64(0.006*fs)))
				st.sideGain = float64(0.42 * s.params.Width)
				st.pingAmp = float64(0.20 * st.vel)
				st.pingDec = detmath.Exp(-1.0 / float64(0.006*fs))
				st.metalAmp = float64(0.32 * st.vel)
				st.washAmp = float64(float64(0.72*st.vel) * (0.35 + float64(0.65*st.hardness)))
			}
		}

		bronzeRatios := [10]float64{6.17, 7.83, 9.41, 11.27, 13.09, 15.63, 18.17, 21.43, 24.89, 28.91}
		for i := 0; i < 10; i++ {
			freq := float64(bronzeBase * bronzeRatios[i])
			maxF := float64(0.41 * fs)
			for freq > maxF {
				freq = float64(freq * 0.6180339887)
			}
			st.metalFreq[i] = freq / fs
			st.metalPhase[i] = float64(float64(i)*0.173) + float64(0.09*jitter)
		}
		st.metalDec = detmath.Exp(-1.0 / float64(tauMetal*fs))
		st.washDec = detmath.Exp(-1.0 / float64(tauWash*fs))
		st.hpA = 1.0 - detmath.Exp(float64(-2*math.Pi)*(min(hpCut, float64(0.35*fs))/fs))
		st.bp0.setBandpass(min(bodyHz, float64(0.39*fs)), 0.78, fs)
		st.bp1.setBandpass(min(airHz, float64(0.41*fs)), 0.68, fs)
		st.bp2.setBandpass(min(pingHz, float64(0.39*fs)), pingQ, fs)
		st.maxAge = int(float64(max(tauMetal, tauWash)*6.8) * fs)

	case RS:
		rimHz := [3]float64{660.0, 1520.0, 3350.0}
		rimW := [3]float64{0.58, 0.44, 0.28}
		rimTau := [3]float64{0.022, 0.015, 0.009}
		clickHz := 2400.0
		clickTau := 0.0009
		switch kitKind {
		case KitTrap:
			rimHz = [3]float64{780.0, 1680.0, 3650.0}
			rimTau = [3]float64{0.014, 0.009, 0.005}
			clickHz, clickTau = 2850.0, 0.0006
		case KitClub:
			rimHz = [3]float64{480.0, 1650.0, 3200.0}
			rimTau = [3]float64{0.016, 0.012, 0.007}
			clickHz, clickTau = 2600.0, 0.0008
		case KitLoFi:
			rimHz = [3]float64{540.0, 1220.0, 2450.0}
			rimTau = [3]float64{0.020, 0.014, 0.008}
			clickHz, clickTau = 1650.0, 0.0014
		case KitCinematic:
			rimHz = [3]float64{720.0, 1580.0, 3100.0}
			rimW = [3]float64{0.64, 0.48, 0.30}
			rimTau = [3]float64{0.026, 0.018, 0.011}
			clickHz, clickTau = 2200.0, 0.0012
			st.sideGain = float64(0.18 * s.params.Width)
		}
		st.modeCount = 3
		for i := 0; i < 3; i++ {
			freq := float64(rimHz[i] * tuneEff)
			if freq >= float64(0.42*fs) {
				continue
			}
			rho := detmath.Exp(-1.0 / float64(float64(rimTau[i]*decEff)*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{x: float64(rimW[i] * st.vel), y: 0, c: cs, s: sn, r: rho}
		}
		st.stickAmp = float64(0.58 * st.vel)
		st.stickDec = detmath.Exp(-1.0 / float64(clickTau*fs))
		st.bp0.setBandpass(min(clickHz, float64(0.40*fs)), 1.4, fs)
		st.maxAge = int(float64(0.22*decEff) * fs)

	case CP:
		delaysMS := [5]float64{0.0, 8.2, 16.9, 24.4, 32.8}
		gains := [5]float64{0.82, 0.94, 0.88, 0.72, 0.62}
		tailTau := 0.072
		bp0Hz, bp1Hz := 1180.0, 2250.0
		st.sdDrive = 0.98
		switch kitKind {
		case KitTrap:
			// Wide layered modern hip-hop handclap.
			delaysMS = [5]float64{0.0, 6.5, 13.8, 20.5, 28.0}
			gains = [5]float64{0.86, 0.96, 0.92, 0.78, 0.68}
			tailTau = 0.068
			bp0Hz, bp1Hz = 1350.0, 2900.0
			st.sideGain = float64(0.76 * s.params.Width)
			st.sdDrive = 1.05
		case KitClub:
			// Bright driving 909 club clap.
			delaysMS = [5]float64{0.0, 9.2, 18.4, 27.6, 33.5}
			gains = [5]float64{0.88, 0.98, 0.94, 0.80, 0.72}
			tailTau = 0.088
			bp0Hz, bp1Hz = 1450.0, 3200.0
			st.sideGain = float64(0.34 * s.params.Width)
			st.sdDrive = 1.08
		case KitLoFi:
			// Warm dusty boom-bap clap.
			delaysMS = [5]float64{0.0, 7.8, 16.0, 23.5, 31.0}
			tailTau = 0.060
			bp0Hz, bp1Hz = 960.0, 1850.0
			st.sideGain = float64(0.16 * s.params.Width)
			st.sdDrive = 1.22
		case KitCinematic:
			// Wide scoring-stage ensemble clap.
			delaysMS = [5]float64{0.0, 11.5, 23.0, 35.5, 48.0}
			gains = [5]float64{0.84, 0.96, 0.92, 0.82, 0.72}
			tailTau = 0.115
			bp0Hz, bp1Hz = 1080.0, 2200.0
			st.sideGain = float64(0.50 * s.params.Width)
			st.sdDrive = 1.00
		}
		for i := 0; i < 5; i++ {
			ms := delaysMS[i] + float64(1.1*jitter)
			if ms < 0 {
				ms = 0
			}
			st.clapTime[i] = int(float64(ms*fs) / 1000.0)
			st.clapGain[i] = float64(gains[i] * st.vel)
		}
		st.clapTail = float64(0.54 * st.vel)
		st.clapDec = detmath.Exp(-1.0 / float64(float64(tailTau*decEff)*fs))
		st.bp0.setBandpass(min(float64(bp0Hz*tuneEff), float64(0.39*fs)), 1.02, fs)
		st.bp1.setBandpass(min(float64(bp1Hz*tuneEff), float64(0.40*fs)), 1.08, fs)
		st.maxAge = int(float64(float64(tailTau*7.6)*decEff) * fs)

	case LT, MT, HT:
		baseHz := 126.0
		if lane == LT {
			baseHz = 88.0
		} else if lane == HT {
			baseHz = 176.0
		}
		f0 := float64(float64(baseHz*prof.tomScale) * tuneEff)
		ratios := [5]float64{1.0, 1.5933, 2.1355, 2.6531, 2.9173}
		weights := [5]float64{0.66, 0.38, 0.26, 0.17, 0.11}
		baseTau := float64(float64(0.32*prof.tomDecay) * decEff)
		if lane == LT {
			baseTau = float64(baseTau * 1.25)
		} else if lane == HT {
			baseTau = float64(baseTau * 0.82)
		}
		bendTau := 0.018
		bp0Hz := 2100.0 + float64(900.0*st.hardness)
		bp1Hz := 750.0 + float64(350.0*st.hardness)
		st.bendEnv = 0.11 + float64(0.08*st.hardness)

		switch kitKind {
		case KitTrap:
			st.bendEnv = 0.24 + float64(0.10*st.hardness)
			bendTau = 0.020
			bp0Hz = 1750.0 + float64(700.0*st.hardness)
			bp1Hz = 620.0 + float64(260.0*st.hardness)
		case KitClub:
			st.bendEnv = 0.22 + float64(0.10*st.hardness)
			bendTau = 0.019
			bp0Hz = 2250.0 + float64(900.0*st.hardness)
			bp1Hz = 780.0 + float64(350.0*st.hardness)
		case KitLoFi:
			weights = [5]float64{0.72, 0.36, 0.20, 0.11, 0.07}
			st.bendEnv = 0.09 + float64(0.06*st.hardness)
			bendTau = 0.020
			bp0Hz = 1250.0 + float64(450.0*st.hardness)
			bp1Hz = 480.0 + float64(220.0*st.hardness)
		case KitCinematic:
			// Huge resonant orchestral floor/rack taiko & concert toms with scoring-stage stereo width.
			weights = [5]float64{0.72, 0.44, 0.30, 0.20, 0.13}
			st.bendEnv = 0.16 + float64(0.10*st.hardness)
			bendTau = 0.026
			bp0Hz = 1450.0 + float64(550.0*st.hardness)
			bp1Hz = 420.0 + float64(220.0*st.hardness)
			st.sideGain = float64(0.36 * s.params.Width)
		}

		st.modeCount = 5
		for i := 0; i < 5; i++ {
			freq := float64(f0 * ratios[i])
			if freq >= float64(0.42*fs) {
				continue
			}
			tau := baseTau / (1.0 + float64(0.35*float64(i)))
			rho := detmath.Exp(-1.0 / float64(tau*fs))
			sn, cs := detmath.Sincos(float64(float64(2*math.Pi) * (freq / fs)))
			st.modes[i] = studioMode{x: float64(weights[i] * st.vel), y: 0, c: cs, s: sn, r: rho}
		}
		st.bendDec = detmath.Exp(-1.0 / float64(bendTau*fs))
		st.stickAmp = float64(float64(0.32*st.vel) * (0.4 + float64(0.6*st.hardness)))
		st.stickDec = detmath.Exp(-1.0 / float64(0.0028*fs))
		st.wireEnv = float64(float64(0.26*st.vel) * (0.35 + float64(0.65*st.hardness)))
		st.wireDec = detmath.Exp(-1.0 / float64(0.016*fs))
		st.bp0.setBandpass(min(bp0Hz, float64(0.40*fs)), 1.1, fs)
		st.bp1.setBandpass(min(bp1Hz, float64(0.39*fs)), 0.9, fs)
		st.notch.setPeaking(340.0, 1.3, -3.0, fs)
		st.maxAge = int(float64(baseTau*7.2) * fs)
	}
}

func (k *Kit) studioStepModernStrike(lane Lane, st *studioStrike) (float64, float64) {
	if !st.active {
		return 0, 0
	}
	fs := k.studio.rate
	var out, side float64

	switch lane {
	case BD:
		freq := float64(st.freqBase * (1.0 + st.pitchFast + st.pitchSlow))
		st.phase0 = wrap(st.phase0 + freq/fs)
		st.phase1 = wrap(st.phase1 + float64(freq+freq)/fs)
		st.phase2 = wrap(st.phase2 + float64(3.0*freq)/fs)
		st.pitchFast = float64(st.pitchFast * st.fastDec)
		st.pitchSlow = float64(st.pitchSlow * st.slowDec)

		s1 := float64(detmath.SinPi(float64(2*st.phase0)) * st.bodyAmp)
		s2 := float64(detmath.SinPi(float64(2*st.phase1)) * st.harm2Amp)
		s3 := float64(detmath.SinPi(float64(2*st.phase2)) * st.harm3Amp)
		st.bodyAmp = float64(st.bodyAmp * st.bodyDec)
		st.harm2Amp = float64(st.harm2Amp * st.harm2Dec)
		st.harm3Amp = float64(st.harm3Amp * st.harm3Dec)

		knock := float64(detmath.SinPi(float64(2*st.phase1)) * st.knockAmp)
		st.knockAmp = float64(st.knockAmp * st.knockDec)

		var skin, skinSide float64
		if st.useSkinModes {
			for i := 0; i < st.modeCount; i++ {
				m := &st.modes[i]
				x := float64(m.c*m.x) - float64(m.s*m.y)
				y := float64(m.s*m.x) + float64(m.c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
				skin += m.y
				if i == 1 {
					skinSide += m.y
				} else if i == 2 {
					skinSide -= m.y
				}
			}
		}

		click := 0.0
		if st.clickAmp > 1e-6 {
			n := float64(studioRand(&st.rng) * st.clickAmp)
			click = float64(st.bp0.next(n)*0.65) + float64(st.bp1.next(n)*0.48)
			st.clickAmp = float64(st.clickAmp * st.clickDec)
		}
		raw := s1 + s2 + s3 + knock + skin + float64(click*0.85)
		out = fastmath.Tanh(float64(st.notch.next(raw) * st.bdDrive))
		if st.sideGain > 0 {
			side = float64(skinSide * st.sideGain)
		}

	case SD:
		var shell, shellSide float64
		bend := 1.0 + st.bendEnv
		st.bendEnv = float64(st.bendEnv * st.bendDec)
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			c := m.c
			sn := m.s
			if st.age < 600 && bend > 1.001 {
				snBend := min(0.99, float64(sn*bend))
				x := float64(c*m.x) - float64(snBend*m.y)
				y := float64(snBend*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			} else {
				x := float64(c*m.x) - float64(sn*m.y)
				y := float64(sn*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			}
			shell += m.y
			if i == 2 {
				shellSide += m.y
			} else if i == 3 {
				shellSide -= m.y
			}
		}
		var stick float64
		if st.stickAmp > 1e-6 {
			stick = float64(studioRand(&st.rng) * st.stickAmp)
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		absShell := math.Abs(shell)
		st.wireFollow += float64(st.wireFollowA * (absShell - st.wireFollow))
		wireDrive := st.wireEnv + float64(st.wireGain*st.wireFollow)
		st.wireEnv = float64(st.wireEnv * st.wireDec)
		var wires float64
		if wireDrive > 1e-6 {
			n := float64(studioRand(&st.rng) * wireDrive)
			w0 := st.bp0.next(n)
			w1 := st.bp1.next(n)
			w2 := st.bp2.next(n)
			wires = float64(w0*0.44) + float64(w1*0.92) + float64(w2*st.sdWire2Weight)
		}
		out = fastmath.Tanh(float64((float64(shell*0.60) + float64(stick*0.46) + float64(wires*1.12)) * st.sdDrive))
		if st.sideGain > 0 {
			side = float64(shellSide * st.sideGain)
		}

	case CH, OH, CB, CY:
		if st.cbMode {
			// Alias-free tuned 808 pitched metallic cowbell (540 Hz + 800 Hz bandlimited odd harmonics).
			st.phase0 = wrap(st.phase0 + st.cbFreq0)
			st.phase2 = wrap(st.phase2 + st.cbFreq1)
			o0 := detmath.SinPi(float64(2 * st.phase0))
			if st.cbHarm3Mask0 > 0 {
				o0 += float64(st.cbHarm3Mask0 * detmath.SinPi(float64(6*st.phase0)))
			}
			if st.cbHarm5Mask0 > 0 {
				o0 += float64(st.cbHarm5Mask0 * detmath.SinPi(float64(10*st.phase0)))
			}
			o1 := detmath.SinPi(float64(2 * st.phase2))
			if st.cbHarm3Mask1 > 0 {
				o1 += float64(st.cbHarm3Mask1 * detmath.SinPi(float64(6*st.phase2)))
			}
			if st.cbHarm5Mask1 > 0 {
				o1 += float64(st.cbHarm5Mask1 * detmath.SinPi(float64(10*st.phase2)))
			}
			env := st.cbSnapAmp + st.metalAmp
			st.cbSnapAmp = float64(st.cbSnapAmp * st.cbSnapDec)
			st.metalAmp = float64(st.metalAmp * st.metalDec)
			raw := float64(float64((o0+o1)*0.5) * env)
			c0 := st.bp0.next(raw)
			c1 := st.bp1.next(raw)
			out = fastmath.Tanh(float64((float64(c0*0.85) + float64(c1*0.42)) * 1.25))
		} else {
			var metal, metalSide float64
			if st.metalAmp > 1e-6 {
				for i := 0; i < 10; i += 2 {
					p0 := st.metalPhase[i] + st.metalFreq[i]
					if p0 >= 1.0 {
						p0 -= 1.0
					}
					p1 := st.metalPhase[i+1] + st.metalFreq[i+1]
					if p1 >= 1.0 {
						p1 -= 1.0
					}
					st.metalPhase[i] = p0
					st.metalPhase[i+1] = p1
					mod := detmath.SinPi(float64(2 * p1))
					carArg := float64(float64(2*math.Pi)*p0) + float64(st.fmIndex*mod)
					val := detmath.Sin(carArg)
					metal += val
					if i&2 == 0 {
						metalSide += val
					} else {
						metalSide -= val
					}
				}
				mGain := float64(st.metalAmp * 0.22)
				metal = float64(metal * mGain)
				metalSide = float64(metalSide * mGain)
				st.metalAmp = float64(st.metalAmp * st.metalDec)
			}
			var wash, washSide float64
			if st.washAmp > 1e-6 {
				n := float64(studioRand(&st.rng) * st.washAmp)
				w0 := st.bp0.next(n)
				w1 := st.bp1.next(n)
				wash = float64(w0*0.48) + float64(w1*0.82)
				washSide = float64(w0*0.42) - float64(w1*0.42)
				st.washAmp = float64(st.washAmp * st.washDec)
			}
			var ping float64
			if st.pingAmp > 1e-6 {
				ping = st.bp2.next(float64(studioRand(&st.rng) * st.pingAmp))
				st.pingAmp = float64(st.pingAmp * st.pingDec)
			}
			sum := metal + wash + ping
			st.hpState1 += float64(st.hpA * (sum - st.hpState1))
			h1 := sum - st.hpState1
			st.hpState2 += float64(st.hpA * (h1 - st.hpState2))
			out = h1 - st.hpState2

			if st.useLP {
				st.lpState1 += float64(st.lpA * (out - st.lpState1))
				st.lpState2 += float64(st.lpA * (st.lpState1 - st.lpState2))
				out = st.lpState2
			}
			if st.cymTapeSat > 0 {
				out = fastmath.Tanh(float64(out * st.cymTapeSat))
			}
			if st.bloomFrames > 0 && st.age < st.bloomFrames {
				b := float64(st.age+1) / float64(st.bloomFrames)
				out = float64(out * b)
				metalSide = float64(metalSide * b)
				washSide = float64(washSide * b)
			}
			if st.sideGain > 0 {
				side = float64((metalSide + washSide) * st.sideGain)
			}
		}

	case RS:
		var wood, woodSide float64
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			x := float64(m.c*m.x) - float64(m.s*m.y)
			y := float64(m.s*m.x) + float64(m.c*m.y)
			m.x = float64(x * m.r)
			m.y = float64(y * m.r)
			wood += m.y
			if i == 1 {
				woodSide += m.y
			} else if i == 2 {
				woodSide -= m.y
			}
		}
		var click float64
		if st.stickAmp > 1e-6 {
			click = st.bp0.next(float64(studioRand(&st.rng) * st.stickAmp))
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		out = fastmath.Tanh(float64((float64(wood*0.85) + float64(click*0.65)) * 1.1))
		if st.sideGain > 0 {
			side = float64(woodSide * st.sideGain)
		}

	case CP:
		clapPan := [5]float64{-0.75, 0.75, -0.65, 0.65, -0.50}
		var env, envSide float64
		for i := 0; i < 5; i++ {
			d := st.age - st.clapTime[i]
			if d >= 0 && d < 900 {
				tSec := float64(d) / fs
				burst := float64(st.clapGain[i] * detmath.Exp(-tSec/0.0045))
				env += burst
				envSide += float64(burst * clapPan[i])
			}
		}
		if st.age >= st.clapTime[2] {
			env += st.clapTail
			st.clapTail = float64(st.clapTail * st.clapDec)
		}
		n := float64(studioRand(&st.rng) * env)
		c0 := st.bp0.next(n)
		c1 := st.bp1.next(n)
		out = fastmath.Tanh(float64((float64(c0*0.62) + float64(c1*0.68)) * st.sdDrive))
		if st.sideGain > 0 {
			panRatio := envSide / (env + 1e-6)
			tailSpread := float64(c0*0.58) - float64(c1*0.58)
			side = float64((float64(out*panRatio) + tailSpread) * st.sideGain)
		}

	case LT, MT, HT:
		var shell, shellSide float64
		bend := 1.0 + st.bendEnv
		st.bendEnv = float64(st.bendEnv * st.bendDec)
		for i := 0; i < st.modeCount; i++ {
			m := &st.modes[i]
			c := m.c
			sn := m.s
			if st.age < 1800 && bend > 1.001 {
				snBend := min(0.99, float64(sn*bend))
				x := float64(c*m.x) - float64(snBend*m.y)
				y := float64(snBend*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			} else {
				x := float64(c*m.x) - float64(sn*m.y)
				y := float64(sn*m.x) + float64(c*m.y)
				m.x = float64(x * m.r)
				m.y = float64(y * m.r)
			}
			shell += m.y
			if i == 1 || i == 3 {
				shellSide += m.y
			} else if i == 2 || i == 4 {
				shellSide -= m.y
			}
		}
		var stick float64
		if st.stickAmp > 1e-6 {
			stick = st.bp0.next(float64(studioRand(&st.rng) * st.stickAmp))
			st.stickAmp = float64(st.stickAmp * st.stickDec)
		}
		headNoise := 0.0
		if st.wireEnv > 1e-6 {
			headNoise = st.bp1.next(float64(studioRand(&st.rng) * st.wireEnv))
			st.wireEnv = float64(st.wireEnv * st.wireDec)
		}
		raw := float64(shell*0.80) + float64(stick*0.58) + float64(headNoise*0.45)
		out = fastmath.Tanh(float64(st.notch.next(raw) * 1.15))
		if st.sideGain > 0 {
			side = float64((float64(shellSide*0.62) + float64(headNoise*0.24)) * st.sideGain)
		}
	}

	// Smooth 1.2 ms click-free attack ramp (skip for clap stagger which handles its own).
	if lane != CP && st.age < 24 {
		ramp := float64(st.age+1) / 24.0
		out = float64(out * ramp)
		side = float64(side * ramp)
	}
	if st.chokeLeft > 0 {
		choke := float64(st.chokeLeft) / float64(st.chokeFrames)
		out = float64(out * choke)
		side = float64(side * choke)
		st.chokeLeft--
		if st.chokeLeft == 0 {
			st.active = false
		}
	}
	if st.fadeOutFrames > 0 {
		rem := st.maxAge - st.age
		if rem > 0 && rem < st.fadeOutFrames {
			fade := float64(rem) / float64(st.fadeOutFrames)
			out = float64(out * fade)
			side = float64(side * fade)
		}
	}
	out = float64(out * st.accentGain)
	side = float64(side * st.accentGain)
	st.age++
	if st.age >= st.maxAge {
		st.active = false
	}
	return out, side
}

func (k *Kit) studioNextStereoModern() (float32, float32) {
	s := &k.studio
	mk := int(s.params.Kit - KitTrap)
	var dryL, dryR float64
	var roomInL, roomInR float64

	for lane := Lane(0); lane < LaneCount; lane++ {
		v := &k.lanes[lane]
		if v.paramAlpha > 0 {
			alpha := v.paramAlpha
			v.params.Tune += float64((v.targetParams.Tune - v.params.Tune) * alpha)
			v.params.Decay += float64((v.targetParams.Decay - v.params.Decay) * alpha)
			v.level += float64((v.targetLevel - v.level) * alpha)
			v.panL += float64((v.targetPanL - v.panL) * alpha)
			v.panR += float64((v.targetPanR - v.panR) * alpha)
		}
		if !v.enabled || samplerLanesEnabled && v.sampler != nil {
			continue
		}
		sig, side := k.studioStepModernStrike(lane, &s.strikes[lane])
		if s.fadeLeft[lane] > 0 {
			oldSig, oldSide := k.studioStepModernStrike(lane, &s.oldStrikes[lane])
			fade := float64(s.fadeLeft[lane]) / float64(s.fadeFrames)
			sig += float64(oldSig * fade)
			side += float64(oldSide * fade)
			s.fadeLeft[lane]--
			if s.fadeLeft[lane] == 0 {
				s.oldStrikes[lane].active = false
			}
		}
		if sig == 0 && side == 0 {
			continue
		}
		laneScale := float64(modernLaneTrim[mk][lane] * v.level)
		scaled := float64(sig * laneScale)
		scaledSide := float64(side * laneScale)

		pan := float64(modernLanePan[mk][lane]*s.params.Width) + v.params.Pan
		if pan < -0.95 {
			pan = -0.95
		} else if pan > 0.95 {
			pan = 0.95
		}
		ang := float64((pan + 1.0) * (math.Pi * 0.25))
		pL, pR := detmath.Cos(ang), detmath.Sin(ang)
		sl := float64(scaled*pL) + scaledSide
		sr := float64(scaled*pR) - scaledSide
		dryL += sl
		dryR += sr
		rSend := modernRoomSend[mk][lane]
		roomInL += float64(sl * rSend)
		roomInR += float64(sr * rSend)
	}

	bL := dryL + float64(dryR*s.bleedCross)
	bR := dryR + float64(dryL*s.bleedCross)

	rInL := roomInL - s.roomHPInL + float64(s.roomHPPole*s.roomHPOutL)
	rInR := roomInR - s.roomHPInR + float64(s.roomHPPole*s.roomHPOutR)
	s.roomHPInL, s.roomHPOutL = roomInL, rInL
	s.roomHPInR, s.roomHPOutR = roomInR, rInR

	ep := s.earlyPos
	s.earlyBufL[ep] = rInL
	s.earlyBufR[ep] = rInR
	var earlyL, earlyR float64
	for i := 0; i < studioRoomTapCount; i++ {
		idx := ep - s.earlyTaps[i]
		if idx < 0 {
			idx += studioRoomEarlyMax
		}
		g := studioRoomTapGain[i]
		if i&1 == 0 {
			earlyL += float64(s.earlyBufL[idx] * g)
			earlyR += float64(s.earlyBufR[idx] * float64(g*0.85))
		} else {
			earlyR += float64(s.earlyBufR[idx] * g)
			earlyL += float64(s.earlyBufL[idx] * float64(g*0.85))
		}
	}
	ep++
	if ep >= studioRoomEarlyMax {
		ep = 0
	}
	s.earlyPos = ep

	var t [4]float64
	for i := 0; i < 4; i++ {
		p := s.fdnPos[i]
		v := s.fdnBuf[i][p]
		s.fdnLP[i] += float64(s.fdnDampA * (v - s.fdnLP[i]))
		t[i] = float64(s.fdnLP[i] * s.fdnGain[i])
	}
	sumAll := t[0] + t[1] + t[2] + t[3]
	halfSum := float64(sumAll * 0.5)
	h0 := halfSum - t[0]
	h1 := halfSum - t[1]
	h2 := halfSum - t[2]
	h3 := halfSum - t[3]
	injL := float64(rInL * 0.65)
	injR := float64(rInR * 0.65)
	inputs := [4]float64{
		h0 + injL + float64(earlyL*0.28),
		h1 + injR + float64(earlyR*0.28),
		h2 - injL + float64(earlyL*0.24),
		h3 - injR + float64(earlyR*0.24),
	}
	for i := 0; i < 4; i++ {
		p := s.fdnPos[i]
		s.fdnBuf[i][p] = inputs[i]
		p++
		if p >= s.fdnLen[i] {
			p = 0
		}
		s.fdnPos[i] = p
	}
	tailL := float64((t[0] + t[2]) * 0.5)
	tailR := float64((t[1] + t[3]) * 0.5)
	wetL := float64(earlyL*0.58) + float64(tailL*0.90)
	wetR := float64(earlyR*0.58) + float64(tailR*0.90)

	mixL := bL + float64(wetL*s.roomMix)
	mixR := bR + float64(wetR*s.roomMix)

	absL, absR := math.Abs(mixL), math.Abs(mixR)
	s.punchFastL += float64(s.punchFastA * (absL - s.punchFastL))
	s.punchSlowL += float64(s.punchSlowA * (absL - s.punchSlowL))
	s.punchFastR += float64(s.punchFastA * (absR - s.punchFastR))
	s.punchSlowR += float64(s.punchSlowA * (absR - s.punchSlowR))
	transL := max(0.0, s.punchFastL-s.punchSlowL)
	transR := max(0.0, s.punchFastR-s.punchSlowR)
	liftL := 1.0 + float64(s.punchMix*min(1.5, float64(transL*4.0)))
	liftR := 1.0 + float64(s.punchMix*min(1.5, float64(transR*4.0)))
	mixL = float64(mixL * liftL)
	mixR = float64(mixR * liftR)

	mixL = s.toneL.next(mixL)
	mixR = s.toneR.next(mixR)
	if s.lofiBusLP {
		mixL = s.lofiLPL.next(mixL)
		mixR = s.lofiLPR.next(mixR)
	}

	// 15 Hz DC blocker before soft saturation guarantees both zero DC and hard <= satNorm ceiling.
	dcL := mixL - s.dcInL + float64(s.dcPole*s.dcOutL)
	dcR := mixR - s.dcInR + float64(s.dcPole*s.dcOutR)
	s.dcInL, s.dcInR, s.dcOutL, s.dcOutR = mixL, mixR, dcL, dcR

	outL := float64(fastmath.Tanh(float64(float64(dcL*s.outTrim)*s.satDrive)) * s.satNorm)
	outR := float64(fastmath.Tanh(float64(float64(dcR*s.outTrim)*s.satDrive)) * s.satNorm)

	return subnormal.Flush(float32(subnormal.Flush64(outL))), subnormal.Flush(float32(subnormal.Flush64(outR)))
}

func flushStrikeSubnormals(st *studioStrike) {
	if !st.active {
		return
	}
	st.bp0.z1 = subnormal.Flush64(st.bp0.z1)
	st.bp0.z2 = subnormal.Flush64(st.bp0.z2)
	st.bp1.z1 = subnormal.Flush64(st.bp1.z1)
	st.bp1.z2 = subnormal.Flush64(st.bp1.z2)
	st.bp2.z1 = subnormal.Flush64(st.bp2.z1)
	st.bp2.z2 = subnormal.Flush64(st.bp2.z2)
	st.notch.z1 = subnormal.Flush64(st.notch.z1)
	st.notch.z2 = subnormal.Flush64(st.notch.z2)
	st.hpState1 = subnormal.Flush64(st.hpState1)
	st.hpState2 = subnormal.Flush64(st.hpState2)
	st.lpState1 = subnormal.Flush64(st.lpState1)
	st.lpState2 = subnormal.Flush64(st.lpState2)
	st.wireFollow = subnormal.Flush64(st.wireFollow)
	st.bodyAmp = subnormal.Flush64(st.bodyAmp)
	st.harm2Amp = subnormal.Flush64(st.harm2Amp)
	st.harm3Amp = subnormal.Flush64(st.harm3Amp)
	st.knockAmp = subnormal.Flush64(st.knockAmp)
	st.clickAmp = subnormal.Flush64(st.clickAmp)
	st.pitchFast = subnormal.Flush64(st.pitchFast)
	st.pitchSlow = subnormal.Flush64(st.pitchSlow)
	st.bendEnv = subnormal.Flush64(st.bendEnv)
	st.wireEnv = subnormal.Flush64(st.wireEnv)
	st.stickAmp = subnormal.Flush64(st.stickAmp)
	st.metalAmp = subnormal.Flush64(st.metalAmp)
	st.washAmp = subnormal.Flush64(st.washAmp)
	st.pingAmp = subnormal.Flush64(st.pingAmp)
	st.clapTail = subnormal.Flush64(st.clapTail)
	st.cbSnapAmp = subnormal.Flush64(st.cbSnapAmp)
	for i := 0; i < st.modeCount; i++ {
		st.modes[i].x = subnormal.Flush64(st.modes[i].x)
		st.modes[i].y = subnormal.Flush64(st.modes[i].y)
	}
}

func (k *Kit) studioFlushModernSubnormals() {
	s := &k.studio
	s.toneL.z1 = subnormal.Flush64(s.toneL.z1)
	s.toneL.z2 = subnormal.Flush64(s.toneL.z2)
	s.toneR.z1 = subnormal.Flush64(s.toneR.z1)
	s.toneR.z2 = subnormal.Flush64(s.toneR.z2)
	s.lofiLPL.z1 = subnormal.Flush64(s.lofiLPL.z1)
	s.lofiLPL.z2 = subnormal.Flush64(s.lofiLPL.z2)
	s.lofiLPR.z1 = subnormal.Flush64(s.lofiLPR.z1)
	s.lofiLPR.z2 = subnormal.Flush64(s.lofiLPR.z2)
	ep := s.earlyPos
	for n := 0; n < subnormal.SweepFrames; n++ {
		ep--
		if ep < 0 {
			ep += studioRoomEarlyMax
		}
		s.earlyBufL[ep] = subnormal.Flush64(s.earlyBufL[ep])
		s.earlyBufR[ep] = subnormal.Flush64(s.earlyBufR[ep])
	}
	for i := 0; i < 4; i++ {
		ln := s.fdnLen[i]
		if ln <= 0 {
			continue
		}
		p := s.fdnPos[i]
		nSweep := min(subnormal.SweepFrames, ln)
		for n := 0; n < nSweep; n++ {
			p--
			if p < 0 {
				p += ln
			}
			s.fdnBuf[i][p] = subnormal.Flush64(s.fdnBuf[i][p])
		}
	}
	for lane := Lane(0); lane < LaneCount; lane++ {
		flushStrikeSubnormals(&s.strikes[lane])
		flushStrikeSubnormals(&s.oldStrikes[lane])
	}
}
