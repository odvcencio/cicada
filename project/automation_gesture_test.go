package project

import (
	"math"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
)

func gestureTestProject(t *testing.T) (*Project, string, paramdefs.Descriptor) {
	t.Helper()
	p := automationProject(t)
	path := p.Automation[0].Path
	resolved, err := ResolveParameterPath(p, path)
	if err != nil {
		t.Fatal(err)
	}
	return p, path, resolved.Descriptor
}

func gestureValueAt(d paramdefs.Descriptor, norm float64) float64 {
	if d.Curve == "log" {
		return math.Exp(math.Log(d.Min) + (math.Log(d.Max)-math.Log(d.Min))*norm)
	}
	return d.Min + (d.Max-d.Min)*norm
}

func TestCompressAutomationGestureLinear(t *testing.T) {
	p, path, d := gestureTestProject(t)
	var samples []AutomationSample
	for i := 0; i <= 16; i++ {
		samples = append(samples, AutomationSample{Tick: int64(i * 240), Value: gestureValueAt(d, float64(i)/16)})
	}
	out := CompressAutomationGesture(p, path, samples, 0.005, 0)
	if len(out) != 2 {
		t.Fatalf("linear gesture = %d points, want 2: %+v", len(out), out)
	}
	if out[0].Tick != 0 || out[1].Tick != 3840 {
		t.Fatalf("ticks = %d..%d", out[0].Tick, out[1].Tick)
	}
	for _, pt := range out {
		if pt.Tick%240 != 0 {
			t.Fatalf("unsnapped tick %d", pt.Tick)
		}
		if pt.Shape != "linear" {
			t.Fatalf("shape = %q, want linear", pt.Shape)
		}
	}
}

func TestCompressAutomationGestureSmoothCollapses(t *testing.T) {
	p, path, d := gestureTestProject(t)
	var samples []AutomationSample
	for i := 0; i <= 32; i++ {
		u := float64(i) / 32
		s := u * u * (3 - 2*u)
		samples = append(samples, AutomationSample{Tick: int64(i * 240), Value: gestureValueAt(d, s)})
	}
	out := CompressAutomationGesture(p, path, samples, 0.005, 1024)
	found := false
	for _, pt := range out {
		if pt.Shape == "smooth" {
			found = true
		}
	}
	if !found {
		t.Fatalf("smooth gesture did not collapse to a smooth segment: %+v", out)
	}
	if len(out) >= len(samples) {
		t.Fatalf("no compression: %d points", len(out))
	}
}

func TestCompressAutomationGestureCurveCollapses(t *testing.T) {
	p, path, d := gestureTestProject(t)
	var samples []AutomationSample
	for i := 0; i <= 32; i++ {
		u := float64(i) / 32
		s := math.Pow(u, 4) // curve tension 2: Exp2(2) = 4
		samples = append(samples, AutomationSample{Tick: int64(i * 240), Value: gestureValueAt(d, s)})
	}
	out := CompressAutomationGesture(p, path, samples, 0.002, 1024)
	found := false
	for _, pt := range out {
		if pt.Shape == "curve" && pt.Curve != 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("curve gesture did not collapse to a curve segment: %+v", out)
	}
}

func TestCompressAutomationGestureClampsSnapsAndCaps(t *testing.T) {
	p, path, d := gestureTestProject(t)
	samples := []AutomationSample{
		{Tick: -100, Value: math.Inf(1)},
		{Tick: 50, Value: d.Min},
		{Tick: 119, Value: d.Max},
		{Tick: 960, Value: gestureValueAt(d, 0.5)},
		{Tick: 3840, Value: d.Min},
	}
	out := CompressAutomationGesture(p, path, samples, 0, 2)
	if len(out) == 0 || len(out) > 2 {
		t.Fatalf("capped points = %+v", out)
	}
	seen := map[int64]bool{}
	for _, pt := range out {
		if pt.Tick%240 != 0 || seen[pt.Tick] {
			t.Fatalf("bad tick %d", pt.Tick)
		}
		seen[pt.Tick] = true
		if pt.Value.Number == nil || *pt.Value.Number < d.Min || *pt.Value.Number > d.Max {
			t.Fatalf("unclamped point %+v", pt)
		}
	}
	// The two samples snapping to tick 0 keep the latest value (d.Max).
	if out[0].Tick == 0 && *out[0].Value.Number != d.Max {
		t.Fatalf("latest snapped sample not kept: %+v", out[0])
	}
	if got := CompressAutomationGesture(nil, path, samples, 0, 0); len(got) != 0 {
		t.Fatalf("nil project = %+v", got)
	}
	if got := CompressAutomationGesture(p, "no.such.path", samples, 0, 0); len(got) != 0 {
		t.Fatalf("bad path = %+v", got)
	}
}

func TestMergeAutomationWindowWrite(t *testing.T) {
	p, path, _ := gestureTestProject(t)
	existing := []AutomationPoint{
		automationPointAt(0, 100, "hz", "linear", 0),
		automationPointAt(960, 200, "hz", "linear", 0),
		automationPointAt(1920, 300, "hz", "linear", 0),
		automationPointAt(3840, 400, "hz", "linear", 0),
	}
	gesture := []AutomationPoint{
		automationPointAt(1920, 250, "hz", "linear", 0),
		automationPointAt(960, 150, "hz", "linear", 0),
	}
	out := MergeAutomationWindow(p, path, existing, "write", 960, 1920, gesture)
	wantTicks := []int64{0, 960, 1920, 3840}
	wantVals := []float64{100, 150, 250, 400}
	if len(out) != len(wantTicks) {
		t.Fatalf("write = %+v", out)
	}
	for i := range out {
		if out[i].Tick != wantTicks[i] || *out[i].Value.Number != wantVals[i] {
			t.Fatalf("point %d = %+v", i, out[i])
		}
	}
}

func TestMergeAutomationWindowTouchReturns(t *testing.T) {
	p, path, _ := gestureTestProject(t)
	existing := []AutomationPoint{
		automationPointAt(0, 100, "hz", "linear", 0),
		automationPointAt(3840, 400, "hz", "linear", 0),
	}
	gesture := []AutomationPoint{automationPointAt(960, 150, "hz", "linear", 0)}
	out := MergeAutomationWindow(p, path, existing, "touch", 960, 1920, gesture)
	var ret *AutomationPoint
	for i := range out {
		if out[i].Tick == 2160 {
			ret = &out[i]
		}
	}
	if ret == nil {
		t.Fatalf("touch produced no return point: %+v", out)
	}
	if ret.Shape != "linear" {
		t.Fatalf("return shape = %q", ret.Shape)
	}
	// The lane is logarithmic, so the return sits on the log ramp between
	// 100 at tick 0 and 400 at tick 3840.
	want := 100 * math.Pow(4, 2160.0/3840.0)
	if math.Abs(*ret.Value.Number-want) > 0.01 {
		t.Fatalf("return value = %v, want %v", *ret.Value.Number, want)
	}
}

func TestMergeAutomationWindowTrim(t *testing.T) {
	p, path, _ := gestureTestProject(t)
	existing := []AutomationPoint{
		automationPointAt(0, 100, "hz", "linear", 0),
		automationPointAt(1920, 200, "hz", "linear", 0),
	}
	gesture := []AutomationPoint{
		automationPointAt(0, 10, "hz", "linear", 0),
		automationPointAt(1920, -10, "hz", "linear", 0),
	}
	// The delta at tick 0 would take the value to 110; at 1920 to 190. The
	// lane's curve is log, so AutomationValue interpolates in log space and
	// the trim adds the delta in value space, as documented.
	out := MergeAutomationWindow(p, path, existing, "trim", 0, 1920, gesture)
	if len(out) != 2 {
		t.Fatalf("trim = %+v", out)
	}
	if math.Abs(*out[0].Value.Number-110) > 0.001 {
		t.Fatalf("trim first = %v, want 110", *out[0].Value.Number)
	}
	if math.Abs(*out[1].Value.Number-190) > 0.001 {
		t.Fatalf("trim last = %v, want 190", *out[1].Value.Number)
	}
}

func TestMergeAutomationWindowBadModeDefaultsWrite(t *testing.T) {
	p, path, _ := gestureTestProject(t)
	existing := []AutomationPoint{automationPointAt(0, 100, "hz", "linear", 0)}
	out := MergeAutomationWindow(p, path, existing, "bogus", 0, 960, nil)
	if len(out) != 0 {
		t.Fatalf("write with empty gesture over [0,960] kept %+v", out)
	}
}
