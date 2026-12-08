package main

import (
	"slices"
	"strings"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// scaleLockChoices must equal the validator's scale_lock names; a test checks it.
var scaleLockChoices = []string{"off", "on", "minor", "major", "dorian", "phrygian", "lydian", "locrian", "melodic", "mixolydian", "harmonic_minor", "pent", "majpent", "blues"}

func workspacePatternMIDIFX(v workspace, patternID string) project.MIDIFXConfig {
	cfg := project.DefaultMIDIFX()
	hasMIDIFXKeyword := func(src string) bool {
		return strings.Contains(src, "arp") ||
			strings.Contains(src, "chord") ||
			strings.Contains(src, "scale_lock") ||
			strings.Contains(src, "strum")
	}
	needParse := hasMIDIFXKeyword(v.Source) || slices.ContainsFunc(v.Files, func(f projectFile) bool { return hasMIDIFXKeyword(f.Source) })
	if !needParse {
		return cfg
	}
	var sources []notation.SourceFile
	for _, f := range v.Files {
		sources = append(sources, notation.SourceFile{Path: f.Name, Source: []byte(f.Source)})
	}
	if len(sources) == 0 {
		sources = []notation.SourceFile{{Source: []byte(v.Source)}}
	}
	edition := 1
	if v.Project.Edition == 2 {
		edition = 2
	}
	score, _ := notation.ParseFiles(sources, edition)
	if score == nil {
		return cfg
	}
	for _, pat := range score.Patterns {
		if pat.Name == patternID {
			if parsed, err := project.ParsePatternMIDIFX(score, pat); err == nil {
				return parsed
			}
			break
		}
	}
	return cfg
}

func patternMIDIFXPanel(ctx *server.Context, v workspace, p project.Pattern, form func(string, ...gosx.Node) gosx.Node) gosx.Node {
	if p.Kind == "drums" {
		return gosx.Fragment()
	}
	cfg := workspacePatternMIDIFX(v, p.ID)
	readOnly := strings.Contains(p.ID, ".")

	rateOptions := []string{"1/4", "1/8", "1/8t", "1/16", "1/16t", "1/32"}
	if cfg.ArpRate != "" && !slices.Contains(rateOptions, cfg.ArpRate) {
		rateOptions = append(rateOptions, cfg.ArpRate)
	}
	strumValue := cfg.Strum
	if strumValue == "" {
		strumValue = "0"
	}

	formNode := form("pattern",
		hidden("action", "midi-fx"),
		hidden("pattern", p.ID),
		field("Scale lock", selectInput("scale_lock", cfg.ScaleLock,
			scaleLockChoices)),
		field("Chord", selectInput("chord", cfg.Chord,
			[]string{"off", "triad", "maj7", "min7", "dom7", "sus2", "sus4", "fifth", "octaves", "dim", "aug"})),
		field("Arp", selectInput("arp", cfg.Arp,
			[]string{"off", "up", "down", "updown", "random", "chord"})),
		field("Arp rate", selectInput("arp_rate", cfg.ArpRate, rateOptions)),
		field("Arp octaves", wholeInput("arp_octaves", cfg.ArpOctaves, 1, 4)),
		field("Arp gate (%)", wholeInput("arp_gate", cfg.ArpGate, 10, 100)),
		field("Strum (ms or ticks)", gosx.El("input", gosx.Attrs(
			gosx.Attr("type", "text"),
			gosx.Attr("name", "strum"),
			gosx.Attr("value", strumValue),
			gosx.Attr("placeholder", "0ms or -60ticks")))),
		func() gosx.Node {
			if readOnly {
				return gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Make a variation to edit library pattern MIDI FX."))
			}
			return submit("", "", "Apply MIDI FX")
		}(),
		gridFormStatus(ctx, p.ID, "midi-fx"))

	attrs := gosx.Attrs(gosx.Attr("data-midi-fx-rack", ""))
	if cfg.Active() {
		attrs = append(attrs, gosx.BoolAttr("open"))
	}
	return gosx.El("details", attrs,
		gosx.El("summary", gosx.Text("MIDI FX Rack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), formNode),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Deterministic chain: scale lock → chord → arp → strum. Reset modes to off or strum to 0 to bypass.")))
}
