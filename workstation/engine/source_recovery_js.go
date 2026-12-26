//go:build js && wasm

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"syscall/js"
	"time"
)

type sourceRecovery struct {
	id, base, file, parent, parentHash string
	content                            js.Value // Immutable browser string. Copy into Go only for a checkpoint.
	sequence                           uint64
	clean, dirty, submitted            bool
	control                            js.Value
	lastAttempt                        time.Time
}

func bindSourceRecovery(ctx context.Context, root js.Value, csrf string) func() {
	u := &workspaceUI{root: root, ctx: ctx, props: workspaceProps{CSRF: csrf}, editors: map[string]workspaceEditorBaseline{}}
	u.seedEditorBaseline()
	document := js.Global().Get("document")
	u.listen(document, "input", u.sourceInput)
	u.listen(document, "submit", u.sourceSubmitted)
	u.bindScoreIssues(document)
	go u.checkpointSources()
	return func() {
		u.closed.Store(true)
		for _, event := range u.events {
			event.target.Call("removeEventListener", event.name, event.callback, true)
			event.callback.Release()
		}
	}
}

// Check file and rejected saves also preserve a private copy. A submit
// and Undo can both happen before the first periodic checkpoint.
func (u *workspaceUI) sourceSubmitted(event js.Value) {
	if len(u.sources) == 0 {
		return
	}
	form := event.Get("target")
	if !u.owned(form) || !form.Call("matches", "#score form").Bool() {
		return
	}
	if copy := u.sources[workspaceFieldValue(form, "file")]; copy != nil && copy.id == workspaceFieldValue(form, "recoveryId") {
		copy.submitted = true
	}
}

func (u *workspaceUI) sourceInput(event js.Value) {
	control := event.Get("target")
	if !u.owned(control) || !control.Call("matches", "#score textarea").Bool() || !workspacePresent(u.root.Call("querySelector", "[data-source-recovery-status]")) {
		return
	}
	u.captureSource(control)
}

func (u *workspaceUI) captureSource(control js.Value) {
	form := control.Call("closest", "form")
	file, base := workspaceFieldValue(form, "file"), workspaceFieldValue(form, "fileRevision")
	if base == "" {
		base = workspaceFieldValue(form, "revision")
	}
	value := control.Get("value")
	clean := value.Equal(control.Get("defaultValue")) && !form.Call("hasAttribute", "data-code-unsaved").Bool()
	if u.sources == nil {
		u.sources = make(map[string]*sourceRecovery)
	}
	copy := u.sources[file]
	if copy == nil || copy.base != base || copy.clean {
		if clean {
			return
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			u.sourceStatus("Recovery could not start. Keep this window open.")
			return
		}
		copy = &sourceRecovery{id: hex.EncodeToString(id[:]), file: file, base: base, parent: workspaceFieldValue(form, "recoveryId"), parentHash: workspaceFieldValue(form, "recoveryHash")}
		u.sources[file] = copy
	}
	// An input event is a new edit only when it changes the text or the clean
	// state the copy holds, or when the copy is new. One paste or one
	// programmatic insertion of several lines fires an input event for each
	// line and each line break, all with the same final text; giving each a
	// new sequence would let a checkpoint sent during the burst differ from
	// its own retry. The form's recovery fields and the status line are
	// written either way, because a patch may have rendered them again.
	changed := copy.sequence == 0 || !copy.content.Equal(value) || copy.clean != clean
	if changed {
		copy.sequence++
		copy.content, copy.clean, copy.dirty = value, clean, true
	}
	copy.control = control
	receipt := map[string]string{"recoveryId": copy.id, "recoverySequence": strconv.FormatUint(copy.sequence, 10), "recoveryParentId": copy.parent, "recoveryParentHash": copy.parentHash}
	if clean {
		// Further edits start a new copy, never a fork of this one.
		receipt = map[string]string{"recoveryId": "", "recoverySequence": "0", "recoveryParentId": "", "recoveryParentHash": ""}
	}
	for name, value := range receipt {
		if node := workspaceField(form, name); workspacePresent(node) {
			node.Set("value", value)
		}
	}
	if changed {
		if clean {
			// Undo before the first checkpoint leaves nothing to close.
			// Avoid a network round trip and a permanent on-disk receipt.
			if copy.lastAttempt.IsZero() && !copy.submitted && copy.parent == "" {
				delete(u.sources, file)
				u.sourceClean()
				return
			}
			u.sourceStatus("Clearing this window’s recovery copy…")
			copy.dirty = false
			copy.content = js.Undefined()
			go u.closeRecovery(*copy)
		} else {
			u.sourceStatus("Keeping a private recovery copy… The score file is unchanged.")
		}
	} else if u.sourceStatusText != "" {
		u.sourceStatus(u.sourceStatusText)
	}
}

func (u *workspaceUI) sourceClean() {
	u.sourceStatus("No unsaved Code edits.")
	if notice := js.Global().Get("document").Call("getElementById", "studio-refresh-notice"); workspacePresent(notice) && !notice.Get("hidden").Bool() {
		refreshShell()
	}
}

// Send a private copy’s closing receipt immediately. A late write cannot
// resurrect it. Retry a lost receipt independently of any newer draft, without
// retaining either the score or a detached editor during an outage.
func (u *workspaceUI) closeRecovery(receipt sourceRecovery) {
	receipt.control = js.Undefined()
	for delay := time.Second; !u.checkpointSource(receipt); delay = min(2*delay, 30*time.Second) {
		select {
		case <-u.ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (u *workspaceUI) sourceStatus(text string) {
	u.sourceStatusText = text
	if node := u.root.Call("querySelector", "[data-source-recovery-status]"); workspacePresent(node) {
		syncLabel(node, text)
	}
}

// Recovery never uses the workspace mutation queue: it must not save the
// score, replace the editor's text, or delay musical edits and transport
// commands. Studio answers a checkpoint after reading only the file's
// revision, which takes no service lock.
func (u *workspaceUI) checkpointSources() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	if control := u.root.Call("querySelector", "#score textarea"); workspacePresent(control) {
		value, baseline := control.Get("value").String(), control.Get("defaultValue").String()
		if value != baseline && value != workspaceEditorNormalized(baseline) {
			u.captureSource(control)
		}
	}
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
		for file, current := range u.sources {
			if active := u.root.Call("querySelector", "#score textarea"); workspacePresent(active) && workspaceFieldValue(active.Call("closest", "form"), "file") == file {
				current.control = active
			}
			if workspacePresent(current.control) && current.control.Get("isConnected").Bool() {
				form := current.control.Call("closest", "form")
				matchesFile := workspaceFieldValue(form, "file") == file
				if base := workspaceFieldValue(form, "fileRevision"); matchesFile && base != "" && base != current.base {
					delete(u.sources, file)
					u.sourceStatus("No unsaved Code edits.")
					continue
				}
				if matchesFile && !current.clean && current.control.Get("value").Equal(current.control.Get("defaultValue")) && !form.Call("hasAttribute", "data-code-unsaved").Bool() {
					u.captureSource(current.control)
					continue
				}
			}
			if !current.dirty || time.Since(current.lastAttempt) < time.Second {
				continue
			}
			current.lastAttempt = time.Now()
			u.checkpointSource(*current)
		}
	}
}

// checkpointSource reports whether the server accepted or closed this copy.
func (u *workspaceUI) checkpointSource(snapshot sourceRecovery) bool {
	file := snapshot.file
	fields := map[string]string{"file": snapshot.file, "fileRevision": snapshot.base, "recoveryId": snapshot.id, "recoverySequence": strconv.FormatUint(snapshot.sequence, 10), "recoveryParentId": snapshot.parent, "recoveryParentHash": snapshot.parentHash}
	if snapshot.clean {
		fields["intent"] = "clear"
	} else {
		fields["content"] = snapshot.content.String()
	}
	data, _ := json.Marshal(fields)
	req := nativeRequest{Method: methodPost, Path: "/__actions/source-checkpoint", Body: data, Timeout: 5 * time.Second, Limit: 4096, Headers: map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": u.props.CSRF,
	}}
	send := req.do
	if snapshot.clean {
		send = req.sendClosingReceipt
	}
	response, err := send(u.ctx)
	// 409: Studio refuses a checkpoint whose copy is already closed at
	// or after this edit (see below).
	refused := err == nil && response.Status == statusConflict
	if err == nil && response.Status != statusOK {
		err = fmt.Errorf("recovery returned %d", response.Status)
	}
	// Studio says whether it kept a copy: it keeps none of text the
	// file already has, and names that file's revision. Older
	// versions do not say, and keep one. An answer that cannot be
	// read is a failed attempt, like a failed request.
	var reply struct {
		Data struct {
			Kept     *bool  `json:"kept"`
			Revision string `json:"revision"`
		} `json:"data"`
	}
	if err == nil {
		if decodeErr := decodeLimited(response.Body, 4096, &reply); decodeErr != nil {
			err = fmt.Errorf("recovery answer could not be read: %w", decodeErr)
		}
	}
	kept := reply.Data.Kept == nil || *reply.Data.Kept
	if u.closed.Load() {
		return true
	}
	current := u.sources[file]
	if current == nil || current.id != snapshot.id || current.sequence != snapshot.sequence {
		return err == nil || refused
	}
	if refused {
		// A Save, a Discard or an editor back at the file's text closed
		// this copy at or after this edit; one window's checkpoint is
		// refused for nothing else. That happens to a checkpoint in
		// flight while this window saves. The copy is finished, so this
		// edit is not sent again and nothing failed; an edit typed after
		// it has a higher sequence and is kept.
		current.dirty = false
		if workspacePresent(current.control) && current.control.Get("value").Equal(current.control.Get("defaultValue")) {
			u.sourceStatus("No unsaved Code edits.")
		} else {
			u.sourceStatus("This recovery copy was closed by a Save or Discard. Your next edit keeps a new one.")
		}
		return true
	}
	if err != nil {
		// closeRecovery retries closing receipts even if the musician has
		// already moved on. Ordinary edits share the periodic checkpoint.
		current.dirty = !snapshot.clean
		consoleWarn("Code recovery checkpoint", err)
		u.sourceStatus("Recovery could not save. Keep this window open; another attempt will follow.")
		return false
	}
	current.dirty = false
	if current.clean || !kept {
		// Closed: an edit after this starts a new copy.
		delete(u.sources, file)
	}
	if workspacePresent(current.control) && current.control.Get("isConnected").Bool() {
		// History must reference an acknowledged copy. A quick file switch
		// and Back can otherwise select a checkpoint not yet on disk.
		if location, err := url.Parse(js.Global().Get("location").Get("href").String()); err == nil {
			query := location.Query()
			if current.clean || !kept {
				query.Del("codeDraft")
			} else {
				query.Set("codeDraft", current.id)
			}
			location.RawQuery = query.Encode()
			js.Global().Get("history").Call("replaceState", js.Null(), "", location.String())
			form := current.control.Call("closest", "form")
			if target := workspaceField(form, "__gosx_return_to"); workspacePresent(target) {
				target.Set("value", location.RequestURI())
			}
		}
		if current.clean {
			u.sourceClean()
		} else if !kept {
			// The file has this text: the editor takes it, at the file's
			// revision, as its own, so the Code panel is no longer held
			// and follows the file like an editor without changes.
			if form := current.control.Call("closest", "form"); reply.Data.Revision != "" && current.control.Get("value").Equal(snapshot.content) {
				current.control.Set("defaultValue", snapshot.content)
				// The checkpoint acknowledged the exact text still on screen.
				// Drop the shell's old input baseline as well as the Code
				// draft marker, or a later refresh treats it as unsaved.
				domDrop(current.control, "data-edited")
				domDrop(current.control, "data-baseline")
				// This changed the editor outside a region patch. If a
				// second window now undoes the save, the old digest would
				// incorrectly say this pane already showed the undone text.
				if region := form.Call("closest", "[data-update-region]"); workspacePresent(region) {
					domDrop(region, "data-region-digest")
				}
				if field := workspaceField(form, "fileRevision"); workspacePresent(field) {
					field.Set("value", reply.Data.Revision)
				}
				form.Call("removeAttribute", "data-code-unsaved")
			}
			u.sourceStatus("No unsaved Code edits. The score file has this text.")
		} else {
			u.sourceStatus("Recovery copy kept on this device. Use Save file to apply edits to the song.")
		}
	}
	return true
}
