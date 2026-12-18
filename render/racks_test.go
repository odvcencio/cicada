package render

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Exercise each preset in its intended routing, including both sends and the
// ordered master chain. Compare the imported score with the same inline FX.
func TestRacksRenderLikeInlineEffects(t *testing.T) {
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	const source = `cicada 2
import "std/racks"
tempo 120
key a minor
seed 7
track lead acid { insert = racks.vocal-highpass -> racks.vocal-compressor -> racks.vocal-deesser send racks.dotted-echo = -12dB send racks.bright-plate = -15dB }
track keys piano { insert = racks.keys-warmth -> racks.keys-chorus }
track kit drums { insert = racks.drums-eq -> racks.drums-compressor }
track bass acid { insert = racks.bass-highpass -> racks.bass-focus -> racks.bass-compressor }
pattern notes notes { a3 . c4 . e4 . a3 . }
pattern low notes { a2 . a2 . c3 . e2 . }
pattern beat drums { bd: x...x... sd: ....x... ch: x.x.x.x. }
scene main { lead = notes keys = notes kit = beat bass = low }
song { main }
master { insert = racks.master-glue -> racks.master-width -> racks.master-clip -> racks.master-limiter }
`
	root := t.TempDir()
	path := filepath.Join(root, "main.cicada")
	for name, data := range map[string]string{
		"cicada.mod":  "project racks-test\ncicada 2\nentry \"main.cicada\"\n",
		"main.cicada": source,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	pins, _, err := sources.UpdateLibraries("")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cicada.sum"), pins, 0o644); err != nil {
		t.Fatal(err)
	}
	imported, ds, err := project.LoadScore(path, nil)
	if err != nil || imported == nil || len(ds) != 0 {
		t.Fatalf("load imported racks: %v %+v", err, ds)
	}
	p, ds := project.FromScore(imported)
	if p == nil || len(ds) != 0 || len(p.Effects) != 16 {
		t.Fatalf("compile imported racks: %+v, project %+v", ds, p)
	}
	definitions, err := os.ReadFile(filepath.Join("..", "project", "std", "racks", "racks.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	inlineSource := strings.Replace(source, `import "std/racks"`, string(definitions), 1)
	inlineSource = strings.ReplaceAll(inlineSource, "racks.", "")
	inline, ds := notation.ParseEdition([]byte(inlineSource), 2)
	if inline == nil || len(ds) != 0 {
		t.Fatalf("parse inline racks: %+v", ds)
	}
	for _, rate := range []int{44100, 48000} {
		t.Run(map[int]string{44100: "44100", 48000: "48000"}[rate], func(t *testing.T) {
			var a, b bytes.Buffer
			opts := Options{SampleRate: rate, Bits: 32, Bars: 1}
			report, err := WAV(imported, opts, &a)
			if err != nil || report.Peak <= 0 || math.IsNaN(float64(report.Peak)) {
				t.Fatalf("render imported racks: peak %v, error %v", report.Peak, err)
			}
			if _, err := WAV(inline, opts, &b); err != nil {
				t.Fatalf("render inline racks: %v", err)
			}
			if !bytes.Equal(a.Bytes(), b.Bytes()) {
				t.Fatal("imported and inline racks produced different WAV bytes")
			}
		})
	}
}
