package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

const (
	studioStatusSchema    = "cicada.studio_status.v1"
	studioProposeSchema   = "cicada.studio_propose.v1"
	studioApplySchema     = "cicada.studio_apply.v1"
	studioTransportSchema = "cicada.studio_transport.v1"
)

// Report what the engine has played separately from launches waiting for
// their quantization boundary.
type studioPlayback struct {
	Playing       bool               `json:"playing"`
	Bar           int64              `json:"bar,omitempty"`
	Step          int64              `json:"step,omitempty"`
	Scene         string             `json:"scene,omitempty"`
	PendingScene  string             `json:"pending_scene,omitempty"`
	ActiveSlots   map[string]string  `json:"active_slots,omitempty"`
	PendingSlots  map[string]string  `json:"pending_slots,omitempty"`
	MacroTargets  map[string]float32 `json:"macro_targets,omitempty"`
	Backend       string             `json:"backend,omitempty"`
	Listening     string             `json:"listening,omitempty"`
	PlaybackError string             `json:"playback_error,omitempty"`
}

func studioPlaybackFrom(data []byte) (studioPlayback, error) {
	var tr transportSnapshot
	if err := json.Unmarshal(data, &tr); err != nil {
		return studioPlayback{}, err
	}
	if tr.Type != "cicada/transport" {
		return studioPlayback{}, errors.New("expected a Studio transport snapshot")
	}
	return studioPlayback{
		Playing: tr.Playing || tr.BrowserPlaying, Bar: tr.Bar, Step: tr.Step,
		Scene: tr.Scene, PendingScene: tr.PendingScene, ActiveSlots: tr.ActiveSlots,
		PendingSlots: tr.PendingSlots, Backend: tr.ActiveBackend,
		Listening: tr.ListeningStatus, PlaybackError: tr.Error, MacroTargets: tr.MacroTargets,
	}, nil
}

type studioTransportDocument struct {
	Schema string   `json:"schema"`
	Action string   `json:"action"`
	Macro  string   `json:"macro,omitempty"`
	Value  *float64 `json:"value,omitempty"`
	studioPlayback
}

type studioMacro struct {
	Name     string               `json:"name"`
	Default  float64              `json:"default"`
	SmoothMS float64              `json:"smooth_ms"`
	Mappings []studioMacroMapping `json:"mappings,omitempty"`
}

type studioMacroMapping struct {
	Target string `json:"target"`
	From   string `json:"from"`
	To     string `json:"to"`
	Curve  string `json:"curve"`
}

type studioStatusDocument struct {
	Schema         string        `json:"schema"`
	URL            string        `json:"url,omitempty"`
	Filename       string        `json:"filename"`
	Revision       string        `json:"revision"`
	SourceRevision string        `json:"source_revision,omitempty"`
	Generation     string        `json:"generation,omitempty"`
	Valid          bool          `json:"valid"`
	Title          string        `json:"title"`
	TempoMilli     int           `json:"tempo_milli"`
	Key            string        `json:"key"`
	Tracks         []string      `json:"tracks"`
	Patterns       []string      `json:"patterns"`
	Scenes         []string      `json:"scenes"`
	Macros         []studioMacro `json:"macros,omitempty"`
	studioPlayback
	ErrorText string `json:"error_text,omitempty"`
}

type studioProposeDocument struct {
	Schema         string `json:"schema"`
	URL            string `json:"url,omitempty"`
	OK             bool   `json:"ok"`
	DryRun         bool   `json:"dry_run"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision,omitempty"`
	Generation     string `json:"generation,omitempty"`
	Diff           string `json:"diff"`
	Convertible    *bool  `json:"convertible,omitempty"`
	Cause          string `json:"cause,omitempty"`
	RefusalReason  string `json:"refusal_reason,omitempty"`
	Message        string `json:"message,omitempty"`
}

type studioApplyDocument struct {
	Schema          string   `json:"schema"`
	URL             string   `json:"url,omitempty"`
	OK              bool     `json:"ok"`
	Outcome         string   `json:"outcome,omitempty"`
	RequestID       string   `json:"request_id,omitempty"`
	Replayed        bool     `json:"replayed,omitempty"`
	Action          string   `json:"action"`
	RevisionBefore  string   `json:"revision_before"`
	RevisionAfter   string   `json:"revision_after"`
	SourceRevision  string   `json:"source_revision,omitempty"`
	GenerationAfter string   `json:"generation_after,omitempty"`
	Label           string   `json:"label,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	Message         string   `json:"message,omitempty"`
}

var createNoteScaleNames = []string{"C", "C#", "D", "Eb", "E", "F", "F#", "G", "Ab", "A", "Bb", "B"}

// validateLoopbackStudioURL parses raw and enforces a strict loopback HTTP(S)
// target (localhost, 127.0.0.1, or ::1) so MCP Studio bridge tools cannot be
// aimed at LAN, external, or cloud-metadata endpoints.
func validateLoopbackStudioURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("studio_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid studio_url %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("studio_url must use http or https")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("studio_url cannot carry credentials, query parameters, or fragments")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("studio_url must point to the Studio server origin, not path %q", u.Path)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("studio_url must include a loopback host")
	}
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("studio_url host %q is not loopback (localhost, 127.0.0.1, or ::1)", host)
		}
	}
	u.Path, u.RawPath = "", ""
	return u, nil
}

func studioBridgeClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func studioBridgeDo(method string, base studioConnection, endpoint string, sourceRev string, payload any) (int, http.Header, []byte, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, base.String()+endpoint, body)
	if err != nil {
		return 0, nil, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base.String())
	}
	if base.token != "" || endpoint == "/api/transport" && method == http.MethodPost {
		req.Header.Set("X-Cicada-Client", "agent")
	}
	if base.token != "" {
		req.Header.Set("Authorization", "Bearer "+base.token)
	}
	if sourceRev != "" {
		req.Header.Set("X-Cicada-Source-Revision", sourceRev)
	}
	client := studioBridgeClient()
	// Placement and comping stream complete takes and sync to disk before a
	// revision can be acknowledged. Keep the short deadline for other calls.
	if edit, ok := payload.(soundRequest); ok && edit.Action == "wingbeat" && (edit.Mode == "place" || edit.Mode == "comp") {
		client.Timeout = time.Hour
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

func studioBridgeError(schema string, status int, data []byte) (any, bool) {
	var body struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Outcome string `json:"outcome"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(data, &body)
	// Classify by Studio's own code. Never assume an uncoded reply means
	// revision_mismatch (an uncoded 409 least of all): without a code the
	// reply settles nothing, so a write reports it as unknown.
	code := body.Code
	outcome := ""
	switch body.Outcome {
	case "committed", "unchanged", "refused", "unknown", "conflict":
		outcome = body.Outcome
	}
	if code == "" {
		code = fmt.Sprintf("http_%d", status)
		outcome = "unknown"
	}
	msg := body.Error
	if msg == "" {
		msg = fmt.Sprintf("Studio returned HTTP %d", status)
	}
	if body.Reason != "" && !strings.Contains(msg, body.Reason) {
		msg = fmt.Sprintf("%s (%s)", msg, body.Reason)
	}
	if schema == studioApplySchema {
		return mcpWriteRefusal(schema, code, outcome, errors.New(msg))
	}
	return mcpRefusal(schema, code, errors.New(msg))
}

func mcpStudioStatus(arguments json.RawMessage) (any, bool) {
	var in studioTarget
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(studioStatusSchema, "usage", err)
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(studioStatusSchema, code, err)
	}
	status, _, data, err := studioBridgeDo(http.MethodGet, base, "/api/workspace", "", nil)
	if err != nil {
		return mcpRefusal(studioStatusSchema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioStatusSchema, status, data)
	}
	var ws struct {
		Filename       string `json:"filename"`
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
		Valid          bool   `json:"valid"`
		Error          string `json:"error"`
		Project        *struct {
			Title      string `json:"title"`
			TempoMilli int    `json:"tempo_milli"`
			Key        struct {
				Root  uint8  `json:"root"`
				Scale string `json:"scale"`
			} `json:"key"`
			Tracks []struct {
				ID string `json:"id"`
			} `json:"tracks"`
			Patterns []struct {
				ID string `json:"id"`
			} `json:"patterns"`
			Scenes []struct {
				ID string `json:"id"`
			} `json:"scenes"`
			Live *project.Live `json:"live"`
		} `json:"project"`
	}
	if err := json.Unmarshal(data, &ws); err != nil {
		return mcpRefusal(studioStatusSchema, "invalid_response", err)
	}
	doc := studioStatusDocument{
		Schema:         studioStatusSchema,
		URL:            base.publicURL(),
		Filename:       ws.Filename,
		Revision:       ws.Revision,
		SourceRevision: ws.SourceRevision,
		Generation:     ws.Generation,
		Valid:          ws.Valid,
		Tracks:         []string{},
		Patterns:       []string{},
		Scenes:         []string{},
		ErrorText:      ws.Error,
	}
	if ws.Project != nil {
		doc.Title = ws.Project.Title
		doc.TempoMilli = ws.Project.TempoMilli
		if ws.Project.Key.Scale != "" {
			doc.Key = fmt.Sprintf("%s %s", createNoteScaleNames[int(ws.Project.Key.Root)%len(createNoteScaleNames)], ws.Project.Key.Scale)
		}
		for _, tr := range ws.Project.Tracks {
			doc.Tracks = append(doc.Tracks, tr.ID)
		}
		for _, pat := range ws.Project.Patterns {
			doc.Patterns = append(doc.Patterns, pat.ID)
		}
		for _, scene := range ws.Project.Scenes {
			doc.Scenes = append(doc.Scenes, scene.ID)
		}
		if live := ws.Project.Live; live != nil {
			for _, macro := range live.Macros {
				control := studioMacro{Name: macro.Name, Default: macro.Default, SmoothMS: macro.SmoothMS}
				for _, mapping := range macro.Mappings() {
					from, to := mapping.Endpoints()
					curve := mapping.Curve
					if curve == "" {
						curve = "linear"
					}
					control.Mappings = append(control.Mappings, studioMacroMapping{Target: mapping.Target, From: from, To: to, Curve: curve})
				}
				doc.Macros = append(doc.Macros, control)
			}
		}
	}
	status, _, data, err = studioBridgeDo(http.MethodGet, base, "/api/transport", "", nil)
	if err == nil && status == http.StatusOK {
		doc.studioPlayback, err = studioPlaybackFrom(data)
	}
	if err != nil || status != http.StatusOK {
		doc.PlaybackError = "Studio transport state unavailable"
	}
	return doc, false
}

func mcpStudioTransport(arguments json.RawMessage) (any, bool) {
	var in struct {
		studioTarget
		Action   string   `json:"action"`
		Revision string   `json:"revision"`
		Scene    string   `json:"scene"`
		Track    string   `json:"track"`
		Pattern  string   `json:"pattern"`
		Start    string   `json:"start"`
		End      string   `json:"end"`
		Macro    string   `json:"macro"`
		Value    *float64 `json:"value"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(studioTransportSchema, "usage", err)
	}
	input := studioTransportInput{Action: in.Action, Revision: in.Revision, Scene: in.Scene,
		Track: in.Track, Pattern: in.Pattern, Start: in.Start, End: in.End, Macro: in.Macro, Value: in.Value}
	if err := validateAgentTransport(input); err != nil {
		return mcpRefusal(studioTransportSchema, "usage", err)
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(studioTransportSchema, code, err)
	}
	status, _, data, err := studioBridgeDo(http.MethodPost, base, "/api/transport", "", input)
	if err != nil {
		return mcpRefusal(studioTransportSchema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioTransportSchema, status, data)
	}
	playback, err := studioPlaybackFrom(data)
	if err != nil {
		return mcpRefusal(studioTransportSchema, "invalid_response", err)
	}
	return studioTransportDocument{Schema: studioTransportSchema, Action: in.Action, Macro: in.Macro, Value: in.Value, studioPlayback: playback}, false
}

// mcpStudioHealth returns what a running Studio says about its playback:
// the document of GET /api/health (cicada.studio_health.v1), unchanged.
func mcpStudioHealth(arguments json.RawMessage) (any, bool) {
	var in studioTarget
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(studioHealthSchema, "usage", err)
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(studioHealthSchema, code, err)
	}
	status, _, data, err := studioBridgeDo(http.MethodGet, base, "/api/health", "", nil)
	if err != nil {
		return mcpRefusal(studioHealthSchema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioHealthSchema, status, data)
	}
	var doc studioHealthDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return mcpRefusal(studioHealthSchema, "invalid_response", err)
	}
	return doc, false
}

func mcpStudioPropose(arguments json.RawMessage) (any, bool) {
	var in struct {
		studioTarget
		Revision       string            `json:"revision"`
		SourceRevision string            `json:"source_revision"`
		Intents        []json.RawMessage `json:"intents"`
		Author         string            `json:"author"`
		Session        string            `json:"session"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(studioProposeSchema, "usage", err)
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(studioProposeSchema, code, err)
	}
	if in.Revision == "" || len(in.Intents) == 0 {
		return mcpRefusal(studioProposeSchema, "usage", errors.New("revision and non-empty intents are required"))
	}
	body := map[string]any{
		"version":  edits.EnvelopeVersion,
		"revision": in.Revision,
		"dryRun":   true,
		"intents":  in.Intents,
	}
	if in.Author != "" {
		body["author"] = in.Author
	}
	if in.Session != "" {
		body["session"] = in.Session
	}
	status, _, data, err := studioBridgeDo(http.MethodPost, base, "/api/intents", in.SourceRevision, body)
	if err != nil {
		return mcpRefusal(studioProposeSchema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioProposeSchema, status, data)
	}
	var resp struct {
		Diff           string `json:"diff"`
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
		Valid          bool   `json:"valid"`
		Convertible    *bool  `json:"convertible"`
		Cause          string `json:"cause"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return mcpRefusal(studioProposeSchema, "invalid_response", err)
	}
	ok := resp.Valid
	if !ok && resp.Convertible != nil && *resp.Convertible {
		ok = true
	}
	srcRev := resp.SourceRevision
	if srcRev == "" {
		srcRev = in.SourceRevision
	}
	return studioProposeDocument{
		Schema:         studioProposeSchema,
		URL:            base.publicURL(),
		OK:             ok,
		DryRun:         true,
		Revision:       resp.Revision,
		SourceRevision: srcRev,
		Generation:     resp.Generation,
		Diff:           resp.Diff,
		Convertible:    resp.Convertible,
		Cause:          resp.Cause,
	}, false
}

var createActionParams = map[string]map[string]bool{
	"starter":     {"id": true},
	"shape":       {"track": true, "direction": true, "strength": true},
	"progression": {"pattern": true, "key": true, "preset": true, "octave": true},
	"polish":      {"confirmUpgrade": true},
}

func mcpStudioApply(arguments json.RawMessage) (any, bool) {
	var in struct {
		studioTarget
		RequestID      string            `json:"request_id"`
		Revision       string            `json:"revision"`
		SourceRevision string            `json:"source_revision"`
		Generation     string            `json:"generation"`
		Intents        []json.RawMessage `json:"intents"`
		CreateAction   string            `json:"create_action"`
		History        string            `json:"history"`
		Params         map[string]any    `json:"params"`
		Author         string            `json:"author"`
		Session        string            `json:"session"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpWriteRefusal(studioApplySchema, "usage", "", err)
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpWriteRefusal(studioApplySchema, code, "refused", err)
	}
	// Every write carries all four preconditions; nothing is filled here.
	if field := missingPrecondition(requestPreconditions{RequestID: in.RequestID, Revision: in.Revision, SourceRevision: in.SourceRevision, Generation: in.Generation}); field != "" {
		return mcpWriteRefusal(studioApplySchema, "usage", "", missingPreconditionError(field))
	}
	hasIntents := len(in.Intents) > 0
	hasCreate := in.CreateAction != ""
	if in.History != "" {
		if in.History != "undo" && in.History != "redo" || hasIntents || hasCreate || len(in.Params) != 0 {
			return mcpWriteRefusal(studioApplySchema, "usage", "", errors.New("history must be undo or redo without intents, create_action or params"))
		}
	} else if hasIntents == hasCreate {
		return mcpWriteRefusal(studioApplySchema, "usage", "", errors.New("give exactly one of intents, create_action or history"))
	}
	var endpoint, actionLabel string
	reqBody := map[string]any{
		"request_id": in.RequestID, "revision": in.Revision,
		"source_revision": in.SourceRevision, "generation": in.Generation,
	}
	if hasIntents {
		endpoint, actionLabel = "/api/intents", "intents"
		reqBody["version"], reqBody["dryRun"], reqBody["intents"] = edits.EnvelopeVersion, false, in.Intents
		if in.Author != "" {
			reqBody["author"] = in.Author
		}
		if in.Session != "" {
			reqBody["session"] = in.Session
		}
	} else if in.History != "" {
		endpoint, actionLabel = "/api/"+in.History, in.History
	} else {
		switch in.CreateAction {
		case "starter", "shape", "progression", "polish":
			endpoint = "/api/create/" + in.CreateAction
			actionLabel = "create:" + in.CreateAction
		default:
			return mcpWriteRefusal(studioApplySchema, "usage", "", fmt.Errorf("unknown create_action %q", in.CreateAction))
		}
		// Params may only carry the create route's documented fields:
		// a mode-changing key (dryRun, write, preview) or any other
		// undocumented key refuses before Studio is called, so a dry
		// run can never come back reported as a committed write.
		allowed := createActionParams[in.CreateAction]
		for k, v := range in.Params {
			switch k {
			case "request_id", "revision", "source_revision", "generation":
			default:
				if !allowed[k] {
					return mcpWriteRefusal(studioApplySchema, "usage", "", fmt.Errorf("params key %q is not a documented %s field (dryRun and other mode-changing keys are refused)", k, in.CreateAction))
				}
				reqBody[k] = v
			}
		}
	}
	status, hdr, data, err := studioBridgeDo(http.MethodPost, base, endpoint, in.SourceRevision, reqBody)
	if err != nil {
		return mcpWriteRefusal(studioApplySchema, "studio_unreachable", "unknown", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioApplySchema, status, data)
	}
	var resp struct {
		Outcome         string   `json:"outcome"`
		RequestID       string   `json:"request_id"`
		Replayed        bool     `json:"replayed"`
		Revision        string   `json:"revision"`
		RevisionBefore  string   `json:"revision_before"`
		GenerationAfter string   `json:"generation_after"`
		SourceRevision  string   `json:"source_revision"`
		Label           string   `json:"label"`
		Message         string   `json:"message"`
		Warnings        []string `json:"warnings"`
		Unchanged       bool     `json:"unchanged"`
		DryRun          bool     `json:"dryRun"`
		DryRunSnake     bool     `json:"dry_run"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return mcpWriteRefusal(studioApplySchema, "invalid_response", "unknown", err)
	}
	srcRev := resp.SourceRevision
	if srcRev == "" {
		srcRev = hdr.Get("X-Cicada-Write-Source-Revision")
	}
	if resp.DryRun || resp.DryRunSnake {
		return mcpWriteRefusal(studioApplySchema, "usage", "refused", errors.New("Studio replied dry-run to a write; nothing was written"))
	}
	revisionBefore := resp.RevisionBefore
	if revisionBefore == "" {
		revisionBefore = in.Revision
	}
	// Never copy request_id into a reply Studio did not echo: a 200
	// without an echoed request_id comes from a Studio that cannot
	// deduplicate, so its outcome stays unknown and resending the
	// identical request is the client's only safe move.
	if resp.RequestID == "" || resp.RequestID != in.RequestID {
		return studioApplyDocument{
			Schema: studioApplySchema, URL: base.publicURL(), OK: false, Outcome: "unknown",
			Action: actionLabel, RevisionBefore: revisionBefore, RevisionAfter: resp.Revision,
			Message: "Studio reply did not echo matching request_id; outcome unknown, resend the identical request unchanged",
		}, true
	}
	outcome := resp.Outcome
	if resp.Unchanged && outcome == "" {
		outcome = "unchanged"
	}
	if outcome != "committed" && outcome != "unchanged" {
		return studioApplyDocument{
			Schema: studioApplySchema, URL: base.publicURL(), OK: false, Outcome: "unknown",
			RequestID: resp.RequestID, Action: actionLabel, RevisionBefore: revisionBefore,
			RevisionAfter: resp.Revision,
			Message:       fmt.Sprintf("Studio reply carried unexpected outcome %q; outcome unknown, resend the identical request unchanged", resp.Outcome),
		}, true
	}
	return studioApplyDocument{
		Schema:          studioApplySchema,
		URL:             base.publicURL(),
		OK:              true,
		Outcome:         outcome,
		RequestID:       resp.RequestID,
		GenerationAfter: resp.GenerationAfter,
		Replayed:        resp.Replayed,
		Action:          actionLabel,
		RevisionBefore:  revisionBefore,
		RevisionAfter:   resp.Revision,
		SourceRevision:  srcRev,
		Label:           resp.Label,
		Warnings:        resp.Warnings,
		Message:         resp.Message,
	}, false
}
