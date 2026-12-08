package project

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// PatternEffects holds the MIDI effect attributes of a pattern as the author
// wrote them. The project JSON carries these settings and not the notes the
// effects make: DecodeJSON rebuilds the compiled performance from them, so the
// compile stays the single source of the notes.
type PatternEffects struct {
	ScaleLock  string `cicada:"Scale lock: off, on (the key's scale) or a scale name" json:"scale_lock,omitempty" introduced:"cicada.project/2"`
	Chord      string `cicada:"Chord maker: off or a chord name" json:"chord,omitempty" introduced:"cicada.project/2"`
	Arp        string `cicada:"Arpeggiator mode: off, up, down, updown, random or chord" json:"arp,omitempty" introduced:"cicada.project/2"`
	ArpRate    string `cicada:"Arpeggio note length as a step size such as 1/16" json:"arp_rate,omitempty" introduced:"cicada.project/2"`
	ArpOctaves int    `cicada:"Octaves the arpeggio climbs; zero means one" range:"1..4" json:"arp_octaves,omitempty" introduced:"cicada.project/2"`
	ArpGate    int    `cicada:"Share of each arpeggio slot a note sounds; zero means 80" unit:"percent" range:"10..100" json:"arp_gate,omitempty" introduced:"cicada.project/2"`
	Strum      string `cicada:"Chord spread in time, as -120ms..120ms or -240ticks..240ticks" json:"strum,omitempty" introduced:"cicada.project/2"`
}

// patternEffectsFromAttrs collects the MIDI effect attributes a pattern
// carries, with the value the author wrote. It returns nil when it finds none.
// ParseMIDIFX has accepted the values before this runs.
func patternEffectsFromAttrs(attrs []notation.Param) *PatternEffects {
	var fx PatternEffects
	found := false
	for _, a := range attrs {
		switch a.Name {
		case "scale_lock":
			fx.ScaleLock = a.Value
		case "chord":
			fx.Chord = a.Value
		case "arp":
			fx.Arp = a.Value
		case "arp_rate":
			fx.ArpRate = a.Value
		case "arp_octaves":
			n, _ := strconv.Atoi(a.Value)
			fx.ArpOctaves = n
		case "arp_gate":
			n, _ := strconv.Atoi(strings.TrimSuffix(a.Value, "%"))
			fx.ArpGate = n
		case "strum":
			fx.Strum = a.Value
		default:
			continue
		}
		found = true
	}
	if !found {
		return nil
	}
	return &fx
}

// attrs lists the settings as pattern attributes in the order the effects run.
func (fx *PatternEffects) attrs() []notation.Param {
	if fx == nil {
		return nil
	}
	var out []notation.Param
	add := func(name, value string) {
		if value != "" {
			out = append(out, notation.Param{Name: name, Value: value})
		}
	}
	add("scale_lock", fx.ScaleLock)
	add("chord", fx.Chord)
	add("arp", fx.Arp)
	add("arp_rate", fx.ArpRate)
	if fx.ArpOctaves != 0 {
		add("arp_octaves", strconv.Itoa(fx.ArpOctaves))
	}
	if fx.ArpGate != 0 {
		add("arp_gate", strconv.Itoa(fx.ArpGate)+"%")
	}
	add("strum", fx.Strum)
	return out
}

// sourceAttrs writes the settings as "name = value" pairs.
func (fx *PatternEffects) sourceAttrs() []string {
	var out []string
	for _, a := range fx.attrs() {
		out = append(out, a.Name+" = "+a.Value)
	}
	return out
}

// midiFXBodySource is the attribute lines of a step pattern body.
func midiFXBodySource(pattern Pattern) string {
	var out strings.Builder
	for _, line := range pattern.MIDIFX.sourceAttrs() {
		out.WriteString("  " + line + "\n")
	}
	return out.String()
}

// midiFXHeaderSource is the attributes of a performance pattern header.
func midiFXHeaderSource(pattern Pattern) string {
	var out strings.Builder
	for _, line := range pattern.MIDIFX.sourceAttrs() {
		out.WriteString(" " + strings.ReplaceAll(line, " = ", "="))
	}
	return out.String()
}

// validatePatternEffects checks the stored settings the way the compiler does.
func validatePatternEffects(pattern Pattern, tempoMilli int64) error {
	if pattern.MIDIFX == nil {
		return nil
	}
	if pattern.Kind == "drums" {
		return fmt.Errorf("CICADA-UNSUPPORTED: pattern %s is a drum pattern, and drum patterns do not support MIDI FX", pattern.ID)
	}
	if _, err := ParseMIDIFX(pattern.MIDIFX.attrs(), tempoMilli); err != nil {
		return fmt.Errorf("CICADA-PARAM: pattern %s midi_fx: %w", pattern.ID, err)
	}
	return nil
}

// markMIDIFX sets the flags the feel checks read, from the stored settings.
// DecodeJSON runs it before validation; buildMIDIFX then makes the notes.
func (p *Project) markMIDIFX() {
	for i := range p.Patterns {
		pattern := &p.Patterns[i]
		pattern.hasMIDIFX, pattern.scaleLockOnly, pattern.midiFXPerf = false, false, nil
		if pattern.MIDIFX == nil || pattern.Kind == "drums" {
			continue
		}
		cfg, err := ParseMIDIFX(pattern.MIDIFX.attrs(), int64(p.TempoMilli))
		if err != nil || !cfg.Active() {
			continue
		}
		pattern.hasMIDIFX = true
		pattern.scaleLockOnly = midiFXScaleLockOnly(cfg)
	}
}

func midiFXScaleLockOnly(cfg MIDIFXConfig) bool {
	return cfg.ScaleLock != "" && cfg.ScaleLock != "off" && (cfg.Arp == "" || cfg.Arp == "off") && (cfg.Chord == "" || cfg.Chord == "off") && cfg.StrumTicks == 0
}

// buildMIDIFX makes the performance each pattern with active MIDI FX plays,
// from the stored settings and the stored steps. It runs the compile's own
// ApplyMIDIFX, so a decoded project plays the notes the score gave.
func (p *Project) buildMIDIFX() error {
	score := &notation.Score{TempoMilli: int64(p.TempoMilli), Scale: p.Key.Scale}
	if p.Key.Root >= 0 && p.Key.Root < 12 {
		score.KeyRoot = pitchNames[p.Key.Root]
	}
	for i := range p.Patterns {
		pattern := &p.Patterns[i]
		if !pattern.hasMIDIFX {
			continue
		}
		base, err := kernelBasePattern(*pattern)
		if err != nil {
			return fmt.Errorf("pattern %s: %w", pattern.ID, err)
		}
		source := notation.Pattern{Name: pattern.ID, Kind: pattern.Kind, Attrs: pattern.MIDIFX.attrs()}
		if err := ApplyMIDIFX(score, source, &base); err != nil {
			return err
		}
		pattern.midiFXPerf = projectPerformance(base.Performance)
	}
	return nil
}

// kernelBasePattern is the pattern before MIDI FX: the stored steps, chords,
// expression and performance, as the engine would play them without the effects.
func kernelBasePattern(pattern Pattern) (seq.Pattern, error) {
	pattern.hasMIDIFX, pattern.midiFXPerf = false, nil
	base, err := kernelPattern(pattern)
	if err != nil {
		return seq.Pattern{}, err
	}
	if base.Performance != nil {
		return base, nil
	}
	for step, source := range pattern.Data {
		if source != nil && len(source.Notes) > 0 {
			base.Chords[step].Count = uint8(len(source.Notes))
			for i, note := range source.Notes {
				base.Chords[step].Notes[i] = uint8(note)
			}
		}
		base.Steps[step], err = packProjectStep(source, false, 0)
		if err != nil {
			return seq.Pattern{}, err
		}
	}
	return base, nil
}
