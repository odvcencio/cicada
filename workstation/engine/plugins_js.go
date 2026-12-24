//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
	"m31labs.dev/gosx/signal"
)

type clapDiscoveredPlugin struct {
	Format string `json:"format"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bundle string `json:"bundle"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type clapParameterInfo struct {
	Automatable bool    `json:"is_automatable"`
	ID          uint32  `json:"id"`
	Name        string  `json:"name"`
	Module      string  `json:"module"`
	Min         float64 `json:"min"`
	Max         float64 `json:"max"`
	Default     float64 `json:"default"`
	Value       float64 `json:"value"`
	Display     string  `json:"display"`
	Stepped     bool    `json:"is_stepped"`
	Hidden      bool    `json:"is_hidden"`
	ReadOnly    bool    `json:"is_readonly"`
	Enum        bool    `json:"is_enum"`
}

type clapDescriptor struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Vendor     string              `json:"vendor"`
	Version    string              `json:"version"`
	Features   []string            `json:"features"`
	Parameters []clapParameterInfo `json:"parameters"`
}

type clapFrozenTrack struct {
	SourceTrack string `json:"source_track"`
	FrozenTrack string `json:"frozen_track"`
	Mode        string `json:"mode"`
	Plugin      string `json:"plugin"`
	PluginID    string `json:"plugin_id"`
}

type clapLiveSlot struct {
	Automation []pluginLane        `json:"automation"`
	Inserts    []liveInsert        `json:"inserts"`
	Latency    uint32              `json:"latency_frames"`
	Generation uint64              `json:"generation"`
	Track      string              `json:"track"`
	Mode       string              `json:"mode"`
	Plugin     string              `json:"plugin"`
	PluginID   string              `json:"plugin_id"`
	PluginName string              `json:"plugin_name"`
	Active     bool                `json:"active"`
	Bypass     bool                `json:"bypass"`
	State      string              `json:"state"`
	CrashCount uint64              `json:"crash_count"`
	LastError  string              `json:"last_error"`
	Parameters []clapParameterInfo `json:"parameters"`
}

type clapStateResponse struct {
	Presets         []string                   `json:"presets"`
	Plugins         []clapDiscoveredPlugin     `json:"plugins"`
	FrozenTracks    map[string]clapFrozenTrack `json:"frozen_tracks"`
	LiveSlots       map[string]clapLiveSlot    `json:"live_slots"`
	WorkerAvailable bool                       `json:"worker_available"`
	WorkerError     string                     `json:"worker_error"`
	Revision        string                     `json:"revision"`
}

type clapInspectResponse struct {
	Plugin     string              `json:"plugin"`
	PluginID   string              `json:"plugin_id"`
	Plugins    []clapDescriptor    `json:"plugins"`
	Parameters []clapParameterInfo `json:"parameters"`
}

type clapParamOverride struct {
	ID    string  `json:"id"`
	Value float64 `json:"value"`
}

type pluginControl struct {
	generation, insert uint64
	param              uint32
}

type pluginsUI struct {
	lane     *laneEditor
	presets  []string
	insertID uint64
	pending  map[pluginControl]float64
	ctx      context.Context
	cancel   context.CancelFunc
	closed   atomic.Bool
	eb       eventBinder

	rack   js.Value
	track  string
	csrf   string
	origin string

	mu           sync.Mutex
	plugins      []clapDiscoveredPlugin
	selectedPath string
	selectedID   string
	mode         string
	params       []clapParameterInfo
	paramValues  map[uint32]float64
	liveSlot     *clapLiveSlot
	frozen       *clapFrozenTrack
	workerOK     bool
	workerErr    string
	busy         bool

	inspectSeq atomic.Uint64
	stopWatch  func()
}

func mountPlugins(host enginewasm.Context) (enginewasm.Handle, error) {
	ctx, cancel := context.WithCancel(context.Background())
	mount := host.Mount()
	if !workspacePresent(mount) {
		cancel()
		return nil, fmt.Errorf("plugin rack mount is missing")
	}
	rack := elClosest(mount, "[data-clap-rack]")
	if !workspacePresent(rack) {
		cancel()
		return nil, fmt.Errorf("plugin rack container is missing")
	}
	var props struct {
		CSRF  string `json:"csrf"`
		Track string `json:"track"`
	}
	_ = host.DecodeProps(&props)
	track := props.Track
	if track == "" {
		track = workspaceAttr(rack, "data-clap-track")
	}
	csrf := props.CSRF
	if csrf == "" {
		csrf = workspaceAttr(rack, "data-clap-csrf")
	}
	u := &pluginsUI{
		pending:     make(map[pluginControl]float64),
		ctx:         ctx,
		cancel:      cancel,
		rack:        rack,
		track:       track,
		csrf:        csrf,
		origin:      js.Global().Get("location").Get("origin").String(),
		mode:        "effect",
		paramValues: make(map[uint32]float64),
		workerOK:    true,
	}
	u.bind()
	// The mount contains only the fallback for browsers without WebAssembly.
	mount.Set("hidden", true)
	lastSeq := confirmedWorkspaceVersion.Get().Seq
	u.stopWatch = signal.Watch(func() {
		ver := confirmedWorkspaceVersion.Get()
		if ver.Seq != lastSeq && !u.closed.Load() {
			lastSeq = ver.Seq
			go u.loadState()
		}
	}).Dispose
	go u.loadState()
	return enginewasm.HandleFunc(u.dispose), nil
}

func (u *pluginsUI) dispose() {
	if u.closed.Swap(true) {
		return
	}
	u.cancel()
	if u.stopWatch != nil {
		u.stopWatch()
	}
	u.eb.releaseAll()
}

func (u *pluginsUI) field(name string) js.Value {
	return u.rack.Call("querySelector", `[data-clap-field="`+name+`"]`)
}

func (u *pluginsUI) actionBtn(name string) js.Value {
	return u.rack.Call("querySelector", `[data-clap-action="`+name+`"]`)
}

func (u *pluginsUI) statusNode() js.Value {
	return u.rack.Call("querySelector", "[data-clap-status]")
}

func (u *pluginsUI) setStatus(msg string, isErr bool) {
	if u.closed.Load() || !u.rack.Get("isConnected").Bool() {
		return
	}
	setStatusNode(u.statusNode(), msg, isErr)
}

func (u *pluginsUI) currentRevision() (string, string, string) {
	v := engineVersion(u.rack, confirmedWorkspaceVersion.Get())
	rev := v.Revision
	srcRev := v.SourceRevision
	generation := v.Generation
	if rev == "" {
		rev = workspaceAttr(u.rack, "data-clap-revision")
	}
	if srcRev == "" {
		srcRev = workspaceAttr(u.rack, "data-clap-source-revision")
	}
	if generation == "" {
		generation = workspaceAttr(u.rack, "data-clap-generation")
	}
	return rev, srcRev, generation
}

func (u *pluginsUI) bind() {
	u.bindLane()
	u.eb.on(u.rack, "click", func(e js.Value) {
		btn := elClosest(e.Get("target"), "[data-clap-action]")
		if !workspacePresent(btn) || !u.rack.Call("contains", btn).Bool() {
			return
		}
		e.Call("preventDefault")
		action := workspaceAttr(btn, "data-clap-action")
		switch action {
		case "automate":
			u.openLane(btn)
		case "lane-apply", "lane-clear", "lane-cancel", "lane-add", "lane-remove":
			u.laneAction(action)
		case "load-preset", "save-preset":
			go u.presetAction(action)
		case "select-insert":
			u.focusStage(btn)
		case "add-insert", "remove-insert", "earlier", "later", "bypass-insert", "restart-insert":
			go u.editChain(action)
		case "refresh", "refresh-live":
			go u.loadState()
		case "inspect":
			path := u.selectedPluginPath()
			if path == "" {
				u.setStatus("Choose a plugin or enter the path to its file or bundle.", true)
				return
			}
			go u.inspectPlugin(path, "")
		case "toggle-live":
			go u.toggleLive()
		case "toggle-bypass":
			go u.toggleBypass()
		case "test-note":
			go u.triggerTestNote()
		case "restart":
			go u.restartWorker()
		case "freeze":
			go u.freezeTrack()
		case "unfreeze":
			go u.unfreezeTrack()
		}
	})

	u.eb.on(u.rack, "change", func(e js.Value) {
		target := e.Get("target")
		if elMatches(target, `[data-clap-field="insert"]`) {
			u.clearInsertClass()
			u.field("insert-path").Set("hidden", target.Get("value").String() != "custom")
			return
		}
		if elMatches(target, `[data-clap-field="plugin"]`) {
			path := target.Get("value").String()
			u.resetSelection()
			if cp := u.field("custom-path"); workspacePresent(cp) {
				cp.Set("value", "")
			}
			if path != "" {
				go u.inspectPlugin(path, "")
			}
			return
		}
		if elMatches(target, `[data-clap-field="class"]`) {
			go u.inspectPlugin(u.selectedPluginPath(), target.Get("value").String())
			return
		}
		if elMatches(target, `[data-clap-field="mode"]`) {
			u.mu.Lock()
			u.mode = target.Get("value").String()
			u.mu.Unlock()
			u.renderControls()
			return
		}
		if elMatches(target, `[data-clap-param-num]`) {
			u.handleParamInput(target, true)
		}
	})

	u.eb.on(u.rack, "input", func(e js.Value) {
		target := e.Get("target")
		if elMatches(target, `[data-clap-field="insert-path"]`) {
			u.clearInsertClass()
			return
		}
		if elMatches(target, `[data-clap-field="custom-path"]`) {
			u.field("plugin").Set("value", "")
			u.resetSelection()
			return
		}
		if elMatches(target, `[data-clap-param-range]`) {
			u.handleParamInput(target, false)
		}
	})
}

func (u *pluginsUI) selectedPluginPath() string {
	if cp := u.field("custom-path"); workspacePresent(cp) {
		if v := strings.TrimSpace(cp.Get("value").String()); v != "" {
			return v
		}
	}
	if sel := u.field("plugin"); workspacePresent(sel) {
		if v := strings.TrimSpace(sel.Get("value").String()); v != "" {
			return v
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.selectedPath
}

func (u *pluginsUI) handleParamInput(input js.Value, fromNumber bool) {
	attr := "data-clap-param-range"
	if fromNumber {
		attr = "data-clap-param-num"
	}
	rawID := workspaceAttr(input, attr)
	pid64, err := strconv.ParseUint(rawID, 10, 32)
	if err != nil {
		return
	}
	pid := uint32(pid64)
	val, err := strconv.ParseFloat(input.Get("value").String(), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return
	}

	u.mu.Lock()
	key := pluginControl{insert: u.insertID, param: pid}
	if fx := u.focusedEffect(); fx != nil {
		for i, p := range fx.Parameters {
			if p.ID == pid {
				fx.Parameters[i].Value = val
				break
			}
		}
	} else {
		u.paramValues[pid] = val
	}
	isLive := u.liveSlot != nil && u.liveSlot.State == "ready"
	sending := false
	if isLive {
		key.generation = u.liveSlot.Generation
		_, sending = u.pending[key]
		u.pending[key] = val
	}
	u.mu.Unlock()

	// Sync paired slider/number input.
	otherSel := fmt.Sprintf(`[data-clap-param-num="%d"]`, pid)
	if fromNumber {
		otherSel = fmt.Sprintf(`[data-clap-param-range="%d"]`, pid)
	}
	if paired := u.rack.Call("querySelector", otherSel); workspacePresent(paired) {
		paired.Set("value", strconv.FormatFloat(val, 'g', -1, 64))
	}

	if !isLive || sending {
		return
	}
	// Coalesce only edits to this control on this particular instance.
	// Keep freeze disabled until the worker acknowledges the last change.
	u.actionBtn("freeze").Set("disabled", true)
	go func() {
		for {
			select {
			case <-u.ctx.Done():
				return
			case <-time.After(16 * time.Millisecond):
			}
			u.mu.Lock()
			next := u.pending[key]
			u.mu.Unlock()
			u.sendPreviewParam(key, next)
			u.mu.Lock()
			done := u.pending[key] == next
			if done {
				delete(u.pending, key)
			}
			u.mu.Unlock()
			if done {
				u.renderControls()
				return
			}
		}
	}()
}

func (u *pluginsUI) postJSON(path string, body any, timeout time.Duration) (int, []byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req := nativeRequest{
		Method: methodPost,
		Path:   path,
		Body:   payload,
		Headers: map[string]string{
			"Content-Type": "application/json",
			"Accept":       "application/json",
			"X-CSRF-Token": u.csrf,
		},
		Timeout: timeout,
		Limit:   8 << 20,
	}
	resp, err := req.send(u.ctx, nativeFetch, u.origin)
	if err != nil {
		return 0, nil, err
	}
	return resp.Status, resp.Body, nil
}

func decodeAPIError(body []byte, fallback string) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	return fallback
}

func (u *pluginsUI) loadState() {
	req := nativeRequest{
		Method:  methodGet,
		Path:    "/api/plugins",
		Headers: map[string]string{"Accept": "application/json"},
		Timeout: 10 * time.Second,
		Limit:   8 << 20,
	}
	resp, err := req.send(u.ctx, nativeFetch, u.origin)
	if err != nil {
		if u.ctx.Err() == nil {
			u.setStatus("Could not load plugins: "+err.Error(), true)
		}
		return
	}
	if resp.Status != statusOK {
		u.setStatus(decodeAPIError(resp.Body, "Could not list plugins."), true)
		return
	}
	var st clapStateResponse
	if err := json.Unmarshal(resp.Body, &st); err != nil {
		u.setStatus("Invalid plugin catalog response.", true)
		return
	}

	u.mu.Lock()
	u.plugins = st.Plugins
	u.presets = st.Presets
	u.workerOK = st.WorkerAvailable
	u.workerErr = st.WorkerError
	if f, ok := st.FrozenTracks[u.track]; ok {
		cp := f
		u.frozen = &cp
	} else {
		u.frozen = nil
	}
	if l, ok := st.LiveSlots[u.track]; ok {
		cp := l
		u.liveSlot = &cp
		u.selectedPath = cp.Plugin
		u.selectedID = cp.PluginID
		u.mode = cp.Mode
		u.params = cp.Parameters
		u.paramValues = make(map[uint32]float64)
	} else {
		u.liveSlot = nil
	}
	u.mu.Unlock()

	if st.Revision != "" {
		domSet(u.rack, "data-clap-revision", st.Revision)
	}
	u.renderPluginOptions()
	u.renderPresetOptions("")
	u.renderControls()
	u.renderParams()

	if !st.WorkerAvailable && st.WorkerError != "" {
		u.setStatus(st.WorkerError, true)
		return
	}
	if u.liveSlot != nil {
		for _, fx := range u.liveSlot.Inserts {
			if fx.State == "crashed" {
				u.setStatus(fx.Name+" stopped. Select it to restart or bypass it.", true)
				return
			}
		}
		if u.liveSlot.State == "crashed" {
			u.setStatus("Plugin worker crashed: "+u.liveSlot.LastError, true)
		} else {
			u.setStatus(fmt.Sprintf("Live %s preview active (%s).", u.liveSlot.Mode, u.liveSlot.PluginName), false)
		}
		return
	}
	if len(st.Plugins) == 0 {
		u.setStatus("No plugins found. Enter a plugin path to inspect it.", false)
		return
	}
	u.setStatus(fmt.Sprintf("Found %d %s.", len(st.Plugins), map[bool]string{true: "plugin", false: "plugins"}[len(st.Plugins) == 1]), false)
}

func (u *pluginsUI) resetSelection() {
	u.inspectSeq.Add(1)
	u.mu.Lock()
	u.selectedPath, u.selectedID = "", ""
	u.params = nil
	u.paramValues = make(map[uint32]float64)
	u.mu.Unlock()
	u.rack.Call("querySelector", "[data-plugin-classes]").Set("hidden", true)
	u.renderParams()
	u.renderControls()
}

func (u *pluginsUI) inspectPlugin(path, id string) {
	u.resetSelection()
	seq := u.inspectSeq.Load()
	u.setStatus("Inspecting "+path+"…", false)
	status, body, err := u.postJSON("/api/plugins/inspect", map[string]any{
		"plugin": path,
		"id":     id,
	}, 20*time.Second)
	if seq != u.inspectSeq.Load() || u.closed.Load() {
		return
	}
	if err != nil {
		if u.ctx.Err() == nil {
			u.setStatus("Inspect failed: "+err.Error(), true)
		}
		return
	}
	if status != statusOK {
		u.setStatus(decodeAPIError(body, "Inspect failed."), true)
		return
	}
	var insp clapInspectResponse
	if err := json.Unmarshal(body, &insp); err != nil {
		u.setStatus("Could not parse inspect response.", true)
		return
	}
	if len(insp.Plugins) == 0 {
		u.setStatus("This file contains no audio plugins.", true)
		return
	}
	desc := insp.Plugins[0]
	rows := make([][2]string, 0, len(insp.Plugins))
	for _, p := range insp.Plugins {
		rows = append(rows, [2]string{p.ID, p.Name})
		if p.ID == insp.PluginID {
			desc = p
		}
	}
	u.rack.Call("querySelector", "[data-plugin-classes]").Set("hidden", len(rows) < 2)
	if len(rows) > 1 && insp.PluginID == "" {
		rows = append([][2]string{{"", "Choose a plugin…"}}, rows...)
		setSelectOptions(u.field("class"), rows, "", "")
		u.setStatus(fmt.Sprintf("Choose one of %d plugins in this bundle.", len(insp.Plugins)), false)
		return
	}
	setSelectOptions(u.field("class"), rows, desc.ID, "")
	chosenID := desc.ID
	params := desc.Parameters
	mode := "instrument"
	for _, feat := range desc.Features {
		if feat == "audio-effect" {
			mode = "effect"
		}
	}
	visible := 0
	for _, p := range params {
		if !p.Hidden {
			visible++
		}
	}

	u.mu.Lock()
	u.selectedPath = insp.Plugin
	u.selectedID = chosenID
	u.mode = mode
	u.params = params
	u.mu.Unlock()

	if sel := u.field("mode"); workspacePresent(sel) {
		sel.Set("value", mode)
	}
	u.renderParams()
	u.renderControls()
	u.setStatus(fmt.Sprintf("%s · %s · %d controls", desc.Name, desc.Vendor, visible), false)
}

func (u *pluginsUI) toggleLive() {
	u.mu.Lock()
	live := u.liveSlot != nil
	var edits []map[string]any
	for pid, val := range u.paramValues {
		edits = append(edits, map[string]any{"id": pid, "value": val})
	}
	path := u.selectedPath
	id := u.selectedID
	mode := u.mode
	u.mu.Unlock()
	if path == "" {
		path = u.selectedPluginPath()
	}

	if live {
		u.setStatus("Stopping live preview…", false)
		status, body, err := u.postJSON("/api/plugins/preview", map[string]any{
			"action": "disable",
			"track":  u.track,
		}, 10*time.Second)
		if err != nil {
			u.setStatus("Stop preview failed: "+err.Error(), true)
			return
		}
		if status != statusOK {
			u.setStatus(decodeAPIError(body, "Stop preview failed."), true)
			return
		}
		u.mu.Lock()
		u.liveSlot = nil
		u.insertID = 0
		u.mu.Unlock()
		u.renderParams()
		u.renderControls()
		u.setStatus("Live preview stopped.", false)
		return
	}

	if path == "" {
		u.setStatus("Choose or enter a plugin path first.", true)
		return
	}
	u.setStatus("Starting live preview…", false)
	status, body, err := u.postJSON("/api/plugins/preview", map[string]any{
		"action": "enable",
		"params": edits,
		"track":  u.track,
		"plugin": path,
		"id":     id,
		"mode":   mode,
	}, 20*time.Second)
	if err != nil {
		u.setStatus("Live preview failed: "+err.Error(), true)
		return
	}
	if status != statusOK {
		u.setStatus(decodeAPIError(body, "Live preview failed."), true)
		return
	}
	var res struct {
		LiveSlots map[string]clapLiveSlot `json:"live_slots"`
	}
	_ = json.Unmarshal(body, &res)
	u.mu.Lock()
	if slot, ok := res.LiveSlots[u.track]; ok {
		cp := slot
		u.liveSlot = &cp
		u.selectedPath = cp.Plugin
		u.selectedID = cp.PluginID
		u.mode = cp.Mode
		u.params = cp.Parameters
	}
	u.mu.Unlock()
	u.renderParams()
	u.renderControls()
	u.setStatus("Live preview active on "+u.track+".", false)
}

func (u *pluginsUI) sendPreviewParam(key pluginControl, val float64) {
	status, body, err := u.postJSON("/api/plugins/preview", map[string]any{
		"action":          "set_param",
		"track":           u.track,
		"param_id":        key.param,
		"insert_id":       key.insert,
		"slot_generation": key.generation,
		"value":           val,
	}, 5*time.Second)
	if err != nil {
		return
	}
	if status != statusOK {
		msg := decodeAPIError(body, "Parameter update failed.")
		u.setStatus(msg, true)
		go u.loadState()
	}
}

func (u *pluginsUI) toggleBypass() {
	u.mu.Lock()
	if u.liveSlot == nil {
		u.mu.Unlock()
		return
	}
	nextBypass := !u.liveSlot.Bypass
	u.mu.Unlock()

	status, body, err := u.postJSON("/api/plugins/preview", map[string]any{
		"action": "bypass",
		"track":  u.track,
		"bypass": nextBypass,
	}, 5*time.Second)
	if err != nil || status != statusOK {
		u.setStatus(decodeAPIError(body, "Bypass failed."), true)
		return
	}
	u.mu.Lock()
	if u.liveSlot != nil {
		u.liveSlot.Bypass = nextBypass
	}
	u.mu.Unlock()
	u.renderControls()
}

func (u *pluginsUI) triggerTestNote() {
	_, _, _ = u.postJSON("/api/plugins/preview", map[string]any{
		"action":   "note",
		"track":    u.track,
		"note":     60,
		"velocity": 100,
		"on":       true,
	}, 5*time.Second)
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-u.ctx.Done():
		return
	case <-timer.C:
	}
	_, _, _ = u.postJSON("/api/plugins/preview", map[string]any{
		"action":   "note",
		"track":    u.track,
		"note":     60,
		"velocity": 0,
		"on":       false,
	}, 5*time.Second)
}

func (u *pluginsUI) restartWorker() {
	u.setStatus("Restarting plugin worker…", false)
	status, body, err := u.postJSON("/api/plugins/preview", map[string]any{
		"action": "restart",
		"track":  u.track,
	}, 15*time.Second)
	if err != nil || status != statusOK {
		u.setStatus(decodeAPIError(body, "Worker restart failed."), true)
		return
	}
	go u.loadState()
}

func (u *pluginsUI) freezeTrack() {
	path := u.selectedPluginPath()
	if path == "" {
		u.setStatus("Choose a plugin before freezing.", true)
		return
	}
	rev, srcRev, generation := u.currentRevision()
	u.mu.Lock()
	id := u.selectedID
	mode := u.mode
	// Only edited controls belong in the override list. A VST3 synth can
	// expose thousands of hidden MIDI controls and a live slot already has state.
	overrides := make([]clapParamOverride, 0, len(u.paramValues))
	for _, p := range u.params {
		if p.ReadOnly {
			continue
		}
		if v, ok := u.paramValues[p.ID]; ok {
			overrides = append(overrides, clapParamOverride{ID: strconv.FormatUint(uint64(p.ID), 10), Value: v})
		}
	}
	u.mu.Unlock()

	// A successful freeze saves these controls. Acknowledge only the values
	// we sent so Studio can refresh the score revision without losing edits
	// made during the render or drafts elsewhere in the workspace.
	controls := u.rack.Call("querySelector", "[data-clap-params]")
	submitted := make(map[string]string, len(overrides)*2)
	for _, override := range overrides {
		for _, kind := range []string{"range", "num"} {
			key := "plugin-" + kind + "-" + override.ID
			if input := controls.Call("querySelector", `[name="`+key+`"]`); workspacePresent(input) {
				submitted[key] = controlValue(input)
			}
		}
	}
	u.setStatus("Freezing "+u.track+" with plugin…", false)
	status, body, err := u.postJSON("/api/plugins/freeze", map[string]any{
		"revision":        rev,
		"source_revision": srcRev,
		"generation":      generation,
		"track":           u.track,
		"plugin":          path,
		"id":              id,
		"mode":            mode,
		"params":          overrides,
		"write":           true,
	}, 2*time.Minute)
	if err != nil {
		u.setStatus("Freeze failed: "+err.Error(), true)
		return
	}
	if status != statusOK {
		u.setStatus(decodeAPIError(body, "Freeze failed."), true)
		return
	}
	acknowledgeSubmitted(controls, submitted)
	u.setStatus("Frozen "+u.track+". Use Undo to restore.", false)
	// The confirmed version watcher will load the new rack after the
	// workspace refresh. Don't offer Unfreeze with the old revision.
	workspaceRefreshRequested.Update(func(n uint64) uint64 { return n + 1 })
}

func (u *pluginsUI) unfreezeTrack() {
	rev, srcRev, generation := u.currentRevision()
	u.setStatus("Unfreezing "+u.track+"…", false)
	status, body, err := u.postJSON("/api/plugins/unfreeze", map[string]any{
		"revision":        rev,
		"source_revision": srcRev,
		"generation":      generation,
		"track":           u.track,
		"write":           true,
	}, 30*time.Second)
	if err != nil {
		u.setStatus("Unfreeze failed: "+err.Error(), true)
		return
	}
	if status != statusOK {
		u.setStatus(decodeAPIError(body, "Unfreeze failed."), true)
		return
	}
	u.setStatus("Unfroze "+u.track+".", false)
	workspaceRefreshRequested.Update(func(n uint64) uint64 { return n + 1 })
}

func (u *pluginsUI) renderPluginOptions() {
	if u.closed.Load() || !u.rack.Get("isConnected").Bool() {
		return
	}
	sel := u.field("plugin")
	if !workspacePresent(sel) {
		return
	}
	u.mu.Lock()
	rows := make([][2]string, 0, len(u.plugins)+1)
	rows = append(rows, [2]string{"", "Choose a plugin…"})
	for _, p := range u.plugins {
		rows = append(rows, [2]string{p.Path, p.Name + " (" + strings.ToUpper(p.Format) + ")"})
	}
	selected := u.selectedPath
	u.mu.Unlock()
	setSelectOptions(sel, rows, selected, "Choose a plugin…")
	rows[0][1] = "Choose an effect…"
	rows = append(rows, [2]string{"custom", "Enter a path…"})
	insert := u.field("insert")
	setSelectOptions(insert, rows, insert.Get("value").String(), "Choose an effect…")
}

func (u *pluginsUI) renderParams() {
	if u.closed.Load() || !u.rack.Get("isConnected").Bool() {
		return
	}
	container := u.rack.Call("querySelector", "[data-clap-params]")
	if !workspacePresent(container) {
		return
	}
	doc := js.Global().Get("document")
	u.mu.Lock()
	live := u.liveSlot
	var lanes []pluginLane
	if live != nil {
		lanes = live.Automation
	}
	params := append([]clapParameterInfo(nil), u.params...)
	vals := make(map[uint32]float64, len(u.paramValues))
	if fx := u.focusedEffect(); fx != nil {
		lanes = fx.Automation
		params = append([]clapParameterInfo(nil), fx.Parameters...)
	} else {
		for k, v := range u.paramValues {
			vals[k] = v
		}
	}
	u.mu.Unlock()

	if u.lane != nil && (live == nil || u.lane.key.generation != live.Generation || u.lane.key.insert != u.insertID) {
		u.endLane()
	}
	if len(params) == 0 {
		container.Call("replaceChildren")
		return
	}
	nodes := make([]any, 0, len(params))
	for _, p := range params {
		if p.Hidden {
			continue
		}
		val := p.Value
		if v, ok := vals[p.ID]; ok {
			val = v
		}
		title := p.Name
		if p.Module != "" {
			title = p.Module + " / " + p.Name
		}
		step := "any"
		if p.Stepped || p.Enum {
			step = "1"
		} else if p.Max > p.Min {
			step = strconv.FormatFloat((p.Max-p.Min)/200.0, 'g', 4, 64)
		}
		idStr := strconv.FormatUint(uint64(p.ID), 10)
		valStr := strconv.FormatFloat(val, 'g', 6, 64)

		row := createEl(doc, "div", "")
		row.Set("className", "mixer-control")

		label := createEl(doc, "label", "")
		label.Set("className", "field")
		span := createEl(doc, "span", title)
		rangeEl := createEl(doc, "input", "")
		rangeEl.Set("type", "range")
		rangeEl.Set("name", "plugin-range-"+idStr)
		rangeEl.Set("min", strconv.FormatFloat(p.Min, 'g', -1, 64))
		rangeEl.Set("max", strconv.FormatFloat(p.Max, 'g', -1, 64))
		rangeEl.Set("step", step)
		rangeEl.Set("value", valStr)
		domSet(rangeEl, "data-clap-param-range", idStr)
		domSet(rangeEl, "aria-label", title)
		if p.ReadOnly {
			rangeEl.Set("disabled", true)
		}

		numEl := createEl(doc, "input", "")
		numEl.Set("type", "number")
		numEl.Set("name", "plugin-num-"+idStr)
		numEl.Set("min", strconv.FormatFloat(p.Min, 'g', -1, 64))
		numEl.Set("max", strconv.FormatFloat(p.Max, 'g', -1, 64))
		numEl.Set("step", step)
		numEl.Set("value", valStr)
		domSet(numEl, "data-clap-param-num", idStr)
		domSet(numEl, "aria-label", title+" value")
		if p.ReadOnly {
			numEl.Set("disabled", true)
		}

		if u.insertID != 0 {
			domSet(rangeEl, "data-studio-view-control", "")
			domSet(numEl, "data-studio-view-control", "")
		}
		label.Call("append", span, rangeEl, numEl)
		row.Call("append", label)
		if live != nil && p.Automatable && !p.ReadOnly && p.Max > p.Min {
			btn := createEl(doc, "button", "Automate")
			btn.Set("type", "button")
			domSet(btn, "data-clap-action", "automate")
			domSet(btn, "data-lane-id", idStr)
			domSet(btn, "aria-label", "Automate "+title)
			for _, lane := range lanes {
				if lane.ParamID == p.ID {
					btn.Set("textContent", fmt.Sprintf("Edit · %d", len(lane.Points)))
					domSet(btn, "data-has-lane", "")
					numEl.Set("disabled", true)
					rangeEl.Set("disabled", true)
					break
				}
			}
			row.Get("classList").Call("add", "lane-control")
			row.Call("append", btn)
		}
		nodes = append(nodes, row)
	}
	container.Call("replaceChildren", nodes...)
}

func (u *pluginsUI) renderControls() {
	if u.closed.Load() || !u.rack.Get("isConnected").Bool() {
		return
	}
	u.mu.Lock()
	live := u.liveSlot
	frozen := u.frozen
	mode := u.mode
	ready := u.selectedID != "" && u.workerOK && len(u.pending) == 0 && !u.busy
	u.mu.Unlock()
	u.renderChain(live)
	u.actionBtn("refresh-live").Set("hidden", live == nil)
	u.rack.Call("querySelector", "[data-preset-load]").Set("hidden", live != nil || len(u.presets) == 0)
	u.rack.Call("querySelector", "[data-clap-preset-save]").Set("hidden", live == nil)
	u.actionBtn("load-preset").Set("disabled", u.busy || !u.workerOK)
	u.actionBtn("save-preset").Set("disabled", !ready)

	for _, field := range []string{"plugin", "class", "custom-path", "mode"} {
		u.field(field).Set("disabled", live != nil)
	}
	u.actionBtn("inspect").Set("disabled", live != nil)
	if sel := u.field("mode"); workspacePresent(sel) {
		sel.Set("value", mode)
	}
	if liveBtn := u.actionBtn("toggle-live"); workspacePresent(liveBtn) {
		active := live != nil
		liveBtn.Set("disabled", u.busy || (!active && !ready))
		domSet(liveBtn, "aria-pressed", strconv.FormatBool(active))
		if active {
			liveBtn.Set("textContent", "Stop preview")
		} else {
			liveBtn.Set("textContent", "Live preview")
		}
	}
	if bypassBtn := u.actionBtn("toggle-bypass"); workspacePresent(bypassBtn) {
		bypassBtn.Set("hidden", live == nil)
		if live != nil {
			domSet(bypassBtn, "aria-pressed", strconv.FormatBool(live.Bypass))
		}
	}
	if noteBtn := u.actionBtn("test-note"); workspacePresent(noteBtn) {
		noteBtn.Set("hidden", live == nil || mode != "instrument")
	}
	if restartBtn := u.actionBtn("restart"); workspacePresent(restartBtn) {
		restartBtn.Set("hidden", live == nil || live.State != "crashed")
	}
	if freezeBtn := u.actionBtn("freeze"); workspacePresent(freezeBtn) {
		freezeBtn.Set("disabled", frozen != nil || !ready)
		if live != nil && len(live.Inserts) > 0 {
			freezeBtn.Set("textContent", "Freeze chain")
		} else {
			freezeBtn.Set("textContent", "Freeze")
		}
	}
	if unfreezeBtn := u.actionBtn("unfreeze"); workspacePresent(unfreezeBtn) {
		unfreezeBtn.Set("hidden", frozen == nil)
	}
	if frozenInfo := u.rack.Call("querySelector", "[data-clap-frozen-info]"); workspacePresent(frozenInfo) {
		if frozen != nil {
			frozenInfo.Set("hidden", false)
			frozenInfo.Set("textContent", fmt.Sprintf("Frozen on %s (%s).", frozen.FrozenTrack, frozen.Mode))
		} else {
			frozenInfo.Set("hidden", true)
			frozenInfo.Set("textContent", "")
		}
	}
}
