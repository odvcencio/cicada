package main

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/project"
)

// A non-default choice refers to a catalog key, never a path in the file.
type rackChoice struct {
	PluginKey string `json:"plugin_key,omitempty"`
	PluginID  string `json:"plugin_id,omitempty"`
	Policy    string `json:"policy,omitempty"`
}

type rackMatch struct {
	Stage     int           `json:"stage"`
	Source    rackIdentity  `json:"source"`
	Status    string        `json:"status"`
	Ready     bool          `json:"ready"`
	Installed *rackIdentity `json:"installed,omitempty"`
	PluginKey string        `json:"plugin_key,omitempty"`
	Policy    string        `json:"policy,omitempty"`
	Message   string        `json:"message,omitempty"`
}

type rackPlan struct {
	ID               string      `json:"plan_id"`
	OS               string      `json:"os"`
	Arch             string      `json:"arch"`
	Mode             string      `json:"mode"`
	Ready            bool        `json:"ready"`
	Stages           []rackMatch `json:"stages"`
	MissingMacros    []string    `json:"missing_macros,omitempty"`
	Replace          bool        `json:"replace_required"`
	ReplacedBindings int         `json:"replaced_bindings"`

	rack          *sessionRack
	states        map[string][]byte
	bindings      []savedBinding
	priorBindings string
}

func (m *studioPluginManager) findRackPlugin(src rackIdentity, choice rackChoice) (claphost.DiscoveredPlugin, string) {
	if choice.PluginKey != "" {
		plugin, ok := m.catalogPlugin(choice.PluginKey)
		if !ok {
			return plugin, "plugin_changed"
		}
		return plugin, ""
	}
	found, err := studioCatalog(src.Module)
	if err != nil {
		return claphost.DiscoveredPlugin{}, "catalog_unavailable"
	}
	var matches, exact []claphost.DiscoveredPlugin
	for _, plugin := range found {
		if !strings.EqualFold(plugin.Name, src.Module) || plugin.Format != src.Format {
			continue
		}
		matches = append(matches, plugin)
		if src.Pin == plugin.SHA256 {
			exact = append(exact, plugin)
		}
	}
	if len(exact) > 0 {
		matches = exact
	}
	if len(matches) == 0 {
		return claphost.DiscoveredPlugin{}, "missing"
	}
	if len(matches) > 1 {
		return claphost.DiscoveredPlugin{}, "ambiguous"
	}
	plugin := matches[0]
	m.mu.Lock()
	if m.catalog == nil {
		m.catalog = map[string]claphost.DiscoveredPlugin{}
	}
	m.catalog[pluginKey(plugin)] = plugin
	m.mu.Unlock()
	return plugin, ""
}

// A plugin class ID can be shared by distinct products, even in the
// same release. A platform match needs the product and vendor as well.
func (d *rackFile) compare(src, dst rackIdentity) string {
	switch {
	case src.Format != dst.Format || src.ID != dst.ID || src.Name != dst.Name || src.Vendor != dst.Vendor && (src.Vendor != "" || src.Pin != dst.Pin):
		return "different_plugin"
	case src.Version != dst.Version && (src.Version != "" || src.Pin != dst.Pin):
		return "version_mismatch"
	case src.Pin == dst.Pin:
		return "exact"
	case src.Version == "" || dst.Version == "":
		return "version_unknown"
	case (d.OS != runtime.GOOS || d.Arch != runtime.GOARCH) && src.Vendor != "":
		return "platform_match"
	default:
		return "binary_changed"
	}
}

func (fx fileStage) checkControls(params []claphost.ParameterInfo, changed bool) error {
	byID := map[uint32]claphost.ParameterInfo{}
	for _, p := range params {
		byID[p.ID] = p
	}
	writable := func(id uint32) bool {
		p, ok := byID[id]
		name := fx.Controls[id]
		return ok && !p.Hidden && !p.ReadOnly && !p.Bypass && (name == p.Name || name == "" && !changed)
	}
	seen := map[uint32]bool{}
	for _, v := range fx.Params {
		n, err := strconv.ParseUint(v.ID, 10, 32)
		id := uint32(n)
		p := byID[id]
		if err != nil || !writable(id) || seen[id] || v.Value < p.Min || v.Value > p.Max {
			return fmt.Errorf("invalid or changed parameter %d", id)
		}
		seen[id] = true
	}
	owned := map[uint32]bool{}
	for _, lane := range fx.Automation {
		p := byID[lane.ParamID]
		if !writable(lane.ParamID) || !p.Automatable || slices.ContainsFunc(lane.Points, func(v claphost.AutomationPoint) bool { return v.Value < p.Min || v.Value > p.Max }) {
			return fmt.Errorf("incompatible automation on parameter %d", lane.ParamID)
		}
		owned[lane.ParamID] = true
	}
	for _, b := range fx.Bindings {
		p, ok := byID[b.ParamID]
		if !ok || b.Parameter != p.Name || b.Validate(p) != nil || owned[b.ParamID] {
			return fmt.Errorf("incompatible binding on parameter %d", b.ParamID)
		}
		owned[b.ParamID] = true
	}
	return nil
}

func (plan *rackPlan) resolveStage(m *studioPluginManager, d *rackFile, i int, choice rackChoice) (rackMatch, error) {
	fx := d.Stages[i]
	match := rackMatch{Stage: i, Source: fx.rackIdentity, Policy: choice.Policy}
	switch choice.Policy {
	case "skip":
		if i == 0 || choice.PluginKey != "" || choice.PluginID != "" {
			return match, errors.New("skip only an insert, without a replacement")
		}
		match.Ready, match.Status, match.Message = true, "skipped", "omit this insert and its settings"
		return match, nil
	case "", "accept", "controls_only", "reset":
		if choice.PluginKey == "" && (choice.Policy != "" || choice.PluginID != "") {
			return match, fmt.Errorf("stage %d requires a plugin_key from plugins or plan_import", i)
		}
	default:
		return match, errors.New("choose accept, controls_only, reset or skip")
	}
	plugin, status := m.findRackPlugin(fx.rackIdentity, choice)
	if status != "" {
		match.Status, match.Message = status, "use plugins and inspect_plugin to choose an installed plugin_key"
		return match, nil
	}
	match.PluginKey = pluginKey(plugin)
	id := fx.ID
	if choice.PluginID != "" {
		id = choice.PluginID
	}
	info, err := claphost.Inspect("", plugin.Path, id)
	if err != nil || info.PluginSHA256 != plugin.SHA256 {
		match.Status, match.Message = "inspect_failed", "check the plugin_id with inspect_plugin"
		return match, nil
	}
	index := slices.IndexFunc(info.Plugins, func(p claphost.PluginDescriptor) bool { return p.ID == id })
	if index < 0 {
		match.Status = "missing_class"
		return match, nil
	}
	desc := info.Plugins[index]
	installed := rackIdentity{Format: plugin.Format, Module: plugin.Name, Name: desc.Name, ID: id, Vendor: desc.Vendor, Version: desc.Version, Pin: plugin.SHA256}
	match.Installed = &installed
	feature := "audio-effect"
	if i == 0 && d.Mode == "instrument" {
		feature = "instrument"
	}
	if !slices.Contains(desc.Features, feature) {
		match.Status = "wrong_mode"
		return match, nil
	}
	match.Status = d.compare(fx.rackIdentity, installed)
	if choice.Policy == "reset" {
		match.Message = "use defaults and discard state, controls, lanes and bindings for this device"
		fx = fileStage{Bypass: fx.Bypass}
	} else {
		if match.Status == "different_plugin" {
			match.Message = "choose the original product or use reset to substitute a device"
			return match, nil
		}
		if match.Status != "exact" && match.Status != "platform_match" && choice.Policy == "" {
			match.Message = "confirm the plugin_key with accept, controls_only or reset"
			return match, nil
		}
		if err := fx.checkControls(desc.Parameters, fx.Pin != installed.Pin); err != nil {
			match.Status, match.Message = "controls_changed", err.Error()
			return match, nil
		}
		if choice.Policy == "controls_only" {
			fx.StateSHA, fx.State = "", nil
			match.Message = "discard the plugin state and keep controls, lanes and bindings"
		}
	}
	r := plan.rack
	st := presetStage{Plugin: plugin.Path, ID: id, Pin: installed.Pin, Vendor: desc.Vendor, Version: desc.Version, Bypass: fx.Bypass, Params: fx.Params, Automation: fx.Automation, StateSHA: fx.StateSHA}
	st.Controls = rackControlNames(st, desc.Parameters)
	if st.StateSHA != "" {
		plan.states[st.StateSHA] = fx.State
	}
	r.Names = append(r.Names, desc.Name)
	r.Stages = append(r.Stages, st)
	for _, b := range fx.Bindings {
		plan.bindings = append(plan.bindings, savedBinding{bindingTarget: r.target(len(r.Stages) - 1), MacroBinding: b.MacroBinding, Parameter: b.Parameter})
	}
	match.Ready = true
	return match, nil
}

func (r *sessionRack) owns(b savedBinding) bool {
	return r != nil && b.Stage >= 0 && b.Stage < len(r.Stages) && b.bindingTarget == r.target(b.Stage)
}

func planRack(m *studioPluginManager, req soundRequest, d *rackFile, prior *sessionRack, existing bindingStore, p *project.Project) (*rackPlan, error) {
	for i := range req.Resolve {
		if i < 0 || i >= len(d.Stages) {
			return nil, fmt.Errorf("stage %d is outside this rack", i)
		}
	}
	plan := &rackPlan{OS: d.OS, Arch: d.Arch, Mode: d.Mode, Ready: true, Replace: prior != nil,
		rack:   &sessionRack{Schema: sessionRackSchema, Track: req.Track, Mode: d.Mode},
		states: map[string][]byte{}, priorBindings: bindingDigest(existing)}
	for i := range d.Stages {
		match, err := plan.resolveStage(m, d, i, req.Resolve[i])
		if err != nil {
			return nil, err
		}
		plan.Stages = append(plan.Stages, match)
		plan.Ready = plan.Ready && match.Ready
	}
	if !plan.Ready {
		return plan, nil
	}
	for _, b := range plan.bindings {
		if (p.Live == nil || !slices.ContainsFunc(p.Live.Macros, func(v project.LiveMacro) bool { return v.Name == b.Macro })) && !slices.Contains(plan.MissingMacros, b.Macro) {
			plan.MissingMacros = append(plan.MissingMacros, b.Macro)
		}
	}
	for _, b := range existing.Entries {
		if prior.owns(b) || plan.rack.owns(b) {
			plan.ReplacedBindings++
			plan.Replace = true
		}
	}
	// Recompute on confirmation. Bind the selected local binaries, source
	// state, destination and current binding store to this particular plan.
	plan.ID = bindingDigest([]any{req.Revision, req.Track, req.RackID, req.Preset, req.Library, req.Resolve, bindingDigest(d), plan.priorBindings, plan})
	return plan, nil
}
