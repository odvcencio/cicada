package project

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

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
