package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

// Agents get opaque catalog keys. Only host-configured absolute directories
// supply candidates, never a path from an agent argument or the score.
func studioCatalog(query string) ([]claphost.DiscoveredPlugin, error) {
	dirs := append(claphost.DefaultSearchDirs(), filepath.SplitList(os.Getenv("CICADA_CLAP_DIR"))...)
	dirs = slices.DeleteFunc(dirs, func(dir string) bool { return !filepath.IsAbs(dir) })
	return claphost.DiscoverMatching(query, dirs...)
}

func pluginKey(p claphost.DiscoveredPlugin) string {
	return bindingDigest([]string{p.Path, p.SHA256})
}

func (s *studio) pluginCatalog(w http.ResponseWriter, req soundRequest) {
	m := studioPluginsFor(s)
	if req.Action == "plugins" {
		found, err := studioCatalog(req.Query)
		if err != nil {
			studioPluginError(w, 422, "discover_failed", "cannot read the plugin catalog")
			return
		}
		catalog := make(map[string]claphost.DiscoveredPlugin, len(found))
		plugins := []map[string]string{}
		for _, p := range found {
			key := pluginKey(p)
			catalog[key] = p
			plugins = append(plugins, map[string]string{"plugin_key": key, "name": p.Name, "format": p.Format})
		}
		m.mu.Lock()
		if strings.TrimSpace(req.Query) == "" || m.catalog == nil {
			m.catalog = catalog
		} else {
			for k, p := range catalog {
				m.catalog[k] = p
			}
		}
		m.mu.Unlock()
		studioJSON(w, 200, map[string]any{"plugins": plugins})
		return
	}
	p, ok := m.catalogPlugin(req.PluginKey)
	if !ok {
		pluginChanged(w)
		return
	}
	info, err := claphost.Inspect("", p.Path, req.PluginID)
	if err != nil || info.PluginSHA256 != p.SHA256 {
		studioPluginError(w, 422, "inspect_failed", "cannot inspect this device, refresh plugins or check plugin_id")
		return
	}
	// Multi-class catalogs can contain thousands of hidden MIDI controls.
	for i := range info.Plugins {
		info.Plugins[i].Parameters = nil
	}
	studioJSON(w, 200, map[string]any{"plugin_key": req.PluginKey, "classes": info.Plugins})
}

func (m *studioPluginManager) catalogPlugin(key string) (claphost.DiscoveredPlugin, bool) {
	m.mu.Lock()
	p, ok := m.catalog[key]
	m.mu.Unlock()
	if !ok {
		return p, false
	}
	pin, err := claphost.FileSHA256(p.Path)
	return p, err == nil && pin == p.SHA256
}

func pluginChanged(w http.ResponseWriter) {
	studioPluginError(w, 409, "plugin_changed", "choose a current plugin_key from plugins")
}

// Called with editMu and after the score, rack and live generation checks.
// The public replies contain neither executable paths nor opaque state.
func (s *studio) editRack(w http.ResponseWriter, r *http.Request, m *studioPluginManager, req soundRequest, saved *sessionRack, source []byte) {
	head, mode, active := m.bridge.Slot(req.Track)
	result := map[string]any{}
	if req.Action == "load_plugin" || req.Action == "load_preset" {
		if active || saved != nil && !req.Replace {
			studioPluginError(w, 409, "rack_conflict", "close the live rack first and use replace:true to replace its saved chain")
			return
		}
		p, err := compileStudioSource(s.path, source)
		_, frozen := readFrozenTracksFromScore(source)[req.Track]
		if err != nil || !rackTrack(p, req.Track) || frozen {
			studioPluginError(w, 422, "track_unavailable", "choose a valid unfrozen track")
			return
		}
		var preset *pluginPreset
		var open pluginPreviewRequest
		var pin string
		if req.Action == "load_plugin" {
			plugin, ok := m.catalogPlugin(req.PluginKey)
			if !ok {
				pluginChanged(w)
				return
			}
			if req.Mode != "" && req.Mode != "instrument" && req.Mode != "effect" {
				studioPluginError(w, 400, "usage", "mode must be instrument or effect")
				return
			}
			open.Plugin, open.ID, open.Mode, pin = plugin.Path, req.PluginID, req.Mode, plugin.SHA256
		} else {
			preset, err = readPluginPreset(req.Preset)
			if err != nil {
				studioPluginError(w, 422, "preset_failed", "cannot verify this local preset and its state")
				return
			}
			first := preset.Stages[0]
			open.Plugin, open.ID, open.Mode, pin = first.Plugin, first.ID, preset.Mode, first.Pin
		}
		warning, err := s.openLiveRack(r.Context(), m, req.Track, open, preset, pin)
		if err != nil {
			studioPluginError(w, 422, warning, "could not open this rack, check the plugin class, mode and state")
			return
		}
		m.rackIDs[req.Track] = saved.id()
		result["binding_warning"] = warning
	} else {
		if !active {
			studioPluginError(w, 409, "slot_changed", "open a rack and supply its slot_generation")
			return
		}
		if req.Action == "save_preset" {
			if hasSoundBindings(head) {
				studioPluginError(w, 409, "macro_bound", "use save_rack to keep live bindings or print or unbind before saving a named preset")
				return
			}
			if err := savePluginPreset(req.Preset, mode.String(), head); err != nil {
				studioPluginError(w, 422, "preset_failed", "choose an unused local preset name and check all stages are available")
				return
			}
			studioJSON(w, 200, map[string]any{"preset": req.Preset})
			return
		}
		if req.Action == "add_insert" {
			p, ok := m.catalogPlugin(req.PluginKey)
			if !ok {
				pluginChanged(w)
				return
			}
			desc, err := inspectInsert(p.Path, req.PluginID)
			if err != nil {
				studioPluginError(w, 422, "inspect_failed", "choose an effect class from inspect_plugin")
				return
			}
			id, err := head.AddPinnedInsert(r.Context(), p.Path, desc, nil, p.SHA256)
			if err != nil {
				studioPluginError(w, 422, "insert_failed", "cannot add this effect, check the plugin and available insert slots")
				return
			}
			result["insert_id"] = id
			result["binding_warning"] = s.recallBindings(m, req.Track, len(head.Inserts()))
		} else if err := s.editRackDevice(r, m, head, req); err != nil {
			studioPluginError(w, 422, "rack_edit_failed", err.Error())
			return
		}
		m.edits[req.Track]++
	}
	_, _, gen := m.bridge.SlotWithGeneration(req.Track)
	result["slot_generation"] = gen
	s.checkpointRack(m, req.Track, result)
	studioJSON(w, 200, result)
}

func (s *studio) editRackDevice(r *http.Request, m *studioPluginManager, head *clap.Slot, req soundRequest) error {
	slot := head
	m.mu.Lock()
	params := m.meta[req.Track].Parameters
	m.mu.Unlock()
	if req.InsertID != 0 {
		slot = nil
		for _, fx := range head.Inserts() {
			if fx.ID == req.InsertID {
				slot, params = fx.Slot, fx.Parameters
				break
			}
		}
		if slot == nil {
			return fmt.Errorf("refresh the insert_id from rack")
		}
	}
	switch req.Action {
	case "move_insert", "remove_insert":
		if req.InsertID == 0 || req.Action == "move_insert" && req.Step != 1 && req.Step != -1 {
			return fmt.Errorf("choose an insert_id and move by one position")
		}
		edit := pluginPreviewRequest{Action: req.Action, Track: req.Track, InsertID: req.InsertID, Step: req.Step}
		return s.editBoundInsert(m, edit, func() error { return changeInsert(r.Context(), head, edit) })
	case "bypass":
		if req.Bypass == nil {
			return fmt.Errorf("specify bypass true or false")
		}
		if slot != head {
			return head.BypassInsert(req.InsertID, *req.Bypass)
		}
		if !m.bridge.SetBypass(req.Track, *req.Bypass) {
			return fmt.Errorf("track is no longer active")
		}
	case "set_param":
		if req.ParamID == nil || req.Value == nil || !slices.ContainsFunc(params, func(p claphost.ParameterInfo) bool {
			return p.ID == *req.ParamID && !p.Hidden && !p.ReadOnly && !p.Bypass && p.Min <= *req.Value && *req.Value <= p.Max
		}) {
			return fmt.Errorf("supply a writable param_id and value in range")
		}
		if err := slot.SetParam(*req.ParamID, *req.Value); err != nil {
			return fmt.Errorf("cannot change this parameter, check macro ownership and automation")
		}
	case "restart":
		info := slot.Info()
		if pin, err := claphost.FileSHA256(info.PluginPath); err != nil || pin != info.PluginSHA256 {
			return fmt.Errorf("plugin file changed, refresh plugins")
		}
		if err := slot.Restart(r.Context()); err != nil {
			return fmt.Errorf("the plugin worker could not restart")
		}
		if slot == head {
			m.bridge.ClearLastError(req.Track)
		}
	default:
		return fmt.Errorf("unknown rack edit")
	}
	return nil
}
