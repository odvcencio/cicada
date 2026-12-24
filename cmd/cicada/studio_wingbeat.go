package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/midi"
	"m31labs.dev/cicada/internal/wingbeat"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
)

type wingbeatStudio struct {
	mu         sync.Mutex
	score      *wingbeat.Score
	revision   string
	mix        wingbeat.Mix
	cue        visualCue
	cueChanged chan struct{}
	take       *wingbeat.Take
	job        visualJob
	artifact   *visualArtifact
	cancel     context.CancelFunc
	done       chan struct{}
	closed     bool
	draw       sync.Mutex
	canvas     *wingbeat.Canvas
	hd         *wingbeat.Canvas
}

type visualCue struct {
	Recording bool   `json:"recording"`
	ID        uint64 `json:"id"`
	Mode      string `json:"mode"`
}

type visualJob struct {
	Input          *wingbeat.InputStatus `json:"input,omitempty"`
	Live           bool                  `json:"live,omitempty"`
	SampleRate     int64                 `json:"sample_rate,omitempty"`
	ID             string                `json:"id"`
	State          string                `json:"state"`
	SourceRevision string                `json:"source_revision"`
	Look           wingbeat.Look         `json:"look"`
	Progress       wingbeat.Progress     `json:"progress"`
	Error          string                `json:"error,omitempty"`
}

type visualArtifact struct {
	ID             string `json:"id"`
	Path           string `json:"path"`
	SourceRevision string `json:"source_revision"`
	info           os.FileInfo
}

type visualStatus struct {
	Input          wingbeatInputDevice `json:"input"`
	CanRecord      bool                `json:"can_record"`
	Schema         string              `json:"schema"`
	Modes          []string            `json:"modes"`
	Presets        []string            `json:"presets"`
	SourceRevision string              `json:"source_revision"`
	Score          *wingbeat.Score     `json:"score"`
	Playing        bool                `json:"playing"`
	Frame          wingbeat.Frame      `json:"frame"`
	Mix            wingbeat.Mix        `json:"mix"`
	Cue            visualCue           `json:"cue"`
	Movie          visualJob           `json:"movie"`
	Artifact       *visualArtifact     `json:"artifact,omitempty"`
}

func (v *wingbeatStudio) close() {
	v.mu.Lock()
	v.closed = true
	if v.cancel != nil {
		v.cancel()
	}
	done := v.done
	v.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Take a snapshot, then draw outside the transport lock. Explicit tick
// requests always address the saved arrangement.
func (t *studioTransport) visualPosition() (liveplay.Performance, int64, bool, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var p liveplay.Performance
	if t.stream != nil {
		p = t.performance.Latest()
		if p.Rate > 0 {
			return p, p.Tick, t.playing, nil
		}
	}
	var stopped []string
	for id, mute := range t.stoppedTracks {
		if mute {
			stopped = append(stopped, id)
		}
	}
	if t.stream == nil {
		return p, 0, false, stopped
	}
	if t.playing {
		t.observeMIDIClockLocked()
		pos := t.midiTimeline.PositionAt(midi.HostTimeNanos(), true)
		if pos.Valid {
			return p, max(0, pos.Tick), true, stopped
		}
	}
	pos, meter := t.stream.PositionWithMap()
	return p, max(0, meter.BarStart(pos.Bar-1)+(pos.Step-1)*seq.TicksPerStep), t.playing, stopped
}

func (t *studioTransport) visualFrame(score *wingbeat.Score) (wingbeat.Frame, bool) {
	p, tick, playing, stopped := t.visualPosition()
	if p.Rate > 0 {
		return wingbeat.Played(p), playing
	}
	return score.Frame(tick, stopped), playing
}

// Wake closed panels too, so an agent recording is visible from the
// launcher without opening the visualizer over the performer's controls.
func (v *wingbeatStudio) notifyLocked() {
	v.cue.Recording = v.job.State == "recording"
	if v.cueChanged != nil {
		close(v.cueChanged)
		v.cueChanged = nil
	}
}

func (s *studio) wingbeatStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("cue") {
		v := &s.wingbeat
		v.mu.Lock()
		cue := v.cue
		if v.cueChanged == nil {
			v.cueChanged = make(chan struct{})
		}
		changed := v.cueChanged
		v.mu.Unlock()
		// Closed panels sleep until an agent sends a cue. Stay within the
		// workstation proxy's request timeout, including a slow connection.
		q := r.URL.Query()
		if q.Get("after") == strconv.FormatUint(cue.ID, 10) && (!q.Has("recording") || q.Get("recording") == strconv.FormatBool(cue.Recording)) {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
			case <-changed:
				v.mu.Lock()
				cue = v.cue
				v.mu.Unlock()
			}
		}
		studioJSON(w, 200, cue)
		return
	}
	s.wingbeatCommand(w, soundRequest{})
}

func (s *studio) wingbeatControl(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioPluginError(w, 403, "origin", "cross-origin Wingbeat control refused")
		return
	}
	var req soundRequest
	if decodePluginJSON(w, r, 4096, &req) {
		s.wingbeatCommand(w, req)
	}
}

func (s *studio) wingbeatCommand(w http.ResponseWriter, req soundRequest) {
	v := &s.wingbeat
	if (req.Input != "" || req.InputGain != nil) && req.Mode != "record" {
		studioPluginError(w, 422, "input", "select Wingbeat input when starting a recording")
		return
	}
	device := s.wingbeatInput(req.Mode == "record" && req.Input != "")
	// A cue or slider movement must not recompile the project. Status follows
	// saved sources and export always validates a fresh, pinned snapshot.
	var score *wingbeat.Score
	var inspection scoreInspection
	var rev string
	v.mu.Lock()
	initial, capturing := v.score == nil, v.take != nil
	v.mu.Unlock()
	if initial || (!capturing && (req.Mode == "" || req.Mode == "status")) || req.Mode == "export" || req.Mode == "record" {
		sources, err := project.ReadSources(s.path, nil)
		if err != nil {
			studioPluginError(w, 422, "score", err.Error())
			return
		}
		rev = sources.ScoreRevision()
		v.mu.Lock()
		cached := v.score != nil && rev == v.revision
		v.mu.Unlock()
		if !cached || req.Mode == "export" {
			inspection, err = inspectSources(s.path, sources)
			if err == nil && hasDiagnosticErrors(inspection.diagnostics) {
				err = diagnosticError(inspection.diagnostics)
			}
			if err == nil {
				score, err = wingbeat.Compile(inspection.semantic)
			}
			if err != nil {
				studioPluginError(w, 422, "score", err.Error())
				return
			}
		}
	}
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		studioPluginError(w, 409, "closed", "Studio is closing")
		return
	}
	if score != nil {
		v.score, v.revision = score, rev
	}
	if v.mix.A == "" {
		v.mix = wingbeat.DefaultMix()
		v.job.State = "idle"
	}
	refuse := func(status int, code, msg string) { v.mu.Unlock(); studioPluginError(w, status, code, msg) }
	switch req.Mode {
	case "", "status":
	case "open", "perform", "close":
		v.cue.ID++
		v.cue.Mode = req.Mode
		v.notifyLocked()
	case "mix":
		mix := wingbeat.Mix{A: req.PresetA, B: req.PresetB, Position: req.Position}
		if err := mix.Validate(); err != nil {
			refuse(422, "mix", err.Error())
			return
		}
		v.mix = mix
		s.transport.performance.SetMix(mix)
	case "finish":
		if v.take == nil || v.job.State != "recording" || req.TakeID != v.job.ID {
			refuse(409, "stale_job", "supply the recording movie id as take_id")
			return
		}
		v.take.Stop()
		v.job.State = "rendering"
		v.notifyLocked()
	case "cancel":
		if v.cancel == nil || req.TakeID != v.job.ID {
			refuse(409, "stale_job", "supply the running movie id as take_id")
			return
		}
		v.cancel()
		if v.take != nil {
			v.take.Stop()
		}
	case "record", "export":
		if rev == "" || req.SourceRevision != rev {
			refuse(409, "stale_source", "refresh Wingbeat and supply the current source_revision")
			return
		}
		if v.cancel != nil {
			refuse(409, "busy", "a Wingbeat recording or export is running")
			return
		}
		if req.Mode == "record" {
			if s.browserAudio {
				refuse(409, "audio_backend", "live recording needs Studio's native audio transport")
				return
			}
			if req.To != nil || req.PresetA != "" || req.PresetB != "" || req.Position != 0 {
				refuse(422, "mix", "use mode mix before or during a live recording")
				return
			}
			mix, err := device.selection(req)
			if err != nil {
				refuse(422, "input", err.Error())
				return
			}
			take, err := s.transport.recordWingbeat(v.mix, mix, device)
			if err != nil {
				refuse(500, "record", err.Error())
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			v.cancel, v.done, v.take = cancel, make(chan struct{}), take
			v.job = visualJob{ID: rand.Text(), State: "recording", Live: true, SourceRevision: rev, Look: wingbeat.Look{Mix: v.mix}}
			v.notifyLocked()
			go v.export(ctx, v.done, s.path, v.job, take, take.Movie)
			break
		}
		look := wingbeat.Look{Mix: v.mix, To: req.To}
		if req.PresetA != "" || req.PresetB != "" {
			look.Mix = wingbeat.Mix{A: req.PresetA, B: req.PresetB, Position: req.Position}
		}
		if err := look.Validate(); err != nil {
			refuse(422, "mix", err.Error())
			return
		}
		if req.To != nil && !(*req.To >= 0 && *req.To <= 1) {
			refuse(422, "mix", "to must be between 0 and 1")
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		v.cancel, v.done = cancel, make(chan struct{})
		v.job = visualJob{ID: rand.Text(), State: "rendering", SourceRevision: rev, Look: look}
		go v.export(ctx, v.done, s.path, v.job, nil, func(ctx context.Context, dst io.WriteSeeker, update func(wingbeat.Progress)) error {
			return score.Movie(ctx, dst, inspection.score, inspection.root(s.path), look, update)
		})
	default:
		refuse(400, "usage", "unknown Wingbeat mode")
		return
	}
	if v.take != nil && v.job.State == "recording" {
		v.job.Progress, v.job.SampleRate = v.take.Progress()
		v.job.Input = v.take.InputStatus()
	}
	out := visualStatus{
		Input: device, CanRecord: !s.browserAudio, Schema: "cicada.wingbeat.v1",
		Modes:   []string{"status", "mix", "open", "perform", "close", "export", "record", "finish", "cancel"},
		Presets: wingbeat.Presets, SourceRevision: v.revision, Score: v.score, Mix: v.mix,
		Cue: v.cue, Movie: v.job, Artifact: v.artifact,
	}
	v.mu.Unlock()
	out.Frame, out.Playing = s.transport.visualFrame(out.Score)
	studioJSON(w, 200, out)
}

func (s *studio) wingbeatFrame(w http.ResponseWriter, r *http.Request) {
	v := &s.wingbeat
	v.draw.Lock()
	defer v.draw.Unlock()
	if r.Context().Err() != nil {
		return
	}
	v.mu.Lock()
	score, mix := v.score, v.mix
	v.mu.Unlock()
	if score == nil {
		studioPluginError(w, 409, "not_ready", "read Wingbeat status first")
		return
	}
	f, playing := s.transport.visualFrame(score)
	if raw := r.URL.Query().Get("tick"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 || n > score.End {
			studioPluginError(w, 400, "tick", "tick is outside the song")
			return
		}
		f = score.Frame(n, nil)
	}
	canvas := &v.canvas
	width := 960
	if r.URL.Query().Has("hd") {
		canvas = &v.hd
		width = wingbeat.Width
	}
	if *canvas == nil {
		*canvas = wingbeat.NewCanvas(width)
	}
	meta, _ := json.Marshal(f)
	// Fetch exposes header bytes as Latin-1. Keep sharp signs intact.
	w.Header().Set("X-Wingbeat-Frame", strings.ReplaceAll(string(meta), "♯", `\u266f`))
	w.Header().Set("X-Wingbeat-Playing", strconv.FormatBool(playing))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/jpeg")
	_ = jpeg.Encode(w, (*canvas).Draw(f, mix), &jpeg.Options{Quality: 90})
}

type movieWriter func(context.Context, io.WriteSeeker, func(wingbeat.Progress)) error

func (v *wingbeatStudio) export(ctx context.Context, done chan struct{}, path string, job visualJob, take *wingbeat.Take, write movieWriter) {
	defer close(done)
	if take != nil {
		select {
		case <-ctx.Done():
			take.Stop()
		case <-take.Done():
		}
		<-take.Done()
		v.mu.Lock()
		v.job.Progress, v.job.SampleRate = take.Progress()
		v.job.Input = take.InputStatus()
		v.mu.Unlock()
	}
	artifact, err := v.writeMovie(ctx, path, job, write)
	if take != nil {
		take.Close()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cancel()
	v.cancel, v.take = nil, nil
	switch {
	case errors.Is(err, context.Canceled):
		v.job.State = "cancelled"
	case err != nil:
		v.job.State = "failed"
		v.job.Error = err.Error()
	default:
		v.job.State = "ready"
		v.artifact = artifact
	}
	if v.cue.Recording {
		v.notifyLocked()
	}
}

func (v *wingbeatStudio) writeMovie(ctx context.Context, path string, job visualJob, write movieWriter) (*visualArtifact, error) {
	if err := ctx.Err(); err != nil && job.Live {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = root.MkdirAll("exports", 0755); err != nil {
		return nil, err
	}
	name := "exports/wingbeat-" + job.ID + ".mov"
	tmp := name + ".part"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer root.Remove(tmp)
	err = write(ctx, f, func(p wingbeat.Progress) {
		v.mu.Lock()
		v.job.Progress = p
		v.mu.Unlock()
	})
	info, statErr := f.Stat()
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if statErr != nil {
		return nil, statErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = root.Rename(tmp, name); err != nil {
		return nil, err
	}
	return &visualArtifact{job.ID, name, job.SourceRevision, info}, nil
}

func (s *studio) wingbeatMovie(w http.ResponseWriter, r *http.Request) {
	s.wingbeat.mu.Lock()
	a := s.wingbeat.artifact
	s.wingbeat.mu.Unlock()
	if a == nil || r.PathValue("id") != a.ID {
		http.NotFound(w, r)
		return
	}
	f, err := os.OpenInRoot(filepath.Dir(s.path), a.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, a.info) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(a.Path)))
	w.Header().Set("Content-Type", "video/quicktime")
	http.ServeContent(w, r, a.Path, info.ModTime(), f)
}
