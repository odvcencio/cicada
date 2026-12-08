package project

import (
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const transitionRate = 48000

// renderTransitionScore is renderStdTestScore with a block count. It returns
// the left channel; the std transition voices are mono and centered.
func renderTransitionScore(t *testing.T, source string, blocks int) []float64 {
	t.Helper()
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project std-transitions\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", source)
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v\nsource:\n%s", err, ds, source)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: ds=%+v", ds)
	}
	cfg, err := CompileEngine(p, transitionRate, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	eng, err := engine.New(cfg)
	if err != nil || !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatalf("engine.New/Play: %v", err)
	}
	var bufL, bufR [128]float32
	out := make([]float64, 0, blocks*128)
	for block := 0; block < blocks; block++ {
		eng.Render(bufL[:], bufR[:])
		for i := range bufL {
			l, r := float64(bufL[i]), float64(bufR[i])
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at block=%d frame=%d: (%v, %v)", block, i, l, r)
			}
			out = append(out, l)
		}
	}
	return out
}

// transitionNote renders one held note: `steps` sixteenth steps tied together
// at 120 BPM (16 steps is one bar, 2 seconds), then silence to `seconds`.
func transitionNote(t *testing.T, instrument, params string, steps, bars int, seconds float64) []float64 {
	t.Helper()
	notes := "1"
	for i := 1; i < steps; i++ {
		notes += " -"
	}
	source := fmt.Sprintf("cicada 2\nimport \"std/transitions\"\ntempo 120\nkey c minor\ntrack t transitions.%s { %s }\npattern held {\n  gate = 100%%\n  %s .\n}\nscene main { t = held }\nsong { main*%d }\n", instrument, params, notes, bars)
	return renderTransitionScore(t, source, int(seconds*transitionRate/128))
}

func tRMS(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(x)))
}

func tDB(v float64) float64 { return 20 * math.Log10(math.Max(v, 1e-12)) }

func tPeak(x []float64) (float64, int) {
	peak, at := 0.0, 0
	for i, v := range x {
		if math.Abs(v) > peak {
			peak, at = math.Abs(v), i
		}
	}
	return peak, at
}

func tZero(x []float64) int {
	n := 0
	for i := 1; i < len(x); i++ {
		if (x[i] < 0) != (x[i-1] < 0) {
			n++
		}
	}
	return n
}

func tSeg(x []float64, from, to float64) []float64 {
	return x[int(from*transitionRate):int(to*transitionRate)]
}

// Each shape check returns a description of the measurement and whether it
// holds. The test also runs every check on a sound of the wrong kind, which
// must fail, so a check that cannot fail is caught.
type transitionShape struct {
	name  string
	check func(x []float64) (string, bool)
}

func transitionShapes() []transitionShape {
	quarters := func(x []float64) (first, last []float64) {
		note := tSeg(x, 0, 4)
		return note[:len(note)/4], note[len(note)*3/4:]
	}
	return []transitionShape{
		{"riser", func(x []float64) (string, bool) {
			f, l := quarters(x)
			gain, zf, zl := tDB(tRMS(l))-tDB(tRMS(f)), tZero(f), tZero(l)
			return fmt.Sprintf("last quarter %+.1f dB over first (need >= +12), zero crossings %d -> %d (need last >= 2x first)", gain, zf, zl), gain >= 12 && zl >= 2*zf
		}},
		{"downlifter", func(x []float64) (string, bool) {
			f, l := quarters(x)
			gain, zf, zl := tDB(tRMS(f))-tDB(tRMS(l)), tZero(f), tZero(l)
			return fmt.Sprintf("first quarter %+.1f dB over last (need >= +12), zero crossings %d -> %d (need first >= 2x last)", gain, zf, zl), gain >= 12 && zf >= 2*zl
		}},
		{"impact", func(x []float64) (string, bool) {
			peak, at := tPeak(x)
			ms := float64(at) * 1000 / transitionRate
			under := tDB(tRMS(tSeg(x, 0.975, 1.025))) - tDB(peak)
			return fmt.Sprintf("peak at %.1f ms (need < 20), level at 1 s %.1f dB re peak (need <= -30)", ms, under), ms < 20 && under <= -30
		}},
		{"sub-drop", func(x []float64) (string, bool) {
			note := tSeg(x, 0, 2)
			third := len(note) / 3
			zf, zl := tZero(note[:third]), tZero(note[2*third:3*third])
			ratio := float64(zl) / math.Max(float64(zf), 1)
			return fmt.Sprintf("zero crossings %d -> %d in thirds of the note, last/first %.2f (need < 0.60)", zf, zl, ratio), ratio < 0.6
		}},
		{"swell", func(x []float64) (string, bool) {
			_, at := tPeak(x)
			sec := float64(at) / transitionRate
			return fmt.Sprintf("peak at %.2f s of a 4 s note (need in the second half, 2 to 4 s)", sec), sec >= 2 && sec <= 4
		}},
	}
}

func TestStdTransitionsLoad(t *testing.T) {
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	lib, err := (&Sources{Root: t.TempDir()}).resolveLibrary("std/transitions", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range notation.DeclarationNames(lib.Files) {
		got = append(got, name)
	}
	sort.Strings(got)
	want := []string{"downlifter", "impact", "riser", "sub-drop", "swell"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("std/transitions exports %v, want %v", got, want)
	}
}

func TestStdTransitionShapes(t *testing.T) {
	// Held notes last 4 s (2 bars at 120 BPM) except the impact (one beat)
	// and the sub-drop (one bar). Each render runs 6 s with the default
	// parameters, except length, which matches the held time.
	sounds := map[string][]float64{
		"riser":      transitionNote(t, "riser", "length = 4s", 32, 2, 6),
		"downlifter": transitionNote(t, "downlifter", "length = 4s", 32, 2, 6),
		"impact":     transitionNote(t, "impact", "", 4, 1, 6),
		"sub-drop":   transitionNote(t, "sub-drop", "", 16, 1, 6),
		"swell":      transitionNote(t, "swell", "length = 4s", 32, 2, 6),
	}
	for _, shape := range transitionShapes() {
		x := sounds[shape.name]
		peak, _ := tPeak(x)
		if peak == 0 || peak >= 1 {
			t.Errorf("%s: peak %.4f is silent or reaches 0 dBFS", shape.name, peak)
		}
		desc, ok := shape.check(x)
		t.Logf("%s: peak %.1f dBFS; %s", shape.name, tDB(peak), desc)
		if !ok {
			t.Errorf("%s shape: %s", shape.name, desc)
		}
		// The check must reject a sound of another kind.
		for other, y := range sounds {
			if other == shape.name || !transitionRivals(shape.name, other) {
				continue
			}
			if desc, ok := shape.check(y); ok {
				t.Errorf("%s check also accepts %s (%s); it cannot fail", shape.name, other, desc)
			}
		}
	}
}

// transitionRivals names the sounds each check must reject. Riser and
// downlifter are each other's mirror; the impact and sub-drop checks reject
// the swell; the swell check rejects the downlifter.
func transitionRivals(check, other string) bool {
	switch check {
	case "riser":
		return other == "downlifter" || other == "impact"
	case "downlifter":
		return other == "riser" || other == "swell"
	case "impact":
		return other == "swell" || other == "riser"
	case "sub-drop":
		return other == "swell" || other == "riser"
	case "swell":
		return other == "downlifter" || other == "impact"
	}
	return false
}
