package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/internal/paramdefs"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

const FormatID = "cicada.project/1"
const FormatID2 = "cicada.project/2"

// FormatID3 adds the song meter (time signatures phase 2). A project without
// a meter keeps /1 or /2 and its bytes.
const FormatID3 = "cicada.project/3"

// Project is the semantic interchange model shared by source tooling and the
// future workstation. Slice order follows source order; maps carry keyed data.
type Project struct {
	Format      string       `cicada:"Semantic format identifier" json:"format"`
	Version     int          `cicada:"Semantic format version" json:"version"`
	Edition     int          `cicada:"Source language edition" default:"1" json:"edition,omitempty"`
	Title       string       `cicada:"Project title" json:"title"`
	TempoMilli  int          `cicada:"Tempo in thousandths of a beat per minute" unit:"milli-BPM" range:"20000..300000" json:"tempo_milli"`
	Key         Key          `cicada:"Tonal root and scale" json:"key"`
	Seed        uint32       `cicada:"Project random seed" json:"seed"`
	Assets      []Asset      `cicada:"Immutable audio asset table" json:"assets,omitempty" introduced:"cicada.project/2"`
	Clips       []Clip       `cicada:"Audio regions" json:"clips,omitempty" introduced:"cicada.project/2"`
	Samplers    []Sampler    `cicada:"Single-region sampler instruments" json:"samplers,omitempty" introduced:"cicada.project/2"`
	Instruments []Instrument `cicada:"Programmable sound generators" json:"instruments"`
	Kits        []Kit        `cicada:"Drum instrument assignments" json:"kits"`
	Tracks      []Track      `cicada:"Mixer tracks" json:"tracks"`
	Patterns    []Pattern    `cicada:"Reusable step patterns" json:"patterns"`
	Scenes      []Scene      `cicada:"Pattern arrangements" json:"scenes"`
	Arrange     *Arrangement `cicada:"Named timeline placements" json:"arrange,omitempty" introduced:"cicada.project/2"`
	Song        []SongEntry  `cicada:"Ordered scene playback" json:"song"`
	Effects     []Effect     `cicada:"Project effects" json:"effects"`
	Buses       []Bus        `cicada:"Named mixer buses" json:"buses,omitempty" introduced:"cicada.project/2"`
	Master      *Master      `cicada:"Master mixer" json:"master,omitempty" introduced:"cicada.project/2"`
	Exports     []Export     `cicada:"Named render delivery targets" json:"exports,omitempty" introduced:"cicada.project/2"`
	Live        *Live        `cicada:"Declared host controls" json:"live,omitempty" introduced:"cicada.project/2"`
	MIDI        *Midi        `cicada:"Portable MIDI ports and mappings" json:"midi,omitempty" introduced:"cicada.project/2"`

	Automation []AutomationLane `cicada:"Continuous song parameter lanes" json:"automation,omitempty" introduced:"cicada.project/2"`
	Modulators []Modulator      `cicada:"Control sources: lfo, envelope, sway and contour" json:"modulators,omitempty" introduced:"cicada.project/2"`
	Routes     []ModRoute       `cicada:"Modulator routes to registered parameters" json:"routes,omitempty" introduced:"cicada.project/2"`
	// Meter is last so the field catalog keeps every earlier field's order.
	Meter    *Meter `cicada:"Song meter; omitted for 4/4" json:"meter,omitempty" introduced:"cicada.project/3"`
	p2Syntax bool
}

type Key struct {
	Root  uint8  `cicada:"Tonal root pitch class" range:"0..11" json:"root"`
	Scale string `cicada:"Scale family" json:"scale"`
}

type Instrument struct {
	ID                string            `cicada:"Instrument identifier" json:"id"`
	Octave            *int              `cicada:"Home octave for unnumbered notes" default:"2" range:"0..6" json:"octave,omitempty"`
	GlideMS           *float64          `cicada:"Pitch glide duration in milliseconds" default:"60" unit:"ms" range:"0..10000" json:"glide_ms,omitempty"`
	Mode              string            `cicada:"Voice mode" json:"mode"`
	Params            []InstrumentParam `cicada:"Exposed synthesis parameters" json:"params"`
	Lets              []Binding         `cicada:"Named intermediate expressions" json:"lets"`
	Out               Expr              `cicada:"Instrument output expression" json:"out"`
	VibratoDepthCents *float64          `cicada:"Baseline vibrato depth" unit:"ct" range:"0..9600" default:"0" json:"vibrato_depth_cents,omitempty"`
	VibratoRateHz     *float64          `cicada:"Baseline vibrato rate" unit:"hz" range:"0..100" default:"5" json:"vibrato_rate_hz,omitempty"`
	VibratoDelayMS    *float64          `cicada:"Baseline vibrato onset delay" unit:"ms" range:"0..10000" default:"0" json:"vibrato_delay_ms,omitempty"`
}

type InstrumentParam struct {
	ID      string  `cicada:"Parameter identifier" json:"id"`
	Unit    string  `cicada:"Parameter measurement unit" json:"unit"`
	Default float64 `cicada:"Parameter initial value" json:"default"`
}

type Binding struct {
	ID    string `cicada:"Binding identifier" json:"id"`
	Value Expr   `cicada:"Expression assigned to the binding" json:"value"`
}

// Expr is encoded as exactly one of literal, name, or op+args.
type Expr struct {
	Op      string   `cicada:"Expression operator" variant:"operator" json:"op"`
	Args    []Expr   `cicada:"Operator arguments" variant:"operator" json:"args"`
	Literal *float64 `cicada:"Numeric literal" variant:"literal" json:"literal"`
	Name    string   `cicada:"Named expression reference" variant:"name" json:"name"`
}

type Kit struct {
	ID    string            `cicada:"Kit identifier" json:"id"`
	Lanes map[string]string `cicada:"Drum lane to instrument assignments" json:"lanes"`
}

type Track struct {
	Chain  []string         `cicada:"Ordered looping source patterns" range:"0..32" json:"chain,omitempty"`
	ID     string           `cicada:"Track identifier" json:"id"`
	Kind   string           `cicada:"Track instrument kind" json:"kind"`
	Params map[string]Value `cicada:"Track instrument parameters" json:"params"`
	Mixer  Mixer            `cicada:"Track mixer state" json:"mixer"`
	Slots  [16]*string      `cicada:"Sixteen pattern slots" json:"slots"`
}

type Value struct {
	Unit   string   `cicada:"Value measurement unit" json:"unit"`
	Number *float64 `cicada:"Numeric value" variant:"number" json:"number"`
	Text   string   `cicada:"Enumerated text value" variant:"text" json:"text"`
}

type Mixer struct {
	GainDB  float64     `cicada:"Track gain in decibels" unit:"dB" range:"-60..6" json:"gain_db" legacy:"cicada.project/1"`
	Pan     float64     `cicada:"Stereo pan position" range:"-1..1" json:"pan"`
	SendA   float64     `cicada:"Send A gain" range:"0..1" json:"send_a" legacy:"cicada.project/1"`
	SendB   float64     `cicada:"Send B gain" range:"0..1" json:"send_b" legacy:"cicada.project/1"`
	SendPre bool        `cicada:"Pre fader send switch" json:"send_pre" legacy:"cicada.project/1"`
	Mute    bool        `cicada:"Mute switch" json:"mute"`
	Solo    bool        `cicada:"Solo switch" json:"solo"`
	Insert  string      `cicada:"Insert effect identifier" json:"insert" legacy:"cicada.project/1"`
	Bus     string      `cicada:"Output bus identifier" json:"bus" legacy:"cicada.project/1"`
	Level   *Value      `cicada:"Explicit mixer level" json:"level,omitempty" introduced:"cicada.project/2"`
	Inserts []string    `cicada:"Ordered insert chain" json:"inserts,omitempty" introduced:"cicada.project/2"`
	Sends   []MixerSend `cicada:"Ordered named sends" json:"sends,omitempty" introduced:"cicada.project/2"`
	Out     *string     `cicada:"Explicit output bus" json:"out,omitempty" introduced:"cicada.project/2"`
	// The channel strip: input trim and polarity ahead of the inserts, then
	// the stereo mode. A track that sets none of them has none of these fields.
	Trim     *Value   `cicada:"Input trim in decibels ahead of the inserts" unit:"dB" range:"-24..24" json:"trim,omitempty" introduced:"cicada.project/2"`
	Polarity string   `cicada:"Input polarity: normal or invert" json:"polarity,omitempty" introduced:"cicada.project/2"`
	Stereo   string   `cicada:"Stereo mode: balance, mono or dual" json:"stereo,omitempty" introduced:"cicada.project/2"`
	PanLeft  *float64 `cicada:"Dual mode position of the left channel" range:"-1..1" json:"pan_left,omitempty" introduced:"cicada.project/2"`
	PanRight *float64 `cicada:"Dual mode position of the right channel" range:"-1..1" json:"pan_right,omitempty" introduced:"cicada.project/2"`
	panSet   bool
	muteSet  bool
	soloSet  bool
	wireV2   bool
}

type MixerSend struct {
	To    string `cicada:"Effect or bus destination" json:"to" introduced:"cicada.project/2"`
	Level Value  `cicada:"Send amount in linear gain or dB" json:"level" introduced:"cicada.project/2"`
	Tap   string `cicada:"Pre or post fader tap" json:"tap" introduced:"cicada.project/2"`
}

type Bus struct {
	ID    string `cicada:"Bus identifier" json:"id" introduced:"cicada.project/2"`
	Mixer Mixer  `cicada:"Bus mixer state" json:"mixer" introduced:"cicada.project/2"`
}

type Master struct {
	Mixer Mixer `cicada:"Master mixer state" json:"mixer" introduced:"cicada.project/2"`
}

type Export struct {
	ID        string `cicada:"Export identifier" json:"id" introduced:"cicada.project/2"`
	Rate      *int   `cicada:"Output sample rate" json:"rate,omitempty" introduced:"cicada.project/2"`
	Bits      *int   `cicada:"Output sample depth" json:"bits,omitempty" introduced:"cicada.project/2"`
	Tail      *Value `cicada:"Render tail length" json:"tail,omitempty" introduced:"cicada.project/2"`
	Loudness  *Value `cicada:"Integrated loudness target" json:"loudness,omitempty" introduced:"cicada.project/2"`
	TruePeak  *Value `cicada:"True peak target" json:"true_peak,omitempty" introduced:"cicada.project/2"`
	Normalize *bool  `cicada:"Static gain normalization switch" json:"normalize,omitempty" introduced:"cicada.project/2"`
}

type Pattern struct {
	Performance     *Performance        `cicada:"Optional played notes with independent gates" json:"performance,omitempty"`
	StepTicks       uint16              `cicada:"Cell duration at 960 PPQ; zero means 240 ticks" unit:"ticks" range:"0..3840" json:"step_ticks,omitempty"`
	ID              string              `cicada:"Pattern identifier" json:"id"`
	Kind            string              `cicada:"Melodic or drum pattern kind" json:"kind"`
	Steps           uint8               `cicada:"Number of steps" range:"1..64" json:"steps"`
	SwingPercent100 uint16              `cicada:"Swing percentage scaled by one hundred" unit:"percent/100" range:"5000..7500" json:"swing_percent100"`
	GatePercent     uint8               `cicada:"Note gate percentage" unit:"percent" range:"10..100" json:"gate_percent"`
	Transpose       int8                `cicada:"Semitone transposition" unit:"semitone" range:"-24..24" json:"transpose"`
	Seed            uint32              `cicada:"Pattern random seed" json:"seed"`
	Humanize        uint8               `cicada:"Largest seeded velocity offset per hit" unit:"velocity" range:"0..32" json:"humanize,omitempty" introduced:"cicada.project/2"`
	NudgeTicks      int16               `cicada:"Start offset of every step; early nudges are shifted by the compiler" unit:"ticks" range:"-240..240" json:"nudge_ticks,omitempty" introduced:"cicada.project/2"`
	LaneFeel        map[string]LaneFeel `cicada:"Per-lane swing and nudge in a drum pattern" json:"lane_feel,omitempty" introduced:"cicada.project/2"`
	MIDIFX          *PatternEffects     `cicada:"MIDI effect settings as authored; the compiler rebuilds the notes they make" json:"midi_fx,omitempty" introduced:"cicada.project/2"`
	Data            []*Step             `cicada:"Melodic steps" json:"data"`
	Lanes           map[string][]*Step  `cicada:"Drum lane steps" json:"lanes"`
	Expression      []NoteExpression    `cicada:"Resolved expression at each melodic step" json:"expression,omitempty"`
	hasMIDIFX       bool
	scaleLockOnly   bool            // the only active MIDI FX stage is scale_lock
	feelMS          map[string]bool // nudges written in ms: "" is the pattern's, else the lane
	midiFXPerf      *Performance
}

// LaneFeel is one drum lane's own swing and nudge. A lane setting replaces the
// pattern's.
type LaneFeel struct {
	SwingPercent100 uint16 `cicada:"Lane swing percentage scaled by one hundred; zero uses the pattern's swing" unit:"percent/100" range:"5000..7500" json:"swing_percent100,omitempty" introduced:"cicada.project/2"`
	NudgeTicks      *int16 `cicada:"Lane start offset; absent uses the pattern's nudge" unit:"ticks" range:"-240..240" json:"nudge_ticks,omitempty" introduced:"cicada.project/2"`
}

type NoteExpression struct {
	PitchCents        float32 `cicada:"Per-note pitch offset" unit:"ct" range:"-9600..9600" json:"pitch_cents"`
	Pressure          float32 `cicada:"Normalized per-note pressure" range:"0..1" json:"pressure"`
	Timbre            float32 `cicada:"Normalized per-note timbre" range:"0..1" json:"timbre"`
	VibratoDepthCents float32 `cicada:"Per-note vibrato depth at 5 Hz" unit:"ct" range:"0..9600" json:"vibrato_depth_cents"`
}

type Step struct {
	Note        uint8 `cicada:"MIDI note number" range:"0..127" json:"note"`
	Accent      bool  `cicada:"Accent switch" json:"accent"`
	Slide       bool  `cicada:"Slide switch" json:"slide"`
	Tie         bool  `cicada:"Tie switch" json:"tie"`
	Ratchet     uint8 `cicada:"Retrigger count" range:"1..8" json:"ratchet"`
	Probability uint8 `cicada:"Playback probability percentage" unit:"percent" range:"0..100" json:"probability"`
	Velocity    uint8 `cicada:"MIDI velocity" range:"0..127" json:"velocity"`
	Notes       []int `cicada:"Optional 2 to 4 distinct chord pitches sharing one gate" json:"notes,omitempty"`
}

type Scene struct {
	ID       string            `cicada:"Scene identifier" json:"id"`
	Bindings map[string]string `cicada:"Track to pattern assignments" json:"bindings"`
	Settings []SceneSetting    `cicada:"Ordered live parameter settings" json:"settings,omitempty" introduced:"cicada.project/2"`
}

type SceneSetting struct {
	Path  string     `cicada:"Resolved parameter path" json:"path" introduced:"cicada.project/2"`
	Value SceneValue `cicada:"Parameter value in base units" json:"value" introduced:"cicada.project/2"`
}

// SceneValue is the /2 wire form of a path-addressed parameter value. Numeric
// values carry only their base-unit number and unit; enums retain text.
type SceneValue struct {
	Unit   string   `cicada:"Base measurement unit or enum" json:"unit,omitempty" variant:"unit" introduced:"cicada.project/2"`
	Number *float64 `cicada:"Numeric value in base units" json:"number,omitempty" variant:"number" introduced:"cicada.project/2"`
	Text   string   `cicada:"Enumerated value" json:"text,omitempty" variant:"text" introduced:"cicada.project/2"`
}

func sceneValueFrom(value Value) SceneValue {
	return SceneValue{Unit: value.Unit, Number: value.Number, Text: value.Text}
}

func (value SceneValue) projectValue() Value {
	return Value{Unit: value.Unit, Number: value.Number, Text: value.Text}
}

func (value *SceneValue) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*value = SceneValue{}
	var unit string
	if raw, ok := fields["unit"]; !ok || json.Unmarshal(raw, &unit) != nil || unit == "" {
		return fmt.Errorf("scene value needs a unit")
	}
	if unit == "enum" {
		if len(fields) != 2 {
			return fmt.Errorf("enum scene value must contain only unit and text")
		}
		raw, ok := fields["text"]
		if !ok || json.Unmarshal(raw, &value.Text) != nil || value.Text == "" {
			return fmt.Errorf("enum scene value needs text")
		}
		value.Unit = unit
		return nil
	}
	if len(fields) != 2 {
		return fmt.Errorf("numeric scene value must contain only unit and number")
	}
	raw, ok := fields["number"]
	if !ok || json.Unmarshal(raw, &value.Number) != nil || value.Number == nil {
		return fmt.Errorf("numeric scene value needs a number")
	}
	value.Unit = unit
	return nil
}

type SongEntry struct {
	Scene string `cicada:"Scene identifier" json:"scene"`
	Bars  uint16 `cicada:"Scene duration in bars" unit:"bar" range:"1..999" json:"bars"`
}

type Effect struct {
	ID     string           `cicada:"Effect identifier" json:"id"`
	Kind   string           `cicada:"Built-in effect kind" json:"kind" introduced:"cicada.project/2"`
	Params map[string]Value `cicada:"Effect parameters" json:"params"`
}

var laneOrder = []string{"bd", "sd", "ch", "oh", "cp", "rs", "lt", "mt", "ht", "cb", "cy"}

func defaultMixer() Mixer { return Mixer{GainDB: -6, Insert: "none", Bus: "music"} }

func projectHasSceneSettings(p *Project) bool {
	if p == nil {
		return false
	}
	for _, scene := range p.Scenes {
		if len(scene.Settings) > 0 {
			return true
		}
	}
	return false
}

// FromScore lowers a validated source score to the versioned semantic model.
// It does not silently omit a source declaration that has no v1 representation.
func FromScore(score *notation.Score) (result *Project, diagnostics []notation.Diagnostic) {
	return fromScore(score, nil, nil)
}

// fromScore is FromScore. When parsed is the parse that produced score, its
// Validate result stands in for calling notation.Validate again (the score
// must be unchanged since); instruments, when not nil, compiles each
// instrument ValidateProject checks once per declared value.
func fromScore(score *notation.Score, parsed *notation.Parsed, instruments *instrumentCache) (result *Project, diagnostics []notation.Diagnostic) {
	defer func() {
		notation.OneCode(diagnostics)
		if score != nil {
			notation.LocateDiagnostics(diagnostics, score.Position)
		}
	}()
	if score == nil {
		return nil, []notation.Diagnostic{{Code: "CICADA-SYNTAX", Severity: "error", Message: "nil score", Position: notation.Position{Line: 1, Column: 1}}}
	}
	if parsed != nil && parsed.Validated && parsed.Score == score {
		diagnostics = slices.Clone(parsed.Validation)
	} else {
		diagnostics = notation.Validate(score)
	}
	score, _ = notation.ResolvePresets(score)
	// Resolve preset templates before selecting runtime instances. Imports
	// expose definitions; only routed library effects consume mixer instances.
	copy := *score
	copy.Effects = routedEffects(score)
	score = &copy
	programs, compiledDiagnostics := Check(score)
	diagnostics = append(diagnostics, compiledDiagnostics...)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			return nil, diagnostics
		}
	}
	if utf8.RuneCountInString(score.Title) > 120 {
		return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-LIMIT", Severity: "error", Message: "title exceeds 120 characters", Position: score.TitlePosition})
	}
	root, err := rootPitchClass(score.KeyRoot)
	if err != nil {
		position := score.KeyPosition
		if position.Line == 0 {
			position = notation.Position{Line: 1, Column: 1}
		}
		return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-KEY", Severity: "error", Message: err.Error(), Position: position})
	}
	if applycount.Enabled {
		entities := len(score.Assets) + len(score.Clips) + len(score.Samplers) + len(score.Instruments) + len(score.Kits) + len(score.Effects) + len(score.Tracks) + len(score.Buses) + len(score.Exports) + len(score.Patterns) + len(score.Scenes) + len(score.Automation) + len(score.Modulators) + len(score.Routes)
		if score.Arrange != nil {
			entities += len(score.Arrange.Placements) + len(score.Arrange.Markers)
		}
		applycount.EntitiesCompiled(entities)
	}
	p := &Project{
		Format: FormatID, Version: 1, Edition: score.Version, Title: score.Title, TempoMilli: int(score.TempoMilli),
		Key: Key{Root: root, Scale: score.Scale}, Seed: uint32(score.Seed),
		Instruments: []Instrument{}, Kits: []Kit{}, Tracks: []Track{}, Patterns: []Pattern{},
		Scenes: []Scene{}, Song: []SongEntry{}, Effects: []Effect{},
	}
	// The meter comes first: every position below is read on its map.
	if m := score.SongMeter(); m != nil {
		p.Meter = &Meter{Numerator: int(m.Beats), Denominator: int(m.Unit)}
		for _, g := range m.Groups {
			p.Meter.Groups = append(p.Meter.Groups, int(g))
		}
		p.Format, p.Version = FormatID3, 3
	}
	lowerAudio(p, score)
	lowerArrangement(p, score)
	for _, source := range score.Instruments {
		periods := programs[source.Name].PeriodExpressions
		octave := source.Octave
		inst := Instrument{ID: source.Name, Octave: &octave, Mode: source.Mode, Params: []InstrumentParam{}, Lets: []Binding{}}
		if len(source.Glide) > 0 {
			value, _, err := parseBaseValue(source.Glide[0].Value)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: source.Glide[0].ValuePosition})
			}
			inst.GlideMS = &value
		}
		for _, setting := range source.Vibrato {
			value, err := notation.VibratoSetting(setting.Name, setting.Value)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: setting.ValuePosition})
			}
			switch setting.Name {
			case "vibrato":
				inst.VibratoDepthCents = &value
			case "vibrato_rate":
				inst.VibratoRateHz = &value
			case "vibrato_delay":
				inst.VibratoDelayMS = &value
			}
		}
		for _, param := range source.Params {
			value, inferredUnit, err := parseBaseValue(param.Default)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-UNIT", Severity: "error", Message: err.Error(), Position: param.Position})
			}
			unit := param.Unit
			if unit == "" {
				unit = inferredUnit
			}
			inst.Params = append(inst.Params, InstrumentParam{ID: param.Name, Unit: unit, Default: value})
		}
		for _, binding := range source.Lets {
			inst.Lets = append(inst.Lets, Binding{ID: binding.Name, Value: projectExpr(binding.Value, periods)})
		}
		inst.Out = projectExpr(source.Output, periods)
		p.Instruments = append(p.Instruments, inst)
	}
	for _, source := range score.Kits {
		kit := Kit{ID: source.Name, Lanes: map[string]string{}}
		for _, binding := range source.Bindings {
			kit.Lanes[binding.Lane] = binding.Target
		}
		p.Kits = append(p.Kits, kit)
	}
	// Select /2 before lowering mixer fields. A later arrangement/automation
	// upgrade must not discard levels or routing needed by its JSON wire form.
	needsProject2 := sourceUsesNamedMixer(score) || sourceHasAudio(score) || score.Live != nil || score.MIDI != nil || score.Arrange != nil || len(score.Automation) > 0 || len(score.Modulators) > 0 || len(score.Routes) > 0 || score.SongMeter() != nil
	p.Live = liveFromScore(score.Live)
	p.MIDI = midiFromScore(score.MIDI)
	for _, scene := range score.Scenes {
		needsProject2 = needsProject2 || len(scene.Settings) > 0
	}
	effectKinds := make(map[string]string, len(score.Effects))
	for _, source := range score.Effects {
		effectKinds[source.Name] = source.Kind
		kind := source.Kind
		if kind == "" {
			kind = source.Name
		}
		effect := Effect{ID: source.Name, Kind: kind, Params: map[string]Value{}}
		for _, param := range source.Params {
			value, err := projectValue(param.Value)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
			}
			effect.Params[param.Name] = value
			if kind == "drive" {
				if _, err := DriveParamsFromValues(map[string]Value{param.Name: value}); err != nil {
					return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			} else if kind == "delay" {
				if _, err := DelayParamsFromValues(map[string]Value{param.Name: value}); err != nil {
					return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			} else if kind == "tape" {
				if _, err := TapeParamsFromValues(map[string]Value{param.Name: value}); err != nil {
					return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			} else if kind == "reverb" {
				if _, err := ReverbParamsFromValues(map[string]Value{param.Name: value}); err != nil {
					return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			} else if kind == "comp" {
				if _, _, err := CompSpecFromValues(map[string]Value{param.Name: value}); err != nil {
					return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			}
		}
		if source.Legacy && !needsProject2 {
			effect.Kind = ""
		}
		p.Effects = append(p.Effects, effect)
	}
	for _, source := range score.Tracks {
		track := Track{ID: source.Name, Kind: source.Kind, Params: map[string]Value{}, Mixer: defaultMixer()}
		for _, name := range source.Chain {
			track.Chain = append(track.Chain, name.Text)
		}
		mixer, err := CompileMixerParams(TrackMixerSource(score, source))
		if err != nil {
			return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: source.Position})
		}
		track.Mixer = mixer
		resolveNamedMixer(&track.Mixer, source, slotKinds(score, effectKinds))
		if needsProject2 {
			track.Mixer.wireV2 = true
			for _, param := range source.Params {
				if param.Name == "level" && param.Value != "off" {
					value, unit, parseErr := parseBaseValue(param.Value)
					if parseErr == nil && unit == "db" {
						track.Mixer.Level = &Value{Unit: "db", Number: &value}
					}
				}
			}
		} else {
			track.Mixer.Level, track.Mixer.Inserts, track.Mixer.Sends, track.Mixer.Out = nil, nil, nil, nil
			track.Mixer.Trim, track.Mixer.Polarity, track.Mixer.Stereo, track.Mixer.PanLeft, track.Mixer.PanRight = nil, "", "", nil, nil
			track.Mixer.panSet, track.Mixer.muteSet, track.Mixer.soloSet, track.Mixer.wireV2 = false, false, false, false
		}
		for _, param := range source.Params {
			if isMixerSourceParam(param.Name) && !(IsStripSetting(param.Name) && notation.TrackDeclaresParam(score, source, param.Name)) {
				continue
			}
			value, err := projectValue(param.Value)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
			}
			track.Params[param.Name] = value
		}
		p.Tracks = append(p.Tracks, track)
	}
	for _, source := range score.Buses {
		settings := notation.Track{Name: source.Name, Params: source.Params}
		mixer, err := CompileMixerParams(settings)
		if err != nil {
			return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Message: err.Error(), Severity: "error", Position: source.Position})
		}
		mixer.wireV2 = true
		mixer.Bus = source.Name
		if source.Name == "music" {
			mixer.Out = nil
			mixer.GainDB = -3
		} else if source.Name == "sfx" {
			mixer.Out = nil
			mixer.GainDB = 0
		} else {
			resolveNamedMixer(&mixer, settings, slotKinds(score, effectKinds))
			hasLevel := false
			for _, param := range source.Params {
				if param.Name == "level" {
					hasLevel = true
					if param.Value == "off" {
						mixer.Level = &Value{Unit: "enum", Text: "off"}
					} else {
						value, unit, parseErr := parseBaseValue(param.Value)
						if parseErr == nil && unit == "db" {
							mixer.Level = &Value{Unit: "db", Number: &value}
						}
					}
				}
			}
			if !hasLevel {
				mixer.GainDB = 0
			}
		}
		p.Buses = append(p.Buses, Bus{ID: source.Name, Mixer: mixer})
	}
	if needsProject2 {
		for _, effect := range score.Effects {
			if !effect.Legacy || effect.Kind != "comp" {
				continue
			}
			musicIndex := -1
			for i := range p.Buses {
				if p.Buses[i].ID == "music" {
					musicIndex = i
					break
				}
			}
			if musicIndex < 0 {
				p.Buses = append(p.Buses, Bus{ID: "music", Mixer: Mixer{
					GainDB: -3, Insert: effect.Name, Bus: "music", Inserts: []string{effect.Name}, wireV2: true,
				}})
				continue
			}
			if len(p.Buses[musicIndex].Mixer.Inserts) == 0 {
				p.Buses[musicIndex].Mixer.Insert = effect.Name
				p.Buses[musicIndex].Mixer.Inserts = []string{effect.Name}
			}
		}
	}
	if score.HasMaster {
		settings := notation.Track{Name: "master", Params: score.Master}
		mixer, err := CompileMixerParams(settings)
		if err != nil {
			position := parameterErrorPosition(settings, func(single notation.Track) error {
				_, err := CompileMixerParams(single)
				return err
			})
			if position.Line == 0 {
				position = notation.Position{Line: 1, Column: 1}
			}
			return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Message: err.Error(), Severity: "error", Position: position})
		}
		mixer.wireV2 = true
		if mixer.Level == nil {
			mixer.GainDB = 0
		}
		p.Master = &Master{Mixer: mixer}
	}
	for _, source := range score.Exports {
		export, err := compileExport(source)
		if err != nil {
			return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: source.Position})
		}
		p.Exports = append(p.Exports, export)
	}
	if needsProject2 {
		p.p2Syntax = true
		p.useFormat2()
	}
	for _, source := range score.Patterns {
		track := representativeTrack(score, source)
		pattern, err := CompileProjectPattern(score, source, track)
		if err != nil {
			return nil, append(diagnostics, patternCompileDiagnostic(err, source.Position))
		}
		p.Patterns = append(p.Patterns, pattern)
	}
	for _, source := range score.Scenes {
		scene := Scene{ID: source.Name, Bindings: map[string]string{}}
		for _, binding := range source.Bindings {
			pattern := binding.Pattern
			if pattern == "keep" {
				continue // An omitted action has the same musical meaning.
			}
			if pattern == "stop" && !scoreHasPattern(score, "stop") {
				pattern = "off" // canonical project-1 action; source spelling is stop
			}
			scene.Bindings[binding.Track] = pattern
		}
		for _, setting := range source.Settings {
			resolved, resolveErr := ResolveParameterPath(p, setting.Path)
			if resolveErr != nil {
				code := "CICADA-REFERENCE"
				var pathErr *PathError
				if errors.As(resolveErr, &pathErr) {
					code = pathErr.Code
				}
				return nil, append(diagnostics, notation.Diagnostic{Code: code, Severity: "error", Message: resolveErr.Error(), Position: setting.Position})
			}
			value, err := parseParameterValue(resolved.Descriptor, setting.Value)
			if err != nil {
				return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-UNIT", Severity: "error", Message: err.Error(), Position: setting.ValuePosition})
			}
			if resolved.Descriptor.ID == "global.tempo" && value.Number != nil {
				canonical := CanonicalTempo(*value.Number)
				value.Number = &canonical
			}
			scene.Settings = append(scene.Settings, SceneSetting{Path: setting.Path, Value: sceneValueFrom(value)})
		}
		if len(scene.Settings) > 0 {
			p.p2Syntax = true
			p.useFormat2()
		}
		p.Scenes = append(p.Scenes, scene)
	}
	for _, entry := range score.Song {
		p.Song = append(p.Song, SongEntry{Scene: entry.Scene, Bars: uint16(entry.Bars)})
	}
	if ds := lowerAutomation(p, score); len(ds) > 0 {
		return nil, append(diagnostics, ds...)
	}
	if ds := lowerModulators(p, score); len(ds) > 0 {
		diagnostics = append(diagnostics, ds...)
		for _, d := range ds {
			if d.Severity == "error" {
				return nil, diagnostics
			}
		}
	}
	if err := assignSlots(p, score); err != nil {
		return nil, append(diagnostics, notation.Diagnostic{Code: "CICADA-LIMIT", Severity: "error", Message: err.Error(), Position: projectErrorPosition(score, err)})
	}
	// Attribute immutable master controls to their declaration before the
	// whole-project check, which also validates imported semantic JSON.
	for _, effect := range p.Effects {
		if !MasterHasInsert(p, effect.ID) {
			continue
		}
		if err := validateMasterEffect(p, effect); err != nil {
			position := notation.Position{Line: 1, Column: 1}
			for _, source := range score.Effects {
				if source.Name == effect.ID {
					position = locateInParams(source.Params, messageWords(err.Error()), source.Position)
				}
			}
			return nil, append(diagnostics, notation.Diagnostic{Code: masterDiagnosticCode(err), Severity: "error", Message: err.Error(), Position: position})
		}
	}
	if err := validateProject(p, instruments); err != nil {
		return nil, append(diagnostics, notation.Diagnostic{Code: projectDiagnosticCode(err), Severity: "error", Message: err.Error(), Position: projectErrorPosition(score, err)})
	}
	diagnostics = append(diagnostics, sceneEntryWarnings(p, score)...)
	meterDiagnostics := meterWarnings(p, score)
	diagnostics = append(diagnostics, meterDiagnostics...)
	for _, d := range meterDiagnostics {
		if d.Severity == "error" {
			// Music the meter would split (swing) is refused, not played.
			return nil, diagnostics
		}
	}
	if err := validateCanonicalProjectSize(p); err != nil {
		code := projectDiagnosticCode(err)
		if errors.Is(err, errCanonicalJSONLimit) {
			code = "CICADA-LIMIT"
		}
		return nil, append(diagnostics, notation.Diagnostic{Code: code, Severity: "error", Message: err.Error(), Position: notation.Position{Line: 1, Column: 1}})
	}
	return p, diagnostics
}

func projectDiagnosticCode(err error) string {
	if err != nil {
		code, _, ok := strings.Cut(err.Error(), ":")
		if ok && strings.HasPrefix(code, "CICADA-") {
			return code
		}
	}
	return "CICADA-PARAM"
}

// CompileProjectPattern resolves one authored pattern in the chosen track's
// register, preserving its gates, chords, timing and expression.
func CompileProjectPattern(score *notation.Score, source notation.Pattern, track notation.Track) (Pattern, error) {
	compiled, err := compileRawPattern(score, source, track)
	if err != nil {
		return Pattern{}, err
	}
	pattern := Pattern{
		ID: source.Name, Kind: semanticPatternKind(score, source), Steps: compiled[0].Pattern.Len, StepTicks: compiled[0].Pattern.StepTicks,
		SwingPercent100: 5000, GatePercent: compiled[0].Pattern.GatePercent,
		Transpose: compiled[0].Pattern.Transpose, Seed: compiled[0].Pattern.Seed, Humanize: compiled[0].Pattern.Humanize,
		Data: []*Step{}, Lanes: map[string][]*Step{},
	}
	pattern.Expression = projectExpression(compiled[0].Pattern)
	pattern.Performance = projectPerformance(compiled[0].Pattern.Performance)
	if fxCfg, err := ParsePatternMIDIFX(score, source); err != nil {
		return Pattern{}, err
	} else if fxCfg.Active() && source.Kind != "drums" {
		fxSeq := compiled[0].Pattern
		if err := ApplyMIDIFX(score, source, &fxSeq); err != nil {
			return Pattern{}, err
		}
		pattern.hasMIDIFX = true
		pattern.scaleLockOnly = midiFXScaleLockOnly(fxCfg)
		pattern.midiFXPerf = projectPerformance(fxSeq.Performance)
	}
	if source.Kind != "drums" {
		pattern.MIDIFX = patternEffectsFromAttrs(source.Attrs)
	}
	for _, attr := range source.Attrs {
		if attr.Name == "swing" {
			pattern.SwingPercent100, _ = parsePercent100(attr.Value)
		}
	}
	if nudge, lanes, milliseconds, err := parsePatternFeel(score, source); err != nil {
		return Pattern{}, err
	} else {
		pattern.NudgeTicks, pattern.LaneFeel, pattern.feelMS = nudge, lanes, milliseconds
	}
	if source.Kind == "drums" {
		for _, lane := range laneOrder {
			pattern.Lanes[lane] = make([]*Step, pattern.Steps)
		}
		for _, lane := range compiled {
			pattern.Lanes[lane.Lane] = projectSteps(lane.Pattern)
		}
	} else {
		pattern.Data = projectSteps(compiled[0].Pattern)
	}
	return pattern, nil
}

func semanticPatternKind(score *notation.Score, pattern notation.Pattern) string {
	if pattern.Kind != "notes" {
		return pattern.Kind
	}
	usedByAcid := false
	for _, track := range score.Tracks {
		for _, name := range track.Chain {
			if name.Text == pattern.Name {
				if track.Kind != "acid" {
					return "notes"
				}
				usedByAcid = true
			}
		}
	}
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			if p.Content == pattern.Name {
				for _, t := range score.Tracks {
					if t.Name == p.Track {
						if t.Kind != "acid" {
							return "notes"
						}
						usedByAcid = true
					}
				}
			}
		}
	}
	for _, scene := range score.Scenes {
		for _, binding := range scene.Bindings {
			if binding.Pattern != pattern.Name {
				continue
			}
			for _, track := range score.Tracks {
				if track.Name != binding.Track {
					continue
				}
				if track.Kind != "acid" {
					return "notes"
				}
				usedByAcid = true
			}
		}
	}
	if usedByAcid {
		return "acid"
	}
	return "notes"
}

func representativeTrack(score *notation.Score, pattern notation.Pattern) notation.Track {
	for _, track := range score.Tracks {
		for _, name := range track.Chain {
			if name.Text == pattern.Name {
				return track
			}
		}
	}
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			if p.Content == pattern.Name {
				for _, t := range score.Tracks {
					if t.Name == p.Track {
						return t
					}
				}
			}
		}
	}
	for _, scene := range score.Scenes {
		for _, binding := range scene.Bindings {
			if binding.Pattern == pattern.Name {
				for _, track := range score.Tracks {
					if track.Name == binding.Track {
						return track
					}
				}
			}
		}
	}
	kind := "acid"
	if pattern.Kind == "drums" {
		kind = "drums"
	} else if pattern.Kind == "notes" {
		kind = "unused_notes"
	}
	return notation.Track{Kind: kind}
}

func scoreHasPattern(score *notation.Score, name string) bool {
	for _, pattern := range score.Patterns {
		if pattern.Name == name {
			return true
		}
	}
	return false
}

func projectSteps(source seq.Pattern) []*Step {
	steps := make([]*Step, source.Len)
	for i := uint8(0); i < source.Len; i++ {
		decoded, _ := seq.UnpackStep(source.Steps[i])
		if !decoded.Gate {
			continue
		}
		steps[i] = &Step{
			Note: decoded.Note, Accent: decoded.Accent, Slide: decoded.Slide,
			Tie: decoded.Tie, Ratchet: decoded.Ratchet, Probability: decoded.Probability,
			Velocity: decoded.Velocity,
		}
		if chord := source.Chords[i]; chord.Count > 0 {
			steps[i].Notes = make([]int, chord.Count)
			for n := uint8(0); n < chord.Count; n++ {
				steps[i].Notes[n] = int(chord.Notes[n])
			}
		}
	}
	return steps
}

func assignSlots(p *Project, score *notation.Score) error {
	used := make(map[string]map[string]bool, len(p.Tracks))
	explicit := make(map[string]int, len(score.Patterns))
	for _, pattern := range score.Patterns {
		for _, attr := range pattern.Attrs {
			if attr.Name == "slot" {
				slot, err := strconv.Atoi(attr.Value)
				if err != nil || slot < 0 || slot >= 16 {
					return fmt.Errorf("pattern %s has invalid slot %q", pattern.Name, attr.Value)
				}
				explicit[pattern.Name] = slot
			}
		}
	}
	for _, track := range p.Tracks {
		if used[track.ID] == nil {
			used[track.ID] = map[string]bool{}
		}
		for _, name := range track.Chain {
			used[track.ID][name] = true
		}
	}
	for _, placement := range arrangementPlacements(p) {
		if used[placement.Track] == nil {
			used[placement.Track] = map[string]bool{}
		}
		used[placement.Track][placement.Content] = true
	}
	for _, scene := range p.Scenes {
		for track, pattern := range scene.Bindings {
			if pattern == "off" || pattern == "keep" {
				continue
			}
			if used[track] == nil {
				used[track] = map[string]bool{}
			}
			used[track][pattern] = true
		}
	}
	if p.Live != nil {
		for _, stinger := range p.Live.Stingers {
			if used[stinger.Track] == nil {
				used[stinger.Track] = map[string]bool{}
			}
			used[stinger.Track][stinger.Pattern] = true
		}
	}
	for ti := range p.Tracks {
		track := &p.Tracks[ti]
		if p.Edition == 2 && track.Kind == "audio" {
			var err error
			track.Slots, err = ClipSlots(p, *track)
			if err != nil {
				return err
			}
			continue
		}
		for _, pattern := range p.Patterns {
			if !used[track.ID][pattern.ID] {
				continue
			}
			slot, hasSlot := explicit[pattern.ID]
			if !hasSlot {
				continue
			}
			if prior := track.Slots[slot]; prior != nil {
				return fmt.Errorf("track %s slot %d is assigned to both %s and %s", track.ID, slot, *prior, pattern.ID)
			}
			id := pattern.ID
			track.Slots[slot] = &id
		}
		next := 0
		for _, pattern := range p.Patterns {
			if !used[track.ID][pattern.ID] {
				continue
			}
			if _, hasSlot := explicit[pattern.ID]; hasSlot {
				continue
			}
			for next < len(track.Slots) && track.Slots[next] != nil {
				next++
			}
			if next == len(track.Slots) {
				return fmt.Errorf("track %s uses more than 16 patterns", track.ID)
			}
			id := pattern.ID
			track.Slots[next] = &id
			next++
		}
	}
	return nil
}

func projectExpr(source *notation.Expr, periods map[*notation.Expr]bool) Expr {
	if source == nil {
		return Expr{}
	}
	switch source.Kind {
	case "number":
		value, _, _ := parseBaseValue(source.Text)
		return Expr{Literal: &value}
	case "name":
		return Expr{Name: source.Text}
	case "binary":
		op := source.Text
		if op == "/" && periods[source] {
			op = "period"
		}
		return Expr{Op: op, Args: []Expr{projectExpr(source.Left, periods), projectExpr(source.Right, periods)}}
	case "call":
		out := Expr{Op: source.Text, Args: []Expr{}}
		for _, arg := range source.Args {
			out.Args = append(out.Args, projectExpr(arg, periods))
		}
		return out
	}
	return Expr{}
}

func projectValue(source string) (Value, error) {
	if strings.HasPrefix(source, "\"") {
		value, err := strconv.Unquote(source)
		return Value{Unit: "enum", Text: value}, err
	}
	value, unit, err := parseBaseValue(source)
	if err == nil {
		return Value{Unit: unit, Number: &value}, nil
	}
	if strings.IndexFunc(source, func(r rune) bool { return r == ' ' || r == '\n' }) >= 0 {
		return Value{}, fmt.Errorf("invalid value %q", source)
	}
	return Value{Unit: "enum", Text: source}, nil
}

// parseBaseValue is the shared source-number parser, paramdefs.ParseBase.
func parseBaseValue(source string) (float64, string, error) { return paramdefs.ParseBase(source) }

func rootPitchClass(source string) (uint8, error) {
	if len(source) == 0 {
		return 0, fmt.Errorf("empty key root")
	}
	root, ok := chromatic[source[0]]
	if !ok {
		return 0, fmt.Errorf("invalid key root %q", source)
	}
	if len(source) == 2 {
		if source[1] == '#' {
			root++
		} else if source[1] == 'b' {
			root--
		}
	}
	return uint8((root + 12) % 12), nil
}
