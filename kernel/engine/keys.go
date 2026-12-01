package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/voice/keyboard"
)

const (
	keysControlFirst    = kernel.ParamKeysEpTremolo
	keysControlLast     = kernel.ParamKeysStringsOutput
	keysControlExtFirst = kernel.ParamKeysAnalogCutoff
	keysControlExtLast  = kernel.ParamKeysFmOp6Level
	keysControlBaseLen  = int(keysControlLast-keysControlFirst) + 1
	keysControlCount    = keysControlBaseLen + int(keysControlExtLast-keysControlExtFirst) + 1
)

func keysControlSlotIndex(id kernel.ParamID) (int, bool) {
	if id >= keysControlFirst && id <= keysControlLast {
		return int(id - keysControlFirst), true
	}
	if id >= keysControlExtFirst && id <= keysControlExtLast {
		return keysControlBaseLen + int(id-keysControlExtFirst), true
	}
	return 0, false
}

// keysControls maps each dense slot index to its ParamID, keyboard family and
// Spec.Controls slot. The same slots set initial values in the prepared project.
var keysControls = [keysControlCount]struct {
	id     kernel.ParamID
	family keyboard.Family
	slot   uint8
}{
	0:  {kernel.ParamKeysEpTremolo, keyboard.EP, 7},
	1:  {kernel.ParamKeysEpTremoloRate, keyboard.EP, 8},
	2:  {kernel.ParamKeysEpAutoPan, keyboard.EP, 9},
	3:  {kernel.ParamKeysEpGain, keyboard.EP, 10},
	4:  {kernel.ParamKeysEpDrive, keyboard.EP, 6},
	5:  {kernel.ParamKeysClavGain, keyboard.Clav, 6},
	6:  {kernel.ParamKeysClavDrive, keyboard.Clav, 5},
	7:  {kernel.ParamKeysOrganGain, keyboard.Organ, 21},
	8:  {kernel.ParamKeysOrganDrive, keyboard.Organ, 17},
	9:  {kernel.ParamKeysOrganRotaryMix, keyboard.Organ, 18},
	10: {kernel.ParamKeysOrganRotaryFast, keyboard.Organ, 20},
	11: {kernel.ParamKeysOrganDrawbar1, keyboard.Organ, 1},
	12: {kernel.ParamKeysOrganDrawbar2, keyboard.Organ, 2},
	13: {kernel.ParamKeysOrganDrawbar3, keyboard.Organ, 3},
	14: {kernel.ParamKeysOrganDrawbar4, keyboard.Organ, 4},
	15: {kernel.ParamKeysOrganDrawbar5, keyboard.Organ, 5},
	16: {kernel.ParamKeysOrganDrawbar6, keyboard.Organ, 6},
	17: {kernel.ParamKeysOrganDrawbar7, keyboard.Organ, 7},
	18: {kernel.ParamKeysOrganDrawbar8, keyboard.Organ, 8},
	19: {kernel.ParamKeysOrganDrawbar9, keyboard.Organ, 9},
	20: {kernel.ParamKeysFmGain, keyboard.FM, 1},
	21: {kernel.ParamKeysAnalogDrive, keyboard.Analog, 14},
	22: {kernel.ParamKeysAnalogOutput, keyboard.Analog, 21},
	23: {kernel.ParamKeysStringsOutput, keyboard.Strings, 10},
	24: {kernel.ParamKeysAnalogCutoff, keyboard.Analog, 10},
	25: {kernel.ParamKeysAnalogResonance, keyboard.Analog, 11},
	26: {kernel.ParamKeysStringsCutoff, keyboard.Strings, 6},
	27: {kernel.ParamKeysFmOp1Level, keyboard.FM, 5},
	28: {kernel.ParamKeysFmOp2Level, keyboard.FM, 17},
	29: {kernel.ParamKeysFmOp3Level, keyboard.FM, 29},
	30: {kernel.ParamKeysFmOp4Level, keyboard.FM, 41},
	31: {kernel.ParamKeysFmOp5Level, keyboard.FM, 53},
	32: {kernel.ParamKeysFmOp6Level, keyboard.FM, 65},
}

func isKeysControl(id kernel.ParamID) bool {
	_, ok := keysControlSlotIndex(id)
	return ok
}

// IsKeysControl reports whether a registry ID is a modeled-keyboard control.
func IsKeysControl(id kernel.ParamID) bool { return isKeysControl(id) }

// KeysControlSlot returns the Spec.Controls slot a keyboard patch uses for a
// registry control, or false when the patch belongs to another family.
func KeysControlSlot(patch uint8, id kernel.ParamID) (int, bool) {
	idx, ok := keysControlSlotIndex(id)
	if !keysEnabled || !ok || keysControls[idx].family != keyboard.FamilyOf(patch) {
		return 0, false
	}
	return int(keysControls[idx].slot), true
}

// KeysControlFits reports whether a prepared track is a keyboard of the
// family that owns the control. Hosts use it to reject a scene setting or an
// automation lane before playback.
func KeysControlFits(track *TrackConfig, id kernel.ParamID) bool {
	idx, ok := keysControlSlotIndex(id)
	return keysEnabled && ok && track.Kind == VoiceKeys && track.Keys != nil &&
		keysControls[idx].family == keyboard.FamilyOf(track.Keys.Patch)
}

// initKeysControls records the prepared controls so a scene change can restore
// them, and resolves the voice's live-control interface once.
func (v *voiceSlot) initKeysControls(spec *keyboard.Spec) {
	v.keysFamily = keyboard.FamilyOf(spec.Patch)
	v.keysControl, _ = v.keys.(keyboard.Controller)
	for n := range keysControls {
		if keysControls[n].family == v.keysFamily {
			v.keysValues[n] = spec.Controls[keysControls[n].slot]
		}
	}
}

// TrackKeysFamily reports the keyboard family of a track, or NoFamily.
func (e *Engine) TrackKeysFamily(track int) keyboard.Family {
	if !keysEnabled || track < 0 || track >= e.tracks || e.voices[track].kind != VoiceKeys {
		return keyboard.NoFamily
	}
	return e.voices[track].keysFamily
}

// setKeysControl applies one live keyboard control. Controls of another family
// fault, exactly like other parameters aimed at a voice that lacks them.
func (e *Engine) setKeysControl(v *voiceSlot, id kernel.ParamID, value float32, immediate bool) {
	idx, ok := keysControlSlotIndex(id)
	if !ok {
		e.fault(FaultParam)
		return
	}
	entry := &keysControls[idx]
	if v.kind != VoiceKeys || v.keysControl == nil || entry.family != v.keysFamily {
		e.fault(FaultParam)
		return
	}
	glide := e.paramAlpha[id]
	if immediate {
		glide = 1
	}
	if v.keysControl.SetControl(int(entry.slot), value, glide) != nil {
		e.fault(FaultParam)
		return
	}
	v.keysValues[idx] = value
	v.keysChanged |= uint64(1) << idx
}

// restoreKeysControls returns every control commanded since load to its saved
// value at once. It goes by the change record, not by comparing values: a
// control can already hold the saved target while its voice still glides
// toward it. The caller reports the fault.
func (*Engine) restoreKeysControls(v *voiceSlot, saved *[keysControlCount]float32) bool {
	for n := range keysControls {
		if v.keysChanged&(uint64(1)<<n) == 0 || keysControls[n].family != v.keysFamily {
			continue
		}
		if v.keysControl.SetControl(int(keysControls[n].slot), saved[n], 1) != nil {
			return false
		}
		v.keysValues[n] = saved[n]
		v.keysChanged &^= uint64(1) << n
	}
	return true
}

func (e *Engine) releaseKeysPattern(track int) {
	if keysEnabled {
		p := &e.patterns[track]
		for n := uint8(0); n < p.playingPitchCount; n++ {
			e.voices[track].keys.NoteOff(p.playingPitches[n])
		}
		p.playingPitchCount = 0
	}
}
