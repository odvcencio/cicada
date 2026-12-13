package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/internal/wavmeter"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

// clipToneFrames is the length of the test recording: 2 s at 48 kHz.
const clipToneFrames = 96000

// clipProject makes a project folder with a 16-bit mono WAV holding a 1 kHz
// sine at amplitude 0.25 for the first second and 0.5 for the second, and a
// score with one clip over each second.
func clipProject(t *testing.T) (dir, score string) {
	t.Helper()
	dir = t.TempDir()
	data := testwav.Bytes(48000, 1, 16, clipToneFrames, 1)
	for i := 0; i < clipToneFrames; i++ {
		amp := 0.25
		if i >= 48000 {
			amp = 0.5
		}
		v := int16(math.Round(amp * 32767 * math.Sin(2*math.Pi*1000*float64(i)/48000)))
		binary.LittleEndian.PutUint16(data[44+2*i:], uint16(v))
	}
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audio", "tone.wav"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	score = filepath.Join(dir, "main.cicada")
	body := "cicada 2\ntempo 120\n" + clipAssetLine(data) + `
clip quiet tone { start = 0frames end = 48000frames }
clip loud tone { start = 48000frames end = 96000frames gain = -2dB }
clip blip tone { start = 0frames end = 4800frames }
track vox audio {}
arrange {
  place one vox quiet { at = @1.1.1 length = 1bar }
}
`
	if err := os.WriteFile(score, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, score
}

func clipAssetLine(data []byte) string {
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	return `asset tone "audio/tone.wav" { sha256 = "` + sum + `" format = wav frames = 96000 rate = 48000Hz channels = 1 }`
}

func runClip(t *testing.T, args ...string) (clipNormalizeDocument, int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := clipCommand(append([]string{"normalize", "--json"}, args...), &stdout, &stderr)
	var doc clipNormalizeDocument
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("clip normalize --json stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if doc.Schema != clipNormalizeSchema {
		t.Fatalf("schema %q", doc.Schema)
	}
	return doc, code, stderr.String()
}

func TestClipNormalizePreviewsThenWrites(t *testing.T) {
	_, score := clipProject(t)
	original, _ := os.ReadFile(score)
	doc, code, _ := runClip(t, score, "quiet", "--true-peak", "-1")
	if code != 0 || !doc.OK || doc.Written || doc.Mode != "truepeak" || doc.Clip != "quiet" {
		t.Fatalf("preview: code %d %+v", code, doc)
	}
	// An amplitude of 0.25 is -12.04 dBFS, so the gain to -1 dBTP is about 11.04 dB.
	if doc.Measured == nil || math.Abs(*doc.Measured+12.04) > 0.1 || doc.GainDB == nil || math.Abs(*doc.GainDB-11.04) > 0.1 || !strings.Contains(doc.Diff, "gain") {
		t.Fatalf("preview document %+v", doc)
	}
	if after, _ := os.ReadFile(score); !bytes.Equal(after, original) {
		t.Fatal("a preview changed the score")
	}
	written, code, _ := runClip(t, score, "quiet", "--true-peak", "-1", "--write")
	if code != 0 || !written.OK || !written.Written || written.Revision == "" || written.Revision == doc.Revision {
		t.Fatalf("write: code %d %+v (preview revision %q)", code, written, doc.Revision)
	}
	after, _ := os.ReadFile(score)
	if bytes.Equal(after, original) || !strings.Contains(string(after), "gain = 11.") && !strings.Contains(string(after), "gain=11.") {
		t.Fatalf("the score was not written:\n%s", after)
	}
	if check, err := runCheckJSON(t, score); err != nil || !check.Valid {
		t.Fatalf("check after normalize: %v %+v", err, check)
	}
}

func TestClipNormalizeLUFSAndRefusals(t *testing.T) {
	_, score := clipProject(t)
	doc, code, _ := runClip(t, score, "loud", "--lufs", "-16")
	if code != 0 || doc.Mode != "lufs" || doc.Measured == nil {
		t.Fatalf("lufs: code %d %+v", code, doc)
	}
	short, code, _ := runClip(t, score, "blip", "--lufs", "-16")
	if code != 1 || short.OK || short.Error == nil || short.Error.Code != "region_too_short" {
		t.Fatalf("a 100 ms region: code %d %+v", code, short)
	}
	// True peak reads a short region.
	if _, code, _ := runClip(t, score, "blip", "--true-peak", "-1"); code != 0 {
		t.Fatalf("true peak of a short region: code %d", code)
	}
	unknown, code, _ := runClip(t, score, "nobody", "--lufs", "-16")
	if code != 1 || unknown.Error == nil || unknown.Error.Code != "unknown_clip" {
		t.Fatalf("unknown clip: code %d %+v", code, unknown)
	}
	// A gain past +24 dB is the intent's refusal, with its reason.
	far, code, _ := runClip(t, score, "quiet", "--true-peak", "20")
	if code != 1 || far.Error == nil || far.Error.Reason != "gain_out_of_range" {
		t.Fatalf("gain out of range: code %d %+v", code, far)
	}
	missing, code, _ := runClip(t, filepath.Join(t.TempDir(), "none.cicada"), "quiet", "--lufs", "-16")
	if code != 1 || missing.Error == nil || missing.Error.Code != "read" {
		t.Fatalf("missing score: code %d %+v", code, missing)
	}
}

func TestClipNormalizeUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nope"},
		{"normalize", "main.cicada", "quiet"},
		{"normalize", "main.cicada", "quiet", "--lufs", "-16", "--true-peak", "-1"},
		{"normalize", "main.cicada", "--lufs", "-16"},
		{"normalize", "main.cicada", "quiet", "--lufs", "loud"},
		{"normalize", "main.cicada", "quiet", "--lufs", "-16", "--bogus"},
	} {
		var stdout, stderr bytes.Buffer
		if code := clipCommand(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage: cicada clip normalize") {
			t.Errorf("%v: code %d stderr %q", args, code, stderr.String())
		}
		var withJSON bytes.Buffer
		if code := clipCommand(append(append([]string(nil), args...), "--json"), &withJSON, &bytes.Buffer{}); code != 2 {
			t.Errorf("%v --json: code %d", args, code)
		}
		var doc clipNormalizeDocument
		if err := json.Unmarshal(withJSON.Bytes(), &doc); err != nil || doc.Error == nil || doc.Error.Code != "usage" {
			t.Errorf("%v --json: %v %s", args, err, withJSON.String())
		}
	}
}

// renderClipScore renders the score to a WAV file and returns its path.
func renderClipScore(t *testing.T, dir, score string) string {
	t.Helper()
	source, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	parsed, ds := notation.Parse(source)
	if parsed == nil {
		t.Fatal(ds)
	}
	var wav bytes.Buffer
	if _, err := render.WAV(parsed, render.Options{AssetRoot: dir, Bits: 32, Block: 128, TailSec: .05}, &wav); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "mix.wav")
	if err := os.WriteFile(out, wav.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClipNormalizeThenRenderMeetsTheTarget(t *testing.T) {
	dir, score := clipProject(t)
	// The clip plays alone on one track: a one-second clip at 120 bpm is one
	// bar of two, so the whole placement is the region.
	before, err := wavmeter.MeasureFile(renderClipScore(t, dir, score))
	if err != nil || before.TruePeakDBTP == nil {
		t.Fatalf("render before: %v %+v", err, before)
	}
	doc, code, _ := runClip(t, score, "quiet", "--true-peak", "-6", "--write")
	if code != 0 || !doc.OK || !doc.Written {
		t.Fatalf("normalize: code %d %+v", code, doc)
	}
	after, err := wavmeter.MeasureFile(renderClipScore(t, dir, score))
	if err != nil || after.TruePeakDBTP == nil {
		t.Fatalf("render after: %v %+v", err, after)
	}
	// The mix chain sets how far the track sits from the file's level; the
	// edit must move the rendered level by exactly the gain it wrote.
	moved := *after.TruePeakDBTP - *before.TruePeakDBTP
	if math.Abs(moved-*doc.GainDB) > 0.1 {
		t.Fatalf("the render moved %.3f dB; the gain written is %.2f dB", moved, *doc.GainDB)
	}
	// And the file's own region now measures the target at the written gain.
	if math.Abs(*doc.Measured+*doc.GainDB+6) > 0.01 {
		t.Fatalf("measured %.3f plus gain %.2f is not -6", *doc.Measured, *doc.GainDB)
	}
}

// renderedSamples reads a rendered 32-bit float WAV as interleaved samples.
func renderedSamples(t *testing.T, path string) []float32 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := audioasset.ReadWAVHeader(bytes.NewReader(data))
	if err != nil || h.Encoding != "float" || h.BitDepth != 32 {
		t.Fatalf("rendered header %+v: %v", h, err)
	}
	n := int(h.Frames) * h.Channels
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[int(h.DataOffset)+4*i:]))
	}
	return out
}

func TestSplitClipOnAudioRendersTheSameWithinATolerance(t *testing.T) {
	dir, score := clipProject(t)
	whole := renderedSamples(t, renderClipScore(t, dir, score))
	// Beat 2 of a 120 bpm score is 24000 frames in: half of the one-second clip.
	source, _ := os.ReadFile(score)
	pre, perr := fillWritePreconditions(score, source)
	if perr != nil {
		t.Fatal(perr)
	}
	env := edits.Envelope{Version: edits.EnvelopeVersion, RequestID: pre.RequestID, Revision: pre.Revision, SourceRevision: pre.SourceRevision, Generation: pre.Generation, Author: "cli", Intents: []edits.Intent{&edits.SplitClip{Entity: "placement:one", AtTick: 960}}}
	if _, err := runApplyEnvelope(score, env, true, "", "", nil); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(score)
	if !strings.Contains(string(written), "place one-2 vox quiet") || !strings.Contains(string(written), "offset = 24000frames") {
		t.Fatalf("split score:\n%s", written)
	}
	split := renderedSamples(t, renderClipScore(t, dir, score))
	if len(split) != len(whole) {
		t.Fatalf("the split render has %d samples, the whole has %d", len(split), len(whole))
	}
	worst, at := 0.0, 0
	for i := range whole {
		if d := math.Abs(float64(split[i] - whole[i])); d > worst {
			worst, at = d, i
		}
	}
	t.Logf("largest difference %.9f", worst)
	if worst > 1e-3 {
		t.Fatalf("the halves differ from the whole by %.6f at sample %d", worst, at)
	}
	// The cut leaves no click: the loudest step between neighbouring samples
	// around it is no more than the whole's.
	step := func(x []float32) float64 {
		m := 0.0
		for i := 24000 - 5; i < 24000+5; i++ {
			m = math.Max(m, math.Abs(float64(x[2*(i+1)]-x[2*i]))) // the left channel
		}
		return m
	}
	if step(split) > step(whole)+1e-3 {
		t.Fatalf("a step of %.5f at the cut; the whole has %.5f", step(split), step(whole))
	}
}

func TestClipNormalizeRefusesAScoreWithErrors(t *testing.T) {
	dir, score := clipProject(t)
	// A replaced asset file no longer matches the score's SHA-256.
	other := testwav.Bytes(48000, 1, 16, clipToneFrames, 2)
	if err := os.WriteFile(filepath.Join(dir, "audio", "tone.wav"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(score)
	doc, code, _ := runClip(t, score, "quiet", "--true-peak", "-1", "--write")
	if code != 1 || doc.OK || doc.Error == nil || doc.Error.Code != "invalid_score" || !strings.Contains(doc.Error.Message, "CICADA-") || doc.Measured != nil {
		t.Fatalf("code %d %+v", code, doc)
	}
	if after, _ := os.ReadFile(score); !bytes.Equal(after, before) {
		t.Fatal("the score changed")
	}
}

func TestClipNormalizeSaysWhenNothingChanges(t *testing.T) {
	_, score := clipProject(t)
	if _, code, _ := runClip(t, score, "quiet", "--true-peak", "-1", "--write"); code != 0 {
		t.Fatal("first normalize failed")
	}
	doc, code, _ := runClip(t, score, "quiet", "--true-peak", "-1")
	if code != 0 || !doc.OK || !doc.Unchanged || doc.Written {
		t.Fatalf("code %d %+v", code, doc)
	}
	var stdout, stderr bytes.Buffer
	if code := clipCommand([]string{"normalize", score, "quiet", "--true-peak", "-1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "nothing changed") || strings.Contains(stdout.String(), "preview only") {
		t.Fatalf("text output %q", stdout.String())
	}
}

func TestSplitClipOnAudioAtAnotherRateStaysWithinASourceFrame(t *testing.T) {
	dir := t.TempDir()
	const rate, frames = 44100, 44100
	data := testwav.Bytes(rate, 1, 16, frames, 1)
	for i := 0; i < frames; i++ {
		v := int16(math.Round(0.25 * 32767 * math.Sin(2*math.Pi*200*float64(i)/rate)))
		binary.LittleEndian.PutUint16(data[44+2*i:], uint16(v))
	}
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audio", "tone.wav"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	score := filepath.Join(dir, "main.cicada")
	body := "cicada 2\ntempo 121\n" + fmt.Sprintf(`asset tone "audio/tone.wav" { sha256 = "%x" format = wav frames = %d rate = %dHz channels = 1 }`, sha256.Sum256(data), frames, rate) +
		"\nclip c tone { start = 0frames end = 44100frames }\ntrack vox audio {}\narrange {\n  place one vox c { at = @1.1.1 length = 1bar }\n}\n"
	if err := os.WriteFile(score, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	whole := renderedSamples(t, renderClipScore(t, dir, score))
	source, _ := os.ReadFile(score)
	pre, perr := fillWritePreconditions(score, source)
	if perr != nil {
		t.Fatal(perr)
	}
	env := edits.Envelope{Version: edits.EnvelopeVersion, RequestID: pre.RequestID, Revision: pre.Revision, SourceRevision: pre.SourceRevision, Generation: pre.Generation, Author: "cli", Intents: []edits.Intent{&edits.SplitClip{Entity: "placement:one", AtTick: 960}}}
	result, err := runApplyEnvelope(score, env, true, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !(len(result.labels) == 1 && strings.Contains(result.labels[0], "asset is 44100 Hz")) {
		t.Fatalf("labels %q do not warn about the rate", result.labels)
	}
	split := renderedSamples(t, renderClipScore(t, dir, score))
	if len(split) != len(whole) {
		t.Fatalf("%d samples, want %d", len(split), len(whole))
	}
	// One source frame of this tone moves the signal by at most this much.
	bound := 2 * math.Pi * 200 / rate * 0.25 * 1.05
	worst := 0.0
	for i := range whole {
		worst = math.Max(worst, math.Abs(float64(split[i]-whole[i])))
	}
	t.Logf("largest difference %.6f, bound %.6f", worst, bound)
	if worst > bound {
		t.Fatalf("the halves differ from the whole by %.6f, more than one source frame (%.6f)", worst, bound)
	}
}
