package notation

import (
	"fmt"
	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

var acidParams = map[string]bool{
	"tune": true, "fine": true, "wave": true, "pw": true, "detune": true,
	"sub": true, "cutoff": true, "reso": true, "envmod": true, "decay": true,
	"accent": true, "drive": true, "release": true, "slide": true,
	"gate": true, "filter": true, "savage": true, "octave": true,
	"vibrato": true, "vibrato_rate": true, "vibrato_delay": true,
}

var mixerParams = map[string]bool{
	"level": true, "pan": true, "send_a": true, "send_b": true,
	"send_pre": true, "mute": true, "solo": true, "insert": true, "bus": true,
	"send": true, "out": true,
	"trim": true, "polarity": true, "stereo": true, "pan_left": true, "pan_right": true,
}

// stripSettings are the channel strip settings of a track. A bus or the master
// has no strip.
var stripSettings = map[string]bool{
	"trim": true, "polarity": true, "stereo": true, "pan_left": true, "pan_right": true,
}

func instrumentDeclares(inst Instrument, name string) bool {
	for _, input := range inst.Params {
		if input.Name == name {
			return true
		}
	}
	return false
}

// TrackDeclaresParam reports whether the instrument a track plays declares a
// parameter called name. A channel strip name that the instrument declares is
// the instrument's parameter, as glide is: the declaration wins.
func TrackDeclaresParam(s *Score, track Track, name string) bool {
	kind := ResolveVoice(s, track.Kind)
	for _, inst := range s.Instruments {
		if inst.Name == kind || inst.Name == track.Kind {
			return instrumentDeclares(inst, name)
		}
	}
	return false
}

// stripSettingRefusal refuses a channel strip setting written outside a track.
func stripSettingRefusal(param Param, add func(string, string, string, Position)) bool {
	if !stripSettings[param.Name] {
		return false
	}
	add("CICADA-PARAM", param.Name+" is a track setting", "error", param.Position)
	return true
}

var drumParams = map[string]map[string]bool{
	"bd": {"tune": true, "decay": true, "sweep": true, "sweep_time": true, "click": true, "drive": true},
	"sd": {"tune": true, "tone": true, "mix": true, "snappy": true, "decay": true},
	"ch": {"tune": true, "decay": true, "tone": true, "metal": true},
	"oh": {"tune": true, "decay": true, "tone": true, "metal": true},
	"cp": {"tune": true, "tone": true, "decay": true, "spread": true},
	"rs": {"tune": true, "decay": true},
	"lt": {"tune": true, "decay": true, "sweep": true},
	"mt": {"tune": true, "decay": true, "sweep": true},
	"ht": {"tune": true, "decay": true, "sweep": true},
	"cb": {"tune": true, "decay": true},
	"cy": {"tune": true, "decay": true, "tone": true},
}

var scales = scaleSet()

// ParseSamplerPitch reads a pitch name such as d2, c#2 or eb3 as a MIDI note.
// Octaves follow the sampler root spelling, so c4 is 60 and d2 is 38.
func ParseSamplerPitch(name string) (int, bool) {
	if len(name) < 2 || len(name) > 3 {
		return 0, false
	}
	base, ok := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}[name[0]]
	if !ok {
		return 0, false
	}
	rest := name[1:]
	switch rest[0] {
	case '#':
		base++
		rest = rest[1:]
	case 'b':
		base--
		rest = rest[1:]
	}
	if len(rest) != 1 || rest[0] < '0' || rest[0] > '9' {
		return 0, false
	}
	note := 12*(int(rest[0]-'0')+1) + base
	if note < 0 || note > 127 {
		return 0, false
	}
	return note, true
}

func hasInstrument(instruments map[string]Instrument, name string) bool {
	_, ok := instruments[name]
	return ok
}

// isSamplerBinding reports whether a kit target reads as <sampler>.<pitch>: its
// prefix is a declared sampler, or its suffix is a pitch name.
// cutLast splits s around its last sep. A kit target splits at its last dot,
// because a library qualifies the sampler name itself: demo.tone.shells.d2
// is pitch d2 of sampler demo.tone.shells.
func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

func isSamplerBinding(name, pitch string, samplers map[string]Sampler) bool {
	if _, declared := samplers[name]; declared {
		return true
	}
	_, ok := ParseSamplerPitch(pitch)
	return ok
}

// MaxHumanize is the largest pattern humanize velocity offset.
const MaxHumanize = 32

// Validate checks the meaning of a syntactically valid score. It leaves the
// source model unchanged, including any invalid slide flags, for editor use.
func Validate(s *Score) (ds []Diagnostic) {
	if applycount.Enabled {
		applycount.NotationValidation()
	}
	defer func() {
		OneCode(ds)
		LocateDiagnostics(ds, s.Position)
	}()
	sourceEffects := s.Effects
	s, ds = ResolvePresets(s)
	assets, clips, audioIssues := validateAudio(s)
	ds = append(ds, audioIssues...)
	ds = append(ds, validateArrangement(s, assets, clips)...)
	ds = append(ds, ValidateModulators(s)...)
	ds = append(ds, ValidateLive(s.Live, s.Tracks)...)
	ds = append(ds, validateMappedMacros(s)...)
	ds = append(ds, validateMIDI(s)...)
	ds = append(ds, ValidateDirector(s.Live, s.Tracks, s.Patterns, s.Scenes, s.Kits)...)
	add := func(code, message, severity string, p Position) {
		ds = append(ds, Diagnostic{Code: code, Message: message, Severity: severity, Position: p})
	}
	checkID := func(id string, p Position) {
		if len(id) < 1 || len(id) > 64 {
			add("CICADA-LIMIT", "identifier must contain 1 to 64 bytes", "error", p)
		}
	}
	if s.Live != nil && s.Version != 2 {
		add("CICADA-VERSION", "live controls require edition 2", "error", s.Live.Position)
	}
	if s.Version != 1 && s.Version != 2 {
		add("CICADA-VERSION", "only cicada 1 and 2 are supported", "error", Position{Line: 1, Column: 1})
	}
	if s.Version == 2 {
		for _, effect := range sourceEffects {
			if effect.Legacy {
				add("CICADA-VERSION", "legacy fx shorthand requires an explicit effect kind in edition 2", "error", effect.Position)
			}
		}
		for _, track := range s.Tracks {
			for _, param := range track.Params {
				if param.Name == "send_a" || param.Name == "send_b" || param.Name == "send_pre" || param.Name == "bus" || param.Name == "level" && param.Value == "off" {
					add("CICADA-VERSION", "legacy mixer spelling "+param.Name+" requires cicada fix in edition 2", "error", param.Position)
				}
			}
		}
	}
	if s.TempoMilli < 20_000 || s.TempoMilli > 300_000 {
		add("CICADA-PARAM", "tempo must be 20 to 300 BPM with at most three decimals", "error", s.TempoPosition)
	}
	if !utf8.ValidString(s.Title) || utf8.RuneCountInString(s.Title) > 120 {
		add("CICADA-LIMIT", "title must contain at most 120 Unicode characters", "error", s.TitlePosition)
	}
	if !validKeyRoot(s.KeyRoot) || !scales[s.Scale] {
		add("CICADA-KEY", "unknown key or scale", "error", s.KeyPosition)
	}
	if s.SeedLiteral != "" {
		if _, err := strconv.ParseUint(s.SeedLiteral, 10, 32); err != nil {
			add("CICADA-SEED", "seed must be 0 to 4294967295", "error", s.SeedPosition)
		}
	}
	if len(s.Tracks) == 0 || len(s.Tracks) > limits.MaxTracks {
		add("CICADA-LIMIT", fmt.Sprintf("score must have 1 to %d tracks", limits.MaxTracks), "error", Position{Line: 1, Column: 1})
	}
	instruments := make(map[string]Instrument, len(s.Instruments))
	samplers := make(map[string]Sampler, len(s.Samplers))
	for _, sampler := range s.Samplers {
		samplers[sampler.Name] = sampler
	}
	for _, inst := range s.Instruments {
		checkID(inst.Name, inst.Position)
		_, isModal := modal.ParseTrackKind(inst.Name)
		if isModal || inst.Name == "acid" || inst.Name == "drums" || inst.Name == "guitar" || inst.Name == "wavetable" || inst.Name == "granular" || s.Version == 2 && inst.Name == "audio" {
			add("CICADA-DUPLICATE", "instrument name is reserved: "+inst.Name, "error", inst.Position)
		}
		if _, exists := instruments[inst.Name]; exists {
			add("CICADA-DUPLICATE", "duplicate instrument "+inst.Name, "error", inst.Position)
		}
		instruments[inst.Name] = inst
		if inst.Octave < 0 || inst.Octave > 6 {
			add("CICADA-PARAM", "instrument octave must be 0 to 6", "error", inst.OctavePosition)
		}
		if len(inst.Glide) > 1 {
			add("CICADA-DUPLICATE", "duplicate instrument glide", "error", inst.Glide[1].Position)
		}
		for _, glide := range inst.Glide {
			value := parseDurationMS(glide.Value)
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 10000 {
				add("CICADA-PARAM", "glide must be a duration from 0 to 10000ms", "error", glide.ValuePosition)
			}
		}
		vibratoSeen := map[string]bool{}
		for _, setting := range inst.Vibrato {
			if vibratoSeen[setting.Name] {
				add("CICADA-DUPLICATE", "duplicate instrument "+setting.Name, "error", setting.Position)
			}
			vibratoSeen[setting.Name] = true
			if _, err := VibratoSetting(setting.Name, setting.Value); err != nil {
				add("CICADA-PARAM", err.Error(), "error", setting.ValuePosition)
			}
		}
		if inst.Mode != "mono" && inst.Mode != "poly" {
			add("CICADA-PARAM", "voice mode must be mono or poly", "error", inst.Position)
		}
		if inst.Output == nil {
			add("CICADA-PARAM", "voice needs an out expression", "error", inst.Position)
		}
		seen := map[string]bool{}
		for _, param := range inst.Params {
			checkID(param.Name, param.Position)
			if seen[param.Name] {
				add("CICADA-DUPLICATE", "duplicate instrument parameter "+param.Name, "error", param.Position)
			}
			seen[param.Name] = true
			if param.Unit != "" && param.Unit != "hz" && param.Unit != "ms" && param.Unit != "unit" && param.Unit != "db" {
				add("CICADA-UNIT", "instrument parameter unit must be hz, ms, unit, or db", "error", param.Position)
			}
		}
		for _, let := range inst.Lets {
			checkID(let.Name, let.Position)
		}
	}
	kits := make(map[string]Kit, len(s.Kits))
	for _, kit := range s.Kits {
		checkID(kit.Name, kit.Position)
		_, instrumentNameTaken := instruments[kit.Name]
		_, isModal := modal.ParseTrackKind(kit.Name)
		if isModal || kit.Name == "acid" || kit.Name == "drums" || kit.Name == "guitar" || kit.Name == "wavetable" || kit.Name == "granular" || s.Version == 2 && kit.Name == "audio" || instrumentNameTaken {
			add("CICADA-DUPLICATE", "kit name is reserved or already declared: "+kit.Name, "error", kit.Position)
		}
		if _, exists := kits[kit.Name]; exists {
			add("CICADA-DUPLICATE", "duplicate kit "+kit.Name, "error", kit.Position)
		}
		kits[kit.Name] = kit
		seenLanes := map[string]bool{}
		for _, binding := range kit.Bindings {
			if drumParams[binding.Lane] == nil {
				add("CICADA-REFERENCE", "unknown kit lane "+binding.Lane, "error", binding.Position)
			}
			if seenLanes[binding.Lane] {
				add("CICADA-DUPLICATE", "kit binds lane twice: "+binding.Lane, "error", binding.Position)
			}
			seenLanes[binding.Lane] = true
			if strings.HasPrefix(binding.Target, "builtin.") {
				lane := strings.TrimPrefix(binding.Target, "builtin.")
				if drumParams[lane] == nil {
					add("CICADA-REFERENCE", "unknown built-in drum "+lane, "error", binding.Position)
				}
			} else if strings.HasPrefix(binding.Target, "model.") {
				if _, ok := modeledkit.ParseProfile(strings.TrimPrefix(binding.Target, "model.")); !ok {
					add("CICADA-REFERENCE", "unknown modeled drum "+binding.Target, "error", binding.Position)
				}
			} else if name, pitch, dotted := cutLast(binding.Target, "."); dotted && !hasInstrument(instruments, binding.Target) && isSamplerBinding(name, pitch, samplers) {
				sampler, declared := samplers[name]
				switch {
				case !declared:
					add("CICADA-REFERENCE", "kit binds "+binding.Target+", but no sampler named "+name+" is declared", "error", binding.Position)
				case sampler.Pack == "":
					add("CICADA-UNSUPPORTED", "kit lanes can bind only sample packs; sampler "+name+" has no pack", "error", binding.Position)
				default:
					if _, ok := ParseSamplerPitch(pitch); !ok {
						add("CICADA-PARAM", pitch+" is not a note name from c0 to g9, such as d2 or c#2", "error", binding.Position)
					}
				}
			} else if inst, exists := instruments[binding.Target]; !exists {
				add("CICADA-REFERENCE", "unknown kit instrument "+binding.Target, "error", binding.Position)
			} else if inst.Mode == "poly" {
				add("CICADA-UNSUPPORTED", "poly instruments cannot be kit lanes", "error", binding.Position)
			}
		}
	}
	trackByName := make(map[string]Track, len(s.Tracks))
	namespace := map[string]string{"music": "built-in bus", "sfx": "built-in bus"}
	for _, t := range s.Tracks {
		checkID(t.Name, t.Position)
		checkID(t.Kind, t.Position)
		if _, exists := trackByName[t.Name]; exists {
			add("CICADA-DUPLICATE", "duplicate track "+t.Name, "error", t.Position)
		}
		if previous, exists := namespace[t.Name]; exists {
			add("CICADA-DUPLICATE", "track name "+t.Name+" conflicts with "+previous, "error", t.Position)
		}
		trackByName[t.Name] = t
		namespace[t.Name] = "track"
		_, isModal := modal.ParseTrackKind(t.Kind)
		if t.Kind != "acid" && !isModal && t.Kind != "drums" && t.Kind != "piano" && t.Kind != "bowed" && t.Kind != "brass" && t.Kind != "bass" && t.Kind != "pluck" && t.Kind != "choir" && t.Kind != "wind" && t.Kind != "orch" && t.Kind != "handperc" && t.Kind != "analog" && t.Kind != "solo" && keyboard.ID(t.Kind) == 0 && t.Kind != "guitar" && t.Kind != "wavetable" && t.Kind != "granular" && !(s.Version == 2 && t.Kind == "audio") && !scoreHasSampler(s, t.Kind) {
			if _, instrumentOK := instruments[t.Kind]; !instrumentOK {
				if _, kitOK := kits[t.Kind]; !kitOK {
					add("CICADA-REFERENCE", "unknown instrument "+t.Kind, "error", t.Position)
				}
			}
		}
		if t.Kind == "guitar" {
			if s.Version != 2 {
				add("CICADA-VERSION", "experimental guitar requires edition 2", "error", t.Position)
			}
			optIn := false
			for _, param := range t.Params {
				if param.Name == "experimental" && param.Value == "on" {
					optIn = true
				}
			}
			if !optIn {
				add("CICADA-EXPERIMENTAL", "guitar requires experimental = on", "error", t.Position)
			}
		}
		seen := map[string]bool{}
		for _, param := range t.Params {
			checkID(param.Name, param.Position)
			key := param.Name
			if param.Name == "send" {
				key += "." + param.Target
			}
			if seen[key] {
				add("CICADA-DUPLICATE", "duplicate parameter "+key, "error", param.Position)
			}
			seen[key] = true
			if !validTrackParam(t.Kind, param.Name, instruments, kits) {
				add("CICADA-PARAM", "unknown parameter "+param.Name, "error", param.Position)
			}
			if param.Name == "glide" {
				if inst, ok := instruments[t.Kind]; ok {
					declared := false
					for _, input := range inst.Params {
						declared = declared || input.Name == "glide"
					}
					if !declared {
						value := parseDurationMS(param.Value)
						if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 10000 {
							add("CICADA-PARAM", "glide must be a duration from 0 to 10000ms", "error", param.ValuePosition)
						}
					}
				}
			}
			if IsVibratoSetting(param.Name) {
				declared, graph := false, false
				if inst, ok := instruments[t.Kind]; ok {
					graph = true
					for _, input := range inst.Params {
						declared = declared || input.Name == param.Name
					}
				}
				if t.Kind == "acid" || graph && !declared {
					if _, err := VibratoSetting(param.Name, param.Value); err != nil {
						add("CICADA-PARAM", err.Error(), "error", param.ValuePosition)
					}
				}
			}
			if notationModeledPiano(s, t.Kind) && param.Name == "sustain" {
				value, unit, err := notationBaseValue(param.Value)
				if err != nil || unit != "unit" || !finiteMixerNumber(value) || value < 0 || value > 1 {
					add("CICADA-PARAM", "piano sustain must be a unitless value from 0 to 1", "error", param.ValuePosition)
				}
			}
			if isModal && param.Name == "sustain" && !validModalSustain(param.Value) {
				add("CICADA-PARAM", "modal sustain must be on, off or a unitless value from 0 to 1", "error", param.ValuePosition)
			}
		}
	}
	accidentalsSeen := map[Position]bool{}
	for _, phrase := range s.Phrases {
		checkID(phrase.Name, phrase.Position)
		accidentalAfterOctave(phrase.Steps, accidentalsSeen, add)
	}
	if len(s.Patterns) == 0 && len(s.Clips) == 0 {
		add("CICADA-LIMIT", "score needs at least one pattern", "error", Position{Line: 1, Column: 1})
	}
	patterns := make(map[string]Pattern, len(s.Patterns))
	explicitSlots := make(map[string]struct {
		index    int
		position Position
	})
	for _, p := range s.Patterns {
		checkID(p.Name, p.Position)
		if _, exists := patterns[p.Name]; exists {
			add("CICADA-DUPLICATE", "duplicate pattern "+p.Name, "error", p.Position)
		}
		patterns[p.Name] = p
		steps := 0
		if p.Performance != nil {
			steps = 1
			if err := p.Performance.Validate(); err != nil {
				add("CICADA-PERFORMANCE", err.Error(), "error", p.Position)
			}
		} else if (p.Kind == "acid" || p.Kind == "notes") && len(p.Steps) > 0 {
			steps = len(p.Steps)
		} else if len(p.Lanes) > 0 {
			steps = len(p.Lanes[0].Hits)
		}
		if steps < 1 || steps > 64 {
			add("CICADA-LIMIT", "pattern must have 1 to 64 steps", "error", p.Position)
		}
		seenExpression := map[string]bool{}
		for _, row := range p.Expression {
			if seenExpression[row.Name] {
				add("CICADA-DUPLICATE", "duplicate expression row "+row.Name, "error", row.Position)
			}
			seenExpression[row.Name] = true
			if len(row.Values) != steps {
				add("CICADA-PARAM", "expression row length differs from pattern", "error", row.Position)
			}
			if row.Name != "bend" && row.Name != "vibrato" && row.Name != "pressure" && row.Name != "timbre" {
				add("CICADA-PARAM", "unknown expression row "+row.Name, "error", row.Position)
				continue
			}
			for _, token := range row.Values {
				if token.Text == "." {
					continue
				}
				if _, err := ExpressionValue(row.Name, token.Text); err != nil {
					add("CICADA-PARAM", err.Error(), "error", token.Position)
				}
			}
		}
		seenAttrs := map[string]bool{}
		for _, a := range p.Attrs {
			if seenAttrs[a.Name] {
				add("CICADA-DUPLICATE", "duplicate pattern attribute "+a.Name, "error", a.Position)
			}
			seenAttrs[a.Name] = true
			switch a.Name {
			case "length":
				if p.Performance == nil || !strings.HasSuffix(a.Value, "ticks") {
					add("CICADA-PERFORMANCE", "length in ticks belongs to a performance pattern", "error", a.Position)
				}
			case "step":
				if _, err := GridTicks(a.Value); err != nil {
					add("CICADA-GRID", err.Error(), "error", a.ValuePosition)
				}
			case "steps":
				n, err := strconv.Atoi(a.Value)
				if err != nil || n != steps {
					add("CICADA-PARAM", "steps attribute must equal the number of cells", "error", a.Position)
				}
			case "swing":
				n := parseMilli(strings.TrimSuffix(a.Value, "%"))
				if n < 50_000 || n > 75_000 {
					add("CICADA-PARAM", "swing must be 50 to 75 percent", "error", a.Position)
				}
			case "gate":
				n, err := strconv.Atoi(strings.TrimSuffix(a.Value, "%"))
				if err != nil || n < 10 || n > 100 {
					add("CICADA-PARAM", "gate must be 10 to 100 percent", "error", a.Position)
				}
			case "seed":
				if _, err := strconv.ParseUint(a.Value, 10, 32); err != nil {
					add("CICADA-SEED", "pattern seed must be 0 to 4294967295", "error", a.ValuePosition)
				}
			case "transpose":
				n, err := strconv.Atoi(a.Value)
				if err != nil || n < -24 || n > 24 {
					add("CICADA-PARAM", "transpose must be -24 to 24 semitones", "error", a.ValuePosition)
				} else if p.Kind == "drums" && n != 0 {
					add("CICADA-UNSUPPORTED", "drum patterns cannot transpose lanes", "error", a.ValuePosition)
				}
			case "humanize":
				n, err := strconv.Atoi(a.Value)
				if err != nil || n < 0 || n > MaxHumanize {
					add("CICADA-PARAM", fmt.Sprintf("humanize must be an integer velocity offset from 0 to %d", MaxHumanize), "error", a.ValuePosition)
				} else if p.Kind == "acid" {
					add("CICADA-UNSUPPORTED", "acid patterns do not support humanize", "error", a.ValuePosition)
				}
			case "slot":
				n, err := strconv.Atoi(a.Value)
				if err != nil || n < 0 || n > 15 {
					add("CICADA-PARAM", "slot must be an integer from 0 to 15", "error", a.ValuePosition)
				} else {
					explicitSlots[p.Name] = struct {
						index    int
						position Position
					}{n, a.ValuePosition}
				}
			case "arp":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support arp", "error", a.Position)
				} else if !isValidArpMode(a.Value) {
					add("CICADA-PARAM", "arp must be off, up, down, updown, random, or chord", "error", a.ValuePosition)
				}
			case "arp_rate":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support arp_rate", "error", a.Position)
				} else if _, err := GridTicks(a.Value); err != nil {
					add("CICADA-GRID", err.Error(), "error", a.ValuePosition)
				}
			case "arp_octaves":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support arp_octaves", "error", a.Position)
				} else if n, err := strconv.Atoi(a.Value); err != nil || n < 1 || n > 4 {
					add("CICADA-PARAM", "arp_octaves must be an integer from 1 to 4", "error", a.ValuePosition)
				}
			case "arp_gate":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support arp_gate", "error", a.Position)
				} else if n, err := strconv.Atoi(strings.TrimSuffix(a.Value, "%")); err != nil || n < 10 || n > 100 {
					add("CICADA-PARAM", "arp_gate must be 10 to 100 percent", "error", a.ValuePosition)
				}
			case "chord":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support chord", "error", a.Position)
				} else if !isValidChordMode(a.Value) {
					add("CICADA-PARAM", "chord must be off, triad, maj7, min7, dom7, sus2, sus4, fifth, octaves, dim, or aug", "error", a.ValuePosition)
				}
			case "scale_lock":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support scale_lock", "error", a.Position)
				} else if !isValidScaleLock(a.Value) {
					add("CICADA-PARAM", "scale_lock must be off, on, or a named scale (minor, major, dorian, phrygian, lydian, locrian, melodic, mixolydian, pent, majpent, blues, harmonic_minor)", "error", a.ValuePosition)
				}
			case "strum":
				if p.Kind == "drums" {
					add("CICADA-UNSUPPORTED", "drum patterns do not support strum", "error", a.Position)
				} else if !isValidStrum(a.Value) {
					add("CICADA-PARAM", "strum must be -120ms to 120ms or -240ticks to 240ticks", "error", a.ValuePosition)
				}
			default:
				if kind, lane, ok := FeelAttr(a.Name); ok {
					validateFeelAttr(p, a, kind, lane, add)
				} else {
					add("CICADA-PARAM", "unknown pattern attribute "+a.Name, "error", a.Position)
				}
			}
		}
		if p.Kind == "acid" || p.Kind == "notes" {
			accidentalAfterOctave(p.Steps, accidentalsSeen, add)
			for i, token := range p.Steps {
				if (s.Scale == "pent" || s.Scale == "blues") && len(token.Text) > 0 && (token.Text[0] == '2' || token.Text[0] == '6') {
					add("CICADA-SCALE-DEGREE", "scale "+s.Scale+" has no degree "+token.Text[:1], "error", token.Position)
				}
				if s.Scale == "majpent" && len(token.Text) > 0 && (token.Text[0] == '4' || token.Text[0] == '7') {
					add("CICADA-SCALE-DEGREE", "scale "+s.Scale+" has no degree "+token.Text[:1], "error", token.Position)
				}
				if strings.Contains(token.Text, "~") && p.Steps[(i+1)%len(p.Steps)].Text == "." {
					message := "slide has no target in this pattern; a pattern or scene switch may supply one"
					if i+1 < len(p.Steps) {
						message = "slide into the next rest has no effect unless the pattern switches"
					}
					add("CICADA-SLIDE-REST", message, "warning", token.Position)
				}
			}
		} else {
			seenLanes := map[string]bool{}
			for _, lane := range p.Lanes {
				if _, ok := drumParams[lane.Name]; !ok {
					add("CICADA-REFERENCE", "unknown drum lane "+lane.Name, "error", lane.Position)
				}
				if seenLanes[lane.Name] {
					add("CICADA-DUPLICATE", "duplicate drum lane "+lane.Name, "error", lane.Position)
				}
				seenLanes[lane.Name] = true
				if len(lane.Hits) != steps {
					add("CICADA-PARAM", fmt.Sprintf("drum lane %s has %d cells, but lane %s has %d; every lane needs the same count, and x1 to x9 are one cell each", lane.Name, len(lane.Hits), p.Lanes[0].Name, steps), "error", lane.Position)
				}
			}
		}
	}
	scenes := make(map[string]bool, len(s.Scenes))
	for _, track := range s.Tracks {
		if track.Chain != nil && (len(track.Chain) < 1 || len(track.Chain) > 32) {
			add("CICADA-CHAIN", "chain needs 1..32 pattern names", "error", track.Position)
		}
		for _, name := range track.Chain {
			if _, ok := patterns[name.Text]; !ok {
				add("CICADA-REFERENCE", "chain references unknown pattern "+name.Text, "error", name.Position)
			}
		}
	}

	for _, scene := range s.Scenes {
		checkID(scene.Name, scene.Position)
		if scenes[scene.Name] {
			add("CICADA-DUPLICATE", "duplicate scene "+scene.Name, "error", scene.Position)
		}
		scenes[scene.Name] = true
		seenTracks := map[string]bool{}
		for _, b := range scene.Bindings {
			checkID(b.Track, b.Position)
			checkID(b.Pattern, b.Position)
			track, trackOK := trackByName[b.Track]
			if !trackOK {
				add("CICADA-REFERENCE", "scene references unknown track "+b.Track, "error", b.Position)
			}
			if seenTracks[b.Track] {
				add("CICADA-DUPLICATE", "scene assigns track twice: "+b.Track, "error", b.Position)
			}
			seenTracks[b.Track] = true
			if b.Pattern == "keep" || b.Pattern == "off" || b.Pattern == "stop" && patterns["stop"].Name == "" {
				continue
			}
			if s.Version == 2 && track.Kind == "audio" {
				names := []string{}
				for _, clip := range s.Clips {
					names = append(names, clip.Name)
				}
				if !scoreHasClip(s, b.Pattern) {
					add("CICADA-REFERENCE", AudioReferenceMessage("clip", b.Pattern, names), "error", b.Position)
				}
				continue
			}
			if scoreHasClip(s, b.Pattern) {
				add("CICADA-CLIP-RANGE", "expected audio track for clip; actual "+track.Kind, "error", b.Position)
				continue
			}
			pattern, patternOK := patterns[b.Pattern]
			if !patternOK {
				add("CICADA-REFERENCE", "scene references unknown pattern "+b.Pattern, "error", b.Position)
			} else if trackOK {
				_, kitTrack := kits[track.Kind]
				_, instTrack := instruments[track.Kind]
				handPercTrack := track.Kind == "handperc" && !instTrack && !scoreHasSampler(s, track.Kind)
				drumTrack := track.Kind == "drums" || kitTrack || handPercTrack
				compatible := (drumTrack && pattern.Kind == "drums") ||
					(track.Kind == "acid" && (pattern.Kind == "acid" || pattern.Kind == "notes")) ||
					(track.Kind != "acid" && !drumTrack && pattern.Kind == "notes")
				if !compatible {
					add("CICADA-PARAM", "pattern kind differs from track instrument", "error", b.Position)
				}
			}
		}
	}
	usedPatterns := make(map[string]map[string]bool)
	for _, scene := range s.Scenes {
		for _, binding := range scene.Bindings {
			if s.Version == 2 && trackByName[binding.Track].Kind == "audio" || binding.Pattern == "off" || binding.Pattern == "keep" || binding.Pattern == "stop" && patterns["stop"].Name == "" {
				continue
			}
			if usedPatterns[binding.Track] == nil {
				usedPatterns[binding.Track] = make(map[string]bool)
			}
			usedPatterns[binding.Track][binding.Pattern] = true
		}
	}
	if s.Live != nil {
		for _, stinger := range s.Live.Stingers {
			if usedPatterns[stinger.Track] == nil {
				usedPatterns[stinger.Track] = map[string]bool{}
			}
			usedPatterns[stinger.Track][stinger.Pattern] = true
		}
	}
	for _, track := range s.Tracks {
		used := usedPatterns[track.Name]
		if len(used) > 16 {
			add("CICADA-LIMIT", "track "+track.Name+" uses more than 16 patterns", "error", track.Position)
		}
		slots := make(map[int]string)
		for _, pattern := range s.Patterns {
			if !used[pattern.Name] {
				continue
			}
			if slot, ok := explicitSlots[pattern.Name]; ok {
				if previous, taken := slots[slot.index]; taken && previous != pattern.Name {
					add("CICADA-DUPLICATE", "track "+track.Name+" slot is assigned to both "+previous+" and "+pattern.Name, "error", slot.position)
				}
				slots[slot.index] = pattern.Name
			}
		}
	}
	for _, entry := range s.Song {
		checkID(entry.Scene, entry.Position)
		if !scenes[entry.Scene] {
			add("CICADA-REFERENCE", "song references unknown scene "+entry.Scene, "error", entry.Position)
		}
		if entry.Bars < 1 || entry.Bars > 999 {
			add("CICADA-LIMIT", "song entry must be 1 to 999 bars", "error", entry.Position)
		}
	}
	if len(s.Song) == 0 && s.Arrange == nil {
		position := s.SongPosition
		if position.Line == 0 {
			position = Position{Line: 1, Column: 1}
		}
		add("CICADA-LIMIT", "song must contain at least one scene entry", "error", position)
	}
	declaredEffects := map[string]Effect{}
	kindCounts := map[string]int{}
	for _, effect := range s.Effects {
		checkID(effect.Name, effect.Position)
		if previous, exists := namespace[effect.Name]; exists {
			add("CICADA-DUPLICATE", "effect name "+effect.Name+" conflicts with "+previous, "error", effect.Position)
		}
		if _, exists := declaredEffects[effect.Name]; exists {
			add("CICADA-DUPLICATE", "duplicate effect "+effect.Name, "error", effect.Position)
		}
		namespace[effect.Name] = "effect"
		declaredEffects[effect.Name] = effect
		onMaster := false
		for _, param := range s.Master {
			if param.Name == "insert" {
				for _, name := range strings.Fields(param.Value) {
					onMaster = onMaster || name == effect.Name
				}
			}
		}
		inserted := effectInsertedOnTrackOrBus(s, effect.Name)
		if !onMaster && !(inserted && (effect.Kind == "delay" || effect.Kind == "tape" || effect.Kind == "reverb")) {
			kindCounts[effect.Kind]++
		}
		if effect.Kind != "drive" && effect.Kind != "delay" && effect.Kind != "reverb" && effect.Kind != "comp" && effect.Kind != "eq" && effect.Kind != "transient" && effect.Kind != "width" && effect.Kind != "limiter" && effect.Kind != "convolution" && effect.Kind != "deesser" && effect.Kind != "ampcab" && effect.Kind != "chorus" && effect.Kind != "tape" && effect.Kind != "multiband" && effect.Kind != "phaser" && effect.Kind != "gate" && effect.Kind != "bitcrush" && effect.Kind != "clipper" {
			add("CICADA-UNSUPPORTED", "effect kind "+effect.Kind+" is not implemented", "error", effect.Position)
		}
		seen := map[string]bool{}
		for _, param := range effect.Params {
			if seen[param.Name] {
				add("CICADA-DUPLICATE", "duplicate effect parameter "+param.Name, "error", param.Position)
			}
			seen[param.Name] = true
			if effect.Kind == "convolution" && param.Name == "preset" {
				switch param.Value {
				case "hall", "plate", "room", "chamber", "spring":
				default:
					add("CICADA-PARAM", "convolution preset must be one of hall, plate, room, chamber, spring", "error", param.ValuePosition)
				}
			}
			if (effect.Kind == "comp" || effect.Kind == "eq" || effect.Kind == "gate") && param.Name == "sidechain" {
				reference := param.Value
				if strings.HasPrefix(reference, "\"") {
					if decoded, err := strconv.Unquote(reference); err == nil {
						reference = decoded
					}
				}
				if reference != "music" && reference != "sfx" {
					if _, ok := trackByName[reference]; !ok {
						add("CICADA-REFERENCE", effect.Kind+" sidechain references unknown track "+reference, "error", param.ValuePosition)
					}
				}
			}
		}
		if effect.Kind == "convolution" && seen["asset"] && seen["preset"] {
			add("CICADA-PARAM", "convolution takes either asset or preset, not both", "error", effect.Position)
		}
	}
	// Each extra delay or tape return reports at its declaration and names the first.
	var firstEcho *Effect
	for i := range s.Effects {
		effect := &s.Effects[i]
		if effectOnMaster(s, effect.Name) || effectInsertedOnTrackOrBus(s, effect.Name) {
			continue
		}
		switch effect.Kind {
		case "delay", "tape":
			if firstEcho == nil {
				firstEcho = effect
				continue
			}
			message := "multiple delay instances are not implemented"
			if kindCounts["tape"] > 0 {
				message = "multiple delay or tape instances are not implemented: a tape echo is the delay return"
			}
			add("CICADA-UNSUPPORTED", fmt.Sprintf("%s; fx %s is the score's delay return already", message, firstEcho.Name), "error", effect.Position)
		}
	}
	// The first reverb is return slot B; each later one takes a slot from C to
	// H. Edition 1 addresses returns by kind (send_b), so it keeps one reverb.
	reverbs := 0
	for _, effect := range s.Effects {
		if effect.Kind != "reverb" || effectOnMaster(s, effect.Name) || effectInsertedOnTrackOrBus(s, effect.Name) {
			continue
		}
		reverbs++
		switch {
		case reverbs > 1 && s.Version != 2:
			add("CICADA-VERSION", "a second reverb return needs edition 2: edition 1 addresses returns by kind", "error", effect.Position)
		case reverbs == maxReverbReturns+1:
			add("CICADA-LIMIT", fmt.Sprintf("a score has at most %d reverb returns (slot B and slots C to H); %s is reverb number %d", maxReverbReturns, effect.Name, reverbs), "error", effect.Position)
		}
	}
	// A return may not take the name of a built-in send path segment unless it
	// is the return that path addresses (send.delay, send.reverb).
	firstReverb := firstReverbReturn(s)
	for _, effect := range s.Effects {
		if (effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb") || effectOnMaster(s, effect.Name) || effectInsertedOnTrackOrBus(s, effect.Name) {
			continue
		}
		if message := paramdefs.ReturnNameCollision(effect.Name, effect.Kind, effect.Name == firstReverb); message != "" {
			add("CICADA-DUPLICATE", message, "error", effect.Position)
		}
	}
	userBuses := map[string]bool{}
	for _, bus := range s.Buses {
		if bus.Name != "music" && bus.Name != "sfx" {
			userBuses[bus.Name] = true
		}
	}
	groupBusCount := 0
	for _, bus := range s.Buses {
		checkID(bus.Name, bus.Position)
		if previous, exists := namespace[bus.Name]; exists && previous != "built-in bus" {
			add("CICADA-DUPLICATE", "bus name "+bus.Name+" conflicts with "+previous, "error", bus.Position)
		}
		namespace[bus.Name] = "bus"
		if bus.Name != "music" && bus.Name != "sfx" {
			groupBusCount++
			if groupBusCount > 8 {
				add("CICADA-LIMIT", "a score has at most 8 group buses", "error", bus.Position)
			}
			validateGroupBus(s, bus, declaredEffects, namespace, userBuses, add)
			continue
		}
		seen := map[string]bool{}
		for _, param := range bus.Params {
			key := param.Name
			if param.Name == "send" {
				key += "." + param.Target
			}
			if seen[key] {
				add("CICADA-DUPLICATE", "duplicate music bus setting "+key, "error", param.Position)
			}
			seen[key] = true
			switch param.Name {
			case "insert":
				if param.Value == "none" {
					continue
				}
				chain := strings.Fields(param.Value)
				var names []string
				for _, part := range chain {
					if part != "->" {
						names = append(names, part)
					}
				}
				if bus.Name != "music" || len(names) != 1 || strings.Contains(param.Value, "->") {
					add("CICADA-UNSUPPORTED", bus.Name+" bus insert "+param.Value+" is not implemented", "error", param.ValuePosition)
					continue
				}
				effect, ok := declaredEffects[names[0]]
				if !ok {
					add("CICADA-REFERENCE", "music bus insert references undeclared effect "+names[0], "error", param.ValuePosition)
				} else if effect.Kind != "comp" {
					add("CICADA-UNSUPPORTED", "music bus insert of "+effect.Kind+" is not implemented", "error", param.ValuePosition)
				}
			case "level":
				if param.Value == "off" {
					continue
				}
				value, unit, err := notationBaseValue(param.Value)
				if bus.Name != "music" || err != nil || unit != "db" || value != -3 {
					add("CICADA-UNSUPPORTED", bus.Name+" bus level "+param.Value+" is not implemented", "error", param.ValuePosition)
				}
			case "mute", "solo":
				on, ok := mixerSwitch(param.Value)
				if !ok {
					add("CICADA-PARAM", param.Name+" must be on or off", "error", param.ValuePosition)
				} else if param.Name == "solo" && on {
					add("CICADA-SOLO", "solo is enabled for bus "+bus.Name, "warning", param.ValuePosition)
				}
			case "send", "out", "pan":
				add("CICADA-UNSUPPORTED", bus.Name+" bus "+param.Name+" is not implemented", "error", param.Position)
			default:
				if !stripSettingRefusal(param, add) {
					add("CICADA-PARAM", "unknown bus mixer setting "+param.Name, "error", param.Position)
				}
			}
		}
	}
	validateGroupBusCycles(s.Buses, userBuses, add)
	for _, param := range s.Master {
		switch param.Name {
		case "insert":
			if param.Value != "none" {
				seen := map[string]bool{}
				for _, name := range strings.Fields(param.Value) {
					if name == "->" {
						continue
					}
					if effect, ok := declaredEffects[name]; !ok {
						add("CICADA-REFERENCE", "master insert references undeclared effect "+name, "error", param.ValuePosition)
					} else if effect.Kind != "eq" && effect.Kind != "comp" && effect.Kind != "transient" && effect.Kind != "width" && effect.Kind != "limiter" && effect.Kind != "convolution" && effect.Kind != "drive" && effect.Kind != "deesser" && effect.Kind != "multiband" && effect.Kind != "clipper" {
						add("CICADA-UNSUPPORTED", "master inserts of "+effect.Kind+" are not implemented", "error", param.ValuePosition)
					}
					if seen[name] {
						add("CICADA-DUPLICATE", "master insert repeats effect "+name, "error", param.ValuePosition)
					}
					seen[name] = true
				}
				if len(seen) > 16 {
					add("CICADA-LIMIT", "master supports at most 16 inserts", "error", param.ValuePosition)
				}
			}
		case "level":
			if param.Value != "off" {
				value, unit, err := notationBaseValue(param.Value)
				if err != nil || unit != "db" || value < -60 || value > 6 {
					add("CICADA-PARAM", "master level must be -60 to +6 dB or off", "error", param.ValuePosition)
				}
			}
		case "mute", "solo":
			on, ok := mixerSwitch(param.Value)
			if !ok {
				add("CICADA-PARAM", param.Name+" must be on or off", "error", param.ValuePosition)
			} else if param.Name == "solo" && on {
				add("CICADA-SOLO", "solo is enabled for master", "warning", param.ValuePosition)
			}
		case "pan":
			add("CICADA-UNSUPPORTED", "master pan is not implemented", "error", param.Position)
		default:
			if !stripSettingRefusal(param, add) {
				add("CICADA-UNSUPPORTED", "master "+param.Name+" is not implemented", "error", param.Position)
			}
		}
	}
	seenExports := map[string]bool{}
	for _, export := range s.Exports {
		checkID(export.Name, export.Position)
		if seenExports[export.Name] {
			add("CICADA-DUPLICATE", "duplicate export "+export.Name, "error", export.Position)
		}
		seenExports[export.Name] = true
		seen := map[string]bool{}
		for _, param := range export.Params {
			if seen[param.Name] {
				add("CICADA-DUPLICATE", "duplicate export setting "+param.Name, "error", param.Position)
			}
			seen[param.Name] = true
			switch param.Name {
			case "rate", "bits", "tail", "loudness", "true_peak", "normalize":
			default:
				add("CICADA-PARAM", "unknown export setting "+param.Name, "error", param.Position)
			}
		}
	}
	for _, track := range s.Tracks {
		validateTrackMixer(s, track, declaredEffects, namespace, add)
	}
	validateSceneSettings(s, add)
	validateDualPanMoves(s, add)
	return ds
}

// validModalSustain accepts a modal track's damper pedal as on, off or a
// unitless value from 0 to 1.
func validModalSustain(source string) bool {
	if source == "on" || source == "off" {
		return true
	}
	value, unit, err := notationBaseValue(source)
	return err == nil && unit == "unit" && finiteMixerNumber(value) && value >= 0 && value <= 1
}

// TrackParamKnown reports whether a track that plays kind takes a setting
// called name, as validation decides: a mixer setting or one of the voice's.
// A preset kind is read as the voice it targets, and an import alias's name
// as the library's declaration.
func TrackParamKnown(s *Score, kind, name string) bool {
	instruments := make(map[string]Instrument, len(s.Instruments))
	for _, i := range s.Instruments {
		instruments[i.Name] = i
	}
	kits := make(map[string]Kit, len(s.Kits))
	for _, k := range s.Kits {
		kits[k.Name] = k
	}
	return validTrackParam(ResolveVoice(s, kind), name, instruments, kits)
}

// VoiceDeclared reports whether the score knows the voice a track kind
// names: a built-in voice, or an instrument, kit or sampler it declares or
// loads from a library.
func VoiceDeclared(s *Score, kind string) bool {
	kind = ResolveVoice(s, kind)
	if BuiltinVoice(s.Version, kind) {
		return true
	}
	for _, i := range s.Instruments {
		if i.Name == kind {
			return true
		}
	}
	for _, k := range s.Kits {
		if k.Name == kind {
			return true
		}
	}
	for _, sampler := range s.Samplers {
		if sampler.Name == kind {
			return true
		}
	}
	return false
}

// BuiltinVoice reports whether a track kind is a voice the language has
// built in, rather than a declared instrument, kit, sampler or preset.
func BuiltinVoice(version int, kind string) bool {
	_, isModal := modal.ParseTrackKind(kind)
	return kind == "acid" || isModal || kind == "drums" || kind == "piano" || kind == "bowed" || kind == "brass" || kind == "bass" || kind == "pluck" || kind == "choir" || kind == "wind" || kind == "orch" || kind == "handperc" || kind == "analog" || kind == "solo" || keyboard.ID(kind) != 0 || kind == "guitar" || kind == "wavetable" || kind == "granular" || version == 2 && kind == "audio"
}

func validTrackParam(kind, name string, instruments map[string]Instrument, kits map[string]Kit) bool {
	if mixerParams[name] && !(stripSettings[name] && instrumentDeclares(instruments[kind], name)) {
		return true
	}
	if kind == "guitar" || kind == "wavetable" || kind == "granular" {
		prefix := kind + "."
		for _, descriptor := range paramdefs.Registry {
			if descriptor.ID == prefix+name {
				return true
			}
		}
		return false
	}
	if _, ok := modal.ParseTrackKind(kind); ok {
		return name == "octave" || name == "sustain"
	}
	if kind == "acid" {
		return acidParams[name]
	}
	if keyboard.ID(kind) != 0 && instruments[kind].Name == "" {
		return validKeysParam(kind, name)
	}
	if kind == "piano" && instruments[kind].Name == "" {
		switch name {
		case "sustain", "octave", "voicing", "brightness", "felt", "body", "width", "voices":
			return true
		}
		return false
	}
	if (kind == "bowed" || kind == "brass") && instruments[kind].Name == "" {
		switch name {
		case "section", "desks", "dynamic", "spread", "cohesion", "octave":
			return true
		}
		return false
	}
	if (kind == "bass" || kind == "pluck") && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "model", "tone", "body", "pluck", "damping", "fret_noise", "width", "glide", "octave":
			return true
		}
		return false
	}
	if kind == "choir" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "section", "vowel", "desks", "breath", "vibrato", "warmth", "spread", "attack", "release", "octave":
			return true
		}
		return false
	}
	if kind == "wind" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "model", "breath", "vibrato", "brightness", "glide", "spread", "octave":
			return true
		}
		return false
	}
	if kind == "orch" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "model", "tone", "body", "decay", "width", "octave":
			return true
		}
		return false
	}
	if kind == "handperc" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "kit", "room", "tightness", "tone", "width":
			return true
		}
		return false
	}
	if kind == "analog" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "model", "tone", "res", "warmth", "chorus", "attack", "release", "width", "glide", "octave":
			return true
		}
		return false
	}
	if kind == "solo" && instruments[kind].Name == "" && kits[kind].Name == "" {
		switch name {
		case "model", "tone", "body", "vibrato", "expression", "width", "glide", "pitch_bend", "octave":
			return true
		}
		return false
	}
	if kind == "drums" {
		switch name {
		case "kit", "room", "punch", "width", "tightness", "tone":
			return true
		}
		parts := strings.SplitN(name, "_", 2)
		if len(parts) == 2 && drumParams[parts[0]] != nil && (parts[1] == "level" || parts[1] == "pan") {
			return true
		}
		return len(parts) == 2 && drumParams[parts[0]][parts[1]]
	}
	if kit, ok := kits[kind]; ok {
		parts := strings.SplitN(name, "_", 2)
		if len(parts) != 2 {
			return false
		}
		modeled, sampler := false, false
		target := ""
		for _, binding := range kit.Bindings {
			if binding.Lane != parts[0] {
				continue
			}
			target = binding.Target
			modeled = strings.HasPrefix(binding.Target, "model.")
			if _, suffix, dotted := cutLast(binding.Target, "."); dotted && !modeled && !strings.HasPrefix(binding.Target, "builtin.") {
				_, sampler = ParseSamplerPitch(suffix)
			}
			break
		}
		if sampler {
			// A pack lane has no tune, decay, position or humanize: the recording
			// and the pack's own envelope set them.
			return parts[1] == "level" || parts[1] == "pan"
		}
		if modeled {
			switch parts[1] {
			case "tune", "decay", "position", "humanize", "level", "pan":
				return true
			}
			return false
		}
		if target != "" && !strings.HasPrefix(target, "builtin.") {
			if inst, ok := instruments[target]; ok {
				if parts[1] == "level" || parts[1] == "pan" {
					return true
				}
				for _, param := range inst.Params {
					if param.Name == parts[1] {
						return true
					}
				}
			}
		}
		return false
	}
	if inst, ok := instruments[kind]; ok {
		if name == "octave" || name == "glide" || IsVibratoSetting(name) {
			return true
		}
		for _, param := range inst.Params {
			if param.Name == name {
				return true
			}
		}
	}
	return false
}

func validateTrackMixer(score *Score, track Track, effects map[string]Effect, namespace map[string]string, add func(string, string, string, Position)) {
	seen := map[string]bool{}
	insertSeen := false
	legacyPre := false
	for _, param := range track.Params {
		if stripSettings[param.Name] && TrackDeclaresParam(score, track, param.Name) {
			continue // the instrument's own parameter, checked as one
		}
		key := param.Name
		if param.Name == "send" {
			key += "." + param.Target
		}
		if seen[key] {
			add("CICADA-DUPLICATE", "duplicate mixer setting "+key, "error", param.Position)
		}
		seen[key] = true
		switch param.Name {
		case "mute", "solo":
			on, ok := mixerSwitch(param.Value)
			if !ok {
				add("CICADA-PARAM", param.Name+" must be on or off", "error", param.ValuePosition)
			} else if param.Name == "solo" && on {
				add("CICADA-SOLO", "solo is enabled for track "+track.Name, "warning", param.ValuePosition)
			}
		case "insert":
			insertSeen = true
			if param.Value == "none" {
				continue
			}
			chain := strings.Fields(param.Value)
			var names []string
			for i := 0; i < len(chain); i++ {
				if chain[i] != "->" {
					names = append(names, chain[i])
				}
			}
			if len(names) < 1 || len(names) > 8 {
				add("CICADA-LIMIT", "track insert chain requires one to eight stages", "error", param.ValuePosition)
				continue
			}
			seenInserts := map[string]bool{}
			for _, name := range names {
				if seenInserts[name] {
					add("CICADA-DUPLICATE", "track repeats effect "+name, "error", param.ValuePosition)
				}
				seenInserts[name] = true
				effect, ok := effects[name]
				if !ok {
					add("CICADA-REFERENCE", "track references undeclared insert "+name, "error", param.ValuePosition)
				} else if effect.Kind != "drive" && effect.Kind != "eq" && effect.Kind != "comp" && effect.Kind != "deesser" && effect.Kind != "ampcab" && effect.Kind != "chorus" && effect.Kind != "transient" && effect.Kind != "width" && effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb" && effect.Kind != "multiband" && effect.Kind != "phaser" && effect.Kind != "gate" && effect.Kind != "bitcrush" && effect.Kind != "clipper" && effect.Kind != "convolution" {
					add("CICADA-UNSUPPORTED", effect.Kind+" as a track insert is not implemented", "error", param.ValuePosition)
				} else if (effect.Kind == "delay" || effect.Kind == "tape" || effect.Kind == "reverb") && score.Version != 2 {
					add("CICADA-VERSION", "inline "+effect.Kind+" insert needs edition 2", "error", param.ValuePosition)
				}
			}
		case "send":
			effect, ok := effects[param.Target]
			if !ok {
				if isUserBusName(score, param.Target) {
					validateSendLevel(param.Value, param.ValuePosition, add)
					if outputTarget(track.Params) == param.Target {
						add("CICADA-ROUTE", "track "+track.Name+" sends to bus "+param.Target+", which is also its out; it would feed the bus twice", "error", param.Position)
					}
					continue
				}
				if param.Target == "music" || param.Target == "sfx" || namespace[param.Target] == "bus" {
					add("CICADA-UNSUPPORTED", "send to bus "+param.Target+" is not implemented", "error", param.Position)
				} else {
					add("CICADA-REFERENCE", "send references unknown effect or bus "+param.Target, "error", param.Position)
				}
				continue
			}
			if effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb" {
				add("CICADA-UNSUPPORTED", "send to "+effect.Kind+" effect "+param.Target+" is not implemented", "error", param.Position)
			} else if effectInsertedOnTrackOrBus(score, param.Target) {
				add("CICADA-UNSUPPORTED", "send to inserted "+effect.Kind+" effect "+param.Target+" is not implemented", "error", param.Position)
			}
			validateSendLevel(param.Value, param.ValuePosition, add)
		case "out":
			if param.Value != "music" && param.Value != "sfx" && namespace[param.Value] != "bus" {
				add("CICADA-UNSUPPORTED", "output bus "+param.Value+" is not implemented", "error", param.ValuePosition)
			}
		case "bus":
			if param.Value != "music" && param.Value != "sfx" && namespace[param.Value] != "bus" {
				add("CICADA-UNSUPPORTED", "output bus "+param.Value+" is not implemented", "error", param.ValuePosition)
			}
		case "send_a", "send_b":
			value, err := strconv.ParseFloat(param.Value, 64)
			if err != nil || !finiteMixerNumber(value) || value < 0 || value > 1 {
				add("CICADA-PARAM", param.Name+" must be a unitless value from 0 to 1", "error", param.ValuePosition)
			}
			kind := "delay"
			if param.Name == "send_b" {
				kind = "reverb"
			}
			found := false
			for _, effect := range effects {
				if effectOnMaster(score, effect.Name) || effectInsertedOnTrackOrBus(score, effect.Name) {
					continue
				}
				found = found || effect.Kind == kind || kind == "delay" && effect.Kind == "tape"
			}
			if value > 0 && !found {
				add("CICADA-REFERENCE", param.Name+" requires a declared "+kind+" effect", "error", param.ValuePosition)
			}
		case "send_pre":
			if _, ok := mixerSwitch(param.Value); !ok {
				add("CICADA-PARAM", "send_pre must be true or false", "error", param.ValuePosition)
			}
			legacyPre = param.Value == "true" || param.Value == "on"
		case "trim":
			value, unit, err := notationBaseValue(param.Value)
			if err != nil || !finiteMixerNumber(value) || unit != "db" || value < -24 || value > 24 {
				add("CICADA-PARAM", "trim must be -24 to +24 dB", "error", param.ValuePosition)
			}
		case "polarity":
			if param.Value != "normal" && param.Value != "invert" {
				add("CICADA-PARAM", "polarity must be normal or invert", "error", param.ValuePosition)
			}
		case "stereo":
			if param.Value != "balance" && param.Value != "mono" && param.Value != "dual" {
				add("CICADA-PARAM", "stereo must be balance, mono or dual", "error", param.ValuePosition)
			}
		case "pan_left", "pan_right":
			value, unit, err := notationBaseValue(param.Value)
			if err != nil || !finiteMixerNumber(value) || unit != "unit" || value < -1 || value > 1 {
				add("CICADA-PARAM", param.Name+" must be -1 to 1", "error", param.ValuePosition)
			}
		}
	}
	validateStripPans(score, track, add)
	_ = insertSeen
	if legacyPre {
		hasSend := false
		for _, param := range track.Params {
			if param.Name == "send_a" || param.Name == "send_b" {
				value, _ := strconv.ParseFloat(param.Value, 64)
				hasSend = hasSend || value > 0
			}
		}
		if !hasSend {
			add("CICADA-PARAM", "send_pre requires a nonzero send", "error", track.Position)
		}
	}
}

func validateGroupBus(score *Score, bus Bus, effects map[string]Effect, namespace map[string]string, userBuses map[string]bool, add func(string, string, string, Position)) {
	seen := map[string]bool{}
	legacyPre := false
	for _, param := range bus.Params {
		key := param.Name
		if param.Name == "send" {
			key += "." + param.Target
		}
		if seen[key] {
			add("CICADA-DUPLICATE", "duplicate "+bus.Name+" bus setting "+key, "error", param.Position)
		}
		seen[key] = true
		switch param.Name {
		case "insert":
			if param.Value == "none" {
				continue
			}
			chain := strings.Fields(param.Value)
			var names []string
			for _, part := range chain {
				if part != "->" {
					names = append(names, part)
				}
			}
			if len(names) < 1 || len(names) > 8 {
				add("CICADA-LIMIT", bus.Name+" bus insert chain requires one to eight stages", "error", param.ValuePosition)
				continue
			}
			seenInserts := map[string]bool{}
			for _, name := range names {
				if seenInserts[name] {
					add("CICADA-DUPLICATE", bus.Name+" bus repeats effect "+name, "error", param.ValuePosition)
				}
				seenInserts[name] = true
				effect, ok := effects[name]
				if !ok {
					add("CICADA-REFERENCE", bus.Name+" bus insert references undeclared effect "+name, "error", param.ValuePosition)
				} else if effect.Kind != "drive" && effect.Kind != "eq" && effect.Kind != "comp" && effect.Kind != "deesser" && effect.Kind != "ampcab" && effect.Kind != "chorus" && effect.Kind != "transient" && effect.Kind != "width" && effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb" && effect.Kind != "multiband" && effect.Kind != "phaser" && effect.Kind != "gate" && effect.Kind != "bitcrush" && effect.Kind != "clipper" && effect.Kind != "convolution" {
					add("CICADA-UNSUPPORTED", effect.Kind+" as a bus insert is not implemented", "error", param.ValuePosition)
				} else if (effect.Kind == "delay" || effect.Kind == "tape" || effect.Kind == "reverb") && score.Version != 2 {
					add("CICADA-VERSION", "inline "+effect.Kind+" insert needs edition 2", "error", param.ValuePosition)
				}
			}
		case "level":
			if param.Value == "off" {
				continue
			}
			value, unit, err := notationBaseValue(param.Value)
			if err != nil || !finiteMixerNumber(value) || unit != "db" || value < -60 || value > 6 {
				add("CICADA-PARAM", bus.Name+" bus level must be -60 to +6 dB or off", "error", param.ValuePosition)
			}
		case "pan":
			value, unit, err := notationBaseValue(param.Value)
			if err != nil || !finiteMixerNumber(value) || unit != "unit" || value < -1 || value > 1 {
				add("CICADA-PARAM", bus.Name+" bus pan must be -1 to 1", "error", param.ValuePosition)
			}
		case "out":
			if param.Value != "music" && param.Value != "master" && !userBuses[param.Value] {
				add("CICADA-UNSUPPORTED", bus.Name+" bus out "+param.Value+" is not implemented", "error", param.ValuePosition)
			}
		case "send":
			effect, ok := effects[param.Target]
			if !ok {
				if userBuses[param.Target] {
					validateSendLevel(param.Value, param.ValuePosition, add)
					if param.Target == bus.Name {
						add("CICADA-ROUTE", "bus "+bus.Name+" cannot send to itself", "error", param.Position)
					} else if outputTarget(bus.Params) == param.Target {
						add("CICADA-ROUTE", "bus "+bus.Name+" sends to bus "+param.Target+", which is also its out; it would feed the bus twice", "error", param.Position)
					}
					continue
				}
				if param.Target == "music" || param.Target == "sfx" || namespace[param.Target] == "bus" {
					add("CICADA-UNSUPPORTED", "send to bus "+param.Target+" is not implemented", "error", param.Position)
				} else {
					add("CICADA-REFERENCE", "send references unknown effect or bus "+param.Target, "error", param.Position)
				}
				continue
			}
			if effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb" {
				add("CICADA-UNSUPPORTED", "send to "+effect.Kind+" effect "+param.Target+" is not implemented", "error", param.Position)
			} else if effectInsertedOnTrackOrBus(score, param.Target) {
				add("CICADA-UNSUPPORTED", "send to inserted "+effect.Kind+" effect "+param.Target+" is not implemented", "error", param.Position)
			}
			validateSendLevel(param.Value, param.ValuePosition, add)
		case "send_a", "send_b":
			value, err := strconv.ParseFloat(param.Value, 64)
			if err != nil || !finiteMixerNumber(value) || value < 0 || value > 1 {
				add("CICADA-PARAM", param.Name+" must be a unitless value from 0 to 1", "error", param.ValuePosition)
			}
			kind := "delay"
			if param.Name == "send_b" {
				kind = "reverb"
			}
			found := false
			for _, effect := range effects {
				if effectOnMaster(score, effect.Name) || effectInsertedOnTrackOrBus(score, effect.Name) {
					continue
				}
				found = found || effect.Kind == kind || kind == "delay" && effect.Kind == "tape"
			}
			if value > 0 && !found {
				add("CICADA-REFERENCE", param.Name+" requires a declared "+kind+" effect", "error", param.ValuePosition)
			}
		case "send_pre":
			if _, ok := mixerSwitch(param.Value); !ok {
				add("CICADA-PARAM", "send_pre must be true or false", "error", param.ValuePosition)
			}
			legacyPre = param.Value == "true" || param.Value == "on"
		case "mute":
			on, ok := mixerSwitch(param.Value)
			if !ok {
				add("CICADA-PARAM", "mute must be on or off", "error", param.ValuePosition)
			} else if on {
				for _, other := range bus.Params {
					if other.Name == "level" && other.Value == "off" {
						add("CICADA-PARAM", bus.Name+" bus sets level = off and mute = on; level = off a level automation can lift, mute nothing can, so keep one of them", "error", param.Position)
					}
				}
			}
		case "solo":
			add("CICADA-UNSUPPORTED", bus.Name+" bus "+param.Name+" is not implemented", "error", param.Position)
		default:
			if !stripSettingRefusal(param, add) {
				add("CICADA-PARAM", "unknown bus mixer setting "+param.Name, "error", param.Position)
			}
		}
	}
	if legacyPre {
		hasSend := false
		for _, param := range bus.Params {
			if param.Name == "send_a" || param.Name == "send_b" {
				value, _ := strconv.ParseFloat(param.Value, 64)
				hasSend = hasSend || value > 0
			}
		}
		if !hasSend {
			add("CICADA-PARAM", "send_pre requires a nonzero send", "error", bus.Position)
		}
	}
}

// isUserBusName reports whether name is a user-declared group bus.
func isUserBusName(score *Score, name string) bool {
	if name == "music" || name == "sfx" {
		return false
	}
	for _, bus := range score.Buses {
		if bus.Name == name {
			return true
		}
	}
	return false
}

// outputTarget returns the value of a track's out (or bus) setting, or "".
func outputTarget(params []Param) string {
	target := ""
	for _, param := range params {
		if param.Name == "out" || param.Name == "bus" {
			target = param.Value
		}
	}
	return target
}

// validateGroupBusCycles reports a cycle among the user buses. A bus feeds
// another through its out and through each send to it, so both are edges.
func validateGroupBusCycles(buses []Bus, userBuses map[string]bool, add func(string, string, string, Position)) {
	type edge struct {
		to   string
		kind string
		pos  Position
	}
	edges := make(map[string][]edge, len(userBuses))
	for _, bus := range buses {
		if !userBuses[bus.Name] {
			continue
		}
		var out []edge
		var sends []edge
		for _, param := range bus.Params {
			switch {
			case param.Name == "out" && userBuses[param.Value]:
				out = []edge{{param.Value, "output", param.ValuePosition}}
			case param.Name == "send" && userBuses[param.Target] && param.Target != bus.Name:
				sends = append(sends, edge{param.Target, "send", param.Position})
			}
		}
		edges[bus.Name] = append(out, sends...)
	}
	state := make(map[string]uint8, len(userBuses))
	var visit func(string)
	visit = func(id string) {
		state[id] = 1
		for _, e := range edges[id] {
			if state[e.to] == 1 {
				add("CICADA-ROUTE", "bus "+id+" "+e.kind+" routing forms a cycle involving "+e.to, "error", e.pos)
			} else if state[e.to] == 0 {
				visit(e.to)
			}
		}
		state[id] = 2
	}
	for _, bus := range buses {
		if userBuses[bus.Name] && state[bus.Name] == 0 {
			visit(bus.Name)
		}
	}
}

func validateSendLevel(source string, position Position, add func(string, string, string, Position)) {
	value, unit, err := notationBaseValue(source)
	if err != nil || !finiteMixerNumber(value) {
		add("CICADA-PARAM", "send level must be a finite unitless value or dB", "error", position)
		return
	}
	if unit == "unit" {
		if value < 0 || value > 1 {
			add("CICADA-PARAM", "unitless send level must be 0 to 1", "error", position)
		}
		return
	}
	if unit == "db" && value >= -60 && value <= 0 {
		return
	}
	add("CICADA-PARAM", "send level must be 0 to 1 linear or -60 to 0 dB", "error", position)
}

func mixerSwitch(source string) (bool, bool) {
	switch source {
	case "on", "true":
		return true, true
	case "off", "false":
		return false, true
	default:
		return false, false
	}
}

func finiteMixerNumber(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func validKeyRoot(s string) bool {
	if len(s) < 1 || len(s) > 2 || s[0] < 'a' || s[0] > 'g' {
		return false
	}
	return len(s) == 1 || s[1] == '#' || s[1] == 'b'
}

func scoreHasSampler(s *Score, name string) bool {
	for _, sampler := range s.Samplers {
		if sampler.Name == name {
			return true
		}
	}
	return false
}
func scoreHasClip(s *Score, name string) bool {
	for _, clip := range s.Clips {
		if clip.Name == name {
			return true
		}
	}
	return false
}

// ValidateLive checks the declared host controls, retaining source positions.
func ValidateLive(live *Live, tracks []Track) []Diagnostic {
	if live == nil {
		return nil
	}
	var ds []Diagnostic
	add := func(code, message string, p Position) {
		if p.Line == 0 {
			p = live.Position
		}
		if p.Line == 0 {
			p = Position{Line: 1, Column: 1}
		}
		ds = append(ds, Diagnostic{Code: code, Severity: "error", Message: message, Position: p})
	}
	unit := func(value float64) bool {
		return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1
	}
	switch live.Land {
	case "", "now", "beat", "bar", "2bars", "4bars", "phrase":
	default:
		add("CICADA-LIVE-LAND", "land must be now, beat, bar, 2bars, 4bars, or phrase", live.LandPosition)
	}
	if live.PhraseBars != 0 || live.PhrasePosition.Line != 0 {
		if live.PhraseBars < 1 || live.PhraseBars > 64 {
			add("CICADA-LIVE-PHRASE", "phrase must be 1 to 64 bars", live.PhrasePosition)
		}
	}
	if live.CountInBars != nil && (*live.CountInBars < 0 || *live.CountInBars > 8) {
		add("CICADA-LIVE-COUNT-IN", "count_in must be 0 to 8 whole bars", live.CountInPosition)
	}
	if live.Record != "" {
		if _, err := GridTicks(live.Record); err != nil {
			add("CICADA-LIVE-RECORD", "record must be a musical division resolving exactly to 30..3840 ticks", live.RecordPosition)
		}
	}
	// A macro's first line defines its host ID and smoothing. Subsequent
	// arrows add destinations without allocating another control.
	macros := map[string]float64{}
	mappings := 0
	for _, macro := range live.Macros {
		if smooth, exists := macros[macro.Name]; exists {
			if macro.Target == "" {
				add("CICADA-LIVE-MACRO", "duplicate macro "+macro.Name, macro.Position)
			} else if (macro.SmoothSet || macro.SmoothMS != 0) && macro.SmoothMS != smooth {
				add("CICADA-LIVE-MACRO", "set smoothing on the first declaration of "+macro.Name, macro.Position)
			}
		} else {
			macros[macro.Name] = macro.SmoothMS
			if len(macros) == 17 {
				add("CICADA-LIVE-LIMIT", "live block allows at most 16 macros", macro.Position)
			}
		}
		if macro.Target != "" {
			mappings++
			if mappings == 17 {
				add("CICADA-LIVE-LIMIT", "live block allows at most 16 macro mappings", macro.Position)
			}
		}
		if len(macro.Name) == 0 || len(macro.Name) > 64 {
			add("CICADA-LIVE-MACRO", "macro name must contain 1 to 64 bytes", macro.Position)
		}
		if !unit(macro.Value) {
			add("CICADA-LIVE-MACRO", "macro value must be a unitless number from 0 to 1", macro.ValuePosition)
		}
		if math.IsNaN(macro.SmoothMS) || math.IsInf(macro.SmoothMS, 0) || macro.SmoothMS < 0 {
			add("CICADA-LIVE-MACRO", "smooth must be a nonnegative duration in ms or s", macro.SmoothPosition)
		}
	}
	trackNames := map[string]bool{}
	for _, track := range tracks {
		trackNames[track.Name] = true
	}
	layerMacros := map[string]bool{}
	for _, layers := range live.Layers {
		if _, exists := macros[layers.Macro]; !exists {
			add("CICADA-LIVE-MACRO", "unknown macro "+layers.Macro, layers.MacroPosition)
		}
		if layerMacros[layers.Macro] {
			add("CICADA-LIVE-MACRO", "duplicate layers for macro "+layers.Macro, layers.MacroPosition)
		}
		layerMacros[layers.Macro] = true
		if layers.AttackBars != 1 {
			add("CICADA-LIVE-ATTACK", "only attack 1bar is supported", layers.AttackPosition)
		}
		if layers.ReleaseBars < 1 || layers.ReleaseBars > 16 {
			add("CICADA-LIVE-RELEASE", "release must be 1 to 16 bars", layers.ReleasePosition)
		}
		thresholds := map[float64]bool{}
		seenTracks := map[string]bool{}
		for _, rule := range layers.Rules {
			if !trackNames[rule.Track] {
				add("CICADA-LIVE-TRACK", "unknown track "+rule.Track, rule.Position)
			}
			if seenTracks[rule.Track] {
				add("CICADA-LIVE-TRACK", "duplicate layer rule for track "+rule.Track, rule.Position)
			}
			seenTracks[rule.Track] = true
			if !unit(rule.Value) {
				add("CICADA-LIVE-MACRO", "layer threshold must be a unitless number from 0 to 1", rule.ValuePosition)
				continue
			}
			if !thresholds[rule.Value] && len(thresholds) == 3 {
				add("CICADA-LIVE-LIMIT", "layers allow at most 3 distinct thresholds", rule.ValuePosition)
			}
			thresholds[rule.Value] = true
		}
	}
	return ds
}

// maxReverbReturns is the number of reverb returns a score may route: slot B
// and the six slots C to H.
const maxReverbReturns = 7

// effectOnMaster reports whether the master chain inserts the named effect.
func effectOnMaster(s *Score, name string) bool {
	for _, param := range s.Master {
		if param.Name == "insert" {
			for _, field := range strings.Fields(param.Value) {
				if field == name {
					return true
				}
			}
		}
	}
	return false
}

// IsValidPatternArpMode reports whether v is a valid pattern arp mode.
func IsValidPatternArpMode(v string) bool { return isValidArpMode(v) }

// IsValidPatternChordMode reports whether v is a valid pattern chord mode.
func IsValidPatternChordMode(v string) bool { return isValidChordMode(v) }

// IsValidPatternScaleLock reports whether v is a valid pattern scale_lock value.
func IsValidPatternScaleLock(v string) bool { return isValidScaleLock(v) }

// IsValidPatternStrum reports whether v is a valid pattern strum offset (-120ms..120ms or -240ticks..240ticks).
func IsValidPatternStrum(v string) bool { return isValidStrum(v) }

func isValidArpMode(v string) bool {
	switch v {
	case "off", "up", "down", "updown", "random", "chord":
		return true
	}
	return false
}

func isValidChordMode(v string) bool {
	switch v {
	case "off", "triad", "maj7", "min7", "dom7", "sus2", "sus4", "fifth", "octaves", "dim", "aug":
		return true
	}
	return false
}

func isValidScaleLock(v string) bool {
	switch v {
	case "off", "on", "minor", "major", "dorian", "phrygian", "lydian", "locrian", "melodic", "mixolydian", "pent", "majpent", "blues", "harmonic_minor":
		return true
	}
	return false
}

func isValidStrum(v string) bool {
	if v == "0" {
		return true
	}
	if strings.HasSuffix(v, "ticks") {
		n, err := strconv.ParseInt(strings.TrimSuffix(v, "ticks"), 10, 64)
		return err == nil && n >= -240 && n <= 240
	}
	if strings.HasSuffix(v, "ms") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(v, "ms"), 64)
		return err == nil && n >= -120 && n <= 120
	}
	return false
}

// validateStripPans checks the settings that depend on stereo = dual: pan_left
// and pan_right need it, and the balance pan must then be absent or 0.
func validateStripPans(score *Score, track Track, add func(string, string, string, Position)) {
	dual := false
	for _, param := range track.Params {
		if param.Name == "stereo" && param.Value == "dual" && !TrackDeclaresParam(score, track, "stereo") {
			dual = true
		}
	}
	for _, param := range track.Params {
		if stripSettings[param.Name] && TrackDeclaresParam(score, track, param.Name) {
			continue
		}
		switch param.Name {
		case "pan_left", "pan_right":
			if !dual {
				add("CICADA-PARAM", param.Name+" needs stereo = dual", "error", param.Position)
			}
		case "pan":
			if value, unit, err := notationBaseValue(param.Value); dual && err == nil && unit == "unit" && value != 0 {
				add("CICADA-PARAM", "pan must be 0 or absent with stereo = dual; place the channels with pan_left and pan_right", "error", param.Position)
			}
		}
	}
}

// validateDualPanMoves refuses a scene setting, an automation lane or a
// modulation route that moves the balance pan of a track in stereo = dual.
// The track block says pan must be 0 or absent; the same holds while the
// song plays, because the engine would apply the balance pan after the dual
// matrix.
func validateDualPanMoves(s *Score, add func(string, string, string, Position)) {
	dual := map[string]bool{}
	for _, track := range s.Tracks {
		for _, param := range track.Params {
			if param.Name == "stereo" && param.Value == "dual" && !TrackDeclaresParam(s, track, "stereo") {
				dual[track.Name] = true
			}
		}
	}
	if len(dual) == 0 {
		return
	}
	refuse := func(path, what string, position Position) {
		if name, field, ok := strings.Cut(path, "."); ok && field == "pan" && dual[name] {
			add("CICADA-PARAM", what+" moves pan of track "+name+", which is in stereo = dual; pan must stay 0 there, so place the channels with pan_left and pan_right", "error", position)
		}
	}
	for _, scene := range s.Scenes {
		for _, setting := range scene.Settings {
			refuse(setting.Path, "scene "+scene.Name+" setting", setting.Position)
		}
	}
	for _, lane := range s.Automation {
		refuse(lane.Path, "an automate lane", lane.Position)
	}
	for _, route := range s.Routes {
		refuse(route.Target, "a route", route.TargetPosition)
	}
}
