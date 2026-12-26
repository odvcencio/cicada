package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/session"
)

// Action handlers adapt native HTML forms to the existing revision-checked
// domain commands. They never write scores or operate audio devices themselves.
func (s *studioApp) mutation(path string, payload func(map[string]string) (any, error)) action.Handler {
	return func(ctx *action.Context) error {
		if err := actionValues(ctx); err != nil {
			return err
		}
		if err := s.checkTarget(ctx, path); err != nil {
			return err
		}
		data, err := payload(ctx.FormData)
		if err != nil {
			return action.Validation(err.Error(), nil, ctx.FormData)
		}
		var response json.RawMessage
		// The payload owns the target file revision. Keep the source and
		// generation from the form that presented it, including for actions
		// whose payload builder only describes the musical change.
		sendCtx := ctx.Request.Context()
		if generation := ctx.FormData["generation"]; generation != "" {
			sendCtx = withWritePreconditions(sendCtx, "", ctx.FormData["source_revision"], generation)
		}
		if err := s.backend.call(sendCtx, http.MethodPost, path, data, &response); err != nil {
			var unknown *writeUnknownError
			if errors.As(err, &unknown) {
				// The outcome is not confirmed yet: the write may
				// have committed. Say exactly that (never "not
				// saved"), and keep the submitted values.
				result := action.Error(http.StatusBadGateway, unknown.Error())
				if path == "/api/source" || path == "/api/files" {
					result.Result.Values = s.preserveDraft(ctx)
				} else {
					result.Result.Values = ctx.FormData
				}
				return result
			}
			var failure *backendError
			if errors.As(err, &failure) {
				result := action.Error(failure.Status, failure.Message)
				if path == "/api/pattern" && ctx.FormData["action"] == "delete" {
					result.Result.Message = patternDeleteRefusal(failure, ctx.FormData)
				}
				if path == "/api/source" || path == "/api/files" {
					result.Result.Values = s.preserveDraft(ctx)
				} else {
					result.Result.Values = ctx.FormData
				}
				return result
			}
			if path == "/api/source" || path == "/api/files" {
				result := action.Error(http.StatusServiceUnavailable, "The audio service is unavailable. The score was not saved.")
				result.Result.Values = s.preserveDraft(ctx)
				return result
			}
			return err
		}
		if path == "/api/sound" {
			if handled, err := s.rackTransferResponse(ctx, response); handled {
				return err
			}
		}
		if path == "/api/files" && ctx.FormData["intent"] == "check" {
			var checked struct {
				Valid       bool                  `json:"valid"`
				Diagnostics []notation.Diagnostic `json:"diagnostics"`
				Error       string                `json:"error"`
			}
			_ = json.Unmarshal(response, &checked)
			values := s.preserveDraft(ctx)
			if checked.Valid {
				ctx.SetResult(action.Result{OK: true, Message: "File check passed. Draft is not saved.", Values: values})
				return nil
			}
			message := checked.Error
			for _, d := range checked.Diagnostics {
				if d.Severity == "error" {
					message += fmt.Sprintf(" %d:%d %s: %s", d.Position.Line, d.Position.Column, d.Code, d.Message)
				}
			}
			return action.Validation(message, nil, values)
		}
		// Explicit redirect gives native and enhanced forms the same refreshed
		// projection. Never put full score text into a cookie-backed flash.
		if path == "/api/takes" && ctx.FormData["action"] == "record" && ctx.FormData["timeline"] == "on" {
			choice := vocalRecordingChoice{Track: ctx.FormData["track"], Section: ctx.FormData["recordSection"], Passes: ctx.FormData["passes"]}
			session.Current(ctx.Request).Set("vocal-recording-range", choice)
			if choice.Section != "" {
				session.Current(ctx.Request).Delete("vocal-range")
				session.Current(ctx.Request).Delete("vocal-audition")
			}
		}
		if path == "/api/takes" && ctx.FormData["action"] == "record" && ctx.FormData["recordSection"] != "" {
			track, section := ctx.FormData["track"], ctx.FormData["recordSection"]
			target := "/?panel=session&vocalTrack=" + url.QueryEscape(track) + "&recordSection=" + url.QueryEscape(section)
			if from, ok := shellOrigin(ctx.Request); ok {
				query := from.Query()
				query.Set("vocalTrack", track)
				query.Set("recordSection", section)
				query.Set("dock", "takes")
				query.Set("region", "detail")
				target = "/studio?" + query.Encode()
			}
			ctx.FormData = nil
			ctx.Redirect(target)
			return nil
		}
		if path == "/api/takes" && ctx.FormData["timeline"] == "on" && ctx.FormData["takeId"] != "" {
			// Keep an auditioned phrase selected when the refreshed projection
			// arrives, so Hear in song -> Use this range uses the same interval.
			session.Current(ctx.Request).Set("vocal-range", map[string]string{"takeId": ctx.FormData["takeId"], "start": ctx.FormData["recordStart"], "end": ctx.FormData["recordEnd"]})
			if command := ctx.FormData["action"]; command == "listen" || command == "listen-loop" {
				session.Current(ctx.Request).Set("vocal-audition", map[string]string{"revision": ctx.FormData["revision"], "takeId": ctx.FormData["takeId"], "start": ctx.FormData["recordStart"], "end": ctx.FormData["recordEnd"], "gainDB": ctx.FormData["gainDB"], "auditionMode": ctx.FormData["auditionMode"], "offsetMS": ctx.FormData["offsetMS"], "fadeMS": ctx.FormData["fadeMS"], "crossfadeMS": ctx.FormData["crossfadeMS"], "elasticPresent": ctx.FormData["elasticPresent"], "elastic": ctx.FormData["elastic"]})
			} else {
				session.Current(ctx.Request).Delete("vocal-audition")
			}
		}
		if path == "/api/undo" || path == "/api/redo" || path == "/api/source" {
			session.Current(ctx.Request).Delete("vocal-audition")
		}
		if path == "/api/source" || path == "/api/files" {
			if err := s.clearSourceDraft(ctx.Request, ctx.FormData["file"], ctx.FormData); err != nil {
				return action.Error(503, "The file was saved, but its recovery copy could not be retired. The copy is retained: "+err.Error())
			}
			var written struct {
				Source *string `json:"source"`
			}
			if _, saved := ctx.FormData["content"]; saved && s.notes != nil && json.Unmarshal(response, &written) == nil && written.Source != nil {
				// Other copies of the text the service wrote (it can differ
				// from the text sent), such as another window's, hold no
				// unsaved work. A copy that cannot be read is skipped: the
				// save has already succeeded.
				owner := workspaceOwner(ctx.Request)
				copies, _ := s.notes.sourceCopies(owner, ctx.FormData["file"])
				s.closeCopiesOfFile(ctx.Request.Context(), owner, ctx.FormData["file"], *written.Source, copies)
			}
			session.Current(ctx.Request).Delete("phrase-preview")
		}
		ctx.FormData = nil
		// Transport and export update their live bindings without changing the
		// score. Acknowledgement must not navigate away from their controls or
		// replace unrelated drafts. Native forms retain redirect-after-POST.
		if (path == "/api/automation/recording" || path == "/api/transport" || path == "/api/export" || path == "/api/export/midi" || path == "/api/export/stems") && action.WantsJSON(ctx.Request) {
			if path == "/api/export" {
				ctx.SetResult(action.Result{OK: true, Message: "Rendering started."})
			}
			if path == "/api/export/midi" {
				ctx.SetResult(action.Result{OK: true, Message: "MIDI is ready to download."})
			}
			if path == "/api/export/stems" {
				ctx.SetResult(action.Result{OK: true, Message: "Stem rendering started."})
			}
			return nil
		}
		ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/"), "")
		return nil
	}
}

// Native/managed forms supply FormData; Go/WASM engines invoke the same
// actions with JSON. GoSX keeps JSON in Payload for explicitly typed decoding.
func actionValues(ctx *action.Context) error {
	if len(ctx.Payload) == 0 {
		return nil
	}
	var values map[string]string
	if err := json.Unmarshal(ctx.Payload, &values); err != nil {
		return action.Validation("Action fields must be strings.", nil, nil)
	}
	ctx.FormData = values
	return nil
}

func integer(form map[string]string, key string) (int, error) {
	value, err := strconv.Atoi(form[key])
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number", key)
	}
	return value, nil
}

func finiteNumber(form map[string]string, key string) (float64, error) {
	n, err := strconv.ParseFloat(form[key], 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("%s must be a finite number", key)
	}
	return n, nil
}

func (s *studioApp) saveSource(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	// File selection and intent routing use the same fields for HTML forms
	// and JSON callers. Do not decode again after choosing the merge revision.
	ctx.Payload = nil
	if ctx.FormData["intent"] == "discard" {
		if err := s.clearSourceDraft(ctx.Request, ctx.FormData["file"], ctx.FormData); err != nil {
			return action.Error(503, "The recovery copy could not be discarded. It is retained: "+err.Error())
		}
		ctx.FormData = nil
		ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=code"), "Draft discarded. The file is unchanged.")
		return nil
	}
	if ctx.FormData["intent"] == "merge" {
		// Use the revision displayed beside this draft. The domain service
		// rejects the write again if another editor saves in the meantime.
		ctx.FormData["fileRevision"] = ctx.FormData["diskRevision"]
	}
	path := "/api/source"
	if ctx.FormData["file"] != "" {
		path = "/api/files"
	}
	return s.mutation(path, func(f map[string]string) (any, error) {
		revision := f["fileRevision"]
		if revision == "" {
			revision = f["revision"]
		}
		payload := map[string]any{"revision": revision, "source_revision": f["source_revision"], "source": f["content"]}
		if path == "/api/files" {
			payload["file"] = f["file"]
			if f["intent"] == "check" {
				payload["action"] = "check"
			}
		}
		return payload, nil
	})(ctx)
}

func (s *studioApp) audioCalibrate(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	if err := s.checkTarget(ctx, "/api/audio/calibrate"); err != nil {
		return err
	}
	var result audioCalibrateApplyResponse
	mode, id := ctx.FormData["mode"], ctx.FormData["profile_id"]
	payload := map[string]any{"apply": true}
	if mode != "" || id != "" {
		if id == "" || (mode != "auto" && mode != "check" && mode != "forget") {
			return action.Validation("Refresh Audio and choose a calibration action.", nil, ctx.FormData)
		}
		payload = map[string]any{"mode": mode, "profile_id": id}
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/audio/calibrate", payload, &result); err != nil {
		var failure *backendError
		if errors.As(err, &failure) {
			failureResult := action.Error(failure.Status, failure.Message)
			failureResult.Result.Values = ctx.FormData
			return failureResult
		}
		return action.Error(http.StatusServiceUnavailable, "Loopback latency was not measured. The audio service is unavailable.")
	}
	var measured loopbackResult
	if result.Result != nil {
		measured = *result.Result
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	message := fmt.Sprintf("Loopback latency measured: %s ms (%d frames), SNR %s dB. Recording offset applied: %s ms.", format(measured.TotalMS), measured.TotalFrames, format(measured.SNRDB), format(result.RecordingOffsetMS))
	if !result.Applied {
		message = fmt.Sprintf("Loopback latency measured: %s ms (%d frames), SNR %s dB. Recording offset not applied (would be %s ms).", format(measured.TotalMS), measured.TotalFrames, format(measured.SNRDB), format(result.RecordingOffsetMS))
	}
	switch mode {
	case "forget":
		message = "Calibration profile removed."
	case "check":
		message = result.Calibration.checkText()
	case "auto":
		message = fmt.Sprintf("Three passes agreed. Recording correction %.2f ms.", result.RecordingOffsetMS)
		if result.Calibration.Persistent {
			message += " Profile saved on this computer."
		} else {
			message += " This profile lasts for this session."
		}
	}
	if action.WantsJSON(ctx.Request) {
		ctx.SetResult(action.Result{OK: true, Message: message})
		return nil
	}
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=audio"), message)
	return nil
}

func (s *studioApp) fileHistory(command string) action.Handler {
	return func(ctx *action.Context) error {
		if err := actionValues(ctx); err != nil {
			return err
		}
		pending, err := s.hasRetainedNoteWork(ctx)
		if err != nil {
			pending = true
		}
		path := "/api/" + command
		if ctx.FormData["file"] != "" {
			path = "/api/files"
		}
		return s.mutation(path, func(f map[string]string) (any, error) {
			revision := f["revision"]
			if f["file"] != "" && f["fileRevision"] != "" {
				revision = f["fileRevision"]
			}
			payload := map[string]any{"revision": revision, "file": f["file"], "action": command, "protect_track_identities": pending || f["protect_track_identities"] == "true"}
			if f["file"] == "" {
				payload["source_revision"] = f["source_revision"]
				payload["generation"] = f["generation"]
			}
			return payload, nil
		})(ctx)
	}
}

func (s *studioApp) actions() map[string]action.Handler {
	edit := func(f map[string]string) map[string]any {
		return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "generation": f["generation"]}
	}
	return map[string]action.Handler{
		"track-rename":    s.renameTrack,
		"pattern-rename":  s.renameEntityAction("pattern", "Pattern renamed."),
		"bus-rename":      s.renameEntityAction("bus", "Bus renamed."),
		"arrange-group":   s.groupTracksAction,
		"scene-rename":    s.structureAction("scene-rename"),
		"scene-duplicate": s.structureAction("scene-duplicate"),
		"scene-add":       s.structureAction("scene-add"),
		"scene-delete":    s.structureAction("scene-delete"),
		"track-delete":    s.structureAction("track-delete"),
		"song-convert":    s.structureAction("song-convert"),

		"split-placement":     s.splitPlacement,
		"placement-selection": s.editPlacementSelection,
		"timeline-time":       s.editTimelineTime,
		"add-effect":          s.addEffect,
		"master-polish":       s.addMasterPolish,
		"rhythm-fx":           s.addRhythmFX,
		"midi-learn":          s.learnPortableMIDI,
		"midi-bind":           s.bindPortableMIDI,
		"preset-save": s.mutation("/api/library/save", func(f map[string]string) (any, error) {
			if f["source_revision"] == "" {
				return nil, fmt.Errorf("refresh Studio before saving a preset")
			}
			if strings.TrimSpace(f["track"]) == "" || strings.TrimSpace(f["name"]) == "" {
				return nil, fmt.Errorf("choose a track and enter a preset name")
			}
			return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "track": f["track"], "name": f["name"]}, nil
		}),
		"source-checkpoint":     s.checkpointSource,
		"transcribe":            s.transcribeMelody,
		"transcription-apply":   s.applyTranscription,
		"transcription-discard": s.discardTranscription,
		"sample-pack":           s.downloadSamplePack,
		"sample-pack-use":       s.useSamplePack,
		"soundpack-load":        s.loadSavedSoundpack,
		"sample-pack-import":    s.importSamplePack,
		"sample-pack-acoustic":  s.prepareAcousticPack,
		"place-audio":           s.placeAudioAction,
		"instrument-capture": s.mutation("/api/instrument-capture", func(f map[string]string) (any, error) {
			return map[string]any{"revision": f["revision"], "action": f["action"], "newName": f["newName"]}, nil
		}),
		"instrument-build": s.mutation("/api/instrument-build", func(f map[string]string) (any, error) {
			p := map[string]any{"revision": f["revision"], "action": f["action"], "takeId": f["takeId"], "scene": f["scene"]}
			if f["action"] == "remove" {
				i, err := integer(f, "index")
				if err != nil {
					return nil, err
				}
				p["index"] = i
			}
			return p, nil
		}),
		"instrument-fit": s.mutation("/api/instrument-fit", func(f map[string]string) (any, error) {
			hit, err := integer(f, "hit")
			if err != nil {
				return nil, err
			}
			return map[string]any{"revision": f["revision"], "sha256": f["sha256"], "hit": hit}, nil
		}),
		"instrument": s.mutation("/api/instrument", func(f map[string]string) (any, error) {
			return map[string]any{"revision": f["revision"], "action": f["action"], "pattern": f["pattern"], "newName": f["newName"], "track": f["track"], "value": f["value"]}, nil
		}),
		"automation-record": s.mutation("/api/automation/recording", func(f map[string]string) (any, error) {
			number := 0.0
			if f["command"] == "value" || f["command"] == "touch-start" {
				var err error
				number, err = finiteNumber(f, "number")
				if err != nil {
					return nil, err
				}
			}
			return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["command"], "path": f["path"], "name": f["takeId"], "value": map[string]any{"number": number, "replace": f["replace"] == "on", "monitor": f["monitor"] == "on", "mode": f["mode"], "compress": f["compress"] == "on" || f["compress"] == "true"}}, nil
		}),
		"automation": func(ctx *action.Context) error {
			if err := actionValues(ctx); err != nil {
				return err
			}
			if ctx.FormData["action"] == "mod-rack-lfo" || ctx.FormData["action"] == "mod-rack-env" {
				return s.modRackAction(ctx)
			}
			return s.mutation("/api/automation", func(f map[string]string) (any, error) {
				if f["action"] == "mod-source-add" {
					return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "value": map[string]string{"sourcekind": f["sourcekind"], "name": f["name"], "rate": f["rate"], "wave": f["wave"], "source": f["source"]}}, nil
				}
				if f["action"] == "mod-source-edit" {
					index := 0
					if f["operation"] == "point-set" || f["operation"] == "point-remove" {
						var err error
						index, err = integer(f, "index")
						if err != nil {
							return nil, err
						}
					}
					return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "value": map[string]any{"operation": f["operation"], "source": f["source"], "field": f["field"], "value": f["value"], "index": index, "at": f["at"], "shape": f["shape"]}}, nil
				}
				if f["action"] == "mod-route" {
					return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "value": map[string]string{"operation": f["operation"], "source": f["source"], "target": f["target"], "mode": f["mode"], "depth": f["depth"]}}, nil
				}
				if f["action"] == "automation-splice" {
					var pts []map[string]any
					if err := json.Unmarshal([]byte(f["points"]), &pts); err != nil || len(pts) == 0 {
						return nil, fmt.Errorf("automation-splice requires a non-empty points list")
					}
					return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": "automation-splice", "path": f["path"], "value": map[string]any{"startAt": f["startAt"], "endAt": f["endAt"], "replace": f["replace"] == "on" || f["replace"] == "true", "points": pts}}, nil
				}
				if f["action"] == "automation-point-set" || f["action"] == "automation-point-remove" {
					curve := 0.0
					if f["shape"] == "curve" {
						var err error
						curve, err = finiteNumber(f, "curve")
						if err != nil || curve < -8 || curve > 8 {
							return nil, fmt.Errorf("curve tension must be −8 to +8")
						}
					}
					return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "path": f["path"], "value": map[string]any{"oldAt": f["oldAt"], "at": f["at"], "value": f["value"], "shape": f["shape"], "curve": curve}}, nil
				}
				return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "scene": f["scene"], "path": f["path"], "value": f["value"]}, nil
			})(ctx)
		},
		"clip": s.mutation("/api/clip", func(f map[string]string) (any, error) {
			payload := map[string]any{"revision": f["revision"], "action": f["action"], "pattern": f["pattern"], "newName": f["newName"], "scene": f["scene"], "track": f["track"]}
			if f["action"] == "warp-clip" {
				payload["warpMap"] = strings.TrimSpace(f["warpMap"])
				switch {
				case f["warpReset"] == "1":
					payload["warpMap"] = "off"
				case f["warpUnlink"] == "1":
					payload["warpMap"] = "unlink"
				case f["warpLink"] != "":
					payload["warpLink"] = strings.Split(f["warpLink"], ",")
				}
				if f["warpPlacement"] != "" {
					payload["warpPlacement"] = f["warpPlacement"]
				}
			}
			if f["action"] == "clip-settings" {
				settings := map[string]any{}
				for _, name := range []string{"start", "end", "fadeIn", "fadeOut"} {
					value, err := integer(f, name)
					if err != nil {
						return nil, err
					}
					settings[name] = value
				}
				gain, err := finiteNumber(f, "gainDB")
				if err != nil {
					return nil, err
				}
				settings["gainDB"] = gain
				payload["clipSettings"] = settings
			}
			return payload, nil
		}),
		"project": s.mutation("/api/project", func(f map[string]string) (any, error) {
			tempo, err := finiteNumber(f, "tempo")
			if err != nil || tempo < 20 || tempo > 300 || math.Abs(tempo*1000-math.Round(tempo*1000)) > 1e-6 {
				return nil, fmt.Errorf("tempo must be 20–300 BPM with up to three decimal places")
			}
			return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "metadata": map[string]any{"title": f["title"], "tempoMilli": int(math.Round(tempo * 1000)), "root": f["root"], "scale": f["scale"]}}, nil
		}),
		"pattern":         s.patternAction,
		"notes":           s.notesAction,
		"sound-preview":   s.soundPreviewAction,
		"hosted-macro":    s.mutation("/api/sound", hostedMacroPayload),
		"preset-morph":    s.mutation("/api/sound", morphPayload),
		"design-preview":  s.designPreview,
		"sampler":         s.samplerAction,
		"live":            s.liveAction,
		"launch":          s.launchAction,
		"note-preview":    s.previewNotes,
		"note-commit":     s.commitNotes,
		"overdub-start":   s.startClipOverdub,
		"note-checkpoint": s.checkpointNotes,
		"note-restore":    s.restoreNotes,
		"loudness-reset":  s.mutation("/api/loudness/reset", func(f map[string]string) (any, error) { return edit(f), nil }),
		"generate":        s.generatePhrase,
		"mutate":          s.mutatePhrase,
		"source":          s.saveSource,
		"toggle": s.mutation("/api/toggle", func(f map[string]string) (any, error) {
			step, err := integer(f, "step")
			if err != nil {
				return nil, err
			}
			p := edit(f)
			p["step"] = step
			p["pattern"] = f["pattern"]
			p["lane"] = f["lane"]
			if f["modifier"] != "" {
				p["modifier"] = f["modifier"]
			}
			if f["pitch"] != "" {
				pitch, err := integer(f, "pitch")
				if err != nil {
					return nil, err
				}
				p["pitch"] = pitch
			}
			return p, nil
		}),
		"transport": s.mutation("/api/transport", func(f map[string]string) (any, error) {
			p := edit(f)
			for _, name := range []string{"placement", "section", "start", "end", "mode"} {
				if f[name] != "" {
					p[name] = f[name]
				}
			}
			if f["loop"] != "" {
				value, err := strconv.ParseBool(f["loop"])
				if err != nil {
					return nil, fmt.Errorf("loop must be true or false")
				}
				p["loop"] = value
			}
			p["action"] = f["action"]
			p["scene"] = f["scene"]
			p["track"] = f["track"]
			p["pattern"] = f["pattern"]
			if f["entry"] != "" {
				v, e := integer(f, "entry")
				if e != nil {
					return nil, e
				}
				p["entry"] = v
			}
			if f["quantize"] != "" && f["quantize"] != "-1" {
				v, e := integer(f, "quantize")
				if e != nil {
					return nil, e
				}
				p["quantize"] = v
			}
			return p, nil
		}),
		"song": s.mutation("/api/song", func(f map[string]string) (any, error) {
			p := edit(f)
			p["action"] = f["action"]
			p["scene"] = f["scene"]
			for _, key := range []string{"index", "target", "bars"} {
				if f[key] != "" {
					v, e := integer(f, key)
					if e != nil {
						return nil, e
					}
					p[key] = v
				}
			}
			return p, nil
		}),
		"arrange": s.mutation("/api/arrange", func(f map[string]string) (any, error) {
			if f["action"] == "set-tempo" || f["action"] == "remove-tempo" {
				at := ""
				if f["action"] == "set-tempo" {
					bar, err := integer(f, "bar")
					if err != nil || bar < 1 || bar > 1<<20+1 {
						return nil, fmt.Errorf("choose a bar from 1 to 1048577")
					}
					at = fmt.Sprintf("@%d.1.1", bar)
				}
				return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "tempo": map[string]string{"oldat": f["oldat"], "at": at, "value": f["bpm"]}}, nil
			}
			return map[string]any{
				"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "name": f["name"], "newName": f["newName"],
				"placement": map[string]string{"at": f["at"], "length": f["length"], "track": f["track"], "content": f["content"]},
			}, nil
		}),
		"mixer": s.mutation("/api/mixer", func(f map[string]string) (any, error) {
			p := edit(f)
			if f["action"] == "add-bus" {
				name := strings.TrimSpace(f["name"])
				if name == "" {
					return nil, fmt.Errorf("enter a bus name")
				}
				p["action"], p["name"], p["source_revision"] = "add-bus", name, f["source_revision"]
				p["out"] = f["out"]
				if level := strings.TrimSpace(f["level"]); level != "" {
					p["level"] = level
				}
				p["confirmUpgrade"] = f["confirmUpgrade"] == "on"
				return p, nil
			}
			if f["action"] == "remove-bus" {
				p["action"], p["bus"], p["source_revision"] = "remove-bus", f["bus"], f["source_revision"]
				return p, nil
			}
			if f["action"] == "add-chorus" {
				if f["name"] == "" {
					return nil, fmt.Errorf("choose a chorus name")
				}
				p["source_revision"], p["path"], p["value"] = f["source_revision"], "fx."+f["name"], "chorus"
				p["confirmUpgrade"] = f["confirmUpgrade"] == "on"
				return p, nil
			}
			if f["action"] == "amp-chain" {
				if f["track"] == "" {
					return nil, fmt.Errorf("choose a recording track")
				}
				p["action"], p["track"] = "amp-chain", f["track"]
				p["source_revision"] = f["source_revision"]
				for _, setting := range []struct {
					key      string
					min, max float64
				}{{"ampDrive", 0, 1}, {"ampTone", 0, 1}, {"ampOutput", -24, 12}} {
					value, err := finiteNumber(f, setting.key)
					if err != nil || value < setting.min || value > setting.max {
						return nil, fmt.Errorf("invalid guitar amp setting %s", setting.key)
					}
					p[setting.key] = value
				}
				cab, err := integer(f, "ampCabinet")
				if err != nil || cab < 0 || cab > 2 {
					return nil, fmt.Errorf("choose a guitar cabinet")
				}
				p["ampCabinet"] = cab
				return p, nil
			}
			if f["action"] == "vocal-chain" {
				p["action"], p["track"], p["confirmUpgrade"] = "vocal-chain", f["track"], f["confirmUpgrade"] == "on"
				return p, nil
			}
			if f["action"] == "chain-edit" {
				parts := strings.Fields(f["chain"])
				index, err := integer(f, "index")
				if err != nil {
					return nil, err
				}
				switch f["operation"] {
				case "up":
					if index <= 0 || index >= len(parts) {
						return nil, fmt.Errorf("choose a stage after the first")
					}
					parts[index-1], parts[index] = parts[index], parts[index-1]
				case "down":
					if index < 0 || index >= len(parts)-1 {
						return nil, fmt.Errorf("choose a stage before the last")
					}
					parts[index+1], parts[index] = parts[index], parts[index+1]
				case "remove":
					if index < 0 || index >= len(parts) {
						return nil, fmt.Errorf("choose an effect stage")
					}
					parts = append(parts[:index], parts[index+1:]...)
				case "add":
					if f["effect"] == "" {
						return nil, fmt.Errorf("choose an effect")
					}
					parts = append(parts, f["effect"])
				default:
					return nil, fmt.Errorf("choose an effect chain operation")
				}
				value := strings.Join(parts, " -> ")
				if value == "" {
					value = "none"
				}
				p["path"], p["value"] = f["track"]+".insert", value
				return p, nil
			}
			p["confirmUpgrade"] = f["confirmUpgrade"] == "on"
			p["source_revision"] = f["source_revision"]
			p["path"] = f["path"]
			var value any
			switch f["valueType"] {
			case "number":
				v, e := finiteNumber(f, "value")
				if e != nil {
					return nil, fmt.Errorf("value must be a number")
				}
				value = v
			case "bool":
				v, e := strconv.ParseBool(f["value"])
				if e != nil {
					return nil, fmt.Errorf("choose true or false")
				}
				value = v
			default:
				value = f["value"]
			}
			p["value"] = value
			return p, nil
		}),
		"take": s.mutation("/api/takes", func(f map[string]string) (any, error) {
			p := edit(f)
			p["source_revision"] = f["source_revision"]
			p["action"] = f["action"]
			p["track"] = f["track"]
			p["scene"] = f["scene"]
			p["takeId"] = f["takeId"]
			if f["timeline"] == "on" {
				settings := map[string]any{"start": f["recordStart"], "end": f["recordEnd"]}
				if f["recordSection"] != "" {
					settings = map[string]any{"section": f["recordSection"]}
				}
				if f["elasticPresent"] == "on" {
					settings["elastic"] = f["elastic"] == "on"
				}
				if f["passes"] != "" {
					n, err := integer(f, "passes")
					if err != nil || n < 1 || n > 8 {
						return nil, fmt.Errorf("choose 1 to 8 recording passes")
					}
					settings["passes"] = n
				}
				for _, name := range []string{"offsetMS", "fadeMS", "crossfadeMS"} {
					if f[name] != "" {
						n, err := finiteNumber(f, name)
						lo, hi := 0., 100.
						if name == "offsetMS" {
							lo, hi = -500, 500
						}
						if err != nil || n < lo || n > hi {
							return nil, fmt.Errorf("%s must be %g to %g ms", name, lo, hi)
						}
						settings[name] = n
					}
				}
				if f["gainDB"] != "" {
					gain, err := finiteNumber(f, "gainDB")
					if err != nil || !control.ValidVocalGain(gain) {
						return nil, fmt.Errorf("phrase gain must be −24 to +18 dB")
					}
					settings["gainDB"] = gain
				}
				if mode := f["auditionMode"]; mode != "" {
					if mode != "solo" && mode != "context" {
						return nil, fmt.Errorf("choose Song or Vocal only for auditioning")
					}
					settings["auditionMode"] = mode
				}
				p["recording"] = settings
			}
			return p, nil
		}),
		"undo": s.fileHistory("undo"),
		"redo": s.fileHistory("redo"),
		"revert": func(ctx *action.Context) error {
			if err := actionValues(ctx); err != nil {
				return err
			}
			pending, err := s.hasRetainedNoteWork(ctx)
			if err != nil {
				pending = true
			}
			id, err := strconv.ParseUint(ctx.FormData["id"], 10, 64)
			if err != nil || id == 0 {
				return action.Validation("Choose a history entry.", nil, nil)
			}
			return s.mutation(fmt.Sprintf("/api/history/%d/revert", id), func(f map[string]string) (any, error) {
				return map[string]any{"revision": f["revision"], "protect_track_identities": pending || f["protect_track_identities"] == "true"}, nil
			})(ctx)
		},
		"audio-calibrate": s.audioCalibrate,
		"audio": s.mutation("/api/audio/config", func(f map[string]string) (any, error) {
			period := 256
			if f["periodFrames"] != "" {
				var err error
				period, err = integer(f, "periodFrames")
				if err != nil {
					return nil, fmt.Errorf("choose an audio buffer in frames")
				}
			}
			switch period {
			case 64, 128, 256, 512, 1024:
			default:
				return nil, fmt.Errorf("choose a 64, 128, 256, 512, or 1024-frame audio buffer")
			}
			gain, e := finiteNumber(f, "monitorGain")
			if e != nil {
				return nil, fmt.Errorf("monitor gain must be a number")
			}
			amp := audioOptions{AmpDrive: .35, AmpTone: .5}
			for _, setting := range []struct {
				key      string
				dst      *float64
				min, max float64
			}{
				{"ampDrive", &amp.AmpDrive, 0, 1}, {"ampTone", &amp.AmpTone, 0, 1}, {"ampOutput", &amp.AmpOutput, -24, 12},
			} {
				if f[setting.key] == "" {
					continue
				}
				value, err := finiteNumber(f, setting.key)
				if err != nil || value < setting.min || value > setting.max {
					return nil, fmt.Errorf("invalid guitar amp setting %s", setting.key)
				}
				*setting.dst = value
			}
			if f["ampCabinet"] != "" {
				cab, err := integer(f, "ampCabinet")
				if err != nil || cab < 0 || cab > 2 {
					return nil, fmt.Errorf("choose a guitar cabinet")
				}
				amp.AmpCabinet = cab
			}
			offset := 0.
			if f["recordingOffsetMS"] != "" {
				var err error
				offset, err = finiteNumber(f, "recordingOffsetMS")
				if err != nil || offset < -500 || offset > 500 {
					return nil, fmt.Errorf("recording timing correction must be −500 to +500 ms")
				}
			}
			amp.InputDevice, amp.OutputDevice, amp.InputEnabled = f["inputDevice"], f["outputDevice"], f["inputEnabled"] == "on"
			amp.MonitorMuted, amp.MonitorGain, amp.MonitorMode = f["monitorMuted"] == "on", gain, f["monitorMode"]
			amp.AmpEnabled, amp.RecordingOffsetMS, amp.PeriodFrames = f["ampEnabled"] == "on", offset, period
			amp.VocoderEnabled = f["vocoderEnabled"] == "on"
			if amp.VocoderEnabled || f["vcRoot"] != "" {
				amp.Vocoder, e = parseVocoderSettings(func(key string) string { return f[key] })
				if e != nil {
					return nil, e
				}
			}
			return amp, nil
		}),
		"export-stems": s.mutation("/api/export/stems", func(f map[string]string) (any, error) {
			if f["source_revision"] == "" {
				return nil, fmt.Errorf("Refresh Studio to load the saved song before rendering stems.")
			}
			rate, err := integer(f, "rate")
			if err != nil || rate != 44100 && rate != 48000 && rate != 96000 {
				return nil, fmt.Errorf("Choose a sample rate of 44100, 48000, or 96000 Hz.")
			}
			return map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "rate": rate}, nil
		}),
		"export-midi": s.mutation("/api/export/midi", func(f map[string]string) (any, error) {
			if f["source_revision"] == "" {
				return nil, fmt.Errorf("Refresh Studio to load the saved song before exporting notes.")
			}
			return map[string]string{"revision": f["revision"], "source_revision": f["source_revision"]}, nil
		}),
		"export": s.mutation("/api/export", func(f map[string]string) (any, error) {
			if f["source_revision"] == "" {
				return nil, fmt.Errorf("Refresh Studio to load the saved song before rendering.")
			}
			p := map[string]any{"revision": f["revision"], "source_revision": f["source_revision"]}
			for _, key := range []string{"target_lufs", "true_peak_max", "tolerance"} {
				v, e := finiteNumber(f, key)
				if e != nil {
					return nil, fmt.Errorf("%s must be a number", key)
				}
				p[key] = v
			}
			for _, key := range []string{"rate", "bits"} {
				v, e := integer(f, key)
				if e != nil {
					return nil, e
				}
				p[key] = v
			}
			return p, nil
		}),
		"create-starter": s.mutation("/api/create/starter", func(f map[string]string) (any, error) {
			if strings.TrimSpace(f["id"]) == "" {
				return nil, fmt.Errorf("choose a starter vibe")
			}
			return map[string]any{"revision": f["revision"], "id": f["id"]}, nil
		}),
		"create-shape": s.mutation("/api/create/shape", func(f map[string]string) (any, error) {
			if strings.TrimSpace(f["track"]) == "" || strings.TrimSpace(f["direction"]) == "" {
				return nil, fmt.Errorf("choose a track and shaping direction")
			}
			return map[string]any{
				"revision":  f["revision"],
				"track":     f["track"],
				"direction": f["direction"],
				"strength":  f["strength"],
			}, nil
		}),
		"create-progression": s.mutation("/api/create/progression", func(f map[string]string) (any, error) {
			if f["source_revision"] == "" {
				return nil, fmt.Errorf("refresh Studio before changing chord patterns")
			}
			return map[string]any{
				"revision":        f["revision"],
				"source_revision": f["source_revision"],
				"pattern":         f["pattern"],
				"key":             f["key"],
				"preset":          f["preset"],
			}, nil
		}),
		"create-polish": s.mutation("/api/create/polish", func(f map[string]string) (any, error) {
			return map[string]any{"revision": f["revision"]}, nil
		}),
		"create-prompt": s.mutation("/api/create/prompt", func(f map[string]string) (any, error) {
			prompt := strings.TrimSpace(f["prompt"])
			if prompt == "" {
				return nil, fmt.Errorf("enter a request for the Co-Producer")
			}
			return map[string]any{
				"revision":        f["revision"],
				"source_revision": f["source_revision"],
				"prompt":          prompt,
				"track":           f["track"],
				"pattern":         f["pattern"],
			}, nil
		}),
	}
}

func (s *studioApp) renameEntityAction(kind, notice string) action.Handler {
	return func(ctx *action.Context) error {
		if err := actionValues(ctx); err != nil {
			return err
		}
		f := ctx.FormData
		if f["revision"] == "" || f["source_revision"] == "" {
			return action.Error(http.StatusConflict, "Refresh Studio before renaming.")
		}
		target := strings.TrimSpace(f[kind])
		name := strings.TrimSpace(f["name"])
		if target == "" || name == "" {
			return action.Validation("Enter a new name.", nil, f)
		}
		if kind == "pattern" {
			if err := s.guardRetainedNoteWork(ctx); err != nil {
				return err
			}
		}
		env := edit.Envelope{
			Version:        edit.EnvelopeVersion,
			Revision:       f["revision"],
			SourceRevision: f["source_revision"],
			Generation:     f["generation"],
			Intents:        []edit.Intent{&edit.RenameEntity{Entity: edit.EntityID(kind + ":" + target), Name: name}},
		}
		var result any
		req := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
		if err := s.backend.call(req, http.MethodPost, "/api/intents", env, &result); err != nil {
			var unknown *writeUnknownError
			if errors.As(err, &unknown) {
				res := action.Error(http.StatusBadGateway, unknown.Error())
				res.Result.Values = f
				return res
			}
			var failure *backendError
			if errors.As(err, &failure) {
				refusal := action.Error(failure.Status, failure.Message)
				refusal.Result.Values = f
				return refusal
			}
			unknownErr := action.Error(http.StatusServiceUnavailable, "Could not confirm whether "+kind+" was renamed. Refresh saved state before retrying.")
			unknownErr.Result.Values = f
			return unknownErr
		}
		ctx.FormData = nil
		ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=session"), notice)
		return nil
	}
}

func (s *studioApp) groupTracksAction(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Error(http.StatusConflict, "Refresh Studio before grouping tracks.")
	}
	var tracks []string
	if raw := strings.TrimSpace(f["tracks"]); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if id := strings.TrimSpace(part); id != "" {
				tracks = append(tracks, id)
			}
		}
	} else if t := strings.TrimSpace(f["track"]); t != "" {
		tracks = append(tracks, t)
	}
	return s.groupTracksIntoBus(ctx, f, tracks, nil)
}

func (s *studioApp) groupTracksIntoBus(ctx *action.Context, f map[string]string, tracks []string, v *workspace) error {
	if len(tracks) == 0 {
		return action.Validation("Select at least one track or clip to group.", nil, f)
	}
	if v == nil {
		var loaded workspace
		if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &loaded); err != nil || loaded.Project == nil {
			return action.Error(http.StatusServiceUnavailable, "Could not read workspace tracks before grouping.")
		}
		v = &loaded
	}
	used := map[string]bool{"music": true, "sfx": true, "master": true}
	for _, b := range v.Project.Buses {
		used[b.ID] = true
	}
	for _, t := range v.Project.Tracks {
		used[t.ID] = true
	}
	for _, e := range v.Project.Effects {
		used[e.ID] = true
	}
	base := "grp"
	if len(tracks) == 1 {
		base = tracks[0]
		if len(base) > 58 {
			base = base[:58]
		}
		base += "-grp"
	}
	busName := base
	if used[busName] {
		busName = ""
	}
	for n := 1; busName == ""; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if len(tracks) > 1 {
			candidate = fmt.Sprintf("grp-%d", n)
		}
		if len(candidate) <= 64 && !used[candidate] {
			busName = candidate
		}
	}
	intents := make([]edit.Intent, 0, 1+len(tracks))
	intents = append(intents, &edit.AddBus{Name: busName, Out: "music"})
	quoted := json.RawMessage(strconv.Quote(busName))
	for _, t := range tracks {
		intents = append(intents, &edit.SetParam{Entity: edit.EntityID("param:" + t + ".out"), Value: quoted})
	}
	req := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], SourceRevision: f["source_revision"], Generation: f["generation"], Intents: intents}
	var result any
	if err := s.backend.call(req, http.MethodPost, "/api/intents", env, &result); err != nil {
		var unknown *writeUnknownError
		if errors.As(err, &unknown) {
			res := action.Error(http.StatusBadGateway, unknown.Error())
			res.Result.Values = f
			return res
		}
		var failure *backendError
		if errors.As(err, &failure) {
			refusal := action.Error(failure.Status, failure.Message)
			refusal.Result.Values = f
			return refusal
		}
		return action.Error(http.StatusServiceUnavailable, "Could not confirm whether tracks were grouped. Refresh saved state before retrying.")
	}
	target := url.URL{Path: "/", RawQuery: "panel=session"}
	if from, ok := shellOrigin(ctx.Request); ok {
		target.Path, target.RawQuery = from.Path, from.RawQuery
	}
	query := target.Query()
	query.Del(placementSelectionQuery)
	target.RawQuery = query.Encode()
	ctx.FormData = nil
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, target.RequestURI()), fmt.Sprintf("Grouped into bus %s.", busName))
	return nil
}

func (s *studioApp) modRackAction(ctx *action.Context) error {
	f := ctx.FormData
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Error(http.StatusConflict, "Refresh Studio before adding a modulation route.")
	}
	target := strings.TrimSpace(f["target"])
	mode := strings.TrimSpace(f["mode"])
	depth := strings.TrimSpace(f["depth"])
	if target == "" || mode == "" || depth == "" {
		return action.Validation("Choose a target, mode, and depth for the modulation route.", nil, f)
	}
	var v workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil || v.Project == nil {
		return action.Error(http.StatusServiceUnavailable, "Could not inspect project modulators before adding route.")
	}
	usedMod := map[string]bool{}
	for _, mod := range v.Project.Modulators {
		usedMod[mod.ID] = true
	}
	nextModName := func(prefix string) string {
		for n := 1; ; n++ {
			candidate := fmt.Sprintf("%s%d", prefix, n)
			if !usedMod[candidate] {
				return candidate
			}
		}
	}
	var intents []edit.Intent
	sourceName := strings.TrimSpace(f["source"])
	switch f["action"] {
	case "mod-rack-lfo":
		if sourceName == "" || sourceName == "new" {
			sourceName = nextModName("lfo")
			rate := strings.TrimSpace(f["rate"])
			if rate == "" {
				rate = "1/4"
			}
			wave := strings.TrimSpace(f["wave"])
			if wave == "" {
				wave = "sine"
			}
			intents = append(intents, &edit.AddModulator{SourceKind: "lfo", Name: sourceName, Rate: rate, Wave: wave})
		}
	case "mod-rack-env":
		follow := strings.TrimSpace(f["follow"])
		if follow == "" {
			return action.Validation("Choose a track for the Envelope Follower.", nil, f)
		}
		sourceName = ""
		for _, mod := range v.Project.Modulators {
			if mod.Kind == "envelope" && mod.Source == follow {
				sourceName = mod.ID
				break
			}
		}
		if sourceName == "" {
			sourceName = nextModName("env")
			intents = append(intents, &edit.AddModulator{SourceKind: "envelope", Name: sourceName, Source: follow})
		}
	}
	intents = append(intents, &edit.ModulationRoute{Operation: "add", Source: sourceName, Target: target, Mode: mode, Depth: depth})
	req := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], SourceRevision: f["source_revision"], Generation: f["generation"], Intents: intents}
	var result any
	if err := s.backend.call(req, http.MethodPost, "/api/intents", env, &result); err != nil {
		var unknown *writeUnknownError
		if errors.As(err, &unknown) {
			res := action.Error(http.StatusBadGateway, unknown.Error())
			res.Result.Values = f
			return res
		}
		var failure *backendError
		if errors.As(err, &failure) {
			refusal := action.Error(failure.Status, failure.Message)
			refusal.Result.Values = f
			return refusal
		}
		return action.Error(http.StatusServiceUnavailable, "Could not confirm whether the modulation route was added. Refresh saved state before retrying.")
	}
	ctx.FormData = nil
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=session"), fmt.Sprintf("Modulation %s -> %s added.", sourceName, target))
	return nil
}
