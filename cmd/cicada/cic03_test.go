package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

// CIC-03 (STUDIO-06): a WAV job renders into a private, controller-owned
// artifact. Files at the predictable friendly and shortfall paths that the
// controller did not create are never removed or overwritten, the previous
// completed delivery stays downloadable while a replacement runs or fails,
// and it is retired only once its replacement has succeeded.
func TestCIC03WAVExportNeverTouchesUnrelatedFilesAndRetainsPrevious(t *testing.T) {
	handler, path, s := studioTestStudio(t)
	defer s.shutdown()

	exportsDir := filepath.Join(filepath.Dir(path), "exports")
	if err := os.MkdirAll(exportsDir, 0755); err != nil {
		t.Fatal(err)
	}
	friendly := filepath.Join(exportsDir, "score-minus14LUFS.wav")
	friendlyShortfall := filepath.Join(exportsDir, "score-minus14LUFS-shortfall.wav")
	sentinels := map[string][]byte{
		friendly:          []byte("sentinel-friendly-wav"),
		friendlyShortfall: []byte("sentinel-shortfall-wav"),
	}
	for name, data := range sentinels {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	assertSentinels := func() {
		t.Helper()
		for name, want := range sentinels {
			data, err := os.ReadFile(name)
			if err != nil || !bytes.Equal(data, want) {
				t.Fatalf("export touched unrelated file %s: %q (%v)", name, data, err)
			}
		}
	}
	request := studioExportRequest{TargetLUFS: -14, TruePeakMax: -1, Tolerance: 0.5, Rate: 48_000, Bits: 24}

	// First successful job: renderer writes to the path it is given, which
	// must be a private artifact, not the friendly path.
	s.exports.render = func(_ *notation.Score, got string, _ render.Options, _ renderTargetOptions, onPass func(int)) (loudnessFileReport, error) {
		onPass(1)
		if err := os.WriteFile(got, []byte("RIFFcic03-good"), 0600); err != nil {
			return loudnessFileReport{}, err
		}
		return loudnessFileReport{Passes: 1, TargetLUFS: -14}, nil
	}
	if response := studioExportCall(t, handler, request, "http://127.0.0.1:1234"); response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	first := waitStudioExport(t, handler, "succeeded")
	if first.ID == "" || !first.Downloadable || first.FileName != "score-minus14LUFS.wav" {
		t.Fatalf("first delivery not identified by its friendly name: %+v", first)
	}
	if first.Path == friendly || !strings.Contains(first.Path, ".cicada-export-") {
		t.Fatalf("render was not published from a private owned artifact: %q", first.Path)
	}
	assertSentinels()
	download := studioCall(t, handler, "/api/export/file/"+first.ID, nil)
	if download.Code != 200 || download.Body.String() != "RIFFcic03-good" ||
		!strings.Contains(download.Header().Get("Content-Disposition"), "score-minus14LUFS.wav") ||
		strings.Contains(download.Header().Get("Content-Disposition"), ".cicada-export-") {
		t.Fatalf("download did not publish the friendly name: %d %q %v", download.Code, download.Body.String(), download.Header())
	}
	firstPath := first.Path

	// A failing replacement retains the previous delivery.
	s.exports.render = func(_ *notation.Score, got string, _ render.Options, _ renderTargetOptions, _ func(int)) (loudnessFileReport, error) {
		_ = os.WriteFile(got, []byte("partial"), 0600)
		return loudnessFileReport{}, fmt.Errorf("injected render failure")
	}
	if response := studioExportCall(t, handler, request, "http://127.0.0.1:1234"); response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	failed := waitStudioExport(t, handler, "failed")
	// The failed job has its own id; the delivery keeps the first job's.
	if failed.ID == first.ID || failed.ArtifactID != first.ID || !failed.Downloadable {
		t.Fatalf("failed replacement replaced the previous delivery identity: %+v", failed)
	}
	if response := studioCall(t, handler, "/api/export/file/"+first.ID, nil); response.Code != 200 || response.Body.String() != "RIFFcic03-good" {
		t.Fatal("failed replacement lost the previous WAV")
	}
	assertSentinels()

	// While a replacement is blocked mid-render, the previous delivery is
	// still downloadable (overlapping download); only after the replacement
	// succeeds is the owned previous artifact retired.
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	s.exports.render = func(_ *notation.Score, got string, _ render.Options, _ renderTargetOptions, _ func(int)) (loudnessFileReport, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		if err := os.WriteFile(got, []byte("RIFFcic03-second"), 0600); err != nil {
			return loudnessFileReport{}, err
		}
		return loudnessFileReport{Passes: 1, TargetLUFS: -14}, nil
	}
	if response := studioExportCall(t, handler, request, "http://127.0.0.1:1234"); response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	<-started
	if response := studioCall(t, handler, "/api/export/file/"+first.ID, nil); response.Code != 200 || response.Body.String() != "RIFFcic03-good" {
		t.Fatal("previous WAV was not downloadable during its replacement")
	}
	assertSentinels()
	close(release)
	second := waitStudioExport(t, handler, "succeeded")
	if second.ID == "" || second.ID == first.ID {
		t.Fatalf("replacement did not publish a new artifact identity: %+v", second)
	}
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatal("owned previous artifact was not retired after its replacement succeeded")
	}
	if response := studioCall(t, handler, "/api/export/file/"+first.ID, nil); response.Code != 409 {
		t.Fatal("retired artifact identity still downloads")
	}
	if response := studioCall(t, handler, "/api/export/file/"+second.ID, nil); response.Code != 200 || response.Body.String() != "RIFFcic03-second" {
		t.Fatal("replacement WAV does not download")
	}
	secondPath := second.Path
	assertSentinels()

	// A shortfall is itself a completed delivery: it publishes the shortfall
	// name at download time and only then retires the previous artifact.
	s.exports.render = func(_ *notation.Score, got string, _ render.Options, _ renderTargetOptions, _ func(int)) (loudnessFileReport, error) {
		if err := os.WriteFile(studioShortfallPath(got), []byte("RIFFcic03-short"), 0600); err != nil {
			return loudnessFileReport{}, err
		}
		return loudnessFileReport{Passes: 1, TargetLUFS: -14, AchievedLUFS: -20}, &loudnessShortfallError{reason: "cic03", message: "target missed"}
	}
	if response := studioExportCall(t, handler, request, "http://127.0.0.1:1234"); response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	shortfall := waitStudioExport(t, handler, "shortfall")
	if shortfall.ID == second.ID || shortfall.ArtifactState != "shortfall" ||
		shortfall.FileName != "score-minus14LUFS-shortfall.wav" {
		t.Fatalf("shortfall did not publish its own artifact identity: %+v", shortfall)
	}
	if _, err := os.Stat(secondPath); !os.IsNotExist(err) {
		t.Fatal("previous owned artifact was not retired by the shortfall delivery")
	}
	download = studioCall(t, handler, "/api/export/file/"+shortfall.ID, nil)
	if download.Code != 200 || download.Body.String() != "RIFFcic03-short" ||
		!strings.Contains(download.Header().Get("Content-Disposition"), "score-minus14LUFS-shortfall.wav") {
		t.Fatalf("shortfall download wrong: %d %q %v", download.Code, download.Body.String(), download.Header())
	}
	assertSentinels()

	// Restart: a fresh controller owns no artifact from the previous process
	// and serves none of its identities; unrelated files are untouched.
	restarted, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.shutdown()
	if status := restarted.exports.snapshot(); status.ID != "" || status.Downloadable {
		t.Fatalf("restarted controller claimed a previous process's artifact: %+v", status)
	}
	if response := studioCall(t, restarted.routes(), "/api/export/file/"+shortfall.ID, nil); response.Code != 409 {
		t.Fatal("restarted controller served a previous process's artifact")
	}
	assertSentinels()
}

// CIC-03 (STUDIO-08): stem counts and routing in the Studio status are
// derived from the completed ZIP and its manifest, not from track count.
func TestCIC03StemsStatusMatchesZipForExtraReturns(t *testing.T) {
	score := "cicada 2\ntempo 120\n" +
		"fx hall reverb {}\nfx room reverb {}\n" +
		"instrument pad { voice poly { out = saw(pitch) * adsr(gate, 5ms, 100ms, 0.8, 300ms) * velocity * 0.2 } }\n" +
		"track keys pad { level = -6dB send hall = -9dB }\n" +
		"track bass pad { level = -9dB send room = -6dB pre }\n" +
		"pattern chords { step = 1/4 [c4 e4 g4] - . . | [a3 c4 e4] - . . }\n" +
		"pattern low { step = 1/4 c2 . g2 . }\n" +
		"scene main { keys = chords bass = low }\n" +
		"song { main }\n"
	path := filepath.Join(t.TempDir(), "mix.cicada")
	if err := os.WriteFile(path, []byte(score), 0600); err != nil {
		t.Fatal(err)
	}
	exportsDir := filepath.Join(filepath.Dir(path), "exports")
	if err := os.MkdirAll(exportsDir, 0755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(exportsDir, "mix-stems.zip")
	if err := os.WriteFile(sentinel, []byte("sentinel-stems-zip"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()
	handler := s.routes()
	if response := studioCall(t, handler, "/api/export/stems", stemsRequest(t, path, 48000)); response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	status := waitStudioStems(t, handler, "succeeded")
	download := studioCall(t, handler, "/api/export/stems/file/"+status.ID, nil)
	if download.Code != 200 {
		t.Fatal(download.Code, download.Body.String())
	}
	zipFiles, wavCount := cic03ZipNames(t, download.Body.Bytes())
	if status.Files != wavCount || wavCount != 8 {
		t.Fatalf("status.Files=%d, ZIP WAV entries=%d in %v", status.Files, wavCount, zipFiles)
	}
	if status.Tracks != 2 {
		t.Fatalf("status.Tracks=%d, want 2 (manifest tracks)", status.Tracks)
	}
	if !containsString(status.ExtraReturns, "return-c.wav") {
		t.Fatalf("extra return-c.wav not exposed: %+v", status)
	}
	if !containsString(status.Returns, "return-c.wav") {
		t.Fatalf("return-c.wav not listed among returns: %+v", status)
	}
	if !strings.Contains(status.Reconstruction, "return-c.wav") || !strings.Contains(strings.ToLower(status.Reconstruction), "do not stack") {
		t.Fatalf("reconstruction instructions omit the extra return or stacking warning: %q", status.Reconstruction)
	}
	dir := extractStudioStems(t, download.Body.Bytes(), status.Files+1)
	manifestData, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ExtraReturns []string `json:"extra_returns"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil || !containsString(manifest.ExtraReturns, "return-c.wav") {
		t.Fatalf("manifest extra_returns mismatch: %v (%v)", manifest.ExtraReturns, err)
	}
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	if verified, err := render.VerifyStems(inspection.score, dir, render.VerifyStemsOptions{ResidualMaxDB: -80}); err != nil || verified.Files != status.Files {
		t.Fatalf("downloaded extra-return stems do not verify: %+v (%v)", verified, err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "sentinel-stems-zip" {
		t.Fatal("stems export touched an unrelated ZIP at the friendly download path")
	}
}

func TestCIC03StemsStatusMatchesZipForNestedGroupBuses(t *testing.T) {
	score := "cicada 2\ntempo 120\n\n" +
		"fx warm drive { gain = 6dB }\n\n" +
		"bus drum_bus {\n  level = -2dB\n  out = master\n  insert = warm\n}\n" +
		"bus kick_bus {\n  level = -1dB\n  out = drum_bus\n}\n" +
		"bus hat_bus {\n  level = -3dB\n  out = music\n}\n" +
		"bus snare_bus {\n  level = -1dB\n  out = hat_bus\n}\n\n" +
		"track kick acid {\n  out = kick_bus\n}\n" +
		"track snare acid {\n  out = snare_bus\n}\n\n" +
		"pattern p acid steps=4 { 1 . 5 . }\n" +
		"scene main { kick = p snare = p }\n" +
		"song { main }\n"
	path := filepath.Join(t.TempDir(), "groups.cicada")
	if err := os.WriteFile(path, []byte(score), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()
	handler := s.routes()
	if response := studioCall(t, handler, "/api/export/stems", stemsRequest(t, path, 48000)); response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	status := waitStudioStems(t, handler, "succeeded")
	download := studioCall(t, handler, "/api/export/stems/file/"+status.ID, nil)
	if download.Code != 200 {
		t.Fatal(download.Code, download.Body.String())
	}
	zipFiles, wavCount := cic03ZipNames(t, download.Body.Bytes())
	// 2 tracks + return-a/b + 4 group buses + music/sfx/master.
	if status.Files != wavCount || wavCount != 11 {
		t.Fatalf("status.Files=%d, ZIP WAV entries=%d in %v", status.Files, wavCount, zipFiles)
	}
	buses := map[string]studioStemGroupBus{}
	for _, bus := range status.GroupBuses {
		buses[bus.ID] = bus
	}
	for _, want := range []string{"drum_bus", "kick_bus", "hat_bus", "snare_bus"} {
		bus, ok := buses[want]
		if !ok || bus.File != "bus-"+want+".wav" {
			t.Fatalf("group bus %s not derived from manifest/ZIP: %+v", want, status.GroupBuses)
		}
		if !containsString(zipFiles, bus.File) {
			t.Fatalf("group bus file %s absent from ZIP %v", bus.File, zipFiles)
		}
	}
	if buses["drum_bus"].Out != "master" || !buses["drum_bus"].HasInserts {
		t.Fatalf("processed drum_bus routing not reported: %+v", buses["drum_bus"])
	}
	if buses["kick_bus"].Out != "drum_bus" {
		t.Fatalf("nested kick_bus routing not reported: %+v", buses["kick_bus"])
	}
	lower := strings.ToLower(status.Reconstruction)
	if !strings.Contains(status.Reconstruction, "bus-drum_bus.wav") || !strings.Contains(lower, "overlap") || !strings.Contains(lower, "do not stack") {
		t.Fatalf("reconstruction instructions do not identify overlapping group buses: %q", status.Reconstruction)
	}
	dir := extractStudioStems(t, download.Body.Bytes(), status.Files+1)
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	if verified, err := render.VerifyStems(inspection.score, dir, render.VerifyStemsOptions{ResidualMaxDB: -80}); err != nil || verified.Files != status.Files {
		t.Fatalf("downloaded group-bus stems do not verify: %+v (%v)", verified, err)
	}
}

func cic03ZipNames(t *testing.T, data []byte) ([]string, int) {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	wavs := 0
	for _, entry := range archive.File {
		names = append(names, entry.Name)
		if strings.HasSuffix(entry.Name, ".wav") {
			wavs++
		}
	}
	return names, wavs
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
