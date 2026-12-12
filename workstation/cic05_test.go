package main

import (
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
)

func cic05ProjectAfterDeletingA() *project.Project {
	// A (index 0) was deleted while a stroke on B was queued: B now sits at
	// index 0 and C at index 1.
	return &project.Project{
		Patterns: []project.Pattern{{ID: "take", Performance: &project.Performance{
			Notes: []project.PerformedNote{
				{Tick: 960, EndTick: 1920, Note: 64},
				{Tick: 1920, EndTick: 2880, Note: 67},
			},
		}}},
	}
}

const cic05StaleNowSamples = `[{"note_index":1,"tick":0,"value":100,"note_tick":960,"note_end_tick":1920,"note_pitch":64},{"note_index":1,"tick":240,"value":200,"note_tick":960,"note_end_tick":1920,"note_pitch":64}]`
const cic05FreshBSamples = `[{"note_index":0,"tick":0,"value":100,"note_tick":960,"note_end_tick":1920,"note_pitch":64}]`

func TestCIC05ExpressionBatchConflictNamesStaleTarget(t *testing.T) {
	p := cic05ProjectAfterDeletingA()
	if got := expressionBatchConflict(p, "take", cic05StaleNowSamples); !strings.Contains(got, "target conflict for note 1") {
		t.Fatalf("stale stroke not refused by name: %q", got)
	}
	if got := expressionBatchConflict(p, "take", cic05FreshBSamples); got != "" {
		t.Fatalf("fresh stroke refused: %q", got)
	}
	partial := `[{"note_index":0,"tick":0,"value":1,"note_pitch":64}]`
	if got := expressionBatchConflict(p, "take", partial); !strings.Contains(got, "incomplete") {
		t.Fatalf("partial identity not refused: %q", got)
	}
	if got := expressionBatchKey(p.Patterns[0].Performance.Notes, cic05StaleNowSamples); got != "1:1920-2880-67" {
		t.Fatalf("batch key = %q, want the note now at index 1", got)
	}
}

// The action refuses a stroke captured for B before A was deleted, before
// anything reaches the pattern service; a stroke captured against the
// current notes goes through.
func TestCIC05ExpressionBatchActionRefusesStaleStroke(t *testing.T) {
	saved := workspace{Revision: "current", SourceRevision: "current-sources", Valid: true, Project: cic05ProjectAfterDeletingA()}
	address, client, requests := testAppWorkspace(t, &saved)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=code"))
	form := url.Values{
		"csrf_token":      {csrf},
		"revision":        {"current"},
		"source_revision": {"current-sources"},
		"action":          {"performed-gesture-batch"},
		"pattern":         {"take"},
		"lane":            {"bend"},
		"samples":         {cic05StaleNowSamples},
	}
	response := post(t, client, address+"/__actions/pattern", form, true, address)
	if response.StatusCode != 409 || len(*requests) != 0 {
		t.Fatalf("stale stroke: status %d, backend requests %+v, want 409 and none", response.StatusCode, *requests)
	}
	form.Set("samples", cic05FreshBSamples)
	response = post(t, client, address+"/__actions/pattern", form, true, address)
	if response.StatusCode >= 400 || len(*requests) != 1 {
		t.Fatalf("fresh stroke: status %d, backend requests %+v, want success and one request", response.StatusCode, *requests)
	}
}
