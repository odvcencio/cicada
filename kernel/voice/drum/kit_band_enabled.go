//go:build !tinygo || band

package drum

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

// The persistent marching battery lives only in non-tinygo builds, or in
// tinygo builds made with the `band` tag. drumBandEnabled is the constant
// true here; in the tinygo core build (kit_band_disabled.go) it is false
// and every gated call in kit.go dead-code-eliminates, so
// cicada-kernel.wasm gains zero bytes.
const drumBandEnabled = true

// bandLane is the per-lane persistent battery binding. The battery drum is
// never reset by a retrigger: contacts only add energy to its ringing
// modes (modeledkit.BatteryState), so a rapid roll stays smooth.
type bandLane struct {
	battery      *modeledkit.BatteryState
	alt          *seq.HandAlternator
	queue        seq.ContactQueue
	role         modeledkit.BandDrumRole
	rollEnabled  bool
	lastHitFrame int64
	hasLastHit   bool
	strokeSeq    uint64
}

// kitBandDC is the kit-wide persistent 20 Hz DC blocker summed over every
// battery lane, plus the render frame counter battery contacts are
// scheduled against. It is embedded in Kit; in the tinygo core build the
// type is empty and this state does not exist.
type kitBandDC struct {
	dcCoeff   float64
	xPrevL    float64
	xPrevR    float64
	yPrevL    float64
	yPrevR    float64
	bandFrame int64
}

func (v *laneVoice) clearBand() {
	v.battery = nil
	v.alt = nil
	v.queue.Reset()
	v.role = modeledkit.BandDrumSnare
	v.rollEnabled = false
	v.lastHitFrame = 0
	v.hasLastHit = false
	v.strokeSeq = 0
}

func (v *laneVoice) bandActive() bool { return v.battery != nil }

func (v *laneVoice) bandReset() {
	if v.battery != nil {
		v.battery.Reset()
	}
	if v.alt != nil {
		v.alt.Reset()
	}
	v.queue.Reset()
	v.lastHitFrame = 0
	v.hasLastHit = false
	v.strokeSeq = 0
}

func (k *Kit) bandInitDC() {
	k.dcCoeff = detmath.Exp(-2 * math.Pi * 20 / k.rate)
	k.xPrevL, k.xPrevR = 0, 0
	k.yPrevL, k.yPrevR = 0, 0
	k.bandFrame = 0
}

func (k *Kit) bandResetDC() {
	k.dcCoeff = detmath.Exp(-2 * math.Pi * 20 / k.rate)
	k.xPrevL, k.xPrevR = 0, 0
	k.yPrevL, k.yPrevR = 0, 0
	k.bandFrame = 0
}

// bandFinish runs the summed battery signal through the persistent DC
// blocker, adds it to the kit mix, and advances the contact frame counter.
// One frame is exactly one NextStereo call.
func (k *Kit) bandFinish(l, r, bandL, bandR float64) (float64, float64) {
	if k.dcCoeff == 0 {
		k.dcCoeff = detmath.Exp(-2 * math.Pi * 20 / k.rate)
	}
	yl := bandL - k.xPrevL + float64(k.dcCoeff*k.yPrevL)
	k.xPrevL, k.yPrevL = bandL, yl
	yr := bandR - k.xPrevR + float64(k.dcCoeff*k.yPrevR)
	k.xPrevR, k.yPrevR = bandR, yr
	k.bandFrame++
	return l + yl, r + yr
}

// BindBattery binds one lane to a persistent marching-battery drum before
// rendering begins. The drum keeps ringing between hits; a retrigger never
// resets its modes. rollEnabled turns rapid consecutive hits (within
// 55 ms) into pressed buzz rolls. Binding replaces any modeled, graph or
// sampler voice on the lane. levelDB is -1000 (silent) or -60..6 and pan
// is -1..1; both are applied cleanly through SetParams.
func (k *Kit) BindBattery(lane Lane, role modeledkit.BandDrumRole, levelDB, pan float64, rollEnabled bool) error {
	if lane >= LaneCount {
		return validationError("unsupported drum lane")
	}
	if role < 0 || role >= modeledkit.BandDrumCount {
		return validationError("battery drum role is out of range")
	}
	if math.IsNaN(levelDB) || math.IsInf(levelDB, 0) || math.IsNaN(pan) || math.IsInf(pan, 0) ||
		(levelDB != -1000 && levelDB < -60) || levelDB > 6 || pan < -1 || pan > 1 {
		return validationError("battery drum level or pan is out of range")
	}
	seed := uint64(k.seed ^ uint32(lane+1)*0x9e3779b9)
	battery, err := modeledkit.NewBatteryState(int(k.rate), role, seed)
	if err != nil {
		return err
	}
	v := &k.lanes[lane]
	v.recipe = lane
	v.enabled = true
	v.custom, v.customOld = nil, nil
	v.customActive, v.customChoke, v.fadeRemaining = false, 0, 0
	v.current, v.old = state{}, state{}
	v.modeled, v.modeledProfile, v.modeledAccent = nil, 0, 1
	v.sampler = nil
	p := DefaultParams(lane)
	p.LevelDB, p.Pan = levelDB, pan
	if err := k.SetParams(lane, p); err != nil {
		return err
	}
	v.battery = battery
	v.alt = seq.NewHandAlternator(seq.HandLeft, 4)
	v.queue.Reset()
	v.role = role
	v.rollEnabled = rollEnabled
	v.lastHitFrame = 0
	v.hasLastHit = false
	v.strokeSeq = 0
	if k.dcCoeff == 0 {
		k.dcCoeff = detmath.Exp(-2 * math.Pi * 20 / k.rate)
	}
	return nil
}

// scheduleBandStroke plans one stroke into the lane's fixed contact queue
// at the current contact frame and never allocates. A flam is planned with
// its main contact one grace offset ahead, so the grace lands at the
// current frame. If the queue refuses (full, or its 128-frame block limit
// is reached), the pending contacts are dropped cleanly and one primary
// tap is retried into the empty queue rather than failing noisily.
func (v *laneVoice) scheduleBandStroke(k *Kit, lane Lane, velocity uint8, kind seq.StrokeKind, pressure float32) {
	frame := k.bandFrame
	if kind == seq.StrokeFlam {
		offset := int64(seq.FlamOffsetSamples(int(k.rate), seq.DefaultFlamMS))
		if offset <= 0 {
			offset = int64(0.026 * k.rate)
		}
		frame += offset
	}
	v.strokeSeq++
	if kind == seq.StrokeBuzz && v.hasLastHit && k.bandFrame-v.lastHitFrame < int64(0.065*float64(k.rate)) {
		h := uint64(k.seed)<<32 ^ v.strokeSeq*0x9e3779b97f4a7c15
		jitterSpan := 0.014
		if k.bandFrame-v.lastHitFrame >= int64(0.026*float64(k.rate)) {
			jitterSpan = 0.007
		}
		jitterFrames := int(float64(h&0xffff) / 65536.0 * jitterSpan * float64(k.rate))
		frame += int64(jitterFrames)
		if velocity > 0 {
			u := float64((h>>16)&0xffff) / 65536.0
			mv := int(float64(float64(velocity)*(0.84+float64(0.21*u))) + 0.5)
			if mv < 1 {
				mv = 1
			}
			if mv > 127 {
				mv = 127
			}
			velocity = uint8(mv)
		}
	}
	if kind == seq.StrokeBuzz && velocity > 0 {
		factor := 0.93
		if v.strokeSeq&1 == 0 {
			factor = 1.07
		}
		if !v.hasLastHit || k.bandFrame-v.lastHitFrame >= int64(0.026*float64(k.rate)) {
			// Slow phrase drift keyed on strokeSeq>>2 rather than alternating
			// per stroke so L/R handoffs do not pump at 11.9 Hz.
			driftH := uint64(k.seed)<<32 ^ (v.strokeSeq>>2)*0x9e3779b97f4a7c15
			factor = 0.97 + float64(0.06*(float64((driftH>>8)&0xffff)/65536.0))
			if !v.hasLastHit || k.bandFrame-v.lastHitFrame >= int64(0.065*float64(k.rate)) {
				h := uint64(k.seed)<<32 ^ v.strokeSeq*0x9e3779b97f4a7c15
				frame += int64(int(float64(h&0xffff) / 65536.0 * 0.009 * float64(k.rate)))
			}
		}
		mv := int(float64(float64(velocity)*factor) + 0.5)
		if mv < 1 {
			mv = 1
		}
		if mv > 127 {
			mv = 127
		}
		velocity = uint8(mv)
	}
	if v.queue.Len() >= seq.ContactQueueCapacity-16 {
		v.queue.Reset()
	}
	seed := uint64(k.seed)<<32 | uint64(uint32(lane+1)*0x9e3779b9)
	_, err := seq.PlanStrokeInto(v.alt, seed, frame, uint8(lane), v.strokeSeq, kind, velocity, pressure, 0, int(k.rate), &v.queue)
	if err != nil {
		v.queue.Reset()
		_, _ = seq.PlanStrokeInto(v.alt, seed, k.bandFrame, uint8(lane), v.strokeSeq, seq.StrokeTap, velocity, pressure, 0, int(k.rate), &v.queue)
	}
	v.lastHitFrame = k.bandFrame
	v.hasLastHit = true
}

// bandHitLane handles a Hit on a battery lane. It reports false when the
// lane is not battery-bound so the ordinary voices keep their behaviour.
func (k *Kit) bandHitLane(lane Lane, velocity uint8, accent bool) bool {
	v := &k.lanes[lane]
	if v.sampler != nil {
		// SetSampler supersedes a battery binding on the lane.
		v.clearBand()
		return false
	}
	if v.battery == nil {
		return false
	}
	if velocity == 0 {
		return true
	}
	vel := velocity
	if accent {
		vel = 127
	}
	rapid := v.hasLastHit && k.bandFrame-v.lastHitFrame <= int64(0.055*k.rate)
	kind := seq.StrokeTap
	pressure := float32(0.5)
	switch {
	case v.rollEnabled && rapid:
		kind = seq.StrokeBuzz
		pressure = 0.78 + 0.16*float32(vel)/127.0
	case accent:
		kind = seq.StrokeAccent
		// Keep snare accents below the 0.72 press-roll threshold in
		// modeledkit.Excite while leaving bass/plate accents untouched.
		if v.role == modeledkit.BandDrumSnare || v.role == modeledkit.BandDrumGrace || v.role == modeledkit.BandDrumConcertSnare {
			pressure = 0.66
		} else {
			pressure = 0.8
		}
	}
	v.scheduleBandStroke(k, lane, vel, kind, pressure)
	return true
}

// bandNoteOffLane handles NoteOff on a battery lane: pending contacts are
// dropped, and a crash or choke plate is damped cleanly. Other battery
// drums keep ringing, as a struck head does.
func (k *Kit) bandNoteOffLane(lane Lane, contact bool) bool {
	v := &k.lanes[lane]
	if v.sampler != nil {
		v.clearBand()
		return false
	}
	if v.battery == nil {
		return false
	}
	v.queue.Reset()
	if v.role == modeledkit.BandDrumCrash || v.role == modeledkit.BandDrumChoke || v.role == modeledkit.BandDrumOrchCrash {
		if contact {
			v.battery.Choke()
		} else {
			v.battery.Damp()
		}
	}
	return true
}

// bandNext excites the battery with every contact due at or before the
// current frame and renders one sample scaled by the lane level.
func (v *laneVoice) bandNext(k *Kit) float64 {
	if v.battery == nil {
		return 0
	}
	for {
		c, ok := v.queue.Peek()
		if !ok || c.Frame > k.bandFrame {
			break
		}
		v.queue.Pop()
		v.battery.ExciteContact(c)
	}
	return float64(v.battery.Next()) * v.level
}

// TriggerStroke plays one explicit marching stroke on a battery lane: a
// tap, accent, flam (grace ahead of the main contact), double (paired
// second hit) or buzz (pressed roll). On a lane with no battery binding it
// falls back to an ordinary Hit. It never allocates.
func (k *Kit) TriggerStroke(lane Lane, velocity uint8, stroke seq.StrokeKind, pressure float32) {
	if lane >= LaneCount {
		return
	}
	v := &k.lanes[lane]
	if v.sampler != nil {
		v.clearBand()
	}
	if v.battery == nil {
		k.Hit(lane, velocity, stroke == seq.StrokeAccent)
		return
	}
	if !v.enabled {
		return
	}
	if stroke == seq.StrokeAccent && pressure > 0.68 && (v.role == modeledkit.BandDrumSnare || v.role == modeledkit.BandDrumGrace || v.role == modeledkit.BandDrumConcertSnare) {
		// Snare accents stay below the press-roll threshold (0.72) in
		// modeledkit.Excite so they take the tap dynamic curve (v26).
		pressure = 0.68
	}
	v.scheduleBandStroke(k, lane, velocity, stroke, pressure)
}

// HitStroke is an alias for TriggerStroke.
func (k *Kit) HitStroke(lane Lane, velocity uint8, stroke seq.StrokeKind, pressure float32) {
	k.TriggerStroke(lane, velocity, stroke, pressure)
}
