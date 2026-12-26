package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/project"
)

//go:embed studio-history.js
var studioHistoryScript []byte

func (s *studio) historyScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(studioHistoryScript)
}

const (
	studioEditHistoryLimit      = 512
	studioTransportHistoryLimit = 512
)

type studioHistoryEntry struct {
	ID             uint64    `json:"id"`
	At             time.Time `json:"at"`
	Label          string    `json:"label"`
	RevisionBefore string    `json:"revisionBefore"`
	RevisionAfter  string    `json:"revisionAfter"`
	Diff           string    `json:"diff"`
	// Outside is a change made outside Studio to a project of several source
	// files: Studio saw only the score's bytes change, so undoing it here
	// could restore half of it, and it is not offered.
	Outside      bool `json:"outside,omitempty"`
	files        []studioAuxiliaryFile
	beforeSource []byte
	afterSource  []byte
}

type studioTransportEvent struct {
	Seq    uint64    `json:"seq"`
	At     time.Time `json:"at"`
	Bar    int64     `json:"bar"`
	Step   int64     `json:"step"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail"`
	swap   bool      // the engine was swapped; for the live record, never in the document
}

type studioHistory struct {
	mu                  sync.Mutex
	multiFile           bool // the project has several source files; set before observe
	edits               []studioHistoryEntry
	events              []studioTransportEvent
	undoStack           []uint64
	redoStack           []uint64
	nextEditID          uint64
	nextEventSeq        uint64
	lastSource          []byte
	lastRevision        string
	pendingTakeRevision string
}

type studioHistorySnapshot struct {
	Edits          []studioHistoryEntry   `json:"edits"`
	Events         []studioTransportEvent `json:"events"`
	CanUndo        bool                   `json:"canUndo"`
	CanRedo        bool                   `json:"canRedo"`
	Revision       string                 `json:"revision"`
	SourceRevision string                 `json:"source_revision,omitempty"`
	Generation     string                 `json:"generation,omitempty"`
}

type studioHistoryWriteKind uint8

const (
	studioHistoryWriteNew studioHistoryWriteKind = iota
	studioHistoryWriteUndo
	studioHistoryWriteRedo
	studioHistoryWriteRevert
	studioHistoryWriteExternal
)

func newStudioHistory(source []byte) *studioHistory {
	return &studioHistory{lastSource: bytes.Clone(source), lastRevision: studioRevision(source)}
}

// expectRecordedTake arms the playback handoff before source exchange. The
// returned cancellation restores the prior handoff if the commit fails.
func (h *studioHistory) expectRecordedTake(revision string) func() {
	if revision == "" {
		return nil
	}
	h.mu.Lock()
	previous := h.pendingTakeRevision
	h.pendingTakeRevision = revision
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.pendingTakeRevision == revision {
			h.pendingTakeRevision = previous
		}
	}
}

// consumeRecordedTake settles the recording handoff for one publication.
//
// Rule: the handoff is keyed by playback content and covers only the next
// publication poll makes after the take. If that publication has the take's
// content, it is the take's own offer and is not logged as queued. If it has
// other content (a later edit or a revert, as in take T then revert to A), the
// take's offer was never published, so the handoff is dropped and the
// publication is logged. Either way the handoff cannot outlive one
// publication, so content that later returns to T is logged normally.
func (h *studioHistory) consumeRecordedTake(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	armed := h.pendingTakeRevision
	h.pendingTakeRevision = ""
	return key != "" && armed == key
}

// record keeps transport activity in its own bounded ring. It never changes
// the source edit history or its undo stack.
func (h *studioHistory) record(kind, detail string, bar, step int64, _ string) {
	h.recordEvent(kind, detail, bar, step, false)
}

// recordEvent records one transport event. swap marks an engine swap, for the
// live record; it is set in the same locked step, so another handler's event
// cannot be marked, and it never reaches the history document.
func (h *studioHistory) recordEvent(kind, detail string, bar, step int64, swap bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextEventSeq++
	h.events = append(h.events, studioTransportEvent{
		Seq: h.nextEventSeq, At: time.Now().UTC(), Bar: bar, Step: step, Kind: kind, Detail: detail, swap: swap,
	})
	if len(h.events) > studioTransportHistoryLimit {
		h.events = append([]studioTransportEvent(nil), h.events[len(h.events)-studioTransportHistoryLimit:]...)
	}
}

// recentEvents lists up to max transport events from the span before now,
// oldest first, for a glitch event. It copies; the ring is not changed.
func (h *studioHistory) recentEvents(now time.Time, span time.Duration, max int) []runlog.Recent {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []runlog.Recent
	for i := len(h.events) - 1; i >= 0 && len(out) < max; i-- {
		ago := now.Sub(h.events[i].At)
		if ago > span {
			break
		}
		if ago < 0 {
			ago = 0
		}
		out = append(out, runlog.Recent{
			AgoMS: runlog.Num(float64(ago) / float64(time.Millisecond)),
			Kind:  recentKind(h.events[i].Kind, h.events[i].swap), Detail: h.events[i].Detail,
		})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (h *studioHistory) observe(source []byte, _ int64, _ int64) bool {
	revision := studioRevision(source)
	h.mu.Lock()
	defer h.mu.Unlock()
	if revision == h.lastRevision {
		return false
	}
	entry := h.recordSourceWriteLocked(h.lastSource, source, "External file change", studioHistoryWriteExternal, 0)
	if h.multiFile {
		for i := range h.edits {
			if h.edits[i].ID == entry.ID {
				h.edits[i].Outside = true
			}
		}
	}
	return true
}

func (h *studioHistory) recordSourceWrite(before, after []byte, label string, kind studioHistoryWriteKind, targetID uint64) studioHistoryEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.recordSourceWriteLocked(before, after, label, kind, targetID)
}

func (h *studioHistory) recordSourceWriteLocked(before, after []byte, label string, kind studioHistoryWriteKind, targetID uint64) studioHistoryEntry {
	h.nextEditID++
	var beforeSource []byte
	// Adjacent writes usually describe the same score snapshot at this
	// boundary. Reuse the tracked immutable snapshot only after an exact byte
	// comparison; caller-owned buffers are never retained or shared.
	if bytes.Equal(h.lastSource, before) {
		beforeSource = h.lastSource
	} else {
		beforeSource = bytes.Clone(before)
	}
	afterSource := bytes.Clone(after)
	entry := studioHistoryEntry{
		ID: h.nextEditID, At: time.Now().UTC(), Label: normalizeStudioHistoryLabel(label),
		RevisionBefore: studioRevision(before), RevisionAfter: studioRevision(after),
		Diff: studioUnifiedDiff(before, after), beforeSource: beforeSource, afterSource: afterSource,
	}
	h.edits = append(h.edits, entry)
	if len(h.edits) > studioEditHistoryLimit {
		h.edits = append([]studioHistoryEntry(nil), h.edits[len(h.edits)-studioEditHistoryLimit:]...)
	}
	h.lastSource = entry.afterSource
	h.lastRevision = entry.RevisionAfter

	switch kind {
	case studioHistoryWriteUndo:
		h.popID(&h.undoStack, targetID)
		h.redoStack = append(h.redoStack, targetID)
	case studioHistoryWriteRedo:
		h.popID(&h.redoStack, targetID)
		h.undoStack = append(h.undoStack, targetID)
	case studioHistoryWriteRevert:
		h.undoStack = append(h.undoStack, entry.ID)
		h.redoStack = nil
	case studioHistoryWriteNew, studioHistoryWriteExternal:
		h.undoStack = append(h.undoStack, entry.ID)
		h.redoStack = nil
	}
	h.pruneStacksLocked()
	return cloneStudioHistoryEntry(entry)
}

func (h *studioHistory) popID(stack *[]uint64, id uint64) {
	current := *stack
	if len(current) != 0 && current[len(current)-1] == id {
		*stack = current[:len(current)-1]
		return
	}
	for i := len(current) - 1; i >= 0; i-- {
		if current[i] == id {
			*stack = append(current[:i], current[i+1:]...)
			return
		}
	}
}

func (h *studioHistory) pruneStacksLocked() {
	oldest := uint64(0)
	if len(h.edits) > 0 {
		oldest = h.edits[0].ID
	}
	prune := func(ids []uint64) []uint64 {
		result := ids[:0]
		for _, id := range ids {
			if id >= oldest && oldest != 0 {
				result = append(result, id)
			}
		}
		return result
	}
	h.undoStack = prune(h.undoStack)
	h.redoStack = prune(h.redoStack)
}

func (h *studioHistory) entry(id uint64) (studioHistoryEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.edits) - 1; i >= 0; i-- {
		if h.edits[i].ID == id {
			return cloneStudioHistoryEntry(h.edits[i]), true
		}
	}
	return studioHistoryEntry{}, false
}

func (h *studioHistory) undoEntry() (studioHistoryEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.undoStack) == 0 {
		return studioHistoryEntry{}, false
	}
	return h.entryLocked(h.undoStack[len(h.undoStack)-1])
}

func (h *studioHistory) redoEntry() (studioHistoryEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.redoStack) == 0 {
		return studioHistoryEntry{}, false
	}
	return h.entryLocked(h.redoStack[len(h.redoStack)-1])
}

func (h *studioHistory) entryLocked(id uint64) (studioHistoryEntry, bool) {
	for i := len(h.edits) - 1; i >= 0; i-- {
		if h.edits[i].ID == id {
			return cloneStudioHistoryEntry(h.edits[i]), true
		}
	}
	return studioHistoryEntry{}, false
}

func (h *studioHistory) snapshot() []studioTransportEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make([]studioTransportEvent, len(h.events))
	for i := range h.events {
		result[i] = h.events[len(h.events)-1-i]
	}
	return result
}

// setMultiFile records whether the project has several source files, which
// decides whether an outside change can be undone in Studio.
func (h *studioHistory) setMultiFile(multiFile bool) {
	h.mu.Lock()
	h.multiFile = multiFile
	h.mu.Unlock()
}

func (h *studioHistory) outsideLocked(id uint64) bool {
	for _, entry := range h.edits {
		if entry.ID == id {
			return entry.Outside
		}
	}
	return false
}

func (h *studioHistory) historySnapshot() studioHistorySnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := studioHistorySnapshot{
		Edits:   make([]studioHistoryEntry, len(h.edits)),
		Events:  make([]studioTransportEvent, len(h.events)),
		CanUndo: len(h.undoStack) != 0 && !h.outsideLocked(h.undoStack[len(h.undoStack)-1]), CanRedo: len(h.redoStack) != 0,
		Revision: h.lastRevision,
	}
	for i := range h.edits {
		result.Edits[i] = cloneStudioHistoryEntry(h.edits[len(h.edits)-1-i])
	}
	for i := range h.events {
		result.Events[i] = h.events[len(h.events)-1-i]
	}
	return result
}

func cloneStudioHistoryEntry(entry studioHistoryEntry) studioHistoryEntry {
	entry.files = cloneStudioFiles(entry.files)
	entry.beforeSource = bytes.Clone(entry.beforeSource)
	entry.afterSource = bytes.Clone(entry.afterSource)
	return entry
}

func normalizeStudioHistoryLabel(label string) string {
	label = strings.Join(strings.Fields(label), " ")
	if label == "" {
		return "Source edited"
	}
	runes := []rune(label)
	if len(runes) > 160 {
		label = string(runes[:160])
	}
	return label
}

func studioEditLabel(edit studioEdit) string {
	if edit.Label != "" {
		return edit.Label
	}
	if edit.Action == "vary" {
		return fmt.Sprintf("Placement %s now uses its own pattern %s", edit.Name, edit.NewName)
	}
	if edit.Action == "performance-scale" && edit.PerformanceScale != nil {
		return fmt.Sprintf("Performance · %s duration scaled %d/%d", edit.Pattern, edit.PerformanceScale.Numerator, edit.PerformanceScale.Denominator)
	}
	if edit.Action == "performance-pitch" {
		return "Performance · " + edit.Pattern + " pitch shaped"
	}
	if edit.Action == "project" {
		return "Project title, tempo, and key changed"
	}
	if edit.Action == "audio-track" {
		return "Audio track added · " + edit.NewName
	}
	if edit.Action == "warp-clip" {
		name := edit.Pattern
		if edit.WarpPlacement != "" {
			name = edit.WarpPlacement
		}
		switch {
		case edit.WarpMap == "unlink":
			return "Unlink warp group · " + name
		case edit.WarpMap == "off":
			return "Reset warp · " + name
		case len(edit.WarpLink) != 0:
			return fmt.Sprintf("Link and warp %d recordings · %s", len(edit.WarpLink)+1, name)
		}
		if edit.WarpPlacement != "" {
			return "Warp placement · " + edit.WarpPlacement
		}
		return "Warp clip · " + edit.Pattern
	}
	if edit.Action == "clip-settings" {
		return "Audio region edited · " + edit.Pattern
	}
	if edit.Action == "clip-bind" {
		return fmt.Sprintf("Audio clip · %s assigned to %s / %s", edit.Pattern, edit.Scene, edit.Track)
	}
	if edit.Action == "automation-set" {
		return fmt.Sprintf("Automation · %s / %s set", edit.Scene, edit.Path)
	}
	if edit.Action == "automation-remove" {
		return fmt.Sprintf("Automation · %s / %s removed", edit.Scene, edit.Path)
	}
	if edit.Action == "undo" || edit.Action == "redo" {
		return edit.Label
	}
	if edit.Action == "revert" {
		return "History reverted"
	}
	if edit.Action == "record" {
		if edit.Pattern != "" {
			return fmt.Sprintf("Take committed · %s · %d notes", edit.Pattern, edit.Count)
		}
		return fmt.Sprintf("Take committed · %d notes across %d patterns", edit.Count, edit.PatternCount)
	}
	if edit.Action == "move" {
		return fmt.Sprintf("Song block %d moved to %d", edit.Index+1, edit.Target+1)
	}
	if edit.Action == "bars" {
		return fmt.Sprintf("Song block %d set to %d bars", edit.Index+1, edit.Bars)
	}
	if edit.Action == "append" {
		return fmt.Sprintf("Arrangement · %s added for %d bars", edit.Scene, edit.Bars)
	}
	if edit.Action == "delete" || edit.Action == "scene" || edit.Action == "duplicate" && edit.Pattern == "" {
		return fmt.Sprintf("Arrangement · block %d · %s", edit.Index+1, edit.Action)
	}
	if edit.Action == "duplicate" {
		return fmt.Sprintf("Pattern · %s duplicated as %s", edit.Pattern, edit.NewName)
	}
	if edit.Action == "settings" {
		return fmt.Sprintf("Pattern · %s timing and transpose changed", edit.Pattern)
	}
	if edit.Action == "bind" {
		return fmt.Sprintf("Scene · %s / %s assigned %s", edit.Scene, edit.Track, edit.Pattern)
	}
	if edit.Action == "step" {
		return fmt.Sprintf("Pattern · %s / %s step %d edited", edit.Pattern, edit.Lane, edit.Step+1)
	}
	if edit.Action == "range" && edit.Range != nil {
		return fmt.Sprintf("Pattern · %s / %s steps %d–%d · %s", edit.Pattern, edit.Lane, edit.Range.First+1, edit.Range.Last+1, edit.Range.Operation)
	}
	if edit.Action == "resize" {
		return fmt.Sprintf("Pattern · %s resized to %d steps", edit.Pattern, edit.Length)
	}
	if edit.Pattern != "" {
		what := "toggled"
		if edit.Pitch != nil {
			what = "pitch changed"
		} else if edit.Modifier != "" {
			what = edit.Modifier + " changed"
		}
		if edit.Lane != "" {
			return fmt.Sprintf("Grid · %s / %s step %d %s", edit.Pattern, edit.Lane, edit.Step+1, what)
		}
		return fmt.Sprintf("Grid · %s step %d %s", edit.Pattern, edit.Step+1, what)
	}
	return "Source saved"
}

func (s *studio) observeHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	source, err := os.ReadFile(s.path)
	if err != nil || s.history == nil {
		return
	}
	s.history.setMultiFile(studioProjectHasSeveralFiles(s.path))
	s.history.observe(source, 0, 0)
}

func (s *studio) historyPosition() (bar, step int64) {
	if s.transport == nil {
		return 0, 0
	}
	return historyPosition(s.transport.snapshot())
}

func (s *studio) watchHistory(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.observeHistory()
		}
	}
}

func historyPosition(state transportSnapshot) (bar, step int64) {
	if !state.Playing && state.Bar == 1 && state.Landed == 0 {
		return 0, 0
	}
	return state.Bar, state.Step
}

func (s *studio) historyState(w http.ResponseWriter, _ *http.Request) {
	s.observeHistory()
	snapshot := s.history.historySnapshot()
	if source, err := os.ReadFile(s.path); err == nil {
		snapshot.SourceRevision, _ = capturedScoreRevision(s.path, source)
	}
	snapshot.Generation = readGenerationBestEffort(s.path)
	studioJSON(w, http.StatusOK, snapshot)
}

func (s *studio) undo(w http.ResponseWriter, r *http.Request) {
	s.applyHistoryRequest(w, r, "undo", 0)
}

func (s *studio) redo(w http.ResponseWriter, r *http.Request) {
	s.applyHistoryRequest(w, r, "redo", 0)
}

func (s *studio) revertHistory(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "history id must be a positive integer"})
		return
	}
	s.applyHistoryRequest(w, r, "revert", id)
}

func (s *studio) applyHistoryRequest(w http.ResponseWriter, r *http.Request, operation string, id uint64) {
	request, ok := studioRequest(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := studioRecoveryConflict(s.path); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	current, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	bar, step := s.historyPosition()
	s.history.setMultiFile(studioProjectHasSeveralFiles(s.path))
	s.history.observe(current, bar, step)
	currentRevision := studioRevision(current)
	if currentRevision != request.Revision {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "score changed on disk; reload before changing history", "revision": currentRevision})
		return
	}
	// Prefer the shared durable edit-log cursor when Studio's in-memory
	// history lacks the entry (e.g. after CLI undo/redo or server restart).
	// External multi-file edits recorded in in-memory history keep their
	// Outside=true refusal guard below.
	var target studioHistoryEntry
	var found bool
	switch operation {
	case "undo":
		target, found = s.history.undoEntry()
	case "redo":
		target, found = s.history.redoEntry()
	case "revert":
		target, found = s.history.entry(id)
	}
	if !found && (operation == "undo" || operation == "redo") {
		var entry editlog.HistoryEntry
		var restored []byte
		var aux []editlog.RestoreFile
		var perr error
		if operation == "undo" {
			entry, restored, aux, perr = editlog.PeekUndoFiles(s.path, current)
		} else {
			entry, restored, aux, perr = editlog.PeekRedoFiles(s.path, current)
		}
		if perr == nil {
			for _, f := range aux {
				mode := os.FileMode(0o644)
				if info, serr := os.Stat(f.Abs); serr == nil {
					mode = info.Mode().Perm()
				}
				request.historyFiles = append(request.historyFiles, studioAuxiliaryFile{Path: f.Abs, Before: f.Current, After: f.Data, Mode: mode})
			}
			request.Action = operation
			request.Label = strings.ToUpper(operation[:1]) + operation[1:] + " \u00b7 " + entry.Label
			kind := studioHistoryWriteUndo
			if operation == "redo" {
				kind = studioHistoryWriteRedo
			}
			s.commitSourceLocked(w, request, current, restored, nil, kind, 0)
			return
		}
	}
	if !found {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "there is no matching history edit"})
		return
	}
	if target.Outside && operation != "redo" {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "this change was made outside Studio in a project of several files; Studio saw only the score change, so it cannot undo it without leaving the other files as they are"})
		return
	}
	from, to := target.beforeSource, target.afterSource
	if operation == "undo" || operation == "revert" {
		from, to = target.afterSource, target.beforeSource
	}
	updated, err := studioApplySourceDiff(current, from, to)
	if err != nil {
		// Say which hunk could not be placed and why.
		studioJSON(w, http.StatusConflict, map[string]any{"error": "history edit no longer matches the score on disk: " + err.Error() + "; nothing was changed"})
		return
	}
	request.historyFiles = cloneStudioFiles(target.files)
	if operation == "undo" || operation == "revert" {
		for i := range request.historyFiles {
			file := &request.historyFiles[i]
			file.Before, file.After = file.After, file.Before
		}
	}
	request.Action = operation
	request.Label = strings.ToUpper(operation[:1]) + operation[1:] + " · " + target.Label
	kind := studioHistoryWriteUndo
	switch operation {
	case "redo":
		kind = studioHistoryWriteRedo
	case "revert":
		kind = studioHistoryWriteRevert
	}
	s.commitSourceLocked(w, request, current, updated, nil, kind, target.ID)
}

func (s *studio) commitSourceLocked(w http.ResponseWriter, edit studioEdit, current, updated []byte, beforeSwap func(), historyKind studioHistoryWriteKind, targetID uint64) {
	outcome := s.commitMutationLocked(edit, current, studioMutation{Source: updated, Files: edit.historyFiles}, beforeSwap, historyKind, targetID, commitHook{admission: studioAdmission(w), historyError: true})
	outcome.write(w)
}

type commitHook struct {
	admission  *writeAdmission
	checkpoint func(takejournal.Stage) // take journal boundary; nil for ordinary edits
	envelope   *edits.Envelope         // logged after a successful write; nil logs an empty intent list
	// historyError keeps the undo, redo and revert error text for a failed
	// auxiliary write ("history file write failed"), which clients already see.
	historyError bool
	// compiled is the project already compiled from exactly the mutation's
	// source and files; the tail then skips its own compile. state, when set,
	// is the compiled state it came from, which the studio keeps after the
	// commit as the next edit's base.
	compiled *project.Project
	state    *project.State
}

type commitOutcome struct {
	Status         int
	Response       map[string]any
	Written        bool
	SourceRevision string
}

func (o commitOutcome) write(w http.ResponseWriter) {
	if o.Status == http.StatusOK && o.SourceRevision != "" {
		w.Header().Set("X-Cicada-Write-Source-Revision", o.SourceRevision)
	}
	studioJSON(w, o.Status, o.Response)
}

// commitMutationLocked is the single commit tail: compile with auxiliary
// overrides, re-check the revision, exchange the score atomically, write
// auxiliary files with rollback, record history, append the edit log.
// Callers hold s.mu and have already run studioRecoveryConflict. It never
// writes an HTTP response itself.
func (s *studio) commitMutationLocked(edit studioEdit, current []byte, mutation studioMutation, beforeSwap func(), historyKind studioHistoryWriteKind, targetID uint64, hook commitHook) commitOutcome {
	fail := func(status int, body map[string]any) commitOutcome {
		return commitOutcome{Status: status, Response: body}
	}
	updated := mutation.Source
	// Library routes may carry identical pins. Only actual auxiliary changes
	// turn an unchanged entry source into a commit.
	files := make([]studioAuxiliaryFile, 0, len(mutation.Files))
	for _, file := range mutation.Files {
		if !bytes.Equal(file.Before, file.After) || (file.Before == nil) != (file.After == nil) {
			files = append(files, file)
		}
	}
	mutation.Files = files
	overrides := map[string][]byte{}
	for _, file := range mutation.Files {
		overrides[file.Path] = file.After
	}
	p, state := hook.compiled, hook.state
	if p == nil {
		var err error
		state = newStudioState(s.path, updated, overrides)
		state.ReuseNotation(hook.state.Notation())
		if p, err = studioCompile(state); err != nil {
			return fail(http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		}
	}
	// Undo/Redo/revert may restore a renamed track without an
	// intent envelope. Compare the actual compiled transition, including
	// auxiliary files, before allowing it while a live stream exists.
	if (historyKind == studioHistoryWriteUndo || historyKind == studioHistoryWriteRedo || historyKind == studioHistoryWriteRevert) && (s.trackIdentityBusy() || edit.ProtectTrackIdentities) {
		// s.mu is held; transport commands take the locks in the same order.
		// Snapshot the playing tracks under transport.mu because poll replaces livePlan.
		var playing *project.Project
		s.transport.mu.Lock()
		if s.transport.stream != nil && s.transport.livePlan != nil && s.transport.livePlan.project != nil {
			playing = &project.Project{Tracks: append([]project.Track(nil), s.transport.livePlan.project.Tracks...)}
		}
		s.transport.mu.Unlock()
		var before *project.Project
		if playing == nil || edit.ProtectTrackIdentities {
			var err error
			before, err = studioCompile(newStudioState(s.path, current, nil))
			if err != nil {
				before = playing
				if before == nil {
					before = s.lastGoodProject
				}
			}
		}
		if edit.ProtectTrackIdentities {
			removed, _ := historyTrackChanges(before, p)
			if removed {
				return fail(http.StatusUnprocessableEntity, map[string]any{"error": "Commit or discard unsaved performances before removing or renaming tracks through history.", "code": "retained_take_track_required"})
			}
		}
		if playing != nil {
			before = playing
		}
		removed, added := historyTrackChanges(before, p)
		if removed && added {
			return fail(http.StatusUnprocessableEntity, map[string]any{"error": "Stop playback and finish recording before changing track names through history.", "code": "track_identity_busy"})
		}
	}
	latest, err := os.ReadFile(s.path)
	if err != nil {
		return fail(http.StatusInternalServerError, map[string]any{"error": err.Error()})
	}
	if studioRevision(latest) != edit.Revision {
		return fail(http.StatusConflict, map[string]any{"error": "score changed during validation; reload before saving"})
	}
	// Capture the candidate, never a later disk read. A source-only outside
	// save after publication must not be mistaken for our acknowledgment.
	absolute, err := filepath.Abs(s.path)
	if err != nil {
		return fail(http.StatusInternalServerError, map[string]any{"error": err.Error()})
	}
	overrides[absolute] = updated
	writeSources, err := project.ReadScoreRevisionWithOverrides(s.path, overrides)
	if err != nil {
		return fail(http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
	}
	if err := checkStudioSourceRevision(s.path, edit.SourceRevision); err != nil {
		return fail(http.StatusConflict, map[string]any{"error": err.Error()})
	}
	if bytes.Equal(current, updated) && len(mutation.Files) == 0 {
		if s.transport != nil {
			func() {
				s.transport.pollMu.Lock()
				defer s.transport.pollMu.Unlock()
				s.transport.activateLocked(state)
			}()
		}
		s.lastGoodSource, s.lastGoodProject = bytes.Clone(current), p
		s.keep(state)
		response := map[string]any{"revision": studioRevision(current), "valid": true, "source": string(current), "unchanged": true}
		for key, value := range mutation.Response {
			response[key] = value
		}
		response["source"], response["revision"] = string(current), studioRevision(current)
		response["playingRevision"] = studioRevision(s.lastGoodSource)
		return commitOutcome{Status: http.StatusOK, Response: response, SourceRevision: writeSources}
	}
	// A pending CLI publication (editlog transaction) serializes with
	// Studio under the same per-project publication lock the CLI/MCP take:
	// hold it from the reconcile through the publish, auxiliary writes and
	// edit-log append below, so a live publication is never mistaken for
	// an interrupted one. When reconciliation completed or discarded an
	// orphaned record, reload rather than publish over the state it
	// settled. An ambiguous record refuses and changes nothing.
	if hook.admission == nil {
		if !s.pubLockHeld {
			pubLock, lockErr := editlog.AcquirePublicationLock(s.path)
			if lockErr != nil {
				if errors.Is(lockErr, editlog.ErrPublicationBusy) {
					return fail(http.StatusConflict, map[string]any{"error": lockErr.Error(), "code": "publication_busy"})
				}
				// A lock failure that is not busy: 500 with the shared `write`
				// code, so Studio and the CLI branch on one code set.
				return fail(http.StatusInternalServerError, map[string]any{"error": lockErr.Error(), "code": "write"})
			}
			defer pubLock.Close()
		}
		if rec, err := editlog.ReconcilePendingOutcome(s.path); err != nil {
			// An unrecoverable pending record (CIC-24a4 Finding 5): one code
			// set for Studio and the CLI -- `write`, as the CLI reports it --
			// plus what the failed reconcile did (written/files_changed) and
			// whether a pending record still exists (recovery_pending, with
			// its operation_id), exactly as the CLI's noteRecoveryFailure
			// fills them in. I/O failures after a roll-forward are `write`,
			// never a separate ambiguous-only code.
			body := map[string]any{"error": "pending publication could not be recovered: " + err.Error(), "code": "write", "written": rec.FilesChanged}
			operationID := rec.OperationID
			var amb *editlog.AmbiguousRecoveryError
			if errors.As(err, &amb) && amb.OperationID != "" {
				operationID = amb.OperationID
			}
			if tx, found, lerr := editlog.LoadPendingTransaction(s.path); lerr == nil && found {
				operationID = tx.ID
				body["recovery_pending"] = true
			}
			if operationID != "" {
				body["operation_id"] = operationID
			}
			if rec.FilesChanged {
				body["files_changed"] = true
			}
			return fail(http.StatusConflict, body)
		} else if rec.Outcome != "" {
			return fail(http.StatusConflict, map[string]any{
				"error": "a pending publication was " + rec.Outcome + "; reload before saving",
				"code":  "recovered",
				"recovered": map[string]any{
					"operation_id":  rec.OperationID,
					"outcome":       rec.Outcome,
					"files_changed": rec.FilesChanged,
				},
			})
		}

	}
	if mutation.HistoryDetail != "" {
		edit.Label = mutation.HistoryDetail
	}
	if hook.historyError {
		// An auxiliary file may have been edited since the history entry was
		// recorded. Refuse before staging a durable transaction: that file
		// cannot be restored to the transaction's expected before revision.
		for _, file := range mutation.Files {
			currentFile, readErr := os.ReadFile(file.Path)
			if os.IsNotExist(readErr) && file.Before == nil {
				currentFile, readErr = nil, nil
			}
			if readErr == nil && (!bytes.Equal(currentFile, file.Before) || (currentFile == nil) != (file.Before == nil)) {
				readErr = fmt.Errorf("%s changed during source edit", filepath.Base(file.Path))
			}
			if readErr != nil {
				return fail(http.StatusConflict, map[string]any{"error": fmt.Sprintf("history file write failed: %s: %v; rollback: <nil>", jsonPath(file.Path), readErr)})
			}
		}
	}
	var tx editlog.PendingTransaction
	// Keep the watcher outside the entire exchange, auxiliary write/rollback
	// and activation. All mutation routes use this shared commit tail.
	if s.transport != nil {
		s.transport.pollMu.Lock()
		defer s.transport.pollMu.Unlock()
	}
	info, err := os.Stat(s.path)
	committed, preserved := false, ""
	if err == nil {
		var veto func() error
		if mutation.RenderChecked || edit.SourceRevision != "" {
			// The approval can expire while the replacement is being staged, so
			// the publication step rechecks it immediately before the exchange.
			veto = func() error {
				if err := checkStudioSourceRevision(s.path, edit.SourceRevision); err != nil {
					return err
				}
				return s.verifyRenderIdentity(mutation.RenderChecked, mutation.RenderIdentity, mutation.RenderRecheck)
			}
		}
		swap := beforeSwap
		if s.afterStage != nil {
			// Test seam: runs once the candidate is staged and before it replaces
			// the score, so a test can place an external write exactly there.
			swap = func() {
				if beforeSwap != nil {
					beforeSwap()
				}
				s.afterStage()
			}
		}
		if hook.admission != nil {
			// Stage the durable request after the last veto, immediately before
			// exchange. A retry can recover even if Studio exits during the swap.
			check := veto
			veto = func() error {
				if check != nil {
					if e := check(); e != nil {
						return e
					}
				}
				var e error
				tx, e = s.beginStudioTransaction(hook, edit, current, mutation, historyKind, writeSources)
				return e
			}
		}
		committed, preserved, err = studioPublish(s.path, updated, info.Mode().Perm(), edit.Revision, swap, hook.checkpoint, veto)
	}
	if tx.ID != "" && (!committed || err != nil) {
		if discardErr := editlog.DiscardRequestTransaction(s.path, tx); discardErr != nil {
			return fail(500, map[string]any{"code": "write", "error": discardErr.Error()})
		}
	}
	if err != nil {
		if errors.Is(err, edits.ErrProjectChanged) {
			response := map[string]any{"error": err.Error(), "revision": studioRevision(current), "source": string(current)}
			if preserved != "" {
				response["preserved"] = preserved
			}
			return fail(http.StatusConflict, response)
		}
		if errors.Is(err, errStudioSwapUnavailable) {
			return fail(http.StatusConflict, map[string]any{"error": err.Error()})
		}
		if preserved != "" {
			return fail(http.StatusConflict, map[string]any{"error": err.Error(), "preserved": preserved})
		}
		return fail(http.StatusInternalServerError, map[string]any{"error": err.Error()})
	}
	if !committed {
		return fail(http.StatusConflict, map[string]any{"error": "score changed during commit; reload before saving"})
	}
	if err := studioWriteAuxiliaryFiles(mutation.Files, func() {
		if hook.checkpoint != nil {
			hook.checkpoint(takejournal.AuxiliaryFileSwapped)
		}
	}); err != nil {
		rolledBack, _, rollbackErr := studioWriteIfRevision(s.path, current, info.Mode().Perm(), studioRevision(updated), nil)
		if !rolledBack && rollbackErr == nil {
			rollbackErr = fmt.Errorf("score changed during rollback; reload before saving")
		}
		message := "source auxiliary write failed: " + err.Error()
		if rollbackErr != nil {
			message += "; source rollback failed: " + rollbackErr.Error()
		}
		if tx.ID != "" {
			if discardErr := editlog.DiscardRequestTransaction(s.path, tx); discardErr != nil {
				if hook.historyError {
					// An outside write after staging can prevent a safe discard.
					// Keep the pending record and report both failures.
					return fail(http.StatusConflict, map[string]any{
						"code": "write", "recovery_pending": true, "operation_id": tx.ID,
						"error": fmt.Sprintf("history file write failed: %v; rollback: %v; pending publication retained: %v", err, rollbackErr, discardErr),
					})
				}
				return fail(500, map[string]any{"code": "write", "error": discardErr.Error()})
			}
		}
		if hook.historyError {
			message = fmt.Sprintf("history file write failed: %v; rollback: %v", err, rollbackErr)
		}
		return fail(http.StatusConflict, map[string]any{"error": message})
	}
	if len(mutation.Files) > 0 && hook.checkpoint != nil {
		hook.checkpoint(takejournal.AuxiliarySwapped)
	}
	s.lastGoodSource, s.lastGoodProject = bytes.Clone(updated), p
	s.keep(state)
	if s.transport != nil {
		if fingerprint, ok := s.transport.activateLocked(state); ok {
			// The write has landed and pollMu is held, so poll cannot see this
			// content before the handoff is armed. A patch already made the
			// content current, so no offer will follow it.
			if edit.recordedTake && s.history != nil && !s.transport.isPlayingFingerprint(fingerprint) {
				s.history.expectRecordedTake(studioFingerprintKey(fingerprint))
			}
		}
	}
	if tx.ID != "" {
		if err := editlog.CompleteTransaction(s.path, tx); err != nil {
			return fail(500, map[string]any{"code": "write", "error": err.Error()})
		}
		hook.admission.studioTx = &tx
		s.live.editWritten()
	}
	if s.history != nil {
		entry := s.history.recordSourceWrite(current, updated, studioEditLabel(edit), historyKind, targetID)
		s.history.attachFiles(entry.ID, mutation.Files)
	}

	response := map[string]any{"revision": studioRevision(updated), "valid": true, "source": string(updated), "preserved": preserved}
	for key, value := range mutation.Response {
		response[key] = value
	}
	response["source"], response["revision"] = string(updated), studioRevision(updated)
	response["playingRevision"] = studioRevision(s.lastGoodSource)
	if tx.ID == "" {
		if err := s.recordEditlogHistory(edit, current, updated, mutation.Files, historyKind); err != nil {
			response["editLogError"] = err.Error()
		}
		if err := s.appendEditLog(edit, hook.envelope, current, updated); err != nil {
			response["editLogError"] = err.Error()
		}
	}
	s.invalidateCompileCache()
	return commitOutcome{Status: http.StatusOK, Response: response, Written: true, SourceRevision: writeSources}
}

// recordEditlogHistory keeps the durable edit-log history (the CLI's
// undo cursor) in step with a Studio commit made under the publication
// lock: a new or revert write appends an entry (truncating any redo
// branch), an undo or redo moves the cursor when the entry it restored
// matches. Failures are reported by the caller, never fatal: the score
// is already committed.
func (s *studio) recordEditlogHistory(edit studioEdit, current, updated []byte, files []studioAuxiliaryFile, kind studioHistoryWriteKind) error {
	switch kind {
	case studioHistoryWriteUndo:
		entry, _, _, err := editlog.PeekUndoFiles(s.path, current)
		if err != nil {
			return nil
		}
		if entry.After == studioRevision(current) && entry.Before == studioRevision(updated) {
			return editlog.CommitUndo(s.path)
		}
		return nil
	case studioHistoryWriteRedo:
		entry, _, _, err := editlog.PeekRedoFiles(s.path, current)
		if err != nil {
			return nil
		}
		if entry.Before == studioRevision(current) && entry.After == studioRevision(updated) {
			return editlog.CommitRedo(s.path)
		}
		return nil
	default:
		changed := make([]editlog.ChangedFile, 0, len(files))
		for _, f := range files {
			changed = append(changed, editlog.ChangedFile{Path: f.Path, Before: f.Before, After: f.After})
		}
		author := edit.Author
		if author == "" {
			author = "local"
		}
		session := edit.Session
		if session == "" {
			session = s.sessionID
		}
		return editlog.RecordApplyFiles(s.path, current, updated, changed, studioEditLabel(edit), author, session, time.Now().UTC())
	}
}

func (s *studio) logEnvelope(edit studioEdit, envelope *edits.Envelope) edits.Envelope {
	env := edits.Envelope{Version: edits.EnvelopeVersion, Author: edit.Author, Session: edit.Session}
	if envelope != nil {
		env = *envelope
	}
	if env.Author == "" {
		env.Author = "local"
	}
	if env.Session == "" {
		env.Session = s.sessionID
	}

	return env
}

func (s *studio) beginStudioTransaction(hook commitHook, edit studioEdit, current []byte, mutation studioMutation, kind studioHistoryWriteKind, sources string) (editlog.PendingTransaction, error) {
	adm := hook.admission
	pre := adm.pre
	after, err := editlog.IncrementGeneration(pre.Generation)
	if err != nil {
		return editlog.PendingTransaction{}, err
	}
	beforeRev, afterRev := studioRevision(current), studioRevision(mutation.Source)
	doc := map[string]any{}
	for k, v := range mutation.Response {
		doc[k] = v
	}
	doc["request_id"], doc["request_hash"] = pre.RequestID, adm.hash
	doc["outcome"], doc["written"] = editlog.RequestOutcomeCommitted, true
	doc["generation"], doc["generation_after"] = pre.Generation, after
	doc["revision_before"], doc["revision_after"] = beforeRev, afterRev
	doc["revision"], doc["source_revision_after"] = afterRev, sources
	doc["valid"], doc["source"] = true, string(mutation.Source)
	receipt, err := json.Marshal(doc)
	if err != nil {
		return editlog.PendingTransaction{}, err
	}
	req := editlog.TransactionRequest{RequestID: pre.RequestID, RequestHash: adm.hash, GenerationBefore: pre.Generation, GenerationAfter: after, Outcome: editlog.RequestOutcomeCommitted, Receipt: receipt}
	env := s.logEnvelope(edit, hook.envelope)
	at := time.Now().UTC()
	label := studioEditLabel(edit)
	record, err := editlog.Commit(env, beforeRev, afterRev, label, at)
	if err != nil {
		return editlog.PendingTransaction{}, err
	}
	if kind == studioHistoryWriteUndo || kind == studioHistoryWriteRedo {
		cursor := editlog.TxUndo
		if kind == studioHistoryWriteRedo {
			cursor = editlog.TxRedo
		}
		tx, err := editlog.BeginCursorTransactionWithRequest(s.path, cursor, record, req)
		if err == nil {
			if tx.ScoreBefore != beforeRev || tx.ScoreAfter != afterRev {
				if e := editlog.DiscardRequestTransaction(s.path, tx); e != nil {
					return editlog.PendingTransaction{}, e
				}
				return editlog.PendingTransaction{}, edits.ErrProjectChanged
			}
			return tx, nil
		}
		// An external edit observed by Studio has no durable cursor entry.
		if !errors.Is(err, editlog.ErrNothingToUndo) && !errors.Is(err, editlog.ErrNothingToRedo) {
			return editlog.PendingTransaction{}, err
		}
	}
	files := make([]editlog.ChangedFile, 0, len(mutation.Files))
	for _, f := range mutation.Files {
		files = append(files, editlog.ChangedFile{Path: f.Path, Before: f.Before, After: f.After})
	}
	return editlog.BeginApplyTransactionWithRequest(s.path, current, mutation.Source, files, label, env.Author, env.Session, at, record, req)
}

// appendEditLog records one committed edit in .cicada/edits.jsonl. envelope is
// nil for writers that are not intents yet; they log an empty intent list.
func (s *studio) appendEditLog(edit studioEdit, envelope *edits.Envelope, current, updated []byte) error {
	env := s.logEnvelope(edit, envelope)
	record, err := editlog.Commit(env, studioRevision(current), studioRevision(updated), studioEditLabel(edit), time.Now().UTC())
	if err == nil {
		err = editlog.AppendCommit(editlog.Path(s.path), record)
	}
	if err == nil {
		s.live.editWritten()
	}
	return err
}

//go:embed studio-workspace.js
var studioWorkspaceScript []byte

func (s *studio) workspaceScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(studioWorkspaceScript)
}

func cloneStudioFiles(files []studioAuxiliaryFile) []studioAuxiliaryFile {
	result := make([]studioAuxiliaryFile, len(files))
	for i, file := range files {
		file.Before = bytes.Clone(file.Before)
		file.After = bytes.Clone(file.After)
		result[i] = file
	}
	return result
}
func (h *studioHistory) attachFiles(id uint64, files []studioAuxiliaryFile) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.edits {
		if h.edits[i].ID == id {
			h.edits[i].files = cloneStudioFiles(files)
			return
		}
	}
}

// studioProjectHasSeveralFiles reports whether the score's project has more
// than one source file of its own (libraries apart).
func studioProjectHasSeveralFiles(path string) bool {
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		return false
	}
	own := 0
	for _, file := range sources.Files {
		if file.Library == "" {
			own++
		}
	}
	return own > 1
}
