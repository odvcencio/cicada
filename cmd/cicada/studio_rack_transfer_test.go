package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// With CICADA_TEST_PORTABLE_DIR, use DPF 3BandEQ.clap and MVerb.vst3
// from that folder. Exchange out.cicadarack as in.cicadarack on another
// host to exercise real, independently built binaries in both directions.
func TestStudioRackTransfer(t *testing.T) {
	dir := os.Getenv("CICADA_TEST_PORTABLE_DIR")
	var head, fx string
	var id, lane int
	manual, low, high := 1.5, .25, 1.75
	lane = 1
	if dir == "" {
		head, _ = bindingFixture(t)
		fx = head
		t.Setenv("CICADA_CLAP_DIR", filepath.Dir(head))
	} else {
		if !filepath.IsAbs(dir) {
			t.Fatal("use an absolute plugin folder")
		}
		head, fx = filepath.Join(dir, "3BandEQ.clap"), filepath.Join(dir, "MVerb.vst3")
		id, lane, manual, low, high = 3, 10, 6, -24, 24
		t.Setenv("CICADA_CLAP_DIR", dir)
	}
	var data []byte
	if !t.Run("export", func(t *testing.T) {
		makeBindingSong(t)
		b := openBindingSession(t)
		b.manage("load_plugin", map[string]any{"plugin_key": b.module(head, ""), "mode": "effect"})
		slot, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
		if dir == "" {
			blob, err := slot.SaveState()
			if err != nil || len(blob) != 8 {
				t.Fatal(err)
			}
			binary.LittleEndian.PutUint32(blob[4:], math.Float32bits(.375))
			if err := slot.LoadState(blob); err != nil {
				t.Fatal(err)
			}
		}
		b.manage("set_param", map[string]any{"param_id": id, "value": manual})
		v := b.manage("add_insert", map[string]any{"plugin_key": b.module(fx, "")})
		b.preview("set_automation", map[string]any{"slot_generation": v["slot_generation"], "insert_id": v["insert_id"], "param_id": lane, "curve": "linear", "points": []map[string]any{{"beat": 0, "value": .25}, {"beat": 8, "value": .75}}})
		b.manage("bypass", map[string]any{"insert_id": v["insert_id"], "bypass": true})
		bind := b.control("bind", 0, id)
		bind["from"], bind["to"] = low, high
		b.call("studio_sound", bind)
		b.manage("save_rack", map[string]any{"resume": true})
		b.manage("export_rack", map[string]any{"preset": "Room"})
		var err error
		data, err = os.ReadFile(filepath.Join("racks", "Room"+rackExtension))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s/%s exported %s → %s, %d bytes, SHA-256 %s", runtime.GOOS, runtime.GOARCH, filepath.Base(head), filepath.Base(fx), len(data), rackSHA(data))
		if dir != "" {
			if err = os.WriteFile(filepath.Join(dir, "out"+rackExtension), data, 0600); err != nil {
				t.Fatal(err)
			}
			if incoming, err := os.ReadFile(filepath.Join(dir, "in"+rackExtension)); err == nil {
				data = incoming
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}) {
		return
	}
	t.Run("new_project", func(t *testing.T) {
		makeBindingSong(t)
		if err := os.Mkdir("racks", 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("racks", "Room"+rackExtension), data, 0600); err != nil {
			t.Fatal(err)
		}
		if !t.Run("plan_and_import", func(t *testing.T) {
			b := openBindingSession(t)
			req := map[string]any{"preset": "Room"}
			plan := b.manage("plan_import", req)
			t.Logf("importing %v/%v on %s/%s SHA-256 %s", plan["os"], plan["arch"], runtime.GOOS, runtime.GOARCH, rackSHA(data))
			// DISTRHO 3 Band EQ exposes no CLAP version. Never infer
			// compatibility from matching names alone on a new platform.
			first := plan["stages"].([]any)[0].(map[string]any)
			if dir != "" && first["status"] == "version_unknown" {
				if plan["ready"] != false || first["ready"] != false || first["installed"].(map[string]any)["name"] != "3 Band EQ" {
					t.Fatal(plan)
				}
				t.Log("explicitly accepting the verified DPF release for the unversioned CLAP class")
				req["resolve"] = map[int]rackChoice{0: {PluginKey: first["plugin_key"].(string), Policy: "accept"}}
				plan = b.manage("plan_import", req)
			}
			if plan["ready"] != true || plan["replace_required"] != false || len(plan["stages"].([]any)) != 2 {
				t.Fatal(plan)
			}
			for _, stage := range plan["stages"].([]any) {
				match := stage.(map[string]any)
				t.Logf("%s %v → %v, %s", match["source"].(map[string]any)["name"], match["source"].(map[string]any)["version"], match["installed"].(map[string]any)["version"], match["status"])
				if match["status"] != "exact" && match["status"] != "platform_match" && match["status"] != "version_unknown" {
					t.Fatal(match)
				}
			}
			if len(b.rack()["saved_racks"].([]any)) != 0 {
				t.Fatal("plan installed a rack")
			}
			req["plan_id"] = plan["plan_id"]
			rack := b.manage("import_rack", req)["rack"].(map[string]any)
			if rack["resume"] != false || rack["slot_generation"] != nil {
				t.Fatal(rack)
			}
			b.saved("offline", 1)
		}) {
			return
		}
		b := openBindingSession(t)
		b.manage("load_rack", nil)
		b.saved("active", 1)
		slot, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
		inserts := slot.Inserts()
		if len(inserts) != 1 || !inserts[0].Bypass || len(inserts[0].Slot.Automation()) != 1 || inserts[0].Slot.Automation()[0].Points[1].Value != .75 {
			t.Fatal("lost insert automation or bypass")
		}
		b.call("studio_sound", b.control("unbind", 0, id))
		checkRackParam(t, slot, uint32(id), manual)
		if dir == "" {
			checkRackParam(t, slot, 1, .375)
		}
		t.Log("reopened with automation, bypass, active macro and original manual value")
	})
}
