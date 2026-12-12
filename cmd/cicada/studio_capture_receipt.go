package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"m31labs.dev/cicada/project"
	"os"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/host/takejournal"
)

// A capture receipt is the durable per-project record of one browser/headless
// import attempt, keyed by the client-chosen capture ID the recorder reserved
// before it began. It lets a lost response or a restart reconcile against the
// take journal instead of beginning a second take: the same ID with the same
// content digest resolves to the existing journal take, and the same ID with
// different content is refused.
const captureReceiptSchema = "cicada.capture_receipt.v1"

const (
	captureReceiptReserved  = "reserved"
	captureReceiptCommitted = "committed"
	captureReceiptConflict  = "conflict"
)

// errCaptureIDConflict marks a refused reuse of a reserved capture ID. It is
// a source conflict for the caller, so the existing journal ID stays on the
// 409 response.
var errCaptureIDConflict = errors.New("capture id already reserved with different content")

// errCapturePartial marks a refused retry whose journal take is a partial
// prefix of the sealed capture that the current score still references,
// so no fresh take may replace it.
var errCapturePartial = errors.New("capture journal take is incomplete")

type captureReceipt struct {
	Schema    string `json:"schema"`
	CaptureID string `json:"captureId"`
	// RawFrames is the sealed capture's raw frame count. A commit is only
	// ever recorded for a journal take holding exactly this many frames.
	RawFrames           uint64 `json:"rawFrames"`
	Digest              string `json:"digest"`
	ContentDigest       string `json:"contentDigest"`
	JournalID           string `json:"journalId,omitempty"`
	Status              string `json:"status"`
	Stage               string `json:"stage,omitempty"`
	Revision            string `json:"revision"`
	SourceRevision      string `json:"sourceRevision,omitempty"`
	AfterRevision       string `json:"afterRevision,omitempty"`
	AfterSourceRevision string `json:"afterSourceRevision,omitempty"`
	Track               string `json:"track,omitempty"`
	Scene               string `json:"scene,omitempty"`
}

func (r *captureReceipt) setDigest(digest string) {
	r.Digest = digest
	r.ContentDigest = digest
}

func (r *captureReceipt) sameContent(other *captureReceipt) bool {
	return r.Digest == other.Digest && r.Track == other.Track && r.Scene == other.Scene
}

// validCaptureID bounds a client-chosen capture ID: it becomes a receipt
// filename (through its hash) and a durable key, so it may name nothing and
// project no path. The browser recorder's "take-<uuid>" ids fit easily.
func validCaptureID(id string) bool {
	if len(id) == 0 || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// captureIDOf resolves the bounded capture ID an import carries: the capture
// payload's own id field, or the takeId the client already sent alongside it.
func captureIDOf(edit studioEdit) string {
	if edit.Capture != nil {
		if edit.Capture.CaptureID != "" {
			return edit.Capture.CaptureID
		}
		if edit.Capture.ID != "" {
			return edit.Capture.ID
		}
	}
	return edit.TakeID
}

// captureContentDigest hashes the exact bytes being imported: format, the
// timing record of every block and the interleaved PCM. Track and scene are
// part of the identity because the same audio for another target is a
// different publication.
func captureContentDigest(track, scene string, take *studioBrowserTake) (string, error) {
	h := sha256.New()
	if _, err := fmt.Fprintf(h, "cicada-capture\ntrack=%s\nscene=%s\nrate=%d\nchannels=%d\nrawFrames=%d\nincomplete=%t\n", track, scene, take.Rate, take.Channels, take.RawFrames, take.Incomplete); err != nil {
		return "", err
	}
	for _, block := range take.Blocks {
		timing, err := json.Marshal(block.Timing)
		if err != nil {
			return "", err
		}
		if _, err := fmt.Fprintf(h, "block raw=%d offset=%d length=%d timing=%s\n", block.RawFrame, block.Offset, block.Length, timing); err != nil {
			return "", err
		}
		if _, err := h.Write(take.PCM[block.Offset : block.Offset+block.Length]); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *studio) captureReceiptPath(captureID string) string {
	sum := sha256.Sum256([]byte(captureID))
	return filepath.Join(takeRoot(s.path), takejournal.Namespace(s.path), "capture-receipts", hex.EncodeToString(sum[:])+".json")
}

func (s *studio) loadCaptureReceipt(captureID string) (*captureReceipt, error) {
	if !validCaptureID(captureID) {
		return nil, fmt.Errorf("capture id %q is outside the supported bounds", captureID)
	}
	data, err := os.ReadFile(s.captureReceiptPath(captureID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt captureReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, fmt.Errorf("capture receipt for %s is unreadable: %w", captureID, err)
	}
	if receipt.CaptureID != captureID || receipt.Schema != captureReceiptSchema || receipt.Digest == "" {
		return nil, fmt.Errorf("capture receipt for %s failed validation", captureID)
	}
	if receipt.ContentDigest == "" {
		receipt.setDigest(receipt.Digest)
	}
	return &receipt, nil
}

// saveCaptureReceipt durably replaces the receipt: synced temp file, atomic
// rename, synced directory, all owner-only.
func (s *studio) saveCaptureReceipt(receipt *captureReceipt) error {
	path := s.captureReceiptPath(receipt.CaptureID)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".capture-receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return err
	}
	return takejournal.SyncDirectory(dir)
}

// reserveCaptureReceipt durably reserves a new capture ID before any take
// begins. An existing receipt is returned unchanged when the content matches;
// a reused ID carrying different content is refused by name.
func (s *studio) reserveCaptureReceipt(receipt *captureReceipt) (*captureReceipt, error) {
	if !validCaptureID(receipt.CaptureID) {
		return nil, fmt.Errorf("capture id %q is outside the supported bounds", receipt.CaptureID)
	}
	existing, err := s.loadCaptureReceipt(receipt.CaptureID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if !existing.sameContent(receipt) {
			return existing, fmt.Errorf("%w: capture id %s was reserved for different content; the existing take %s is retained", errCaptureIDConflict, receipt.CaptureID, existing.JournalID)
		}
		return existing, nil
	}
	if receipt.Schema == "" {
		receipt.Schema = captureReceiptSchema
	}
	if receipt.Status == "" {
		receipt.Status = captureReceiptReserved
	}
	receipt.setDigest(receipt.Digest)
	if err := s.saveCaptureReceipt(receipt); err != nil {
		return nil, err
	}
	return receipt, nil
}

// reconcileCaptureReceipt folds the journal's durable stage into the receipt
// and saves the result when it changed. It is how a retry after an
// interrupted publication (or a restart) learns whether the reserved take
// committed, conflicted, or is still resumable, without beginning anew.
func (s *studio) reconcileCaptureReceipt(receipt *captureReceipt) (*captureReceipt, error) {
	if receipt == nil || receipt.JournalID == "" {
		return receipt, nil
	}
	t, err := s.takes.Get(receipt.JournalID)
	if err != nil {
		return receipt, err
	}
	changed := false
	set := func(status, stage string) {
		if receipt.Status != status || receipt.Stage != stage {
			receipt.Status, receipt.Stage, changed = status, stage, true
		}
	}
	switch t.Stage {
	case takejournal.Committed:
		// A recovered partial take may be committed in the score, but it is
		// not the whole capture: never fold that into this receipt, and
		// never derive the capture's frame count from the journal take.
		if receipt.RawFrames != 0 && t.Frames == receipt.RawFrames {
			set(captureReceiptCommitted, string(t.Stage))
			if t.After != "" && receipt.AfterRevision != t.After {
				receipt.AfterRevision, changed = t.After, true
			}
			if receipt.AfterSourceRevision == "" {
				if current, err := os.ReadFile(s.path); err == nil && studioRevision(current) == t.After {
					if sourceRevision, err := project.ReadScoreRevision(s.path); err == nil {
						receipt.AfterSourceRevision, changed = sourceRevision, true
					}
				}
			}
		} else if receipt.RawFrames != 0 && t.Frames != receipt.RawFrames {
			// A legacy receipt an older build marked committed for a
			// partial take must not report the whole capture committed.
			set(captureReceiptReserved, string(t.Stage))
		}
	case takejournal.Conflict:
		set(captureReceiptConflict, string(t.Stage))
	default:
		if receipt.Stage != string(t.Stage) {
			receipt.Stage, changed = string(t.Stage), true
		}
	}
	if changed {
		if err := s.saveCaptureReceipt(receipt); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}

// markCaptureReceiptCommitted folds a successful journal commit made through
// the recover/select path back into the receipt that reserved the take, so
// the receipt never reports a conflict the journal has since resolved.
func (s *studio) markCaptureReceiptCommitted(journalID string) {
	dir := filepath.Join(takeRoot(s.path), takejournal.Namespace(s.path), "capture-receipts")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var receipt captureReceipt
		if err := json.Unmarshal(data, &receipt); err != nil || receipt.JournalID != journalID {
			continue
		}
		if receipt.RawFrames == 0 {
			// A legacy receipt with no frame count cannot prove this
			// take is the whole capture; leave it unmarked for the
			// next import retry to reconcile against the request.
			continue
		}
		journal, journalErr := s.takes.Get(journalID)
		if journalErr == nil && journal.Frames != receipt.RawFrames {
			// Selecting a recovered partial take commits that take, not the
			// whole sealed capture this receipt reserves.
			continue
		}
		receipt.Status = captureReceiptCommitted
		receipt.Stage = string(takejournal.Committed)
		if journalErr == nil {
			if journal.After != "" {
				receipt.AfterRevision = journal.After
			}
		}
		if sourceRevision, err := project.ReadScoreRevision(s.path); err == nil {
			receipt.AfterSourceRevision = sourceRevision
		}
		_ = s.saveCaptureReceipt(&receipt)
		return
	}
}
