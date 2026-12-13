package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/transcription"
	"m31labs.dev/cicada/workstation/internal/takespool"
	"m31labs.dev/gosx/session"
)

// Capture review route: POST /__capture/review. A sealed spool entry is
// reviewed here before anything becomes score: analyze (or retry a failed
// analysis) through the same backend analysis endpoints a manual WAV upload
// uses, audition the validated recording locally, accept the reviewed
// result as the single revision-checked edit, discard the sealed entry, or
// list the owner's verified retained prefixes for recovery.
//
// Every action first requires a collaboration owner or editor session
// (a viewer is refused as "viewer" before any spool access). Each action
// is then bound to the sealed entry's immutable manifest, read from the
// spool itself (the server-derived project and owner, never trusted from
// the request): the requested purpose must be the purpose it was sealed
// for, and analyze/audition/accept must name the revision it was recorded
// against. A swapped purpose, a stale revision or another owner's entry
// is refused by name before any analysis runs.
//
// Silent gaps, discontinuities and incomplete (recovered) prefixes require
// explicit acceptance (acceptGaps) before analysis or audition; incomplete
// entries stay unanalyzable and can only be reviewed or discarded. Analyze
// is idempotent per entry (a duplicate review returns the stored result
// without a second backend call), retry re-runs the analysis, and accept
// applies a reviewed result exactly once through the existing single-edit
// actions (transcription source replacement, instrument build), so the
// core Undo restores the previous score. A verified accept purges the
// sealed entry (with its review state), so the same recording can never
// be applied twice by a retry alone, even after Undo returns the score
// to its revision and Studio restarts. Every accept is one
// resendable write: before the first POST the exact request (its
// request_id, purpose, owner/project binding and body, with the
// capture's revision pair and generation) is durably saved beside
// the sealed entry. An accept counts as applied only on a committed
// or unchanged receipt for that request_id — the core's success
// reply to this request, the matching GET /api/write-receipts/{id}
// receipt, or a replayed resend of the identical saved request. A
// lost reply or timeout is accept-uncertain (outcome "unknown", not
// confirmed yet): the pending and uncertain marks and the saved
// request survive retry and restart, and a retry settles from the
// receipt or resends the identical saved request, never a rebuilt
// one. (A pre-contract uncertain entry with no saved request settles
// only on exact transcription proof from the workspace.) A plain
// refusal by the core (stopReason accept-refused, outcome
// "refused", naming the recorded and current revisions) deletes the
// saved request and leaves the take reviewed. There is no
// reapply:true: reapplication is a fresh accept after the original
// outcome has been resolved. Discard is always allowed while
// uncertain and deletes the marks with the entry.
// Listing is served from the store's non-repairing
// summaries: it never hashes PCM or truncates entries. Review state is
// held by spool ID until accept or explicit discard.
const (
	browserReviewSchema = "cicada.capture-review.v1"
	reviewRequestLimit  = 64 << 10
	reviewWaveformPeaks = 1024
	reviewListLimit     = 256
)

type browserReviewRequest struct {
	Schema         string  `json:"schema"`
	Project        string  `json:"project"`
	ID             string  `json:"id,omitempty"`
	Action         string  `json:"action"`
	Purpose        string  `json:"purpose,omitempty"`
	Revision       string  `json:"revision,omitempty"`
	SourceRevision string  `json:"sourceRevision,omitempty"`
	AcceptGaps     bool    `json:"acceptGaps,omitempty"`
	Name           string  `json:"name,omitempty"`
	Scene          string  `json:"scene,omitempty"`
	Root           int     `json:"root,omitempty"`
	Layers         int     `json:"layers,omitempty"`
	AutoPitch      bool    `json:"autoPitch,omitempty"`
	Tempo          float64 `json:"tempo,omitempty"`
	Grid           int     `json:"grid,omitempty"`
	Key            string  `json:"key,omitempty"`
	Meter          string  `json:"meter,omitempty"`
	// Hits carries the kept-hit indices for an instrument accept: the
	// same 0-based index values analyze reports in each hit's index
	// field (and keptHits reports back). Empty means every reviewed hit.
	Hits []int `json:"hits,omitempty"`
	// Generation, when named, must be the generation the recording
	// was made against (the manifest's, stored with its revision pair).
	Generation string `json:"generation,omitempty"`
}

// browserReviewGaps reports the gaps measured for one entry. GapFrames
// and Discontinuities come from the per-block timing records, so they are
// present only when Measured is true (the entry was opened or analyzed);
// an unmeasured entry reports Measured=false and omits them instead of
// reporting a fictitious zero. FinalGapFrames and Incomplete come from
// the sealed metadata and are always measured.
type browserReviewGaps struct {
	GapFrames       *uint64 `json:"gapFrames,omitempty"`
	FinalGapFrames  uint64  `json:"finalGapFrames"`
	Incomplete      bool    `json:"incomplete"`
	Discontinuities *int    `json:"discontinuities,omitempty"`
	Measured        bool    `json:"measured"`
}

func (g browserReviewGaps) gapFrames() uint64 {
	if g.GapFrames == nil {
		return 0
	}
	return *g.GapFrames
}

func (g browserReviewGaps) discontinuities() int {
	if g.Discontinuities == nil {
		return 0
	}
	return *g.Discontinuities
}

func (g browserReviewGaps) needsAcceptance() bool {
	return (g.Measured && (g.gapFrames() > 0 || g.discontinuities() > 0)) ||
		g.FinalGapFrames > 0 || g.Incomplete
}

type browserReviewWaveform struct {
	Rate     int       `json:"rate"`
	Channels int       `json:"channels"`
	Frames   int64     `json:"frames"`
	Peaks    []float64 `json:"peaks"`
}

// browserReviewHit is one reviewed instrument hit. Index is 0-based
// into the reviewed pack — the one numbering used everywhere in this
// JSON interface: analyze's hits, accept's hits and keptHits alike.
type browserReviewHit struct {
	Index      int     `json:"index"`
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Rate       int     `json:"rate"`
	LoudnessDB float64 `json:"loudnessDB"`
	Peak       float64 `json:"peak"`
	PitchHz    float64 `json:"pitchHz"`
	Confidence float64 `json:"confidence"`
	Root       int     `json:"root"`
	TuneCents  float64 `json:"tuneCents"`
}

type browserReviewEntry struct {
	ID                 string            `json:"id"`
	Project            string            `json:"project"`
	Purpose            string            `json:"purpose"`
	Revision           string            `json:"revision"`
	SourceRevision     string            `json:"sourceRevision,omitempty"`
	Generation         string            `json:"generation,omitempty"`
	Track              string            `json:"track"`
	Scene              string            `json:"scene,omitempty"`
	Rate               int               `json:"rate"`
	Channels           int               `json:"channels"`
	State              string            `json:"state"`
	Sealed             bool              `json:"sealed"`
	Blocks             int               `json:"blocks"`
	RawFrames          uint64            `json:"rawFrames"`
	PCMBytes           int64             `json:"pcmBytes"`
	RemainingRawFrames uint64            `json:"remainingRawFrames"`
	RemainingPCMBytes  int64             `json:"remainingPcmBytes"`
	RemainingSeconds   float64           `json:"remainingSeconds"`
	Gaps               browserReviewGaps `json:"gaps"`
	ReviewState        string            `json:"reviewState"`
}

// browserReviewState is the expiry-free reviewed result for one sealed
// entry: the analysis outcome accept applies, held until accept or discard.
type browserReviewState struct {
	ID             string
	Project        string
	Owner          string
	Purpose        string
	Revision       string
	SourceRevision string
	Generation     string
	Gaps           browserReviewGaps
	Frames         int64
	WAVBytes       int64
	Pin            string
	Hits           []browserReviewHit
	Transcription  *transcription.Result
	// ManifestID is the reviewed pack's manifest ID (the instrument
	// name), stored at analyze from the analysis reply's manifest. It
	// is never proof an instrument accept was applied: only the core's
	// success reply to this request proves an instrument accept.
	ManifestID       string
	Accepted         bool
	AcceptedRevision string
	// AcceptUncertain marks an accept whose outcome is not confirmed
	// yet (see the saved accept request beside the entry). It is
	// also persisted as marker files beside the spool entry, so it
	// survives a Studio restart, and a retry re-analysis copies it
	// into the fresh state. While set, accept settles from the
	// saved request's write receipt or resends it identically;
	// discard and purge delete the marks with the entry.
	AcceptUncertain bool
	// InFlight names the backend action currently running for this entry
	// ("analyze", "retry" or "accept"); a second action for the same ID
	// is refused while it is set. Guarded by reviewsMu like the map.
	InFlight string
}

type browserReviewResponse struct {
	Schema             string                 `json:"schema"`
	OK                 bool                   `json:"ok"`
	Error              string                 `json:"error,omitempty"`
	StopReason         string                 `json:"stopReason,omitempty"`
	Outcome            string                 `json:"outcome,omitempty"`
	ID                 string                 `json:"id,omitempty"`
	Action             string                 `json:"action,omitempty"`
	Purpose            string                 `json:"purpose,omitempty"`
	State              string                 `json:"state,omitempty"`
	Revision           string                 `json:"revision,omitempty"`
	SourceRevision     string                 `json:"sourceRevision,omitempty"`
	Rate               int                    `json:"rate,omitempty"`
	Channels           int                    `json:"channels,omitempty"`
	Frames             int64                  `json:"frames,omitempty"`
	WAVBytes           int64                  `json:"wavBytes,omitempty"`
	RemainingSeconds   float64                `json:"remainingSeconds"`
	RemainingRawFrames uint64                 `json:"remainingRawFrames"`
	RemainingPCMBytes  int64                  `json:"remainingPcmBytes"`
	Gaps               *browserReviewGaps     `json:"gaps,omitempty"`
	Waveform           *browserReviewWaveform `json:"waveform,omitempty"`
	Hits               []browserReviewHit     `json:"hits,omitempty"`
	Pin                string                 `json:"pin,omitempty"`
	TranscriptionNotes int                    `json:"transcriptionNotes,omitempty"`
	AcceptedRevision   string                 `json:"acceptedRevision,omitempty"`
	Accepted           bool                   `json:"accepted,omitempty"`
	Discarded          bool                   `json:"discarded,omitempty"`
	// KeptHits reports the 0-based hit indices an instrument accept
	// built; Purged reports the sealed entry was deleted after the
	// verified accept; Warning names a purge failure that kept the
	// accepted marker in process.
	KeptHits []int                `json:"keptHits,omitempty"`
	Purged   bool                 `json:"purged,omitempty"`
	Warning  string               `json:"warning,omitempty"`
	Entries  []browserReviewEntry `json:"entries"`
}

// serveBrowserReview handles POST /__capture/review behind the same
// loopback, session and CSRF middleware as the other capture routes.
func (s *studioApp) serveBrowserReview(w http.ResponseWriter, r *http.Request) {
	if s.spool == nil {
		s.writeBrowserReviewError(w, http.StatusServiceUnavailable, "spool-unavailable",
			"capture spool unavailable: no private state directory is configured for this workspace", "", nil)
		return
	}
	// Every review action requires a collaboration owner or editor
	// session, exactly like the spool routes: a viewer (any page-visit
	// session) is refused as "viewer" before any spool access, so accept
	// can never replace the score or build an instrument for a viewer.
	if s.collaboration == nil {
		s.writeBrowserReviewError(w, http.StatusForbidden, "viewer",
			"capture review requires a collaboration owner or editor session", "", nil)
		return
	}
	if _, role := s.collaboration.member(r, false); role != "owner" && role != "editor" {
		s.writeBrowserReviewError(w, http.StatusForbidden, "viewer",
			"capture review requires a collaboration owner or editor session; viewers cannot change the workspace", "", nil)
		return
	}
	caller, fail := s.browserSpoolCaller(w, r)
	if fail {
		return
	}
	req, fail := s.decodeBrowserReviewRequest(w, r)
	if fail {
		return
	}
	// The project is server-derived from the sealed entry's own manifest,
	// never trusted from the request: a client-supplied project may only
	// agree with the manifest, and the manifest owner must be this
	// session's owner. Listing stays owner-wide (the store's List is
	// owner-bound) and filters by the manifest project when one is named.
	if req.Action != "list" && req.ID != "" {
		manifest, err := s.spoolManifest(req.ID)
		if err != nil {
			if !validSpoolID(req.ID) {
				s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
					fmt.Sprintf("capture review id %q is not a spool entry id", req.ID), req.ID, nil)
				return
			}
			if os.IsNotExist(err) {
				s.writeBrowserReviewError(w, http.StatusNotFound, "not-found",
					fmt.Sprintf("sealed recording %s not found in the capture spool", req.ID), req.ID, nil)
				return
			}
			status, reason := browserPublishErrorShape(err)
			s.writeBrowserReviewError(w, status, reason, err.Error(), req.ID, nil)
			return
		}
		if manifest.Owner != caller.Owner {
			s.writeBrowserReviewError(w, http.StatusForbidden, "forbidden",
				fmt.Sprintf("sealed recording %s belongs to another workspace owner", req.ID), req.ID, nil)
			return
		}
		if req.Project != "" && req.Project != manifest.Project {
			s.writeBrowserReviewError(w, http.StatusForbidden, "project",
				fmt.Sprintf("sealed recording %s was sealed for project %q, not %q; return to the project it was recorded in", req.ID, manifest.Project, req.Project), req.ID, nil)
			return
		}
		caller.Project = manifest.Project
	}
	switch req.Action {
	case "list":
		if req.Project != "" {
			caller.Project = req.Project
		}
		s.browserReviewList(w, r, caller, req)
	case "analyze", "retry":
		s.browserReviewAnalyze(w, r, caller, req)
	case "audition":
		s.browserReviewAudition(w, r, caller, req)
	case "accept":
		s.browserReviewAccept(w, r, caller, req)
	case "discard":
		s.browserReviewDiscard(w, r, caller, req)
	default:
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
			fmt.Sprintf("unknown capture review action %q; want list, analyze, retry, audition, accept or discard", req.Action), req.ID, nil)
	}
}

func (s *studioApp) decodeBrowserReviewRequest(w http.ResponseWriter, r *http.Request) (browserReviewRequest, bool) {
	var req browserReviewRequest
	if r.ContentLength > reviewRequestLimit {
		s.writeBrowserReviewError(w, http.StatusRequestEntityTooLarge, "invalid",
			fmt.Sprintf("capture review request exceeds %d bytes", reviewRequestLimit), "", nil)
		return req, true
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, reviewRequestLimit+1))
	if err != nil {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid", "read capture review request: "+err.Error(), "", nil)
		return req, true
	}
	if int64(len(data)) > reviewRequestLimit {
		s.writeBrowserReviewError(w, http.StatusRequestEntityTooLarge, "invalid",
			fmt.Sprintf("capture review request exceeds %d bytes", reviewRequestLimit), "", nil)
		return req, true
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid", "decode capture review request: "+err.Error(), "", nil)
		return req, true
	}
	if req.Schema != browserReviewSchema {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
			fmt.Sprintf("capture review schema %q, want %q", req.Schema, browserReviewSchema), req.ID, nil)
		return req, true
	}
	return req, false
}

// openReviewSealed resolves a sealed entry for review and applies the
// purpose, revision and gap-acceptance bindings shared by analyze,
// audition and accept. It returns the gaps so a refusal can name them.
func (s *studioApp) openReviewSealed(w http.ResponseWriter, caller takespool.Caller, req browserReviewRequest) (*takespool.SealedReader, *browserReviewGaps, bool) {
	if req.ID == "" {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid", "capture review requires a spool entry id", "", nil)
		return nil, nil, true
	}
	sealed, err := s.spool.OpenSealed(caller, req.ID)
	if err != nil {
		status, reason := browserPublishErrorShape(err)
		s.writeBrowserReviewError(w, status, reason, err.Error(), req.ID, nil)
		return nil, nil, true
	}
	manifest := sealed.Manifest()
	meta := sealed.Metadata()
	gaps := reviewGapsOf(meta, sealed.Blocks())
	if req.Purpose != "" && manifest.Purpose != req.Purpose {
		s.writeBrowserReviewError(w, http.StatusForbidden, "purpose",
			fmt.Sprintf("sealed recording %s was sealed for purpose %q, not %q; record it again for this purpose", req.ID, manifest.Purpose, req.Purpose), req.ID, &gaps)
		return nil, &gaps, true
	}
	if req.Revision == "" {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
			"capture review requires the revision the recording was made against", req.ID, &gaps)
		return nil, &gaps, true
	}
	if manifest.Revision != req.Revision {
		s.writeBrowserReviewError(w, http.StatusConflict, "stale-revision",
			fmt.Sprintf("sealed recording %s was made against revision %q, not the requested revision %q; record again against the current score", req.ID, manifest.Revision, req.Revision), req.ID, &gaps)
		return nil, &gaps, true
	}
	if req.SourceRevision != "" && manifest.SourceRevision != req.SourceRevision {
		s.writeBrowserReviewError(w, http.StatusConflict, "stale-source-revision",
			fmt.Sprintf("sealed recording %s was made against source revision %q, not the requested source revision %q; refresh Studio and record again", req.ID, manifest.SourceRevision, req.SourceRevision), req.ID, &gaps)
		return nil, &gaps, true
	}
	if gaps.needsAcceptance() && !req.AcceptGaps {
		s.writeBrowserReviewError(w, http.StatusConflict, "gaps-unaccepted",
			fmt.Sprintf("sealed recording %s has %d gap frames, %d final gap frames, %d discontinuities and incomplete=%t; review them and retry with acceptGaps to continue", req.ID, gaps.gapFrames(), gaps.FinalGapFrames, gaps.discontinuities(), gaps.Incomplete), req.ID, &gaps)
		return nil, &gaps, true
	}
	return sealed, &gaps, false
}

func metadataReviewGaps(meta takespool.Metadata) browserReviewGaps {
	return browserReviewGaps{FinalGapFrames: meta.FinalGapFrames, Incomplete: meta.Incomplete, Measured: false}
}

func reviewGapsOf(meta takespool.Metadata, blocks []takespool.Block) browserReviewGaps {
	gaps := metadataReviewGaps(meta)
	gaps.Measured = true
	var gapFrames uint64
	var disc int
	for _, block := range blocks {
		gapFrames += block.Timing.GapFrames
		if block.Timing.Flags != 0 || block.Timing.DeviceDropouts > 0 {
			disc++
		}
	}
	gaps.GapFrames = &gapFrames
	gaps.Discontinuities = &disc
	return gaps
}

func (s *studioApp) browserReviewAnalyze(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserReviewRequest) {
	if req.Purpose != string(analysisPurposeTranscription) && req.Purpose != string(analysisPurposeInstrument) {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "purpose",
			fmt.Sprintf("capture review purpose %q is unknown; want %q or %q", req.Purpose, analysisPurposeTranscription, analysisPurposeInstrument), req.ID, nil)
		return
	}
	instrumentName := "recorded"
	if req.Purpose == string(analysisPurposeInstrument) {
		if req.Name != "" && !recording.ValidName(req.Name) {
			s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
				"instrument name must be lowercase letters, digits or underscores, starting with a letter", req.ID, nil)
			return
		}
		if req.Name != "" {
			instrumentName = req.Name
		}
	}
	// A duplicate review of the same sealed entry returns the stored
	// result without a second backend call and without re-opening (and
	// re-hashing) the sealed PCM: the stored gaps and the cheap spool
	// Metadata carry every binding this reply needs. Retry always
	// re-analyzes.
	if req.Action == "analyze" {
		if state, ok := s.reviewState(caller, req.ID); ok {
			if state.InFlight != "" {
				s.writeBrowserReviewError(w, http.StatusConflict, "review-in-progress",
					fmt.Sprintf("sealed recording %s already has a %s in progress; retry when it finishes", req.ID, state.InFlight), req.ID, &state.Gaps)
				return
			}
			if state.Accepted {
				s.writeBrowserReviewError(w, http.StatusConflict, "already-accepted",
					fmt.Sprintf("sealed recording %s was already accepted as revision %s; it cannot be analyzed again", req.ID, state.AcceptedRevision), req.ID, &state.Gaps)
				return
			}
			if state.Purpose == req.Purpose && state.Revision == req.Revision {
				meta, err := s.spool.Metadata(caller, req.ID)
				if err != nil {
					s.deleteReviewState(req.ID)
					status, reason := browserPublishErrorShape(err)
					s.writeBrowserReviewError(w, status, reason, err.Error(), req.ID, nil)
					return
				}
				if meta.Purpose != req.Purpose {
					s.writeBrowserReviewError(w, http.StatusForbidden, "purpose",
						fmt.Sprintf("sealed recording %s was sealed for purpose %q, not %q; record it again for this purpose", req.ID, meta.Purpose, req.Purpose), req.ID, &state.Gaps)
					return
				}
				if req.SourceRevision != "" && meta.SourceRevision != req.SourceRevision {
					s.writeBrowserReviewError(w, http.StatusConflict, "stale-source-revision",
						fmt.Sprintf("sealed recording %s was made against source revision %q, not the requested source revision %q; refresh Studio and record again", req.ID, meta.SourceRevision, req.SourceRevision), req.ID, &state.Gaps)
					return
				}
				if state.Gaps.needsAcceptance() && !req.AcceptGaps {
					s.writeBrowserReviewError(w, http.StatusConflict, "gaps-unaccepted",
						fmt.Sprintf("sealed recording %s has %d gap frames, %d final gap frames, %d discontinuities and incomplete=%t; review them and retry with acceptGaps to continue", req.ID, state.Gaps.gapFrames(), state.Gaps.FinalGapFrames, state.Gaps.discontinuities(), state.Gaps.Incomplete), req.ID, &state.Gaps)
					return
				}
				s.writeBrowserReviewOK(w, http.StatusOK, caller, req, meta.Manifest, state, nil)
				return
			}
		}
	}
	sealed, gaps, fail := s.openReviewSealed(w, caller, req)
	if fail {
		return
	}
	manifest := sealed.Manifest()
	// One in-flight analysis per entry: claim it before any backend call
	// so a concurrent analyze/retry/accept for this ID is refused by name
	// instead of racing the stored state.
	claim, existed, accepted, inFlight := s.claimReviewAnalysis(caller, req, manifest)
	if accepted {
		s.writeBrowserReviewError(w, http.StatusConflict, "already-accepted",
			fmt.Sprintf("sealed recording %s was already accepted; it cannot be analyzed again", req.ID), req.ID, gaps)
		return
	}
	if inFlight != "" {
		s.writeBrowserReviewError(w, http.StatusConflict, "review-in-progress",
			fmt.Sprintf("sealed recording %s already has a %s in progress; retry when it finishes", req.ID, inFlight), req.ID, gaps)
		return
	}
	failClaim := func() { s.clearReviewClaim(claim, existed) }
	// The sealed entry is opened once for this request: the waveform and
	// the backend upload are both streamed from this one reader (the
	// spool WAV is rewound between the two streams).
	wav, err := reviewSpoolWAV(sealed, analysisPurpose(req.Purpose))
	if err != nil {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", err.Error(), req.ID, gaps)
		return
	}
	peaks, err := spoolWaveformPeaks(wav)
	if err != nil {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", "read sealed recording for its waveform: "+err.Error(), req.ID, gaps)
		return
	}
	waveform := &browserReviewWaveform{Rate: wav.Rate, Channels: wav.Channels, Frames: wav.Frames, Peaks: peaks}

	state := &browserReviewState{
		ID: req.ID, Project: caller.Project, Owner: caller.Owner, Purpose: req.Purpose,
		Revision: manifest.Revision, SourceRevision: manifest.SourceRevision, Generation: generationOrZero(manifest.Generation), Gaps: *gaps,
		Frames: wav.Frames, WAVBytes: wav.WAVBytes,
	}
	if req.Purpose == string(analysisPurposeTranscription) {
		options := transcription.DefaultOptions()
		if req.Grid != 0 {
			options.Grid = req.Grid
		}
		if req.Key != "" {
			options.Key = req.Key
		}
		if req.Meter != "" {
			options.Meter = req.Meter
		}
		if req.Tempo != 0 && !math.IsNaN(req.Tempo) && !math.IsInf(req.Tempo, 0) {
			options.Tempo = req.Tempo
		}
		result, err := s.transcribeReviewWAV(r.Context(), resetSpoolWAV(wav), options)
		if err != nil {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", err.Error(), req.ID, gaps)
			return
		}
		state.Transcription = &result
	} else {
		options := recording.DefaultOptions()
		if req.Root != 0 {
			options.Root = req.Root
		}
		if req.Layers != 0 {
			options.Layers = req.Layers
		}
		options.AutoPitch = req.AutoPitch
		data, err := s.analyzeReviewInstrumentWAV(r.Context(), resetSpoolWAV(wav), req.Revision, instrumentName, options)
		if err != nil {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", err.Error(), req.ID, gaps)
			return
		}
		pin, manifestID, hits, err := parseReviewedInstrument(data)
		if err != nil {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", err.Error(), req.ID, gaps)
			return
		}
		state.Pin, state.ManifestID, state.Hits = pin, manifestID, hits
	}
	if !s.storeClaimedReviewState(claim, state) {
		s.writeBrowserReviewError(w, http.StatusConflict, "review-in-progress",
			fmt.Sprintf("sealed recording %s was discarded or replaced while its analysis ran; analyze it again", req.ID), req.ID, gaps)
		return
	}
	s.writeBrowserReviewOK(w, http.StatusOK, caller, req, manifest, state, waveform)
}

// reviewSpoolWAV builds the bounded analysis WAV stream over an already
// opened sealed reader, with the same bounds analyzeSpool applies when it
// opens an entry itself: purpose, completeness, format and the purpose's
// WAV size limit are all refused by name before anything streams.
func reviewSpoolWAV(sealed *takespool.SealedReader, purpose analysisPurpose) (*spoolWAV, error) {
	manifest := sealed.Manifest()
	if manifest.Purpose != string(purpose) {
		return nil, fmt.Errorf("sealed recording %s was sealed for purpose %q, not %q analysis; record it again for this purpose", manifest.ID, manifest.Purpose, purpose)
	}
	meta := sealed.Metadata()
	if meta.Incomplete {
		return nil, fmt.Errorf("sealed recording %s is incomplete; review or discard it before analysis", manifest.ID)
	}
	if manifest.Rate <= 0 || manifest.Channels < 1 || manifest.Channels > 2 {
		return nil, fmt.Errorf("sealed recording %s has an unsupported format (%d Hz, %d channels)", manifest.ID, manifest.Rate, manifest.Channels)
	}
	limit := purpose.wavLimit()
	frameSize := int64(manifest.Channels * 4)
	w := &spoolWAV{
		Rate: manifest.Rate, Channels: manifest.Channels, Manifest: manifest,
		reader: sealed, frameSize: frameSize,
	}
	add := func(engineStart, frames int64, seg spoolSegment) {
		keep := frames
		if engineStart < 0 {
			if -engineStart >= frames {
				return
			}
			keep = frames + engineStart
			if !seg.silence {
				seg.pcmOffset += -engineStart * frameSize
			}
		}
		seg.frames = keep
		w.segments = append(w.segments, seg)
		w.Frames += keep
	}
	for _, block := range sealed.Blocks() {
		placed := capture.Place(block.Timing).EngineFrame
		if gap := int64(block.Timing.GapFrames); gap > 0 {
			add(placed-gap, gap, spoolSegment{silence: true})
		}
		add(placed, int64(block.Timing.Frames), spoolSegment{pcmOffset: int64(block.Offset)})
	}
	if w.Frames == 0 {
		return nil, fmt.Errorf("sealed recording %s contains no audio after the count-in; record again and play after the count-in", manifest.ID)
	}
	w.WAVBytes = 44 + w.Frames*frameSize
	if w.WAVBytes > limit {
		return nil, fmt.Errorf("sealed recording %s is %d bytes as WAV (44-byte header plus %d frames x %d channels x 4 bytes), over the %d MiB limit for %s analysis; trim it or record a shorter take", manifest.ID, w.WAVBytes, w.Frames, manifest.Channels, limit>>20, purpose)
	}
	w.header = wavFloat32Header(uint32(w.Frames*frameSize), manifest.Rate, manifest.Channels)
	return w, nil
}

// resetSpoolWAV rewinds a spool WAV stream so the same sealed entry can be
// streamed a second time (waveform first, backend upload second) without
// re-opening it. The stream reads the sealed PCM by absolute offset, so
// rewinding its cursor is the whole reset.
func resetSpoolWAV(wav *spoolWAV) *spoolWAV {
	wav.headerPos = 0
	wav.segIndex = 0
	wav.segBytes = 0
	wav.segOffset = 0
	wav.curSilence = false
	return wav
}

func (s *studioApp) transcribeReviewWAV(ctx context.Context, wav *spoolWAV, options transcription.Options) (transcription.Result, error) {
	tempo := ""
	if options.Tempo != 0 && !math.IsNaN(options.Tempo) && !math.IsInf(options.Tempo, 0) {
		tempo = strconv.FormatFloat(options.Tempo, 'f', -1, 64)
	}
	data, status, err := s.postSpoolMultipart(ctx, "/api/transcribe", []spoolField{
		{"tempo", tempo}, {"grid", strconv.Itoa(options.Grid)},
		{"key", options.Key}, {"meter", options.Meter},
	}, wav)
	if err != nil {
		return transcription.Result{}, err
	}
	if status != http.StatusOK {
		return transcription.Result{}, spoolBackendError(status, data)
	}
	var result transcription.Result
	if err := json.Unmarshal(data, &result); err != nil {
		return transcription.Result{}, fmt.Errorf("decode transcription result: %w", err)
	}
	return result, nil
}

func (s *studioApp) analyzeReviewInstrumentWAV(ctx context.Context, wav *spoolWAV, revision, name string, options recording.Options) ([]byte, error) {
	data, status, err := s.postSpoolMultipart(ctx, "/api/instrument-record", []spoolField{
		{"action", "analyze"}, {"name", name},
		{"root", strconv.Itoa(options.Root)}, {"layers", strconv.Itoa(options.Layers)},
		{"autoPitch", strconv.FormatBool(options.AutoPitch)}, {"revision", revision},
	}, wav)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, spoolBackendError(status, data)
	}
	return data, nil
}

// claimReviewAnalysis marks one analysis in flight for req.ID under
// reviewsMu. It returns the stored pointer to replace on success (a fresh
// placeholder for a first analysis, the existing reviewed state for a
// retry), whether that state already existed, and the accepted /
// in-flight refusals a concurrent caller must name.
func (s *studioApp) claimReviewAnalysis(caller takespool.Caller, req browserReviewRequest, manifest takespool.Manifest) (claim *browserReviewState, existed, accepted bool, inFlight string) {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	s.reviewsInitLocked()
	if cur, ok := s.reviews[req.ID]; ok && cur.Owner == caller.Owner && cur.Project == caller.Project {
		if cur.Accepted {
			return nil, true, true, ""
		}
		if cur.InFlight != "" {
			return nil, true, false, cur.InFlight
		}
		cur.InFlight = req.Action
		return cur, true, false, ""
	}
	claim = &browserReviewState{
		ID: req.ID, Project: caller.Project, Owner: caller.Owner, Purpose: req.Purpose,
		Revision: manifest.Revision, SourceRevision: manifest.SourceRevision, Generation: generationOrZero(manifest.Generation), InFlight: req.Action,
	}
	s.reviews[req.ID] = claim
	return claim, false, false, ""
}

// claimReviewAccept marks the reviewed state accepting under reviewsMu
// and reports the same refusals as claimReviewAnalysis. It also
// returns a snapshot of the claimed state taken under the same lock,
// after the disk-mark check: the caller builds its payload and reads
// AcceptUncertain from the snapshot, never from a copy taken before
// the claim (P10 — a concurrent accept marking the entry uncertain
// between the copy and the claim must not let a second plain post
// through).
func (s *studioApp) claimReviewAccept(caller takespool.Caller, id string) (claim *browserReviewState, snapshot *browserReviewState, accepted bool, inFlight string, missing bool) {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	cur, ok := s.reviews[id]
	if !ok || cur.Owner != caller.Owner || cur.Project != caller.Project {
		return nil, nil, false, "", true
	}
	if cur.Accepted {
		return nil, nil, true, "", false
	}
	if cur.InFlight != "" {
		return nil, nil, false, cur.InFlight, false
	}
	if s.reviewAcceptUnsettled(id) {
		cur.AcceptUncertain = true
	}
	cur.InFlight = "accept"
	return cur, copyReviewState(cur), false, "", false
}

// clearReviewClaim releases an in-flight mark after a failed action: a
// first-analysis placeholder is removed, a pre-existing reviewed state
// simply stops being in flight (its result stays stored).
func (s *studioApp) clearReviewClaim(claim *browserReviewState, existed bool) {
	if claim == nil {
		return
	}
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	if cur, ok := s.reviews[claim.ID]; ok && cur == claim {
		if existed {
			claim.InFlight = ""
		} else {
			delete(s.reviews, claim.ID)
		}
	}
}

// reviewAcceptUncertainName is the marker file persisted beside a
// spool entry while its accept is uncertain, so the mark survives a
// Studio restart. Discard and purge delete it with the entry.
const reviewAcceptUncertainName = "accept-uncertain"

func (s *studioApp) reviewAcceptUncertainPath(id string) string {
	if s.spoolDir == "" || !validSpoolID(id) {
		return ""
	}
	return filepath.Join(s.spoolDir, id, reviewAcceptUncertainName)
}

func (s *studioApp) reviewAcceptUncertainMarked(id string) bool {
	path := s.reviewAcceptUncertainPath(id)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func (s *studioApp) writeReviewAcceptUncertainMark(id string) error {
	return writeReviewSidecarDurable(s.reviewAcceptUncertainPath(id), []byte("accept-uncertain\n"))
}

func (s *studioApp) deleteReviewAcceptUncertainMark(id string) {
	s.deleteReviewAcceptSidecars(id)
}

// markReviewAcceptUncertain persists the uncertain mark beside the
// spool entry while the claim is still held (so a concurrent discard
// cannot delete the entry mid-write), then releases the claim with
// the mark set. The next accept settles from the saved request's
// receipt or resends it identically. A failed mark write is returned
// to the caller, which names it in its reply.
func (s *studioApp) markReviewAcceptUncertain(claim *browserReviewState) error {
	if claim == nil {
		return nil
	}
	err := s.writeReviewAcceptUncertainMark(claim.ID)
	s.reviewsMu.Lock()
	if cur, ok := s.reviews[claim.ID]; ok && cur == claim {
		cur.AcceptUncertain = true
		cur.InFlight = ""
	}
	s.reviewsMu.Unlock()
	return err
}

// storeClaimedReviewState replaces the claim placeholder with the fresh
// result only while the placeholder is still the stored state, so a
// concurrent accept or discard can never be silently overwritten.
func (s *studioApp) storeClaimedReviewState(claim *browserReviewState, state *browserReviewState) bool {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	s.reviewsInitLocked()
	if cur, ok := s.reviews[state.ID]; !ok || cur != claim {
		return false
	}
	// A retry re-analysis (and a first analysis after a restart) keeps
	// the accept-uncertain mark instead of silently clearing it.
	if claim.AcceptUncertain || s.reviewAcceptUnsettled(state.ID) {
		state.AcceptUncertain = true
	}
	if state.Generation == "" {
		state.Generation = claim.Generation
	}
	s.reviews[state.ID] = copyReviewState(state)
	return true
}

func copyReviewState(state *browserReviewState) *browserReviewState {
	if state == nil {
		return nil
	}
	cp := *state
	cp.Hits = append([]browserReviewHit(nil), state.Hits...)
	if state.Transcription != nil {
		result := *state.Transcription
		cp.Transcription = &result
	}
	if state.Gaps.GapFrames != nil {
		gapFrames := *state.Gaps.GapFrames
		cp.Gaps.GapFrames = &gapFrames
	}
	if state.Gaps.Discontinuities != nil {
		disc := *state.Gaps.Discontinuities
		cp.Gaps.Discontinuities = &disc
	}
	return &cp
}

func (s *studioApp) deleteReviewState(id string) {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	if s.reviews != nil {
		delete(s.reviews, id)
	}
}

// parseReviewedInstrument extracts the reviewed pack pin, manifest ID
// and hits from the backend instrument analysis document. Hit PCM never
// crosses this boundary. Hit indices are 0-based, matching accept's hits.
func parseReviewedInstrument(data []byte) (string, string, []browserReviewHit, error) {
	var doc struct {
		SHA256   string `json:"sha256"`
		Manifest struct {
			ID string `json:"id"`
		} `json:"manifest"`
		Hits []struct {
			Start      int     `json:"start"`
			End        int     `json:"end"`
			Rate       int     `json:"rate"`
			LoudnessDB float64 `json:"loudnessDB"`
			Peak       float64 `json:"peak"`
			PitchHz    float64 `json:"pitchHz"`
			Confidence float64 `json:"confidence"`
			Root       int     `json:"root"`
			TuneCents  float64 `json:"tuneCents"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", "", nil, fmt.Errorf("decode instrument analysis: %w", err)
	}
	if doc.SHA256 == "" || len(doc.Hits) == 0 || len(doc.Hits) > 256 {
		return "", "", nil, fmt.Errorf("instrument analysis returned no reviewed pack (pin %q, %d hits)", doc.SHA256, len(doc.Hits))
	}
	hits := make([]browserReviewHit, len(doc.Hits))
	for i, h := range doc.Hits {
		hits[i] = browserReviewHit{Index: i, Start: h.Start, End: h.End, Rate: h.Rate,
			LoudnessDB: h.LoudnessDB, Peak: h.Peak, PitchHz: h.PitchHz, Confidence: h.Confidence,
			Root: h.Root, TuneCents: h.TuneCents}
	}
	return doc.SHA256, doc.Manifest.ID, hits, nil
}

func (s *studioApp) browserReviewAudition(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserReviewRequest) {
	if req.Purpose != string(analysisPurposeTranscription) && req.Purpose != string(analysisPurposeInstrument) {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "purpose",
			fmt.Sprintf("capture review purpose %q is unknown; want %q or %q", req.Purpose, analysisPurposeTranscription, analysisPurposeInstrument), req.ID, nil)
		return
	}
	sealed, gaps, fail := s.openReviewSealed(w, caller, req)
	if fail {
		return
	}
	wav, err := reviewSpoolWAV(sealed, analysisPurpose(req.Purpose))
	if err != nil {
		s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed", err.Error(), req.ID, gaps)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprint(wav.WAVBytes))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, wav)
}

// savedAcceptRequest is the durably saved capture-accept write: the
// exact body of the first POST, with its purpose, owner/project
// binding and the captured revision pair + generation, written beside
// the sealed entry (accept-request.json, fsynced with its folder)
// before that POST leaves. An uncertain accept settles only from the
// matching write receipt for its request_id, or by resending this
// identical request — never from a request rebuilt later.
type savedAcceptRequest struct {
	RequestID      string          `json:"requestId"`
	Purpose        string          `json:"purpose"`
	Owner          string          `json:"owner"`
	Project        string          `json:"project"`
	Path           string          `json:"path"`
	Revision       string          `json:"revision"`
	SourceRevision string          `json:"sourceRevision"`
	Generation     string          `json:"generation"`
	Body           json.RawMessage `json:"body"`
	entryID        string
}

const (
	reviewAcceptPendingName  = "accept-pending"
	reviewAcceptRequestName  = "accept-request.json"
	reviewAcceptReceiptName  = "accept-receipt.json"
	reviewAcceptSidecarNames = reviewAcceptPendingName + "\x00" + reviewAcceptRequestName + "\x00" + reviewAcceptReceiptName
)

func generationOrZero(generation string) string {
	if generation == "" {
		return "0"
	}
	return generation
}

func (s *studioApp) reviewSidecarPath(id, name string) string {
	if s.spoolDir == "" || !validSpoolID(id) {
		return ""
	}
	return filepath.Join(s.spoolDir, id, name)
}

// writeReviewSidecarDurable writes one sidecar file beside a sealed
// entry and syncs both the file and its folder, so the record
// survives a restart (and a power loss) — the P12 fix: a failed write
// is returned, never silently dropped.
func writeReviewSidecarDurable(path string, data []byte) error {
	if path == "" {
		return fmt.Errorf("no spool entry directory for the accept record")
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// saveReviewAcceptRequest durably saves the exact accept request and
// its accept-pending mark beside the sealed entry, before the first
// POST. The request file lands first, so a crash between the two
// still leaves the saved request to settle from.
func (s *studioApp) saveReviewAcceptRequest(rec savedAcceptRequest) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	reqPath := s.reviewSidecarPath(recEntryID(rec), reviewAcceptRequestName)
	if err := writeReviewSidecarDurable(reqPath, data); err != nil {
		return err
	}
	if err := writeReviewSidecarDurable(s.reviewSidecarPath(recEntryID(rec), reviewAcceptPendingName), []byte(rec.RequestID+"\n")); err != nil {
		_ = os.Remove(reqPath)
		return err
	}
	return nil
}

func recEntryID(rec savedAcceptRequest) string { return rec.entryID }

func (s *studioApp) loadReviewAcceptRequest(id string) (savedAcceptRequest, bool, error) {
	var rec savedAcceptRequest
	path := s.reviewSidecarPath(id, reviewAcceptRequestName)
	if path == "" {
		return rec, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return rec, false, nil
		}
		return rec, false, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, false, fmt.Errorf("decode saved accept request: %w", err)
	}
	rec.entryID = id
	return rec, true, nil
}

func (s *studioApp) reviewAcceptPendingMarked(id string) bool {
	path := s.reviewSidecarPath(id, reviewAcceptPendingName)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func (s *studioApp) reviewAcceptRequestSaved(id string) bool {
	path := s.reviewSidecarPath(id, reviewAcceptRequestName)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// reviewAcceptUnsettled reports whether a previous accept POST may
// still be in flight or unconfirmed: a pending mark (written before
// the POST), an uncertain mark, or a saved request with no definite
// refusal recorded against it.
func (s *studioApp) reviewAcceptUnsettled(id string) bool {
	return s.reviewAcceptUncertainMarked(id) || s.reviewAcceptPendingMarked(id) || s.reviewAcceptRequestSaved(id)
}

func (s *studioApp) deleteReviewAcceptSidecars(id string) {
	for _, name := range append([]string{reviewAcceptUncertainName}, strings.Split(reviewAcceptSidecarNames, "\x00")...) {
		path := s.reviewSidecarPath(id, name)
		if path == "" {
			continue
		}
		_ = os.Remove(path)
		_ = os.Remove(path + ".tmp")
	}
}

func (s *studioApp) browserReviewAccept(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserReviewRequest) {
	meta, err := s.spool.Metadata(caller, req.ID)
	if err != nil {
		s.deleteReviewState(req.ID)
		status, reason := browserPublishErrorShape(err)
		s.writeBrowserReviewError(w, status, reason, err.Error(), req.ID, nil)
		return
	}
	state, reviewed := s.reviewState(caller, req.ID)
	gaps := metadataReviewGaps(meta)
	if reviewed {
		gaps = state.Gaps
	}
	if req.Purpose != "" && meta.Purpose != req.Purpose {
		s.writeBrowserReviewError(w, http.StatusForbidden, "purpose",
			fmt.Sprintf("sealed recording %s was sealed for purpose %q, not %q; record it again for this purpose", req.ID, meta.Purpose, req.Purpose), req.ID, &gaps)
		return
	}
	if req.Revision == "" {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid",
			"capture review requires the revision the recording was made against", req.ID, &gaps)
		return
	}
	if meta.Revision != req.Revision {
		s.writeBrowserReviewError(w, http.StatusConflict, "stale-revision",
			fmt.Sprintf("sealed recording %s was made against revision %q, not the requested revision %q; record again against the current score", req.ID, meta.Revision, req.Revision), req.ID, &gaps)
		return
	}
	if req.SourceRevision != "" && meta.SourceRevision != req.SourceRevision {
		s.writeBrowserReviewError(w, http.StatusConflict, "stale-source-revision",
			fmt.Sprintf("sealed recording %s was made against source revision %q, not the requested source revision %q; refresh Studio and record again", req.ID, meta.SourceRevision, req.SourceRevision), req.ID, &gaps)
		return
	}
	if req.Generation != "" && req.Generation != generationOrZero(meta.Generation) {
		s.writeBrowserReviewError(w, http.StatusConflict, "stale-generation",
			fmt.Sprintf("sealed recording %s was made against generation %q, not the requested generation %q; refresh Studio and record again", req.ID, generationOrZero(meta.Generation), req.Generation), req.ID, &gaps)
		return
	}
	if !reviewed || state.Purpose != req.Purpose || state.Revision != req.Revision {
		s.writeBrowserReviewError(w, http.StatusConflict, "not-reviewed",
			fmt.Sprintf("sealed recording %s has not been reviewed for purpose %q at revision %q; analyze it before accepting", req.ID, req.Purpose, req.Revision), req.ID, &gaps)
		return
	}
	if state.Accepted {
		s.writeBrowserReviewError(w, http.StatusConflict, "already-accepted",
			fmt.Sprintf("sealed recording %s was already accepted as revision %s; accept applies a review exactly once", req.ID, state.AcceptedRevision), req.ID, &gaps)
		return
	}
	if gaps.needsAcceptance() && !req.AcceptGaps {
		s.writeBrowserReviewError(w, http.StatusConflict, "gaps-unaccepted",
			fmt.Sprintf("sealed recording %s has %d gap frames, %d final gap frames, %d discontinuities and incomplete=%t; review them and retry with acceptGaps to continue", req.ID, gaps.gapFrames(), gaps.FinalGapFrames, gaps.discontinuities(), gaps.Incomplete), req.ID, &gaps)
		return
	}
	// The claimed snapshot (taken under reviewsMu after the disk-mark
	// check) is the only state the payload and the unsettled check
	// below may read — never the stale pre-claim copy (P10).
	claim, snapshot, accepted, inFlight, missing := s.claimReviewAccept(caller, req.ID)
	if missing {
		s.writeBrowserReviewError(w, http.StatusConflict, "not-reviewed",
			fmt.Sprintf("sealed recording %s has not been reviewed for purpose %q at revision %q; analyze it before accepting", req.ID, req.Purpose, req.Revision), req.ID, &gaps)
		return
	}
	if accepted {
		s.writeBrowserReviewError(w, http.StatusConflict, "already-accepted",
			fmt.Sprintf("sealed recording %s was already accepted; accept applies a review exactly once", req.ID), req.ID, &gaps)
		return
	}
	if inFlight != "" {
		s.writeBrowserReviewError(w, http.StatusConflict, "review-in-progress",
			fmt.Sprintf("sealed recording %s already has a %s in progress; retry when it finishes", req.ID, inFlight), req.ID, &gaps)
		return
	}
	failClaim := func() { s.clearReviewClaim(claim, true) }

	revision := snapshot.Revision
	if revision == "" {
		revision = req.Revision
	}
	sourceRevision := snapshot.SourceRevision
	if sourceRevision == "" {
		sourceRevision = meta.SourceRevision
	}
	generation := generationOrZero(snapshot.Generation)

	var keptHits []int
	base := map[string]any{}
	switch req.Purpose {
	case string(analysisPurposeTranscription):
		if snapshot.Transcription == nil || snapshot.Transcription.Source == "" {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed",
				fmt.Sprintf("sealed recording %s has no reviewed transcription to accept; analyze it again", req.ID), req.ID, &gaps)
			return
		}
		base["source"] = snapshot.Transcription.Source
	case string(analysisPurposeInstrument):
		if snapshot.Pin == "" {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "analysis-failed",
				fmt.Sprintf("sealed recording %s has no reviewed instrument pack to build; analyze it again", req.ID), req.ID, &gaps)
			return
		}
		kept, reason := reviewKeptHits(req.Hits, len(snapshot.Hits))
		if reason != "" {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid-hits",
				fmt.Sprintf("capture review kept hits %v are invalid for the %d reviewed hits of sealed recording %s; name each kept hit once, between 0 and %d", req.Hits, len(snapshot.Hits), req.ID, len(snapshot.Hits)-1), req.ID, &gaps)
			return
		}
		keptHits = kept
		base["takeId"] = snapshot.Pin
		base["scene"] = req.Scene
		base["hits"] = keptHits
	default:
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadRequest, "purpose",
			fmt.Sprintf("capture review purpose %q is unknown; want %q or %q", req.Purpose, analysisPurposeTranscription, analysisPurposeInstrument), req.ID, &gaps)
		return
	}
	path := "/api/source"
	if req.Purpose == string(analysisPurposeInstrument) {
		path = "/api/instrument-build"
	}
	// The commit runs detached from a browser disconnect and with a
	// commit-sized budget, like the /api/record and /api/intents paths:
	// a caller that leaves mid-accept must not silently lose the edit.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 120*time.Second)
	defer cancel()

	draftActive := func() bool {
		return req.Purpose == string(analysisPurposeTranscription) &&
			session.Current(r) != nil && session.Current(r).String("score-draft") != ""
	}

	// settleAccepted marks the accept proven, then purges. Only a
	// committed or unchanged receipt for the saved request_id (or
	// the core's success reply to it) reaches here.
	settleAccepted := func(outcome, acceptedRevision, requestID string) {
		if acceptedRevision == "" {
			acceptedRevision = revision
		}
		replyState := copyReviewState(snapshot)
		replyState.Accepted = true
		replyState.AcceptedRevision = acceptedRevision
		replyState.InFlight = ""
		s.markReviewAccepted(claim, acceptedRevision)
		purged, purgeErr := s.purgeReviewedEntry(caller, req.ID)
		resp := s.reviewResponse(caller, req, meta.Manifest, replyState, nil)
		resp.KeptHits = keptHits
		resp.Outcome = outcome
		resp.Accepted = true
		resp.AcceptedRevision = acceptedRevision
		if purged {
			resp.Purged = true
			s.deleteReviewState(req.ID)
		} else if purgeErr != nil {
			resp.Warning = "accepted, but the sealed recording could not be purged and is retained with its accepted marker: " + purgeErr.Error()
		}
		writeBrowserReviewJSON(w, http.StatusOK, resp)
	}

	// uncertainReply keeps the saved request and the pending mark,
	// releases the claim only after the uncertain mark is durable,
	// and answers outcome "unknown" — not confirmed yet.
	uncertainReply := func(err error) {
		markErr := s.markReviewAcceptUncertain(claim)
		msg := fmt.Sprintf("accept of sealed recording %s is uncertain: the outcome is not confirmed yet — an earlier accept may already have been applied; retrying accept resends the identical saved request or settles from its write receipt, and Discard stays available: %v", req.ID, err)
		if markErr != nil {
			msg += fmt.Sprintf("; the uncertain mark could not be saved and will not survive a restart: %v", markErr)
		}
		s.writeBrowserReviewError(w, http.StatusBadGateway, "accept-uncertain", msg, req.ID, &gaps)
	}

	var reply struct {
		Outcome       string `json:"outcome"`
		Revision      string `json:"revision"`
		RevisionAfter string `json:"revision_after"`
	}

	// handleAcceptResult classifies one send of the saved (or fresh)
	// accept request. requestID is that send's identity.
	handleAcceptResult := func(callErr error, requestID string) {
		if callErr == nil {
			rev := reply.RevisionAfter
			if rev == "" {
				rev = reply.Revision
			}
			settleAccepted(reply.Outcome, rev, requestID)
			return
		}
		if strings.Contains(callErr.Error(), "refused before sending") {
			s.deleteReviewAcceptSidecars(req.ID)
			failClaim()
			s.writeBrowserReviewError(w, http.StatusBadGateway, "accept-refused",
				fmt.Sprintf("accept of sealed recording %s was refused before sending: %v", req.ID, callErr), req.ID, &gaps)
			return
		}
		var unknown *writeUnknownError
		if errors.As(callErr, &unknown) {
			uncertainReply(callErr)
			return
		}
		var failure *backendError
		if !errors.As(callErr, &failure) {
			uncertainReply(callErr)
			return
		}
		if failure.Outcome == "conflict" || failure.Code == "request_id_conflict" || failure.Code == "recovery_conflict" {
			markErr := s.markReviewAcceptUncertain(claim)
			msg := fmt.Sprintf("accept of sealed recording %s stopped on a write conflict (%s): the saved accept request is retained beside the entry; read the named conflict before deciding anything: %v", req.ID, failure.Code, callErr)
			if markErr != nil {
				msg += fmt.Sprintf("; the uncertain mark could not be saved and will not survive a restart: %v", markErr)
			}
			s.writeBrowserReviewError(w, http.StatusConflict, "accept-conflict", msg, req.ID, &gaps)
			return
		}
		if isUnknownWriteOutcome(failure) || possiblyAppliedReviewFailure(failure) {
			// The reply may describe a landed write (a 5xx, a
			// preserved swap, files_changed, a rollback failure):
			// settle only from the matching receipt, else stay
			// uncertain with the saved request retained.
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			rec, rerr := s.backend.writeReceipt(rctx, requestID)
			cancel()
			if rerr == nil && rec.committed() {
				settleAccepted(rec.Outcome, rec.acceptedRevision(), requestID)
				return
			}
			uncertainReply(callErr)
			return
		}
		// Another client may have written identical score text.
		current := backendErrorRevision(failure)
		if current == "" {
			current = "unknown"
		}
		s.deleteReviewAcceptSidecars(req.ID)
		failClaim()
		suffix := ""
		if isRevisionMismatch(failure) {
			suffix = "; record again against the current score"
		}
		s.writeBrowserReviewError(w, failure.Status, "accept-refused",
			fmt.Sprintf("accept of sealed recording %s was refused: recorded against revision %s, the score is now at revision %s%s: %s", req.ID, revision, current, suffix, callErr.Error()), req.ID, &gaps)
	}

	// possiblyAppliedReviewRefusal recognizes a core reply that may
	// describe a landed write even though it is an error: status
	// >= 500, a preserved path, files_changed, code "write", or a
	// rollback-failure message. Such a reply is treated like a lost
	// reply (settle from the receipt or stay uncertain), never as a
	// plain refusal.
	saved, hasSaved, savedErr := s.loadReviewAcceptRequest(req.ID)
	if savedErr != nil {
		uncertainReply(savedErr)
		return
	}
	if hasSaved {
		if saved.Owner != caller.Owner || saved.Project != caller.Project || saved.Purpose != req.Purpose || saved.Path == "" || saved.RequestID == "" {
			uncertainReply(fmt.Errorf("the saved accept request is bound to another owner, project or purpose"))
			return
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		rec, rerr := s.backend.writeReceipt(rctx, saved.RequestID)
		cancel()
		if rerr == nil && rec.committed() {
			settleAccepted(rec.Outcome, rec.acceptedRevision(), saved.RequestID)
			return
		}
		if draftActive() {
			failClaim()
			s.writeBrowserReviewError(w, http.StatusConflict, "score-draft-active",
				"save or discard the score draft before accepting a transcription", req.ID, &gaps)
			return
		}
		callCtx := withWriteRequestID(withWritePreconditions(ctx, saved.Revision, saved.SourceRevision, saved.Generation), saved.RequestID)
		handleAcceptResult(s.backend.write(callCtx, saved.Path, saved.Body, &reply), saved.RequestID)
		return
	}
	if snapshot.AcceptUncertain {
		uncertainReply(fmt.Errorf("an earlier accept may already have been applied and no saved request survives for it; check the score, then Discard or re-analyze"))
		return
	}
	if draftActive() {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusConflict, "score-draft-active",
			"save or discard the score draft before accepting a transcription", req.ID, &gaps)
		return
	}
	requestID, err := newWriteRequestID()
	if err != nil {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadGateway, "accept-save-failed",
			fmt.Sprintf("accept of sealed recording %s was not sent: minting its request_id failed: %v", req.ID, err), req.ID, &gaps)
		return
	}
	bodyMap := make(map[string]any, len(base)+4)
	for k, v := range base {
		bodyMap[k] = v
	}
	bodyMap["request_id"] = requestID
	bodyMap["revision"] = revision
	bodyMap["source_revision"] = sourceRevision
	bodyMap["generation"] = generation
	bodyRaw, err := json.Marshal(bodyMap)
	if err != nil {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadGateway, "accept-save-failed",
			fmt.Sprintf("accept of sealed recording %s was not sent: encoding its request failed: %v", req.ID, err), req.ID, &gaps)
		return
	}
	rec := savedAcceptRequest{
		entryID: req.ID, RequestID: requestID, Purpose: req.Purpose,
		Owner: caller.Owner, Project: caller.Project, Path: path,
		Revision: revision, SourceRevision: sourceRevision, Generation: generation,
		Body: bodyRaw,
	}
	// Durably save the exact request (and the pending mark) beside
	// the sealed entry BEFORE the first POST, while the claim is
	// still held — nothing is posted if the save fails.
	if err := s.saveReviewAcceptRequest(rec); err != nil {
		failClaim()
		s.writeBrowserReviewError(w, http.StatusBadGateway, "accept-save-failed",
			fmt.Sprintf("accept of sealed recording %s was not sent: the accept request could not be saved durably beside the sealed entry — the uncertain mark could not be saved and will not survive a restart: %v", req.ID, err), req.ID, &gaps)
		return
	}
	callCtx := withWriteRequestID(withWritePreconditions(ctx, revision, sourceRevision, generation), requestID)
	handleAcceptResult(s.backend.write(callCtx, path, json.RawMessage(bodyRaw), &reply), requestID)
}

// possiblyAppliedReviewFailure recognizes a core error reply that may
// describe a landed write: status >= 500, a preserved path,
// files_changed, code "write", or a rollback-failure message.
func possiblyAppliedReviewFailure(failure *backendError) bool {
	if failure == nil {
		return false
	}
	if failure.Status >= 500 {
		return true
	}
	if len(failure.Data) > 0 {
		var doc struct {
			Preserved    json.RawMessage `json:"preserved"`
			FilesChanged bool            `json:"files_changed"`
			Code         string          `json:"code"`
		}
		if err := json.Unmarshal(failure.Data, &doc); err == nil {
			if len(doc.Preserved) > 0 || doc.FilesChanged || doc.Code == "write" {
				return true
			}
		}
	}
	return strings.Contains(strings.ToLower(failure.Message), "rollback failed")
}

// reviewKeptHits resolves an instrument accept's kept-hit indices: no
// indices means every reviewed hit; otherwise each index must be in range
// and named once, and at least one hit must be kept.
func reviewKeptHits(requested []int, total int) ([]int, string) {
	if requested == nil {
		kept := make([]int, total)
		for i := range kept {
			kept[i] = i
		}
		return kept, ""
	}
	if len(requested) == 0 || total == 0 {
		return nil, "empty"
	}
	seen := make(map[int]bool, len(requested))
	for _, i := range requested {
		if i < 0 || i >= total || seen[i] {
			return nil, "invalid"
		}
		seen[i] = true
	}
	return append([]int(nil), requested...), ""
}

// backendErrorRevision extracts the current revision a core refusal
// document carries, when it carries one.
func backendErrorRevision(failure *backendError) string {
	if failure == nil || len(failure.Data) == 0 {
		return ""
	}
	var doc struct {
		Revision      string `json:"revision"`
		RevisionAfter string `json:"revision_after"`
	}
	if err := json.Unmarshal(failure.Data, &doc); err != nil {
		return ""
	}
	if doc.Revision != "" {
		return doc.Revision
	}
	return doc.RevisionAfter
}

// isRevisionMismatch classifies a core refusal by its code or message
// (revision_mismatch, or the score-changed-on-disk wording), never by
// status alone: any 409 is not necessarily a revision mismatch.
func isRevisionMismatch(failure *backendError) bool {
	if failure == nil {
		return false
	}
	if len(failure.Data) > 0 {
		var doc struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(failure.Data, &doc); err == nil && doc.Code == "revision_mismatch" {
			return true
		}
	}
	msg := strings.ToLower(failure.Message)
	return strings.Contains(msg, "revision_mismatch") || strings.Contains(msg, "score changed on disk")
}

// markReviewAccepted records the accepted marker on the stored state
// under reviewsMu and drops the retained transcription payload, so an
// accepted state held for a failed purge stays small and cannot be
// accepted again in this process.
func (s *studioApp) markReviewAccepted(claim *browserReviewState, revision string) {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	cur, ok := s.reviews[claim.ID]
	if !ok || cur != claim {
		return
	}
	cur.Accepted = true
	cur.AcceptedRevision = revision
	cur.AcceptUncertain = false
	cur.InFlight = ""
	cur.Transcription = nil
}

// purgeReviewedEntry deletes the sealed entry after a verified accept.
// While any writer is registered for the ID the purge is refused (a
// sealed entry never has one; a registered writer means the entry is
// being recorded into again and must survive).
func (s *studioApp) purgeReviewedEntry(caller takespool.Caller, id string) (bool, error) {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	if _, registered := s.spoolWriters[id]; registered {
		return false, fmt.Errorf("writer-active: a capture writer is registered for sealed recording %s", id)
	}
	if err := s.spool.Discard(caller, id); err != nil {
		if errors.Is(err, takespool.ErrNotFound) {
			s.deleteReviewAcceptUncertainMark(id)
			return true, nil
		}
		return false, err
	}
	s.deleteReviewAcceptUncertainMark(id)
	delete(s.spoolWriters, id)
	return true, nil
}

func (s *studioApp) browserReviewDiscard(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserReviewRequest) {
	if req.ID == "" {
		s.writeBrowserReviewError(w, http.StatusBadRequest, "invalid", "capture review discard requires a spool entry id", "", nil)
		return
	}
	// Purpose binding still applies when the caller names one; a discard
	// never needs the revision the recording was made against.
	meta, err := s.spool.Metadata(caller, req.ID)
	if err != nil {
		status, reason := browserPublishErrorShape(err)
		s.writeBrowserReviewError(w, status, reason, err.Error(), req.ID, nil)
		return
	}
	if req.Purpose != "" && meta.Purpose != req.Purpose {
		gaps := metadataReviewGaps(meta)
		s.writeBrowserReviewError(w, http.StatusForbidden, "purpose",
			fmt.Sprintf("sealed recording %s was sealed for purpose %q, not %q; discard it with its sealed purpose", req.ID, meta.Purpose, req.Purpose), req.ID, &gaps)
		return
	}
	if state, ok := s.reviewState(caller, req.ID); ok && state.InFlight != "" {
		s.writeBrowserReviewError(w, http.StatusConflict, "review-in-progress",
			fmt.Sprintf("sealed recording %s already has a %s in progress; retry discard when it finishes", req.ID, state.InFlight), req.ID, &state.Gaps)
		return
	}
	// Hold spoolMu across the writer check and the discard: while a
	// writer is registered this entry is still being recorded, and a
	// concurrent recover must not register a writer between the check
	// and the deletion. The spool's own discard enforces the same rule
	// with the writer token; review discard refuses by name instead.
	s.spoolMu.Lock()
	_, writerActive := s.spoolWriters[req.ID]
	var discardErr error
	if !writerActive {
		discardErr = s.spool.Discard(caller, req.ID)
	}
	s.spoolMu.Unlock()
	if writerActive {
		gaps := metadataReviewGaps(meta)
		s.writeBrowserReviewError(w, http.StatusConflict, "writer-active",
			fmt.Sprintf("capture review discard of sealed recording %s refused: a writer is still recording into it (writer-active); seal or stop the writer, then discard", req.ID), req.ID, &gaps)
		return
	}
	if discardErr != nil {
		status, reason := browserPublishErrorShape(discardErr)
		s.writeBrowserReviewError(w, status, reason, discardErr.Error(), req.ID, nil)
		return
	}
	s.deleteReviewAcceptUncertainMark(req.ID)
	s.deleteReviewState(req.ID)
	resp := browserReviewResponse{Schema: browserReviewSchema, OK: true, ID: req.ID, Action: "discard",
		Purpose: req.Purpose, State: "discarded", Discarded: true}
	writeBrowserReviewJSON(w, http.StatusOK, resp)
}

func (s *studioApp) browserReviewList(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserReviewRequest) {
	entries := s.browserReviewEntries(caller)
	if entries == nil {
		entries = []browserReviewEntry{}
	}
	resp := browserReviewResponse{Schema: browserReviewSchema, OK: true, Action: "list", Entries: entries}
	writeBrowserReviewJSON(w, http.StatusOK, resp)
}

// browserReviewEntries lists only this caller's entries, served from the
// store's non-repairing summaries (owner-bound, no PCM hashing, no
// truncation or seal surgery): the caller's project, when named, filters
// on the manifest project before anything is loaded, exactly as the
// panel's owner-wide form does.
func (s *studioApp) browserReviewEntries(caller takespool.Caller) []browserReviewEntry {
	listed, err := s.spool.List(takespool.Caller{Owner: caller.Owner})
	if err != nil {
		return nil
	}
	var entries []browserReviewEntry
	for _, meta := range listed {
		if caller.Project != "" && meta.Project != caller.Project {
			continue
		}
		entries = append(entries, s.reviewEntry(takespool.Caller{Project: meta.Project, Owner: meta.Owner}, meta))
		if len(entries) >= reviewListLimit {
			break
		}
	}
	return entries
}

// browserReviewEntriesForOwner is the owner-wide form used by the Studio
// recorded panel: the same non-repairing listing, ordered by ID for the
// panel. It never verifies or repairs PCM, so rendering the panel costs
// no entry hashing and cannot delay a live writer's appends.
func (s *studioApp) browserReviewEntriesForOwner(owner string) []browserReviewEntry {
	if owner == "" || s.spool == nil {
		return nil
	}
	listed, err := s.spool.List(takespool.Caller{Owner: owner})
	if err != nil {
		return nil
	}
	s.spoolMu.Lock()
	activeWriters := make(map[string]bool, len(s.spoolWriters))
	for id := range s.spoolWriters {
		activeWriters[id] = true
	}
	s.spoolMu.Unlock()
	var entries []browserReviewEntry
	for _, meta := range listed {
		// The panel hides only entries with a registered writer (still
		// being recorded into). Every other entry — sealed, or an
		// abandoned open prefix needing recover — stays listed.
		if activeWriters[meta.ID] {
			continue
		}
		entries = append(entries, s.reviewEntry(takespool.Caller{Project: meta.Project, Owner: meta.Owner}, meta))
		if len(entries) >= reviewListLimit {
			break
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return entries
}

func (s *studioApp) reviewEntry(caller takespool.Caller, meta takespool.Metadata) browserReviewEntry {
	// An unsealed entry's row comes from its summary alone: Headroom
	// would load it (hashing every committed block under the store
	// mutex) on a cold cache, which a listing must never do. A sealed
	// entry's headroom is answered from its summary without a load.
	var head takespool.Headroom
	if meta.Sealed {
		head, _ = s.spool.Headroom(caller, meta.ID)
	}
	entry := browserReviewEntry{
		ID: meta.ID, Project: meta.Project, Purpose: meta.Purpose, Revision: meta.Revision, SourceRevision: meta.SourceRevision, Generation: generationOrZero(meta.Generation),
		Track: meta.Track, Scene: meta.Scene, Rate: meta.Rate, Channels: meta.Channels,
		State: meta.State, Sealed: meta.Sealed, Blocks: meta.Blocks, RawFrames: meta.RawFrames,
		PCMBytes: meta.PCMBytes, RemainingRawFrames: head.RemainingRawFrames,
		RemainingPCMBytes: head.RemainingPCMBytes, RemainingSeconds: head.RemainingSeconds,
		Gaps:        metadataReviewGaps(meta),
		ReviewState: meta.State,
	}
	if entry.ReviewState == "" {
		entry.ReviewState = "open"
	}
	if state, ok := s.reviewState(caller, meta.ID); ok {
		if state.Accepted {
			entry.ReviewState = "accepted"
		} else if state.AcceptUncertain {
			entry.ReviewState = "accept-uncertain"
		} else {
			entry.ReviewState = "reviewed"
		}
		entry.Gaps = state.Gaps
	}
	// The persisted marks survive a restart with no in-memory state.
	if entry.ReviewState != "accepted" && s.reviewAcceptUnsettled(meta.ID) {
		entry.ReviewState = "accept-uncertain"
	}
	return entry
}

func validSpoolID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (s *studioApp) spoolManifest(id string) (takespool.Manifest, error) {
	if s.spoolDir == "" || !validSpoolID(id) {
		return takespool.Manifest{}, fmt.Errorf("no capture spool directory")
	}
	f, err := os.Open(filepath.Join(s.spoolDir, id, "manifest.json"))
	if err != nil {
		return takespool.Manifest{}, err
	}
	defer f.Close()
	var manifest takespool.Manifest
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&manifest); err != nil {
		return takespool.Manifest{}, err
	}
	return manifest, nil
}

func (s *studioApp) reviewsInitLocked() {
	if s.reviews == nil {
		s.reviews = map[string]*browserReviewState{}
	}
}

// reviewState returns a copy of the stored state: stored states are
// never shared, so accept and analyze can replace them under reviewsMu
// while list and the panel read their own snapshots without racing the
// writers. An empty caller project matches any project (listing derives
// the per-entry project from its manifest); the owner must always match.
func (s *studioApp) reviewState(caller takespool.Caller, id string) (*browserReviewState, bool) {
	s.reviewsMu.Lock()
	defer s.reviewsMu.Unlock()
	state, ok := s.reviews[id]
	if !ok || state.Owner != caller.Owner || (caller.Project != "" && state.Project != caller.Project) {
		return nil, false
	}
	cp := copyReviewState(state)
	if s.reviewAcceptUnsettled(id) {
		cp.AcceptUncertain = true
	}
	return cp, true
}

// spoolWaveformPeaks streams a validated spool WAV (44-byte header first)
// into at most reviewWaveformPeaks absolute-peak buckets, one per bucket of
// frames. The WAV stream itself is never assembled in memory; the sealed
// reader behind it holds the entry's PCM.
func spoolWaveformPeaks(wav *spoolWAV) ([]float64, error) {
	buckets := wav.Frames
	if buckets > reviewWaveformPeaks {
		buckets = reviewWaveformPeaks
	}
	peaks := make([]float64, buckets)
	if wav.Frames == 0 || buckets == 0 {
		return peaks, nil
	}
	if _, err := io.CopyN(io.Discard, wav, 44); err != nil {
		return nil, err
	}
	frameBytes := int64(wav.Channels * 4)
	var frame int64
	var pending []byte
	buf := make([]byte, 32<<10)
	for {
		n, err := wav.Read(buf)
		if n > 0 {
			data := append(pending, buf[:n]...)
			whole := int64(len(data)) / frameBytes * frameBytes
			for off := int64(0); off < whole; off += frameBytes {
				peak := 0.0
				for ch := 0; ch < wav.Channels; ch++ {
					bits := binary.LittleEndian.Uint32(data[off+int64(ch*4):])
					v := math.Abs(float64(math.Float32frombits(bits)))
					if v > peak {
						peak = v
					}
				}
				bucket := frame * buckets / wav.Frames
				if peak > peaks[bucket] {
					peaks[bucket] = peak
				}
				frame++
			}
			pending = append([]byte(nil), data[whole:]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return peaks, nil
}

func wavBytesOf(frames int64, channels int) int64 { return 44 + frames*int64(channels*4) }

func (s *studioApp) writeBrowserReviewOK(w http.ResponseWriter, status int, caller takespool.Caller, req browserReviewRequest, manifest takespool.Manifest, state *browserReviewState, waveform *browserReviewWaveform) {
	writeBrowserReviewJSON(w, status, s.reviewResponse(caller, req, manifest, state, waveform))
}

func (s *studioApp) reviewResponse(caller takespool.Caller, req browserReviewRequest, manifest takespool.Manifest, state *browserReviewState, waveform *browserReviewWaveform) browserReviewResponse {
	head, _ := s.spool.Headroom(caller, req.ID)
	resp := browserReviewResponse{
		Schema: browserReviewSchema, OK: true, ID: req.ID, Action: req.Action,
		Purpose: state.Purpose, Revision: manifest.Revision, SourceRevision: manifest.SourceRevision,
		Rate: manifest.Rate, Channels: manifest.Channels,
		RemainingSeconds: head.RemainingSeconds, RemainingRawFrames: head.RemainingRawFrames,
		RemainingPCMBytes: head.RemainingPCMBytes, Gaps: &state.Gaps, Waveform: waveform,
		Hits: state.Hits, Pin: state.Pin, Accepted: state.Accepted,
		AcceptedRevision: state.AcceptedRevision,
	}
	resp.State = "reviewed"
	if state.Accepted {
		resp.State = "accepted"
	}
	// Kept frames (preroll removed) are stored with the review at analyze
	// time, so duplicate-review and accept replies report the same count
	// as the analyze that produced them.
	resp.Frames = state.Frames
	resp.WAVBytes = state.WAVBytes
	if waveform != nil {
		resp.Frames = waveform.Frames
		resp.WAVBytes = wavBytesOf(waveform.Frames, manifest.Channels)
	}
	if state.Transcription != nil {
		resp.TranscriptionNotes = len(state.Transcription.Notes)
	}
	return resp
}

func (s *studioApp) writeBrowserReviewError(w http.ResponseWriter, status int, reason, message, id string, gaps *browserReviewGaps) {
	body := strings.TrimSpace(message)
	if body == "" {
		body = reason
	}
	outcome := ""
	switch reason {
	case "accept-uncertain":
		outcome = "unknown"
	case "accept-refused":
		outcome = "refused"
	case "accept-conflict":
		outcome = "conflict"
	}
	writeBrowserReviewJSON(w, status, browserReviewResponse{
		Schema: browserReviewSchema, OK: false, Error: body, StopReason: reason, Outcome: outcome, ID: id, Gaps: gaps,
	})
}

func writeBrowserReviewJSON(w http.ResponseWriter, status int, resp browserReviewResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}
