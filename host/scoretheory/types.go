// Package scoretheory reads a compiled score as music theory, with no audio
// render. It names every note playback plays by track, pattern, bar and step,
// then states facts about the rhythms, chords and lines, and lists the notes
// that have no stated reason.
//
// This file holds every type of the cicada.theory.v1 document. Items that
// fill in later parts of the document (rhythm facts, chord facts, line facts,
// reasons and findings) add no field here without telling the coordinator.
package scoretheory

import "encoding/json"

// Schema is the schema name of the theory document.
const Schema = "cicada.theory.v1"

// The profiles. A profile chooses the rules that make findings; "none" makes
// facts only.
const (
	ProfileLoop   = "loop"
	ProfileVoices = "voices"
	ProfileModal  = "modal"
	ProfileNone   = "none"
)

// Profiles lists the profile names in the order the usage text gives them.
var Profiles = []string{ProfileLoop, ProfileVoices, ProfileModal, ProfileNone}

// The roles a pattern can be declared to play (the --role flag).
const (
	RoleTimeline = "timeline"
	RoleOstinato = "ostinato"
	RolePedal    = "pedal"
	RoleFill     = "fill"
	RoleFree     = "free"
)

// PatternRoles lists the declared pattern roles in the order the usage text
// gives them.
var PatternRoles = []string{RoleTimeline, RoleOstinato, RolePedal, RoleFill, RoleFree}

// The roles of a track, worked out from its notes.
const (
	TrackDrums  = "drums"
	TrackAudio  = "audio"
	TrackFX     = "fx"
	TrackChords = "chords"
	TrackBass   = "bass"
	TrackLine   = "line"
)

// Where a declaration came from.
const (
	FromFlag  = "flag"
	FromScore = "score"
	FromStyle = "style"
)

// Severities of a finding.
const (
	SeverityWarn = "warn"
	SeverityInfo = "info"
)

// Report is the cicada.theory.v1 document. Every list is present and is []
// when empty. Fields tagged json:"-" are the reading's own state, for the
// functions of this package that fill the document.
type Report struct {
	Schema       string           `json:"schema"`
	OK           bool             `json:"ok"`
	Profile      string           `json:"profile"`
	Options      OptionsEcho      `json:"options"`
	Score        ScoreInfo        `json:"score"`
	Declared     Declared         `json:"declared"`
	Meter        MeterInfo        `json:"meter"`
	Key          KeyInfo          `json:"key"`
	Tracks       []TrackInfo      `json:"tracks"`
	Rhythms      []Rhythm         `json:"rhythms"`
	CrossRhythms []CrossRhythm    `json:"cross_rhythms"`
	Polymetre    []Polymetre      `json:"polymetre"`
	Chords       []Chord          `json:"chords"`
	Harmony      []HarmonySegment `json:"harmony"`
	Progressions []Progression    `json:"progressions"`
	Lines        []Line           `json:"lines"`
	Doublings    []Doubling       `json:"doublings"`
	Reasons      Reasons          `json:"reasons"`
	Findings     []Finding        `json:"findings"`
	Limits       []string         `json:"limits"`

	// Events is every note playback plays in the bars read, as events
	//, in the order of Tick, then track, then lane.
	Events []Event `json:"-"`

	ctx *readCtx

	// reasonOf is the stated reason of each tested event, by index in Events.
	reasonOf map[int]string
}

// OptionsEcho is the command's options as the document carries them: every
// flag that was given, after its value was checked. The flags whose effect
// lands with later items are carried here so a reader sees what was asked.
type OptionsEcho struct {
	Profile   string   `json:"profile"`
	Style     string   `json:"style"`
	Timelines []string `json:"timelines"`  // "<track>/<lane>=<timeline>"
	Roles     []string `json:"roles"`      // "<pattern>=<role>"
	SceneKeys []string `json:"scene_keys"` // "<scene>=<root>-<scale>"
	Bass      string   `json:"bass"`
	From      int      `json:"from"` // one-based bar the reading starts at
	Bars      int      `json:"bars"` // bars to read; 0 means through the song's end
	FixPlan   bool     `json:"fix_plan"`
	FailOn    string   `json:"fail_on"` // "", "warn" or "info"
}

// ScoreInfo says which score was read and how much of it.
type ScoreInfo struct {
	Path             string `json:"path"`
	Revision         string `json:"revision"`
	FromBar          int    `json:"from_bar"`
	BarsRead         int    `json:"bars_read"`
	BarsWithoutChord int    `json:"bars_without_chord"`
	TempoMilli       int    `json:"tempo_milli"`
	Meter            string `json:"meter"`
	Key              string `json:"key"`
}

// Declared is what the reader was told about the score, and by whom.
type Declared struct {
	Style     string         `json:"style"`
	Timelines []TimelineDecl `json:"timelines"`
	Roles     []RoleDecl     `json:"roles"`
	SceneKeys []SceneKeyDecl `json:"scene_keys"`
	Bass      string         `json:"bass"`
}

// TimelineDecl declares that one drum lane of one track plays a named
// timeline. From is flag, score or style.
type TimelineDecl struct {
	Track    string `json:"track"`
	Lane     string `json:"lane"`
	Timeline string `json:"timeline"`
	From     string `json:"from"`
}

// RoleDecl declares the role of one pattern.
type RoleDecl struct {
	Pattern string `json:"pattern"`
	Role    string `json:"role"`
	From    string `json:"from"`
}

// SceneKeyDecl declares that a scene is written in another key.
type SceneKeyDecl struct {
	Scene string `json:"scene"`
	Root  string `json:"root"`
	Scale string `json:"scale"`
	From  string `json:"from"`
}

// MeterInfo is the song's meter. Levels are the metric levels of one bar for
// a step of 240 ticks (internal/musicmath.Grid.Levels), each a sorted list of
// tick offsets.
type MeterInfo struct {
	Beats       int       `json:"beats"`
	Unit        int       `json:"unit"`
	Groups      []int     `json:"groups"`
	BarTicks    int64     `json:"bar_ticks"`
	BeatTicks   int64     `json:"beat_ticks"`
	TactusTicks int64     `json:"tactus_ticks"`
	Levels      [][]int64 `json:"levels"`
}

// KeyInfo is the written key as a set of pitch classes. Reading is the
// key read from the notes.
type KeyInfo struct {
	Root    string      `json:"root"`
	Scale   string      `json:"scale"`
	PCs     []int       `json:"pcs"`
	Reading *KeyReading `json:"reading,omitempty"`
}

// KeyReading compares the written key with the key the notes lean on.
type KeyReading struct {
	Key           string `json:"key"`
	Relation      string `json:"relation"` // same, relative or different
	InKeyPermille int    `json:"in_key_permille"`
	RMilli        int    `json:"r_milli"`
}

// TrackInfo is one track. Lowest, median and highest are MIDI numbers over
// every pitch of the track's events (the median is the lower median); they
// and their names are 0 and "" for a track with no pitched event.
type TrackInfo struct {
	ID          string `json:"id"`
	Voice       string `json:"voice"`
	Role        string `json:"role"`
	Events      int    `json:"events"`
	Lowest      int    `json:"lowest"`
	Median      int    `json:"median"`
	Highest     int    `json:"highest"`
	LowestName  string `json:"lowest_name"`
	MedianName  string `json:"median_name"`
	HighestName string `json:"highest_name"`
}

// ---- rhythm facts ----

// Rhythm is one lane of one drum pattern, or one pitched pattern's onsets.
type Rhythm struct {
	Track            string          `json:"track"`
	Pattern          string          `json:"pattern"`
	Lane             string          `json:"lane"`
	Steps            int             `json:"steps"`
	StepTicks        int             `json:"step_ticks"`
	Row              string          `json:"row"`
	Onsets           []int           `json:"onsets"`
	PeriodSteps      int             `json:"period_steps"`
	Cell             string          `json:"cell"`
	Repeats          int             `json:"repeats"`
	Class            string          `json:"class"` // silent, pulse, timeline, euclidean, card or free
	Offset           *int            `json:"offset,omitempty"`
	Timeline         *RhythmTimeline `json:"timeline"`
	Euclid           EuclidFact      `json:"euclid"`
	CellEuclid       *EuclidFact     `json:"cell_euclid,omitempty"`
	IOI              []int           `json:"ioi"`
	PairDistances    []PairDistance  `json:"pair_distances"`
	DensityPermille  int             `json:"density_permille"`
	EvennessPermille *int            `json:"evenness_permille,omitempty"`
	BalancePermille  *int            `json:"balance_permille,omitempty"`
	Deep             bool            `json:"deep"`
	Oddity           *bool           `json:"oddity"`
	Syncopation      int             `json:"syncopation"`
	SyncopationBars  int             `json:"syncopation_bars"`
	SyncopationKit   *int            `json:"syncopation_kit,omitempty"`
	ChanceHits       int             `json:"chance_hits"`
	RatchetHits      int             `json:"ratchet_hits"`
	GhostHits        int             `json:"ghost_hits"`
	Nearest          *NearestCell    `json:"nearest,omitempty"`
	Home             bool            `json:"home"`
}

// RhythmTimeline names the timeline a cell is.
type RhythmTimeline struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Rotation  int    `json:"rotation"`
	Source    string `json:"source"`
	SourceRef string `json:"source_ref"`
	SourceURL string `json:"source_url,omitempty"`
}

// EuclidFact says how near a row is to E(k, n).
type EuclidFact struct {
	K        int  `json:"k"`
	N        int  `json:"n"`
	Is       bool `json:"is"`
	Distance int  `json:"distance"`
	Rotation int  `json:"rotation"`
}

// PairDistance counts the pairs of onsets that are Distance steps apart.
type PairDistance struct {
	Distance int `json:"distance"`
	Count    int `json:"count"`
}

// NearestCell is the cell a free row is nearest to.
type NearestCell struct {
	Class    string      `json:"class"` // pulse, euclidean or timeline
	Cell     string      `json:"cell"`
	Timeline string      `json:"timeline,omitempty"`
	Euclid   *EuclidFact `json:"euclid,omitempty"`
	Extra    []int       `json:"extra"`
	Missing  []int       `json:"missing"`
	Distance int         `json:"distance"`
}

// LaneRef names one lane of one pattern on one track.
type LaneRef struct {
	Track   string `json:"track"`
	Pattern string `json:"pattern"`
	Lane    string `json:"lane"`
}

// CrossRhythm is two pulse rows that play together as a ratio such as 3:2.
type CrossRhythm struct {
	Scene      string  `json:"scene"`
	A          LaneRef `json:"a"`
	B          LaneRef `json:"b"`
	Ratio      string  `json:"ratio"`
	CycleTicks int64   `json:"cycle_ticks"`
}

// Polymetre is two patterns whose lengths do not divide one another.
type Polymetre struct {
	Scene       string  `json:"scene"`
	A           LaneRef `json:"a"`
	B           LaneRef `json:"b"`
	RealignBars int     `json:"realign_bars"`
	SceneBars   int     `json:"scene_bars"`
}

// ---- chord, key and harmony facts ----

// Chord is one written chord step of a played pattern.
type Chord struct {
	Track          string        `json:"track"`
	Pattern        string        `json:"pattern"`
	Step           int           `json:"step"`
	Written        string        `json:"written"`
	Pitches        []int         `json:"pitches"`
	Names          []string      `json:"names"`
	PCs            []int         `json:"pcs"`
	Prime          []int         `json:"prime"`
	IntervalVector [6]int        `json:"interval_vector"`
	HuronMilli     int           `json:"huron_milli"`
	Spacing        []int         `json:"spacing"`
	Reading        *ChordReading `json:"reading"`
	WithBass       string        `json:"with_bass"` // the chord formed with the bass note at the onset when it is the root of a rootless voicing, else ""
	InKey          bool          `json:"in_key"`
	Outside        []int         `json:"outside"`
	Modes          []string      `json:"modes"`
}

// ChordReading names a chord by root and quality. Bass is the name of the
// chord's lowest note when it is not the root, else "".
type ChordReading struct {
	Root     int    `json:"root"`
	RootName string `json:"root_name"`
	Quality  string `json:"quality"`
	Name     string `json:"name"`
	Numeral  string `json:"numeral"`
	Bass     string `json:"bass"`
}

// HarmonySegment is a stretch of time in which one set of pitch classes is
// held as a written chord by one or more tracks.
type HarmonySegment struct {
	FromTick int64         `json:"from_tick"`
	ToTick   int64         `json:"to_tick"`
	Bar      int           `json:"bar"`
	Offset   int64         `json:"offset"`
	Scene    string        `json:"scene"`
	PCs      []int         `json:"pcs"`
	Reading  *ChordReading `json:"reading"`
	// WithBass names the chord formed with the bass note at the start of the
	// segment when that note is the root of a rootless voicing, else "".
	WithBass string   `json:"with_bass"`
	Tracks   []string `json:"tracks"`
}

// ---- voice-leading, line and register facts ----

// ChordRef names one chord step in a progression.
type ChordRef struct {
	Pattern string `json:"pattern"`
	Step    int    `json:"step"`
	Name    string `json:"name"`
	Pitches []int  `json:"pitches"`
}

// Tonnetz is the shortest chain of L, P and R moves between two triads.
type Tonnetz struct {
	Path     string `json:"path"`
	Distance int    `json:"distance"`
}

// VoiceMove is what one voice does between two chords (it is filled in
// in the voices profile). Voice 1 is the lowest.
type VoiceMove struct {
	Voice int `json:"voice"`
	From  int `json:"from"`
	To    int `json:"to"`
	Move  int `json:"move"`
}

// Progression is one ordered pair of chords that follow one another on a track.
type Progression struct {
	Track         string      `json:"track"`
	From          ChordRef    `json:"from"`
	To            ChordRef    `json:"to"`
	Count         int         `json:"count"`
	FirstBar      int         `json:"first_bar"`
	WrittenMotion int         `json:"written_motion"`
	MinimalMotion int         `json:"minimal_motion"`
	Excess        int         `json:"excess"`
	CommonTones   int         `json:"common_tones"`
	LargestMotion int         `json:"largest_motion"`
	Connected     bool        `json:"connected"`
	Planing       bool        `json:"planing"`
	Tonnetz       *Tonnetz    `json:"tonnetz"`
	Voices        []VoiceMove `json:"voices"`
}

// IntervalCount counts the melodic intervals of one signed size.
type IntervalCount struct {
	Semitones int `json:"semitones"`
	Count     int `json:"count"`
}

// Line is the melodic shape of one pattern on a line or bass track.
type Line struct {
	Track                  string          `json:"track"`
	Pattern                string          `json:"pattern"`
	Notes                  int             `json:"notes"`
	Intervals              []IntervalCount `json:"intervals"`
	StepsPermille          *int            `json:"steps_permille,omitempty"`
	RepeatsPermille        *int            `json:"repeats_permille,omitempty"`
	LeapsPermille          *int            `json:"leaps_permille,omitempty"`
	LargestLeap            *int            `json:"largest_leap,omitempty"`
	Leaps                  *int            `json:"leaps,omitempty"`
	LeapsWithoutTurn       *int            `json:"leaps_without_turn,omitempty"`
	Lowest                 int             `json:"lowest"`
	Highest                int             `json:"highest"`
	Range                  int             `json:"range"`
	Median                 int             `json:"median"`
	QuartileLow            int             `json:"quartile_low"`
	QuartileHigh           int             `json:"quartile_high"`
	RootOnDownbeatPermille *int            `json:"root_on_downbeat_permille,omitempty"`
	Downbeats              *int            `json:"downbeats,omitempty"`
}

// Doubling is a pair of pitched tracks that sound one pitch together. Ticks
// counts the time both tracks sound the very same pitch (a unison);
// OctaveTicks counts the time they sound the same pitch class in different
// octaves.
type Doubling struct {
	Tracks      [2]string `json:"tracks"`
	Ticks       int64     `json:"ticks"`
	OctaveTicks int64     `json:"octave_ticks"`
}

// ---- reasons and findings ----

// Reasons counts the stated reasons of the notes and hits that were tested.
// ByReason maps a reason name to its count (encoding/json writes the keys in
// sorted order).
type Reasons struct {
	Events   int            `json:"events"`
	ByReason map[string]int `json:"by_reason"`
	None     int            `json:"none"`
}

// Threshold is the limit a finding's measured value was held to.
type Threshold struct {
	Kind  string `json:"kind"` // max or min
	Value int    `json:"value"`
}

// Where says where a finding is. Empty fields are left out of the JSON; Step
// counts from 0 in JSON and from 1 in text, as edit labels do. Bar counts
// from 1.
type Where struct {
	Track       string `json:"track,omitempty"`
	Pattern     string `json:"pattern,omitempty"`
	Lane        string `json:"lane,omitempty"`
	Step        *int   `json:"step,omitempty"`
	Steps       []int  `json:"steps,omitempty"`
	Bar         int    `json:"bar,omitempty"`
	Scene       string `json:"scene,omitempty"`
	Written     string `json:"written,omitempty"`
	Pitch       *int   `json:"pitch,omitempty"`
	Note        string `json:"note,omitempty"`
	Occurrences int    `json:"occurrences,omitempty"`
}

// Repair is a list of edit intents that cicada apply previews and writes.
// Each intent is one JSON object, as the edit package defines it.
type Repair struct {
	Label   string            `json:"label"`
	Intents []json.RawMessage `json:"intents"`
}

// Finding is one note, hit or chord that has no stated reason, or one rule
// the score breaks. Measured, Unit and Threshold are left out
// when the finding is a category.
type Finding struct {
	Code      string     `json:"code"`
	Severity  string     `json:"severity"`
	Message   string     `json:"message"`
	Measured  *int       `json:"measured,omitempty"`
	Unit      string     `json:"unit,omitempty"`
	Threshold *Threshold `json:"threshold,omitempty"`
	Where     Where      `json:"where"`
	Source    string     `json:"source"` // sourced, derived or convention
	SourceRef string     `json:"source_ref,omitempty"`
	SourceURL string     `json:"source_url,omitempty"`
	Principle string     `json:"principle,omitempty"`
	Repairs   []Repair   `json:"repairs"`
}

// ---- The reading's notes ----

// Event is one sounding of one step: the notes one written step plays at one
// tick. Several notes of one pitch inside one step are one event with
// Ratchet set; a chord step is one event with several Pitches.
//
// Bar counts from 1; Offset is the tick offset into the bar. Both come from
// Nominal, the tick on which the written step starts on the pattern's grid,
// so a swung or nudged step stays in the bar it is written in. Tick is the
// tick playback plays it at.
type Event struct {
	Track    int    `json:"track"` // index in the project's track list
	TrackID  string `json:"track_id"`
	Pattern  string `json:"pattern"`
	Scene    string `json:"scene"`
	Step     int    `json:"step"` // from 0; -1 when the event has no written step
	Lane     string `json:"lane"`
	Tick     int64  `json:"tick"`
	End      int64  `json:"end"`
	Nominal  int64  `json:"nominal"`
	Bar      int    `json:"bar"`
	Offset   int64  `json:"offset"`
	Pitches  []int  `json:"pitches"` // sorted; a drum event holds its General MIDI note
	Velocity int    `json:"velocity"`
	Ratchet  int    `json:"ratchet"`
	Drum     bool   `json:"drum"`
	Chord    bool   `json:"chord"`
	Named    bool   `json:"named"` // Step names a written step that agrees with the pattern
	// Origin is set when the event has no written step and says why: "generated
	// by arp", "generated by chord", "generated by scale_lock", "generated by
	// strum" (the pattern's MIDI effects) or "performance" (a performance
	// pattern, whose notes are played, not written in steps).
	Origin  string `json:"origin,omitempty"`
	Written string `json:"written"`
	Notes   int    `json:"notes"` // exported notes this event holds
	Slot    int    `json:"slot"`
}

// Explained reports whether the event has a name or a stated origin.
func (e Event) Explained() bool { return e.Named || e.Origin != "" }
