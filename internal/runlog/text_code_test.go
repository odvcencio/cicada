package runlog

import (
	"bytes"
	"strings"
	"testing"
)

// The result column names the error code once: a summary that already holds
// the code ("refused: usage") does not get it a second time, and a summary
// that does not hold it still does.
func TestRenderRunsNamesTheErrorCodeOnce(t *testing.T) {
	failed := false
	doc := RunsDoc{Runs: []RunRow{
		{ID: "aaaaaaaaaaaaaaaa", At: "2026-12-09T07:50:23.000Z", Command: "check", Exit: 1,
			Passed: &failed, Summary: "refused: usage", ErrorCode: "usage"},
		{ID: "bbbbbbbbbbbbbbbb", At: "2026-12-09T07:50:24.000Z", Command: "apply", Exit: 1,
			Passed: &failed, Summary: "1 intent refused", ErrorCode: "stale_revision"},
	}}
	var out bytes.Buffer
	RenderRuns(&out, doc, TextOptions{UTC: true})
	text := out.String()
	if strings.Contains(text, "usage usage") {
		t.Fatalf("the error code is printed twice:\n%s", text)
	}
	if !strings.Contains(text, "FAIL refused: usage") {
		t.Fatalf("the summary with its code is missing:\n%s", text)
	}
	if !strings.Contains(text, "1 intent refused stale_revision") {
		t.Fatalf("a summary without the code must still get it:\n%s", text)
	}
}
