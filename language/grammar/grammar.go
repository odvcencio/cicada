// Package grammar defines the Cicada grammar in the grammargen Go DSL. It is
// the source of notation/cicada.bin: run `go generate ./notation` after a
// change, and `make grammar-check` to verify the blob and the editor queries.
//
// Only the generator and tests import this package. The parser loads the
// generated blob, so programs that parse scores do not link grammargen.
//
//go:generate go run ../../cmd/cicada-ebnf -o ../../docs/spec/appendix.ebnf
package grammar

import "github.com/odvcencio/gotreesitter/grammargen"

// The DSL reads like tree-sitter's grammar.js.
var (
	seq      = grammargen.Seq
	choice   = grammargen.Choice
	repeat   = grammargen.Repeat
	optional = grammargen.Optional
	str      = grammargen.Str
	sym      = grammargen.Sym
	pat      = grammargen.Pat
	field    = grammargen.Field
	token    = grammargen.Token
	prec     = grammargen.Prec
	precLeft = grammargen.PrecLeft
)

// Cicada returns the grammar for Cicada 1 scores. Rule order fixes symbol
// ids, so reordering rules changes the generated blob.
func Cicada() *grammargen.Grammar {
	g := grammargen.NewGrammar("cicada")

	// The legacy version directive is optional; a project manifest can own the edition.
	g.Define("source_file", seq(optional(seq(str("cicada"), sym("integer"))), repeat(sym("_declaration"))))
	g.Define("_declaration", choice(
		sym("import_decl"), sym("title_decl"), sym("tempo_decl"), sym("key_decl"), sym("seed_decl"),
		sym("instrument_decl"), sym("preset_decl"), sym("kit_decl"), sym("track_decl"), sym("phrase_decl"),
		sym("acid_pattern"), sym("note_pattern"), sym("drum_pattern"), sym("performance_pattern"),
		sym("automate_decl"), sym("scene_decl"), sym("song_decl"), sym("fx_decl"), sym("bus_decl"),
		sym("master_decl"), sym("export_decl"), sym("arrange_decl"), sym("asset_decl"), sym("clip_decl"), sym("sampler_decl"), sym("live_decl"),
		sym("lfo_decl"), sym("envelope_decl"), sym("sway_decl"), sym("contour_decl"), sym("mod_decl"),
		sym("midi_decl"), sym("meter_decl"),
	))

	g.Define("automate_decl", seq(str("automate"), field("path", sym("parameter_path")), str("{"), repeat(choice(sym("automation_point"), sym("automation_recall"))), str("}")))
	g.Define("automation_point", seq(field("at", sym("musical_position")), field("value", choice(sym("number"), sym("identifier"))), optional(seq(field("shape", sym("identifier")), optional(field("curve", sym("number")))))))
	g.Define("musical_position", token(pat(`@[0-9]+\.[0-9]+\.[0-9]+`)))

	// Edition-2 audio declarations share typed key/value bodies.
	g.Define("asset_decl", seq(str("asset"), field("name", sym("_name")), field("path", sym("string")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("clip_decl", seq(str("clip"), field("name", sym("_name")), field("asset", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("sampler_decl", seq(str("sampler"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))

	// Header: `title "Night circuit"`, `tempo 138`, `key a minor`, `seed 4242`.
	g.Define("title_decl", seq(str("title"), sym("string")))
	g.Define("tempo_decl", seq(str("tempo"), sym("number")))
	g.Define("key_decl", seq(str("key"), field("root", sym("key_root")), field("scale", sym("identifier"))))
	g.Define("seed_decl", seq(str("seed"), sym("integer")))

	// `track <name> <voice> { key = value }` binds a name to the built-in acid
	// or drums voice, experimental guitar (edition 2 with experimental = on),
	// or to a declared instrument. No new syntax is needed for guitar controls.
	g.Define("track_decl", seq(
		str("track"), field("name", sym("_name")), field("kind", sym("_name")),
		str("{"), repeat(choice(sym("mix_setting"), sym("chain_decl"))), str("}"),
	))

	g.Define("chain_decl", seq(str("chain"), str("="), repeat(sym("_name"))))

	// An instrument declares typed parameters and one voice. The voice binds
	// ordered lets and ends with the audio it outputs.
	g.Define("instrument_decl", seq(
		str("instrument"), field("name", sym("_name")),
		str("{"), optional(sym("instrument_octave")), repeat(choice(sym("instrument_param"), sym("instrument_glide"), sym("instrument_vibrato"))), sym("voice_decl"), str("}"),
	))
	g.Define("instrument_octave", seq(str("octave"), str("="), field("value", sym("integer")), optional(str(";"))))
	g.Define("instrument_glide", seq(str("glide"), str("="), field("value", sym("number")), optional(str(";"))))
	g.Define("instrument_vibrato", seq(field("name", choice(str("vibrato"), str("vibrato_rate"), str("vibrato_delay"))), str("="), field("value", sym("number")), optional(str(";"))))
	// A kit binds drum lanes to instruments, built-in voices, or modeled pieces.
	g.Define("kit_decl", seq(
		str("kit"), field("name", sym("_name")),
		str("{"), repeat(sym("kit_binding")), str("}"),
	))
	g.Define("kit_binding", seq(
		field("lane", sym("identifier")), str("="), field("target", sym("kit_target")), optional(str(";")),
	))
	g.Define("kit_target", choice(
		field("instrument", sym("_name")),
		seq(str("builtin"), str("."), field("voice", sym("identifier"))),
		seq(str("model"), str("."), field("voice", sym("identifier"))),
		// <sampler>.<pitch> with a sharp, such as shells.c#2. Natural and flat
		// pitches such as shells.d2 and shells.eb2 already read as a qualified
		// name, so the token leaves names such as tone.bb808 to identifiers.
		seq(field("sampler", sym("identifier")), str("."), field("pitch", sym("sampler_pitch"))),
	))
	g.Define("sampler_pitch", token(prec(3, pat(`[a-g]#[0-9]`))))
	g.Define("instrument_param", seq(
		str("param"), field("name", sym("identifier")), optional(seq(str(":"), field("unit", sym("identifier")))),
		str("="), field("default", sym("number")), optional(str(";")),
	))
	g.Define("voice_decl", seq(
		str("voice"), field("mode", sym("identifier")),
		str("{"), repeat(sym("let_stmt")), sym("out_stmt"), str("}"),
	))
	g.Define("let_stmt", seq(str("let"), field("name", sym("identifier")), str("="), field("value", sym("expression")), optional(str(";"))))
	g.Define("out_stmt", seq(str("out"), str("="), field("value", sym("expression")), optional(str(";"))))
	g.Define("expression", choice(
		precLeft(1, seq(field("left", sym("expression")), choice(str("+"), str("-")), field("right", sym("expression")))),
		precLeft(2, seq(field("left", sym("expression")), choice(str("*"), str("/")), field("right", sym("expression")))),
		sym("call_expr"),
		sym("number"),
		sym("identifier"),
		seq(str("("), sym("expression"), str(")")),
	))
	// Functions remain identifiers: typing checks delay(audio, ms) and
	// comb(audio, ms, unit, unit), pm(hz, audio, unit), and unit / Hz yields ms.
	g.Define("call_expr", seq(
		field("function", sym("identifier")), str("("),
		optional(seq(grammargen.CommaSep1(sym("expression")), optional(str(",")))),
		str(")"),
	))

	// Parameters of tracks and effects. Mixer routing has its own typed source
	// forms; unsupported routes still parse so validation can name the exact
	// construct instead of reporting a syntax error.
	g.Define("param_decl", seq(field("name", sym("identifier")), str("="), field("value", sym("value"))))
	g.Define("send_decl", seq(str("send"), field("to", sym("_name")), str("="), field("level", sym("number")), optional(field("tap", str("pre")))))
	g.Define("mix_setting", choice(sym("send_decl"), sym("param_decl")))
	g.Define("fx_decl", seq(str("fx"), field("name", sym("_name")), optional(field("kind", sym("_name"))), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("bus_decl", seq(str("bus"), field("name", sym("_name")), str("{"), repeat(sym("mix_setting")), str("}")))
	g.Define("master_decl", seq(str("master"), str("{"), repeat(sym("mix_setting")), str("}")))
	g.Define("export_decl", seq(str("export"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))

	// A phrase is a named run of steps that `use` splices into a pattern
	// before scheduling, optionally repeated and transposed.
	g.Define("phrase_decl", seq(
		str("phrase"), field("name", sym("_name")), optional(str("acid")),
		str("{"), repeat(sym("acid_step")), str("}"),
	))
	g.Define("acid_pattern", seq(
		str("pattern"), field("name", sym("_name")), str("acid"), repeat(sym("pattern_attr")),
		str("{"), repeat(sym("pattern_attr")), repeat(choice(sym("acid_step"), sym("phrase_use"))), repeat(choice(sym("expression_row"), sym("velocity_row"))), str("}"),
	))
	g.Define("note_pattern", seq(
		str("pattern"), field("name", sym("_name")), optional(str("notes")), repeat(sym("pattern_attr")),
		str("{"), repeat(sym("pattern_attr")), repeat(choice(sym("acid_step"), sym("phrase_use"))), repeat(choice(sym("expression_row"), sym("velocity_row"))), str("}"),
	))
	g.Define("velocity_row", seq(str("velocity"), str(":"), repeat(choice(sym("number"), str(".")))))
	g.Define("phrase_use", seq(
		str("use"), field("name", sym("_name")),
		optional(seq(str("*"), field("repeat", sym("integer")))),
		optional(choice(
			seq(str("transpose"), str("="), field("transpose", sym("number"))),
			seq(str("+"), field("transpose", sym("number"))),
		)),
	))
	g.Define("drum_pattern", seq(
		str("pattern"), field("name", sym("_name")), str("drums"), repeat(sym("pattern_attr")),
		str("{"), repeat(sym("pattern_attr")), repeat(sym("drum_lane")), str("}"),
	))
	g.Define("pattern_attr", seq(field("name", sym("identifier")), str("="), field("value", choice(sym("number"), sym("fraction"), sym("tick_count"), sym("_signed_tick_count"), sym("identifier")))))

	// Expression rows follow the melodic cells. Joined labels delimit rows
	// even when semicolons and newlines are omitted.
	g.Define("expression_row", seq(
		choice(field("name", sym("expression_row_label")), seq(field("name", sym("identifier")), str(":"))),
		repeat(sym("expression_cell")), optional(str(";")),
	))
	g.Define("expression_row_label", token(prec(3, pat(`(bend|vibrato|pressure|timbre):`))))
	g.Define("expression_cell", choice(str("."), sym("expression_number")))
	g.Define("expression_number", token(pat(`[+-]?[0-9]+(\.[0-9]+)?(ct)?`)))

	// A step is a rest, a tie, a bar line (which takes no time), or a note.
	// A note is a scale degree or a letter pitch, then octave marks, then
	// modifiers: accent ^, slide ~, ratchet *n, and chance ?n (%n is legacy).
	g.Define("acid_step", choice(str("."), str("-"), str("|"), sym("acid_note"), sym("chord_note")))
	g.Define("acid_note", seq(field("pitch", sym("pitch")), repeat(sym("octave_shift")), repeat(sym("modifier"))))
	g.Define("pitch", choice(sym("degree"), sym("letter_pitch")))
	g.Define("degree", token(pat(`[1-7][#b]?`)))
	g.Define("letter_pitch", token(pat(`[a-g][#b]?[0-6]?`)))
	g.Define("octave_shift", choice(str("'"), str(",")))
	g.Define("modifier", choice(str("^"), str("~"), sym("ratchet"), sym("probability")))

	// Joined labels outrank adjacent hit tokens when semicolons are omitted.
	// The identifier form keeps legacy whitespace and comments before the colon.
	g.Define("drum_lane", seq(
		choice(field("name", sym("drum_lane_label")), seq(field("name", sym("identifier")), str(":"))),
		repeat(choice(sym("drum_hit"), str("|"))), optional(str(";")),
	))
	g.Define("drum_lane_label", token(prec(3, pat(`[a-z][a-z0-9_-]*:`))))
	g.Define("drum_hit", seq(choice(str("."), sym("hit"), sym("accent_hit"), sym("velocity_hit")), optional(sym("ratchet")), optional(sym("probability"))))
	// A hit also admits x1-x9 so keyword extraction never claims it. A keyword
	// in a drum row would bring the identifier word token with it and swallow
	// rows like xx.. whole. Hits outrank identifiers, and velocity_hit wins
	// x1-x9 by lexical precedence. Joined labels outrank both forms.
	g.Define("hit", token(prec(1, pat(`x[1-9]?`))))
	g.Define("accent_hit", token(pat(`X`)))
	g.Define("velocity_hit", token(prec(2, pat(`x[1-9]`))))
	g.Define("ratchet", seq(str("*"), sym("integer")))
	g.Define("probability", seq(choice(str("?"), str("%")), sym("integer")))

	// Scenes bind patterns to tracks, and also allow dotted parameter paths.
	// Undotted identifiers keep their edition-1 binding meaning.
	g.Define("scene_decl", seq(str("scene"), field("name", sym("_name")), str("{"), repeat(sym("scene_assignment")), str("}")))
	g.Define("scene_assignment", seq(field("target", sym("scene_target")), str("="), field("value", sym("scene_value"))))
	g.Define("scene_target", choice(sym("parameter_path"), sym("identifier")))
	g.Define("scene_value", choice(sym("number"), sym("_name"), sym("string"), sym("fraction")))
	g.Define("parameter_path", token(prec(3, pat(`[a-z_][a-z0-9_-]*(\.[a-z_][a-z0-9_-]*)+`))))
	g.Define("song_decl", seq(str("song"), str("{"), repeat(sym("song_entry")), str("}")))
	g.Define("song_entry", seq(field("scene", sym("identifier")), optional(seq(str("*"), field("bars", sym("integer"))))))

	// Literals. A number carries its unit; a fraction is a note division such
	// as 1/8, 1/8T (triplet), or 1/8. (dotted), lexed as one token so the
	// longest match beats a plain number.
	g.Define("value", choice(sym("musical_position"), sym("bar_count"), sym("tick_count"), sym("number"), sym("insert_chain"), sym("_name"), sym("string"), sym("fraction")))
	g.Define("insert_chain", seq(field("first", sym("_name")), repeat(seq(str("->"), field("next", sym("_name"))))))
	g.Define("fraction", token(pat(`[0-9]+\/[0-9]+[tT.]?`)))
	g.Define("number", token(pat(`-?[0-9]+(\.[0-9]+)?(frames|LUFS|dBTP|LU|khz|kHz|hz|Hz|ms|s|db|dB|ct|%)?`)))
	g.Define("integer", token(pat(`[0-9]+`)))
	g.Define("key_root", token(pat(`[a-g][#b]?`)))
	g.Define("string", token(pat(`"([^"\\]|\\.)*"`)))
	g.Define("identifier", token(pat(`[a-z_][a-z0-9_-]*`)))
	g.Define("_name", choice(sym("identifier"), sym("qualified_name")))
	g.Define("qualified_name", seq(sym("identifier"), str("."), sym("identifier"), repeat(seq(str("."), sym("identifier")))))
	g.Define("preset_decl", seq(str("preset"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("import_decl", seq(str("import"), field("path", sym("string"))))
	g.Define("comment", token(pat(`\/\/[^\n]*`)))

	// Live controls use ordinary numbers so unit and range errors get semantic diagnostics.
	g.Define("live_decl", seq(str("live"), str("{"), repeat(choice(sym("live_land"), sym("live_phrase"), sym("live_count_in"), sym("live_record"), sym("live_macro"), sym("live_macro_map"), sym("live_layers"), sym("live_state"), sym("live_stinger"), sym("live_transition"))), str("}")))
	g.Define("live_land", seq(str("land"), str("="), field("value", choice(sym("identifier"), sym("bar_count"))), optional(str(";"))))
	g.Define("live_phrase", seq(str("phrase"), str("="), field("value", sym("bar_count")), optional(str(";"))))
	g.Define("live_count_in", seq(str("count_in"), str("="), field("value", sym("bar_count")), optional(str(";"))))
	g.Define("live_record", seq(str("record"), str("="), field("value", sym("fraction")), optional(str(";"))))
	g.Define("live_macro", seq(str("macro"), field("name", sym("identifier")), str("="), field("value", sym("number")), optional(seq(str("smooth"), field("smooth", sym("number")))), optional(str(";"))))
	g.Define("live_macro_map", seq(str("macro"), field("name", sym("identifier")), str("->"), field("target", sym("parameter_path")), field("min", sym("number")), str(".."), field("max", sym("number")), optional(seq(str("curve"), field("curve", sym("identifier")))), optional(seq(str("smooth"), field("smooth", sym("number")))), optional(str(";"))))
	g.Define("live_layers", seq(str("layers"), field("macro", sym("identifier")), str("{"), repeat(choice(sym("live_layer"), sym("live_attack"), sym("live_release"))), str("}")))
	g.Define("live_layer", seq(field("track", sym("identifier")), str(">="), field("value", sym("number")), optional(str(";"))))
	g.Define("live_attack", seq(str("attack"), field("value", sym("bar_count")), optional(str(";"))))
	g.Define("live_release", seq(str("release"), field("value", sym("bar_count")), optional(str(";"))))
	g.Define("bar_count", token(pat(`-?[0-9]+(\.[0-9]+)?bars?`)))

	g.Define("chord_note", seq(str("["), repeat(sym("chord_pitch")), str("]"), repeat(sym("modifier"))))
	g.Define("chord_pitch", seq(sym("pitch"), repeat(sym("octave_shift"))))
	g.Define("performance_pattern", seq(
		str("pattern"), field("name", sym("_name")), str("performance"), repeat(sym("pattern_attr")),
		str("{"), repeat(choice(sym("pattern_attr"), sym("performed_note"), sym("performed_group"))), str("}"),
	))
	g.Define("performed_group", seq(str("gesture-group"), field("name", sym("identifier")), str("{"), sym("performed_expression"), repeat(sym("performed_expression")), str("}")))
	g.Define("performed_note", seq(
		str("note"), field("pitch", sym("integer")),
		str("at"), str("="), field("at", sym("tick_count")),
		str("length"), str("="), field("length", sym("tick_count")),
		str("velocity"), str("="), field("velocity", sym("integer")),
		optional(seq(str("group"), str("="), field("group", sym("identifier")))),
		optional(seq(str("articulation"), str("="), field("articulation", sym("identifier")))),
		optional(choice(str(";"), seq(str("{"), sym("performed_expression"), repeat(sym("performed_expression")), str("}")))),
	))
	g.Define("performed_expression", seq(
		str("gesture"), str("at"), str("="), field("at", sym("tick_count")),
		str("bend"), str("="), field("bend", sym("expression_number")),
		str("pressure"), str("="), field("pressure", sym("expression_number")),
		str("timbre"), str("="), field("timbre", sym("expression_number")),
		optional(seq(str("vibrato"), str("="), field("vibrato", sym("expression_number")))),
		optional(seq(str("rate"), str("="), field("rate", sym("number")))), optional(str(";")),
	))

	g.SetExtras(pat(`[ \t\r\n]+`), sym("comment"))
	g.SetWord("identifier")
	g.Test("performed gates", "pattern played performance length=7680ticks { note 60 at=17ticks length=703ticks velocity=82; note 64 at=19ticks length=1201ticks velocity=105; }", "")
	g.Test("performed gestures", "pattern played performance length=3840ticks { note 60 at=17ticks length=703ticks velocity=82 { gesture at=0ticks bend=0ct pressure=0.2 timbre=0.5; gesture at=600ticks bend=123.5ct pressure=0.7 timbre=0.9 vibrato=5ct; } }", "")
	g.Test("shared gestures", "pattern played performance length=3840ticks { gesture-group touch { gesture at=0ticks bend=0ct pressure=0 timbre=0.5; gesture at=960ticks bend=200ct pressure=0.8 timbre=0.6; } note 60 at=0ticks length=480ticks velocity=100 group=touch; }", "")

	g.Test("dense drum rows", "cicada 1 pattern beat drums { bd: Xx..x1x9*2%50; }",
		"(source_file (integer) (drum_pattern (identifier) (drum_lane (drum_lane_label) (drum_hit (accent_hit)) (drum_hit (hit)) (drum_hit) (drum_hit) (drum_hit (velocity_hit)) (drum_hit (velocity_hit) (ratchet (integer)) (probability (integer))))))")
	g.Test("note divisions", "cicada 1 fx echo { time = 1/8. swing = 1/16t div = 3/4 }",
		"(source_file (integer) (fx_decl (identifier) (param_decl (identifier) (value (fraction))) (param_decl (identifier) (value (fraction))) (param_decl (identifier) (value (fraction)))))")
	g.Test("named mixer pieces", "fx hall reverb {} bus music { insert = comp } track bass acid { send hall = -9dB pre insert = grit -> drive out = sfx mute = on solo = off } master { insert = none } export release { loudness = -14LUFS true_peak = -1dBTP normalize = off }",
		"")
	g.Test("uppercase triplet", "cicada 1 fx delay { time = 1/16T }", "")
	g.Test("steps", "cicada 1 pattern p notes { 1^.5,~*2%70 - | c#3' use hook*2 transpose = -12 }",
		"(source_file (integer) (note_pattern (identifier) (acid_step (acid_note (pitch (degree)) (modifier))) (acid_step) (acid_step (acid_note (pitch (degree)) (octave_shift) (modifier) (modifier (ratchet (integer))) (modifier (probability (integer))))) (acid_step) (acid_step) (acid_step (acid_note (pitch (letter_pitch)) (octave_shift))) (phrase_use (identifier) (integer) (number))))")
	g.Test("instrument", "cicada 1 instrument i { param c: hz = 1hz; voice mono { let s = env(gate, 9ms); out = saw(pitch - c) * (s * 2); } }", "")
	g.Test("graph delays", "cicada 2 instrument i { voice mono { let s = comb(noise() * env(gate, 1ms), 1 / pitch, 0.99, 0.5); out = delay(s, 20ms); } }", "")
	g.Test("phase modulation", "cicada 2 instrument i { voice mono { let m = sine(pitch * 3.5); out = pm(pitch, m, 4 * env(gate, 260ms)); } }", "")
	g.Test("inferred instrument units", "instrument i { param cutoff = 720Hz param decay = 0.3s param level = -6dB param amount = 50% voice mono { out = saw(cutoff) * amount } }", "")
	g.Test("scene parameter paths", "scene drop { bass = bass-b bass.cutoff = 900Hz drums.bd_level = off }", "")
	g.Test("modeled kit targets", "kit acoustic { bd = model.kick ch = model.hat_closed cp = model.cross_stick }", "")
	g.Test("chance spelling", "pattern p acid { 1?70 } pattern beat drums { bd: x?50; }", "")
	g.Test("default notes", "phrase hook { 1 . } pattern p { use hook 5 . }", "")
	g.Test("SI units", "track bass acid { cutoff = 2kHz level = -6dB } instrument i { param cutoff: hz = 720Hz; voice mono { out = saw(440Hz); } }", "")
	g.Test("pattern settings inside braces", "pattern p { swing = 56% gate = 60% seed = 7 1 . } pattern beat drums { swing = 54% bd: x.; }", "")
	g.Test("line-based statements", "instrument i { param cutoff: hz = 720Hz voice mono { let osc = saw(pitch) out = osc } } kit k { bd = i ch = builtin.ch } pattern b drums { bd: x... sd: .x.. }", "")
	g.Test("short transpose", "phrase hook { 1 . } pattern p { use hook +7 }", "")
	g.Define("live_state", seq(str("state"), field("name", sym("identifier")), str("="), field("scene", sym("identifier")), optional(str(";"))))
	g.Define("live_stinger", seq(str("stinger"), field("name", sym("identifier")), str("="), field("track", sym("identifier")), str("."), field("pattern", sym("identifier")), optional(seq(str("quantize"), field("quantize", sym("identifier")))), optional(seq(str("crossfade"), field("crossfade", sym("number")))), optional(str(";"))))
	g.Define("live_transition", seq(str("transition"), field("from", sym("identifier")), str("->"), field("to", sym("identifier")), optional(seq(str("quantize"), field("quantize", sym("identifier")))), optional(seq(str("crossfade"), field("crossfade", sym("number")))), optional(str(";"))))
	g.Test("game director", "live { state explore = calm state combat = battle stinger hit = cue.hit quantize beat crossfade 10ms transition explore -> combat quantize phrase crossfade 200ms }", "")

	g.Test("live controls", "live { land = bar phrase = 8bars macro intensity = 0.3 smooth 400ms layers intensity { drums >= 0.25 attack 1bar release 3bars } }", "")
	g.Test("authored kit", "cicada 1 kit steel { bd=kick; ch=builtin.ch; }", "")

	g.Define("arrange_decl", seq(str("arrange"), str("{"), repeat(choice(sym("place_decl"), sym("marker_decl"), sym("arrangement_tempo"))), str("}")))
	g.Define("place_decl", seq(str("place"), field("name", sym("_name")), field("track", sym("_name")), field("content", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("marker_decl", seq(str("marker"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("musical_position", token(pat(`@[0-9]+\.[0-9]+\.[0-9]+`)))
	g.Define("tick_count", token(pat(`[0-9]+ticks`)))
	g.Define("_signed_tick_count", token(pat(`-[0-9]+ticks`)))
	g.Test("midi fx pattern attributes", "cicada 1 pattern lead { arp=updown arp_rate=1/16t arp_octaves=2 arp_gate=75% chord=maj7 scale_lock=dorian strum=-60ticks 1 3 5 . }", "")
	g.Test("arrangement", "cicada 2 arrange { place vox-1 vox vocal-a { at = @1.1.1 length = 2bars } marker chorus { at = @5.1.1 } }", "")
	g.Define("automation_recall", seq(str("recall"), field("at", sym("musical_position"))))
	g.Test("automation recall", "cicada 2 automate bass.level { @1.1.1 -6dB recall @3.1.1 @5.1.1 0dB smooth }", "")
	g.Define("arrangement_tempo", seq(str("tempo"), field("at", sym("musical_position")), field("value", sym("number"))))
	g.Test("arrangement tempo", "cicada 2 arrange { tempo @1.1.1 96 tempo @3.1.1 120.5 place bass bass riff { at=@1.1.1 length=4bars } }", "")

	// Modulators (spec 24, lane 1). A source is a typed key/value body; a
	// contour adds drawn breakpoints after its settings, and a route binds one
	// source to one parameter path: `mod drift -> pad.pan depth = 0.15 add`.
	// The keywords are reserved only where a declaration may start, so a
	// parameter or track still named `mod` or `lfo` keeps parsing.
	g.Define("lfo_decl", seq(str("lfo"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("envelope_decl", seq(str("envelope"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("sway_decl", seq(str("sway"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), str("}")))
	g.Define("contour_decl", seq(str("contour"), field("name", sym("_name")), str("{"), repeat(sym("param_decl")), repeat(sym("contour_point")), str("}")))
	g.Define("contour_point", seq(field("at", sym("contour_position")), field("value", sym("number")), optional(seq(field("shape", sym("identifier")), optional(field("curve", sym("number")))))))
	g.Define("contour_position", token(pat(`@[0-9]+(\.[0-9]+)?(\/[0-9]+)?`)))
	g.Define("mod_decl", seq(str("mod"), field("source", sym("_name")), str("->"), field("target", sym("parameter_path")), repeat(sym("param_decl")), optional(field("mode", sym("identifier")))))
	g.Test("modulators", "lfo drift { wave = sine rate = 8bars phase = 0 } lfo breath { wave = sine rate = 0.07Hz loop = continue } envelope duck { attack = 5ms release = 120ms source = drums } sway wander { rate = 2bars octaves = 2 } contour swell { period = 4bars @0 -1 @1/4 1 smooth @1 -1 } mod drift -> strings_pad.pan depth = 0.15 add mod wander -> pad.level depth = 1.5dB", "")
	g.Test("modulator names stay identifiers", "instrument i { param mod = 1 voice mono { out = saw(mod(a) + lfo(2Hz, sine)) } } track mod acid { envelope = on } scene s { mod = x }", "")
	// Logical ports belong to a score; host-specific device names do not.
	g.Define("midi_decl", seq(str("midi"), str("{"), repeat(choice(sym("midi_port"), sym("midi_track"), sym("midi_cc"), sym("midi_note"))), str("}")))
	g.Define("midi_port", seq(str("port"), field("name", sym("identifier")), optional(str(";"))))
	g.Define("midi_track", seq(field("port", sym("identifier")), str("ch"), field("channel", sym("integer")), str("->"), field("target", sym("identifier")), optional(str(";"))))
	g.Define("midi_cc", seq(field("port", sym("identifier")), optional(seq(str("ch"), field("channel", sym("integer")))), str("cc"), field("number", sym("integer")), str("->"), field("target", sym("parameter_path")), optional(seq(field("min", sym("number")), str(".."), field("max", sym("number")))), optional(seq(str("takeover"), str("="), field("takeover", sym("identifier")))), optional(str(";"))))
	g.Define("midi_note", seq(field("port", sym("identifier")), optional(seq(str("ch"), field("channel", sym("integer")))), str("note"), field("number", choice(sym("integer"), sym("letter_pitch"))), str("->"), field("action", choice(str("play"), str("stop"), seq(str("launch"), field("scene", sym("identifier"))), seq(str("stop-track"), field("track", sym("identifier"))), seq(str("launch-slot"), field("track", sym("identifier")), field("pattern", sym("_name"))))), optional(seq(str("mode"), str("="), field("mode", sym("identifier")))), optional(str(";"))))
	// The song's meter (time signatures phase 2): `meter 3/4`, or `meter 7/8 2+2+3`
	// with beat groups. Adding rules moved symbol IDs; nothing persists them.
	g.Define("meter_decl", seq(str("meter"), field("meter", sym("fraction")), optional(field("groups", sym("beat_groups")))))
	g.Define("beat_groups", token(pat(`[0-9]+(\+[0-9]+)*`)))
	g.Test("song meter", "cicada 2 meter 7/8 2+2+3 track meter acid {}", "")
	g.Test("portable midi", "cicada 2 midi { port keys keys ch 1 -> lead keys cc 74 -> bass.cutoff 200Hz..4kHz keys note c1 -> launch verse }", "")
	return g
}
