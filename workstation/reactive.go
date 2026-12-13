package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

// A source command and its confirmed UI projection are one response. Native
// forms retain GoSX's redirect-after-POST contract; the mounted GoSX workspace
// uses the framework's incremental tree diff and patch receiver instead.
// workspaceServerTiming carries projection timing telemetry (RFC 6797
// Server-Timing in the header, the same values as JSON in the body).
type workspaceServerTiming struct {
	LoadMS       float64 `json:"load_ms"`
	RenderMS     float64 `json:"render_ms"`
	TotalMS      float64 `json:"total_ms"`
	PayloadBytes int     `json:"payload_bytes,omitempty"`
}

func setServerTimingHeader(w http.ResponseWriter, timing *workspaceServerTiming) {
	if timing == nil {
		return
	}
	w.Header().Set("Server-Timing", fmt.Sprintf("load;dur=%.2f, render;dur=%.2f, total;dur=%.2f", timing.LoadMS, timing.RenderMS, timing.TotalMS))
}

type workspaceProjection struct {
	ProjectRevision     string `json:"projectRevision"`
	FileRevision        string `json:"fileRevision"`
	Generation          string `json:"generation"`
	SourceRevision      string `json:"sourceRevision"`
	HTML                string `json:"html"`
	Revision            string `json:"revision"`
	Location            string `json:"location"`
	Title               string `json:"title"`
	WriteRevision       string `json:"writeRevision,omitempty"`
	WriteSourceRevision string `json:"writeSourceRevision,omitempty"`
	Saved               bool   `json:"saved,omitempty"`
	RefreshRequired     bool   `json:"refreshRequired,omitempty"`
	// The /studio shell's update regions: the visible regions whose content
	// changed, and those the server rendered unchanged at this revision.
	Regions   []regionHTML `json:"regions,omitempty"`
	Unchanged []string     `json:"unchanged,omitempty"`
	Timing    *workspaceServerTiming `json:"timing,omitempty"`
}

// Keep the native acknowledgment outside the action result: selecting a
// redirect replaces that result, and the subsequent read may see another save.
type workspaceWriteReceipt struct {
	Revision        string `json:"revision"`
	SourceRevision  string `json:"-"`
	Outcome         string `json:"outcome"`
	RequestID       string `json:"request_id"`
	GenerationAfter string `json:"generation_after"`
}

type workspaceWriteReceiptKey struct{}

func (s *studioApp) reactiveWorkspace(ctx *server.Context, view workspace, body gosx.Node) gosx.Node {
	runtime := gosx.Fragment()
	if s.backend != nil && runtimeRoot() != "" {
		// Engine-only pages do not implicitly load the island patch receiver.
		// Register GoSX's own standalone asset through its managed script API.
		ctx.Runtime().ManagedScript("/gosx/patch.js", server.ManagedScriptOptions{Role: server.ManagedScriptRolePatch})
		props, _ := json.Marshal(map[string]string{"generation": view.Generation, "revision": view.Revision, "sourceRevision": view.SourceRevision, "csrf": session.Token(ctx.Request), "projectRevision": view.ProjectRevision})
		runtime = meterEngine(ctx, engine.Config{
			Name: "CicadaWorkspace", Kind: engine.KindSurface,
			MountID: "cicada-workspace-runtime", Runtime: engine.RuntimeGoWASM,
			Props:                props,
			Capabilities:         []engine.Capability{engine.CapFetch},
			RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch},
		}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"))))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("id", "cicada-workspace")), body,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "workspace-feedback")),
			gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-workspace-status"), gosx.Attr("role", "status"), gosx.Attr("aria-live", "polite"))),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-workspace-retry"), gosx.BoolAttr("hidden")), gosx.Text("Refresh saved state"))),
		runtime)
}

// Only the root page's local editing context can be projected. Never allow an
// action to turn an untrusted return URL into a server-side request or redirect.
func workspaceLocation(raw string) (string, error) {
	if len(raw) > 8192 {
		return "", fmt.Errorf("workspace location is too long")
	}
	if raw == "" {
		raw = "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || (u.Path != "/" && u.Path != "/studio") || strings.HasPrefix(raw, "//") {
		return "", fmt.Errorf("workspace location must be the local Studio page")
	}
	return u.String(), nil
}

func (s *studioApp) projection(r *http.Request, location string) (workspaceProjection, error) {
	location, err := workspaceLocation(location)
	if err != nil {
		return workspaceProjection{}, err
	}
	request := r.Clone(r.Context())
	request.URL, _ = url.Parse(location)
	request.Method, request.Body = http.MethodGet, nil
	ctx := &server.Context{Request: request, PageState: *server.NewPageStateForRequest(request)}
	var body gosx.Node
	var view workspace
	if request.URL.Path == "/studio" {
		// The shell is its own page: project it, not the panel app.
		body, view, _ = s.shellContent(ctx)
	} else {
		body, view = s.workspaceContent(ctx)
	}
	if view.Revision == "" {
		return workspaceProjection{}, fmt.Errorf("saved workspace is unavailable; refresh saved state to reconnect")
	}
	title := view.Filename
	if view.Project != nil && view.Project.Title != "" {
		title = view.Project.Title
	}
	return workspaceProjection{Generation: view.Generation, ProjectRevision: view.ProjectRevision, SourceRevision: view.SourceRevision, FileRevision: view.FileRevision, HTML: gosx.RenderHTML(body), Revision: view.Revision, Location: location, Title: title + " · Cicada Studio"}, nil
}

func (s *studioApp) workspaceProjection(w http.ResponseWriter, r *http.Request) {
	projection, err := s.projection(r, "/?"+r.URL.RawQuery)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(projection)
}

type actionCapture struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *actionCapture) Header() http.Header { return w.header }
func (w *actionCapture) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *actionCapture) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(data)
}

func (s *studioApp) serveAction(w http.ResponseWriter, r *http.Request, name string, handler action.Handler) {
	options := action.ServeHandlerOptions{MaxBodyBytes: 2 << 20}
	if name == "note-checkpoint" || name == "note-preview" {
		options.MaxBodyBytes = 32 << 20
	}
	if r.Header.Get("X-Cicada-Reactive") != "1" || !action.WantsJSON(r) {
		action.ServeHandlerWithOptions(w, r, handler, options)
		return
	}
	var fields map[string]string
	receipt := &workspaceWriteReceipt{}
	r = r.WithContext(context.WithValue(r.Context(), workspaceWriteReceiptKey{}, receipt))
	capture := &actionCapture{header: make(http.Header)}
	action.ServeHandlerWithOptions(capture, r, func(ctx *action.Context) error {
		if err := actionValues(ctx); err != nil {
			return err
		}
		if _, err := workspaceLocation(ctx.FormData["__cicada_location"]); err != nil {
			return action.Validation(err.Error(), nil, ctx.FormData)
		}
		if _, err := parseRegionRequest(ctx.FormData["__cicada_regions"]); err != nil {
			return action.Validation(err.Error(), nil, ctx.FormData)
		}
		fields = make(map[string]string, len(ctx.FormData))
		for key, value := range ctx.FormData {
			fields[key] = value
		}
		return handler(ctx)
	}, options)
	var result action.Result
	if err := json.Unmarshal(capture.body.Bytes(), &result); err != nil {
		for name, values := range capture.header {
			w.Header()[name] = values
		}
		w.WriteHeader(capture.status)
		_, _ = w.Write(capture.body.Bytes())
		return
	}
	status := capture.status
	var timing *workspaceServerTiming
	if result.OK {
		location := fields["__cicada_location"]
		if name == "source" && validNoteID(fields["recoveryId"]) {
			if target, err := url.Parse(location); err == nil {
				query := target.Query()
				query.Set("codeDraft", fields["recoveryId"])
				target.RawQuery = query.Encode()
				location = target.String()
			}
		}
		// Pattern commands may intentionally open a new grid or select another step or variation.
		// Generic form return targets must not erase the current deep selection.
		if name == "audio" && fields["__gosx_return_to"] != "" {
			if target, err := workspaceLocation(fields["__gosx_return_to"]); err == nil {
				location = target
			}
		}
		followPattern := fields["action"] == "chord" || fields["action"] == "create" || fields["action"] == "bind" || fields["action"] == "step" || fields["action"] == "pitch" || fields["action"] == "toggle" || fields["action"] == "duplicate" || fields["action"] == "performed-gesture" || fields["action"] == "performed-gesture-batch" || fields["action"] == "performance-group" || fields["action"] == "performance-binding" || fields["action"] == "shared-gesture" || fields["action"] == "midi-fx"
		if (name == "pattern" && (followPattern || fields["action"] == "delete") || name == "notes" && (fields["op"] == "velocity" || fields["roll_at"] != "" || fields["roll_step"] != "") || name == "placement-selection") && result.Redirect != "" {
			location = result.Redirect
		}
		var projection workspaceProjection
		var err error
		if target, parseErr := url.Parse(location); parseErr == nil && target.Path == "/studio" {
			if requested, _ := parseRegionRequest(fields["__cicada_regions"]); len(requested) > 0 {
				// The shell's edit queue names the update regions it shows, with
				// their digests. Read once and return only the changed ones.
				projection, err = s.shellRegions(r, location, requested)
			} else {
				// Engines that save from the shell read this response through size
				// caps, and the whole shell can exceed them (the Code lens holds the
				// source), so they get a receipt and refresh the page themselves.
				projection = workspaceProjection{Generation: receipt.GenerationAfter, Revision: receipt.Revision, SourceRevision: receipt.SourceRevision, Location: location}
			}
		} else {
			projection, err = s.projection(r, location)
		}
		if err != nil {
			// The write succeeded; never encourage a blind POST retry.
			result.Message = "Saved. " + err.Error()
			result.Data, _ = json.Marshal(map[string]any{"saved": true, "refreshRequired": true, "writeRevision": receipt.Revision})
		} else {
			projection.WriteRevision = receipt.Revision
			projection.WriteSourceRevision = receipt.SourceRevision
			projection.Saved = receipt.Revision != ""
			readRevision := projection.Revision
			if (name == "source" || name == "undo" || name == "redo") && fields["file"] != "" {
				readRevision = projection.FileRevision
			}
			projection.RefreshRequired = receipt.Revision != "" && (receipt.Revision != readRevision || receipt.SourceRevision != "" && receipt.SourceRevision != projection.SourceRevision || receipt.GenerationAfter != "" && receipt.GenerationAfter != projection.Generation)
			if projection.RefreshRequired {
				result.Message = "Saved. The score changed before the workspace refreshed."
			}
			timing = projection.Timing
			result.Data, _ = json.Marshal(projection)
		}
		result.Redirect, result.Values = "", nil
		status = http.StatusOK
	} else if status == http.StatusConflict && fields["__cicada_regions"] != "" {
		// The shell's edit queue blocks on a conflict. Name the revision the
		// service holds, as the status bar shows it, beside "Refresh saved state".
		var saved workspace
		if s.backend.call(r.Context(), http.MethodGet, "/api/workspace", nil, &saved) == nil && saved.Revision != "" {
			result.Message = strings.TrimSpace(strings.TrimRight(result.Message, ". ") + ". Saved revision " + strings.TrimPrefix(savedStatus(saved), "Saved · ") + ".")
		}
	}
	for name, values := range capture.header {
		if name != "Location" && name != "Content-Length" {
			w.Header()[name] = values
		}
	}
	w.Header().Set("Content-Type", "application/json")
	setServerTimingHeader(w, timing)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}
