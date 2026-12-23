package main

import (
	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/project"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStudioSoundHosted(t *testing.T) {
	agentProject(t)
	_, _, effect := compilePluginCLIFixtures(t)
	src := strings.Replace(agentSong, "pattern riff", `live {
 macro sway = 0 smooth 20ms
 macro printme = 0
}
automate macro.printme {
 @1.1.1 0
 @1.2.1 1
}
pattern riff`, 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	defer closeStudioPlugins(s)
	preview := func(fields map[string]any) {
		t.Helper()
		fields["track"] = "bass"
		r := httptest.NewRequest("POST", "/api/plugins/preview", strings.NewReader(string(mustMarshal(fields))))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.pluginsPreview(w, r)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	preview(map[string]any{"action": "enable", "plugin": effect, "mode": "effect"})
	preview(map[string]any{"action": "add_insert", "plugin": effect})
	for _, p := range []struct {
		name string
		gain float64
	}{{"Start", .5}, {"End", 2}} {
		preview(map[string]any{"action": "set_param", "param_id": 0, "value": p.gain})
		preview(map[string]any{"action": "save_preset", "preset": p.name})
	}
	call := func(tool string, fields map[string]any) map[string]any {
		t.Helper()
		doc, failed := mcpDocument(t, tool, string(mustMarshal(fields)))
		if failed {
			t.Fatal(fields, doc)
		}
		if tool == "studio_sound" {
			return doc["result"].(map[string]any)
		}
		return doc
	}
	rack := call("studio_sound", map[string]any{"action": "rack"})
	stages := rack["stages"].([]any)
	if len(stages) != 2 || strings.Contains(string(mustMarshal(rack)), effect) {
		t.Fatal(rack)
	}
	generation := stages[0].(map[string]any)["slot_generation"]
	id := stages[1].(map[string]any)["insert_id"]
	rev := call("studio_status", map[string]any{})["revision"]
	req := map[string]any{"action": "plan_bind", "track": "bass", "slot_generation": generation, "macro": "sway", "revision": rev, "preset_a": "Start", "preset_b": "End"}
	plan := call("studio_sound", req)
	if plan["applied"] != false || len(plan["bindings"].([]any)) != 1 {
		t.Fatal(plan)
	}
	req["action"] = "bind_presets"
	call("studio_sound", req)
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("duplicate macro binding should fail")
	}
	ins := map[string]any{"action": "bind", "track": "bass", "slot_generation": generation, "insert_id": id, "param_id": 1, "from": 1, "to": 0, "macro": "printme", "revision": rev}
	call("studio_sound", ins)
	head, _, _ := studioPluginsFor(s).bridge.SlotWithGeneration("bass")
	fx := head.Inserts()[0].Slot
	if err := fx.SetParam(1, .75); err == nil {
		t.Fatal("manual control replaced a macro")
	}
	call("studio_transport", map[string]any{"action": "play"})
	defer call("studio_transport", map[string]any{"action": "stop"})
	call("studio_transport", map[string]any{"action": "macro", "macro": "sway", "revision": rev, "value": .75})
	deadline := time.Now().Add(4 * time.Second)
	for {
		gain, err := head.GetParams()
		drive, err2 := fx.GetParams()
		if err != nil || err2 != nil {
			t.Fatal(err, err2)
		}
		if len(gain) == 2 && len(drive) == 2 && math.Abs(gain[0].Value-1.625) < 1e-4 && drive[1].Value < .05 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not receive gesture", gain, drive, head.LastError(), fx.LastError())
		}
		time.Sleep(20 * time.Millisecond)
	}
	ins["action"] = "print"
	call("studio_sound", ins)
	lanes := fx.Automation()
	if len(fx.MacroBindings()) != 0 || len(lanes) != 1 || len(lanes[0].Points) != 2 || lanes[0].Points[0].Value != 1 || lanes[0].Points[1].Beat != 1 || lanes[0].Points[1].Value != 0 {
		t.Fatal(lanes)
	}
	req["action"], req["param_id"] = "unbind", 0
	call("studio_sound", req)
	if hasSoundBindings(head) {
		t.Fatal("binding not released")
	}
	req["slot_generation"] = 0
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("missing slot identity accepted")
	}
	if data, _ := os.ReadFile(s.path); string(data) != src {
		t.Fatal("host binding modified score")
	}
}

func TestPrintMacroKeepsJumpsAndLimits(t *testing.T) {
	m := project.LiveMacro{Name: "rise", Default: .5}
	b := clap.MacroBinding{Macro: m.Name, ParamID: 4, From: 1, To: 4, Curve: "exp"}
	point := func(tick int64, x float64, shape string) project.AutomationPoint {
		return project.AutomationPoint{Tick: tick, Shape: shape, Value: project.SceneValue{Number: &x, Unit: "unit"}}
	}
	saved := project.AutomationLane{Path: "macro.rise", Points: []project.AutomationPoint{point(960, 0, "linear"), point(1920, 1, "step"), point(2880, 0, "smooth")}}
	p := &project.Project{Live: &project.Live{Macros: []project.LiveMacro{m}}, Automation: []project.AutomationLane{saved}}
	lane, err := printMacro(p, m, b)
	if err != nil || len(lane.Points) != 21 {
		t.Fatal(lane, err)
	}
	for idx, want := range map[int]float64{0: 2, 1: 2, 2: 1, 3: 1, 4: 4, 12: 2, 20: 1} {
		if math.Abs(lane.Points[idx].Value-want) > 1e-9 {
			t.Fatal(idx, lane.Points[idx])
		}
	}
	for i := int64(4); i < 16; i++ {
		p.Automation[0].Points = append(p.Automation[0].Points, point(i*960, float64(i%2), "smooth"))
	}
	if _, err = printMacro(p, m, b); err == nil {
		t.Fatal("over-budget curve truncated")
	}
}
