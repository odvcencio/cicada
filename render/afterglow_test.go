package render

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/project"
)

// The test loads the embedded library just as a score does. A held chord makes
// per-note expression available on polyphonic instruments.
func TestAfterglowInstruments(t *testing.T) {
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	writeScore := func(source string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}
	score := func(name, note, controls, velocity, pressure, timbre string) string {
		return fmt.Sprintf(`cicada 2
import "std/afterglow"
tempo 240
key c minor
seed 51
track lead afterglow.%s { %s }
pattern line {
  step = 1/4
  %s - - .
  velocity: %s . . .
  pressure: %s . . .
  timbre: %s . . .
}
scene main { lead = line }
song { main }
`, name, controls, note, velocity, pressure, timbre)
	}
	writeScore(score("ember", "[c4 e4]", "", "120", "0.15", "0.15"))
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum, _, err := sources.UpdateLibraries("")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cicada.sum"), sum, 0644); err != nil {
		t.Fatal(err)
	}
	renderScore := func(source string, block int) ([]byte, []float32) {
		t.Helper()
		writeScore(source)
		s, ds, err := project.LoadScore(path, nil)
		if err != nil || len(ds) != 0 {
			t.Fatalf("load: %v %+v", err, ds)
		}
		var audio bytes.Buffer
		if _, err := WAV(s, Options{SampleRate: 48000, Bits: 32, Block: block}, &audio); err != nil {
			t.Fatal(err)
		}
		return audio.Bytes(), wavFloats(t, audio.Bytes())
	}
	for _, name := range []string{"ember", "current", "flash", "vapor", "wire"} {
		t.Run(name, func(t *testing.T) {
			note := "[c4 e4]"
			single := "c4"
			if name == "current" {
				note, single = "c2", "c2"
			} else if name == "flash" {
				note = "c4"
			}
			// A single note at full velocity should leave headroom for a mix.
			// Poly voices without chords do not accept expression rows.
			plain := fmt.Sprintf(`cicada 2
import "std/afterglow"
tempo 240
key c minor
track lead afterglow.%s {}
pattern line { step = 1/4 %s - - .
  velocity: 127 . . .
}
scene main { lead = line }
song { main }
`, name, single)
			_, samples := renderScore(plain, 128)
			var peak float64
			for _, v := range samples {
				peak = max(peak, math.Abs(float64(v)))
			}
			if !(peak > 0.07 && peak < 0.25) {
				t.Fatalf("single-note peak %g is outside the expected range", peak)
			}
			base := score(name, note, "", "120", "0.15", "0.15")
			first, pcm := renderScore(base, 128)
			second, _ := renderScore(base, 1024)
			if !bytes.Equal(first, second) {
				t.Fatal("render changed with block size")
			}
			variants := map[string]string{
				"velocity": score(name, note, "", "60", "0.15", "0.15"),
				"pressure": score(name, note, "", "120", "0.9", "0.15"),
				"timbre":   score(name, note, "", "120", "0.15", "0.9"),
				"colour":   score(name, note, "colour = 0.95", "120", "0.15", "0.15"),
				"motion":   score(name, note, "motion = 1", "120", "0.15", "0.15"),
				"attack":   score(name, note, "attack = 65ms", "120", "0.15", "0.15"),
				"release":  score(name, note, "release = 15ms", "120", "0.15", "0.15"),
			}
			for control, source := range variants {
				_, changed := renderScore(source, 128)
				var signal, difference float64
				for i, v := range pcm {
					signal += float64(v) * float64(v)
					d := float64(v - changed[i])
					difference += d * d
				}
				if !(signal > 0 && difference > signal*0.0001) {
					t.Fatalf("%s did not audibly change the render: signal %g, difference %g", control, signal, difference)
				}
			}
			t.Logf("single-note peak %.3f", peak)
		})
	}
}
