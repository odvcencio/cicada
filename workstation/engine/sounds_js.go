//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

type soundJob struct {
	patch, name string
	sequence    uint64
	track       string
}

type soundsUI struct {
	root  js.Value
	props struct {
		CSRF, Scale, Pattern, Revision, Machine, SourceRevision string
		Tempo, Root                                             int
	}
	ctx      context.Context
	cancel   context.CancelFunc
	closed   atomic.Bool
	lease    string
	renew    time.Time
	sequence uint64
	selected string
	pending  bool
	wake     chan struct{}
	jobMu    sync.Mutex
	latest   soundJob
	bindings []samplerBinding
}

type soundResponse struct {
	Lease      string `json:"lease"`
	ExpiresMS  int64  `json:"expiresMs"`
	DurationMS int64  `json:"durationMs"`
	Active     bool   `json:"active"`
	Error      string `json:"error"`
}

func mountSounds(host enginewasm.Context) (enginewasm.Handle, error) {
	ctx, cancel := context.WithCancel(context.Background())
	u := &soundsUI{root: host.Mount(), ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	if err := host.DecodeProps(&u.props); err != nil {
		cancel()
		return nil, err
	}
	if !workspacePresent(u.root) {
		cancel()
		return nil, fmt.Errorf("sound browser is missing")
	}
	if workspacePresent(u.root.Call("querySelector", "[data-sound-search]")) {
		u.bindLibrary()
	}
	u.on(u.root, "click", func(e js.Value) {
		button := e.Get("target").Call("closest", "[data-sound-preview], [data-sound-stop]")
		if !workspacePresent(button) || !u.root.Call("contains", button).Bool() {
			return
		}
		e.Call("preventDefault")
		patch := workspaceAttr(button, "data-sound-preview")
		if patch == "" || patch == u.selected {
			u.stop("Preview stopped.")
			return
		}
		// Retire a pending preparation before sending the newer choice. The
		// server sequence guard also handles these requests arriving backwards.
		u.sequence++
		u.beacon(u.lease, "stop", u.sequence)
		u.sequence++
		u.selected, u.pending = patch, true
		name := workspaceAttr(button, "data-sound-name")
		u.render("Preparing " + name + "…")
		track := ""
		if u.props.Pattern != "" {
			track = u.root.Call("querySelector", "[data-pattern-preview-track]").Get("value").String()
		}
		u.queue(soundJob{patch: patch, name: name, sequence: u.sequence, track: track})
	})
	u.on(u.root, "change", func(e js.Value) {
		if e.Get("target").Call("matches", "[data-pattern-preview-track]").Bool() {
			u.syncPatternSound(e.Get("target").Get("value").String(), true)
			if u.selected != "" {
				u.stop("Preview stopped. Loop again with the chosen track.")
			}
		}
	})
	u.on(u.root, "keydown", func(e js.Value) {
		if key := e.Get("key").String(); key == " " || key == "Enter" {
			if workspacePresent(e.Get("target").Call("closest", "[data-sound-preview], [data-sound-stop], [data-instrument-patch]")) {
				e.Call("stopPropagation")
			}
		}
		if e.Get("key").String() == "Escape" && u.selected != "" {
			e.Call("preventDefault")
			e.Call("stopPropagation")
			u.stop("Preview stopped.")
		}
	})
	u.on(js.Global(), "pagehide", func(js.Value) {
		u.sequence++
		u.beacon(u.lease, "close", u.sequence)
	})
	u.root.Call("setAttribute", "data-sounds-ready", "true")
	if u.props.Pattern != "" {
		choice := u.root.Call("querySelector", "[data-pattern-preview-track]")
		if workspacePresent(choice) {
			u.syncPatternSound(choice.Get("value").String(), false)
		}
	}
	message := ""
	if u.props.Pattern != "" {
		message = "Preview leaves your song position unchanged."
		if js.Global().Get("location").Get("pathname").String() == "/studio" {
			message = ""
		}
	}
	u.render(message)
	go u.run()
	go u.observe()
	return enginewasm.HandleFunc(func() {
		if u.closed.Swap(true) {
			return
		}
		u.sequence++
		u.beacon(u.lease, "close", u.sequence)
		u.cancel()
		for _, binding := range u.bindings {
			binding.node.Call("removeEventListener", binding.event, binding.fn)
			binding.fn.Release()
		}
	}), nil
}

func (u *soundsUI) bindLibrary() {
	selectRow := func(id string) {
		if u.selected != "" && u.selected != id {
			// Never leave a different patch playing behind hidden controls.
			u.stop("Preview stopped.")
		}
		rows := u.root.Call("querySelectorAll", "[data-instrument-patch]")
		for i := 0; i < rows.Length(); i++ {
			item := rows.Index(i)
			item.Call("setAttribute", "aria-pressed", strconv.FormatBool(workspaceAttr(item, "data-instrument-patch") == id))
		}
		details := u.root.Call("querySelectorAll", "[data-sound-detail]")
		for i := 0; i < details.Length(); i++ {
			detail := details.Index(i)
			detail.Set("hidden", workspaceAttr(detail, "data-sound-detail") != id)
		}
		u.root.Call("querySelector", ".selected-sound").Set("hidden", id == "")
	}
	apply := func(e js.Value) {
		if !e.Get("target").Call("matches", "[data-sound-search], [data-sound-filter]").Bool() {
			return
		}
		search := u.root.Call("querySelector", "[data-sound-search]")
		filter := u.root.Call("querySelector", "[data-sound-filter]")
		query := strings.Fields(strings.ToLower(search.Get("value").String()))
		family := filter.Get("value").String()
		rows := u.root.Call("querySelectorAll", "[data-instrument-patch]")
		visible, selected := 0, ""
		for i := 0; i < rows.Length(); i++ {
			row := rows.Index(i)
			match := family == "" || family == workspaceAttr(row, "data-sound-family")
			text := strings.ToLower(workspaceAttr(row, "data-sound-search-text"))
			for _, word := range query {
				match = match && strings.Contains(text, word)
			}
			row.Set("hidden", !match)
			if match {
				visible++
				if selected == "" || workspaceAttr(row, "aria-pressed") == "true" {
					selected = workspaceAttr(row, "data-instrument-patch")
				}
			}
		}
		selectRow(selected)
		u.root.Call("querySelector", "[data-sound-empty]").Set("hidden", visible != 0)
		count := strconv.Itoa(visible) + " sounds"
		if visible == 1 {
			count = "1 sound"
		}
		u.root.Call("querySelector", "[data-sound-count]").Set("textContent", count)
	}
	u.on(u.root, "input", apply)
	u.on(u.root, "click", func(e js.Value) {
		row := e.Get("target").Call("closest", "[data-instrument-patch]")
		if workspacePresent(row) {
			selectRow(workspaceAttr(row, "data-instrument-patch"))
		}
	})
}

func (u *soundsUI) on(node js.Value, event string, handler func(js.Value)) {
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 && !u.closed.Load() {
			handler(args[0])
		}
		return nil
	})
	node.Call("addEventListener", event, callback)
	u.bindings = append(u.bindings, samplerBinding{node, event, callback})
}

func (u *soundsUI) render(message string) {
	if u.closed.Load() || !u.root.Get("isConnected").Bool() {
		return
	}
	u.root.Call("querySelector", "[data-sound-status]").Set("textContent", message)
	buttons := u.root.Call("querySelectorAll", "[data-sound-preview]")
	for i := 0; i < buttons.Length(); i++ {
		button := buttons.Index(i)
		selected := u.selected == workspaceAttr(button, "data-sound-preview")
		label, text := "Audition "+workspaceAttr(button, "data-sound-name"), "Audition"
		if u.props.Pattern != "" {
			label, text = "Loop "+workspaceAttr(button, "data-sound-name"), "Loop part"
		}
		if selected {
			label, text = "Stop "+workspaceAttr(button, "data-sound-name")+" preview", "Stop"
			if u.pending {
				text = "Cancel"
			}
		}
		button.Set("disabled", false)
		button.Set("textContent", text)
		button.Call("setAttribute", "aria-label", label)
		button.Call("setAttribute", "aria-pressed", strconv.FormatBool(selected))
		button.Call("setAttribute", "aria-busy", strconv.FormatBool(selected && u.pending))
	}
	if stop := u.root.Call("querySelector", "[data-sound-stop]"); workspacePresent(stop) {
		stop.Set("disabled", u.selected == "")
	}
}

func (u *soundsUI) stop(message string) {
	u.sequence++
	u.beacon(u.lease, "stop", u.sequence)
	u.pending = true
	u.render("Stopping preview…")
	u.queue(soundJob{name: message, sequence: u.sequence})
}

func (u *soundsUI) queue(job soundJob) {
	u.jobMu.Lock()
	if job.sequence >= u.latest.sequence {
		u.latest = job
	}
	u.jobMu.Unlock()
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *soundsUI) beacon(lease, action string, sequence uint64) {
	if lease == "" {
		return
	}
	form := url.Values{"csrf_token": {u.props.CSRF}, "action": {action}, "lease": {lease}, "sequence": {strconv.FormatUint(sequence, 10)}}
	blob := js.Global().Get("Blob").New([]any{form.Encode()}, map[string]any{"type": "application/x-www-form-urlencoded"})
	js.Global().Get("navigator").Call("sendBeacon", "/__actions/sound-preview", blob)
}

func (u *soundsUI) post(ctx context.Context, values map[string]string) (soundResponse, error) {
	var result soundResponse
	values["csrf_token"] = u.props.CSRF
	data, err := json.Marshal(values)
	if err != nil {
		return result, err
	}
	response, err := nativeRequest{Method: methodPost, Path: "/__actions/sound-preview", Body: data, Timeout: 10 * time.Second, Limit: 16 << 10, Headers: map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": u.props.CSRF,
	}}.do(ctx)
	if err != nil {
		return result, fmt.Errorf("sound preview could not reach the audio service")
	}
	var receipt struct {
		OK      bool          `json:"ok"`
		Message string        `json:"message"`
		Data    soundResponse `json:"data"`
	}
	if err := decodeLimited(response.Body, 16<<10, &receipt); err != nil {
		return result, fmt.Errorf("sound preview returned an unreadable response")
	}
	if response.Status < 200 || response.Status >= 300 || !receipt.OK {
		if receipt.Message == "" {
			receipt.Message = "Sound preview is unavailable."
		}
		return result, fmt.Errorf("%s", receipt.Message)
	}
	return receipt.Data, nil
}

func (u *soundsUI) ensureLease() error {
	if u.lease != "" && time.Now().Before(u.renew) {
		return nil
	}
	u.beacon(u.lease, "close", max(1, u.sequence))
	// A managed navigation may dispose the surface during this handshake.
	// Read the response so that its new lease can still be released afterward.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := u.post(ctx, map[string]string{"action": "open"})
	if err != nil {
		return err
	}
	if u.closed.Load() {
		u.beacon(response.Lease, "close", max(1, u.sequence))
		return context.Canceled
	}
	u.lease, u.renew = response.Lease, time.Now().Add(time.Duration(response.ExpiresMS)*time.Millisecond-time.Minute)
	return nil
}

func (u *soundsUI) run() {
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-u.wake:
			u.jobMu.Lock()
			job := u.latest
			u.jobMu.Unlock()
			if job.sequence != u.sequence {
				continue
			}
			if job.patch == "" {
				var err error
				if u.lease != "" {
					_, err = u.post(u.ctx, map[string]string{"action": "stop", "lease": u.lease, "sequence": strconv.FormatUint(job.sequence, 10)})
				}
				if job.sequence == u.sequence && !u.closed.Load() {
					u.pending = false
					if err != nil {
						u.render(err.Error())
					} else {
						u.selected = ""
						u.render(job.name)
					}
				}
				continue
			}
			err := u.ensureLease()
			if job.sequence != u.sequence || u.closed.Load() {
				continue
			}
			if err == nil {
				values := map[string]string{"action": "play", "lease": u.lease, "sequence": strconv.FormatUint(job.sequence, 10), "patch": job.patch, "tempo": strconv.Itoa(u.props.Tempo), "root": strconv.Itoa(u.props.Root), "scale": u.props.Scale}
				if u.props.Pattern != "" {
					// The preview's update region names the revision it shows (rule
					// R1); the props hold the one it was mounted with.
					version := engineVersion(u.root, workspaceVersion{Revision: u.props.Revision, SourceRevision: u.props.SourceRevision})
					values = map[string]string{"action": "pattern", "lease": u.lease, "sequence": strconv.FormatUint(job.sequence, 10), "pattern": u.props.Pattern, "revision": version.Revision, "track": job.track}
					if u.props.Machine != "" {
						values["action"], values["machine"], values["source_revision"] = "machine", u.props.Machine, version.SourceRevision
					}
				}
				_, err = u.post(u.ctx, values)
			}
			if job.sequence != u.sequence || u.closed.Load() {
				continue
			}
			u.pending = false
			if err != nil {
				// The service may have started audio before its acknowledgement
				// was lost. Retire that request and acknowledge Stop before
				// declaring the browser idle; a failed Stop remains retryable.
				u.stop(err.Error())
			} else {
				message := "Listening to " + job.name + "."
				if u.props.Pattern != "" {
					message = "Looping " + job.name + " with " + job.track + "."
				}
				u.render(message)
			}
		}
	}
}

func (u *soundsUI) observe() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
			if u.selected == "" || u.pending || u.lease == "" {
				continue
			}
			sequence := u.sequence
			result, err := u.post(u.ctx, map[string]string{"action": "state", "lease": u.lease})
			if sequence != u.sequence || u.pending {
				continue
			}
			if err != nil {
				u.stop(err.Error())
				continue
			}
			if !result.Active {
				u.selected = ""
				message := "Choose another sound to compare."
				if u.props.Pattern != "" {
					message = "Preview stopped."
				}
				if result.Error != "" {
					message = result.Error
				}
				u.render(message)
			}
		}
	}
}
