package project

import (
	"fmt"
	"math"
	"os"
	"strings"

	"m31labs.dev/cicada/host/irasset"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/convolution"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/mix"
)

// MasterHasInsert distinguishes host-owned master effects from kernel returns.
func MasterHasInsert(p *Project, id string) bool {
	if p.Master != nil {
		for _, name := range p.Master.Mixer.Inserts {
			if name == id {
				return true
			}
		}
	}
	return false
}

// MasterHasLimiter reports whether the score's master insert chain contains a
// limiter. Export loudness gain enters immediately before the last limiter.
func MasterHasLimiter(p *Project) bool {
	if p == nil || p.Master == nil {
		return false
	}
	for _, name := range p.Master.Mixer.Inserts {
		for _, effect := range p.Effects {
			if effect.ID == name && semanticEffectKind(effect) == "limiter" {
				return true
			}
		}
	}
	return false
}

// MasterLimiterCeilingDBTP returns the lowest ceiling of the limiters in the
// master insert chain, the one that bounds the output, and whether the chain
// has a limiter.
func MasterLimiterCeilingDBTP(p *Project) (float64, bool) {
	if p == nil || p.Master == nil {
		return 0, false
	}
	lowest, found := 0.0, false
	for _, name := range p.Master.Mixer.Inserts {
		for _, effect := range p.Effects {
			if effect.ID != name || semanticEffectKind(effect) != "limiter" {
				continue
			}
			ceiling := pro.DefaultParams().Limiter.CeilingDBTP
			if v, ok := effect.Params["ceiling"]; ok && v.Number != nil {
				ceiling = *v.Number
			}
			if !found || ceiling < lowest {
				lowest, found = ceiling, true
			}
		}
	}
	return lowest, found
}

// LastMasterLimiterCeilingDBTP returns the ceiling of the last master limiter.
func LastMasterLimiterCeilingDBTP(p *Project) (float64, bool) {
	if p == nil || p.Master == nil {
		return 0, false
	}
	ceiling, found := 0.0, false
	for _, name := range p.Master.Mixer.Inserts {
		for _, effect := range p.Effects {
			if effect.ID == name && semanticEffectKind(effect) == "limiter" {
				ceiling = pro.DefaultParams().Limiter.CeilingDBTP
				if v, ok := effect.Params["ceiling"]; ok && v.Number != nil {
					ceiling = *v.Number
				}
				found = true
			}
		}
	}
	return ceiling, found
}

type masterChain struct {
	stages []engine.StereoProcessor
	// limiters holds each limiter stage's reduction reading, delayed by the
	// latency of the stages after it so it lines up with the chain output
	// frame it affects.
	limiters []limiterReading
	// gainAt is the stage the export gain enters ahead of: the last limiter,
	// the clipper directly before it, or len(stages) when the chain has no
	// limiter. It is -1 when that stage is the first one, so the gain joins
	// the master level ahead of the chain. gain is 1 in playback.
	gainAt int
	gain   float32
	// exportLimiter is the index in limiters of the chain's last limiter, the
	// one the export gain drives, or -1 when the chain has none.
	exportLimiter int
	// earlyLimiter is set when a limiter runs ahead of the gain point. Its
	// reading counts in LimiterGainReductionDB, so a replay that skips the
	// stages ahead of the gain point would lose it: such a chain takes no tap.
	earlyLimiter bool
	// tap, when set, stores or replays the signal at the gain point (see
	// GainPointTap).
	tap *GainPointTap
}

// GainPointTap carries the signal at a master chain's export gain point from
// one render to the next. Everything ahead of the gain point runs as in
// playback, whatever the export gain, so a render that changes only the export
// gain can start from the stored signal: a capture appends each frame's left
// and right samples to Frames as the chain runs, and a replay feeds the chain
// from Frames, in order, and runs only the gain, the last limiter and the
// stages after it. The stages ahead of the gain point do not run in a replay.
//
// render.MasterCache keeps one per render and gives it a block of frames at a
// time; Rewind starts the next block.
type GainPointTap struct {
	Frames []float32 // interleaved left and right samples
	Mode   GainPointTapMode
	next   int // frames a replay has read from Frames
	short  bool
}

// GainPointTapMode says what a GainPointTap does with the chain's signal.
type GainPointTapMode uint8

const (
	GainPointOff     GainPointTapMode = iota // the chain runs as without a tap
	GainPointCapture                         // append the gain-point signal to Frames
	GainPointReplay                          // read the gain-point signal from Frames
)

// Rewind starts a new block: a capture appends to Frames from its start, and a
// replay reads it from its start.
func (t *GainPointTap) Rewind() {
	t.next = 0
	if t.Mode == GainPointCapture {
		t.Frames = t.Frames[:0]
	}
}

// SetMasterGainPointTap attaches tap to a master chain from PrepareMaster and
// reports true when the chain's gain point is inside it (GainBeforeLastLimiter
// or GainAfterChain) and no limiter runs ahead of that point. It reports false,
// and attaches nothing, otherwise: the caller then stores the master input.
func SetMasterGainPointTap(processor engine.StereoProcessor, tap *GainPointTap) bool {
	c, ok := processor.(*masterChain)
	if !ok || c.gainAt < 0 || c.earlyLimiter {
		return false
	}
	c.tap = tap
	return true
}

// ExportGainPoint is where an export's loudness gain enters the master stage.
// Everything ahead of it runs exactly as in playback, so the export keeps the
// mix's dynamics: the gain is makeup gain into the last limiter, not into the
// mix.
type ExportGainPoint uint8

const (
	// GainAtMasterInput: no master chain, or the chain's last limiter is its
	// first stage, so nothing in the chain runs ahead of the gain. The gain
	// joins the master level at the master input.
	GainAtMasterInput ExportGainPoint = iota
	// GainBeforeLastLimiter: the gain enters after the inserts ahead of the
	// chain's last limiter, or ahead of a clipper directly before it; that
	// stage and the inserts after it follow.
	GainBeforeLastLimiter
	// GainAfterChain: the chain has no limiter, so the gain enters after it,
	// ahead of the safety limiter.
	GainAfterChain
)

// MasterExportGainPoint reports where an export gain enters p's master stage.
func MasterExportGainPoint(p *Project) ExportGainPoint {
	if p == nil || p.Master == nil || len(p.Master.Mixer.Inserts) == 0 {
		return GainAtMasterInput
	}
	switch stage := masterGainStage(p); {
	case stage < 0:
		return GainAfterChain
	case stage == 0:
		return GainAtMasterInput
	}
	return GainBeforeLastLimiter
}

// masterGainStage returns the index of the master insert the export gain
// enters ahead of, or -1 when the chain has no limiter. It is the last
// limiter, or the clipper directly before it: a clipper cuts the peaks the
// limiter would have to take, so it has to see the export gain for the limiter
// to need less reduction at the same loudness.
func masterGainStage(p *Project) int {
	last := lastMasterLimiter(p)
	if last > 0 && masterInsertKind(p, last-1) == "clipper" {
		return last - 1
	}
	return last
}

// MasterGainAheadOfClipper reports that the export gain enters ahead of a
// clipper that sits directly before the last master limiter, with at least one
// insert in front of the clipper (when the clipper is the first insert the gain
// joins the master level at the master input, as for a limiter that comes
// first).
func MasterGainAheadOfClipper(p *Project) bool {
	if p == nil || p.Master == nil || len(p.Master.Mixer.Inserts) == 0 {
		return false
	}
	stage := masterGainStage(p)
	return stage > 0 && stage < lastMasterLimiter(p)
}

// masterInsertKind returns the semantic kind of the master insert at index i.
func masterInsertKind(p *Project, i int) string {
	for _, effect := range p.Effects {
		if effect.ID == p.Master.Mixer.Inserts[i] {
			return semanticEffectKind(effect)
		}
	}
	return ""
}

// lastMasterLimiter returns the index of the master chain's last limiter
// insert, or -1 when it has none.
func lastMasterLimiter(p *Project) int {
	last, _ := masterLimiters(p)
	return last
}

// masterLimiters returns the index of the master chain's last limiter insert,
// or -1 when it has none, and how many of its inserts are limiters.
func masterLimiters(p *Project) (last, count int) {
	last = -1
	for i, name := range p.Master.Mixer.Inserts {
		for _, effect := range p.Effects {
			if effect.ID == name && semanticEffectKind(effect) == "limiter" {
				last = i
				count++
				break
			}
		}
	}
	return last, count
}

// SetMasterExportGain sets the export gain factor a master chain from
// PrepareMaster applies at its gain point, GainBeforeLastLimiter or
// GainAfterChain. It reports false, and changes nothing, for a processor that
// is not such a chain or whose gain point is the master input: there the
// caller folds the gain into the master level.
func SetMasterExportGain(processor engine.StereoProcessor, gain float32) bool {
	c, ok := processor.(*masterChain)
	if !ok || c.gainAt < 0 {
		return false
	}
	c.gain = gain
	return true
}

type limiterReading struct {
	stage      interface{ LimiterGainReductionDB() float64 }
	downstream int
	ring       []float64 // downstream readings; nil when no stage follows with latency
	next       int
	delayed    float64
}

// newMasterChain builds the chain from its stages. lastLimiter is the index of
// its last limiter stage, or -1, gainStage the index of the stage the export
// gain enters ahead of (masterGainStage), or -1, and limiters the number of
// limiter stages.
func newMasterChain(stages []engine.StereoProcessor, lastLimiter, gainStage, limiters int) *masterChain {
	c := &masterChain{stages: stages, gainAt: gainStage, gain: 1, exportLimiter: -1, earlyLimiter: limiters > 1}
	if gainStage < 0 {
		c.gainAt = len(stages)
	} else if gainStage == 0 {
		c.gainAt = -1
	}
	for i, stage := range stages {
		limiter, ok := stage.(interface{ LimiterGainReductionDB() float64 })
		if !ok {
			continue
		}
		if i == lastLimiter {
			c.exportLimiter = len(c.limiters)
		}
		reading := limiterReading{stage: limiter}
		for _, later := range stages[i+1:] {
			reading.downstream += later.LatencyFrames()
		}
		if reading.downstream > 0 {
			reading.ring = make([]float64, reading.downstream)
		}
		c.limiters = append(c.limiters, reading)
	}
	return c
}

// LimiterGainReductionDB is the largest gain reduction affecting the current
// chain output frame. Each limiter's reading is delayed by the latency of the
// stages downstream of it before the maximum is taken. Call it once after each
// Process; it does not advance any state.
func (c *masterChain) LimiterGainReductionDB() float64 {
	reduction := 0.0
	for i := range c.limiters {
		l := &c.limiters[i]
		if l.ring == nil {
			reduction = max(reduction, l.stage.LimiterGainReductionDB())
		} else {
			reduction = max(reduction, l.delayed)
		}
	}
	return reduction
}

// ExportLimiterGainReductionDB is the gain reduction of the chain's last
// limiter, the one the export gain drives, lined up with the chain output frame
// as LimiterGainReductionDB is; zero when the chain has no limiter. A limiter
// ahead of it runs as in playback, so its reduction does not depend on the
// export gain. Call it once after each Process.
func (c *masterChain) ExportLimiterGainReductionDB() float64 {
	if c.exportLimiter < 0 {
		return 0
	}
	l := &c.limiters[c.exportLimiter]
	if l.ring == nil {
		return l.stage.LimiterGainReductionDB()
	}
	return l.delayed
}

func (c *masterChain) Process(l, r float32) (float32, float32) {
	first := 0
	if c.tap != nil && c.tap.Mode == GainPointReplay {
		// The stored signal replaces the input and every stage ahead of the
		// gain point, which ran in the capture exactly as they would here.
		l, r = c.tap.read()
		first = c.gainAt
	}
	for i := first; i < len(c.stages); i++ {
		if i == c.gainAt {
			l, r = c.gainPoint(l, r)
		}
		l, r = c.stages[i].Process(l, r)
	}
	if c.gainAt == len(c.stages) {
		l, r = c.gainPoint(l, r)
	}
	for i := range c.limiters {
		lim := &c.limiters[i]
		if lim.ring != nil {
			lim.delayed = lim.ring[lim.next]
			lim.ring[lim.next] = lim.stage.LimiterGainReductionDB()
			lim.next++
			if lim.next == len(lim.ring) {
				lim.next = 0
			}
		}
	}
	return l, r
}

// gainPoint stores the gain-point signal in a capture and applies the export
// gain.
func (c *masterChain) gainPoint(l, r float32) (float32, float32) {
	if c.tap != nil && c.tap.Mode == GainPointCapture {
		c.tap.Frames = append(c.tap.Frames, l, r)
	}
	if c.gain != 1 {
		l *= c.gain
		r *= c.gain
	}
	return l, r
}

// read returns the next stored frame. A replay that runs past the stored
// frames reads silence and marks the chain faulted.
func (t *GainPointTap) read() (float32, float32) {
	if 2*t.next+1 >= len(t.Frames) {
		t.short = true
		return 0, 0
	}
	l, r := t.Frames[2*t.next], t.Frames[2*t.next+1]
	t.next++
	return l, r
}

func (c *masterChain) Reset() {
	for _, stage := range c.stages {
		stage.Reset()
	}
	for i := range c.limiters {
		clear(c.limiters[i].ring)
		c.limiters[i].next, c.limiters[i].delayed = 0, 0
	}
}
func (c *masterChain) Fault() bool {
	if c.tap != nil && c.tap.short {
		return true
	}
	for _, stage := range c.stages {
		if stage.Fault() {
			return true
		}
	}
	return false
}
func (c *masterChain) LatencyFrames() int {
	frames := 0
	for _, stage := range c.stages {
		frames += stage.LatencyFrames()
	}
	return frames
}

// PrepareMaster owns all DSP storage before rendering. Each declared effect
// is a separate stage, so source order is preserved even for repeated kinds.
func PrepareMaster(p *Project, rate int) (engine.StereoProcessor, error) {
	if p.Master == nil || len(p.Master.Mixer.Inserts) == 0 {
		return nil, nil
	}
	var stages []engine.StereoProcessor
	for _, name := range p.Master.Mixer.Inserts {
		var effect Effect
		for _, candidate := range p.Effects {
			if candidate.ID == name {
				effect = candidate
				break
			}
		}
		if effect.ID == "" {
			return nil, fmt.Errorf("CICADA-REFERENCE: unknown master effect %s", name)
		}
		var stage engine.StereoProcessor
		var err error
		switch semanticEffectKind(effect) {
		case "convolution":
			stage, err = prepareMasterConvolution(p, effect, rate)
		case "drive":
			stage, err = prepareMasterDrive(effect, rate)
		case "comp":
			stage, err = prepareMasterComp(effect, rate)
		case "deesser":
			stage, err = prepareMasterDeesser(effect, rate)
		case "multiband":
			stage, err = prepareMasterMultiband(effect, rate)
		case "clipper":
			stage, err = prepareMasterClipper(effect, rate)
		case "eq":
			var dynBands [4]pro.DynamicBand
			var sidechain string
			var hasDyn bool
			var channel pro.EQChannel
			var studio *pro.EQStudioParams
			channel, err = EQChannelOf(effect)
			if err == nil {
				studio, err = EQStudioFromValues(effect.Params)
			}
			if err == nil && channel != pro.EQChannelStereo {
				if studio != nil {
					err = fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with channel; split them into two eq effects", effect.ID)
				} else {
					stage, err = prepareMasterMidSideEQ(effect, channel, rate)
				}
				break
			}
			if err == nil {
				dynBands, sidechain, hasDyn, err = eqSpecFromValues(effect.Params)
			}
			if err == nil && sidechain != "" {
				err = fmt.Errorf("CICADA-UNSUPPORTED: master EQ uses its own input; external sidechain is unavailable")
			} else if err == nil && hasDyn {
				if studio != nil {
					err = fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with a dynamic band; split them into two eq effects", effect.ID)
				} else {
					stage, err = newMasterDynamicEQ(effect, rate, dynBands)
				}
			} else if err == nil {
				var params pro.Params
				params, err = masterEffectParams(effect)
				if err == nil {
					if studio != nil {
						stage, err = prepareMasterStudioEQ(params.EQ, *studio, rate)
					} else {
						stage, err = pro.New(rate, params)
					}
				}
			}
		case "limiter":
			var params pro.Params
			params, err = masterEffectParams(effect)
			if err == nil {
				var studio *pro.LimiterStudioParams
				studio, err = LimiterStudioFromValues(effect.Params)
				if err == nil {
					if studio != nil {
						stage, err = prepareMasterStudioLimiter(params.Limiter, *studio, rate)
					} else {
						stage, err = pro.New(rate, params)
					}
				}
			}
		default:
			var params pro.Params
			params, err = masterEffectParams(effect)
			if err == nil {
				stage, err = pro.New(rate, params)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("master effect %s: %w", name, err)
		}
		stages = append(stages, stage)
	}
	last, limiters := masterLimiters(p)
	return newMasterChain(stages, last, masterGainStage(p), limiters), nil
}

func masterEffectParams(effect Effect) (pro.Params, error) {
	p := pro.DefaultParams()
	kind := semanticEffectKind(effect)
	if kind == "comp" {
		params, sidechain, err := CompSpecFromValues(effect.Params)
		if err == nil && sidechain != "" {
			err = fmt.Errorf("CICADA-UNSUPPORTED: master compressor uses its own input; external sidechain is unavailable")
		}
		p.EnableCompressor, p.Compressor = true, params
		return p, err
	}
	p.EQ[0] = pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1}
	p.Transient.Enabled, p.Width.Enabled, p.EnableLimiter = kind == "transient", kind == "width", kind == "limiter"
	if kind != "eq" {
		p.EQ[0].Enabled = false
	}
	for _, name := range sortedKeys(effect.Params) {
		v := effect.Params[name]
		var dst *float64
		unit := "unit"
		switch kind + "." + name {
		case "eq.type":
			if err := setEQBandType(&p.EQ[0], v); err != nil {
				return p, err
			}
			continue
		case "eq.frequency":
			dst, unit = &p.EQ[0].FrequencyHz, "hz"
		case "eq.q":
			dst = &p.EQ[0].Q
		case "eq.gain":
			dst, unit = &p.EQ[0].GainDB, "db"
		case "eq.dyn_thresh":
			if err := validateEQDynParam(name, "thresh", v); err != nil {
				return p, err
			}
			continue
		case "eq.dyn_range":
			if err := validateEQDynParam(name, "range", v); err != nil {
				return p, err
			}
			continue
		case "eq.sidechain":
			return p, fmt.Errorf("CICADA-UNSUPPORTED: master EQ uses its own input; external sidechain is unavailable")
		case "eq.channel", "eq.dyn_attack", "eq.dyn_release", "eq.key_highpass":
			continue // read by EQChannelOf and EQDynOptionsOf
		case "eq.character", "eq.air", "eq.punch", "eq.warmth":
			if _, err := EQStudioFromValues(map[string]Value{name: v}); err != nil {
				return p, fmt.Errorf("CICADA-PARAM: %w", err)
			}
			continue
		case "transient.attack":
			dst, unit = &p.Transient.AttackDB, "db"
		case "transient.sustain":
			dst, unit = &p.Transient.SustainDB, "db"
		case "transient.fast":
			dst, unit = &p.Transient.FastMs, "ms"
		case "transient.slow":
			dst, unit = &p.Transient.SlowMs, "ms"
		case "transient.release":
			dst, unit = &p.Transient.ReleaseMs, "ms"
		case "width.amount":
			dst = &p.Width.Amount
		case "width.bass_mono":
			dst, unit = &p.Width.BassMonoHz, "hz"
		case "width.mono_guard":
			dst, unit = &p.Width.MonoGuardDB, "db"
		case "limiter.ceiling":
			dst, unit = &p.Limiter.CeilingDBTP, "dbtp"
		case "limiter.lookahead":
			dst, unit = &p.Limiter.LookaheadMs, "ms"
		case "limiter.release":
			dst, unit = &p.Limiter.ReleaseMs, "ms"
		case "limiter.mode", "limiter.clip", "limiter.link":
			if _, err := LimiterStudioFromValues(map[string]Value{name: v}); err != nil {
				return p, fmt.Errorf("CICADA-PARAM: %w", err)
			}
			continue
		default:
			if kind != "eq" {
				return p, fmt.Errorf("CICADA-PARAM: unknown %s parameter %s", kind, name)
			}
			bandIdx, field, ok := eqBandParam(name)
			if !ok || bandIdx == 0 {
				return p, fmt.Errorf("CICADA-PARAM: unknown %s parameter %s", kind, name)
			}
			if !p.EQ[bandIdx].Enabled {
				p.EQ[bandIdx] = pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1}
			}
			switch field {
			case "type":
				if err := setEQBandType(&p.EQ[bandIdx], v); err != nil {
					return p, err
				}
				continue
			case "frequency":
				dst, unit = &p.EQ[bandIdx].FrequencyHz, "hz"
			case "q":
				dst = &p.EQ[bandIdx].Q
			case "gain":
				dst, unit = &p.EQ[bandIdx].GainDB, "db"
			case "dyn_thresh":
				if err := validateEQDynParam(name, "thresh", v); err != nil {
					return p, err
				}
				continue
			case "dyn_range":
				if err := validateEQDynParam(name, "range", v); err != nil {
					return p, err
				}
				continue
			}
		}
		if kind == "width" && (name == "bass_mono" || name == "mono_guard") && v.Number != nil && *v.Number == 0 && v.Unit == "unit" {
			v.Unit = unit // a plain 0 bypasses either processor
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("CICADA-PARAM: %s %s requires %s", kind, name, unit)
		}
		*dst = *v.Number
	}
	if kind != "eq" && kind != "transient" && kind != "width" && kind != "limiter" {
		return p, fmt.Errorf("CICADA-UNSUPPORTED: %s as a master insert is not implemented", kind)
	}
	return p, nil
}

func setEQBandType(band *pro.Band, v Value) error {
	if v.Number != nil || v.Unit != "enum" {
		return fmt.Errorf("EQ type requires peak, low_shelf, high_shelf, highpass, or lowpass")
	}
	types := map[string]pro.EQType{"peak": pro.Peak, "low_shelf": pro.LowShelf, "high_shelf": pro.HighShelf, "highpass": pro.Highpass, "lowpass": pro.Lowpass}
	t, ok := types[v.Text]
	if !ok {
		return fmt.Errorf("unknown EQ type %s", v.Text)
	}
	band.Type = t
	return nil
}

func validateEQDynParam(name, kind string, v Value) error {
	if v.Number == nil || v.Text != "" || v.Unit != "db" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
		return fmt.Errorf("CICADA-PARAM: eq %s requires db", name)
	}
	if kind == "thresh" && (*v.Number < -60 || *v.Number > 0) {
		return fmt.Errorf("CICADA-PARAM: eq %s must be -60 to 0 dB", name)
	}
	if kind == "range" && (*v.Number < -24 || *v.Number > 24) {
		return fmt.Errorf("CICADA-PARAM: eq %s must be -24 to 24 dB", name)
	}
	return nil
}

func eqBandParam(name string) (int, string, bool) {
	switch name {
	case "type", "frequency", "q", "gain", "dyn_thresh", "dyn_range":
		return 0, name, true
	}
	for i, prefix := range []string{"band2_", "band3_", "band4_"} {
		if field, ok := strings.CutPrefix(name, prefix); ok {
			switch field {
			case "type", "frequency", "q", "gain", "dyn_thresh", "dyn_range":
				return i + 1, field, true
			}
		}
	}
	return 0, "", false
}

// EffectHasDynamicEQ reports whether an eq effect authors any dynamic EQ or
// sidechain parameters.
func EffectHasDynamicEQ(effect Effect) bool {
	if semanticEffectKind(effect) != "eq" {
		return false
	}
	for name := range effect.Params {
		if name == "sidechain" {
			return true
		}
		if _, field, ok := eqBandParam(name); ok && (field == "dyn_thresh" || field == "dyn_range") {
			return true
		}
	}
	return false
}

func eqSpecFromValues(values map[string]Value) (bands [4]pro.DynamicBand, sidechain string, hasDynamic bool, err error) {
	bands[0] = pro.DefaultDynamicBand()
	dynAuthored := false
	hasDynRange := false
	for _, name := range sortedKeys(values) {
		v := values[name]
		if name == "sidechain" {
			if v.Unit != "enum" || v.Number != nil || !validID(v.Text) {
				return bands, "", false, fmt.Errorf("CICADA-PARAM: eq sidechain requires a track ID")
			}
			sidechain = v.Text
			continue
		}
		if name == "channel" || isEQDynOption(name) {
			continue // read by EQChannelOf and EQDynOptionsOf
		}
		if isEQStudioParam(name) {
			if _, err := EQStudioFromValues(map[string]Value{name: v}); err != nil {
				return bands, "", false, fmt.Errorf("CICADA-PARAM: %w", err)
			}
			continue
		}
		bandIdx, field, ok := eqBandParam(name)
		if !ok {
			return bands, "", false, fmt.Errorf("CICADA-PARAM: unknown eq parameter %s", name)
		}
		if !bands[bandIdx].Enabled {
			bands[bandIdx] = pro.DefaultDynamicBand()
		}
		if field == "type" {
			if err := setEQBandType(&bands[bandIdx].Band, v); err != nil {
				return bands, "", false, err
			}
			continue
		}
		var dst *float64
		unit := "unit"
		switch field {
		case "frequency":
			dst, unit = &bands[bandIdx].FrequencyHz, "hz"
		case "q":
			dst = &bands[bandIdx].Q
		case "gain":
			dst, unit = &bands[bandIdx].GainDB, "db"
		case "dyn_thresh":
			dst, unit = &bands[bandIdx].DynThreshDB, "db"
			dynAuthored = true
		case "dyn_range":
			dst, unit = &bands[bandIdx].DynRangeDB, "db"
			dynAuthored = true
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return bands, "", false, fmt.Errorf("CICADA-PARAM: eq %s requires %s", name, unit)
		}
		*dst = *v.Number
	}
	for i := range bands {
		if bands[i].Enabled && bands[i].DynRangeDB != 0 {
			hasDynRange = true
			if bands[i].Type > pro.HighShelf {
				return bands, "", false, fmt.Errorf("CICADA-PARAM: dynamic EQ range requires peak, low_shelf, or high_shelf")
			}
		}
	}
	if sidechain != "" && !hasDynRange {
		return bands, "", false, fmt.Errorf("CICADA-PARAM: eq sidechain requires dynamic EQ range (dyn_range != 0)")
	}
	hasDynamic = dynAuthored || hasDynRange
	return bands, sidechain, hasDynamic, nil
}

func convolutionSpec(effect Effect) (asset, preset string, amount float64, partition int, err error) {
	amount, partition = .15, 128
	for _, name := range sortedKeys(effect.Params) {
		v := effect.Params[name]
		switch name {
		case "asset":
			if v.Unit != "enum" || v.Number != nil || !validID(v.Text) {
				err = fmt.Errorf("convolution asset requires an asset name")
			} else {
				asset = v.Text
			}
		case "preset":
			if v.Unit != "enum" || v.Number != nil || !convolution.ValidPreset(v.Text) {
				err = fmt.Errorf("convolution preset must be one of hall, plate, room, chamber, spring")
			} else {
				preset = v.Text
			}
		case "mix":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || *v.Number < 0 || *v.Number > 1 {
				err = fmt.Errorf("convolution mix must be 0 to 1")
			} else {
				amount = *v.Number
			}
		case "partition":
			if v.Unit != "frames" || v.Number == nil || math.IsNaN(*v.Number) || *v.Number < 64 || *v.Number > 2048 || math.Trunc(*v.Number) != *v.Number {
				err = fmt.Errorf("convolution partition requires 64 to 2048 frames")
			} else {
				partition = int(*v.Number)
				if partition&(partition-1) != 0 {
					err = fmt.Errorf("convolution partition must be a power of two")
				}
			}
		default:
			err = fmt.Errorf("unknown convolution parameter %s", name)
		}
		if err != nil {
			return
		}
	}
	if asset != "" && preset != "" {
		err = fmt.Errorf("convolution takes either asset or preset, not both")
	} else if asset == "" && preset == "" {
		err = fmt.Errorf("convolution requires an asset or preset")
	}
	return
}

type masterConvolution struct {
	wet    *convolution.Reverb
	dry    *mix.Delay
	amount float32
}

func (c *masterConvolution) Process(l, r float32) (float32, float32) {
	wl, wr := c.wet.Process(l, r)
	dl, dr := c.dry.Process(l, r)
	return float32(dl*(1-c.amount)) + float32(wl*c.amount), float32(dr*(1-c.amount)) + float32(wr*c.amount)
}
func (c *masterConvolution) Reset()             { c.wet.Reset(); c.dry.Reset() }
func (c *masterConvolution) Fault() bool        { return c.wet.Fault() }
func (c *masterConvolution) LatencyFrames() int { return c.wet.LatencyFrames() }

func prepareMasterConvolution(p *Project, effect Effect, rate int) (engine.StereoProcessor, error) {
	name, preset, amount, partition, err := convolutionSpec(effect)
	if err != nil {
		return nil, err
	}
	if preset != "" {
		left, right, synthErr := convolution.SynthesizePreset(preset, rate)
		if synthErr != nil {
			return nil, synthErr
		}
		wet, err := convolution.New(rate, left, right, partition)
		if err != nil {
			return nil, err
		}
		dry, err := mix.NewDelay(wet.LatencyFrames())
		if err != nil {
			return nil, err
		}
		return &masterConvolution{wet: wet, dry: dry, amount: float32(amount)}, nil
	}
	var asset Asset
	for _, a := range p.Assets {
		if a.Name == name {
			asset = a
			break
		}
	}
	if asset.Name == "" {
		return nil, fmt.Errorf("CICADA-REFERENCE: unknown convolution asset %s", name)
	}
	root, err := os.OpenRoot(asset.Directory("."))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(asset.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	impulse, err := irasset.DecodeWAV(f, asset.SHA256, asset.Frames, asset.RateHz, asset.Channels, rate)
	if err != nil {
		return nil, err
	}
	impulse, err = impulse.Condition(20, 1)
	if err != nil {
		return nil, err
	}
	wet, err := impulse.Convolver(partition)
	if err != nil {
		return nil, err
	}
	dry, err := mix.NewDelay(wet.LatencyFrames())
	if err != nil {
		return nil, err
	}
	return &masterConvolution{wet: wet, dry: dry, amount: float32(amount)}, nil
}

type masterDrive struct {
	drive *fx.Drive
}

func (d *masterDrive) Process(l, r float32) (float32, float32) { return d.drive.Process(l, r) }
func (d *masterDrive) Reset()                                  { d.drive.Reset() }
func (d *masterDrive) Fault() bool                             { return d.drive.Fault() }
func (d *masterDrive) LatencyFrames() int                      { return fx.DriveLatencyFrames }

func prepareMasterDrive(effect Effect, rate int) (engine.StereoProcessor, error) {
	params, err := DriveParamsFromValues(effect.Params)
	if err != nil {
		return nil, err
	}
	studio, err := DriveStudioFromValues(effect.Params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	drive, err := fx.NewDrive(rate)
	if err == nil {
		err = drive.SetParams(params)
	}
	if err == nil && studio != nil {
		err = drive.SetStudio(*studio)
	}
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	drive.Reset()
	return &masterDrive{drive: drive}, nil
}

type masterComp struct {
	comp *fx.Compressor
}

func (c *masterComp) Process(l, r float32) (float32, float32) { return c.comp.Process(l, r) }
func (c *masterComp) Reset()                                  { c.comp.Reset() }
func (c *masterComp) Fault() bool                             { return c.comp.Fault() }
func (c *masterComp) LatencyFrames() int                      { return 0 }

func prepareMasterComp(effect Effect, rate int) (engine.StereoProcessor, error) {
	params, sidechain, err := CompSpecFromValues(effect.Params)
	if err != nil {
		return nil, err
	}
	if sidechain != "" {
		return nil, fmt.Errorf("CICADA-UNSUPPORTED: master compressor uses its own input; external sidechain is unavailable")
	}
	studio, err := CompStudioFromValues(effect.Params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	comp, err := fx.NewCompressor(rate)
	if err == nil {
		err = comp.SetParams(params)
	}
	if err == nil && studio != nil {
		err = comp.SetStudio(*studio)
	}
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	comp.Reset()
	return &masterComp{comp: comp}, nil
}

type masterDeesser struct {
	deesser *fx.Deesser
}

func (d *masterDeesser) Process(l, r float32) (float32, float32) { return d.deesser.Process(l, r) }
func (d *masterDeesser) Reset()                                  { d.deesser.Reset() }
func (d *masterDeesser) Fault() bool                             { return d.deesser.Fault() }
func (d *masterDeesser) LatencyFrames() int                      { return 0 }

func prepareMasterDeesser(effect Effect, rate int) (engine.StereoProcessor, error) {
	params, err := DeesserParamsFromValues(effect.Params)
	if err != nil {
		return nil, err
	}
	deesser, err := fx.NewDeesser(rate, params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	deesser.Reset()
	return &masterDeesser{deesser: deesser}, nil
}

// MultibandParamsFromValues compiles authored multiband compressor parameters.
func MultibandParamsFromValues(values map[string]Value) (pro.MultibandParams, error) {
	p := pro.DefaultMultibandParams()
	p.Enabled = true
	for _, name := range sortedKeys(values) {
		v := values[name]
		var dst *float64
		unit := "unit"
		switch name {
		case "low_xover":
			dst, unit = &p.LowXover, "hz"
		case "high_xover":
			dst, unit = &p.HighXover, "hz"
		case "low_thresh":
			dst, unit = &p.LowThresh, "db"
		case "mid_thresh":
			dst, unit = &p.MidThresh, "db"
		case "high_thresh":
			dst, unit = &p.HighThresh, "db"
		case "ratio":
			dst = &p.Ratio
		case "upward":
			dst = &p.Upward
		case "low_gain":
			dst, unit = &p.LowGain, "db"
		case "mid_gain":
			dst, unit = &p.MidGain, "db"
		case "high_gain":
			dst, unit = &p.HighGain, "db"
		case "attack":
			dst, unit = &p.AttackMs, "ms"
		case "release":
			dst, unit = &p.ReleaseMs, "ms"
		case "mix":
			dst = &p.Mix
		default:
			return p, fmt.Errorf("CICADA-PARAM: unknown multiband parameter %s", name)
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("CICADA-PARAM: multiband %s requires %s", name, unit)
		}
		*dst = *v.Number
	}
	if err := p.Validate(); err != nil {
		return p, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return p, nil
}

// PhaserParamsFromValues compiles authored phaser parameters.
func PhaserParamsFromValues(values map[string]Value) (pro.PhaserParams, error) {
	p := pro.DefaultPhaserParams()
	p.Enabled = true
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "mode", "warmth":
			if _, err := PhaserStudioFromValues(map[string]Value{name: v}); err != nil {
				return p, fmt.Errorf("CICADA-PARAM: %w", err)
			}
			continue
		}
		if name == "stages" {
			if v.Number == nil || v.Text != "" || v.Unit != "unit" || math.IsNaN(*v.Number) || math.Trunc(*v.Number) != *v.Number {
				return p, fmt.Errorf("CICADA-PARAM: phaser stages requires 4, 6, or 8")
			}
			p.Stages = int(*v.Number)
			continue
		}
		var dst *float64
		unit := "unit"
		switch name {
		case "rate":
			dst, unit = &p.RateHz, "hz"
		case "depth":
			dst = &p.Depth
		case "center":
			dst, unit = &p.CenterHz, "hz"
		case "feedback":
			dst = &p.Feedback
		case "stereo":
			dst = &p.Stereo
		case "mix":
			dst = &p.Mix
		default:
			return p, fmt.Errorf("CICADA-PARAM: unknown phaser parameter %s", name)
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("CICADA-PARAM: phaser %s requires %s", name, unit)
		}
		*dst = *v.Number
	}
	if err := p.Validate(); err != nil {
		return p, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return p, nil
}

// PhaserStudioFromValues lowers optional native studio analog optical and
// bi-phase stereo phaser settings. It returns nil when all studio settings are
// at legacy defaults.
func PhaserStudioFromValues(values map[string]Value) (*pro.PhaserStudioParams, error) {
	studio := pro.DefaultPhaserStudioParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "mode":
			if v.Unit != "enum" || v.Number != nil {
				return nil, fmt.Errorf("phaser mode requires legacy, vintage4, studio8 or biphase")
			}
			mode, ok := pro.ParsePhaserMode(v.Text)
			if !ok {
				return nil, fmt.Errorf("phaser mode %s is not one of legacy, vintage4, studio8, biphase", v.Text)
			}
			studio.Mode = mode
		case "warmth":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("phaser warmth requires a unitless value")
			}
			studio.Warmth = *v.Number
		}
	}
	if err := studio.Validate(); err != nil {
		return nil, err
	}
	if studio.IsLegacy() {
		return nil, nil
	}
	return &studio, nil
}

// LimiterStudioFromValues lowers optional native studio mastering limiter
// settings. It returns nil when all studio settings are at legacy defaults.
func LimiterStudioFromValues(values map[string]Value) (*pro.LimiterStudioParams, error) {
	studio := pro.DefaultLimiterStudioParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "mode":
			if v.Unit != "enum" || v.Number != nil {
				return nil, fmt.Errorf("limiter mode requires legacy, transparent, punch or analog")
			}
			mode, ok := pro.ParseLimiterMode(v.Text)
			if !ok {
				return nil, fmt.Errorf("limiter mode %s is not one of legacy, transparent, punch, analog", v.Text)
			}
			studio.Mode = mode
		case "clip":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("limiter clip requires a unitless value")
			}
			studio.Clip = *v.Number
		case "link":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("limiter link requires a unitless value")
			}
			studio.Link = *v.Number
		}
	}
	if err := studio.Validate(); err != nil {
		return nil, err
	}
	if studio.IsLegacy() {
		return nil, nil
	}
	return &studio, nil
}

type masterStudioLimiter struct {
	limiter *pro.Limiter
	fault   bool
}

func (l *masterStudioLimiter) Process(left, right float32) (float32, float32) {
	if l.fault || math.IsNaN(float64(left)) || math.IsInf(float64(left), 0) || math.IsNaN(float64(right)) || math.IsInf(float64(right), 0) {
		l.fault = true
		return 0, 0
	}
	outL, outR := l.limiter.Process(left, right)
	if l.limiter.Fault() || math.IsNaN(float64(outL)) || math.IsInf(float64(outL), 0) || math.IsNaN(float64(outR)) || math.IsInf(float64(outR), 0) {
		l.fault = true
		return 0, 0
	}
	return outL, outR
}

func (l *masterStudioLimiter) Reset() {
	l.limiter.Reset()
	l.fault = false
}

func (l *masterStudioLimiter) Fault() bool                     { return l.fault || l.limiter.Fault() }
func (l *masterStudioLimiter) LatencyFrames() int              { return l.limiter.LatencyFrames() }
func (l *masterStudioLimiter) LimiterGainReductionDB() float64 { return l.limiter.GainReductionDB() }

func prepareMasterStudioLimiter(params pro.LimiterParams, studio pro.LimiterStudioParams, rate int) (engine.StereoProcessor, error) {
	lim, err := pro.NewLimiter(rate, params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	if err := lim.SetStudio(studio); err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	lim.Reset()
	return &masterStudioLimiter{limiter: lim}, nil
}

func prepareMasterMultiband(effect Effect, rate int) (engine.StereoProcessor, error) {
	params, err := MultibandParamsFromValues(effect.Params)
	if err != nil {
		return nil, err
	}
	mb, err := pro.NewMultiband(rate, params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	mb.Reset()
	return mb, nil
}

func validateMasterEffect(p *Project, effect Effect) error {
	switch semanticEffectKind(effect) {
	case "convolution":
		name, preset, _, _, err := convolutionSpec(effect)
		if err != nil {
			return err
		}
		if preset != "" {
			return nil
		}
		for _, asset := range p.Assets {
			if asset.Name == name {
				if asset.Frames > convolution.MaxFrames || asset.Frames > int64(asset.RateHz)*12 {
					return fmt.Errorf("CICADA-LIMIT: impulse exceeds 12 seconds or resident frame limit")
				}
				return nil
			}
		}
		return fmt.Errorf("CICADA-REFERENCE: unknown convolution asset %s", name)
	case "drive":
		_, err := prepareMasterDrive(effect, 48000)
		return err
	case "comp":
		_, err := prepareMasterComp(effect, 48000)
		return err
	case "deesser":
		_, err := prepareMasterDeesser(effect, 48000)
		return err
	case "multiband":
		_, err := prepareMasterMultiband(effect, 48000)
		return err
	case "clipper":
		_, err := prepareMasterClipper(effect, 48000)
		return err
	case "eq":
		channel, err := EQChannelOf(effect)
		if err != nil {
			return err
		}
		studio, err := EQStudioFromValues(effect.Params)
		if err != nil {
			return fmt.Errorf("CICADA-PARAM: %w", err)
		}
		if channel != pro.EQChannelStereo {
			if studio != nil {
				return fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with channel; split them into two eq effects", effect.ID)
			}
			_, err := prepareMasterMidSideEQ(effect, channel, 48000)
			return err
		}
		dynBands, sidechain, hasDyn, err := eqSpecFromValues(effect.Params)
		if err != nil {
			return err
		}
		if sidechain != "" {
			return fmt.Errorf("CICADA-UNSUPPORTED: master EQ uses its own input; external sidechain is unavailable")
		}
		if hasDyn {
			if studio != nil {
				return fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with a dynamic band; split them into two eq effects", effect.ID)
			}
			_, err := newMasterDynamicEQ(effect, 48000, dynBands)
			return err
		}
		if _, err := EQDynOptionsOf(effect); err != nil {
			return err
		}
		if studio != nil {
			params, err := masterEffectParams(effect)
			if err != nil {
				return err
			}
			_, err = prepareMasterStudioEQ(params.EQ, *studio, 48000)
			return err
		}
	case "limiter":
		studio, err := LimiterStudioFromValues(effect.Params)
		if err != nil {
			return fmt.Errorf("CICADA-PARAM: %w", err)
		}
		if studio != nil {
			params, err := masterEffectParams(effect)
			if err != nil {
				return err
			}
			_, err = prepareMasterStudioLimiter(params.Limiter, *studio, 48000)
			return err
		}
	}
	params, err := masterEffectParams(effect)
	if err != nil {
		return err
	}
	_, err = pro.New(48000, params)
	if err != nil {
		return fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return nil
}

func masterDiagnosticCode(err error) string {
	for _, code := range []string{"CICADA-REFERENCE", "CICADA-LIMIT", "CICADA-UNSUPPORTED", "CICADA-DUPLICATE"} {
		if strings.Contains(err.Error(), code+":") {
			return code
		}
	}
	return "CICADA-PARAM"
}
