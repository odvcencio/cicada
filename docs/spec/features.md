# Language extensions

These sections describe supported Cicada syntax, behavior, diagnostics, and limits. Runnable examples declare source edition 2.

## Authored graph phase modulation

**Syntax and meaning:** `pm(hz, audio, unit)` returns a sine carrier with an audio phase offset scaled by index in radians. An index envelope changes brightness independently of amplitude. Stored phase stays bounded; the graph remains acyclic and keeps its 128-node and 32-stateful-node limits. PM needs no delay storage. Wrong units and arity report `CICADA-UNIT` and `CICADA-PARAM`.

**Aliasing and compatibility:** PM is not antialiased. The [edition-2 reference](edition-2.md#graph-phase-modulation) describes the example's register/index limit. Opcode 32 requires capability bit 5 without changing node records; older images still load. Additive in editions 1 and 2, with shared language-server hover and `cicada explain graph.pm` descriptions.

**Example:** [fm-bell.cicada](../../examples/fm-bell.cicada) authors a two-operator FM bell with a decaying index and a feedback-free PM bass.

## Authored graph delay and comb

**Syntax and meaning:** `delay(audio, ms)` provides a linearly interpolated tap. `comb(audio, ms, unit, unit)` provides allpass interpolation, feedback, and one-pole damping, with the complete loop period tuned at its fundamental. `1 / pitch` has type ms. See [graph delays and plucked strings](edition-2.md#graph-delays-and-plucked-strings) for units, limits, diagnostics, interpolation, and image compatibility.

**Core budget:** 4,096 float32 samples per delay or comb, at most 16,384 per voice (65,536 bytes of rings). Storage is allocated before rendering. A fifth node reports `CICADA-LIMIT`; invalid units and constant controls report `CICADA-UNIT` and `CICADA-PARAM`.

**Edition history:** Additive in editions 1 and 2. No new declarations or expression syntax are required. [pluck.cicada](../../examples/pluck.cicada) demonstrates a graph-only Karplus–Strong voice and slapback.

## Parameter paths and scene settings

**Syntax (EBNF):**

```ebnf
parameter_path ::= identifier , { "." , identifier } ;
scene_setting ::= parameter_path , "=" , scene_value ;
```

**Meaning:** A scene can set a registered track or effect parameter alongside its pattern bindings. The value takes effect when the scene lands, uses the registered smoothing, and carries into later scenes until another scene changes that path. `cicada explain` reports the effective value at a bar.

**Types and units:** Values use the parameter registry's type, unit, and range. Track paths use the track ID, such as `keys.tremolo`; effect paths use the effect ID, such as `room.feedback`.

**Defaults:** Registry defaults apply first, then track or effect settings, then the latest scene setting. An omitted path carries its previous scene value forward.

**Errors:** Unknown owners report `CICADA-REFERENCE`; unknown paths and out-of-range values report `CICADA-PARAM`; wrong units report `CICADA-UNIT`. Registered values without an engine representation report `CICADA-UNSUPPORTED`.

**Example:** The chorus keeps the tremolo set by the verse:

```cicada
cicada 2
fx room delay { time = 1/8 feedback = 0.3 }
track keys tine_ep {}
pattern comp { [a3 c4 e4] . . . [f3 a3 c4] . . . }
scene verse { keys = comp keys.tremolo = 0.6 room.feedback = 0.4 }
scene chorus { keys = comp }
song { verse*4 chorus*4 }
```

**Edition history:** Registry-backed paths and scene parameter settings are implemented. Studio, the language server, and `cicada explain` use the same parameter registry.

## Experimental guitar voice

Use `track lead guitar { experimental = on }` with an ordinary note pattern.
Sequenced notes and gates drive a single physical string and its built-in amp;
slides change pitch without replucking. The shared registry exposes `bend`,
`vibrato`, `brightness`, `damping`, `pickup` and `drive` with 8 ms smoothing.
Native playback, the TinyGo AudioWorklet and offline rendering support it
within the existing core voice and size limits. Guitar images use version 15;
legacy encoding and versions 8..13 remain supported. See the
[edition-2 reference](edition-2.md#experimental-guitar-voice) for opt-in,
units, ranges, model limits and image compatibility.

## Named mixer forms

**Syntax (EBNF):** Edition 2 uses named effects, sends, inserts, built-in buses, and `master` settings; see [edition 2](edition-2.md#named-mixer-forms). Track and master mixer settings include `level`, `mute`, and `solo`.

**Meaning:** Tracks, built-in buses, effect returns, and the master use named routes. Mute and solo are saved with the score, so a mixer click can preview immediately and remain part of the project. A rendered solo emits `CICADA-SOLO`.

**Types and units:** Levels and send amounts use dB or linear gain as documented in [track mixer settings](edition-1.md#track-mixer-settings). `mute` and `solo` are `on` or `off`. Effect and bus names are identifiers.

**Defaults:** Track level is -6 dB; mute and solo are off. The music bus has a fixed -3 dB trim, the SFX bus is at unity, and the master safety limiter remains last.

**Errors:** Unknown mixer names report `CICADA-REFERENCE`. Unsupported routes, or more than one insert on a bus, report `CICADA-UNSUPPORTED`. A track insert chain longer than eight stages, or more than 16 master inserts, reports `CICADA-LIMIT`. A saved solo reports `CICADA-SOLO` during render and check.

**Example:** Mute and solo are ordinary saved mixer settings:

```cicada
cicada 2
fx room delay {}
track bass fm_bass {
  level = -6dB
  mute = off
  solo = off
  send room = -12dB pre
  out = music
}
pattern pulse { 1 . 1 . }
scene main { bass = pulse }
song { main }
```

**Edition history:** Named mixer forms are implemented in edition 2. Edition 2 requires named mixer spellings; `cicada fix` migrates the edition-1 aliases.

## Echo highpass

**Syntax (EBNF):** `highpass` is a setting of a `delay` or `tape` effect block, `highpass = frequency | "off"`, and the parameter path `<echo>.highpass` in scene settings and `automate` lanes.

**Meaning:** A one-pole high-pass filter where the signal enters the echo line, the send and the feedback together, beside the `damp` low-pass, which filters the feedback alone. The first repeat has passed it once and each later repeat once more, so repeat n has passed the high-pass n times and `damp` n − 1 times. Turning the filter on or off fades its effect in or out over the echo's 5 ms smoother; a new cutoff glides through the same smoother. See [Echo highpass](../audio/mix-chain.md#echo-highpass) for the measured effect per repeat.

**Types and units:** A frequency from 20 Hz to 2 kHz, or `off`. Automation interpolates on a logarithmic curve.

**Defaults:** Off. An echo without `highpass` renders the same bits as before the setting existed.

**Errors:** A frequency outside 20 Hz to 2 kHz, or a value without Hz, reports `CICADA-PARAM` in the effect block and `CICADA-UNIT` in a scene setting or an automation point. A modulation route to it reports `CICADA-ROUTE`, as for `damp`. Portable browser and WAM images refuse a score that sets or moves it.

**Example:** A tape echo whose repeats thin out, then thin to their snap:

```cicada
cicada 2
tempo 74
fx echo tape { time = 3/16 feedback = 0.75 damp = 4kHz highpass = 250Hz }
track rim drums { send echo = 0.8 pre }
pattern hit drums { rs: ..x. ..x. ..x. ..x. }
scene main { rim = hit }
song { main*8 }
automate echo.highpass { @1.1.1 250Hz @5.1.1 1200Hz exponential }
```

**Edition history:** Added in source editions 1 and 2 as registry rows `fx.delay.highpass` and `fx.tape.highpass`, appended after the existing rows so no parameter ID moves. Portable kernel images do not carry it.

## Audio assets, clips and samplers

**Syntax (EBNF):**

```ebnf
asset_decl ::= "asset" , identifier , string , "{" , { param_decl } , "}" ;
clip_decl ::= "clip" , identifier , identifier , "{" , { param_decl } , "}" ;
sampler_decl ::= "sampler" , identifier , "{" , { param_decl } , "}" ;
```

**Meaning:** An asset identifies immutable file bytes by a project-relative path and SHA-256. A clip defines a half-open source region `[start, end)` with gain and fades. A scene binds a clip to an `audio` track. That binding denotes one start on scene entry; the engine schedules playback. A sampler names one whole-asset region and accepts note patterns. `loop` means the whole region; source loop bounds and crossfades are not supported.

**Types and units:** Required asset fields are `sha256` (64 lowercase hex digits in a quoted string), `format = wav`, positive integer `frames`, integer `rate` from 8000 to 384000Hz, and `channels` from 1 to 2. Optional `source` is `recorded`, `imported`, or `generated`. WAV validation supports PCM 16/24/32-bit and IEEE float32, including ancillary RIFF chunks. It verifies rate, channels and frame count against the declaration without decoding samples. Paths and symlinks must stay inside the project directory.

Clip `start`, `end`, `fade_in` and `fade_out` accept `frames`, `s`, or `ms`. They must resolve exactly to integer source frames. Gain is -60 to +24dB. Each fade is at most the region length. A sampler requires `asset`, an absolute `root` with octave 0–6 and resolved MIDI note 12–95, `mode = oneshot` or `loop`, and integer `voices` from 1 to 32. Audio and sampler tracks accept mixer settings only. Clip names cannot collide with patterns or the scene actions `off`, `keep`, and `stop`.

**Defaults:** Clips start at frame 0, end at the asset frame count, use 0dB gain, and have no fades. Sampler fields are explicit. A project manifest carries edition 2; the legacy source header remains optional.

**Errors:** `CICADA-ASSET-MISSING` reports missing or unreadable files; `CICADA-ASSET-HASH` reports malformed or mismatched hashes; `CICADA-ASSET-FORMAT` reports unsupported containers, WAV encodings, or dimension mismatches; `CICADA-ASSET-PATH` reports path escapes; `CICADA-CLIP-RANGE` reports invalid regions or units; `CICADA-SAMPLER-PARAM` reports invalid sampler fields. Unknown references report `CICADA-REFERENCE` and close names receive a spelling suggestion. Diagnostics include expected and actual values and source positions. Different supported source rates are accepted as data for the sample engine; no resampling runs during checking.

**Example:** Generate the 9,644-byte WAV with the helper in [the manual](../manual/writing-music.md#audio-assets-and-samplers), then use:

```cicada
cicada 2
asset vocal "audio/example.wav" {
  sha256 = "528059ad119b79f269c9580505858c14d3636f77ade0e908942653e4c708f6ee"
  format = wav
  frames = 4800
  rate = 48000Hz
  channels = 1
  source = generated
}
clip vocal-a vocal { start = 10ms end = 4800frames gain = -2dB fade_in = 1ms fade_out = 2ms }
sampler vocal-hit { asset = vocal root = c3 mode = oneshot voices = 8 }
track chops vocal-hit { level = -8dB }
track vox audio { level = -6dB }
pattern hits { c3 . c3 . }
scene verse { chops = hits vox = vocal-a }
song { verse*4 }
```

**Edition history:** These declarations require edition 2. Semantic assets, clips and sampler instruments extend `cicada.project/2`; the three arrays are omitted for scores without assets. Older strict readers reject the new fields.

## Mastering targets and the master insert chain

**Syntax (EBNF):**

```ebnf
master_insert ::= "master" , "{" , "insert" , "=" , insert_chain , "}" ;
insert_chain ::= identifier , { "->" , identifier } ;
mastering_target ::= "export" , identifier , "{" , { target_setting } , "}" ;
target_setting ::= "loudness" , "=" , number , ( "LUFS" | "LU" )
                 | "true_peak" , "=" , number , "dBTP"
                 | "normalize" , "=" , switch ;
```

**Meaning:** The master insert runs an ordered effect chain before the built-in safety limiter. Studio shows its saved order, settings, and named delivery targets. Loudness-matched A/B bypass is not supported. Streaming (-14 LUFS, -1 dBTP), Apple Music (-16 LUFS, -1 dBTP), and EBU R128 broadcast (-23 LUFS, -1 dBTP) targets can be authored as export profiles. Reference tracks stay in session settings, not in the score. Existing export profiles already support rate, bit depth, tail, and the implemented render target options.

**Types and units:** Loudness uses LUFS or LU, true peak uses dBTP, and normalize is a switch. Target presets use the values above. An insert chain contains at most 16 distinct declared effect names. Supported master kinds are `eq`, `comp`, `transient`, `width`, `limiter`, and `convolution`; see [master effect controls](../audio/mix-chain.md#score-master-effects). The built-in safety limiter stays last. Master effect controls are fixed until recompilation; scene automation and external compressor sidechains are unavailable.

**Defaults:** Streaming, Apple Music, and EBU R128 targets use the values above. An export profile field that is omitted keeps the renderer's default. The master chain is empty unless declared.

**Errors:** Unknown profiles or effects report `CICADA-REFERENCE`. Invalid units and ranges report `CICADA-PARAM`. Normalization combined with loudness targeting reports `CICADA-UNSUPPORTED`. An export with `true_peak` and no `loudness` is valid: the render holds the true peak to that ceiling in at most 4 passes and writes no file if it cannot. Repeated inserts report `CICADA-DUPLICATE`; chains longer than 16 report `CICADA-LIMIT`.

**Example:** Check this score, then render it with `cicada render score.cicada --export streaming --bars 16 -o streaming.wav` and verify with `cicada verify-wav streaming.wav --bars 16 --lufs -14 --true-peak-max -1`:

```cicada
cicada 2
track bass fm_bass { level = 0dB }
pattern pulse { 1 . 3 . 5 . 3 . }
scene main { bass = pulse }
song { main*16 }
fx glue comp { threshold = -18dB }
master { insert = glue }
export streaming {
  loudness = -14LUFS
  true_peak = -1dBTP
  normalize = off
}
```

**Edition history:** Named export profiles landed with edition 2. The master insert chain is additive in editions 1 and 2 and uses existing semantic insert arrays. It does not change the core kernel ABI or budgets. Prepared processors cannot be serialized into a core WASM project image; browser score playback with these inserts requires companion-host wiring.

## Host macros and track layers

A source-edition-2 `live` block after the tracks declares host macros, track layers, phrase length, and optional recording count-in. Macro values are unitless, from 0 to 1; smoothing uses ms or seconds. At most 16 macros and three distinct layer thresholds are supported. Layer attack is one bar and release is 1–16 bars. Thresholds are quantized to eight bits; tracks without a rule stay active.

`macro filter -> bass.cutoff 200Hz..4kHz curve exp smooth 150ms` maps a normalized macro to a continuous live parameter. Repeat the macro name on more arrows to control several destinations. The first declaration sets the control ID and smoothing. An initial `macro filter = 0.35 smooth 150ms` sets the starting value, which otherwise defaults to zero. Subsequent arrows inherit smoothing and reject a conflicting duration. A live block can contain 16 distinct macro names and 16 mappings in total.

The range endpoints use the parameter's units. The first is the value at 0 and the second is the value at 1. They must differ and can run in either direction. The curve defaults to linear. Exponential ranges require two positive endpoints. A parameter may have one mapped macro. Switch and integer parameters are rejected. The engine applies mappings at the 128-frame modulation grid, before modulation routes, and retains macro smoothing between grid points. Mapped macros select the modular browser kernel. Studio exposes the named controls in Live while playing.

Initialization applies macro values immediately. Hosts submit `OpSetMacro` changes with the declared smoothing. Studio and the director SDK use `land` as the default launch timing; a Studio timing selection can override it. Phrase timing requires a declared phrase length. `count_in = 0bars` through `8bars` sets the project audio-take count-in; omission keeps one bar. Independent instrument recording does not use a score count-in. `record = 1/8` sets note-onset quantization for takes committed to step patterns; the default inside a live block is `1/16`. Scores without a live block keep their existing pattern-grid recording behavior. Divisions may use triplet (`T`) or dotted (`.`) notation and must resolve exactly to 30–3840 ticks at 960 PPQ. Starts round to the nearest recording division and then to the destination pattern's step grid; ties round forward. This can move a note again when the grids differ. Held lengths and expression offsets move with the onset before the destination grid is applied. Choosing played timing keeps the original performance without this quantization. Portable score MIDI mappings use logical ports and local `cicada.local` device bindings; see [portable MIDI mappings](../manual/next-level.md#portable-midi-mappings) for supported actions and current limits. Studio provides live MIDI performance and note recording through its controls. See [host macros and track layers](../manual/next-level.md#host-macros-and-track-layers) for a complete score and host commands.

## Expression rows

**Syntax (EBNF):**

```ebnf
bend_row ::= "bend" , ":" , { signed_cents | "." } ;
vibrato_row ::= "vibrato" , ":" , { number , "ct" | "." } ;
pressure_row ::= "pressure" , ":" , { number | "." } ;
timbre_row ::= "timbre" , ":" , { number | "." } ;
signed_cents ::= [ "+" | "-" ] , number , "ct" ;
```

**Meaning:** Rows follow the melodic cells and have one value per step. `bend:` gives a signed pitch offset; `vibrato:` gives vibrato depth; `pressure:` and `timbre:` provide normalized graph inputs. A dot holds the preceding row value; `0ct` resets pitch or depth. A tie keeps its note and applies that step's expression, so held dots preserve pitch while explicit values can move it. A `~` note connects to the following note.

**Types and units:** Bend is -9600 to 9600 cents (`ct`); vibrato depth is 0 to 9600 cents. Pressure and timbre are numbers from 0 to 1. Bend accepts `+50ct`, `-1200ct`, and `0ct`.

**Defaults:** Pitch, pressure, and vibrato depth start at zero; timbre starts at 0.5. A leading dot holds these defaults. Vibrato rows use 5 Hz with no delay; zero depth disables vibrato. No expression is added to a pattern without rows. Custom graph voices use a 60 ms glide on `~` notes, and the standard theremin library keeps its 70 ms glide.

**Errors:** Duplicate rows, values outside the stated ranges, wrong units, and row lengths that differ from the melodic pattern report errors. Pitch-derived delay and comb times must stay within their ring bounds across bend and vibrato extrema, including tied steps. Drum patterns do not accept expression rows. Sample-pack and modeled piano tracks reject expression rows because those voices do not yet implement note expression. `check` also refuses, with `CICADA-UNSUPPORTED` at the row, a row with a non-neutral value on a voice that does not play it: all four rows on `guitar`, the `model_*` voices and a `voice poly` instrument that no chord pattern uses (the four-voice pool that plays expression exists only when a pattern on a track of that voice holds a chord), and `pressure:` and `timbre:` on `acid`. The message names the track, the voice and the voices that play the row. A row whose values are all neutral (0ct, 0, timbre 0.5) is accepted on any voice. A single-asset sampler track plays `bend:`, `vibrato:` and `pressure:` rows (see [the engine host](../manual/engine-host.md)); a score that uses them renders through the scheduled engine, as Studio plays it.

**Example:** Rows change a held note without retriggering its envelope:

```cicada
cicada 2
instrument glassbass {
  voice mono {
    let osc = saw(pitch)
    out = osc * env(gate, 300ms) * velocity
  }
}

track lead glassbass {}
pattern glide-line {
  1 - - 5
  bend: +50ct . -1200ct 0ct
  vibrato: 4ct . 12ct 0ct
  pressure: 0 . 0.7 0
  timbre: . 0.8 . 0.5
}
scene main { lead = glide-line }
song { main }
```

**Instrument settings:** Custom graph instruments accept `glide = duration`, with per-track overrides; the default is a 60 ms exponential time constant and zero is immediate. They also accept `vibrato = 20ct`, `vibrato_rate = 5Hz`, and `vibrato_delay = 100ms`; graph and acid tracks can override these independently. Baseline depth is 0–9600 cents, rate is 0–100 Hz, and delay is 0–10000 ms. Defaults are zero depth, 5 Hz, and zero delay. Zero rate pauses baseline vibrato. Each new note resets its phase and delay. Per-note vibrato adds to the baseline, and graph delay validation checks their combined extrema. Existing graph synthesis parameters with these names retain their original meaning. Instrument vibrato in authored drum kits is unsupported. Browser playback with baseline vibrato requires the modular kernel.

**Edition history:** Expression rows and these settings are additive in source editions 1 and 2 and semantic formats /1 and /2. The optional `patterns[].expression` array stores resolved pitch cents, pressure, timbre, and per-note vibrato depth.

## Song meter

**Status:** A song-wide meter is implemented in source, semantic JSON (`cicada.project/3`), native and WASM playback, WAV timing metadata, MIDI export and the edit intents. Meter changes inside `arrange` and Studio's ruler and grid follow in later phases.

**Syntax (EBNF):**

```ebnf
meter_decl  ::= "meter" , fraction , [ beat_groups ] ;
beat_groups ::= integer , { "+" , integer } ;   (* one token, no spaces: 2+2+3 *)
```

**Meaning:** A song has one meter, `N/D`: N beats of a 1/D note in each bar. A bar lasts `N * 3840 / D` ticks, so a 3/4 bar is 2,880 ticks and a 6/8 bar is 2,880 ticks of six 480-tick beats. Positions `@bar.beat.step` count bars and beats of the meter; `Nbars` is N bars of it; song entries (`a*16`) count its bars. Note values (`1/16`, `step = 1/8`) stay fractions of a whole note, and `tempo` still counts quarter notes. Beat groups split the beats for accents and never move a position. MIDI export keeps only the first group, as the time signature's clocks per click (one beat when the group's clicks exceed 255); the other groups are not written. A pattern that swings is refused when a bar holds an odd number of its cells, because swing delays every other cell counted from the song's start and would delay different cells in alternate bars. A pattern keeps its own length and crosses bar lines when it does not fill whole bars.

**Types and units:** N is 1 to 32; D is 2, 4, 8 or 16; a bar may be at most 30,720 ticks. Beat runs 1 to N and step runs 1 to 16/D. Beat groups are 1 to 32 each and add up to N.

**Defaults:** A score without a meter declaration is 4/4 and keeps its source, semantic JSON format (/1 or /2), kernel image bytes and rendered bytes. `meter` is additive in editions 1 and 2, appears at most once, and may sit in any file of a project; a library cannot declare it.

**Errors:** An invalid meter or beat groups that do not add up report `CICADA-METER`; a bar over 30,720 ticks reports `CICADA-LIMIT`; a second declaration reports `CICADA-DUPLICATE`; a position outside its bar reports the bar and the meter, for example `@3.4.1 is outside bar 3, which is in 3/4 (beats 1 to 3, steps 1 to 4)`. A pattern that does not fill whole bars of a declared meter gets a `CICADA-METER` warning.

**Example:**

```cicada
cicada 2
tempo 132
meter 3/4
track bass acid {}
pattern oom { step = 1/4 c2 g2 g2 }
scene a { bass = oom }
song { a*16 }
```

## Automation blocks

**Status:** Song continuous numeric lanes are implemented in source, semantic JSON, native/WASM playback and Studio.

**Syntax (EBNF):**

```ebnf
automate_decl ::= "automate" , parameter_path , "{" , { automation_point | automation_recall } , "}" ;
automation_point ::= position , value , [ shape ] ;
automation_recall ::= "recall" , position ;
position ::= "@" , integer , "." , integer , "." , integer ;
shape ::= "step" | "linear" | "smooth" | "exponential" | "curve" , number ;
```

**Meaning:** A lane changes a registered parameter over song time. Lanes are top-level declarations with absolute song positions. Interpolation uses the parameter's control space: for frequency and time parameters that space is logarithmic, so `exponential` has the same meaning as `linear` there. `linear_period` is not a supported shape. A point's shape (and its curve tension) controls the incoming segment that ends at that point, not the segment that starts there; the following segment takes the next point's shape.

**Types and units:** Positions are one-based bar.beat.sixteenth values (beats and steps 1–4), within the song including its end boundary. Point values use the addressed parameter's registered type and unit. A send lane (`a.send.reverb`, or `a.send.hall` by the first reverb effect's declared name) takes the unit of its points, the same for every point: levels from −60 dB to 0 dB, with `off` for silence, or linear gains from 0 to 1. A lane in dB ramps linearly in dB, as `level` does, and each point is the track block's conversion of its level (`send hall = -6dB`); a segment that starts or ends at `off` ramps linearly in gain. A lane in linear gains ramps in gain and compiles exactly as before. A lane that mixes the two reports `CICADA-UNIT` at the first point in the other unit, naming both points. Shapes are step, linear, smooth, exponential-as-linear-in-control-space, or a curve with numeric tension.

**Defaults:** `linear` is the default incoming segment shape. The lane contributes no value before its first point and holds its last value afterward. Song loops repeat the lane; seeks reconstruct the current value. At authored scene boundaries, automation takes precedence over scene settings on the same path.

**Errors:** Invalid positions and out-of-order points report `CICADA-POSITION`; unresolved paths report `CICADA-REFERENCE`; incompatible units report `CICADA-UNIT`, whose message names the unit the parameter takes and the value it refused. Unsupported shapes, including `linear_period`, report `CICADA-UNSUPPORTED`. Duplicate paths report `CICADA-DUPLICATE`, as do two spellings of one control, such as `a.send.hall` and `a.send.reverb`.

**Example:** `exponential` uses the existing linear interpolation rule in control space:

```cicada
cicada 2
tempo 120
fx warm drive {}
track bass fm_bass { insert = warm }
pattern triplet { step = 1/8t 1 3 5 }
automate warm.tone {
  @1.1.1 1kHz
  @5.1.1 4kHz exponential
}
scene main { bass = triplet }
song { main*4 }
```

**Example:** `step` on the middle point changes only the segment arriving at it:

```cicada
cicada 2
tempo 120
fx warm drive {}
track bass fm_bass { insert = warm }
pattern triplet { step = 1/8t 1 3 5 }
automate warm.tone {
  @1.1.1 1kHz
  @2.1.1 2kHz step
  @3.1.1 4kHz
}
scene main { bass = triplet }
song { main*4 }
```

The lane holds 1kHz until @2.1.1, then jumps to 2kHz; the segment to @3.1.1 keeps that point's default `linear` shape.

**Edition history:** Additive in source editions 1 and 2, using semantic JSON version 2. Kernel images advertise capability bit 15 and append immutable parameter controls. Older readers reject that capability. The renderer remains allocation-free.

The host prepares numeric targets every four ticks at 960 PPQ (2.08 ms at 120 BPM); the existing parameter smoothing connects them continuously. This uses the same float32 controls in native and WASM playback, except that a `master.level` lane or scene setting is native only, and the browser profile refuses it. Limits are 32 lanes, 1024 authored points per lane and 2,097,152 (`1<<21`) prepared controls per project natively; the portable kernel image refuses more than 65,535, so a project between the two plays natively but cannot be encoded as a portable image. Step segments and flat spans need only endpoints. Enum/toggle controls and static master inserts cannot be automated. `smooth` uses smoothstep; `curve n` uses `t^(2^n)` in control space with tension −8 to 8. Frequency/time lanes follow their registered logarithmic curve; other controls follow the registry curve.


A lane may also contain `recall @bar.beat.step` cues. A recall reapplies the
curve's evaluated value at that position, using normal parameter smoothing;
it does not add a value point or change the curve's interpolation. This lets
playback return to a held curve value after a live adjustment. Cues may be
written in any order, must be unique sixteenths at or after the first value
point, and must lie within the song or arrangement. Each lane supports up to
1,024 recalls; the combined prepared control limit still applies. Recalls
survive source and project-JSON round trips and use the same native and portable
playback timeline. Scene-to-arrangement vocal conversion emits recall cues to
retain the original scene-boundary behavior.

```cicada
cicada 2
tempo 120
track vox audio {}
track bass fm_bass {}
pattern pulse { 1 . 5 . }
automate vox.level {
  @1.1.1 -9dB
  @5.1.1 -3dB smooth
  recall @7.1.1
}
scene main { vox = off bass = pulse }
song { main*8 }
```

## Pattern grids and tuplets

**Status:** Pattern step divisions, acid tuplet groups, source chains, melodic velocity rows and note-expression rows are implemented.

**Syntax (EBNF):**

```ebnf
grid_setting ::= "step" , "=" , fraction ;
tuplet_group ::= "[" , { acid_step } , "]" ;
parameter_row ::= identifier , ":" , { value | "." } ;
chain_decl ::= "chain" , "=" , identifier , { identifier } ;
```

**Meaning:** A pattern-level step duration selects its grid resolution. A bracketed group subdivides one cell evenly; a following tie extends the group. Melodic rows attach velocity, vibrato depth, pitch bend, pressure, or timbre values to steps. A source chain plays its patterns in order and loops.

**Types and units:** Step duration is a note division. At 960 pulses per quarter note (PPQ), accepted values must occupy a whole number of ticks. `bend:` values are signed cents, `vibrato:` values are cents of depth, and other rows use their parameter type or the MIDI velocity range. Chains contain at most 32 pattern names.

**Defaults:** `step = 1/16` preserves the current grid. A missing row value (`.`) holds its previous value; `0ct` resets a pitch row. A track without a chain keeps its current pattern behavior.

**Errors:** Divisions that do not produce whole ticks, groups without valid cells, row lengths that differ from the pattern, and invalid chain references must be rejected. For example, `1/16t` and `1/20` fit the 960-PPQ grid; `1/28` does not.

**Runnable grid example:** Eighth-note triplets use 320 ticks per cell at 960 PPQ:

```cicada
cicada 2
track bass fm_bass {}
pattern triplet { step = 1/8t 1 3 5 }
scene main { bass = triplet }
song { main*2 }
```

On acid tracks, brackets subdivide one cell into 2–8 pitches. `pattern triplet acid { step = 1/8 [1 3 5] - }` divides the 480-tick eighth into three 160-tick cells; the following tie occupies another whole eighth. Polyphonic notes patterns keep the bracket chord syntax.

Groups lower to a common exact grid with at most 64 expanded cells. Cell durations must be 30–3840 ticks. Divisions and groups that require rounding are rejected: `1/16t` and `1/20` fit the grid, while `1/28` and `1/8t [1 3 5]` do not.

Grids are additive in source editions 1 and 2. Optional semantic `step_ticks` retains the legacy grid when absent. Image capability bit 13 adds each slot's duration; older kernels reject that capability. Pattern metadata commands carry the duration in their index field. MIDI export, formatting, and source round trips preserve exact tick positions.

## Source pattern chains

A track's `chain` plays complete patterns in order and loops. An empty scene keeps the chain playing; a scene pattern binding or `off` takes over that track.

```cicada
cicada 2
track bass fm_bass { chain = intro triplet chorus }
pattern intro { 1 }
pattern triplet { step = 1/8t 3 5 7 }
pattern chorus { step = 1/8 1 5 }
scene main {}
song { main*2 }
```

Source chains contain 1–32 entries and at most 16 distinct patterns per track. Each entry plays once, including repeated names. Mixed grids join at exact ticks; a seek reconstructs the chain phase. MIDI export uses those same section boundaries. Kernel image capability bit 14 carries the source slot list.

**Edition history:** Pattern grids are additive in editions 1 and 2. Optional semantic `step_ticks` and track `chain` keep absent values on the legacy sixteenth grid. Kernel image capability bit 13 adds a cell duration to each slot; older readers reject that capability. Pattern metadata uploads carry the duration in the existing command's index field. MIDI export retains exact tick positions; `cicada fmt` and semantic source round trips preserve grid timing.

## Multi-file projects and manifest metadata

**Syntax (EBNF):**

```ebnf
import_decl ::= "import" , string ;
manifest_metadata ::= "entry" , string
                    | "source" , string
                    | "license" , ( spdx_identifier | string )
                    | "author" , string ;
sum_file ::= { generated_sum_record } ;
```

**Meaning:** All listed `.cicada` files under one `cicada.mod` share one namespace, like files in one Go package. The manifest names the entry file and explicit source list and stores an SPDX license identifier and author. Imports are for libraries; a qualified name selects a library declaration. Library declarations whose names begin with underscore are private. Version requirements are not supported. The generated `cicada.sum` pins each imported library by path, resolution kind, and content hash. `cicada bundle` copies the project and its dependencies to a ZIP with a file and library provenance inventory; see [Managing libraries](../manual/libraries.md).

**Types and units:** Entry and source values are project-relative file paths; the source list is explicit, not a glob. License is an SPDX identifier. Author is a string. Sum records use `PATH std|project|user sha256:HASH`, sorted by path. Each hash covers the library manifest, sorted sources, and audio assets; transitive imports have their own records. The generated file is tool-owned.

**Defaults:** Files in one project need no import to reference one another. A single-file project remains valid without changes. The entry is loaded first; remaining source files are loaded in sorted path order.

**Errors:** Duplicate declarations report `CICADA-DUPLICATE` with both file:line:column locations. Unresolved references report `CICADA-REFERENCE` at the reference. `CICADA-SOURCE-PATH` rejects absolute paths, traversal components, glob patterns, unlisted scores, and symlinks that escape the project. `CICADA-SOURCE-MISSING` reports missing or unreadable listed files at their manifest directives. Invalid or repeated manifest directives report `CICADA-MANIFEST`. `CICADA-LIB-HASH` rejects missing or changed pins at the import. `CICADA-LIB-SHADOW`, `CICADA-LIB-PRIVATE`, `CICADA-LIB-CYCLE`, `CICADA-LIB-DECL`, and `CICADA-LIB-CAPABILITY` diagnose ambiguous resolution, private access, cycles, score-only declarations, and unsupported engine requirements.

**Built example:** [Shared circuit](../../examples/multifile/main.cicada) separates its song, patterns, and voices into three files:

```text
project multifile
cicada 2
entry "main.cicada"
source "main.cicada"
source "parts/patterns.cicada"
source "parts/voices.cicada"
license "MIT"
author "Cicada contributors"
```

The entry is included automatically, even if it has no `source` line. Repeating it once in the source list is allowed. Repeated `source` directives for the same path are rejected. An explicit source list requires an entry. Existing manifests without `entry` or `source` keep loading each requested score independently. Source headers are optional and must match the manifest when present. Names retain their existing declaration-kind rules across all files; a track and pattern may share a spelling.

`check`, `fmt`, `fix --all`, `explain`, `play`, and `render` load the project from any listed score. Project-wide `check` compiles it once; `fmt` formats each listed file separately. The language server resolves diagnostics, definitions, renames, parameter hover, completion, and notation fixes across files, including unsaved buffers. Studio opens a multi-file project from any listed score. Edits in its Code lens keep recovery drafts and undo history for each file, and grid and scene edits share one project history. Save As copies every listed source and updates the manifest if the requested score is renamed.

**Library imports:** [Library circuit](../../examples/libraries/main.cicada) imports a project library. Library manifests declare `library PATH`, `cicada`, `source`, `license`, and `author`, with optional `engine` minimum edition and `capabilities` bit mask. `std/` is an embedded namespace; project `lib/` and the per-OS user config directory plus `cicada/lib` are also searched. `$CICADA_LIBRARY` overrides the user location. Duplicate paths across locations are errors. Direct user imports are hash-pinned. See [the library manual](../manual/writing-music.md#import-a-library) for rules and update commands.

**Edition history:** Multi-file projects and manifest metadata work in editions 1 and 2 without changing source grammar, semantic JSON, or the kernel image format. Imports and hash pinning work in editions 1 and 2 without changing the kernel image format.

## Presets

**Syntax:**

```cicada
cicada 2

instrument glassbass {
  octave = 2
  param cutoff = 540Hz
  param bite = 0.58
  voice mono {
    out = lowpass(saw(pitch), cutoff) * bite * env(gate, 330ms)
  }
}

preset glassbass.bright {
  instrument = glassbass
  cutoff = 900Hz
  bite = 0.7
}
track lead glassbass.bright { bite = 0.65 }
pattern melody { 1 . 3 . }
scene verse { lead = melody }
song { verse }
```

**Meaning:** A preset names an existing target and replaces parameter values without changing its DSP expressions, routing, or asset binding. A track binds a voice preset in its instrument position. Registry default, instrument default, preset, track setting, and scene setting apply in that order. `cicada explain` reports explicit layers and the computed value. Authored parameters have instrument defaults and no separate registry default.

**Targets:** Authored and library-qualified instruments; `acid`; the keyboard patches, such as `builtin.tine_ep`; `drums` with lane-prefixed values; a built-in drum lane such as `builtin.bd`; an authored kit's mixer values; `audio` mixer values; declared samplers' root, mode, voice count, and mixer values; and declared or built-in effects. Bind an effect preset with `fx NAME PRESET { ... }`. An unreferenced effect used as its target supplies defaults without creating an extra runtime instance; routed or scene-addressed targets remain active. Built-in effect targets are `builtin.drive`, `builtin.delay`, `builtin.reverb`, and `builtin.comp`. An authored kit lane can bind an authored instrument preset. The experimental guitar is not a score voice in this edition.

**Types and units:** Built-in values use the shared parameter registry's type, unit, and bounds. Authored numeric parameters add host descriptors with their declared or inferred unit and the finite float32 range; the language has no authored parameter bounds syntax. Sampler settings use host descriptors. These descriptors do not extend the kernel parameter ABI. A preset cannot bind another preset or replace an asset, insert chain, or bus. Scene settings retain the engine's existing registry path support, and the first eight parameters an authored instrument declares are live scene, automation, route and macro targets through the registry slots `instrument.p1` to `instrument.p8` (see [live instrument parameters](../manual/modulation.md#live-instrument-parameters)); sampler configuration is not a scene parameter.

**Diagnostics:** `CICADA-PRESET-PARAM` reports unknown or structural parameters; `CICADA-PRESET-TYPE`, `CICADA-PRESET-UNIT`, and `CICADA-PRESET-RANGE` report invalid values; `CICADA-PRESET-TARGET` reports missing or incompatible targets. Each diagnostic carries file, line, and column. Duplicate declarations carry both locations. Library presets follow the same privacy, qualification, and hash checks as other library declarations.

**Example:** [Preset circuit](../../examples/presets/main.cicada) binds authored, acid, and imported presets and overrides a value on the track and in a scene. The imported library is vendored from the [library example](../../examples/libraries/main.cicada), with an added mixer preset.

**Limits:** An authored kit lane cannot apply numeric settings to a built-in recipe through the kit binding; use a `drums` track's lane values or a `builtin.bd` preset instead. Existing limits on effect instances still apply. Studio's Library panel can save a track's stored values as a preset. Semantic JSON and generated source contain resolved values; formatting the original source retains preset declarations.

## Performed timing and note gestures

**Status:** Implemented in source editions 1 and 2 and semantic formats /1 and /2.

```cicada
cicada 2
instrument glow {
  voice mono {
    let tone = mix(sine(pitch), saw(pitch), timbre)
    out = tone * env(gate, 400ms) * velocity * (0.5 + pressure * 0.5)
  }
}
track lead glow {}
pattern phrase performance length=3840ticks {
  note 60 at=17ticks length=703ticks velocity=82 {
    gesture at=0ticks bend=0ct pressure=0.2 timbre=0.5;
    gesture at=123ticks bend=127.5ct pressure=0.7 timbre=0.9 vibrato=14ct rate=7.25Hz;
  }
  note 64 at=19ticks length=1201ticks velocity=105;
}
scene main { lead=phrase }
song { main*2 }
```

**Meaning:** Each note has an independent start, held length, MIDI pitch, and
velocity. Optional gesture points are relative to its start and hold their
values until the next point. Moving a note carries its gesture. A plain note
may end with a semicolon instead of a gesture block. There are 960 ticks per
beat. Source order does not quantize the performance.

**Defaults:** Bend, pressure, and vibrato depth start at zero; timbre starts at
0.5. A gesture states `at`, `bend`, `pressure`, and `timbre` in that order.
`vibrato` and `rate` are optional. Vibrato with no rate uses 5 Hz; an explicit
zero rate pauses vibrato. A new note starts a fresh vibrato phase.

**Bounds:** A loop is 30…2^40 ticks with 1…512 notes and at most 65,536 gesture
points. Pitch is MIDI 0…127, velocity 1…127, bend −9600…9600 cents, pressure and
timbre 0…1, depth 0…9600 cents, and rate 0…100 Hz. Gesture ticks increase
strictly from zero through the held length. Gates of the same pitch cannot
overlap in one pattern. Playback also admits controller density before
rendering; [image version 17](kernel-image-v17.md) specifies the portable limit.

**Voice support:** Acid applies bend and vibrato. Authored synths also expose
pressure and timbre to their graphs, retaining mono priority or four-voice
polyphony. Modeled keys and piano accept performed notes without gestures.
Samplers and sample packs apply bend, pressure, and vibrato. Sample-pack
gestures use neutral timbre (0.5). A sample-pack note needs an attack zone at
its pitch and velocity. It can add `articulation=legato` or
`articulation=staccato` after velocity and any group field. Legato crossfades
between the sustain regions of neighboring looped notes. Staccato shortens
the release envelope. The default `sustain` articulation uses the recorded
attack and the pack's envelope. Unsupported voices,
non-finite controls, duplicate ticks, and edits that discard held data report
errors. Studio keeps the raw captured take available when an edit is refused.

### Shared gestures

Declare a named lane inside a performance and bind notes with `group=NAME`:

```cicada
cicada 2
instrument glow {
  voice poly {
    let tone = mix(sine(pitch), saw(pitch), timbre)
    out = tone * env(gate, 400ms) * velocity * (0.5 + pressure * 0.5)
  }
}
track lead glow {}
pattern phrase performance length=3840ticks {
  gesture-group breath {
    gesture at=0ticks bend=0ct pressure=0.1 timbre=0.5;
    gesture at=960ticks bend=150ct pressure=0.8 timbre=0.9;
  }
  note 60 at=17ticks length=703ticks velocity=103 group=breath;
  note 64 at=19ticks length=1301ticks velocity=87 group=breath;
}
scene main { lead=phrase }
song { main }
```

Lane times belong to the pattern loop. They continue to shape bound notes
after their gates close. Bend adds to each note's bend, pressure uses the
larger value, and centered timbre adds before clamping to 0…1. The note keeps
its own vibrato. Shared lanes have no vibrato/rate fields. Each new loop
starts neutral unless a point at tick zero supplies the initial value.

Names use lowercase letters, digits, underscores and hyphens, begin with a
letter or underscore, and contain at most 64 bytes. A performance may have
512 unique lanes. Shared points fall strictly before the loop end and share
the 65,536-point budget with note gestures. Moving a note keeps its binding;
resizing refuses to discard shared points. Grouped authored performances
retain eight voices unless another assigned pattern needs the existing
four-voice cohort mode. See [image version 18](kernel-image-v18.md) and the
[Held light example](../../examples/shared-gestures/main.cicada).
