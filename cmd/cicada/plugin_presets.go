package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

// Rack presets belong to the local user. A score can reference a portable
// frozen take but cannot elect to open a native module when a project loads.
const pluginPresetSchema = "cicada.plugin.preset.v1"

type pluginPreset struct {
	Schema string        `json:"schema"`
	Mode   string        `json:"mode"`
	Stages []presetStage `json:"stages"`
}

type presetStage struct {
	Vendor     string                    `json:"vendor,omitempty"`
	Version    string                    `json:"version,omitempty"`
	Controls   map[uint32]string         `json:"controls,omitempty"`
	Snapshot   []clap.ParamValue         `json:"snapshot,omitempty"`
	Automation []claphost.AutomationLane `json:"automation,omitempty"`
	Plugin     string                    `json:"plugin"`
	ID         string                    `json:"plugin_id"`
	Pin        string                    `json:"plugin_sha256"`
	Params     []claphost.ParamOverride  `json:"params,omitempty"`
	Bypass     bool                      `json:"bypass,omitempty"`
	StateSHA   string                    `json:"state_sha256,omitempty"`
	statePath  string
}

var presetNamePattern = regexp.MustCompile(`^[\pL\pN][\pL\pN ._-]{0,63}$`)

func presetDirectory(name string) (string, error) {
	if !presetNamePattern.MatchString(name) || strings.TrimSpace(name) != name || !filepath.IsLocal(name) {
		return "", fmt.Errorf("use a preset name of up to 64 letters, digits, spaces, dots, hyphens or underscores, starting with a letter or digit")
	}
	root, err := studioProfileDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "plugin-presets", name), nil
}

func presetNames() ([]string, error) {
	root, err := studioProfileDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "plugin-presets")
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && presetNamePattern.MatchString(entry.Name()) {
			if _, err := os.Stat(filepath.Join(dir, entry.Name(), "preset.json")); err == nil {
				names = append(names, entry.Name())
			}
		}
	}
	return names, nil
}

func presetStateFile(dir string, index int) string {
	return filepath.Join(dir, fmt.Sprintf("stage-%02d.state", index+1))
}

func savePluginPreset(name, mode string, head *clap.Slot) error {
	target, err := presetDirectory(name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); err == nil || !os.IsNotExist(err) {
		return fmt.Errorf("choose a new preset name, %q is already in use or inaccessible", name)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(target), ".saving-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if hasSoundBindings(head) {
		return fmt.Errorf("print or unbind live macros before saving a plugin preset")
	}
	preset := pluginPreset{Schema: pluginPresetSchema, Mode: mode}
	stages := append([]clap.Insert{{Slot: head}}, head.Inserts()...)
	for i, fx := range stages {
		if fx.Slot.State() != clap.StateReady {
			return fmt.Errorf("restart plugin %d before saving", i+1)
		}
		info := fx.Slot.Info()
		item := presetStage{Automation: fx.Slot.Automation(), Plugin: info.PluginPath, ID: info.PluginID, Pin: info.PluginSHA256, Params: fx.Slot.Overrides(), Bypass: fx.Bypass}
		// Numeric snapshots are only endpoints for a future morph. Restoring
		// the preset still uses the original plugin state and overrides.
		item.Snapshot, _ = fx.Slot.GetParams()
		if info.HasState {
			blob, err := fx.Slot.SaveState()
			if err != nil {
				return fmt.Errorf("save plugin %d: %w", i+1, err)
			}
			if len(blob) == 0 {
				return fmt.Errorf("plugin %d returned empty state", i+1)
			}
			file := presetStateFile(dir, i)
			if err := os.WriteFile(file, blob, 0600); err != nil {
				return err
			}
			item.StateSHA, err = claphost.FileSHA256(file)
			if err != nil {
				return err
			}
		}
		preset.Stages = append(preset.Stages, item)
	}
	data, err := json.MarshalIndent(preset, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "preset.json"), data, 0600); err != nil {
		return err
	}
	return os.Rename(dir, target)
}

// Check every file before starting even the first worker. Only the local
// manifest names binaries. State files have fixed names beside the manifest.
func readPluginPreset(name string) (*pluginPreset, error) {
	dir, err := presetDirectory(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "preset.json"))
	if err != nil {
		return nil, fmt.Errorf("read plugin preset %q: %w", name, err)
	}
	var p pluginPreset
	if json.Unmarshal(data, &p) != nil || p.Schema != pluginPresetSchema ||
		(p.Mode != "effect" && p.Mode != "instrument") || len(p.Stages) == 0 || len(p.Stages) > 1+claphost.MaxInserts {
		return nil, fmt.Errorf("invalid plugin preset %q", name)
	}
	for i := range p.Stages {
		if p.Stages[i].StateSHA != "" {
			p.Stages[i].statePath = presetStateFile(dir, i)
		}
	}
	if err := p.verify(name); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *pluginPreset) verify(name string) error {
	for i := range p.Stages {
		fx := &p.Stages[i]
		if _, err := claphost.EncodeAutomation(fx.Automation); err != nil {
			return fmt.Errorf("invalid automation for plugin %d: %w", i+1, err)
		}
		if !filepath.IsAbs(fx.Plugin) || fx.ID == "" {
			return fmt.Errorf("invalid plugin %d in preset", i+1)
		}
		if pin, err := claphost.FileSHA256(fx.Plugin); err != nil || pin != fx.Pin {
			return fmt.Errorf("plugin %d (%s) is missing or has changed since you saved %q", i+1, fx.Plugin, name)
		}
		if fx.StateSHA != "" {
			if pin, err := claphost.FileSHA256(fx.statePath); err != nil || pin != fx.StateSHA {
				return fmt.Errorf("state of plugin %d is missing or changed in %q", i+1, name)
			}
		}
	}
	return nil
}

func (p *pluginPreset) applyToFreeze(opts *claphost.FreezeOptions) {
	head := p.Stages[0]
	opts.PluginPath, opts.PluginID, opts.PluginSHA256 = head.Plugin, head.ID, head.Pin
	opts.StatePath, opts.Params, opts.Automation = head.statePath, head.Params, head.Automation
	for _, fx := range p.Stages[1:] {
		if !fx.Bypass {
			opts.Inserts = append(opts.Inserts, claphost.Insert{Automation: fx.Automation, PluginPath: fx.Plugin, PluginID: fx.ID, PluginSHA256: fx.Pin, StatePath: fx.statePath, Params: fx.Params})
		}
	}
}

func (p *pluginPreset) restore(ctx context.Context, head *clap.Slot) error {
	for i, fx := range p.Stages {
		device := head
		if i > 0 {
			desc, err := inspectInsert(fx.Plugin, fx.ID)
			if err != nil {
				return err
			}
			id, err := head.AddPinnedInsert(ctx, fx.Plugin, desc, nil, fx.Pin)
			if err != nil {
				return err
			}
			device = head.Inserts()[i-1].Slot
			if fx.Bypass {
				if err := head.BypassInsert(id, true); err != nil {
					return err
				}
			}
		}
		if device.Info().PluginSHA256 != fx.Pin {
			return fmt.Errorf("plugin %d changed while opening the preset", i+1)
		}
		if fx.statePath != "" {
			blob, err := os.ReadFile(fx.statePath)
			if err != nil {
				return err
			}
			if fmt.Sprintf("%x", sha256.Sum256(blob)) != fx.StateSHA {
				return fmt.Errorf("state of plugin %d changed while loading", i+1)
			}
			if err := device.LoadState(blob); err != nil {
				return fmt.Errorf("restore plugin %d: %w", i+1, err)
			}
		}
		for _, param := range fx.Params {
			id, err := strconv.ParseUint(param.ID, 10, 32)
			if err != nil {
				return err
			}
			if err := device.SetParam(uint32(id), param.Value); err != nil {
				return err
			}
		}
		for _, lane := range fx.Automation {
			if err := device.SetAutomation(lane); err != nil {
				return fmt.Errorf("restore automation for plugin %d: %w", i+1, err)
			}
		}
	}
	return nil
}
