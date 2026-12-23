package main

import (
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestHostedMacroForms(t *testing.T) {
	var rack macroRack
	if err := json.Unmarshal([]byte(`{"presets":["Dim","Hot"],"stages":[{"track":"bass","slot_generation":22,"insert_id":16,"name":"Filter","parameters":[{"id":0,"name":"Gain","min":0,"max":4},{"id":7,"name":"Drive","min":0,"max":1}],"bindings":[{"macro":"rise","param_id":7,"from":0,"to":1,"curve":"linear"}]}]}`), &rack); err != nil {
		t.Fatal(err)
	}
	v := workspace{Revision: "abc", Project: &project.Project{Live: &project.Live{Macros: []project.LiveMacro{{Name: "rise"}}}}}
	html := gosx.RenderHTML((&studioApp{}).macroRackControls(v, "token", rack))
	for _, part := range []string{"rise → Drive", "Print saved curve", "Unbind", "Gain · 0 to 4", "insert 16", "Bind preset pair", "slot_generation"} {
		if !strings.Contains(html, part) {
			t.Fatal(part, html)
		}
	}
	payload, err := hostedMacroPayload(map[string]string{"command": "bind", "slot_generation": "22", "insert_id": "16", "param_id": "0", "from": "3", "to": "1"})
	if err != nil || payload.(map[string]any)["from"] != 3.0 || isCoreWritePOST("/api/sound", payload) {
		t.Fatal(payload, err)
	}
}

func TestHostedMacroSavedControls(t *testing.T) {
	var rack macroRack
	if err := json.Unmarshal([]byte(`{"saved_bindings":[{"binding_id":"mapped","track":"bass","plugin_id":"effect.filter","stage":2,"macro":"rise","parameter":"Drive","from":1,"to":0,"status":"offline"}]}`), &rack); err != nil {
		t.Fatal(err)
	}
	v := workspace{Revision: "abc", Project: &project.Project{}}
	render := func() string { return gosx.RenderHTML((&studioApp{}).macroRackControls(v, "token", rack)) }
	html := render()
	for _, part := range []string{"bass · effect.filter · insert 2", "rise → Drive · 1 to 0", "Reopen", "Forget binding", `name="binding_id" value="mapped"`} {
		if !strings.Contains(html, part) || strings.Contains(html, "Restore binding") {
			t.Fatal(part, html)
		}
	}
	b := &rack.Saved[0]
	b.Status, b.Generation, b.Insert = "ready", 7, 24
	html = render()
	for _, part := range []string{"Restore binding", `name="slot_generation" value="7"`, `name="insert_id" value="24"`, `name="revision" value="abc"`} {
		if !strings.Contains(html, part) {
			t.Fatal(part, html)
		}
	}
	b.Status = "active"
	if html := render(); strings.Contains(html, "Forget binding") {
		t.Fatal("an active binding must be unbound", html)
	}
	rack = macroRack{BindingError: "settings unavailable"}
	if html := render(); !strings.Contains(html, `role="alert"`) || !strings.Contains(html, rack.BindingError) {
		t.Fatal(html)
	}
}

func TestHostedMacroSavedActions(t *testing.T) {
	fields := map[string]string{"command": "forget", "track": "bass", "binding_id": "saved", "revision": "abc"}
	payload, err := hostedMacroPayload(fields)
	if err != nil || payload.(map[string]any)["binding_id"] != "saved" || payload.(map[string]any)["slot_generation"] != nil {
		t.Fatal(payload, err)
	}
	fields["command"] = "restore_binding"
	if _, err := hostedMacroPayload(fields); err == nil {
		t.Fatal("restore without a current slot")
	}
	fields["slot_generation"], fields["insert_id"] = "7", "24"
	payload, err = hostedMacroPayload(fields)
	if err != nil {
		t.Fatal(err)
	}
	got := payload.(map[string]any)
	if got["revision"] != "abc" || got["binding_id"] != "saved" || got["insert_id"] != uint64(24) || got["slot_generation"] != uint64(7) || got["param_id"] != nil {
		t.Fatal(got)
	}
	delete(fields, "binding_id")
	if _, err := hostedMacroPayload(fields); err == nil {
		t.Fatal("accepted a missing binding id")
	}
}
