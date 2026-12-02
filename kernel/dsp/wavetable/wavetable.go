//go:build !tinygo

// Package wavetable implements a deterministic, bandlimited, polyphonic 2D
// morphing wavetable synthesizer voice with unison, resonant filter, and ADSR.
package wavetable

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// MaxVoices is the maximum simultaneous polyphonic notes per Voice.
const MaxVoices = 6

// MaxUnison is the maximum unison oscillators per note.
const MaxUnison = 7

const (
	tableSize    = 1024
	tableFrames  = 8
	tableMipmaps = 10 // max harmonics: 512, 256, ..., 1
)

type Error string

func (e Error) Error() string { return string(e) }

// TablePreset selects a built-in 2D wavetable bank.
type TablePreset uint8

const (
	TableBasic TablePreset = iota
	TableReese
	TableFormant
	TableBell
	TableVocal
	TableCount
)

var TableNames = [TableCount]string{"basic", "reese", "formant", "bell", "vocal"}

// ParseTable parses a wavetable preset name.
func ParseTable(name string) (TablePreset, bool) {
	for i, n := range TableNames {
		if n == name {
			return TablePreset(i), true
		}
	}
	return 0, false
}

// Params configures the wavetable voice. Time values are in seconds.
type Params struct {
	Table   TablePreset
	Morph   float64 // 0..1 across table frames
	Unison  int     // 1..7 sub-voices
	Detune  float64 // 0..1 unison spread (0..50 cents)
	Cutoff  float64 // 20..18000 Hz
	Res     float64 // 0..0.98
	EnvAmt  float64 // -1..1 filter envelope depth
	Attack  float64 // 0.001..10 s
	Decay   float64 // 0.005..10 s
	Sustain float64 // 0..1
	Release float64 // 0.005..10 s
	Gain    float64 // 0..2 linear output trim
}

// DefaultParams returns balanced musical wavetable defaults.
func DefaultParams() Params {
	return Params{
		Table:   TableBasic,
		Morph:   0.25,
		Unison:  1,
		Detune:  0.15,
		Cutoff:  2400,
		Res:     0.2,
		EnvAmt:  0.35,
		Attack:  0.01,
		Decay:   0.35,
		Sustain: 0.7,
		Release: 0.25,
		Gain:    0.8,
	}
}

// Validate checks that all parameters are finite and in range.
func (p Params) Validate() error {
	for _, v := range [...]float64{p.Morph, p.Detune, p.Cutoff, p.Res, p.EnvAmt, p.Attack, p.Decay, p.Sustain, p.Release, p.Gain} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Error("wavetable parameter must be finite")
		}
	}
	if p.Table >= TableCount {
		return Error("wavetable table preset is out of range")
	}
	if p.Morph < 0 || p.Morph > 1 {
		return Error("wavetable morph is out of range")
	}
	if p.Unison < 1 || p.Unison > MaxUnison {
		return Error("wavetable unison is out of range")
	}
	if p.Detune < 0 || p.Detune > 1 {
		return Error("wavetable detune is out of range")
	}
	if p.Cutoff < 20 || p.Cutoff > 18000 {
		return Error("wavetable cutoff is out of range")
	}
	if p.Res < 0 || p.Res > 0.98 {
		return Error("wavetable resonance is out of range")
	}
	if p.EnvAmt < -1 || p.EnvAmt > 1 {
		return Error("wavetable env_amt is out of range")
	}
	if p.Attack < 0.001 || p.Attack > 10 || p.Decay < 0.005 || p.Decay > 10 || p.Sustain < 0 || p.Sustain > 1 || p.Release < 0.005 || p.Release > 10 {
		return Error("wavetable envelope parameter is out of range")
	}
	if p.Gain < 0 || p.Gain > 2 {
		return Error("wavetable gain is out of range")
	}
	return nil
}

type tableBank [TableCount][tableFrames][tableMipmaps][tableSize + 1]float32

var (
	bankOnce sync.Once
	bankData *tableBank
)

func getTableBank() *tableBank {
	bankOnce.Do(func() {
		bankData = buildTableBank()
	})
	return bankData
}

func buildTableBank() *tableBank {
	b := new(tableBank)
	var coeffs [513]float64
	var phases [513]float64
	for preset := TablePreset(0); preset < TableCount; preset++ {
		for frame := 0; frame < tableFrames; frame++ {
			t := float64(frame) / float64(tableFrames-1)
			for i := range coeffs {
				coeffs[i] = 0
				phases[i] = 0
			}
			fillHarmonics(preset, t, &coeffs, &phases)
			// Render full-band frame first to find peak normalization factor.
			maxPeak := 0.0
			for mip := 0; mip < tableMipmaps; mip++ {
				maxH := 512 >> mip
				for s := 0; s < tableSize; s++ {
					ang := 2 * math.Pi * float64(s) / float64(tableSize)
					sum := 0.0
					for h := 1; h <= maxH; h++ {
						c := coeffs[h]
						if c == 0 {
							continue
						}
						arg := float64(float64(h)*ang) + phases[h]
						sum += float64(c * detmath.Sin(arg))
					}
					b[preset][frame][mip][s] = float32(sum)
					if mip == 0 {
						a := math.Abs(sum)
						if a > maxPeak {
							maxPeak = a
						}
					}
				}
				b[preset][frame][mip][tableSize] = b[preset][frame][mip][0]
			}
			if maxPeak > 1e-6 {
				inv := float32(0.85 / maxPeak)
				for mip := 0; mip < tableMipmaps; mip++ {
					for s := 0; s <= tableSize; s++ {
						b[preset][frame][mip][s] *= inv
					}
				}
			}
		}
	}
	return b
}

func gaussian(x, center, width float64) float64 {
	d := (x - center) / width
	return detmath.Exp(-0.5 * float64(d*d))
}

func fillHarmonics(preset TablePreset, t float64, coeffs *[513]float64, phases *[513]float64) {
	switch preset {
	case TableBasic:
		// Morph smoothly from sine -> triangle -> saw -> square -> narrow pulse.
		for h := 1; h <= 256; h++ {
			fh := float64(h)
			sine := 0.0
			if h == 1 {
				sine = 1.0
			}
			tri := 0.0
			if h%2 == 1 {
				sign := 1.0
				if ((h - 1) / 2) % 2 == 1 {
					sign = -1.0
				}
				tri = sign / float64(fh*fh)
			}
			saw := 1.0 / fh
			if h%2 == 0 {
				saw = -saw
			}
			sq := 0.0
			if h%2 == 1 {
				sq = 1.0 / fh
			}
			pulse := detmath.Sin(math.Pi*fh*0.18) / fh

			var w float64
			switch {
			case t < 0.25:
				u := float64(t * 4)
				w = float64((1-float64(u))*sine) + float64(float64(u)*tri)
			case t < 0.5:
				u := float64(float64(t-0.25) * 4)
				w = float64((1-float64(u))*tri) + float64(float64(u)*saw)
			case t < 0.75:
				u := float64(float64(t-0.5) * 4)
				w = float64((1-float64(u))*saw) + float64(float64(u)*sq)
			default:
				u := float64(float64(t-0.75) * 4)
				w = float64((1-float64(u))*sq) + float64(float64(u)*pulse)
			}
			coeffs[h] = w
		}
	case TableReese:
		// Rich detuned-feel harmonic comb + sub-harmonic fold across morph.
		combFreq := 1.5 + float64(5.5*t)
		for h := 1; h <= 256; h++ {
			fh := float64(h)
			base := 1.0 / fh
			comb := 0.55 + float64(0.45*detmath.Cos(fh*combFreq*0.35))
			subBoost := 1.0
			if h <= 4 {
				subBoost = 1.35
			}
			coeffs[h] = float64(base*comb) * subBoost
			phases[h] = float64(float64(h%3)*t) * 0.9
		}
	case TableFormant:
		// Vowel formant sweep across harmonic spectrum (oo -> ah -> ee).
		f1 := 2.2 + float64(6.5*t)
		f2 := 6.0 + float64(14.0*detmath.Sin(t*math.Pi*0.85))
		f3 := 18.0 + float64(10.0*t)
		for h := 1; h <= 160; h++ {
			fh := float64(h)
			env := float64(gaussian(fh, f1, 1.8)) + float64(0.75*gaussian(fh, f2, 2.8)) + float64(0.35*gaussian(fh, f3, 4.0))
			rolloff := 1.0 / detmath.Pow(fh, 0.35)
			coeffs[h] = float64(env*rolloff) + 0.04/fh
		}
	case TableBell:
		// Chime & bright harmonic bell cluster evolving into glassy overtones.
		for h := 1; h <= 192; h++ {
			fh := float64(h)
			brightness := 0.4 + float64(1.4*t)
			rolloff := detmath.Exp(-0.08 * fh / brightness)
			var weight float64
			switch {
			case h == 1:
				weight = 1.0
			case h == 2 || h == 3 || h == 5 || h == 7 || h == 11 || h == 13:
				weight = 0.72 * rolloff
			case h%2 == 1:
				weight = float64(0.28*t) * rolloff
			default:
				weight = float64(0.15*(1-t)) * rolloff
			}
			coeffs[h] = weight
			phases[h] = float64(float64(h)*0.41) * t
		}
	case TableVocal:
		// Choir-like breathy formant stack with soft odd harmonic air.
		f1 := 2.0 + float64(4.0*t)
		f2 := 5.5 + float64(8.5*t)
		for h := 1; h <= 140; h++ {
			fh := float64(h)
			oddAir := 1.0
			if h%2 == 1 && h > 5 {
				oddAir = 1.25
			}
			form := float64(gaussian(fh, f1, 2.1)) + float64(0.65*gaussian(fh, f2, 3.4))
			coeffs[h] = float64(form*oddAir) / (1.0 + float64(0.04*fh))
		}
	}
}

type envStage uint8

const (
	envIdle envStage = iota
	envAttack
	envDecay
	envSustain
	envRelease
)

type noteVoice struct {
	active     bool
	held       bool
	note       uint8
	velocity   float32
	age        uint64
	baseFreq   float64
	phases     [MaxUnison]float64
	env        float64
	stage      envStage
	stealGain  float64
	stealStep  float64
	ic1L, ic2L float64
	ic1R, ic2R float64
}

// Voice is a polyphonic, deterministic wavetable synthesizer.
type Voice struct {
	sampleRate float64
	invRate    float64
	bank       *tableBank

	params       Params
	targetParams Params
	paramAlpha   float64
	smoothing    bool

	// Smoothed continuous parameters
	morph  float64
	detune float64
	cutoff float64
	res    float64
	envAmt float64
	gain   float64

	attackStep   float64
	decayCoeff   float64
	releaseCoeff float64
	sustainLevel float64

	voices     [MaxVoices]noteVoice
	clock      uint64
	flushCount uint32
	fault      bool
}

// New constructs a wavetable Voice at sampleRate (44100, 48000, or 96000).
func New(sampleRate int, p Params) (*Voice, error) {
	if sampleRate != 44100 && sampleRate != 48000 && sampleRate != 96000 {
		return nil, Error("wavetable sample rate must be 44100, 48000, or 96000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	v := &Voice{
		sampleRate: float64(sampleRate),
		invRate:    1.0 / float64(sampleRate),
		bank:       getTableBank(),
	}
	_ = v.SetParams(p)
	v.Reset()
	return v, nil
}

// Fault reports whether a numerical fault occurred.
func (v *Voice) Fault() bool { return v.fault }

// Params returns the current target parameters.
func (v *Voice) Params() Params { return v.targetParams }

// Reset silences all notes and clears filter states deterministically.
func (v *Voice) Reset() {
	for i := range v.voices {
		v.voices[i] = noteVoice{}
	}
	v.clock = 0
	v.flushCount = 0
	v.fault = false
	v.morph = v.targetParams.Morph
	v.detune = v.targetParams.Detune
	v.cutoff = v.targetParams.Cutoff
	v.res = v.targetParams.Res
	v.envAmt = v.targetParams.EnvAmt
	v.gain = v.targetParams.Gain
	v.params = v.targetParams
	v.smoothing = false
}

// SetParams applies parameters immediately without glide.
func (v *Voice) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	v.params = p
	v.targetParams = p
	v.morph = p.Morph
	v.detune = p.Detune
	v.cutoff = p.Cutoff
	v.res = p.Res
	v.envAmt = p.EnvAmt
	v.gain = p.Gain
	v.smoothing = false
	v.updateEnvelopeRates(p)
	return nil
}

// SetParamsTarget updates target parameters with one-pole smoothing alpha.
func (v *Voice) SetParamsTarget(p Params, alpha float64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 1 {
		return v.SetParams(p)
	}
	v.params = p
	v.targetParams = p
	v.paramAlpha = alpha
	v.smoothing = true
	v.updateEnvelopeRates(p)
	return nil
}

func (v *Voice) updateEnvelopeRates(p Params) {
	v.attackStep = 1.0 / math.Max(1.0, p.Attack*v.sampleRate)
	v.decayCoeff = detmath.Exp(-4.605170186 / math.Max(1.0, p.Decay*v.sampleRate))
	v.releaseCoeff = detmath.Exp(-4.605170186 / math.Max(1.0, p.Release*v.sampleRate))
	v.sustainLevel = p.Sustain
}

// NoteOn triggers a MIDI note (0..127) with velocity (0..127).
func (v *Voice) NoteOn(note, velocity uint8, slide bool) error {
	if note > 127 {
		return Error("wavetable note out of range")
	}
	vel := float32(velocity) / 127.0
	if velocity == 0 {
		v.NoteOff(note)
		return nil
	}
	if vel < 0.05 {
		vel = 0.05
	}
	v.clock++
	freq := 440.0 * detmath.Exp2(float64(int(note)-69)/12.0)

	if slide {
		// Find most recently active voice to slide pitch smoothly.
		best := -1
		var bestAge uint64
		for i := range v.voices {
			if v.voices[i].active && v.voices[i].held && v.voices[i].age >= bestAge {
				best = i
				bestAge = v.voices[i].age
			}
		}
		if best >= 0 {
			v.voices[best].note = note
			v.voices[best].velocity = vel
			v.voices[best].baseFreq = freq
			v.voices[best].age = v.clock
			return nil
		}
	}

	idx := v.allocateVoice(note)
	nv := &v.voices[idx]
	wasActive := nv.active && nv.env > 1e-4
	nv.active = true
	nv.held = true
	nv.note = note
	nv.velocity = vel
	nv.age = v.clock
	nv.baseFreq = freq
	nv.stage = envAttack
	if !wasActive {
		nv.env = 0
		nv.ic1L, nv.ic2L = 0, 0
		nv.ic1R, nv.ic2R = 0, 0
		// Deterministic golden-ratio phase spread prevents phase-aligned click.
		for u := 0; u < MaxUnison; u++ {
			nv.phases[u] = math.Mod(float64(u)*0.3819660112501051, 1.0)
		}
	}
	nv.stealGain = 1.0
	nv.stealStep = 0
	return nil
}

// NoteOff releases all active voices playing note.
func (v *Voice) NoteOff(note uint8) {
	for i := range v.voices {
		if v.voices[i].active && v.voices[i].note == note && v.voices[i].held {
			v.voices[i].held = false
			v.voices[i].stage = envRelease
		}
	}
}

// AllNotesOff releases every held note.
func (v *Voice) AllNotesOff() {
	for i := range v.voices {
		if v.voices[i].active && v.voices[i].held {
			v.voices[i].held = false
			v.voices[i].stage = envRelease
		}
	}
}

func (v *Voice) allocateVoice(note uint8) int {
	for i := range v.voices {
		if !v.voices[i].active {
			return i
		}
	}
	// Re-trigger same note if already sounding.
	for i := range v.voices {
		if v.voices[i].note == note {
			return i
		}
	}
	// Prefer stealing a released voice with lowest envelope.
	bestRel := -1
	bestEnv := 2.0
	for i := range v.voices {
		if !v.voices[i].held && v.voices[i].env < bestEnv {
			bestRel = i
			bestEnv = v.voices[i].env
		}
	}
	if bestRel >= 0 {
		return bestRel
	}
	// Steal oldest held voice.
	oldest := 0
	for i := 1; i < len(v.voices); i++ {
		if v.voices[i].age < v.voices[oldest].age {
			oldest = i
		}
	}
	return oldest
}

// NextStereo renders one deterministic stereo frame.
func (v *Voice) NextStereo() (float32, float32) {
	if v.fault {
		return 0, 0
	}
	if v.smoothing {
		a := v.paramAlpha
		invA := 1.0 - a
		v.morph = float64(invA*v.morph) + float64(a*v.targetParams.Morph)
		v.detune = float64(invA*v.detune) + float64(a*v.targetParams.Detune)
		v.cutoff = float64(invA*v.cutoff) + float64(a*v.targetParams.Cutoff)
		v.res = float64(invA*v.res) + float64(a*v.targetParams.Res)
		v.envAmt = float64(invA*v.envAmt) + float64(a*v.targetParams.EnvAmt)
		v.gain = float64(invA*v.gain) + float64(a*v.targetParams.Gain)
		if math.Abs(v.morph-v.targetParams.Morph) < 1e-6 &&
			math.Abs(v.detune-v.targetParams.Detune) < 1e-6 &&
			math.Abs(v.cutoff-v.targetParams.Cutoff) < 1e-3 &&
			math.Abs(v.res-v.targetParams.Res) < 1e-6 &&
			math.Abs(v.envAmt-v.targetParams.EnvAmt) < 1e-6 &&
			math.Abs(v.gain-v.targetParams.Gain) < 1e-6 {
			v.morph = v.targetParams.Morph
			v.detune = v.targetParams.Detune
			v.cutoff = v.targetParams.Cutoff
			v.res = v.targetParams.Res
			v.envAmt = v.targetParams.EnvAmt
			v.gain = v.targetParams.Gain
			v.smoothing = false
		}
	}

	preset := v.targetParams.Table
	if preset >= TableCount {
		preset = TableBasic
	}
	unison := v.targetParams.Unison
	if unison < 1 {
		unison = 1
	} else if unison > MaxUnison {
		unison = MaxUnison
	}

	// Frame morph position across [0 .. tableFrames-1].
	fPos := v.morph * float64(tableFrames-1)
	if fPos < 0 {
		fPos = 0
	} else if fPos > float64(tableFrames-1) {
		fPos = float64(tableFrames - 1)
	}
	f0 := int(fPos)
	f1 := f0 + 1
	if f1 >= tableFrames {
		f1 = tableFrames - 1
	}
	fFrac := float32(fPos - float64(f0))
	fInv := float32(1.0 - fFrac)

	uniScale := 1.0 / math.Sqrt(float64(unison))
	// Max detune spread across outer voices is +-50 cents at detune=1.
	maxCents := 50.0 * v.detune
	nyq := 0.45 * v.sampleRate
	k := 2.0 - float64(2.0*v.res)
	if k < 0.04 {
		k = 0.04
	}

	var outL, outR float64
	for i := range v.voices {
		nv := &v.voices[i]
		if !nv.active {
			continue
		}
		// Advance ADSR envelope.
		switch nv.stage {
		case envAttack:
			nv.env += v.attackStep
			if nv.env >= 1.0 {
				nv.env = 1.0
				nv.stage = envDecay
			}
		case envDecay:
			nv.env = v.sustainLevel + float64((nv.env-v.sustainLevel)*v.decayCoeff)
			if nv.env <= v.sustainLevel+1e-6 {
				nv.env = v.sustainLevel
				nv.stage = envSustain
			}
		case envSustain:
			nv.env = v.sustainLevel
		case envRelease:
			nv.env *= v.releaseCoeff
			if nv.env < 1e-6 {
				nv.env = 0
				nv.active = false
				nv.stage = envIdle
				continue
			}
		default:
			nv.active = false
			continue
		}

		// Accumulate unison sub-oscillators into stereo pair.
		var voiceL, voiceR float64
		for u := 0; u < unison; u++ {
			var normPos float64
			if unison > 1 {
				normPos = (2.0*float64(u))/float64(unison-1) - 1.0 // -1..+1
			}
			cents := float64(normPos * maxCents)
			freq := nv.baseFreq * detmath.Exp2(cents/1200.0)
			if freq < 8.0 {
				freq = 8.0
			} else if freq > nyq {
				freq = nyq
			}
			// Pick mipmap level so highest harmonic <= nyq / freq.
			maxAllowedH := nyq / freq
			mip := 0
			for mip < tableMipmaps-1 && float64(int(512)>>mip) > maxAllowedH {
				mip++
			}

			phase := nv.phases[u]
			idxF := float64(phase * float64(tableSize))
			idx0 := int(idxF) & (tableSize - 1)
			frac := float32(float64(idxF) - float64(int(idxF)))
			invFrac := float32(1.0 - frac)

			row0 := &v.bank[preset][f0][mip]
			row1 := &v.bank[preset][f1][mip]
			s0 := float32(row0[idx0]*invFrac) + float32(row0[idx0+1]*frac)
			s1 := float32(row1[idx0]*invFrac) + float32(row1[idx0+1]*frac)
			sample := float64(float32(s0*fInv) + float32(s1*fFrac))

			phase += float64(freq * v.invRate)
			if phase >= 1.0 {
				phase -= math.Floor(phase)
			}
			nv.phases[u] = phase

			// Equal-power-like stereo spread when unison > 1.
			pan := float64(0.8 * normPos)
			panL := 0.5 * (1.0 - pan)
			panR := 0.5 * (1.0 + pan)
			if unison == 1 {
				panL, panR = 0.70710678, 0.70710678
			}
			voiceL += float64(sample * panL)
			voiceR += float64(sample * panR)
		}
		voiceL = float64(voiceL * uniScale)
		voiceR = float64(voiceR * uniScale)

		// Modulate filter cutoff by envelope * env_amt (up to +-4 octaves).
		modOct := float64(4.0*v.envAmt) * nv.env
		cut := v.cutoff * detmath.Exp2(modOct)
		if cut < 20.0 {
			cut = 20.0
		} else if cut > nyq {
			cut = nyq
		}
		g := detmath.Tan(math.Pi * cut * v.invRate)
		a1 := 1.0 / (1.0 + float64(g*(g+k)))
		a2 := float64(g * a1)
		a3 := float64(g * a2)

		// SVF lowpass left.
		v3L := float64(voiceL) - nv.ic2L
		v1L := float64(a1*nv.ic1L) + float64(a2*v3L)
		v2L := nv.ic2L + float64(a2*nv.ic1L) + float64(a3*v3L)
		nv.ic1L = float64(detmath.Tanh32(float32(float64(2.0*v1L) - nv.ic1L)))
		nv.ic2L = float64(2.0*v2L) - nv.ic2L

		// SVF lowpass right.
		v3R := float64(voiceR) - nv.ic2R
		v1R := float64(a1*nv.ic1R) + float64(a2*v3R)
		v2R := nv.ic2R + float64(a2*nv.ic1R) + float64(a3*v3R)
		nv.ic1R = float64(detmath.Tanh32(float32(float64(2.0*v1R) - nv.ic1R)))
		nv.ic2R = float64(2.0*v2R) - nv.ic2R

		amp := float64(nv.env * float64(nv.velocity))
		outL += float64(float64(v2L) * amp)
		outR += float64(float64(v2R) * amp)
	}

	outL *= float64(0.5 * v.gain)
	outR *= float64(0.5 * v.gain)
	if math.IsNaN(outL) || math.IsInf(outL, 0) || math.IsNaN(outR) || math.IsInf(outR, 0) {
		v.fault = true
		return 0, 0
	}

	v.flushCount++
	if v.flushCount >= subnormal.SweepFrames {
		v.flushCount = 0
		for i := range v.voices {
			nv := &v.voices[i]
			nv.env = subnormal.Flush64(nv.env)
			nv.ic1L = subnormal.Flush64(nv.ic1L)
			nv.ic2L = subnormal.Flush64(nv.ic2L)
			nv.ic1R = subnormal.Flush64(nv.ic1R)
			nv.ic2R = subnormal.Flush64(nv.ic2R)
		}
	}

	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
