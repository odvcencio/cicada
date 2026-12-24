//go:build wasm_integration && keys

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"m31labs.dev/cicada/host/keyboard"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestAudioWASMKeysScoreParity(t *testing.T) {
	wasm, err := os.ReadFile(wasmModulePath())
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[int][]byte{44100: nil, 48000: nil}
	for _, patch := range keyboard.Names {
		t.Run(patch, func(t *testing.T) {
			source := fmt.Sprintf("cicada 2\ntempo 240\ntrack keys %s { voices=4 }\npattern p notes { [c4 e4 g4 b4] . c5 . }\nscene dry { keys=p }\nscene pedal { keys=p keys.sustain=1 }\nsong { dry pedal }\n", patch)
			s, ds := notation.Parse([]byte(source))
			for _, d := range ds {
				if d.Severity == "error" {
					t.Fatalf("parse: %v", ds)
				}
			}
			p, ds := project.FromScore(s)
			if p == nil {
				t.Fatalf("project: %v", ds)
			}
			result := compareWASMProject(t, "keys-"+patch, p, 2, true, wasm)
			for rate, hash := range result {
				hashes[rate] = append(hashes[rate], hash[:]...)
			}
		})
	}
	// 2026-11-09: re-pinned (the string_machine patch changed) because the strings
	// voice now reads band-limited tables instead of a 2-point polyBLEP. Native
	// and WebAssembly output still match for every patch.
	expected := map[int]string{
		44100: "d5d61045626cc333c8017283a23bc1b7569d22282cc79702668b50b9dbb28ed2",
		48000: "7e310f9c8f7e0be65a4ee38fa0d8139f3200210d337ee1f9f29322c2bc0927d0",
	}
	for _, rate := range []int{44100, 48000} {
		golden := sha256.Sum256(hashes[rate])
		if fmt.Sprintf("%x", golden) != expected[rate] {
			t.Fatalf("keys score golden at %d changed: %x", rate, golden)
		}
		t.Logf("keys_score_golden rate=%d sha256=%x patches=%d", rate, golden, len(keyboard.Names))
	}
}

// The original keys digest above protects every default patch. Exercise both
// sides of the optional strike curve without changing those reference scores.
func TestAudioWASMKeysVelocityResponse(t *testing.T) {
	wasm, err := os.ReadFile(wasmModulePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, patch := range []string{"tine_ep", "reed_ep"} {
		t.Run(patch, func(t *testing.T) {
			source := fmt.Sprintf(`cicada 2
tempo 180
track keys %s { voices = 4 velocity_response = 1 }
pattern p notes {
  d4 . d4 . [d4 f4 a4] - . .
  velocity: 25 . 120 . 100 . . .
}
scene main { keys = p }
song { main }
`, patch)
			score, diagnostics := notation.Parse([]byte(source))
			for _, d := range diagnostics {
				if d.Severity == "error" {
					t.Fatal(d)
				}
			}
			p, diagnostics := project.FromScore(score)
			if p == nil {
				t.Fatalf("compile %s: %v", patch, diagnostics)
			}
			compareWASMProject(t, "keys-response-"+patch, p, 1, true, wasm)
		})
	}
}
