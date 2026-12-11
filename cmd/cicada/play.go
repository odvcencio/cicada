package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
)

const liveSampleRate = 48_000
const liveBlockFrames = 256

func playCommand(args []string) error {
	args, backendName, backend, err := selectCommandAudio("play", args)
	if err != nil {
		return err
	}
	restoreThreads := raiseAudioProcessThreads(backendName)
	defer restoreThreads()
	args, residentPCM, err := parseMaxResidentPCM(args)
	if err != nil {
		return err
	}
	path, err := playScorePath(args)
	if err != nil {
		return err
	}
	initialHash, err := playSourceHash(path)
	if err != nil {
		return err
	}
	sampleRate, err := backend.SampleRate(audiobackend.Config{Channels: 2, FramesPerPeriod: liveBlockFrames})
	if err != nil {
		return err
	}
	initial, err := compileLiveScoreAtRateCapped(path, sampleRate, residentPCM)
	if err != nil {
		return err
	}
	stream, err := liveplay.New(initial, sampleRate)
	if err != nil {
		return err
	}
	defer stream.Close()
	var pcm []byte
	audio, err := backend.Open(audiobackend.Config{
		SampleRate: sampleRate, Channels: 2, FramesPerPeriod: liveBlockFrames,
	}, func(_ [][]float32, output [][]float32) error {
		return renderLivePlayPeriod(stream, pcm, output)
	})
	if err != nil {
		return err
	}
	defer audio.Close()
	format := audio.Format()
	pcm = make([]byte, format.FramesPerPeriod*8)
	ctxSignal, caught, stop := playSignals()
	defer stop()
	if err := audio.Start(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, playAudioBanner(format))
	fmt.Printf("playing %s at %d Hz; edits land on the next bar (Ctrl-C to stop)\n", path, format.SampleRate)
	record := newPlayRecord(path, stream, audio, audio.Format()) // read after Start: the device has granted its period and priority
	err = watchLiveScore(ctxSignal, path, initialHash, stream, audio, os.Stderr, residentPCM, record)
	switch {
	case err != nil:
		record.live.end("error")
	case ctxSignal.Err() != nil:
		record.live.end("signal")
	default:
		record.live.end("clean")
	}
	if format.Backend == audiobackend.Tymbal {
		fmt.Fprintln(os.Stderr, playAudioRunSummary(audio.Format(), audio.Stats()))
	}
	if code := playExitCode(caught()); err == nil && code != 0 {
		_ = audio.Close()
		exitProcess(code) // a SIGTERM keeps its status, 143, as before the live record
	}
	return err
}

// playSignals returns a context that ends on Ctrl-C or SIGTERM, a function
// that names the signal that ended it (nil if none did), and a stop function.
// It catches only the first signal; a second signal ends the process.
func playSignals() (context.Context, func() os.Signal, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	var got atomic.Value
	go func() {
		select {
		case s := <-signals:
			got.Store(s)
			// Stop catching at the first signal, so a second one has its default
			// effect and ends the process while the end line is being written.
			signal.Stop(signals)
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() os.Signal {
			s, _ := got.Load().(os.Signal)
			return s
		}, func() {
			signal.Stop(signals)
			cancel()
		}
}

// playExitCode is the exit status after a stop by sig: 143 for SIGTERM, as a
// process killed by it reports, and 0 otherwise (Ctrl-C stops play cleanly).
func playExitCode(sig os.Signal) int {
	if sig == syscall.SIGTERM {
		return 143
	}
	return 0
}

func playAudioBanner(format audiobackend.Format) string {
	host := format.Host
	if host == "" {
		host = string(format.Backend)
	}
	return fmt.Sprintf("audio: %s (%s, %d Hz, %d frames)", format.Backend, host, format.SampleRate, format.FramesPerPeriod)
}

func playAudioRunSummary(format audiobackend.Format, stats audiobackend.Stats) string {
	return fmt.Sprintf("audio: callbacks=%d glitches=%d period=%d frames", stats.Callbacks, stats.Dropouts+stats.Late, format.FramesPerPeriod)
}

func renderLivePlayPeriod(source io.Reader, pcm []byte, output [][]float32) error {
	if len(output) == 0 {
		return nil
	}
	frames := len(output[0])
	need := frames * 8
	if need > len(pcm) {
		return io.ErrShortBuffer
	}
	if _, err := io.ReadFull(source, pcm[:need]); err != nil {
		clearStudioAudioOutput(output)
		return err
	}
	if len(output) == 1 {
		for frame := 0; frame < frames; frame++ {
			left := math.Float32frombits(binary.LittleEndian.Uint32(pcm[frame*8 : frame*8+4]))
			right := math.Float32frombits(binary.LittleEndian.Uint32(pcm[frame*8+4 : frame*8+8]))
			output[0][frame] = (left + right) * 0.5
		}
		return nil
	}
	for frame := 0; frame < frames; frame++ {
		output[0][frame] = math.Float32frombits(binary.LittleEndian.Uint32(pcm[frame*8 : frame*8+4]))
		output[1][frame] = math.Float32frombits(binary.LittleEndian.Uint32(pcm[frame*8+4 : frame*8+8]))
	}
	for channel := 2; channel < len(output); channel++ {
		clear(output[channel])
	}
	return nil
}

func playScorePath(args []string) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("usage: cicada play [score.cicada] [--audio tymbal|oto|null] [--max-resident-pcm <size>]")
	}
	path := "main.cicada"
	if len(args) == 1 {
		path = args[0]
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		path = filepath.Join(path, "main.cicada")
	}
	if filepath.Ext(path) != ".cicada" {
		return "", fmt.Errorf("play needs a .cicada score")
	}
	return filepath.Abs(path)
}

func compileLiveScore(path string) (liveplay.Score, error) {
	return compileLiveScoreAtRate(path, liveSampleRate)
}

func compileLiveScoreAtRate(path string, sampleRate int) (liveplay.Score, error) {
	return compileLiveScoreAtRateCapped(path, sampleRate, 0)
}

// compileLiveScoreAtRateCapped is compileLiveScoreAtRate with a cap, in bytes, on
// the decoded PCM of the score's sampler packs. Zero selects the default cap.
func compileLiveScoreAtRateCapped(path string, sampleRate int, maxResidentPCM int64) (liveplay.Score, error) {
	p, err := loadProject(path)
	if err != nil {
		return liveplay.Score{}, err
	}
	return compileLiveProjectCapped(path, p, sampleRate, true, maxResidentPCM)
}

func compileLiveProject(path string, p *project.Project) (liveplay.Score, error) {
	return compileLiveProjectAtRate(path, p, liveSampleRate)
}

func compileLiveProjectAtRate(path string, p *project.Project, sampleRate int) (liveplay.Score, error) {
	return compileLiveProjectLoopAtRate(path, p, sampleRate, true)
}

func compileLiveProjectLoopAtRate(path string, p *project.Project, sampleRate int, loop bool) (liveplay.Score, error) {
	return compileLiveProjectCapped(path, p, sampleRate, loop, 0)
}

func compileLiveProjectCapped(path string, p *project.Project, sampleRate int, loop bool, maxResidentPCM int64) (liveplay.Score, error) {
	if sampleRate <= 0 {
		return liveplay.Score{}, fmt.Errorf("audio sample rate must be positive")
	}
	root, err := studioProjectRoot(path)
	if err != nil {
		return liveplay.Score{}, err
	}
	cfg, err := schedule.CompileWithOptions(p, root, sampleRate, liveBlockFrames, schedule.Options{MaxResidentPCM: maxResidentPCM})
	if err != nil {
		return liveplay.Score{}, err
	}
	cfg.LoopSong = loop
	created, err := engine.New(cfg)
	if err != nil {
		return liveplay.Score{}, err
	}
	setup := project.LiveCommands(p)
	if len(setup) > 0 && !created.PushBatch(setup) {
		_ = created.Close()
		return liveplay.Score{}, fmt.Errorf("live engine rejected score control setup")
	}
	// Native live scores prepare admitted worker lanes before a callback can
	// take ownership. Browser images and offline reference renders stay serial.
	if err := created.EnableParallel(0); err != nil {
		_ = created.Close()
		return liveplay.Score{}, err
	}
	sceneIDs := make([]string, len(p.Scenes))
	for i, scene := range p.Scenes {
		sceneIDs[i] = scene.ID
	}
	tracks := make([]liveplay.TrackSlots, len(p.Tracks))
	for i, track := range p.Tracks {
		tracks[i].ID = track.ID
		tracks[i].Kind = track.Kind
		tracks[i].Pitched = cfg.Track[i].Kind == engine.VoiceGraph
		tracks[i].Inserts = project.TrackInsertNames(p, i)
		for _, kit := range p.Kits {
			if track.Kind == kit.ID {
				tracks[i].Kind = "drums"
				break
			}
		}
		for _, voice := range p.Instruments {
			if track.Kind == voice.ID {
				tracks[i].Kind = "graph"
				if voice.Mode == "poly" {
					tracks[i].Kind = "poly"
				}
				break
			}
		}
		for slot, pattern := range track.Slots {
			if pattern != nil {
				tracks[i].Slots[slot] = *pattern
			}
		}
	}
	song := make([]liveplay.SongEntry, len(p.Song))
	startBar := uint32(1)
	for i, entry := range p.Song {
		song[i] = liveplay.SongEntry{Scene: entry.Scene, StartBar: startBar}
		startBar += uint32(entry.Bars)
	}
	phraseBars := 0
	var countInBars *int
	var macros []liveplay.MacroControl
	if p.Live != nil {
		phraseBars = p.Live.PhraseBars
		countInBars = p.Live.CountInBars
		for _, macro := range p.Live.Macros {
			macros = append(macros, liveplay.MacroControl{Name: macro.Name, SmoothFrames: macro.SmoothingFrames(sampleRate), Default: float32(macro.Default)})
		}
	}
	return liveplay.Score{
		Engine: created, SampleRate: sampleRate, BPMMilli: int64(p.TempoMilli), Name: path,
		PhraseBars:  phraseBars,
		CountInBars: countInBars,
		SceneIDs:    sceneIDs, Tracks: tracks, Buses: liveBusSlots(p), Song: song, Parameters: liveProjectParameters(p, created),
		Macros:     macros,
		HasReturnA: cfg.DelayA != nil, HasReturnB: cfg.ReverbB != nil, HasSFX: hasSFXTracks(p),
	}, nil
}

func hasSFXTracks(p *project.Project) bool {
	for _, track := range p.Tracks {
		if track.Mixer.Bus == "sfx" {
			return true
		}
	}
	return false
}

// liveBusSlots names the group buses and their insert chains for the player.
func liveBusSlots(p *project.Project) []liveplay.BusSlots {
	var buses []liveplay.BusSlots
	for i, name := range project.GroupBusNames(p) {
		buses = append(buses, liveplay.BusSlots{ID: name, Inserts: project.BusInsertNames(p, i)})
	}
	return buses
}

func liveProjectParameters(p *project.Project, prepared *engine.Engine) []liveplay.ParameterValue {
	addresses := project.ParamAddresses(p)
	values := make([]liveplay.ParameterValue, 0, len(addresses))
	var validators [engine.MaxTracks]engine.PreviewParamValidator
	for track := 0; track < prepared.TrackCount(); track++ {
		validators[track] = prepared.PreviewParamValidator(track)
	}
	var busValidators [engine.MaxGroupBuses]engine.PreviewParamValidator
	for bus := range busValidators {
		busValidators[bus] = prepared.BusPreviewValidator(bus)
	}
	for _, address := range addresses {
		descriptor, ok := project.LookupParamDescriptor(address.Param)
		if !ok || !descriptor.Live {
			continue
		}
		track := uint8(0xff)
		if descriptor.Scope == "bus" {
			resolved, resolveErr := project.ResolveParameterPath(p, address.Address)
			if resolveErr != nil || !resolved.Descriptor.Live {
				continue
			}
			track = resolved.Track
		} else if address.Track != "" {
			found := false
			for i, candidate := range p.Tracks {
				if candidate.ID == address.Track {
					track, found = uint8(i), true
					break
				}
			}
			if !found {
				continue
			}
		}
		id, ok := kernel.FindParam(address.Param)
		if !ok {
			continue
		}
		numeric := float64(0)
		switch number := address.Value.(type) {
		case float64:
			numeric = number
		case float32:
			numeric = float64(number)
		case int:
			numeric = float64(number)
		case nil:
			if !descriptor.Off {
				continue
			}
			numeric = math.Inf(-1)
		default:
			continue
		}
		if track != 0xff && descriptor.Scope != "bus" {
			if effective, ok := validators[track].CommittedValue(id); ok {
				numeric = effective
			}
		}
		value := float32(numeric)
		if !descriptor.Off || !math.IsInf(numeric, -1) {
			var err error
			value, err = project.ParameterFloat32Value(descriptor.Min, descriptor.Max, numeric)
			if err != nil {
				continue // Valid prepared recipes may have no command representation.
			}
		}
		var global engine.PreviewParamValidator
		validator := &global
		if descriptor.Scope == "bus" && int(track) < len(busValidators) {
			validator = &busValidators[track]
		} else if track != 0xff && descriptor.Scope != "bus" {
			validator = &validators[track]
		}
		if validator.Validate(id, value) != nil {
			continue
		}
		values = append(values, liveplay.ParameterValue{Track: track, ID: id, Value: value})
	}
	return values
}

type liveScoreWatcher struct {
	path      string
	last      [32]byte
	lastError string
	stream    *liveplay.Player
	output    io.Writer
	offered   string // entry revision of the newest score offered; the live record names it when it lands
	// maxResidentPCM caps the sampler-pack PCM of each recompile; zero is the default.
	maxResidentPCM int64
}

func (w *liveScoreWatcher) poll() {
	fingerprint, err := playSourceHash(w.path)
	if err != nil {
		if err.Error() != w.lastError {
			fmt.Fprintf(w.output, "%s; continuing previous score\n", err)
			w.lastError = err.Error()
		}
		return
	}
	if fingerprint == w.last {
		return
	}
	w.last = fingerprint
	next, err := compileLiveScoreAtRateCapped(w.path, liveSampleRate, w.maxResidentPCM)
	if err == nil {
		err = w.stream.Offer(next)
	}
	if err != nil {
		fmt.Fprintf(w.output, "%s; continuing previous score\n", err)
	} else {
		if source, readErr := os.ReadFile(w.path); readErr == nil {
			w.offered = studioRevision(source)
		}
		fmt.Fprintln(w.output, "edit validated; queued for next bar")
	}
	w.lastError = ""
}

func watchLiveScore(ctx context.Context, path string, initialHash [32]byte, stream *liveplay.Player, audio audiobackend.Stream, errorsTo io.Writer, maxResidentPCM int64, record *playRecord) error {
	watcher := liveScoreWatcher{path: path, last: initialHash, stream: stream, output: errorsTo, maxResidentPCM: maxResidentPCM}
	ticker := time.NewTicker(100 * time.Millisecond)
	health := time.NewTicker(time.Second)
	sample := time.NewTicker(liveTickEvery)
	defer ticker.Stop()
	defer health.Stop()
	defer sample.Stop()
	for {
		select {
		case <-ctx.Done():
			audio.Pause()
			return nil
		case <-sample.C:
			record.tick()
		case event := <-stream.Events():
			if event.Kind == "edit" {
				record.live.setScore(path, watcher.offered)
			}
			if event.Kind == "preview-error" {
				fmt.Fprintf(errorsTo, "preview %s on track %s ended, but its saved value could not be restored\n", event.Name, event.Track)
			} else if event.Kind == "preview-ended" {
				fmt.Fprintln(errorsTo, livePreviewEndedText(event))
			} else {
				fmt.Fprintf(errorsTo, "landed %s at bar %d\n", event.Name, event.Bar)
			}
		case <-ticker.C:
			watcher.poll()
		case <-health.C:
			if err := audio.Err(); err != nil {
				return err
			}
		}
	}
}

func playSourceHash(path string) ([32]byte, error) {
	var empty [32]byte
	source, err := os.ReadFile(path)
	if err != nil {
		return empty, err
	}
	return playSourceHashBytes(path, source)
}

func playSourceHashBytes(path string, source []byte) ([32]byte, error) {
	var empty [32]byte
	hash := sha256.New()
	_, _ = hash.Write(source)
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		return empty, err
	}
	if sources.Manifest.ExplicitSources() {
		for _, file := range sources.Files {
			_, _ = hash.Write([]byte(file.Path))
			_, _ = hash.Write([]byte{0})
			_, _ = hash.Write(file.Source)
		}
	}
	dir := filepath.Dir(path)
	for {
		manifest := filepath.Join(dir, "cicada.mod")
		data, err := os.ReadFile(manifest)
		if err == nil {
			_, _ = hash.Write([]byte(manifest))
			_, _ = hash.Write(data)
			break
		}
		if !os.IsNotExist(err) {
			return empty, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	var digest [32]byte
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}
