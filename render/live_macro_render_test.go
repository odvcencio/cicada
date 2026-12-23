package render

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func parseExampleScore(t *testing.T, rel string) *notation.Score {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	score, diags := notation.Parse(data)
	if len(diags) > 0 {
		t.Fatalf("parse %s: %+v", rel, diags)
	}
	return score
}

func TestRenderLiveMacroAndUnflaggedByteIdentical(t *testing.T) {
	score := parseExampleScore(t, filepath.Join("examples", "live-intensity.cicada"))

	var baselineA, baselineB bytes.Buffer
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0}, &baselineA); err != nil {
		t.Fatalf("baseline render A: %v", err)
	}
	// Editing a live macro's default does not alter an unflagged render.
	edited := *score
	liveCopy := *score.Live
	liveCopy.Macros = append([]notation.LiveMacro(nil), score.Live.Macros...)
	liveCopy.Macros[0].Value = 1.0
	edited.Live = &liveCopy
	if _, err := WAV(&edited, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0}, &baselineB); err != nil {
		t.Fatalf("baseline render B: %v", err)
	}
	if !bytes.Equal(baselineA.Bytes(), baselineB.Bytes()) {
		t.Fatal("unflagged render changed when live macro default was edited")
	}

	var quiet, full bytes.Buffer
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0, Macros: map[string]float64{"intensity": 0.3}}, &quiet); err != nil {
		t.Fatalf("macro 0.3 render: %v", err)
	}
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0, Macros: map[string]float64{"intensity": 1.0}}, &full); err != nil {
		t.Fatalf("macro 1.0 render: %v", err)
	}
	if bytes.Equal(quiet.Bytes(), full.Bytes()) {
		t.Fatal("renders at intensity=0.3 and intensity=1.0 produced identical bytes")
	}
	if !bytes.Equal(full.Bytes(), baselineA.Bytes()) {
		t.Fatal("intensity=1.0 (all layers enabled) should match full-band baseline render")
	}
}

func TestRenderMacroSoundDefaultAndOverrides(t *testing.T) {
	score := parseExampleScore(t, filepath.Join("examples", "detail", "bloom.cicada"))
	mix := func(block int, overrides map[string]float64) []byte {
		t.Helper()
		var out bytes.Buffer
		if _, err := WAV(score, Options{SampleRate: 48000, Bits: 24, Block: block, Bars: 2, Macros: overrides}, &out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	base := mix(4096, nil)
	if !bytes.Equal(base, mix(128, map[string]float64{"bloom": .35})) {
		t.Fatal("plain export should match the saved sound across block sizes")
	}
	low := mix(128, map[string]float64{"bloom": 0})
	high := mix(128, map[string]float64{"bloom": 1})
	if bytes.Equal(low, high) || bytes.Equal(low, base) || bytes.Equal(high, base) {
		t.Fatal("expected three different sounds")
	}
	score.Live.Macros[0].Value = 0
	if !bytes.Equal(low, mix(128, nil)) {
		t.Fatal("a grouped mapping starting at zero lost its first endpoints")
	}
}

func TestRenderLiveStateHoldsSceneSteady(t *testing.T) {
	score := parseExampleScore(t, filepath.Join("examples", "game-director.cicada"))

	var explore, combat bytes.Buffer
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0, State: "explore"}, &explore); err != nil {
		t.Fatalf("state explore render: %v", err)
	}
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 2, TailSec: 0, State: "combat"}, &combat); err != nil {
		t.Fatalf("state combat render: %v", err)
	}
	if bytes.Equal(explore.Bytes(), combat.Bytes()) {
		t.Fatal("state explore and state combat produced identical bytes")
	}
}

func TestRenderLiveMasterCacheSeparatesMacros(t *testing.T) {
	score := parseExampleScore(t, filepath.Join("examples", "live-intensity.cicada"))
	cache, err := NewMasterCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()

	var quiet, full bytes.Buffer
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 1, TailSec: 0, Macros: map[string]float64{"intensity": 0.3}, MasterCache: cache}, &quiet); err != nil {
		t.Fatal(err)
	}
	if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24, Bars: 1, TailSec: 0, Macros: map[string]float64{"intensity": 1.0}, MasterCache: cache}, &full); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(quiet.Bytes(), full.Bytes()) {
		t.Fatal("master cache replayed quiet macro audio for full macro")
	}
	if cache.Replays() != 0 {
		t.Fatalf("cache replays = %d, want 0 across distinct macro values", cache.Replays())
	}
}

func TestRenderLiveErrorsNameValidControls(t *testing.T) {
	score := parseExampleScore(t, filepath.Join("examples", "game-director.cicada"))
	var out bytes.Buffer
	_, err := WAV(score, Options{Bars: 1, TailSec: 0, Macros: map[string]float64{"bogus": 0.5}}, &out)
	if err == nil || !strings.Contains(err.Error(), "intensity") {
		t.Fatalf("unknown macro err = %v, want valid macro intensity named", err)
	}
	_, err = WAV(score, Options{Bars: 1, TailSec: 0, State: "boss"}, &out)
	if err == nil || !strings.Contains(err.Error(), "combat") || !strings.Contains(err.Error(), "explore") {
		t.Fatalf("unknown state err = %v, want valid states named", err)
	}
}

func TestMacroAutomationExport(t *testing.T) {
	raw := `cicada 2
tempo 120
track bass acid {}
live { macro bright -> bass.cutoff 100Hz..3200Hz curve exp }
automate macro.bright { @1.1.1 0 @1.3.1 1 }
pattern p { a1 . c2 . }
scene main { bass = p }
song { main*2 }`
	score, ds := notation.Parse([]byte(raw))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	mix := func(block int, m map[string]float64) []byte {
		var b bytes.Buffer
		if _, err := WAV(score, Options{Bars: 1, Block: block, Macros: m}, &b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	a := mix(128, nil)
	if !bytes.Equal(a, mix(4096, nil)) {
		t.Fatal("block size changed macro lane")
	}
	pin := map[string]float64{"bright": .5}
	b := mix(128, pin)
	if bytes.Equal(a, b) {
		t.Fatal("macro pin did not override curve")
	}
	score.Automation = nil
	if !bytes.Equal(b, mix(128, pin)) {
		t.Fatal("macro pin left part of curve playing")
	}
}
