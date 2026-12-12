//go:build !tinygo

package engine

import (
	"math"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// Insert control slots.
//
// The registry rows insert.track.s<stage>.c<control> address the live settings
// of the effect at one position of a track's insert chain. The stage is the
// position (0 to 7) and the control (0 to 5) is the setting's place in the
// kind's table below, which internal/paramdefs/insert_controls.go mirrors for
// the score's names, units and ranges (TestInsertSlotTableMatchesEngine keeps
// the two equal).
//
//	kind     c0         c1     c2      c3      c4        c5
//	eq       frequency  q      gain
//	drive    gain       tone   mix
//	comp     threshold  ratio  attack  release makeup    mix
//	ampcab   drive      tone   output
//	chorus   rate       depth  spread  mix
//	delay    feedback   mix    damp    width
//	reverb   mix        decay  damp    size    predelay  highpass
//
// A control moves through the processor's own setter, the one the by-kind
// effect rows use, so it has that stage's own smoothing: nothing here adds a
// glide or removes one. The code allocates nothing and takes no lock.
//
// A new kind (the clipper of R1-1) adds one InsertKind to the paramdefs table,
// one case to each of the five methods of insertStage below, and one case to
// applyInsertStage and insertStageNow.

// insertStage holds the settings of one insert stage that slots can reach.
// Only the field of the stage's kind is meaningful.
type insertStage struct {
	kind   TrackEffectKind
	live   bool // the stage has slot controls (a dynamic EQ has none)
	band   pro.Band
	drive  fx.DriveParams
	comp   fx.CompParams
	amp    ampcab.Params
	chorus chorus.Params
	delay  fx.DelayParams
	reverb fx.ReverbParams
}

// insertStageSet is a detached copy of a track's stages, for validation.
type insertStageSet struct {
	n      int
	stages [MaxTrackInserts]insertStage
	// canon holds, for a control that an older by-kind row (track.comp.*,
	// track.eq.*, track.drive.*, amp.*, chorus.*) also moves, that row's id,
	// else 0. A slot id for such a control is refused: one id per control.
	canon [MaxTrackInserts][insertControls]kernel.ParamID
}

const (
	insertSlotFirst = kernel.ParamInsertTrackS0C0
	insertSlotLast  = kernel.ParamInsertTrackS7C5
	insertControls  = 6
)

// isInsertSlot reports whether id is one of the 48 track slot rows.
func isInsertSlot(id kernel.ParamID) bool { return id >= insertSlotFirst && id <= insertSlotLast }

// The 48 group bus slot rows follow the track rows in the same order. A
// command for one carries the bus's index in its track byte.
const (
	insertBusSlotFirst = kernel.ParamInsertBusS0C0
	insertBusSlotLast  = kernel.ParamInsertBusS7C5
)

// isInsertBusSlot reports whether id is one of the 48 group bus slot rows.
func isInsertBusSlot(id kernel.ParamID) bool {
	return id >= insertBusSlotFirst && id <= insertBusSlotLast
}

// IsInsertSlotParam reports whether id is a slot row of a track or a group
// bus, for hosts that must not send one to a portable kernel.
func IsInsertSlotParam(id kernel.ParamID) bool { return isInsertSlot(id) || isInsertBusSlot(id) }

// IsInsertBusSlotParam reports whether id is a group bus slot row.
func IsInsertBusSlotParam(id kernel.ParamID) bool { return isInsertBusSlot(id) }

// InsertBusSlotParam returns the bus row of a stage and a control.
func InsertBusSlotParam(stage, control int) (kernel.ParamID, bool) {
	if stage < 0 || stage >= MaxTrackInserts || control < 0 || control >= insertControls {
		return 0, false
	}
	return insertBusSlotFirst + kernel.ParamID(stage*insertControls+control), true
}

// decodeAnyInsertSlot splits a track or bus slot row into stage and control.
func decodeAnyInsertSlot(id kernel.ParamID) (stage, control int, bus, ok bool) {
	switch {
	case isInsertSlot(id):
		stage, control = decodeInsertSlot(id)
		return stage, control, false, true
	case isInsertBusSlot(id):
		n := int(id - insertBusSlotFirst)
		return n / insertControls, n % insertControls, true, true
	}
	return 0, 0, false, false
}

// InsertSlotParam returns the row of a stage and a control.
func InsertSlotParam(stage, control int) (kernel.ParamID, bool) {
	if stage < 0 || stage >= MaxTrackInserts || control < 0 || control >= insertControls {
		return 0, false
	}
	return insertSlotFirst + kernel.ParamID(stage*insertControls+control), true
}

// decodeInsertSlot splits a slot row into its stage and control.
func decodeInsertSlot(id kernel.ParamID) (stage, control int) {
	n := int(id - insertSlotFirst)
	return n / insertControls, n % insertControls
}

// InsertSlotOf reports the stage and control of a slot row.
func InsertSlotOf(id kernel.ParamID) (stage, control int, ok bool) {
	stage, control, _, ok = decodeAnyInsertSlot(id)
	return stage, control, ok
}

// insertStageOfConfig reads the settings of a configured stage.
func insertStageOfConfig(c *TrackEffectConfig) insertStage {
	s := insertStage{kind: c.Kind}
	switch c.Kind {
	case TrackEffectEQ:
		if c.EQ != nil && !c.usesExtraEQ() { // a dynamic EQ, or an EQ on the mid or side channel, has no plain stage
			s.band, s.live = *c.EQ, true
		}
	case TrackEffectDrive:
		if c.Drive != nil {
			s.drive, s.live = *c.Drive, true
		}
	case TrackEffectComp:
		if c.Comp != nil {
			s.comp, s.live = *c.Comp, true
		}
	case TrackEffectAmpCab:
		if c.AmpCab != nil {
			s.amp, s.live = *c.AmpCab, true
		}
	case TrackEffectChorus:
		if c.Chorus != nil {
			s.chorus, s.live = *c.Chorus, true
		}
	case TrackEffectDelay:
		if c.Delay != nil {
			s.delay, s.live = *c.Delay, true
		}
	case TrackEffectReverb:
		if c.Reverb != nil {
			s.reverb, s.live = *c.Reverb, true
		}
	}
	return s
}

// InsertSlotControls reports how many slot controls a configured stage has,
// and for a stage with none, why.
func InsertSlotControls(c TrackEffectConfig) (count int, why string) {
	s := insertStageOfConfig(&c)
	if !s.live {
		if c.Kind == TrackEffectEQ && c.usesExtraEQ() {
			return 0, "a dynamic EQ, or an EQ on the mid or side channel, has no live controls"
		}
		return 0, "this kind has no live controls"
	}
	return s.controls(), ""
}

// InsertSlotValues returns the authored value of each slot control of a
// configured stage, in slot order. number[i] is false for a value that is not
// one number: the compressor's automatic makeup.
func InsertSlotValues(c TrackEffectConfig) (values [insertControls]float64, number [insertControls]bool) {
	s := insertStageOfConfig(&c)
	for i := 0; i < s.controls(); i++ {
		values[i], number[i] = s.get(i)
	}
	return values, number
}

// InsertSlotProbe checks a value for a kind's control against the processor's
// own Validate, on the kind's default settings. The paramdefs table must give
// the same verdict at its edges.
func InsertSlotProbe(c TrackEffectConfig, control int, value float64) error {
	s := insertStageOfConfig(&c)
	if !s.live || control < 0 || control >= s.controls() {
		return engineError("insert control does not exist")
	}
	s.set(control, value)
	return s.validate()
}

// controls is how many slot controls the stage has.
func (s *insertStage) controls() int {
	if !s.live {
		return 0
	}
	switch s.kind {
	case TrackEffectEQ, TrackEffectDrive, TrackEffectAmpCab:
		return 3
	case TrackEffectChorus, TrackEffectDelay:
		return 4
	case TrackEffectComp, TrackEffectReverb:
		return 6
	}
	return 0
}

// get reads control i. number is false when the value is not one number.
func (s *insertStage) get(i int) (value float64, number bool) {
	number = true
	switch s.kind {
	case TrackEffectEQ:
		value = [...]float64{s.band.FrequencyHz, s.band.Q, s.band.GainDB}[i]
	case TrackEffectDrive:
		value = [...]float64{s.drive.GainDB, s.drive.ToneHz, s.drive.Mix}[i]
	case TrackEffectComp:
		value = [...]float64{s.comp.Threshold, s.comp.Ratio, s.comp.AttackMs, s.comp.ReleaseMs, s.comp.MakeupDB, s.comp.Mix}[i]
		number = i != 4 || !s.comp.MakeupAuto
	case TrackEffectAmpCab:
		value = [...]float64{s.amp.Drive, s.amp.Tone, s.amp.Output}[i]
	case TrackEffectChorus:
		value = [...]float64{s.chorus.Rate, s.chorus.Depth, s.chorus.Spread, s.chorus.Mix}[i]
	case TrackEffectDelay:
		value = [...]float64{s.delay.Feedback, s.delay.Mix, s.delay.DampHz, s.delay.Width}[i]
	case TrackEffectReverb:
		value = [...]float64{s.reverb.Mix, s.reverb.DecaySec * 1000, s.reverb.DampHz, s.reverb.Size, s.reverb.PredelayMs, s.reverb.HighpassHz}[i]
	}
	return value, number
}

// set writes control i. Writing a compressor's makeup replaces automatic makeup.
func (s *insertStage) set(i int, v float64) {
	switch s.kind {
	case TrackEffectEQ:
		*[...]*float64{&s.band.FrequencyHz, &s.band.Q, &s.band.GainDB}[i] = v
	case TrackEffectDrive:
		*[...]*float64{&s.drive.GainDB, &s.drive.ToneHz, &s.drive.Mix}[i] = v
	case TrackEffectComp:
		if i == 4 {
			s.comp.MakeupAuto = false
		}
		*[...]*float64{&s.comp.Threshold, &s.comp.Ratio, &s.comp.AttackMs, &s.comp.ReleaseMs, &s.comp.MakeupDB, &s.comp.Mix}[i] = v
	case TrackEffectAmpCab:
		*[...]*float64{&s.amp.Drive, &s.amp.Tone, &s.amp.Output}[i] = v
	case TrackEffectChorus:
		*[...]*float64{&s.chorus.Rate, &s.chorus.Depth, &s.chorus.Spread, &s.chorus.Mix}[i] = v
	case TrackEffectDelay:
		*[...]*float64{&s.delay.Feedback, &s.delay.Mix, &s.delay.DampHz, &s.delay.Width}[i] = v
	case TrackEffectReverb:
		if i == 1 {
			v /= 1000 // the control is milliseconds, the processor takes seconds
		}
		*[...]*float64{&s.reverb.Mix, &s.reverb.DecaySec, &s.reverb.DampHz, &s.reverb.Size, &s.reverb.PredelayMs, &s.reverb.HighpassHz}[i] = v
	}
}

// validate runs the processor's own check on the stage's settings.
func (s *insertStage) validate() error {
	switch s.kind {
	case TrackEffectEQ:
		return validateEQBand(&s.band, 44_100) // 44.1 kHz is the lowest rate, so its limit is the tightest
	case TrackEffectDrive:
		return s.drive.Validate()
	case TrackEffectComp:
		return s.comp.Validate()
	case TrackEffectAmpCab:
		return s.amp.Validate()
	case TrackEffectChorus:
		return s.chorus.Validate()
	case TrackEffectDelay:
		return s.delay.Validate()
	case TrackEffectReverb:
		return s.reverb.Validate()
	}
	return engineError("insert stage has no live controls")
}

// insertStageNow reads the settings the stage's processor is moving toward.
func (c *trackEffectChain) insertStageNow(i int) insertStage {
	if c == nil || i < 0 || i >= c.count {
		return insertStage{}
	}
	st := &c.stages[i]
	switch {
	case st.eq != nil:
		return insertStage{kind: TrackEffectEQ, live: true, band: st.eqBand}
	case st.drive != nil:
		return insertStage{kind: TrackEffectDrive, live: true, drive: st.drive.Params()}
	case st.comp != nil:
		return insertStage{kind: TrackEffectComp, live: true, comp: st.comp.Params()}
	case st.amp != nil:
		return insertStage{kind: TrackEffectAmpCab, live: true, amp: st.amp.Params()}
	case st.chorus != nil:
		return insertStage{kind: TrackEffectChorus, live: true, chorus: st.chorus.Params()}
	case st.delay != nil:
		return insertStage{kind: TrackEffectDelay, live: true, delay: st.delay.Params()}
	case st.reverb != nil:
		return insertStage{kind: TrackEffectReverb, live: true, reverb: st.reverb.Params()}
	}
	return insertStage{}
}

// applyInsertStage sends settings to the stage's processor. immediate asks for
// the processors that have a snapping setter to snap; the others glide as they
// always do.
func (c *trackEffectChain) applyInsertStage(i int, s *insertStage, immediate bool) error {
	if c == nil || i < 0 || i >= c.count || !s.live {
		return engineError("insert stage has no live controls")
	}
	st := &c.stages[i]
	switch s.kind {
	case TrackEffectEQ:
		if st.eq == nil {
			break
		}
		if err := st.eq.SetBand(0, s.band); err != nil {
			return err
		}
		st.eqBand = s.band
		return nil
	case TrackEffectDrive:
		if st.drive == nil {
			break
		}
		if immediate {
			return st.drive.SetParamsImmediate(s.drive)
		}
		return st.drive.SetParams(s.drive)
	case TrackEffectComp:
		if st.comp == nil {
			break
		}
		return st.comp.SetParams(s.comp)
	case TrackEffectAmpCab:
		if st.amp == nil {
			break
		}
		if immediate {
			return st.amp.SetParamsImmediate(s.amp)
		}
		return st.amp.SetParams(s.amp)
	case TrackEffectChorus:
		if st.chorus == nil {
			break
		}
		if immediate {
			return st.chorus.SetParamsImmediate(s.chorus)
		}
		return st.chorus.SetParams(s.chorus)
	case TrackEffectDelay:
		if st.delay == nil {
			break
		}
		return st.delay.SetParams(s.delay)
	case TrackEffectReverb:
		if st.reverb == nil {
			break
		}
		return st.reverb.SetParams(s.reverb)
	}
	return engineError("insert stage does not match the control's kind")
}

// setSlot moves one control of one stage.
func (c *trackEffectChain) setSlot(stage, control int, value float32, immediate bool) error {
	now := c.insertStageNow(stage)
	if !now.live || control >= now.controls() {
		return engineError("insert control does not exist on this stage")
	}
	v := float64(value)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return engineError("insert control value is not finite")
	}
	now.set(control, v)
	if err := now.validate(); err != nil {
		return err
	}
	return c.applyInsertStage(stage, &now, immediate)
}

// uniqueStage returns the index of the chain's only stage of a kind.
func (c *trackEffectChain) uniqueStage(kind TrackEffectKind) (int, bool) {
	found, n := -1, 0
	for i := 0; c != nil && i < c.count; i++ {
		if c.insertStageNow(i).kind == kind && c.insertStageNow(i).live {
			found, n = i, n+1
		}
	}
	return found, n == 1
}

// canonicalRowFor maps a slot to the older by-kind row that moves the same
// control, when the stage is the only one of its kind in the chain (kinds lists
// the kind of every stage; dynamic and mid/side EQs count as EQs, as the
// resolver counts them). The older row is the canonical address.
func canonicalRowFor(kinds *[MaxTrackInserts]TrackEffectKind, count, stage, control int) (kernel.ParamID, bool) {
	if stage < 0 || stage >= count || count > MaxTrackInserts {
		return 0, false
	}
	kind, n := kinds[stage], 0
	for _, k := range kinds[:count] {
		if k == kind {
			n++
		}
	}
	if n != 1 {
		return 0, false
	}
	switch kind {
	case TrackEffectEQ:
		return kernel.ParamTrackEqFrequency + kernel.ParamID(control), control < 3
	case TrackEffectDrive:
		return kernel.ParamTrackDriveGain + kernel.ParamID(control), control < 3
	case TrackEffectComp:
		if control < 4 {
			return kernel.ParamTrackCompThreshold + kernel.ParamID(control), true
		}
		if control == 4 {
			return kernel.ParamTrackCompGain, true
		}
	case TrackEffectAmpCab:
		return kernel.ParamAmpDrive + kernel.ParamID(control), control < 3
	case TrackEffectChorus:
		return kernel.ParamChorusRate + kernel.ParamID(control), control < 4
	}
	return 0, false
}

// chainKinds lists the kind of every stage of a built chain. A stage that is an
// EQ of any sort counts as an EQ.
func (c *trackEffectChain) chainKinds() (kinds [MaxTrackInserts]TrackEffectKind, count int) {
	for i := 0; c != nil && i < c.count && i < MaxTrackInserts; i++ {
		st := &c.stages[i]
		if st.eq != nil || st.dynEQ != nil || st.msEQ != nil {
			kinds[i] = TrackEffectEQ
		} else {
			kinds[i] = c.insertStageNow(i).kind
		}
		count++
	}
	return kinds, count
}

func (c *trackEffectChain) legacyInsertParam(stage, control int) (kernel.ParamID, bool) {
	kinds, count := c.chainKinds()
	return canonicalRowFor(&kinds, count, stage, control)
}

// slotRefusalForCanonical is the refusal of a slot id whose control has an older row.
func slotRefusalForCanonical(row kernel.ParamID) string {
	return "this control has an older row, " + kernel.Params[row].Name + ": address it by that row (writing the effect's name in a score resolves there)"
}

// insertKindName is the kind word of paramdefs.InsertKinds.
func insertKindName(k TrackEffectKind) string {
	switch k {
	case TrackEffectEQ:
		return "eq"
	case TrackEffectDrive:
		return "drive"
	case TrackEffectComp:
		return "comp"
	case TrackEffectAmpCab:
		return "ampcab"
	case TrackEffectChorus:
		return "chorus"
	case TrackEffectDelay:
		return "delay"
	case TrackEffectReverb:
		return "reverb"
	}
	return ""
}

// insertValueRefusal names the setting, the value, its unit and the range, from
// the kind table: "eq.frequency = 30000Hz is outside 10Hz to 19845Hz".
func insertValueRefusal(kind TrackEffectKind, control int, value float32) string {
	controls := paramdefs.InsertKindControls(insertKindName(kind))
	if control < 0 || control >= len(controls) {
		return "insert control does not exist"
	}
	return paramdefs.InsertValueRefusal(insertKindName(kind)+"."+controls[control].Name, controls[control], float64(value))
}

// canonicalInsertParam returns the id a saved value is kept under: the by-kind
// row when the slot has one, else the slot row.
func (e *Engine) canonicalInsertParam(track uint8, id kernel.ParamID) kernel.ParamID {
	if !isInsertSlot(id) || int(track) >= e.tracks {
		return id
	}
	stage, control := decodeInsertSlot(id)
	if legacy, ok := e.voices[track].chain.legacyInsertParam(stage, control); ok {
		return legacy
	}
	return id
}

// captureInsertStages copies the settings of every live stage, or returns nil
// when the chain has none.
func (c *trackEffectChain) captureInsertStages(olderRows bool) *insertStageSet {
	if c == nil {
		return nil
	}
	var set *insertStageSet
	for i := 0; i < c.count; i++ {
		s := c.insertStageNow(i)
		if !s.live {
			continue
		}
		if set == nil {
			set = new(insertStageSet)
			set.n = c.count
		}
		set.stages[i] = s
	}
	if set != nil && olderRows {
		kinds, count := c.chainKinds()
		for i := 0; i < set.n && i < MaxTrackInserts; i++ {
			for control := 0; control < set.stages[i].controls(); control++ {
				set.canon[i][control], _ = canonicalRowFor(&kinds, count, i, control)
			}
		}
	}
	return set
}

// configInsertStages is captureInsertStages for a configuration.
func configInsertStages(spec *TrackConfig, olderRows bool) *insertStageSet {
	var set *insertStageSet
	for i := range spec.InsertChain {
		if i >= MaxTrackInserts {
			break
		}
		s := insertStageOfConfig(&spec.InsertChain[i])
		if !s.live {
			continue
		}
		if set == nil {
			set = new(insertStageSet)
			set.n = min(len(spec.InsertChain), MaxTrackInserts)
		}
		set.stages[i] = s
	}
	if set != nil && olderRows {
		var kinds [MaxTrackInserts]TrackEffectKind
		count := 0
		for i := range spec.InsertChain {
			if i < MaxTrackInserts {
				kinds[i] = spec.InsertChain[i].Kind
				count++
			}
		}
		for i := 0; i < set.n && i < MaxTrackInserts; i++ {
			for control := 0; control < set.stages[i].controls(); control++ {
				set.canon[i][control], _ = canonicalRowFor(&kinds, count, i, control)
			}
		}
	}
	return set
}

// legacyCompControl maps a by-kind compressor row to its slot control.
func legacyCompControl(id kernel.ParamID) int {
	if id == kernel.ParamTrackCompGain {
		return 4
	}
	return int(id - kernel.ParamTrackCompThreshold)
}
