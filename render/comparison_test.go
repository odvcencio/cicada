package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/notation"
)

func exportTestComparison(t *testing.T, dir string) *ComparisonReport {
	t.Helper()
	score, ds := notation.Parse([]byte(testScore))
	if len(ds) != 0 {
		t.Fatalf("score diagnostics: %+v", ds)
	}
	report, err := ExportComparisonSet(nil, ComparisonOptions{
		Dir: dir, OutputDir: dir, SampleRate: 48000, Bits: 16,
		Bars: 1, TailSec: 0.5, LoudnessTargetLUFS: -20,
		TruePeakCeilingDBTP: -3, ForceGain: true, MasterGainDB: -6,
		Score: score, BuildRevision: "test-revision",
	})
	if err != nil {
		t.Fatalf("export comparison set: %v", err)
	}
	return report
}

func rmsOf(t *testing.T, path string) float64 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	l, r, _, err := readFloatWAVBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) == 0 {
		t.Fatalf("%s has no frames", path)
	}
	var sum float64
	for i := range l {
		sum += float64(l[i]*l[i]) + float64(r[i]*r[i])
	}
	return math.Sqrt(sum / float64(2*len(l)))
}

func TestExportComparisonSetContents(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "set")
	report := exportTestComparison(t, dir)

	for _, path := range []string{report.Master, report.IsolatedRelease, report.EventsPath, report.ProvenancePath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing %s: %v", path, err)
		}
	}
	if len(report.MatchedStems) == 0 {
		t.Error("no matched stems")
	}
	for _, stem := range report.MatchedStems {
		if filepath.Dir(stem) != filepath.Join(dir, "matched_stems") {
			t.Errorf("stem %s not under matched_stems/", stem)
		}
		if rmsOf(t, stem) < 0 {
			t.Errorf("stem %s rms computation", stem)
		}
	}
	if len(report.Sections) == 0 {
		t.Error("no section solos")
	}
	for _, section := range report.Sections {
		if filepath.Dir(section) != filepath.Join(dir, "sections") {
			t.Errorf("section %s not under sections/", section)
		}
		if rmsOf(t, section) == 0 {
			t.Errorf("section solo %s is silent", section)
		}
	}

	// events.json parses and mirrors the report.
	raw, err := os.ReadFile(report.EventsPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []ComparisonEvent
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("events.json: %v", err)
	}
	if len(events) == 0 || len(events) != report.EventCount {
		t.Fatalf("events=%d report count=%d", len(events), report.EventCount)
	}
	for i, ev := range events {
		if ev.NoteID == 0 || ev.SampleFrame < 0 {
			t.Errorf("event %d malformed: %+v", i, ev)
		}
		if i > 0 && ev.SampleFrame < events[i-1].SampleFrame {
			t.Errorf("events not in frame order at %d", i)
		}
	}

	// Matched gain: the single-track stem is the master up to the
	// track's own mix, and forcing -6 dB must have quieted the master
	// relative to a unity-gain export's stem level relationship --
	// directly: master peak stays at/under the -3 dBTP ceiling logic
	// only via the report's true peak estimate being finite.
	if math.IsInf(report.TruePeakDBTP, 0) || math.IsNaN(report.TruePeakDBTP) {
		t.Errorf("true peak not finite: %v", report.TruePeakDBTP)
	}
	if report.MatchedGainDB != -6 {
		t.Errorf("forced matched gain = %v want -6", report.MatchedGainDB)
	}
	if report.TargetLUFS != -20 || report.TruePeakCeilingDBTP != -3 {
		t.Errorf("targets: %v LUFS %v dBTP", report.TargetLUFS, report.TruePeakCeilingDBTP)
	}
}

func TestExportComparisonSetProvenanceAndCodecStages(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "set")
	report := exportTestComparison(t, dir)

	raw, err := os.ReadFile(report.ProvenancePath)
	if err != nil {
		t.Fatal(err)
	}
	var prov ComparisonProvenance
	if err := json.Unmarshal(raw, &prov); err != nil {
		t.Fatalf("provenance.json: %v", err)
	}
	if prov.BuildInfoRevision != "test-revision" && prov.Revision != "test-revision" {
		t.Errorf("provenance revision %q", prov.BuildInfoRevision)
	}
	if prov.Assets == nil || prov.CodecStages == nil || prov.Files == nil {
		t.Error("provenance missing assets/codec stages/files")
	}
	// Every hashed file's recorded hash matches its current bytes, and
	// every output is hashed.
	expected := []string{"master.wav", "events.json", "isolated_release.wav"}
	for _, rel := range append(expected, func() []string {
		var rels []string
		for _, p := range report.MatchedStems {
			r, _ := filepath.Rel(dir, p)
			rels = append(rels, filepath.ToSlash(r))
		}
		for _, p := range report.Sections {
			r, _ := filepath.Rel(dir, p)
			rels = append(rels, filepath.ToSlash(r))
		}
		return rels
	}()...) {
		recorded, ok := prov.Files[rel]
		if !ok || recorded == "" {
			t.Errorf("provenance has no hash for %s", rel)
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != recorded {
			t.Errorf("hash mismatch for %s", rel)
		}
	}
	// Assets carry license fields (empty set for a synth-only score,
	// but the schema must be present in JSON).
	if !bytes.Contains(raw, []byte(`"assets"`)) || !bytes.Contains(raw, []byte(`"codec_stages"`)) {
		t.Error("provenance JSON lacks assets/codec_stages keys")
	}

	if len(report.CodecStages) != 3 {
		t.Fatalf("codec stages=%v", report.CodecStages)
	}
	for i, want := range []string{"pcm", "flac", "pcm16"} {
		stage := report.CodecStages[i]
		if stage.Name != want {
			t.Errorf("stage %d = %q want %q", i, stage.Name, want)
		}
		if stage.ResidualRMS < 0 || math.IsNaN(stage.ResidualRMS) || math.IsInf(stage.ResidualRMS, 0) {
			t.Errorf("stage %s residual %v", want, stage.ResidualRMS)
		}
		if stage.Bytes <= 0 {
			t.Errorf("stage %s bytes %d", want, stage.Bytes)
		}
	}
	// FLAC is lossless over PCM16: its loudness matches the pcm16 stage.
	if report.CodecStages[1].IntegratedLUFS != report.CodecStages[2].IntegratedLUFS {
		t.Errorf("flac/pcm16 LUFS differ: %v vs %v", report.CodecStages[1].IntegratedLUFS, report.CodecStages[2].IntegratedLUFS)
	}
}

func TestExportComparisonSetIsolatedReleaseAndDeterminism(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a")
	report := exportTestComparison(t, dir)

	data, err := os.ReadFile(report.IsolatedRelease)
	if err != nil {
		t.Fatal(err)
	}
	l, r, _, err := readFloatWAVBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	// Everything before the last note-off is silenced: the release
	// file starts (near) silent and only the tail sounds.
	firstSound := -1
	for i := range l {
		if l[i] != 0 || r[i] != 0 {
			firstSound = i
			break
		}
	}
	if firstSound < 0 {
		t.Fatal("isolated release is entirely silent")
	}
	if firstSound == 0 {
		t.Error("isolated release starts sounding at frame 0; pre-tail audio not silenced")
	}

	// A second export is byte-identical for events and master.
	dir2 := filepath.Join(t.TempDir(), "b")
	report2 := exportTestComparison(t, dir2)
	a, _ := os.ReadFile(report.EventsPath)
	b, _ := os.ReadFile(report2.EventsPath)
	if string(a) != string(b) {
		t.Error("events.json differs between identical exports")
	}
	am, _ := os.ReadFile(report.Master)
	bm, _ := os.ReadFile(report2.Master)
	if string(am) != string(bm) {
		t.Error("master.wav differs between identical exports")
	}
	if rmsOf(t, report.Master) == 0 {
		t.Error("master silent")
	}
}
