// Package scoreaudition describes what a rendered Cicada score sounds like.
// It renders the mix and per-track stems in process, then measures key,
// chords, timbre and rhythm so a score can be checked without listening.
// It is a host package: the kernel does not depend on it.
package scoreaudition

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"

	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// FormatVersion names the JSON schema of Report. Schema names it the way the
// other --json formats do; both stay.
const (
	FormatVersion = "cicada.audition/1"
	Schema        = "cicada.audition.v1"
)

// Options selects the render and the bar range.
type Options struct {
	SampleRate int // default 48000
	From       int // zero-based first bar
	Bars       int // zero analyzes through the song end
	AssetDir   string
	// AssetRoot is the project root assets resolve under. It wins over
	// AssetDir, which wins over the folder of ScorePath, which wins over
	// the working directory: see Roots.
	AssetRoot string
	// PackRoot is the root sampler packs resolve under; empty means the
	// asset root.
	PackRoot string
	// ScorePath, when set, names the score file the analysis is for. Only
	// its folder is used, and only when neither AssetRoot nor AssetDir is
	// set, so an isolated project resolves its packs regardless of the
	// process working directory.
	ScorePath string
	TempDir   string // default os.TempDir()
	// MaxResidentPCM caps the decoded PCM of the score's sampler packs, in
	// bytes. Zero selects the default cap. The compile that reads the track
	// kinds and the render that makes the stems share one copy of each pack.
	MaxResidentPCM int64
	// Tracks, when not empty, limits the analysis to these tracks and the
	// mix: only their stems are written and read. An unknown name is a
	// *render.UnknownTrackError.
	Tracks []string
	// Peaks is how many true-peak moments to list: zero selects DefaultPeaks,
	// a negative value lists none.
	Peaks int
	// NoBands skips band ownership (bands, bars[].bands, sections[].bands and
	// the tracks' band levels), which takes about an eighth of an audition's
	// CPU time.
	NoBands bool
	// NoPictures skips spectrogram rows used only by Pictures.
	NoPictures bool
	// Jobs is the most render lanes the stem render may use, as
	// render.Options.Jobs: zero, the default, renders serially, and
	// render.AutoJobs picks the automatic count. Every value gives the same
	// stems and the same report.
	Jobs int
	// Macros overrides named live-block macros (normalized 0..1).
	Macros map[string]float64
	// State holds a named live-block state's scene steady.
	State string
	// Against, when non-empty, compares the rendered mix against this reference WAV file.
	Against string
	// Target, when non-empty, compares the rendered mix against a built-in genre target
	// (ambient, house, jungle, neosoul, ukg). Mutually exclusive with Against.
	Target string
	// Pitch, when set, measures the pitch each note of a pitched track sounds
	// (cicada prove). It adds to Analysis.Pitch and changes nothing in Report.
	Pitch *PitchOptions
	// TargetStyle, when set, records that Target was reached through a style
	// card's mix_target; the report repeats it as target_style.
	TargetStyle *TargetStyle
}

// TargetStyle says which style a --target comparison came from: the style id,
// the genre target its card names, and the card's mix_target_fit ("close" or
// "loose").
type TargetStyle struct {
	Style     string `json:"style"`
	MixTarget string `json:"mix_target"`
	Fit       string `json:"fit"`
}

type Report struct {
	Schema       string          `json:"schema"`
	Format       string          `json:"format"`
	Title        string          `json:"title"`
	SampleRate   int             `json:"sample_rate"`
	Score        Facts           `json:"score"`
	HeardKey     []keyGuess      `json:"heard_key"`    // from the summed pitched stems
	FullMixKey   []keyGuess      `json:"full_mix_key"` // from the whole mix, drums included
	AudibilityDB float64         `json:"audibility_db"`
	MaskedBars   int             `json:"masked_bars"`
	Bars         []BarReport     `json:"bars"`
	Tracks       []TrackReport   `json:"tracks"`
	Sections     []SectionReport `json:"sections"`
	Mismatches   int             `json:"harmony_mismatches"`
	Images       []string        `json:"images,omitempty"`

	// Fields below were added within cicada.audition/1.

	// TrackMeasures says where each track is measured: "in_mix", after the
	// gain of its group buses. A report without it measured each track on its
	// own stem, before the buses: level_vs_loudest_db, energy_share_pct and
	// band_vs_mix_db then mean the track alone, and band_vs_mix_db covered the
	// whole range.
	TrackMeasures string `json:"track_measures"`

	// SelectedTracks lists the tracks chosen with Options.Tracks, in score
	// order; absent when every track is analyzed.
	SelectedTracks []string        `json:"selected_tracks,omitempty"`
	Loudness       *LoudnessReport `json:"loudness,omitempty"`
	Bands          *BandsReport    `json:"bands,omitempty"`
	Activity       *ActivityReport `json:"activity,omitempty"`
	Peaks          []PeakReport    `json:"peaks"`
	// Pictures lists every image file written to -o, with its bar range.
	Pictures  []Picture            `json:"pictures,omitempty"`
	Reference *ReferenceComparison `json:"reference,omitempty"`
	// TargetStyle is set when --target named a style id: the style, the genre
	// target it maps to and how well that target fits the style.
	TargetStyle *TargetStyle `json:"target_style,omitempty"`

	// Advice lists what the measures say, in a stable order; always present,
	// [] when there is nothing to say. KeyReading compares the written key to
	// the heard key; StereoMix compares the mix's side to its mid.
	Advice     []Advice         `json:"advice"`
	KeyReading *KeyReading      `json:"key_reading,omitempty"`
	StereoMix  *StereoMixReport `json:"stereo_mix,omitempty"`

	rhythmGroups []int
	// windowS is the length of the measured window in seconds.
	windowS float64
}

type Facts struct {
	TempoBPM float64 `json:"tempo_bpm"`
	// Meter and TicksPerBar describe an effective meter declaration; both are
	// omitted when the song uses the default 4/4.
	Meter       string       `json:"meter,omitempty"`
	TicksPerBar int64        `json:"ticks_per_bar,omitempty"`
	WrittenKey  string       `json:"written_key"`
	SongBars    int          `json:"song_bars"`
	FromBar     int          `json:"from_bar"`
	Bars        int          `json:"bars"`
	Swing       []SwingGroup `json:"swing,omitempty"`
	// Feel lists the nudges and lane swings of the patterns that play in the
	// analyzed bars. Nudges are as written; the whole step-pattern set also
	// starts later by the earliest early nudge.
	Feel []FeelFact `json:"feel,omitempty"`
	// TempoChanges lists the scene tempo steps that govern the analyzed bars.
	// When the range starts after a change, the first entry is the tempo at
	// the first analyzed bar. tempo_bpm stays the score tempo.
	TempoChanges []TempoChange `json:"tempo_changes,omitempty"`
}

// TempoChange says that from Bar (one-based) the tempo is BPM.
type TempoChange struct {
	Bar int     `json:"bar"`
	BPM float64 `json:"bpm"`
}

// SwingGroup lists the tracks and patterns that share one swing value.
type SwingGroup struct {
	SwingPercent float64  `json:"swing_percent"`
	Tracks       []string `json:"tracks"`
	Patterns     []string `json:"patterns"`
}

// FeelFact is one pattern's nudge, or one drum lane's swing and nudge.
type FeelFact struct {
	Pattern      string  `json:"pattern"`
	Lane         string  `json:"lane,omitempty"`
	SwingPercent float64 `json:"swing_percent,omitempty"`
	NudgeTicks   *int16  `json:"nudge_ticks,omitempty"`
}

type BarReport struct {
	Bar          int           `json:"bar"`
	WrittenNotes []string      `json:"written_notes"`
	Written      string        `json:"written"`
	Heard        string        `json:"heard"`
	HeardFit     float64       `json:"heard_fit"`
	MixRMSdBFS   float64       `json:"mix_rms_dbfs"`
	Stereo       *StereoReport `json:"stereo,omitempty"` // nil when the bar is silent
	AudibilityDB float64       `json:"audibility_db"`    // pitched stems vs whole mix, 125 Hz to 2 kHz
	Masked       bool          `json:"masked"`           // audibility_db below -15
	Match        string        `json:"match"`            // agree, disagree, no-written-pitch, silent

	// Detail (DropDetail removes them): the mix's highest sample in the bar,
	// the tracks that sound in it and the owner of each band (Bands is also
	// absent with Options.NoBands). The bar's short-term loudness is in
	// Loudness.ShortTermPerBarLUFS.
	SamplePeakDBFS *float64    `json:"sample_peak_dbfs,omitempty"`
	Sounding       *[]string   `json:"sounding,omitempty"`
	Bands          []BandOwner `json:"bands,omitempty"`
}

type TrackReport struct {
	ID                string    `json:"id"`
	Silent            bool      `json:"silent"`
	KeyOnly           bool      `json:"key_only,omitempty"`    // every output path ends at a muted bus (keyOnlyTracks); omitted when false
	RMSdBFS           float64   `json:"rms_dbfs"`              // the track's own level, before any group bus
	InMixRMSdBFS      float64   `json:"in_mix_rms_dbfs"`       // rms_dbfs plus bus_gain_db: the level where the track sits in the mix
	BusGainDB         *float64  `json:"bus_gain_db,omitempty"` // gain of the group buses on the track's out path over the range; absent without a bus
	LevelVsLoudestDB  float64   `json:"level_vs_loudest_db"`
	EnergySharePct    float64   `json:"energy_share_pct"`
	BandVsMixDB       float64   `json:"band_vs_mix_db"`          // energy in the track's active mixing bands (or 125 Hz-2 kHz with NoBands) re the whole mix
	Masked            bool      `json:"masked"`                  // band_vs_mix_db below -15
	MaskingBands      []string  `json:"masking_bands,omitempty"` // active bands measured for band_vs_mix_db (absent with NoBands)
	CentroidHz        float64   `json:"centroid_hz"`
	AttackMs          float64   `json:"attack_ms"`
	Decay20Ms         float64   `json:"decay20_ms"`
	Decay20LowerBound bool      `json:"decay20_lower_bound"`
	Onsets            int       `json:"onsets"`
	ActiveBars        int       `json:"active_bars"` // bars where the track plays or sounds
	OnsetsPerBar      float64   `json:"onsets_per_bar"`
	SwingPercent      float64   `json:"swing_percent"`
	Rhythm            []float64 `json:"rhythm"`

	// SoundingSpans lists the runs of consecutive bars where the track sounds,
	// first bar first: its entrances, exits and drop-outs.
	SoundingSpans []BarSpan `json:"sounding_spans"`
	// NoteBars counts the bars where the track starts a note; the two counts
	// after it are the bars whose notes (offset, pitches, velocity and, when
	// released, length) equal the bar before and the bar four before.
	// LongestSameRun is the longest stretch of identical consecutive bars, in
	// bars (0 when no bar equals the one before).
	NoteBars             int `json:"note_bars"`
	SameAsPreviousBar    int `json:"same_as_previous_bar"`
	SameAsFourBarsBefore int `json:"same_as_four_bars_before"`
	LongestSameRun       int `json:"longest_same_run"`
	// longestRunStart is the zero-based analyzed bar where that run begins.
	longestRunStart int

	// Detail (DropDetail removes them): the track's level in each band over
	// the range (dB re a full-scale RMS, in band order), the stem's RMS in
	// each bar re its loudest bar (-120 when silent), whether it sounds in
	// each bar, and its band levels per bar and per section.
	BandsDBFS        []float64   `json:"bands_dbfs,omitempty"`
	BarLevelDB       []float64   `json:"bar_level_db,omitempty"`
	Sounding         []bool      `json:"sounding,omitempty"`
	BarBandsDBFS     [][]float64 `json:"bar_bands_dbfs,omitempty"`
	SectionBandsDBFS [][]float64 `json:"section_bands_dbfs,omitempty"`
}

// BarSpan is a run of bars, one-based and inclusive.
type BarSpan struct {
	FromBar int `json:"from_bar"`
	ToBar   int `json:"to_bar"`
}

type SectionReport struct {
	Name         string   `json:"name"`
	FromBar      int      `json:"from_bar"`  // bar that holds the start tick, one-based
	ToBar        int      `json:"to_bar"`    // bar that holds the last tick, one-based
	TempoBPM     float64  `json:"tempo_bpm"` // tempo at the section start
	FromTick     int64    `json:"from_tick"` // absolute start tick (960 per quarter note)
	ToTick       int64    `json:"to_tick"`   // absolute end tick, exclusive
	RMSdBFS      float64  `json:"rms_dbfs"`
	CentroidHz   float64  `json:"centroid_hz"`
	OnsetsPerBar float64  `json:"onsets_per_bar"`
	Tracks       []string `json:"tracks"`

	// Loudness of the mix over exactly the section's ticks, from a meter
	// started at the section start. Null when the method cannot give a value
	// (integrated: no block above the gate; loudness range: under 3 s).
	IntegratedLUFS  *float64 `json:"integrated_lufs"`
	LoudnessRangeLU *float64 `json:"loudness_range_lu"`
	VsLoudestLU     *float64 `json:"vs_loudest_lu"` // integrated re the loudest section
	// BandOwners names the owner of each band over the section, in band order
	// (null when the band is quiet). Absent with Options.NoBands.
	BandOwners []*string `json:"band_owners,omitempty"`
	// Detail (DropDetail removes them): the section's true peak; and, absent
	// with Options.NoBands, per band the bars whose first tick is in the
	// section and whose band collides, and the full ownership of each band.
	TruePeakDBTP          *float64      `json:"true_peak_dbtp,omitempty"`
	BandCollisionBarCount []int         `json:"band_collision_bar_count,omitempty"`
	Bands                 []SectionBand `json:"bands,omitempty"`
}

// Analysis holds the report and the data behind the images.
type Analysis struct {
	Report Report

	// Pitch is the per-note pitch measurement; nil unless Options.Pitch is set.
	Pitch *PitchReport

	rate         int
	specRows     [][]float32 // frame x row, dB
	specHop      int
	barCols      []int // spectrogram column of each bar line
	barNumbers   []int
	chroma       [][12]float64
	rhythmRows   [][]float64
	framesPerBar int
	firstBarIdx  int

	// For energy.png: short-term loudness every curveHop samples (NaN before
	// 3 s), bar and section starts in samples, and section loudness.
	curve        []float64
	curveHop     int
	mixLen       int
	barSamples   []int
	sectionMarks []sectionMark
}

// sectionMark is a section's place in the analyzed range.
type sectionMark struct {
	name       string
	from, to   int // samples
	integrated float64
	fromBar    int
}

const (
	silentDB = -80.0
	// maskedBelowDB is the audibility under which the pitched parts count as
	// masked: they hold under about 3% of the mix energy in the chord band.
	maskedBelowDB = -15.0
	bandLowHz     = 125
	bandHighHz    = 2000
	specRows      = 200
	specLowHz     = 20.0
	specHighHz    = 20000.0
	chromaFFT     = 8192
	onsetFFT      = 1024
	onsetHop      = 256
	specFFT       = 4096
	specHopSize   = 1024
)

func db(x float64) float64 {
	if x <= 1e-12 {
		return -120
	}
	return math.Max(-120, 20*math.Log10(x))
}

func round(x float64, places int) float64 {
	m := math.Pow(10, float64(places))
	r := math.Round(x*m) / m
	if r == 0 {
		return 0
	}
	return r
}

// Roots resolves the asset and pack roots an analysis renders under, in
// render.ResolveRoots precedence: AssetRoot, then AssetDir, then the folder
// of ScorePath (made absolute), then ".". The pack root is PackRoot when
// set, else the asset root. Both roots come back as clean absolute paths.
func Roots(opts Options) (assetRoot, packRoot string) {
	assetRoot = opts.AssetRoot
	if assetRoot == "" {
		assetRoot = opts.AssetDir
	}
	if assetRoot == "" && opts.ScorePath != "" {
		if abs, err := filepath.Abs(opts.ScorePath); err == nil {
			assetRoot = filepath.Dir(abs)
		} else {
			assetRoot = filepath.Dir(opts.ScorePath)
		}
	}
	if assetRoot == "" {
		assetRoot = "."
	}
	packRoot = opts.PackRoot
	if packRoot == "" {
		packRoot = assetRoot
	}
	return cleanRoot(assetRoot), cleanRoot(packRoot)
}

func cleanRoot(path string) string {
	if path == "" {
		return path
	}
	path = filepath.Clean(path)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Analyze renders the score and measures it.
func Analyze(score *notation.Score, opts Options) (*Analysis, error) {
	if score == nil {
		return nil, fmt.Errorf("nil score")
	}
	if err := ValidateTargetOptions(opts.Against, opts.Target); err != nil {
		return nil, err
	}
	if opts.SampleRate == 0 {
		opts.SampleRate = 48000
	}
	rate := opts.SampleRate
	p, ds := project.FromScore(score)
	if p == nil {
		for _, d := range ds {
			if d.Severity == "error" {
				return nil, fmt.Errorf("%s: %s", d.Code, d.Message)
			}
		}
		return nil, fmt.Errorf("score cannot compile to a Cicada project")
	}
	keyOnly := keyOnlyTracks(p)
	// Check a track selection before any pack loads.
	selected := make([]bool, len(p.Tracks))
	ids := make([]string, len(p.Tracks))
	for ti, track := range p.Tracks {
		ids[ti] = track.ID
		selected[ti] = len(opts.Tracks) == 0
	}
	if len(opts.Tracks) > 0 {
		if err := render.CheckTrackNames(opts.Tracks, ids); err != nil {
			return nil, err
		}
		for ti, id := range ids {
			selected[ti] = slices.Contains(opts.Tracks, id)
		}
	}
	if opts.Pitch != nil {
		if err := render.CheckTrackNames(opts.Pitch.Unpitched, ids); err != nil {
			return nil, err
		}
		if err := render.CheckTrackNames(opts.Pitch.Unmeasured, ids); err != nil {
			return nil, err
		}
	}
	assetRoot, packRoot := Roots(opts)
	endCompile := stagetime.Start("analyze.compile")
	cfg, err := schedule.CompileWithOptions(p, assetRoot, rate, 4096, schedule.Options{MaxResidentPCM: opts.MaxResidentPCM, PackRoot: packRoot})
	if err != nil {
		return nil, err
	}
	if _, err := render.ResolveLiveProject(p, opts.Macros, opts.State); err != nil {
		return nil, err
	}
	events, err := project.CompileSchedule(p)
	endCompile()
	if err != nil {
		return nil, err
	}
	var endTick int64
	for _, e := range events {
		endTick = max(endTick, e.Tick, e.EndTick)
	}
	meterMap := p.MeterMap()
	songBars := int(meterMap.BarsUntil(endTick))
	if opts.From < 0 || opts.From >= songBars {
		return nil, fmt.Errorf("start bar must be within the song")
	}
	if opts.Bars < 0 || opts.Bars > songBars-opts.From {
		return nil, fmt.Errorf("requested bars must fit between the start bar and song end")
	}
	bars := opts.Bars
	if bars == 0 {
		bars = songBars - opts.From
	}
	// The written notes are the note events the renderer plays, tapped during
	// the same render that produces the stems, so chains, scene phase,
	// arrangements, ties, chance and transposition are exactly what sounded.
	notes := noteLog{meterMap: meterMap}
	tmp, err := os.MkdirTemp(opts.TempDir, "cicada-audition-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	stemDir := filepath.Join(tmp, "stems")
	// A track choice limits which stems the analysis reads, not which the
	// render writes when the score has group buses: a bus's gain needs every
	// track that feeds it.
	stemTracks := opts.Tracks
	for _, b := range p.Buses {
		if b.ID != "music" && b.ID != "sfx" {
			stemTracks = nil
		}
	}
	ropts := render.Options{SampleRate: rate, Bits: 32, From: opts.From, Bars: bars, AssetRoot: assetRoot, AssetDir: assetRoot, PackRoot: packRoot, MaxResidentPCM: opts.MaxResidentPCM, NoteTap: notes.tap, Jobs: opts.Jobs, StemTracks: stemTracks, StemBuses: len(opts.Tracks) > 0, TrackStemsOnly: true, Macros: opts.Macros, State: opts.State}
	endStems := stagetime.Start("analyze.stems")
	_, err = render.Stems(score, ropts, stemDir)
	endStems()
	if err != nil {
		return nil, err
	}
	endMeasure := stagetime.Start("analyze.measure")
	masterPath := filepath.Join(stemDir, "master.wav")
	masterInfo, err := inspectFloatWAV(masterPath)
	if err != nil {
		return nil, err
	}
	// Reuse this backing for the master after measuring the pitched sum.
	mix := stereo{L: make([]float32, masterInfo.frames()), R: make([]float32, masterInfo.frames())}

	// The renderer's own tempo map: bars after a scene tempo change land on
	// the samples the renderer wrote them to.
	songChanges := project.SongTempoChanges(p)
	clock, err := project.NewTempoMap(meterMap, rate, int64(p.TempoMilli), songChanges)
	if err != nil {
		return nil, err
	}
	fromTick := meterMap.BarStart(int64(opts.From))
	baseSample := clock.SampleAtTick(fromTick)
	barSample := func(b int) int { // sample of analyzed bar b, relative to render start
		return int(clock.SampleAtTick(meterMap.BarStart(int64(opts.From+b))) - baseSample)
	}
	bpm := float64(p.TempoMilli) / 1000
	var tempoChanges []TempoChange
	for _, c := range project.ExcerptTempoChanges(p.TempoMilli, songChanges, opts.From, bars) {
		tempoChanges = append(tempoChanges, TempoChange{Bar: c.Bar + 1, BPM: float64(c.BPMMilli) / 1000})
	}

	framesPerBar := int(meterMap.BarTicks(0) / seq.TicksPerStep)
	a := &Analysis{rate: rate, specHop: specHopSize, firstBarIdx: opts.From, framesPerBar: framesPerBar}
	r := &a.Report
	r.Schema, r.Format, r.Title, r.SampleRate = Schema, FormatVersion, p.Title, rate
	r.TrackMeasures = "in_mix"
	cellsPerBeat := int(meterMap.BeatTicks(0) / seq.TicksPerStep)
	if p.Meter != nil && len(p.Meter.Groups) > 0 {
		for _, group := range p.Meter.Groups {
			r.rhythmGroups = append(r.rhythmGroups, group*cellsPerBeat)
		}
	} else {
		for i := int64(0); i < meterMap.BeatsInBar(0); i++ {
			r.rhythmGroups = append(r.rhythmGroups, cellsPerBeat)
		}
	}
	r.Score = Facts{TempoBPM: round(bpm, 3), WrittenKey: fmt.Sprintf("%s %s", noteNames[p.Key.Root%12], p.Key.Scale), SongBars: songBars, FromBar: opts.From + 1, Bars: bars, TempoChanges: tempoChanges}

	if p.Meter != nil {
		r.Score.Meter, r.Score.TicksPerBar = meterText(p), meterMap.BarTicks(0)
	}

	// Read one stem at a time. Keep the pitched sum for harmony and the
	// per-bar activity flags, which do not require retaining the stems.
	reader := &stemReader{dir: stemDir}
	pitched := make([]bool, len(p.Tracks))
	pitchedMix := mix
	barSounding := make([][]bool, len(p.Tracks))
	played := notes.hasEvents(len(p.Tracks))
	for ti, track := range p.Tracks {
		barSounding[ti] = make([]bool, bars)
		if !selected[ti] {
			continue // no stem: the track counts as silent and is left out
		}
		pitched[ti] = ti < len(cfg.Track) && pitchedKind(cfg.Track[ti].Kind)
		s, err := reader.track(ti, track.ID)
		if err != nil {
			return nil, err
		}
		for b := 0; b < bars; b++ {
			lo, hi := min(barSample(b), s.Len()), min(barSample(b+1), s.Len())
			if played[ti] {
				lo = graceEnd(lo, hi, rate/2)
			}
			barSounding[ti][b] = hi > lo && rmsDB(s.Slice(lo, hi)) >= silentDB
		}
		if pitched[ti] && !keyOnly[ti] { // a key only is not heard, so it adds no harmony
			for i := 0; i < mix.Len() && i < s.Len(); i++ {
				pitchedMix.L[i] += s.L[i]
				pitchedMix.R[i] += s.R[i]
			}
		}
	}

	// Where each track sits in the mix: the gain of the group buses on its
	// out path. The stems are taken before the buses.
	pathGain, routed, err := trackPathGains(stemDir, p, reader)
	if err != nil {
		return nil, err
	}
	gainOf := func(ti int) float64 {
		if pathGain == nil {
			return 1
		}
		return pathGain[ti]
	}

	// Chroma and band power, one frame per sixteenth note.
	frames := bars * framesPerBar
	chromaPlan := newPlan(chromaFFT)
	binPC := make([]int, chromaFFT/2+1)
	inBand := make([]bool, chromaFFT/2+1)
	for k := range binPC {
		f := float64(k) * float64(rate) / chromaFFT
		binPC[k] = -1
		if f >= bandLowHz && f <= bandHighHz {
			binPC[k] = ((int(math.Round(12*math.Log2(f/440)+9)) % 12) + 12) % 12
			inBand[k] = true
		}
	}
	chromaOf := func(sig stereo) ([][12]float64, []float64) {
		chroma := make([][12]float64, frames)
		band := make([]float64, frames)
		magFrames(sig, chromaPlan, frames, func(i int) int {
			tick := fromTick + int64(i)*(seq.TicksPerStep) + seq.TicksPerStep/2
			return int(clock.SampleAtTick(tick)-baseSample) - chromaFFT/2
		}, func(i int, mag []float64) {
			// Only spectral peaks count for chroma: broadband noise then
			// adds little to any pitch class.
			for k, pc := range binPC {
				if pc < 0 {
					continue
				}
				band[i] += mag[k] * mag[k]
				if k > 0 && k+1 < len(mag) && mag[k] > mag[k-1] && mag[k] >= mag[k+1] {
					chroma[i][pc] += mag[k]
				}
			}
		})
		return chroma, band
	}
	// Finish every use of the pitched sum before loading the master into the
	// same backing. No slices into the sum may be retained across the read.
	var pitchedBand []float64
	a.chroma, pitchedBand = chromaOf(pitchedMix)
	pitchedRMS := make([]float64, bars)
	for b := range pitchedRMS {
		lo, hi := min(barSample(b), pitchedMix.Len()), min(barSample(b+1), pitchedMix.Len())
		pitchedRMS[b] = rmsDB(pitchedMix.Slice(lo, hi))
	}
	masterReader := stemReader{sig: pitchedMix}
	mix, err = masterReader.read(masterPath)
	if err != nil {
		return nil, err
	}
	// trackBand is the 125 Hz-2 kHz energy of sig over the frames of the bars
	// in on, and mixBandOn the mix's over the same frames.
	trackBand := func(sig stereo, on []bool) float64 {
		var total float64
		magFrames(sig, chromaPlan, frames, func(i int) int {
			tick := fromTick + int64(i)*(seq.TicksPerStep) + seq.TicksPerStep/2
			return int(clock.SampleAtTick(tick)-baseSample) - chromaFFT/2
		}, func(i int, mag []float64) {
			if !on[i/framesPerBar] {
				return
			}
			for k := range mag {
				if inBand[k] {
					total += mag[k] * mag[k]
				}
			}
		})
		return total
	}
	// Band ownership has its own frames, evenly spaced in time within each
	// bar (bandPower).
	binBand := binBands(chromaFFT, rate)
	barStarts := make([]int, bars+1)
	for b := range barStarts {
		barStarts[b] = min(barSample(b), mix.Len())
	}
	layout := newBandLayout(barStarts)
	bandFrames := make([][][numBands]float64, len(p.Tracks))
	var mixBandFrames [][numBands]float64
	if !opts.NoBands {
		mixBandFrames = bandPower(mix, chromaPlan, binBand, layout)
	}
	var mixBand []float64
	var mixChroma [][12]float64
	mixChroma, mixBand = chromaOf(mix)
	sumChroma := func(c [][12]float64) (t [12]float64) {
		for _, f := range c {
			for i := range t {
				t[i] += f[i]
			}
		}
		return t
	}
	r.HeardKey = estimateKey(sumChroma(a.chroma))
	r.FullMixKey = estimateKey(sumChroma(mixChroma))
	bandDB := func(pitchedPower, mixPower float64) float64 {
		if pitchedPower <= 0 || mixPower <= 0 {
			return -120
		}
		return math.Max(-120, 10*math.Log10(pitchedPower/mixPower))
	}
	var allP, allM float64
	for i := range mixBand {
		allP += pitchedBand[i]
		allM += mixBand[i]
	}
	r.AudibilityDB = round(bandDB(allP, allM), 1)

	// Per-bar harmony.
	sets := notes.writtenSets(pitched, fromTick, bars)
	for b := 0; b < bars; b++ {
		var v [12]float64
		var bp, bm float64
		for f := 0; f < framesPerBar; f++ {
			for i := range v {
				v[i] += a.chroma[b*framesPerBar+f][i]
			}
			bp += pitchedBand[b*framesPerBar+f]
			bm += mixBand[b*framesPerBar+f]
		}
		lo, hi := min(barSample(b), mix.Len()), min(barSample(b+1), mix.Len())
		heard := bestChord(v)
		name, wm, count := writtenChord(sets[b])
		aud := bandDB(bp, bm)
		br := BarReport{Bar: opts.From + b + 1, WrittenNotes: []string{}, Written: name, Heard: heard.Name, HeardFit: heard.Score,
			MixRMSdBFS: round(rmsDB(mix.Slice(lo, hi)), 1), AudibilityDB: round(aud, 1), Masked: aud < maskedBelowDB}
		br.Stereo = measureStereo(mix.Slice(lo, hi))
		if br.Masked {
			r.MaskedBars++
		}
		for pc, on := range sets[b] {
			if on {
				br.WrittenNotes = append(br.WrittenNotes, noteNames[pc])
			}
		}
		switch {
		case pitchedRMS[b] < silentDB:
			// Written notes but no sound is its own state, not a wrong chord.
			br.Heard, br.HeardFit, br.Match = "", 0, "silent"
			if count == 0 {
				br.Match = "no-written-pitch"
			}
		case count == 0:
			br.Match = "no-written-pitch"
		case chordsAgree(sets[b], wm, heard, count):
			br.Match = "agree"
		default:
			br.Match, r.Mismatches = "disagree", r.Mismatches+1
		}
		r.Bars = append(r.Bars, br)
	}

	// Mix spectrogram.
	specPlan := newPlan(specFFT)
	nSpec := mix.Len()/specHopSize + 1
	if !opts.NoPictures {
		a.specRows = make([][]float32, nSpec)
	}
	rowLo := make([]int, specRows)
	rowHi := make([]int, specRows)
	rowFrac := make([]float64, specRows)
	binHz := float64(rate) / specFFT
	ratio := math.Pow(specHighHz/specLowHz, 1.0/specRows)
	for row := 0; row < specRows; row++ {
		lo, hi := specLowHz*math.Pow(ratio, float64(row)), specLowHz*math.Pow(ratio, float64(row+1))
		kl, kh := int(math.Ceil(lo/binHz)), int(math.Ceil(hi/binHz))
		if kh > kl {
			rowLo[row], rowHi[row] = kl, kh
		} else {
			k := math.Sqrt(lo*hi) / binHz
			rowLo[row], rowHi[row], rowFrac[row] = int(math.Floor(k)), -1, k-math.Floor(k)
		}
	}
	centNum := make([]float64, nSpec)
	centDen := make([]float64, nSpec)
	magFrames(mix, specPlan, nSpec, func(i int) int { return i*specHopSize - specFFT/2 }, func(i int, mag []float64) {
		if !opts.NoPictures {
			row := make([]float32, specRows)
			for j := 0; j < specRows; j++ {
				var v float64
				if rowHi[j] < 0 {
					v = mag[rowLo[j]]*(1-rowFrac[j]) + mag[min(rowLo[j]+1, len(mag)-1)]*rowFrac[j]
				} else {
					for k := rowLo[j]; k < rowHi[j] && k < len(mag); k++ {
						v += mag[k]
					}
					v /= float64(rowHi[j] - rowLo[j])
				}
				row[j] = float32(20 * math.Log10(v+1e-9))
			}
			a.specRows[i] = row
		}
		for k, m := range mag {
			centNum[i] += m * float64(k) * binHz
			centDen[i] += m
		}
	})
	for b := 0; b <= bars; b++ {
		a.barCols = append(a.barCols, barSample(b)/specHopSize)
		a.barNumbers = append(a.barNumbers, opts.From+b)
	}

	// Tracks.
	type trackWork struct {
		onsets []int // sample positions
		energy float64
	}
	work := make([]trackWork, len(p.Tracks))
	onsetPlan := newPlan(onsetFFT)
	// Per-bar stem energy; with note activity it decides where a track is
	// active (a clip has no notes, a tail outlives its note).
	sustain := make([]bool, len(p.Tracks))
	// A track that plays notes gets a grace period at the start of each bar
	// for the release tail of a note that ended in the bar before; its stem
	// counts as sounding only if sound remains after the grace.
	graceSamples := rate / 2
	for ti := range p.Tracks {
		sustain[ti] = pitched[ti]
	}
	acts := notes.activity(cfg, len(p.Tracks), fromTick, bars, sustain, barSounding)
	// Sections. Boundaries stay in ticks: a marker may sit inside a bar, and
	// rounding it to a bar would merge or drop sections.
	type span struct {
		name     string
		from, to int64 // absolute ticks, to exclusive
	}
	var spans []span
	if p.Arrange == nil {
		at := int64(0)
		for _, e := range p.Song {
			spans = append(spans, span{e.Scene, at, at + meterMap.BarsTicks(at, int64(e.Bars))})
			at += meterMap.BarsTicks(at, int64(e.Bars))
		}
	} else {
		ms := append([]project.Marker(nil), p.Arrange.Markers...)
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].AtTick < ms[j].AtTick })
		if len(ms) == 0 || ms[0].AtTick > 0 {
			ms = append([]project.Marker{{ID: "start"}}, ms...)
		}
		for i, m := range ms {
			to := meterMap.BarStart(int64(songBars))
			if i+1 < len(ms) {
				to = ms[i+1].AtTick
			}
			spans = append(spans, span{m.ID, m.AtTick, to})
		}
	}
	rangeEnd := fromTick + meterMap.BarsTicks(fromTick, int64(bars))
	sampleAt := func(tick int64) int {
		return min(max(int(clock.SampleAtTick(tick)-baseSample), 0), mix.Len())
	}
	var kept []sectionSpan
	for _, sp := range spans {
		lo, hi := max(sp.from, fromTick), min(sp.to, rangeEnd)
		if hi <= lo {
			continue
		}
		s0, s1 := sampleAt(lo), sampleAt(hi)
		kept = append(kept, sectionSpan{lo, hi, s0, s1})
		fromBar, _ := meterMap.BarAt(lo)
		toBar, _ := meterMap.BarAt(hi - 1)
		sec := SectionReport{Name: sp.name, FromBar: int(fromBar) + 1, ToBar: int(toBar) + 1,
			TempoBPM: float64(clock.ClockAtTick(lo).BPMMilli) / 1000, FromTick: lo, ToTick: hi, RMSdBFS: round(rmsDB(mix.Slice(s0, s1)), 1), Tracks: []string{}}
		var num, den float64
		for i := 0; i < nSpec; i++ {
			if c := i * specHopSize; c >= s0 && c < s1 {
				num += centNum[i]
				den += centDen[i]
			}
		}
		if den > 0 {
			sec.CentroidHz = round(num/den, 0)
		}
		r.Sections = append(r.Sections, sec)
	}

	// The bars that masking is measured over are exactly the bars of the
	// track's sounding_spans: the same levels and the same test as measure.go.
	maskBars := make([][]bool, len(p.Tracks))
	levelFull, levelTest := make([][]float64, len(p.Tracks)), make([][]float64, len(p.Tracks))
	var maxEnergy float64
	for ti, track := range p.Tracks {
		tr := TrackReport{ID: track.ID, Rhythm: make([]float64, framesPerBar), KeyOnly: keyOnly[ti]}
		var s stereo
		if selected[ti] {
			s, err = reader.track(ti, track.ID)
			if err != nil {
				return nil, err
			}
		}
		// Count clip audio without note events while the track's samples
		// are in the reusable buffer. No third read of the stems is needed.
		if selected[ti] && !keyOnly[ti] {
			for si, sp := range kept {
				if notes.overlaps(ti, sp.lo, sp.hi, sustain, rangeEnd) {
					r.Sections[si].Tracks = append(r.Sections[si].Tracks, track.ID)
					continue
				}
				lo, hi := min(sp.s0, s.Len()), min(sp.s1, s.Len())
				if played[ti] {
					lo = min(lo+graceSamples, hi)
				}
				if hi > lo && rmsDB(s.Slice(lo, hi)) >= silentDB {
					r.Sections[si].Tracks = append(r.Sections[si].Tracks, track.ID)
				}
			}
		}
		levelFull[ti], levelTest[ti] = barLevels(s, barSample, bars, int(tailGraceS*float64(rate)), played[ti], acts[ti].played)
		_, maskBars[ti] = sounding(levelFull[ti], levelTest[ti])
		var energy float64
		for i := range s.L {
			energy += float64(s.L[i])*float64(s.L[i]) + float64(s.R[i])*float64(s.R[i])
		}
		// The energy of the track in the mix: its own energy times the gain of
		// the buses on its path.
		g := gainOf(ti)
		energy *= g
		if keyOnly[ti] {
			// The stated rule: a key only has no share of the mix, whatever the
			// bus gain measured for its path. The floor in trackPathGains gives
			// the same result today; this line keeps the rule if it does not.
			energy = 0
		}
		work[ti].energy = energy
		trackRMS := rmsDB(s)
		tr.RMSdBFS = round(trackRMS, 1)
		tr.InMixRMSdBFS = tr.RMSdBFS
		if routed != nil && routed[ti] {
			busDB := 10 * math.Log10(g)
			tr.BusGainDB = new(float64)
			*tr.BusGainDB = round(busDB, 1)
			tr.InMixRMSdBFS = round(math.Max(-120, trackRMS+busDB), 1)
		}
		if trackRMS < silentDB {
			tr.Silent = true
			r.Tracks = append(r.Tracks, tr)
			continue
		}
		maxEnergy = math.Max(maxEnergy, energy)
		env := onsetEnvelope(s, onsetPlan)
		peaks := pickPeaks(env, rate)
		tr.Onsets = len(peaks)
		for _, pk := range peaks {
			// Flux peaks on the first frame that sees the attack, up to a
			// quarter window early, so a hit on a section line would
			// otherwise land in the section before it.
			work[ti].onsets = append(work[ti].onsets, pk*onsetHop+onsetFFT/4)
		}
		activeBars := 0
		for _, on := range acts[ti].active {
			if on {
				activeBars++
			}
		}
		if activeBars == 0 {
			activeBars = bars
		}
		tr.ActiveBars = activeBars
		tr.OnsetsPerBar = round(float64(tr.Onsets)/float64(activeBars), 2)
		tr.CentroidHz = round(trackCentroid(s, rate), 0)
		// Masking is measured over the bars where the track sounds, with its
		// power scaled to where it sits in the mix.
		on := maskBars[ti]
		sounds := slices.Contains(on, true)
		if !opts.NoBands {
			bandFrames[ti] = bandPower(s, chromaPlan, binBand, layout)
		}
		switch {
		case !sounds:
			// No bar sounds: nothing to measure, so no masking verdict.
		case !opts.NoBands:
			if v, bands, ok := registerBandVsMixDB(scaleBandPower(sumBandPowerBars(bandFrames[ti], layout, on), g), sumBandPowerBars(mixBandFrames, layout, on)); ok {
				tr.BandVsMixDB = round(v, 1)
				tr.MaskingBands = bands
				break
			}
			fallthrough // no band power in the sounding bars: measure 125 Hz-2 kHz
		default:
			var mixOn float64
			for i, v := range mixBand {
				if on[i/framesPerBar] {
					mixOn += v
				}
			}
			tr.BandVsMixDB = round(bandDB(g*trackBand(s, on), mixOn), 1)
		}
		// A track on a muted group bus (path gain at the floor) is not heard,
		// so it has no masking verdict.
		tr.Masked = sounds && g > minBusEnergyGain && !keyOnly[ti] && tr.BandVsMixDB < maskedBelowDB
		tr.AttackMs, tr.Decay20Ms, tr.Decay20LowerBound = noteShape(s, peaks, rate)
		tr.Rhythm, tr.SwingPercent = rhythmProfile(env, rate, clock, meterMap, baseSample, opts.From, bars, acts[ti])
		r.Tracks = append(r.Tracks, tr)
		if !keyOnly[ti] {
			a.rhythmRows = append(a.rhythmRows, tr.Rhythm)
		}
	}
	for ti := range r.Tracks {
		if r.Tracks[ti].Silent {
			continue
		}
		if r.Tracks[ti].KeyOnly {
			r.Tracks[ti].LevelVsLoudestDB, r.Tracks[ti].BandVsMixDB = -120, -120
			continue
		}
		share := work[ti].energy / maxEnergy
		r.Tracks[ti].LevelVsLoudestDB = round(10*math.Log10(share), 1)
	}
	var sumEnergy float64
	for ti, w := range work {
		if !r.Tracks[ti].Silent {
			sumEnergy += w.energy
		}
	}
	for ti := range r.Tracks {
		// A silent track has no measurements except its level.
		if sumEnergy > 0 && !r.Tracks[ti].Silent {
			r.Tracks[ti].EnergySharePct = round(100*work[ti].energy/sumEnergy, 1)
		}
	}

	// Swing facts: one group per distinct swing value.
	patternSwing := map[string]float64{}
	for _, pat := range p.Patterns {
		patternSwing[pat.ID] = float64(pat.SwingPercent100) / 100
	}
	groups := map[float64]*SwingGroup{}
	trackSet, patternSet := map[float64]map[string]bool{}, map[float64]map[string]bool{}
	swingEnd := fromTick + meterMap.BarsTicks(fromTick, int64(bars))
	for _, pl := range notes.slotsUsed(fromTick, swingEnd, sustain, swingEnd) {
		if pl.track >= len(p.Tracks) || pl.slot >= len(p.Tracks[pl.track].Slots) || !selected[pl.track] {
			continue
		}
		id := p.Tracks[pl.track].Slots[pl.slot]
		if id == nil || patternSwing[*id] == 50 {
			continue
		}
		v := round(patternSwing[*id], 2)
		if groups[v] == nil {
			groups[v] = &SwingGroup{SwingPercent: v}
			trackSet[v], patternSet[v] = map[string]bool{}, map[string]bool{}
		}
		trackSet[v][p.Tracks[pl.track].ID] = true
		patternSet[v][*id] = true
	}
	feelSeen := map[string]bool{}
	for _, pl := range notes.slotsUsed(fromTick, swingEnd, sustain, swingEnd) {
		if pl.track >= len(p.Tracks) || pl.slot >= len(p.Tracks[pl.track].Slots) || !selected[pl.track] {
			continue
		}
		if id := p.Tracks[pl.track].Slots[pl.slot]; id != nil {
			feelSeen[*id] = true
		}
	}
	for _, pat := range p.Patterns {
		if !feelSeen[pat.ID] {
			continue
		}
		if pat.NudgeTicks != 0 {
			n := pat.NudgeTicks
			r.Score.Feel = append(r.Score.Feel, FeelFact{Pattern: pat.ID, NudgeTicks: &n})
		}
		for _, lane := range notation.DrumLaneNames {
			if feel, ok := pat.LaneFeel[lane]; ok {
				r.Score.Feel = append(r.Score.Feel, FeelFact{Pattern: pat.ID, Lane: lane, SwingPercent: float64(feel.SwingPercent100) / 100, NudgeTicks: feel.NudgeTicks})
			}
		}
	}
	for v, g := range groups {
		for t := range trackSet[v] {
			g.Tracks = append(g.Tracks, t)
		}
		for n := range patternSet[v] {
			g.Patterns = append(g.Patterns, n)
		}
		sort.Strings(g.Tracks)
		sort.Strings(g.Patterns)
		r.Score.Swing = append(r.Score.Swing, *g)
	}
	sort.Slice(r.Score.Swing, func(i, j int) bool { return r.Score.Swing[i].SwingPercent < r.Score.Swing[j].SwingPercent })

	// Onsets are available once all track reports are complete.
	for si, sp := range kept {
		count := 0
		for ti := range p.Tracks {
			if !selected[ti] {
				continue
			}
			if keyOnly[ti] {
				continue // not in the mix: not a section's track, and no onsets of its own
			}
			for _, o := range work[ti].onsets {
				if o >= sp.s0 && o < sp.s1 {
					count++
				}
			}
		}
		r.Sections[si].OnsetsPerBar = round(float64(count)/(float64(sp.hi-sp.lo)/float64(meterMap.BarTicks(0))), 2)
	}
	err = a.measureMix(mixInput{
		mix: mix, levelFull: levelFull, levelTest: levelTest, ids: ids, selected: selected, rate: rate, clock: clock, meter: meterMap, base: baseSample,
		fromTick: fromTick, bars: bars, barSample: barSample, notes: &notes, acts: acts, played: played,
		keyOnly: keyOnly, bandFrames: bandFrames, layout: layout, sections: kept, peaks: opts.Peaks, noBands: opts.NoBands, stemDir: stemDir,
	})
	if err != nil {
		return nil, err
	}
	switch {
	case opts.Against != "":
		ref, refErr := compareReference(mix, rate, r.Loudness, opts.Against)
		if refErr != nil {
			return nil, refErr
		}
		r.Reference = ref
	case opts.Target != "":
		ref, refErr := compareTarget(mix, rate, r.Loudness, opts.Target, processingOf(p))
		if refErr != nil {
			return nil, refErr
		}
		r.Reference = ref
		r.TargetStyle = opts.TargetStyle
	}
	if len(opts.Tracks) > 0 {
		var chosen []TrackReport
		for ti, tr := range r.Tracks {
			if selected[ti] {
				chosen = append(chosen, tr)
				r.SelectedTracks = append(r.SelectedTracks, tr.ID)
			}
		}
		r.Tracks = chosen
	}
	endMeasure()
	if opts.Pitch != nil {
		endPitch := stagetime.Start("analyze.pitch")
		kinds := make([]string, len(p.Tracks))
		drums := make([]bool, len(p.Tracks))
		muted := make([]bool, len(p.Tracks))
		for ti, track := range p.Tracks {
			muted[ti] = track.Mixer.Mute
			kinds[ti] = track.Kind
			drums[ti] = ti < len(cfg.Track) && cfg.Track[ti].Kind == engine.VoiceDrums
		}
		measured, err := measurePitch(pitchInput{opts: *opts.Pitch, ids: ids, kinds: kinds, pitched: pitched, drums: drums, keyOnly: keyOnly, selected: selected, muted: muted, reader: reader,
			notes: &notes, clock: clock, meter: meterMap, base: baseSample, fromTick: fromTick, rangeEnd: rangeEnd, rate: rate, jobs: opts.Jobs, sustain: sustain})
		if err != nil {
			return nil, err
		}
		endPitch()
		a.Pitch = measured
	}
	// Advice runs last. It reads finished measures, returns no error and
	// cannot change the outcome of the analysis.
	r.StereoMix = measureStereoMix(mix, rate)
	r.windowS = float64(mix.Len()) / float64(rate)
	var heardChroma [12]float64
	for _, f := range a.chroma {
		for i := range heardChroma {
			heardChroma[i] += f[i]
		}
	}
	r.KeyReading = readKey(r.Score.WrittenKey, r.HeardKey, heardChroma)
	var adviceTarget *GenreTarget
	if opts.Target != "" {
		if g, ok := LookupTarget(opts.Target); ok {
			adviceTarget = &g
		}
	}
	r.Advice = buildAdvice(r, adviceTarget)
	return a, nil
}

// rmsDB is the RMS level over both channels: the square root of the mean of
// the channel powers.
func rmsDB(s stereo) float64 {
	if s.Len() == 0 {
		return -120
	}
	var sum float64
	for i := range s.L {
		sum += float64(float64(s.L[i])*float64(s.L[i])) + float64(float64(s.R[i])*float64(s.R[i]))
	}
	return db(math.Sqrt(sum / float64(2*s.Len())))
}

// onsetEnvelope is the positive log-magnitude spectral flux; element i is
// centered at sample i*onsetHop.
func onsetEnvelope(s stereo, plan *fftPlan) []float64 {
	count := s.Len()/onsetHop + 1
	env := make([]float64, count)
	prev := make([]float64, onsetFFT/2+1)
	cur := make([]float64, onsetFFT/2+1)
	magFrames(s, plan, count, func(i int) int { return i*onsetHop - onsetFFT/2 }, func(i int, mag []float64) {
		var flux float64
		for k, m := range mag {
			cur[k] = math.Log1p(m * 10)
			if i > 0 && cur[k] > prev[k] {
				flux += cur[k] - prev[k]
			}
		}
		env[i] = flux
		prev, cur = cur, prev
	})
	return env
}

// pickPeaks returns env indexes of onset peaks: local maxima above 30 percent
// of the global maximum that stand clearly above the surrounding ±0.12 s local
// mean (suppressing chorus/ensemble modulation ripples on sustained parts),
// separated by at least a 35 ms refractory window (keeping the stronger peak).
func pickPeaks(env []float64, rate int) []int {
	var top float64
	for _, v := range env {
		top = math.Max(top, v)
	}
	if len(env) < 3 || top <= 0 {
		return nil
	}
	prefix := make([]float64, len(env)+1)
	for i, v := range env {
		prefix[i+1] = prefix[i] + v
	}
	halfWin := max(2, int(0.12*float64(rate)/onsetHop))
	minGap := max(1, int(0.035*float64(rate)/onsetHop))
	var out []int
	for i := 1; i+1 < len(env); i++ {
		if env[i] <= env[i-1] || env[i] < env[i+1] || env[i] <= top*0.3 {
			continue
		}
		lo := max(0, i-halfWin)
		hi := min(len(env)-1, i+halfWin)
		localMean := (prefix[hi+1] - prefix[lo]) / float64(hi-lo+1)
		if env[i] <= localMean*1.6 || env[i]-localMean <= top*0.15 {
			continue
		}
		if len(out) > 0 && i-out[len(out)-1] < minGap {
			if env[i] > env[out[len(out)-1]] {
				out[len(out)-1] = i
			}
			continue
		}
		out = append(out, i)
	}
	return out
}

func trackCentroid(s stereo, rate int) float64 {
	plan := newPlan(specFFT)
	count := s.Len()/2048 + 1
	var num, den float64
	binHz := float64(rate) / specFFT
	magFrames(s, plan, count, func(i int) int { return i * 2048 }, func(_ int, mag []float64) {
		for k, m := range mag {
			num += m * float64(k) * binHz
			den += m
		}
	})
	if den == 0 {
		return 0
	}
	return num / den
}

// noteShape returns the median attack time and the median time for the
// envelope to fall 20 dB below its peak. Each note is measured only up to the
// next detected attack (or 2 s). A note that does not fall 20 dB by then
// reports the gap as a lower bound; the flag is true when the median note is
// such a lower bound.
func noteShape(s stereo, peaks []int, rate int) (attackMs, decayMs float64, lowerBound bool) {
	if len(peaks) == 0 {
		return 0, 0, false
	}
	// 5 ms centered RMS envelope.
	blk := int(float64(rate) * 0.005)
	// Keep global cumulative sums at block boundaries. Reconstruct only the
	// window around each attack, with the same addition order as a full-song
	// prefix. This preserves the subtraction and its rounding exactly.
	const block = 4096
	energy := func(i int) float64 {
		return (float64(s.L[i])*float64(s.L[i]) + float64(s.R[i])*float64(s.R[i])) / 2
	}
	checkpoints := make([]float64, s.Len()/block+1)
	var total float64
	for i := range s.L {
		total += energy(i)
		if (i+1)%block == 0 {
			checkpoints[(i+1)/block] = total
		}
	}
	// No note window exceeds 2 seconds plus the centered RMS margins. Reuse
	// this buffer across attacks to keep allocation independent of note count.
	prefix := make([]float64, 0, min(s.Len()+1, 2*rate+blk+2))
	var prefixStart int
	fillWindow := func(lo, hi int) {
		prefixStart = lo
		prefix = prefix[:hi-lo+1]
		base := lo / block * block
		v := checkpoints[lo/block]
		for i := base; i < lo; i++ {
			v += energy(i)
		}
		prefix[0] = v
		for i := lo; i < hi; i++ {
			v += energy(i)
			prefix[i-lo+1] = v
		}
	}
	env := func(i int) float64 {
		lo, hi := max(0, i-blk/2), min(s.Len(), i+blk/2+1)
		return math.Sqrt(math.Max(0, prefix[hi-prefixStart]-prefix[lo-prefixStart])/float64(hi-lo) + 1e-12)
	}
	type dec struct {
		ms    float64
		bound bool
	}
	var attacks []float64
	var decays []dec
	limit := len(peaks)
	if limit > 400 {
		limit = 400
	}
	for n := 0; n < limit; n++ {
		t0 := max(0, peaks[n]*onsetHop-int(float64(rate)*0.012))
		t1 := min(s.Len(), t0+2*rate)
		if n+1 < len(peaks) {
			t1 = min(t1, max(0, peaks[n+1]*onsetHop-int(float64(rate)*0.012)))
		}
		if t1-t0 < blk*2 {
			continue
		}
		fillWindow(max(0, t0-blk/2), min(s.Len(), t1+blk/2+1))
		window := min(t1-t0, int(float64(rate)*0.15))
		pk, pv := 0, 0.0
		for i := 0; i < window; i++ {
			if e := env(t0 + i); e > pv {
				pk, pv = i, e
			}
		}
		if pv < 1e-4 {
			continue
		}
		attacks = append(attacks, float64(pk)/float64(rate)*1000)
		d := dec{ms: float64(t1-t0-pk) / float64(rate) * 1000, bound: true}
		for i := pk + 1; t0+i < t1; i++ {
			if env(t0+i) <= pv*0.1 {
				d = dec{ms: float64(i-pk) / float64(rate) * 1000}
				break
			}
		}
		decays = append(decays, d)
	}
	if len(attacks) == 0 {
		return 0, 0, false
	}
	sort.Float64s(attacks)
	sort.SliceStable(decays, func(i, j int) bool { return decays[i].ms < decays[j].ms })
	m := decays[len(decays)/2]
	return round(attacks[len(attacks)/2], 1), round(m.ms, 0), m.bound
}

// rhythmProfile returns the mean onset strength at each sixteenth of the bar,
// scaled so the largest is 1, over the bars where the track plays a pattern.
// Swung slots are looked up where the pattern's swing places them.
func rhythmProfile(env []float64, rate int, clock *project.TempoMap, meterMap seq.MeterMap, base int64, from, bars int, act barActivity) ([]float64, float64) {
	slots := int(meterMap.BarTicks(0) / seq.TicksPerStep)
	prof, cnt := make([]float64, slots), make([]float64, slots)
	swing := 50.0
	swingSet := false
	for b := 0; b < bars; b++ {
		if !act.active[b] {
			continue
		}
		pat := act.pattern[b]
		lanes := act.lanes[b]
		for s := 0; s < slots; s++ {
			tick := int64(s) * seq.TicksPerStep
			// expected holds where the slot's hits are placed: one tick for a
			// pattern, one per distinct lane delay for a drum kit with feel.
			expected := []int64{tick}
			if pat != nil && pat.Len > 0 {
				g := pat.GridTicks()
				if tick%g == 0 {
					step := tick / g
					expected[0] = tick + seq.FeelDelay(pat, step)
					if lanes != nil && seq.FeelEnabled {
						for lane := range lanes {
							if lanes[lane].Len == 0 || !hasGate(&lanes[lane]) {
								continue
							}
							if t := tick + seq.FeelDelay(&lanes[lane], step); !slices.Contains(expected, t) {
								expected = append(expected, t)
							}
						}
					}
				}
				if !swingSet {
					swing, swingSet = 50+float64(pat.SwingPermille)/20, true
				}
			}
			var m float64
			for _, t := range expected {
				m = math.Max(m, windowMax(env, rate, clock, meterMap, base, int64(from+b), t))
			}
			if m < 0 {
				continue
			}
			prof[s] += m
			cnt[s]++
		}
	}
	var top float64
	for s := range prof {
		if cnt[s] > 0 {
			prof[s] /= cnt[s]
		}
		top = math.Max(top, prof[s])
	}
	for s := range prof {
		if top > 0 {
			prof[s] = round(prof[s]/top, 3)
		}
	}
	return prof, round(swing, 1)
}

// meterText writes the song's meter as source does: "3/4", "7/8 2+2+3", or
// "4/4" for a song that declares none.
func meterText(p *project.Project) string {
	m := p.Meter
	if m == nil {
		return "4/4"
	}
	text := strconv.Itoa(m.Numerator) + "/" + strconv.Itoa(m.Denominator)
	for i, g := range m.Groups {
		if i == 0 {
			text += " "
		} else {
			text += "+"
		}
		text += strconv.Itoa(g)
	}
	return text
}

// hasGate reports whether any step of a pattern plays a note.
func hasGate(p *seq.Pattern) bool {
	for i := uint8(0); i < p.Len; i++ {
		if step, err := seq.UnpackStep(p.Steps[i]); err == nil && step.Gate {
			return true
		}
	}
	return false
}

// windowMax is the largest onset strength from 20 ms before to 30 ms after
// the tick, which is counted from the start of the bar. It returns -1 when the
// window lies past the end of the envelope.
func windowMax(env []float64, rate int, clock *project.TempoMap, meterMap seq.MeterMap, base, bar, tick int64) float64 {
	sample := clock.SampleAtTick(meterMap.BarStart(bar)+tick) - base
	t := float64(sample) / float64(rate)
	i0 := int(math.Ceil((t - 0.02) * float64(rate) / onsetHop))
	i1 := int(math.Floor((t + 0.03) * float64(rate) / onsetHop))
	if i1 >= len(env) {
		return -1
	}
	var m float64
	for i := max(0, i0); i <= i1; i++ {
		m = math.Max(m, env[i])
	}
	return m
}
