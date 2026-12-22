package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/schedule"
	webhost "m31labs.dev/cicada/host/web"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/analysis"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/project"
)

type studioParamsResponse struct {
	Revision  string                 `json:"revision"`
	Registry  json.RawMessage        `json:"registry"`
	Addresses []project.ParamAddress `json:"addresses"`
}

var studioAudioSessionID atomic.Uint64

func (s *studio) params(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	var info os.FileInfo
	source, err := os.ReadFile(s.path)
	if err == nil {
		info, _ = os.Stat(s.path)
		if compiled, compileErr := compileStudioSource(s.path, source); compileErr == nil {
			s.lastGoodSource, s.lastGoodProject = source, compiled
			if compiled != nil {
				s.liveParamCache.Store(buildStudioLiveParamSnapshot(s.path, info, source, compiled))
			}
		}
	}
	goodSource, compiled := append([]byte(nil), s.lastGoodSource...), s.lastGoodProject
	s.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	addresses := []project.ParamAddress{}
	if compiled != nil {
		addresses = project.ParamAddresses(compiled)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(studioParamsResponse{
		Revision: studioRevision(goodSource), Registry: json.RawMessage(project.ParamsJSON()), Addresses: addresses,
	})
}

type studioLiveParamEntry struct {
	id         kernel.ParamID
	track      uint8
	trackName  string
	descriptor paramdefs.Descriptor
	live       bool
}

type studioLiveParamSnapshot struct {
	path    string
	info    os.FileInfo
	source  []byte
	project *project.Project
	params  map[string]studioLiveParamEntry
}

func buildStudioLiveParamSnapshot(path string, info os.FileInfo, source []byte, p *project.Project) *studioLiveParamSnapshot {
	if p == nil {
		return nil
	}
	addresses := project.ParamAddresses(p)
	params := make(map[string]studioLiveParamEntry, len(addresses))
	for _, addr := range addresses {
		resolved, err := project.ResolveParameterPath(p, addr.Address)
		if err != nil {
			continue
		}
		entry := studioLiveParamEntry{
			id:         resolved.ID,
			descriptor: resolved.Descriptor,
			live:       resolved.Descriptor.Live,
		}
		switch resolved.Descriptor.Scope {
		case "global", "master":
			entry.track = 0xff
		case "bus":
			entry.track = resolved.Track
		default:
			entry.trackName = addr.Track
		}
		params[addr.Address] = entry
	}
	return &studioLiveParamSnapshot{
		path:    path,
		info:    info,
		source:  bytes.Clone(source),
		project: p,
		params:  params,
	}
}

func (s *studio) liveParamSnapshot() (*studioLiveParamSnapshot, error) {
	snap := s.liveParamCache.Load()
	if s.path == "" {
		if snap != nil {
			return snap, nil
		}
		s.mu.Lock()
		p := s.lastGoodProject
		src := s.lastGoodSource
		s.mu.Unlock()
		if p != nil {
			built := buildStudioLiveParamSnapshot("", nil, src, p)
			s.liveParamCache.Store(built)
			return built, nil
		}
		return nil, nil
	}
	if snap != nil && snap.path == s.path && snap.info != nil {
		if info, err := os.Stat(s.path); err == nil &&
			os.SameFile(snap.info, info) &&
			snap.info.Size() == info.Size() &&
			snap.info.ModTime().Equal(info.ModTime()) &&
			time.Since(info.ModTime()) > 25*time.Millisecond {
			return snap, nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap = s.liveParamCache.Load()
	info, _ := os.Stat(s.path)
	source, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	if snap != nil && snap.path == s.path && snap.project == s.lastGoodProject && bytes.Equal(source, snap.source) {
		if info != nil {
			updated := *snap
			updated.info = info
			s.liveParamCache.Store(&updated)
			return &updated, nil
		}
		return snap, nil
	}
	if !bytes.Equal(source, s.lastGoodSource) || s.lastGoodProject == nil {
		if compiled, compileErr := compileStudioSource(s.path, source); compileErr == nil {
			s.lastGoodSource, s.lastGoodProject = source, compiled
		}
	}
	if s.lastGoodProject == nil {
		return nil, nil
	}
	if snap != nil && snap.path == s.path && snap.project == s.lastGoodProject {
		return snap, nil
	}
	built := buildStudioLiveParamSnapshot(s.path, info, s.lastGoodSource, s.lastGoodProject)
	s.liveParamCache.Store(built)
	return built, nil
}

func (s *studio) liveProject() (*project.Project, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, _ := os.Stat(s.path)
	source, err := os.ReadFile(s.path)
	if err != nil {
		return nil, nil, err
	}
	if compiled, compileErr := compileStudioSource(s.path, source); compileErr == nil {
		s.lastGoodSource, s.lastGoodProject = source, compiled
		if compiled != nil {
			s.liveParamCache.Store(buildStudioLiveParamSnapshot(s.path, info, source, compiled))
		}
	}
	return s.lastGoodProject, append([]byte(nil), s.lastGoodSource...), nil
}

type audioClientMessage struct {
	Type         string          `json:"type"`
	Address      string          `json:"address"`
	Track        string          `json:"track"`
	Value        json.RawMessage `json:"value"`
	Note         *int            `json:"note,omitempty"`
	Velocity     *int            `json:"velocity,omitempty"`
	On           *bool           `json:"on,omitempty"`
	NoteID       any             `json:"noteId,omitempty"`
	GroupID      string          `json:"groupId,omitempty"`
	Channel      *int            `json:"channel,omitempty"`
	PitchCents   *float32        `json:"pitchCents,omitempty"`
	Pressure     *float32        `json:"pressure,omitempty"`
	Timbre       *float32        `json:"timbre,omitempty"`
	Articulation string          `json:"articulation,omitempty"`
	Depth        *float32        `json:"depth,omitempty"`
	Rate         *float32        `json:"rate,omitempty"`
	owner        string
	batchTS      int64
}

type audioErrorMessage struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Address string `json:"address"`
}

func (s *studio) audioSocket(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		http.Error(w, "cross-origin audio control is not allowed", http.StatusForbidden)
		return
	}
	connection, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer connection.CloseNow()
	session := strconv.FormatUint(studioAudioSessionID.Add(1), 10) + ":"
	held := make(map[string]audioClientMessage)
	defer func() {
		for _, message := range held {
			off := false
			zero := 0
			message.On, message.Velocity = &off, &zero
			_ = s.applyAudioMessage(message)
		}
	}()
	connection.SetReadLimit(16 * 1024)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	outgoing := make(chan any, 8)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		ticker := time.NewTicker(time.Second / 60)
		defer ticker.Stop()
		var sent uint64
		var sentLoudness uint64
		hasSentLoudness := false
		for {
			select {
			case <-ctx.Done():
				return
			case value := <-outgoing:
				writeCtx, done := context.WithTimeout(ctx, time.Second)
				writeErr := connection.Write(writeCtx, websocket.MessageText, mustJSON(value))
				done()
				if writeErr != nil {
					cancel()
					return
				}
			case <-ticker.C:
				latest := s.transport.latestMeter.Load()
				if latest == nil || latest.sequence == sent {
					continue
				}
				writeCtx, done := context.WithTimeout(ctx, time.Second)
				includeLoudness := latest.loudness.Sequence > 0 && (!hasSentLoudness || latest.loudness.Sequence != sentLoudness)
				var message map[string]any
				if includeLoudness {
					message = studioMeters(latest.frame, latest.loudness)
					sentLoudness, hasSentLoudness = latest.loudness.Sequence, true
				} else {
					message = studioMeters(latest.frame)
				}
				writeErr := connection.Write(writeCtx, websocket.MessageText, mustJSON(message))
				done()
				if writeErr != nil {
					cancel()
					return
				}
				sent = latest.sequence
			}
		}
	}()
	for {
		_, data, readErr := connection.Read(ctx)
		if readErr != nil {
			cancel()
			<-writerDone
			return
		}
		var message audioClientMessage
		if decodeErr := json.Unmarshal(data, &message); decodeErr != nil {
			s.queueAudioError(ctx, outgoing, audioErrorMessage{Type: "error", Code: "CICADA-PARAM", Message: "invalid audio message", Address: ""})
			continue
		}
		if message.Type == "note" && message.Note != nil && message.On != nil {
			id, _, identityErr := audioNoteKey(message)
			if identityErr != nil {
				s.queueAudioError(ctx, outgoing, audioErrorResponse(message, identityErr))
				continue
			}
			message.owner = session + id
			if original, ok := held[message.owner]; ok {
				if *message.On {
					continue
				} // Idempotent repeated press.
				message.Track, message.Note = original.Track, original.Note
			} else if !*message.On {
				continue
			} // Unknown releases have no owner.
			if *message.On && len(held) >= 128 {
				s.queueAudioError(ctx, outgoing, audioErrorResponse(message, fmt.Errorf("held note capacity exceeded")))
				continue
			}
		}
		if message.Type == "note-expression" {
			key, id, err := audioNoteKey(message)
			if err != nil || id == 0 {
				s.queueAudioError(ctx, outgoing, audioErrorResponse(message, fmt.Errorf("invalid expression identity")))
				continue
			}
			original, ok := held[session+key]
			if !ok {
				continue
			}
			message.owner = original.owner
		}
		if err := s.applyAudioMessage(message); err != nil {
			s.queueAudioError(ctx, outgoing, audioErrorResponse(message, err))
		} else if message.Type == "note" && message.On != nil {
			if *message.On {
				held[message.owner] = message
			} else {
				delete(held, message.owner)
			}
		}
	}
}

// Keep numeric expressive IDs, legacy owner strings and pitch routes disjoint.
func audioNoteKey(message audioClientMessage) (string, uint16, error) {
	identity, id, err := audioNoteIdentity(message.NoteID)
	if err != nil {
		return "", 0, err
	}
	if id != 0 {
		return message.Track + ":id:" + strconv.Itoa(int(id)), id, nil
	}
	if identity != "" {
		return message.Track + ":owner:" + identity, 0, nil
	}
	if message.Note == nil {
		return "", 0, fmt.Errorf("note route requires a pitch or identity")
	}
	return message.Track + ":" + strconv.Itoa(*message.Note), 0, nil
}

func audioErrorResponse(message audioClientMessage, err error) audioErrorMessage {
	address := message.Address
	if address == "" && (message.Type == "mute" || message.Type == "solo") {
		address = message.Track + "." + message.Type
	}
	if address == "" && (message.Type == "note" || message.Type == "note-expression" || message.Type == "note-vibrato") {
		address = message.Track
	}
	code := "CICADA-PARAM"
	if message.Type == "note" || message.Type == "note-expression" || message.Type == "note-vibrato" {
		code = "CICADA-NOTE"
	}
	return audioErrorMessage{Type: "error", Code: code, Message: err.Error(), Address: address}
}

func (s *studio) queueAudioError(ctx context.Context, outgoing chan<- any, message audioErrorMessage) {
	select {
	case outgoing <- message:
	case <-ctx.Done():
	default:
	}
}

// audioNoteIdentity accepts legacy owner strings and numeric expressive identities.
func audioNoteIdentity(value any) (string, uint16, error) {
	if value == nil {
		return "", 0, nil
	}
	if owner, ok := value.(string); ok {
		if len(owner) > 512 {
			return "", 0, fmt.Errorf("note ID exceeds limit")
		}
		return owner, 0, nil
	}
	var number float64
	switch id := value.(type) {
	case float64:
		number = id
	case int:
		number = float64(id)
	case *int:
		if id == nil {
			return "", 0, nil
		}
		number = float64(*id)
	case uint16:
		number = float64(id)
	default:
		return "", 0, fmt.Errorf("invalid note identity")
	}
	if number < 1 || number > 65534 || number != float64(uint16(number)) {
		return "", 0, fmt.Errorf("note identity must be from 1 to 65534")
	}
	return fmt.Sprintf("mpe:%d", uint16(number)), uint16(number), nil
}

func validateAudioNote(message audioClientMessage) error {
	if message.Note == nil || message.Velocity == nil || message.On == nil {
		return fmt.Errorf("note message needs note, velocity, and on fields")
	}
	if *message.Note < 0 || *message.Note > 127 {
		return fmt.Errorf("note must be in MIDI range 0–127")
	}
	if *message.Velocity < 0 || *message.Velocity > 127 {
		return fmt.Errorf("velocity must be in MIDI range 0–127")
	}
	return nil
}

func (s *studio) applyAudioMessage(message audioClientMessage) error {
	if message.Type == "macro" {
		var value float64
		if message.Address == "" || len(message.Address) > 64 || json.Unmarshal(message.Value, &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
			return fmt.Errorf("macro needs a name and value from 0 to 1")
		}
		s.transport.mu.Lock()
		stream := s.transport.stream
		s.transport.mu.Unlock()
		if stream == nil {
			return fmt.Errorf("audio transport is not running")
		}
		return stream.SetMacro(message.Address, float32(value))
	}
	if message.Type == "note-group" || message.Type == "group-expression" {
		if message.owner == "" || message.GroupID == "" {
			return fmt.Errorf("shared controls require an owned live input")
		}
		s.transport.mu.Lock()
		stream := s.transport.stream
		s.transport.mu.Unlock()
		if stream == nil {
			return fmt.Errorf("audio transport is not running")
		}
		if message.Type == "note-group" {
			_, id, err := audioNoteIdentity(message.NoteID)
			if err != nil {
				return err
			}
			return stream.At(message.batchTS).BindNoteGroupOwner(message.Track, id, message.owner, message.GroupID)
		}
		if message.PitchCents == nil || message.Pressure == nil || message.Timbre == nil {
			return fmt.Errorf("shared expression needs pitchCents, pressure, and timbre")
		}
		return stream.At(message.batchTS).GroupExpressionOwner(message.Track, message.GroupID, *message.PitchCents, *message.Pressure, *message.Timbre)
	}
	if message.Type == "loudness-reset" {
		s.transport.resetLoudness()
		return nil
	}
	if message.Type == "note" || message.Type == "note-expression" || message.Type == "note-vibrato" {
		owner, noteID, err := audioNoteIdentity(message.NoteID)
		if err != nil {
			return err
		}
		if message.owner != "" {
			owner = message.owner
		}
		if message.Channel != nil && (*message.Channel < 0 || *message.Channel > 15) {
			return fmt.Errorf("MIDI channel must be from 0 to 15")
		}
		if message.Type == "note-vibrato" {
			if message.Depth == nil || message.Rate == nil || noteID == 0 && (message.Note == nil || *message.Note < 0 || *message.Note > 127) {
				return fmt.Errorf("vibrato needs a note identity or pitch, depth, and rate")
			}
			s.transport.mu.Lock()
			stream := s.transport.stream
			s.transport.mu.Unlock()
			if stream == nil {
				return fmt.Errorf("audio transport is not running")
			}
			note := -1
			if message.Note != nil {
				note = *message.Note
			}
			return stream.At(message.batchTS).NoteVibratoOwner(message.Track, note, noteID, owner, *message.Depth, *message.Rate)
		}
		if message.Type == "note-expression" {
			if noteID == 0 || message.PitchCents == nil || message.Pressure == nil || message.Timbre == nil {
				return fmt.Errorf("expression needs noteId, pitchCents, pressure, and timbre fields")
			}
			s.transport.mu.Lock()
			stream := s.transport.stream
			s.transport.mu.Unlock()
			if stream == nil {
				return fmt.Errorf("audio transport is not running")
			}
			if message.owner != "" {
				return stream.At(message.batchTS).NoteExpressionOwner(message.Track, noteID, message.owner, *message.PitchCents, *message.Pressure, *message.Timbre)
			}
			return stream.At(message.batchTS).NoteExpression(message.Track, noteID, *message.PitchCents, *message.Pressure, *message.Timbre)
		}
		if err := validateAudioNote(message); err != nil {
			return err
		}
		articulation, ok := expression.ParsePerformanceArticulation(message.Articulation)
		if !ok {
			return fmt.Errorf(expression.PerformanceChoices)
		}
		s.transport.mu.Lock()
		stream := s.transport.stream
		s.transport.mu.Unlock()
		if stream == nil {
			return fmt.Errorf("audio transport is not running")
		}
		if owner != "" {
			return stream.At(message.batchTS).NoteOwnerArticulated(message.Track, *message.Note, *message.Velocity, *message.On, owner, noteID, articulation)
		}
		if articulation != expression.Sustain {
			owner := fmt.Sprintf("legacy:%s:%d", message.Track, *message.Note)
			return stream.At(message.batchTS).NoteOwnerArticulated(message.Track, *message.Note, *message.Velocity, *message.On, owner, 0, articulation)
		}
		return stream.At(message.batchTS).NoteWithID(message.Track, *message.Note, *message.Velocity, *message.On, noteID)
	}
	if message.Type == "mute" || message.Type == "solo" {
		return s.applyProjectControlPreview(nil, message, nil)
	}
	if message.Type == "param" {
		snap, err := s.liveParamSnapshot()
		if err != nil {
			return err
		}
		var p *project.Project
		if snap != nil {
			p = snap.project
		}
		return s.applyProjectControlPreview(p, message, nil)
	}
	p, _, err := s.liveProject()
	if err != nil {
		return err
	}
	return s.applyProjectControl(p, message)
}

// applyProjectControl also serves automation capture against its pinned project.
// Callers may hold s.mu; native parameter delivery does not compile or do IO.
func (s *studio) applyProjectControl(p *project.Project, message audioClientMessage) error {
	return s.applyProjectControlPreview(p, message, nil)
}

func (s *studio) applyProjectControlPreview(p *project.Project, message audioClientMessage, preview *studioAutomationPreview) error {
	var id kernel.ParamID
	var track uint8
	trackName := ""
	var value float32
	var slotDescriptor paramdefs.Descriptor // the resolved row of an insert slot, else empty
	switch message.Type {
	case "param":
		if message.Address == "" || p == nil {
			return fmt.Errorf("unknown parameter address")
		}
		var entry studioLiveParamEntry
		var haveEntry bool
		if snap := s.liveParamCache.Load(); snap != nil && snap.project == p {
			entry, haveEntry = snap.params[message.Address]
		}
		if haveEntry {
			if !entry.live {
				return fmt.Errorf("parameter is not live")
			}
			id = entry.id
			track = entry.track
			trackName = entry.trackName
			slotDescriptor = entry.descriptor
		} else {
			address, lookupErr := project.ParamAddressByName(p, message.Address)
			if lookupErr != nil {
				return fmt.Errorf("unknown parameter address")
			}
			resolved, resolveErr := project.ResolveParameterPath(p, message.Address)
			if resolveErr != nil || !resolved.Descriptor.Live {
				return fmt.Errorf("parameter is not live")
			}
			descriptor := resolved.Descriptor
			id = resolved.ID
			slotDescriptor = descriptor
			if descriptor.Scope == "global" || descriptor.Scope == "master" {
				track = 0xff
			} else if descriptor.Scope == "bus" {
				track = resolved.Track
			} else {
				trackName = address.Track
			}
		}
		descriptor := slotDescriptor
		if string(message.Value) == "null" {
			if !descriptor.Off {
				return fmt.Errorf("parameter does not accept off")
			}
			value = float32(math.Inf(-1))
		} else {
			var number float64
			if len(message.Value) == 0 || json.Unmarshal(message.Value, &number) != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				return fmt.Errorf("parameter value must be a finite number")
			}
			value = float32(number)
			if paramdefs.IsInsertSlot(descriptor) && (number < descriptor.Min || number > descriptor.Max) {
				// The slot row's own range is a placeholder; the setting's real range
				// comes from the kind table, which the resolved descriptor carries.
				return fmt.Errorf("%s", paramdefs.InsertValueRefusal(message.Address, paramdefs.InsertControl{Unit: descriptor.Unit, Min: descriptor.Min, Max: descriptor.Max}, number))
			}
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) || value < kernel.Params[id].Min || value > kernel.Params[id].Max {
				return fmt.Errorf("parameter value is out of range")
			}
		}
		if kernel.Params[id].Curve == "toggle" && value != 0 && value != 1 {
			return fmt.Errorf("parameter value must be zero or one")
		}
	case "mute", "solo":
		if message.Track == "" {
			return fmt.Errorf("unknown track")
		}
		if message.On == nil {
			return fmt.Errorf("%s message needs an on field", message.Type)
		}
		trackName = message.Track
		id = kernel.ParamMixMute
		if message.Type == "solo" {
			id = kernel.ParamMixSolo
		}
	default:
		return fmt.Errorf("type must be param, mute, solo, or loudness-reset")
	}
	s.transport.mu.Lock()
	stream := s.transport.stream
	s.transport.mu.Unlock()
	if stream == nil {
		return fmt.Errorf("audio transport is not running")
	}
	ampTrackParam := message.Type == "param" && trackName != "" && (id == kernel.ParamAmpDrive || id == kernel.ParamAmpTone || id == kernel.ParamAmpOutput)
	if trackName != "" && !ampTrackParam {
		var ok bool
		track, ok = stream.TrackIndex(trackName)
		if !ok {
			return fmt.Errorf("track is not in the playing score")
		}
	}
	if message.Type == "mute" {
		return stream.SetMute(track, *message.On)
	}
	if message.Type == "solo" {
		return stream.SetSolo(track, *message.On)
	}
	var version uint64
	var err error
	if ampTrackParam {
		// Resolve the playing track and publish against the same identity. A
		// concurrent score activation may reorder or replace track indexes.
		version, err = stream.SetTrackPreview(trackName, id, value)
	} else if paramdefs.IsInsertSlot(slotDescriptor) {
		// The effect's name comes from the address the client wrote; the player
		// refuses the preview unless the playing score holds that effect at the
		// stage the row names.
		version, err = stream.SetInsertPreview(track, id, value, strings.TrimSuffix(message.Address, "."+slotDescriptor.Path))
	} else {
		version, err = stream.SetPreview(track, id, value)
	}
	if err == nil && preview != nil {
		preview.Player, preview.Version = stream, version
	}
	return err
}

func (s *studio) resetLiveLoudness(w http.ResponseWriter, r *http.Request) {
	s.transport.resetLoudness()
	studioJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte(`{"type":"error","code":"CICADA-PARAM","message":"encoding failed","address":""}`)
	}
	return encoded
}

func dbfs(value float32) float64 {
	if value <= 0 || math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
		return -120
	}
	db := 20 * math.Log10(float64(value))
	return math.Max(-120, math.Min(24, db))
}

func studioMeters(frame liveplay.MeterFrame, loudnessSnapshots ...liveplay.LoudnessSnapshot) map[string]any {
	tracks := make(map[string]any, frame.TrackCount)
	for index := 0; index < int(frame.TrackCount); index++ {
		tracks[frame.TrackIDs[index]] = dbPair(frame.Tracks[index])
	}
	returns := make(map[string]any, 2)
	if frame.HasReturnA {
		returns["a"] = dbPair(frame.ReturnA)
	}
	if frame.HasReturnB {
		returns["b"] = dbPair(frame.ReturnB)
	}
	buses := map[string]any{"music": dbPair(frame.Music)}
	if frame.HasSFX {
		buses["sfx"] = dbPair(frame.SFX)
	}
	master := map[string]any{
		"pre_peak": dbfs(frame.MasterPre.Peak), "peak": dbfs(frame.MasterPeak), "rms": dbfs(frame.MasterRMS),
		"comp_gr": math.Max(0, float64(frame.CompGR)), "limiter_gr": math.Max(0, float64(frame.LimiterGR)),
		"over": frame.PreLimiterOver(),
	}
	result := map[string]any{
		"type": "meters", "tick": frame.Tick, "tracks": tracks, "returns": returns, "buses": buses, "master": master,
	}
	if len(loudnessSnapshots) != 0 {
		loudness := loudnessSnapshots[0]
		result["loudness"] = map[string]any{
			"momentary":      nullableLoudness(loudness.MomentaryLUFS, loudness.HasMomentary),
			"short_term":     nullableLoudness(loudness.ShortTermLUFS, loudness.HasShortTerm),
			"integrated":     nullableLoudness(loudness.IntegratedLUFS, loudness.HasIntegrated),
			"range":          nullableLoudness(loudness.RangeLU, loudness.HasRange),
			"true_peak":      nullableLoudness(loudness.TruePeakDBTP, loudness.HasTruePeak),
			"sample_peak":    nullableLoudness(loudness.SamplePeakDBFS, loudness.HasSamplePeak),
			"dropped_blocks": loudness.DroppedBlocks,
		}
	}
	return result
}

// studioAnalysis builds the "analysis" object of /api/meters: the master phase
// correlation (null when a channel is silent) and the 64-band spectrum. It
// returns nil while no spectrum has been measured, so the key is left out.
func studioAnalysis(snapshot liveplay.AnalysisSnapshot) map[string]any {
	if !snapshot.HasSpectrum || snapshot.SampleRate <= 0 {
		return nil
	}
	_, high := analysis.BandHz(snapshot.SampleRate, analysis.Bands-1)
	bands := make([]float32, analysis.Bands)
	copy(bands, snapshot.Spectrum[:])
	return map[string]any{
		"correlation": nullableLoudness(snapshot.Correlation, snapshot.HasCorrelation),
		"spectrum":    map[string]any{"low_hz": analysis.LowHz, "high_hz": high, "bands_db": bands},
	}
}

func nullableLoudness(value float64, valid bool) any {
	if !valid || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return value
}

func dbPair(value liveplay.MeterValue) map[string]float64 {
	return map[string]float64{"peak": dbfs(value.Peak), "rms": dbfs(value.RMS)}
}

func (s *studio) audioScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(studioAudioScript)
}

func (s *studio) kernelImage(w http.ResponseWriter, r *http.Request) {
	rate, err := strconv.Atoi(r.URL.Query().Get("rate"))
	if err != nil || rate != 44_100 && rate != 48_000 && rate != 96_000 {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "rate must be 44100, 48000, or 96000"})
		return
	}
	s.mu.Lock()
	source, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	revision := studioRevision(source)
	p, err := compileStudioSource(s.path, source)
	s.mu.Unlock()
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if r.URL.Query().Get("capture") == "1" {
		p = captureBacking(p)
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		studioJSON(w, 422, map[string]any{"error": err.Error()})
		return
	}
	cfg, err := schedule.CompileResident(p, root, rate, 128)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cicada-Revision", revision)
	countInBars := 1
	if p.Live != nil && p.Live.CountInBars != nil {
		countInBars = *p.Live.CountInBars
	}
	w.Header().Set("X-Cicada-Count-In-Bars", strconv.Itoa(countInBars))
	w.Header().Set("ETag", `"`+revision+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

func (s *studio) kernelWASM(w http.ResponseWriter, r *http.Request) {
	locate := locateKernelWASM
	if r.URL.Query().Get("vocals") == "1" {
		locate = locateVocalsWASM
	}
	if r.URL.Query().Get("keys") == "1" {
		locate = locateKeysWASM
	}
	if r.URL.Query().Get("modular") == "1" {
		locate = locateModularWASM
	}
	if r.URL.Query().Get("keys-modular") == "1" {
		locate = locateKeysModularWASM
	}
	path, err := locate()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/wasm")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func locateKernelWASM() (string, error) {
	return locateAudioWASM("CICADA_KERNEL_WASM", "cicada-kernel.wasm", "build-kernel-wasm")
}

func locateVocalsWASM() (string, error) {
	return locateAudioWASM("CICADA_VOCALS_WASM", "cicada-vocals.wasm", "build-vocals-wasm")
}

func locateKeysWASM() (string, error) {
	return locateAudioWASM("CICADA_KEYS_WASM", "cicada-keys.wasm", "build-keys-wasm")
}

func locateModularWASM() (string, error) {
	return locateAudioWASM("CICADA_MODULAR_WASM", "cicada-modular.wasm", "build-modular-wasm")
}

func locateKeysModularWASM() (string, error) {
	return locateAudioWASM("CICADA_KEYS_MODULAR_WASM", "cicada-keys-modular.wasm", "build-keys-modular-wasm")
}

func locateAudioWASM(environment, filename, target string) (string, error) {
	if explicit := os.Getenv(environment); explicit != "" {
		if info, err := os.Stat(explicit); err == nil && info.Mode().IsRegular() {
			return explicit, nil
		}
		return "", fmt.Errorf("%s does not name a kernel module", environment)
	}
	executable, _ := os.Executable()
	working, _ := os.Getwd()
	if path := findAudioWASM(filename, executable, working); path != "" {
		return path, nil
	}
	return "", fmt.Errorf("kernel WASM is missing; run make %s first", target)
}

func findAudioWASM(filename, executable, working string) string {
	if executable != "" {
		candidate := filepath.Join(filepath.Dir(executable), filename)
		if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	if working != "" {
		for directory := working; ; directory = filepath.Dir(directory) {
			candidate := filepath.Join(directory, "build", filename)
			if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
				return candidate
			}
			parent := filepath.Dir(directory)
			if parent == directory {
				break
			}
		}
	}
	return ""
}

func (s *studio) processorAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(webhost.Processor())
}

func (s *studio) clientAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(webhost.Client())
}

// selectStudioAudio resolves --audio and CICADA_AUDIO for Studio, supporting
// zero-install "browser" playback alongside native tymbal, oto, and null.
func selectStudioAudio(args []string) ([]string, audiobackend.Name, bool, error) {
	rest, flagValue, flagSet, err := audiobackend.ParseFlag(args)
	if err != nil {
		return nil, "", false, err
	}
	selected := os.Getenv("CICADA_AUDIO")
	if flagSet {
		selected = flagValue
	}
	if selected == "browser" {
		return rest, audiobackend.Null, true, nil
	}
	rest, name, _, err := selectCommandAudio("studio", args)
	return rest, name, false, err
}

func (s *studio) browserKernelWASM(w http.ResponseWriter, r *http.Request) {
	locate := locateKernelWASM
	switch r.URL.Query().Get("flavor") {
	case "vocals":
		locate = locateVocalsWASM
	case "keys":
		locate = locateKeysWASM
	case "modular":
		locate = locateModularWASM
	case "keys-modular":
		locate = locateKeysModularWASM
	}
	if r.URL.Query().Get("vocals") == "1" {
		locate = locateVocalsWASM
	}
	if r.URL.Query().Get("keys") == "1" {
		locate = locateKeysWASM
	}
	if r.URL.Query().Get("modular") == "1" {
		locate = locateModularWASM
	}
	if r.URL.Query().Get("keys-modular") == "1" {
		locate = locateKeysModularWASM
	}
	path, err := locate()
	if err != nil {
		studioJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": err.Error(),
			"code":  "wasm_unavailable",
		})
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error(),
			"code":  "wasm_read_failed",
		})
		return
	}
	w.Header().Set("Content-Type", "application/wasm")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *studio) browserAudioImage(w http.ResponseWriter, r *http.Request) {
	if !s.browserAudio {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "browser audio image requires --audio browser mode"})
		return
	}
	rate := 48_000
	if rawRate := r.URL.Query().Get("rate"); rawRate != "" {
		parsed, err := strconv.Atoi(rawRate)
		if err != nil || parsed != 44_100 && parsed != 48_000 && parsed != 96_000 {
			studioJSON(w, http.StatusBadRequest, map[string]string{"error": "rate must be 44100, 48000, or 96000"})
			return
		}
		rate = parsed
	}
	capture := r.URL.Query().Get("capture") == "1" || r.URL.Query().Get("capture") == "true"
	snap, failure := s.prepareBrowserSnapshot(rate, capture)
	if failure != nil {
		studioJSON(w, failure.status, map[string]string{"error": failure.message, "code": failure.code})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cicada-Image-ID", snap.key.ImageID)
	w.Header().Set("X-Cicada-Revision", snap.revision)
	w.Header().Set("X-Cicada-Source-Revision", snap.key.SourceRevision)
	w.Header().Set("X-Cicada-Count-In-Bars", strconv.Itoa(snap.countInBars))
	w.Header().Set("X-Cicada-Tempo-Milli", strconv.FormatUint(uint64(snap.tempoMilli), 10))
	w.Header().Set("X-Cicada-Required-Capabilities", strconv.FormatUint(uint64(snap.requiredCaps), 10))
	if snap.flavor != "" {
		w.Header().Set("X-Cicada-Kernel-Flavor", snap.flavor)
	}
	w.Header().Set("ETag", `"`+snap.etag+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(snap.image)
}

func (s *studio) browserAudioSnapshotState() (studioAudioState, studioAudioRuntimeState) {
	t := s.transport
	t.mu.Lock()
	options := t.audioOptions
	if options == (studioAudioOptions{}) {
		options = defaultStudioAudioOptions()
	}
	options = normalizeStudioAudioOptions(options)
	options.InputEnabled = false
	options.InputDevice = ""
	options.OutputDevice = ""
	options.PeriodFrames = 128
	sampleRate := t.browserSampleRate
	if sampleRate == 0 {
		sampleRate = 48_000
	}
	playing := t.playing || t.browserPlaying
	errText := t.errText
	warning := t.audioSettingsWarning
	t.mu.Unlock()

	runtime := studioAudioSnapshot{
		Backend:        "Browser · AudioWorklet",
		BackendName:    "browser",
		Host:           "webaudio",
		OutputName:     "Browser AudioWorklet",
		OutputChannels: 2,
		SampleRate:     sampleRate,
		PeriodFrames:   128,
		Error:          errText,
	}
	state := studioAudioState{
		Inventory: studioAudioInventory{
			Supported:        false,
			CaptureSupported: false,
			Backend:          "Browser · AudioWorklet",
			BackendName:      "browser",
			Host:             "webaudio",
			Message:          "Browser WASM AudioWorklet playback (zero-install mode). Microphone recording and native hardware devices require desktop audio.",
			BufferChoices:    []int{128},
		},
		Options:         options,
		Runtime:         runtime,
		Playing:         playing,
		Status:          fmt.Sprintf("Audio: browser · AudioWorklet · %s", studioAudioRateLabel(sampleRate)),
		SettingsWarning: warning,
	}
	runtimeState := studioAudioRuntimeState{
		Options: options,
		Runtime: runtime,
		Playing: playing,
	}
	return state, runtimeState
}

func (s *studio) browserAwareAudioConfig(w http.ResponseWriter, r *http.Request) {
	if !s.browserAudio {
		s.audioConfig(w, r)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		state, runtimeState := s.browserAudioSnapshotState()
		if r.URL.Query().Get("runtime") == "1" {
			studioJSON(w, http.StatusOK, runtimeState)
			return
		}
		studioJSON(w, http.StatusOK, state)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin audio configuration is not allowed"})
		return
	}
	var options studioAudioOptions
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&options); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if options.InputEnabled || options.InputDevice != "" || options.OutputDevice != "" {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "recording input and native hardware devices are unavailable in --audio browser mode"})
		return
	}
	if err := validateStudioAudioOptions(normalizeStudioAudioOptions(options)); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	state, _ := s.browserAudioSnapshotState()
	studioJSON(w, http.StatusOK, state)
}

func (s *studio) browserAwareTransportState(w http.ResponseWriter, r *http.Request) {
	if !s.browserAudio {
		s.transportState(w, r)
		return
	}
	snap := s.transport.snapshot()
	if snap.BrowserPlaying {
		snap.Playing = true
	}
	if snap.ActiveBackend == "" {
		snap.ActiveBackend = "browser · AudioWorklet"
	}
	studioJSON(w, http.StatusOK, snap)
}

func (s *studio) browserAwareTransportCommand(w http.ResponseWriter, r *http.Request) {
	if !s.browserAudio {
		s.transportCommand(w, r)
		return
	}
	if r.Header.Get("X-Cicada-Client") == "agent" {
		studioJSON(w, http.StatusConflict, map[string]string{"code": "browser_audio", "error": "use Studio's native or null audio backend for agent playback"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1024))
	if err == nil {
		var peek struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(body, &peek) == nil && (peek.Action == "stop" || peek.Action == "pause") {
			s.transport.setBrowserAudioStatus(false, 0)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	s.transportCommand(w, r)
}
