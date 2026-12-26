//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/host/midi"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx/client/browser"
	enginewasm "m31labs.dev/gosx/engine/wasm"
	"m31labs.dev/gosx/signal"
)

type liveProps struct {
	CSRF              string                `json:"csrf"`
	Revision          string                `json:"revision"`
	BPM               float64               `json:"bpm"`
	Meter             string                `json:"meter"`
	TrackPatterns     map[string][]string   `json:"trackPatterns"`
	LibraryPatterns   map[string]bool       `json:"libraryPatterns"`
	ExpressionTracks  map[string]bool       `json:"expressionTracks"`
	PackTracks        map[string]bool       `json:"packTracks"`
	PackArticulations map[string][]string   `json:"packArticulations"`
	NativeMIDI        bool                  `json:"nativeMIDI"`
	PersistentNotes   bool                  `json:"persistentNotes"`
	Preview           string                `json:"preview"`
	PortableMIDI      *control.PortableMIDI `json:"portableMIDI"`
	DrumTracks        map[string]bool       `json:"drumTracks"`
	OverdubTrack      string                `json:"overdubTrack"`
	OverdubPlacement  string                `json:"overdubPlacement"`
	ArmOverdub        bool                  `json:"armOverdub"`
}
type liveMapping struct {
	Device     string `json:"device"`
	DeviceName string `json:"deviceName,omitempty"`
	Channel    int    `json:"channel"`
	CC         *int   `json:"cc,omitempty"`
	Note       *int   `json:"note,omitempty"`
	Address    string `json:"address,omitempty"`
	Action     string `json:"action,omitempty"`
}
type liveHeld struct {
	Track string
	Note  int
}
type liveMIDIGroup struct {
	Device string
	Tracks map[string]bool
}
type liveJob struct {
	Action string
	Values map[string]string
}

type liveEvent struct {
	Target   js.Value
	Name     string
	Callback js.Func
}
type liveUI struct {
	root                 js.Value
	props                liveProps
	lease                string
	sequence             uint64
	ctx                  context.Context
	cancel               context.CancelFunc
	closed               atomic.Bool
	jobs                 chan *liveJob
	expressionJobs       map[string]*liveJob
	midiNotes            midi.NoteInput
	wireIDs              map[string]uint16
	vibratoDepth         float64
	gesturePoints        int
	pendingShared        map[uint64][]control.NoteExpression
	monitorGroups        map[uint64]liveMIDIGroup
	sharedLease          bool
	events               []liveEvent
	status               *signal.Signal[string]
	held                 map[string]liveHeld
	counts               map[liveHeld]int
	active               map[string]int
	takes                []control.Recording
	takeID               string
	takeRevision         string
	sourceRevision       string
	generation           string
	takeSourceRevision   string
	takeGeneration       string
	takeSequence         uint64
	takeDirty            bool
	checkpointWake       chan struct{}
	finishing            bool
	checkingTake         bool
	recording            bool
	overdub              *liveOverdub
	armDeadline          time.Time
	clockEpoch           uint64
	playhead             control.Playhead
	playing              bool
	sampled              time.Time
	learning             bool
	midiReady            bool
	mappings             []liveMapping
	descriptors          map[string]control.Descriptor
	addresses            map[string]string
	midi                 js.Value
	midiWatcher          js.Func
	midiRequest          bool
	midiEvents           []liveEvent
	webMIDIPorts         map[string]bool
	nativeMIDICancel     context.CancelFunc
	nativeMIDIGeneration uint64
	midiNames            map[string]string
	localMIDIPorts       map[string]string
	midiPickupValues     map[string]*float64
	midiPickups          map[string]*control.MIDIPickup
	localMIDIRevision    string
	nativeMIDINames      []string
}

func mountLive(host enginewasm.Context) (enginewasm.Handle, error) {
	var props liveProps
	if err := host.DecodeProps(&props); err != nil {
		return nil, err
	}
	root := host.Mount()
	if root.IsNull() {
		return nil, fmt.Errorf("live panel is missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	u := &liveUI{root: root, props: props, lease: js.Global().Get("crypto").Call("randomUUID").String(), ctx: ctx, cancel: cancel, jobs: make(chan *liveJob, 128), expressionJobs: map[string]*liveJob{}, wireIDs: map[string]uint16{}, status: signal.New("Press Play, then use the note keys or enable MIDI."), held: map[string]liveHeld{}, counts: map[liveHeld]int{}, active: map[string]int{}, descriptors: map[string]control.Descriptor{}, addresses: map[string]string{}, midiPickups: map[string]*control.MIDIPickup{}, midi: js.Undefined()}
	u.loadMappings()
	u.midiNames = map[string]string{}
	if u.props.PortableMIDI != nil {
		go u.loadPortableMIDIPorts()
	}
	u.checkpointWake = make(chan struct{}, 1)
	u.loadSettings()
	if props.OverdubTrack != "" {
		selectTrack := u.query("[data-live-acid]")
		options := selectTrack.Get("options")
		for i := 0; i < options.Length(); i++ {
			if options.Index(i).Get("value").String() == props.OverdubTrack {
				selectTrack.Set("value", props.OverdubTrack)
				break
			}
		}
	}
	u.midiNotes.Mode = u.selected("[data-live-midimode]")
	u.refreshPatterns()
	watch := signal.Watch(func() { root.Call("querySelector", "[data-live-status]").Set("textContent", u.status.Get()) })
	revisionWatch := signal.Watch(func() {
		if version := engineVersion(root, confirmedWorkspaceVersion.Get()); version.Revision != "" && !u.closed.Load() {
			u.props.Revision, u.sourceRevision, u.generation = version.Revision, version.SourceRevision, version.Generation
		}
	})
	u.bindControls()
	u.renderMappings()
	u.restoreTake()
	if props.ArmOverdub && len(u.takes) == 0 {
		u.armDeadline = time.Now().Add(6 * time.Second)
		u.status.Set("Starting the clip loop…")
	}
	u.syncControls()
	go u.runCommands()
	go u.poll()
	go u.checkpointNotes()
	u.resumeMIDI()
	releaseUnsaved := holdUnsavedWork("live", func() bool { return len(u.takes) > 0 || u.recording || len(u.held) > 0 })
	heldLiveNotes.Store(u.lease, func() bool { return len(u.held) > 0 })
	return enginewasm.HandleFunc(func() {
		if u.closed.Swap(true) {
			return
		}
		releaseUnsaved()
		heldLiveNotes.Delete(u.lease)
		u.closeNotes()
		if u.nativeMIDICancel != nil {
			u.nativeMIDICancel()
		}
		u.saveTake()
		u.clearWebMIDIPorts()
		if !u.midi.IsUndefined() {
			u.midi.Call("removeEventListener", "statechange", u.midiWatcher)
			u.midiWatcher.Release()
		}
		for _, e := range u.events {
			e.Target.Call("removeEventListener", e.Name, e.Callback)
			e.Callback.Release()
		}
		u.cancel()
		watch.Dispose()
		revisionWatch.Dispose()
		// A released lease rejects late note-ons from an unmounted surface.
		sequence := u.sequence + 1
		go func() {
			ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
			defer done()
			_, _ = u.post(ctx, "live", map[string]string{"type": "release", "lease": u.lease, "sequence": strconv.FormatUint(sequence, 10)})
		}()
	}), nil
}

func (u *liveUI) on(target js.Value, name string, fn func(js.Value)) {
	f := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if !u.closed.Load() && len(args) > 0 {
			fn(args[0])
		}
		return nil
	})
	target.Call("addEventListener", name, f)
	u.events = append(u.events, liveEvent{target, name, f})
}
func (u *liveUI) query(selector string) js.Value  { return u.root.Call("querySelector", selector) }
func (u *liveUI) selected(selector string) string { return u.query(selector).Get("value").String() }
func (u *liveUI) queue(action string, values map[string]string) bool {
	if u.closed.Load() {
		return false
	}
	if action == "live" {
		u.sequence++
		values["lease"] = u.lease
		values["sequence"] = strconv.FormatUint(u.sequence, 10)
	}
	job := &liveJob{action, values}
	// Expression milestones are each FIFO jobs, never overwritten coalescences:
	// runCommands batches up to 64 queued live messages per HTTP round-trip in
	// order, so a backlog behind one RTT preserves intermediate MPE/expression
	// turning points instead of keeping only the latest value per key. The
	// 128-deep jobs channel bounds the queue; note gates travel in the same
	// FIFO, so ordering around them is unchanged. expressionJobs now tracks
	// only the latest queued job per key, as a full-queue fallback (below) and
	// for consume-time cleanup. A non-expression job is an ordering barrier:
	// clear the fallback map so a post-gate expression can never mutate a
	// pre-gate job.
	expression := action == "live" && (values["type"] == "note-expression" || values["type"] == "note-vibrato" || values["type"] == "group-expression" || values["type"] == "macro")
	var key string
	var previous *liveJob
	if expression {
		key = expressionJobKey(values)
		previous = u.expressionJobs[key]
		u.expressionJobs[key] = job
	} else {
		clear(u.expressionJobs)
	}
	select {
	case u.jobs <- job:
		return true
	default:
		if expression && previous != nil {
			// Queue genuinely full (128 deep): degrade to the old latest-wins
			// behaviour for this one point rather than releasing the mount,
			// reusing the queued job's sequence so wire sequences stay ordered.
			values["sequence"] = previous.Values["sequence"]
			previous.Values = values
			u.expressionJobs[key] = previous
			return true
		}
		if expression && u.expressionJobs[key] == job {
			delete(u.expressionJobs, key)
		}
		u.status.Set("Live command queue is full. Reopen Live to resume.")
		u.releaseMount()
		return false
	}
}
func (u *liveUI) releaseMount() {
	u.sequence++
	seq := u.sequence
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = u.post(ctx, "live", map[string]string{"type": "release", "lease": u.lease, "sequence": strconv.FormatUint(seq, 10)})
	}()
	for id, encoded := range u.active {
		i, n := encoded/1024, encoded%1024
		u.takes[i].Notes[n].End(u.takeReleaseTime(control.NoteTime{Tick: u.tick()}))
		delete(u.active, id)
	}
	u.midiNotes.Reset(u.midiNotes.Mode)
	u.saveTake()
	u.sharedLease = false
	clear(u.monitorGroups)
	u.wireIDs = map[string]uint16{}
	u.held = map[string]liveHeld{}
	u.counts = map[liveHeld]int{}
}

func (u *liveUI) post(ctx context.Context, action string, values map[string]string) (json.RawMessage, error) {
	values["csrf_token"] = u.props.CSRF
	data, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	timeout := 2 * time.Second
	if action == "note-preview" {
		timeout = 90 * time.Second
	} // two native pattern checks plus durable recovery IO
	if action == "midi-learn" {
		timeout = 40 * time.Second // score validation and a revision-checked source edit
	}
	if action == "midi-bind" {
		timeout = 20 * time.Second // local score validation and atomic file update
	}
	response, err := nativeRequest{Method: methodPost, Path: "/__actions/" + action, Body: data, Timeout: timeout, Limit: 1 << 20, Headers: map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": u.props.CSRF,
	}}.do(ctx)
	if err != nil {
		return nil, err
	}
	return liveActionResult(action, response)
}
func (u *liveUI) runCommands() {
	var pending *liveJob
	for {
		job := pending
		pending = nil
		if job == nil {
			select {
			case <-u.ctx.Done():
				return
			case job = <-u.jobs:
			}
		}
		{
			if job.Action == "live" && job.Values["type"] != "heartbeat" && job.Values["type"] != "release" {
				messages := []map[string]string{job.Values}
				last := job.Values["sequence"]
				u.consumeExpression(job)
			drain:
				for len(messages) < 64 {
					select {
					case next := <-u.jobs:
						if next.Action != "live" || next.Values["type"] == "heartbeat" || next.Values["type"] == "release" {
							pending = next
							break drain
						}
						u.consumeExpression(next)
						messages = append(messages, next.Values)
						last = next.Values["sequence"]
					default:
						break drain
					}
				}
				data, _ := json.Marshal(messages)
				job = &liveJob{Action: "live", Values: map[string]string{"type": "input-batch", "messages": string(data), "lease": u.lease, "sequence": last}}
			}
			data, err := u.post(u.ctx, job.Action, job.Values)
			if err != nil && !u.closed.Load() {
				var failure *liveActionFailure
				if !errors.As(err, &failure) {
					consoleWarn("Live action "+job.Action, err)
				}
				u.status.Set(liveFailureText(err))
			}
			if err == nil && job.Action == "note-preview" && !u.closed.Load() {
				var retained struct {
					TakeID string `json:"takeId"`
				}
				if json.Unmarshal(data, &retained) == nil && retained.TakeID != "" {
					u.props.Preview = retained.TakeID
					location := js.Global().Get("URL").New(js.Global().Get("location").Get("href"))
					location.Get("searchParams").Call("set", "notePreview", retained.TakeID)
					js.Global().Get("history").Call("replaceState", nil, "", location.Get("href"))
				}
				u.takes = nil
				u.overdub = nil
				u.takeID, u.takeRevision = "", ""
				u.takeSourceRevision = ""
				u.takeGeneration = ""
				u.takeSequence, u.takeDirty, u.finishing = 0, false, false
				u.active = map[string]int{}
				u.saveTake()
				u.syncControls()
				u.status.Set("Note take retained for review.")
				workspaceRefreshRequested.Set(workspaceRefreshRequested.Get() + 1)
			}
			if err == nil && job.Action == "midi-learn" && !u.closed.Load() {
				u.status.Set("MIDI mapping saved in the score.")
				workspaceRefreshRequested.Set(workspaceRefreshRequested.Get() + 1)
			}
			if err == nil && job.Action == "midi-bind" && !u.closed.Load() {
				var result struct {
					Ports    map[string]string `json:"ports"`
					Revision string            `json:"configRevision"`
				}
				if json.Unmarshal(data, &result) == nil && result.Revision != "" {
					u.localMIDIPorts, u.localMIDIRevision = result.Ports, result.Revision
					clear(u.midiPickups)
					u.renderMappings()
					u.renderMIDIPortDevices()
					u.status.Set("MIDI device bound on this machine.")
				}
			}
			if err != nil && job.Action == "note-preview" {
				u.finishing = false
				u.takeDirty = true
			}
			if job.Action == "note-preview" {
				u.syncControls()
			}
		}
	}
}
func (u *liveUI) consumeExpression(job *liveJob) {
	key := expressionJobKey(job.Values)
	if u.expressionJobs[key] == job {
		delete(u.expressionJobs, key)
	}
}
func expressionJobKey(values map[string]string) string {
	return values["type"] + ":" + values["track"] + ":" + values["noteId"] + ":" + values["note"] + ":" + values["groupId"] + ":" + values["address"]
}

func (u *liveUI) poll() {
	read := func(path string, out any) error {
		return readNativeJSON(u.ctx, path, 2*time.Second, 2<<20, out)
	}
	var params struct {
		Registry []struct {
			ID string `json:"id"`
			control.Descriptor
		} `json:"registry"`
		Addresses []struct {
			Address string `json:"address"`
			Param   string `json:"param"`
		} `json:"addresses"`
	}
	if read("/api/params", &params) == nil {
		for _, d := range params.Registry {
			u.descriptors[d.ID] = d.Descriptor
		}
		for _, a := range params.Addresses {
			u.addresses[a.Address] = a.Param
		}
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var heartbeat time.Time
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
		if (len(u.held) > 0 || u.sharedLease) && time.Since(heartbeat) >= time.Second {
			u.queue("live", map[string]string{"type": "heartbeat"})
			heartbeat = time.Now()
		}
		var t struct {
			control.PlaybackState
			MacroTargets     map[string]float32  `json:"macroTargets"`
			MIDIPickupValues map[string]*float64 `json:"midiPickupValues"`
			Scene            string              `json:"scene"`
			PendingScene     string              `json:"pendingScene"`
			ActiveSlots      map[string]string   `json:"activeSlots"`
			PendingSlots     map[string]string   `json:"pendingSlots"`
		}
		requested := time.Now()
		if read("/api/transport", &t) == nil && !u.closed.Load() {
			u.midiPickupValues = t.MIDIPickupValues
			inputs := u.root.Call("querySelectorAll", "[data-live-macro]")
			for i := 0; i < inputs.Length(); i++ {
				input := inputs.Index(i)
				if input.Equal(js.Global().Get("document").Get("activeElement")) {
					continue
				}
				if value, ok := t.MacroTargets[input.Call("getAttribute", "data-live-macro").String()]; ok {
					input.Set("value", strconv.FormatFloat(float64(value), 'f', 3, 32))
				}
			}
			t.RoundTrip = time.Since(requested)
			if t.MIDIClockEpoch < u.clockEpoch {
				continue
			}
			u.syncMIDIClock(t.MIDIClockEpoch)
			u.playhead, u.playing, u.sampled = t.Playhead(control.MeterMapForSignature(u.props.Meter)), t.Playing, time.Now()
			u.advanceOverdub()
			u.armClipOverdub()
			launch := "Scene: " + t.Scene
			if t.PendingScene != "" {
				launch += " · queued: " + t.PendingScene
			}
			if !t.Playing {
				launch = "Transport stopped."
			}
			// Launch forms receive workspace projections beside the retained
			// performance mount. Resolve their current DOM on each poll.
			panel := u.root.Call("closest", "#live")
			if panel.IsNull() || panel.IsUndefined() {
				continue
			}
			launchStatus := panel.Call("querySelector", "[data-live-launch-status]")
			if !launchStatus.IsNull() && !launchStatus.IsUndefined() {
				syncLabel(launchStatus, launch)
			}
			pads := panel.Call("querySelectorAll", "[data-live-slot]")
			for i := 0; i < pads.Length(); i++ {
				pad := pads.Index(i)
				track := pad.Call("getAttribute", "data-live-track").String()
				pattern := pad.Call("getAttribute", "data-live-slot").String()
				state := "idle"
				if t.Playing && t.ActiveSlots[track] == pattern {
					state = "playing"
				}
				if t.PendingSlots[track] == pattern {
					state = "queued"
				}
				if workspaceAttr(pad, "data-state") != state {
					domSet(pad, "data-state", state)
				}
			}
			if !t.Playing {
				u.recording = false
			}
			if !t.Playing && len(u.held) > 0 {
				u.closeNotes()
				u.status.Set("Transport stopped. Held notes released.")
			}
			u.syncControls()
		}
	}
}
func (u *liveUI) tick() int64 {
	return u.playhead.NoteTick(time.Since(u.sampled), u.props.BPM)
}

func (u *liveUI) syncMIDIClock(epoch uint64) {
	if epoch <= u.clockEpoch {
		return
	}
	if u.overdub != nil && u.recording {
		// A normal loop wrap advances the native MIDI epoch. The pass
		// watches the range and cycle and handles that boundary itself.
		u.clockEpoch = epoch
		return
	}
	if u.clockEpoch != 0 {
		u.closeNotes()
		if u.recording {
			u.recording = false
			u.status.Set("Playback moved. Recording stopped; your take is retained.")
		}
	}
	u.clockEpoch = epoch
}

func (u *liveUI) noteOn(id, track string, note, velocity int) {
	u.noteOnAt(id, track, note, velocity, nil)
}

func (u *liveUI) noteOnAt(id, track string, note, velocity int, at *control.NoteTime) {
	u.noteInputOnAt(id, track, note, velocity, 0, 0, at)
}
func (u *liveUI) noteInputOnAt(id, track string, note, velocity int, wireID uint16, channel uint8, at *control.NoteTime) {
	if track == "" || !u.playing {
		u.status.Set("Select a track and press Play before sending notes.")
		return
	}
	if u.recording && u.overdub == nil {
		selected := u.selected("[data-live-acid]")
		if u.props.DrumTracks[track] {
			selected = u.selected("[data-live-drums]")
		}
		if track != selected {
			u.status.Set("Select mapped track " + track + " and its pattern before recording it.")
			return
		}
	}
	if _, ok := u.held[id]; ok {
		return
	}
	defer u.syncControls()
	h := liveHeld{track, note}
	articulation := ""
	if u.props.PackTracks[track] {
		if value := u.selected("[data-live-articulation]"); value != "sustain" {
			articulation = value
		}
	}
	u.held[id] = h
	u.counts[h]++
	if wireID != 0 {
		u.wireIDs[id] = wireID
	}
	if wireID != 0 || u.legacyHeld(h) == 1 {
		message := map[string]string{"type": "note", "track": track, "note": strconv.Itoa(note), "velocity": strconv.Itoa(velocity), "on": "true"}
		if wireID != 0 {
			message["noteId"] = strconv.Itoa(int(wireID))
		}
		if articulation != "" {
			message["articulation"] = articulation
		}
		u.queue("live", message)
	}
	if u.props.PackTracks[track] && u.vibratoDepth != 0 {
		u.sendPackVibrato(id, h, u.vibratoDepth)
	}
	if u.recording && u.overdubWithin() && (u.overdub == nil || u.overdub.track == track) {
		pattern := u.selected("[data-live-pattern]")
		if track == u.selected("[data-live-drums]") {
			pattern = u.selected("[data-live-drumpattern]")
		}
		var loop *control.NoteLoop
		if u.overdub != nil {
			loop = &u.overdub.loop
			if pattern == "" {
				pattern = track
			}
		}
		if pattern == "" {
			u.status.Set("Choose a pattern on the selected track before recording.")
			return
		}
		i := -1
		total := 0
		for index, t := range u.takes {
			total += len(t.Notes)
			if t.Track == track && t.Pattern == pattern {
				i = index
			}
		}
		if total >= 512 {
			u.recording = false
			u.status.Set("512-note limit reached. Finish this take.")
			return
		}
		timing := control.NoteTime{Tick: u.tick()}
		if at != nil {
			timing = *at
		}
		if loop != nil && (timing.Tick < loop.Start || timing.Tick >= loop.End) {
			return
		}
		if i < 0 {
			i = len(u.takes)
			u.takes = append(u.takes, control.Recording{Track: track, Pattern: pattern, Loop: loop})
		}
		n := len(u.takes[i].Notes)
		u.takes[i].Notes = append(u.takes[i].Notes, control.Note{Tick: timing.Tick, EndTick: timing.Tick, Note: note, Velocity: velocity, NoteID: wireID, Channel: channel, Input: timing.Input, Articulation: articulation})
		u.active[id] = i*1024 + n
		if u.props.PackTracks[track] && u.vibratoDepth != 0 {
			u.capturePackVibrato(u.active[id], timing.Tick, u.vibratoDepth)
		}
		u.saveTake()
		label := "notes"
		if total == 0 {
			label = "note"
		}
		u.status.Set(fmt.Sprintf("Recording · %d %s", total+1, label))
	}
}
func (u *liveUI) noteOff(id string) {
	u.noteOffAt(id, nil)
}

func (u *liveUI) noteOffAt(id string, at *control.NoteTime) {
	h, ok := u.held[id]
	if !ok {
		return
	}
	defer u.syncControls()
	delete(u.held, id)
	u.counts[h]--
	wireID := u.wireIDs[id]
	delete(u.wireIDs, id)
	if u.counts[h] <= 0 {
		delete(u.counts, h)
	}
	if wireID != 0 || u.legacyHeld(h) == 0 {
		message := map[string]string{"type": "note", "track": h.Track, "note": strconv.Itoa(h.Note), "velocity": "0", "on": "false"}
		if wireID != 0 {
			message["noteId"] = strconv.Itoa(int(wireID))
		}
		u.queue("live", message)
	}
	if encoded, ok := u.active[id]; ok {
		i, n := encoded/1024, encoded%1024
		if i < len(u.takes) && n < len(u.takes[i].Notes) {
			note := &u.takes[i].Notes[n]
			timing := control.NoteTime{Tick: u.tick()}
			if at != nil {
				timing = *at
			}
			note.End(u.takeReleaseTime(timing))
		}
		delete(u.active, id)
		u.saveTake()
	}
}
func (u *liveUI) closeNotes() {
	u.midiNotes.Reset(u.midiNotes.Mode)
	clear(u.monitorGroups)
	for id := range u.held {
		u.noteOff(id)
	}
}

func (u *liveUI) syncControls() {
	if u.closed.Load() {
		return
	}
	if controls := u.query("[data-live-pack-expression]"); !controls.IsNull() {
		track := u.selected("[data-live-acid]")
		controls.Set("hidden", !u.props.PackTracks[track])
		selectBox := u.query("[data-live-articulation]")
		if workspacePresent(selectBox) {
			options := selectBox.Call("querySelectorAll", "[data-recorded]")
			for i := 0; i < options.Length(); i++ {
				option := options.Index(i)
				available := slices.Contains(u.props.PackArticulations[track], option.Get("value").String())
				if !available && option.Get("selected").Bool() {
					selectBox.Set("value", "sustain")
				}
				option.Set("hidden", !available)
				option.Set("disabled", !available)
			}
		}
	}
	u.query("[data-live-control=record]").Set("disabled", u.query("[data-live-control=record]").Call("getAttribute", "data-record-unavailable").String() == "true" || !u.playing || u.recording || len(u.takes) > 0)
	u.query("[data-live-control=record]").Call("setAttribute", "aria-pressed", strconv.FormatBool(u.recording))
	if overdub := u.query("[data-live-control=overdub]"); workspacePresent(overdub) {
		overdub.Set("disabled", !u.armDeadline.IsZero() || !u.overdubReady())
		overdub.Call("setAttribute", "aria-pressed", strconv.FormatBool(u.recording && u.overdub != nil))
	}
	finish := u.query("[data-live-control=finish]")
	cancel := u.props.OverdubPlacement != "" && (u.recording || !u.armDeadline.IsZero()) && len(u.takes) == 0
	finish.Set("disabled", !cancel && len(u.takes) == 0 || u.finishing || u.checkingTake)
	if u.props.OverdubPlacement != "" {
		state := "ready"
		switch {
		case u.props.Preview != "" || u.finishing:
			state = "review"
		case u.overdub != nil && u.overdub.started && u.recording:
			state = "recording"
		case u.recording || !u.armDeadline.IsZero():
			state = "waiting"
		}
		u.root.Call("setAttribute", "data-pass-state", state)
		label := "Finish pass"
		if cancel {
			label = "Cancel pass"
		}
		finish.Set("textContent", label)
	}
	buttons := u.root.Call("querySelectorAll", "[data-live-note],[data-live-drum]")
	for i := 0; i < buttons.Length(); i++ {
		track, note := u.buttonNote(buttons.Index(i))
		buttons.Index(i).Set("disabled", !u.playing || track == "")
		buttons.Index(i).Call("setAttribute", "aria-pressed", strconv.FormatBool(u.counts[liveHeld{track, note}] > 0))
	}
	macros := u.root.Call("querySelectorAll", "[data-live-macro]")
	for i := 0; i < macros.Length(); i++ {
		macros.Index(i).Set("disabled", !u.playing)
	}
}

func (u *liveUI) syncOctaveKeys(octave js.Value) {
	n, err := strconv.Atoi(octave.Get("value").String())
	if err != nil {
		return
	}
	base := (n + 1) * 12
	keys := u.root.Call("querySelectorAll", "[data-live-key]")
	for i := 0; i < keys.Length(); i++ {
		key := keys.Index(i)
		pitch := base + i
		name := pitchName(pitch)
		key.Get("dataset").Set("liveNote", strconv.Itoa(pitch))
		if child := key.Get("firstElementChild"); workspacePresent(child) {
			child.Set("textContent", name)
		}
		key.Call("setAttribute", "aria-label", fmt.Sprintf("%s, note %d, keyboard %s", name, pitch, key.Get("dataset").Get("liveKey").String()))
	}
}

func (u *liveUI) buttonNote(b js.Value) (string, int) {
	track := u.selected("[data-live-acid]")
	attr := "data-live-note"
	if b.Call("hasAttribute", "data-live-drum").Bool() {
		track = u.selected("[data-live-drums]")
		attr = "data-live-drum"
	}
	note, _ := strconv.Atoi(b.Call("getAttribute", attr).String())
	return track, note
}
func (u *liveUI) bindControls() {
	macros := u.root.Call("querySelectorAll", "[data-live-macro]")
	for i := 0; i < macros.Length(); i++ {
		input := macros.Index(i)
		u.on(input, "input", func(js.Value) {
			u.queue("live", map[string]string{"type": "macro", "address": input.Call("getAttribute", "data-live-macro").String(), "value": input.Get("value").String()})
		})
	}
	window := js.Global().Get("window")
	if octave := u.query("[data-live-octave]"); !octave.IsNull() {
		u.on(octave, "change", func(js.Value) {
			u.syncOctaveKeys(octave)
			u.syncControls()
		})
		u.syncOctaveKeys(octave)
	}
	if vibrato := u.query("[data-live-vibrato]"); !vibrato.IsNull() {
		u.on(vibrato, "input", func(js.Value) {
			u.setPackVibrato(vibrato.Get("valueAsNumber").Float(), nil)
		})
	}
	u.on(window, "keydown", func(e js.Value) {
		if e.Get("repeat").Bool() || e.Get("ctrlKey").Bool() || e.Get("metaKey").Bool() || e.Get("altKey").Bool() {
			return
		}
		t := e.Get("target")
		if t.Type() == js.TypeObject && !t.Call("closest", "input,textarea,select,[contenteditable=true]").IsNull() {
			return
		}
		if !ownsKeyboard(keysLive) {
			return
		}
		key := strings.ToLower(e.Get("key").String())
		if key == " " || key == "enter" {
			b := t.Call("closest", "[data-live-note],[data-live-drum]")
			if !b.IsNull() {
				e.Call("preventDefault")
				track, note := u.buttonNote(b)
				u.noteOn("key:"+key, track, note, 100)
				return
			}
		}
		if len(key) == 1 && strings.Contains("awsedftgyhujk", key) {
			if button := u.query("[data-live-key=" + key + "]"); !button.IsNull() {
				e.Call("preventDefault")
				track, note := u.buttonNote(button)
				u.noteOn("key:"+key, track, note, 100)
			}
		}
	})
	u.on(window, "keyup", func(e js.Value) { u.noteOff("key:" + strings.ToLower(e.Get("key").String())) })
	u.on(window, "blur", func(js.Value) { u.closeNotes() })
	watchKeyboardOwner(u.on, keysLive, func() {
		for id := range u.held {
			if strings.HasPrefix(id, "key:") {
				u.noteOff(id)
			}
		}
	})
	u.on(window, "pagehide", func(js.Value) {
		u.sequence++
		form := url.Values{"csrf_token": {u.props.CSRF}, "type": {"release"}, "lease": {u.lease}, "sequence": {strconv.FormatUint(u.sequence, 10)}}
		blob := js.Global().Get("Blob").New([]any{form.Encode()}, map[string]any{"type": "application/x-www-form-urlencoded"})
		js.Global().Get("navigator").Call("sendBeacon", "/__actions/live", blob)
		u.closeNotes()
		u.saveTake()
	})
	u.on(js.Global().Get("document"), "visibilitychange", func(js.Value) {
		if js.Global().Get("document").Get("hidden").Bool() {
			u.closeNotes()
		}
	})
	buttons := u.root.Call("querySelectorAll", "[data-live-note],[data-live-drum]")
	for i := 0; i < buttons.Length(); i++ {
		b := buttons.Index(i)
		u.on(b, "pointerdown", func(e js.Value) {
			e.Call("preventDefault")
			b.Call("focus")
			// Pointer capture may be unavailable or already canceled. A DOM
			// exception must not terminate the shared GoSX Go/WASM module.
			func() { defer func() { _ = recover() }(); b.Call("setPointerCapture", e.Get("pointerId")) }()
			track, note := u.buttonNote(b)
			u.noteOn("pointer:"+e.Get("pointerId").String(), track, note, 100)
		})
		u.on(b, "pointerup", func(e js.Value) { u.noteOff("pointer:" + e.Get("pointerId").String()) })
		u.on(b, "pointercancel", func(e js.Value) { u.noteOff("pointer:" + e.Get("pointerId").String()) })
		u.on(b, "lostpointercapture", func(e js.Value) { u.noteOff("pointer:" + e.Get("pointerId").String()) })
	}
	for _, selector := range []string{"[data-live-acid]", "[data-live-drums]", "[data-live-pattern]", "[data-live-drumpattern]", "[data-live-quantize]", "[data-live-midimode]"} {
		u.on(u.query(selector), "change", func(js.Value) {
			u.closeNotes()
			u.midiNotes.Mode = u.selected("[data-live-midimode]")
			u.recording = false
			u.refreshPatterns()
			u.syncControls()
			u.saveTake()
			u.saveSettings()
		})
	}
	u.on(u.query("[data-live-target]"), "change", func(js.Value) { u.saveSettings() })
	if u.props.PortableMIDI != nil && len(u.props.PortableMIDI.Ports) > 0 {
		u.on(u.query("[data-live-port]"), "change", func(js.Value) { u.renderMIDIPortDevices() })
		u.on(u.query("[data-live-control=reload-ports]"), "click", func(js.Value) { go u.loadPortableMIDIPorts() })
		u.on(u.query("[data-live-control=bind]"), "click", func(js.Value) {
			port, device := u.selected("[data-live-port]"), u.selected("[data-live-device]")
			if device == "" || u.localMIDIRevision == "" {
				u.status.Set("Enable MIDI and choose a connected device first.")
				return
			}
			if u.queue("midi-bind", map[string]string{"port": port, "device": device, "revision": u.localMIDIRevision}) {
				u.status.Set("Saving local MIDI binding…")
			}
		})
	}
	button := func(name string, fn func()) {
		u.on(u.query("[data-live-control="+name+"]"), "click", func(js.Value) { fn() })
	}
	button("panic", func() { u.closeNotes(); u.recording = false; u.syncControls(); u.status.Set("Notes released.") })
	button("record", func() {
		if !u.playing {
			u.status.Set("Press Play before recording notes.")
			return
		}
		if len(u.takes) > 0 {
			u.status.Set("Finish the retained take before recording another.")
			return
		}
		u.beginNoteTake()
		u.overdub = nil
		u.syncControls()
		u.status.Set("Recording notes. Finish the take to review it before committing.")
	})
	if workspacePresent(u.query("[data-live-control=overdub]")) {
		button("overdub", u.armOverdub)
	}
	button("finish", u.finishNotes)
	button("midi", u.enableMIDI)
	button("learn", func() {
		u.query("[data-live-midi-setup]").Set("open", true)
		u.closeNotes()
		u.learning = true
		u.syncMIDIState()
		u.status.Set("Waiting for a MIDI CC or note for " + u.selected("[data-live-target]"))
	})
	button("clear", func() {
		u.closeNotes()
		u.mappings = nil
		u.saveMappings()
		u.renderMappings()
		u.status.Set("Browser MIDI mappings cleared; score mappings are unchanged.")
	})
}

func (u *liveUI) finishNotes() {
	if u.finishing || u.checkingTake {
		return
	}
	u.closeNotes()
	u.recording = false
	if u.props.OverdubPlacement != "" && len(u.takes) == 0 {
		u.armDeadline, u.overdub = time.Time{}, nil
		u.syncControls()
		u.status.Set("Pass canceled. The clip loop is still playing.")
		return
	}
	if err := control.ValidateRecordings(u.takes); err != nil {
		u.status.Set(err.Error())
		return
	}
	data, _ := json.Marshal(u.takes)
	u.finishing = true
	u.takeSequence++
	u.finishing = u.queue("note-preview", map[string]string{"revision": u.takeBaseRevision(), "source_revision": u.takeSourceRevision, "generation": u.takeGeneration, "recordings": string(data), "takeId": u.takeID, "sequence": strconv.FormatUint(u.takeSequence, 10)})
	u.persistTakeStorage()
	u.syncControls()
	if u.finishing {
		u.status.Set("Retaining note take for review…")
	}
}

func (u *liveUI) beginNoteTake() {
	u.recording = true
	u.gesturePoints = 0
	u.pendingShared = nil
	u.takeID = strings.ReplaceAll(js.Global().Get("crypto").Call("randomUUID").String(), "-", "")
	u.takeRevision, u.takeSequence = u.props.Revision, 0
	u.takeSourceRevision, u.takeGeneration = u.sourceRevision, u.generation
}

func (u *liveUI) storage() js.Value {
	defer func() { _ = recover() }()
	return js.Global().Get("localStorage")
}
func (u *liveUI) refreshPatterns() {
	for _, pair := range [][2]string{{"[data-live-acid]", "[data-live-destination-pitched]"}, {"[data-live-drums]", "[data-live-destination-drums]"}} {
		name := u.selected(pair[0])
		if name == "" {
			name = "—"
		}
		u.query(pair[1]).Set("textContent", name)
	}
	document := js.Global().Get("document")
	for _, pair := range [][2]string{{"[data-live-acid]", "[data-live-pattern]"}, {"[data-live-drums]", "[data-live-drumpattern]"}} {
		selectEl := u.query(pair[1])
		selected := selectEl.Get("value").String()
		selectEl.Call("replaceChildren")
		seen := map[string]bool{}
		for _, pattern := range u.props.TrackPatterns[u.selected(pair[0])] {
			if seen[pattern] {
				continue
			}
			seen[pattern] = true
			o := document.Call("createElement", "option")
			o.Set("value", pattern)
			label := pattern
			if u.props.LibraryPatterns[pattern] {
				label += " · library"
			}
			o.Set("textContent", label)
			selectEl.Call("append", o)
		}
		if seen[selected] {
			selectEl.Set("value", selected)
		}
		selectEl.Set("disabled", len(seen) == 0)
	}
}
func (u *liveUI) loadSettings() {
	defer func() { _ = recover() }()
	v := u.storage().Call("getItem", "cicada.live.settings.v1")
	if v.Type() != js.TypeString {
		return
	}
	var saved struct {
		Acid        string `json:"acidTrack"`
		Drums       string `json:"drumTrack"`
		Quantize    int    `json:"quantize"`
		MIDIMode    string `json:"midiMode"`
		Pattern     string `json:"pitchedPattern"`
		DrumPattern string `json:"drumPattern"`
		Target      string `json:"target"`
	}
	if json.Unmarshal([]byte(v.String()), &saved) != nil {
		return
	}
	set := func(selector, value string) {
		s := u.query(selector)
		options := s.Get("options")
		for i := 0; i < options.Length(); i++ {
			if options.Index(i).Get("value").String() == value {
				s.Set("value", value)
				break
			}
		}
	}
	for _, p := range [][2]string{{"[data-live-acid]", saved.Acid}, {"[data-live-drums]", saved.Drums}, {"[data-live-quantize]", strconv.Itoa(saved.Quantize)}, {"[data-live-midimode]", saved.MIDIMode}, {"[data-live-target]", saved.Target}} {
		set(p[0], p[1])
	}
	u.refreshPatterns()
	set("[data-live-pattern]", saved.Pattern)
	set("[data-live-drumpattern]", saved.DrumPattern)
}
func (u *liveUI) saveSettings() {
	defer func() { _ = recover() }()
	q, _ := strconv.Atoi(u.selected("[data-live-quantize]"))
	data, _ := json.Marshal(map[string]any{"acidTrack": u.selected("[data-live-acid]"), "drumTrack": u.selected("[data-live-drums]"), "quantize": q, "midiMode": u.selected("[data-live-midimode]"), "pitchedPattern": u.selected("[data-live-pattern]"), "drumPattern": u.selected("[data-live-drumpattern]"), "target": u.selected("[data-live-target]")})
	u.storage().Call("setItem", "cicada.live.settings.v1", string(data))
}

func (u *liveUI) loadMappings() {
	defer func() { _ = recover() }()
	v := u.storage().Call("getItem", "cicada.midi.mappings.v1")
	if v.Type() == js.TypeString {
		_ = json.Unmarshal([]byte(v.String()), &u.mappings)
		if len(u.mappings) > 256 {
			u.mappings = u.mappings[:256]
		}
	}
}
func (u *liveUI) saveMappings() {
	defer func() { _ = recover() }()
	data, _ := json.Marshal(u.mappings)
	u.storage().Call("setItem", "cicada.midi.mappings.v1", string(data))
}
func (u *liveUI) saveTake() {
	if len(u.takes) > 0 {
		u.takeDirty = true
		select {
		case u.checkpointWake <- struct{}{}:
		default:
		}
	}
	u.persistTakeStorage()
}

func (u *liveUI) persistTakeStorage() {
	defer func() { _ = recover() }()
	data, _ := json.Marshal(struct {
		Revision       string              `json:"revision"`
		SourceRevision string              `json:"sourceRevision,omitempty"`
		Generation     string              `json:"generation,omitempty"`
		Takes          []control.Recording `json:"takes"`
		ID             string              `json:"id"`
		Sequence       uint64              `json:"sequence"`
	}{u.takeBaseRevision(), u.takeSourceRevision, u.takeGeneration, u.checkpointSnapshot(), u.takeID, u.takeSequence})
	js.Global().Get("sessionStorage").Call("setItem", "cicada.note-take", string(data))
}
func (u *liveUI) restoreTake() {
	defer func() { _ = recover() }()
	v := js.Global().Get("sessionStorage").Call("getItem", "cicada.note-take")
	if v.Type() != js.TypeString {
		return
	}
	var saved struct {
		Revision       string              `json:"revision"`
		SourceRevision string              `json:"sourceRevision,omitempty"`
		Generation     string              `json:"generation,omitempty"`
		Takes          []control.Recording `json:"takes"`
		ID             string              `json:"id"`
		Sequence       uint64              `json:"sequence"`
	}
	if json.Unmarshal([]byte(v.String()), &saved) == nil && control.ValidateRecordings(saved.Takes) == nil {
		u.takes = saved.Takes
		for _, take := range u.takes {
			u.gesturePoints += take.ExpressionPointCount()
		}
		u.takeRevision, u.takeID, u.takeSequence = saved.Revision, saved.ID, saved.Sequence
		u.takeSourceRevision = saved.SourceRevision
		u.takeGeneration = saved.Generation
		if u.takeID == "" {
			u.takeID = strings.ReplaceAll(js.Global().Get("crypto").Call("randomUUID").String(), "-", "")
		}
		u.takeDirty = true
		u.checkingTake = u.props.PersistentNotes
		u.status.Set("An unfinished note take was restored. Finish it to review and commit.")
	}
}
func (u *liveUI) renderMappings() {
	list := u.query("[data-live-mappings]")
	list.Call("replaceChildren")
	if u.props.PortableMIDI != nil {
		for _, m := range u.props.PortableMIDI.Maps {
			row := js.Global().Get("document").Call("createElement", "li")
			device := u.localMIDIPorts[m.Port]
			if device == "" {
				device = "unbound in cicada.local"
			}
			channel := "any channel"
			if m.Channel > 0 {
				channel = fmt.Sprintf("channel %d", m.Channel)
			}
			input := m.Message
			if m.Number != nil {
				input += " " + strconv.Itoa(*m.Number)
			}
			row.Set("textContent", fmt.Sprintf("%s (%s) · %s · %s → %s · saved in score", m.Port, device, channel, input, m.Target))
			list.Call("append", row)
		}
	}
	for _, m := range u.mappings {
		row := js.Global().Get("document").Call("createElement", "li")
		target := m.Address
		if target == "" {
			target = m.Action
		}
		input := "note"
		number := 0
		if m.Note != nil {
			number = *m.Note
		}
		if m.CC != nil {
			input = "CC"
			number = *m.CC
		}
		device := m.DeviceName
		if device == "" {
			device = m.Device
		}
		row.Set("textContent", fmt.Sprintf("%s · channel %d · %s %d → %s", device, m.Channel+1, input, number, target))
		list.Call("append", row)
	}
}

func awaitPromise(ctx context.Context, p js.Value) (js.Value, error) {
	type result struct {
		v js.Value
		e error
	}
	ch := make(chan result, 1)
	ok := js.FuncOf(func(_ js.Value, a []js.Value) any {
		v := js.Undefined()
		if len(a) > 0 {
			v = a[0]
		}
		ch <- result{v: v}
		return nil
	})
	fail := js.FuncOf(func(_ js.Value, a []js.Value) any {
		message := "Browser permission failed"
		if len(a) > 0 {
			message = a[0].Get("message").String()
		}
		ch <- result{e: fmt.Errorf("%s", message)}
		return nil
	})
	p.Call("then", ok).Call("catch", fail)
	// Pending permission prompts retain callbacks until they settle.
	select {
	case r := <-ch:
		ok.Release()
		fail.Release()
		return r.v, r.e
	case <-ctx.Done():
		go func() { <-ch; ok.Release(); fail.Release() }()
		return js.Undefined(), ctx.Err()
	}
}
func (u *liveUI) syncMIDIState() {
	state := "MIDI off"
	if u.learning {
		state = "MIDI learning"
	} else if u.midiReady {
		state = "MIDI ready"
	}
	u.query("[data-live-midi-state]").Set("textContent", state)
}

const liveMIDISession = "cicada.live.midi"

func (u *liveUI) resumeMIDI() {
	defer func() { _ = recover() }()
	if u.props.Preview == "" && js.Global().Get("sessionStorage").Call("getItem", liveMIDISession).String() == "on" {
		u.enableMIDI()
	}
}

func rememberLiveMIDI(connected bool) {
	defer func() { _ = recover() }()
	storage := js.Global().Get("sessionStorage")
	if connected {
		storage.Call("setItem", liveMIDISession, "on")
	} else {
		storage.Call("removeItem", liveMIDISession)
	}
}

func (u *liveUI) midiStatus(message string) {
	if inline := u.query("[data-live-midi-message]"); workspacePresent(inline) {
		inline.Set("textContent", message)
	}
	u.status.Set(message)
}

func (u *liveUI) enableMIDI() {
	u.query("[data-live-midi-setup]").Set("open", true)
	if u.nativeMIDICancel != nil {
		rememberLiveMIDI(false)
		u.nativeMIDICancel()
		u.releaseMIDIPrefix("midi:native:")
		u.query("[data-live-control=midi]").Set("textContent", "Disconnecting MIDI…")
		u.query("[data-live-control=midi]").Set("disabled", true)
		u.midiStatus("Closing MIDI inputs…")
		return
	}
	if u.props.NativeMIDI {
		u.enableNativeMIDI()
		return
	}
	n := js.Global().Get("navigator")
	if n.Get("requestMIDIAccess").Type() != js.TypeFunction {
		u.enableNativeMIDI()
		return
	}
	if !u.midi.IsUndefined() {
		u.bindMIDI()
		return
	}
	if u.midiRequest {
		return
	}
	u.midiRequest = true
	u.midiStatus("Requesting MIDI input access…")
	promise := n.Call("requestMIDIAccess", map[string]any{"sysex": false})
	go func() {
		access, err := awaitPromise(u.ctx, promise)
		u.midiRequest = false
		if err != nil {
			if !u.closed.Load() {
				rememberLiveMIDI(false)
				u.midiStatus(err.Error())
			}
			return
		}
		if u.closed.Load() {
			return
		}
		u.midi = access
		rememberLiveMIDI(true)
		u.midiReady = true
		u.syncMIDIState()
		u.bindMIDI()
		u.midiWatcher = js.FuncOf(func(js.Value, []js.Value) any {
			u.bindMIDI()
			return nil
		})
		access.Call("addEventListener", "statechange", u.midiWatcher)
	}()
}
func (u *liveUI) clearWebMIDIPorts() {
	for _, e := range u.midiEvents {
		e.Target.Call("removeEventListener", e.Name, e.Callback)
		e.Callback.Release()
	}
	u.midiEvents = nil
}

func (u *liveUI) bindMIDI() {
	clear(u.midiPickups)
	u.clearWebMIDIPorts()
	iter := u.midi.Get("inputs").Call("values")
	ports := map[string]bool{}
	count := 0
	for {
		next := iter.Call("next")
		if next.Get("done").Bool() {
			break
		}
		input := next.Get("value")
		if input.Get("state").String() == "disconnected" {
			continue
		}
		device := "web:" + input.Get("id").String()
		ports[device] = true
		u.midiNames[device] = input.Get("name").String()
		count++
		f := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if !u.closed.Load() && len(args) > 0 {
				event := args[0]
				u.midiMessageAt(device, event.Get("data"), u.webMIDINoteTime(event.Get("timeStamp")))
			}
			return nil
		})
		input.Call("addEventListener", "midimessage", f)
		u.midiEvents = append(u.midiEvents, liveEvent{input, "midimessage", f})
	}
	for device := range u.webMIDIPorts {
		if !ports[device] {
			u.midiNotes.Disconnect(device)
			u.releaseMIDIPrefix("midi:" + device + ":")
		}
	}
	u.webMIDIPorts = ports
	u.renderMIDIPortDevices()
	u.midiStatus(fmt.Sprintf("MIDI enabled · %d inputs · no system-exclusive access", count))
}
func (u *liveUI) midiMessage(device string, data js.Value) {
	u.midiMessageAt(device, data, nil)
}

// webMIDINoteTime converts a MIDIMessageEvent's DOMHighResTimeStamp via GoSX's
// typed browser clock helper into the *control.NoteTime used by native capture.
func (u *liveUI) webMIDINoteTime(stamp js.Value) *control.NoteTime {
	if stamp.Type() != js.TypeNumber {
		return nil
	}
	return control.WebMIDINoteTime(stamp.Float(), browser.Now(), u.sampled, time.Now(), u.playhead, u.props.BPM, u.clockEpoch)
}

func (u *liveUI) midiMessageAt(device string, data js.Value, at *control.NoteTime) {
	if data.Length() < 2 || data.Length() > 3 {
		return
	}
	status, a, b := data.Index(0).Int(), data.Index(1).Int(), 0
	if data.Length() == 3 {
		b = data.Index(2).Int()
	}
	channel, command := status&15, status&240
	cc, on, off := command == 176, command == 144 && b > 0, command == 128 || command == 144 && b == 0
	// Release the original input even if a mapping changed after its press.
	if off {
		if data.Length() != 3 {
			return
		}
		u.processMIDIAt(device, []byte{byte(status), byte(a), byte(b)}, at)
		return
	}
	if u.learning && (cc || on) {
		target := u.selected("[data-live-target]")
		if cc && !strings.HasPrefix(target, "param:") {
			u.status.Set("Choose a parameter target for a CC input.")
			return
		}
		if on && strings.HasPrefix(target, "param:") {
			u.status.Set("Use a CC input to learn a parameter.")
			return
		}
		portableTargetSupported := !on || strings.HasPrefix(target, "scene:") || strings.HasPrefix(target, "slot:") || strings.HasPrefix(target, "stop-track:") || target == "transport:play" || target == "transport:stop"
		if u.props.PortableMIDI != nil && portableTargetSupported {
			port := ""
			for _, candidate := range u.props.PortableMIDI.Ports {
				if u.localMIDIPorts[candidate] != "" && u.localMIDIPorts[candidate] == u.midiNames[device] {
					if port != "" {
						u.status.Set("This device matches more than one logical port in cicada.local.")
						return
					}
					port = candidate
				}
			}
			if port == "" {
				u.status.Set("Bind this device to a declared port in cicada.local before learning.")
				return
			}
			message, portableTarget := "cc", strings.TrimPrefix(target, "param:")
			if on {
				message = "note"
				switch {
				case strings.HasPrefix(target, "scene:"):
					portableTarget = "launch " + strings.TrimPrefix(target, "scene:")
				case strings.HasPrefix(target, "slot:"):
					portableTarget = "launch-slot " + strings.ReplaceAll(strings.TrimPrefix(target, "slot:"), ":", " ")
				case strings.HasPrefix(target, "stop-track:"):
					portableTarget = "stop-track " + strings.TrimPrefix(target, "stop-track:")
				case target == "transport:play":
					portableTarget = "play"
				case target == "transport:stop":
					portableTarget = "stop"
				}
			}
			u.learning = false
			u.syncMIDIState()
			if u.queue("midi-learn", map[string]string{"revision": u.props.Revision, "source_revision": u.sourceRevision, "generation": u.generation, "port": port, "message": message, "channel": strconv.Itoa(channel + 1), "number": strconv.Itoa(a), "target": portableTarget}) {
				u.status.Set("Saving MIDI mapping in the score…")
			}
			return
		}
		if u.props.PortableMIDI != nil {
			kind := "note"
			if cc {
				kind = "cc"
			}
			if _, exists := u.props.PortableMIDI.Match(u.localMIDIPorts, u.midiNames[device], channel+1, kind, a); exists {
				u.status.Set("This input is already mapped in the score. Remove that mapping in Code before learning it in this browser.")
				return
			}
		}
		m := liveMapping{Device: device, DeviceName: u.midiNames[device], Channel: channel}
		if cc {
			m.CC = &a
			m.Address = strings.TrimPrefix(target, "param:")
		} else {
			m.Note = &a
			m.Action = target
		}
		for i := len(u.mappings) - 1; i >= 0; i-- {
			old := u.mappings[i]
			match := old.Device == device && old.Channel == channel && (cc && old.CC != nil && *old.CC == a || !cc && old.Note != nil && *old.Note == a)
			if match {
				u.mappings = append(u.mappings[:i], u.mappings[i+1:]...)
			}
		}
		if len(u.mappings) >= 256 {
			u.status.Set("256 mappings reached. Clear mappings before adding more.")
			return
		}
		u.mappings = append(u.mappings, m)
		u.learning = false
		u.syncMIDIState()
		u.saveMappings()
		u.renderMappings()
		u.status.Set("MIDI input learned in this browser for " + target)
		return
	}
	if u.props.PortableMIDI != nil {
		kind := ""
		if cc {
			kind = "cc"
		} else if on {
			kind = "note"
		}
		if kind != "" {
			if mapping, ok := u.props.PortableMIDI.Match(u.localMIDIPorts, u.midiNames[device], channel+1, kind, a); ok {
				if kind == "note" {
					action := mapping.Target
					if strings.HasPrefix(action, "launch ") {
						action = "scene:" + strings.TrimPrefix(action, "launch ")
					} else if strings.HasPrefix(action, "launch-slot ") {
						action = "slot:" + strings.ReplaceAll(strings.TrimPrefix(action, "launch-slot "), " ", ":")
					} else if strings.HasPrefix(action, "stop-track ") {
						action = "stop-track:" + strings.TrimPrefix(action, "stop-track ")
					} else {
						action = "transport:" + action
					}
					u.mappedAction(action)
					return
				}
				d, found := u.descriptors[u.addresses[mapping.Target]]
				if !found {
					u.status.Set("Mapped parameter is no longer in this score.")
					return
				}
				if mapping.Range != nil && mapping.Range.Min.Number != nil && mapping.Range.Max.Number != nil {
					d.Min, d.Max, d.Off = *mapping.Range.Min.Number, *mapping.Range.Max.Number, false
				}
				value, err := control.CCValue(d, b)
				if err != nil {
					u.status.Set(err.Error())
					return
				}
				if mapping.Takeover == "pickup" {
					current, available := u.midiPickupValues[mapping.Target]
					if !available {
						u.status.Set("Waiting for the live parameter value before MIDI pickup. Press Play and move the control again.")
						return
					}
					key := fmt.Sprintf("%s:%s:%d:%d", device, mapping.Port, channel, a)
					pickup := u.midiPickups[key]
					if pickup == nil {
						pickup = &control.MIDIPickup{}
						u.midiPickups[key] = pickup
					}
					var send bool
					value, send, err = pickup.ApplyAt(d, b, current, time.Now().UnixMilli())
					if err != nil {
						u.status.Set(err.Error())
						return
					}
					if !send {
						u.status.Set("Move the MIDI control to the current value to take over.")
						return
					}
				}
				text := "off"
				if value != nil {
					text = strconv.FormatFloat(*value, 'f', -1, 64)
				}
				u.queue("live", map[string]string{"type": "param", "address": mapping.Target, "value": text})
				return
			}
		}
	}
	for _, m := range u.mappings {
		if m.Device != device || m.Channel != channel {
			continue
		}
		if cc && m.CC != nil && *m.CC == a {
			d, ok := u.descriptors[u.addresses[m.Address]]
			if !ok {
				u.status.Set("Mapped parameter is no longer in this score.")
				return
			}
			v, err := control.CCValue(d, b)
			if err != nil {
				u.status.Set(err.Error())
				return
			}
			value := "off"
			if v != nil {
				value = strconv.FormatFloat(*v, 'f', -1, 64)
			}
			u.queue("live", map[string]string{"type": "param", "address": m.Address, "value": value})
			return
		}
		if (on || off) && m.Note != nil && *m.Note == a {
			if on {
				u.mappedAction(m.Action)
			}
			return
		}
	}
	bytes := []byte{byte(status), byte(a)}
	if data.Length() == 3 {
		bytes = append(bytes, byte(b))
	}
	u.processMIDIAt(device, bytes, at)
}
func (u *liveUI) mappedAction(target string) {
	parts := strings.Split(target, ":")
	values := map[string]string{"revision": u.props.Revision, "quantize": u.selected("[data-live-quantize]")}
	if len(parts) < 2 {
		return
	}
	switch parts[0] {
	case "scene":
		values["action"] = "launch"
		values["scene"] = parts[1]
	case "slot":
		if len(parts) != 3 {
			return
		}
		values["action"] = "slot"
		values["track"], values["pattern"] = parts[1], parts[2]
	case "stop-track":
		values["action"] = "trackStop"
		values["track"] = parts[1]
	case "transport":
		values["action"] = parts[1]
	default:
		return
	}
	u.queue("transport", values)
}
