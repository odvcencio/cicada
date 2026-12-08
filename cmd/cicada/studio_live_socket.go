package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
)

// liveSocket streams binary telemetry frames. It sends the latest frame of
// each kind first, then each newer frame as it is published. The watcher
// publishes transport frames at 25 Hz. The route sits
// behind the per-launch bearer token that privateStudioService enforces.
func (s *studio) liveSocket(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		http.Error(w, "cross-origin live stream is not allowed", http.StatusForbidden)
		return
	}
	if s.transport.telemetry == nil {
		http.Error(w, "telemetry is unavailable", http.StatusServiceUnavailable)
		return
	}
	connection, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer connection.CloseNow()
	publisher := s.transport.telemetry
	// Subscribe before reading Latest so no frame published in between is lost.
	subscriber := publisher.Subscribe(8)
	defer publisher.Unsubscribe(subscriber)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		previews := make(livePreviewSession)
		defer previews.close()
		defer cancel()
		for {
			kind, data, err := connection.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageText {
				if err := s.handleLiveMessage(data, previews); err != nil {
					response, _ := json.Marshal(struct {
						Type    string `json:"type"`
						Message string `json:"message"`
					}{Type: "error", Message: err.Error()})
					writeCtx, done := context.WithTimeout(ctx, time.Second)
					err := connection.Write(writeCtx, websocket.MessageText, response)
					done()
					if err != nil {
						return
					}
				}
			}
		}
	}()
	write := func(data []byte) bool {
		writeCtx, done := context.WithTimeout(ctx, time.Second)
		defer done()
		return connection.Write(writeCtx, websocket.MessageBinary, data) == nil
	}
	latest := publisher.Latest()
	for kind := liveplay.FrameTransport; kind <= liveplay.FrameHealth; kind++ {
		if latest[kind] != nil && !write(latest[kind]) {
			return
		}
	}
	// The producer publishes transport frames every 40 ms, which is already
	// below 30 Hz, so each notification is written at once.
	for {
		select {
		case <-ctx.Done():
			return
		case kind := <-subscriber.C:
			if data := publisher.Latest()[kind]; data != nil && !write(data) {
				return
			}
		}
	}
}

type livePreviewKey struct {
	entity string
	param  kernel.ParamID
}

type livePreview struct {
	stream    *liveplay.Player
	version   uint64
	committed bool
}

// Each socket owns only the override versions its messages published.
type livePreviewSession map[livePreviewKey]livePreview

// close runs on the socket reader, after its context has been canceled. It
// waits for cancellation queue space instead of losing a disconnected gesture.
// A paused player can keep it waiting until resume; stop closes the player and
// releases the reader, which then drops all of its player references.
func (previews livePreviewSession) close() {
	for _, preview := range previews {
		if !preview.committed {
			preview.stream.CancelPreviewWait(preview.version)
		}
	}
	clear(previews)
}

// handleLiveMessage queues previews through the player's control snapshot.
func (s *studio) handleLiveMessage(data []byte, previews livePreviewSession) error {
	var input struct {
		Type   string   `json:"type"`
		Entity string   `json:"entity"`
		Param  string   `json:"param"`
		Value  *float32 `json:"value"`
		Commit bool     `json:"commit"`
		// Effect names the effect of an insert-slot preview. When it is absent
		// the name is read from the score on disk; the player compares it with
		// the playing score either way.
		Effect string `json:"effect"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return fmt.Errorf("invalid live message: %w", err)
	}
	if input.Type != "preview-set" && input.Type != "preview-end" {
		return fmt.Errorf("unknown live message type %q", input.Type)
	}
	s.transport.mu.Lock()
	stream := s.transport.stream
	s.transport.mu.Unlock()
	if stream == nil {
		return fmt.Errorf("live player is unavailable")
	}
	trackID, ok := strings.CutPrefix(input.Entity, "track:")
	busID, isBus := strings.CutPrefix(input.Entity, "bus:")
	if isBus {
		trackID, ok = busID, busID != ""
	}
	if !ok || trackID == "" {
		return fmt.Errorf("unknown preview entity %q", input.Entity)
	}
	id, ok := kernel.FindParam(input.Param)
	if !ok {
		return fmt.Errorf("unknown preview parameter %q", input.Param)
	}
	key := livePreviewKey{entity: input.Entity, param: id}
	if input.Type == "preview-set" {
		if input.Value == nil {
			return fmt.Errorf("preview-set requires a value")
		}
		var target liveplay.PreviewTarget
		var err error
		if isBus {
			// Only an insert setting of a group bus can be previewed.
			if !engine.IsInsertBusSlotParam(id) {
				return fmt.Errorf("a group bus previews only its insert settings")
			}
			target, err = stream.ResolvePreviewBus(trackID)
		} else {
			target, err = stream.ResolvePreviewTrack(trackID)
		}
		if err != nil {
			return err
		}
		var version uint64
		if stage, _, isSlot := engine.InsertSlotOf(id); isSlot {
			effect := input.Effect
			if effect == "" {
				effect = s.liveInsertName(trackID, stage, isBus)
			}
			version, err = stream.SetResolvedInsertPreview(target, id, *input.Value, effect)
		} else {
			version, err = stream.SetResolvedPreview(target, id, *input.Value)
		}
		if err != nil {
			return err
		}
		previews[key] = livePreview{stream: stream, version: version}
		return nil
	}
	// End a known gesture by its version even if its track was removed. The
	// render thread has already retired it, and socket ownership can be dropped.
	if _, owned := previews[key]; !owned && !isBus {
		if _, present := stream.TrackIndex(trackID); !present {
			return fmt.Errorf("unknown preview entity %q", input.Entity)
		}
	}
	if input.Commit {
		if preview, ok := previews[key]; ok && preview.stream == stream {
			preview.committed = true
			previews[key] = preview
		}
		return nil // Activation clears the preview after the committed value lands.
	}
	preview, ok := previews[key]
	if !ok || preview.stream != stream {
		return nil
	}
	if err := stream.CancelPreview(preview.version); err != nil {
		return err
	}
	delete(previews, key)
	return nil
}

// liveInsertName reads the name of the effect at a stage of a track's insert
// chain from the score on disk, or "" when there is none. The score on disk may
// be ahead of the playing one; the player compares the name it is given with
// the playing score and refuses a preview that names another effect.
func (s *studio) liveInsertName(trackID string, stage int, isBus bool) string {
	p, _, err := s.liveProject()
	if err != nil || p == nil {
		return ""
	}
	if isBus {
		for i, name := range project.GroupBusNames(p) {
			if name == trackID {
				if names := project.BusInsertNames(p, i); stage < len(names) {
					return names[stage]
				}
			}
		}
		return ""
	}
	for i, track := range p.Tracks {
		if track.ID == trackID {
			if names := project.TrackInsertNames(p, i); stage < len(names) {
				return names[stage]
			}
		}
	}
	return ""
}
