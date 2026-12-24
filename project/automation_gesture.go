package project

import (
	"math"
	"sort"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// AutomationSample is one captured gesture sample: a tick and a value in the
// parameter's base unit (a linear gain for a track send).
type AutomationSample struct {
	Tick  int64
	Value float64
}

type gesturePoint struct {
	idx   int
	tick  int64
	value float64
	norm  float64
}

type gestureKnot struct {
	sample gesturePoint
	shape  string
	curve  float64
}

type gestureNorm struct {
	lo, hi       float64
	logLo, logHi float64
	logarithmic  bool
	known        bool
}

func gestureBounds(d paramdefs.Descriptor) (float64, float64) {
	lo, hi := d.Min, d.Max
	if paramdefs.IsTrackSend(d) {
		lo, hi = 0, 1
	}
	if d.Curve == "log" && lo < 1e-6 {
		lo = 1e-6
	}
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

func newGestureNorm(d paramdefs.Descriptor, known bool) gestureNorm {
	lo, hi := gestureBounds(d)
	n := gestureNorm{lo: lo, hi: hi, logarithmic: known && d.Curve == "log", known: known}
	if n.logarithmic {
		n.logLo = float64(detmath.Log(lo))
		n.logHi = float64(detmath.Log(hi))
	}
	return n
}

func (n gestureNorm) normalize(v float64) float64 {
	if !n.known || n.hi <= n.lo {
		return 0
	}
	if n.logarithmic {
		if n.logHi <= n.logLo {
			return 0
		}
		return (float64(detmath.Log(v)) - n.logLo) / (n.logHi - n.logLo)
	}
	return (v - n.lo) / (n.hi - n.lo)
}

func gestureClampValue(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if math.IsInf(v, 1) {
		return hi
	}
	if math.IsInf(v, -1) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func automationGestureSongEnd(p *Project, extra ...int64) int64 {
	var end int64
	if p != nil {
		end = p.SongEndTick()
		if p.Arrange != nil {
			for _, placement := range p.Arrange.Placements {
				if e := placement.AtTick + placement.LengthTicks; e > end {
					end = e
				}
			}
		}
	}
	if end == 0 {
		for _, t := range extra {
			if t > end {
				end = t
			}
		}
	}
	return end
}

// automationCanonicalUnit is the stored unit lowerAutomation produces for a
// descriptor: the lower-cased descriptor unit, with unitless families stored
// as "unit" (mirroring validateParameterValue), and "unit" for sends.
func automationCanonicalUnit(d paramdefs.Descriptor) string {
	if paramdefs.IsTrackSend(d) {
		return "unit"
	}
	u := strings.ToLower(d.Unit)
	switch u {
	case "", "ratio", "semitone", "cent", "bpm":
		return "unit"
	}
	return u
}

func automationPointAt(tick int64, val float64, unit, shape string, curve float64) AutomationPoint {
	if shape == "" {
		shape = "linear"
	}
	v := val
	if shape != "curve" {
		curve = 0
	}
	return AutomationPoint{Tick: tick, Value: SceneValue{Unit: unit, Number: &v}, Shape: shape, Curve: curve}
}

func gestureSnapDown(tick int64) int64 {
	if tick < 0 {
		return 0
	}
	return tick / 240 * 240
}

// CompressAutomationGesture turns captured samples into a valid automation
// lane: ticks snapped to the sixteenth grid, values clamped to the
// parameter's range, then perceptual Ramer-Douglas-Peucker in normalized
// (log for log curves) space, followed by a curve-fit pass that collapses
// monotonic runs a smooth or curve segment already describes within
// tolerance, and an adaptive tolerance cap at maxPoints points.
func CompressAutomationGesture(p *Project, path string, samples []AutomationSample, tolerance float64, maxPoints int) []AutomationPoint {
	if len(samples) == 0 {
		return nil
	}
	if tolerance <= 0 {
		tolerance = 0.005
	}
	if maxPoints <= 0 || maxPoints > 1024 {
		maxPoints = 1024
	}
	if p == nil {
		return nil
	}
	resolved, err := ResolveAutomationPath(p, path)
	if err != nil {
		return nil
	}
	d := resolved.Descriptor
	if d.Unit == "enum" || d.Curve == "toggle" {
		return nil
	}
	lo, hi := gestureBounds(d)
	extras := make([]int64, 0, len(samples))
	for _, s := range samples {
		extras = append(extras, s.Tick)
	}
	songEnd := automationGestureSongEnd(p, extras...)
	type raw struct {
		tick int64
		val  float64
	}
	raws := make([]raw, 0, len(samples))
	for _, s := range samples {
		t := s.Tick
		if t < 0 {
			t = 0
		}
		if songEnd > 0 && t > songEnd {
			t = songEnd
		}
		tick := gestureSnapDown(t + 120)
		if songEnd > 0 && tick > songEnd {
			tick = gestureSnapDown(songEnd)
		}
		raws = append(raws, raw{tick: tick, val: gestureClampValue(s.Value, lo, hi)})
	}
	sort.SliceStable(raws, func(i, j int) bool { return raws[i].tick < raws[j].tick })
	deduped := raws[:0]
	for _, r := range raws {
		if len(deduped) > 0 && deduped[len(deduped)-1].tick == r.tick {
			deduped[len(deduped)-1] = r // latest sample wins
			continue
		}
		deduped = append(deduped, r)
	}
	norm := newGestureNorm(d, true)
	pts := make([]gesturePoint, len(deduped))
	for i, r := range deduped {
		pts[i] = gesturePoint{idx: i, tick: r.tick, value: r.val, norm: norm.normalize(r.val)}
	}
	knots := compressGestureSamples(pts, tolerance, maxPoints)
	unit := automationCanonicalUnit(d)
	out := make([]AutomationPoint, 0, len(knots))
	for _, k := range knots {
		out = append(out, automationPointAt(k.sample.tick, k.sample.value, unit, k.shape, k.curve))
	}
	return out
}

func compressGestureSamples(samples []gesturePoint, tolerance float64, maxPoints int) []gestureKnot {
	if len(samples) == 0 {
		return nil
	}
	if maxPoints <= 0 {
		maxPoints = 1024
	}
	tol := tolerance
	var knots []gestureKnot
	for attempt := 0; attempt < 80; attempt++ {
		knots = gestureRDP(samples, tol)
		knots = gestureCurveFit(samples, knots, tol)
		if len(knots) <= maxPoints {
			return knots
		}
		tol *= 1.5
	}
	if len(knots) > maxPoints {
		knots = gestureSubsample(knots, maxPoints)
	}
	return knots
}

func gestureRDP(samples []gesturePoint, tol float64) []gestureKnot {
	keep := make([]bool, len(samples))
	keep[0] = true
	keep[len(samples)-1] = true
	type seg struct{ a, b int }
	stack := []seg{{0, len(samples) - 1}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if s.b-s.a < 2 {
			continue
		}
		a, b := samples[s.a], samples[s.b]
		maxErr, maxK := -1.0, -1
		for k := s.a + 1; k < s.b; k++ {
			u := 0.0
			if b.tick > a.tick {
				u = float64(samples[k].tick-a.tick) / float64(b.tick-a.tick)
			}
			pred := a.norm + float64((b.norm-a.norm)*u)
			if err := math.Abs(samples[k].norm - pred); err > maxErr {
				maxErr, maxK = err, k
			}
		}
		if maxK > 0 && maxErr > tol {
			keep[maxK] = true
			stack = append(stack, seg{s.a, maxK}, seg{maxK, s.b})
		}
	}
	out := make([]gestureKnot, 0, len(samples))
	for i, p := range samples {
		if keep[i] {
			out = append(out, gestureKnot{sample: p, shape: "linear"})
		}
	}
	return out
}

func gestureMonotonic(samples []gesturePoint, a, b int) bool {
	nonDec, nonInc := true, true
	for k := a + 1; k <= b; k++ {
		if samples[k].value < samples[k-1].value {
			nonDec = false
		}
		if samples[k].value > samples[k-1].value {
			nonInc = false
		}
	}
	return nonDec || nonInc
}

func gestureShapedErr(samples []gesturePoint, a, b int, shape string, curve float64, shaped func(float64) float64) float64 {
	pa, pb := samples[a], samples[b]
	maxErr := 0.0
	for k := a; k <= b; k++ {
		u := 0.0
		if pb.tick > pa.tick {
			u = float64(samples[k].tick-pa.tick) / float64(pb.tick-pa.tick)
		}
		pred := pa.norm + float64((pb.norm-pa.norm)*shaped(u))
		if err := math.Abs(samples[k].norm - pred); err > maxErr {
			maxErr = err
		}
	}
	_ = shape
	_ = curve
	return maxErr
}

func gestureCurveMSE(samples []gesturePoint, a, b int, c float64) float64 {
	pa, pb := samples[a], samples[b]
	exp := float64(detmath.Exp2(c))
	sum := 0.0
	for k := a; k <= b; k++ {
		u := 0.0
		if pb.tick > pa.tick {
			u = float64(samples[k].tick-pa.tick) / float64(pb.tick-pa.tick)
		}
		t := float64(detmath.Pow(u, exp))
		pred := pa.norm + float64((pb.norm-pa.norm)*t)
		d := samples[k].norm - pred
		sum += float64(d * d)
	}
	return sum
}

func gestureGoldenCurve(samples []gesturePoint, a, b int) float64 {
	lo, hi := -8.0, 8.0
	const gr = 0.6180339887498949
	c1 := hi - gr*(hi-lo)
	c2 := lo + gr*(hi-lo)
	f1 := gestureCurveMSE(samples, a, b, c1)
	f2 := gestureCurveMSE(samples, a, b, c2)
	for i := 0; i < 64; i++ {
		if hi-lo < 1e-7 {
			break
		}
		if f1 < f2 {
			hi = c2
			c2, f2 = c1, f1
			c1 = hi - float64(gr*(hi-lo))
			f1 = gestureCurveMSE(samples, a, b, c1)
		} else {
			lo = c1
			c1, f1 = c2, f2
			c2 = lo + float64(gr*(hi-lo))
			f2 = gestureCurveMSE(samples, a, b, c2)
		}
	}
	return (lo + hi) / 2
}

func gestureFitRun(samples []gesturePoint, aIdx, bIdx int, tol float64) (string, float64, bool) {
	pa, pb := samples[aIdx], samples[bIdx]
	linearMax := gestureShapedErr(samples, aIdx, bIdx, "linear", 0, func(u float64) float64 { return u })
	if pa.value == pb.value {
		if linearMax <= tol {
			return "linear", 0, true
		}
		return "", 0, false
	}
	smoothMax := gestureShapedErr(samples, aIdx, bIdx, "smooth", 0, func(u float64) float64 { return u * u * (3 - 2*u) })
	c := math.Round(gestureGoldenCurve(samples, aIdx, bIdx)*10) / 10
	if c < -8 {
		c = -8
	}
	if c > 8 {
		c = 8
	}
	curveShape, curveVal, curveMax := "curve", c, 0.0
	if c == 0 {
		curveShape, curveVal, curveMax = "linear", 0, linearMax
	} else {
		exp := float64(detmath.Exp2(c))
		curveMax = gestureShapedErr(samples, aIdx, bIdx, "curve", c, func(u float64) float64 {
			return float64(detmath.Pow(u, exp))
		})
	}
	if smoothMax <= curveMax {
		if smoothMax <= tol {
			return "smooth", 0, true
		}
		return "", 0, false
	}
	if curveMax <= tol {
		return curveShape, curveVal, true
	}
	return "", 0, false
}

func gestureCurveFit(samples []gesturePoint, knots []gestureKnot, tol float64) []gestureKnot {
	if len(knots) < 3 {
		return knots
	}
	removed := make([]bool, len(knots))
	for i := 0; i < len(knots); {
		bestJ := i + 1
		for j := i + 1; j < len(knots); j++ {
			if gestureMonotonic(samples, knots[i].sample.idx, knots[j].sample.idx) {
				bestJ = j
			} else {
				break
			}
		}
		if bestJ-i >= 2 {
			if shape, curve, ok := gestureFitRun(samples, knots[i].sample.idx, knots[bestJ].sample.idx, tol); ok {
				knots[bestJ].shape = shape
				knots[bestJ].curve = curve
				for k := i + 1; k < bestJ; k++ {
					removed[k] = true
				}
				i = bestJ
				continue
			}
		}
		i++
	}
	out := knots[:0]
	for i, k := range knots {
		if !removed[i] {
			out = append(out, k)
		}
	}
	return out
}

func gestureSubsample(knots []gestureKnot, maxPoints int) []gestureKnot {
	if len(knots) <= maxPoints {
		return knots
	}
	if maxPoints < 2 {
		return knots[:1]
	}
	out := make([]gestureKnot, 0, maxPoints)
	last := -1
	for i := 0; i < maxPoints; i++ {
		idx := int(math.Round(float64(i) * float64(len(knots)-1) / float64(maxPoints-1)))
		if idx == last {
			continue
		}
		last = idx
		k := knots[idx]
		k.shape = "linear"
		k.curve = 0
		out = append(out, k)
	}
	return out
}

// gestureFormatValue renders a control-space value (a gain for sends, the
// base-unit number otherwise) in the stored form of the lane it joins: a dB
// send lane keeps dB (off for silence), a linear send lane keeps unit gains,
// and any other lane keeps its existing (or canonical) unit.
func gestureFormatValue(d paramdefs.Descriptor, known bool, existingUnit string, control float64) SceneValue {
	if known && paramdefs.IsTrackSend(d) {
		if existingUnit == "db" || existingUnit == "enum" {
			if math.IsNaN(control) || control <= 0 {
				return SceneValue{Unit: "enum", Text: "off"}
			}
			if control > 1 {
				control = 1
			}
			db := 20 * float64(detmath.Log(control)) / float64(detmath.Log(10))
			if db < paramdefs.SendMinDB {
				db = paramdefs.SendMinDB
			}
			if db > paramdefs.SendMaxDB {
				db = paramdefs.SendMaxDB
			}
			v := db
			return SceneValue{Unit: "db", Number: &v}
		}
		v := gestureClampValue(control, 0, 1)
		return SceneValue{Unit: "unit", Number: &v}
	}
	unit := existingUnit
	if unit == "" || unit == "enum" {
		if known {
			unit = automationCanonicalUnit(d)
		} else {
			unit = "unit"
		}
	}
	v := control
	return SceneValue{Unit: unit, Number: &v}
}

func gestureMakePoint(d paramdefs.Descriptor, known bool, existingUnit string, tick int64, control float64, shape string, curve float64) AutomationPoint {
	sv := gestureFormatValue(d, known, existingUnit, control)
	if sv.Number == nil {
		if shape == "" {
			shape = "linear"
		}
		if shape != "curve" {
			curve = 0
		}
		return AutomationPoint{Tick: tick, Value: sv, Shape: shape, Curve: curve}
	}
	return automationPointAt(tick, *sv.Number, sv.Unit, shape, curve)
}

func gestureSortedPoints(points []AutomationPoint) []AutomationPoint {
	out := append([]AutomationPoint(nil), points...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Tick < out[j].Tick })
	deduped := out[:0]
	for _, pt := range out {
		if len(deduped) > 0 && deduped[len(deduped)-1].Tick == pt.Tick {
			deduped[len(deduped)-1] = pt
			continue
		}
		deduped = append(deduped, pt)
	}
	return deduped
}

// MergeAutomationWindow combines existing lane points with a gesture over
// [startTick, endTick]. Modes: "write" replaces the window, "touch"/"latch"
// replace it and return to the pre-existing curve just after it when a later
// point exists, and "trim" adds the gesture as a delta over the base curve.
func MergeAutomationWindow(p *Project, path string, existing []AutomationPoint, mode string, startTick, endTick int64, gesture []AutomationPoint) []AutomationPoint {
	switch mode {
	case "write", "touch", "latch", "trim":
	default:
		mode = "write"
	}
	if startTick > endTick {
		startTick, endTick = endTick, startTick
	}
	var d paramdefs.Descriptor
	known := false
	if p != nil {
		if resolved, err := ResolveAutomationPath(p, path); err == nil {
			d = resolved.Descriptor
			known = true
		}
	}
	existingUnit := ""
	if len(existing) > 0 {
		existingUnit = existing[0].Value.Unit
	}
	existingSorted := gestureSortedPoints(existing)
	var maxExtra int64 = endTick
	for _, pt := range existingSorted {
		if pt.Tick > maxExtra {
			maxExtra = pt.Tick
		}
	}
	for _, pt := range gesture {
		if pt.Tick > maxExtra {
			maxExtra = pt.Tick
		}
	}
	songEnd := automationGestureSongEnd(p, maxExtra)
	gestureWindow := make([]AutomationPoint, 0, len(gesture))
	for _, pt := range gestureSortedPoints(gesture) {
		if pt.Tick >= startTick && pt.Tick <= endTick {
			gestureWindow = append(gestureWindow, pt)
		}
	}
	lo, hi := gestureBounds(d)
	if !known {
		lo, hi = math.Inf(-1), math.Inf(1)
	}

	if mode == "trim" {
		return gestureTrimWindow(p, path, d, known, existingSorted, existingUnit, startTick, endTick, gestureWindow, lo, hi)
	}

	out := make([]AutomationPoint, 0, len(existingSorted)+len(gestureWindow)+1)
	for _, pt := range existingSorted {
		if pt.Tick < startTick {
			out = append(out, pt)
		}
	}
	for _, pt := range gestureWindow {
		if len(out) > 0 && pt.Tick <= out[len(out)-1].Tick {
			continue
		}
		out = append(out, pt)
	}
	if mode == "touch" || mode == "latch" {
		var firstAfter *AutomationPoint
		for i := range existingSorted {
			if existingSorted[i].Tick > endTick {
				firstAfter = &existingSorted[i]
				break
			}
		}
		if firstAfter != nil {
			retTick := endTick + 240
			if retTick <= songEnd && firstAfter.Tick > retTick {
				lane := AutomationLane{Path: path, Points: existingSorted}
				if retVal, ok := AutomationValue(p, lane, retTick); ok {
					pt := gestureMakePoint(d, known, existingUnit, retTick, retVal, "linear", 0)
					if len(out) == 0 || pt.Tick > out[len(out)-1].Tick {
						out = append(out, pt)
					}
				}
			}
		}
	}
	for _, pt := range existingSorted {
		if pt.Tick > endTick {
			if len(out) > 0 && pt.Tick <= out[len(out)-1].Tick {
				continue
			}
			out = append(out, pt)
		}
	}
	return out
}

func gestureTrimWindow(p *Project, path string, d paramdefs.Descriptor, known bool, existing []AutomationPoint, existingUnit string, startTick, endTick int64, gesture []AutomationPoint, lo, hi float64) []AutomationPoint {
	union := map[int64]bool{startTick: true, endTick: true}
	existingByTick := map[int64]AutomationPoint{}
	for _, pt := range existing {
		existingByTick[pt.Tick] = pt
		if pt.Tick >= startTick && pt.Tick <= endTick {
			union[pt.Tick] = true
		}
	}
	for _, pt := range gesture {
		union[pt.Tick] = true
	}
	ticks := make([]int64, 0, len(union))
	for t := range union {
		ticks = append(ticks, t)
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })

	deltaAt := func(tick int64) float64 {
		if len(gesture) == 0 {
			return 0
		}
		if tick <= gesture[0].Tick {
			return AutomationPointValue(d, gesture[0])
		}
		last := gesture[len(gesture)-1]
		if tick >= last.Tick {
			return AutomationPointValue(d, last)
		}
		i := sort.Search(len(gesture), func(i int) bool { return gesture[i].Tick > tick })
		a, b := gesture[i-1], gesture[i]
		av, bv := AutomationPointValue(d, a), AutomationPointValue(d, b)
		if b.Tick == a.Tick {
			return av
		}
		u := float64(tick-a.Tick) / float64(b.Tick-a.Tick)
		return av + float64((bv-av)*u)
	}

	baseLane := AutomationLane{Path: path, Points: existing}
	defaultVal := 0.0
	if known {
		defaultVal = d.Default
	}
	makeTrimPoint := func(tick int64) AutomationPoint {
		base, ok := AutomationValue(p, baseLane, tick)
		if !ok {
			base = defaultVal
		}
		v := base + deltaAt(tick)
		if known {
			v = gestureClampValue(v, lo, hi)
		}
		shape, curve := "linear", 0.0
		if ep, exists := existingByTick[tick]; exists && ep.Shape != "" {
			shape, curve = ep.Shape, ep.Curve
		}
		return gestureMakePoint(d, known, existingUnit, tick, v, shape, curve)
	}

	out := make([]AutomationPoint, 0, len(existing)+len(ticks))
	for _, pt := range existing {
		if pt.Tick < startTick {
			out = append(out, pt)
		}
	}
	for _, t := range ticks {
		pt := makeTrimPoint(t)
		if len(out) > 0 && pt.Tick <= out[len(out)-1].Tick {
			continue
		}
		out = append(out, pt)
	}
	for _, pt := range existing {
		if pt.Tick > endTick {
			out = append(out, pt)
		}
	}
	if len(out) <= 1024 {
		return out
	}
	// Recompress the whole merged lane in control space, keeping the lane's
	// stored unit form via gestureMakePoint.
	norm := newGestureNorm(d, known)
	samples := make([]gesturePoint, len(out))
	for i, pt := range out {
		cv := AutomationPointValue(d, pt)
		samples[i] = gesturePoint{idx: i, tick: pt.Tick, value: cv, norm: norm.normalize(cv)}
	}
	knots := compressGestureSamples(samples, 0.005, 1024)
	compressed := make([]AutomationPoint, 0, len(knots))
	for _, k := range knots {
		compressed = append(compressed, gestureMakePoint(d, known, existingUnit, k.sample.tick, k.sample.value, k.shape, k.curve))
	}
	return compressed
}
