//go:build !tinygo

package engine

import (
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/fx"
)

// insertParamsEnabled turns on the live controls of a track's inserts: the
// by-kind compressor rows (track.comp.*) and the 48 slot rows
// (insert.track.s<stage>.c<control>, kernel/engine/insert_slots.go). The core
// WebAssembly kernel does not carry them: portable images refuse a score that
// uses one (host/kernelimage), and insert_params_disabled.go compiles every
// hook below to nothing.
const insertParamsEnabled = true

// insertParamTrackDefaults holds the authored settings of a track's live
// insert stages, what a song start and a loop return to. It is nil for a track
// with no live stage.
type insertParamTrackDefaults struct {
	slots *insertStageSet
}

// insertParamValidator tells a host what a track's inserts accept. slots is a
// detached copy of the stages, so a host can check a preview value without
// reading the playing engine.
type insertParamValidator struct {
	compValid bool
	compAuto  bool // the compressor's makeup is automatic
	authored  bool // the value is one the score writes, not a live preview
	slots     *insertStageSet
}

// isInsertParam reports whether id is a live control of an inserted effect.
func isInsertParam(id kernel.ParamID) bool {
	return id >= kernel.ParamTrackCompThreshold && id <= kernel.ParamTrackCompGain || isInsertSlot(id)
}

// CompControlFits requires a single compressor stage for a track control.
func CompControlFits(track *TrackConfig) bool {
	return uniqueInsertKind(track, TrackEffectComp)
}

// insertControlError refuses a scene setting, an automation lane or a macro
// mapping of an insert control when the track cannot take it: a by-kind
// compressor control needs exactly one compressor, and a slot needs a stage of
// a kind that has the control. The values lo and hi (equal for a point of a
// lane or a scene setting, the two ends of a macro) must pass the processor's
// own check, so a bad number stops the load instead of faulting a playing
// engine. what names the refused thing, such as "automation".
func insertControlError(cfg *Config, track uint8, id kernel.ParamID, lo, hi float32, what string) error {
	if isInsertBusSlot(id) {
		return insertBusControlError(cfg, track, id, lo, hi, what)
	}
	if !isInsertParam(id) {
		return nil
	}
	if int(track) >= cfg.Tracks {
		return engineError("insert control " + what + " names a track that does not exist")
	}
	spec := &cfg.Track[track]
	var stage insertStage
	var control int
	if isInsertSlot(id) {
		index, c := decodeInsertSlot(id)
		if index >= len(spec.InsertChain) {
			return engineError("insert control " + what + " needs a stage in the track's insert chain")
		}
		stage, control = insertStageOfConfig(&spec.InsertChain[index]), c
		if control >= stage.controls() {
			return engineError("insert control " + what + " names a setting the effect at that stage does not have")
		}
		var kinds [MaxTrackInserts]TrackEffectKind
		count := min(len(spec.InsertChain), MaxTrackInserts)
		for i := 0; i < count; i++ {
			kinds[i] = spec.InsertChain[i].Kind
		}
		if row, ok := canonicalRowFor(&kinds, count, index, control); ok {
			return engineError("insert control " + what + ": " + slotRefusalForCanonical(row))
		}
	} else {
		if !CompControlFits(spec) {
			return engineError("compressor " + what + " requires exactly one compressor insert")
		}
		control = legacyCompControl(id)
		for _, s := range spec.InsertChain {
			if s.Kind == TrackEffectComp {
				stage = insertStageOfConfig(&s)
			}
		}
	}
	for _, v := range [2]float32{lo, hi} {
		check := stage
		check.set(control, float64(v))
		if err := check.validate(); err != nil {
			return engineError("insert control " + what + ": " + insertValueRefusal(stage.kind, control, v))
		}
	}
	return nil
}

// errInsertOlderRow is a fixed text: the render thread reaches insertError
// when a surviving preview's control gains an older row on a new engine.
// InsertSlotRefusal names the row, on the control thread.
var errInsertOlderRow = engineError("this control has an older row; address it by that row")

var errInsertSlotValue = engineError("the value is outside what the insert setting accepts")

// InsertSlotRefusal builds the sentence for a refused slot value: the effect's
// name and setting, the value, its unit and the range. It allocates, so call it
// on the control thread. effect names the effect at the stage ("sweep"); with
// no name the kind is used ("eq"). It returns "" when the value is accepted or
// the id is not a slot of this track.
func (v *PreviewParamValidator) InsertSlotRefusal(id kernel.ParamID, value float32, effect string) string {
	stage, control, ok := InsertSlotOf(id)
	if !ok || v.slots == nil || stage >= v.slots.n || !v.slots.stages[stage].live || control >= v.slots.stages[stage].controls() {
		return ""
	}
	if row := v.slots.canon[stage][control]; row != 0 {
		return slotRefusalForCanonical(row)
	}
	s := v.slots.stages[stage]
	s.set(control, float64(value))
	if s.validate() == nil {
		return ""
	}
	text := insertValueRefusal(s.kind, control, value)
	if effect != "" {
		text = effect + strings.TrimPrefix(text, insertKindName(s.kind))
	}
	return text
}

func (v *PreviewParamValidator) insertError(id kernel.ParamID, value float32) error {
	if stage, control, _, isSlot := decodeAnyInsertSlot(id); isSlot {
		set := v.slots
		if set == nil || stage >= set.n || !set.stages[stage].live || control >= set.stages[stage].controls() {
			return engineError("insert controls need a stage of a kind that has the control")
		}
		if set.canon[stage][control] != 0 {
			return errInsertOlderRow
		}
		s := set.stages[stage]
		// A live value for the makeup makes it a fixed number. Nothing could
		// give the automatic makeup back when a preview ends, so a preview of
		// it is refused instead. The score may write it: a song start puts the
		// written makeup back.
		if !v.authored && s.kind == TrackEffectComp && control == 4 && s.comp.MakeupAuto {
			return engineError("makeup is automatic; write makeup = <dB> to ride it live")
		}
		s.set(control, float64(value))
		if s.validate() != nil {
			// The sentence that names the value is built by InsertSlotRefusal on
			// the control thread; this error stays a fixed text, as the render
			// thread needs.
			return errInsertSlotValue
		}
		return nil
	}
	if isInsertParam(id) && !v.compValid {
		return engineError("compressor controls require exactly one compressor insert")
	}
	// A live gain makes the makeup a fixed number. Nothing could give the
	// automatic makeup back when a preview ends, so a preview of the gain
	// while makeup is automatic is refused instead.
	if id == kernel.ParamTrackCompGain && v.compAuto && !v.authored {
		return engineError("makeup is automatic; write makeup = <dB> to ride it live")
	}
	return nil
}

// ValidateAuthored is Validate for a value the score writes (a scene setting or
// an automation point) rather than a live preview. The score may set the gain
// of a compressor whose makeup is automatic: a song start puts the written
// makeup back, which a preview that ends has no way to do.
func (v *PreviewParamValidator) ValidateAuthored(id kernel.ParamID, value float32) error {
	authored := *v
	authored.compAuto, authored.authored = false, true
	return authored.Validate(id, value)
}

func (v *PreviewParamValidator) setInsertValid(chain *trackEffectChain, spec *TrackConfig) {
	if chain != nil {
		stage := chain.compStage()
		v.compValid = stage != nil
		v.compAuto = stage != nil && stage.Params().MakeupAuto
		v.slots = chain.captureInsertStages(true)
	} else if spec != nil {
		v.compValid = CompControlFits(spec)
		if v.compValid {
			for _, stage := range spec.InsertChain {
				if stage.Kind == TrackEffectComp && stage.Comp != nil {
					v.compAuto = stage.Comp.MakeupAuto
				}
			}
		}
		v.slots = configInsertStages(spec, true)
	}
}

// compStage returns the chain's one compressor, or nil with none or several.
func (c *trackEffectChain) compStage() *fx.Compressor {
	if c == nil {
		return nil
	}
	var found *fx.Compressor
	for i := 0; i < c.count; i++ {
		if c.stages[i].comp != nil {
			if found != nil {
				return nil
			}
			found = c.stages[i].comp
		}
	}
	return found
}

func (c *trackEffectChain) compParams() (fx.CompParams, bool) {
	s := c.compStage()
	if s == nil {
		return fx.CompParams{}, false
	}
	return s.Params(), true
}

// setCompParam changes one field of the compressor's parameters. The
// compressor glides to the new value over its own 5 ms smoothing, as the
// by-kind fx.comp.* controls do, so a step does not click.
func (c *trackEffectChain) setCompParam(id kernel.ParamID, value float32) error {
	s := c.compStage()
	if s == nil {
		return engineError("compressor controls require exactly one compressor insert")
	}
	params := s.Params()
	switch id {
	case kernel.ParamTrackCompThreshold:
		params.Threshold = float64(value)
	case kernel.ParamTrackCompRatio:
		params.Ratio = float64(value)
	case kernel.ParamTrackCompAttack:
		params.AttackMs = float64(value)
	case kernel.ParamTrackCompRelease:
		params.ReleaseMs = float64(value)
	case kernel.ParamTrackCompGain:
		params.MakeupAuto, params.MakeupDB = false, float64(value)
	default:
		return engineError("unknown compressor control")
	}
	return s.SetParams(params)
}

// setInsertParam applies a live insert control. It reports false for an id it
// does not own; for one it owns it faults on failure and reports true.
func (e *Engine) setInsertParam(track int, id kernel.ParamID, value float32, immediate bool) bool {
	if !isInsertParam(id) {
		return false
	}
	if track < 0 || track >= e.tracks {
		e.fault(FaultParam)
		return true
	}
	chain := e.voices[track].chain
	if isInsertSlot(id) {
		stage, control := decodeInsertSlot(id)
		if chain.setSlot(stage, control, value, immediate) != nil {
			e.fault(FaultParam)
		}
		return true
	}
	if chain.setCompParam(id, value) != nil {
		e.fault(FaultParam)
	}
	return true
}

func (e *Engine) captureInsertDefaults(v *voiceSlot, p *sceneTrackParameters) {
	p.slots = v.chain.captureInsertStages(true)
}

// restoreInsertDefaults returns every live stage to its authored settings and
// reports false on failure.
func (e *Engine) restoreInsertDefaults(v *voiceSlot, p *sceneTrackParameters) bool {
	if p.slots == nil {
		return true
	}
	for i := 0; i < p.slots.n; i++ {
		if !p.slots.stages[i].live {
			continue
		}
		if v.chain.applyInsertStage(i, &p.slots.stages[i], true) != nil {
			return false
		}
	}
	return true
}

// authoredInsertStage finds the authored stage and control behind an insert
// row: a slot names its stage, a by-kind compressor row names the one
// compressor.
func authoredInsertStage(p *sceneTrackParameters, id kernel.ParamID) (stage *insertStage, control int) {
	if p.slots == nil {
		return nil, 0
	}
	if isInsertSlot(id) {
		index, control := decodeInsertSlot(id)
		if index >= p.slots.n || !p.slots.stages[index].live {
			return nil, 0
		}
		return &p.slots.stages[index], control
	}
	for i := 0; i < p.slots.n; i++ {
		if p.slots.stages[i].kind == TrackEffectComp && p.slots.stages[i].live {
			if stage != nil {
				return nil, 0 // two compressors: no by-kind row addresses either
			}
			stage = &p.slots.stages[i]
		}
	}
	return stage, legacyCompControl(id)
}

// authoredInsertValue reads an insert control from the authored snapshot as
// the value a command carries. It reports false for number when the value is
// not one number (a compressor's automatic makeup).
func authoredInsertValue(p *sceneTrackParameters, id kernel.ParamID) (value float32, number, handled bool) {
	if !isInsertParam(id) {
		return 0, false, false
	}
	stage, control := authoredInsertStage(p, id)
	if stage == nil || control >= stage.controls() {
		return 0, false, true
	}
	v, number := stage.get(control)
	return float32(v), number, true
}

// restoreInsertLane returns a lane's control to its authored value when that
// is not one number (automatic makeup). It reports whether it handled the lane.
func (e *Engine) restoreInsertLane(lane automationLane, base *sceneParameterState) bool {
	if isInsertBusSlot(lane.id) {
		return e.restoreBusInsertLane(lane, base)
	}
	if !isInsertParam(lane.id) || lane.track == 0xff || int(lane.track) >= e.tracks {
		return false
	}
	authored, control := authoredInsertStage(&base.tracks[lane.track], lane.id)
	if authored == nil || authored.kind != TrackEffectComp || control != 4 {
		return false
	}
	chain := e.voices[lane.track].chain
	index := -1
	if isInsertSlot(lane.id) {
		index, _ = decodeInsertSlot(lane.id)
	} else if i, ok := chain.uniqueStage(TrackEffectComp); ok {
		index = i
	}
	now := chain.insertStageNow(index)
	if !now.live || now.kind != TrackEffectComp {
		return false
	}
	now.comp.MakeupAuto, now.comp.MakeupDB = authored.comp.MakeupAuto, authored.comp.MakeupDB
	if chain.applyInsertStage(index, &now, false) != nil {
		e.fault(FaultParam)
	}
	return true
}

// InsertSlotKind names the kind of effect (eq, drive, comp, ampcab, chorus,
// delay, reverb) that the validator's track holds at the slot's stage, or "".
// A preview records it with the effect's name, so a rebuilt engine that puts
// another kind there under the same name retires the preview.
func (v *PreviewParamValidator) InsertSlotKind(id kernel.ParamID) string {
	stage, _, ok := InsertSlotOf(id)
	if !ok || v.slots == nil || stage >= v.slots.n {
		return ""
	}
	return insertKindName(v.slots.stages[stage].kind)
}

// InsertSlotHasOlderRow reports whether the slot's control is also moved by an
// older by-kind row on this track.
func (v *PreviewParamValidator) InsertSlotHasOlderRow(id kernel.ParamID) bool {
	stage, control, ok := InsertSlotOf(id)
	return ok && v.slots != nil && stage < v.slots.n && control < insertControls && v.slots.canon[stage][control] != 0
}

// InsertSlotSetting names the setting of a slot on this track ("frequency"), or "".
func (v *PreviewParamValidator) InsertSlotSetting(id kernel.ParamID) string {
	stage, control, ok := InsertSlotOf(id)
	if !ok || v.slots == nil || stage >= v.slots.n {
		return ""
	}
	controls := paramdefs.InsertKindControls(insertKindName(v.slots.stages[stage].kind))
	if control >= len(controls) {
		return ""
	}
	return controls[control].Name
}

// insertBusControlError is insertControlError for a group bus slot: bus is the
// command's track byte, the bus's index.
func insertBusControlError(cfg *Config, bus uint8, id kernel.ParamID, lo, hi float32, what string) error {
	if int(bus) >= len(cfg.GroupBuses) {
		return engineError("insert control " + what + " names a group bus that does not exist")
	}
	chain := cfg.GroupBuses[bus].InsertChain
	index, control, _, _ := decodeAnyInsertSlot(id)
	if index >= len(chain) {
		return engineError("insert control " + what + " needs a stage in the group bus's insert chain")
	}
	stage := insertStageOfConfig(&chain[index])
	if control >= stage.controls() {
		return engineError("insert control " + what + " names a setting the effect at that stage does not have")
	}
	for _, v := range [2]float32{lo, hi} {
		check := stage
		check.set(control, float64(v))
		if err := check.validate(); err != nil {
			return engineError("insert control " + what + ": " + insertValueRefusal(stage.kind, control, v))
		}
	}
	return nil
}

// restoreBusInsertLane returns a bus slot lane's control to its authored value
// when that is not one number (a compressor's automatic makeup).
func (e *Engine) restoreBusInsertLane(lane automationLane, base *sceneParameterState) bool {
	if int(lane.track) >= len(e.groupBuses) {
		return false
	}
	p := base.groupBuses[lane.track].slots
	index, control, _, _ := decodeAnyInsertSlot(lane.id)
	if p == nil || index >= p.n || !p.stages[index].live || p.stages[index].kind != TrackEffectComp || control != 4 {
		return false
	}
	chain := e.groupBuses[lane.track].chain
	now := chain.insertStageNow(index)
	if !now.live || now.kind != TrackEffectComp {
		return false
	}
	now.comp.MakeupAuto, now.comp.MakeupDB = p.stages[index].comp.MakeupAuto, p.stages[index].comp.MakeupDB
	if chain.applyInsertStage(index, &now, false) != nil {
		e.fault(FaultParam)
	}
	return true
}

// BusPreviewValidator captures what a group bus's insert chain accepts, as
// PreviewParamValidator does for a track. Capture it before the engine renders.
func (e *Engine) BusPreviewValidator(bus int) PreviewParamValidator {
	var validator PreviewParamValidator
	if bus >= 0 && bus < len(e.groupBuses) {
		validator.slots = e.groupBuses[bus].chain.captureInsertStages(false)
	}
	return validator
}

// PrepareBusValidators prepares detached validation of the group buses'
// insert slots from a configuration, without building an engine.
func PrepareBusValidators(cfg *Config) [MaxGroupBuses]PreviewParamValidator {
	var validators [MaxGroupBuses]PreviewParamValidator
	for i := 0; i < len(cfg.GroupBuses) && i < MaxGroupBuses; i++ {
		spec := TrackConfig{InsertChain: cfg.GroupBuses[i].InsertChain}
		validators[i].slots = configInsertStages(&spec, false)
	}
	return validators
}

// BusInsertCount is how many stages the engine's group bus has.
func (e *Engine) BusInsertCount(bus int) int {
	if bus < 0 || bus >= len(e.groupBuses) || e.groupBuses[bus].chain == nil {
		return 0
	}
	return e.groupBuses[bus].chain.count
}

// busInsertMacroFits reports whether a macro mapping names a group bus slot
// row and an existing bus: the mapping's track byte is the bus's index.
func busInsertMacroFits(id kernel.ParamID, bus uint8, cfg *Config) bool {
	return isInsertBusSlot(id) && int(bus) < len(cfg.GroupBuses)
}
