package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/project"
)

func captureImportResult(t *testing.T, body []byte) struct {
	Take           string         `json:"take"`
	CaptureID      string         `json:"captureId"`
	CaptureReceipt captureReceipt `json:"captureReceipt"`
	Error          string         `json:"error"`
} {
	t.Helper()
	var result struct {
		Take           string         `json:"take"`
		CaptureID      string         `json:"captureId"`
		CaptureReceipt captureReceipt `json:"captureReceipt"`
		Error          string         `json:"error"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCaptureReceiptReserveDigestAndBounds(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	if validCaptureID("") || validCaptureID(strings.Repeat("a", 129)) || validCaptureID("../escape") || validCaptureID("has space") {
		t.Fatal("capture id bounds accepted an invalid id")
	}
	if !validCaptureID("take-1234-abcd") {
		t.Fatal("capture id bounds refused a browser take id")
	}
	take := browserTakeFixture(t)
	digest, err := captureContentDigest("vox", "main", take)
	if err != nil || digest == "" {
		t.Fatalf("digest: %q %v", digest, err)
	}
	changed := browserTakeFixture(t)
	binary.LittleEndian.PutUint32(changed.PCM, math.Float32bits(.5))
	changedDigest, err := captureContentDigest("vox", "main", changed)
	if err != nil || changedDigest == digest {
		t.Fatal("digest did not change with content")
	}
	receipt := &captureReceipt{Schema: captureReceiptSchema, CaptureID: "capture-unit-1", Digest: digest, ContentDigest: digest,
		Status: captureReceiptReserved, Revision: studioRevision([]byte(audioTakeScore)), Track: "vox", Scene: "main"}
	stored, err := s.reserveCaptureReceipt(receipt)
	if err != nil || stored.Digest != digest || stored.Status != captureReceiptReserved {
		t.Fatalf("reserve: %+v %v", stored, err)
	}
	again, err := s.loadCaptureReceipt("capture-unit-1")
	if err != nil || again == nil || again.Digest != digest {
		t.Fatalf("durable receipt reload: %+v %v", again, err)
	}
	if _, err := s.reserveCaptureReceipt(&captureReceipt{CaptureID: "capture-unit-1", Digest: changedDigest, ContentDigest: changedDigest, Status: captureReceiptReserved, Track: "vox", Scene: "main"}); err == nil {
		t.Fatal("reused capture id with different digest was reserved")
	}
}

func TestCaptureReceiptLostResponseRetryIsOneCommitOneUndo(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	edit := browserImportEdit(t, s, "capture-lost-response-1")
	response := studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusOK {
		t.Fatalf("first import: %d %s", response.Code, response.Body)
	}
	first := captureImportResult(t, response.Body.Bytes())
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// The response is lost; the client repeats the identical request.
	response = studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusOK {
		t.Fatalf("retry import: %d %s", response.Code, response.Body)
	}
	retry := captureImportResult(t, response.Body.Bytes())
	if retry.Take != first.Take || retry.CaptureReceipt.JournalID != first.Take || retry.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("retry did not return the committed journal take: %+v vs %+v", retry, first)
	}
	if takes := s.takes.Takes(); len(takes) != 1 {
		t.Fatalf("retry began a second take: %+v", takes)
	}
	afterRetry, err := os.ReadFile(s.path)
	if err != nil || string(afterRetry) != string(committed) {
		t.Fatal("retry changed the committed source")
	}
	response = studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(committed)})
	if response.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", response.Code, response.Body)
	}
	undone, err := os.ReadFile(s.path)
	if err != nil || string(undone) != audioTakeScore {
		t.Fatal("one Undo did not restore the pre-import source")
	}
}

func TestCaptureReceiptDifferentDataRefused(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-reuse-1"))
	if response.Code != http.StatusOK {
		t.Fatalf("first import: %d %s", response.Code, response.Body)
	}
	first := captureImportResult(t, response.Body.Bytes())
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	edit := browserImportEdit(t, s, "capture-reuse-1")
	binary.LittleEndian.PutUint32(edit.Capture.PCM, math.Float32bits(.5))
	edit.Revision = studioRevision([]byte(audioTakeScore))
	response = studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusConflict {
		t.Fatalf("reused id with different data: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take != first.Take || result.CaptureReceipt.JournalID != first.Take || !strings.Contains(result.Error, "different content") {
		t.Fatalf("409 did not keep the existing ID or name the refusal: %+v", result)
	}
	if takes := s.takes.Takes(); len(takes) != 1 {
		t.Fatalf("refusal began a second take: %+v", takes)
	}
	now, err := os.ReadFile(s.path)
	if err != nil || string(now) != string(committed) {
		t.Fatal("refusal changed the committed source")
	}
}

func TestCaptureReceiptRefusalsBeforeBegin(t *testing.T) {
	t.Run("new id needs source receipt", func(t *testing.T) {
		s := newTakeStudio(t, t.TempDir())
		edit := browserImportEdit(t, s, "capture-nosource-1")
		edit.SourceRevision = ""
		ws := cic24c3Workspace(t, s.routes())
		raw, err := json.Marshal(edit)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		delete(body, "source_revision")
		body["request_id"] = cic24c1ID(t)
		body["generation"] = ws["generation"]
		response := cic24c3CallRaw(t, s.routes(), "/api/takes", body)
		if (response.Code != http.StatusBadRequest && response.Code != http.StatusUnprocessableEntity) || !strings.Contains(response.Body.String(), "source_revision") {
			t.Fatalf("missing source receipt: %d %s", response.Code, response.Body)
		}
		if takes := s.takes.Takes(); len(takes) != 0 {
			t.Fatalf("take began without a source receipt: %+v", takes)
		}
		if _, err := s.loadCaptureReceipt("capture-nosource-1"); err != nil {
			t.Fatal(err)
		} else if receipt, _ := s.loadCaptureReceipt("capture-nosource-1"); receipt != nil {
			t.Fatal("receipt reserved without a source receipt")
		}
	})
	t.Run("unbounded id", func(t *testing.T) {
		s := newTakeStudio(t, t.TempDir())
		response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, strings.Repeat("a", 200)))
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("oversized capture id: %d %s", response.Code, response.Body)
		}
		if takes := s.takes.Takes(); len(takes) != 0 {
			t.Fatalf("take began with an unbounded id: %+v", takes)
		}
	})
	t.Run("nonfinite samples", func(t *testing.T) {
		s := newTakeStudio(t, t.TempDir())
		edit := browserImportEdit(t, s, "capture-nonfinite-1")
		binary.LittleEndian.PutUint32(edit.Capture.PCM, math.Float32bits(float32(math.NaN())))
		response := studioCall(t, s.routes(), "/api/takes", edit)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "non-finite") {
			t.Fatalf("nonfinite import: %d %s", response.Code, response.Body)
		}
		if takes := s.takes.Takes(); len(takes) != 0 {
			t.Fatalf("take began with nonfinite samples: %+v", takes)
		}
	})
}

// writeFixtureJournalTake performs the journal half of an import (begin,
// write all blocks including the trailing invalid interval, finalize,
// publish) without committing the source, as an interrupted import leaves it.
func writeFixtureJournalTake(t *testing.T, s *studio, take *studioBrowserTake) string {
	t.Helper()
	id, err := s.takes.Begin("vox", "main", studioRevision([]byte(audioTakeScore)), take.Rate, take.Channels)
	if err != nil {
		t.Fatal(err)
	}
	cursor := uint64(0)
	for _, block := range take.Blocks {
		pcm := make([][]float32, take.Channels)
		for ch := range pcm {
			pcm[ch] = make([]float32, block.Timing.Frames)
			for frame := range pcm[ch] {
				at := block.Offset + (frame*take.Channels+ch)*4
				pcm[ch][frame] = math.Float32frombits(binary.LittleEndian.Uint32(take.PCM[at:]))
			}
		}
		record := capture.RecordedBlock{Timing: block.Timing, RawFrame: block.RawFrame, Placement: capture.Place(block.Timing)}
		if err := s.takes.Write(id, record, pcm); err != nil {
			t.Fatal(err)
		}
		cursor = block.RawFrame + uint64(block.Timing.Frames)
	}
	last := take.Blocks[len(take.Blocks)-1]
	for cursor < take.RawFrames {
		frames := int(min(uint64(2048), take.RawFrames-cursor))
		b := last.Timing
		b.EngineFrame += int64(cursor - last.RawFrame)
		b.DeviceFrame += cursor - last.RawFrame
		b.Frames, b.Period, b.GapFrames, b.Flags = frames, frames, 0, capture.InvalidBlock
		pcm := make([][]float32, take.Channels)
		for ch := range pcm {
			pcm[ch] = make([]float32, frames)
		}
		if err := s.takes.Write(id, capture.RecordedBlock{Timing: b, RawFrame: cursor, Placement: capture.Place(b)}, pcm); err != nil {
			t.Fatal(err)
		}
		cursor += uint64(frames)
	}
	if err := s.takes.Finalize(id, true); err != nil {
		t.Fatal(err)
	}
	if err := s.takes.Publish(id); err != nil {
		t.Fatal(err)
	}
	return id
}

func reopenTakeStudio(t *testing.T, s *studio) *studio {
	t.Helper()
	path := s.path
	s.transport.close()
	if err := s.takes.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.openTakes(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.transport.close(); reopened.takes.Close() })
	return reopened
}

func TestCaptureReceiptRestartBeforeCommitReusesJournal(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-restart-before-1"
	journalID := writeFixtureJournalTake(t, s, take)
	digest, err := captureContentDigest("vox", "main", take)
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserveCaptureReceipt(&captureReceipt{Schema: captureReceiptSchema, CaptureID: take.CaptureID, Digest: digest, ContentDigest: digest,
		JournalID: journalID, Status: captureReceiptReserved, Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, s.path), Track: "vox", Scene: "main"}); err != nil {
		t.Fatal(err)
	}
	s = reopenTakeStudio(t, s)
	edit := browserImportEdit(t, s, "capture-restart-before-1")
	response := studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusOK {
		t.Fatalf("retry after restart before commit: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take != journalID || result.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("restart retry did not reuse the journal take: %+v want %s", result, journalID)
	}
	if takes := s.takes.Takes(); len(takes) != 1 || takes[0].Stage != takejournal.Committed {
		t.Fatalf("restart retry left takes uncommitted: %+v", takes)
	}
}

func TestCaptureReceiptRestartAfterCommit(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-restart-after-1"))
	if response.Code != http.StatusOK {
		t.Fatalf("import: %d %s", response.Code, response.Body)
	}
	first := captureImportResult(t, response.Body.Bytes())
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	s = reopenTakeStudio(t, s)
	receipt, err := s.loadCaptureReceipt("capture-restart-after-1")
	if err != nil || receipt == nil || receipt.Status != captureReceiptCommitted || receipt.JournalID != first.Take {
		t.Fatalf("receipt did not survive restart: %+v %v", receipt, err)
	}
	response = studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-restart-after-1"))
	// browserImportEdit re-reads the committed source, so this retry carries
	// the after revision; the durable receipt still identifies the one take.
	if response.Code != http.StatusOK {
		t.Fatalf("retry after restart after commit: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take != first.Take {
		t.Fatalf("retry after commit began another take: %+v want %s", result.Take, first.Take)
	}
	if takes := s.takes.Takes(); len(takes) != 1 {
		t.Fatalf("takes after restart retry: %+v", takes)
	}
	now, err := os.ReadFile(s.path)
	if err != nil || string(now) != string(committed) {
		t.Fatal("retry after commit changed the source")
	}
}

func TestCaptureReceiptChangedImportedSourceRetainsConflict(t *testing.T) {
	dir := t.TempDir()
	part := "pattern pulse notes steps=4 { 1 . 5 . }\n"
	source := strings.Replace(audioTakeScore, "pattern pulse acid", "pattern pulse notes", 1)
	source = strings.Replace(source, part, "", 1)
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	patterns := filepath.Join(dir, "patterns.cicada")
	if err := os.WriteFile(patterns, []byte(part), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cicada.mod"), []byte("project recording\ncicada 2\nentry \"main.cicada\"\nsource \"patterns.cicada\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	pins, _, err := sources.UpdateLibraries("")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cicada.sum"), pins, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.openTakes(); err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()

	oldReceipt := studioProjectReceipt(t, path)
	changed := "pattern pulse notes steps=4 { 1 1 5 . }\n"
	if err := os.WriteFile(patterns, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	take := browserTakeFixture(t)
	take.CaptureID = "capture-imported-change-1"
	edit := studioEdit{Action: "import", Revision: studioRevision([]byte(source)), SourceRevision: oldReceipt, Track: "vox", Scene: "main", Capture: take}
	response := studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusConflict {
		t.Fatalf("changed imported source: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	takes := s.takes.Takes()
	if len(takes) != 1 || takes[0].Stage != takejournal.Conflict || takes[0].Frames != 13 {
		t.Fatalf("audio not retained as conflict: %+v", takes)
	}
	if result.Take != takes[0].ID || result.CaptureReceipt.Status != captureReceiptConflict || result.CaptureReceipt.SourceRevision != oldReceipt {
		t.Fatalf("conflict receipt: %+v", result)
	}
	// Restoring the imported source makes the retained take recoverable.
	if err := os.WriteFile(patterns, []byte(part), 0600); err != nil {
		t.Fatal(err)
	}
	response = studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "recover", Revision: studioRevision([]byte(source)), SourceRevision: studioProjectReceipt(t, path), TakeID: takes[0].ID})
	if response.Code != http.StatusOK {
		t.Fatalf("recover retained take: %d %s", response.Code, response.Body)
	}
	selected, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(selected), "vox = "+takes[0].ID+"-clip") {
		t.Fatalf("recovered take not selected: %s", selected)
	}
	receipt, err := s.loadCaptureReceipt("capture-imported-change-1")
	if err != nil || receipt == nil || receipt.Status != captureReceiptCommitted || receipt.JournalID != takes[0].ID {
		t.Fatalf("receipt after recovery: %+v %v", receipt, err)
	}
}
