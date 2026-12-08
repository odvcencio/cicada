# Cicada source edition 1

This reference describes source edition 1. The complete grammar is in the [EBNF appendix](appendix.ebnf); edition-specific spelling rules are applied by validation. Numeric limits and defaults below describe edition 1. Edition 2 preserves these meanings and removes the legacy mixer aliases listed in the [edition 2 reference](edition-2.md).

## Notation conventions

**Syntax (EBNF):** A source file is `source_file`: an optional `cicada 1` header followed by zero or more declarations. Declarations use braces; whitespace and newlines separate tokens. See `source_file` and `_declaration` in the appendix.

**Meaning:** Declaration order does not affect name resolution. `//` begins a comment through the end of its line. Semicolons are optional on instrument statements, kit bindings, and drum rows. A vertical bar in a note pattern is a visual group separator; it does not add a step.

**Types and units:** Identifiers are ASCII and case-sensitive. They begin with a lowercase letter or underscore, then contain lowercase letters, digits, underscores, or hyphens. An identifier is at most 64 bytes.

**Defaults:** A loose score without a header is edition 1. A project's `cicada.mod` selects its source edition, and an explicit source header must match it. The parser accepts spaces, tabs, CR, and LF between tokens.

**Errors:** Invalid tokens or declaration forms report `CICADA-SYNTAX`. Duplicate declarations report `CICADA-DUPLICATE`; overlong names report `CICADA-LIMIT`.

**Example:**

```cicada
cicada 2
title "Night circuit"
tempo 138
key a minor
seed 4242

track drums drums { bd_tune = 55Hz }
track bass fm_bass {}

pattern beat drums {
  bd: X... ..x. X... ....
  ch: x.x. x.x. x.x. x.x.
}
pattern pulse {
  1 . 1 5
}
scene main { drums = beat bass = pulse }
song { main*8 }
```

**Edition history:** Edition 1 accepts both headered legacy scores and headerless scores. `cicada fix` can move a standalone legacy header to `cicada.mod`.

## Lexical elements

**Syntax (EBNF):** `identifier`, `string`, `integer`, `number`, `fraction`, and `comment` define the tokens. Keywords are lowercase literals. The full token rules are in the appendix.

**Meaning:** A string is double-quoted and may contain escaped characters. A fraction token represents a musical division such as `1/8`, `1/8T`, or `1/8.`. A fraction is accepted as a value; its interpretation depends on the field.

**Types and units:** Integers are decimal digits. Numbers may be signed and may carry `Hz`, `kHz`, `ms`, `s`, `dB`, or `%`. Unit spellings are case-sensitive as listed in the grammar.

**Defaults:** No separators are required between declarations beyond whitespace and braces. Formatting adds readable line breaks.

**Errors:** A malformed token or unterminated string reports `CICADA-SYNTAX`. A syntactically valid number with a wrong unit or range reports `CICADA-UNIT` or `CICADA-PARAM`.

**Example:** The source in [Notation conventions](#notation-conventions) uses identifiers, a string, integers, and a frequency literal. Add comments with `//`.

**Edition history:** Edition 1 accepts lowercase legacy unit spellings as well as the SI spellings shown in this reference. `cicada fix` normalizes recognized unit spelling.

## Source files and projects

**Syntax (EBNF):** A `.cicada` file contains one `source_file`. A project manifest is a separate `cicada.mod` file with one `project <name>` line and one `cicada 1` line; blank lines and `#` comments are allowed.

**Meaning:** The nearest `cicada.mod` supplies the project name and source edition. A loose score defaults to edition 1. Project commands such as `check` and `fmt` walk score files under the manifest. A manifest with `entry` or `source` directives compiles its listed files together; a manifest without them checks scores independently. See [multi-file projects](features.md#multi-file-projects-and-manifest-metadata).

**Types and units:** Manifest project names begin with an ASCII letter or digit and then contain letters, digits, hyphens, or underscores. Source identifiers follow the stricter lowercase rule above.

**Defaults:** `cicada new <name>` creates a project directory containing `cicada.mod` and `main.cicada`.

**Errors:** A manifest must contain exactly one valid project name and one supported `cicada` edition. Unknown or duplicate directives are rejected. Unresolved references report `CICADA-REFERENCE`. Listed source files share a namespace.

**Example:** The manifest form is `project night-circuit` followed by `cicada 1`; a matching score uses the first example on this page.

**Edition history:** Edition 1 adds the manifest while keeping loose scores and the legacy source header usable. Multi-file shared namespaces and manifest metadata are supported; see [multi-file projects](features.md#multi-file-projects-and-manifest-metadata).

## Edition directive

**Syntax (EBNF):** The optional source header is `"cicada" , integer`; the manifest directive is `cicada 1`.

**Meaning:** The source edition controls notation interpretation. It is separate from the semantic JSON format version.

**Types and units:** The only supported edition number is integer `1`.

**Defaults:** A loose source file without a header uses edition 1. A manifest must state its edition.

**Errors:** Any source or manifest edition other than 1 reports `CICADA-VERSION`.

**Example:** `cicada 1` may appear as the first declaration in a legacy score; new project files can rely on `cicada.mod`.

**Edition history:** No prior source edition is supported by this build. Edition 2 has not been implemented.

## Title declaration

**Syntax (EBNF):** `title_decl ::= "title" , string`.

**Meaning:** Sets the human-readable project title.

**Types and units:** A Unicode string.

**Defaults:** Empty when omitted.

**Errors:** More than 120 Unicode characters reports `CICADA-LIMIT`.

**Example:** `title "Night circuit"`.

**Edition history:** Available in edition 1.

## Tempo declaration

**Syntax (EBNF):** `tempo_decl ::= "tempo" , number`.

**Meaning:** Sets the quarter-note tempo for transport, sequencer, and tempo-synchronized effects.

**Types and units:** Beats per minute. The source number has no unit suffix and may have up to three decimal places.

**Defaults:** `130` BPM.

**Errors:** Values outside 20–300 BPM or with more than three decimal places report `CICADA-PARAM`.

**Example:** `tempo 138`.

**Edition history:** Available in edition 1.

## Key declaration

**Syntax (EBNF):** `key_decl ::= "key" , key_root , identifier`.

**Meaning:** Sets the root and scale used to resolve numbered scale degrees.

**Types and units:** Root is A–G with an optional sharp or flat. The scale is one of `minor`, `major`, `dorian`, `phrygian`, `harmonic`, `pent`, `mixo`, `blues`, `lydian`, `locrian`, `melodic`, or `majpent`.

**Defaults:** `key a minor`.

**Errors:** An unknown root or scale reports `CICADA-KEY`. Degrees 2 and 6 are invalid in `pent` and `blues` scales, and degrees 4 and 7 are invalid in `majpent`; each reports `CICADA-SCALE-DEGREE`.

**Example:** `key c# dorian`.

**Edition history:** Available in edition 1.

## Seed declaration

**Syntax (EBNF):** `seed_decl ::= "seed" , integer`.

**Meaning:** Sets the deterministic seed inherited by patterns without an explicit seed. It also identifies the random stream used for chance.

**Types and units:** Unsigned 32-bit integer.

**Defaults:** `0`.

**Errors:** A value above 4,294,967,295 reports `CICADA-SEED`.

**Example:** `seed 4242`.

**Edition history:** Available in edition 1.

## Instruments and voices

**Syntax (EBNF):** `instrument_decl` contains an optional `instrument_octave`, zero or more `instrument_param` declarations, and one `voice_decl`. A voice contains zero or more ordered `let_stmt` bindings and one `out_stmt`.

**Meaning:** An instrument compiles a bounded expression graph into a monophonic or eight-voice polyphonic sound source. A binding may use declared parameters, built-in inputs, and earlier bindings. The output expression must produce audio.

**Types and units:** Parameter units are `unit`, `hz`, `ms`, and `db`. Built-in inputs are `pitch` (Hz), `gate` (gate signal), `velocity` (unit value), and `sample_rate` (Hz). The graph functions are `saw`, `square`, and `sine` (Hz to audio); `pulse` (Hz and unit pulse width to audio); `noise` (no inputs to audio); `env` (gate and ms to unit); `adsr` (gate, attack ms, decay ms, unit sustain, release ms to unit); `ladder`, `diode`, and `svf` (audio, Hz cutoff, unit resonance to audio); `lowpass` and `highpass` (audio and Hz to audio); `mix` (two audio inputs and unit to audio); `tanh` (audio to audio); `exp2` (unit to unit); and `clamp` (three unit inputs to unit). Multiplying two audio signals gives audio (ring modulation), for example `noise() * sine(pitch)`; a gate cannot be multiplied. Expressions are type-checked before playback. Both `mono` and `poly` modes are implemented.

`delay(audio, ms)` and `comb(audio, ms, unit, unit)` add bounded delay lines and damped feedback loops. Unit divided by Hz produces a period in ms (`1 / pitch`). Their interpolation, memory, ranges, and diagnostics are specified in [graph delays and plucked strings](edition-2.md#graph-delays-and-plucked-strings).

`ddsp(hz, unit)` produces a neural harmonic-plus-noise voice from fundamental frequency and linear loudness. The [model reference](../../kernel/voice/ddsp/README.md) specifies its trained range, integer arithmetic, 64-frame control rate, CC0 model license, and image capability bit 7. `cicada explain graph.ddsp` describes the operation.

**Defaults:** Home octave is 2. A parameter's unit may be inferred from its default literal. Choose `voice mono` or `voice poly`. A track may override home octave from 0–6 unless its instrument declares a synthesis parameter named `octave`; in that case the track value sets the synthesis parameter and the instrument's home octave remains in effect.

**Errors:** Duplicate or reserved names report `CICADA-DUPLICATE`; unknown symbols report `CICADA-REFERENCE`; incompatible types or units report `CICADA-UNIT`. Graphs above 128 nodes or 32 stateful nodes report `CICADA-LIMIT`. Every poly track reserves eight voices within the native 256-voice project limit (32 voices for browser/WAM images), including release tails.

Graphs containing `adsr`, `pulse`, or `svf` run at twice the output sample rate and use FIR decimation. Their saw and pulse oscillators use harmonic-limited tables selected at the output sample rate; oscillators at or above 49% of that rate are silent so high additive partials cannot create unrelated pitches. Pulse output has zero DC offset. `svf` is a trapezoidal-integrator lowpass based on [Andrew Simper's linear SVF derivation](https://cytomic.com/files/dsp/SvfLinearTrapOptimised2.pdf). Cutoff clamps to 20 Hz through 45% of the output sample rate, resonance to 0–1, and pulse width to 0.02–0.98. ADSR segments clamp to 0–30 seconds, sustain to 0–1, and release begins at the envelope's current level. Existing graphs without these primitives keep their original rendering behavior.

For `ladder` and `diode`, the cutoff is the corner of each of the filter's four stages, as in an analog ladder. Without resonance the response is 3 dB down at about 0.435 times the cutoff and 12 dB down at the cutoff. With resonance the peak sits just below the cutoff (0.92 times it at resonance 0.9) and approaches it as resonance rises. Cutoff clamps to 20 Hz through 45% of the sample rate and resonance to 0–1. `lowpass` and `highpass` are 3 dB down at their cutoff. Renders made before 9 November 2026 placed the `ladder` and `diode` corner at about half this frequency, so the same score now sounds brighter through these two filters.

Poly notes have independent envelopes. When all eight voices are occupied, allocation prefers the quietest released voice, then the oldest held voice, with a 2 ms transition. Repeated pitches release their oldest held instance first. Output gain is fixed by the authored graph; it does not change with note count. Graph output is mono, with stereo positioning and effects supplied by the mixer. Opt-in polyphonic graph tracks also support authored 2–4-pitch chords in `notes` patterns; see [graph chords](../experimental-polyphony.md) for their separate allocation and input limits. Live note-take commit currently stores one pitch per step.

**Example:**

```cicada
cicada 2
instrument glassbass {
  octave = 2
  param cutoff: hz = 720Hz
  param bite = 0.65
  voice mono {
    let osc = saw(pitch)
    let shape = env(gate, 380ms)
    out = ladder(osc, cutoff, bite) * shape
  }
}
track lead glassbass { cutoff = 900Hz }
pattern lead-a { 5 . 3 . }
scene main { lead = lead-a }
song { main }
```

**Edition history:** Typed instruments and mono graphs are available in edition 1. Polyphonic voices, arbitrary DSP code, plugins, and sample assets are not implemented.

## Authored kits

**Syntax (EBNF):** `kit_decl` contains `kit_binding` entries. A target is an instrument name, `builtin.<lane>`, `model.<piece>`, or `<sampler>.<pitch>`.

**Meaning:** A kit maps drum lanes to compiled mono instruments, built-in drum recipes, or modeled acoustic kit pieces. An unbound lane is silent. Modeled pieces synthesize each strike internally, without recordings or external assets.

**Types and units:** Lane names are `bd`, `sd`, `ch`, `oh`, `cp`, `rs`, `lt`, `mt`, `ht`, `cb`, and `cy`. Each instrument binding receives that lane's trigger pitch and hit velocity.

**Defaults:** There are no implicit authored bindings.

Modeled piece names are `kick`, `snare`, `rimshot`, `cross_stick`, `tom_low`, `tom_mid`, `tom_high`, `hat_closed`, `hat_pedal`, `hat_half_open`, `hat_open`, `ride_bow`, `ride_bell`, `crash`, `splash`, `brush_tap`, and `brush_sweep`. Any source lane may select any piece. Within a kit, a hi-hat strike chokes the other hi-hat pieces, even when mapped to different source lanes. Brush pieces join no choke group: a modeled hat does not choke them, though a built-in or instrument hat on `ch` still chokes whatever sounds on `oh`. A `brush_sweep` holds while its lane's gate is held, for at most about 1.6 s times its decay control, and ends 5 ms after a live note-off; a score row has no gate end, so it holds for that long and then fades, unless an offline render ends the last bar first.

For a modeled lane, its source lane prefix selects the following track controls. For example, `bd_tune = 0.9` tunes the piece assigned to `bd`. Built-in and instrument bindings retain their existing parameter rules.

| Track control | Unit | Range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `<lane>_tune` | unitless | 0.5–2 | 1 | Resonant frequency multiplier |
| `<lane>_decay` | unitless | 0.25–2 | 1 | Natural decay multiplier |
| `<lane>_position` | unitless | 0–1 | 0.35 | Strike position from center to edge |
| `<lane>_humanize` | unitless | 0–0.1 | 0.015 | Bounded timbre, strength, and pitch variation |
| `<lane>_level` | dB | −60–+6 | −6 | Piece level |
| `<lane>_pan` | unitless | −1–1 | 0 | Piece pan |

Modeled synthesis controls are prepared with the track. Scene settings may change piece level and pan; synthesis changes require a different configured track. Humanization does not move scheduled event times. Keep interacting hi-hat pieces in the same kit, because separate tracks have separate choke groups.

### Sample-pack lanes

`<sampler>.<pitch>` binds a lane to one note of a `sampler` that loads a sample pack. A pitch is a note name with an optional `#` or `b` and one octave digit; `c4` is MIDI 60, so `d2` is 38 and `c#2` is 37. Every hit on the lane starts that note at the hit's velocity (`x1` to `x9`, `x`, `X`), so the pack's quiet layers play as ghost notes.

```text
cicada 2
sampler shells { pack = "packs/full-kit-shells/manifest.json" sha256 = "<manifest sha256>" root = c4 voices = 10 }
kit snare_kit {
  sd = shells.d2
  rs = shells.c#2
  bd = builtin.bd
}
track snare snare_kit { level = -6dB sd_level = -3dB }
pattern drop drums steps = 8 { rs: .... x8... sd: .... ..x2. }
```

- All lanes of one kit that bind the same sampler share one voice pool. The pack's own choke groups therefore work across lanes: with a closed-hat zone and an open-hat zone in one group, a closed hat cuts an open hat.
- Sampler, `model.` and `builtin.` lanes may mix in one kit. The output stays stereo.
- A one-shot zone ignores note-off. A drum row ends no gate, so one-shot packs ring to the end of their recording.
- A lane whose note no attack zone covers is refused when the kit loads. A hit softer or louder than every velocity the pack records for its note, including one that `humanize` or an accent produces, plays the nearest recorded layer; `cicada check` warns about a written one. A velocity inside the recorded range that no zone covers, written or reached under `humanize`, is a `cicada check` error and stops playback when it sounds.
- The track's mixer, inserts and sends apply as usual. A sampler lane accepts `<lane>_level` (dB, -60 to +6, default 0) and `<lane>_pan` (-1 to 1, a balance that leaves both channels at unity in the centre). It refuses `_tune`, `_decay`, `_position` and `_humanize`; the recording and the pack's envelope settings set those.
- A sampler used only by kits still loads and counts once against `--max-resident-pcm`.
- Not available yet: the browser kernel image refuses a kit with sampler lanes, and scene settings cannot change a sampler lane's level or pan.

`check` reports an unknown sampler (`CICADA-REFERENCE`), a sampler without a `pack` (`CICADA-UNSUPPORTED`), a bad pitch name (`CICADA-PARAM`), a note outside every zone of the pack, and a hit velocity that no zone covers (`CICADA-SAMPLER-ZONE`).

**Errors:** Unknown lanes or instrument targets report `CICADA-REFERENCE`; duplicate lane bindings report `CICADA-DUPLICATE`.

**Example:**

```cicada
cicada 2
instrument kick {
  param decay = 250ms
  voice mono {
    out = sine(pitch) * env(gate, decay)
  }
}
kit steel { bd = kick; ch = builtin.ch; }
track kit steel {}
pattern beat drums { bd: X... ch: x.x. }
scene main { kit = beat }
song { main*4 }
```

**Edition history:** Authored kits and the eleven built-in lane names are available in edition 1.

## Tracks and patterns

**Syntax (EBNF):** `track_decl` names a built-in voice (`drums`, `piano`, a keyboard patch such as `fm_bass`, a `model_` percussion instrument, or `acid`), an instrument, or a kit. `acid_pattern`, `note_pattern`, and `drum_pattern` define reusable patterns: `acid_pattern` is a pattern with the `acid` kind word, and `note_pattern` is any other melodic pattern. A pattern can place attributes before or inside its braces.

**Meaning:** A track owns voice and mixer settings. A scene connects a compatible pattern to a track. Note patterns may omit the `notes` kind word; the compiler infers note patterns for the piano, the keyboard patches, and custom instruments. An acid track can play note patterns or patterns with the `acid` kind word. A drum or kit track plays drum patterns.

**Types and units:** A pattern has 1–64 expanded steps. Swing is 50–75%; gate is 10–100%; note transpose is −24 to +24 semitones. Each track can use at most 16 patterns. Optional `slot = N` selects a slot from 0 through 15.

**Defaults:** Note kind is inferred when omitted. Pattern defaults are 50% swing, 55% gate, zero transpose, and the project seed. `steps = N` is an optional assertion and must equal the expanded length. `humanize = N` (0 to 32, default 0) offsets each hit's velocity by a seeded amount from -N to +N, kept within 1 to 127; it draws from the pattern seed as `?N` chance does, so every render repeats it, and it applies to drum and notes patterns, not acid patterns, and a track that uses the built-in acid voice refuses it because that voice ignores velocity. The browser kernel image refuses a pattern with `humanize`. `nudge` (any step pattern), and `swing_<lane>` and `nudge_<lane>` (drum patterns) place a part early or late and give one lane its own swing; the [Feel section of the manual](../manual/writing-music.md#feel) gives their ranges and limits, and the browser kernel image refuses them.

**Errors:** Missing or excess steps report `CICADA-LIMIT`; a mismatched explicit `steps` value or incompatible pattern kind reports `CICADA-PARAM`; unknown attributes and invalid slot values report `CICADA-PARAM`.

**Example:** `pattern pulse { swing = 54% 1 . 1 5 }` defines four steps; the main source example shows it bound to a track.

**Edition history:** Edition 1 accepts legacy kind words and header attributes. `cicada fix` removes redundant `acid` or `notes` words and moves settings inside pattern braces. See the [built-in track parameter catalog](built-in-track-parameters.md) for voice-specific names, units, ranges, and defaults.

Unknown track parameters fail semantic validation. This score has exactly one error:

```cicada-invalid CICADA-PARAM
cicada 2
track bass fm_bass { mystery = 1 }
pattern pulse { 1 }
scene main { bass = pulse }
song { main }
```

## Pitch, octaves, and degrees

**Syntax (EBNF):** `pitch` is a `degree` or `letter_pitch`, optionally followed by octave shifts and modifiers.

**Meaning:** A degree resolves against the score key. A letter pitch is absolute. Each apostrophe raises a note by one octave; each comma lowers it by one octave.

**Types and units:** Letter pitches use A–G, optional `#` or `b`, and optional octave 0–6. Numbered pitches use degree 1–7 with an optional chromatic accidental. MIDI note 60 is C4. Final pitches must remain in MIDI range 0–127.

**Defaults:** An unnumbered letter pitch uses the instrument's home octave, default 2. The built-in `piano`, keyboard patches, and `acid` also default to octave 2; the `model_` percussion instruments default to octave 4. An explicit letter octave is absolute and is not changed by the home octave.

**Errors:** An unsupported degree in a pentatonic or blues scale reports `CICADA-SCALE-DEGREE`; a resolved pitch outside MIDI range reports `CICADA-PARAM`.

**Example:** The note sequence `c#3 1' 5,` combines an absolute pitch, a raised scale degree, and a lowered degree.

**Edition history:** Available in edition 1. Source spelling is retained by the concrete syntax tree; JSON stores resolved MIDI note numbers.

## Drum rows and beats

**Syntax (EBNF):** A `drum_pattern` contains `drum_lane` rows. Each row begins with a lane and colon, then contains one hit per step. A trailing semicolon is optional.

**Meaning:** `.` is silence. `x` is a normal hit, `X` is an accented hit, and `x1`–`x9` select stepped velocities. Rows in a pattern have equal length. Unwritten lanes are silent.

**Types and units:** Hits compile to MIDI velocity values from 0–127. The built-in set has eleven lanes listed under [Authored kits](#authored-kits).

**Defaults:** `x` uses velocity 100; `X` uses velocity 127; `x1` through `x9` use 14 through 126 in increments of 14. The pattern's swing and seed defaults also apply to drum patterns.

**Errors:** Unknown lane names report `CICADA-REFERENCE`; row lengths that differ report `CICADA-PARAM`. A nonzero transpose on a drum pattern reports `CICADA-UNSUPPORTED`.

**Example:**

```cicada
cicada 2
track kit drums {}
pattern beat drums {
  bd: X...x...
  sd: ....X...
  ch: x.x.x.x.
}
scene main { kit = beat }
song { main*4 }
```

**Edition history:** Edition 1 accepts rows with or without semicolons and cells either joined or separated by whitespace. The formatter groups long rows in four-step beats.

## Accents, ties, slides, ratchets, and chance

**Syntax (EBNF):** `acid_step` accepts rest `.`, tie `-`, separator `|`, or `acid_note`. The grammar keeps these historical names for every melodic step, whichever voice plays it. A note may be followed by `^`, `~`, `*N`, and `?N`; legacy `%N` is also parsed for chance.

**Meaning:** `^` sets a note's accent flag. Among the melodic voices only `acid` reads it; a `velocity:` row sets the loudness of a note on any pitched voice. `-` extends the preceding note. `~` slides to the next playable note. `acid`, authored synths, and the guitar glide to the new pitch without retriggering the outgoing note; the piano and the keyboard patches hold the outgoing note until the next one starts. `*N` divides one step into N retriggers. `?N` gives an event an N-percent chance on each seeded pass.

**Types and units:** Ratchet count is 2–8. Written chance is 1–99%; an unmarked event has probability 100%. Modifiers apply to one note or drum hit.

**Defaults:** No accent, slide, or ratchet; probability is 100%. Ties are not hits.

**Errors:** Ratchets outside 2–8 and chances outside 1–99 report `CICADA-PARAM`. A slide followed by a rest has no effect and produces the `CICADA-SLIDE-REST` warning unless a pattern or scene switch supplies the target.

**Example:** `1^ . 3~*2?70 5` sets the accent flag on the first note and gives the third note a two-hit ratchet, slide, and 70% chance.

**Edition history:** `?N` is the current spelling. `%N` remains accepted for edition-1 compatibility; `cicada fix` rewrites `%N` to `?N`.

## SI literals and musical units

**Syntax (EBNF):** `number` accepts a number with an optional unit suffix; `fraction` accepts a note division.

**Meaning:** Frequency literals accept Hz or kHz; time literals accept ms or s; level literals accept dB. Percent literals express swing, gate, and unit values where specified. Fractions are used for tempo-synced delay divisions. A delay `time` accepts `1/32`, `1/32T`, `1/32.`, `1/16`, `1/16T`, `1/16.`, `3/16`, `1/8`, `1/8T`, `1/8.`, `1/4`, `1/4T`, `1/4.`, `3/8`, `1/2`, `1/2T`, and `1/2.`, or a free time of 1 ms to 2 s. `T` marks a triplet and a trailing `.` marks a dotted note, so `3/8` and `1/4.` are the same length, as are `3/16` and `1/8.`. The delay `pingpong` setting accepts `on` or `off`; `true` and `false` remain aliases.

**Types and units:** The semantic layer stores frequency in Hz, time in milliseconds where required by source parameters, dB in decibels, ratios as unitless values, tempo in milli-BPM, and note divisions as named rhythmic values.

**Defaults:** Unitless fields remain unitless; a suffix does not change a field's range.

**Errors:** A recognized value with an incompatible unit reports `CICADA-UNIT` or `CICADA-PARAM`. A delay division must fit the fixed four-second delay buffer at the score tempo.

**Example:** `cutoff = 2kHz`, `decay = 0.3s`, `level = -6dB`, and `swing = 56%`.

**Edition history:** The formatter emits `Hz`, `kHz`, and `dB` SI capitalization. Lowercase legacy suffixes remain accepted in edition 1.

## Scenes and actions

**Syntax (EBNF):** A `scene_decl` contains zero or more `scene_assignment` entries of the form `track = pattern`.

**Meaning:** A named pattern starts or replaces the pattern on that track. `off` stops the track. `keep` leaves that track unchanged when a scene launches. An omitted track entry also keeps its current state.

**Types and units:** The left side names a declared track. The right side names a compatible pattern or the `off`/`keep` action.

**Defaults:** An omitted track is kept. A newly started transport begins at the first song entry.

**Errors:** Duplicate assignments report `CICADA-DUPLICATE`; missing track or pattern names report `CICADA-REFERENCE`.

**Example:** `scene drop { bass = pulse drums = off }`.

**Edition history:** `stop` is accepted as the canonical stop word when no pattern named `stop` exists. `off` remains valid in edition 1; `cicada fix` rewrites it to `stop` when that spelling is unambiguous.

## Parameter paths

**Syntax (EBNF):** A `parameter_path` has the form `owner.setting` and is accepted as a scene target; see `parameter_path`, `scene_target`, and `scene_assignment` in the [EBNF appendix](appendix.ebnf). Its first part names the owner. The remaining part names a registered setting and may contain another dot, as in `bass.send.delay`.

**Meaning:** A path addresses a registered setting on a declared track, effect, or bus. Those names share one namespace. Effect paths use the declared effect name, such as `room.feedback`. Track paths use the track name, such as `bass.pan` or `beat.bd_tune`. The send paths `bass.send.delay` and `bass.send.reverb` address the send to the delay or tape return and the send to the first reverb (return slot B). A send to a later reverb (slots C to H, edition 2) has no path yet: a path such as `bass.send.room` is refused with `CICADA-UNSUPPORTED`, and that send's level is set on the track's `send` line. The delay and first reverb sends can also use their declared effect names. Two spellings of one send in a scene or automation report `CICADA-DUPLICATE` at the second. A send value is a linear gain from 0 to 1 or a level from −60 dB to 0 dB. Drum lane controls keep their flat suffixes, such as `bd_tune`.

**Types and units:** The parameter registry sets each path's type, unit, range, default, and whether it can change live. Numeric scene values use the registered unit and range; toggles and enumerations use their registered words. Track voice parameters are listed in the [built-in track parameter catalog](built-in-track-parameters.md); effect values are listed under [Named effects](#named-effects). Scene settings can target only live parameters, with one exception: the [scene tempo](#scene-tempo).

**Defaults:** Each path starts with its registry default. A track or effect block value overrides that default. A scene setting overrides the block value when that scene lands, and remains active until another scene sets the same path. For example, `bass.pan` defaults to 0, while the track block may set it to −0.2.

**Errors:** An unknown owner reports `CICADA-REFERENCE`; duplicate track, effect, or bus names report `CICADA-DUPLICATE`. An unknown setting reports `CICADA-PARAM`. A duplicate path in one scene reports `CICADA-DUPLICATE`. A wrong unit, value type, or range reports `CICADA-UNIT`. A registered but non-live setting reports `CICADA-UNSUPPORTED`.

**Example:** Set a track send and an effect through their paths:

```cicada
cicada 2
fx room delay {}
track bass fm_bass { send room = 0.2 }
pattern pulse { 1 . 1 . }
scene main {
  bass = pulse
  bass.send.delay = 0.45
  room.feedback = 0.3
}
song { main*4 }
```

Drum lane parameters use the named drum track:

```cicada
cicada 2
track beat drums {}
pattern drum-loop drums { bd: X... }
scene main { beat = drum-loop beat.bd_tune = 48Hz }
song { main }
```

Use `cicada explain score.cicada bass.pan @3.2.4` to inspect the registry default, block value, active scene value, and computed value at a song location.

**Edition history:** Parameter paths and live scene settings are edition-1 features. Named mixer paths and scene settings use `cicada.project/2`.

## Scene parameter settings

**Syntax (EBNF):** A scene assignment is `scene_target = scene_value`. The target is either a track identifier for a pattern binding or a `parameter_path` for a setting. The appendix defines the accepted number, identifier, string, and fraction value tokens.

**Meaning:** A scene applies its settings when it lands at the scene switch, together with its pattern bindings. A setting takes effect at that boundary and uses the registered live smoothing. Later scenes carry the last value forward when they omit that path; a scene changes it only by setting the same path again. `level = off` disables a track through the engine's layer mask. It is not a numeric level value.

**Types and units:** A setting must resolve to a live registry entry for its track or effect. Numeric values use that entry's unit and range. Because the engine applies scene values as float32, a non-boundary value that rounds outside the registered range reports `CICADA-PARAM`. An exact minimum or maximum that rounds outside the range moves inward by one float32 step. Toggle and enumeration settings use the registered values, and `off` is available where the entry permits it. A `delay.time` division stays synced to tempo when a scene applies it; the engine crossfades to the new delay time. `drums.level = off` turns off the whole drum track; drum lane level paths such as `drums.bd_level` address one lane.

**Defaults:** The precedence is registry default, then the track or effect block, then a scene setting. Once a scene changes a path, that value carries through following scenes until another scene sets it. An omitted setting does not restore the block value or registry default.

Seeking or restarting a song with scene settings reconstructs parameters from the authored track and effect blocks, then replays earlier scene settings. Values left by later playback or live edits do not carry backward into the reconstructed song position.

**Errors:** Duplicate settings for one path in a scene report `CICADA-DUPLICATE`. Unknown owners report `CICADA-REFERENCE`; ambiguous track/effect owners report `CICADA-REFERENCE` and a rename hint. Unknown settings report `CICADA-PARAM`; wrong values or units report `CICADA-UNIT`. A non-boundary numeric value that rounds outside its float32 range, or a synced delay division that exceeds the four-second buffer at the score tempo, reports `CICADA-PARAM`. A registered value with no engine representation reports `CICADA-UNSUPPORTED` and names its path and value. Non-live paths, except the [scene tempo](#scene-tempo), and reserved `master` paths report `CICADA-UNSUPPORTED`.

**Example:** The second scene leaves `bass.pan`, `drums.level`, and the synced delay division at the values set by the first scene:

```cicada
cicada 2
fx delay delay {}
track bass fm_bass { pan = -0.2 send delay = 0.2 }
track drums drums { level = -4dB }
pattern pulse { 1 . 1 . }
pattern beat drums { bd: X... }
scene verse {
  bass = pulse
  drums = beat
  bass.pan = 0.3
  drums.level = off
  delay.time = 1/8
}
scene chorus {
  bass = pulse
  drums = beat
}
song { verse*4 chorus*4 }
```

This invalid scene names a setting that is not in the registry:

```cicada-invalid CICADA-PARAM
cicada 2
track bass fm_bass {}
pattern riff { 1 }
scene main { bass = riff bass.not_a_setting = 0.3 }
song { main }
```

This invalid scene targets an effect setting that is registered but not live:

```cicada-invalid CICADA-UNSUPPORTED
cicada 2
fx drive drive { shape = soft }
track bass fm_bass {}
pattern riff { 1 }
scene main { bass = riff drive.shape = hard }
song { main }
```

This in-range value is rejected because it rounds below the drum tune's float32 minimum:

```cicada-invalid CICADA-PARAM
cicada 2
track beat drums {}
pattern riff drums steps=1 { sd: X }
scene main { beat=riff beat.sd_tune=0.7000000000000001 }
song { main }
```

**Edition history:** Scene parameter settings were added to edition 1 without changing pattern binding syntax. At a song scene switch they land with the scene and carry forward until overridden.


## Scene tempo

**Syntax (EBNF):** `tempo = number` inside a scene body, for example `tempo = 84`. A bare `tempo` target with a number is the scene tempo. A bare `tempo` target with a name is still a pattern binding, so a track called `tempo` keeps working: `tempo = riff` binds it, and `tempo = 84` sets the tempo.

**Meaning:** The scene sets the song tempo from its first bar. The change is a step on the bar line where the scene starts, so every bar of the scene, and of later scenes that omit `tempo`, plays at that tempo. Several short scenes with falling values make a stepped slow-down. Patterns, automation positions, song bars, and the Studio timeline are counted in ticks and bars, so they follow the new tempo without change. A synced `delay.time` division is recalculated at the new tempo, and the engine crossfades once. When one scene sets both, the tempo applies first.

**Types and units:** A plain number of beats per minute from 20 to 300. A decimal such as `96.5` is allowed; the engine rounds to the nearest thousandth of a BPM. A unit suffix reports `CICADA-UNIT`. `tempo` is not live and not automatable: `automate` and live parameter commands reject it.

**Defaults:** The tempo starts at the score's `tempo`. It carries through later scenes until a scene sets it again. Restarting the song, seeking to the first bar, and each pass of a looped song return to the score tempo. Seeking into a later bar plays at the tempo that bar would have had when played through from the start.

**Errors:** A value outside 20 to 300 reports `CICADA-UNIT`. A synced delay division must fit the four-second buffer at the slowest tempo the song reaches, the score tempo or any scene tempo; otherwise the score reports `CICADA-PARAM`. In edition 2, an `arrange` block uses its own [tempo steps](arrangement.md); retained scene tempo settings apply to live scene launches rather than the placement timeline.

**Live launches:** While a song carries scene tempos, the song owns the tempo. A scene launched by hand or by the director changes patterns and parameters but not the tempo, so playback, seeking and bar placement always agree. A song with no scene tempo lets a launched scene set it.

**Limitations:** There is no tempo automation ramp or per-scene transpose. Audio clips are not time-stretched: a clip plays at its recorded speed and ends where its source ends, whatever the tempo. Session audio recordings retain their tempo steps for count-in, selection, comping and recovery. MIDI file import accepts one tempo.

**Compatibility:** The kernel image stores a scene tempo as an ordinary scene setting (owner `0xff`, parameter ID 113, a float32 BPM value), so the image layout and version number are unchanged. Image decoders from before scene tempo reject ID 113 because they accept only live settings; use a build with this feature to load such an image. WAV files written for a song with tempo changes carry version 2 of the `cica` timing chunk, which lists each tempo step; `verify-wav` reads both versions, and a song with one tempo still writes version 1.

**Example:** The first two bars play at 120 BPM and the last two at 66 BPM. The longer [`examples/scene-tempo.cicada`](../../examples/scene-tempo.cicada) steps down four times and moves a synced delay with it:

```cicada
cicada 2
tempo 120

track bass fm_bass {}

pattern riff steps=4 { 1 . 5 . }

scene main {
  bass = riff
}

scene outro {
  bass = riff
  tempo = 66
}

song {
  main*2
  outro*2
}
```

## Songs

**Syntax (EBNF):** `song_decl` is a sequence of `song_entry` values. Each entry is a scene name with optional `*N` bar count.

**Meaning:** Entries play in order. The song repeats according to the transport's loop behavior.

**Types and units:** Each entry lasts 1–999 bars.

**Defaults:** An entry without `*N` lasts one bar.

**Errors:** Empty songs, unknown scene names, and durations outside 1–999 report `CICADA-LIMIT` or `CICADA-REFERENCE`.

**Example:** `song { intro*4 verse*8 chorus*8 }`.

**Edition history:** Available in edition 1. Editing a song's order or duration in Studio patches only the `song` declaration.

## Phrases and the generator

**Syntax (EBNF):** `phrase_decl` names a sequence of melodic steps (`acid_step` in the grammar). `phrase_use` inserts it into a note pattern with optional `*N` repetition and optional `transpose=N` or `+N`.

**Meaning:** Phrase uses expand before scheduling. The source model retains the phrase definition and use; the semantic project stores expanded notes.

**Types and units:** Repeat count is 1–64. Transpose is an integer number of semitones from −24 to +24. The expanded pattern remains within 64 steps.

**Defaults:** The `acid` word on a phrase is optional; a phrase holds the same melodic steps with or without it. A use repeats once and does not transpose. `cicada gen` defaults to 16 steps, key C, minor scale, seed 0, swing 54%, an AABA structure, and an `fm_bass` track.

**Errors:** Unknown phrase names report `CICADA-REFERENCE`; invalid repeat or transpose reports `CICADA-USE`; expansion above 64 steps reports `CICADA-EXPANSION`.

**Example:**

```cicada
cicada 2
track bass fm_bass {}
phrase hook { 1 . 1 5 }
pattern pulse { use hook*2 }
scene main { bass = pulse }
song { main*8 }
```

**Edition history:** Edition 1 accepts optional phrase kind and transpose spellings. `cicada fix` removes redundant `acid` and normalizes positive transposes to `+N`.

## Phrase generator command

**Syntax:** `cicada gen` takes flags: `--seed N --key ROOT --scale SCALE`, with optional `--root-octave`, `--steps`, density controls, `--swing`, `--gate`, `--structure`, `--voice NAME`, `--rest-downbeat`, `-o FILE`, and `--trace`.

**Meaning:** The generator creates a deterministic, parseable bass phrase from the seed and music settings, as a score with one `bass` track. The track plays the voice named by `--voice`: `fm_bass` by default, or another keyboard patch, `piano`, or `acid`. The voice changes only the track line; the notes and the trace are the same for every voice. Accents (`^`) and slides (`~`) are written for every voice, but only `acid` reads the accent flag, so `--accent-density` and `--slide-density` matter most there. It writes source to stdout unless `-o` names a new output file. A trace writes the random draw log as JSON to stdout.

**Types and units:** The generator seed is unsigned 64-bit. Key roots are C–B with sharps; scales are the eight edition-1 scales. A voice is `acid`, `piano`, or one of the 21 keyboard patches; the `model_` percussion instruments are refused because their home octave is 4, two octaves above the generator's notes. Effective step counts are 8, 16, 32, or 64. Density, accent density, slide density, and octave-jump density are 0–1. Swing is 50–75% to two decimal places; gate is 10–100%. Structures are A, AABA, ABAB, ABAC, and AAAB. Root octave is 1–4.

**Defaults:** Seed 0, key C minor, root octave 2, 16 steps, density 0.6, accent density 0.5, slide density 0.4, octave-jump density 0.3, swing 54%, gate 55%, AABA structure, and the `fm_bass` voice. The emitted score's project seed is stored as a 32-bit value.

**Errors:** Invalid keys, scales, structures, steps, ranges, or non-finite density values fail. An unknown voice reports `CICADA-PARAM`. `--trace` requires `-o` so the source and JSON trace have separate outputs.

**Example:**

```sh
cicada gen --seed 4242 --key a --scale minor --trace -o generated.cicada
```

**Edition history:** The generator emits edition-2 source (`cicada 2`) and runs before the audio callback. Its output is parsed and compiled by the same project pipeline as authored scores. `--voice acid` writes an `acid` track, as builds before `--voice` always did. One repair changed for every voice: when a rotated bar would begin with a rest, the bar now starts on the root pitch instead of three octaves below it. So `--structure abac` output for the same seed can differ from earlier builds, as can Studio's rotate and evolve results. `cicada gen` writes the same bars as before for the other four structures, and the 24 fixtures in `examples/gen` are unchanged.

## Named effects

**Syntax (EBNF):** `fx <name> <kind> { settings }` declares an effect instance. The edition-1 shorthand `fx <kind> { settings }` keeps the kind as its name. Effect names share the namespace with tracks and buses.

**Meaning:** A track insert accepts an ordered chain of up to eight distinct effect names: drive, EQ, compression, and de-essing. Each track owns independent processor state even when tracks reference the same declaration. One delay or tape return is supported; an edition-2 score can declare up to seven reverb returns, the first in return slot B and the others in slots C to H ([reverb returns](../audio/mix-chain.md#reverb-returns)). A named send to a delay or reverb creates that effect return and feeds the music bus. A compressor can run on a track, the music bus, or master. Track and master compressors detect their own input; external `sidechain` remains available on the music bus. The built-in master limiter always stays last.

**Types and units:** Effect parameters keep their registered types, ranges, and defaults. Send routing is described under [Track mixer settings](#track-mixer-settings).

**Defaults:** Unspecified effect settings use the existing parameter registry defaults. A one-name declaration uses that same name as its effect ID and kind.

**Errors:** More than one delay or tape return, unsupported insert kinds, and track compressor external sidechains report `CICADA-UNSUPPORTED`. A second reverb in edition 1 reports `CICADA-VERSION`. More than eight track stages, or an eighth reverb return, reports `CICADA-LIMIT`; repeating an effect name in one chain reports `CICADA-DUPLICATE`. Unknown names report `CICADA-REFERENCE`; an unknown effect kind reports `CICADA-UNSUPPORTED`.

**Example:** Named effects route through the current delay, reverb, drive, and music compressor processors:

```cicada
cicada 2
fx grit drive { shape = hard }
fx room delay { time = 1/8 feedback = 0.35 }
fx space reverb { size = 1 }
fx glue comp { threshold = -18dB }
bus music { insert = glue }
track bass fm_bass { insert = grit send room = 0.2 pre send space = -12dB }
pattern pulse { 1 . 1 . }
scene main { bass = pulse }
song { main*4 }
```

**Edition history:** Named effect IDs, named sends, and compressor placement are available in edition 1. Edition 2 requires an explicit effect kind. `cicada fix` converts shorthand declarations and adds the music bus insert for a legacy `fx comp`.

## Buses and master

**Syntax (EBNF):** `bus music { settings }` and `bus sfx { settings }` set a built-in bus. Both buses exist without declarations. `master { settings }` configures the final master path.

**Meaning:** The music bus keeps its fixed -3 dB trim. The SFX bus joins after music compression. `bus music { insert = comp }` selects the existing music compressor. `insert = none` leaves that bus without a compressor; on the master it leaves the safety limiter in place. Bus mute and solo are applied at load. Master mute gates the complete output; its level is applied before the final limiter.

**Types and units:** Bus and master `level` values use dB, `mute` and `solo` use switches, and master pan is parsed but not implemented. `solo = on` emits `CICADA-SOLO` during render and check.

**Defaults:** Music is trimmed by -3 dB, SFX is at unity, and both built-in buses are unmuted and unsoloed. The master limiter stays last with its existing ceiling and lookahead.

**Errors:** Built-in `music` and `sfx` bus sends, non-fixed built-in bus levels, built-in bus pan, group bus `mute`/`solo`, master send, master output, or master pan reports `CICADA-UNSUPPORTED`. Up to eight user-declared group buses support `level`, `pan`, `out = music | master`, `insert`, and `send`. Master inserts support the ordered [master effect chain](features.md#mastering-targets-and-the-master-insert-chain), including `insert = none`.

**Example:** The built-in buses and master can be named when their defaults need to be stated:

```cicada
cicada 2
bus music { level = -3dB mute = off solo = off insert = none }
bus sfx { mute = off solo = off }
master { level = -1dB mute = off solo = off insert = none }
track bass fm_bass { out = sfx }
pattern pulse { 1 . }
scene main { bass = pulse }
song { main }
```

```cicada-invalid CICADA-UNSUPPORTED
cicada 2
bus music { pan = 0.2 }
track bass fm_bass {}
pattern pulse { 1 }
scene main { bass = pulse }
song { main }
```

**Edition history:** Built-in bus controls and the master block use `cicada.project/2`. Edition 2 rejects the legacy track `bus` setting; `cicada fix` rewrites `bus = sfx` to `out = sfx` and removes the default `bus = music` setting.

## Track mixer settings

**Syntax (EBNF):** Track blocks accept `level`, `pan`, `mute`, `solo`, `insert`, `send <effect> = <level> [pre]`, and `out`. Inserts use `a -> b` notation and run up to eight stages in order before the fader and both send taps.

**Meaning:** `level = off` is a synonym for `mute = on` and keeps the stored level. `solo = on` uses the engine solo state and emits `CICADA-SOLO` during render and check. `send` names a declared delay or reverb effect. `pre` selects a pre-fader tap for that send alone; without it, the send is post-fader. `out = sfx` selects the SFX bus; the default is music.

**Types and units:** Level is -60 to +6 dB or `off`. Pan is -1 to 1. Unitless send levels are linear gain from 0 to 1; dB send levels range from -60 to 0 dB. Switches accept `on` and `off`; `true` and `false` remain accepted.

**Defaults:** Track level is -6 dB, pan is centered, mute and solo are off, there is no insert, sends are zero, sends are post-fader, and output is music.

**Errors:** Sends to buses or unsupported effect kinds report `CICADA-UNSUPPORTED`. More than eight track insert stages reports `CICADA-LIMIT`; duplicate stages report `CICADA-DUPLICATE`. Unknown send targets report `CICADA-REFERENCE`. Invalid ranges report `CICADA-PARAM`.

**Example:** The sends have separate taps and can use either linear gain or dB:

```cicada
cicada 2
fx room delay {}
fx space reverb {}
track bass fm_bass {
  level = -6dB
  pan = -0.2
  mute = off
  solo = off
  send room = 0.3 pre
  send space = -12dB
  out = music
}
pattern pulse { 1 . 1 . }
scene main { bass = pulse }
song { main }
```

```cicada
cicada 2
fx grit drive {}
fx second drive {}
track bass fm_bass { insert = grit -> second }
pattern pulse { 1 }
scene main { bass = pulse }
song { main }
```

**Edition history:** Mixer source settings are available in editions 1 and 2 and write semantic project `/2`. Edition 2 rejects legacy `send_a`, `send_b`, `send_pre`, `bus`, and track-block `level = off`; `cicada fix` rewrites them to named sends, per-send taps, `out`, and `mute`.

## Export profiles

**Syntax (EBNF):** `export <name> { rate bits tail loudness true_peak normalize }` declares a named render target. All settings are optional.

**Meaning:** `cicada render score.cicada --export <name> -o out.wav` applies the profile. Explicit CLI flags override profile fields. A missed loudness target fails through the existing loudness-targeting path.

**Types and units:** Supported render rates are 44100Hz, 48000Hz, and 96000Hz; bits are 16, 24, or 32. Tail uses seconds or milliseconds and is limited to 0-60 seconds, the range of `cicada render --tail`. Loudness accepts `LUFS` or `LU`; true peak uses `dBTP`. A true-peak ceiling without loudness targeting holds the render under the ceiling by cutting its gain. Loudness targeting cannot be combined with normalization.

**Defaults:** Unspecified fields keep the render CLI defaults. The existing CLI loudness and true-peak flags remain available.

**Errors:** A missing profile reports `CICADA-REFERENCE`. A profile that requests an unsupported target combination reports `CICADA-UNSUPPORTED`; invalid units or ranges report `CICADA-PARAM`.

**Example:**

```cicada
cicada 2
export streaming { rate = 48000Hz bits = 24 tail = 2s loudness = -14LUFS true_peak = -1dBTP normalize = off }
track bass fm_bass {}
pattern pulse { 1 . }
scene main { bass = pulse }
song { main }
```

```cicada
cicada 2
export peak_only { true_peak = -1dBTP }
track bass fm_bass {}
pattern pulse { 1 }
scene main { bass = pulse }
song { main }
```

```cicada-invalid CICADA-UNSUPPORTED
cicada 2
export loud_normalized { loudness = -14LUFS normalize = on }
track bass fm_bass {}
pattern pulse { 1 }
scene main { bass = pulse }
song { main }
```

**Edition history:** Export profiles are edition-1 declarations stored in `cicada.project/2`.
