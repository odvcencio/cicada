package main

// The /studio shell's update regions: rule R1, which decides what a response
// does to each region, and the patch order. They are free of syscall/js so
// host tests cover them.

// regionUpdate is a region whose content changed: its new body and digest.
type regionUpdate struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
	HTML   string `json:"html"`
}

const (
	regionStale = iota
	regionPatch
	regionAdvance
)

// ruleR1 says what a response does to one region. A region's revision fields
// change only when the server rendered that region at the new revision: new
// HTML arrived (patch), or the server reported its digest unchanged
// (advance). The transport form does not follow the score, so a confirmed
// write advances it unrendered. A held region (the Code lens with unsaved
// text) is never patched or advanced. Anything else keeps its revision and is
// stale: the service refuses a write from it until it is read again.
func ruleR1(id string, held, rendered, unchanged, write bool) int {
	switch {
	case held:
		return regionStale
	case rendered:
		return regionPatch
	case unchanged || write && id == "transport":
		return regionAdvance
	}
	return regionStale
}

// shellPatchOrder is the order in which a response's regions are patched after
// the one the user acted in: the editors first, the Code lens and the hidden
// browser sections and dialogs last.
var shellPatchOrder = []string{
	"dock-clip", "center-arrange", "center-session", "center-mixer", "center-create", "dock-device", "dock-automation", "dock-takes",
	"dock-header", "status", "actions", "transport", "tempo", "project",
	"browser-instruments", "browser-generate", "browser-takes", "browser-sampler",
	"code", "dialog-history", "dialog-audio", "dialog-export",
}

// During a stream of note edits, confirm the clip and the controls needed for
// the next gesture first. Other views remain explicitly stale under rule R1.
// The normal idle read coalesces their refreshes and a submit from a stale
// region still has to refresh before it can write.
var clipPatchOrder = []string{"dock-clip", "actions", "dock-header", "status", "transport", "tempo", "project"}

// Only the most recent known note change and its matching Undo/Redo can use
// the short list. Undoing further back can change arbitrary parts of the song.
type clipHistory struct {
	before, after string
}

func (h clipHistory) matches(target, action, revision string) bool {
	switch target {
	case "/__actions/pattern":
		switch action {
		case "pitch", "toggle", "step", "chord", "performed-gesture", "performed-gesture-batch":
			return true
		}
	case "/__actions/undo":
		return h.after != "" && h.after == revision
	case "/__actions/redo":
		return h.before != "" && h.before == revision
	}
	return false
}

func (h clipHistory) recorded(target, action, before, after string) clipHistory {
	if before == "" || after == "" || before == after || !h.matches(target, action, before) {
		return clipHistory{}
	}
	switch target {
	case "/__actions/pattern":
		return clipHistory{before: before, after: after}
	case "/__actions/undo":
		if after == h.before {
			return h
		}
	case "/__actions/redo":
		if after == h.after {
			return h
		}
	}
	return clipHistory{}
}
