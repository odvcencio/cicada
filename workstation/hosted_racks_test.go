package main

import (
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/gosx"
)

func TestHostedRackControls(t *testing.T) {
	var rack macroRack
	if err := json.Unmarshal([]byte(`{"saved_racks":[{"track":"bass","rack_id":"old","mode":"effect","stages":[{"name":"3 Band EQ"},{"name":"MVerb","bypass":true,"automation_lanes":1}]}]}`), &rack); err != nil {
		t.Fatal(err)
	}
	render := func() string {
		return gosx.RenderHTML((&studioApp{}).savedRackControls(workspace{Revision: "abc"}, "token", rack))
	}
	for _, want := range []string{"3 Band EQ → MVerb (bypassed)", "bass · effect · Closed · 1 automation lane", "Open rack", "Forget rack", `name="rack_id" value="old"`} {
		if html := render(); !strings.Contains(html, want) || strings.Contains(html, "Save and close") {
			t.Fatal(want, html)
		}
	}
	rack.Racks[0].Generation = 34
	for _, want := range []string{"Save now", "Save and close", "Reopen on launch", `name="slot_generation" value="34"`} {
		if html := render(); !strings.Contains(html, want) || strings.Contains(html, "Forget rack") {
			t.Fatal(want, html)
		}
	}
	rack.Racks[0].Resume = true
	rack.RackError = "device unavailable"
	if html := render(); !strings.Contains(html, "Open manually") || !strings.Contains(html, "device unavailable") {
		t.Fatal(html)
	}
}

func TestHostedRackPayload(t *testing.T) {
	fields := map[string]string{"command": "resume_on", "rack_id": "rk", "track": "bass", "slot_generation": "12", "revision": "abc"}
	payload, err := hostedMacroPayload(fields)
	if err != nil {
		t.Fatal(err)
	}
	req := payload.(map[string]any)
	if req["action"] != "save_rack" || req["resume"] != true || req["slot_generation"] != uint64(12) || req["revision"] != "abc" || isCoreWritePOST("/api/sound", payload) {
		t.Fatal(req)
	}
	fields["command"] = "forget_rack"
	if _, err := hostedMacroPayload(fields); err == nil {
		t.Fatal("forgot a running rack")
	}
	fields["slot_generation"] = "0"
	if _, err := hostedMacroPayload(fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "rack_id")
	if _, err := hostedMacroPayload(fields); err == nil {
		t.Fatal("no rack id")
	}
}
