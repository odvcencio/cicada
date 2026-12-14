//go:build tinygo && !band

package modeledkit

import (
	"m31labs.dev/cicada/kernel/seq"
)

// Core cicada-kernel.wasm builds (tinygo without the `band` tag) get no
// band DSP at all: modeledKitBandEnabled is the constant false, so every
// `if modeledKitBandEnabled` call in voice.go dead-code-eliminates, this
// state is empty, and these stubs compile away. The core image has only
// about a kilobyte of headroom, and this file must stay that way.
const modeledKitBandEnabled = false

type CrowdKind int

const (
	CrowdStand CrowdKind = iota
	CrowdShout
)

type bandState struct{}

// BaseFreq mirrors the band-enabled helper: a recipe lookup, no DSP.
func BaseFreq(profile Profile) float64 {
	if profile >= ProfileCount {
		return 0
	}
	return recipes[profile].frequency
}

func (v *Voice) SetTomTuneHz(hz float32) {}

func (v *Voice) TomTuneHz() float32 {
	if v.profile >= ProfileCount {
		return 0
	}
	return float32(v.params.Tune * recipes[v.profile].frequency)
}

func GraceSnareParams() Params { return DefaultParams() }

func CrowdParams(kind CrowdKind) Params { return DefaultParams() }

func CrowdFormants(kind CrowdKind) [3]float32 { return [3]float32{} }

func ParseBandModel(name string) (Profile, bool, CrowdKind, bool) {
	return 0, false, CrowdStand, false
}

func NewGraceSnare(sampleRate int, seed uint32) (*Voice, error) {
	return NewVoice(Snare, sampleRate, seed)
}

func NewMarchingSnare(sampleRate int, seed uint32) (*Voice, error) {
	return NewVoice(Snare, sampleRate, seed)
}

func NewMarchingQuad(drum int, sampleRate int, seed uint32) (*Voice, error) {
	return NewVoice(TomHigh, sampleRate, seed)
}

func NewMarchingBass(drum int, sampleRate int, seed uint32) (*Voice, error) {
	return NewVoice(TomLow, sampleRate, seed)
}

func NewCrowdVoice(kind CrowdKind, sampleRate int, seed uint32) (*Voice, error) {
	return NewVoice(HatOpen, sampleRate, seed)
}

func (v *Voice) SetFormant(freqHz, bw float32) {}

func (v *Voice) SetCrowdFormant(kind CrowdKind, freqHz float32) {}

func (v *Voice) TriggerGrace(velocity float32) {}

func (v *Voice) nextBand(input float64) float64 { return input }

func (v *Voice) bandActive() bool { return false }

func (v *Voice) bandChoke() {}

func (v *Voice) bandClear() {}

// BandDrumRole identifies one drum of the persistent marching battery. In
// the tinygo core build every role is a silent stub.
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

func (r BandDrumRole) Name() string { return "" }

func BandRoleForName(name string) (BandDrumRole, bool) { return BandDrumSnare, false }

// BatteryState is an empty stub in the tinygo core build: the core kernel
// gains zero bytes and no battery sound.
type BatteryState struct{}

func NewBatteryState(sampleRate int, role BandDrumRole, seed uint64) (*BatteryState, error) {
	return &BatteryState{}, nil
}

func (b *BatteryState) ExciteContact(c seq.PlannedContact) {}
func (b *BatteryState) Excite(force, pressure float32, hand seq.Hand, zone seq.StrokeZone, take uint8, strokeID uint64) {
}
func (b *BatteryState) Next() float32 { return 0 }
func (b *BatteryState) Reset()        {}
func (b *BatteryState) Idle() bool    { return true }
func (b *BatteryState) Choke()        {}
