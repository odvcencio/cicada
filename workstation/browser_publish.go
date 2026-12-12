package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"m31labs.dev/cicada/workstation/internal/takespool"
)

// Publish route: POST /__capture/publish. The browser sends only the sealed
// spool entry's ID and the revision pair it was recorded against; the
// workstation then streams the sealed metadata and base64 PCM server-side to
// the core's POST /api/takes as one capture import. The assembled import body
// never exists in the browser, and the stream never passes through the 4 KiB
// forwarding helper in worklet.go.
//
// Publication is reconciled by the spool ID itself: it is sent as the
// capture's reserved ID, so a retry after a lost reply reaches the same
// journal take instead of beginning a second one. The local spool entry is
// discarded only after the core's committed receipt verifies; a retained
// conflict (409) or an uncertain delivery keeps the sealed entry for review
// and is never resubmitted here as a fresh recording.
//
// Only entries opened for publication publish. Analysis entries (the
// "transcription" and "instrument" purposes consumed by browser_analysis.go)
// are refused by name, as are entries sealed for any other purpose.
const (
	browserPublishSchema  = "cicada.capture-publish.v1"
	browserPublishPurpose = "voice-take"
	// "publish" is accepted as the same publication purpose under the name
	// the publish route itself uses; analysis purposes never publish.
	browserPublishPurposeAlias = "publish"
	publishResponseLimit       = 32 << 20
)

// browserPublishResponse is the receipt returned to the browser after the
// core answers. On success it carries the core's capture receipt verbatim and
// the journal take it committed; on a retained conflict it carries the
// retained journal ID so the capture stays recoverable.
type browserPublishResponse struct {
	Schema         string          `json:"schema"`
	OK             bool            `json:"ok"`
	Error          string          `json:"error,omitempty"`
	StopReason     string          `json:"stopReason,omitempty"`
	ID             string          `json:"id,omitempty"`
	CaptureID      string          `json:"captureId,omitempty"`
	Take           string          `json:"take,omitempty"`
	JournalID      string          `json:"journalId,omitempty"`
	Retained       bool            `json:"retained,omitempty"`
	Purged         bool            `json:"purged,omitempty"`
	Warning        string          `json:"warning,omitempty"`
	Revision       string          `json:"revision,omitempty"`
	CaptureReceipt json.RawMessage `json:"captureReceipt,omitempty"`
}

// captureReceiptView mirrors the fields of the core's capture receipt this
// handler verifies before trusting a success reply.
type captureReceiptView struct {
	CaptureID string `json:"captureId"`
	JournalID string `json:"journalId"`
	Status    string `json:"status"`
	Stage     string `json:"stage"`
	After     string `json:"afterRevision"`
	Revision  string `json:"revision"`
	Track     string `json:"track"`
	Scene     string `json:"scene"`
	Digest    string `json:"digest"`
}

// coreTakeReply mirrors the /api/takes import reply the publish handler
// reads back: the committed (or retained) journal take, the new revision and
// the capture receipt.
type coreTakeReply struct {
	Error          string              `json:"error"`
	Take           string              `json:"take"`
	Revision       string              `json:"revision"`
	CaptureID      string              `json:"captureId"`
	Retained       bool                `json:"retained"`
	CaptureReceipt *captureReceiptView `json:"captureReceipt"`
	rawReceipt     json.RawMessage
}

// serveBrowserPublish handles POST /__capture/publish. It runs behind the
// same loopback, session and CSRF middleware as the other capture routes and
// additionally requires the established workspace-owner session, exactly
// like the spool routes.
func (s *studioApp) serveBrowserPublish(w http.ResponseWriter, r *http.Request) {
	if s.spool == nil {
		s.writeBrowserPublishError(w, http.StatusServiceUnavailable, "spool-unavailable",
			"capture spool unavailable: no private state directory is configured for this workspace", "")
		return
	}
	if s.backend == nil {
		s.writeBrowserPublishError(w, http.StatusServiceUnavailable, "backend-unavailable",
			"capture publish unavailable: no Tymbal service is configured for this workspace", "")
		return
	}
	caller, fail := s.browserSpoolCaller(w, r)
	if fail {
		return
	}
	req, fail := s.decodeBrowserSpoolRequest(w, r)
	if fail {
		return
	}
	if req.Project == "" {
		s.writeBrowserPublishError(w, http.StatusBadRequest, "invalid", "capture project is required", req.ID)
		return
	}
	if req.ID == "" {
		s.writeBrowserPublishError(w, http.StatusBadRequest, "invalid", "capture publish requires a spool entry id", "")
		return
	}
	if req.Revision == "" || req.SourceRevision == "" {
		s.writeBrowserPublishError(w, http.StatusBadRequest, "invalid",
			"capture publish requires the revision pair the recording was made against", req.ID)
		return
	}
	caller.Project = req.Project

	sealed, err := s.spool.OpenSealed(caller, req.ID)
	if err != nil {
		status, reason := browserPublishErrorShape(err)
		s.writeBrowserPublishError(w, status, reason, err.Error(), req.ID)
		return
	}
	manifest := sealed.Manifest()
	meta := sealed.Metadata()
	if manifest.Purpose != browserPublishPurpose && manifest.Purpose != browserPublishPurposeAlias {
		s.writeBrowserPublishError(w, http.StatusForbidden, "purpose",
			fmt.Sprintf("sealed recording %s was sealed for purpose %q, not publication (%q); record it again for publication", req.ID, manifest.Purpose, browserPublishPurpose), req.ID)
		return
	}
	if manifest.Revision != req.Revision {
		s.writeBrowserPublishError(w, http.StatusConflict, "stale-revision",
			fmt.Sprintf("sealed recording %s was made against revision %q, not the requested revision %q; record again against the current score", req.ID, manifest.Revision, req.Revision), req.ID)
		return
	}
	if manifest.SourceRevision != req.SourceRevision {
		s.writeBrowserPublishError(w, http.StatusConflict, "stale-source-revision",
			fmt.Sprintf("sealed recording %s was made against source revision %q, not the requested source revision %q; refresh Studio and record again", req.ID, manifest.SourceRevision, req.SourceRevision), req.ID)
		return
	}
	blocks := sealed.Blocks()
	if err := validatePublishBlocks(manifest, meta, blocks); err != nil {
		s.writeBrowserPublishError(w, http.StatusConflict, "inconsistent-capture", err.Error(), req.ID)
		return
	}

	status, reply, uncertain := s.publishSealedToCore(r, sealed, blocks)
	if uncertain {
		// The reply was lost (or never arrived) after the request went out:
		// the core may have committed under this capture ID. Keep the spool
		// entry and let the retry with the same ID reconcile.
		s.writeBrowserPublishError(w, http.StatusBadGateway, "publish-uncertain",
			fmt.Sprintf("publish of sealed recording %s is uncertain: the Tymbal service reply was lost; retry the same publish to reconcile capture %s", req.ID, req.ID), req.ID)
		return
	}
	resp := browserPublishResponse{
		Schema: browserPublishSchema, ID: req.ID, CaptureID: req.ID,
		Take: reply.Take, JournalID: reply.Take, Revision: reply.Revision,
		CaptureReceipt: reply.rawReceipt,
	}
	if reply.CaptureReceipt != nil && reply.CaptureReceipt.JournalID != "" {
		resp.JournalID = reply.CaptureReceipt.JournalID
	}
	if status >= 200 && status < 300 {
		if !publishVerified(reply, req.ID) {
			s.writeBrowserPublishError(w, http.StatusBadGateway, "publish-unverified",
				fmt.Sprintf("publish of sealed recording %s was not verified by the Tymbal service receipt; the sealed entry is retained and retrying the same publish reconciles it", req.ID), req.ID)
			return
		}
		resp.OK = true
		// Only a verified committed receipt purges the local duplicate.
		if err := s.spool.Discard(caller, req.ID); err != nil {
			resp.Warning = "published to the Tymbal service, but the local sealed duplicate could not be purged: " + err.Error()
		} else {
			resp.Purged = true
			s.spoolMu.Lock()
			delete(s.spoolWriters, req.ID)
			s.spoolMu.Unlock()
		}
		writeBrowserPublishJSON(w, status, resp)
		return
	}
	// Every refusal keeps the sealed entry. A 409 names the retained journal
	// take so the conflict stays recoverable against the current revision.
	resp.Error = reply.Error
	resp.Retained = true
	switch {
	case status == http.StatusConflict:
		resp.StopReason = "retained-conflict"
	case status == http.StatusUnprocessableEntity:
		resp.StopReason = "refused"
	default:
		resp.StopReason = "publish-refused"
	}
	writeBrowserPublishJSON(w, status, resp)
}

// publishVerified reports whether a success reply proves this capture ID
// committed as the returned journal take. A reply carrying no receipt (an
// older core) verifies on its journal take alone; a receipt that names a
// different capture, journal or a non-committed status never verifies.
func publishVerified(reply coreTakeReply, captureID string) bool {
	if reply.Take == "" {
		return false
	}
	if reply.CaptureReceipt == nil {
		return true
	}
	receipt := reply.CaptureReceipt
	if receipt.CaptureID != captureID {
		return false
	}
	if receipt.JournalID != "" && receipt.JournalID != reply.Take {
		return false
	}
	return receipt.Status == "committed"
}

// publishSealedToCore streams the import body to POST /api/takes once and
// reads the bounded reply. The boolean result reports uncertain delivery:
// the request may have reached the core but no reply came back.
func (s *studioApp) publishSealedToCore(r *http.Request, sealed *takespool.SealedReader, blocks []takespool.Block) (int, coreTakeReply, bool) {
	manifest := sealed.Manifest()
	meta := sealed.Metadata()
	reader, writer := io.Pipe()
	writeErr := make(chan error, 1)
	go func() {
		err := writePublishImportBody(writer, manifest, meta, blocks, sealed)
		if err != nil {
			_ = writer.CloseWithError(err)
		} else {
			_ = writer.Close()
		}
		writeErr <- err
	}()
	response, err := s.backend.postStream(r.Context(), "/api/takes", manifest.SourceRevision, reader)
	if err != nil {
		_ = reader.CloseWithError(err)
		<-writeErr
		return 0, coreTakeReply{}, true
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, publishResponseLimit+1))
	// A reply that arrived before the body was fully consumed (an early
	// refusal) must not leave the writer blocked on the pipe.
	_ = reader.CloseWithError(io.ErrClosedPipe)
	<-writeErr
	if err != nil {
		return 0, coreTakeReply{}, true
	}
	if int64(len(data)) > publishResponseLimit {
		return 0, coreTakeReply{}, true
	}
	var reply coreTakeReply
	if err := json.Unmarshal(data, &reply); err != nil {
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			return 0, coreTakeReply{}, true
		}
		reply.Error = string(bytes.TrimSpace(data))
		return response.StatusCode, reply, false
	}
	if reply.Error == "" && response.StatusCode >= 300 {
		reply.Error = fmt.Sprintf("Tymbal service refused the capture import with status %d", response.StatusCode)
	}
	// Keep the receipt exactly as the core sent it for the browser reply.
	var envelope struct {
		CaptureReceipt json.RawMessage `json:"captureReceipt"`
	}
	if json.Unmarshal(data, &envelope) == nil {
		reply.rawReceipt = envelope.CaptureReceipt
	}
	return response.StatusCode, reply, false
}

// writePublishImportBody streams one capture import as JSON: the sealed
// metadata first, then the PCM as base64 read in bounded chunks from the
// sealed reader. The full body is never assembled in memory.
func writePublishImportBody(w io.Writer, manifest takespool.Manifest, meta takespool.Metadata, blocks []takespool.Block, sealed *takespool.SealedReader) error {
	captureID, err := json.Marshal(manifest.ID)
	if err != nil {
		return err
	}
	revision, _ := json.Marshal(manifest.Revision)
	sourceRevision, _ := json.Marshal(manifest.SourceRevision)
	track, _ := json.Marshal(manifest.Track)
	scene, _ := json.Marshal(manifest.Scene)
	blocksJSON, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, `{"action":"import","revision":%s,"source_revision":%s,"track":%s,"scene":%s,"capture":{"captureId":%s,"id":%s,"sampleRate":%d,"channels":%d,"rawFrames":%d,"incomplete":%t,"blocks":%s,"pcm":"`,
		revision, sourceRevision, track, scene, captureID, captureID, manifest.Rate, manifest.Channels, meta.RawFrames, meta.Incomplete, blocksJSON); err != nil {
		return err
	}
	pcm := io.NewSectionReader(sealed, 0, meta.PCMBytes)
	encoded := base64.NewEncoder(base64.StdEncoding, w)
	if _, err := io.CopyBuffer(encoded, pcm, make([]byte, 32<<10)); err != nil {
		return err
	}
	if err := encoded.Close(); err != nil {
		return err
	}
	_, err = io.WriteString(w, `"}}`)
	return err
}

// validatePublishBlocks rechecks the sealed prefix before anything is sent:
// the same contiguity the core requires, so exact gap and byte positions are
// proven locally and a corrupt entry is refused by name instead of imported.
func validatePublishBlocks(manifest takespool.Manifest, meta takespool.Metadata, blocks []takespool.Block) error {
	if manifest.Rate < 8000 || manifest.Rate > 192000 || manifest.Channels < 1 || manifest.Channels > 2 {
		return fmt.Errorf("sealed recording %s has an unsupported format (%d Hz, %d channels)", manifest.ID, manifest.Rate, manifest.Channels)
	}
	if len(blocks) == 0 || meta.RawFrames == 0 {
		return fmt.Errorf("sealed recording %s has no committed blocks to publish", manifest.ID)
	}
	offset, cursor := 0, uint64(0)
	for i, block := range blocks {
		timing := block.Timing
		if timing.Frames < 1 || timing.Frames > 2048 || timing.SampleRate != manifest.Rate || int(timing.Layout) != manifest.Channels ||
			timing.GapFrames > meta.RawFrames || cursor > meta.RawFrames-timing.GapFrames || block.RawFrame != cursor+timing.GapFrames ||
			block.RawFrame > meta.RawFrames || uint64(timing.Frames) > meta.RawFrames-block.RawFrame ||
			block.Offset != offset || block.Length != timing.Frames*manifest.Channels*4 || block.Length < 0 || block.Offset+block.Length > int(meta.PCMBytes) {
			return fmt.Errorf("sealed recording %s block %d is inconsistent (raw frame %d, offset %d, length %d)", manifest.ID, i, block.RawFrame, block.Offset, block.Length)
		}
		offset += block.Length
		cursor = block.RawFrame + uint64(timing.Frames)
	}
	if int64(offset) != meta.PCMBytes {
		return fmt.Errorf("sealed recording %s PCM blocks total %d bytes, want the sealed %d", manifest.ID, offset, meta.PCMBytes)
	}
	if cursor+meta.FinalGapFrames != meta.RawFrames {
		return fmt.Errorf("sealed recording %s raw cursor %d plus final gap %d does not reach raw frames %d", manifest.ID, cursor, meta.FinalGapFrames, meta.RawFrames)
	}
	return nil
}

func (s *studioApp) writeBrowserPublishError(w http.ResponseWriter, status int, reason, message, id string) {
	writeBrowserPublishJSON(w, status, browserPublishResponse{
		Schema: browserPublishSchema, OK: false, Error: message, StopReason: reason, ID: id, CaptureID: id,
	})
}

func writeBrowserPublishJSON(w http.ResponseWriter, status int, resp browserPublishResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// browserPublishErrorShape maps spool refusals like the spool routes, plus
// the not-sealed refusal the spool shape does not name.
func browserPublishErrorShape(err error) (int, string) {
	if errors.Is(err, takespool.ErrNotSealed) {
		return http.StatusConflict, "not-sealed"
	}
	return browserSpoolErrorShape(err)
}
