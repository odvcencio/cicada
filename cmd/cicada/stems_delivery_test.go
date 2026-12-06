package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/render"
)

var (
	firstSong  = filepath.Join("..", "..", "examples", "first-song", "main.cicada")
	fxBusScore = filepath.Join("..", "..", "examples", "fx-bus.cicada")
)

// readManifest returns the parsed manifest.json of a stem set.
func readManifest(t *testing.T, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

// Both files below were written by the commit before stems took a delivery
// target; a plain stems run must still write them byte for byte.
func TestPlainStemsWriteTheBytesTheyAlwaysDid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stems")
	result, code, stderr := deliveryRender(t, "stems", firstSong, "-o", dir, "--bars", "2", "--tail", "0.5s")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	pinned := map[string]string{
		"01-drums.wav": "c22312b059b4e2552339ffb3c1d704e5e4a4f58b22aa0a7c84c47526f098ae12",
		"master.wav":   "afd38ec64e1d3679f165c812541358416d16bf37ff6100440747fc1d45d16c64",
	}
	for name, want := range pinned {
		sum := fileHash(t, filepath.Join(dir, name))
		if got := strings.ToLower(hexString(sum[:])); got != want {
			t.Errorf("%s: sha256 %s, want %s", name, got, want)
		}
	}
	if _, ok := readManifest(t, dir)["export"]; ok {
		t.Error("a plain stems manifest names an export")
	}
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, v := range b {
		out = append(out, digits[v>>4], digits[v&15])
	}
	return string(out)
}

func TestStemsMasterCarriesTheDeliveredLevel(t *testing.T) {
	root := t.TempDir()
	flags := []string{"--bars", "2", "--tail", "0.5s", "--export", "streaming"}
	plain := filepath.Join(root, "plain")
	if _, code, stderr := deliveryRender(t, "stems", firstSong, "-o", plain, "--bars", "2", "--tail", "0.5s", "--bits", "24"); code != 0 {
		t.Fatalf("plain stems: %d %s", code, stderr)
	}
	stems := filepath.Join(root, "delivered")
	result, code, stderr := deliveryRender(t, "stems", firstSong, append([]string{"-o", stems, "--bits", "24"}, flags...)...)
	if code != 0 || !result.OK {
		t.Fatalf("stems --export: %d %+v\n%s", code, result.Error, stderr)
	}
	mix := filepath.Join(root, "mix.wav")
	if _, code, stderr := deliveryRender(t, "render", firstSong, append([]string{"-o", mix}, flags...)...); code != 0 {
		t.Fatalf("render: %d %s", code, stderr)
	}
	// The master stem is the rendered file: the same samples, to the byte.
	if string(wavDataChunk(t, filepath.Join(stems, "master.wav"))) != string(wavDataChunk(t, mix)) {
		t.Fatal("master.wav data differs from render --export streaming")
	}
	if got := measured(t, filepath.Join(stems, "master.wav")); got.IntegratedLUFS == nil || *got.IntegratedLUFS < -14.5 || *got.IntegratedLUFS > -13.5 {
		t.Fatalf("master stem reads %v LUFS, want -14 +/- 0.5", got.IntegratedLUFS)
	}
	// Track, return and bus stems stay at mix level.
	entries, err := os.ReadDir(plain)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "master.wav" || entry.Name() == "manifest.json" {
			continue
		}
		if fileHash(t, filepath.Join(plain, entry.Name())) != fileHash(t, filepath.Join(stems, entry.Name())) {
			t.Errorf("%s changed under --export", entry.Name())
		}
	}
	// The manifest and the JSON document record the gain.
	export, ok := readManifest(t, stems)["export"].(map[string]any)
	if !ok || export["name"] != "streaming" || export["target_lufs"] != -14.0 || export["true_peak_max_dbtp"] != -1.0 {
		t.Fatalf("manifest export: %v", readManifest(t, stems)["export"])
	}
	if export["applied_gain_db"].(float64) <= 0 || export["gain_stage"] == "" || export["integrated_lufs"] == nil || export["true_peak_dbtp"] == nil {
		t.Fatalf("manifest export: %v", export)
	}
	if result.Export == nil || result.Export.AppliedGainDB != export["applied_gain_db"].(float64) {
		t.Fatalf("JSON export %+v, manifest %v", result.Export, export)
	}
}

func TestStemsTrueMaxHoldsTheMasterStem(t *testing.T) {
	stems := filepath.Join(t.TempDir(), "stems")
	result, code, stderr := deliveryRender(t, "stems", firstSong, "-o", stems, "--bars", "2", "--tail", "0.5s", "--bits", "24", "--true-peak-max", "-12")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	if got := measured(t, filepath.Join(stems, "master.wav")); got.TruePeakDBTP == nil || *got.TruePeakDBTP > -12 {
		t.Fatalf("master stem true peak %v, want at most -12", got.TruePeakDBTP)
	}
	export := readManifest(t, stems)["export"].(map[string]any)
	if export["true_peak_max_dbtp"] != -12.0 {
		t.Fatalf("manifest export: %v", export)
	}
}

func TestStemsLoudnessShortfallWritesNothing(t *testing.T) {
	root := t.TempDir()
	stems := filepath.Join(root, "stems")
	result, code, _ := deliveryRender(t, "stems", firstSong, "-o", stems, "--bars", "1", "--tail", "0.5s", "--loudness", "-14", "--true-peak-max", "-200")
	if code == 0 || result.OK || result.Error == nil {
		t.Fatalf("an impossible ceiling gave stems: %+v", result)
	}
	if _, err := os.Stat(stems); err == nil {
		t.Fatal("a failed search left a stem folder")
	}
	noTemporaryFiles(t, root)
}

func TestStemsManifestDescribesTheRender(t *testing.T) {
	stems := filepath.Join(t.TempDir(), "stems")
	if _, code, stderr := deliveryRender(t, "stems", fxBusScore, "-o", stems, "--bars", "1", "--tail", "0.5s"); code != 0 {
		t.Fatalf("code %d %s", code, stderr)
	}
	manifest := readManifest(t, stems)
	if manifest["rate"] != 48000.0 || manifest["bars"] != 1.0 || manifest["tail_seconds"] != 0.5 {
		t.Fatalf("manifest %v", manifest)
	}
	returns, _ := manifest["returns"].([]any)
	got := map[string]string{}
	for _, entry := range returns {
		r := entry.(map[string]any)
		got[r["file"].(string)] = r["effect"].(string)
	}
	if got["return-a.wav"] != "delay" || got["return-b.wav"] != "reverb" {
		t.Fatalf("returns %v", got)
	}
	// verify-stems ignores the fields it does not know, and still passes.
	if _, err := render.VerifyStems(nil, stems, render.VerifyStemsOptions{ResidualMaxDB: -80}); err != nil {
		t.Fatalf("verify-stems on a plain float set: %v", err)
	}
}

func TestVerifyStemsRefusesADeliveredSet(t *testing.T) {
	stems := filepath.Join(t.TempDir(), "stems")
	if _, code, stderr := deliveryRender(t, "stems", firstSong, "-o", stems, "--bars", "1", "--tail", "0.5s", "--export", "streaming"); code != 0 {
		t.Fatalf("code %d %s", code, stderr)
	}
	_, err := render.VerifyStems(nil, stems, render.VerifyStemsOptions{ResidualMaxDB: -80})
	if err == nil || !strings.Contains(err.Error(), "export streaming") {
		t.Fatalf("verify-stems on a delivered set: %v", err)
	}
}

func TestStemsExportBitsStayWithTheStems(t *testing.T) {
	stems := filepath.Join(t.TempDir(), "stems")
	// The cd preset sets 16 bits, which names the render's format, not the
	// stems': they stay float unless --bits says otherwise.
	result, code, stderr := deliveryRender(t, "stems", firstSong, "-o", stems, "--bars", "1", "--tail", "0.5s", "--export", "cd")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	if got := measured(t, filepath.Join(stems, "01-drums.wav")); got.Encoding != "float" || got.SampleRate != 44100 {
		t.Fatalf("stem is %s at %d Hz", got.Encoding, got.SampleRate)
	}
}
