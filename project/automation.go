package project

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/notation"
)

type AutomationLane struct {
	Path    string            `cicada:"Registered parameter path" json:"path" introduced:"cicada.project/2"`
	Points  []AutomationPoint `cicada:"Ordered musical control points" json:"points" introduced:"cicada.project/2"`
	Recalls []int64           `cicada:"Musical positions that reapply the curve without changing its shape" unit:"tick" json:"recalls,omitempty" introduced:"cicada.project/2"`
}

// AutomationPoint retains dB and off values for send lanes.
type AutomationPoint struct {
	Tick  int64      `cicada:"Musical position at 960 PPQ" unit:"tick" range:"0.." json:"tick" introduced:"cicada.project/2"`
	Value SceneValue `cicada:"Parameter value; send lanes may retain dB or off" json:"value" introduced:"cicada.project/2"`
	Shape string     `cicada:"Incoming segment shape" json:"shape" introduced:"cicada.project/2"`
	Curve float64    `cicada:"Curve tension" range:"-8..8" json:"curve,omitempty" introduced:"cicada.project/2"`
}

func lowerAutomation(p *Project, score *notation.Score) []notation.Diagnostic {
	// Out-of-range points are all reported; the first point of any other kind
	// of error still ends the pass.
	var ranges []notation.Diagnostic
	controls := map[resolvedControlKey]string{} // resolved control -> first lane's path
	for _, source := range score.Automation {
		lane := AutomationLane{Path: source.Path, Points: []AutomationPoint{}}
		resolved, err := ResolveAutomationPath(p, source.Path)
		if err != nil {
			code := "CICADA-REFERENCE"
			var pathErr *PathError
			if errors.As(err, &pathErr) && pathErr.Code != "" {
				code = pathErr.Code
			}
			return append(ranges, automationDiagnostic(code, err, source.Position)...)
		}
		// Two spellings of one control, such as a.send.hall and a.send.reverb,
		// would fight over it.
		if first, duplicate := recordResolvedPath(controls, resolved, source.Path); duplicate {
			return append(ranges, automationDiagnostic("CICADA-DUPLICATE", fmt.Errorf("automation paths %s and %s set the same control", first, source.Path), source.Position)...)
		}
		send := paramdefs.IsTrackSend(resolved.Descriptor)
		firstUnit := ""
		var firstPoint notation.AutomationPoint
		for _, point := range source.Points {
			tick, err := notation.PositionTick(p.MeterMap(), point.At)
			if err != nil {
				return append(ranges, automationDiagnostic("CICADA-POSITION", err, point.Position)...)
			}
			if send && firstUnit == "" {
				if parsed, parseErr := projectValue(point.Value); parseErr == nil && (parsed.Number != nil && (parsed.Unit == "unit" || parsed.Unit == "db") || parsed.Unit == "enum" && parsed.Text == "off") {
					firstUnit, firstPoint = sendLaneUnit(parsed), point
				}
			}
			if message := paramdefs.RangeMessage(resolved.Descriptor, source.Path+" "+point.At, point.Value); message != "" {
				ranges = append(ranges, notation.Diagnostic{Code: "CICADA-UNIT", Message: message, Severity: "error", Position: point.Position})
				continue
			}
			var value Value
			if send {
				// A send lane's unit is the unit of its points: dB (or off,
				// silence) or a linear gain, the same for every point.
				value, err = sendPointValue(point.Value)
				if err == nil {
					unit := sendLaneUnit(value)
					if firstUnit == "" {
						firstUnit = unit
						firstPoint = point
					} else if unit != firstUnit {
						err = fmt.Errorf("automation %s mixes units: %s %s is %s and %s %s is %s; write every point of a send lane in dB (off for silence) or every point as a linear gain from 0 to 1", source.Path, firstPoint.At, firstPoint.Value, firstUnit, point.At, point.Value, unit)
					}
				}
			} else {
				if point.Value == "off" {
					return append(ranges, automationDiagnostic("CICADA-UNIT", fmt.Errorf("only a send lane takes off"), point.Position)...)
				}
				value, err = parseParameterValue(resolved.Descriptor, point.Value)
			}
			if err != nil {
				return append(ranges, automationDiagnostic("CICADA-UNIT", err, point.Position)...)
			}
			shape := point.Shape
			if shape == "" {
				shape = "linear"
			}
			var curve float64
			if point.Curve != "" {
				curve, err = strconv.ParseFloat(point.Curve, 64)
				if err != nil || shape != "curve" {
					return append(ranges, automationDiagnostic("CICADA-PARAM", fmt.Errorf("only curve takes unitless tension"), point.Position)...)
				}
			} else if shape == "curve" {
				return append(ranges, automationDiagnostic("CICADA-PARAM", fmt.Errorf("curve needs tension -8..8"), point.Position)...)
			}
			lane.Points = append(lane.Points, AutomationPoint{Tick: tick, Value: sceneValueFrom(value), Shape: shape, Curve: curve})
		}
		for _, recall := range source.Recalls {
			tick, err := notation.PositionTick(p.MeterMap(), recall.At)
			if err != nil {
				return append(ranges, automationDiagnostic("CICADA-POSITION", err, recall.Position)...)
			}
			lane.Recalls = append(lane.Recalls, tick)
		}
		p.Automation = append(p.Automation, lane)
	}
	if len(ranges) > 0 {
		return ranges
	}
	if len(p.Automation) > 0 {
		p.useFormat2()
	}
	return nil
}

func automationDiagnostic(code string, err error, position notation.Position) []notation.Diagnostic {
	return []notation.Diagnostic{{Code: code, Message: err.Error(), Severity: "error", Position: position}}
}

func validateAutomation(p *Project) error {
	if len(p.Automation) == 0 {
		return nil
	}
	if !p.formatAtLeast2() {
		return fmt.Errorf("CICADA-VERSION: automation requires cicada.project/2")
	}
	if len(p.Automation) > 32 {
		return fmt.Errorf("CICADA-LIMIT: at most 32 automation lanes")
	}
	var end int64
	if p.Arrange != nil {
		// Placements define playback duration; markers do not extend it.
		// Keep accepting a control point exactly at the exclusive end, as
		// scene songs do, so a ramp can reach its final value there.
		for _, placement := range p.Arrange.Placements {
			end = max(end, placement.AtTick+placement.LengthTicks)
		}
	} else {
		end = p.SongEndTick()
	}
	seen := map[string]bool{}
	slots := map[resolvedControlKey]string{}
	for _, lane := range p.Automation {
		if seen[lane.Path] {
			return fmt.Errorf("CICADA-DUPLICATE: automation path %s", lane.Path)
		}
		seen[lane.Path] = true
		resolved, err := ResolveAutomationPath(p, lane.Path)
		if err != nil {
			return err
		}
		// Two spellings of one control, such as a.send.hall and
		// a.send.reverb, would fight over it.
		if other, duplicate := recordResolvedPath(slots, resolved, lane.Path); duplicate {
			return fmt.Errorf("CICADA-DUPLICATE: automation paths %s and %s set the same control", other, lane.Path)
		}
		if !resolved.Descriptor.Automatable || !resolved.Descriptor.Live || resolved.Descriptor.Unit == "enum" || resolved.Descriptor.Curve == "toggle" {
			return fmt.Errorf("CICADA-UNSUPPORTED: %s has no continuous numeric control", lane.Path)
		}
		if len(lane.Points) == 0 || len(lane.Points) > 1024 {
			return fmt.Errorf("CICADA-LIMIT: automation needs 1..1024 points")
		}
		if len(lane.Recalls) > 1024 {
			return fmt.Errorf("CICADA-LIMIT: automation supports at most 1024 recalls per lane")
		}
		seenRecalls := map[int64]bool{}
		for _, tick := range lane.Recalls {
			if tick < lane.Points[0].Tick || tick > end || tick%240 != 0 || seenRecalls[tick] {
				return fmt.Errorf("CICADA-POSITION: automation recalls must be unique sixteenths after the first point within the song")
			}
			seenRecalls[tick] = true
		}

		for i, point := range lane.Points {
			if point.Tick < 0 || point.Tick > end || point.Tick%240 != 0 || i > 0 && point.Tick <= lane.Points[i-1].Tick {
				return fmt.Errorf("CICADA-POSITION: automation points must increase on sixteenths within the song")
			}
			if paramdefs.IsTrackSend(resolved.Descriptor) {
				// A send point's stored variant is checked directly: off is
				// the only enum, otherwise a dB level or a linear gain. A
				// lane keeps one unit class for every point.
				if err := validateSendPointValue(point.Value); err != nil {
					return fmt.Errorf("CICADA-UNIT: %s point %d: %w", lane.Path, i+1, err)
				}
				if unit := sendLaneUnit(point.Value.projectValue()); unit != sendLaneUnit(lane.Points[0].Value.projectValue()) {
					return fmt.Errorf("CICADA-UNIT: automation %s mixes units: point 1 is %s and point %d is %s; write every point of a send lane in dB (off for silence) or every point as a linear gain from 0 to 1", lane.Path, sendLaneUnit(lane.Points[0].Value.projectValue()), i+1, unit)
				}
			} else {
				if point.Value.Number == nil || point.Value.Text != "" {
					return fmt.Errorf("CICADA-UNIT: continuous automation needs numeric values")
				}
				if message := paramdefs.RangeMessageValue(resolved.Descriptor, fmt.Sprintf("%s point %d", lane.Path, i+1), *point.Value.Number); message != "" {
					return fmt.Errorf("CICADA-UNIT: %s", message)
				}
				if err := validateParameterValue(resolved.Descriptor, point.Value.projectValue()); err != nil {
					return fmt.Errorf("CICADA-UNIT: %w", err)
				}
			}
			if point.Shape != "linear" && point.Shape != "exponential" && point.Shape != "step" && point.Shape != "smooth" && point.Shape != "curve" {
				return fmt.Errorf("CICADA-UNSUPPORTED: automation shape %s", point.Shape)
			}
			if !finite(point.Curve) || math.Abs(point.Curve) > 8 || point.Shape != "curve" && point.Curve != 0 {
				return fmt.Errorf("CICADA-PARAM: curve tension must be -8..8")
			}
			if resolved.Descriptor.Curve == "log" && point.Value.Number != nil && *point.Value.Number <= 0 {
				return fmt.Errorf("CICADA-PARAM: logarithmic automation needs positive values")
			}
		}
	}
	return nil
}

// AutomationValue evaluates the same control-space curve used for playback and
// the Studio display. Before the first point a lane contributes no value.
func AutomationValue(p *Project, lane AutomationLane, tick int64) (float64, bool) {
	space := linearSpace
	if len(lane.Points) > 0 && tick >= lane.Points[0].Tick {
		if resolved, err := ResolveAutomationPath(p, lane.Path); err == nil {
			space = automationSpaceOf(resolved.Descriptor, lane)
		}
	}
	return automationValue(lane, tick, space)
}

// automationSpace is where a lane interpolates: its parameter's base unit, its
// logarithm (frequency and time parameters), or, for a send lane written in
// dB, its level in dB.
type automationSpace uint8

const (
	linearSpace automationSpace = iota
	logSpace
	decibelSpace
)

func automationSpaceOf(descriptor paramdefs.Descriptor, lane AutomationLane) automationSpace {
	switch {
	case paramdefs.IsTrackSend(descriptor) && decibelPoints(lane):
		return decibelSpace
	case descriptor.Curve == "log":
		return logSpace
	}
	return linearSpace
}

// Grid compilation already resolved the lane; reuse its control space rather
// than looking up the same registry metadata for every sample and emission.
func automationValue(lane AutomationLane, tick int64, space automationSpace) (float64, bool) {
	if len(lane.Points) == 0 || tick < lane.Points[0].Tick {
		return 0, false
	}
	i := sort.Search(len(lane.Points), func(i int) bool { return lane.Points[i].Tick > tick })
	a := lane.Points[i-1]
	if i == len(lane.Points) {
		if !automationPointEvaluable(a.Value) {
			return 0, false
		}
		if space == decibelSpace {
			return sendPointGain(a.Value), true
		}
		return *a.Value.Number, true
	}
	return automationBetween(a, lane.Points[i], tick, space)
}

// automationBetween evaluates the incoming segment between adjacent points.
// The grid compiler already knows this pair, so it can avoid searching the
// lane for each sample. Keep the interpolation shared with arbitrary lookups.
func automationBetween(a, b AutomationPoint, tick int64, space automationSpace) (float64, bool) {
	if !automationPointEvaluable(a.Value) || !automationPointEvaluable(b.Value) {
		return 0, false
	}
	decibel, logarithmic := space == decibelSpace, space == logSpace
	t := float64(tick-a.Tick) / float64(b.Tick-a.Tick)
	switch b.Shape {
	case "step":
		t = 0
	case "smooth":
		t = t * t * (3 - 2*t)
	case "curve":
		t = detmath.Pow(t, detmath.Exp2(b.Curve))
	}
	if decibel {
		// A send lane written in dB ramps linearly in dB, as level does. A
		// segment that starts or ends in silence (off) ramps linearly in gain,
		// since silence has no finite level.
		if a.Value.Unit == "enum" || b.Value.Unit == "enum" {
			x, y := sendPointGain(a.Value), sendPointGain(b.Value)
			return x + float64((y-x)*t), true
		}
		x, y := *a.Value.Number, *b.Value.Number
		return paramdefs.SendGainFromDB(x + float64((y-x)*t)), true
	}
	x, y := *a.Value.Number, *b.Value.Number
	if logarithmic {
		return detmath.Exp(float64(detmath.Log(x)) + float64((detmath.Log(y)-detmath.Log(x))*t)), true
	}
	return x + float64((y-x)*t), true
}

// decibelPoints reports whether a send lane holds dB points, with off for
// silence, rather than linear gains.
func decibelPoints(lane AutomationLane) bool {
	return len(lane.Points) > 0 && (lane.Points[0].Value.Unit == "db" || lane.Points[0].Value.Unit == "enum" && lane.Points[0].Value.Text == "off")
}

// validateSendPointValue checks a stored send point's variant directly,
// without round-tripping its text through the source parser: an enum point
// is only off (silence, with no number), a numeric point is a dB level from
// -60 to 0 or a linear gain from 0 to 1, and a point never carries both a
// number and enum text. An enum text such as "0.5" or "-6dB" would otherwise
// re-parse as a number while keeping a nil Number, and panic compilation.
func validateSendPointValue(value SceneValue) error {
	switch {
	case value.Unit == "enum":
		if value.Number != nil || value.Text != "off" {
			return fmt.Errorf("a send point takes only off as an enum value; got %q", value.Text)
		}
		return nil
	case value.Number != nil && value.Text != "":
		return fmt.Errorf("a send point must not carry both a number and enum text %q", value.Text)
	case value.Number == nil:
		return fmt.Errorf("a send point needs a number or off")
	case !finite(*value.Number):
		return fmt.Errorf("expected a finite numeric value")
	case value.Unit == "db":
		if db := *value.Number; db < paramdefs.SendMinDB || db > paramdefs.SendMaxDB {
			return fmt.Errorf("send level %s is outside %ddB to %ddB; write off for silence", sceneValueSource(value), paramdefs.SendMinDB, paramdefs.SendMaxDB)
		}
		return nil
	case value.Unit == "unit":
		if gain := *value.Number; gain < 0 || gain > 1 {
			return fmt.Errorf("send level %s is outside a linear gain from 0 to 1", sceneValueSource(value))
		}
		return nil
	default:
		got, err := valueSource(value.projectValue())
		if err != nil {
			got = value.Unit
		}
		return fmt.Errorf("expected a linear gain from 0 to 1, or a level in dB from %ddB to %ddB; got %s", paramdefs.SendMinDB, paramdefs.SendMaxDB, got)
	}
}

// validateAutomationPointValue checks one stored point's variant for direct
// compilation, which reaches points that never passed validateAutomation.
func validateAutomationPointValue(descriptor paramdefs.Descriptor, value SceneValue) error {
	if paramdefs.IsTrackSend(descriptor) {
		return validateSendPointValue(value)
	}
	if value.Number == nil || value.Text != "" {
		return fmt.Errorf("continuous automation needs numeric values")
	}
	if !finite(*value.Number) {
		return fmt.Errorf("expected a finite numeric value")
	}
	return nil
}

// automationPointEvaluable reports whether evaluation may read a point's
// number (or, for a dB send lane, its off): a numeric point carries a number
// and no text, and an enum point is off with no number.
func automationPointEvaluable(value SceneValue) bool {
	if value.Unit == "enum" {
		return value.Number == nil && value.Text == "off"
	}
	return value.Number != nil && value.Text == ""
}

// sendPointValue reads one point of a send lane: a level from -60 dB to 0 dB,
// off for silence, or a linear gain from 0 to 1. A dB point keeps its level;
// the lane converts it to gain as it plays.
func sendPointValue(source string) (Value, error) {
	if source == "off" {
		return Value{Unit: "enum", Text: "off"}, nil
	}
	value, err := projectValue(source)
	if err != nil {
		return Value{}, err
	}
	if value.Unit == "db" && value.Number != nil {
		if db := *value.Number; math.IsNaN(db) || db < paramdefs.SendMinDB || db > paramdefs.SendMaxDB {
			return Value{}, fmt.Errorf("send level %s is outside %ddB to %ddB; write off for silence", source, paramdefs.SendMinDB, paramdefs.SendMaxDB)
		}
		return value, nil
	}
	descriptor, _ := paramdefs.Lookup("mix.send_b")
	return parseParameterValue(descriptor, source)
}

// sendLaneUnit names the unit class of a send point, for the rule that one
// lane keeps one unit.
func sendLaneUnit(value Value) string {
	if value.Unit == "db" || value.Unit == "enum" && value.Text == "off" {
		return "in dB"
	}
	return "a linear gain"
}

// sendPointGain is the linear gain of a dB send point; off is silence.
func sendPointGain(value SceneValue) float64 {
	if value.Unit != "db" || value.Number == nil {
		return 0
	}
	return paramdefs.SendGainFromDB(*value.Number)
}

// sceneValueSource writes a stored point back as the source text
// sendPointValue reads.
func sceneValueSource(value SceneValue) string {
	if value.Unit == "enum" {
		return value.Text
	}
	text, err := valueSource(value.projectValue())
	if err != nil {
		return ""
	}
	return text
}

const (
	// automationGridTicks is the finest control spacing: four ticks, at most
	// 2.1 ms at 120 BPM.
	automationGridTicks = 4
	// automationResolution divides a parameter's range (its log range for log
	// curves) into the smallest change that earns a new control.
	automationResolution = 4096
	// automationMaxGapTicks bounds the time between controls of a moving
	// segment (a sixteenth note at 960 PPQ is 240 ticks).
	automationMaxGapTicks = 240
	// automationMaxControls is the native engine's limit (24 MiB of commands
	// at 24 bytes each at most). The portable kernel image stores a 16-bit
	// count and refuses more than 65535 in kernelimage.Encode.
	automationMaxControls = 1 << 21
)

// automationStepRange is the range whose 4,096th part is the smallest change
// that earns a new control. It is the parameter's range, except for the track
// compressor's threshold, ratio and attack: their ranges widened (to -60 dB,
// 100 and 0.01 ms), and a lane written before that must compile to the same
// controls, so they keep the range they had.
func automationStepRange(d paramdefs.Descriptor) (low, high float64) {
	switch d.ID {
	case "track.comp.threshold":
		return -40, d.Max
	case "track.comp.ratio":
		return d.Min, 20
	case "track.comp.attack":
		return 0.1, d.Max
	}
	// The same three settings of a compressor reached through an insert slot (a
	// second compressor on the track): only the compressor has settings with
	// these names, so the descriptor's path says which it is.
	if paramdefs.IsInsertSlot(d) {
		switch d.Path {
		case "threshold":
			return -40, d.Max
		case "ratio":
			return d.Min, 20
		case "attack":
			return 0.1, d.Max
		}
	}
	return d.Min, d.Max
}

// CompileAutomation prepares controls on a four-tick grid. A moving segment
// emits a control only when the value has moved by one resolution step since
// the last control, or after a bounded gap, and always at its endpoints, so a
// fast segment keeps four-tick spacing and a long slow one uses far fewer
// controls. Existing parameter smoothing connects those targets continuously.
func CompileAutomation(p *Project) ([]cmd.Command, error) {
	var controls []cmd.Command
	for _, lane := range p.Automation {
		resolved, err := ResolveAutomationPath(p, lane.Path)
		if err != nil {
			return nil, err
		}
		// A lane that never passed validation must not panic compilation on a
		// malformed point variant (or an empty lane): name the lane and point.
		if len(lane.Points) == 0 {
			return nil, fmt.Errorf("CICADA-LIMIT: automation %s needs 1..1024 points", lane.Path)
		}
		ordered := true
		for i, point := range lane.Points {
			if i > 0 && point.Tick <= lane.Points[i-1].Tick {
				ordered = false
			}
			if err := validateAutomationPointValue(resolved.Descriptor, point.Value); err != nil {
				return nil, fmt.Errorf("CICADA-UNIT: %s point %d: %w", lane.Path, i+1, err)
			}
			if paramdefs.IsTrackSend(resolved.Descriptor) {
				if unit := sendLaneUnit(point.Value.projectValue()); unit != sendLaneUnit(lane.Points[0].Value.projectValue()) {
					return nil, fmt.Errorf("CICADA-UNIT: automation %s mixes units: point 1 is %s and point %d is %s; write every point of a send lane in dB (off for silence) or every point as a linear gain from 0 to 1", lane.Path, sendLaneUnit(lane.Points[0].Value.projectValue()), i+1, unit)
				}
			}
		}
		// A late first point leaves the saved setting in force on each
		// pass. Seed tick zero so seek and loop reconstruction agree.
		if resolved.OwnerKind == "macro" && lane.Points[0].Tick > 0 {
			controls = append(controls, automationControl(resolved, 0, math.Float32bits(float32(resolved.Descriptor.Default))))
		}
		last := uint32(0)
		measure := func(v float64) float64 { return v }
		stepMin, stepMax := automationStepRange(resolved.Descriptor)
		step := (stepMax - stepMin) / automationResolution
		if resolved.Descriptor.Curve == "log" && resolved.Descriptor.Min > 0 {
			measure = detmath.Log
			step = (detmath.Log(stepMax) - detmath.Log(stepMin)) / automationResolution
		}
		space := automationSpaceOf(resolved.Descriptor, lane)
		if space == decibelSpace {
			// A dB lane earns a new control for each step of its 60 dB range,
			// measured in dB, so quiet passages move as finely as loud ones.
			measure = func(v float64) float64 { return 20 * detmath.Log10(math.Max(v, 1e-6)) }
			step = float64(paramdefs.SendMaxDB-paramdefs.SendMinDB) / automationResolution
		}
		var lastMeasure float64
		var lastTick int64
		emit := func(tick int64, value float64) error {
			// Interpolating in the log domain (exp(log(0.01))) can land a few
			// ULP outside a range that both end points lie inside. The range
			// is closed, so the value belongs on its bound.
			// The same holds for a value so near a bound that its float32 falls
			// outside: ParameterFloat32Value refuses that for a written value, but
			// an interpolated one is not written, so it takes the bound.
			value = math.Min(math.Max(value, resolved.Descriptor.Min), resolved.Descriptor.Max)
			if float64(float32(value)) < resolved.Descriptor.Min {
				value = resolved.Descriptor.Min
			} else if float64(float32(value)) > resolved.Descriptor.Max {
				value = resolved.Descriptor.Max
			}
			compiled, err := ParameterFloat32Value(resolved.Descriptor.Min, resolved.Descriptor.Max, value)
			if err != nil {
				return err
			}
			bits := math.Float32bits(compiled)
			if tick != lane.Points[0].Tick && bits == last {
				return nil
			}
			controls = append(controls, automationControl(resolved, tick, bits))
			if len(controls) > automationMaxControls {
				return fmt.Errorf("CICADA-LIMIT: automation exceeds %d prepared controls", automationMaxControls)
			}
			last, lastMeasure, lastTick = bits, measure(float64(compiled)), tick
			return nil
		}
		emitAt := func(tick int64) error {
			value, _ := automationValue(lane, tick, space)
			return emit(tick, value)
		}
		if err := emitAt(lane.Points[0].Tick); err != nil {
			return nil, err
		}
		for i := 1; i < len(lane.Points); i++ {
			a, b := lane.Points[i-1], lane.Points[i]
			if b.Shape == "step" || sameAutomationValue(a.Value, b.Value) {
				if err := emitAt(b.Tick); err != nil {
					return nil, err
				}
				continue
			}
			for tick := a.Tick + automationGridTicks; tick < b.Tick; tick += automationGridTicks {
				var value float64
				if ordered {
					value, _ = automationBetween(a, b, tick, space)
				} else {
					// Direct callers can supply an unvalidated lane. Preserve
					// the lookup behavior for unordered or repeated ticks.
					value, _ = automationValue(lane, tick, space)
				}
				if math.Abs(measure(value)-lastMeasure) < step && tick-lastTick < automationMaxGapTicks {
					continue
				}
				if err := emit(tick, value); err != nil {
					return nil, err
				}
			}
			if err := emitAt(b.Tick); err != nil {
				return nil, err
			}
		}

		// Reapply held values after every authored scene switch, including
		// sparse step lanes and points that end before the song does.
		var boundary, bar int64
		for i, entry := range p.Song {
			if i > 0 && boundary >= lane.Points[0].Tick {
				last = math.Float32bits(float32(math.NaN()))
				if err := emitAt(boundary); err != nil {
					return nil, err
				}
			}
			bar += int64(entry.Bars)
			boundary = p.MeterMap().BarStart(bar)
		}
		for _, tick := range lane.Recalls {
			last = math.Float32bits(float32(math.NaN()))
			if err := emitAt(tick); err != nil {
				return nil, err
			}
		}

	}
	sort.SliceStable(controls, func(i, j int) bool { return controls[i].Tick < controls[j].Tick })
	return controls, nil
}

// sameAutomationValue reports whether two points hold the same value, so the
// segment between them is flat.
func sameAutomationValue(a, b SceneValue) bool {
	if a.Number == nil || b.Number == nil {
		return a.Number == nil && b.Number == nil && a.Unit == b.Unit && a.Text == b.Text
	}
	return a.Unit == b.Unit && *a.Number == *b.Number
}

// AutomationPointValue is a point's value in its parameter's base unit: a dB
// send point's linear gain, 0 for off, and any other point's number.
func AutomationPointValue(descriptor paramdefs.Descriptor, point AutomationPoint) float64 {
	if paramdefs.IsTrackSend(descriptor) && (point.Value.Unit == "db" || point.Value.Unit == "enum") {
		return sendPointGain(point.Value)
	}
	if point.Value.Number == nil {
		return 0
	}
	return *point.Value.Number
}

// AutomationPointText is a point's value as the score writes it, such as
// -6dB, off or 0.5.
func AutomationPointText(point AutomationPoint) string {
	return sceneValueSource(point.Value)
}
