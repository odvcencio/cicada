package edit

import (
	"bytes"
	"fmt"
	"strconv"

	"m31labs.dev/cicada/notation"
)

// SetPatternMIDIFX updates a non-drum pattern's MIDI FX Rack attributes (arp,
// arp_rate, arp_octaves, arp_gate, chord, scale_lock, strum). Setting a mode
// to "off" or strum to "0" removes that attribute; drum patterns refuse MIDI FX.
//
// Example: {"kind":"setpatternmidifx","entity":"pattern:chords","arp":"updown","arp_rate":"1/16","arp_octaves":2,"arp_gate":80,"chord":"maj7","scale_lock":"dorian","strum":"20ms"}
type SetPatternMIDIFX struct {
	Entity     EntityID `json:"entity" cicada:"required"`                          // the pattern, as pattern:<name>
	Arp        string   `json:"arp,omitempty" values:"midi-fx-arp"`               // arpeggiator mode: off, up, down, updown, random, or chord
	ArpRate    string   `json:"arp_rate,omitempty"`                               // arpeggiator division, such as 1/16 or 1/8t
	ArpOctaves int      `json:"arp_octaves,omitempty"`                            // arpeggiator octave span, 1–4
	ArpGate    int      `json:"arp_gate,omitempty" unit:"percent"`                // arpeggiator step gate percentage, 10–100
	Chord      string   `json:"chord,omitempty" values:"midi-fx-chord"`           // chord generator preset
	ScaleLock  string   `json:"scale_lock,omitempty" values:"midi-fx-scale-lock"` // scale lock mode or named scale
	Strum      string   `json:"strum,omitempty"`                                  // strum spread: -120ms..120ms, -240ticks..240ticks, or 0
}

func (SetPatternMIDIFX) Kind() string { return "setpatternmidifx" }

var (
	midiFXArpModes   = valueList("midi-fx-arp", "off", "up", "down", "updown", "random", "chord")
	midiFXChordModes = valueList("midi-fx-chord", "off", "triad", "maj7", "min7", "dom7", "sus2", "sus4", "fifth", "octaves", "dim", "aug")
	midiFXScaleLocks = valueList("midi-fx-scale-lock", "off", "on", "minor", "major", "dorian", "phrygian", "lydian", "mixolydian", "locrian", "melodic", "pent", "majpent", "blues", "harmonic_minor")
)

var midiFXAttrOrder = []string{"scale_lock", "chord", "arp", "arp_rate", "arp_octaves", "arp_gate", "strum"}

func init() {
	Register("setpatternmidifx", func() Intent { return &SetPatternMIDIFX{} })
	Handle("setpatternmidifx", gridSourceEdit(editPatternMIDIFX))
}

func editPatternMIDIFX(ctx *Context, intent Intent) error {
	if err := patternPreflight(ctx); err != nil {
		return err
	}
	in := intent.(*SetPatternMIDIFX)
	id, err := patternTarget(in.Entity)
	if err != nil {
		return err
	}
	updated, err := patternMIDIFXSource(ctx, id, in)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(fmt.Sprintf("Pattern · %s MIDI FX updated", id))
	return nil
}

func patternMIDIFXSource(ctx *Context, id string, fx *SetPatternMIDIFX) ([]byte, error) {
	if fx == nil {
		return nil, fmt.Errorf("MIDI FX settings are required")
	}
	if fx.Arp != "" && !notation.IsValidPatternArpMode(fx.Arp) {
		return nil, fmt.Errorf("arp must be off, up, down, updown, random, or chord")
	}
	if fx.ArpRate != "" {
		if _, err := notation.GridTicks(fx.ArpRate); err != nil {
			return nil, err
		}
	}
	if fx.ArpOctaves != 0 && (fx.ArpOctaves < 1 || fx.ArpOctaves > 4) {
		return nil, fmt.Errorf("arp_octaves must be 1 to 4")
	}
	if fx.ArpGate != 0 && (fx.ArpGate < 10 || fx.ArpGate > 100) {
		return nil, fmt.Errorf("arp_gate must be 10 to 100 percent")
	}
	if fx.Chord != "" && !notation.IsValidPatternChordMode(fx.Chord) {
		return nil, fmt.Errorf("chord must be off, triad, maj7, min7, dom7, sus2, sus4, fifth, octaves, dim, or aug")
	}
	if fx.ScaleLock != "" && !notation.IsValidPatternScaleLock(fx.ScaleLock) {
		return nil, fmt.Errorf("scale_lock must be off, on, or a named scale")
	}
	if fx.Strum != "" && !notation.IsValidPatternStrum(fx.Strum) {
		return nil, fmt.Errorf("strum must be -120ms to 120ms or -240ticks to 240ticks")
	}

	source := ctx.Source
	node, walker, err := declaration(source, patternTypes, id)
	if err != nil {
		return nil, err
	}
	if walker.Type(node) == "drum_pattern" {
		return nil, fmt.Errorf("drum patterns do not support MIDI FX")
	}

	updates := map[string]string{}
	deletes := map[string]bool{}
	if fx.ScaleLock != "" {
		if fx.ScaleLock == "off" {
			deletes["scale_lock"] = true
		} else {
			updates["scale_lock"] = fx.ScaleLock
		}
	}
	if fx.Chord != "" {
		if fx.Chord == "off" {
			deletes["chord"] = true
		} else {
			updates["chord"] = fx.Chord
		}
	}
	if fx.Arp != "" {
		if fx.Arp == "off" {
			deletes["arp"] = true
		} else {
			updates["arp"] = fx.Arp
		}
	}
	if fx.ArpRate != "" {
		if fx.Arp == "off" && fx.ArpRate == "1/16" {
			deletes["arp_rate"] = true
		} else {
			updates["arp_rate"] = fx.ArpRate
		}
	}
	if fx.ArpOctaves != 0 {
		if fx.Arp == "off" && fx.ArpOctaves == 1 {
			deletes["arp_octaves"] = true
		} else {
			updates["arp_octaves"] = strconv.Itoa(fx.ArpOctaves)
		}
	}
	if fx.ArpGate != 0 {
		if fx.Arp == "off" && fx.ArpGate == 80 {
			deletes["arp_gate"] = true
		} else {
			updates["arp_gate"] = strconv.Itoa(fx.ArpGate) + "%"
		}
	}
	if fx.Strum != "" {
		if fx.Strum == "0" || fx.Strum == "0ms" || fx.Strum == "0ticks" {
			deletes["strum"] = true
		} else {
			updates["strum"] = fx.Strum
		}
	}

	var edits []Span
	for i := 0; i < node.NamedChildCount(); i++ {
		attr := node.NamedChild(i)
		if walker.Type(attr) != "pattern_attr" {
			continue
		}
		name := walker.Text(walker.Field(attr, "name"))
		if text, ok := updates[name]; ok {
			edits = append(edits, Span{int(attr.StartByte()), int(attr.EndByte()), name + " = " + text, ctx.Options.Path})
			delete(updates, name)
		} else if deletes[name] {
			start := int(attr.StartByte())
			end := int(attr.EndByte())
			for end < len(source) && (source[end] == ' ' || source[end] == '\t') {
				end++
			}
			edits = append(edits, Span{start, end, "", ctx.Options.Path})
		}
	}
	missing := ""
	for _, name := range midiFXAttrOrder {
		if value, ok := updates[name]; ok {
			missing += " " + name + " = " + value
		}
	}
	if missing != "" {
		content := source[node.StartByte():node.EndByte()]
		at := int(node.StartByte()) + bytes.IndexByte(content, '{') + 1
		edits = append(edits, Span{at, at, missing + " ", ctx.Options.Path})
	}
	if len(edits) == 0 {
		return source, nil
	}
	return PatchSpans(source, ctx.Options.Path, edits)
}
