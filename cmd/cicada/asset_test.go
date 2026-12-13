package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/internal/wavmeter"
	"m31labs.dev/cicada/render"
)

const assetScore = "cicada 2\ntempo 120\ntrack bass acid {}\npattern pulse acid steps=4 { 1 . 5 . }\narrange {\n  place one bass pulse { at = @1.1.1 length = 2bars }\n}\n"

// assetProject makes a project folder with a score and, inside it, a stereo
// 16-bit WAV of one second at 48000 Hz.
func assetProject(t *testing.T) (dir, score, wav string) {
	t.Helper()
	dir = t.TempDir()
	score = filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(score, []byte(assetScore), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	wav = filepath.Join(dir, "audio", "gtr.wav")
	if err := os.WriteFile(wav, testwav.Bytes(48000, 2, 16, 48000, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, score, wav
}

func runAsset(t *testing.T, args ...string) (assetAddDocument, int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := assetCommand(append([]string{"add", "--json"}, args...), &stdout, &stderr)
	var doc assetAddDocument
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("asset add --json stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if doc.Schema != assetAddSchema {
		t.Fatalf("schema %q", doc.Schema)
	}
	return doc, code, stderr.String()
}

func TestAssetAddPreviewsWithoutWrite(t *testing.T) {
	_, score, wav := assetProject(t)
	doc, code, _ := runAsset(t, wav, score, "--place", "--track", "gtr", "--at", "@3.1.1")
	if code != 0 || !doc.OK || doc.Written || !strings.Contains(doc.Diff, "asset gtr") {
		t.Fatalf("preview: code %d %+v", code, doc)
	}
	after, _ := os.ReadFile(score)
	if string(after) != assetScore {
		t.Fatalf("preview changed the score:\n%s", after)
	}
	if doc.Asset == nil || doc.Asset.Frames != 48000 || doc.Asset.RateHz != 48000 || doc.Asset.Channels != 2 || len(doc.Asset.SHA256) != 64 || doc.Asset.Path != "audio/gtr.wav" {
		t.Fatalf("asset %+v", doc.Asset)
	}
}

func TestAssetAddPlaceWriteChecksRendersAndUndoes(t *testing.T) {
	dir, score, wav := assetProject(t)
	doc, code, _ := runAsset(t, wav, score, "--place", "--track", "gtr", "--at", "@1.1.1", "--write")
	if code != 0 || !doc.OK || !doc.Written || doc.Clip != "gtr-clip" {
		t.Fatalf("add: code %d %+v", code, doc)
	}
	written, _ := os.ReadFile(score)
	for _, want := range []string{"track gtr audio {}", "asset gtr \"audio/gtr.wav\"", "clip gtr-clip gtr", "place gtr-clip gtr gtr-clip { at = @1.1.1"} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("score lacks %q:\n%s", want, written)
		}
	}
	check, err := runCheckJSON(t, score)
	if err != nil || !check.Valid {
		t.Fatalf("check after add: %v %+v", err, check)
	}
	// The audio alone must play: a score whose only pattern is silent has no other source of
	// signal, so a non-zero peak comes from the added file.
	bare := filepath.Join(dir, "bare.cicada")
	if err := os.WriteFile(bare, []byte("cicada 2\ntempo 120\ntrack bass acid {}\npattern rest acid steps=4 { . . . . }\narrange {\n  place quiet bass rest { at = @1.1.1 length = 1bars }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if doc, code, _ := runAsset(t, wav, bare, "--place", "--track", "gtr", "--write"); code != 0 {
		t.Fatalf("add to the audio-only score: exit %d %+v", code, doc.Error)
	}
	opts := render.Options{SampleRate: 48000, Bits: 16, Bars: 1, TailSec: 0.1, Block: 4096}
	bareOut := filepath.Join(t.TempDir(), "bare.wav")
	if res, code, _ := runRenderJSON(t, "render", bare, bareOut, opts, nil); code != 0 || !res.OK {
		t.Fatalf("render audio-only: code %d %+v", code, res)
	}
	report, err := wavmeter.MeasureFile(bareOut)
	if err != nil || report.SamplePeakDBFS == nil || *report.SamplePeakDBFS < -60 {
		t.Fatalf("audio-only render is silent: %v %+v", err, report.SamplePeakDBFS)
	}

	// One Undo step removes the asset, the clip, the track and the placement.
	var stdout, stderr bytes.Buffer
	if err := applyCommandWithHooks(cic24c1AutofillArgs(t, []string{score, "--undo", "--write"}), &stdout, nil); err != nil {
		t.Fatalf("undo: %v\n%s%s", err, stdout.String(), stderr.String())
	}
	undone, _ := os.ReadFile(score)
	if string(undone) != assetScore {
		t.Fatalf("undo did not restore the score:\n%s", undone)
	}
}

func TestAssetAddOutsideProjectNeedsCopy(t *testing.T) {
	dir, score, _ := assetProject(t)
	elsewhere := filepath.Join(t.TempDir(), "loop.wav")
	if err := os.WriteFile(elsewhere, testwav.Bytes(44100, 1, 16, 4410, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, code, _ := runAsset(t, elsewhere, score, "--write")
	if code != 1 || doc.OK || doc.Error == nil || doc.Error.Code != "outside_project" || !strings.Contains(doc.Error.Message, "--copy") {
		t.Fatalf("outside file: code %d %+v", code, doc.Error)
	}
	if after, _ := os.ReadFile(score); string(after) != assetScore {
		t.Fatal("refused add changed the score")
	}
	doc, code, _ = runAsset(t, elsewhere, score, "--copy")
	if code != 0 || doc.Copied || doc.Written {
		t.Fatalf("preview with --copy must not keep a copy: code %d %+v", code, doc)
	}
	if _, err := os.Stat(filepath.Join(dir, "audio", "loop.wav")); err == nil {
		t.Fatal("preview copied the file")
	}
	doc, code, _ = runAsset(t, elsewhere, score, "--copy", "--write")
	if code != 0 || !doc.OK || !doc.Copied || doc.Asset.Path != "audio/loop.wav" || doc.Asset.Channels != 1 || doc.Asset.RateHz != 44100 {
		t.Fatalf("copy: code %d %+v", code, doc)
	}
	want, _ := os.ReadFile(elsewhere)
	got, err := os.ReadFile(filepath.Join(dir, "audio", "loop.wav"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("copied bytes differ: %v", err)
	}
	if check, err := runCheckJSON(t, score); err != nil || !check.Valid {
		t.Fatalf("check after copy: %v %+v", err, check)
	}
}

func TestAssetAddNonWAVGivesOneDocumentWithTheReason(t *testing.T) {
	_, score, _ := assetProject(t)
	notWAV := filepath.Join(t.TempDir(), "song.mp3")
	if err := os.WriteFile(notWAV, []byte("ID3 not audio at all, only text"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, code, stderr := runAsset(t, notWAV, score, "--copy", "--write")
	if code != 1 || doc.OK || doc.Error == nil || doc.Error.Code != "not_wav" || !strings.Contains(doc.Error.Message, "RIFF WAV") {
		t.Fatalf("non-WAV: code %d %+v", code, doc.Error)
	}
	if stderr != "" {
		t.Fatalf("--json wrote to stderr: %q", stderr)
	}
}

func TestAssetAddRefusesADuplicateNameAndUsageErrors(t *testing.T) {
	_, score, wav := assetProject(t)
	if _, code, _ := runAsset(t, wav, score, "--write"); code != 0 {
		t.Fatal("first add failed")
	}
	doc, code, _ := runAsset(t, wav, score, "--write")
	if code != 1 || doc.OK || doc.Error == nil || doc.Error.Field != "name" || !strings.Contains(doc.Error.Message, "already used") {
		t.Fatalf("duplicate: code %d %+v", code, doc.Error)
	}
	for _, args := range [][]string{{"add", "--place", wav, score}, {"add", "--at", "@1.1.1", wav, score}, {"add"}, {"add", wav, "--bogus"}, {"remove", wav}} {
		var stdout, stderr bytes.Buffer
		if code := assetCommand(args, &stdout, &stderr); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestAssetAddScoreWithoutArrangeRefusesPlacement(t *testing.T) {
	dir, _, wav := assetProject(t)
	scenes := filepath.Join(dir, "scenes.cicada")
	if err := os.WriteFile(scenes, []byte("cicada 2\ntempo 120\ntrack bass acid {}\npattern p acid steps=4 { 1 . 5 . }\nscene main { bass = p }\nsong { main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, code, _ := runAsset(t, wav, scenes, "--place", "--track", "gtr", "--write")
	if code != 1 || doc.Error == nil || !strings.Contains(doc.Error.Message, "arrange") {
		t.Fatalf("scene score: code %d %+v", code, doc.Error)
	}
}
