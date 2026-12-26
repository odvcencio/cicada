//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	"golang.org/x/net/html"
	"m31labs.dev/gosx/client/browser"
	"m31labs.dev/gosx/client/vm"
	enginewasm "m31labs.dev/gosx/engine/wasm"
	"m31labs.dev/gosx/signal"
)

// The workspace is a GoSX engine, using GoSX's resolved-tree differ and DOM
// patch receiver. The server remains responsible for every canonical view and
// revision check; the engine only serializes gestures and retains browser state.
type workspaceProps struct {
	ProjectRevision string `json:"projectRevision"`
	CSRF            string `json:"csrf"`
	Revision        string `json:"revision"`
	SourceRevision  string `json:"sourceRevision"`
	Generation      string `json:"generation"`
}

type workspaceProjection struct {
	ProjectRevision     string `json:"projectRevision"`
	FileRevision        string `json:"fileRevision"`
	SourceRevision      string `json:"sourceRevision"`
	Generation          string `json:"generation"`
	HTML                string `json:"html"`
	Revision            string `json:"revision"`
	Location            string `json:"location"`
	Title               string `json:"title"`
	WriteRevision       string `json:"writeRevision"`
	WriteSourceRevision string `json:"writeSourceRevision"`
	RefreshRequired     bool   `json:"refreshRequired"`
	// The /studio shell's update regions (shell_edits_js.go).
	Regions   []regionUpdate `json:"regions"`
	Unchanged []string       `json:"unchanged"`
	// Timing mirrors the server's shell timing (shellServerTiming in
	// workspace_identity.go), when the server reports one.
	Timing *shellServerTiming `json:"timing,omitempty"`
}

type workspaceControl struct {
	node      js.Value
	signature string
}

type workspaceJob struct {
	method, target, confirmed string
	confirmedSource           string
	confirmedGeneration       string
	statusGeneration          uint64
	values                    map[string]string
	form                      js.Value
	controls                  []workspaceControl
	refresh                   bool
	fragment                  string
	// A current job reads the location when it runs, not when it was queued.
	// Gestures queued before it can change the step, and a refresh built from
	// the earlier location would put that older step back in front of the user.
	current            bool
	pitchDelta         int
	pitchOffset        int // Focused voice's offset from the step's first pitch.
	focusRow           string
	focusStep          string
	pendingCell        js.Value
	placementSelection string
	layoutGeneration   string // the desktop layout last recalled when this edit was sent
	// The /studio shell's update regions this job names ("id:digest,…"), and a
	// context that lets an edit cancel a background read of stale regions.
	regions string
	ctx     context.Context
	// hold is the submit a shell region read releases; then runs after the
	// read with its outcome (shell_edits_js.go).
	hold      *shellHold
	then      func(int)
	transport *workspaceTransport
	// submitter is the button or link the user pressed; label names a job
	// with no such control (a keyboard Undo). See workspaceJobLabel.
	submitter js.Value
	label     string
}

// workspaceTransport is a transport command sent beside the edit queue
// (sendTransport).
type workspaceTransport struct {
	target string
	values map[string]string
	label  string
	done   chan struct{}
}

type workspaceUI struct {
	root, patch      js.Value
	props            workspaceProps
	ctx              context.Context
	cancel           context.CancelFunc
	closed           atomic.Bool
	blocked          atomic.Bool
	busy             atomic.Bool
	jobs             chan workspaceJob
	events           []workspaceEvent
	revision         *signal.Signal[string]
	sourceRevision   string
	generation       string
	status           *signal.Signal[string]
	transportError   *signal.Signal[string]
	queuedTransport  int
	statusGeneration uint64
	tool             *signal.Signal[string]
	drafts           map[string]workspaceDraft
	scrolls          []workspaceScroll
	editors          map[string]workspaceEditorBaseline
	placements       *placementEditorUI
	sources          map[string]*sourceRecovery
	sourceStatusText string // the last recovery status shown, put back after a patch renders its node again
	// The newest project revision this tab has rendered. Only a different
	// revision on disk is another editor's change worth refreshing for.
	projectRevision atomic.Value
	// shell is set on /studio, where the queue patches update regions
	// (shell_edits_js.go) instead of the whole workspace.
	shell       bool
	clipHistory clipHistory
	reading     bool // a background read of stale regions is queued or running
	// edits counts queued and running POST jobs other than transport. Each edit moves
	// the saved revision, so a form that GoSX would send itself holds the
	// revision from before it: submit holds such a form until they finish.
	edits      int
	cancelRead func()
	idle       *time.Timer
	idleDelay  time.Duration
	// own is the revision this tab's own writes (or its page load, or a
	// "Refresh saved state") last produced; holds are the submits waiting
	// for a region read.
	own       workspaceVersion
	holds     []*shellHold
	held      int
	reloading bool // a page reload to show changed engines has started
	// revealWanted: a region opened while a read ran; read it after.
	revealWanted bool
	// One transport command is in flight at a time; later clicks wait in order.
	transportMu   sync.Mutex
	transportBusy bool
	transportNext []workspaceTransport
}

type workspaceEditorBaseline struct {
	raw, rendered string
}

type workspaceDraft struct {
	value    string
	checked  *bool
	selected map[string]bool
}

type workspaceEvent struct {
	target   js.Value
	name     string
	callback js.Func
}

const workspaceEditable = "input:not([type=hidden]):not([type=file]), textarea, select"

// The receiver expects a string even for an empty attribute/text value. The
// framework's compact PatchOp JSON omits empty Text, so make that wire field
// explicit without changing the framework's typed diff or patch receiver.
type workspacePatch struct {
	vm.PatchOp
	Text string `json:"text"`
}

func workspaceEncodePatches(ops []vm.PatchOp) ([]byte, error) {
	patches := make([]workspacePatch, len(ops))
	for i, op := range ops {
		patches[i] = workspacePatch{PatchOp: op, Text: op.Text}
	}
	return json.Marshal(patches)
}

func mountWorkspace(host enginewasm.Context) (enginewasm.Handle, error) {
	var props workspaceProps
	if err := host.DecodeProps(&props); err != nil {
		return nil, err
	}
	document := js.Global().Get("document")
	root := document.Call("getElementById", "cicada-workspace")
	if !workspacePresent(root) || !workspacePresent(root.Get("firstElementChild")) {
		return nil, fmt.Errorf("workspace projection is missing")
	}
	gosx := js.Global().Get("__gosx")
	patch := js.Undefined()
	if workspacePresent(gosx) && workspacePresent(gosx.Get("host")) {
		receiver := gosx.Get("host").Get("patch")
		if workspacePresent(receiver) {
			patch = receiver.Get("applyJSON")
		}
	}
	if patch.Type() != js.TypeFunction {
		patch = js.Global().Get("__gosx_apply_patches")
	}
	if patch.Type() != js.TypeFunction {
		return nil, fmt.Errorf("GoSX DOM patch receiver is unavailable")
	}
	ctx, cancel := context.WithCancel(context.Background())
	u := &workspaceUI{root: root, patch: patch, props: props, ctx: ctx, cancel: cancel, jobs: make(chan workspaceJob, 128), revision: signal.New(props.Revision), sourceRevision: props.SourceRevision, generation: props.Generation, status: signal.New(""), transportError: signal.New(""), tool: signal.New("select"), drafts: map[string]workspaceDraft{}, editors: map[string]workspaceEditorBaseline{}}
	u.projectRevision.Store(props.ProjectRevision)
	u.seedEditorBaseline()
	releaseExportBusy := watchExportBusy(root)
	watch := signal.Watch(func() {
		if u.closed.Load() {
			return
		}
		if node := root.Call("querySelector", "[data-workspace-status]"); workspacePresent(node) {
			node.Set("textContent", u.statusText())
		}
		if node := root.Call("querySelector", "[data-workspace-retry]"); workspacePresent(node) {
			node.Set("hidden", !u.blocked.Load())
		}
		u.syncTools()
	})
	seenRefresh := workspaceRefreshRequested.Get()
	refreshWatch := signal.Watch(func() {
		requested := workspaceRefreshRequested.Get()
		if requested == seenRefresh || u.closed.Load() {
			return
		}
		seenRefresh = requested
		u.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined()})
	})
	u.listen(document, "submit", u.sourceSubmitted)
	u.listen(document, "submit", u.submit)
	u.listen(document, "click", u.click)
	u.listen(document, "dblclick", u.doubleClick)
	u.listen(document, "keydown", u.keyDown)
	u.listen(document, "input", u.sourceInput)
	u.placements = &placementEditorUI{
		owned:   u.owned,
		blocked: func() bool { return u.blocked.Load() || u.busy.Load() || len(u.jobs) > 0 },
		status:  u.status.Set, selectPlacement: func(block js.Value) { selectPlacement(root, block) }, placementEdit: u.placementEdit, placementCopy: u.placementCopy, placementClipEdit: u.placementClipEdit,
		refresh: func(js.Value) { u.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined()}) },
	}
	u.listen(document, "change", u.placements.placementViewChanged)
	u.listen(document, "click", u.placements.placementViewChanged)
	u.listen(document, "visibilitychange", u.placements.placementViewportChanged)
	u.listen(js.Global(), "blur", u.placements.placementViewportChanged)
	u.listen(js.Global(), "resize", u.placements.placementViewportChanged)
	u.listen(document, "pointerdown", u.placements.placementPointerDown)
	u.listen(document, "keyup", u.placements.placementKeyUp)
	u.listen(document, "pointermove", u.placements.placementPointerMove)
	u.listen(document, "pointerup", u.placements.placementPointerUp)
	u.listen(document, "pointercancel", u.placements.placementPointerCancel)
	u.listen(document, "lostpointercapture", u.placements.placementPointerCancel)
	// Managed navigation retains this engine but reconciles the workspace's
	// server-authored attributes. Restore its readiness marker after that
	// reconciliation so enhanced controls keep working on revisited panels.
	u.listen(document, "gosx:navigate", func(js.Value) {
		if root.Get("isConnected").Bool() {
			root.Call("setAttribute", "data-workspace-reactive", "ready")
		}
	})
	u.scrolls = workspaceScrolls(root.Get("firstElementChild"))
	u.listen(document, "scroll", u.scrolled)
	u.revealSelectedNote()
	root.Call("setAttribute", "data-workspace-reactive", "ready")
	confirmedWorkspaceVersion.Set(workspaceVersion{Revision: props.Revision, SourceRevision: props.SourceRevision, Generation: props.Generation})
	go u.run()
	go u.watchFiles()
	go u.checkpointSources()
	releasePlacementView := placementViewPublisher.acquire()
	releasePlacementSelection := bindPlacementSelection(root)
	releaseAudio := audioPublisher.acquire()
	busy := func() bool { return u.busy.Load() }
	captureBusy.Store(&busy)
	releaseCapture := capturePublisher.acquire()
	return enginewasm.HandleFunc(func() {
		if u.closed.Swap(true) {
			return
		}
		u.cancel()
		u.placements.clearPlacementDrag()
		releaseExportBusy()
		releaseAudio()
		releasePlacementSelection()
		releasePlacementView()
		root.Call("removeAttribute", "data-workspace-reactive")
		for _, event := range u.events {
			event.target.Call("removeEventListener", event.name, event.callback, true)
			event.callback.Release()
		}
		releaseCapture()
		watch.Dispose()
		refreshWatch.Dispose()
		u.clearQueue()
		pending := root.Call("querySelectorAll", "[data-workspace-pending]")
		for i := 0; i < pending.Length(); i++ {
			pending.Index(i).Call("removeAttribute", "data-workspace-pending")
		}
	}), nil
}

func workspacePresent(value js.Value) bool { return !value.IsNull() && !value.IsUndefined() }

func workspaceAttr(node js.Value, name string) string {
	if !workspacePresent(node) || node.Get("getAttribute").Type() != js.TypeFunction {
		return ""
	}
	value := node.Call("getAttribute", name)
	if value.IsNull() {
		return ""
	}
	return value.String()
}

func workspaceString(node js.Value, name string) string {
	value := node.Get(name)
	if value.IsNull() || value.IsUndefined() {
		return ""
	}
	return value.String()
}

func (u *workspaceUI) listen(target js.Value, name string, fn func(js.Value)) {
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if !u.closed.Load() && len(args) > 0 {
			fn(args[0])
		}
		return nil
	})
	// Register capture listeners after bootstrap; stopImmediatePropagation keeps
	// its bubbling form/navigation handler from submitting the same gesture.
	target.Call("addEventListener", name, callback, true)
	u.events = append(u.events, workspaceEvent{target, name, callback})
}

func (u *workspaceUI) owned(node js.Value) bool {
	return workspacePresent(node) && u.root.Call("contains", node).Bool()
}

// Delegated listeners also cover panels replaced by a patch.
func bindClipToolbar(root js.Value) func() {
	u := &workspaceUI{root: root}
	document := js.Global().Get("document")
	u.listen(document, "keydown", u.clipToolbarKeyDown)
	u.listen(document, "pointerdown", u.clipToolbarPointerDown)
	u.listen(document, "click", u.clipToolbarClick)
	u.listen(document, "toggle", u.clipToolbarToggle)
	return func() {
		u.closed.Store(true)
		for _, event := range u.events {
			event.target.Call("removeEventListener", event.name, event.callback, true)
			event.callback.Release()
		}
	}
}

func (u *workspaceUI) clipToolbarKeyDown(event js.Value) {
	if event.Get("key").String() != "Escape" {
		return
	}
	target := event.Get("target")
	if !u.owned(target) || target.Get("closest").Type() != js.TypeFunction {
		return
	}
	panel := target.Call("closest", `details[name="clip-toolbar"][open]`)
	if workspacePresent(panel) {
		panel.Set("open", false)
		if summary := panel.Call("querySelector", "summary"); workspacePresent(summary) {
			summary.Call("focus")
		}
		workspaceStop(event)
	}
}

func (u *workspaceUI) clipToolbarPointerDown(event js.Value) {
	target := event.Get("target")
	if workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction {
		if workspacePresent(target.Call("closest", `.clip-toolbar, [data-gosx-toast-host]`)) || (u.owned(target) && workspacePresent(target.Call("closest", `#detail-panel-clip a[href$="#pattern-variation"]`))) {
			return
		}
	}
	panels := u.root.Call("querySelectorAll", `details[name="clip-toolbar"][open]`)
	for i := 0; i < panels.Length(); i++ {
		panel := panels.Index(i)
		if !panel.Call("contains", event.Get("target")).Bool() {
			panel.Set("open", false)
		}
	}
}

func (u *workspaceUI) clipToolbarClick(event js.Value) {
	target := event.Get("target")
	if !u.owned(target) || target.Get("closest").Type() != js.TypeFunction || !workspacePresent(target.Call("closest", `#detail-panel-clip a[href$="#pattern-variation"]`)) {
		return
	}
	variation := u.root.Call("querySelector", "#detail-panel-clip #pattern-variation")
	if !workspacePresent(variation) {
		return
	}
	panel := variation.Call("closest", "details")
	if !workspacePresent(panel) {
		return
	}
	panel.Set("open", true)
	if input := variation.Call("querySelector", `input:not([type]), input[type="text"]`); workspacePresent(input) {
		input.Call("focus")
	}
	workspaceStop(event)
}

func (u *workspaceUI) clipToolbarToggle(event js.Value) {
	panel := event.Get("target")
	if !u.owned(panel) || panel.Get("matches").Type() != js.TypeFunction || !panel.Call("matches", `details[name="clip-toolbar"]`).Bool() || panel.Get("open").Bool() {
		return
	}
	forms := panel.Call("querySelectorAll", "form")
	for i := 0; i < forms.Length(); i++ {
		form := forms.Index(i)
		form.Call("reset")
		if workspaceAttr(form, "data-gosx-form-state") == "error" {
			form.Call("setAttribute", "data-gosx-form-state", "idle")
		}
		if status := form.Call("querySelector", ".form-status"); workspacePresent(status) {
			status.Set("textContent", "")
		}
	}
	controls := panel.Call("querySelectorAll", "[data-edited], [data-baseline]")
	for i := 0; i < controls.Length(); i++ {
		control := controls.Index(i)
		control.Call("removeAttribute", "data-edited")
		control.Call("removeAttribute", "data-baseline")
	}
}

func workspaceNative(node js.Value) bool {
	return node.Call("hasAttribute", "data-gosx-native").Bool() || strings.EqualFold(workspaceAttr(node, "data-gosx-managed"), "false") || strings.EqualFold(workspaceAttr(node, "data-gosx-link"), "false") || strings.EqualFold(workspaceAttr(node, "data-gosx-form"), "false")
}

func workspaceEngineOwned(node js.Value) bool {
	owner := node.Call("closest", "[data-gosx-engine], [data-gosx-island], [data-gosx-runtime-surface]")
	name := workspaceAttr(owner, "data-gosx-engine")
	return workspacePresent(owner) && name != "CicadaTakes" && name != "CicadaVocalLanes" && name != "CicadaAutomationCurve"
}

func workspaceLocation() string {
	location := js.Global().Get("location")
	return location.Get("pathname").String() + location.Get("search").String() + location.Get("hash").String()
}

func workspaceURL(raw string) (*url.URL, bool) {
	base, err := url.Parse(js.Global().Get("location").Get("href").String())
	if err != nil {
		return nil, false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, false
	}
	parsed = base.ResolveReference(parsed)
	return parsed, parsed.Scheme == base.Scheme && parsed.Host == base.Host && parsed.User == nil
}

func (u *workspaceUI) submit(event js.Value) {
	if event.Get("defaultPrevented").Bool() {
		return
	}
	form := event.Get("target")
	if !u.owned(form) || workspaceNative(form) || strings.ToUpper(workspaceString(form, "tagName")) != "FORM" {
		return
	}
	if target := workspaceAttr(form, "target"); target != "" && target != "_self" {
		return
	}
	submitter := event.Get("submitter")
	transport := workspaceTransportFree(form, submitter)
	if u.shell {
		path := workspaceActionPath(workspaceAttr(form, "action"))
		if (path == "/__actions/placement-selection" || path == "/__actions/timeline-time") && (hasUnsavedWork() || nativeCapture.Get().State.Active != "" || u.edits > 0) {
			workspaceStop(event)
			u.status.Set("Finish the take, save drafts, or wait for the current edit before changing the arrangement.")
			return
		}
		// Tempo forms use GoSX navigation rather than this queue. Do not send
		// their old target and source revision while a queued edit is still
		// changing the score or applying its projection.
		if workspacePresent(domCall(form, "closest", "[data-arrangement-tempos]")) && u.blocked.Load() {
			workspaceStop(event)
			u.status.Set("Refresh saved state before editing. Your drafts are retained.")
			return
		}
		if workspacePresent(domCall(form, "closest", "[data-arrangement-tempos]")) && (u.busy.Load() || len(u.jobs) > 0) {
			workspaceStop(event)
			u.statusGeneration++
			u.status.Set("Studio is updating. Check the tempo step and submit again.")
			return
		}
		if u.edits > 0 && workspaceActionPath(workspaceAttr(form, "action")) == "/__actions/arrange" {
			workspaceStop(event)
			u.statusGeneration++
			u.status.Set("The arrangement is still saving. Try again.")
			return
		}
		if u.shellHolding(form) {
			// One hold per form: a second click while it waits does nothing.
			workspaceStop(event)
			return
		}
		if id := workspaceAttr(form, "id"); (id == "undo-form" || id == "redo-form") && history.Locked() {
			// The buttons stay focusable while locked; the lock refuses the press and says so.
			workspaceStop(event)
			u.status.Set("Undo and Redo are waiting for Studio to finish updating. Press again in a moment.")
			return
		}
		domDrop(form, "data-workspace-updated")
		// #transport-form never waits for a region read, as before; only its
		// Stop during a recording is not revision-free (workspaceTransportFree).
		if region := domCall(form, "closest", "[data-update-region]"); strings.EqualFold(workspaceAttr(form, "method"), "post") && workspaceAttr(form, "id") != "transport-form" && workspacePresent(region) && (domHas(region, "data-region-stale") || u.edits > 0 && !shellCaptures(form, submitter)) && !domHas(region, "data-region-reload") && !shellHeld(region) {
			// The split form is captured during an edit; here its region is stale
			// because the arrangement changed under the form.
			if usesShownPlacement(path) {
				workspaceStop(event)
				u.status.Set("The arrangement changed. Check the refreshed clips before trying again.")
				u.refreshStale(regionsVisibleStale)
				return
			}
			// A form in a stale region still carries an older revision, and
			// so does every form while an edit such as Undo is on its way:
			// the region is marked stale only once that edit's response is
			// applied, and the service refuses the older revision ("score
			// changed on disk"). Read the region first; nothing is sent until
			// it is current. Captured edits queue behind it and take its
			// revision instead (runJob).
			workspaceStop(event)
			u.refreshThenSubmit(region, form, submitter)
			return
		}
		if !transport && !shellCaptures(form, submitter) {
			return
		}
	}
	// HTML named controls can shadow form.action/form.method. Read markup
	// attributes so a button named action can never replace the endpoint.
	method, target := workspaceAttr(form, "method"), workspaceAttr(form, "action")
	if method == "" {
		method = methodGet
	}
	if target == "" {
		target = workspaceLocation()
	}
	if workspacePresent(submitter) {
		if workspaceNative(submitter) {
			return
		}
		if value := workspaceAttr(submitter, "formmethod"); value != "" {
			method = value
		}
		if value := workspaceAttr(submitter, "formaction"); value != "" {
			target = value
		}
		if value := workspaceAttr(submitter, "formtarget"); value != "" && value != "_self" {
			return
		}
	}
	parsed, safe := workspaceURL(target)
	method = strings.ToUpper(method)
	if !safe || (method != methodPost && method != methodGet) || (method == methodPost && !strings.HasPrefix(parsed.Path, "/__actions/")) {
		return
	}
	if workspaceEngineOwned(form) && parsed.Path != "/__actions/source" {
		return
	}
	// Export is a background job. GoSX's managed form and live projection own
	// its acknowledgement; replacing the score view would close its dialog.
	if method == methodPost && (parsed.Path == "/__actions/export" || parsed.Path == "/__actions/export-midi" || parsed.Path == "/__actions/export-stems") {
		return
	}
	// File uploads keep GoSX's native multipart transport.
	files := form.Call("querySelectorAll", "input[type=file]")
	if files.Length() > 0 {
		return
	}
	values := map[string]string{}
	workspaceFormEntries(form, func(name, value string) { values[name] = value })
	if workspacePresent(submitter) && workspaceString(submitter, "name") != "" {
		values[workspaceString(submitter, "name")] = workspaceString(submitter, "value")
	}
	if method == methodGet {
		current, _ := url.Parse(workspaceLocation())
		query := parsed.Query()
		for name, value := range values {
			query.Set(name, value)
		}
		if parsed.Path != current.Path || query.Get("panel") != current.Query().Get("panel") {
			return
		}
		event.Call("preventDefault")
		event.Call("stopImmediatePropagation")
		u.queue(workspaceJob{method: methodGet, target: "/__workspace?" + query.Encode(), form: form, controls: workspaceControls(form), submitter: submitter})
		return
	}
	values["__cicada_reactive"] = "1"
	values["__cicada_location"] = workspaceLocation()
	if transport {
		workspaceStop(event)
		label := workspaceNodeLabel(submitter)
		if label == "" {
			label = "The transport command"
		}
		command := workspaceTransport{target: parsed.RequestURI(), values: values, label: label}
		if u.queuedTransport > 0 {
			u.queue(workspaceJob{method: methodPost, target: command.target, form: js.Undefined(), label: label, transport: &command})
		} else {
			u.sendTransport(command)
		}
		return
	}
	job := workspaceJob{method: methodPost, target: parsed.RequestURI(), values: values, form: form, confirmed: u.revision.Get(), controls: workspaceControls(form), submitter: submitter}
	if workspacePresent(submitter) && (u.shell || submitter.Call("matches", ".roll-cell").Bool()) {
		job.pendingCell = submitter
	}
	event.Call("preventDefault")
	event.Call("stopImmediatePropagation")
	if u.shell && !u.shellPaint(job) {
		return
	}
	u.queue(job)
}

func (u *workspaceUI) click(event js.Value) {
	if event.Get("defaultPrevented").Bool() || event.Get("button").Int() != 0 {
		return
	}
	target := event.Get("target")
	if !u.owned(target) || target.Get("closest").Type() != js.TypeFunction {
		return
	}
	if u.placements.dragClick && workspacePresent(target.Call("closest", "[data-placement-block]")) {
		u.placements.dragClick = false
		workspaceStop(event)
		return
	}
	modified := event.Get("altKey").Bool() || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("shiftKey").Bool()
	if button := target.Call("closest", "[data-workspace-tool]"); workspacePresent(button) && !modified {
		workspaceStop(event)
		u.tool.Set(workspaceAttr(button, "data-workspace-tool"))
		return
	}
	if cell := target.Call("closest", ".roll-cell"); workspacePresent(cell) && !workspaceNative(cell) && !workspaceEngineOwned(cell) {
		if u.tool.Get() == "select" || modified || event.Get("detail").Int() > 1 {
			workspaceStop(event)
			if !modified && u.tool.Get() == "select" && event.Get("detail").Int() <= 1 {
				u.selectCell(cell, workspaceString(cell, "value"))
			}
			return
		}
	}
	if modified {
		return
	}
	if workspacePresent(target.Call("closest", "[data-workspace-retry], [data-workspace-refresh]")) {
		event.Call("preventDefault")
		event.Call("stopImmediatePropagation")
		u.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined(), refresh: true})
		return
	}
	anchor := target.Call("closest", "a[href]")
	if !workspacePresent(anchor) || workspaceNative(anchor) || workspaceEngineOwned(anchor) || anchor.Call("hasAttribute", "download").Bool() {
		return
	}
	if value := workspaceAttr(anchor, "target"); value != "" && value != "_self" {
		return
	}
	parsed, safe := workspaceURL(workspaceAttr(anchor, "href"))
	current, _ := url.Parse(workspaceLocation())
	if !safe || parsed.Path != current.Path || parsed.RawQuery == current.RawQuery || parsed.Query().Get("panel") != current.Query().Get("panel") {
		return
	}
	// A retained local buffer must return with its own receipt, even when
	// another window has checkpointed the same file more recently.
	query := parsed.Query()
	if query.Get("panel") == "code" && query.Get("codeDraft") == "" {
		if copy := u.sources[query.Get("file")]; copy != nil && !copy.clean {
			query.Set("codeDraft", copy.id)
			parsed.RawQuery = query.Encode()
		}
	}
	event.Call("preventDefault")
	event.Call("stopImmediatePropagation")
	u.queue(workspaceJob{method: methodGet, target: "/__workspace?" + parsed.RawQuery, fragment: parsed.Fragment, form: js.Undefined(), submitter: anchor})
}

func workspaceStop(event js.Value) {
	event.Call("preventDefault")
	event.Call("stopImmediatePropagation")
}

// Mounting and explicit chord placement reveal the selected voicing. Other
// canonical projections and selection retain the user's viewport.
func (u *workspaceUI) revealSelectedNote() {
	grid := u.root.Call("querySelector", ".piano-roll[data-pattern-kind=notes]")
	if !workspacePresent(grid) {
		return
	}
	cell := grid.Call("querySelector", ".roll-cell[data-active=true][data-selected=true]")
	if !workspacePresent(cell) {
		cell = grid.Call("querySelector", ".roll-cell[data-active=true]")
	}
	if !workspacePresent(cell) {
		return
	}
	viewport, note := grid.Call("getBoundingClientRect"), cell.Call("getBoundingClientRect")
	top := viewport.Get("top").Float() + grid.Get("clientTop").Float()
	left := viewport.Get("left").Float() + grid.Get("clientLeft").Float()
	height, width := grid.Get("clientHeight").Float(), grid.Get("clientWidth").Float()
	if height <= 0 || width <= 0 {
		return
	}
	dy, dx := 0.0, 0.0
	if note.Get("top").Float() < top {
		dy = note.Get("top").Float() - top - 8
	} else if note.Get("bottom").Float() > top+height {
		dy = note.Get("bottom").Float() - top - height + 8
	}
	if note.Get("left").Float() < left {
		dx = note.Get("left").Float() - left - 8
	} else if note.Get("right").Float() > left+width {
		dx = note.Get("right").Float() - left - width + 8
	}
	if dy == 0 && dx == 0 {
		return
	}
	grid.Set("scrollTop", grid.Get("scrollTop").Float()+dy)
	grid.Set("scrollLeft", grid.Get("scrollLeft").Float()+dx)
	for _, scroll := range u.scrolls {
		if scroll.node.Equal(grid) {
			return
		}
	}
	u.scrolls = append(u.scrolls, workspaceScroll{node: grid})
}

func (u *workspaceUI) syncTools() {
	mode := u.tool.Get()
	group := u.root.Call("querySelector", "[data-workspace-tools]")
	if !workspacePresent(group) {
		return
	}
	group.Set("hidden", false)
	buttons := group.Call("querySelectorAll", "[data-workspace-tool]")
	for i := 0; i < buttons.Length(); i++ {
		button := buttons.Index(i)
		button.Call("setAttribute", "aria-pressed", strconv.FormatBool(workspaceAttr(button, "data-workspace-tool") == mode))
	}
	if help := u.root.Call("querySelector", "[data-workspace-help]"); workspacePresent(help) {
		text := "Select a cell to inspect its step. Double-click an empty cell to add a note. B switches tools; Delete clears the focused step."
		if mode == "draw" {
			text = "Click a cell to write or erase a note. B switches to Select. Arrow keys select steps or transpose the selected note; Delete clears a step."
		}
		help.Set("textContent", text)
	}
}

func (u *workspaceUI) doubleClick(event js.Value) {
	if u.tool.Get() != "select" || event.Get("button").Int() != 0 || event.Get("altKey").Bool() || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("shiftKey").Bool() {
		return
	}
	target := event.Get("target")
	if !u.owned(target) || target.Get("closest").Type() != js.TypeFunction {
		return
	}
	cell := target.Call("closest", ".roll-cell")
	if !workspacePresent(cell) || workspaceNative(cell) || workspaceEngineOwned(cell) {
		return
	}
	workspaceStop(event)
	if workspaceAttr(cell, "data-active") != "true" {
		form := cell.Call("closest", "form")
		if workspacePresent(form) {
			form.Call("requestSubmit", cell)
		}
	}
}

func workspaceField(form js.Value, name string) js.Value {
	return form.Call("querySelector", "[name='"+name+"']")
}

func workspaceFieldValue(form js.Value, name string) string {
	if field := workspaceField(form, name); workspacePresent(field) {
		return workspaceString(field, "value")
	}
	return ""
}

func (u *workspaceUI) selectCell(cell js.Value, step string) {
	form, grid := cell.Call("closest", "form"), cell.Call("closest", ".piano-roll")
	number, err := strconv.Atoi(step)
	if err != nil || !workspacePresent(form) || !workspacePresent(grid) || number < 1 || number > form.Call("querySelectorAll", ".roll-cell").Length() {
		return
	}
	location, _ := url.Parse(workspaceLocation())
	query := location.Query()
	query.Set("panel", "patterns")
	query.Set("pattern", workspaceAttr(grid, "data-pattern-id"))
	query.Set("step", step)
	query.Set("octave", workspaceFieldValue(form, "octave"))
	if lane := workspaceFieldValue(form, "lane"); lane != "" {
		query.Set("lane", lane)
	} else {
		query.Del("lane")
	}
	row := cell.Call("closest", ".roll-row")
	u.queue(workspaceJob{method: methodGet, target: "/__workspace?" + query.Encode(), form: js.Undefined(), focusRow: workspaceAttr(row, "data-gosx-key"), focusStep: step, pendingCell: cell})
}

func (u *workspaceUI) editValues() map[string]string {
	return map[string]string{"revision": u.revision.Get(), "source_revision": u.sourceRevision, "generation": u.generation, "csrf": u.props.CSRF, "__cicada_reactive": "1", "__cicada_location": workspaceLocation()}
}

func (u *workspaceUI) keyDown(event js.Value) {
	target := event.Get("target")
	if !u.owned(target) || target.Get("closest").Type() != js.TypeFunction || workspaceNative(target) || workspaceEngineOwned(target) {
		return
	}
	if u.placements.placementKeyDown(event) {
		return
	}
	key := event.Get("key").String()
	if key == "Escape" && strings.EqualFold(workspaceString(target, "tagName"), "input") && workspaceString(target, "type") == "number" {
		workspaceStop(event)
		target.Set("value", workspaceString(target, "defaultValue"))
		target.Call("dispatchEvent", js.Global().Get("Event").New("input", map[string]any{"bubbles": true}))
		return
	}
	if workspacePresent(target.Call("closest", "input, textarea, select, [contenteditable]:not([contenteditable=false]), [role=textbox]")) {
		return
	}
	ctrl, shift, alt := event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool(), event.Get("shiftKey").Bool(), event.Get("altKey").Bool()
	if ctrl && !alt {
		action := ""
		if strings.EqualFold(key, "z") {
			action = "undo"
			if shift {
				action = "redo"
			}
		} else if strings.EqualFold(key, "y") {
			action = "redo"
		}
		if action != "" {
			workspaceStop(event)
			u.queue(workspaceJob{method: methodPost, target: "/__actions/" + action, values: u.editValues(), confirmed: u.revision.Get(), form: js.Undefined(), label: map[string]string{"undo": "Undo", "redo": "Redo"}[action]})
		}
		return
	}
	if !ctrl && !alt && strings.EqualFold(key, "b") && workspacePresent(u.root.Call("querySelector", ".piano-roll")) {
		workspaceStop(event)
		mode := "draw"
		if u.tool.Get() == "draw" {
			mode = "select"
		}
		u.tool.Set(mode)
		return
	}
	cell := target.Call("closest", ".roll-cell")
	if !workspacePresent(cell) || ctrl || alt {
		return
	}
	form, grid := cell.Call("closest", "form"), cell.Call("closest", ".piano-roll")
	step := workspaceString(cell, "value")
	number, err := strconv.Atoi(step)
	if err != nil || !workspacePresent(form) || !workspacePresent(grid) {
		return
	}
	switch key {
	case "Enter":
		if u.tool.Get() == "select" {
			workspaceStop(event)
			u.selectCell(cell, step)
		}
	case "ArrowLeft", "ArrowRight":
		workspaceStop(event)
		if key == "ArrowLeft" {
			number--
		} else {
			number++
		}
		u.selectCell(cell, strconv.Itoa(number))
	case "Delete", "Backspace":
		workspaceStop(event)
		values := u.editValues()
		values["action"], values["operation"] = "range", "clear"
		values["pattern"], values["lane"] = workspaceAttr(grid, "data-pattern-id"), workspaceFieldValue(form, "lane")
		values["first"], values["last"], values["target"], values["amount"] = step, step, step, "0"
		values["octave"] = workspaceFieldValue(form, "octave")
		u.queue(workspaceJob{method: methodPost, target: "/__actions/pattern", values: values, confirmed: u.revision.Get(), form: js.Undefined(), pendingCell: cell})
	case "ArrowUp", "ArrowDown":
		if workspaceAttr(cell, "data-selected") != "true" || workspaceAttr(grid, "data-pattern-kind") != "notes" {
			return
		}
		delta := 1
		if shift {
			delta = 12
		}
		if key == "ArrowDown" {
			delta = -delta
		}
		if values, ok := u.transposeValues(workspaceAttr(grid, "data-pattern-id"), step, delta); ok {
			workspaceStop(event)
			offset := 0
			if workspaceAttr(cell, "data-active") == "true" {
				pitch, pitchErr := strconv.Atoi(workspaceFieldValue(form, "pitch"))
				inspector := u.root.Call("querySelector", "#step-inspector form")
				first, firstErr := strconv.Atoi(workspaceDefaultValue(workspaceField(inspector, "pitch")))
				if pitchErr == nil && firstErr == nil {
					offset = pitch - first
				}
			}
			u.queue(workspaceJob{method: methodPost, target: "/__actions/pattern", values: values, confirmed: u.revision.Get(), form: js.Undefined(), pitchDelta: delta, pitchOffset: offset, pendingCell: cell})
		}
	}
}

func workspaceDefaultValue(control js.Value) string {
	if !workspacePresent(control) {
		return ""
	}
	if strings.EqualFold(workspaceString(control, "tagName"), "select") {
		options := control.Get("options")
		for i := 0; i < options.Length(); i++ {
			option := options.Index(i)
			if option.Get("defaultSelected").Bool() {
				return workspaceString(option, "value")
			}
		}
		if options.Length() > 0 {
			return workspaceString(options.Index(0), "value")
		}
		return ""
	}
	return workspaceString(control, "defaultValue")
}

// Keyboard transposition changes the confirmed note. Unsaved inspector drafts
// retain their own semantic identity and are never bundled into the shortcut.
func (u *workspaceUI) transposeValues(pattern, step string, delta int) (map[string]string, bool) {
	form := u.root.Call("querySelector", "#step-inspector form")
	if !workspacePresent(form) || workspaceFieldValue(form, "pattern") != pattern || workspaceFieldValue(form, "step") != step || workspaceDefaultValue(workspaceField(form, "mode")) != "note" {
		return nil, false
	}
	pitch, err := strconv.Atoi(workspaceDefaultValue(workspaceField(form, "pitch")))
	if err != nil {
		return nil, false
	}
	changed := max(0, min(127, pitch+delta))
	if changed == pitch {
		return nil, false
	}
	values := u.editValues()
	values["action"], values["pattern"], values["step"], values["mode"], values["pitch"] = "step", pattern, step, "note", strconv.Itoa(changed)
	for _, name := range []string{"lane", "octave", "ratchet", "chance", "velocity"} {
		values[name] = workspaceDefaultValue(workspaceField(form, name))
	}
	for _, name := range []string{"accent", "slide"} {
		if control := workspaceField(form, name); workspacePresent(control) && control.Get("defaultChecked").Bool() {
			values[name] = "on"
		}
	}
	return values, true
}

func (u *workspaceUI) focusGesture(job workspaceJob) {
	if job.placementSelection != "" {
		active := js.Global().Get("document").Get("activeElement")
		if workspacePresent(active) && !strings.EqualFold(workspaceString(active, "tagName"), "body") && (!workspacePresent(active.Call("closest", "[data-placement-block]")) || workspaceAttr(active.Call("closest", "[data-placement-block]"), "data-placement-block") != job.values["name"]) {
			return
		}
		blocks := u.root.Call("querySelectorAll", "[data-placement-block]")
		for i := 0; i < blocks.Length(); i++ {
			if block := blocks.Index(i); workspaceAttr(block, "data-placement-block") == job.placementSelection {
				block.Call("querySelector", ".placement-select").Call("focus", map[string]any{"preventScroll": true})
				return
			}
		}
		return
	}
	if job.focusStep == "" && job.pitchDelta == 0 {
		return
	}
	active := js.Global().Get("document").Get("activeElement")
	if workspacePresent(active) && !strings.EqualFold(workspaceString(active, "tagName"), "body") && !workspacePresent(active.Call("closest", ".roll-cell")) {
		return
	}
	var cell js.Value
	if job.pitchDelta != 0 {
		// Use the rebased pitch rather than the old cell's row. Several key
		// presses may have queued before the previous projection arrived.
		if first, err := strconv.Atoi(job.values["pitch"]); err == nil {
			selector := ".roll-row[data-gosx-key='pitch-" + strconv.Itoa(first+job.pitchOffset) + "'] .roll-cell[data-active=true][value='" + job.values["step"] + "']"
			cell = u.root.Call("querySelector", selector)
		}
		if !workspacePresent(cell) {
			cell = u.root.Call("querySelector", ".roll-cell[data-active=true][value='"+job.values["step"]+"']")
		}
	} else {
		rows := u.root.Call("querySelectorAll", ".roll-row")
		for i := 0; i < rows.Length(); i++ {
			row := rows.Index(i)
			if workspaceAttr(row, "data-gosx-key") == job.focusRow {
				cell = row.Call("querySelector", ".roll-cell[value='"+job.focusStep+"']")
				break
			}
		}
	}
	if workspacePresent(cell) {
		cell.Call("focus", map[string]any{"preventScroll": true})
	}
}

func workspacePending(job workspaceJob, delta int) {
	if !workspacePresent(job.pendingCell) {
		return
	}
	count, _ := strconv.Atoi(workspaceAttr(job.pendingCell, "data-workspace-pending"))
	count += delta
	if count <= 0 {
		job.pendingCell.Call("removeAttribute", "data-workspace-pending")
	} else {
		job.pendingCell.Call("setAttribute", "data-workspace-pending", strconv.Itoa(count))
	}
}

func (u *workspaceUI) queue(job workspaceJob) {
	if u.closed.Load() {
		return
	}
	if u.blocked.Load() && !job.refresh {
		u.status.Set("Refresh the workspace before editing again. Your drafts are retained.")
		return
	}
	job.confirmedSource = u.sourceRevision
	job.confirmedGeneration = u.generation
	job.statusGeneration = u.statusGeneration
	workspacePending(job, 1)
	select {
	case u.jobs <- job:
		if job.target == "/__actions/transport" {
			u.queuedTransport++
		}
		if job.method == methodPost && job.target != "/__actions/transport" {
			u.edits++
		}
	default:
		workspacePending(job, -1)
		u.blocked.Store(true)
		u.syncHistoryLock()
		dropped := u.clearQueue()
		u.status.Set("The edit queue is full, so this edit was not sent. Refresh the workspace; drafts are retained." + workspaceNotSent(dropped))
	}
}

// clearQueue drops every queued job; see drain.
func (u *workspaceUI) clearQueue() string {
	return u.drain(func(workspaceJob) bool { return true })
}

// drain removes the queued jobs drop selects, restores their paint, releases
// their held submits and names the user's own jobs it dropped ("Undo, Play";
// background reads are not named). The caller tells the user.
func (u *workspaceUI) drain(drop func(workspaceJob) bool) (dropped string) {
	var keep []workspaceJob
	for len(u.jobs) > 0 {
		job := <-u.jobs
		if !drop(job) {
			keep = append(keep, job)
			continue
		}
		if job.target == "/__actions/transport" {
			u.queuedTransport--
		}
		if job.method == methodPost && job.target != "/__actions/transport" {
			u.edits--
		}
		u.settle(job, true)
		if job.ctx != nil {
			// A dropped background read no longer holds the read slot.
			u.reading = false
			continue
		}
		if job.then != nil {
			job.then(holdDropped)
		}
		if label := workspaceJobLabel(job); label != "" {
			if dropped != "" {
				dropped += ", "
			}
			dropped += label
		}
	}
	for _, job := range keep {
		u.jobs <- job
	}
	return dropped
}

func (u *workspaceUI) run() {
	for {
		select {
		case <-u.ctx.Done():
			return
		case job := <-u.jobs:
			u.busy.Store(true)
			open := true
			if job.transport != nil {
				<-u.sendTransport(*job.transport)
			} else {
				open = u.runJob(job)
			}
			if job.target == "/__actions/transport" {
				u.queuedTransport--
			}
			u.busy.Store(false)
			if job.method == methodPost && job.target != "/__actions/transport" {
				u.edits--
			}
			if !open {
				return
			}
			if u.shell && len(u.jobs) == 0 {
				// Stale regions are read when they show, when the queue has
				// been idle for a moment, and before a form in one is sent.
				u.reloadIfNeeded()
				if u.revealWanted || job.method == methodPost && !u.blocked.Load() && !u.reading {
					u.revealWanted = false
					u.refreshStale(regionsVisibleStale)
					// A fast edit confirms its own region first. Keep the
					// shell busy until the cancellable read confirms the
					// remaining visible regions or fails.
					if u.reading {
						u.root.Call("setAttribute", "aria-busy", "true")
					}
				}
				u.scheduleIdle()
			}
		}
	}
}

// runJob sends one queued gesture or refresh and applies its projection. It
// reports false once the engine has closed.
func (u *workspaceUI) runJob(job workspaceJob) bool {
	// A shell read other than "Refresh saved state" never blocks the queue:
	// reading again is always safe.
	read := u.shell && job.method == methodGet && !job.refresh
	outcome := holdFailed
	defer func() {
		if read && job.ctx != nil {
			u.reading = false
			if u.cancelRead != nil {
				u.cancelRead()
				u.cancelRead = nil
			}
			u.root.Call("removeAttribute", "aria-busy")
		}
		if job.then != nil {
			job.then(outcome)
		}
	}()
	if u.blocked.Load() && !job.refresh || job.method == methodGet && u.shell && job.regions == "" {
		u.settle(job, true)
		return true
	}
	if job.pitchDelta != 0 {
		values, ok := u.transposeValues(job.values["pattern"], job.values["step"], job.pitchDelta)
		if !ok {
			workspacePending(job, -1)
			return true
		}
		job.values = values
		job.confirmed = u.revision.Get()
		job.confirmedSource = u.sourceRevision
		job.confirmedGeneration = u.generation
	}
	// On /studio a form in a fresh update region holds the last confirmed
	// revision; one in a stale region keeps its own, and the service refuses it.
	fresh := u.shell && workspacePresent(job.form) && !workspacePresent(job.form.Call("closest", "[data-region-stale]"))
	if revision, exists := job.values["revision"]; !usesShownPlacement(job.target) && exists && (revision == job.confirmed || fresh) {
		// Only advance our own queued gestures. A form already stale when
		// queued keeps its stale revision for authoritative rejection.
		job.values["revision"] = u.revision.Get()
	}
	if source, exists := job.values["source_revision"]; !usesShownPlacement(job.target) && exists && (source == job.confirmedSource || fresh) {
		job.values["source_revision"] = u.sourceRevision
	}
	if generation, exists := job.values["generation"]; !usesShownPlacement(job.target) && exists && (generation == job.confirmedGeneration || fresh) {
		job.values["generation"] = u.generation
	}
	if job.method == methodPost {
		location := workspaceLocation()
		if job.placementSelection != "" {
			parsed, _ := url.Parse(location)
			query := parsed.Query()
			query.Set("placement", job.placementSelection)
			parsed.RawQuery = query.Encode()
			location = parsed.RequestURI()
		}
		job.values["__cicada_location"] = location
		if u.shell {
			job.values["__cicada_regions"] = u.shellRegions(job, regionsVisible)
		}
	}
	if job.current {
		location, _ := url.Parse(workspaceLocation())
		job.target = "/__workspace?" + location.RawQuery
	}
	if u.shell && job.method == methodGet {
		job.target = "/__studio/regions?ids=" + url.QueryEscape(job.regions) + "&location=" + url.QueryEscape(workspaceLocation())
	}
	// An unfinished performance can retain the old track name even after
	// playback stops. Check at dispatch as well as submission, because this
	// edit may have waited behind another queued action.
	if u.shell && hasEngineUnsavedWork() {
		switch job.target {
		case "/__actions/track-rename":
			u.settle(job, true)
			u.status.Set("Finish or discard unsaved performances and recordings before renaming a track.")
			return true
		case "/__actions/undo", "/__actions/redo", "/__actions/revert":
			job.values["protect_track_identities"] = "true"
		}
	}
	u.root.Call("setAttribute", "aria-busy", "true")
	if !u.shell {
		u.status.Set("Saving…")
	}
	if job.target == "/__actions/audio" && job.values["inputEnabled"] == "on" {
		u.status.Set("Checking microphone permission…")
	}
	job.layoutGeneration = workspaceAttr(u.root, "data-layout-generation")
	projection, message, err := u.request(job)
	if u.closed.Load() {
		workspacePending(job, -1)
		return false
	}
	if err == nil {
		if job.fragment != "" {
			if location, parseErr := url.Parse(projection.Location); parseErr == nil {
				location.Fragment = job.fragment
				projection.Location = location.String()
			}
		}
		if u.shell {
			u.settle(job, false)
			err = u.applyRegions(projection, job)
		} else {
			err = u.apply(projection, job)
		}
		if err == nil && job.fragment != "" {
			target := js.Global().Get("document").Call("getElementById", job.fragment)
			if workspacePresent(target) && u.root.Call("contains", target).Bool() {
				target.Call("scrollIntoView", map[string]any{"block": "start"})
			}
		}
	}
	var rejected *workspaceRequestError
	refused := errors.As(err, &rejected)
	saved := refused && rejected.saved
	if !u.shell {
		workspacePending(job, -1)
	} else if err != nil && !saved {
		// A refused or failed edit restores its cell. A saved one whose
		// confirmation failed keeps its pending paint until the refresh.
		u.settle(job, true)
	}
	u.root.Call("removeAttribute", "aria-busy")
	if err != nil {
		if read {
			// A read of stale regions failed or an edit cancelled it. The
			// regions stay stale; the next idle period tries again later.
			if job.ctx == nil || job.ctx.Err() == nil {
				u.idleDelay = min(2*u.idleDelay, 8*time.Second)
			}
			return true
		}
		inline := js.Undefined()
		if workspacePresent(job.form) {
			inline = domCall(job.form, "querySelector", "[data-workspace-action-error]")
		}
		if refused && (rejected.status == statusBadRequest || rejected.status == statusUnprocessableEntity) {
			// Validation has not mutated the score. Keep the draft editable
			// and let a corrected submission use the same revision.
			if workspacePresent(inline) {
				inline.Set("textContent", err.Error())
			} else {
				u.status.Set(err.Error())
			}
			if u.shell {
				u.dropHistory()
			}
			return true
		}
		// A failed/ambiguous mutation is never automatically submitted a
		// second time. Re-read canonical state before another edit.
		u.blocked.Store(true)
		u.syncHistoryLock()
		dropped := u.clearQueue()
		if u.shell && !saved {
			u.restoreAll()
		}
		message := err.Error() + " Refresh the workspace; your drafts are retained." + workspaceNotSent(dropped)
		if workspacePresent(inline) {
			inline.Set("textContent", message)
		}
		u.status.Set(message)
		return true
	}
	notice := ""
	if projection.WriteRevision == "" && (projection.Revision != u.revision.Get() || projection.SourceRevision != u.sourceRevision || projection.Generation != u.generation) {
		// A read can discover somebody else's edit. Queued gestures
		// based on the old projection must not be rebased over it.
		if dropped := u.clearQueue(); dropped != "" {
			notice = "Another change to the song was saved, so this was not sent: " + dropped + ". Make it again."
		}
	}
	if u.shell {
		if job.method == methodPost {
			u.clipHistory = u.clipHistory.recorded(job.target, job.values["action"], u.revision.Get(), projection.Revision)
		} else if job.refresh || projection.Revision != u.revision.Get() || projection.SourceRevision != u.sourceRevision || projection.Generation != u.generation {
			u.clipHistory = clipHistory{}
		}
	}
	u.revision.Set(projection.Revision)
	u.sourceRevision = projection.SourceRevision
	u.generation = projection.Generation
	if projection.ProjectRevision != "" {
		u.projectRevision.Store(projection.ProjectRevision)
	}
	confirmedWorkspaceVersion.Set(workspaceVersion{Revision: projection.Revision, SourceRevision: projection.SourceRevision, Generation: projection.Generation, Seq: confirmedWorkspaceVersion.Get().Seq + 1})
	u.focusGesture(job)
	if job.method == methodPost && job.values["action"] == "chord" {
		u.revealSelectedNote()
	}
	if job.refresh {
		u.blocked.Store(false)
		u.syncHistoryLock()
	}
	if u.shell {
		// The shell shows only what needs attention: a server message or the
		// end of a refresh, never a "Saved." after every gesture.
		if job.method == methodPost || job.refresh {
			u.own = workspaceVersion{Revision: projection.Revision, SourceRevision: projection.SourceRevision, Generation: projection.Generation}
		}
		outcome = holdForeign
		if u.own.Revision == projection.Revision && u.own.SourceRevision == projection.SourceRevision && u.own.Generation == projection.Generation {
			outcome = holdOwn
		}
		u.idleDelay = shellIdleRefresh
		// Keep newer refusal guidance, while still naming jobs this read dropped.
		if job.statusGeneration != u.statusGeneration {
			if notice != "" {
				u.status.Set(u.status.Get() + " " + notice)
			}
			return true
		}
		switch {
		case notice != "":
			message = notice
		case job.refresh:
			message = "Workspace updated."
		case job.method != methodPost:
			return true
		}
		u.status.Set(message)
		return true
	}
	if message == "" {
		message = "Saved."
		if job.method == methodGet {
			message = "Workspace updated."
		}
	}
	if notice != "" {
		message = notice
	}
	u.status.Set(message)
	return true
}

// workspaceNotSent ends a message with the jobs a queue clear dropped.
func workspaceNotSent(dropped string) string {
	if dropped == "" {
		return ""
	}
	return " Not sent: " + dropped + "."
}

// workspaceJobLabel names what the user did that queued job, for a message
// about it: the button or link they pressed, else the cell they edited, else
// the job's own label, else "an edit" for a write. A read Studio started by
// itself (a refresh with no form) is named "": the user did not ask for it.
func workspaceJobLabel(job workspaceJob) string {
	nodes := []js.Value{job.submitter, job.pendingCell}
	if job.hold != nil {
		nodes = append([]js.Value{job.hold.submitter}, nodes...)
	}
	for _, node := range nodes {
		if label := workspaceNodeLabel(node); label != "" {
			return label
		}
	}
	if job.label != "" {
		return job.label
	}
	if workspacePresent(job.form) {
		if label := strings.TrimSpace(workspaceAttr(job.form, "aria-label")); label != "" {
			return label
		}
		if job.method == methodGet {
			return "a change of view"
		}
	}
	if job.method == methodPost {
		return "an edit"
	}
	return ""
}

// workspaceNodeLabel is a control's name as the user reads it: its
// accessible name, else its text (an input's value); "" if it has none.
func workspaceNodeLabel(node js.Value) string {
	if !workspacePresent(node) {
		return ""
	}
	if label := strings.TrimSpace(workspaceAttr(node, "aria-label")); label != "" {
		return label
	}
	text := workspaceString(node, "textContent")
	if strings.EqualFold(workspaceString(node, "tagName"), "input") {
		text = workspaceString(node, "value")
	}
	return strings.Join(strings.Fields(text), " ")
}

// workspaceTransportFree reports a transport button (name action) the service
// runs without a score revision check: play, pause, stop, full song, return
// to start and stopping a track. It never waits behind a score write, and no queue clear
// can drop it. Launch, slot, play-from and the listening commands name a scene,
// block or pattern; the service checks their revision, so they wait like edits.
// Stop during a recording saves the take, which writes the score, so it waits
// like an edit too.
func workspaceTransportFree(form, submitter js.Value) bool {
	if !workspacePresent(submitter) || !strings.HasSuffix(workspaceAttr(form, "action"), "/__actions/transport") {
		return false
	}
	action := workspaceAttr(submitter, "value")
	if action == "stop" && workspacePresent(js.Global().Get("document").Call("querySelector", `[data-recording-transport-locked="true"]`)) {
		return false
	}
	return strings.Contains(" play pause stop fullSong home trackStop ", " "+action+" ")
}

// statusText keeps transport refusals visible while edit status changes.
func (u *workspaceUI) statusText() string {
	status, transportError := u.status.Get(), u.transportError.Get()
	if transportError == "" {
		return status
	}
	if status == "" {
		return transportError
	}
	return status + " " + transportError
}

// sendTransport serializes commands in click order, beside the edit queue.
func (u *workspaceUI) sendTransport(command workspaceTransport) <-chan struct{} {
	// Play must reach the playhead promptly: wake the adaptive playback
	// poller instead of leaving it on its stopped-state backoff.
	wakePlayback()
	done := make(chan struct{})
	command.done = done
	u.transportMu.Lock()
	if u.transportBusy {
		u.transportNext = append(u.transportNext, command)
		u.transportMu.Unlock()
		return done
	}
	u.transportBusy = true
	u.transportMu.Unlock()
	go func() {
		next := command
		for {
			u.runTransport(next)
			close(next.done)
			u.transportMu.Lock()
			if len(u.transportNext) == 0 {
				u.transportBusy = false
				u.transportMu.Unlock()
				return
			}
			next = u.transportNext[0]
			u.transportNext = u.transportNext[1:]
			u.transportMu.Unlock()
		}
	}()
	return done
}

// runTransport sends one transport command. It changes no score. Its view
// (what is playing) is applied only while nothing is queued, neither the
// score nor its sources have moved, and the panel view still shows the
// location the command was sent from; otherwise a read of the current state
// follows. A refusal is kept apart from the edit status until the next
// transport command succeeds. A successful reply usually has no message: it
// leaves the status line as it is, so a notice the user still needs (what
// was not sent) stays.
func (u *workspaceUI) runTransport(command workspaceTransport) {
	location := workspaceLocation()
	command.values["__cicada_location"] = location
	job := workspaceJob{method: methodPost, target: command.target, values: command.values, form: js.Undefined()}
	projection, message, err := u.request(job)
	if err != nil {
		u.transportError.Set(command.label + " did not run: " + err.Error())
		return
	}
	u.transportError.Set("")
	if u.shell {
		// Transport changes no score, so the shell must never replace regions
		// that hold open Arrange panels or unsaved drafts. Notify live readers.
		if !u.closed.Load() {
			workspaceUpdated.run()
			js.Global().Get("document").Call("dispatchEvent", js.Global().Get("Event").New("cicada:workspace-updated"))
		}
	} else if location != workspaceLocation() {
		u.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined()})
	} else if !u.busy.Load() && len(u.jobs) == 0 && !u.closed.Load() && projection.Revision == u.revision.Get() && projection.SourceRevision == u.sourceRevision && projection.Generation == u.generation {
		_ = u.apply(projection, job)
	}
	if message != "" {
		u.status.Set(message)
	}
}

type workspaceRequestError struct {
	status  int
	message string
	// saved: the write was saved, but the page could not confirm it. It must
	// never be sent again.
	saved bool
}

func (err *workspaceRequestError) Error() string { return err.message }

func (u *workspaceUI) request(job workspaceJob) (workspaceProjection, string, error) {
	var projection workspaceProjection
	fetch := browser.FetchRequest{URL: js.Global().Get("location").Get("origin").String() + job.target, Method: job.method,
		Headers: map[string]string{"Accept": "application/json", "X-Cicada-Reactive": "1"}}
	if job.method == methodPost {
		payload, err := json.Marshal(job.values)
		if err != nil {
			return projection, "", err
		}
		fetch.ContentType, fetch.Body = "application/json", payload
		fetch.Headers["X-CSRF-Token"] = u.props.CSRF
	}
	ctx := u.ctx
	if job.ctx != nil {
		ctx = job.ctx
	}
	timeout := 15 * time.Second
	if job.method == methodPost && (job.target == "/__actions/split-placement" || job.target == "/__actions/song-convert") {
		timeout = 135 * time.Second // render comparison and confirmed projection
	}
	if job.method == methodPost && (job.target == "/__actions/note-commit" || job.target == "/__actions/arrange" && job.values["action"] == "vary" || job.target == "/__actions/pattern" && job.values["action"] == "duplicate") {
		timeout = 60 * time.Second // sound checks plus the confirmed workspace projection
	}
	if job.method == methodPost {
		switch job.target {
		case "/__actions/sample-pack-acoustic", "/__actions/sample-pack-import":
			timeout = 125 * time.Second
		case "/__actions/soundpack-load":
			timeout = 155 * time.Second // validate and copy the pack, then pin it in the score
		case "/__actions/sample-pack":
			timeout = 10*time.Minute + 5*time.Second
		}
	}
	if job.method == methodPost && job.target == "/__actions/audio" && job.values["inputEnabled"] == "on" {
		// Native permission waits for a human response. Closing this workspace
		// still cancels its context; ordinary edits retain their timeout.
		timeout = 0
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// The browser reads the whole body (nativeFetch, fetch_js.go). Go's
	// net/http transport streams it instead, and a stream released just after
	// its last chunk races the browser's end of the request, which then
	// reports the request aborted.
	fetched, err := nativeFetch(ctx, fetch, 12<<20)
	if err != nil || len(fetched.Body) > 12<<20 {
		return projection, "", fmt.Errorf("The workspace request did not complete")
	}
	response := struct{ StatusCode int }{fetched.Status}
	if job.method == methodGet {
		if response.StatusCode != statusOK {
			return projection, "", fmt.Errorf("Workspace refresh failed (%d)", response.StatusCode)
		}
		err = json.Unmarshal(fetched.Body, &projection)
		return projection, "", err
	}
	var result struct {
		OK          bool                `json:"ok"`
		Message     string              `json:"message"`
		FieldErrors map[string]string   `json:"fieldErrors"`
		Data        workspaceProjection `json:"data"`
	}
	if err := json.Unmarshal(fetched.Body, &result); err != nil {
		if text := strings.TrimSpace(string(fetched.Body)); response.StatusCode >= 400 && text != "" && len(text) < 300 {
			// A refusal before the action ran (a viewer's 403) is plain text.
			return projection, "", &workspaceRequestError{response.StatusCode, text, false}
		}
		return projection, "", fmt.Errorf("The server returned an incomplete workspace response")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || !result.OK {
		if result.Message == "" {
			result.Message = fmt.Sprintf("Edit failed (%d)", response.StatusCode)
		}
		for name, message := range result.FieldErrors {
			result.Message += " " + name + ": " + message
		}
		return projection, "", &workspaceRequestError{response.StatusCode, result.Message, false}
	}
	if result.Data.RefreshRequired || (result.Data.WriteRevision != "" && result.Data.WriteRevision != result.Data.Revision && result.Data.WriteRevision != result.Data.FileRevision) {
		if result.Message == "" {
			result.Message = "Saved. The score changed before the workspace refreshed."
		}
		return projection, "", &workspaceRequestError{response.StatusCode, result.Message, true}
	}
	if result.Data.WriteSourceRevision != "" && result.Data.WriteSourceRevision != result.Data.SourceRevision {
		return projection, "", &workspaceRequestError{response.StatusCode, "Saved. Project files changed before the workspace refreshed.", true}
	}
	return result.Data, result.Message, nil
}

type workspaceScroll struct {
	node      js.Value
	top, left float64
}

type workspaceEditorUpdate struct {
	node       js.Value
	key, raw   string
	value      string
	start, end int
	direction  string
	changed    bool
}

// The first-party editor normalizes whitespace-only LF lines on initial mount.
// Recognize exactly that rendering change; any other buffer difference remains
// a genuine draft. This mirrors native-editor.js's whitespace-only-line rule.
func workspaceEditorNormalized(raw string) string {
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		if strings.Trim(line, " \t") == "" {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

func (u *workspaceUI) seedEditorBaseline() {
	editor := u.root.Call("querySelector", "textarea#editor-content")
	if !workspacePresent(editor) {
		return
	}
	raw, rendered := workspaceString(editor, "defaultValue"), workspaceString(editor, "value")
	if rendered == raw || rendered == workspaceEditorNormalized(raw) {
		u.editors[workspaceDraftKey(editor)] = workspaceEditorBaseline{raw, rendered}
		editor.Set("defaultValue", rendered)
	}
}

func (u *workspaceUI) scrolled(event js.Value) {
	node := event.Get("target")
	if !u.owned(node) {
		return
	}
	for _, scroll := range u.scrolls {
		if scroll.node.Equal(node) {
			return
		}
	}
	u.scrolls = append(u.scrolls, workspaceScroll{node: node})
}

func (u *workspaceUI) captureScrolls() []workspaceScroll {
	retained := u.scrolls[:0]
	for _, scroll := range u.scrolls {
		if scroll.node.Get("isConnected").Bool() {
			scroll.top, scroll.left = scroll.node.Get("scrollTop").Float(), scroll.node.Get("scrollLeft").Float()
			retained = append(retained, scroll)
		}
	}
	u.scrolls = retained
	return append([]workspaceScroll(nil), retained...)
}

// workspaceRestoreScrolls puts back scroll positions captured before a patch.
func workspaceRestoreScrolls(scrolls []workspaceScroll, x, y float64) {
	for _, scroll := range scrolls {
		if scroll.node.Get("isConnected").Bool() {
			scroll.node.Set("scrollTop", scroll.top)
			scroll.node.Set("scrollLeft", scroll.left)
		}
	}
	if js.Global().Get("scrollX").Float() != x || js.Global().Get("scrollY").Float() != y {
		js.Global().Call("scrollTo", x, y)
	}
}

// workspaceSetRevisions writes a projection's revisions into the hidden
// revision fields under scope. An empty value, or a field rendered empty,
// is left alone, and so is the file revision of an unsaved Code draft: a
// later save of the draft takes the merge path.
func workspaceSetRevisions(scope js.Value, projection workspaceProjection) {
	fields := domCall(scope, "querySelectorAll", "input[type=hidden]:is([name=revision],[name=source_revision],[name=generation],[name=fileRevision],[name=diskRevision])")
	editor := domCall(scope, "querySelector", "textarea")
	for i := 0; i < fields.Length(); i++ {
		field, value := fields.Index(i), projection.FileRevision
		switch name := workspaceAttr(field, "name"); name {
		case "revision":
			value = projection.Revision
		case "source_revision":
			value = projection.SourceRevision
		case "generation":
			value = projection.Generation
		case "fileRevision":
			if workspacePresent(editor) && workspaceDirty(editor) {
				continue
			}
		}
		if current := workspaceString(field, "value"); value != "" && current != "" && current != value {
			field.Set("value", value)
			field.Set("defaultValue", value)
		}
	}
}

// workspaceFormEntries calls visit with each name and value a form sends, in
// order.
func workspaceFormEntries(form js.Value, visit func(name, value string)) {
	entries := js.Global().Get("FormData").New(form).Call("entries")
	for entry := entries.Call("next"); !entry.Get("done").Bool(); entry = entries.Call("next") {
		pair := entry.Get("value")
		visit(pair.Index(0).String(), pair.Index(1).String())
	}
}

func workspaceReadDraft(control js.Value) workspaceDraft {
	draft := workspaceDraft{value: workspaceString(control, "value")}
	if checked := control.Get("checked"); checked.Type() == js.TypeBoolean {
		value := checked.Bool()
		draft.checked = &value
	}
	if strings.EqualFold(workspaceString(control, "tagName"), "select") {
		draft.selected = map[string]bool{}
		options := control.Get("options")
		for i := 0; i < options.Length(); i++ {
			option := options.Index(i)
			draft.selected[workspaceString(option, "value")] = option.Get("selected").Bool()
		}
	}
	return draft
}

func workspaceParseHTML(raw string) (*html.Node, error) {
	document, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var body *html.Node
	var findBody func(*html.Node)
	findBody = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "body" {
			body = node
			return
		}
		for child := node.FirstChild; child != nil && body == nil; child = child.NextSibling {
			findBody(child)
		}
	}
	findBody(document)
	if body != nil {
		for child := body.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode {
				return child, nil
			}
		}
	}
	return nil, fmt.Errorf("The server returned an invalid workspace root")
}

func workspaceHTMLAttr(node *html.Node, name string) (string, bool) {
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val, true
		}
	}
	return "", false
}

func workspaceHTMLSetAttr(node *html.Node, name, value string) {
	for i := range node.Attr {
		if node.Attr[i].Key == name {
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, html.Attribute{Key: name, Val: value})
}

func workspaceHTMLBool(node *html.Node, name string, value bool) {
	if value {
		workspaceHTMLSetAttr(node, name, "")
		return
	}
	for i, attr := range node.Attr {
		if attr.Key == name {
			node.Attr = append(node.Attr[:i], node.Attr[i+1:]...)
			return
		}
	}
}

func workspaceHTMLWalk(node *html.Node, visit func(*html.Node)) {
	visit(node)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		workspaceHTMLWalk(child, visit)
	}
}

// A snapshot is local to one apply. A form can contain hundreds of cells.
// Collect its hidden identity fields once, even when every editable control
// and both reconciliation passes ask for the same form.
type workspaceSnapshot struct {
	forms map[*html.Node]string
	nodes int
}

func (s *workspaceSnapshot) identity(node *html.Node) string {
	if node.Type != html.ElementNode {
		return ""
	}
	if len(node.Attr) == 0 && node.Data != "form" {
		return ""
	}
	if node.Data == "form" {
		if key, ok := s.forms[node]; ok {
			return key
		}
	}
	key := ""
	for _, name := range []string{"data-gosx-key", "id", "key"} {
		if value, _ := workspaceHTMLAttr(node, name); value != "" {
			prefix := "key:"
			if name == "id" {
				prefix = "id:"
			}
			key = prefix + value
			break
		}
	}
	if node.Data == "form" {
		action, _ := workspaceHTMLAttr(node, "action")
		fields := map[string]string{}
		workspaceHTMLWalk(node, func(child *html.Node) {
			if child.Type == html.ElementNode && child.Data == "input" {
				kind, _ := workspaceHTMLAttr(child, "type")
				if kind == "hidden" {
					name, _ := workspaceHTMLAttr(child, "name")
					if _, exists := fields[name]; !exists {
						fields[name], _ = workspaceHTMLAttr(child, "value")
					}
				}
			}
		})
		key = formatFormIdentity(key, workspaceActionPath(action), fields)
		if s.forms == nil {
			s.forms = make(map[*html.Node]string, 16)
		}
		s.forms[node] = key
		return key
	}
	if key != "" {
		return key
	}
	if name, _ := workspaceHTMLAttr(node, "name"); name != "" {
		key = "name:" + strings.ToUpper(node.Data) + ":" + name
		kind, _ := workspaceHTMLAttr(node, "type")
		if node.Data == "button" || kind == "radio" {
			value, _ := workspaceHTMLAttr(node, "value")
			key += "/value:" + value
		}
		return key
	}
	return ""
}

// workspaceActionPath drops the origin from a form action. GoSX's managed
// navigation can leave the page's actions absolute while the server renders
// them relative; both name the same form.
func workspaceActionPath(action string) string {
	if at := strings.Index(action, "://"); at >= 0 {
		if path := strings.IndexByte(action[at+3:], '/'); path >= 0 {
			return action[at+3+path:]
		}
	}
	return action
}

func (s *workspaceSnapshot) draftKey(node *html.Node) string {
	name, _ := workspaceHTMLAttr(node, "name")
	kind, _ := workspaceHTMLAttr(node, "type")
	if name == "" || kind == "hidden" || kind == "file" {
		return ""
	}
	for form := node.Parent; form != nil; form = form.Parent {
		if form.Type == html.ElementNode && form.Data == "form" {
			key := s.identity(form) + "/control:" + name
			if kind == "radio" {
				value, _ := workspaceHTMLAttr(node, "value")
				key += "/" + value
			}
			return key
		}
	}
	return ""
}

func (s *workspaceSnapshot) controls(root *html.Node) map[string]*html.Node {
	s.nodes = 0
	controls := map[string]*html.Node{}
	workspaceHTMLWalk(root, func(node *html.Node) {
		if node.Type == html.ElementNode || node.Type == html.TextNode {
			s.nodes++
		}
		if node.Type == html.ElementNode && (node.Data == "input" || node.Data == "textarea" || node.Data == "select") {
			if key := s.draftKey(node); key != "" {
				controls[key] = node
			}
		}
	})
	return controls
}

func workspaceHTMLText(node *html.Node) string {
	var text strings.Builder
	workspaceHTMLWalk(node, func(child *html.Node) {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	})
	return text.String()
}

func workspaceHTMLOptionValue(node *html.Node) string {
	if value, exists := workspaceHTMLAttr(node, "value"); exists {
		return value
	}
	return workspaceHTMLText(node)
}

func workspaceHTMLValue(node *html.Node) string {
	if value, exists := workspaceHTMLAttr(node, "value"); exists {
		return value
	}
	if node.Data == "input" {
		kind, _ := workspaceHTMLAttr(node, "type")
		if kind == "checkbox" || kind == "radio" {
			return "on"
		}
	}
	if node.Data == "textarea" {
		return workspaceHTMLText(node)
	}
	if node.Data == "select" {
		first, selected := "", false
		workspaceHTMLWalk(node, func(option *html.Node) {
			if option.Type == html.ElementNode && option.Data == "option" {
				if !selected {
					first = workspaceHTMLOptionValue(option)
					selected = true
				}
				if _, exists := workspaceHTMLAttr(option, "selected"); exists {
					first = workspaceHTMLOptionValue(option)
				}
			}
		})
		return first
	}
	return ""
}

func (s *workspaceSnapshot) defaults(root *html.Node) map[string]workspaceDraft {
	defaults := map[string]workspaceDraft{}
	for key, control := range s.controls(root) {
		draft := workspaceDraft{value: workspaceHTMLValue(control)}
		if control.Data == "input" {
			_, checked := workspaceHTMLAttr(control, "checked")
			draft.checked = &checked
		}
		if control.Data == "select" {
			draft.selected = map[string]bool{}
			var first *html.Node
			anySelected := false
			workspaceHTMLWalk(control, func(option *html.Node) {
				if option.Type == html.ElementNode && option.Data == "option" {
					if first == nil {
						first = option
					}
					_, selected := workspaceHTMLAttr(option, "selected")
					anySelected = anySelected || selected
					draft.selected[workspaceHTMLOptionValue(option)] = selected
				}
			})
			_, multiple := workspaceHTMLAttr(control, "multiple")
			sizeText, _ := workspaceHTMLAttr(control, "size")
			size, _ := strconv.Atoi(sizeText)
			if !anySelected && !multiple && size <= 1 && first != nil {
				workspaceHTMLBool(first, "selected", true)
				draft.selected[workspaceHTMLOptionValue(first)] = true
			}
		}
		defaults[key] = draft
	}
	return defaults
}

func workspaceHTMLSetControl(node *html.Node, draft workspaceDraft) {
	workspaceHTMLSetAttr(node, "value", draft.value)
	if draft.checked != nil {
		workspaceHTMLBool(node, "checked", *draft.checked)
	}
	if node.Data == "select" {
		workspaceHTMLWalk(node, func(option *html.Node) {
			if option.Type == html.ElementNode && option.Data == "option" {
				workspaceHTMLBool(option, "selected", draft.selected[workspaceHTMLOptionValue(option)])
			}
		})
	}
}

func workspaceHTMLClone(node *html.Node) *html.Node {
	clone := &html.Node{Type: node.Type, DataAtom: node.DataAtom, Data: node.Data, Namespace: node.Namespace, Attr: append([]html.Attribute(nil), node.Attr...)}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		clone.AppendChild(workspaceHTMLClone(child))
	}
	return clone
}

func workspaceHTMLOpaque(node *html.Node) (bool, string) {
	engine, _ := workspaceHTMLAttr(node, "data-gosx-engine")
	island, hasIsland := workspaceHTMLAttr(node, "data-gosx-island")
	surface, hasSurface := workspaceHTMLAttr(node, "data-gosx-runtime-surface")
	_, hasEngine := workspaceHTMLAttr(node, "data-gosx-engine")
	opaque := (hasEngine || hasIsland || hasSurface || node.Data == "canvas" || node.Data == "audio" || node.Data == "video" || node.Data == "iframe") && engine != "CicadaTakes" && engine != "CicadaVocalLanes" && engine != "CicadaAutomationCurve"
	return opaque, engine + "/" + island + "/" + surface
}

func (s *workspaceSnapshot) preserve(current, next *html.Node) {
	if current.Type != html.ElementNode || next.Type != html.ElementNode || current.Data != next.Data {
		return
	}
	// Peak paths belong to immutable takes. Keep the loaded SVG geometry while
	// its canonical placement/width and surrounding comp choices can update.
	if wave, ok := workspaceHTMLAttr(current, "data-vocal-wave-svg"); ok {
		if nextWave, _ := workspaceHTMLAttr(next, "data-vocal-wave-svg"); wave == nextWave {
			for next.FirstChild != nil {
				next.RemoveChild(next.FirstChild)
			}
			for child := current.FirstChild; child != nil; child = child.NextSibling {
				next.AppendChild(workspaceHTMLClone(child))
			}
			return
		}
	}
	// The native SSR toolbar is hidden until its engine mounts. Reintroducing
	// that fallback state during each canonical patch briefly shrinks the page
	// and can trigger scroll anchoring or viewport clamping before it reopens.
	if _, tools := workspaceHTMLAttr(current, "data-workspace-tools"); tools {
		if _, nextTools := workspaceHTMLAttr(next, "data-workspace-tools"); nextTools {
			_, hidden := workspaceHTMLAttr(current, "hidden")
			workspaceHTMLBool(next, "hidden", hidden)
		}
	}
	if tool, exists := workspaceHTMLAttr(current, "data-workspace-tool"); exists {
		if nextTool, _ := workspaceHTMLAttr(next, "data-workspace-tool"); tool == nextTool {
			if pressed, exists := workspaceHTMLAttr(current, "aria-pressed"); exists {
				workspaceHTMLSetAttr(next, "aria-pressed", pressed)
			}
		}
	}
	if _, help := workspaceHTMLAttr(current, "data-workspace-help"); help {
		if _, nextHelp := workspaceHTMLAttr(next, "data-workspace-help"); nextHelp {
			for next.FirstChild != nil {
				next.RemoveChild(next.FirstChild)
			}
			for child := current.FirstChild; child != nil; child = child.NextSibling {
				next.AppendChild(workspaceHTMLClone(child))
			}
			return
		}
	}
	if opaque, kind := workspaceHTMLOpaque(current); opaque && s.identity(current) != "" && s.identity(current) == s.identity(next) {
		if nextOpaque, nextKind := workspaceHTMLOpaque(next); nextOpaque && nextKind == kind {
			if current.Data != "audio" && current.Data != "video" && current.Data != "iframe" {
				next.Attr = append([]html.Attribute(nil), current.Attr...)
			}
			for next.FirstChild != nil {
				next.RemoveChild(next.FirstChild)
			}
			for child := current.FirstChild; child != nil; child = child.NextSibling {
				next.AppendChild(workspaceHTMLClone(child))
			}
			return
		}
	}
	if held, exists := workspaceHTMLAttr(current, "data-workspace-held"); exists {
		workspaceHTMLSetAttr(next, "data-workspace-held", held)
	}
	if pending, exists := workspaceHTMLAttr(current, "data-workspace-pending"); exists {
		workspaceHTMLSetAttr(next, "data-workspace-pending", pending)
		// A still-pending piano-roll prediction survives the answer to an
		// earlier edit. The incoming render is its new confirmed state.
		if _, painted := workspaceHTMLAttr(current, "data-pending-paint"); painted {
			active, _ := workspaceHTMLAttr(next, "data-active")
			workspaceHTMLSetAttr(next, "data-confirmed-active", active)
			workspaceHTMLSetAttr(next, "data-confirmed-text", workspaceHTMLText(next))
			workspaceHTMLSetAttr(next, "data-pending-paint", "")
			for _, name := range []string{"data-active", "aria-pressed"} {
				if value, ok := workspaceHTMLAttr(current, name); ok {
					workspaceHTMLSetAttr(next, name, value)
				}
			}
			for next.FirstChild != nil {
				next.RemoveChild(next.FirstChild)
			}
			if text := workspaceHTMLText(current); text != "" {
				next.AppendChild(&html.Node{Type: html.TextNode, Data: text})
			}
			return
		}
	}
	// Browser state that the server never renders: the shell's record of an
	// edited control and its baseline, and an open disclosure's trigger.
	for _, name := range []string{"data-edited", "data-baseline", "aria-expanded"} {
		if value, exists := workspaceHTMLAttr(current, name); exists {
			workspaceHTMLSetAttr(next, name, value)
		}
	}
	if current.Data == "details" {
		_, open := workspaceHTMLAttr(current, "open")
		workspaceHTMLBool(next, "open", open)
	}
	// Leaf elements and text-only nodes have no element children to
	// reconcile. Piano rolls contain many such nodes.
	if current.FirstChild == nil || next.FirstChild == nil ||
		(current.FirstChild.NextSibling == nil && current.FirstChild.Type != html.ElementNode) ||
		(next.FirstChild.NextSibling == nil && next.FirstChild.Type != html.ElementNode) {
		return
	}
	var oldChildren []*html.Node
	var byKey map[string]*html.Node
	for child := current.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			oldChildren = append(oldChildren, child)
			if key := s.identity(child); key != "" {
				if byKey == nil {
					byKey = make(map[string]*html.Node)
				}
				byKey[key] = child
			}
		}
	}
	index := 0
	for child := next.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		key := s.identity(child)
		old := byKey[key]
		if old == nil && key == "" && index < len(oldChildren) && s.identity(oldChildren[index]) == "" {
			old = oldChildren[index]
		}
		if old != nil {
			s.preserve(old, child)
		}
		index++
	}
}

func (s *workspaceSnapshot) tree(root *html.Node) *vm.ResolvedTree {
	tree := &vm.ResolvedTree{Nodes: make([]vm.ResolvedNode, 0, s.nodes)}
	var appendNode func(*html.Node, string) int
	appendNode = func(node *html.Node, path string) int {
		if node.Type != html.ElementNode && node.Type != html.TextNode {
			return -1
		}
		resolved := vm.ResolvedNode{Key: s.identity(node)}
		if resolved.Key == "" {
			resolved.Key = "position:" + path
		} else {
			// Descendant positions belong to this stable parent. A recovery
			// notice inserted before it must not change its unkeyed children.
			path = resolved.Key
		}
		if node.Type == html.TextNode {
			resolved.Text = node.Data
		} else {
			resolved.Tag = node.Data
			if len(node.Attr) > 0 {
				resolved.Attrs = make([]vm.ResolvedAttr, 0, len(node.Attr))
			}
			for _, attr := range node.Attr {
				if attr.Key != "value" && attr.Key != "checked" && attr.Key != "selected" {
					name := attr.Key
					if attr.Namespace != "" {
						name = attr.Namespace + ":" + name
					}
					resolved.Attrs = append(resolved.Attrs, vm.ResolvedAttr{Name: name, Value: attr.Val})
				}
			}
			if node.Data == "input" || node.Data == "select" || node.Data == "textarea" {
				if kind, _ := workspaceHTMLAttr(node, "type"); kind != "file" {
					resolved.Attrs = append(resolved.Attrs, vm.ResolvedAttr{Name: "value", Value: workspaceHTMLValue(node)})
				}
			} else if value, exists := workspaceHTMLAttr(node, "value"); exists {
				resolved.Attrs = append(resolved.Attrs, vm.ResolvedAttr{Name: "value", Value: value})
			}
			for _, name := range []string{"checked", "selected"} {
				if _, exists := workspaceHTMLAttr(node, name); exists {
					resolved.Attrs = append(resolved.Attrs, vm.ResolvedAttr{Name: name, Bool: true})
				}
			}
		}
		index := len(tree.Nodes)
		tree.Nodes = append(tree.Nodes, resolved)
		position := 0
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			// Plain concatenation: fmt.Sprintf per node dominated tree building
			// for a large piano roll in Go/WASM.
			childIndex := appendNode(child, path+"/"+strconv.Itoa(position))
			if childIndex >= 0 {
				tree.Nodes[index].Children = append(tree.Nodes[index].Children, childIndex)
			}
			position++
		}
		return index
	}
	appendNode(root, "root")
	return tree
}

func (u *workspaceUI) apply(projection workspaceProjection, job workspaceJob) (err error) {
	// Reconcile Session input and audio surfaces through GoSX navigation.
	currentURL, _ := url.Parse(workspaceLocation())
	nextURL, safe := workspaceURL(projection.Location)
	if job.target == "/__actions/audio" && safe && currentURL.Query().Get("panel") != nextURL.Query().Get("panel") {
		if studioNavigate(nextURL.RequestURI()) {
			return nil
		}
		return fmt.Errorf("Audio settings saved. Session could not open in place.")
	}

	started := time.Now()
	measurements := map[string]float64{}
	phase := func(name string) {
		measurements[name] = float64(time.Since(started).Microseconds()) / 1000
		started = time.Now()
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("The workspace view could not be updated")
		}
	}()
	if projection.HTML == "" || projection.Revision == "" {
		return fmt.Errorf("The server returned no canonical workspace")
	}
	document := js.Global().Get("document")
	current := u.root.Get("firstElementChild")
	if !workspacePresent(current) {
		return fmt.Errorf("The server returned an invalid workspace root")
	}
	scrolls := u.captureScrolls()
	x, y := js.Global().Get("scrollX").Float(), js.Global().Get("scrollY").Float()
	nodes, ops, err := u.applyTree(current, "cicada-workspace", projection.HTML, job, phase)
	if err != nil {
		return err
	}
	u.syncTools()
	// Owned editor/live DOM is retained, including its nested forms. A
	// confirmed projection still advances those forms' concurrency token.
	workspaceSetRevisions(u.root, projection)
	workspaceRestoreScrolls(scrolls, x, y)
	if projection.Title != "" {
		document.Set("title", projection.Title)
	}
	if projection.Location != "" {
		if location, safe := workspaceURL(projection.Location); safe {
			js.Global().Get("history").Call("replaceState", js.Null(), "", location.RequestURI()+workspaceFragment(location))
		}
	}
	phase("finish")
	// Canonical take lanes can gain new passes or comp regions while retaining
	// their delegated pointer controls and already loaded waveform geometry.
	// The Go consumers are called directly: a DOM listener in Go would run
	// nested inside this call to JavaScript (see workspaceUpdated). The event
	// stays for page scripts.
	workspaceUpdated.run()
	document.Call("dispatchEvent", js.Global().Get("Event").New("cicada:workspace-updated"))
	if location, _ := url.Parse(workspaceLocation()); location.Query().Get("__workspace_profile") == "1" || workspaceAttr(u.root, "data-workspace-profile") == "true" {
		measurements["nodes"] = float64(nodes)
		measurements["ops"] = float64(ops)
		encoded, _ := json.Marshal(measurements)
		u.root.Call("setAttribute", "data-workspace-timing", string(encoded))
	}
	return nil
}

// applyTree patches one server-rendered subtree in place. current is the first
// element child of the element whose id is patchID, and markup is its new
// rendering. It keeps engine mounts, open details, unsaved controls and pending
// markers, diffs the two trees in Go and applies GoSX's patch receiver. It
// returns the size of the new tree and the number of patch operations.
func (u *workspaceUI) applyTree(current js.Value, patchID, markup string, job workspaceJob, phase func(string)) (int, int, error) {
	if phase == nil {
		phase = func(string) {}
	}
	workspaceFormKeys = make(map[int]string, 32)
	defer func() { workspaceFormKeys = make(map[int]string, 32) }()
	// Native modals must release the top layer before a patch can remove
	// their open attribute. Removing it alone can leave the workspace inert.
	dialogs := current.Call("querySelectorAll", "dialog[open]")
	for i := 0; i < dialogs.Length(); i++ {
		dialogs.Index(i).Call("close")
	}
	// Browser-native serialization is one boundary crossing. Parse and walk the
	// snapshots in Go so a large piano roll does not require thousands of DOM
	// property reads for every queued note.
	previousHTML, err := workspaceParseHTML(workspaceString(current, "outerHTML"))
	if err != nil {
		return 0, 0, err
	}
	nextHTML, err := workspaceParseHTML(markup)
	if err != nil || previousHTML.Data != nextHTML.Data {
		return 0, 0, fmt.Errorf("The server returned an invalid workspace root")
	}
	phase("parse")
	var previous, next workspaceSnapshot
	defaults := next.defaults(nextHTML)
	var accepted []js.Value
	for _, control := range job.controls {
		if control.node.Get("isConnected").Bool() && control.signature == workspaceControlSignature(control.node) {
			accepted = append(accepted, control.node)
		}
	}
	controls := current.Call("querySelectorAll", workspaceEditable)
	previousControls := previous.controls(previousHTML)
	keep := map[string]workspaceDraft{}
	canonicalEditors := map[string]workspaceDraft{}
	var editorUpdates []workspaceEditorUpdate
	for i := 0; i < controls.Length(); i++ {
		control := controls.Index(i)
		key := workspaceDraftKey(control)
		canonical, canonicalExists := defaults[key]
		canonicalRaw := canonical.value
		if workspaceAttr(control, "id") == "editor-content" && canonicalExists {
			if baseline, exists := u.editors[key]; exists && baseline.raw == canonicalRaw {
				canonical.value = baseline.rendered
				defaults[key] = canonical
			}
		}
		draft := workspaceReadDraft(control)
		if node := previousControls[key]; node != nil {
			workspaceHTMLSetControl(node, draft)
		}
		if u.keepControl(control, key, draft, job) {
			keep[key] = draft
		} else if workspaceAttr(control, "id") == "editor-content" {
			if canonicalExists {
				canonicalEditors[key] = canonical
				editorUpdates = append(editorUpdates, workspaceEditorUpdate{node: control, key: key, raw: canonicalRaw, value: canonical.value, start: control.Get("selectionStart").Int(), end: control.Get("selectionEnd").Int(), direction: workspaceString(control, "selectionDirection"), changed: draft.value != canonical.value})
			}
		}
	}
	previous.preserve(previousHTML, nextHTML)
	nextControls := next.controls(nextHTML)
	for key, draft := range keep {
		if node := nextControls[key]; node != nil {
			workspaceHTMLSetControl(node, draft)
		}
	}
	for key, draft := range u.drafts {
		if node := nextControls[key]; node != nil {
			workspaceHTMLSetControl(node, draft)
		}
	}
	// The first-party editor keeps its mounted DOM/listeners. A clean or
	// acknowledged buffer still follows canonical Undo, Redo and Format text.
	for key, canonical := range canonicalEditors {
		if node := nextControls[key]; node != nil {
			workspaceHTMLSetControl(node, canonical)
		}
	}
	phase("state")
	previousTree, nextTree := previous.tree(previousHTML), next.tree(nextHTML)
	ops := vm.ReconcileTrees(previousTree, nextTree, nil)
	encoded, err := workspaceEncodePatches(ops)
	if err != nil {
		return 0, 0, err
	}
	phase("diff")
	u.patch.Invoke(patchID, string(encoded))
	// The patch may have changed a form's hidden fields, so cached identities
	// are dropped here -- but the map is replaced, not nilled: the
	// workspaceSetDefaults below keys controls by form identity and gets the
	// same O(1) cached lookups instead of a fresh field scan per form.
	workspaceFormKeys = make(map[int]string, 32)
	phase("patch")
	for _, control := range accepted {
		if control.Get("isConnected").Bool() {
			workspaceAcceptControl(control)
		}
	}
	if patched := js.Global().Get("document").Call("getElementById", patchID); workspacePresent(patched) && workspacePresent(patched.Get("firstElementChild")) {
		workspaceSetDefaults(patched.Get("firstElementChild"), defaults)
	}
	for _, editor := range editorUpdates {
		if !editor.node.Get("isConnected").Bool() {
			continue
		}
		if editor.changed {
			if workspaceString(editor.node, "value") != editor.value {
				editor.node.Set("value", editor.value)
			}
			// The new canonical text is the clean baseline before the editor
			// sees it, so recovery and the unsaved-work check do not read the
			// update as a draft.
			editor.node.Set("defaultValue", editor.value)
			editor.node.Call("setSelectionRange", editor.start, editor.end, editor.direction)
			// Let the editor's own renderer normalize and rehighlight its buffer.
			// This is synchronous; a real in-flight draft was excluded above.
			editor.node.Call("dispatchEvent", js.Global().Get("Event").New("input", map[string]any{"bubbles": true}))
		}
		// Keep raw source separate from the editor's rendered clean baseline.
		// Reapplying the same canonical source must not create a false draft or
		// rewrite a normalized buffer. Unchanged saves preserve the exact caret.
		rendered := workspaceString(editor.node, "value")
		editor.node.Set("defaultValue", rendered)
		if editor.node.Call("hasAttribute", "data-baseline").Bool() {
			editor.node.Call("setAttribute", "data-baseline", rendered)
		}
		editor.node.Call("removeAttribute", "data-edited")
		u.editors[editor.key] = workspaceEditorBaseline{editor.raw, rendered}
	}
	return len(nextTree.Nodes), len(ops), nil
}

// GoSX's SetValue operation deliberately updates the live value property. A
// server projection also supplies the new reset/dirty baseline, including for
// controls that the patch receiver just created. Keep the live draft while
// applying that baseline, so later unrelated changes do not mistake a clean
// newly-created control for an unsaved edit.
func workspaceSetDefaults(root js.Value, defaults map[string]workspaceDraft) {
	if len(defaults) == 0 {
		return
	}
	controls := root.Call("querySelectorAll", workspaceEditable)
	for i := 0; i < controls.Length(); i++ {
		control := controls.Index(i)
		baseline, exists := defaults[workspaceDraftKey(control)]
		if !exists {
			continue
		}
		tag := strings.ToLower(workspaceString(control, "tagName"))
		if (tag == "input" || tag == "textarea") && workspaceString(control, "defaultValue") != baseline.value {
			value := workspaceString(control, "value")
			control.Set("defaultValue", baseline.value)
			if workspaceString(control, "value") != value {
				control.Set("value", value)
			}
		}
		// Only an input has a checked state: a select or textarea that shares
		// a draft key with an input must not be read as one.
		if baseline.checked != nil && tag == "input" && control.Get("defaultChecked").Bool() != *baseline.checked {
			checked := control.Get("checked").Bool()
			control.Set("defaultChecked", *baseline.checked)
			control.Set("checked", checked)
		}
		if tag == "select" {
			options := control.Get("options")
			changed := false
			for j := 0; j < options.Length(); j++ {
				option := options.Index(j)
				if option.Get("defaultSelected").Bool() != baseline.selected[workspaceString(option, "value")] {
					changed = true
					break
				}
			}
			if !changed {
				continue
			}
			selected := make([]bool, options.Length())
			for j := 0; j < options.Length(); j++ {
				selected[j] = options.Index(j).Get("selected").Bool()
			}
			for j := 0; j < options.Length(); j++ {
				option := options.Index(j)
				option.Set("defaultSelected", baseline.selected[workspaceString(option, "value")])
			}
			for j, value := range selected {
				options.Index(j).Set("selected", value)
			}
		}
	}
}

func workspaceAcceptControl(node js.Value) {
	tag := strings.ToLower(workspaceString(node, "tagName"))
	if (tag == "input" || tag == "textarea") && workspaceString(node, "type") != "file" {
		node.Set("defaultValue", workspaceString(node, "value"))
	}
	if value := node.Get("checked"); value.Type() == js.TypeBoolean {
		node.Set("defaultChecked", value.Bool())
	}
	if tag == "select" {
		options := node.Get("options")
		for i := 0; i < options.Length(); i++ {
			option := options.Index(i)
			option.Set("defaultSelected", option.Get("selected").Bool())
		}
	}
}

func workspaceFragment(location *url.URL) string {
	if location.Fragment == "" {
		return ""
	}
	return "#" + location.EscapedFragment()
}

func workspaceControls(form js.Value) []workspaceControl {
	nodes := form.Call("querySelectorAll", "input, select, textarea")
	out := make([]workspaceControl, 0, nodes.Length())
	for i := 0; i < nodes.Length(); i++ {
		node := nodes.Index(i)
		out = append(out, workspaceControl{node, workspaceControlSignature(node)})
	}
	return out
}

func workspaceControlSignature(node js.Value) string {
	signature := workspaceString(node, "value")
	if checked := node.Get("checked"); checked.Type() == js.TypeBoolean {
		signature += fmt.Sprintf("/%t", checked.Bool())
	}
	if strings.EqualFold(workspaceString(node, "tagName"), "select") {
		options := node.Get("options")
		for i := 0; i < options.Length(); i++ {
			signature += fmt.Sprintf("/%t", options.Index(i).Get("selected").Bool())
		}
	}
	return signature
}

func workspaceDirty(node js.Value) bool {
	tag := strings.ToLower(workspaceString(node, "tagName"))
	if tag == "input" {
		kind := strings.ToLower(workspaceString(node, "type"))
		if kind == "hidden" {
			return false
		}
		if kind == "checkbox" || kind == "radio" {
			return node.Get("checked").Bool() != node.Get("defaultChecked").Bool()
		}
		return workspaceString(node, "value") != workspaceString(node, "defaultValue")
	}
	if tag == "textarea" {
		return workspaceString(node, "value") != workspaceString(node, "defaultValue")
	}
	if tag == "select" {
		options := node.Get("options")
		for i := 0; i < options.Length(); i++ {
			option := options.Index(i)
			if option.Get("selected").Bool() != option.Get("defaultSelected").Bool() {
				return true
			}
		}
	}
	return false
}

// keepControl decides both whether to preserve a live control and whether
// to retain a draft if this patch removes it. A user may have edited a
// submitted control while the request was in flight, even back to its
// default. Preserve that value in place but only cache actual dirty drafts.
func (u *workspaceUI) keepControl(node js.Value, key string, draft workspaceDraft, job workspaceJob) bool {
	submitted, accepted := false, false
	for _, c := range job.controls {
		if c.node.Equal(node) {
			submitted = workspacePresent(job.form) && job.form.Call("contains", node).Bool()
			accepted = c.signature == workspaceControlSignature(node)
			break
		}
	}
	dirty := workspaceDirty(node)
	if key != "" {
		if accepted || !dirty {
			delete(u.drafts, key)
		} else {
			if _, exists := u.drafts[key]; !exists && len(u.drafts) >= 512 {
				for old := range u.drafts {
					delete(u.drafts, old)
					break
				}
			}
			u.drafts[key] = draft
		}
	}
	if submitted {
		return !accepted
	}
	return dirty
}

// workspaceFormKeys caches form identities by an integer ID stamped on the
// form element as __cicadaFID: an O(1) map lookup replaces the former linear
// scan over cached js.Values, and the ID stamp replaces identity comparison.
// Each form's identity costs one hidden-field scan (see workspaceIdentity);
// every control then asks for its form's identity several times for free.
// The patch can change a form's hidden fields, so applyTree replaces the map
// right after patching (and again on return) while the monotonic
// workspaceFormNextID never reuses an ID a surviving node still carries:
// a miss simply rescans and recaches under the node's existing ID.
var workspaceFormKeys map[int]string

var workspaceFormNextID int

func workspaceIdentity(node js.Value) string {
	if node.Get("nodeType").Int() != 1 {
		return ""
	}
	key := ""
	if value := workspaceAttr(node, "data-gosx-key"); value != "" {
		key = "key:" + value
	} else if value := workspaceAttr(node, "id"); value != "" {
		key = "id:" + value
	} else if value := workspaceAttr(node, "key"); value != "" {
		key = "key:" + value
	}
	if strings.EqualFold(workspaceString(node, "tagName"), "form") {
		// A step inspector is a different semantic form when its hidden step,
		// lane or pattern changes, even when its visual container keeps an ID.
		idValue := node.Get("__cicadaFID")
		id := 0
		if idValue.Type() == js.TypeNumber {
			id = idValue.Int()
		}
		if id == 0 {
			workspaceFormNextID++
			id = workspaceFormNextID
			node.Set("__cicadaFID", id)
		}
		if workspaceFormKeys == nil {
			workspaceFormKeys = make(map[int]string, 32)
		}
		if known, ok := workspaceFormKeys[id]; ok {
			return known
		}
		// One scan of every hidden field, instead of one querySelector per
		// identity field; formatFormIdentity picks the fields that matter, in
		// the same order the per-field scan produced.
		hidden := map[string]string{}
		fields := node.Call("querySelectorAll", "input[type=hidden]")
		for i := 0; i < fields.Length(); i++ {
			field := fields.Index(i)
			if name := workspaceAttr(field, "name"); name != "" {
				// First hidden field of a name wins, as querySelector did.
				if _, seen := hidden[name]; !seen {
					hidden[name] = workspaceString(field, "value")
				}
			}
		}
		key = formatFormIdentity(key, workspaceActionPath(workspaceAttr(node, "action")), hidden)
		workspaceFormKeys[id] = key
		return key
	}
	if key != "" {
		return key
	}
	if name := workspaceAttr(node, "name"); name != "" {
		key := "name:" + workspaceString(node, "tagName") + ":" + name
		if strings.EqualFold(workspaceString(node, "tagName"), "button") || workspaceString(node, "type") == "radio" {
			key += "/value:" + workspaceString(node, "value")
		}
		return key
	}
	return ""
}

func workspaceDraftKey(control js.Value) string {
	nameValue := control.Call("getAttribute", "name")
	if nameValue.IsNull() || nameValue.String() == "" {
		return ""
	}
	name := nameValue.String()
	kind := workspaceString(control, "type")
	if kind == "hidden" || kind == "file" {
		return ""
	}
	form := control.Get("form")
	if !workspacePresent(form) {
		return ""
	}
	// A form's stamped identity is stable throughout either side of an
	// apply. Most controls hit the cache, so avoid rescanning its tag and
	// identity attributes on each lookup. applyTree clears the cache after
	// the patch changes the form's hidden fields.
	identity := ""
	if id := form.Get("__cicadaFID"); id.Type() == js.TypeNumber {
		identity = workspaceFormKeys[id.Int()]
	}
	if identity == "" {
		identity = workspaceIdentity(form)
	}
	key := identity + "/control:" + name
	if kind == "radio" {
		key += "/" + workspaceString(control, "value")
	}
	return key
}

func workspaceScrolls(root js.Value) []workspaceScroll {
	nodes := root.Call("querySelectorAll", "*")
	out := []workspaceScroll{{root, root.Get("scrollTop").Float(), root.Get("scrollLeft").Float()}}
	for i := 0; i < nodes.Length(); i++ {
		node := nodes.Index(i)
		top, left := node.Get("scrollTop").Float(), node.Get("scrollLeft").Float()
		if top != 0 || left != 0 {
			out = append(out, workspaceScroll{node, top, left})
		}
	}
	return out
}

// Poll a compact content fingerprint, then reuse the workspace patch path.
// It refreshes clean editors and projections while retaining unsaved drafts.
//
// This tab's own saves already return projections, so only a revision it has
// not rendered is another editor's change. The refresh waits while gestures are
// queued or running, reads the location when it runs, and is tried once for
// each revision on disk, so it cannot undo a step change the user just made.
func (u *workspaceUI) watchFiles() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	requested := ""
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
		var state struct {
			Revision string `json:"projectRevision"`
		}
		err := readNativeJSON(u.ctx, "/api/revision", 3*time.Second, 4096, &state)
		if err != nil || state.Revision == "" || state.Revision == requested || state.Revision == u.renderedProject() {
			continue
		}
		if u.blocked.Load() || u.busy.Load() || len(u.jobs) > 0 {
			// Try again on the next tick, when the user's gestures have settled.
			continue
		}
		requested = state.Revision
		u.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined()})
	}
}

func (u *workspaceUI) renderedProject() string {
	revision, _ := u.projectRevision.Load().(string)
	return revision
}
