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
