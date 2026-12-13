package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/kernel/voice/sample"
	"m31labs.dev/cicada/project"
)

type studioBrowserBlock struct {
	Timing   capture.Block `json:"timing"`
	RawFrame uint64        `json:"rawFrame"`
	Offset   int           `json:"offset"`
	Length   int           `json:"length"`
}

type studioBrowserTake struct {
	// CaptureID is the bounded, client-reserved import identity (the browser
	// recorder's take id). ID accepts the same value under the recorder's own
	// field name; a direct headless import may omit both.
	CaptureID  string               `json:"captureId,omitempty"`
	ID         string               `json:"id,omitempty"`
	Rate       int                  `json:"sampleRate"`
	Channels   int                  `json:"channels"`
	PCM        []byte               `json:"pcm"`
	Blocks     []studioBrowserBlock `json:"blocks"`
	RawFrames  uint64               `json:"rawFrames"`
	Incomplete bool                 `json:"incomplete"`
}

type studioSampleRequest struct {
	Root int  `json:"root"`
	Note int  `json:"note"`
	Loop bool `json:"loop"`
}

func (s *studio) importBrowserTake(edit studioEdit) (string, *captureReceipt, error) {
	take := edit.Capture
	if take == nil || take.Rate < 8000 || take.Rate > 192000 || take.Channels < 1 || take.Channels > 2 ||
		len(take.Blocks) == 0 || take.RawFrames == 0 || take.RawFrames > sampleasset.MaxFrames || len(take.PCM) > 64<<20 {
		return "", nil, errors.New("browser take has an invalid or oversized format")
	}
	// Admit only the worker's committed, contiguous byte prefix. Raw frame gaps
	// remain separate from PCM offsets, and placement is recomputed by the capture adapter.
	offset, cursor := 0, uint64(0)
	for _, block := range take.Blocks {
		b := block.Timing
		if b.Frames < 1 || b.Frames > 2048 || b.SampleRate != take.Rate || int(b.Layout) != take.Channels ||
			b.GapFrames > take.RawFrames || cursor > take.RawFrames-b.GapFrames || block.RawFrame != cursor+b.GapFrames ||
			block.RawFrame > take.RawFrames || uint64(b.Frames) > take.RawFrames-block.RawFrame ||
			block.Offset != offset || block.Length != b.Frames*take.Channels*4 || block.Length > len(take.PCM)-offset {
			return "", nil, errors.New("browser capture journal or PCM prefix is inconsistent")
		}
		offset += block.Length
		cursor = block.RawFrame + uint64(b.Frames)
	}
	if offset != len(take.PCM) {
		return "", nil, errors.New("browser take contains uncommitted PCM")
	}
	for i := 0; i < len(take.PCM); i += 4 {
		value := math.Float32frombits(binary.LittleEndian.Uint32(take.PCM[i:]))
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return "", nil, errors.New("browser PCM contains non-finite samples")
		}
	}
	captureID := captureIDOf(edit)
	if captureID != "" && !validCaptureID(captureID) {
		return "", nil, fmt.Errorf("capture id %q is outside the supported bounds (1 to 128 letters, digits, '-' '_' or '.')", captureID)
	}
	digest, err := captureContentDigest(edit.Track, edit.Scene, take)
	if err != nil {
		return "", nil, err
	}
	var receipt *captureReceipt
	journalID := ""
	resumeWrites := true
	if captureID != "" {
		existing, err := s.loadCaptureReceipt(captureID)
		if err != nil {
			return "", nil, err
		}
		if existing == nil && edit.SourceRevision == "" {
			return "", nil, errors.New("capture import with a new capture id requires source_revision, the project source receipt captured when recording began; refresh Studio and retry")
		}
		candidate := &captureReceipt{Schema: captureReceiptSchema, CaptureID: captureID, RawFrames: take.RawFrames, Status: captureReceiptReserved,
			Revision: edit.Revision, SourceRevision: edit.SourceRevision, Track: edit.Track, Scene: edit.Scene}
		candidate.setDigest(digest)
		receipt, err = s.reserveCaptureReceipt(candidate)
		if err != nil {
			if errors.Is(err, errCaptureIDConflict) {
				journalID = ""
				if receipt != nil {
					journalID = receipt.JournalID
				}
				return journalID, receipt, fmt.Errorf("%w: %v", errTakeRevision, err)
			}
			return "", receipt, err
		}
		if receipt.RawFrames == 0 {
			// A legacy receipt predates the rawFrames field. The matched
			// digest hashes rawFrames, so the request's count is the
			// capture's count; record it before reconciling.
			receipt.RawFrames = take.RawFrames
			if err := s.saveCaptureReceipt(receipt); err != nil {
				return "", receipt, err
			}
		}
		if receipt.JournalID != "" {
			// Reconcile an interrupted publication from the journal before
			// retrying: a prepared or swapped source is finished (or
			// conflicted) there, never begun again here.
			if err := s.recoverTakesOnOpen(); err != nil {
				return receipt.JournalID, receipt, err
			}
			reconciled, reconcileErr := s.reconcileCaptureReceipt(receipt)
			if reconciled != nil {
				receipt = reconciled
			}
			if reconcileErr != nil {
				if receipt != nil && receipt.JournalID != "" {
					if _, getErr := s.takes.Get(receipt.JournalID); getErr != nil {
						return receipt.JournalID, receipt, fmt.Errorf("capture receipt for %s names journal take %s, which is missing; the capture is retained for review and no second take was begun", captureID, receipt.JournalID)
					}
				}
				id := ""
				if receipt != nil {
					id = receipt.JournalID
				}
				return id, receipt, reconcileErr
			}
			journal, err := s.takes.Get(receipt.JournalID)
			if err != nil {
				return receipt.JournalID, receipt, fmt.Errorf("capture receipt for %s names journal take %s, which is missing; the capture is retained for review and no second take was begun", captureID, receipt.JournalID)
			}
			if journal.Track != edit.Track || journal.Scene != edit.Scene || journal.Rate != take.Rate || journal.Channels != take.Channels {
				return journal.ID, receipt, fmt.Errorf("%w: capture id %s names journal take %s for a different target or format; the existing take is retained", errTakeRevision, captureID, journal.ID)
			}
			if journal.Stage == takejournal.Begun || journal.Stage == takejournal.Chunk {
				// A Begun/Chunk prefix may be partial and cannot be rewritten:
				// Write refuses RawFrame < cursor and keeps that as a sticky
				// fault. Begin a fresh journal take below and point the
				// receipt at it; the partial take stays retained.
				journalID = ""
				resumeWrites = true
			} else if journal.Frames < take.RawFrames {
				// The journal stage does not say what the score holds: Undo never
				// resets Committed, and a refused select marks Conflict without
				// touching the score. Refuse a retry only while the current
				// score still plays this partial take; a take asset or clip
				// that is merely declared (SelectTake keeps earlier takes'
				// declarations when another take is selected) does not block
				// it. In every other case, whatever the stage, begin a fresh
				// take below and keep the partial take retained.
				selected, err := s.scorePlaysTake(journal.ID)
				if err != nil {
					return journal.ID, receipt, fmt.Errorf("%w: capture %s was not imported: journal take %s holds %d of %d frames and whether it is selected in the score could not be checked: %v; the sealed capture is retained", errCapturePartial, captureID, journal.ID, journal.Frames, take.RawFrames, err)
				}
				if selected {
					return journal.ID, receipt, fmt.Errorf("%w: capture %s was not imported: journal take %s holds %d of %d frames and is already selected in the score; the sealed capture is retained", errCapturePartial, captureID, journal.ID, journal.Frames, take.RawFrames)
				}
				journalID = ""
				resumeWrites = true
			} else if journal.Frames != take.RawFrames {
				return journal.ID, receipt, fmt.Errorf("%w: journal take %s holds %d of %d frames from an interrupted import; capture %s is retained and nothing was committed for it", errTakeRevision, journal.ID, journal.Frames, take.RawFrames, captureID)
			} else {
				switch journal.Stage {
				case takejournal.Committed:
					if receipt.RawFrames == 0 {
						receipt.RawFrames = take.RawFrames
						_ = s.saveCaptureReceipt(receipt)
					}
					return journal.ID, receipt, nil
				case takejournal.Conflict:
					return journal.ID, receipt, fmt.Errorf("%w: capture %s committed nothing and is retained as a conflicted take; recover it against the current revision", errTakeRevision, captureID)
				case takejournal.Prepared, takejournal.Source:
					return journal.ID, receipt, fmt.Errorf("%w: capture %s publication is interrupted mid-commit and retained for recovery; no second take was begun", errTakeRevision, captureID)
				default:
					if journal.Incomplete != captureWouldFinalizeIncomplete(take) {
						// Recovery finalizes a flushed prefix as incomplete
						// even when the sealed capture is complete. Begin a
						// fresh take below so the committed flag is the one
						// this import would finalize with.
						journalID = ""
						resumeWrites = true
						break
					}
					// Finalized or published audio is already durable; resume
					// at publication instead of writing it again.
					resumeWrites = false
					journalID = journal.ID
				}
			}
		}
	}
	if journalID == "" {
		id, err := s.takes.Begin(edit.Track, edit.Scene, edit.Revision, take.Rate, take.Channels)
		if err != nil {
			return "", receipt, err
		}
		journalID = id
		if receipt != nil {
			receipt.JournalID = id
			receipt.RawFrames = take.RawFrames
			receipt.Stage = string(takejournal.Begun)
			if err := s.saveCaptureReceipt(receipt); err != nil {
				return id, receipt, err
			}
		}
	}
	if resumeWrites {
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
			if err := s.takes.Write(journalID, record, pcm); err != nil {
				return journalID, receipt, err
			}
		}
		// The worker may finish with a lost trailing interval. Save its duration as
		// explicitly invalid silence, so the published asset never closes that gap.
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
			if err := s.takes.Write(journalID, capture.RecordedBlock{Timing: b, RawFrame: cursor, Placement: capture.Place(b)}, pcm); err != nil {
				return journalID, receipt, err
			}
			cursor += uint64(frames)
		}
	}
	last := take.Blocks[len(take.Blocks)-1]
	if err := s.takes.Finalize(journalID, take.Incomplete || take.RawFrames > last.RawFrame+uint64(last.Timing.Frames)); err != nil {
		return journalID, receipt, err
	}
	if err := s.takes.Publish(journalID); err != nil {
		return journalID, receipt, err
	}
	if receipt != nil {
		if journal, err := s.takes.Get(journalID); err == nil {
			receipt.RawFrames = journal.Frames
			receipt.Stage = string(journal.Stage)
			if err := s.saveCaptureReceipt(receipt); err != nil {
				return journalID, receipt, err
			}
		}
	}
	s.pendingCaptureReceipt = receipt
	defer func() { s.pendingCaptureReceipt = nil }()
	if err := s.commitAdmittedTake(edit.admission, journalID, edit.Revision, nil, nil, nil, edit.SourceRevision); err != nil {
		if receipt != nil {
			_, _ = s.reconcileCaptureReceipt(receipt)
		}
		return journalID, receipt, err
	}
	if receipt != nil {
		if journal, err := s.takes.Get(journalID); err == nil {
			receipt.RawFrames = journal.Frames
			receipt.AfterRevision = journal.After
		} else {
			receipt.RawFrames = take.RawFrames
		}
		receipt.Status = captureReceiptCommitted
		receipt.Stage = string(takejournal.Committed)
		if sourceRevision, err := project.ReadScoreRevision(s.path); err == nil {
			receipt.AfterSourceRevision = sourceRevision
		}
		// The journal commit is authoritative; a retry reconciles this
		// receipt from it if this save is lost.
		_ = s.saveCaptureReceipt(receipt)
		return journalID, receipt, nil
	}
	// Direct headless import (no reserved capture ID) keeps its old shape. A
	// best-effort receipt keyed by the journal ID still records the outcome.
	legacy := &captureReceipt{Schema: captureReceiptSchema, CaptureID: journalID, RawFrames: take.RawFrames, Status: captureReceiptCommitted, Stage: string(takejournal.Committed),
		Revision: edit.Revision, SourceRevision: edit.SourceRevision, Track: edit.Track, Scene: edit.Scene}
	legacy.setDigest(digest)
	if journal, err := s.takes.Get(journalID); err == nil {
		legacy.RawFrames = journal.Frames
		legacy.AfterRevision = journal.After
	}
	if sourceRevision, err := project.ReadScoreRevision(s.path); err == nil {
		legacy.AfterSourceRevision = sourceRevision
	}
	_ = s.saveCaptureReceipt(legacy)
	return journalID, nil, nil
}

// scorePlaysTake reports whether the current score at s.path plays the
// take id: a clip whose asset is id is named by a scene binding or an
// arrangement placement, or appears in a track's clip slots (the launch
// bank ClipSlots derives from scene bindings). A merely declared asset
// or clip does not count: SelectTake keeps earlier takes' declarations
// when another take is selected for the slot.
func (s *studio) scorePlaysTake(id string) (bool, error) {
	source, err := os.ReadFile(s.path)
	if err != nil {
		return false, err
	}
	compiled, err := compileStudioSource(s.path, source)
	if err != nil {
		return false, err
	}
	clips := map[string]bool{}
	for _, clip := range compiled.Clips {
		if clip.Asset == id {
			clips[clip.Name] = true
		}
	}
	if len(clips) == 0 {
		return false, nil
	}
	for _, scene := range compiled.Scenes {
		for _, bound := range scene.Bindings {
			if clips[bound] {
				return true, nil
			}
		}
	}
	if compiled.Arrange != nil {
		for _, placement := range compiled.Arrange.Placements {
			if clips[placement.Content] {
				return true, nil
			}
		}
	}
	for _, track := range compiled.Tracks {
		for _, slot := range track.Slots {
			if slot != nil && clips[*slot] {
				return true, nil
			}
		}
	}
	return false, nil
}

// captureWouldFinalizeIncomplete is the incomplete flag a fresh import of
// take finalizes with: the capture's own flag, a trailing gap, or any
// block carrying flags or a gap, as the journal records them.
func captureWouldFinalizeIncomplete(take *studioBrowserTake) bool {
	if take.Incomplete {
		return true
	}
	last := take.Blocks[len(take.Blocks)-1]
	if take.RawFrames > last.RawFrame+uint64(last.Timing.Frames) {
		return true
	}
	for _, block := range take.Blocks {
		if block.Timing.Flags != 0 || block.Timing.GapFrames != 0 {
			return true
		}
	}
	return false
}

// auditionTake renders one bounded voice on the host. The browser only plays
// these already-pitched samples; B owns pitch conversion and region playback.
func (s *studio) auditionTake(w http.ResponseWriter, edit studioEdit) error {
	if edit.Sample == nil || edit.Sample.Note < 0 || edit.Sample.Note > 127 {
		return errors.New("audition requires a root and MIDI note from 0 to 127")
	}
	take, err := s.takes.Get(edit.TakeID)
	if err != nil {
		return err
	}
	start := take.StartFrame()
	region, err := sampleasset.LoadRegion(takeRoot(s.path), take.Asset, start, 0, edit.Sample.Root, edit.Sample.Loop)
	if err != nil {
		return err
	}
	voice, err := sample.New(48000, region)
	if err != nil {
		return err
	}
	if err := voice.NoteOn(uint8(edit.Sample.Note), 127); err != nil {
		return err
	}
	frames := int(math.Ceil(float64(region.End-region.Start) / voice.Ratio()))
	if !edit.Sample.Loop {
		frames += 48000 / 500 // retain B's two-millisecond one-shot release
	}
	if frames > sampleasset.MaxFrames {
		return fmt.Errorf("audition exceeds %d output frames", sampleasset.MaxFrames)
	}
	data := make([]byte, 44+frames*8)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 3)
	binary.LittleEndian.PutUint16(data[22:], 2)
	binary.LittleEndian.PutUint32(data[24:], 48000)
	binary.LittleEndian.PutUint32(data[28:], 48000*8)
	binary.LittleEndian.PutUint16(data[32:], 8)
	binary.LittleEndian.PutUint16(data[34:], 32)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], uint32(frames*8))
	for i := 0; i < frames; i++ {
		left, right := voice.NextStereo()
		binary.LittleEndian.PutUint32(data[44+i*8:], math.Float32bits(left))
		binary.LittleEndian.PutUint32(data[48+i*8:], math.Float32bits(right))
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, err = w.Write(data)
	return err
}
