package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const compRangeTail = `
track kick drums {}
track bass acid {}
pattern p { c3 . }
pattern d drums { bd: x... }
scene main { bass = p kick = d }
song { main }
`

// refusesInBothLayers checks that the desktop check accepts the score, that
// the browser profile lists wantMessage, and that the image encoder refuses the
// same score with wantEncoder, which imageFeatureKind maps to wantKind.
func refusesInBothLayers(t *testing.T, source, wantMessage, wantEncoder, wantKind string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{path}, &out, &stderr); err != nil {
		t.Fatalf("desktop check refused the score: %v\n%s", err, stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
		t.Fatal("--profile browser accepted the score")
	}
	got := stderr.String() + out.String()
	for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: " + wantMessage} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	score, _ := notation.Parse([]byte(source))
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatal(diagnostics)
	}
	cfg, err := project.CompilePortableEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	_, err = kernelimage.Encode(cfg)
	if err == nil || !strings.Contains(err.Error(), wantEncoder) || imageFeatureKind(err.Error()) != wantKind {
		t.Fatalf("encoder error %v, want %q of kind %q", err, wantEncoder, wantKind)
	}
}

const compRangeEncoderText = "compressor settings outside the portable range (threshold -40 dB, ratio 20, attack 0.1 ms) are not supported in portable browser images"

// A compressor outside the old range plays natively and is refused for the
// browser, by the check and by the encoder, on a track and on bus music.
func TestBrowserProfileRefusesCompRange(t *testing.T) {
	for _, tc := range []struct{ name, source, message string }{
		{"track threshold", "cicada 2\nfx duck comp { threshold = -45dB ratio = 12 attack = 3ms release = 16ms }\ntrack pad acid { insert = duck }" + compRangeTail, "effect duck sets threshold -45 dB; portable images take -40 dB to 0 dB"},
		{"track ratio", "cicada 2\nfx duck comp { ratio = 100 }\ntrack pad acid { insert = duck }" + compRangeTail, "effect duck sets ratio 100; portable images take 1 to 20"},
		{"track attack", "cicada 2\nfx duck comp { attack = 0.05ms }\ntrack pad acid { insert = duck }" + compRangeTail, "effect duck sets attack 0.05 ms; portable images take 0.1 ms to 100 ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refusesInBothLayers(t, tc.source, tc.message, compRangeEncoderText, featureCompRange)
		})
	}
}

// A keyed compressor on a track is refused twice by the image encoder (a track
// external sidechain first, then the key filter), so this test reads the check
// layer and the encoder's own text; host/kernelimage tests the encoder.
func TestBrowserProfileRefusesCompKey(t *testing.T) {
	for _, setting := range []string{"key_highpass = 200Hz", "key_lowpass = 5kHz"} {
		source := "cicada 2\nfx duck comp { sidechain = kick " + setting + " }\ntrack pad acid { insert = duck }" + compRangeTail
		path := filepath.Join(t.TempDir(), "main.cicada")
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		if err := checkCommand([]string{path}, &out, &stderr); err != nil {
			t.Fatalf("%s: desktop check refused the score: %v\n%s", setting, err, stderr.String())
		}
		out.Reset()
		stderr.Reset()
		if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
			t.Fatalf("%s: --profile browser accepted a key filter", setting)
		}
		got := stderr.String() + out.String()
		for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: effect duck filters its key, which portable images do not have"} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s: missing %q in:\n%s", setting, want, got)
			}
		}
	}
	if kind := imageFeatureKind("compressor key filter is not supported in portable browser images"); kind != featureCompKey {
		t.Errorf("the encoder's key filter text maps to %q", kind)
	}
}

// A compressor inside the old range, with no key filter, stays in the browser
// profile and encodes as before.
func TestBrowserProfileAcceptsCompInsideTheOldRange(t *testing.T) {
	source := "cicada 2\nfx duck comp { threshold = -40dB ratio = 20 attack = 0.1ms release = 16ms }\nfx glue comp { threshold = -24dB }\ntrack pad acid { insert = duck }\nbus music { insert = glue }" + compRangeTail
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("browser profile refused a compressor inside the old range: %v\n%s%s", err, out.String(), stderr.String())
	}
	score, _ := notation.Parse([]byte(source))
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatal(diagnostics)
	}
	cfg, err := project.CompilePortableEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kernelimage.Encode(cfg); err != nil {
		t.Fatalf("encoder refused a compressor inside the old range: %v", err)
	}
}
