package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/rendercheck"
	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/modalfit"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/studiohttp"
	"m31labs.dev/cicada/lsp"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/patternmachine"
	"m31labs.dev/cicada/project"
)

type studio struct {
	automationRecording   *studioAutomationRecording
	recordingPreview      string
	recordedSampled       string
	recordedModeled       string
	captureInstrument     bool
	transcribing          bool
	recordedModels        map[string]modalfit.Model
	recordedInstruments   map[string]*recording.Pack
	takes                 *takejournal.Store
	pendingCaptureReceipt *captureReceipt
	captureElastic        *bool
	captureID             string
	captureRecorder       *capture.Recorder
	vocalLoop             *vocalLoopCapture
	vocalWaveforms        vocalWaveformCache
	clipTiming            clipTimingCache
	fileSessions          map[string]*studio
	path                  string
	mu                    sync.Mutex
	pubLockHeld           bool
	midiPortsMu           sync.Mutex
	lastGoodSource        []byte
	lastGoodProject       *project.Project
	compileCache          *studioCompileCache
	// kept is the compiled state of the score as the edit service last read
	// or wrote it, kept between edits and workspace reads. A route uses it
	// only while it holds exactly the project on disk (keptState); s.mu
	// guards it.
	kept             *project.State
	transport        *studioTransport
	history          *studioHistory
	wingbeat         wingbeatStudio
	exports          *studioExportController
	midiExport       studioMIDIExportController
	stemsExport      studioStemsExportController
	liveControls     studioLiveControls
	liveParamCache   atomic.Pointer[studioLiveParamSnapshot]
	nativeMIDI       studioMIDIInput
	browserAudio     bool
	browserSnapshots browserSnapshotCache
	browserCommands  *browserCommandChannel
	sessionID        string
	live             *studioLive
	renderCheck      edits.RenderCheck // caches song-to-arrange renders by source revision
	samplerUndo      []padsampler.Bank
	proposals        map[string]stagedProposal
	previewProposal  string
	afterStage       func() // Test seam: nil in production; see commitMutationLocked.

	// filePaths maps a project file's name to its studioFileLocation for
	// fileRevision, which takes no lock; a name is checked once.
	filePaths sync.Map
}

// applyStudioResidentPCM takes --max-resident-pcm out of Studio's arguments and
// makes it, or CICADA_MAX_RESIDENT_PCM, the default cap of the process. Studio
// compiles in too many places to hand each one a cap, so its play, render and
// export paths all build their sampler-pack tally from the default.
func applyStudioResidentPCM(args []string) ([]string, error) {
	rest, limit, err := parseMaxResidentPCM(args)
	if err != nil {
		return nil, err
	}
	if err = instrumentpack.SetDefaultMaxResidentPCM(limit); err != nil {
		return nil, err
	}
	return rest, nil
}

const studioUsage = "usage: cicada studio [score.cicada] [--listen 127.0.0.1:port] [--audio tymbal|oto|null|browser] [--lsp-stdio] [--max-resident-pcm <size>]"

func studioCommand(args []string) (result error) {
	args, backendName, browserAudio, err := selectStudioAudio(args)
	if err != nil {
		return err
	}
	restoreThreads := raiseAudioProcessThreads(backendName)
	defer restoreThreads()
	if args, err = applyStudioResidentPCM(args); err != nil {
		return err
	}
	path, address := "main.cicada", "127.0.0.1:0"
	seenPath := false
	lspStdio := false
	serviceOnly := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--service" {
			serviceOnly = true
			continue
		}
		if args[i] == "--lsp-stdio" {
			lspStdio = true
			continue
		}
		if args[i] == "--listen" {
			if i+1 >= len(args) {
				return fmt.Errorf("%s", studioUsage)
			}
			address = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") || seenPath {
			return fmt.Errorf("%s", studioUsage)
		}
		path = args[i]
		seenPath = true
	}
	if filepath.Ext(path) != ".cicada" {
		return fmt.Errorf("studio needs a .cicada score")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return fmt.Errorf("studio listen address must be loopback host:port")
	}
	frontAddress := address
	workstationPath := ""
	if !serviceOnly {
		workstationPath, err = findStudioWorkstation()
		if err != nil {
			return err
		}
		address = "127.0.0.1:0"
	}
	studio, err := newStudioWithInvalid(path, lspStdio)
	if err != nil {
		return err
	}
	studio.browserAudio = browserAudio
	studio.live.begin(studio.path, studioRevision(studio.lastGoodSource), nil)
	defer func() {
		if err := studio.shutdown(); err != nil {
			fmt.Fprintln(os.Stderr, "Cicada take recovery:", err)
		}
	}()
	// Runs before the shutdown above: an error on any path after begin is an
	// "error" exit; "signal" is only for a signal (see the select below).
	defer func() {
		if result != nil {
			studio.live.setExit("error")
		}
	}()
	var stoppedByEditor atomic.Bool
	if err := studio.transport.initializeAudio(backendName); err != nil {
		fmt.Fprintln(os.Stderr, "Cicada audio setup:", err)
	}
	studio.resumeRacks(context.Background())
	var handler, domain http.Handler
	var serviceToken string
	if serviceOnly {
		handler = studio.routes()
	} else {
		domain = studio.domainRoutes()
		handler = withBrowserChildIdentity(domain)
		handler, serviceToken, err = privateStudioService(handler)
		if err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	if !serviceOnly && os.Getenv("CICADA_STUDIO_AGENT") != "off" {
		linked, unlink, linkErr := serveStudioAgent(studio.path, listener.Addr(), handler, domain)
		if linkErr != nil {
			fmt.Fprintln(os.Stderr, "Cicada Studio agent connection disabled:", linkErr)
		} else {
			defer unlink()
			handler = linked
		}
	}
	if err := rememberSoundpackSong(studio.path); err != nil {
		fmt.Fprintln(os.Stderr, "Cicada soundpack usage:", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := studiohttp.New(ctx, handler)
	if lspStdio {
		// Stdout is the LSP wire in this mode. The extension reads the Studio
		// address from stderr and shows the same views as the browser frame.
		go func() {
			if err := lsp.Serve(os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "Cicada LSP:", err)
			}
			stoppedByEditor.Store(true) // the editor closed the pipe: not a signal
			stop()
		}()
	}
	go studio.watchHistory(ctx)
	go studio.watchLiveInputs(ctx)
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	var appFinished <-chan error
	if !serviceOnly {
		output := io.Writer(os.Stdout)
		if lspStdio {
			output = os.Stderr
		}
		stateDir, stateErr := studioWorkstationStateDir(studio.path)
		if stateErr != nil {
			_ = server.Close()
			return stateErr
		}
		cancelApp, done, launchErr := launchStudioWorkstation(workstationPath, "http://"+listener.Addr().String(), frontAddress, serviceToken, stateDir, output)
		if launchErr != nil {
			_ = server.Close()
			return launchErr
		}
		defer cancelApp()
		appFinished = done
	}
	addressLine := fmt.Sprintf("Cicada Studio: http://%s/\n", listener.Addr().String())
	if serviceOnly && lspStdio {
		fmt.Fprint(os.Stderr, addressLine)
	} else if serviceOnly {
		fmt.Print(addressLine)
	}
	select {
	case err = <-finished:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		if !stoppedByEditor.Load() {
			studio.live.setExit("signal")
		}
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	case err := <-appFinished:
		stop() // Cancel native input streams before waiting for HTTP shutdown.
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
		return err
	}
}

func studioHandler(path string) (http.Handler, error) {
	s, err := newStudio(path)
	if err != nil {
		return nil, err
	}
	return s.routes(), nil
}

func newStudio(path string) (*studio, error) {
	return newStudioWithInvalid(path, false)
}

func newStudioWithInvalid(path string, allowInvalid bool) (*studio, error) {
	target, err := filetarget.Resolve(path, filetarget.Existing)
	if err != nil {
		return nil, err
	}
	absolute := target.Logical
	s := &studio{path: absolute, sessionID: newStudioSessionID(), renderCheck: rendercheck.Cached(absolute, rendercheck.New(absolute))}
	opened := false
	defer func() {
		if !opened && s.takes != nil {
			s.takes.Close()
		}
	}()
	if err = s.recoverTakesOnOpen(); err != nil {
		return nil, err
	}
	source, err := os.ReadFile(absolute)
	if err != nil {
		return nil, err
	}
	p, err := compileStudioSource(absolute, source)
	if err != nil && !allowInvalid {
		return nil, err
	}
	history := newStudioHistory(source)
	transport := newStudioTransport(absolute)
	transport.history = history
	s.live = newStudioLive("studio", s.sessionID, runlog.Options{})
	s.live.history, transport.live, s.live.reader = history, s.live, transport.liveReading
	s.lastGoodSource, s.lastGoodProject, s.transport, s.history, s.exports = bytes.Clone(source), p, transport, history, newStudioExportController()
	opened = true
	return s, nil
}

func (s *studio) playingRevision() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return studioRevision(s.lastGoodSource)
}

func (s *studio) routes() http.Handler {
	return s.studioRoutes(true)
}

// Production GoSX uses only native domain commands. The original browser host
// remains reachable only through the explicit --service qualification mode.
func (s *studio) domainRoutes() http.Handler {
	return s.studioRoutes(false)
}

func (s *studio) studioRoutes(qualification bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/workspace", s.workspace)
	mux.HandleFunc("GET /api/write-receipts/{request_id}", s.writeReceipt)
	mux.HandleFunc("GET /api/midi/ports", s.midiPorts)
	mux.HandleFunc("POST /api/midi/ports", s.setMIDIPort)
	mux.HandleFunc("GET /api/files", s.projectFiles)
	mux.HandleFunc("POST /api/files/check", s.checkDraft)
	mux.HandleFunc("GET /api/files/revision", s.fileRevision)
	mux.HandleFunc("GET /api/revision", s.projectRevision)
	mux.HandleFunc("POST /api/files", s.admitStudioWrite("files", s.editFile))
	mux.HandleFunc("GET /api/meters", s.meters)
	mux.HandleFunc("GET /api/takes", s.takeState)
	mux.HandleFunc("GET /api/takes/{id}/waveform", s.takeWaveform)
	mux.HandleFunc("GET /api/capture", s.captureState)
	mux.HandleFunc("POST /api/takes", s.admitStudioWrite("takes", s.takeCommand))
	mux.HandleFunc("POST /api/source", s.admitStudioWrite("source", s.replaceSource))
	mux.HandleFunc("POST /api/intents", s.admitStudioWrite("intents", s.intents))
	mux.HandleFunc("POST /api/proposals", s.stageProposal)
	mux.HandleFunc("POST /api/proposals/{id}/accept", s.admitStudioWrite("proposal-accept", s.acceptProposal))
	mux.HandleFunc("DELETE /api/proposals/{id}", s.discardProposal)
	mux.HandleFunc("GET /api/collaboration/store", s.collaborationStore)
	mux.HandleFunc("POST /api/collaboration/store", s.collaborationStore)
	mux.HandleFunc("POST /api/toggle", s.admitStudioWrite("toggle", s.toggleStep))
	mux.HandleFunc("POST /api/record", s.admitStudioWrite("record", s.recordTake))
	mux.HandleFunc("POST /api/instrument-record", s.instrumentRecord)
	mux.HandleFunc("POST /api/instrument-build", s.admitStudioWrite("instrument-build", s.buildRecorded))
	mux.HandleFunc("POST /api/instrument-capture", s.instrumentCapture)
	mux.HandleFunc("GET /api/instrument-state", s.instrumentState)
	mux.HandleFunc("GET /api/instrument-hit", s.instrumentHit)
	mux.HandleFunc("POST /api/transcribe", s.transcribe)
	mux.HandleFunc("GET /studio-transcribe.js", s.transcribeScript)
	mux.HandleFunc("POST /api/instrument-fit", s.admitStudioWrite("instrument-fit", s.instrumentFit))
	mux.HandleFunc("POST /api/instrument-audition", s.instrumentAudition)
	mux.HandleFunc("POST /api/instrument-draft/preview", s.previewInstrumentDraft)
	mux.HandleFunc("POST /api/instrument-draft/sample", s.generateInstrumentSample)
	mux.HandleFunc("POST /api/instrument-draft/soundpack", s.generateGraphSoundpack)
	mux.HandleFunc("POST /api/visual-sampler/sample", s.visualSample)
	mux.HandleFunc("GET /api/visual-sampler/map", s.visualMapSource)
	mux.HandleFunc("POST /api/visual-sampler/map", s.visualMapSeal)
	mux.HandleFunc("POST /api/visual-sampler/audition", s.visualMapAudition)
	mux.HandleFunc("POST /api/visual-sampler/rerender-graph", s.rerenderGraphSoundpack)
	mux.HandleFunc("POST /api/visual-sampler/extend-graph", s.expandGraphSoundpack)
	mux.HandleFunc("POST /api/visual-sampler/waveform", s.visualWaveform)
	mux.HandleFunc("POST /api/visual-sampler/export", s.exportVisualSoundpack)
	mux.HandleFunc("POST /api/visual-sampler/import", s.importVisualSoundpack)
	mux.HandleFunc("GET /api/soundpack-library", s.listSoundpackLibrary)
	mux.HandleFunc("POST /api/soundpack-library/save", s.saveSoundpackToLibrary)
	mux.HandleFunc("POST /api/soundpack-library/prepare", s.prepareLibrarySoundpack)
	mux.HandleFunc("GET /api/soundpack-library/preview", s.previewLibrarySoundpack)
	mux.HandleFunc("GET /api/soundpack-library/usage", s.librarySoundpackUsage)
	mux.HandleFunc("POST /api/soundpack-library/upgrade", s.librarySoundpackUpgrade)
	mux.HandleFunc("POST /api/soundpack-library/audition", s.librarySoundpackAudition)
	mux.HandleFunc("POST /api/soundpack-library/manage", s.manageLibrarySoundpack)
	mux.HandleFunc("GET /api/studio-layouts", s.studioLayouts)
	mux.HandleFunc("POST /api/studio-layouts", s.studioLayouts)
	mux.HandleFunc("POST /api/sound-preview", s.soundPreview)
	mux.HandleFunc("POST /api/production/preview", s.productionPreview)
	mux.HandleFunc("GET /assets/recorded/{pack}/{file}", s.instrumentPackAsset)
	mux.HandleFunc("GET /studio-instrument-record.js", s.instrumentRecordScript)
	mux.HandleFunc("POST /api/live", s.liveControl)
	mux.HandleFunc("GET /api/live", s.liveSocket)
	mux.HandleFunc("POST /api/midi/input", s.midiInput)
	mux.HandleFunc("POST /api/loudness/reset", s.resetLiveLoudness)
	mux.HandleFunc("POST /api/song", s.admitStudioWrite("song", s.editSong))
	mux.HandleFunc("POST /api/arrange", s.admitStudioWrite("arrange", s.editArrangement))
	mux.HandleFunc("POST /api/pattern", s.admitStudioWrite("pattern", s.editPattern))
	mux.HandleFunc("POST /api/project", s.admitStudioWrite("project", s.editProject))
	mux.HandleFunc("GET /api/clip/transients", s.clipTransients)
	mux.HandleFunc("POST /api/clip/preview", s.clipPreview)
	mux.HandleFunc("POST /api/clip", s.admitStudioWrite("clip", s.editClip))
	mux.HandleFunc("GET /api/sampler", s.samplerState)
	mux.HandleFunc("POST /api/sampler", s.admitStudioWrite("sampler", s.samplerCommand))
	mux.HandleFunc("POST /api/sampler/import", s.samplerImport)
	mux.HandleFunc("GET /api/sampler/sound/{id}", s.samplerSound)
	mux.HandleFunc("POST /api/automation", s.admitStudioWrite("automation", s.editAutomation))
	mux.HandleFunc("GET /api/wingbeat", s.wingbeatStatus)
	mux.HandleFunc("POST /api/wingbeat", s.wingbeatControl)
	mux.HandleFunc("GET /api/wingbeat/frame", s.wingbeatFrame)
	mux.HandleFunc("GET /api/wingbeat/movie/{id}", s.wingbeatMovie)
	mux.HandleFunc("POST /api/sound", s.soundCommand)
	mux.HandleFunc("GET /api/automation/recording", s.automationRecordingState)
	mux.HandleFunc("POST /api/automation/recording", s.admitStudioWrite("automation-recording", s.automationRecordingCommand))
	mux.HandleFunc("POST /api/instrument", s.admitStudioWrite("instrument", s.editInstrument))
	mux.HandleFunc("POST /api/instrument-pack/download", s.downloadInstrumentPack)
	mux.HandleFunc("GET /api/instrument-pack/preview", s.samplePackPreview)
	mux.HandleFunc("POST /api/instrument-pack/import-sfz", s.importSFZPack)
	mux.HandleFunc("POST /api/instrument-pack/prepare-acoustic", s.prepareAcousticPack)
	mux.HandleFunc("POST /api/arrange/place-audio", s.placeSongAudio)
	mux.HandleFunc("POST /api/undo", s.admitStudioWrite("undo", s.undo))
	mux.HandleFunc("POST /api/redo", s.admitStudioWrite("redo", s.redo))
	mux.HandleFunc("POST /api/history/{id}/revert", s.admitStudioWrite("revert", s.revertHistory))
	mux.HandleFunc("GET /api/mixer", s.mixerState)
	mux.HandleFunc("POST /api/mixer", s.admitStudioWrite("mixer", s.editMixer))
	mux.HandleFunc("POST /api/transport", s.browserAwareTransportCommand)
	mux.HandleFunc("GET /api/transport", s.browserAwareTransportState)
	mux.HandleFunc("POST /api/transport/browser-audio", s.browserAudioStatus)
	mux.HandleFunc("GET /api/params", s.params)
	mux.HandleFunc("GET /api/audio/config", s.browserAwareAudioConfig)
	mux.HandleFunc("POST /api/audio/config", s.browserAwareAudioConfig)
	mux.HandleFunc("GET /api/audio/calibrate", s.audioCalibrateGet)
	mux.HandleFunc("POST /api/audio/calibrate", s.audioCalibratePost)
	mux.HandleFunc("GET /api/audio/image", s.browserAudioImage)
	// The browser plan is mounted only on the private domain mux until the
	// service switch; the qualification mux keeps serving the image alone.
	if !qualification {
		mux.HandleFunc("GET /api/browser/v1/plan", s.browserPlanHandler)
		mux.HandleFunc("POST /api/browser/v1/command", s.browserCommandHandler)
		mux.HandleFunc("GET /api/browser/v1/status", s.browserCommandStatusHandler)
		mux.HandleFunc("POST /api/browser/v1/session", s.browserSessionHandler)
	}
	mux.HandleFunc("GET /_gosx/audio/cicada-kernel.wasm", s.browserKernelWASM)
	mux.HandleFunc("GET /api/export", s.exportStatus)
	mux.HandleFunc("GET /api/export/file/{id}", s.exportFile)
	mux.HandleFunc("POST /api/export", s.startExport)
	mux.HandleFunc("GET /api/export/midi", s.midiExportStatus)
	mux.HandleFunc("POST /api/export/midi", s.prepareMIDIExport)
	mux.HandleFunc("GET /api/export/midi/file/{id}", s.midiExportFile)
	mux.HandleFunc("GET /api/export/stems", s.stemsExportStatus)
	mux.HandleFunc("POST /api/export/stems", s.startStemsExport)
	mux.HandleFunc("GET /api/export/stems/file/{id}", s.stemsExportFile)
	mux.HandleFunc("GET /api/history", s.historyState)
	mux.HandleFunc("GET /api/health", s.healthState)
	mux.HandleFunc("GET /api/library", s.libraryState)
	mux.HandleFunc("POST /api/library/preview", s.libraryPreview)
	mux.HandleFunc("POST /api/library/insert", s.admitStudioWrite("library-insert", s.libraryInsert))
	mux.HandleFunc("POST /api/library/save", s.admitStudioWrite("library-save", s.librarySavePreset))
	mux.HandleFunc("GET /api/create/starters", s.listCreateStarters)
	mux.HandleFunc("POST /api/create/starter", s.admitStudioWrite("create-starter", s.applyCreateStarter))
	mux.HandleFunc("POST /api/create/shape", s.admitStudioWrite("create-shape", s.shapeTrackSound))
	mux.HandleFunc("POST /api/create/progression", s.admitStudioWrite("create-progression", s.buildCreateProgression))
	mux.HandleFunc("POST /api/create/polish", s.admitStudioWrite("create-polish", s.polishMix))
	mux.HandleFunc("POST /api/create/prompt", s.admitStudioWrite("create-prompt", s.runCreatePrompt))
	mux.HandleFunc("GET /api/plugins", s.pluginsState)
	mux.HandleFunc("POST /api/plugins/inspect", s.pluginsInspect)
	mux.HandleFunc("POST /api/plugins/freeze", s.admitStudioWrite("plugin-freeze", s.pluginsFreeze))
	mux.HandleFunc("POST /api/plugins/unfreeze", s.admitStudioWrite("plugin-unfreeze", s.pluginsUnfreeze))
	mux.HandleFunc("POST /api/plugins/preview", s.pluginsPreview)
	mux.HandleFunc("GET /studio-library.js", s.libraryScript)
	if qualification {
		mux.HandleFunc("GET /", s.page)
		mux.HandleFunc("GET /api/transport/ws", s.transportSocket)
		mux.HandleFunc("GET /api/audio/ws", s.audioSocket)
		mux.HandleFunc("GET /studio-workspace.js", s.workspaceScript)
		mux.HandleFunc("GET /studio-audio.js", s.audioScript)
		mux.HandleFunc("GET /studio-audio-devices.js", s.audioDeviceScript)
		mux.HandleFunc("GET /studio-midi.js", s.midiScript)
		mux.HandleFunc("GET /studio-live.js", s.liveScript)
		mux.HandleFunc("GET /studio-master.js", s.masterScript)
		mux.HandleFunc("GET /studio-mix.js", s.mixScript)
		mux.HandleFunc("GET /api/kernel-image", s.kernelImage)
		mux.HandleFunc("GET /api/kernel.wasm", s.kernelWASM)
		mux.HandleFunc("GET /audio/cicada-processor.js", s.processorAsset)
		mux.HandleFunc("GET /audio/cicada-client.js", s.clientAsset)
		mux.HandleFunc("GET /audio/cicada-capture.js", s.captureAdapterAsset)
		mux.HandleFunc("GET /audio/cicada-capture-processor.js", s.captureProcessorAsset)
		mux.HandleFunc("GET /audio/cicada-capture-worker.js", s.captureWorkerAsset)
		mux.HandleFunc("GET /audio/cicada-capture-client.js", s.captureClientAsset)
		mux.HandleFunc("GET /studio-capture.js", s.captureUIScript)
		mux.HandleFunc("GET /studio-history.js", s.historyScript)
	}
	if s.live == nil { // a studio built by hand, as in a test
		s.live = newStudioLive("studio", s.sessionID, runlog.Options{})
		s.live.history = s.history
		if s.transport != nil && s.transport.live == nil {
			s.transport.live = s.live
			s.live.reader = s.transport.liveReading
		}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !studioLoopbackHost(r.Host) {
			http.Error(w, "Studio requires a loopback host", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
	return s.live.requests.wrap(handler)
}

func studioLoopbackHost(address string) bool {
	host := address
	if strings.Contains(address, ":") {
		var err error
		host, _, err = net.SplitHostPort(address)
		if err != nil {
			return false
		}
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func studioRevision(source []byte) string { return edits.Revision(source) }

// newStudioSessionID names one Studio process in the edit log.
func newStudioSessionID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "session"
	}
	return hex.EncodeToString(raw[:])
}

func (s *studio) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	source, err := os.ReadFile(s.path)
	sourceRevision := ""
	if err == nil {
		state := s.transport.snapshot()
		bar, step := historyPosition(state)
		s.history.observe(source, bar, step)
		if p, sources, parseErr := compileStudioSourceSnapshot(s.path, source, nil); parseErr == nil {
			sourceRevision = sources.ScoreRevision()
			s.lastGoodSource, s.lastGoodProject = bytes.Clone(source), p
		}
	}
	goodSource, p := bytes.Clone(s.lastGoodSource), s.lastGoodProject
	s.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if p == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, studioWaitingPage)
		return
	}
	var page bytes.Buffer
	if err := writeScorePage(&page, p, string(goodSource), filepath.Base(s.path), true, studioRevision(goodSource), sourceRevision, readGenerationBestEffort(s.path)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(page.Bytes())
}

func (s *studio) state(w http.ResponseWriter, r *http.Request) {
	s.observeHistory()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := studioRecoveryConflict(s.path); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	sourceRevision, parseErr := s.stateRevision(source)
	response := map[string]any{"revision": studioRevision(source), "source": string(source), "valid": parseErr == nil, "source_revision": sourceRevision, "generation": readGenerationBestEffort(s.path)}
	if parseErr != nil {
		response["error"] = parseErr.Error()
	}
	if s.lastGoodSource != nil {
		// The score the engine is playing; it stays put while the file on disk is invalid.
		response["playingRevision"] = studioRevision(s.lastGoodSource)
	}
	studioJSON(w, http.StatusOK, response)
}

type studioEdit struct {
	admission                 *writeAdmission
	recordedTake              bool // Set by the record route; arms the playback handoff after the commit.
	historyFiles              []studioAuxiliaryFile
	Hits                      []int                          `json:"hits,omitempty"`
	File                      string                         `json:"file,omitempty"`
	Capture                   *studioBrowserTake             `json:"capture,omitempty"`
	Sample                    *studioSampleRequest           `json:"sample,omitempty"`
	TakeID                    string                         `json:"takeId,omitempty"`
	Recording                 *studioRecordingSettings       `json:"recording,omitempty"`
	Scene                     string                         `json:"scene,omitempty"`
	Revision                  string                         `json:"revision"`
	SourceRevision            string                         `json:"source_revision,omitempty"`
	RequestID                 string                         `json:"request_id,omitempty"`
	Generation                string                         `json:"generation,omitempty"`
	ProtectTrackIdentities    bool                           `json:"protect_track_identities,omitempty"`
	Label                     string                         `json:"label,omitempty"`
	Author                    string                         `json:"author,omitempty"`
	Session                   string                         `json:"session,omitempty"`
	Action                    string                         `json:"action,omitempty"`
	Index                     int                            `json:"index,omitempty"`
	Target                    int                            `json:"target,omitempty"`
	Bars                      int                            `json:"bars,omitempty"`
	Source                    string                         `json:"source"`
	Pattern                   string                         `json:"pattern"`
	Track                     string                         `json:"track,omitempty"`
	Count                     int                            `json:"count,omitempty"`
	Take                      []studioTakeNote               `json:"take,omitempty"`
	Recordings                []studioTakeRecording          `json:"recordings,omitempty"`
	Timing                    string                         `json:"timing,omitempty"`
	PatternCount              int                            `json:"patternCount,omitempty"`
	Lane                      string                         `json:"lane"`
	Step                      int                            `json:"step"`
	Pitch                     *int                           `json:"pitch,omitempty"`
	Modifier                  string                         `json:"modifier,omitempty"`
	Path                      string                         `json:"path,omitempty"`
	Item                      string                         `json:"item,omitempty"`
	Name                      string                         `json:"name,omitempty"`
	Bus                       string                         `json:"bus,omitempty"`
	Out                       string                         `json:"out,omitempty"`
	Level                     json.RawMessage                `json:"level,omitempty"`
	Mode                      string                         `json:"mode,omitempty"`
	Rate                      int                            `json:"rate,omitempty"`
	Value                     json.RawMessage                `json:"value,omitempty"`
	ConfirmUpgrade            bool                           `json:"confirmUpgrade,omitempty"`
	AcceptChanges             bool                           `json:"acceptChanges,omitempty"` // a library insert that changes what a track plays, accepted after the page showed it
	Cascade                   bool                           `json:"cascade,omitempty"`
	Reseed                    bool                           `json:"reseed,omitempty"`
	Revisions                 []edits.FileRevision           `json:"revisions,omitempty"` // the other files' revisions the request was made against
	WarpMap                   string                         `json:"warpMap,omitempty"`
	WarpPlacement             string                         `json:"warpPlacement,omitempty"`
	WarpLink                  []string                       `json:"warpLink,omitempty"`
	ClipSettings              *studioClipSettings            `json:"clipSettings,omitempty"`
	Placement                 *studioPlaceSettings           `json:"placement,omitempty"`
	Tempo                     *edits.SetArrangementTempo     `json:"tempo,omitempty"`
	Metadata                  *studioProjectSettings         `json:"metadata,omitempty"`
	Range                     *studioPatternRange            `json:"range,omitempty"`
	Length                    int                            `json:"length,omitempty"`
	Settings                  *studioPatternSettings         `json:"settings,omitempty"`
	MIDIFX                    *edits.SetPatternMIDIFX        `json:"midiFX,omitempty"`
	PerformanceNote           *edits.SetPerformedNote        `json:"performanceNote,omitempty"`
	PerformanceExpression     *edits.SetPerformedExpression  `json:"performanceExpression,omitempty"`
	PerformanceExpressionDraw *edits.DrawPerformedExpression `json:"performanceExpressionDraw,omitempty"`
	PerformanceGroup          *edits.SetPerformanceGroup     `json:"performanceGroup,omitempty"`
	PerformanceBinding        *edits.BindPerformedGroup      `json:"performanceBinding,omitempty"`
	SharedExpression          *edits.SetSharedExpression     `json:"sharedExpression,omitempty"`
	PerformanceLength         int64                          `json:"performanceLength,omitempty"`
	PerformanceScale          *edits.ScalePerformance        `json:"performanceScale,omitempty"`
	PerformancePitch          *edits.ShapePerformancePitch   `json:"performancePitch,omitempty"`
	NoteEdit                  *studioStepEdit                `json:"noteEdit,omitempty"`
	Chord                     *edits.SetChord                `json:"chord,omitempty"`
	Notes                     *edits.EditNotes               `json:"notes,omitempty"`
	NewName                   string                         `json:"newName,omitempty"`
	Starter                   string                         `json:"starter,omitempty"`
	Machine                   *patternmachine.Recipe         `json:"machine,omitempty"`
	AmpDrive                  *float64                       `json:"ampDrive,omitempty"`
	AmpTone                   *float64                       `json:"ampTone,omitempty"`
	AmpOutput                 *float64                       `json:"ampOutput,omitempty"`
	AmpCabinet                *int                           `json:"ampCabinet,omitempty"`
}

func (s *studio) editSong(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequest(w, r)
	if !ok {
		return
	}
	if edit.Action != "move" && edit.Action != "bars" && edit.Action != "append" && edit.Action != "duplicate" && edit.Action != "delete" && edit.Action != "scene" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown arrangement action"})
		return
	}
	entity := edits.EntityID(fmt.Sprintf("song:%d", edit.Index))
	var intent edits.Intent
	switch edit.Action {
	case "move":
		intent = &edits.MoveSongEntry{Entity: entity, Target: edit.Target}
	case "bars":
		intent = &edits.SetSongBars{Entity: entity, Bars: edit.Bars}
	case "append":
		intent = &edits.AppendSongEntry{Scene: edit.Scene, Bars: edit.Bars}
	case "duplicate":
		intent = &edits.DuplicateSongEntry{Entity: entity}
	case "delete":
		intent = &edits.DeleteSongEntry{Entity: entity}
	case "scene":
		intent = &edits.SetSongScene{Entity: entity, Scene: edit.Scene}
	}
	edit.Label = studioEditLabel(edit)
	s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterAuto, nil)
}

func studioRequest(w http.ResponseWriter, r *http.Request) (studioEdit, bool) {
	return studioRequestLimit(w, r, 2<<20)
}

func studioRequestLimit(w http.ResponseWriter, r *http.Request, limit int64) (studioEdit, bool) {
	var edit studioEdit
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host != r.Host || parsed.Scheme != "http" {
			studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
			return edit, false
		}
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return edit, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&edit); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return edit, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one JSON request"})
		return edit, false
	}
	if edit.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return edit, false
	}
	return edit, true
}

func (s *studio) replaceSource(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequest(w, r)
	if !ok {
		return
	}
	edit.Label = studioEditLabel(edit)
	s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{&edits.ReplaceText{Source: edit.Source}}}, edits.ParamWriterAuto, nil)
}

func (s *studio) toggleStep(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequest(w, r)
	if !ok {
		return
	}
	if edit.Pitch != nil && edit.Modifier != "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "choose one grid edit per request"})
		return
	}
	entity := studioStepEntity(edit)
	var intent edits.Intent = &edits.ToggleStep{Entity: entity, Shared: "definition"}
	if edit.Pitch != nil {
		intent = &edits.SetPitch{Entity: entity, Pitch: *edit.Pitch, Shared: "definition"}
	} else if edit.Modifier != "" {
		if edit.Modifier == "ratchet" || edit.Modifier == "chance" {
			intent = &edits.CycleStep{Entity: entity, Field: edit.Modifier, Shared: "definition"}
		} else {
			intent = &edits.ToggleModifier{Entity: entity, Modifier: edit.Modifier, Shared: "definition"}
		}
	}
	edit.Label = studioEditLabel(edit)
	s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterAuto, nil)
}

type studioMutation struct {
	Source        []byte
	Response      map[string]any
	HistoryDetail string
	Files         []studioAuxiliaryFile
	// RenderChecked marks a mutation whose approval depends on rendered audio.
	// RenderIdentity is the input identity verified around those renders; the
	// commit tail compares it with the project under the commit lock, right
	// before the write, and refuses if it changed or is unavailable.
	RenderChecked  bool
	RenderIdentity string
	// RenderRecheck recomputes the identity from the same working sources and
	// staged files the renders used.
	RenderRecheck func() (string, bool)
}

type studioAuxiliaryFile struct {
	Path   string
	Before []byte
	After  []byte
	Mode   os.FileMode
}

func compileStudioSource(path string, source []byte) (*project.Project, error) {
	return compileStudioSourceWithOverrides(path, source, nil)
}

func compileStudioSourceWithOverrides(path string, source []byte, overrides map[string][]byte) (*project.Project, error) {
	p, _, err := compileStudioSourceSnapshot(path, source, overrides)
	return p, err
}

// Keep the source identity and the compiled view on the same captured files.
func compileStudioSourceSnapshot(path string, source []byte, overrides map[string][]byte) (*project.Project, *project.Sources, error) {
	p, sources, _, err := compileStudioSourceDetailed(path, source, overrides, false)
	return p, sources, err
}

// scoreDiagnosticError is a compile refusal that one of the score's
// diagnostics explains. Its text is the diagnostic's line, column, code and
// message; cicada apply also reports the code as data.
type scoreDiagnosticError struct{ diagnostic notation.Diagnostic }

func (e *scoreDiagnosticError) Error() string {
	d := e.diagnostic
	return fmt.Sprintf("%d:%d %s: %s", d.Position.Line, d.Position.Column, d.Code, d.Text())
}

// compileStudioSourceDetailed also returns the complete parse and conversion
// diagnostics of the captured sources so callers can render file rows without
// re-reading or re-parsing. It compiles through a project.State, which runs
// each check once: the parse, FromScore (with ValidateProject), and the
// schedule rules on the host's files. overrides gains the entry, as it always
// has.
func compileStudioSourceDetailed(path string, source []byte, overrides map[string][]byte, fileDiagnostics bool) (*project.Project, *project.Sources, []notation.Diagnostic, error) {
	return recompileStudioSource(path, source, overrides, fileDiagnostics, nil)
}

func recompileStudioSource(path string, source []byte, overrides map[string][]byte, fileDiagnostics bool, previous *project.State) (*project.Project, *project.Sources, []notation.Diagnostic, error) {
	if !utf8.Valid(source) {
		return nil, nil, nil, fmt.Errorf("score is not UTF-8")
	}
	if overrides == nil {
		overrides = map[string][]byte{}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, nil, err
	}
	overrides[absolute] = source
	state := newStudioState(path, source, overrides)
	state.ReuseNotation(previous.Notation())
	return studioDetailed(state, fileDiagnostics)
}

// studioStateOptions are the options of every state the edit service builds:
// the host's files and the schedule rules Studio applies before it writes a
// score (schedule.StateRules).
var studioStateOptions = project.StateOptions{
	Rules: schedule.StateRules,
	Diagnostics: func(p *project.Project, score *notation.Score, scheduleErr error) []notation.Diagnostic {
		if scheduleErr != nil {
			return []notation.Diagnostic{engineDiagnostic(scheduleErr, score)}
		}
		// Match cicada check at 48 kHz. Other output rates only warn.
		return append(samplerRangeDiagnostics(p, score), assetRateDiagnostics(p, score)...)
	},
}

// Keep the diagnostic code and expected/found fields available to JSON
// callers for both a fresh compile and an edit using the kept state.
func studioDetailed(state *project.State, fileDiagnostics bool) (*project.Project, *project.Sources, []notation.Diagnostic, error) {
	p, sources, diagnostics, err := state.Detailed(fileDiagnostics)
	if err != nil {
		for _, d := range diagnostics {
			if d.Severity == "error" {
				return nil, sources, diagnostics, &scoreDiagnosticError{d}
			}
		}
	}
	return p, sources, diagnostics, err
}

// newStudioState returns the compiled state of source at path with files in
// place of the saved bytes of other project files, compiled as Studio
// compiles a score before it writes it.
func newStudioState(path string, source []byte, files map[string][]byte) *project.State {
	return project.NewState(path, source, files, studioStateOptions)
}

func studioJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
