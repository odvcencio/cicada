package notation

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
)

// DefaultAcidOctave is the home octave for acid notes without an octave override.
const DefaultAcidOctave = 2

// Position refers to the source file, with one-based line and Unicode scalar column.
type Position struct {
	File   string `json:",omitempty"`
	Line   int
	Column int
}

type Diagnostic struct {
	Code     string
	Message  string
	Severity string // error or warning
	Position Position
	Related  Position // first declaration for duplicate diagnostics
	// Expected and Found, when set, are the value the checker wanted and the
	// value it found, as short text such as "MIDI 24 to 82" and "MIDI 119".
	// The message says the same in a sentence.
	Expected string `json:",omitempty"`
	Found    string `json:",omitempty"`
}

// Score is the typed source model. Runtime project compilation is a separate
// stage, so pitch spelling and source positions remain available to tools.
type Score struct {
	Origins        map[string]Origin `json:",omitempty"`
	LibraryAliases map[string]string `json:",omitempty"`
	Position       Position          // entry location for project-wide diagnostics
	Version        int
	Title          string
	TitlePosition  Position
	TempoMilli     int64
	TempoPosition  Position
	KeyRoot        string
	KeyPosition    Position
	Scale          string
	Seed           uint64
	SeedLiteral    string
	SeedPosition   Position
	Assets         []Asset
	Clips          []Clip
	Samplers       []Sampler
	Instruments    []Instrument
	Presets        []Preset
	Kits           []Kit
	Tracks         []Track
	Phrases        []Phrase
	Patterns       []Pattern
	Automation     []Automation
	Modulators     []Modulator
	Routes         []Route
	Scenes         []Scene
	Arrange        *Arrangement
	Song           []SongEntry
	SongPosition   Position
	Effects        []Effect
	Buses          []Bus
	Master         []Param
	HasMaster      bool
	Live           *Live
	MIDI           *MIDI
	Exports        []Export

	// Meter is the song's declared meter; nil without a meter declaration,
	// which is 4/4. MeterMap returns the map built from it.
	Meter    *Meter `json:",omitempty"`
	meterMap seq.MeterMap
}

// MIDI describes portable logical ports and their score mappings. Device
// names are machine-local and never appear in the score.
type MIDI struct {
	Ports    []MIDIPort
	Mappings []MIDIMapping
	Position Position
}

type MIDIPort struct {
	Name     string
	Position Position
}

type MIDIMapping struct {
	Port, Message, Target, Min, Max, Takeover, Mode string
	Channel, Number                                 int // channel 0 accepts any channel; otherwise 1..16
	Position                                        Position
}

// Preset changes values on an existing target, never its DSP structure.
type Preset struct {
	Name           string
	Target         string
	Params         []Param
	Position       Position
	TargetPosition Position
}

type Track struct {
	Chain    []StepToken
	Name     string
	Kind     string
	Params   []Param
	Position Position
}

// Kit binds drum lanes to built-in voices or declared mono instruments.
type Kit struct {
	Name     string
	Bindings []KitBinding
	Position Position
}

type KitBinding struct {
	Lane     string
	Target   string
	Position Position
}

// Instrument is source code for a custom voice. Expressions are compiled to
// a bounded DSP graph in package instrument; they are not executed by Parse.
type Instrument struct {
	Name           string
	Octave         int // home register for notes without an explicit octave
	OctaveSet      bool
	OctavePosition Position
	Glide          []Param
	Vibrato        []Param
	Params         []InstrumentParam
	Mode           string
	Lets           []Let
	Output         *Expr
	Position       Position
}

type InstrumentParam struct {
	Name     string
	Unit     string
	Default  string
	Position Position
}

type Let struct {
	Name     string
	Value    *Expr
	Position Position
}

type Expr struct {
	Kind     string // name, number, binary, call
	Text     string // identifier, literal, operator, or function
	Left     *Expr
	Right    *Expr
	Args     []*Expr
	Position Position
}

type Param struct {
	Name          string
	Value         string
	Target        string
	Pre           bool
	Position      Position
	ValuePosition Position
}

type Pattern struct {
	Performance      *seq.Performance
	Name             string
	Kind             string
	Attrs            []Param
	Velocity         []StepToken
	VelocityPosition Position
	Parts            []PatternPart // source order before expansion
	Steps            []StepToken
	Lanes            []Lane
	Expression       []ExpressionRow
	Position         Position
}

// ExpressionRow keeps source spelling and positions for per-step expression.
// A dot holds the previous value; the project compiler resolves these holds.
type ExpressionRow struct {
	Name     string
	Values   []StepToken
	Position Position
}

// ChordPitch retains its spelling and byte span within a step's exact text.
type ChordPitch struct {
	Text       string
	Start, End int
}

type StepToken struct {
	ChordPitches   []ChordPitch
	ChordModifiers string
	ChordComments  []string
	Text           string
	Transpose      int // phrase-use transform, in semitones
	Position       Position
}

type Phrase struct {
	Name     string
	Steps    []StepToken
	Position Position
}

type PatternPart struct {
	Step *StepToken
	Use  *PhraseUse
}

type PhraseUse struct {
	Name      string
	Repeat    int
	Transpose int
	Position  Position
}

type Lane struct {
	Name     string
	Hits     []StepToken
	Position Position
}

type Scene struct {
	Name     string
	Bindings []Binding
	Settings []SceneSetting
	Position Position
}

type Binding struct {
	Track    string
	Pattern  string
	Position Position
}

// SceneSetting is a path-addressed value applied with the scene's bindings.
// Value keeps its source spelling until project compilation.
type SceneSetting struct {
	Path          string
	Value         string
	Position      Position
	ValuePosition Position
}

type SongEntry struct {
	Scene    string
	Bars     int
	Position Position
}

type Effect struct {
	Name     string
	Kind     string
	Legacy   bool
	Params   []Param
	Position Position
}

// Bus is a named mixer destination. P2a currently lowers only the built-in
// music and sfx buses; other declarations parse for precise diagnostics.
type Bus struct {
	Name     string
	Params   []Param
	Position Position
}

// Export stores one named render delivery target.
type Export struct {
	Name     string
	Params   []Param
	Position Position
}

// Live declares the controls available to a host. Source positions remain
// available for diagnostics; kernel packing happens in package project.
type Live struct {
	Land            string
	LandPosition    Position
	PhraseBars      int
	PhrasePosition  Position
	CountInBars     *int
	CountInPosition Position
	Record          string
	RecordPosition  Position
	Macros          []LiveMacro
	States          []LiveState
	Stingers        []LiveStinger
	Transitions     []LiveTransition
	Layers          []LiveLayers
	Position        Position
}

type LiveMacro struct {
	Name           string
	Value          float64
	SmoothMS       float64
	SmoothSet      bool
	Target         string
	Min            string
	Max            string
	Curve          string
	Position       Position
	ValuePosition  Position
	SmoothPosition Position
}

type LiveLayers struct {
	Macro           string
	Rules           []LiveLayer
	AttackBars      int
	ReleaseBars     int
	Position        Position
	MacroPosition   Position
	AttackPosition  Position
	ReleasePosition Position
}

type LiveLayer struct {
	Track         string
	Value         float64
	Position      Position
	ValuePosition Position
}

// Error includes both locations when a declaration conflicts with an earlier one.
func (d Diagnostic) Error() string {
	d = d.SingleCode()
	location := fmt.Sprintf("%d:%d", d.Position.Line, d.Position.Column)
	if d.Position.File != "" {
		location = d.Position.File + ":" + location
	}
	message := fmt.Sprintf("%s: %s %s: %s", location, d.Severity, d.Code, trimCode(d.Code, d.Message))
	if d.Related.Line != 0 {
		message += fmt.Sprintf(" (first declared at %s:%d:%d)", d.Related.File, d.Related.Line, d.Related.Column)
	}
	return message
}

// Text is the message without a leading copy of the code, for callers that
// print the code beside it.
func (d Diagnostic) Text() string {
	d = d.SingleCode()
	return trimCode(d.Code, d.Message)
}

// OneCode gives each diagnostic one code. A compiler error built as
// fmt.Errorf("CICADA-UNSUPPORTED: ...") and reported under a generic code
// such as CICADA-PARAM would print both ("CICADA-PARAM: CICADA-UNSUPPORTED:
// ..."); the code the message starts with names the cause, so it becomes the
// diagnostic's code and leaves the message.
func OneCode(ds []Diagnostic) {
	for i := range ds {
		ds[i] = ds[i].SingleCode()
	}
}

// SingleCode is the diagnostic with the code its message starts with, if
// any, as OneCode makes it.
func (d Diagnostic) SingleCode() Diagnostic {
	for {
		code, rest, ok := leadingCode(d.Message)
		if !ok {
			return d
		}
		d.Code, d.Message = code, rest
	}
}

// codePrefix starts every diagnostic code.
const codePrefix = "CICADA-"

// leadingCode splits "CICADA-NAME: text" into the code and the text.
func leadingCode(message string) (string, string, bool) {
	if !strings.HasPrefix(message, codePrefix) {
		return "", "", false
	}
	end := strings.Index(message, ": ")
	if end < len(codePrefix)+1 {
		return "", "", false
	}
	for _, r := range message[len(codePrefix):end] {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return "", "", false
		}
	}
	return message[:end], message[end+2:], true
}

// trimCode removes a leading "CODE: " from a message whose diagnostic already
// carries that code: errors built as fmt.Errorf("CICADA-PARAM: ...") would
// otherwise print it twice.
func trimCode(code, message string) string {
	if code != "" {
		return strings.TrimPrefix(message, code+": ")
	}
	return message
}

// LocateDiagnostics fills the entry location for project-wide errors. Precise
// declaration locations already carried by the parser are left intact.
func LocateDiagnostics(ds []Diagnostic, entry Position) {
	for i := range ds {
		if ds[i].Position.File == "" {
			ds[i].Position.File = entry.File
		}
		if ds[i].Position.Line == 0 {
			ds[i].Position.Line = 1
		}
		if ds[i].Position.Column == 0 {
			ds[i].Position.Column = 1
		}
	}
}

// LiveState maps a game state to a score scene.
type LiveState struct {
	Name, Scene string
	Position    Position
}

// LiveStinger plays one pattern once on a dedicated track.
type LiveStinger struct {
	Name, Track, Pattern, Quantize string
	CrossfadeMS                    float64
	Position                       Position
}

// LiveTransition sets the landing and track crossfade for a state change.
type LiveTransition struct {
	From, To, Quantize string
	CrossfadeMS        float64
	Position           Position
}
