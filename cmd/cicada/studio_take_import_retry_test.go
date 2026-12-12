package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
)

// writePartialJournalTake begins a journal take and writes only the first
// blocks of the fixture, leaving it Begun with a pending durable prefix: the
// state an import interrupted by a crash or a write fault leaves behind.
func writePartialJournalTake(t *testing.T, s *studio, take *studioBrowserTake, blocks int, finalize bool) string {
	t.Helper()
	id, err := s.takes.Begin("vox", "main", studioRevision([]byte(audioTakeScore)), take.Rate, take.Channels)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range take.Blocks[:blocks] {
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
	}
	if finalize {
		// Finalize flushes the pending prefix to disk; a restart then
		// recovers it as a published partial take.
		if err := s.takes.Finalize(id, true); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// patchReceiptRawFrames stores the capture's raw frame count on the durable
// receipt file, as the import itself does when it reserves the capture.
func patchReceiptRawFrames(t *testing.T, s *studio, captureID string, rawFrames uint64) {
	t.Helper()
	path := s.captureReceiptPath(captureID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt["rawFrames"] = rawFrames
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
}

func receiptRawFramesOnDisk(t *testing.T, s *studio, captureID string) uint64 {
	t.Helper()
	data, err := os.ReadFile(s.captureReceiptPath(captureID))
	if err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		RawFrames uint64 `json:"rawFrames"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt.RawFrames
}

// stripReceiptRawFrames drops the rawFrames key, as a receipt written before
// the field existed looks on disk.
func stripReceiptRawFrames(t *testing.T, s *studio, captureID string) {
	t.Helper()
	path := s.captureReceiptPath(captureID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	delete(receipt, "rawFrames")
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
}

// assertRetryImportsFullCapture retries the capture import and requires one
// fresh committed take holding the whole capture, the partial take retained
// uncommitted, and the receipt repointed at the fresh take.
func assertRetryImportsFullCapture(t *testing.T, s *studio, take *studioBrowserTake, partialID string) string {
	t.Helper()
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, take.CaptureID))
	if response.Code != http.StatusOK {
		t.Fatalf("retry import: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take == partialID || result.Take == "" || result.CaptureReceipt.JournalID != result.Take || result.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("retry did not commit a fresh complete take: %+v (partial %s)", result, partialID)
	}
	fresh, err := s.takes.Get(result.Take)
	if err != nil || fresh.Frames != take.RawFrames || fresh.Stage != takejournal.Committed {
		t.Fatalf("fresh take is not the complete committed capture: %+v %v", fresh, err)
	}
	if partial, err := s.takes.Get(partialID); err != nil || partial.Frames != 4 || partial.Stage == takejournal.Committed {
		t.Fatalf("partial take was not retained uncommitted: %+v %v", partial, err)
	}
	if receipt, err := s.loadCaptureReceipt(take.CaptureID); err != nil || receipt == nil || receipt.JournalID != result.Take || receipt.RawFrames != take.RawFrames {
		t.Fatalf("receipt does not name the fresh complete take: %+v %v", receipt, err)
	}
	return result.Take
}

// assertRetryRefusedUnchanged retries the capture import, requires a 409
// refusal, and requires that the refusal began no take and changed no score
// bytes. It returns the response body for the caller's wording checks.
func assertRetryRefusedUnchanged(t *testing.T, s *studio, captureID string) []byte {
	t.Helper()
	beforeTakes := len(s.takes.Takes())
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, captureID))
	if response.Code != http.StatusConflict {
		t.Fatalf("retry import: %d %s", response.Code, response.Body)
	}
	if got := len(s.takes.Takes()); got != beforeTakes {
		t.Fatalf("refused retry began a take: %d takes before, %d after", beforeTakes, got)
	}
	now, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(now) != string(before) {
		t.Fatal("refused retry changed the score")
	}
	return response.Body.Bytes()
}

// markReceiptCommittedWithoutRawFrames rewrites the durable receipt as a
// build from before the rawFrames field left it: status committed for the
// selected partial take, with no rawFrames key at all.
func markReceiptCommittedWithoutRawFrames(t *testing.T, s *studio, captureID string) {
	t.Helper()
	path := s.captureReceiptPath(captureID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	delete(receipt, "rawFrames")
	receipt["status"] = captureReceiptCommitted
	receipt["stage"] = string(takejournal.Committed)
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
}

// completeFourFrameTake is a capture with no gaps, no flags and no trailing
// loss: four raw frames in one block, complete as sealed.
func completeFourFrameTake(t *testing.T, captureID string) *studioBrowserTake {
	t.Helper()
	take := browserTakeFixture(t)
	take.CaptureID = captureID
	take.Blocks = take.Blocks[:1]
	take.PCM = take.PCM[:take.Blocks[0].Length]
	take.RawFrames = uint64(take.Blocks[0].Timing.Frames)
	take.Incomplete = false
	return take
}

// reservePartialCapture records a receipt for captureID naming journalID,
// with the full capture raw frame count, as an interrupted import leaves it.
func reservePartialCapture(t *testing.T, s *studio, take *studioBrowserTake, journalID string) {
	t.Helper()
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
	patchReceiptRawFrames(t, s, take.CaptureID, take.RawFrames)
}

func TestTakeImportInterruptedPartialRetryAfterRecoveryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-retry-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// A restart recovers the Begun prefix as a published partial take (4 of
	// the capture's 13 frames). It was never committed, so the retry begins
	// a fresh take and commits the full capture as one edit.
	s = reopenTakeStudio(t, s)
	partial, err := s.takes.Get(journalID)
	if err != nil {
		t.Fatal(err)
	}
	if partial.Frames != 4 {
		t.Fatalf("recovered partial take frames: %+v", partial)
	}
	assertRetryImportsFullCapture(t, s, take, journalID)
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(committed)})
	if response.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", response.Code, response.Body)
	}
	undone, err := os.ReadFile(s.path)
	if err != nil || string(undone) != string(before) {
		t.Fatal("one Undo did not restore the original score")
	}
}

func TestTakeImportFlushedChunkPartialRetryAfterRestartImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-chunk-1"
	journalID := writePartialJournalTake(t, s, take, 1, false)
	if err := s.takes.Flush(journalID); err != nil {
		t.Fatal(err)
	}
	chunk, err := s.takes.Get(journalID)
	if err != nil || chunk.Stage != takejournal.Chunk || chunk.Frames != 4 {
		t.Fatalf("flushed chunk prefix: %+v %v", chunk, err)
	}
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	partial, err := s.takes.Get(journalID)
	if err != nil || partial.Frames != 4 {
		t.Fatalf("recovered chunk partial take: %+v %v", partial, err)
	}
	assertRetryImportsFullCapture(t, s, take, journalID)
}

func TestTakeImportListenUnknownBetweenFaultAndRetryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-listen-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	// A listen for an unknown take fails, but first runs journal recovery,
	// which publishes the partial take. That must not strand the capture.
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "listen", TakeID: "take-000000000000000000000000", Revision: studioRevision(source)})
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("listen unknown take: %d %s", response.Code, response.Body)
	}
	assertRetryImportsFullCapture(t, s, take, journalID)
}

func TestTakeImportLegacyReceiptWithoutRawFramesRetryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-legacy-receipt-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	stripReceiptRawFrames(t, s, take.CaptureID)
	if got := receiptRawFramesOnDisk(t, s, take.CaptureID); got != 0 {
		t.Fatalf("legacy receipt rawFrames = %d, want 0", got)
	}
	s = reopenTakeStudio(t, s)
	assertRetryImportsFullCapture(t, s, take, journalID)
}

func TestTakeImportLegacyReceiptSelectPartialDoesNotMarkCommitted(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-legacy-select-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	stripReceiptRawFrames(t, s, take.CaptureID)
	s = reopenTakeStudio(t, s)
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// Selecting the recovered partial take commits that take (the user's
	// choice), but a legacy receipt with no rawFrames must not be marked
	// committed or acquire the partial count as the capture's count.
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(source)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	receipt, err := s.loadCaptureReceipt(take.CaptureID)
	if err != nil || receipt == nil {
		t.Fatalf("receipt after select: %+v %v", receipt, err)
	}
	if receipt.Status == captureReceiptCommitted || receipt.RawFrames != 0 {
		t.Fatalf("legacy receipt marked or filled from the partial take: %+v", receipt)
	}
	if got := receiptRawFramesOnDisk(t, s, take.CaptureID); got != 0 {
		t.Fatalf("legacy receipt rawFrames on disk after select = %d, want 0", got)
	}
	// The retry backfills rawFrames from the request (13, not the partial
	// 4) before refusing the already-selected partial take.
	body := assertRetryRefusedUnchanged(t, s, take.CaptureID)
	result := captureImportResult(t, body)
	want := fmt.Sprintf("capture %s was not imported: journal take %s holds 4 of 13 frames and is already selected in the score; the sealed capture is retained", take.CaptureID, journalID)
	if !strings.Contains(result.Error, want) {
		t.Fatalf("retry refusal wording: %q want %q", result.Error, want)
	}
	if got := receiptRawFramesOnDisk(t, s, take.CaptureID); got != 13 {
		t.Fatalf("legacy receipt rawFrames after retry = %d, want 13", got)
	}
}

func TestTakeImportWriteFaultRetryWithoutRestartBeginsFresh(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-fault-1"
	journalID := writePartialJournalTake(t, s, take, 1, false)
	reservePartialCapture(t, s, take, journalID)
	// No restart and no recovery: the same process still holds the partial
	// Begun take whose cursor refuses a rewrite from block 0. The retry must
	// begin a fresh journal take and commit that complete capture instead.
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, take.CaptureID))
	if response.Code != http.StatusOK {
		t.Fatalf("retry after write fault: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take == journalID || result.CaptureReceipt.JournalID != result.Take || result.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("retry did not commit a fresh complete take: %+v (partial %s)", result, journalID)
	}
	fresh, err := s.takes.Get(result.Take)
	if err != nil || fresh.Frames != take.RawFrames || fresh.Stage != takejournal.Committed {
		t.Fatalf("fresh take is not the complete committed capture: %+v %v", fresh, err)
	}
	if receipt, err := s.loadCaptureReceipt(take.CaptureID); err != nil || receipt == nil || receipt.JournalID != result.Take {
		t.Fatalf("receipt does not name the fresh take: %+v %v", receipt, err)
	}
}

func TestTakeImportSelectedPartialDoesNotMarkCaptureCommitted(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-selected-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// The user deliberately selects the recovered partial take. That commits
	// the partial take in the score (their choice), but it is not the whole
	// sealed capture, so the capture receipt must not become committed.
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(source)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	receipt, err := s.loadCaptureReceipt(take.CaptureID)
	if err != nil || receipt == nil {
		t.Fatalf("receipt after select: %+v %v", receipt, err)
	}
	if receipt.Status == captureReceiptCommitted {
		t.Fatalf("selected partial take marked the capture committed: %+v", receipt)
	}
	// A later publish retry for the sealed capture must still refuse by name
	// rather than reporting the selected partial take as the whole capture.
	// The refusal is errCapturePartial (409), worded for the committed
	// stage, with no false "score changed" cause.
	body := assertRetryRefusedUnchanged(t, s, take.CaptureID)
	result := captureImportResult(t, body)
	want := fmt.Sprintf("capture %s was not imported: journal take %s holds 4 of 13 frames and is already selected in the score; the sealed capture is retained", take.CaptureID, journalID)
	if !strings.Contains(result.Error, want) {
		t.Fatalf("retry refusal wording: %q want %q", result.Error, want)
	}
	if strings.Contains(result.Error, "score changed") {
		t.Fatalf("retry refusal states a false cause: %q", result.Error)
	}
	_, _, err = s.importBrowserTake(browserImportEdit(t, s, take.CaptureID))
	if !errors.Is(err, errCapturePartial) || errors.Is(err, errTakeRevision) {
		t.Fatalf("retry refusal sentinel: %v", err)
	}
}

func TestTakeImportMissingJournalTakeRefusesNotPanics(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-missing-journal-1"
	const missing = "take-000000000000000000000000"
	reservePartialCapture(t, s, take, missing)
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, take.CaptureID))
	if response.Code == http.StatusOK {
		t.Fatalf("missing journal take import succeeded: %s", response.Body)
	}
	if want := "names journal take " + missing + ", which is missing"; !strings.Contains(response.Body.String(), want) {
		t.Fatalf("refusal does not name the missing journal take: %d %s want %q", response.Code, response.Body, want)
	}
	if takes := s.takes.Takes(); len(takes) != 0 {
		t.Fatalf("missing-journal refusal began a take: %+v", takes)
	}
	now, err := os.ReadFile(s.path)
	if err != nil || string(now) != string(before) {
		t.Fatal("missing-journal refusal changed the source")
	}
}

func TestTakeImportCompleteReturnsRawFrames(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-complete-raw-1"))
	if response.Code != http.StatusOK {
		t.Fatalf("complete import: %d %s", response.Code, response.Body)
	}
	var result struct {
		Take           string `json:"take"`
		CaptureReceipt struct {
			Status    string `json:"status"`
			RawFrames uint64 `json:"rawFrames"`
		} `json:"captureReceipt"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.CaptureReceipt.Status != captureReceiptCommitted || result.CaptureReceipt.RawFrames != 13 {
		t.Fatalf("complete import receipt does not carry the capture raw frames: %+v", result.CaptureReceipt)
	}
	if got := receiptRawFramesOnDisk(t, s, "capture-complete-raw-1"); got != 13 {
		t.Fatalf("durable receipt rawFrames = %d, want 13", got)
	}
}

func TestTakeImportSelectedPartialUndoneRetryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-undo-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// Selecting the recovered partial commits it; Undo restores the score
	// byte for byte, so the score no longer references the (still Committed)
	// partial take and a retry must begin a fresh take.
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(before)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	selected, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response = studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(selected)})
	if response.Code != http.StatusOK {
		t.Fatalf("undo select: %d %s", response.Code, response.Body)
	}
	undone, err := os.ReadFile(s.path)
	if err != nil || string(undone) != string(before) {
		t.Fatal("undo of the select did not restore the original score")
	}
	response = studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, take.CaptureID))
	if response.Code != http.StatusOK {
		t.Fatalf("retry after undoing select: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take == journalID || result.Take == "" || result.CaptureReceipt.JournalID != result.Take || result.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("retry did not commit a fresh complete take: %+v (partial %s)", result, journalID)
	}
	fresh, err := s.takes.Get(result.Take)
	if err != nil || fresh.Frames != take.RawFrames || fresh.Stage != takejournal.Committed {
		t.Fatalf("fresh take is not the complete committed capture: %+v %v", fresh, err)
	}
	if partial, err := s.takes.Get(journalID); err != nil || partial.Frames != 4 {
		t.Fatalf("partial take was not retained: %+v %v", partial, err)
	}
	if receipt, err := s.loadCaptureReceipt(take.CaptureID); err != nil || receipt == nil || receipt.JournalID != result.Take || receipt.RawFrames != take.RawFrames {
		t.Fatalf("receipt does not name the fresh complete take: %+v %v", receipt, err)
	}
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response = studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(committed)})
	if response.Code != http.StatusOK {
		t.Fatalf("undo retry: %d %s", response.Code, response.Body)
	}
	restored, err := os.ReadFile(s.path)
	if err != nil || string(restored) != string(before) {
		t.Fatal("one Undo did not restore the original score")
	}
}

func TestTakeImportStaleSelectConflictRetryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-partial-stale-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// A stale-revision select marks the partial take Conflict without
	// touching the score; that must not strand the sealed capture.
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: "stale-revision"})
	if response.Code != http.StatusConflict {
		t.Fatalf("stale select: %d %s", response.Code, response.Body)
	}
	if partial, err := s.takes.Get(journalID); err != nil || partial.Stage != takejournal.Conflict {
		t.Fatalf("partial take after stale select: %+v %v", partial, err)
	}
	unchanged, err := os.ReadFile(s.path)
	if err != nil || string(unchanged) != string(before) {
		t.Fatal("stale select changed the score")
	}
	assertRetryImportsFullCapture(t, s, take, journalID)
}

func TestTakeImportLegacyCommittedReceiptPartialRetryNotCommitted(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-legacy-committed-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	stripReceiptRawFrames(t, s, take.CaptureID)
	s = reopenTakeStudio(t, s)
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// Selecting the recovered partial commits it (the user's choice), but
	// an older build had also marked this legacy receipt committed. The
	// retry must not report committed for the 4-frame partial take.
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(source)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	markReceiptCommittedWithoutRawFrames(t, s, take.CaptureID)
	if got := receiptRawFramesOnDisk(t, s, take.CaptureID); got != 0 {
		t.Fatalf("precondition: legacy receipt rawFrames = %d, want 0", got)
	}
	body := assertRetryRefusedUnchanged(t, s, take.CaptureID)
	result := captureImportResult(t, body)
	if result.CaptureReceipt.Status == captureReceiptCommitted {
		t.Fatalf("409 body reports committed for a partial take: %+v", result.CaptureReceipt)
	}
	want := fmt.Sprintf("capture %s was not imported: journal take %s holds 4 of 13 frames and is already selected in the score; the sealed capture is retained", take.CaptureID, journalID)
	if !strings.Contains(result.Error, want) {
		t.Fatalf("retry refusal wording: %q want %q", result.Error, want)
	}
}

func TestTakeImportRecoveredCompleteCaptureRetryCommitsCompleteTake(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := completeFourFrameTake(t, "capture-complete-recovered-1")
	journalID := writePartialJournalTake(t, s, take, 1, false)
	if err := s.takes.Flush(journalID); err != nil {
		t.Fatal(err)
	}
	reservePartialCapture(t, s, take, journalID)
	if err := s.takes.Recover(); err != nil {
		t.Fatal(err)
	}
	// Recovery publishes the flushed prefix as incomplete, though the
	// sealed capture is complete; the retry must not commit that flag.
	recovered, err := s.takes.Get(journalID)
	if err != nil || recovered.Frames != 4 || !recovered.Incomplete {
		t.Fatalf("precondition: recovered take: %+v %v", recovered, err)
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	edit := studioEdit{Action: "import", Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, s.path), Track: "vox", Scene: "main", Capture: take}
	response := studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusOK {
		t.Fatalf("retry complete capture: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take == journalID || result.Take == "" || result.CaptureReceipt.JournalID != result.Take {
		t.Fatalf("retry reused the recovered incomplete take: %+v (recovered %s)", result, journalID)
	}
	fresh, err := s.takes.Get(result.Take)
	if err != nil || fresh.Frames != 4 || fresh.Stage != takejournal.Committed || fresh.Incomplete {
		t.Fatalf("fresh take is not the complete committed capture: %+v %v", fresh, err)
	}
}

// Selecting another take for the same slot rebinds the scene away from the
// recovered partial take, but SelectTake keeps the partial take's asset and
// clip declarations in the score. A merely declared asset must not strand
// the sealed capture: the retry imports the full capture as a fresh take.
func TestTakeImportOtherTakeSelectedAfterPartialRetryImportsFullCapture(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-other-selected-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(source)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	// Importing another take for vox/main selects it for the same slot.
	response = studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-other-selected-2"))
	if response.Code != http.StatusOK {
		t.Fatalf("other import: %d %s", response.Code, response.Body)
	}
	beforeRetry, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	// Precondition: the partial asset is still declared, but no scene
	// binding names its clip any more.
	if !strings.Contains(string(beforeRetry), journalID) {
		t.Fatalf("precondition: partial take asset declaration is gone:\n%s", beforeRetry)
	}
	compiled, err := compileStudioSource(s.path, beforeRetry)
	if err != nil {
		t.Fatal(err)
	}
	for _, scene := range compiled.Scenes {
		for _, bound := range scene.Bindings {
			if bound == journalID+"-clip" {
				t.Fatalf("precondition: partial clip still bound in scene %s:\n%s", scene.ID, beforeRetry)
			}
		}
	}
	response = studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, take.CaptureID))
	if response.Code != http.StatusOK {
		t.Fatalf("retry import: %d %s", response.Code, response.Body)
	}
	result := captureImportResult(t, response.Body.Bytes())
	if result.Take == journalID || result.Take == "" || result.CaptureReceipt.JournalID != result.Take || result.CaptureReceipt.Status != captureReceiptCommitted {
		t.Fatalf("retry did not commit a fresh complete take: %+v (partial %s)", result, journalID)
	}
	fresh, err := s.takes.Get(result.Take)
	if err != nil || fresh.Frames != take.RawFrames || fresh.Stage != takejournal.Committed {
		t.Fatalf("fresh take is not the complete committed capture: %+v %v", fresh, err)
	}
	if partial, err := s.takes.Get(journalID); err != nil || partial.Frames != 4 {
		t.Fatalf("partial take was not retained: %+v %v", partial, err)
	}
	if receipt, err := s.loadCaptureReceipt(take.CaptureID); err != nil || receipt == nil || receipt.JournalID != result.Take || receipt.RawFrames != take.RawFrames {
		t.Fatalf("receipt does not name the fresh complete take: %+v %v", receipt, err)
	}
	committed, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response = studioCall(t, s.routes(), "/api/undo", studioEdit{Revision: studioRevision(committed)})
	if response.Code != http.StatusOK {
		t.Fatalf("undo retry: %d %s", response.Code, response.Body)
	}
	restored, err := os.ReadFile(s.path)
	if err != nil || string(restored) != string(beforeRetry) {
		t.Fatal("one Undo did not restore the score from before the retry")
	}
}

// A partial take that only an arrangement placement plays (no scene binds
// its clip) is still selected in the score: the retry is refused and
// nothing is written.
func TestTakeImportArrangementPlacedPartialRetryRefused(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	take := browserTakeFixture(t)
	take.CaptureID = "capture-arrangement-partial-1"
	journalID := writePartialJournalTake(t, s, take, 1, true)
	reservePartialCapture(t, s, take, journalID)
	s = reopenTakeStudio(t, s)
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "select", TakeID: journalID, Revision: studioRevision(source)})
	if response.Code != http.StatusOK {
		t.Fatalf("select partial take: %d %s", response.Code, response.Body)
	}
	selected, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(selected)
	text = strings.Replace(text, "vox = "+journalID+"-clip", "vox = off", 1)
	text = strings.Replace(text, "song { main }", "", 1)
	text += "arrange {\n  place partial vox " + journalID + "-clip {\n    at = 0ticks\n    length = 960ticks\n  }\n}\n"
	if err := os.WriteFile(s.path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	// Precondition: the score compiles, no scene binds the partial clip,
	// and an arrangement placement plays it.
	compiled, err := compileStudioSource(s.path, []byte(text))
	if err != nil {
		t.Fatalf("precondition: arranged score does not compile: %v\n%s", err, text)
	}
	for _, scene := range compiled.Scenes {
		for _, bound := range scene.Bindings {
			if bound == journalID+"-clip" {
				t.Fatalf("precondition: partial clip bound in scene %s:\n%s", scene.ID, text)
			}
		}
	}
	placed := false
	if compiled.Arrange != nil {
		for _, placement := range compiled.Arrange.Placements {
			placed = placed || placement.Content == journalID+"-clip"
		}
	}
	if !placed {
		t.Fatalf("precondition: no arrangement placement plays the partial clip: %+v\n%s", compiled.Arrange, text)
	}
	body := assertRetryRefusedUnchanged(t, s, take.CaptureID)
	result := captureImportResult(t, body)
	want := fmt.Sprintf("capture %s was not imported: journal take %s holds 4 of 13 frames and is already selected in the score; the sealed capture is retained", take.CaptureID, journalID)
	if !strings.Contains(result.Error, want) {
		t.Fatalf("retry refusal wording: %q want %q", result.Error, want)
	}
}
