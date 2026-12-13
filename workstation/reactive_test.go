package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/gosx/action"
)

func reactivePost(t *testing.T, client *http.Client, address, name string, fields map[string]string) (*http.Response, action.Result) {
	t.Helper()
	if fields["revision"] != "" {
		if _, ok := fields["source_revision"]; !ok {
			fields["source_revision"] = "current-sources"
		}
		if _, ok := fields["generation"]; !ok {
			fields["generation"] = "0"
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, address+"/__actions/"+name, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-CSRF-Token", fields["csrf_token"])
	req.Header.Set("X-Cicada-Reactive", "1")
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result action.Result
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return response, result
}

func TestReactiveEditReturnsCanonicalProjectionWithoutRedirect(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=patterns"))
	response, result := reactivePost(t, client, address, "pattern", map[string]string{
		"csrf_token": csrf, "revision": "current", "action": "pitch", "pattern": "p", "step": "4", "pitch": "72", "octave": "3",
		"__cicada_location": "/?panel=patterns&pattern=p&step=1&octave=3",
	})
	if response.StatusCode != 200 || !result.OK || result.Redirect != "" || response.Header.Get("Location") != "" {
		t.Fatalf("reactive edit navigated: %d %+v", response.StatusCode, result)
	}
	var projection workspaceProjection
	if err := json.Unmarshal(result.Data, &projection); err != nil {
		t.Fatal(err)
	}
	// The acknowledgment and canonical workspace agree, so queued edits can
	// safely advance to this confirmed revision.
	if projection.Revision != "current" || projection.WriteRevision != projection.Revision || !projection.Saved || projection.RefreshRequired || projection.Location != patternURL("p", 4, "", "3") || !strings.Contains(projection.HTML, `class="studio"`) || len(*edits) != 1 {
		t.Fatalf("canonical projection: %+v edits=%d", projection, len(*edits))
	}
}

func TestReactivePlacementEditUsesRevisionCheckedArrangementAction(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=session"))
	response, result := reactivePost(t, client, address, "arrange", map[string]string{
		"csrf_token": csrf, "revision": "current", "source_revision": "displayed-sources", "action": "update", "name": "far-in", "at": "@5.3.1", "length": "320ticks",
		"__cicada_location": "/?panel=session&placement=far-in",
	})
	var projection workspaceProjection
	if err := json.Unmarshal(result.Data, &projection); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !result.OK || projection.WriteRevision != "current" || projection.Location != "/?panel=session&placement=far-in" || len(*edits) != 1 {
		t.Fatalf("placement action: %d %+v", response.StatusCode, result)
	}
	settings := (*edits)[0]["placement"].(map[string]any)
	if (*edits)[0]["source_revision"] != "displayed-sources" || settings["at"] != "@5.3.1" || settings["length"] != "320ticks" || (*edits)[0]["name"] != "far-in" {
		t.Fatalf("placement fields: %+v", (*edits)[0])
	}
}

func TestReactivePatternCreationOpensGridFromInstrumentCard(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=instruments"))
	response, result := reactivePost(t, client, address, "pattern", map[string]string{
		"csrf_token": csrf, "revision": "current", "action": "create", "newName": "glow", "track": "bass", "scene": "main", "length": "16",
		"__cicada_location": "/?panel=instruments", "__gosx_return_to": "/?panel=instruments",
	})
	var projection workspaceProjection
	if err := json.Unmarshal(result.Data, &projection); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !result.OK || result.Redirect != "" || projection.Location != "/?panel=patterns&pattern=glow&scene=main&step=1&track=bass" || len(*edits) != 1 {
		t.Fatalf("created pattern did not open its grid: %d %+v location=%q edits=%+v", response.StatusCode, result, projection.Location, *edits)
	}
	if (*edits)[0]["action"] != "create" || (*edits)[0]["newName"] != "glow" || (*edits)[0]["scene"] != "main" {
		t.Fatalf("creation lost the pattern or scene: %+v", (*edits)[0])
	}
}

func TestReactiveChordPlacementSelectsItsStep(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=patterns"))
	response, result := reactivePost(t, client, address, "pattern", map[string]string{
		"csrf_token": csrf, "revision": "current", "action": "chord", "pattern": "harmony", "step": "5", "octave": "3",
		"chord_root": "9", "chord_octave": "3", "chord_shape": "minor", "chord_inversion": "0", "hold": "4",
		"__cicada_location": "/?panel=patterns&pattern=harmony&step=1",
	})
	var projection workspaceProjection
	if err := json.Unmarshal(result.Data, &projection); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !result.OK || projection.Location != patternURL("harmony", 5, "", "3") || len(*edits) != 1 {
		t.Fatalf("chord placement lost its selected step: %d %q", response.StatusCode, projection.Location)
	}
}

func TestReactiveSceneControlsRetainChosenTrackAndScene(t *testing.T) {
	address, client, _ := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=patterns"))
	for _, binding := range []string{"play", "off", "keep"} {
		response, result := reactivePost(t, client, address, "pattern", map[string]string{
			"csrf_token": csrf, "revision": "current", "action": "bind", "pattern": "glow", "track": "keys", "scene": "groove", "binding": binding,
			"__cicada_location": "/?panel=patterns&pattern=glow&step=9", "__gosx_return_to": "/?panel=patterns&pattern=glow&step=9",
		})
		var projection workspaceProjection
		if err := json.Unmarshal(result.Data, &projection); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 || !result.OK || projection.Location != "/?panel=patterns&pattern=glow&scene=groove&step=1&track=keys" {
			t.Fatalf("%s reset the chosen scene or track: %d %q", binding, response.StatusCode, projection.Location)
		}
	}
}

func TestReactiveListeningPassesTargetWithoutReplacingWorkspace(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=session"))
	response, result := reactivePost(t, client, address, "transport", map[string]string{
		"csrf_token": csrf, "revision": "current", "action": "audition", "placement": "far-in", "mode": "solo", "loop": "true",
		"__cicada_location": "/?panel=session&placement=far-in",
	})
	if response.StatusCode != 200 || !result.OK || result.Redirect != "" || len(*edits) != 1 {
		t.Fatalf("audition action navigated: %d %+v edits=%+v", response.StatusCode, result, *edits)
	}
	payload := (*edits)[0]
	if payload["placement"] != "far-in" || payload["mode"] != "solo" || payload["loop"] != true || payload["revision"] != "current" {
		t.Fatalf("audition target was lost: %+v", payload)
	}
}

func TestReactiveConflictRetainsValuesAndDoesNotProjectSavedState(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/"))
	response, result := reactivePost(t, client, address, "pattern", map[string]string{
		"csrf_token": csrf, "revision": "old", "action": "pitch", "pattern": "p", "step": "4", "pitch": "72", "octave": "3",
		"__cicada_location": "/?panel=patterns&pattern=p&step=4",
	})
	if response.StatusCode != 409 || result.OK || result.Redirect != "" || result.Values["pitch"] != "72" || len(result.Data) != 0 || len(*edits) != 1 {
		t.Fatalf("conflict lost the submitted draft: %d %+v", response.StatusCode, result)
	}
}

func TestReactiveRangeEditPreservesPatternSelection(t *testing.T) {
	address, client, _ := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=patterns"))
	location := "/?panel=patterns&pattern=p&step=4&octave=3"
	response, result := reactivePost(t, client, address, "pattern", map[string]string{
		"csrf_token": csrf, "revision": "current", "action": "range", "pattern": "p",
		"operation": "clear", "first": "4", "last": "4", "target": "1", "amount": "0",
		"__cicada_location": location, "__gosx_return_to": "/?panel=patterns",
	})
	var projection workspaceProjection
	if err := json.Unmarshal(result.Data, &projection); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !result.OK || projection.Location != location {
		t.Fatalf("range edit lost the selected pattern and step: %d %+v", response.StatusCode, projection)
	}
}

func TestReactiveLocationValidationPrecedesMutation(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/"))
	for _, location := range []string{"https://example.com/", "//example.com/", "/api/workspace", "/__actions/source", strings.Repeat("x", 8193)} {
		response, result := reactivePost(t, client, address, "pattern", map[string]string{
			"csrf_token": csrf, "revision": "current", "action": "pitch", "pattern": "p", "step": "4", "pitch": "72",
			"__cicada_location": location,
		})
		if response.StatusCode != 422 || result.OK || len(*edits) != 0 {
			t.Fatalf("unsafe location reached mutation: %d edits=%d", response.StatusCode, len(*edits))
		}
	}
}

func TestProjectionFailureAfterSaveDoesNotReportWriteFailure(t *testing.T) {
	address, client, _ := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/"))
	// Exercise the response adapter directly with a successful command and a
	// failed read. The saved=true receipt prevents a client retrying the POST.
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": "own-save", "valid": true, "request_id": req["request_id"], "outcome": "committed"})
			return
		}
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"error":"temporarily unavailable"}`)
	}))
	defer audio.Close()
	b, _ := newBackend(audio.URL)
	s := &studioApp{backend: b}
	request := httptest.NewRequest(http.MethodPost, "http://localhost/__actions/pattern", strings.NewReader(`{"revision":"current","source_revision":"current-sources","generation":"0","__cicada_location":"/?panel=patterns"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Cicada-Reactive", "1")
	request.Header.Set("X-CSRF-Token", csrf)
	response := httptest.NewRecorder()
	writes := 0
	s.serveAction(response, request, "pattern", func(ctx *action.Context) error {
		writes++
		if err := b.call(ctx.Request.Context(), http.MethodPost, "/api/pattern", ctx.FormData, nil); err != nil {
			return err
		}
		ctx.Redirect("/?panel=patterns")
		return nil
	})
	var result action.Result
	_ = json.Unmarshal(response.Body.Bytes(), &result)
	var receipt struct {
		WriteRevision   string `json:"writeRevision"`
		Saved           bool   `json:"saved"`
		RefreshRequired bool   `json:"refreshRequired"`
	}
	_ = json.Unmarshal(result.Data, &receipt)
	if response.Code != 200 || !result.OK || !receipt.Saved || !receipt.RefreshRequired || receipt.WriteRevision != "own-save" || writes != 1 || result.Redirect != "" {
		t.Fatalf("ambiguous saved receipt: %d %+v %+v", response.Code, result, receipt)
	}
}

func TestReactivePartSaveAcknowledgesSelectedFileRevision(t *testing.T) {
	for _, after := range []string{"part-saved", "external-part"} {
		t.Run(after, func(t *testing.T) {
			audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/files":
					var req map[string]any
					_ = json.NewDecoder(r.Body).Decode(&req)
					_ = json.NewEncoder(w).Encode(map[string]any{"revision": "part-saved", "valid": true, "request_id": req["request_id"], "outcome": "committed"})
				case "/api/workspace":
					_ = json.NewEncoder(w).Encode(workspace{Revision: "entry-unchanged", Filename: "main.cicada", Files: []projectFile{{Name: "parts/notes.cicada", Revision: after, Source: "pattern p { 1 . }"}}})
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer audio.Close()
			b, _ := newBackend(audio.URL)
			s := &studioApp{backend: b}
			request := httptest.NewRequest(http.MethodPost, "http://localhost/__actions/source", strings.NewReader(`{"file":"parts/notes.cicada","fileRevision":"part-before","content":"pattern p { 1 . }","source_revision":"current-sources","generation":"0","__cicada_location":"/?panel=code&file=parts%2Fnotes.cicada"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json")
			request.Header.Set("X-Cicada-Reactive", "1")
			response := httptest.NewRecorder()
			s.serveAction(response, request, "source", s.saveSource)
			var result action.Result
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			var projection workspaceProjection
			if err := json.Unmarshal(result.Data, &projection); err != nil {
				t.Fatal(err)
			}
			if !result.OK || !projection.Saved || projection.WriteRevision != "part-saved" || projection.Revision != "entry-unchanged" || projection.FileRevision != after || projection.RefreshRequired != (after != "part-saved") {
				t.Fatalf("selected file acknowledgment: %+v %+v", result, projection)
			}
		})
	}
}
