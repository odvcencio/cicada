package controls

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/notation"
)

// Plain-English sound-shaping directions supported by PlanTrackShape.
const (
	ShapeBrighter = "brighter"
	ShapeDarker   = "darker"
	ShapePunchier = "punchier"
	ShapeSofter   = "softer"
	ShapeLonger   = "longer"
	ShapeTighter  = "tighter"
	ShapeLouder   = "louder"
	ShapeQuieter  = "quieter"
)

// Shaping step strengths.
const (
	ShapeSmall  = "small"
	ShapeMedium = "medium"
)

// ShapeDirections returns all supported plain-English shaping directions in
// display order.
func ShapeDirections() []string {
	return []string{
		ShapeBrighter, ShapeDarker,
		ShapePunchier, ShapeSofter,
		ShapeLonger, ShapeTighter,
		ShapeLouder, ShapeQuieter,
	}
}

// ShapeChange describes one parameter adjustment produced by PlanTrackShape.
type ShapeChange struct {
	Control string `json:"control"`
	Path    string `json:"path"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Reason  string `json:"reason"`
}

// ShapePlan describes a deterministic set of parameter edits that move a track
// in a requested plain-English direction.
type ShapePlan struct {
	Track     string        `json:"track"`
	Direction string        `json:"direction"`
	Strength  string        `json:"strength"`
	Changes   []ShapeChange `json:"changes"`
	Summary   string        `json:"summary"`
}

type shapeCandidate struct {
	control TrackControl
	sign    int
	score   int
	reason  string
}

// PlanTrackShape inspects track's voice and mixer controls and plans bounded
// numeric edits that move the track in direction ("brighter", "darker",
// "punchier", "softer", "longer", "tighter", "louder", "quieter").
func PlanTrackShape(score *notation.Score, track, direction, strength string) (ShapePlan, error) {
	if score == nil {
		return ShapePlan{}, fmt.Errorf("score is required")
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	if !isValidShapeDirection(dir) {
		return ShapePlan{}, fmt.Errorf("unknown shape direction %q", direction)
	}
	str := strings.ToLower(strings.TrimSpace(strength))
	if str == "" {
		str = ShapeMedium
	}
	if str != ShapeSmall && str != ShapeMedium {
		return ShapePlan{}, fmt.Errorf("unknown shape strength %q", strength)
	}
	view, err := ForTrack(score, track)
	if err != nil {
		return ShapePlan{}, err
	}

	candidates := rankShapeCandidates(view, dir)
	if len(candidates) == 0 {
		return ShapePlan{}, fmt.Errorf("track %q has no adjustable %s controls", track, dir)
	}

	limit := 2
	if dir == ShapeLouder || dir == ShapeQuieter {
		limit = 1
	}

	var changes []ShapeChange
	seen := map[string]bool{}
	atBoundary := false
	for _, cand := range candidates {
		if len(changes) >= limit {
			break
		}
		if seen[cand.control.Name] {
			continue
		}
		before, after, moved, hitLimit := computeShapeValue(cand.control, cand.sign, str)
		if !moved {
			if hitLimit {
				atBoundary = true
			}
			continue
		}
		seen[cand.control.Name] = true
		changes = append(changes, ShapeChange{
			Control: cand.control.Name,
			Path:    track + "." + cand.control.Name,
			Before:  before,
			After:   after,
			Reason:  cand.reason,
		})
	}

	if len(changes) == 0 {
		if atBoundary {
			return ShapePlan{}, fmt.Errorf("track %q is already at its %s limit", track, dir)
		}
		return ShapePlan{}, fmt.Errorf("could not move track %q %s", track, dir)
	}

	parts := make([]string, len(changes))
	for i, c := range changes {
		parts[i] = fmt.Sprintf("%s %s -> %s", c.Control, c.Before, c.After)
	}
	return ShapePlan{
		Track:     track,
		Direction: dir,
		Strength:  str,
		Changes:   changes,
		Summary:   fmt.Sprintf("Made %s %s (%s)", track, dir, strings.Join(parts, ", ")),
	}, nil
}

func isValidShapeDirection(dir string) bool {
	for _, allowed := range ShapeDirections() {
		if dir == allowed {
			return true
		}
	}
	return false
}

func rankShapeCandidates(view TrackView, dir string) []shapeCandidate {
	var out []shapeCandidate
	for _, tc := range view.Controls {
		if !isShapeEligible(tc) {
			continue
		}
		sign, score, reason := matchShapeControl(tc, dir)
		if sign == 0 || score <= 0 {
			continue
		}
		out = append(out, shapeCandidate{control: tc, sign: sign, score: score, reason: reason})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].control.Name < out[j].control.Name
	})
	return out
}

func isShapeEligible(tc TrackControl) bool {
	if tc.Refused || tc.Type != "number" || tc.Min == nil || tc.Max == nil {
		return false
	}
	if !(*tc.Max > *tc.Min) {
		return false
	}
	// Mixer sends, pans, and insert order are routing rather than tone/level shaping.
	if tc.Owner == "mix" && tc.Name != "level" {
		return false
	}
	return true
}

func matchShapeControl(tc TrackControl, dir string) (int, int, string) {
	prop, wantSign := targetPropertyAndSign(dir)
	name := strings.ToLower(tc.Name)
	if prop == PropertyLevel && !(tc.Owner == "mix" && name == "level") && name != "level" && name != "gain" && name != "output" {
		return 0, 0, ""
	}
	for _, d := range tc.Directions {
		if d.Property != prop {
			continue
		}
		var delta int
		switch d.Change {
		case ChangeUp:
			delta = wantSign
		case ChangeDown:
			delta = -wantSign
		}
		if delta == 0 {
			continue
		}
		score := 80
		if d.Basis == BasisMeasured {
			score = 100
		} else if d.Basis == BasisStated {
			score = 95
		}
		if prop == PropertyLevel {
			if tc.Owner == "mix" && tc.Name == "level" {
				score += 40
			}
		} else if tc.Owner != "mix" {
			score += 20
		}
		if tc.Name == "cutoff" || tc.Name == "attack" || tc.Name == "decay" || tc.Name == "release" {
			score += 10
		}
		return delta, score, fmt.Sprintf("%s shifts %s %s", tc.Name, prop, dir)
	}

	// Fallback name matching for voices/authored instruments without probe entries.
	var sign int
	switch dir {
	case ShapeBrighter, ShapeDarker:
		want := 1
		if dir == ShapeDarker {
			want = -1
		}
		switch {
		case containsAny(name, "cutoff", "brightness", "brilliance", "tone", "presence", "high"):
			sign = want
		case containsAny(name, "damp", "warm"):
			sign = -want
		}
	case ShapePunchier, ShapeSofter:
		want := 1
		if dir == ShapeSofter {
			want = -1
		}
		switch {
		case containsAny(name, "attack"):
			sign = -want
		case containsAny(name, "punch", "snap", "click", "drive", "bite", "reso"):
			sign = want
		}
	case ShapeLonger, ShapeTighter:
		want := 1
		if dir == ShapeTighter {
			want = -1
		}
		if containsAny(name, "decay", "release", "sustain", "tail", "length") {
			sign = want
		}
	case ShapeLouder, ShapeQuieter:
		want := 1
		if dir == ShapeQuieter {
			want = -1
		}
		if name == "level" || name == "gain" || name == "output" {
			sign = want
		}
	}
	if sign == 0 {
		return 0, 0, ""
	}
	score := 40
	if tc.Owner == "mix" && (dir == ShapeLouder || dir == ShapeQuieter) {
		score = 120
	} else if tc.Owner != "mix" {
		score = 55
	}
	return sign, score, fmt.Sprintf("%s adjusts %s feel", tc.Name, dir)
}

func targetPropertyAndSign(dir string) (string, int) {
	switch dir {
	case ShapeBrighter:
		return PropertyBrightness, 1
	case ShapeDarker:
		return PropertyBrightness, -1
	case ShapePunchier:
		return PropertyAttack, -1
	case ShapeSofter:
		return PropertyAttack, 1
	case ShapeLonger:
		return PropertyDecay, 1
	case ShapeTighter:
		return PropertyDecay, -1
	case ShapeLouder:
		return PropertyLevel, 1
	case ShapeQuieter:
		return PropertyLevel, -1
	default:
		return "", 0
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func computeShapeValue(tc TrackControl, sign int, strength string) (before, after string, moved, hitLimit bool) {
	minVal, maxVal := *tc.Min, *tc.Max
	cur, ok := controlFloatValue(tc.Value)
	if !ok {
		cur, ok = controlFloatValue(tc.Default)
	}
	if !ok {
		cur = (minVal + maxVal) / 2
	}
	if cur < minVal {
		cur = minVal
	}
	if cur > maxVal {
		cur = maxVal
	}

	stepFrac := 0.22
	dbStep := 3.0
	if strength == ShapeSmall {
		stepFrac = 0.12
		dbStep = 1.5
	}

	var next float64
	if strings.EqualFold(tc.Unit, "Hz") && minVal > 0 && cur > 0 {
		// Pitch/filter cutoff moves multiplicatively by octaves/ratios for natural musical steps.
		ratio := 1.45
		if strength == ShapeSmall {
			ratio = 1.22
		}
		if sign > 0 {
			next = cur * ratio
		} else {
			next = cur / ratio
		}
	} else if strings.EqualFold(tc.Unit, "dB") || strings.EqualFold(tc.Unit, "dBTP") {
		if sign > 0 {
			next = cur + dbStep
		} else {
			next = cur - dbStep
		}
	} else {
		span := maxVal - minVal
		step := float64(span * stepFrac)
		if sign > 0 {
			next = cur + step
		} else {
			next = cur - step
		}
	}

	if next > maxVal {
		next = maxVal
	}
	if next < minVal {
		next = minVal
	}

	before = formatShapeValue(tc, cur)
	after = formatShapeValue(tc, next)

	if isExcludedValue(tc.Excluded, next) || math.Abs(next-cur) < 1e-6 || before == after {
		if (sign > 0 && math.Abs(cur-maxVal) < 1e-4) || (sign < 0 && math.Abs(cur-minVal) < 1e-4) {
			return before, after, false, true
		}
		return before, after, false, false
	}
	return before, after, true, false
}

func controlFloatValue(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			return x, true
		}
	case float32:
		f := float64(x)
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func isExcludedValue(excluded []float64, v float64) bool {
	for _, ex := range excluded {
		if math.Abs(v-ex) < 1e-6 {
			return true
		}
	}
	return false
}

func formatShapeValue(tc TrackControl, v float64) string {
	switch tc.Unit {
	case "Hz":
		if v >= 100 {
			return strconv.FormatFloat(math.Round(v), 'f', -1, 64) + "Hz"
		}
		return trimFloat(v, 1) + "Hz"
	case "ms":
		if v >= 20 {
			return strconv.FormatFloat(math.Round(v), 'f', -1, 64) + "ms"
		}
		return trimFloat(v, 1) + "ms"
	case "dB", "dBTP":
		return trimFloat(v, 1) + tc.Unit
	case "%":
		return trimFloat(v, 1) + "%"
	default:
		if tc.Unit != "" {
			return trimFloat(v, 2) + tc.Unit
		}
		return trimFloat(v, 2)
	}
}

func trimFloat(v float64, decimals int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}
