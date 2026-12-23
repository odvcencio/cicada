package main

import (
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestHostedTransferForms(t *testing.T) {
	var review rackReview
	if err := json.Unmarshal([]byte(`{"plan_id":"abc","ready":true,"replace_required":true,"missing_macros":["movement"],"replaced_bindings":2,"stages":[{"status":"version_mismatch","source":{"name":"EQ","format":"clap","version":"1"},"plugin_key":"catalog","installed":{"name":"EQ","vendor":"Studio","version":"2"},"policy":"accept"}]}`), &review); err != nil {
		t.Fatal(err)
	}
	review.File, review.Track, review.RackID = "Library/Echo", "bass", "prior"
	rack := macroRack{Review: &review, Files: []string{review.File}, Racks: []savedRack{{ID: "prior", Track: "bass"}, {ID: "live", Track: "lead", Generation: 8}}}
	v := workspace{Revision: "saved", Project: &project.Project{Tracks: []project.Track{{ID: "bass"}, {ID: "lead"}, {ID: "drums"}}}}
	render := func() string { return gosx.RenderHTML((&studioApp{}).savedRackControls(v, "token", rack)) }
	html := render()
	for _, want := range []string{"Share rack", "Review import", "prior/bass", "/drums", "Replace with reviewed rack", "2 matching bindings", "movement", "version mismatch", "Studio EQ 2", `name="plan_id" value="abc"`, `value="accept" selected`} {
		if !strings.Contains(html, want) {
			t.Fatal(want, html)
		}
	}
	if strings.Contains(html, "live/lead") {
		t.Fatal("offered live destination")
	}
	review.Ready = false
	if strings.Contains(render(), "Replace with reviewed rack") {
		t.Fatal("offered unresolved rack")
	}
}

func TestHostedTransferPayload(t *testing.T) {
	f := map[string]string{"revision": "abc", "destination": "old/bass", "rack_file": "Library/Loft", "command": "plan_import"}
	out, err := hostedMacroPayload(f)
	if err != nil {
		t.Fatal(err)
	}
	p := out.(map[string]any)
	if p["library"] != true || p["preset"] != "Loft" || p["track"] != "bass" || p["rack_id"] != "old" || p["replace"] != nil {
		t.Fatal(p)
	}
	f["command"] = "replace_rack"
	if _, err := hostedMacroPayload(f); err == nil {
		t.Fatal("missing plan")
	}
	f["plan_id"], f["key_0"], f["policy_0"], f["policy_1"] = "p", "k", "controls_only", "skip"
	out, err = hostedMacroPayload(f)
	if err != nil {
		t.Fatal(err)
	}
	p = out.(map[string]any)
	choices := p["resolve"].(map[string]map[string]string)
	if p["action"] != "import_rack" || p["replace"] != true || choices["0"]["plugin_key"] != "k" || choices["1"]["policy"] != "skip" || len(choices["1"]) != 1 {
		t.Fatal(p)
	}
}
