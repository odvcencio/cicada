package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mewkiz/flac"
	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/internal/wavmeter"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

var deliveryScore = filepath.Join("..", "..", "examples", "first-acid.cicada")

// deliveryRender runs cicada render or stems as renderJSONMain does and
// returns the result document, the exit status and what it wrote to stderr.
func deliveryRender(t *testing.T, command, score string, args ...string) (renderJSONResultDelivery, int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := renderJSONMain(command, append([]string{score}, append(args, "--json")...), &stdout, &stderr)
	var result renderJSONResultDelivery
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("%s --json stdout is not one JSON document: %v\n%s", command, err, stdout.String())
	}
	return result, code, stderr.String()
}

type renderJSONResultDelivery struct {
	OK      bool `json:"ok"`
	Outputs []struct {
		Path     string            `json:"path"`
		Format   string            `json:"format"`
		Metadata map[string]string `json:"metadata"`
	} `json:"outputs"`
	Export *render.StemExport `json:"export"`
	Error  *renderErrorJSON   `json:"error"`
}

func measured(t *testing.T, path string) wavmeter.Report {
	t.Helper()
	report, err := wavmeter.MeasureFile(path)
	if err != nil {
		t.Fatalf("measure %s: %v", path, err)
	}
	return report
}

func noTemporaryFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".cicada") {
			t.Errorf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestBuiltinPresetNeedsNoDeclaration(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "ebu.wav")
	result, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "2", "--tail", "0.5s", "--export", "ebu-r128")
	if code != 0 || !result.OK {
		t.Fatalf("render --export ebu-r128: code %d %+v\n%s", code, result.Error, stderr)
	}
	report := measured(t, out)
	if report.IntegratedLUFS == nil || math.Abs(*report.IntegratedLUFS+23) > 0.5 {
		t.Fatalf("integrated loudness %v, want -23 +/- 0.5", report.IntegratedLUFS)
	}
	if report.TruePeakDBTP == nil || *report.TruePeakDBTP > -1 {
		t.Fatalf("true peak %v, want at most -1", report.TruePeakDBTP)
	}
}

func TestDeclaredExportBeatsBuiltinPreset(t *testing.T) {
	source, err := os.ReadFile(deliveryScore)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	score := filepath.Join(dir, "song.cicada")
	text := string(source) + "\nexport streaming { loudness = -20LUFS true_peak = -1dBTP }\n"
	if err := os.WriteFile(score, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "declared.wav")
	result, code, stderr := deliveryRender(t, "render", score, "-o", out, "--bars", "2", "--tail", "0.5s", "--export", "streaming")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	report := measured(t, out)
	if report.IntegratedLUFS == nil || math.Abs(*report.IntegratedLUFS+20) > 0.5 {
		t.Fatalf("integrated loudness %v: the declared streaming export (-20) must win over the built-in (-14)", report.IntegratedLUFS)
	}
}

func TestUnknownExportNamesTheBuiltinPresets(t *testing.T) {
	out := filepath.Join(t.TempDir(), "x.wav")
	result, code, _ := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "1", "--export", "nonesuch")
	if code == 0 || result.Error == nil || result.Error.Code != "export_settings" {
		t.Fatalf("code %d error %+v", code, result.Error)
	}
	if !strings.Contains(result.Error.Message, "unknown export nonesuch") || !strings.Contains(result.Error.Message, "streaming") {
		t.Fatalf("message %q", result.Error.Message)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused export wrote a file")
	}
}

func TestCDPresetSetsRateAndBits(t *testing.T) {
	out := filepath.Join(t.TempDir(), "cd.wav")
	result, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "1", "--tail", "0.5s", "--export", "cd")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	report := measured(t, out)
	if report.SampleRate != 44100 || report.BitDepth != 16 {
		t.Fatalf("cd preset wrote %d Hz, %d bits", report.SampleRate, report.BitDepth)
	}
}

// wavSamples returns the 16-bit samples of a WAV, interleaved.
func wavSamples(t *testing.T, path string) []int16 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for at := 12; at+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[at+4:]))
		if string(data[at:at+4]) == "data" {
			payload := data[at+8 : at+8+size]
			out := make([]int16, len(payload)/2)
			for i := range out {
				out[i] = int16(binary.LittleEndian.Uint16(payload[2*i:]))
			}
			return out
		}
		at += 8 + size + size%2
	}
	t.Fatalf("%s has no data chunk", path)
	return nil
}

func TestFLACOutputHoldsTheSamplesOfTheWAV(t *testing.T) {
	dir := t.TempDir()
	args := []string{"--bars", "2", "--tail", "0.5s", "--bits", "16", "--export", "streaming"}
	wavOut, flacOut := filepath.Join(dir, "mix.wav"), filepath.Join(dir, "mix.flac")
	if _, code, stderr := deliveryRender(t, "render", deliveryScore, append([]string{"-o", wavOut}, args...)...); code != 0 {
		t.Fatalf("wav: %d %s", code, stderr)
	}
	result, code, stderr := deliveryRender(t, "render", deliveryScore, append([]string{"-o", flacOut, "--meta", "title=Night Drive", "--meta", "artist=Cicada"}, args...)...)
	if code != 0 || !result.OK {
		t.Fatalf("flac: %d %+v %s", code, result.Error, stderr)
	}
	noTemporaryFiles(t, dir)
	if len(result.Outputs) != 1 || result.Outputs[0].Format != "flac" || result.Outputs[0].Path != flacOut || result.Outputs[0].Metadata["title"] != "Night Drive" {
		t.Fatalf("outputs %+v", result.Outputs)
	}
	stream, err := flac.Open(flacOut)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	want := wavSamples(t, wavOut)
	var got []int16
	for {
		frame, err := stream.ParseNext()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < int(frame.BlockSize); i++ {
			for _, sub := range frame.Subframes {
				got = append(got, int16(sub.Samples[i]))
			}
		}
	}
	if len(got) != len(want) {
		t.Fatalf("flac holds %d samples, wav %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d: flac %d, wav %d", i, got[i], want[i])
		}
	}
	a, b := measured(t, wavOut), measured(t, flacOut)
	if *a.IntegratedLUFS != *b.IntegratedLUFS || *a.Frames != *b.Frames {
		t.Fatalf("measure: wav %v LUFS %d frames, flac %v LUFS %d frames", *a.IntegratedLUFS, *a.Frames, *b.IntegratedLUFS, *b.Frames)
	}
}

func TestFLACWithFloatBitsIsOutOfRange(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.flac")
	result, code, _ := deliveryRender(t, "render", deliveryScore, "-o", out, "--bits", "32", "--bars", "1")
	if code != 2 || result.Error == nil || result.Error.Code != "flag_out_of_range" || result.Error.Flag != "--bits" || result.Error.Value != "32" {
		t.Fatalf("code %d error %+v", code, result.Error)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused render wrote a file")
	}
	noTemporaryFiles(t, dir)
}

func TestWAVMetadataReadsBackAndStaysMeasurable(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	result, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "2", "--tail", "0.5s", "--export", "streaming",
		"--meta", "isrc=USRC17607839", "--meta", "title=Night Drive", "--meta", "originator=Cicada")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
	noTemporaryFiles(t, dir)
	if len(result.Outputs) != 1 || result.Outputs[0].Format != "wav" || result.Outputs[0].Metadata["isrc"] != "USRC17607839" {
		t.Fatalf("outputs %+v", result.Outputs)
	}
	meta, err := delivery.ReadBWF(out)
	if err != nil {
		t.Fatal(err)
	}
	if meta.ISRC != "USRC17607839" || meta.Title != "Night Drive" || meta.Originator != "Cicada" {
		t.Fatalf("bwf %+v", meta)
	}
	report := measured(t, out)
	if meta.LoudnessValue == nil || report.IntegratedLUFS == nil || math.Abs(*meta.LoudnessValue-*report.IntegratedLUFS) > 0.01 {
		t.Fatalf("bext loudness %v, measured %v", meta.LoudnessValue, report.IntegratedLUFS)
	}
	if meta.MaxTruePeakLevel == nil || report.TruePeakDBTP == nil || math.Abs(*meta.MaxTruePeakLevel-*report.TruePeakDBTP) > 0.01 {
		t.Fatalf("bext true peak %v, measured %v", meta.MaxTruePeakLevel, report.TruePeakDBTP)
	}
	// The metadata does not change the audio.
	plain := filepath.Join(dir, "plain.wav")
	if _, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", plain, "--bars", "2", "--tail", "0.5s", "--export", "streaming"); code != 0 {
		t.Fatalf("%d %s", code, stderr)
	}
	if !bytes.Equal(wavDataChunk(t, plain), wavDataChunk(t, out)) {
		t.Fatal("--meta changed the data chunk")
	}
}

func wavDataChunk(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for at := 12; at+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[at+4:]))
		if string(data[at:at+4]) == "data" {
			return data[at+8 : at+8+size]
		}
		at += 8 + size + size%2
	}
	t.Fatalf("%s has no data chunk", path)
	return nil
}

func TestBadMetaIsFlagOutOfRangeNamingTheKey(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		flag string
	}{
		"isrc":         {[]string{"--meta", "isrc=US-RC1-76-07839"}, "--meta isrc"},
		"unknown key":  {[]string{"--meta", "colour=blue"}, "--meta"},
		"not utf-8":    {[]string{"--meta", "title=\xff\xfe"}, "--meta title"},
		"too long":     {[]string{"--meta", "comment=" + strings.Repeat("a", maxMetaValueBytes+1)}, "--meta comment"},
		"bext ascii":   {[]string{"--meta", "originator=Café"}, "--meta originator"},
		"bext length":  {[]string{"--meta", "originator=" + strings.Repeat("a", 33)}, "--meta originator"},
		"time ref":     {[]string{"--meta", "time_reference=soon"}, "--meta time_reference"},
		"repeated key": {[]string{"--meta", "title=a", "--meta", "title=b"}, "--meta title"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "mix.wav")
			result, code, _ := deliveryRender(t, "render", deliveryScore, append([]string{"-o", out, "--bars", "1"}, tc.args...)...)
			if code != 2 || result.Error == nil || result.Error.Code != "flag_out_of_range" || result.Error.Flag != tc.flag {
				t.Fatalf("code %d error %+v", code, result.Error)
			}
			if _, err := os.Stat(out); err == nil {
				t.Fatal("a refused render wrote a file")
			}
			noTemporaryFiles(t, dir)
		})
	}
}

func TestUTF8MetaIsAllowedInFLAC(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.flac")
	result, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "1", "--tail", "0.5s", "--bits", "16", "--meta", "artist=Café Cicada")
	if code != 0 || !result.OK {
		t.Fatalf("code %d %+v\n%s", code, result.Error, stderr)
	}
}

func TestStemsTakeNoMeta(t *testing.T) {
	out := filepath.Join(t.TempDir(), "stems")
	result, code, _ := deliveryRender(t, "stems", deliveryScore, "-o", out, "--bars", "1", "--meta", "title=x")
	if code != 2 || result.Error == nil || result.Error.Code != "usage" {
		t.Fatalf("code %d error %+v", code, result.Error)
	}
}

func TestFailedRenderLeavesNoPartialFLAC(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.flac")
	// A true-peak ceiling that no gain reaches within the pass limit fails the
	// render after the work file exists.
	result, code, _ := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "1", "--tail", "0.5s", "--bits", "16", "--loudness", "-14", "--true-peak-max", "-200", "--meta", "title=x")
	if code == 0 || result.OK {
		t.Fatalf("an impossible ceiling rendered: %+v", result)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a failed render left a .flac")
	}
	noTemporaryFiles(t, dir)
}

func TestFailedMetaRenderKeepsAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	if err := os.WriteFile(out, []byte("earlier"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, code, _ := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "1", "--tail", "0.5s", "--loudness", "-14", "--true-peak-max", "-200", "--meta", "title=x")
	if code == 0 {
		t.Fatal("an impossible ceiling rendered")
	}
	if data, _ := os.ReadFile(out); string(data) != "earlier" {
		t.Fatalf("a failed render replaced the output: %q", data)
	}
	noTemporaryFiles(t, dir)
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

// A render without --meta and with a .wav name is the render it always was.
// The hashes below come from a binary built from the commit before the
// delivery work (b2ee8604, via git archive), run as
// `cicada render examples/first-song/main.cicada -o x.wav --bars 2 --tail 0.5s`
// (also with --bits 16). The same commit wrote the pinned stems of
// TestPlainStemsWriteTheBytesTheyAlwaysDid. The three mix hashes and the
// master stem were written again when the starter song's last bass note was held
// two steps (so that cicada prove measures its bass); the drums stem, which the
// change cannot reach, kept its hash.
func TestPlainWAVRenderIsUnchangedByDelivery(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"mix24.wav", nil, "473653eb19cfc14a5c20f81f5804a21caed367a8ac17737ff2e0b2c38ac23e88"},
		{"mix16.wav", []string{"--bits", "16"}, "937f63958d1a8ded928255516db24f73cdd3f3acb3a03897df097927b6501b4b"},
	} {
		out := filepath.Join(dir, c.name)
		result, code, stderr := deliveryRender(t, "render", firstSong, append([]string{"-o", out, "--bars", "2", "--tail", "0.5s"}, c.args...)...)
		if code != 0 || !result.OK {
			t.Fatalf("%s: code %d %+v\n%s", c.name, code, result.Error, stderr)
		}
		sum := fileHash(t, out)
		if got := hexString(sum[:]); got != c.want {
			t.Errorf("%s: sha256 %s, want %s (written before the delivery commit)", c.name, got, c.want)
		}
		if len(result.Outputs) != 1 || result.Outputs[0].Format != "" || result.Outputs[0].Metadata != nil {
			t.Fatalf("a plain render reports a delivery format: %+v", result.Outputs)
		}
	}
	// The text path writes the same bytes as the JSON path.
	text := filepath.Join(dir, "text.wav")
	if err := renderFile(mustScore(t, firstSong), text, render.Options{SampleRate: 48000, Bits: 24, Bars: 2, TailSec: 0.5, Block: 4096}, nil); err != nil {
		t.Fatal(err)
	}
	if sum := fileHash(t, text); hexString(sum[:]) != "473653eb19cfc14a5c20f81f5804a21caed367a8ac17737ff2e0b2c38ac23e88" {
		t.Error("the text path wrote different bytes")
	}
}

func mustScore(t *testing.T, path string) *notation.Score {
	t.Helper()
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	return inspection.score
}

func TestMeasurePresetAddsItsChecks(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	if _, code, stderr := deliveryRender(t, "render", deliveryScore, "-o", out, "--bars", "2", "--tail", "0.5s", "--export", "streaming"); code != 0 {
		t.Fatalf("%d %s", code, stderr)
	}
	code, doc, _ := runMeasure(t, "--json", "--preset", "streaming", out)
	if code != 0 || !doc.OK || len(doc.Files) != 1 {
		t.Fatalf("streaming: code %d %+v", code, doc)
	}
	names := map[string]bool{}
	for _, c := range doc.Files[0].Checks {
		names[c.Name] = c.Pass
	}
	if !names["integrated_lufs"] || !names["true_peak_dbtp"] {
		t.Fatalf("checks %v", names)
	}
	// The same file fails the EBU level, and --lufs overrides the preset's.
	if code, doc, _ := runMeasure(t, "--json", "--preset", "ebu-r128", out); code != 1 || doc.OK {
		t.Fatalf("ebu-r128: code %d ok %v", code, doc.OK)
	}
	if code, doc, _ := runMeasure(t, "--json", "--preset", "ebu-r128", "--lufs", "-14", out); code != 0 || !doc.OK {
		t.Fatalf("ebu-r128 with --lufs -14: code %d ok %v", code, doc.OK)
	}
	// cd checks the rate and the depth.
	code, doc, _ = runMeasure(t, "--json", "--preset", "cd", out)
	if code != 1 {
		t.Fatalf("a 48 kHz 24-bit file passed the cd preset: %+v", doc.Files[0].Checks)
	}
	failed := map[string]bool{}
	for _, c := range doc.Files[0].Checks {
		if !c.Pass {
			failed[c.Name] = true
		}
	}
	if !failed["sample_rate"] || !failed["bit_depth"] {
		t.Fatalf("failed checks %v", failed)
	}
	if code, _, stderr := runMeasure(t, "--preset", "nonesuch", out); code != 2 || !strings.Contains(stderr, "streaming") {
		t.Fatalf("unknown preset: code %d %q", code, stderr)
	}
}
