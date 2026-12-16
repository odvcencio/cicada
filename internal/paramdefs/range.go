package paramdefs

import (
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// HostOnly lists device parameters that have no live kernel address, so they
// are not registry rows and do not take a ParamID. They keep the same
// descriptor shape, so range messages treat them like registry rows. The master
// transient, width and limiter stages are fixed until a score is recompiled.
// The values mirror the kernel limits in kernel/fx/pro; the agreement test in
// package project compares each row with the kernel.
var HostOnly = []Descriptor{
	{ID: "fx.transient.attack", Path: "transient.attack", Source: "attack", Scope: "global", Unit: "dB", Min: -18, Max: 18, Curve: "linear"},
	{ID: "fx.transient.sustain", Path: "transient.sustain", Source: "sustain", Scope: "global", Unit: "dB", Min: -18, Max: 18, Curve: "linear"},
	{ID: "fx.transient.fast", Path: "transient.fast", Source: "fast", Scope: "global", Unit: "ms", Min: .1, Max: 10, Curve: "log"},
	{ID: "fx.transient.slow", Path: "transient.slow", Source: "slow", Scope: "global", Unit: "ms", Min: 10, Max: 100, Curve: "log"},
	{ID: "fx.transient.release", Path: "transient.release", Source: "release", Scope: "global", Unit: "ms", Min: 20, Max: 1000, Curve: "log"},
	{ID: "fx.width.amount", Path: "width.amount", Source: "amount", Scope: "global", Unit: "ratio", Min: 0, Max: 2, Curve: "linear"},
	{ID: "fx.width.bass_mono", Path: "width.bass_mono", Source: "bass_mono", Scope: "global", Unit: "Hz", Min: 20, Max: 500, Curve: "log", Isolated: []float64{0}, IsolatedNote: "bypass"},
	{ID: "fx.width.mono_guard", Path: "width.mono_guard", Source: "mono_guard", Scope: "global", Unit: "dB", Min: 1, Max: 12, Curve: "linear", Isolated: []float64{0}, IsolatedNote: "bypass"},
	// A master EQ is built by pro.New at 48 kHz, so its frequency limit is
	// 0.45 * 48000. A track EQ keeps the registry row, which stops at 19845 Hz.
	{ID: "fx.master.eq.frequency", Path: "master.eq.frequency", Source: "frequency", Scope: "global", Unit: "Hz", Min: 10, Max: 21600, Curve: "log"},
	{ID: "fx.limiter.ceiling", Path: "limiter.ceiling", Source: "ceiling", Scope: "global", Unit: "dBTP", Min: -12, Max: 0, Curve: "linear"},
	{ID: "fx.limiter.lookahead", Path: "limiter.lookahead", Source: "lookahead", Scope: "global", Unit: "ms", Min: 1, Max: 10, Curve: "log"},
	{ID: "fx.limiter.release", Path: "limiter.release", Source: "release", Scope: "global", Unit: "ms", Min: 20, Max: 1000, Curve: "log"},
	{ID: "fx.multiband.low_xover", Path: "multiband.low_xover", Source: "low_xover", Scope: "global", Unit: "Hz", Min: 40, Max: 800, Curve: "log"},
	{ID: "fx.multiband.high_xover", Path: "multiband.high_xover", Source: "high_xover", Scope: "global", Unit: "Hz", Min: 800, Max: 12000, Curve: "log"},
	{ID: "fx.multiband.low_thresh", Path: "multiband.low_thresh", Source: "low_thresh", Scope: "global", Unit: "dB", Min: -48, Max: 0, Curve: "linear"},
	{ID: "fx.multiband.mid_thresh", Path: "multiband.mid_thresh", Source: "mid_thresh", Scope: "global", Unit: "dB", Min: -48, Max: 0, Curve: "linear"},
	{ID: "fx.multiband.high_thresh", Path: "multiband.high_thresh", Source: "high_thresh", Scope: "global", Unit: "dB", Min: -48, Max: 0, Curve: "linear"},
	{ID: "fx.multiband.ratio", Path: "multiband.ratio", Source: "ratio", Scope: "global", Unit: "", Min: 1, Max: 20, Curve: "linear"},
	{ID: "fx.multiband.upward", Path: "multiband.upward", Source: "upward", Scope: "global", Unit: "", Min: 0, Max: 1, Curve: "linear"},
	{ID: "fx.multiband.low_gain", Path: "multiband.low_gain", Source: "low_gain", Scope: "global", Unit: "dB", Min: -24, Max: 24, Curve: "linear"},
	{ID: "fx.multiband.mid_gain", Path: "multiband.mid_gain", Source: "mid_gain", Scope: "global", Unit: "dB", Min: -24, Max: 24, Curve: "linear"},
	{ID: "fx.multiband.high_gain", Path: "multiband.high_gain", Source: "high_gain", Scope: "global", Unit: "dB", Min: -24, Max: 24, Curve: "linear"},
	{ID: "fx.multiband.attack", Path: "multiband.attack", Source: "attack", Scope: "global", Unit: "ms", Min: .5, Max: 100, Curve: "log"},
	{ID: "fx.multiband.release", Path: "multiband.release", Source: "release", Scope: "global", Unit: "ms", Min: 10, Max: 1000, Curve: "log"},
	{ID: "fx.multiband.mix", Path: "multiband.mix", Source: "mix", Scope: "global", Unit: "", Min: 0, Max: 1, Curve: "linear"},
	{ID: "fx.phaser.rate", Path: "phaser.rate", Source: "rate", Scope: "global", Unit: "Hz", Min: .05, Max: 10, Curve: "log"},
	{ID: "fx.phaser.depth", Path: "phaser.depth", Source: "depth", Scope: "global", Unit: "", Min: 0, Max: 1, Curve: "linear"},
	{ID: "fx.phaser.center", Path: "phaser.center", Source: "center", Scope: "global", Unit: "Hz", Min: 100, Max: 6000, Curve: "log"},
	{ID: "fx.phaser.feedback", Path: "phaser.feedback", Source: "feedback", Scope: "global", Unit: "", Min: -.9, Max: .9, Curve: "linear"},
	{ID: "fx.phaser.stages", Path: "phaser.stages", Source: "stages", Scope: "global", Unit: "", Min: 4, Max: 8, Curve: "enum", Values: []string{"4", "6", "8"}},
	{ID: "fx.phaser.stereo", Path: "phaser.stereo", Source: "stereo", Scope: "global", Unit: "", Min: 0, Max: 1, Curve: "linear"},
	{ID: "fx.phaser.mix", Path: "phaser.mix", Source: "mix", Scope: "global", Unit: "", Min: 0, Max: 1, Curve: "linear"},
	{ID: "fx.eq.dyn_thresh", Path: "eq.dyn_thresh", Source: "dyn_thresh", Scope: "global", Unit: "dB", Min: -60, Max: 0, Default: -24, Curve: "linear"},
	{ID: "fx.eq.dyn_range", Path: "eq.dyn_range", Source: "dyn_range", Scope: "global", Unit: "dB", Min: -24, Max: 24, Default: 0, Curve: "linear"},
	{ID: "fx.eq.sidechain", Path: "eq.sidechain", Source: "sidechain", Scope: "global", Min: 0, Max: 1, Default: 0, Curve: "enum", Values: []string{"none"}},
	{ID: "fx.eq.dyn_attack", Path: "eq.dyn_attack", Source: "dyn_attack", Scope: "global", Unit: "ms", Min: 0.1, Max: 100, Default: 5, Curve: "log", DisplayStep: 0.01},
	{ID: "fx.eq.dyn_release", Path: "eq.dyn_release", Source: "dyn_release", Scope: "global", Unit: "ms", Min: 10, Max: 1000, Default: 80, Curve: "log", DisplayStep: 1},
	{ID: "fx.eq.key_highpass", Path: "eq.key_highpass", Source: "key_highpass", Scope: "global", Unit: "Hz", Min: 20, Max: 2000, Curve: "log", Off: true, DisplayStep: 1},
	{ID: "fx.eq.channel", Path: "eq.channel", Source: "channel", Scope: "global", Min: 0, Max: 2, Default: 0, Curve: "enum", Values: []string{"stereo", "mid", "side"}},
}

// DeviceParam finds the descriptor for one setting of a built-in effect, such
// as ("delay", "feedback"). It reads the registry first, then HostOnly.
//
// Pass master for an effect inserted on the master chain. A device can take
// different limits on different routes; today only the EQ frequency does. Track
// inserts and bus inserts share the registry rows.
func DeviceParam(kind, name string, master bool) (Descriptor, bool) {
	if master {
		for _, d := range HostOnly {
			if d.ID == "fx.master."+kind+"."+name {
				return d, true
			}
		}
	}
	id := "fx." + kind + "." + name
	if d, ok := Lookup(id); ok {
		return AuthoredCompRange(d), true
	}
	for _, d := range HostOnly {
		if d.ID == id {
			return d, true
		}
	}
	return Descriptor{}, false
}

// TrackParam finds the descriptor for a track setting by its source spelling,
// such as "cutoff" on an acid track or "oh_decay" on a drum track. Mixer
// settings (level, pan, sends) are left to the mixer compiler.
func TrackParam(voice, name string) (Descriptor, bool) {
	for _, d := range Registry {
		if d.Scope == "track" && d.Path == name && !strings.HasPrefix(d.ID, "mix.") && HasVoice(d, voice) {
			return d, true
		}
	}
	return Descriptor{}, false
}

// RangeMessage reports a value that lies outside the descriptor's range, or a
// word outside its allowed set. It returns "" for an acceptable value and also
// for a value of the wrong kind or unit, which other checks report. label
// names the parameter as the author wrote it, and literal is the value as
// written, so the message reads "delay feedback 1.4 is above the maximum 0.95
// (range 0 to 0.95)".
func RangeMessage(d Descriptor, label, literal string) string {
	return rangeMessage(d, label, literal, math.NaN())
}

// RangeMessageValue is RangeMessage for a value that has no source text, such
// as an automation point in a typed project. The float64 is compared with the
// bounds as it is; the text is only formatted for the message.
func RangeMessageValue(d Descriptor, label string, value float64) string {
	return rangeMessage(d, label, FormatValue(d, value), value)
}

func rangeMessage(d Descriptor, label, literal string, exact float64) string {
	if d.Off && literal == "off" {
		return ""
	}
	for _, word := range d.Values {
		if literal == word {
			return ""
		}
	}
	number, unit, ok := rangeNumber(literal)
	if !ok {
		if d.Curve == "enum" && !numericWords(d.Values) && isWord(literal) {
			return label + " " + literal + " is not one of " + strings.Join(allowedWords(d), ", ")
		}
		return ""
	}
	if d.Curve == "enum" || d.Curve == "toggle" || unit != wantUnit(d) {
		return ""
	}
	if !math.IsNaN(exact) {
		number = exact
	}
	low, high := number < d.Min, number > d.Max
	if !low && !high {
		return ""
	}
	for _, v := range d.Isolated {
		if number == v {
			return ""
		}
	}
	return RangeText(d, label, literal, low)
}

// RangeText writes the message for a value that a compiler's own comparison
// has found below (low) or above the descriptor's range. Callers that compare
// with a route's own function, as the keyboard compiler does, pass its verdict.
func RangeText(d Descriptor, label, literal string, low bool) string {
	lowText, highText := FormatBound(d, d.Min, false), FormatBound(d, d.Max, true)
	// Never print a value equal to the bound it is said to break.
	if literal == lowText {
		lowText = FormatValue(d, d.Min)
	}
	if literal == highText {
		highText = FormatValue(d, d.Max)
	}
	extra := ""
	for _, v := range d.Isolated {
		extra += ", or " + strconv.FormatFloat(v, 'f', -1, 64) + " to " + d.IsolatedNote
	}
	span := "(range " + lowText + " to " + highText + rangeSuffix(d) + extra + ")"
	if low {
		return label + " " + literal + " is below the minimum " + lowText + " " + span
	}
	return label + " " + literal + " is above the maximum " + highText + " " + span
}

// FormatBound writes one range limit (upper marks a maximum) with the parameter's unit, such as 150ms,
// 1.2s, 8000Hz or -60dB. Six significant digits keep every limit exact except the tom tune limits.
func FormatBound(d Descriptor, value float64, upper bool) string {
	rounded := roundBound(value, upper)
	text := func(v float64) string {
		clean, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 8, 64), 64)
		return strconv.FormatFloat(clean, 'f', -1, 64)
	}
	switch strings.ToLower(d.Unit) {
	case "hz":
		return text(rounded) + "Hz"
	case "ms":
		if math.Abs(rounded) >= 1000 {
			return text(rounded/1000) + "s"
		}
		return text(rounded) + "ms"
	case "db":
		return text(rounded) + "dB"
	case "dbtp":
		return text(rounded) + "dBTP"
	}
	return text(rounded)
}

// roundBound keeps six significant digits and rounds toward the inside of the
// range, so a value that matches the printed limit is never reported as outside.
func roundBound(value float64, upper bool) float64 {
	nearest, err := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 6, 64), 64)
	if err != nil || math.Abs(nearest-value) <= 1e-12*math.Abs(value) {
		return value
	}
	if upper == (nearest < value) {
		return nearest
	}
	// Step one unit in the sixth digit toward the inside.
	unit := detmath.Pow(10, math.Floor(detmath.Log10(math.Abs(value)))-5)
	if upper {
		return nearest - unit
	}
	return nearest + unit
}

// FormatValue writes a base-unit number the way a score writes it, such as
// 90000Hz or 1.7, for messages about values that have no source text.
func FormatValue(d Descriptor, value float64) string {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	switch strings.ToLower(d.Unit) {
	case "hz":
		return text + "Hz"
	case "ms":
		return text + "ms"
	case "db":
		return text + "dB"
	case "dbtp":
		return text + "dBTP"
	}
	return text
}

func rangeSuffix(d Descriptor) string {
	switch strings.ToLower(d.Unit) {
	case "semitone":
		return " semitones"
	case "cent":
		return " cents"
	}
	return ""
}

func wantUnit(d Descriptor) string {
	switch u := strings.ToLower(d.Unit); u {
	case "", "ratio", "semitone", "cent":
		return "unit"
	default:
		return u
	}
}

func allowedWords(d Descriptor) []string {
	words := append([]string(nil), d.Values...)
	if d.Off {
		words = append(words, "off")
	}
	return words
}

func numericWords(words []string) bool {
	for _, word := range words {
		if _, err := strconv.ParseFloat(word, 64); err != nil {
			return false
		}
	}
	return true
}

func isWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// rangeNumber reads a literal with the shared parser.
func rangeNumber(literal string) (float64, string, bool) {
	n, unit, err := ParseBase(literal)
	return n, unit, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// AuthoredCompRange widens the range of a compressor setting that a score
// writes. The registry rows fx.comp.threshold, ratio and attack are the live
// controls of the music-bus compressor, which sit in the core kernel's table
// and keep -40 dB, 20 and 0.1 ms. A native build takes -60 dB, 100 and 0.01 ms
// for a written setting on a track or a group bus (fx.CompLimits); project's
// agreement test compares these numbers with the compressor. The music bus's
// compressor keeps the registry's range for a written value too: where a live
// row exists for a setting, a written value must be inside it, or the engine's
// loop wrap faults (project.CompMusicLimitError enforces this where the
// placement is known). A lane or scene setting on the live row keeps the
// registry's range: only DeviceParam, which reads the range of a written
// setting, returns the wider one.
func AuthoredCompRange(d Descriptor) Descriptor {
	switch d.ID {
	case "fx.comp.threshold":
		d.Min = -60
	case "fx.comp.ratio":
		d.Max = 100
	case "fx.comp.attack":
		d.Min, d.DisplayStep = 0.01, 0.01 // so a written 0.05 ms is not rounded to 0.1 ms
	}
	return d
}

// CompKeyDescriptor describes one key filter setting of a compressor on a track
// or a group bus: off, or a frequency in hertz. The settings have no registry
// row: they are not live. The limits are kernel/fx/pro's (KeyFilterParams);
// project and edit tests compare them with the kernel.
func CompKeyDescriptor(source string) (Descriptor, bool) {
	d := Descriptor{ID: "fx.comp." + source, Path: "comp." + source, Source: source, Scope: "global", Unit: "Hz", Curve: "log", Off: true, DisplayStep: 1}
	switch source {
	case "key_highpass":
		d.Min, d.Max = 20, 2000
	case "key_lowpass":
		d.Min, d.Max = 200, 20000
	default:
		return Descriptor{}, false
	}
	return d, true
}

// CompMusicBusMin and CompMusicBusMax give the music bus's compressor limits:
// the ranges of its live rows fx.comp.*, which a written setting must stay in
// (project.CompMusicLimitError). They are the registry's own numbers.
func CompMusicBusMin(setting string) float64 {
	d, _ := Lookup("fx.comp." + setting)
	return d.Min
}

// CompMusicBusMax is the maximum counterpart of CompMusicBusMin.
func CompMusicBusMax(setting string) float64 {
	d, _ := Lookup("fx.comp." + setting)
	return d.Max
}
