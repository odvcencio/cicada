package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
)

func TestRenderJSONLiveMacroAndState(t *testing.T) {
	dir := t.TempDir()
	quietWAV := filepath.Join(dir, "quiet.wav")
	fullWAV := filepath.Join(dir, "full.wav")
	liveScore := filepath.Join("..", "..", "examples", "live-intensity.cicada")

	var stdout bytes.Buffer
	var errBuf bytes.Buffer
	if code := renderJSONMain("render", []string{liveScore, "-o", quietWAV, "--bars", "2", "--tail", "0s", "--macro", "intensity=0.3", "--json"}, &stdout, &errBuf); code != 0 {
		t.Fatalf("quiet macro render failed (%d): %s", code, errBuf.String())
	}
	stdout.Reset()
	errBuf.Reset()
	if code := renderJSONMain("render", []string{liveScore, "-o", fullWAV, "--bars", "2", "--tail", "0s", "--macro", "intensity=1", "--json"}, &stdout, &errBuf); code != 0 {
		t.Fatalf("full macro render failed (%d): %s", code, errBuf.String())
	}
	qBytes, err := os.ReadFile(quietWAV)
	if err != nil {
		t.Fatal(err)
	}
	fBytes, err := os.ReadFile(fullWAV)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(qBytes, fBytes) {
		t.Fatal("quiet and full macro WAVs are identical")
	}

	stdout.Reset()
	errBuf.Reset()
	if code := renderJSONMain("render", []string{liveScore, "-o", filepath.Join(dir, "bad.wav"), "--bars", "1", "--macro", "nope=0.5", "--json"}, &stdout, &errBuf); code == 0 {
		t.Fatal("expected unknown macro error")
	}
	var bad renderJSONResult
	if err := json.Unmarshal(stdout.Bytes(), &bad); err != nil {
		t.Fatal(err)
	}
	if bad.Error == nil || bad.Error.Code != "unknown_macro" || !strings.Contains(bad.Error.Message, "intensity") {
		t.Fatalf("unexpected error document: %+v", bad.Error)
	}

	// State rendering on game-director.cicada.
	directorScore := filepath.Join("..", "..", "examples", "game-director.cicada")
	exploreWAV := filepath.Join(dir, "explore.wav")
	combatWAV := filepath.Join(dir, "combat.wav")
	stdout.Reset()
	errBuf.Reset()
	if code := renderJSONMain("render", []string{directorScore, "-o", exploreWAV, "--bars", "2", "--tail", "0s", "--state", "explore", "--json"}, &stdout, &errBuf); code != 0 {
		t.Fatalf("explore state render failed: %s", errBuf.String())
	}
	stdout.Reset()
	errBuf.Reset()
	if code := renderJSONMain("render", []string{directorScore, "-o", combatWAV, "--bars", "2", "--tail", "0s", "--state", "combat", "--json"}, &stdout, &errBuf); code != 0 {
		t.Fatalf("combat state render failed: %s", errBuf.String())
	}
	eBytes, _ := os.ReadFile(exploreWAV)
	cBytes, _ := os.ReadFile(combatWAV)
	if bytes.Equal(eBytes, cBytes) {
		t.Fatal("explore and combat state WAVs are identical")
	}

	// Audition honors --macro: drums only at intensity=0.3 means bass/lead are silent.
	stdout.Reset()
	errBuf.Reset()
	if err := auditionCommand([]string{liveScore, "--bars", "2", "--macro", "intensity=0.3", "--no-bands", "--json"}, &stdout, &errBuf); err != nil {
		t.Fatalf("audition --macro failed: %v\n%s", err, errBuf.String())
	}
	var rep scoreaudition.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	var bassSilent, drumsSilent bool
	for _, tr := range rep.Tracks {
		if tr.ID == "bass" {
			bassSilent = tr.Silent
		}
		if tr.ID == "drums" {
			drumsSilent = tr.Silent
		}
	}
	if drumsSilent || !bassSilent {
		t.Fatalf("expected drums sounding and bass silent at intensity=0.3, got drumsSilent=%v bassSilent=%v", drumsSilent, bassSilent)
	}
}
