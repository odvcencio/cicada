package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

// Forms that act on an item by its position in a list (a song block, a
// contour point, a played note, a gesture point or a shared lane) also carry
// target_key: a name for the item, rendered from the project the form shows.
// An action refuses a key that no longer names the item at that position, so
// a form rendered before another change cannot act on a different item. The
// /studio shell compares the key too before it sends a held form.

func songBlockKey(song []project.SongEntry, index int) string {
	bar := 1
	for i, entry := range song {
		if i == index {
			return fmt.Sprintf("%s@%d+%d", entry.Scene, bar, entry.Bars)
		}
		bar += int(entry.Bars)
	}
	return ""
}

func placementTargetKey(p project.Placement) string {
	return fmt.Sprintf("%q/%q/%q/%d/%d", p.ID, p.Track, p.Content, p.AtTick, p.LengthTicks)
}

func contourPointKey(points []project.ContourPoint, index int) string {
	if index < 0 || index >= len(points) {
		return ""
	}
	return fmt.Sprintf("%g:%g:%s", points[index].At, points[index].Value, points[index].Shape)
}

func performedNoteKey(notes []project.PerformedNote, index int) string {
	if index < 0 || index >= len(notes) {
		return ""
	}
	return fmt.Sprintf("%d-%d-%d", notes[index].Tick, notes[index].EndTick, notes[index].Note)
}

func expressionKey(points []project.PerformedExpression, index int) string {
	if index < 0 || index >= len(points) {
		return ""
	}
	return strconv.FormatInt(points[index].Tick, 10)
}

func groupKey(groups []project.ControlGroup, index int) string {
	if index < 0 || index >= len(groups) {
		return ""
	}
	return groups[index].Name
}

func groupPointKey(groups []project.ControlGroup, group, index int) string {
	if group < 0 || group >= len(groups) || index < 0 || index >= len(groups[group].Points) {
		return ""
	}
	return groups[group].Name + "/" + strconv.FormatInt(groups[group].Points[index].Tick, 10)
}

// targetKey names the item a submitted form acts on in p, or "" when the form
// targets nothing by position.
func targetKey(p *project.Project, path string, f map[string]string) string {
	if p == nil {
		return ""
	}
	index := func(name string) int {
		i, err := strconv.Atoi(f[name])
		if err != nil {
			return -1
		}
		return i
	}
	switch path {
	case "/api/song":
		return songBlockKey(p.Song, index("index"))
	case "/api/automation":
		for _, source := range p.Modulators {
			if source.ID == f["source"] && f["action"] == "mod-source-edit" {
				return contourPointKey(source.Points, index("index"))
			}
		}
	case "/api/pattern":
		for _, pattern := range p.Patterns {
			if pattern.ID != f["pattern"] || pattern.Performance == nil {
				continue
			}
			played := pattern.Performance
			note := performedNoteKey(played.Notes, index("note_index"))
			switch f["action"] {
			case "performed-gesture-batch":
				return expressionBatchKey(played.Notes, f["samples"])
			case "performed-note":
				return performedNoteKey(played.Notes, index("index"))
			case "performance-binding":
				return note
			case "performed-gesture":
				if n := index("note_index"); n >= 0 && n < len(played.Notes) {
					return note + "/" + expressionKey(played.Notes[n].Expressions, index("index"))
				}
			case "performance-group":
				return groupKey(played.Groups, index("index"))
			case "shared-gesture":
				return groupPointKey(played.Groups, index("group_index"), index("index"))
			}
		}
	}
	return ""
}

// targetField renders a form's target_key; a form that creates its item has
// none.
func targetField(key string) gosx.Node {
	if key == "" {
		return gosx.Fragment()
	}
	return hidden("target_key", key)
}

// expressionBatchKey names every distinct note a drawn stroke captured, in
// first-use order, as "index:tick-end-pitch" joined by ";". A stroke whose
// samples carry no target identity has no key.
func expressionBatchKey(notes []project.PerformedNote, samplesJSON string) string {
	var samples []edit.ExpressionSample
	if json.Unmarshal([]byte(samplesJSON), &samples) != nil {
		return ""
	}
	seen := map[int]bool{}
	var parts []string
	for _, sample := range samples {
		if seen[sample.NoteIndex] {
			continue
		}
		seen[sample.NoteIndex] = true
		parts = append(parts, fmt.Sprintf("%d:%s", sample.NoteIndex, performedNoteKey(notes, sample.NoteIndex)))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ";")
}

// expressionBatchConflict validates a drawn stroke's captured target
// identities against p before anything is applied. It returns "" when every
// captured note still sits at its captured index with its captured onset,
// end and pitch, or a message naming the first conflict. Samples without an
// identity are left to the edit layer's index-only meaning, but a partial
// identity is a conflict: it cannot be checked.
func expressionBatchConflict(p *project.Project, pattern, samplesJSON string) string {
	if p == nil {
		return ""
	}
	var samples []edit.ExpressionSample
	if json.Unmarshal([]byte(samplesJSON), &samples) != nil {
		return ""
	}
	var notes []project.PerformedNote
	for _, candidate := range p.Patterns {
		if candidate.ID == pattern && candidate.Performance != nil {
			notes = candidate.Performance.Notes
			break
		}
	}
	if notes == nil {
		return ""
	}
	for _, sample := range samples {
		if sample.NoteTick == nil && sample.NoteEndTick == nil && sample.NotePitch == nil {
			continue
		}
		if sample.NoteTick == nil || sample.NoteEndTick == nil || sample.NotePitch == nil {
			return fmt.Sprintf("expression target for note %d is incomplete: capture onset, end and pitch together; the stroke was not saved.", sample.NoteIndex)
		}
		if sample.NoteIndex < 0 || sample.NoteIndex >= len(notes) {
			return fmt.Sprintf("expression target conflict for note %d: that note no longer exists; the stroke was not saved.", sample.NoteIndex)
		}
		note := notes[sample.NoteIndex]
		if *sample.NoteTick != note.Tick || *sample.NoteEndTick != note.EndTick || *sample.NotePitch != int(note.Note) {
			return fmt.Sprintf("expression target conflict for note %d: captured onset %d end %d pitch %d, but that index now holds onset %d end %d pitch %d; the stroke was not saved.", sample.NoteIndex, *sample.NoteTick, *sample.NoteEndTick, *sample.NotePitch, note.Tick, note.EndTick, note.Note)
		}
	}
	return ""
}

// checkTarget refuses a form whose target_key no longer names the item at its
// position. It checks against the saved project only at the form's own
// revision: at any other revision the service refuses the write itself, and
// the revision check makes this check and the write see the same project.
// A performed-gesture-batch form is checked the same way sample by sample:
// its captured note identities are validated against the saved project
// before the stroke is sent, so a queued deletion or insertion cannot
// redirect the stroke onto the note that took a target's index.
func (s *studioApp) checkTarget(ctx *action.Context, path string) error {
	key := ctx.FormData["target_key"]
	batch := path == "/api/pattern" && ctx.FormData["action"] == "performed-gesture-batch"
	if key == "" && !batch {
		return nil
	}
	var saved workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &saved); err != nil || saved.Revision != ctx.FormData["revision"] {
		return nil
	}
	if batch {
		if message := expressionBatchConflict(saved.Project, ctx.FormData["pattern"], ctx.FormData["samples"]); message != "" {
			result := action.Error(http.StatusConflict, message)
			result.Result.Values = ctx.FormData
			return result
		}
	}
	if key == "" || targetKey(saved.Project, path, ctx.FormData) == key {
		return nil
	}
	result := action.Error(http.StatusConflict, "This item changed since it was shown. Check it and submit again.")
	result.Result.Values = ctx.FormData
	return result
}
