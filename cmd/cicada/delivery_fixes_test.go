package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mewkiz/flac"
	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/render"
)

// master.wav of a stems run with a delivery target holds the samples of the
// rendered file with the same flags and the same --bits, in every case.
func TestStemsMasterEqualsRenderInEveryCase(t *testing.T) {
	cases := []struct {
		name   string
		stems  []string
		render []string
	}{
		{"float streaming", []string{"--export", "streaming"}, []string{"--export", "streaming", "--bits", "32"}},
		{"cd at 16 bits, gain 0", []string{"--export", "cd", "--bits", "16"}, []string{"--export", "cd"}},
		{"true peak -1 at 24 bits, gain 0", []string{"--true-peak-max", "-1", "--bits", "24"}, []string{"--true-peak-max", "-1"}},
		{"streaming at 24 bits", []string{"--export", "streaming", "--bits", "24"}, []string{"--export", "streaming"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			common := []string{"--bars", "2", "--tail", "0.5s"}
			stems := filepath.Join(root, "stems")
			result, code, stderr := deliveryRender(t, "stems", firstSong, append(append([]string{"-o", stems}, common...), c.stems...)...)
			if code != 0 || !result.OK {
				t.Fatalf("stems: %d %+v\n%s", code, result.Error, stderr)
			}
			mix := filepath.Join(root, "mix.wav")
			if _, code, stderr := deliveryRender(t, "render", firstSong, append(append([]string{"-o", mix}, common...), c.render...)...); code != 0 {
				t.Fatalf("render: %d %s", code, stderr)
			}
			if !bytes.Equal(wavDataChunk(t, filepath.Join(stems, "master.wav")), wavDataChunk(t, mix)) {
				t.Fatalf("master.wav data differs from render %v", c.render)
			}
		})
	}
}

// The temporary file of a FLAC or BWF write is registered for removal on
// interrupt while it exists, matches the stale-file cleanup, and is gone when
// the write ends.
func TestDeliveryTempFileIsRegisteredAndMatchesStaleCleanup(t *testing.T) {
	if delivery.TempFileHook == nil {
		t.Fatal("cmd/cicada sets no delivery.TempFileHook")
	}
	dir := t.TempDir()
	wav := filepath.Join(dir, "in.wav")
	if _, code, stderr := deliveryRender(t, "render", firstSong, "-o", wav, "--bars", "1", "--tail", "0.2s", "--bits", "16"); code != 0 {
		t.Fatalf("render: %d %s", code, stderr)
	}
	orig := delivery.TempFileHook
	defer func() { delivery.TempFileHook = orig }()
	var seen []string
	delivery.TempFileHook = func(path string) func() {
		seen = append(seen, path)
		interruptFiles.Lock()
		_, registered := interruptFiles.paths[path]
		interruptFiles.Unlock()
		if registered {
			t.Errorf("%s registered before the hook ran", path)
		}
		release := orig(path)
		interruptFiles.Lock()
		_, registered = interruptFiles.paths[path]
		interruptFiles.Unlock()
		if !registered {
			t.Errorf("%s is not registered for removal on interrupt", path)
		}
		if !matchesRenderTemp(filepath.Base(path)) {
			t.Errorf("%s does not match the stale-file patterns", filepath.Base(path))
		}
		return release
	}
	if err := delivery.TranscodeWAVToFLAC(wav, filepath.Join(dir, "out.flac"), nil); err != nil {
		t.Fatal(err)
	}
	if err := delivery.InsertBWF(wav, filepath.Join(dir, "out.wav"), delivery.BWFMeta{Description: "x"}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("hook ran %d times, want 2 (flac, bwf)", len(seen))
	}
	for _, path := range seen {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("temporary file %s left behind", path)
		}
	}
	interruptFiles.Lock()
	left := len(interruptFiles.paths)
	interruptFiles.Unlock()
	if left != 0 {
		t.Errorf("%d paths still registered for removal", left)
	}
	// A file an interrupted write left behind is removed by stale cleanup.
	stale := filepath.Join(dir, delivery.TempFilePrefix+"out-x.flac-123")
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	removeStaleRenderFiles(dir)
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("stale cleanup removed a fresh file: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	removeStaleRenderFiles(dir)
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale cleanup kept a two-day-old temporary file")
	}
}

// After a loudness shortfall a .flac or --meta render writes its best pass,
// as a .wav render does, lists it in outputs and fails with the shortfall.
func TestShortfallDeliversTheBestPassAsFLACAndTaggedWAV(t *testing.T) {
	for _, name := range []string{"short.flac", "short.wav"} {
		t.Run("json "+name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, name)
			result, code, _ := deliveryRender(t, "render", firstSong, "-o", out, "--bars", "2", "--tail", "0.5s", "--bits", "16", "--loudness", "-14", "--true-peak-max", "-30", "--meta", "title=Best")
			if code != 1 || result.OK || result.Error == nil || !strings.Contains(result.Error.Code, "shortfall") {
				t.Fatalf("code %d ok %v error %+v", code, result.OK, result.Error)
			}
			if len(result.Outputs) != 1 || result.Outputs[0].Path != out || result.Outputs[0].Metadata["title"] != "Best" {
				t.Fatalf("outputs %+v", result.Outputs)
			}
			if strings.HasSuffix(name, ".flac") != (result.Outputs[0].Format == "flac") {
				t.Fatalf("format %q", result.Outputs[0].Format)
			}
			if _, err := os.Stat(out); err != nil {
				t.Fatalf("no file written: %v", err)
			}
			noTemporaryFiles(t, dir)
		})
	}
	t.Run("text flac", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "short.flac")
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout := os.Stdout
		os.Stdout = writer
		target := &renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -30, Tolerance: 0.5, Loudness: true, MaxLimiterReductionDB: 12, MaxInputGainDB: 24, ExplicitMaxInputGain: true}
		renderErr := renderFileDelivery(mustScore(t, firstSong), out, render.Options{SampleRate: 48000, Bits: 16, Bars: 2, TailSec: 0.5, Block: 4096}, target, deliveryRequest{})
		os.Stdout = stdout
		writer.Close()
		text, _ := io.ReadAll(reader)
		var shortfall *loudnessShortfallError
		if renderErr == nil || !errors.As(renderErr, &shortfall) {
			t.Fatalf("want a shortfall error, got %v", renderErr)
		}
		if !strings.Contains(string(text), out+": 2 bars") {
			t.Fatalf("no result line under the output name:\n%s", text)
		}
		stream, err := flac.Open(out)
		if err != nil {
			t.Fatalf("the result line names %s but it does not decode: %v", out, err)
		}
		stream.Close()
		noTemporaryFiles(t, dir)
	})
}

func TestExportWithFloatBitsRefusesAFLACOutputBeforeTheRender(t *testing.T) {
	source, err := os.ReadFile(firstSong)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	score := filepath.Join(dir, "song.cicada")
	if err := os.WriteFile(score, append(source, []byte("\nexport master32 { bits = 32 }\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "x.flac")
	result, code, _ := deliveryRender(t, "render", score, "-o", out, "--bars", "1", "--export", "master32")
	if code == 0 || result.Error == nil || result.Error.Code != "export_settings" || !strings.Contains(result.Error.Message, "master32") || !strings.Contains(result.Error.Message, "flac") {
		t.Fatalf("code %d error %+v", code, result.Error)
	}
	// An explicit --bits 24 wins over the export, so it renders.
	if _, code, stderr := deliveryRender(t, "render", score, "-o", out, "--bars", "1", "--tail", "0.2s", "--export", "master32", "--bits", "24"); code != 0 {
		t.Fatalf("--bits 24: %d %s", code, stderr)
	}
	noTemporaryFiles(t, dir)
}

func TestEmptyMetaValueIsOutOfRange(t *testing.T) {
	result, code, _ := deliveryRender(t, "render", firstSong, "-o", filepath.Join(t.TempDir(), "x.wav"), "--bars", "1", "--meta", "title=")
	if code != 2 || result.Error == nil || result.Error.Code != "flag_out_of_range" || !strings.Contains(result.Error.Flag, "title") {
		t.Fatalf("code %d error %+v", code, result.Error)
	}
}

func TestMetaDateAndTimeReferenceFillBext(t *testing.T) {
	dir := t.TempDir()
	read := func(name string, meta ...string) delivery.BWFMeta {
		out := filepath.Join(dir, name)
		args := []string{"-o", out, "--bars", "1", "--tail", "0.2s"}
		for _, m := range meta {
			args = append(args, "--meta", m)
		}
		if _, code, stderr := deliveryRender(t, "render", firstSong, args...); code != 0 {
			t.Fatalf("%s: %d %s", name, code, stderr)
		}
		m, err := delivery.ReadBWF(out)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := read("date.wav", "date=2026-12-05"); m.OriginationDate != "2026-12-05" || m.OriginationTime != "" || m.Date != "2026-12-05" {
		t.Errorf("date only: %+v", m)
	}
	if m := read("free.wav", "date=Winter 2026"); m.OriginationDate != "" || m.Date != "Winter 2026" {
		t.Errorf("free text date: %+v", m)
	}
	if m := read("clock.wav", "date=2026-12-05T14:30:15"); m.OriginationDate != "2026-12-05" || m.OriginationTime != "14:30:15" {
		t.Errorf("date and time of day: %+v", m)
	}
	// 48000 Hz, 3600.5 s after midnight.
	if m := read("ref.wav", "time_reference=172824000"); m.OriginationTime != "01:00:00" || m.TimeReference != 172824000 {
		t.Errorf("time reference: %+v", m)
	}
	if m := read("none.wav", "title=x"); m.OriginationDate != "" || m.OriginationTime != "" {
		t.Errorf("no date or time: %+v", m)
	}
	if m := read("day.wav", "time_reference=4147200001"); m.OriginationTime != "" {
		t.Errorf("a reference of 24 hours or more fills no time: %+v", m)
	}
}

func TestStemsFolderThatExistsIsRefusedBeforeTheSearch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stems")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := func() (render.Report, error) {
		report, _, err := renderStemsDelivered(mustScore(t, firstSong), render.Options{SampleRate: 48000, Bits: 32, Bars: 2, TailSec: 0.5, Block: 4096}, &renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -1, Tolerance: 0.5, Loudness: true, Stems: true}, dir)
		return report, err
	}()
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("got %v", err)
	}
	// Nothing was rendered: the folder holds no probe file or stems.
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 1 {
		t.Fatalf("parent folder holds %d entries, want only the folder", len(entries))
	}
}

func TestStemsManifestHoldsTheExportFromTheStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stems")
	if _, code, stderr := deliveryRender(t, "stems", firstSong, "-o", dir, "--bars", "1", "--tail", "0.2s", "--export", "streaming"); code != 0 {
		t.Fatalf("%d %s", code, stderr)
	}
	if readManifest(t, dir)["export"] == nil {
		t.Fatal("no export in the manifest")
	}
}

func TestStemsLoudnessToleranceWithoutATargetWarns(t *testing.T) {
	var warning bytes.Buffer
	output, _, target, err := parseRenderArgs([]string{"-o", "stems", "--loudness-tolerance", "1"}, 32, &warning)
	if err != nil || target != nil || output != "stems" {
		t.Fatalf("output %q target %v err %v", output, target, err)
	}
	if !strings.Contains(warning.String(), "--loudness-tolerance has no effect") {
		t.Errorf("no warning:\n%s", warning.String())
	}
	// With a target it tunes the search and no warning is printed.
	warning.Reset()
	if _, _, target, err := parseRenderArgs([]string{"-o", "stems", "--loudness", "-14", "--loudness-tolerance", "1"}, 32, &warning); err != nil || target == nil || warning.Len() != 0 {
		t.Fatalf("target %v err %v warning %q", target, err, warning.String())
	}
}
