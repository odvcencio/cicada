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
	{ID: "fx.reverb.mode", Path: "reverb.mode", Source: "mode", Scope: "global", Min: 0, Max: 5, Default: 0, Curve: "enum", Values: []string{"legacy", "hall", "plate", "room", "chamber", "shimmer"}},
	{ID: "fx.reverb.early", Path: "reverb.early", Source: "early", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.reverb.diffusion", Path: "reverb.diffusion", Source: "diffusion", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0.7, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.reverb.mod", Path: "reverb.mod", Source: "mod", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.reverb.bass_decay", Path: "reverb.bass_decay", Source: "bass_decay", Scope: "global", Unit: "ratio", Min: 0.25, Max: 2, Default: 1, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.reverb.width", Path: "reverb.width", Source: "width", Scope: "global", Unit: "ratio", Min: 0, Max: 2, Default: 1, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.reverb.shimmer", Path: "reverb.shimmer", Source: "shimmer", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "piano.voicing", Path: "voicing", Source: "voicing", Scope: "track", Voices: []string{"piano"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"legacy", "concert", "felt", "bright", "upright"}},
	{ID: "piano.brightness", Path: "brightness", Source: "brightness", Scope: "track", Voices: []string{"piano"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "piano.felt", Path: "felt", Source: "felt", Scope: "track", Voices: []string{"piano"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "piano.body", Path: "body", Source: "body", Scope: "track", Voices: []string{"piano"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "piano.width", Path: "width", Source: "width", Scope: "track", Voices: []string{"piano"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "piano.voices", Path: "voices", Source: "voices", Scope: "track", Voices: []string{"piano"}, Type: "integer", Min: 8, Max: 24, Default: 8, Curve: "linear", DisplayStep: 1},
	{ID: "drum.kit", Path: "kit", Source: "kit", Scope: "track", Voices: []string{"drums"}, Min: 0, Max: 9, Default: 0, Curve: "enum", Values: []string{"legacy", "studio", "vintage", "rock", "tight", "jazz", "trap", "club", "lofi", "cinematic"}},
	{ID: "drum.room", Path: "room", Source: "room", Scope: "track", Voices: []string{"drums"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.35, Curve: "linear", DisplayStep: 0.01},
	{ID: "drum.punch", Path: "punch", Source: "punch", Scope: "track", Voices: []string{"drums"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.45, Curve: "linear", DisplayStep: 0.01},
	{ID: "drum.width", Path: "width", Source: "width", Scope: "track", Voices: []string{"drums"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.7, Curve: "linear", DisplayStep: 0.01},
	{ID: "drum.tightness", Path: "tightness", Source: "tightness", Scope: "track", Voices: []string{"drums"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "drum.tone", Path: "tone", Source: "tone", Scope: "track", Voices: []string{"drums"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "bowed.section", Path: "section", Source: "section", Scope: "track", Voices: []string{"bowed"}, Min: 0, Max: 3, Default: 0, Curve: "enum", Values: []string{"violin", "viola", "cello", "contrabass"}},
	{ID: "bowed.desks", Path: "desks", Source: "desks", Scope: "track", Voices: []string{"bowed"}, Type: "integer", Min: 1, Max: 8, Default: 4, Curve: "linear", DisplayStep: 1},
	{ID: "bowed.dynamic", Path: "dynamic", Source: "dynamic", Scope: "track", Voices: []string{"bowed"}, Min: 0, Max: 3, Default: 1, Curve: "enum", Values: []string{"p", "mf", "f", "ff"}},
	{ID: "bowed.spread", Path: "spread", Source: "spread", Scope: "track", Voices: []string{"bowed"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.7, Curve: "linear", DisplayStep: 0.01},
	{ID: "bowed.cohesion", Path: "cohesion", Source: "cohesion", Scope: "track", Voices: []string{"bowed"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.35, Curve: "linear", DisplayStep: 0.01},
	{ID: "brass.section", Path: "section", Source: "section", Scope: "track", Voices: []string{"brass"}, Min: 0, Max: 5, Default: 0, Curve: "enum", Values: []string{"trumpet", "mellophone", "trombone", "sousaphone", "french_horn", "tuba"}},
	{ID: "brass.desks", Path: "desks", Source: "desks", Scope: "track", Voices: []string{"brass"}, Type: "integer", Min: 1, Max: 8, Default: 4, Curve: "linear", DisplayStep: 1},
	{ID: "brass.dynamic", Path: "dynamic", Source: "dynamic", Scope: "track", Voices: []string{"brass"}, Min: 0, Max: 3, Default: 1, Curve: "enum", Values: []string{"p", "mf", "f", "ff"}},
	{ID: "brass.spread", Path: "spread", Source: "spread", Scope: "track", Voices: []string{"brass"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.7, Curve: "linear", DisplayStep: 0.01},
	{ID: "brass.cohesion", Path: "cohesion", Source: "cohesion", Scope: "track", Voices: []string{"brass"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.35, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.comp.character", Path: "comp.character", Source: "character", Scope: "global", Min: 0, Max: 3, Default: 0, Curve: "enum", Values: []string{"clean", "vca", "opto", "fet"}},
	{ID: "fx.comp.sc_highpass", Path: "comp.sc_highpass", Source: "sc_highpass", Scope: "global", Unit: "Hz", Min: 0, Max: 300, Default: 0, Curve: "linear", DisplayStep: 1},
	{ID: "fx.comp.warmth", Path: "comp.warmth", Source: "warmth", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.drive.mode", Path: "drive.mode", Source: "mode", Scope: "global", Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"legacy", "tape", "console", "tube", "exciter"}},
	{ID: "fx.drive.head_bump", Path: "drive.head_bump", Source: "head_bump", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.drive.bias", Path: "drive.bias", Source: "bias", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.drive.air", Path: "drive.air", Source: "air", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "bass.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"bass"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"pbass", "jbass", "upright", "fretless", "pick_bass"}},
	{ID: "bass.glide", Path: "glide", Source: "glide", Scope: "track", Voices: []string{"bass"}, Unit: "ms", Min: 0, Max: 500, Default: 0, Curve: "linear", DisplayStep: 1},
	{ID: "pluck.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"pluck"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"steel", "nylon", "clean", "jazz", "muted"}},
	{ID: "pluck.glide", Path: "glide", Source: "glide", Scope: "track", Voices: []string{"pluck"}, Unit: "ms", Min: 0, Max: 500, Default: 0, Curve: "linear", DisplayStep: 1},
	{ID: "choir.section", Path: "section", Source: "section", Scope: "track", Voices: []string{"choir"}, Min: 0, Max: 5, Default: 0, Curve: "enum", Values: []string{"mixed", "soprano", "alto", "tenor", "bass", "air"}},
	{ID: "choir.vowel", Path: "vowel", Source: "vowel", Scope: "track", Voices: []string{"choir"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"aah", "ooh", "mmm", "eeh", "swell"}},
	{ID: "choir.desks", Path: "desks", Source: "desks", Scope: "track", Voices: []string{"choir"}, Type: "integer", Min: 1, Max: 8, Default: 4, Curve: "linear", DisplayStep: 1},
	{ID: "choir.attack", Path: "attack", Source: "attack", Scope: "track", Voices: []string{"choir"}, Unit: "ms", Min: 10, Max: 1500, Default: 140, Curve: "linear", DisplayStep: 1},
	{ID: "choir.release", Path: "release", Source: "release", Scope: "track", Voices: []string{"choir"}, Unit: "ms", Min: 30, Max: 2500, Default: 320, Curve: "linear", DisplayStep: 1},
	{ID: "wind.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"wind"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"flute", "clarinet", "oboe", "alto_sax", "tenor_sax"}},
	{ID: "wind.glide", Path: "glide", Source: "glide", Scope: "track", Voices: []string{"wind"}, Unit: "ms", Min: 0, Max: 300, Default: 28, Curve: "linear", DisplayStep: 1},
	{ID: "fx.delay.mode", Path: "delay.mode", Source: "mode", Scope: "global", Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"legacy", "tape", "bbd", "duck", "shimmer"}},
	{ID: "fx.delay.mod", Path: "delay.mod", Source: "mod", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.delay.duck", Path: "delay.duck", Source: "duck", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.delay.drive", Path: "delay.drive", Source: "drive", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.chorus.mode", Path: "chorus.mode", Source: "mode", Scope: "global", Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"legacy", "juno", "dimension", "ensemble", "flanger"}},
	{ID: "fx.chorus.warmth", Path: "chorus.warmth", Source: "warmth", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.chorus.feedback", Path: "chorus.feedback", Source: "feedback", Scope: "global", Unit: "ratio", Min: 0, Max: 0.85, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "orch.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"orch"}, Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"harp", "celesta", "timpani", "kalimba", "glockenspiel"}},
	{ID: "handperc.kit", Path: "kit", Source: "kit", Scope: "track", Voices: []string{"handperc"}, Min: 0, Max: 3, Default: 0, Curve: "enum", Values: []string{"studio", "latin", "acoustic", "cinematic"}},
	{ID: "handperc.room", Path: "room", Source: "room", Scope: "track", Voices: []string{"handperc"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.35, Curve: "linear", DisplayStep: 0.01},
	{ID: "handperc.tightness", Path: "tightness", Source: "tightness", Scope: "track", Voices: []string{"handperc"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "handperc.tone", Path: "tone", Source: "tone", Scope: "track", Voices: []string{"handperc"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "handperc.width", Path: "width", Source: "width", Scope: "track", Voices: []string{"handperc"}, Unit: "ratio", Min: 0, Max: 1, Default: 0.75, Curve: "linear", DisplayStep: 0.01},
	{ID: "analog.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"studio_analog"}, Min: 0, Max: 5, Default: 0, Curve: "enum", Values: []string{"prophet", "juno", "moog", "rhodes", "wurli", "b3"}},
	{ID: "analog.attack", Path: "attack", Source: "attack", Scope: "track", Voices: []string{"studio_analog"}, Unit: "ms", Min: 1, Max: 2000, Default: 12, Curve: "linear", DisplayStep: 1},
	{ID: "analog.release", Path: "release", Source: "release", Scope: "track", Voices: []string{"studio_analog"}, Unit: "ms", Min: 10, Max: 4000, Default: 260, Curve: "linear", DisplayStep: 1},
	{ID: "analog.glide", Path: "glide", Source: "glide", Scope: "track", Voices: []string{"studio_analog"}, Unit: "ms", Min: 0, Max: 500, Default: 0, Curve: "linear", DisplayStep: 1},
	{ID: "solo.model", Path: "model", Source: "model", Scope: "track", Voices: []string{"solo"}, Min: 0, Max: 6, Default: 0, Curve: "enum", Values: []string{"violin", "cello", "erhu", "mandolin", "koto", "oud", "sitar"}},
	{ID: "solo.glide", Path: "glide", Source: "glide", Scope: "track", Voices: []string{"solo"}, Unit: "ms", Min: 0, Max: 400, Default: 35, Curve: "linear", DisplayStep: 1},
	{ID: "fx.ampcab.model", Path: "ampcab.model", Source: "model", Scope: "global", Min: 0, Max: 5, Default: 0, Curve: "enum", Values: []string{"legacy", "twin", "tweed", "british", "modern", "svt"}},
	{ID: "fx.ampcab.presence", Path: "ampcab.presence", Source: "presence", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.ampcab.spring", Path: "ampcab.spring", Source: "spring", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.ampcab.mic", Path: "ampcab.mic", Source: "mic", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0.5, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.eq.character", Path: "eq.character", Source: "character", Scope: "global", Min: 0, Max: 4, Default: 0, Curve: "enum", Values: []string{"clean", "pultec", "neve", "ssl", "air"}},
	{ID: "fx.eq.air", Path: "eq.air", Source: "air", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.eq.punch", Path: "eq.punch", Source: "punch", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.eq.warmth", Path: "eq.warmth", Source: "warmth", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.limiter.mode", Path: "limiter.mode", Source: "mode", Scope: "global", Min: 0, Max: 3, Default: 0, Curve: "enum", Values: []string{"legacy", "transparent", "punch", "analog"}},
	{ID: "fx.limiter.clip", Path: "limiter.clip", Source: "clip", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.limiter.link", Path: "limiter.link", Source: "link", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 1, Curve: "linear", DisplayStep: 0.01},
	{ID: "fx.phaser.mode", Path: "phaser.mode", Source: "mode", Scope: "global", Min: 0, Max: 3, Default: 0, Curve: "enum", Values: []string{"legacy", "vintage4", "studio8", "biphase"}},
	{ID: "fx.phaser.warmth", Path: "phaser.warmth", Source: "warmth", Scope: "global", Unit: "ratio", Min: 0, Max: 1, Default: 0, Curve: "linear", DisplayStep: 0.01},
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
