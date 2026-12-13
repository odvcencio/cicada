package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func TestAutomationCurveModesToolsAndSpliceFormHTML(t *testing.T) {
	source := "cicada 2\ntempo 120\ntrack bass acid {}\npattern riff { c3 . c4 . }\narrange {\n  place verse bass riff { at = @1.1.1 length = 2bars }\n}\nautomate bass.cutoff {\n  @1.1.1 400Hz\n  @2.1.1 800Hz\n}\n"
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil || len(ds) > 0 {
		t.Fatalf("test score: %+v", ds)
	}
	ctx := &server.Context{Request: httptest.NewRequest("GET", "http://localhost/studio", nil)}
	html := gosx.RenderHTML((&studioApp{}).continuousAutomation(ctx, workspace{Project: p, Revision: "r", SourceRevision: "s", Generation: "0"}, "csrf"))
	if strings.Contains(strings.ToLower(html), "<"+"script") {
		t.Fatalf("automation curve HTML contains a script tag:\n%s", html)
	}
	for _, want := range []string{
		// Preserved selectors.
		`name="path"`, `name="replace"`,
		`data-automation-record-command="start"`, `data-automation-record-command="keep"`,
		`data-automation-record-command="discard"`, `data-automation-record-command="archive-recovery"`,
		`data-automation-record-value`, `data-automation-record-status`,
		`data-automation-curve`, `data-automation-curve-props`, `data-automation-new`,
		`value="automation-point-remove"`,
		// Recording mode selector, write selected by default.
		`name="mode"`, `data-automation-record-mode`, `aria-label="Automation recording mode"`,
		`value="write" selected`, `>Write<`, `value="touch"`, `>Touch<`,
		`value="latch"`, `>Latch<`, `value="trim"`, `>Trim<`,
		// Gesture toolbar.
		`automation-curve-tools`, `role="toolbar"`, `aria-label="Curve editing tools"`,
		`data-automation-tool="select"`, `aria-pressed="true"`, `>Select<`,
		`data-automation-tool="draw"`, `aria-pressed="false"`, `>Draw<`,
		`data-automation-tool="ramp"`, `>Ramp<`,
		// Hidden atomic splice form.
		`automation-splice-form`, `action="/__actions/automation"`,
		`value="automation-splice"`, `name="startAt"`, `name="endAt"`,
		`name="replace" value="false"`, `name="points" value="[]"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("automation curve HTML missing %q:\n%s", want, html)
		}
	}
	// The mode selector must sit before the replace checkbox in the recording form.
	modeAt := strings.Index(html, `data-automation-record-mode`)
	replaceAt := strings.Index(html, `name="replace"`)
	if modeAt < 0 || replaceAt < 0 || modeAt > replaceAt {
		t.Fatalf("recording mode is not before replace: mode=%d replace=%d", modeAt, replaceAt)
	}
	// The splice form must not offer its own remove button.
	if strings.Count(html, `value="automation-point-remove"`) != 1 {
		t.Fatalf("expected exactly one automation-point-remove control:\n%s", html)
	}
}

func TestAutomationRecordForwardsModeAndTouchCommands(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=code"))
	form := url.Values{"csrf_token": {csrf}, "revision": {"current"}, "source_revision": {"current-sources"}, "command": {"touch-start"}, "path": {"bass.cutoff"}, "number": {"0.5"}, "mode": {"touch"}, "compress": {"true"}}
	response := post(t, client, address+"/__actions/automation-record", form, false, address)
	if response.StatusCode != http.StatusSeeOther || len(*edits) != 1 {
		t.Fatalf("touch-start: status=%d edits=%+v", response.StatusCode, *edits)
	}
	value, ok := (*edits)[0]["value"].(map[string]any)
	if !ok || (*edits)[0]["action"] != "touch-start" || value["mode"] != "touch" || value["compress"] != true || value["number"] != 0.5 {
		t.Fatalf("touch-start payload: %+v", (*edits)[0])
	}

	form.Set("command", "touch-end")
	form.Set("mode", "latch")
	form.Set("compress", "off")
	response = post(t, client, address+"/__actions/automation-record", form, false, address)
	if response.StatusCode != http.StatusSeeOther || len(*edits) != 2 {
		t.Fatalf("touch-end: status=%d edits=%+v", response.StatusCode, *edits)
	}
	value, ok = (*edits)[1]["value"].(map[string]any)
	if !ok || (*edits)[1]["action"] != "touch-end" || value["mode"] != "latch" || value["compress"] != false {
		t.Fatalf("touch-end payload: %+v", (*edits)[1])
	}
}

func TestAutomationSpliceActionForwardsAtomicPoints(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=code"))
	form := url.Values{
		"csrf_token": {csrf}, "revision": {"current"}, "source_revision": {"current-sources"},
		"action": {"automation-splice"}, "path": {"bass.cutoff"},
		"startAt": {"@1.1.1"}, "endAt": {"@2.1.1"}, "replace": {"true"},
		"points": {`[{"at":"@1.1.1","value":"400Hz","shape":"linear","curve":0},{"at":"@2.1.1","value":"800Hz","shape":"smooth","curve":0.5}]`},
	}
	response := post(t, client, address+"/__actions/automation", form, false, address)
	if response.StatusCode != http.StatusSeeOther || len(*edits) != 1 {
		t.Fatalf("splice: status=%d edits=%+v", response.StatusCode, *edits)
	}
	edit := (*edits)[0]
	value, ok := edit["value"].(map[string]any)
	if !ok || edit["action"] != "automation-splice" || edit["path"] != "bass.cutoff" || edit["revision"] != "current" || edit["source_revision"] != "current-sources" {
		t.Fatalf("splice payload: %+v", edit)
	}
	if value["startAt"] != "@1.1.1" || value["endAt"] != "@2.1.1" || value["replace"] != true {
		t.Fatalf("splice value: %+v", value)
	}
	pts, ok := value["points"].([]any)
	if !ok || len(pts) != 2 {
		t.Fatalf("splice points: %+v", value["points"])
	}
	first, ok := pts[0].(map[string]any)
	if !ok || first["at"] != "@1.1.1" || first["value"] != "400Hz" || first["shape"] != "linear" {
		t.Fatalf("splice first point: %+v", pts[0])
	}

	// Malformed points are refused before anything reaches the backend.
	form.Set("points", "not-json")
	response = post(t, client, address+"/__actions/automation", form, true, address)
	if response.StatusCode != http.StatusUnprocessableEntity || len(*edits) != 1 {
		t.Fatalf("malformed splice accepted: status=%d edits=%+v", response.StatusCode, *edits)
	}
	form.Set("points", "[]")
	response = post(t, client, address+"/__actions/automation", form, true, address)
	if response.StatusCode != http.StatusUnprocessableEntity || len(*edits) != 1 {
		t.Fatalf("empty splice accepted: status=%d edits=%+v", response.StatusCode, *edits)
	}
}
