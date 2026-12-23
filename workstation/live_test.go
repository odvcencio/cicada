package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx"
)

func TestLiveMacroListsEveryDestinationUnderOneSlider(t *testing.T) {
	value := func(n float64, unit string) project.Value { return project.Value{Number: &n, Unit: unit} }
	live := &project.Live{Macros: []project.LiveMacro{{
		Name: "bloom", Default: .35, SmoothMS: 240,
		Mapping:            &project.LiveMacroMapping{Target: "bass.cutoff", Min: value(160, "hz"), Max: value(3200, "hz"), Curve: "exp"},
		AdditionalMappings: []project.LiveMacroMapping{{Target: "bass.level", Min: value(-6, "db"), Max: value(-12, "db")}},
	}}}
	html := gosx.RenderHTML(liveMacroControls(live))
	for _, want := range []string{`data-live-macro="bloom"`, `value="0.35"`, "240 ms", "bass.cutoff", "160Hz → 3200Hz · exp", "bass.level", "-6dB → -12dB"} {
		if strings.Count(html, want) != 1 {
			t.Errorf("expected %q once in %s", want, html)
		}
	}
}

func TestLiveSharedMessagesRetainFullInputIdentityAndRejectInvalidControls(t *testing.T) {
	group := "18446744073709551615"
	for _, values := range []map[string]string{
		{"type": "note-group", "track": "keys", "noteId": "7", "groupId": group},
		{"type": "group-expression", "track": "keys", "groupId": group, "pitchCents": "-123.125", "pressure": "0.12345679", "timbre": "0.9876543"},
	} {
		got, err := liveMessage(values)
		if err != nil || got["groupId"] != group {
			t.Fatal("shared input identity lost precision", got, err)
		}
	}
	for _, values := range []map[string]string{
		{"type": "note-group", "track": "keys", "noteId": "7", "groupId": "0"},
		{"type": "note-group", "track": "keys", "noteId": "0", "groupId": "1"},
		{"type": "group-expression", "track": "keys", "groupId": "1", "pitchCents": "NaN", "pressure": "0.2", "timbre": "0.5"},
		{"type": "group-expression", "track": "keys", "groupId": "1", "pitchCents": "0", "pressure": "1.1", "timbre": "0.5"},
	} {
		if _, err := liveMessage(values); err == nil {
			t.Fatal("invalid shared input accepted", values)
		}
	}
}

func TestJSONLiveActionsKeepNotesPrivateAndCheckRevision(t *testing.T) {
	var revision atomic.Value
	revision.Store("initial")
	commands := make(chan map[string]any, 8)
	var checks atomic.Int32
	var refuseCheck atomic.Bool
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Source: "title \"Live\"", SourceRevision: "current-sources", Generation: "0", Revision: revision.Load().(string), Valid: true, Project: &project.Project{Title: "Live"}})
		case "/api/transport":
			if r.Method == http.MethodPost {
				var data map[string]any
				_ = json.NewDecoder(r.Body).Decode(&data)
				commands <- data
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"playing":true,"bar":1,"step":1}`))
		case "/api/params":
			_, _ = w.Write([]byte(`{"registry":[],"addresses":[]}`))
		case "/api/intents":
			var check struct {
				Version  int    `json:"version"`
				Revision string `json:"revision"`
				DryRun   bool   `json:"dryrun"`
				Intents  []struct {
					Kind       string              `json:"kind"`
					Recordings []control.Recording `json:"recordings"`
				} `json:"intents"`
			}
			if err := json.NewDecoder(r.Body).Decode(&check); err != nil || check.Version != 1 || !check.DryRun || len(check.Intents) != 1 || check.Intents[0].Kind != "recordtake" || len(check.Intents[0].Recordings) != 1 || check.Revision == "" {
				t.Errorf("invalid pattern check: %+v, %v", check, err)
				w.WriteHeader(400)
				return
			}
			checks.Add(1)
			if refuseCheck.Load() {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"error":"Pattern check temporarily unavailable."}`))
				return
			}
			_, _ = w.Write([]byte(`{"valid":true,"dryrun":true}`))
		case "/api/record", "/api/live":
			var data map[string]any
			_ = json.NewDecoder(r.Body).Decode(&data)
			commands <- data
			if r.URL.Path == "/api/record" && data["revision"] != revision.Load() {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"score changed"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "outcome": "committed", "request_id": data["request_id"]})
		default:
			w.WriteHeader(404)
		}
	}))
	defer audio.Close()
	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	csrf := tokenFromPage(t, getPage(t, client, app.URL+"/?panel=live"))
	jsonPost := func(path string, data map[string]string, token string) *http.Response {
		t.Helper()
		body, _ := json.Marshal(data)
		req, _ := http.NewRequest("POST", app.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Origin", app.URL)
		req.Header.Set("X-CSRF-Token", token)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		return response
	}
	input := map[string]string{"type": "note", "lease": "mounted-lease-123", "sequence": "1", "track": "bass", "note": "60", "velocity": "100", "on": "true"}
	if r := jsonPost("/__actions/launch", map[string]string{"revision": "initial", "quantize": "6", "command": `{"action":"slot","track":"bass","pattern":"pulse"}`}, csrf); r.StatusCode != 200 {
		t.Fatalf("launch: %d", r.StatusCode)
	}
	launch := <-commands
	if launch["action"] != "slot" || launch["track"] != "bass" || launch["pattern"] != "pulse" || launch["quantize"] != float64(6) {
		t.Fatalf("launch lost submitter or timing: %#v", launch)
	}
	if r := jsonPost("/__actions/launch", map[string]string{"revision": "initial", "quantize": "-1", "command": `{"action":"launch","scene":"main"}`}, csrf); r.StatusCode != 200 {
		t.Fatalf("score timing launch: %d", r.StatusCode)
	}
	if launch := <-commands; launch["action"] != "launch" || launch["scene"] != "main" || launch["quantize"] != nil {
		t.Fatalf("score default did not omit explicit timing: %#v", launch)
	}
	if r := jsonPost("/__actions/live", input, ""); r.StatusCode != 403 {
		t.Fatalf("missing CSRF: %d", r.StatusCode)
	}
	if r := jsonPost("/__actions/live", input, csrf); r.StatusCode != 200 {
		t.Fatalf("live JSON: %d", r.StatusCode)
	}
	command := <-commands
	messages := command["messages"].([]any)
	note := messages[0].(map[string]any)
	if note["note"] != float64(60) || note["on"] != true || command["owner"] == input["lease"] {
		t.Fatalf("untyped or unscoped live request: %#v", command)
	}
	// New responses mask CSRF tokens independently. A held note and its
	// release must retain the same service owner across requests and renders.
	owner := command["owner"]
	batch, _ := json.Marshal([]map[string]string{
		{"type": "note", "track": "bass", "note": "60", "velocity": "100", "on": "true", "noteId": "7"},
		{"type": "note-expression", "track": "bass", "noteId": "7", "pitchCents": "25.125", "pressure": "0.8", "timbre": "0.5"},
		{"type": "note", "track": "bass", "note": "60", "velocity": "0", "on": "false", "noteId": "7"},
	})
	if r := jsonPost("/__actions/live", map[string]string{"type": "input-batch", "lease": input["lease"], "sequence": "1", "messages": string(batch)}, csrf); r.StatusCode != 200 {
		t.Fatal("live batch", r.StatusCode)
	}
	batched := <-commands
	values := batched["messages"].([]any)
	if batched["owner"] != owner || len(values) != 3 || values[1].(map[string]any)["pitchCents"] != 25.125 || values[0].(map[string]any)["noteId"] != float64(7) {
		t.Fatal("batch lost ordering, identity or controller precision", batched)
	}
	invalid := strings.Replace(string(batch), "25.125", "NaN", 1)
	if r := jsonPost("/__actions/live", map[string]string{"type": "input-batch", "lease": input["lease"], "sequence": "1", "messages": invalid}, csrf); r.StatusCode == 200 || len(commands) != 0 {
		t.Fatal("invalid batch was partly sent to audio")
	}
	if r := jsonPost("/__actions/live", map[string]string{"type": "heartbeat", "lease": input["lease"], "sequence": "2"}, csrf); r.StatusCode != 200 {
		t.Fatalf("heartbeat: %d", r.StatusCode)
	}
	if ping := <-commands; ping["owner"] != owner || ping["ping"] != true || ping["messages"] != nil {
		t.Fatalf("heartbeat changed ownership or sent a note: %#v", ping)
	}
	freshCSRF := tokenFromPage(t, getPage(t, client, app.URL+"/?panel=live"))
	if freshCSRF == csrf {
		t.Fatal("CSRF token was not masked per response")
	}
	input["sequence"], input["on"] = "3", "false"
	if r := jsonPost("/__actions/live", input, freshCSRF); r.StatusCode != 200 {
		t.Fatalf("note off: %d", r.StatusCode)
	}
	if off := <-commands; off["owner"] != owner {
		t.Fatal("note off changed the live mount owner")
	}
	input["sequence"], input["type"] = "4", "release"
	if r := jsonPost("/__actions/live", input, freshCSRF); r.StatusCode != 200 {
		t.Fatalf("release: %d", r.StatusCode)
	}
	if release := <-commands; release["owner"] != owner || release["release"] != true {
		t.Fatal("release did not target the live mount owner")
	}
	origin, _ := url.Parse(app.URL)
	beforePreview := jar.Cookies(origin)
	previewResponse := jsonPost("/__actions/note-preview", map[string]string{"revision": "initial", "generation": "0", "source_revision": "current-sources", "recordings": `[{"track":"bass","pattern":"pulse","notes":[{"tick":0,"endTick":120,"note":60,"velocity":100}]}]`}, csrf)
	if previewResponse.StatusCode != 200 {
		t.Fatalf("preview: %d", previewResponse.StatusCode)
	}
	var receipt struct {
		Data struct {
			TakeID string `json:"takeId"`
		} `json:"data"`
	}
	if err := json.NewDecoder(previewResponse.Body).Decode(&receipt); err != nil || len(receipt.Data.TakeID) != 32 {
		t.Fatal("missing explicit review receipt", err)
	}
	// A streaming/poll response may restore the cookie captured before Finish.
	// The returned receipt must still identify this tab's exact private take.
	staleJar, _ := cookiejar.New(nil)
	staleJar.SetCookies(origin, beforePreview)
	staleClient := &http.Client{Jar: staleJar}
	reviewURL := app.URL + "/?panel=live&notePreview=" + receipt.Data.TakeID
	if page := getPage(t, staleClient, reviewURL); !strings.Contains(page, "Retained note take") || !strings.Contains(page, `name="takeId" value="`+receipt.Data.TakeID+`"`) {
		t.Fatal("review depended on a newer cookie snapshot")
	}
	if len(commands) != 0 {
		t.Fatal("preview wrote notes before commit")
	}
	if checks.Load() != 2 {
		t.Fatal("preview skipped the native pattern check")
	}
	otherJar, _ := cookiejar.New(nil)
	if strings.Contains(getPage(t, &http.Client{Jar: otherJar}, reviewURL), "Retained note take") {
		t.Fatal("take leaked to another session")
	}
	revision.Store("newer")
	form := url.Values{"csrf_token": {csrf}, "revision": {"newer"}, "intent": {"commit"}, "takeId": {receipt.Data.TakeID}, "__gosx_return_to": {"/?panel=live"}}
	r := post(t, client, app.URL+"/__actions/note-commit", form, true, app.URL)
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("stale note commit: %d", r.StatusCode)
	}
	<-commands
	if !strings.Contains(getPage(t, client, app.URL+"/?panel=live"), "Apply notes to current score") {
		t.Fatal("conflicting note take was not retained for review")
	}
	form.Set("intent", "rebase")
	r = post(t, client, app.URL+"/__actions/note-commit", form, false, app.URL)
	r.Body.Close()
	if r.StatusCode != 303 {
		t.Fatalf("reviewed rebase: %d", r.StatusCode)
	}
	if command := <-commands; command["revision"] != "newer" {
		t.Fatal("rebase silently used a different disk revision")
	}
	if strings.Contains(getPage(t, client, app.URL+"/?panel=live"), "Retained note take") {
		t.Fatal("committed note take remained active")
	}
	refuseCheck.Store(true)
	form.Del("takeId") // A new review form replaces the previous receipt.
	if r := jsonPost("/__actions/note-preview", map[string]string{"revision": "newer", "generation": "0", "source_revision": "current-sources", "recordings": `[{"track":"bass","pattern":"pulse","notes":[{"tick":20,"endTick":180,"note":64,"velocity":100}]}]`}, csrf); r.StatusCode != 200 {
		t.Fatalf("failed check discarded take: %d", r.StatusCode)
	}
	failed := getPage(t, client, app.URL+"/?panel=live")
	if !strings.Contains(failed, "temporarily unavailable") || !strings.Contains(failed, "E4") {
		t.Fatal("failed check lost the original performance or its error")
	}
	refuseCheck.Store(false)
	form.Set("intent", "check")
	r = post(t, client, app.URL+"/__actions/note-commit", form, false, app.URL)
	r.Body.Close()
	checked := getPage(t, client, app.URL+"/?panel=live")
	if r.StatusCode != 303 || !strings.Contains(checked, "Pattern check passed") || !strings.Contains(checked, "E4") || checks.Load() != 6 || len(commands) != 0 {
		t.Fatal("rechecking changed the performance or wrote the score")
	}
}
