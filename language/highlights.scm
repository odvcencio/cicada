; Cicada highlight query.
;
; Every leaf in a Cicada CST receives exactly one capture. Where one token
; means different things in different places ("-" is a tie in a pattern and
; subtraction in an expression; "," lowers an octave or separates arguments),
; the parent node decides. Predicates split built-in names from user names, so
; no two patterns claim the same node. The query therefore gives the same
; result in editors that prefer the first matching pattern and in editors that
; prefer the last.
;
; Captures follow the Neovim naming scheme. Musical meaning rides on dotted
; suffixes (@constant.pitch.degree, @number.frequency, ...). An editor that
; does not know a suffix falls back to its base capture. Three enclosing-node
; captures layer style over whole notes: an accent is @markup.strong, a slide
; is @markup.italic, and a ratchet is @markup.underline.

; ---------------------------------------------------------------------------
; Layers: whole-note styling. These come first so leaf captures, which carry
; the colors, take precedence in last-match editors.

(acid_note (modifier "^")) @markup.strong
(chord_note (modifier "^")) @markup.strong
(acid_note (modifier "~")) @markup.italic
(acid_note (modifier (ratchet))) @markup.underline
(drum_hit (accent_hit)) @markup.strong
(drum_hit (ratchet)) @markup.underline

; ---------------------------------------------------------------------------
; Source header: edition is selected by the project manifest; the optional source
; marker is highlighted when present. Title, tempo, key, seed and meter are declarations.

"cicada" @keyword.directive
(source_file (integer) @number.version)

[
  "title"
  "tempo"
  "key"
  "seed"
  "meter"
] @keyword

; A meter is a fraction of beats and a note value, with optional beat groups.
(meter_decl meter: (fraction) @number.fraction)
(meter_decl groups: (beat_groups) @number)

(title_decl (string) @markup.heading)

; The key root is a pitch class. The scale decides what the degrees 1-7 mean,
; so it reads as the type of every degree in the score.
(key_decl root: (key_root) @constant.pitch.root)
((key_decl scale: (identifier) @type.builtin)
  (#any-of? @type.builtin "minor" "major" "dorian" "phrygian" "harmonic" "pent" "mixo" "blues" "lydian" "locrian" "melodic" "majpent"))
((key_decl scale: (identifier) @type)
  (#not-any-of? @type "minor" "major" "dorian" "phrygian" "harmonic" "pent" "mixo" "blues" "lydian" "locrian" "melodic" "majpent"))

(seed_decl (integer) @number.seed)

; ---------------------------------------------------------------------------
; Instruments: typed parameters, one voice, ordered lets, one out.

"instrument" @keyword.type
"octave" @keyword
"param" @keyword
"voice" @keyword.function
"let" @keyword
"out" @keyword.return

(instrument_decl name: (identifier) @type.definition)
(instrument_octave value: (integer) @number)
(instrument_glide "glide" @keyword)
(instrument_vibrato ["vibrato" "vibrato_rate" "vibrato_delay"] @attribute)
(instrument_param name: (identifier) @variable.parameter)
(instrument_param unit: (identifier) @type.builtin)
(voice_decl mode: (identifier) @keyword.modifier)
(let_stmt name: (identifier) @variable)

; Built-in voice inputs. Parameter and let references are refined by
; locals.scm, which gives each reference the capture of its definition.
((expression (identifier) @variable.builtin)
  (#any-of? @variable.builtin "pitch" "gate" "velocity" "sample_rate" "pitch_bend" "pressure" "timbre"))
((expression (identifier) @variable)
  (#not-any-of? @variable "pitch" "gate" "velocity" "sample_rate" "pitch_bend" "pressure" "timbre"))

; Graph primitives.
((call_expr function: (identifier) @function.builtin)
  (#any-of? @function.builtin
    "saw" "square" "sine" "noise" "env" "adsr" "pulse" "svf" "ladder" "diode"
    "lowpass" "highpass" "mix" "tanh" "exp2" "clamp" "pm" "ddsp" "neural_amp" "delay" "comb"))
((call_expr function: (identifier) @function.call)
  (#not-any-of? @function.call
    "saw" "square" "sine" "noise" "env" "adsr" "pulse" "svf" "ladder" "diode"
    "lowpass" "highpass" "mix" "tanh" "exp2" "clamp" "pm" "ddsp" "neural_amp" "delay" "comb"))

(expression ["+" "-" "*" "/"] @operator)
("->" @operator)
(call_expr "," @punctuation.delimiter)

; Portable MIDI ports and score mappings.
(midi_decl "midi" @keyword)
(midi_port "port" @keyword name: (identifier) @variable.parameter)
(midi_track "ch" @keyword)
(midi_track port: (identifier) @variable.parameter)
(midi_track channel: (integer) @number)
(midi_track target: (identifier) @variable.member)
(midi_cc "cc" @keyword)
(midi_cc port: (identifier) @variable.parameter)
(midi_cc number: (integer) @number)
(midi_cc "ch" @keyword channel: (integer) @number)
(midi_cc ".." @operator)
(midi_cc "takeover" @keyword takeover: (identifier) @keyword.modifier)
(midi_note "note" @keyword)
(midi_note port: (identifier) @variable.parameter)
(midi_note "ch" @keyword channel: (integer) @number)
(midi_note number: (integer) @number)
(midi_note ["play" "stop" "launch" "stop-track" "launch-slot"] @keyword)
(midi_note scene: (identifier) @label)
(midi_note track: (identifier) @variable.member)
(midi_note pattern: (identifier) @label)
(midi_note pattern: (qualified_name) @label)
(midi_note "mode" @keyword mode: (identifier) @keyword.modifier)

; ---------------------------------------------------------------------------
; Tracks and effects: `track <name> <voice> { key = value }`.

"track" @keyword
"fx" @keyword.type
"bus" @keyword
"master" @keyword
"export" @keyword
"send" @keyword
"pre" @keyword.modifier
"insert" @keyword

(fx_decl kind: (identifier) @type.builtin)
(bus_decl name: (identifier) @type.definition)
(export_decl name: (identifier) @label)
(send_decl to: (identifier) @variable.member)
(insert_chain first: (identifier) @variable.member)
(insert_chain next: (identifier) @variable.member)

(track_decl name: (identifier) @variable.member)
((track_decl kind: (identifier) @type.builtin)
  (#any-of? @type.builtin "acid" "drums" "audio"))
((track_decl kind: (identifier) @type)
  (#not-any-of? @type "acid" "drums" "audio"))
(fx_decl name: (identifier) @type.definition)

; Authored kits bind lanes to instrument code, built-in voices, or modeled pieces.
"kit" @keyword.type
"builtin" @keyword.builtin
"model" @keyword.builtin
(kit_decl name: (identifier) @type.definition)
(kit_binding lane: (identifier) @tag.builtin)
(kit_target instrument: (identifier) @type)
(kit_target voice: (identifier) @tag.builtin)
(kit_target sampler: (identifier) @type)
(kit_target pitch: (sampler_pitch) @number)
(kit_target "." @punctuation.delimiter)

(param_decl name: (identifier) @property)
((value (identifier) @boolean)
  (#any-of? @boolean "on" "off" "true" "false"))
((value (identifier) @constant)
  (#not-any-of? @constant "on" "off" "true" "false"))
(value (string) @string)
(value (fraction) @number.fraction)

; ---------------------------------------------------------------------------
; Phrases and patterns. A phrase is a macro: `use` splices its steps into a
; pattern before scheduling.

"phrase" @keyword.directive.define
"pattern" @keyword.function
"use" @keyword.import
"transpose" @attribute.builtin
(phrase_use "+" @operator.transpose)

[
  "acid"
  "notes"
  "drums"
] @type.builtin

(phrase_decl name: (identifier) @function.macro)
(acid_pattern name: (identifier) @function)
(note_pattern name: (identifier) @function)
(drum_pattern name: (identifier) @function)
(pattern_attr name: (identifier) @attribute)
(pattern_attr value: (fraction) @number.fraction)
(pattern_attr value: (identifier) @constant)
(live_record value: (fraction) @number.fraction)

(expression_row_label) @attribute.builtin
(expression_row name: (identifier) @attribute)
(expression_cell "." @punctuation.special)
((expression_number) @number.cents (#match? @number.cents "ct$"))
((expression_number) @number.float (#not-match? @number.float "ct$"))

(phrase_use name: (identifier) @function.macro)
(phrase_use "*" @operator.repeat)
(phrase_use repeat: (integer) @number.repeat)

; ---------------------------------------------------------------------------
; Steps: rests, ties, bar lines, pitches, and their modifiers.

(acid_step "." @punctuation.special.rest)
(acid_step "-" @punctuation.special.tie)
(acid_step "|" @punctuation.delimiter.bar)

(degree) @constant.pitch.degree
(letter_pitch) @constant.pitch.letter
(octave_shift "'" @operator.octave.up)
(octave_shift "," @operator.octave.down)

(modifier "^" @operator.accent)
(modifier "~" @operator.slide)
(ratchet "*" @operator.ratchet)
(ratchet (integer) @number.ratchet)
(probability "%" @operator.probability)
(probability "?" @operator.probability)
(probability (integer) @number.probability)

; ---------------------------------------------------------------------------
; Drum grids: one `lane: hits` row per voice.

((drum_lane name: (drum_lane_label) @tag.builtin)
  (#any-of? @tag.builtin "bd:" "sd:" "ch:" "oh:" "cp:" "rs:" "lt:" "mt:" "ht:" "cb:" "cy:"))
((drum_lane name: (drum_lane_label) @tag)
  (#not-any-of? @tag "bd:" "sd:" "ch:" "oh:" "cp:" "rs:" "lt:" "mt:" "ht:" "cb:" "cy:"))

((drum_lane name: (identifier) @tag.builtin)
  (#any-of? @tag.builtin "bd" "sd" "ch" "oh" "cp" "rs" "lt" "mt" "ht" "cb" "cy"))
((drum_lane name: (identifier) @tag)
  (#not-any-of? @tag "bd" "sd" "ch" "oh" "cp" "rs" "lt" "mt" "ht" "cb" "cy"))

(drum_lane "|" @punctuation.delimiter.bar)
(drum_hit "." @punctuation.special.rest)
(hit) @constant.hit
(accent_hit) @constant.hit.accent
(velocity_hit) @constant.hit.velocity

; ---------------------------------------------------------------------------
; Arrangement: scenes bind patterns to tracks; the song plays scenes for bars.

"scene" @keyword
"song" @keyword

(scene_decl name: (identifier) @label)
(scene_assignment target: (scene_target (identifier) @variable.member))
(parameter_path) @property.parameter_path
((scene_assignment value: (scene_value (identifier) @constant.builtin))
  (#any-of? @constant.builtin "off" "keep"))
; Edition 1 can still have a pattern named `stop`. Use a neutral capture until
; semantic highlighting can distinguish that legacy reference from the verb.
((scene_assignment value: (scene_value (identifier) @constant))
  (#eq? @constant "stop"))
((scene_assignment value: (scene_value (identifier) @function))
  (#not-any-of? @function "off" "keep" "stop"))

; A scene value can be a synced delay division such as `delay.time = 1/8`.
(scene_value (fraction) @number.fraction)

(song_entry scene: (identifier) @label)
(song_entry "*" @operator.repeat)
(song_entry bars: (integer) @number.bars)

; ---------------------------------------------------------------------------
; Numbers carry their unit: 620Hz, 380ms, 3s, -6dB, 50%.

((number) @number.frequency (#match? @number.frequency "[Hh]z$"))
((number) @number.cents (#match? @number.cents "ct$"))
((number) @number.duration (#match? @number.duration "[0-9]m?s$"))
((number) @number.decibel (#match? @number.decibel "(db|dB)$"))
((number) @number.loudness (#match? @number.loudness "(LU|LUFS)$"))
((number) @number.true_peak (#match? @number.true_peak "dBTP$"))
((number) @number.percent (#match? @number.percent "%$"))
((number) @number.float (#match? @number.float "^-?[0-9]+\\.[0-9]+$"))
((number) @number (#match? @number "^-?[0-9]+$"))

; ---------------------------------------------------------------------------
; Punctuation and comments.

"=" @operator
[":" ";"] @punctuation.delimiter
["{" "}" "(" ")" "[" "]"] @punctuation.bracket

(comment) @comment

["asset" "clip" "sampler"] @keyword.type
(asset_decl name: (identifier) @type.definition)
(asset_decl path: (string) @string.special.path)
(clip_decl name: (identifier) @function)
(clip_decl asset: (identifier) @type)
(sampler_decl name: (identifier) @type.definition)
((number) @number.frames (#match? @number.frames "frames$"))

; Live host controls.
["live" "land" "count_in" "record" "macro" "smooth" "curve" "layers" "attack" "release" "state" "stinger" "transition" "quantize" "crossfade"] @keyword
(live_land value: (identifier) @constant.builtin)
(bar_count) @number.bars
(live_macro name: (identifier) @variable.parameter)
(live_macro_map name: (identifier) @variable.parameter)
(live_macro_map curve: (identifier) @attribute)
(live_macro_map ".." @operator)
(live_layers macro: (identifier) @variable.parameter)
(live_layer track: (identifier) @variable.member)
">=" @operator

"import" @keyword.directive
(import_decl path: (string) @string)

(qualified_name (identifier) @property.parameter_path)
(qualified_name "." @punctuation.delimiter)

(live_state name: (identifier) @variable.parameter)
(live_state scene: (identifier) @label)
(live_stinger name: (identifier) @variable.parameter)
(live_stinger track: (identifier) @variable.member)
(live_stinger pattern: (identifier) @label)
(live_stinger quantize: (identifier) @constant.builtin)
(live_transition from: (identifier) @variable.parameter)
(live_transition to: (identifier) @variable.parameter)
(live_transition quantize: (identifier) @constant.builtin)
(live_stinger "." @punctuation.delimiter)

(chain_decl "chain" @attribute)
(chain_decl (identifier) @function)

(automate_decl "automate" @keyword)
(automation_recall "recall" @keyword)
(automation_point shape: (identifier) @attribute)

(velocity_row "velocity" @attribute)
(velocity_row "." @punctuation.special.rest)
"preset" @keyword.type
(preset_decl name: (identifier) @type.definition)
["arrange" "place" "marker"] @keyword
(place_decl name: (identifier) @function)
(place_decl track: (identifier) @variable.member)
(place_decl content: (identifier) @function.call)
(marker_decl name: (identifier) @constant)
(musical_position) @number.position
(tick_count) @number.ticks

(performance_pattern name: (identifier) @function)
(performance_pattern "performance" @type.builtin)
(performed_note "note" @keyword)
(performed_note ["at" "length" "velocity"] @attribute)
(performed_note "group" @attribute)
(performed_note group: (identifier) @variable)
(performed_note "articulation" @attribute)
(performed_note articulation: (identifier) @variable)
(performed_group "gesture-group" @keyword)
(performed_group name: (identifier) @variable)

(performed_note pitch: (integer) @number)
(performed_note velocity: (integer) @number)
(performed_expression "gesture" @keyword)
(performed_expression ["at" "bend" "pressure" "timbre" "vibrato" "rate"] @attribute)

; Modulators: sources, drawn contours and routes.
["lfo" "envelope" "sway" "contour"] @keyword.type
"mod" @keyword
(lfo_decl name: (identifier) @type.definition)
(envelope_decl name: (identifier) @type.definition)
(sway_decl name: (identifier) @type.definition)
(contour_decl name: (identifier) @type.definition)
(contour_position) @number.position
(contour_point shape: (identifier) @attribute)
(mod_decl source: (identifier) @type)
(mod_decl source: (qualified_name) @type)
(mod_decl mode: (identifier) @attribute)
