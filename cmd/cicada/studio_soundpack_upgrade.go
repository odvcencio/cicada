package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type soundpackUpgradeRequest struct {
	Version        int      `json:"version"`
	Action         string   `json:"action"`
	Track          string   `json:"track,omitempty"`
	Tracks         []string `json:"tracks,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	FromBar        int64    `json:"from_bar,omitempty"`
	FromSHA256     string   `json:"from_sha256"`
	SHA256         string   `json:"sha256"`
	Revision       string   `json:"revision"`
	SourceRevision string   `json:"source_revision"`
}

func (s *studio) librarySoundpackUpgrade(w http.ResponseWriter, r *http.Request) {
	s.soundpackVersionAction(w, r, true)
}

func (s *studio) librarySoundpackAudition(w http.ResponseWriter, r *http.Request) {
	s.soundpackVersionAction(w, r, false)
}

func (s *studio) soundpackVersionAction(w http.ResponseWriter, r *http.Request, upgrade bool) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin requests are not allowed"})
		return
	}
	var input soundpackUpgradeRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF || input.Version != 1 ||
		upgrade && input.Action != "apply" || !upgrade && input.Action != "current" && input.Action != "newer" {
		visualSamplerError(w, fmt.Errorf("send one soundpack update request, version 1"))
		return
	}
	if input.Track != "" {
		if len(input.Tracks) != 0 {
			visualSamplerError(w, fmt.Errorf("send track or tracks once"))
			return
		}
		input.Tracks = []string{input.Track}
	}
	if len(input.Tracks) == 0 || len(input.Tracks) > engine.MaxTracks {
		visualSamplerError(w, fmt.Errorf("choose tracks in this song"))
		return
	}
	if input.Mode == "" {
		input.Mode = "mix"
		if len(input.Tracks) == 1 {
			input.Mode = "solo"
		}
	}
	if !upgrade && (input.Mode != "mix" && (input.Mode != "solo" || len(input.Tracks) != 1) ||
		input.FromBar < 0 || input.FromBar > 1<<20 || input.Mode == "solo" && input.FromBar != 0) {
		visualSamplerError(w, fmt.Errorf("choose Full mix or one solo track and a valid song bar"))
		return
	}
	manifest, err := recording.VisualSoundpackManifest(input.SHA256)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	if input.Revision == "" || input.Revision != studioRevision(source) || input.SourceRevision == "" ||
		checkStudioSourceRevision(s.path, input.SourceRevision) != nil {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "The saved song changed. Refresh usage and review this update again."})
		return
	}
	sources, err := project.ReadSources(s.path, map[string][]byte{s.path: source})
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	score, ds := sources.Parse()
	if score == nil || hasDiagnosticErrors(ds) {
		visualSamplerError(w, fmt.Errorf("open a valid saved song to update a soundpack"))
		return
	}
	p, ds := project.FromScore(score)
	if p == nil || hasDiagnosticErrors(ds) {
		visualSamplerError(w, fmt.Errorf("open a valid saved song to update a soundpack"))
		return
	}
	selected := make(map[string]bool, len(input.Tracks))
	var track project.Track
	var sampler project.Sampler
	for _, id := range input.Tracks {
		if selected[id] {
			visualSamplerError(w, fmt.Errorf("track %s was selected twice", id))
			return
		}
		selected[id] = true
		var ok bool
		track, sampler, ok = soundpackTrackVersion(p, id, input.FromSHA256)
		if !ok {
			studioJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("Track %s no longer uses this soundpack version. Refresh usage.", id)})
			return
		}
	}
	dir, err := studioSoundpackLibraryDir()
	if err == nil {
		err = prepareSoundpackUpgrade(dir, sources.Root, manifest, input)
	}
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}

	intent := &edits.UpdateSoundpack{Tracks: input.Tracks, FromSHA256: input.FromSHA256, Manifest: manifest, SHA256: input.SHA256}
	env := edits.Envelope{Version: edits.EnvelopeVersion, Revision: input.Revision, Intents: []edits.Intent{intent}}
	if input.Action == "apply" {
		edit := studioEdit{Revision: input.Revision, SourceRevision: input.SourceRevision}
		s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, nil, func(*edits.Result) error {
			return r.Context().Err()
		}, nil)
		return
	}
	candidate := p
	if input.Action == "newer" {
		candidate, err = s.previewSoundpackUpdate(source, env)
		if err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, intentErrorResponse(err))
			return
		}
		sampler.Pack, sampler.SHA256 = manifest, input.SHA256
	}
	if input.Mode == "mix" {
		auditionSoundpackInMix(w, r, s.path, p, candidate, sources.Root, selected, input)
		return
	}
	audio, label, err := auditionSoundpackVersion(r.Context(), p, score, sources.Root, track, sampler)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	if checkStudioSourceRevision(s.path, input.SourceRevision) != nil {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "The saved song changed during audition. Refresh usage."})
		return
	}
	w.Header().Set("X-Cicada-Audition", label)
	if err := writeSamplePackPreview(w, audio); err != nil {
		visualSamplerError(w, err)
	}
}

func (s *studio) previewSoundpackUpdate(source []byte, env edits.Envelope) (*project.Project, error) {
	opts, err := s.editOptions(source, nil)
	if err != nil {
		return nil, err
	}
	env.DryRun = true
	result, err := edits.Apply(source, env, opts)
	if err != nil {
		return nil, err
	}
	// Samplers depend on pack contents outside the score, so compiled() cannot
	// reuse the source-only cache. Compile the staged files against the prepared
	// pack on disk, including changes to declarations in other score files.
	overrides := make(map[string][]byte, len(result.Files))
	for _, file := range result.Files {
		overrides[file.Path] = file.After
	}
	p, err := compileStudioSourceWithOverrides(s.path, result.Source, overrides)
	if err != nil {
		return nil, fmt.Errorf("compile soundpack preview: %w", err)
	}
	return p, nil
}

func soundpackTrackVersion(p *project.Project, id, pin string) (project.Track, project.Sampler, bool) {
	for _, track := range p.Tracks {
		if track.ID != id {
			continue
		}
		for _, sampler := range p.Samplers {
			if sampler.Name == track.Kind && sampler.SHA256 == pin && !strings.Contains(sampler.Name, ".") && recording.IsVisualMap(sampler.Pack, pin) {
				return track, sampler, true
			}
		}
		break
	}
	return project.Track{}, project.Sampler{}, false
}

func prepareSoundpackUpgrade(dir, root, manifest string, input soundpackUpgradeRequest) error {
	library, err := recording.ListVisualSoundpacks(dir)
	if err != nil {
		return err
	}
	from, fromOK := soundpackLibraryVersion(library, input.FromSHA256)
	to, toOK := soundpackLibraryVersion(library, input.SHA256)
	if !fromOK || !toOK {
		return os.ErrNotExist
	}
	if !isNewerSoundpackVersion(from, to) {
		return fmt.Errorf("choose a newer saved version of the same soundpack")
	}
	if _, err := recording.VisibleVisualSoundpackManifest(dir, input.SHA256); err != nil || input.Action == "current" {
		return err
	}
	source, err := recording.ReadVisualMap(dir, manifest, input.SHA256)
	if err != nil {
		return err
	}
	_, err = recording.CopyVisualSoundpack(dir, root, source)
	return err
}

func auditionSoundpackVersion(ctx context.Context, p *project.Project, score *notation.Score, root string, track project.Track, sampler project.Sampler) (audition.Audio, string, error) {
	pattern, err := soundpackAuditionPattern(p, score, track)
	if err != nil {
		return audition.Audio{}, "", err
	}
	if pattern == nil {
		audio, err := samplePackPreviewAudio(root, sampler.Pack, sampler.SHA256)
		return audio, "Mapped notes demo", err
	}
	// Use a single dry track so the two versions can be heard at the same
	// level, even if the track is muted or routed through effects in the song.
	track.Mixer = project.Mixer{Bus: "music", Insert: "none"}
	track.Chain, track.Slots = nil, [16]*string{&pattern.ID}
	preview := &project.Project{
		Format: p.Format, Version: p.Version, Edition: p.Edition, Title: p.Title, Key: p.Key,
		TempoMilli: p.TempoMilli, Seed: p.Seed, Meter: p.Meter,
		Samplers: []project.Sampler{sampler}, Tracks: []project.Track{track}, Patterns: []project.Pattern{*pattern},
		Instruments: []project.Instrument{}, Kits: []project.Kit{}, Scenes: []project.Scene{}, Song: []project.SongEntry{}, Effects: []project.Effect{},
		Arrange: &project.Arrangement{Markers: []project.Marker{}, Placements: []project.Placement{
			{ID: "studio-pack-audition", Track: track.ID, Content: pattern.ID, LengthTicks: pattern.DurationTicks()},
		}},
	}
	const rate, block = 48000, 128
	cfg, err := schedule.Compile(preview, root, rate, block)
	if err != nil {
		return audition.Audio{}, "", err
	}
	audio, err := engine.New(cfg)
	if err != nil {
		return audition.Audio{}, "", err
	}
	defer audio.Close()
	clock, err := seq.NewClock(rate, int64(p.TempoMilli))
	if err != nil {
		return audition.Audio{}, "", err
	}
	start := soundpackPatternOnset(pattern)
	// Leave a short lead-in before the first played note.
	start = max(0, start-seq.TicksPerStep)
	arg0, arg1 := cmd.SeekArgs(start)
	if start > 0 && !audio.Push(cmd.Command{Op: cmd.OpSeek, Track: 0xff, Arg0: arg0, Arg1: arg1}) {
		return audition.Audio{}, "", fmt.Errorf("could not seek to the audition notes")
	}
	if !audio.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		return audition.Audio{}, "", fmt.Errorf("could not start the audition")
	}
	frames := min(4*rate, clock.SampleAtTick(pattern.DurationTicks())-clock.SampleAtTick(start)+rate/3)
	out := audition.Audio{Rate: rate, Left: make([]float32, frames), Right: make([]float32, frames)}
	for at := 0; at < len(out.Left); at += block {
		if err := ctx.Err(); err != nil {
			return audition.Audio{}, "", err
		}
		end := min(at+block, len(out.Left))
		audio.Render(out.Left[at:end], out.Right[at:end])
	}
	return out, "Solo pattern " + pattern.ID, nil
}

func soundpackAuditionPattern(p *project.Project, score *notation.Score, track project.Track) (*project.Pattern, error) {
	var choices []string
	if p.Arrange != nil {
		for _, placement := range p.Arrange.Placements {
			if placement.Track == track.ID {
				choices = append(choices, placement.Content)
			}
		}
	}
	choices = append(choices, track.Chain...)
	for _, slot := range track.Slots {
		if slot != nil {
			choices = append(choices, *slot)
		}
	}
	patterns := make(map[string]notation.Pattern, len(score.Patterns))
	for _, pattern := range score.Patterns {
		patterns[pattern.Name] = pattern
	}
	for _, authored := range score.Tracks {
		if authored.Name != track.ID {
			continue
		}
		for _, id := range choices {
			source, ok := patterns[id]
			if !ok {
				continue
			}
			pattern, err := project.CompileProjectPattern(score, source, authored)
			if err != nil {
				return nil, err
			}
			if soundpackPatternOnset(&pattern) >= 0 {
				return &pattern, nil
			}
		}
	}
	return nil, nil
}

func soundpackPatternOnset(pattern *project.Pattern) int64 {
	if pattern.Performance != nil && len(pattern.Performance.Notes) > 0 {
		at := pattern.Performance.Notes[0].Tick
		for _, note := range pattern.Performance.Notes[1:] {
			at = min(at, note.Tick)
		}
		return at
	}
	for i, step := range pattern.Data {
		if step != nil && !step.Tie && step.Velocity > 0 {
			return int64(i) * (pattern.DurationTicks() / int64(pattern.Steps))
		}
	}
	return -1
}
