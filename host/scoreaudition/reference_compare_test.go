package scoreaudition

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

func TestAnalyzeAgainstReferenceWAV(t *testing.T) {
	dir := t.TempDir()
	scoreSrc := []byte(`cicada 2
title "Ref Compare"
tempo 120
key a minor
track drums drums { level = -4dB }
track bass acid { octave = 2 cutoff = 800Hz level = -4dB }
track keys piano { octave = 4 level = -6dB }
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.x.
}
pattern bassline { 1 . . 1 5, . 1 . 1 . . 1 6, . 5, . }
pattern chords { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene main { drums = beat bass = bassline keys = chords }
song { main*2 }
`)
	score, diags := notation.Parse(scoreSrc)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("unexpected diagnostic: %+v", d)
		}
	}

	// Render the score itself to a 24-bit PCM WAV as a self-reference.
	selfWAV := filepath.Join(dir, "self24.wav")
	f, err := os.Create(selfWAV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := render.WAV(score, render.Options{SampleRate: 48000, Bits: 24, Bars: 2, TailSec: 0}, f); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	selfAnalysis, err := Analyze(score, Options{Against: selfWAV, Peaks: 2, NoBands: true})
	if err != nil {
		t.Fatalf("Analyze against self WAV failed: %v", err)
	}
	ref := selfAnalysis.Report.Reference
	if ref == nil {
		t.Fatal("expected Report.Reference to be populated")
	}
	if ref.SampleRate != 48000 || len(ref.Bands) != numBands {
		t.Fatalf("unexpected reference metadata: rate=%d bands=%d", ref.SampleRate, len(ref.Bands))
	}
	if ref.IntegratedLUFS.Delta == nil || math.Abs(*ref.IntegratedLUFS.Delta) > 0.2 {
		t.Fatalf("expected ~0 LUFS delta against self, got %+v", ref.IntegratedLUFS)
	}
	for _, b := range ref.Bands {
		if math.Abs(b.TiltDeltaDB) > 0.3 {
			t.Fatalf("expected ~0 tilt delta for band %s, got %.2f dB", b.Band, b.TiltDeltaDB)
		}
	}

	// Compare against a quieter, bass-attenuated 16-bit WAV rendered with a different mix.
	brightQuietScore, _ := notation.Parse([]byte(`cicada 2
title "Ref Compare Bright"
tempo 120
key a minor
track drums drums { level = -14dB }
track bass acid { octave = 2 cutoff = 3200Hz level = -14dB }
track keys piano { octave = 5 level = -4dB }
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.x.
}
pattern bassline { 1 . . 1 5, . 1 . 1 . . 1 6, . 5, . }
pattern chords { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene main { drums = beat bass = bassline keys = chords }
song { main*2 }
`))
	otherWAV := filepath.Join(dir, "other16.wav")
	f2, err := os.Create(otherWAV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := render.WAV(brightQuietScore, render.Options{SampleRate: 44100, Bits: 16, Bars: 2, TailSec: 0}, f2); err != nil {
		_ = f2.Close()
		t.Fatal(err)
	}
	if err := f2.Close(); err != nil {
		t.Fatal(err)
	}

	diffAnalysis, err := Analyze(score, Options{Against: otherWAV, Peaks: 2, NoBands: true})
	if err != nil {
		t.Fatalf("Analyze against 44.1kHz 16-bit WAV failed: %v", err)
	}
	if len(diffAnalysis.Report.Reference.Notes) == 0 {
		t.Fatal("expected reference comparison notes")
	}

	var txt strings.Builder
	diffAnalysis.Report.WriteText(&txt)
	if !strings.Contains(txt.String(), "reference comparison (other16.wav") {
		t.Fatalf("expected text report to include reference comparison section, got:\n%s", txt.String())
	}

	// Non-existent file returns *ReferenceError.
	if _, err := Analyze(score, Options{Against: filepath.Join(dir, "missing.wav"), NoBands: true}); err == nil {
		t.Fatal("expected error for missing reference WAV")
	}
}
