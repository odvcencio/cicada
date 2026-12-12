package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func clipSettingsDir(t *testing.T, clip, place string) string {
	t.Helper()
	dir := t.TempDir()
	wav := testwav.Bytes(48000, 2, 16, 4800, 1)
	if err := os.WriteFile(filepath.Join(dir, "a.wav"), wav, 0o600); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`cicada 2
tempo 120
asset a "a.wav" { sha256 = "%x" format = wav frames = 4800 rate = 48000Hz channels = 2 }
clip c a { %s }
track vox audio {}
arrange {
 place one vox c { at = 0ticks length = 480ticks %s }
 marker end { at = 960ticks }
}
`, sha256.Sum256(wav), clip, place)
	if err := os.WriteFile(filepath.Join(dir, "main.cicada"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBrowserProfileRefusesAClipFadeShape(t *testing.T) {
	for _, tc := range []struct{ name, clip, shape string }{
		{"fade-in", "start = 0frames end = 4800frames fade_in = 100frames fade_in_shape = power", "power fade-in"},
		{"fade-out", "start = 0frames end = 4800frames fade_out = 100frames fade_out_shape = smooth", "smooth fade-out"},
		{"both", "start = 0frames end = 4800frames fade_in = 100frames fade_out = 100frames fade_in_shape = power fade_out_shape = power", "power fade-in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := clipSettingsDir(t, tc.clip, "")
			path := filepath.Join(dir, "main.cicada")
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the fade shape: %v\n%s%s", err, stderr.String(), out.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a fade shape")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: clip c uses a " + tc.shape + ", which portable images do not have"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
			if tc.name == "both" && !strings.Contains(got, "power fade-out, which") {
				t.Fatalf("the two fades need two distinct lines:\n%s", got)
			}
		})
	}
}

// The image encoder is the second layer: it refuses a clip table entry that has a shape.
func TestImageEncoderRefusesAClipFadeShape(t *testing.T) {
	dir := clipSettingsDir(t, "start = 0frames end = 4800frames fade_in = 100frames fade_in_shape = smooth", "")
	source, err := os.ReadFile(filepath.Join(dir, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	p, more := project.FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	_, err = kernelimage.Encode(cfg)
	if err == nil || !strings.Contains(err.Error(), "portable images play linear clip fades only") || imageFeatureKind(err.Error()) != featureClipFadeShape {
		t.Fatalf("encoder error %v, kind %q", err, imageFeatureKind(fmt.Sprint(err)))
	}
}

// Placement gain, placement offset and reverse compile to ordinary clips and
// assets, so the browser profile accepts them and the image encodes.
func TestBrowserProfileAcceptsPlacementSettingsAndReverse(t *testing.T) {
	dir := clipSettingsDir(t, "start = 0frames end = 4800frames fade_in = 100frames reverse = on", "gain = -3dB offset = 480frames")
	path := filepath.Join(dir, "main.cicada")
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("--profile browser refused gain, offset and reverse: %v\n%s%s", err, stderr.String(), out.String())
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	score, _ := notation.Parse(source)
	p, _ := project.FromScore(score)
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Clips) != 2 || len(cfg.Assets) != 2 {
		t.Fatalf("want the declared clip and one derived clip over the original and reversed assets, got %d clips and %d assets", len(cfg.Clips), len(cfg.Assets))
	}
	if _, err := kernelimage.Encode(cfg); err != nil {
		t.Fatal(err)
	}
}
