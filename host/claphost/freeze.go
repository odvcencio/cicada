package claphost

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"

	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
	"m31labs.dev/cicada/smf"
)

const (
	freezeBeginPrefix = "// cicada-clap-freeze-begin "
	freezeMetaPrefix  = "// cicada-clap-freeze "
	freezeEndPrefix   = "// cicada-clap-freeze-end "
	freezeSchema      = "cicada.clap.freeze.v1"
)

var validCicadaID = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,63}$`)

// ScheduledEvent is a sample-accurate MIDI note event sent to the plugin worker.
type ScheduledEvent struct {
	Frame int64
	MIDI  [3]byte
	ID    uint32
}

// FreezeOptions configures FreezeInstrument and FreezeEffect.
type FreezeOptions struct {
	Automation      []AutomationLane
	Inserts         []Insert
	PluginSHA256    string
	ScorePath       string
	Track           string
	PluginPath      string
	PluginID        string
	Params          []ParamOverride
	StatePath       string
	Tail            time.Duration
	OutDir          string
	OutWAV          string // optional explicit output WAV path (used by standalone CLI)
	WorkerPath      string
	Timeout         time.Duration
	Write           bool // apply edition-2 score updates to ScorePath
	SkipScoreUpdate bool // render WAV/state/metadata only without planning score updates
}

// FreezeResult describes the frozen audio, plugin state, provenance, and score update.
type FreezeResult struct {
	Automation    []AutomationLane `json:"automation,omitempty"`
	Inserts       []FrozenInsert   `json:"inserts,omitempty"`
	Format        string           `json:"format,omitempty"`
	Schema        string           `json:"schema,omitempty"`
	Mode          string           `json:"mode"`
	Plugin        string           `json:"plugin"`
	PluginID      string           `json:"plugin_id"`
	PluginSHA256  string           `json:"plugin_sha256"`
	SourceTrack   string           `json:"source_track"`
	FrozenTrack   string           `json:"frozen_track,omitempty"`
	AssetID       string           `json:"asset_id,omitempty"`
	ClipID        string           `json:"clip_id,omitempty"`
	PlaceID       string           `json:"place_id,omitempty"`
	WAV           string           `json:"wav"`
	WAVSHA256     string           `json:"wav_sha256"`
	Frames        int64            `json:"frames"`
	Rate          int              `json:"rate"`
	LatencyFrames uint32           `json:"latency_frames"`
	NoteDialect   string           `json:"note_dialect,omitempty"`
	State         string           `json:"state,omitempty"`
	StateSHA256   string           `json:"state_sha256,omitempty"`
	MetadataFile  string           `json:"metadata_file,omitempty"`
	Params        []ParamOverride  `json:"params,omitempty"`
	Score         string           `json:"score,omitempty"`
	ScoreWritten  bool             `json:"score_written"`
	Diff          string           `json:"diff,omitempty"`
	UpdatedSource []byte           `json:"-"`
	created       map[string]os.FileInfo
}

// DiscardUncommitted removes this attempt's files if the host did not
// commit its score. It never deletes files replaced by another writer.
func (r *FreezeResult) DiscardUncommitted() {
	if r == nil || r.ScoreWritten {
		return
	}
	// A failed journal completion or rollback may leave the new score
	// on disk. Preserve any files it could still reference.
	if r.Score != "" && len(r.UpdatedSource) != 0 {
		current, err := os.ReadFile(r.Score)
		if err != nil || bytes.Contains(current, []byte(filepath.Base(r.WAV))) {
			return
		}
	}
	for path, original := range r.created {
		if info, err := os.Lstat(path); err == nil && os.SameFile(original, info) {
			_ = os.Remove(path)
		}
	}
}

func (r *FreezeResult) published(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		r.created[path] = info
	}
	return err
}

// UnfreezeOptions configures Unfreeze.
type UnfreezeOptions struct {
	ScorePath string
	Track     string
	Write     bool
}

// UnfreezeResult reports the result of restoring a frozen track.
type UnfreezeResult struct {
	Format        string `json:"format,omitempty"`
	Schema        string `json:"schema,omitempty"`
	Score         string `json:"score"`
	SourceTrack   string `json:"source_track"`
	FrozenTrack   string `json:"frozen_track"`
	AssetID       string `json:"asset_id"`
	ClipID        string `json:"clip_id"`
	ScoreWritten  bool   `json:"score_written"`
	Diff          string `json:"diff,omitempty"`
	UpdatedSource []byte `json:"-"`
}

type freezeProvenance struct {
	Automation        []AutomationLane `json:"automation,omitempty"`
	Inserts           []FrozenInsert   `json:"inserts,omitempty"`
	Format            string           `json:"format,omitempty"`
	Version           int              `json:"version"`
	Mode              string           `json:"mode"`
	Plugin            string           `json:"plugin"`
	PluginID          string           `json:"plugin_id"`
	PluginSHA256      string           `json:"plugin_sha256"`
	SourceTrack       string           `json:"source_track"`
	FrozenTrack       string           `json:"frozen_track"`
	AssetID           string           `json:"asset_id"`
	ClipID            string           `json:"clip_id"`
	PlaceID           string           `json:"place_id,omitempty"`
	WAV               string           `json:"wav"`
	WAVSHA256         string           `json:"wav_sha256"`
	State             string           `json:"state,omitempty"`
	StateSHA256       string           `json:"state_sha256,omitempty"`
	Frames            int64            `json:"frames"`
	Rate              int              `json:"rate"`
	LatencyFrames     uint32           `json:"latency_frames"`
	Params            []ParamOverride  `json:"params,omitempty"`
	PreviousMute      string           `json:"previous_mute"`
	SceneName         string           `json:"scene_name,omitempty"`
	CreatedScene      string           `json:"created_scene,omitempty"`
	ReplacedSongScene string           `json:"replaced_song_scene,omitempty"`
	AddedEdition      bool             `json:"added_edition,omitempty"`
}

// FreezeInstrument renders a score track's notes through an isolated instrument
// worker, writes a portable stereo WAV + optional state + provenance JSON,
// and prepares/applies clean edition-2 score updates.
func FreezeInstrument(ctx context.Context, opts FreezeOptions) (*FreezeResult, error) {
	return freezeTrack(ctx, opts, false)
}

// FreezeEffect renders a score track's audio stem through an isolated audio-effect
// worker, writes a portable stereo WAV + optional state + provenance JSON,
// and prepares/applies clean edition-2 score updates.
func FreezeEffect(ctx context.Context, opts FreezeOptions) (*FreezeResult, error) {
	return freezeTrack(ctx, opts, true)
}

func freezeTrack(ctx context.Context, opts FreezeOptions, isEffect bool) (*FreezeResult, error) {
	if opts.ScorePath == "" || opts.Track == "" {
		return nil, fmt.Errorf("score path and --track are required")
	}
	if len(opts.Inserts) > MaxInserts {
		return nil, fmt.Errorf("a chain supports at most %d inserts", MaxInserts)
	}
	if opts.Tail < 0 || opts.Tail > 30*time.Second {
		return nil, fmt.Errorf("tail must be between 0s and 30s")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Minute
	}
	worker, absPlugin, pluginPin, err := prepareWorkerAndPlugin(opts.WorkerPath, opts.PluginPath)
	if err != nil {
		return nil, err
	}

	if opts.PluginSHA256 != "" && opts.PluginSHA256 != pluginPin {
		return nil, fmt.Errorf("the live plugin binary changed before freeze")
	}
	absScore, err := filepath.Abs(opts.ScorePath)
	if err != nil {
		return nil, err
	}
	scoreBytes, err := os.ReadFile(absScore)
	if err != nil {
		return nil, err
	}
	if !opts.SkipScoreUpdate && hasFreezeBlockFor(scoreBytes, opts.Track) {
		return nil, fmt.Errorf("track %q is already frozen; unfreeze it first", opts.Track)
	}

	score, ds, err := project.LoadScore(absScore, nil)
	if err != nil {
		return nil, err
	}
	if err := firstScoreError(ds); err != nil {
		return nil, err
	}
	p, ds := project.FromScore(score)
	if err := firstScoreError(ds); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("score could not be compiled")
	}
	if !hasProjectTrack(p, opts.Track) {
		return nil, fmt.Errorf("unknown track %q", opts.Track)
	}
	trackIndex := -1
	for i, t := range p.Tracks {
		if t.ID == opts.Track {
			trackIndex = i
			break
		}
	}
	if !opts.SkipScoreUpdate && len(p.Tracks) >= limits.MaxTracks {
		return nil, fmt.Errorf("a project supports at most %d tracks", limits.MaxTracks)
	}

	pluginID := opts.PluginID
	if pluginID == "" {
		plugins, _, err := ListPlugins(ctx, worker, absPlugin)
		if err != nil {
			return nil, err
		}
		wantFeature := "instrument"
		if isEffect {
			wantFeature = "audio-effect"
		}
		pluginID, err = ChoosePlugin(plugins, wantFeature)
		if err != nil {
			return nil, err
		}
	}

	opts.Automation, err = prepareAutomation(worker, absPlugin, pluginID, opts.Automation)
	if err != nil {
		return nil, err
	}
	opts.PluginPath = absPlugin
	format := pluginFormat(absPlugin)
	projectRoot := resolveProjectRoot(absScore)
	outWAV, err := resolveOutputWAVPath(opts, projectRoot)
	if err != nil {
		return nil, err
	}
	if opts.OutWAV != "" {
		for _, file := range freezeOutputs(outWAV, format, opts) {
			if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("choose a new output path; %s already exists or cannot be checked", file)
			}
		}
	}
	if !opts.SkipScoreUpdate && opts.Write {
		if _, inside := insideDir(projectRoot, outWAV); !inside {
			return nil, fmt.Errorf("output directory must be inside the project folder %s when --write is set", projectRoot)
		}
	}
	if err := os.MkdirAll(filepath.Dir(outWAV), 0755); err != nil {
		return nil, err
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(outWAV), ".cicada-freeze-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)

	preset := "-"
	if opts.StatePath != "" {
		preset, err = filepath.Abs(opts.StatePath)
		if err != nil {
			return nil, err
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	timeline := filepath.Join(stageDir, "transport")
	rawOut := filepath.Join(stageDir, "audio.f32")
	savedState := filepath.Join(stageDir, "state")

	var frames int64
	var latency uint32
	var dialect string
	mode := "instrument"

	if isEffect {
		mode = "effect"
		stemDir := filepath.Join(stageDir, "stems")
		stemOpts := render.Options{
			AssetRoot:  projectRoot,
			AssetDir:   projectRoot,
			SampleRate: SampleRate,
			Bits:       32,
			TailSec:    0,
			StemTracks: []string{opts.Track},
		}
		if _, err := render.Stems(score, stemOpts, stemDir); err != nil {
			return nil, fmt.Errorf("render track %s stem: %w", opts.Track, err)
		}
		stemWAV := filepath.Join(stemDir, fmt.Sprintf("%02d-%s.wav", trackIndex+1, opts.Track))
		rawIn := filepath.Join(stageDir, "in.f32")
		hdr, err := ExtractFloat32RawFromWAV(stemWAV, rawIn)
		if err != nil {
			return nil, fmt.Errorf("extract track %s audio: %w", opts.Track, err)
		}
		tailFrames := int64(opts.Tail) * SampleRate / int64(time.Second)
		frames = hdr.Frames + tailFrames

		if err = writeTransport(timeline, p, frames); err != nil {
			return nil, err
		}
		latency, err = renderEffect(runCtx, worker, timeline, Insert{
			PluginPath: absPlugin, PluginID: pluginID, Params: opts.Params, StatePath: opts.StatePath, Automation: opts.Automation,
		}, rawIn, rawOut, savedState, tailFrames)
		if err != nil {
			return nil, err
		}
	} else {
		events, totalFrames, err := BuildNoteSchedule(p, opts.Track, opts.Tail)
		if err != nil {
			return nil, err
		}
		frames = totalFrames
		schedPath := filepath.Join(stageDir, "schedule")
		if err := WriteNoteSchedule(schedPath, frames, events); err != nil {
			return nil, err
		}
		if err = writeTransport(timeline, p, frames); err != nil {
			return nil, err
		}
		args := []string{absPlugin, pluginID, schedPath, preset, rawOut, savedState}
		for _, param := range opts.Params {
			args = append(args, "-param", fmt.Sprintf("%s=%s", param.ID, strconv.FormatFloat(param.Value, 'g', -1, 64)))
		}
		args, err = automationArgs(args, rawOut+".automation", opts.Automation)
		if err != nil {
			return nil, err
		}
		args = append(args, "-transport", timeline)
		cmd, err := workerCommand(runCtx, worker, absPlugin, args...)
		if err != nil {
			return nil, err
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		report, err := cmd.Output()
		if err != nil {
			return nil, workerError("the offline plugin worker stopped", err, stderr.String())
		}
		var workerOut struct {
			Latency     uint32 `json:"latency_frames"`
			NoteDialect string `json:"note_dialect"`
		}
		if err := decodeLastJSONLine(report, &workerOut); err != nil {
			return nil, fmt.Errorf("the offline plugin worker did not report a result")
		}
		latency = workerOut.Latency
		dialect = workerOut.NoteDialect
	}

	currentPin, err := FileSHA256(absPlugin)
	if err != nil || currentPin != pluginPin {
		return nil, fmt.Errorf("the plugin file changed during the render")
	}

	result := &FreezeResult{
		Automation:    opts.Automation,
		Schema:        freezeSchema,
		Format:        format,
		Mode:          mode,
		Plugin:        absPlugin,
		PluginID:      pluginID,
		PluginSHA256:  pluginPin,
		SourceTrack:   opts.Track,
		WAV:           outWAV,
		Frames:        frames,
		Rate:          SampleRate,
		LatencyFrames: latency,
		NoteDialect:   dialect,
		Params:        append([]ParamOverride(nil), opts.Params...),
		Score:         absScore,
	}

	result.created = make(map[string]os.FileInfo, 3)
	complete := false
	defer func() {
		if !complete {
			result.DiscardUncommitted()
		}
	}()

	rawOut, err = result.renderInserts(runCtx, worker, timeline, stageDir, rawOut, opts.Inserts)
	if err != nil {
		return nil, err
	}
	stagedWAV := filepath.Join(stageDir, "freeze.wav")
	if err := WriteFloat32WAV(stagedWAV, rawOut, SampleRate, frames); err != nil {
		return nil, err
	}
	result.WAVSHA256, err = FileSHA256(stagedWAV)
	if err != nil {
		return nil, err
	}

	var stateOutPath string
	if _, err := os.Stat(savedState); err == nil {
		stateOutPath = outWAV + "." + format + "-state"
		result.StateSHA256, err = FileSHA256(savedState)
		if err != nil {
			return nil, err
		}
		if err := publishFile(savedState, stateOutPath); err != nil {
			return nil, err
		}
		if err := result.published(stateOutPath); err != nil {
			return nil, err
		}
		result.State = stateOutPath
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if err := publishFile(stagedWAV, outWAV); err != nil {
		return nil, err
	}
	if err := result.published(outWAV); err != nil {
		return nil, err
	}

	if !opts.SkipScoreUpdate {
		relWAV := filepath.ToSlash(outWAV)
		if rel, ok := insideDir(projectRoot, outWAV); ok {
			relWAV = rel
		}
		prov, updated, diff, err := planFreezeScoreEdit(scoreBytes, score, p, result, relWAV)
		if err != nil {
			return nil, err
		}
		result.FrozenTrack = prov.FrozenTrack
		result.AssetID = prov.AssetID
		result.ClipID = prov.ClipID
		result.PlaceID = prov.PlaceID
		result.Diff = diff
		result.UpdatedSource = updated

		metaPath := outWAV + "." + format + "-freeze.json"
		if err := writeJSONFile(metaPath, result); err != nil {
			return nil, err
		}
		if err := result.published(metaPath); err != nil {
			return nil, err
		}
		result.MetadataFile = metaPath

		if opts.Write {
			if err := writeAndVerifyScore(absScore, scoreBytes, updated); err != nil {
				return nil, err
			}
			result.ScoreWritten = true
		}
	} else {
		result.FrozenTrack = uniqueIdentifier(opts.Track+"_frozen", trackNamesSet(score))
		result.AssetID = uniqueIdentifier(opts.Track+"_frozen_audio", assetNamesSet(score))
		result.ClipID = uniqueIdentifier(opts.Track+"_frozen_clip", clipAndPatternNamesSet(score))
	}

	complete = true
	return result, nil
}

// Unfreeze restores the muted original track and removes the frozen audio track,
// clip, asset, and provenance block cleanly.
func Unfreeze(opts UnfreezeOptions) (*UnfreezeResult, error) {
	if opts.ScorePath == "" || opts.Track == "" {
		return nil, fmt.Errorf("score path and --track are required")
	}
	absScore, err := filepath.Abs(opts.ScorePath)
	if err != nil {
		return nil, err
	}
	scoreBytes, err := os.ReadFile(absScore)
	if err != nil {
		return nil, err
	}
	prov, updated, diff, err := planUnfreezeScoreEdit(scoreBytes, opts.Track)
	if err != nil {
		return nil, err
	}
	if opts.Write {
		if err := writeAndVerifyScore(absScore, scoreBytes, updated); err != nil {
			return nil, err
		}
	}
	return &UnfreezeResult{
		Schema:        freezeSchema,
		Format:        prov.Format,
		Score:         absScore,
		SourceTrack:   prov.SourceTrack,
		FrozenTrack:   prov.FrozenTrack,
		AssetID:       prov.AssetID,
		ClipID:        prov.ClipID,
		ScoreWritten:  opts.Write,
		Diff:          diff,
		UpdatedSource: updated,
	}, nil
}

// BuildNoteSchedule extracts sample-accurate note events for one track from a compiled project.
func BuildNoteSchedule(p *project.Project, track string, tail time.Duration) ([]ScheduledEvent, int64, error) {
	index := -1
	for i, t := range p.Tracks {
		if t.ID == track {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, 0, fmt.Errorf("unknown track %q", track)
	}
	midi, err := smf.FromProject(p, 0)
	if err != nil {
		return nil, 0, err
	}
	chunk := midi.Tracks[index+1]
	if len(chunk.Notes) == 0 {
		return nil, 0, fmt.Errorf("track %s has no scheduled notes", track)
	}
	clock, err := project.NewTempoMap(p.MeterMap(), SampleRate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return nil, 0, err
	}
	frame := clock.SampleAtTick
	songEnd := p.SongEndTick()
	if p.Arrange != nil {
		songEnd = 0
		for _, place := range p.Arrange.Placements {
			songEnd = max(songEnd, place.AtTick+place.LengthTicks)
		}
	}
	if len(chunk.Groups) > 0 || len(chunk.Events) > 0 {
		return nil, 0, fmt.Errorf("plugin freeze accepts notes and velocity; shared gestures and MIDI controller lanes require an external host")
	}
	events := make([]ScheduledEvent, 0, 2*len(chunk.Notes))
	frames := frame(songEnd) + int64(tail)*SampleRate/int64(time.Second)
	for i, n := range chunk.Notes {
		if n.Gesture != nil {
			return nil, 0, fmt.Errorf("plugin freeze accepts notes and velocity; per-note gestures require an external host")
		}
		start, end := frame(n.Tick), frame(n.Tick+n.Dur)
		end = max(start+1, end)
		frames = max(frames, end+1)
		id := uint32(i + 1)
		events = append(events,
			ScheduledEvent{Frame: start, MIDI: [3]byte{0x90 | n.Chan, n.Note, n.Vel}, ID: id},
			ScheduledEvent{Frame: end, MIDI: [3]byte{0x80 | n.Chan, n.Note, 0}, ID: id},
		)
	}
	if frames > 300*SampleRate || len(events) > 2000000 {
		return nil, 0, fmt.Errorf("plugin freeze supports at most five minutes and two million events")
	}
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Frame == b.Frame {
			return a.MIDI[0]&0xf0 < b.MIDI[0]&0xf0
		}
		return a.Frame < b.Frame
	})
	return events, frames, nil
}

// WriteNoteSchedule serializes scheduled events in the CICCLAP2 binary format.
func WriteNoteSchedule(path string, frames int64, events []ScheduledEvent) error {
	var buf bytes.Buffer
	buf.WriteString("CICCLAP2")
	var data [16]byte
	binary.LittleEndian.PutUint32(data[:4], SampleRate)
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(events)))
	binary.LittleEndian.PutUint64(data[8:16], uint64(frames))
	buf.Write(data[:])
	for _, e := range events {
		binary.LittleEndian.PutUint64(data[:8], uint64(e.Frame))
		copy(data[8:11], e.MIDI[:])
		binary.LittleEndian.PutUint32(data[11:15], e.ID)
		buf.Write(data[:15])
	}
	return os.WriteFile(path, buf.Bytes(), 0600)
}

func freezeOutputs(wav, format string, opts FreezeOptions) []string {
	paths := []string{wav, wav + "." + format + "-state"}
	for i, fx := range opts.Inserts {
		paths = append(paths, insertStatePath(wav, i, pluginFormat(fx.PluginPath)))
	}
	if !opts.SkipScoreUpdate {
		paths = append(paths, wav+"."+format+"-freeze.json")
	}
	return paths
}

func resolveOutputWAVPath(opts FreezeOptions, projectRoot string) (string, error) {
	if opts.OutWAV != "" {
		return filepath.Abs(opts.OutWAV)
	}
	format := pluginFormat(opts.PluginPath)
	dir := opts.OutDir
	if dir == "" {
		dir = filepath.Join(projectRoot, "audio", format+"-freeze")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	base := "frozen-" + sanitizeFilename(opts.Track)
	for i := 1; i < 10000; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		candidate := filepath.Join(absDir, name+".wav")
		free := true
		for _, path := range freezeOutputs(candidate, format, opts) {
			if _, err := os.Lstat(path); err == nil {
				free = false
				break
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		if free {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not allocate output WAV name in %s", absDir)
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "track"
	}
	return b.String()
}

func resolveProjectRoot(absScore string) string {
	dir := filepath.Dir(absScore)
	for cur := dir; ; {
		if _, err := os.Stat(filepath.Join(cur, "cicada.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return dir
}

func insideDir(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func publishFile(src, dst string) error {
	// The source is always staged beside the destination. A hard link is an
	// atomic, no-clobber publication; falling back to WriteFile here could
	// overwrite an unrelated project asset after a race.
	return os.Link(src, dst)
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func writeAndVerifyScore(scorePath string, before, after []byte) error {
	if err := writeAtomic(scorePath, after); err != nil {
		return err
	}
	_, ds, err := project.LoadScore(scorePath, nil)
	if err != nil || firstScoreError(ds) != nil {
		_ = writeAtomic(scorePath, before)
		if err != nil {
			return err
		}
		return fmt.Errorf("updated score failed validation: %w", firstScoreError(ds))
	}
	return nil
}

func writeAtomic(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cicada-clap-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

type textPatch struct {
	start, end int
	text       string
}

func applyPatches(src []byte, patches []textPatch) ([]byte, error) {
	sort.Slice(patches, func(i, j int) bool {
		if patches[i].start != patches[j].start {
			return patches[i].start > patches[j].start
		}
		return patches[i].end > patches[j].end
	})
	for i := 1; i < len(patches); i++ {
		if patches[i].end > patches[i-1].start {
			return nil, fmt.Errorf("overlapping source patches")
		}
	}
	out := bytes.Clone(src)
	for _, p := range patches {
		if p.start < 0 || p.end < p.start || p.end > len(out) {
			return nil, fmt.Errorf("source patch out of range")
		}
		next := make([]byte, 0, len(out)-(p.end-p.start)+len(p.text))
		next = append(next, out[:p.start]...)
		next = append(next, p.text...)
		next = append(next, out[p.end:]...)
		out = next
	}
	return out, nil
}

func detectNewline(src []byte) string {
	if bytes.Contains(src, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func hasCicada2Header(src []byte) bool {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		return trimmed == "cicada 2"
	}
	return false
}

func planFreezeScoreEdit(before []byte, score *notation.Score, p *project.Project, res *FreezeResult, relWAV string) (freezeProvenance, []byte, string, error) {
	nl := detectNewline(before)
	working := bytes.Clone(before)
	addedEdition := false
	if score.Version != 2 && !hasCicada2Header(working) {
		working = append([]byte("cicada 2"+nl), working...)
		addedEdition = true
	}

	root, walker, err := notation.ParseTree(working)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}

	sourceDecl := findNamedDecl(root, walker, "track_decl", res.SourceTrack)
	if sourceDecl == nil {
		return freezeProvenance{}, nil, "", fmt.Errorf("track %s is not declared in %s", res.SourceTrack, res.Score)
	}

	frozenTrack := uniqueIdentifier(res.SourceTrack+"_frozen", trackNamesSet(score))
	assetID := uniqueIdentifier(res.SourceTrack+"_frozen_audio", assetNamesSet(score))
	clipID := uniqueIdentifier(res.SourceTrack+"_frozen_clip", clipAndPatternNamesSet(score))

	var patches []textPatch
	previousMute, mutePatch, err := muteTrackPatch(working, walker, sourceDecl, nl)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}
	patches = append(patches, mutePatch)

	trackInsertAt := int(sourceDecl.EndByte())
	trackSep := trailingNewlineRun(working, trackInsertAt, nl)
	if trackSep == "" {
		trackSep = nl + nl
	}
	patches = append(patches, textPatch{
		start: trackInsertAt,
		end:   trackInsertAt,
		text:  trackSep + "track " + frozenTrack + " audio {}",
	})

	prov := freezeProvenance{
		Automation:    res.Automation,
		Inserts:       res.Inserts,
		Version:       1,
		Format:        res.Format,
		Mode:          res.Mode,
		Plugin:        res.Plugin,
		PluginID:      res.PluginID,
		PluginSHA256:  res.PluginSHA256,
		SourceTrack:   res.SourceTrack,
		FrozenTrack:   frozenTrack,
		AssetID:       assetID,
		ClipID:        clipID,
		WAV:           relWAV,
		WAVSHA256:     res.WAVSHA256,
		State:         res.State,
		StateSHA256:   res.StateSHA256,
		Frames:        res.Frames,
		Rate:          res.Rate,
		LatencyFrames: res.LatencyFrames,
		Params:        res.Params,
		PreviousMute:  previousMute,
		AddedEdition:  addedEdition,
	}

	if score.Arrange != nil {
		arrangeDecl := findFirstDecl(root, walker, "arrange_decl")
		if arrangeDecl == nil {
			return freezeProvenance{}, nil, "", fmt.Errorf("arrange block is not in %s", res.Score)
		}
		placeID := uniqueIdentifier(res.SourceTrack+"_frozen_place", placementNamesSet(score))
		prov.PlaceID = placeID

		songEnd := p.SongEndTick()
		if p.Arrange != nil {
			songEnd = 0
			for _, pl := range p.Arrange.Placements {
				songEnd = max(songEnd, pl.AtTick+pl.LengthTicks)
			}
		}
		framesTicks := int64(math.Ceil(float64(res.Frames) * float64(p.TempoMilli) * float64(seq.PPQ) / (float64(res.Rate) * 60000)))
		lengthTicks := max(songEnd, max(1, framesTicks))
		closeAt := int(arrangeDecl.EndByte()) - 1
		placeLine := fmt.Sprintf("  place %s %s %s { at = @1.1.1 length = %dticks }%s", placeID, frozenTrack, clipID, lengthTicks, nl)
		if closeAt > 0 && working[closeAt-1] != '\n' {
			placeLine = nl + placeLine
		}
		patches = append(patches, textPatch{start: closeAt, end: closeAt, text: placeLine})
	} else if len(score.Song) > 0 {
		firstScene := score.Song[0].Scene
		occurrences := 0
		for _, entry := range score.Song {
			if entry.Scene == firstScene {
				occurrences++
			}
		}
		sceneDecl := findNamedDecl(root, walker, "scene_decl", firstScene)
		if sceneDecl == nil {
			return freezeProvenance{}, nil, "", fmt.Errorf("scene %s is not in %s", firstScene, res.Score)
		}
		if occurrences == 1 {
			closeAt := int(sceneDecl.EndByte()) - 1
			bindLine := fmt.Sprintf("  %s = %s%s", frozenTrack, clipID, nl)
			if closeAt > 0 && working[closeAt-1] != '\n' {
				bindLine = nl + bindLine
			}
			patches = append(patches, textPatch{start: closeAt, end: closeAt, text: bindLine})
			prov.SceneName = firstScene
		} else {
			createdScene := uniqueIdentifier(firstScene+"_freeze", sceneNamesSet(score))
			sceneText := string(working[sceneDecl.StartByte():sceneDecl.EndByte()])
			insertIdx := strings.LastIndex(sceneText, "}")
			if insertIdx < 0 {
				return freezeProvenance{}, nil, "", fmt.Errorf("malformed scene %s", firstScene)
			}
			cloned := strings.Replace(sceneText[:insertIdx], "scene "+firstScene, "scene "+createdScene, 1)
			if !strings.HasSuffix(cloned, "\n") {
				cloned += nl
			}
			cloned += "  " + frozenTrack + " = " + clipID + nl + "}"
			sceneSep := trailingNewlineRun(working, int(sceneDecl.EndByte()), nl)
			if sceneSep == "" {
				sceneSep = nl + nl
			}
			patches = append(patches, textPatch{
				start: int(sceneDecl.EndByte()),
				end:   int(sceneDecl.EndByte()),
				text:  sceneSep + cloned,
			})
			songDecl := findFirstDecl(root, walker, "song_decl")
			if songDecl == nil {
				return freezeProvenance{}, nil, "", fmt.Errorf("song block is not in %s", res.Score)
			}
			firstEntry := firstSongEntrySceneNode(songDecl, walker)
			if firstEntry == nil {
				return freezeProvenance{}, nil, "", fmt.Errorf("song has no entries")
			}
			patches = append(patches, textPatch{
				start: int(firstEntry.StartByte()),
				end:   int(firstEntry.EndByte()),
				text:  createdScene,
			})
			prov.SceneName = createdScene
			prov.CreatedScene = createdScene
			prov.ReplacedSongScene = firstScene
		}
	} else if len(score.Scenes) > 0 {
		firstScene := score.Scenes[0].Name
		sceneDecl := findNamedDecl(root, walker, "scene_decl", firstScene)
		if sceneDecl == nil {
			return freezeProvenance{}, nil, "", fmt.Errorf("scene %s is not in %s", firstScene, res.Score)
		}
		closeAt := int(sceneDecl.EndByte()) - 1
		bindLine := fmt.Sprintf("  %s = %s%s", frozenTrack, clipID, nl)
		if closeAt > 0 && working[closeAt-1] != '\n' {
			bindLine = nl + bindLine
		}
		patches = append(patches, textPatch{start: closeAt, end: closeAt, text: bindLine})
		prov.SceneName = firstScene
	} else {
		return freezeProvenance{}, nil, "", fmt.Errorf("score has no song, scenes, or arrange block")
	}

	patched, err := applyPatches(working, patches)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}

	metaJSON, err := json.Marshal(prov)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}
	block := fmt.Sprintf("%s%s%s%s%s%s%sasset %s %s {%s  sha256 = %s%s  format = wav%s  frames = %d%s  rate = %dHz%s  channels = 2%s  source = generated%s}%sclip %s %s {%s  start = 0frames%s  end = %dframes%s}%s%s%s%s",
		nl,
		freezeBeginPrefix, res.SourceTrack, nl,
		freezeMetaPrefix, string(metaJSON), nl,
		assetID, strconv.Quote(relWAV), nl,
		strconv.Quote(res.WAVSHA256), nl, nl,
		res.Frames, nl,
		res.Rate, nl, nl, nl, nl,
		clipID, assetID, nl,
		nl,
		res.Frames, nl, nl,
		freezeEndPrefix, res.SourceTrack, nl,
	)
	if len(patched) > 0 && patched[len(patched)-1] != '\n' {
		block = nl + block
	}
	updated := append(patched, []byte(block)...)

	if parsed, ds := notation.ParseEdition(updated, 2); parsed == nil || firstScoreError(ds) != nil {
		return freezeProvenance{}, nil, "", fmt.Errorf("frozen score update failed syntax check: %v", firstScoreError(ds))
	}

	return prov, updated, unifiedLineDiff(before, updated), nil
}

func planUnfreezeScoreEdit(before []byte, track string) (freezeProvenance, []byte, string, error) {
	prov, blockStart, blockEnd, err := findFreezeBlock(before, track)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}

	nl := detectNewline(before)
	// Strip the managed block and any single blank line immediately preceding it.
	removeStart := blockStart
	if removeStart >= len(nl) && string(before[removeStart-len(nl):removeStart]) == nl {
		removeStart -= len(nl)
	}
	var patches []textPatch
	patches = append(patches, textPatch{start: removeStart, end: blockEnd, text: ""})

	root, walker, err := notation.ParseTree(before)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}

	if frozenDecl := findNamedDecl(root, walker, "track_decl", prov.FrozenTrack); frozenDecl != nil {
		start, end := expandDeclRemovalBounds(before, int(frozenDecl.StartByte()), int(frozenDecl.EndByte()), nl)
		patches = append(patches, textPatch{start: start, end: end, text: ""})
	}

	if sourceDecl := findNamedDecl(root, walker, "track_decl", prov.SourceTrack); sourceDecl != nil {
		if patch, ok := restoreMutePatch(before, walker, sourceDecl, prov.PreviousMute, nl); ok {
			patches = append(patches, patch)
		}
	}

	if prov.PlaceID != "" {
		if arrangeDecl := findFirstDecl(root, walker, "arrange_decl"); arrangeDecl != nil {
			for i := 0; i < arrangeDecl.NamedChildCount(); i++ {
				child := arrangeDecl.NamedChild(i)
				if walker.Type(child) == "place_decl" && walker.Text(walker.Field(child, "name")) == prov.PlaceID {
					start, end := expandBlockItemRemovalBounds(before, int(child.StartByte()), int(child.EndByte()), nl)
					patches = append(patches, textPatch{start: start, end: end, text: ""})
					break
				}
			}
		}
	}

	if prov.CreatedScene != "" {
		if createdDecl := findNamedDecl(root, walker, "scene_decl", prov.CreatedScene); createdDecl != nil {
			start, end := expandDeclRemovalBounds(before, int(createdDecl.StartByte()), int(createdDecl.EndByte()), nl)
			patches = append(patches, textPatch{start: start, end: end, text: ""})
		}
		if songDecl := findFirstDecl(root, walker, "song_decl"); songDecl != nil {
			if firstEntry := firstSongEntrySceneNode(songDecl, walker); firstEntry != nil && walker.Text(firstEntry) == prov.CreatedScene {
				patches = append(patches, textPatch{
					start: int(firstEntry.StartByte()),
					end:   int(firstEntry.EndByte()),
					text:  prov.ReplacedSongScene,
				})
			}
		}
	} else if prov.SceneName != "" {
		if sceneDecl := findNamedDecl(root, walker, "scene_decl", prov.SceneName); sceneDecl != nil {
			for i := 0; i < sceneDecl.NamedChildCount(); i++ {
				child := sceneDecl.NamedChild(i)
				if walker.Type(child) == "scene_assignment" && walker.Text(walker.Field(child, "target")) == prov.FrozenTrack {
					start, end := expandBlockItemRemovalBounds(before, int(child.StartByte()), int(child.EndByte()), nl)
					patches = append(patches, textPatch{start: start, end: end, text: ""})
					break
				}
			}
		}
	}

	if prov.AddedEdition && bytes.HasPrefix(before, []byte("cicada 2"+nl)) {
		patches = append(patches, textPatch{start: 0, end: len("cicada 2" + nl), text: ""})
	}

	updated, err := applyPatches(before, patches)
	if err != nil {
		return freezeProvenance{}, nil, "", err
	}
	return prov, updated, unifiedLineDiff(before, updated), nil
}

func trailingNewlineRun(src []byte, pos int, nl string) string {
	var b strings.Builder
	for pos+len(nl) <= len(src) && string(src[pos:pos+len(nl)]) == nl {
		b.WriteString(nl)
		pos += len(nl)
	}
	return b.String()
}

func expandDeclRemovalBounds(src []byte, start, end int, nl string) (int, int) {
	// Remove the preceding newline run so A + sep + decl + sep + B returns to A + sep + B.
	for start >= len(nl) && string(src[start-len(nl):start]) == nl {
		start -= len(nl)
	}
	return start, end
}

func expandBlockItemRemovalBounds(src []byte, start, end int, nl string) (int, int) {
	start, end = expandRemovalBounds(src, start, end, nl)
	if start >= len(nl) && string(src[start-len(nl):start]) == nl && end < len(src) && src[end] == '}' {
		prevLineEnd := start - len(nl)
		prevLineStart := strings.LastIndexByte(string(src[:prevLineEnd]), '\n') + 1
		if strings.Contains(string(src[prevLineStart:prevLineEnd]), "{") {
			start = prevLineEnd
		}
	}
	return start, end
}

func expandRemovalBounds(src []byte, start, end int, nl string) (int, int) {
	for start > 0 && (src[start-1] == ' ' || src[start-1] == '\t') {
		start--
	}
	if end+len(nl) <= len(src) && string(src[end:end+len(nl)]) == nl {
		end += len(nl)
	}
	return start, end
}

func muteTrackPatch(src []byte, walker *walk.Walker, trackDecl *gts.Node, nl string) (string, textPatch, error) {
	if param := findTrackMuteParam(walker, trackDecl); param != nil {
		val := walker.Field(param, "value")
		prev := walker.Text(val)
		return prev, textPatch{start: int(val.StartByte()), end: int(val.EndByte()), text: "on"}, nil
	}
	declText := string(src[trackDecl.StartByte():trackDecl.EndByte()])
	closeRel := strings.LastIndex(declText, "}")
	if closeRel < 0 {
		return "", textPatch{}, fmt.Errorf("malformed track declaration")
	}
	closeAbs := int(trackDecl.StartByte()) + closeRel
	openRel := strings.Index(declText, "{")
	if openRel >= 0 && strings.TrimSpace(declText[openRel+1:closeRel]) == "" {
		openAbs := int(trackDecl.StartByte()) + openRel
		return "absent", textPatch{start: openAbs + 1, end: closeAbs, text: nl + "  mute = on" + nl}, nil
	}
	insert := "  mute = on" + nl
	if closeAbs > 0 && src[closeAbs-1] != '\n' {
		insert = nl + insert
	}
	return "absent", textPatch{start: closeAbs, end: closeAbs, text: insert}, nil
}

func restoreMutePatch(src []byte, walker *walk.Walker, trackDecl *gts.Node, previousMute, nl string) (textPatch, bool) {
	param := findTrackMuteParam(walker, trackDecl)
	if param == nil {
		return textPatch{}, false
	}
	switch previousMute {
	case "absent":
		start, end := expandRemovalBounds(src, int(param.StartByte()), int(param.EndByte()), nl)
		// If the track had only `mute = on`, collapse back to `{}`.
		declText := string(src[trackDecl.StartByte():trackDecl.EndByte()])
		openRel := strings.Index(declText, "{")
		closeRel := strings.LastIndex(declText, "}")
		if openRel >= 0 && closeRel > openRel {
			openAbs := int(trackDecl.StartByte()) + openRel
			closeAbs := int(trackDecl.StartByte()) + closeRel
			beforeMute := strings.TrimSpace(string(src[openAbs+1 : start]))
			afterMute := strings.TrimSpace(string(src[end:closeAbs]))
			if beforeMute == "" && afterMute == "" {
				return textPatch{start: openAbs + 1, end: closeAbs, text: ""}, true
			}
		}
		return textPatch{start: start, end: end, text: ""}, true
	case "off", "on":
		val := walker.Field(param, "value")
		return textPatch{start: int(val.StartByte()), end: int(val.EndByte()), text: previousMute}, true
	default:
		return textPatch{}, false
	}
}

func findTrackMuteParam(walker *walk.Walker, trackDecl *gts.Node) *gts.Node {
	for i := 0; i < trackDecl.NamedChildCount(); i++ {
		child := trackDecl.NamedChild(i)
		var param *gts.Node
		if walker.Type(child) == "mix_setting" && child.NamedChildCount() > 0 && walker.Type(child.NamedChild(0)) == "param_decl" {
			param = child.NamedChild(0)
		} else if walker.Type(child) == "param_decl" {
			param = child
		}
		if param != nil && walker.Text(walker.Field(param, "name")) == "mute" {
			return param
		}
	}
	return nil
}

func findNamedDecl(root *gts.Node, walker *walk.Walker, kind, name string) *gts.Node {
	for i := 0; i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if walker.Type(n) == kind && walker.Text(walker.Field(n, "name")) == name {
			return n
		}
	}
	return nil
}

func findFirstDecl(root *gts.Node, walker *walk.Walker, kind string) *gts.Node {
	for i := 0; i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if walker.Type(n) == kind {
			return n
		}
	}
	return nil
}

func firstSongEntrySceneNode(songDecl *gts.Node, walker *walk.Walker) *gts.Node {
	for i := 0; i < songDecl.NamedChildCount(); i++ {
		child := songDecl.NamedChild(i)
		if walker.Type(child) == "song_entry" {
			return walker.Field(child, "scene")
		}
	}
	return nil
}

func hasFreezeBlockFor(src []byte, track string) bool {
	_, _, _, err := findFreezeBlock(src, track)
	return err == nil
}

func findFreezeBlock(src []byte, track string) (freezeProvenance, int, int, error) {
	lines := strings.SplitAfter(string(src), "\n")
	offset := 0
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, freezeBeginPrefix) {
			blockStart := offset
			var prov freezeProvenance
			hasProv := false
			endOffset := offset + len(line)
			for j := i + 1; j < len(lines); j++ {
				inner := lines[j]
				endOffset += len(inner)
				innerTrimmed := strings.TrimSpace(inner)
				if strings.HasPrefix(innerTrimmed, freezeMetaPrefix) {
					raw := strings.TrimPrefix(innerTrimmed, freezeMetaPrefix)
					if json.Unmarshal([]byte(raw), &prov) == nil {
						hasProv = true
					}
				}
				if strings.HasPrefix(innerTrimmed, freezeEndPrefix) {
					if hasProv && (prov.SourceTrack == track || prov.FrozenTrack == track) {
						return prov, blockStart, endOffset, nil
					}
					break
				}
			}
		}
		offset += len(line)
	}
	return freezeProvenance{}, 0, 0, fmt.Errorf("track %q has no frozen plugin state to unfreeze", track)
}

func uniqueIdentifier(base string, used map[string]bool) string {
	clean := sanitizeID(base)
	if !used[clean] && clean != "off" && clean != "keep" && clean != "stop" && clean != "music" && clean != "sfx" {
		return clean
	}
	for i := 2; i < 10000; i++ {
		suffix := "_" + strconv.Itoa(i)
		prefix := clean
		if len(prefix)+len(suffix) > 64 {
			prefix = prefix[:64-len(suffix)]
		}
		candidate := prefix + suffix
		if !used[candidate] {
			return candidate
		}
	}
	return clean
}

func sanitizeID(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || (out[0] >= '0' && out[0] <= '9') || out[0] == '-' {
		out = "p_" + out
	}
	if len(out) > 64 {
		out = out[:64]
	}
	if !validCicadaID.MatchString(out) {
		return "frozen_track"
	}
	return out
}

func trackNamesSet(s *notation.Score) map[string]bool {
	m := map[string]bool{}
	for _, t := range s.Tracks {
		m[t.Name] = true
	}
	return m
}

func assetNamesSet(s *notation.Score) map[string]bool {
	m := map[string]bool{}
	for _, a := range s.Assets {
		m[a.Name] = true
	}
	return m
}

func clipAndPatternNamesSet(s *notation.Score) map[string]bool {
	m := map[string]bool{}
	for _, c := range s.Clips {
		m[c.Name] = true
	}
	for _, p := range s.Patterns {
		m[p.Name] = true
	}
	return m
}

func placementNamesSet(s *notation.Score) map[string]bool {
	m := map[string]bool{}
	if s.Arrange != nil {
		for _, p := range s.Arrange.Placements {
			m[p.Name] = true
		}
	}
	return m
}

func sceneNamesSet(s *notation.Score) map[string]bool {
	m := map[string]bool{}
	for _, sc := range s.Scenes {
		m[sc.Name] = true
	}
	return m
}

func hasProjectTrack(p *project.Project, name string) bool {
	for _, t := range p.Tracks {
		if t.ID == name {
			return true
		}
	}
	return false
}

func firstScoreError(ds []notation.Diagnostic) error {
	for _, d := range ds {
		if d.Severity == "error" {
			return fmt.Errorf("%s: %s", d.Code, d.Message)
		}
	}
	return nil
}

func unifiedLineDiff(before, after []byte) string {
	if bytes.Equal(before, after) {
		return ""
	}
	oldLines := strings.Split(strings.TrimSuffix(string(before), "\n"), "\n")
	newLines := strings.Split(strings.TrimSuffix(string(after), "\n"), "\n")
	var out strings.Builder
	fmt.Fprintf(&out, "@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines))
	for _, line := range oldLines {
		out.WriteString("-" + line + "\n")
	}
	for _, line := range newLines {
		out.WriteString("+" + line + "\n")
	}
	return out.String()
}
