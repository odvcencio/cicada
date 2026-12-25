package project

import (
	"fmt"
	"math"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/notation"
)

func TestCompileAutomationMatchesLookupCompiler(t *testing.T) {
	cases := []struct {
		name    string
		project func(*testing.T) *Project
	}{
		{"linear and shaped", func(t *testing.T) *Project {
			return automationLaneProject(t, 4, "automate keys.pan { @1.1.1 0 @2.1.1 0.7 smooth @3.1.1 -0.5 curve 2 @4.1.1 0 step }\n")
		}},
		{"logarithmic", func(t *testing.T) *Project {
			return automationLaneProject(t, 4, "automate keys.cutoff { @1.1.1 400Hz @2.1.1 2400Hz smooth @3.1.1 500Hz curve 1 @4.1.1 800Hz }\n")
		}},
		{"decibel and off", func(t *testing.T) *Project {
			p, ds := sendProject(t, sendScore("automate a.send.reverb { @1.1.1 -60dB @2.1.1 0dB smooth @3.1.1 off @4.1.1 -6dB curve 1 }\n"))
			if hasErrors(ds) {
				t.Fatal(ds)
			}
			return p
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.project(t)
			p.Song = append(p.Song, SongEntry{Scene: "main", Bars: 1})
			p.Automation[0].Recalls = []int64{-1, 0, 1001, 3840, 17000}
			assertAutomationMatchesLookup(t, p)
			// CompileAutomation also accepts direct callers with unordered
			// or repeated ticks. These use the original lookup behavior.
			points := p.Automation[0].Points
			points[1].Tick, points[2].Tick = points[2].Tick, points[1].Tick
			assertAutomationMatchesLookup(t, p)
			points[1].Tick = points[0].Tick
			assertAutomationMatchesLookup(t, p)
			// An invalid point must still name the point and refuse.
			points[1].Value = SceneValue{Unit: "enum", Text: "invalid"}
			assertAutomationMatchesLookup(t, p)
		})
	}
}

func assertAutomationMatchesLookup(t *testing.T, p *Project) {
	t.Helper()
	got, err := CompileAutomation(p)
	want, wantErr := referenceCompileAutomation(p)
	if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() {
		t.Fatalf("errors differ: %v, %v", err, wantErr)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("compiled controls differ: got %d, want %d", len(got), len(want))
	}
}

func BenchmarkCompileAutomationAlbum(b *testing.B) {
	source, err := os.ReadFile("../examples/songs/anywhere-you-are.cicada")
	if err != nil {
		b.Fatal(err)
	}
	score, diagnostics := notation.Parse(source)
	if hasErrors(diagnostics) {
		b.Fatal(diagnostics)
	}
	p, diagnostics := FromScore(score)
	if hasErrors(diagnostics) {
		b.Fatal(diagnostics)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		controls, err := CompileAutomation(p)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(controls)), "controls/op")
	}
}

func automationProject(t *testing.T) *Project {
	t.Helper()
	source, err := os.ReadFile("../examples/continuous-automation.cicada")
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	return p
}

func TestAutomationControlSpaceAndRoundTrip(t *testing.T) {
	p := automationProject(t)
	lane := p.Automation[0]
	value, ok := AutomationValue(p, lane, 7680)
	if !ok || math.Abs(value-math.Sqrt(400*2400)) > .00001 {
		t.Fatalf("log midpoint = %g", value)
	}
	linear := lane
	linear.Points = append([]AutomationPoint(nil), lane.Points...)
	linear.Points[1].Shape = "linear"
	other, _ := AutomationValue(p, linear, 7680)
	if other != value {
		t.Fatal("exponential alias differs")
	}
	controls, err := CompileAutomation(p)
	if err != nil {
		t.Fatal(err)
	}
	// The four-tick grid would give about 7700 controls; the exponential
	// cutoff moves under a resolution step per grid tick, so it is thinned.
	if len(controls) < 3500 || len(controls) > 4500 {
		t.Fatalf("control count %d", len(controls))
	}
	for i := 1; i < len(controls); i++ {
		if controls[i].Tick < controls[i-1].Tick {
			t.Fatal("controls unordered")
		}
	}
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	restored, ds := FromScore(score)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	a, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Format != FormatID2 || len(decoded.Automation) != 2 {
		t.Fatal("automation lost its version-2 wire form")
	}
	decodedSource, err := ToSource(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decodedSource), "automate bass.cutoff") {
		t.Fatal("decoded automation lost source")
	}
	b, err := CanonicalJSON(restored)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatal("automation round trip changed semantics")
	}
}

func TestAutomationDiagnostics(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{"@0.1.1 400Hz", "CICADA-POSITION"},
		{"@1.5.1 400Hz", "CICADA-POSITION"},
		{"@1.1.1 400ms", "CICADA-UNIT"},
		{"@1.1.1 400Hz linear_period", "CICADA-UNSUPPORTED"},
		{"@2.1.1 400Hz @1.1.1 500Hz", "CICADA-POSITION"},
		{"@1.1.1 400Hz @1.1.1 500Hz", "CICADA-POSITION"},
		{"@1.1.1 400Hz curve 9", "CICADA-PARAM"},
	} {
		score, ds := notation.Parse([]byte("track bass acid {} pattern a { 1 } automate bass.cutoff { " + tc.body + " } scene main { bass=a } song { main*4 }"))
		if !hasErrors(ds) {
			_, ds = FromScore(score)
		}
		found := false
		for _, d := range ds {
			found = found || d.Code == tc.code
		}
		if !found {
			t.Errorf("%s: want %s; got %v", tc.body, tc.code, ds)
		}
	}
	p := automationProject(t)
	p.Automation[0].Path = "missing.cutoff"
	if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatal(err)
	}
}

func TestNumericAutomationWithSynchronizedTimeAlternatives(t *testing.T) {
	source := []byte("track bass acid {} pattern a { 1 } fx dub delay { time=200ms } automate dub.time { @1.1.1 200ms @2.1.1 800ms } scene main { bass=a } song { main*2 }")
	score, ds := notation.Parse(source)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	value, ok := AutomationValue(p, p.Automation[0], 1920)
	if !ok || math.Abs(value-400) > 0.00001 {
		t.Fatalf("time midpoint %g", value)
	}
	if _, err := CompileAutomation(p); err != nil {
		t.Fatal(err)
	}
}

func automationLaneProject(t *testing.T, bars int, lanes string) *Project {
	t.Helper()
	source := "cicada 2\ntempo 112\ntrack keys acid {}\npattern a { 1 }\n" + lanes + "scene main { keys = a }\nsong { main*" + strconv.Itoa(bars) + " }\n"
	score, ds := notation.Parse([]byte(source))
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	return p
}

func TestLongSlowAutomationLaneCompiles(t *testing.T) {
	p := automationLaneProject(t, 72, "automate keys.pan { @1.1.1 0 @9.1.1 -0.35 smooth @71.1.1 0 smooth }\n")
	controls, err := CompileAutomation(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(controls) == 0 || len(controls) > 5000 {
		t.Fatalf("slow lane prepared %d controls", len(controls))
	}
	first, last := controls[0], controls[len(controls)-1]
	if first.Tick != 0 || last.Tick != 70*3840 || math.Float32frombits(last.Arg0) != 0 {
		t.Fatalf("endpoints not kept: first tick %d, last tick %d value %g", first.Tick, last.Tick, math.Float32frombits(last.Arg0))
	}
}

// manyLaneProject builds lanes tracks, each with one pan lane of points
// points on beat boundaries that swing by swing around zero, in a song of bars bars.
func manyLaneProject(t *testing.T, lanes, points, bars int, swing float64) *Project {
	t.Helper()
	var src strings.Builder
	src.WriteString("cicada 2\ntempo 120\n")
	for l := 0; l < lanes; l++ {
		src.WriteString("track t" + strconv.Itoa(l) + " acid {}\n")
	}
	src.WriteString("pattern a { 1 }\n")
	for l := 0; l < lanes; l++ {
		src.WriteString("automate t" + strconv.Itoa(l) + ".pan {\n")
		for i := 0; i < points; i++ {
			v := swing
			if i%2 == 1 {
				v = -swing
			}
			src.WriteString("  @" + strconv.Itoa(i/4+1) + "." + strconv.Itoa(i%4+1) + ".1 " + strconv.FormatFloat(v, 'f', -1, 64) + " linear\n")
		}
		src.WriteString("}\n")
	}
	src.WriteString("scene main {")
	for l := 0; l < lanes; l++ {
		src.WriteString(" t" + strconv.Itoa(l) + " = a")
	}
	src.WriteString(" }\nsong {")
	for left := bars; left > 0; left -= 999 {
		src.WriteString(" main*" + strconv.Itoa(min(left, 999)))
	}
	src.WriteString(" }\n")
	score, ds := notation.Parse([]byte(src.String()))
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if hasErrors(ds) {
		t.Fatal(ds)
	}
	return p
}

func TestAutomationLimitStillReportsRealOverflow(t *testing.T) {
	// Three lanes of 1,024 full-swing points over 256 bars prepare about 0.7 million
	// controls each at the four-tick grid; nine lanes pass the 2,097,152 limit.
	p := manyLaneProject(t, 9, 1024, 256, 1)
	if _, err := CompileAutomation(p); err == nil || !strings.Contains(err.Error(), "CICADA-LIMIT: automation exceeds 2097152 prepared controls") {
		t.Fatalf("want CICADA-LIMIT, got %v", err)
	}
}

func TestThirtyTwoDenseLanesCompileAboveSixteenBitCount(t *testing.T) {
	p := manyLaneProject(t, 32, 1024, 300, 0.01)
	controls, err := CompileAutomation(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("controls: %d", len(controls))
	if len(controls) <= 65535 || len(controls) > automationMaxControls {
		t.Fatalf("want between 65536 and %d controls, got %d", automationMaxControls, len(controls))
	}
}

func TestSlowAutomationStaysWithinOneResolutionStep(t *testing.T) {
	for _, lane := range []string{
		"automate keys.pan { @1.1.1 0 @9.1.1 -0.35 smooth @68.1.1 0 smooth }\n",
		"automate keys.cutoff { @1.1.1 400Hz @40.1.1 2400Hz smooth @68.1.1 500Hz curve 1 }\n",
	} {
		p := automationLaneProject(t, 70, lane)
		controls, err := CompileAutomation(p)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := ResolveParameterPath(p, p.Automation[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		d := resolved.Descriptor
		measure := func(v float64) float64 { return v }
		step := (d.Max - d.Min) / 4096
		if d.Curve == "log" {
			measure = math.Log
			step = (math.Log(d.Max) - math.Log(d.Min)) / 4096
		}
		held, next := 0.0, 0
		end := p.Automation[0].Points[len(p.Automation[0].Points)-1].Tick
		for tick := int64(0); tick <= end; tick += 4 {
			for next < len(controls) && controls[next].Tick <= tick {
				held = float64(math.Float32frombits(controls[next].Arg0))
				next++
			}
			exact, _ := AutomationValue(p, p.Automation[0], tick)
			if diff := math.Abs(measure(held) - measure(exact)); diff > step*1.01 {
				t.Fatalf("%s tick %d: held %g exact %g differ by %g > step %g", d.Path, tick, held, exact, diff, step)
			}
		}
	}
}

// A lane on master.level in a score with no master block says what to add.
func TestAutomationOnMasterLevelWithoutMasterBlockNamesTheBlock(t *testing.T) {
	const lane = "automate master.level { @1.1.1 0dB @2.1.1 -12dB }\n"
	for _, tc := range []struct{ name, master, want string }{
		{"no master block", "", "add master { level = 0dB }"},
		{"with a master block", "master { level = 0dB }\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, ds := notation.Parse([]byte("track bass acid {}\npattern a { 1 }\nscene main { bass=a }\n" + tc.master + lane + "song { main*2 }\n"))
			if !hasErrors(ds) {
				_, ds = FromScore(score)
			}
			var messages []string
			for _, d := range ds {
				if d.Severity == "error" {
					messages = append(messages, d.Message)
				}
			}
			got := strings.Join(messages, "\n")
			if tc.want == "" {
				if got != "" {
					t.Fatalf("a score with a master block was refused: %s", got)
				}
				return
			}
			if !strings.Contains(got, "master.level needs a master block") || !strings.Contains(got, tc.want) {
				t.Fatalf("diagnostics do not name the master block: %q", got)
			}
		})
	}
}

// referenceCompileAutomation retains the lookup-per-sample implementation.
func referenceCompileAutomation(p *Project) ([]cmd.Command, error) {
	var controls []cmd.Command
	for _, lane := range p.Automation {
		resolved, err := ResolveParameterPath(p, lane.Path)
		if err != nil {
			return nil, err
		}
		// A lane that never passed validation must not panic compilation on a
		// malformed point variant (or an empty lane): name the lane and point.
		if len(lane.Points) == 0 {
			return nil, fmt.Errorf("CICADA-LIMIT: automation %s needs 1..1024 points", lane.Path)
		}
		for i, point := range lane.Points {
			if err := validateAutomationPointValue(resolved.Descriptor, point.Value); err != nil {
				return nil, fmt.Errorf("CICADA-UNIT: %s point %d: %w", lane.Path, i+1, err)
			}
			if paramdefs.IsTrackSend(resolved.Descriptor) {
				if unit := sendLaneUnit(point.Value.projectValue()); unit != sendLaneUnit(lane.Points[0].Value.projectValue()) {
					return nil, fmt.Errorf("CICADA-UNIT: automation %s mixes units: point 1 is %s and point %d is %s; write every point of a send lane in dB (off for silence) or every point as a linear gain from 0 to 1", lane.Path, sendLaneUnit(lane.Points[0].Value.projectValue()), i+1, unit)
				}
			}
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
		emit := func(tick int64) error {
			value, _ := automationValue(lane, tick, space)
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
			controls = append(controls, cmd.Command{Op: cmd.OpSetParam, Track: resolved.Track, Index: uint16(resolved.ID), Arg0: bits, Tick: tick})
			if len(controls) > automationMaxControls {
				return fmt.Errorf("CICADA-LIMIT: automation exceeds %d prepared controls", automationMaxControls)
			}
			last, lastMeasure, lastTick = bits, measure(float64(compiled)), tick
			return nil
		}
		if err := emit(lane.Points[0].Tick); err != nil {
			return nil, err
		}
		for i := 1; i < len(lane.Points); i++ {
			a, b := lane.Points[i-1], lane.Points[i]
			if b.Shape == "step" || sameAutomationValue(a.Value, b.Value) {
				if err := emit(b.Tick); err != nil {
					return nil, err
				}
				continue
			}
			for tick := a.Tick + automationGridTicks; tick < b.Tick; tick += automationGridTicks {
				value, _ := automationValue(lane, tick, space)
				if math.Abs(measure(value)-lastMeasure) < step && tick-lastTick < automationMaxGapTicks {
					continue
				}
				if err := emit(tick); err != nil {
					return nil, err
				}
			}
			if err := emit(b.Tick); err != nil {
				return nil, err
			}
		}

		// Reapply held values after every authored scene switch, including
		// sparse step lanes and points that end before the song does.
		var boundary, bar int64
		for i, entry := range p.Song {
			if i > 0 && boundary >= lane.Points[0].Tick {
				last = math.Float32bits(float32(math.NaN()))
				if err := emit(boundary); err != nil {
					return nil, err
				}
			}
			bar += int64(entry.Bars)
			boundary = p.MeterMap().BarStart(bar)
		}
		for _, tick := range lane.Recalls {
			last = math.Float32bits(float32(math.NaN()))
			if err := emit(tick); err != nil {
				return nil, err
			}
		}

	}
	sort.SliceStable(controls, func(i, j int) bool { return controls[i].Tick < controls[j].Tick })
	return controls, nil
}
