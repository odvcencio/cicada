package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/workstation/internal/takespool"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/editor"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/game/audio/worklet"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

type studioApp struct {
	backend        *backend
	collaboration  *collaboration
	draftMu        sync.Mutex
	drafts         map[string]draft
	notes          *noteStore
	spool          *takespool.Store
	spoolDir       string
	spoolMu        sync.Mutex
	spoolWriters   map[string]browserSpoolWriter
	reviewsMu      sync.Mutex
	reviews        map[string]*browserReviewState
	bootstrapMu    sync.Mutex
	bootstrapToken string
	startersMu     sync.Mutex
	startersCache  []createStarterCard
	browserPollMu  sync.Mutex
	browserPolls   map[string]struct{}
}

type workspaceOptions struct {
	StateDir       string
	LocalBootstrap bool
}
type workspaceHandler struct {
	http.Handler
	startupPath string
	spool       *takespool.Store
}

// Close releases the directory handle after the server stops accepting
// capture requests. Recovery files remain available on the next launch.
func (h *workspaceHandler) Close() error {
	if h.spool != nil {
		return h.spool.Close()
	}
	return nil
}

func (h *workspaceHandler) StartupPath() string { return h.startupPath }

func newApp(b *backend) (http.Handler, error) {
	return newAppWithState(b, "")
}

func newAppWithState(b *backend, stateDir string) (*workspaceHandler, error) {
	return newConfiguredApp(b, workspaceOptions{StateDir: stateDir})
}

func newConfiguredApp(b *backend, options workspaceOptions) (*workspaceHandler, error) {
	stateDir := options.StateDir
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	cookieName := "cicada-workstation"
	var notes *noteStore
	if stateDir != "" {
		var err error
		notes, key, err = openNoteStore(stateDir)
		if err != nil {
			return nil, fmt.Errorf("open private note recovery: %w", err)
		}
		identity := sha256.Sum256([]byte(notes.dir))
		cookieName += "-" + hex.EncodeToString(identity[:8])
	} else if b != nil {
		// Browser cookies share a host across ports. Isolate simultaneous
		// workspaces by their private service origin, without exposing a key.
		identity := sha256.Sum256([]byte(b.url.String()))
		cookieName += "-" + hex.EncodeToString(identity[:8])
	}
	// CSRF field reads must support native instrument uploads. The request
	// middleware below still applies each route's smaller body limit first.
	sessions, err := session.New(hex.EncodeToString(key[:]), session.Options{CookieName: cookieName, AllowInsecure: true, HTTPOnly: true, SameSite: http.SameSiteStrictMode, Encrypt: true, MaxCSRFBodyBytes: 65 << 20})
	if err != nil {
		return nil, err
	}
	s := &studioApp{backend: b, collaboration: newCollaboration(b), notes: notes, spoolWriters: map[string]browserSpoolWriter{}, reviews: map[string]*browserReviewState{}}
	s.collaboration.access = notes
	// Hosts parse the printed address and accept only "/" or the one-use
	// "/__local/<token>" path (desktop/session.go, editors/vscode/extension.js,
	// desktop/smoke.py), then open /studio themselves.
	startupPath := "/"
	if options.LocalBootstrap && notes != nil && b != nil {
		if _, err := notes.localOwner("", ""); err != nil && !errors.Is(err, errLocalOwnerSession) {
			return nil, err
		}
		s.bootstrapToken = rand.Text()
		startupPath = "/__local/" + s.bootstrapToken
	}
	if stateDir != "" {
		// The private capture spool lives beside the note recovery store;
		// without a state directory the __capture routes refuse by name.
		s.spoolDir = filepath.Join(stateDir, "capture-spool")
		spool, err := takespool.Open(s.spoolDir)
		if err != nil {
			return nil, fmt.Errorf("open private capture spool: %w", err)
		}
		s.spool = spool
	}
	app := server.New()
	root := runtimeRoot()
	app.SetPublicDir("")
	if root != "" {
		app.SetRuntimeRoot(root)
		app.SetPublicDir(filepath.Join(root, "public"))
	}
	app.EnableNavigation()
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if strings.Contains(host, ":") {
				var splitErr error
				host, _, splitErr = net.SplitHostPort(host)
				if splitErr != nil {
					http.Error(w, "invalid host", 403)
					return
				}
			}
			if host != "localhost" && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback()) {
				http.Error(w, "Studio requires a loopback host", 403)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			next.ServeHTTP(w, r)
		})
	})
	app.Use(sessions.Middleware)
	// The 2 MiB limit covers score forms and applies before CSRF form parsing.
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := int64(2 << 20)
			if strings.HasPrefix(r.URL.Path, "/__capture/") {
				limit = browserSpoolBatch
			}
			if r.URL.Path == "/__actions/note-checkpoint" || r.URL.Path == "/__actions/note-preview" {
				limit = 32 << 20
			}
			if r.URL.Path == "/__instrument/import" || r.URL.Path == "/__sampler/import" ||
				(r.URL.Path == midiImportPath && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")) {
				limit = 65 << 20
			}
			if r.URL.Path == songRecipePath {
				limit = maxSongRecipeBytes + (1 << 20)
			}
			if r.URL.Path == masterCheckPath {
				limit = masterCheckMaxRequestBytes
			}
			if r.URL.Path == vocalRenderPath || r.URL.Path == visualSampleUpload || r.URL.Path == visualAutoSlicePath {
				limit = recording.MaxInputBytes
			}
			if r.URL.Path == visualSamplerPath {
				limit = visualMapFormLimit
			}
			if r.URL.Path == visualSampleAudition || r.URL.Path == visualSoundpackExport || r.URL.Path == savedSoundpackSavePath || r.URL.Path == visualGraphExtend {
				limit = recording.VisualMapRequestLimit
			}
			if r.URL.Path == visualGraphRerender {
				limit = recording.VisualMapRequestLimit + (2 << 20)
			}
			if r.URL.Path == visualSoundpackUpload {
				limit = recording.VisualSoundpackLimit
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			defer func() {
				if r.MultipartForm != nil {
					_ = r.MultipartForm.RemoveAll()
				}
			}()
			// Spool large WAV files once so CSRF can read the posted token
			// without buffering a second copy of the entire stereo file.
			if (r.URL.Path == masterCheckPath || r.URL.Path == songRecipePath) && r.Method == http.MethodPost {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					status := http.StatusBadRequest
					var limitErr *http.MaxBytesError
					if errors.As(err, &limitErr) {
						status = http.StatusRequestEntityTooLarge
					}
					message := "Choose a stereo WAV up to 64 MiB."
					if r.URL.Path == songRecipePath {
						message = "Choose a WAV file up to 66 MiB."
					}
					http.Error(w, message, status)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	app.Use(sessions.Protect)
	// Studio has no separate app icon yet. Answer the browser's implicit probe
	// without a spurious missing-resource error in a healthy local workspace.
	app.Mount("GET /favicon.ico", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	app.Page("GET /{$}", s.page)
	app.Page("GET /studio", s.shell)
	// The literal review and publish routes win over the generic
	// /__capture/{op} mount by specificity.
	app.Mount("POST /__capture/review", http.HandlerFunc(s.serveBrowserReview))
	app.Mount("POST /__capture/publish", http.HandlerFunc(s.serveBrowserPublish))
	app.Mount("POST /__capture/{op}", http.HandlerFunc(s.serveBrowserSpool))
	if b == nil {
		return &workspaceHandler{Handler: app.Build(), startupPath: startupPath, spool: s.spool}, nil
	}
	app.Page("GET /studio/libraries", s.projectLibraryPage)
	app.Page("POST /studio/libraries", s.projectLibraryPage)
	app.Page("GET "+ensemblePath, s.ensemblePage)
	app.Page("POST "+ensemblePath, s.ensemblePage)
	app.Page("GET "+productionPath, s.productionPage)
	app.Page("POST "+productionPath, s.productionPage)
	app.Mount("GET "+productionMediaPath, http.HandlerFunc(s.productionMedia))
	app.Mount("POST "+productionMediaPath, http.HandlerFunc(s.productionMedia))
	app.Mount("POST "+productionMonitorPath, http.HandlerFunc(s.deskMonitor))
	app.Mount("POST "+songRecipePath, http.HandlerFunc(s.recoverSongRecipe))
	app.Page("GET "+masterCheckPath, s.masterCheckPage)
	app.Page("POST "+masterCheckPath, s.masterCheckPage)
	app.Page("GET "+vocalPath, s.vocalStudio)
	app.Page("GET "+vocoderPath, s.vocoderPage)
	app.Mount("POST "+vocoderKeepPath, http.HandlerFunc(s.keepVocoder))
	app.Mount("GET "+vocoderMediaPath, http.HandlerFunc(s.vocoderAudio))
	app.Mount("POST "+speechPath, http.HandlerFunc(s.vocalSpeech))
	app.Mount("POST "+vocalRenderPath, http.HandlerFunc(s.vocalRender))
	app.Page("GET "+foleyPagePath, s.foleyPage)
	app.Mount("POST "+foleyKeepPath, http.HandlerFunc(s.keepFoley))
	app.Mount("GET "+foleyMediaPath, http.HandlerFunc(foleyMedia))
	app.Page("GET "+instrumentBuilderPath, s.buildInstrumentPage)
	app.Page("POST "+instrumentBuilderPath, s.buildInstrumentPage)
	app.Mount("GET "+instrumentDraftMedia, http.HandlerFunc(s.serveInstrumentDraft))
	app.Page("GET "+visualSamplerPath, s.visualSamplerPage)
	app.Page("POST "+visualSamplerPath, s.visualSamplerPage)
	app.Mount("POST "+visualSampleUpload, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/sample")
	}))
	app.Mount("GET /__clip/overview", http.HandlerFunc(s.clipOverview))
	app.Mount("POST /__clip/preview", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/clip/preview")
	}))
	app.Mount("POST "+visualSampleAudition, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/audition")
	}))
	app.Mount("POST "+visualGraphRerender, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/rerender-graph")
	}))
	app.Mount("POST "+visualGraphExtend, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/extend-graph")
	}))
	app.Mount("POST "+visualWaveformPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/waveform")
	}))
	app.Mount("POST "+visualAutoSlicePath, http.HandlerFunc(s.visualAutoSlice))
	app.Mount("POST "+visualSoundpackExport, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/visual-sampler/export")
	}))
	app.Page("GET "+visualSoundpackImport, s.visualSoundpackPage)
	app.Mount("POST "+visualSoundpackUpload, http.HandlerFunc(s.uploadVisualSoundpack))
	app.Mount("GET "+savedSoundpackListPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveSavedSoundpack(w, r, "/api/soundpack-library")
	}))
	app.Mount("GET "+savedSoundpackPreviewPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveSavedSoundpack(w, r, "/api/soundpack-library/preview")
	}))
	app.Mount("GET "+savedSoundpackUsagePath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveSavedSoundpack(w, r, "/api/soundpack-library/usage")
	}))
	app.Mount("POST "+savedSoundpackAuditionPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/soundpack-library/audition")
	}))
	app.Mount("POST "+savedSoundpackSavePath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/soundpack-library/save")
	}))
	app.Mount("POST "+savedSoundpackManagePath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.visualSamplerMedia(w, r, "/api/soundpack-library/manage")
	}))
	app.Page("GET /studio/import-midi", s.importMIDIPage)
	app.Page("POST /studio/import-midi", s.importMIDIPage)
	app.Mount("POST /studio/import-midi/download", http.HandlerFunc(s.downloadMIDIImport))
	if s.bootstrapToken != "" {
		app.Mount("GET /__local/{token}", http.HandlerFunc(s.bootstrapLocalOwner))
		app.Mount("GET /__local/{token}/studio", http.HandlerFunc(s.bootstrapNativeOwner))
	}
	app.Mount("GET /collaboration/score", http.HandlerFunc(s.collaboration.serveHub))
	app.Mount("POST /api/collaboration/invite", http.HandlerFunc(s.collaboration.invite))
	app.Mount("POST /api/collaboration/join", http.HandlerFunc(s.collaboration.join))
	app.Mount("POST /api/collaboration/save", http.HandlerFunc(s.collaboration.save))
	for name, handler := range s.actions() {
		app.Mount("POST /__actions/"+name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, role := s.collaboration.member(r, false)
			if role != "owner" && role != "editor" {
				http.Error(w, "Viewers cannot change the workspace.", http.StatusForbidden)
				return
			}
			shellReturn(r)
			s.serveAction(w, r, name, handler)
		}))
	}
	app.Mount("POST /__instrument/import", http.HandlerFunc(s.importInstrument))
	app.Mount("POST /__sampler/import", http.HandlerFunc(s.importSampler))
	app.Mount("POST /api/midi/input", http.HandlerFunc(s.nativeMIDIInput))
	app.Mount("GET /api/midi/ports", http.HandlerFunc(s.localMIDIPorts))
	app.Mount("GET /api/note-recovery/{id}", http.HandlerFunc(s.savedNoteState))
	app.Mount("GET /media/sampler/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", strings.TrimSuffix(r.PathValue("id"), ".wav"))
		s.samplerMedia(w, r)
	}))
	app.Mount("GET /media/instrument-hit", http.HandlerFunc(s.instrumentMedia))
	app.Mount("GET /media/instrument", http.HandlerFunc(s.instrumentMedia))
	app.Mount("GET /media/sample-pack", http.HandlerFunc(s.samplePackMedia))
	app.Mount("GET /__workspace", http.HandlerFunc(s.workspaceProjection))
	app.Mount("GET /__studio/regions", http.HandlerFunc(s.serveShellRegions))
	app.Mount("GET "+desktopLayoutPath, http.HandlerFunc(s.serveDesktopLayouts))
	app.Mount("POST "+desktopLayoutPath, http.HandlerFunc(s.serveDesktopLayouts))
	app.Mount("GET /studio-startup.js", http.HandlerFunc(serveStartupScript))
	app.Mount("GET /studio.css", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(ui.CSS)
	}))
	// GoSX loads this companion for CodeIntelligence forms. Studio only
	// serves Cicada scores and supplies its own viewport-aware provider.
	app.Mount("GET /editor/code-intelligence.js", http.HandlerFunc(serveScoreHighlights))
	app.Mount("/editor/", http.StripPrefix("/editor/", editor.AssetHandler()))
	app.Mount("GET "+StudioWorkletPrefix, http.StripPrefix(StudioWorkletPrefix, worklet.Handler()))
	app.Mount("GET "+StudioKernelWASMURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyBackendStream(w, r, b)
	}))
	app.Mount("GET /api/audio/image", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyBackendStream(w, r, b)
	}))
	app.Mount("POST /api/transport/browser-audio", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyBackendStream(w, r, b)
	}))
	app.Mount("GET /__browser/plan", http.HandlerFunc(s.serveBrowserPlan))
	app.Mount("GET /api/browser/v1/plan", http.HandlerFunc(s.serveBrowserPlan))
	app.Mount("POST /__browser/session", http.HandlerFunc(s.serveBrowserSession))
	app.Mount("POST /__browser/preview", http.HandlerFunc(s.serveBrowserPreview))
	app.Mount("POST /__code/analysis", http.HandlerFunc(codeAnalysis))
	app.Mount("GET /media/takes/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", strings.TrimSuffix(r.PathValue("id"), ".wav"))
		s.takeAudio(w, r)
	}))
	app.Mount("GET /media/exports/{id}", http.HandlerFunc(s.exportAudio))
	app.Mount("GET /media/midi-exports/{id}", http.HandlerFunc(s.exportMIDI))
	app.Mount("GET /media/stem-exports/{id}", http.HandlerFunc(s.exportStems))
	app.Mount("GET /media/transcription", http.HandlerFunc(s.transcriptionAudio))
	app.Mount("GET /api/export", http.HandlerFunc(s.exportStatus))
	app.Mount("GET /api/export/midi", http.HandlerFunc(s.midiExportStatus))
	app.Mount("GET /api/export/stems", http.HandlerFunc(s.stemsExportStatus))
	app.Mount("GET /api/takes/{id}/waveform", http.HandlerFunc(s.vocalWaveform))
	s.mountPluginRoutes(app)
	s.mountWingbeat(app)
	for _, path := range []string{"/api/automation/recording", "/api/state", "/api/revision", "/api/transport", "/api/meters", "/api/audio/config", "/api/takes", "/api/capture", "/api/history", "/api/params", "/api/sampler", "/api/create/starters", "/api/health", "/api/audio/calibrate"} {
		app.Mount("GET "+path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			var data json.RawMessage
			target := path
			if path == "/api/sampler" && r.URL.Query().Get("receipt") == "1" {
				target += "?receipt=1"
			}
			if err := b.call(r.Context(), http.MethodGet, target, nil, &data); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
		}))
	}
	return &workspaceHandler{Handler: app.Build(), startupPath: startupPath, spool: s.spool}, nil
}

func (s *studioApp) page(ctx *server.Context) gosx.Node {
	body, view := s.workspaceContent(ctx)
	return s.reactiveWorkspace(ctx, view, body)
}

// loadWorkspace opens the editing session and reads the workspace for a page.
// When ok is false the node is the complete page body, because the app is unavailable. The panel
// name selects the code file and draft restoration only for "code". When saved
// is not nil it receives the same read before those changes.
func (s *studioApp) loadWorkspace(ctx *server.Context, panel string, saved *workspace) (workspace, ui.ShellProps, gosx.Node, bool) {
	ctx.NoStore()
	// GoSX's managed navigation has its own page cache. HTTP no-store alone
	// cannot invalidate an already visited panel after a score mutation.
	ctx.AddHead(gosx.El("meta", gosx.Attrs(gosx.Attr("name", "gosx-page-cache"), gosx.Attr("content", "no-store"))))
	if s.backend == nil {
		return workspace{}, ui.ShellProps{}, gosx.El("p", gosx.Text("Open a score with cicada studio to start the workspace.")), false
	}
	// Studio is an editing session. GoSX leaves anonymous reads cookie-free;
	// establish state before requesting the CSRF token used by every action.
	if store := session.Current(ctx.Request); store != nil {
		store.Set("workspace", true)
		if store.String("workspace-owner") == "" {
			store.Set("workspace-owner", rand.Text())
		}
	}
	if s.collaboration != nil {
		s.collaboration.member(ctx.Request, true)
	}
	ctx.SetLanguage("en")
	ctx.AddHead(server.Stylesheet("/studio.css"))
	var view workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &view); err != nil {
		ctx.SetStatus(http.StatusServiceUnavailable)
		return workspace{}, ui.ShellProps{}, ui.Panel(ui.PanelProps{ID: "workspace", Title: "Studio unavailable", Description: err.Error()}), false
	}
	view.mixer = sync.OnceValues(func() (mixerState, error) {
		var mixer mixerState
		err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/mixer", nil, &mixer)
		return mixer, err
	})
	if saved != nil {
		// The unmodified snapshot, taken before any file selection or draft
		// restoration, for panels that must match the saved project.
		*saved = view
		saved.DiskSource, saved.DiskRevision = saved.Source, saved.Revision
	}
	if panel == "code" {
		selected := ctx.Request.URL.Query().Get("file")
		for _, file := range view.Files {
			if selected == file.Name || selected == "" && view.File == "" {
				view.File, view.Source, view.FileRevision, view.Filename = file.Name, file.Source, file.Revision, file.Name
				if selected != "" {
					break
				}
			}
		}
	}
	props := ui.ShellProps{Title: view.Filename, Filename: view.Filename, Message: view.Error, HasMessage: view.Error != ""}
	view.DiskSource, view.DiskRevision = view.Source, view.Revision
	if view.FileRevision != "" {
		view.DiskRevision = view.FileRevision
	}
	if view.Project != nil {
		props.Title = view.Project.Title
		props.Tempo = strconv.FormatFloat(float64(view.Project.TempoMilli)/1000, 'f', -1, 64)
		props.Key = view.Project.Key.Scale
		if int(view.Project.Key.Root) < len(phraseKeys) {
			props.Key = strings.ToUpper(phraseKeys[view.Project.Key.Root]) + " " + props.Key
		}
		if !props.HasMessage {
			props.Message, props.HasMessage = meterNotice(view.Project.Meter)
		}
	}
	ctx.SetMetadata(server.Metadata{Title: server.Title{Absolute: props.Title + " · Cicada Studio"}})
	for _, entry := range session.FlashValues(ctx.Request)["score-tool"] {
		if message, ok := entry.(string); ok {
			props.Message, props.HasMessage = message, true
		}
	}
	for name, state := range action.States(ctx.Request) {
		if state.Message() != "" {
			props.Message = state.Message()
			props.HasMessage = true
		}
		if name == "source" && !state.OK() {
			if saved, ok := s.draft(state.Value("draft"), workspaceOwner(ctx.Request)); ok && saved.File == view.File {
				view.Source, view.FileRevision = saved.Source, saved.Revision
			}
		}
	}
	if panel == "code" {
		// A copy that holds the file's text is not shown: as a draft it would
		// mark the editor unsaved and pin its file revision, so the editor
		// would stop following saves, Undo and Redo.
		saved, copies, err := s.sourceDraft(ctx.Request, view.File, view.DiskSource)
		view.SourceCopies = copies
		if err != nil {
			view.RecoveryError = "Code recovery could not be read. Its files are retained: " + err.Error()
		}
		if saved.Kind == "source" {
			if saved.RecoveryError != "" {
				view.RecoveryError = "A recovery copy could not be kept on disk. Keep this window open: " + saved.RecoveryError
			}
			view.Source, view.FileRevision = saved.Source, saved.Revision
			view.HasDraft = true
			view.SourceDraft = saved
			if !props.HasMessage {
				props.Message, props.HasMessage = "Unsaved score draft restored. Check or save it to continue.", true
			}
		}
	}
	return view, props, gosx.Node{}, true
}

func (s *studioApp) workspaceContent(ctx *server.Context) (gosx.Node, workspace) {
	panel := ctx.Request.URL.Query().Get("panel")
	if panel == "" {
		panel = "session"
	}
	view, props, unavailable, ok := s.loadWorkspace(ctx, panel, nil)
	if !ok {
		return unavailable, workspace{}
	}
	csrf := session.Token(ctx.Request)
	var state transport
	_ = s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/transport", nil, &state)
	var meters gosx.Node = gosx.Fragment()
	if runtimeRoot() != "" && panel == "mixer" {
		meters = gosx.El("section", gosx.Attrs(gosx.Attr("aria-label", "Master loudness")), meterEngine(ctx, engine.Config{Name: "CicadaMeters", Kind: engine.KindSurface, MountID: "cicada-meters", Runtime: engine.RuntimeGoWASM, Capabilities: []engine.Capability{engine.CapCanvas, engine.CapFetch}, RequiredCapabilities: []engine.Capability{engine.CapCanvas, engine.CapWASM, engine.CapFetch}}, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Live output meters require browser WASM and canvas support."))), s.form(view, csrf, "mixer", "loudness-reset", submit("", "", "Reset live loudness")))
	}
	return ui.Shell(props, s.toolbar(view, csrf, panel, state), s.navigation(panel), gosx.El("main", gosx.Attrs(gosx.Attr("id", "workspace")), meters, s.panel(ctx, view, csrf, panel))), view
}

func (s *studioApp) form(view workspace, csrf, panel, name string, children ...gosx.Node) gosx.Node {
	switch name {
	case "pattern", "take", "automation", "project", "mixer", "revert", "scene-rename", "scene-duplicate", "scene-add", "scene-delete", "track-delete", "song-convert", "pattern-rename", "bus-rename", "arrange-group",
		"instrument-build", "instrument-fit", "instrument", "clip", "toggle", "song", "source", "create-starter", "create-shape", "create-progression", "create-polish", "create-prompt":
		children = append([]gosx.Node{hidden("source_revision", view.SourceRevision), hidden("generation", view.Generation)}, children...)
	}
	return ui.Form(ui.FormProps{Action: "/__actions/" + name, CSRF: csrf, Revision: view.Revision, ReturnTo: "/?panel=" + panel, Class: "action-form"}, children...)
}
func hidden(name, value string) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", name), gosx.Attr("value", value)))
}
func submit(name, value, label string) gosx.Node {
	return gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", name), gosx.Attr("value", value)), gosx.Text(label))
}

func (s *studioApp) toolbar(view workspace, csrf, panel string, t transport) gosx.Node {
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "toolbar")),
		s.form(view, csrf, panel, "transport", submit("action", "play", "Play"), submit("action", "pause", "Pause"), submit("action", "stop", "Stop"), submit("action", "home", "Return to start")),
		s.form(view, csrf, panel, "undo", hidden("source_revision", view.SourceRevision), hidden("generation", view.Generation), hidden("file", view.File), hidden("fileRevision", view.FileRevision), submit("", "", "Undo")), s.form(view, csrf, panel, "redo", hidden("source_revision", view.SourceRevision), hidden("generation", view.Generation), hidden("file", view.File), hidden("fileRevision", view.FileRevision), submit("", "", "Redo")),
		ui.Position(ui.TransportProps{Playing: t.Playing, Bar: t.Bar, Step: t.Step, Backend: t.Backend, Error: t.Error, Listening: t.Listening}),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "transport-capture-hint"), gosx.Attr("data-transport-capture-hint", ""), gosx.BoolAttr("hidden")), gosx.Text("Recording in progress. Stop saves your take; finish it before changing playback.")),
	)
}

func (s *studioApp) navigation(panel string) gosx.Node {
	var links []gosx.Node
	for _, item := range []struct{ key, label string }{{"session", "Session"}, {"patterns", "Patterns"}, {"sampler", "Sampler"}, {"generator", "Generate"}, {"live", "Live"}, {"mixer", "Mixer"}, {"instruments", "Instruments"}, {"code", "Score"}, {"collaboration", "Collaborate"}, {"takes", "Takes"}, {"history", "History"}, {"audio", "Audio"}, {"export", "Export"}} {
		attrs := gosx.Attrs(gosx.Attr("href", "/?panel="+item.key))
		if panel == item.key {
			attrs = append(attrs, gosx.Attr("aria-current", "page"))
		}
		links = append(links, gosx.El("a", attrs, gosx.Text(item.label)))
	}
	return gosx.El("nav", gosx.Attrs(gosx.Attr("class", "nav"), gosx.Attr("aria-label", "Workspace")), gosx.Fragment(links...))
}

func failure(err error) gosx.Node {
	return gosx.El("p", gosx.Attrs(gosx.Attr("class", "error"), gosx.Attr("role", "alert")), gosx.Text(fmt.Sprint(err)))
}
