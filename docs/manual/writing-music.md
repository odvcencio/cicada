# Writing music

Start with one voice, one pattern, and one scene. Then add another part when
you know what the first one should do.

```cicada
cicada 2

title "Night circuit"

tempo 138

key a minor

seed 4242

track bass fm_bass {}

track drums drums {}

pattern bassline {
  swing = 54%
  gate = 58%
  1 . 1 5 . 1 7, . | 1 . 1' 1 5 3 1 .
}

pattern beat drums {
  bd: X... x... X... x.x.
  sd: .... X... .... X..x
  ch: x.x. x.x. x.x. x.x.
}

scene main {
  bass = bassline
  drums = beat
}

song {
  main*8
}
```

This score makes a short bass phrase and drum groove, binds both patterns to a
scene, and plays that scene for eight bars. Check the score before you open it:

```sh
cicada check
cicada fmt --check
```

Run those commands from the project directory. `check` validates every score
in the project. `fmt --check` reports files that need formatting without
changing them.

## Split a score into files

List the files in `cicada.mod` when patterns or instruments need their own source file:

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

The [multi-file example](../../examples/multifile/main.cicada) puts scenes and the song in `main.cicada`, a phrase and patterns in `parts/patterns.cicada`, and instruments and tracks in `parts/voices.cicada`. Every file shares the project's declarations. References can point forward or into another file without an import. Each file must contain complete declarations.

The entry loads first; the remaining sources load in sorted path order. The entry is included even without its own `source` line. Files outside the explicit list are ignored. Paths must stay inside the project, including through symlinks; use ordinary relative paths without `..`, absolute paths, or globs. `license` stores one SPDX identifier, quoted or bare. `author` stores a quoted string. Both are optional. Existing manifests with only `project` and `cicada` keep working unchanged.

Run these commands from the example folder:

```sh
cicada check
cicada fmt --check
cicada explain main.cicada bass.level @1.1.1
cicada play main.cicada
cicada render main.cicada -o shared.wav --rate 48000 --bits 24
```

A command given any listed source loads the whole project. `check` reports errors at the right file, line, and column; a duplicate also identifies the first declaration. `fmt` keeps files separate and retains comments and source spelling. To migrate an edition-1 project, use `cicada fix --all`; the command checks the complete project before writing each file and upgrading the manifest.

Multi-file migration requires atomic file exchange, available on supported Linux and Windows filesystems. It refuses before writing project files when that operation is unavailable. Editor saves made during publication cause a revision conflict and rollback. Displaced versions and their `.revision` receipts remain in the project directory so writes through already-open editor handles can be recovered. If a later command reports an external write or incomplete save in a recovery file, close other editors, compare and merge that version with the project file, then move the recovery file and its receipt out of the project directory before retrying.

The language server uses unsaved buffers alongside the other listed files. Go to definition and rename work across files. Save As copies all sources and their assets. Studio opens a multi-file project from any listed score. Its Code lens lists every source file; edits there are checked, saved and undone for each file on its own, and the other files keep their exact bytes. Grid, scene and recording edits are written to the file that owns the pattern or scene, and grid and scene edits share one project history. See [Score and history](studio.md#score-and-history).

## Import a library

A library packages instruments, effects, kits, phrases, patterns, samplers, presets, and audio assets for reuse. The [library example](../../examples/libraries/main.cicada) imports `demo/tone` from the project's `lib/demo/tone/` folder. Its manifest uses `library` instead of `project`:

```text
library demo/tone
cicada 2
source "tone.cicada"
license "MIT"
author "Cicada contributors"
engine 2
capabilities 0
```

A library needs an explicit source list, license, and author. It has no entry score. `cicada` declares its source edition; `engine` declares its minimum engine edition and defaults to the source edition. `capabilities` is an unsigned engine capability bit mask, decimal or hexadecimal, and defaults to zero. This engine supports editions through 2 and no optional capability bits. Unsupported requirements produce `CICADA-LIB-CAPABILITY`. A library cannot declare tracks, scenes, songs, score headers, buses, clips, mastering settings, exports, or live controls; these produce `CICADA-LIB-DECL`. An optional source edition marker must match its library manifest. An importing score accepts libraries from the same or an older source edition. Edition-1 effect shorthand retains its processor kind as a qualified named effect; edition-2 library source still requires an explicit kind.

In a score, import the path and use its final path component as the namespace:

```text
import "demo/tone"
track lead tone.glass {}
scene verse { lead = tone.melody }
song { verse*2 }
```

Libraries can import other libraries. Imports in all files of a project or library share that scope. A library's unqualified references select its own declarations; dependency references use the imported namespace. Dependencies are not re-exported. Names beginning with `_` are private to their library; referring to `tone._hook` from outside it produces `CICADA-LIB-PRIVATE`. Import cycles produce `CICADA-LIB-CYCLE`.

Paths use slash-separated source identifiers. `builtin` is reserved as an import namespace and as the first component of a library path; built-in drum recipes such as `builtin.ch` remain available. Modeled kit pieces such as `model.kick` need no import and work in library sources and in scores with imports. An import whose path ends in `/model`, such as `acme/model`, binds the name `model`, so `model.kick` then means that library's `kick` and the engine piece is out of reach. Avoid a library path that is `model` or starts with `model/`: kit lanes read every target that starts with `model.` as an engine piece, so `import "model"` silently selects the engine piece and a library at `model/perc` fails with `unknown modeled drum`. Resolution checks embedded `std/` libraries, the project's `lib/`, and the user library in that order. The user library is Go's per-OS user config directory plus `cicada/lib`; `$CICADA_LIBRARY` overrides it. Direct imports from it are allowed. A project pin explicitly selects its vendored copy while a user copy exists. Otherwise, if the same path exists in more than one location, two imports share the same final component, or an import namespace conflicts with a local declaration, loading fails with `CICADA-LIB-SHADOW`.

Library assets live under the library's `audio/` folder. Their source paths resolve from that library root, and their own declared audio hashes are verified as well. Source and asset paths cannot escape the library through traversal or symlinks. `cicada convert` refuses library-owned audio with `CICADA-LIB-ASSET` before writing output. Keep the score imports until asset vendoring is supported.

Run these commands from `examples/libraries/`:

```sh
cicada lib update
cicada check
cicada explain main.cicada tone.glass
cicada explain main.cicada lead.level
cicada play main.cicada
cicada render main.cicada -o library.wav --rate 48000 --bits 24
```

`cicada.sum` is generated and tool-owned. Commit it with the score. Each non-comment line contains `PATH KIND sha256:HASH`, where `KIND` is `std`, `project`, or `user`. Records sort by path and include transitive imports. The SHA-256 input starts with `cicada.library/1` and a zero byte, then the manifest, listed sources, and every regular file under `audio/`, sorted together by relative path. Each path and its exact bytes are preceded by their unsigned 64-bit big-endian lengths. Absolute roots and timestamps are excluded.

Every load recomputes the hashes. Missing pins, changed content, and changed resolution kinds produce `CICADA-LIB-HASH` at the importing file, line, and column. `check` reports them; playback and rendering refuse them. After an intended edit, run `cicada lib update demo/tone` to update that pin, or omit the path to update every imported library and remove unused pins. The command prints the old and new location kinds and hashes. A targeted update leaves dependency pins unchanged; update those dependencies explicitly or update all imports. A loose score uses `cicada.sum` in its own directory. An update scan containing loose scores from different directories is refused with `CICADA-LIB-ROOT`; run from each score directory or add a shared `cicada.mod`.

The language server completes import paths and public qualified names and goes to definitions in library source. Unsaved library changes also trigger hash diagnostics. `explain` identifies the library behind a declaration or instrument value. Project-wide formatting and notation fixes keep imported library files untouched. Notation fixes, local rename, and parameter hover retain import context for loose and independent scores too. Notation fixes stop on changed library pins. Use `cicada lib vendor` to keep imported user libraries in the project; Save As does this automatically. See [Managing libraries](libraries.md). Version requirements are not supported.

## Tracks and patterns

A track chooses a sound source: a built-in voice, a declared mono or poly
instrument, or an authored drum kit. The built-in voices are `drums`, the grand
`piano`, the 21 [keyboard patches](keys.md) such as `fm_bass` and `poly_keys`,
the [modeled percussion](modeled-percussion.md) instruments, and `acid`. A
pattern describes steps for that source. The scene connects a pattern to a
track by name.

The default grid uses sixteenth-note steps. A 16-step pattern fills one bar;
`step = 1/8`, `step = 1/4`, or an exact triplet division changes its resolution.
Patterns may contain 1–64 expanded steps and repeat while their scene plays. `.` is a
rest. `|` groups cells for your eyes and does not add a step.

The supported key scales are `minor`, `major`, `dorian`, `phrygian`,
`harmonic`, `pent`, `mixo`, `blues`, `lydian`, `locrian`, `melodic`, and
`majpent`. Numbered pitches `1` through `7` follow the selected scale.
`pent` and `blues` have no degrees 2 and 6; `majpent` (the major pentatonic,
`1 2 3 5 6`) has no degrees 4 and 7. `melodic` is the ascending melodic
minor. Letter pitches such as `c#3` name an absolute
pitch. Unnumbered letter pitches use the instrument's home octave, which
defaults to 2. MIDI note C4 is 60. An apostrophe raises a pitch an octave; a
comma lowers it. Leave a space between a letter pitch and a tie or next pitch:
write `c3 - e3`, not `c3-e3`.

Pattern settings go inside the braces before the steps. `swing` ranges from
50% to 75% and defaults to 50%; `gate` ranges from 10% to 100% and defaults
to 55%. `transpose` changes note patterns by −24 to +24 semitones. A pattern
without its own `seed` inherits the project seed. The project defaults are
130 BPM, A minor, and seed 0.

## Degree accidentals and borrowed chords

A numbered pitch can carry an accidental: `b` lowers the degree by a semitone
and `#` raises it. Write it right after the number, before any octave mark:
`3b`, `6b`, `7b`, `4#`. This borrows a note from outside the key's scale and
still follows the key if you change it. In C major, `6b` is Ab, `7b` is Bb,
`3b` is Eb and `4#` is F#. Write `3b'` for the flat third an octave up. The
other order, `3'b`, is refused, because it would read as the note `3'` followed
by the note B:

```cicada-invalid CICADA-SYNTAX
cicada 2
key c major
track keys poly_keys {}
pattern bad notes {
  1 3'b 5
}
scene main { keys = bad }
song { main }
```

`cicada check` says `accidental after the octave mark in 3'b: write the
accidental before the octave mark: 3b'`. Letter pitches and chord pitches follow
the same rule: write `eb'`, not `e'b`, and `[1 3b' 5]`, not `[1 3'b 5]`.

A chord built on a borrowed note is a borrowed chord. In a major key, bVI and
bVII come from the parallel minor:

```cicada
cicada 2
tempo 96
key c major
track keys poly_keys { octave = 3 }
track bass acid {}
pattern chords notes {
  step = 1/4
  [1 3 5] - - - [6b 1' 3b'] - - - [7b 2' 4'] - - - [1 3 5] - - -
}
pattern roots acid {
  step = 1/4
  1 - - - 6b - - - 7b - - - 1 - - -
}
scene main { keys = chords bass = roots }
song { main*4 }
```

The bars are C major (C E G), bVI (Ab C Eb), bVII (Bb D F) and C major again.

A flat second is the Phrygian colour. In E minor, `2b` is F, so a chord on it
is a major chord a semitone above the tonic:

```cicada
cicada 2
tempo 84
key e minor
track keys poly_keys { octave = 3 }
track bass acid {}
pattern chords notes {
  step = 1/4
  [1 3 5] - - - [2b 4 6] - - - [1 3 5] - - - [2b 4 6] - - -
}
pattern roots acid {
  step = 1/4
  1 - - - 2b - - - 1 - - - 2b - - -
}
scene main { keys = chords bass = roots }
song { main*4 }
```

The chords are E minor (E G B) and F major (F A C). With `key e phrygian`, degree
2 is already the flat second, so you write plain `2`.

`4#` raises the fourth, the Lydian colour. Over C major it is F#:

```cicada
cicada 2
tempo 100
key c major
track lead acid {}
pattern lydian acid {
  1 . 3 . 5 . 4# . 5 . 3 . 1 . . .
}
scene main { lead = lydian }
song { main*2 }
```

Why these chords turn up in current songs, from the sources below, which do
not claim a single cause:

- Textbook pop and rock harmony lists bVI and bVII in several modal patterns:
  the Aeolian i-bVI-bIII-bVII, the lament i-bVII-bVI-V, the plagal chain
  I-bVII-IV-I, and bVI-bIII-bVII-IV-I (Open Music Theory, `[OMT-harmony]`,
  https://openmusictheory.github.io/popRockHarmony.html).
- bVII is the fourth most common chord root in a corpus of rock songs, and it
  is "quite rare in common-practice music" (de Clercq and Temperley, 2011,
  `[dCT11]`, http://rockcorpus.midside.com/2011_paper/declercq_temperley_2011.pdf).
- Tagg describes loops and shuttles in the Dorian, Mixolydian, Aeolian and
  Phrygian modes (`[Tagg]`, https://tagg.org/mmmsp/EverydayTonalityInfo.htm).
- No scholarly source was found for Phrygian or harmonic-minor colour
  in trap and drill, so this page does not say those styles use a flat second.

## Try the experimental guitar

Edition 2 can play the physical string and amp prototype with
`track lead guitar { experimental = on }`. It uses an experimental physical model; acoustic realism is unverified.

The [guitar riff](../../examples/expressive-guitar.cicada) demonstrates bends,
slides, palm mutes and clean versus driven amp settings. Render it with
`cicada render examples/expressive-guitar.cicada -o guitar.wav`, or open the
score in Studio. Native playback, the AudioWorklet and offline rendering all
run the model. `~` slides into the next pitch; a new note replucks the string.
Scene settings such as `lead.bend = 2` and `lead.damping = 0.8` change the
sounding string. Bend is in semitones and vibrato is in cents, both written
without a suffix. All six continuous controls smooth over 8 ms.

See [controls and limits](../spec/edition-2.md#experimental-guitar-voice).
Drive zero still has amp coloration. This voice models one string and a
generic amp; it does not emulate a measured guitar, circuit or cabinet.

## Change the tempo between scenes

A scene can set the song tempo. The change is a step on the bar line where the scene starts. In this score the first two bars play at 120 BPM and the last two at 66 BPM:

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

The tempo is a plain number from 20 to 300 beats per minute. It carries into later scenes until another scene sets it, so a run of short scenes with falling values gives a stepped slow-down. Playing from the start, seeking, and each pass of a looped song begin at the score's `tempo`. Synced delay times follow the tempo. The [scene-tempo example](../../examples/scene-tempo.cicada) steps from 120 down to 66 BPM, and `cicada midi` writes one tempo event for each step.

Scene tempo changes are steps; tempo ramps are not supported. Edition 2 also provides continuous `automate` lanes. Ordinary audio clips keep their recorded speed. In [Studio](studio.md), Session vocal comps with **Follow song tempo (keep pitch)** enabled are reprinted for tempo edits while preserving raw takes. Session count-in, punch recording, and comp placement follow the song's tempo map. See [scene tempo](../spec/edition-1.md#scene-tempo).

## Shape a note

Keep modifiers next to the note they change:

- `^` adds an accent on an `acid` track. Other voices ignore it; give them a
  `velocity:` row to vary their loudness.
- `~` slides into the next playable note. `acid`, authored synths and the
  guitar glide to the new pitch; the piano and the keyboard patches hold the
  first note until the next one starts.
- `*2` through `*8` retriggers the note that many times in one step.
- `?70` gives the note a 70% chance on each seeded pass.
- `-` ties the preceding note; `.` is a rest.

A note without `?` has a 100% chance. The legacy `%70` spelling is still
accepted; `cicada fix` changes it to `?70`.

Chance uses the pattern seed, track index, compiled pattern slot, pass number,
and step index. The same score therefore makes the same decisions in playback
and WAV export, independent of audio block size. All lanes of a drum pattern
use its compiled slot; a lane number does not replace the slot in the chance
hash. Changing a pattern's slot can change its seeded decisions.

You can reuse a phrase and transpose a use:

```cicada
cicada 2
track bass fm_bass {}
phrase hook { 1 . 1 5 }

pattern verse {
  use hook
  use hook +7
}

scene main { bass = verse }
song { main*8 }
```

Phrase uses expand before scheduling. Each use can repeat 1–64 times and
transpose by up to 24 semitones; the expanded pattern still has to fit the
64-step limit.

## Generate a starting phrase

`cicada gen` makes a deterministic bass phrase from a seed, key, and density
settings. It plays the `fm_bass` voice unless `--voice` names another, such as
`--voice piano`. Save the generated source and optional trace to separate files:

```sh
cicada gen --seed 4242 --key a --scale minor --trace -o generated.cicada > generated.trace.json
cicada check generated.cicada
```

Use a new output filename. The generator defaults to a 16-step phrase, a C
minor key, the AABA structure, and the `fm_bass` voice. It writes accents and
slides for every voice, but only `acid` sounds an accent, so
`--voice acid` is where `--accent-density` is most audible. The full option
ranges and defaults are in the
[generator reference](../spec/edition-1.md#phrase-generator-command).

## Write drum rows

Each drum row names one of the built-in lanes. `x` is a hit at velocity 100,
`X` is an accented hit at velocity 127, and `x1`–`x9` select stepped
velocities. `.` leaves a cell silent. Rows in one pattern must have equal
length; any lane you leave out is silent.

The built-in lanes are `bd`, `sd`, `ch`, `oh`, `cp`, `rs`, `lt`, `mt`, `ht`,
`cb`, and `cy`. An authored kit can route a lane to a custom instrument or to
its built-in recipe. See the [kit and lane reference](../spec/edition-1.md#authored-kits).

## Feel

`swing` moves every odd step of a pattern. Three more settings place a part
early or late on purpose, which is how a hand-played groove sits behind or
ahead of the grid.

| Setting | Where | Meaning |
| --- | --- | --- |
| `nudge = -8ms` | any step pattern | Moves every step of the pattern. Takes `ms` or `ticks`, from -120 ms to 120 ms or -240 to 240 ticks (a tick is 1/960 of a beat); a quarter-step limit applies as well (below). |
| `swing_ch = 74%` | drum pattern | Gives one lane its own swing, 50% to 75%. It replaces the pattern's `swing` for that lane. |
| `nudge_sd = 8ms` | drum pattern | Moves one lane. It replaces the pattern's `nudge` for that lane. |

The lanes are `bd sd ch oh cp rs lt mt ht cb cy`.

```cicada
cicada 2
tempo 90
key a dorian
track drums drums {}
track bass acid {}
pattern beat drums {
  swing = 57%
  swing_ch = 74%
  nudge_sd = 8ms
  bd: X... .... X.x. ....
  sd: .... X... .... X...
  ch: xxxx xxxx xxxx xxxx
}
pattern line {
  nudge = -6ms
  1 . . 1 . . 5 . 1 . . . 4 . 5 .
}
scene main { drums = beat bass = line }
song { main }
```

This is `examples/feel/lane-swing.cicada`. The hats swing at 74% while the
rest of the kit swings at 57%, the snare lands 8 ms late, and the bass line
sits 6 ms ahead of the beat.

What you hear:

- A late nudge delays the part by that amount. A lane swing is a swing of
  the pattern's step: on a 16-step bar it moves the odd sixteenths. For
  eighth-note swing, write the pattern with `step = 1/8`.
- An early nudge cannot start a note before the song does, so Cicada starts
  every other step pattern later by the same amount. In the example, the bass
  line plays on the grid and the drums play 6 ms after it, so the bass is 6 ms
  ahead of the drums. The first hit of the song is late by at most the
  earliest nudge, which is never more than a quarter of a step.
- Automation, modulators, scene settings and scene tempo changes do not move
  with the shifted patterns, so against the notes they sound early by that
  amount.
- Only what plays counts. A pattern that no scene or placement uses, and a
  drum lane that has no hit, do not move the song, however early they are
  nudged. `check` still validates their values.
- A nudge in milliseconds is converted to ticks at the score's `tempo`. After
  a scene tempo change the same number of ticks lasts a different number of
  milliseconds.
- A nudge is at most a quarter of its pattern's step, which is tighter than
  the 120 ms range on a short step: a `1/16` pattern at 90 BPM has a step of
  about 167 ms, so its limit is about 41 ms (60 ticks). `check` refuses a
  nudge past that, and a nudge plus a swing that would push a hit into the
  next step.
- A song that does not loop releases its last note at the song end. A late
  nudge moves the note on but not that release, so it shortens the last note
  by the nudge.
- A `nudge` written in milliseconds is stored in ticks when Cicada writes a
  copy of the pattern (`duplicatepattern` with a track, `varyplacement`,
  `cicada convert`). The copy sounds the same at the time, but after a later
  `tempo` change the copy and the original differ, because the original keeps
  its milliseconds.

`check` refuses an early nudge in a score that also has a performance
pattern, an `arp`, `chord`, `scale_lock` or `strum` pattern, or an audio
clip, because those do not move with the shifted patterns. Nudge the other
patterns later instead. A performance, arp, chord or strum pattern takes no
`nudge` at all.

Nudge and lane swing play in the native engine only. `cicada check --profile
browser` refuses them, and `cicada render` uses the scheduled engine for
them. `cicada midi` and `cicada events` write the same ticks as the render.
Consolidating placements whose patterns use them is refused.

## Define an instrument

Use an instrument when you want a sound made from Cicada's typed synthesis
primitives. A `voice mono` or `voice poly` block has ordered `let` bindings and one audio
output. Parameters and inputs carry types and units, so a frequency cannot
silently be used where a time value is expected.

```cicada
cicada 2
instrument glassbass {
  octave = 2
  param cutoff = 720Hz
  param bite = 0.65
  voice mono {
    let osc = saw(pitch)
    let shape = env(gate, 380ms)
    out = ladder(osc, cutoff, bite) * shape
  }
}

track lead glassbass { cutoff = 900Hz }
pattern lead-a { 5 . 3 . 1 . 3 . }
scene main { lead = lead-a }
song { main*4 }
```

Graphs have at most 128 nodes and 32 stateful nodes. Scalar `voice poly` patterns
provide eight independent notes and release tails; chord patterns share four
slots. Authored `adsr` releases continue after note-off, until they finish or
a new note needs the slot. In Studio, try **Celesta** in **Library → Sounds → Keys**.
Its `steel` control sets the strength of the metallic overtones and `felt`
sets the noise of the hammer touching the bar. Adding a patch
saves its editable graph and a new track together. Use `adsr` for sustained
amplitude and filter envelopes, `pulse` for variable-width oscillation, and
`svf` for resonant lowpass filtering. The mixer provides stereo positioning,
delay, and reverb. Polyphonic note patterns support two to four pitches in
brackets, such as `[c4 e4 g4]`, with shared articulation and ties. Studio's grid
can edit those chord pitches. Live note-take commits currently support single
notes; author chords in the grid or source instead. See
[Composing a complete song](composing-songs.md) for chord voicing and mixed grids.

Envelope time affects body as much as attack. `env(gate, 200ms)` is a
percussive decay that reaches about −40 dB in 200 ms while the gate is held;
note-off shortens its decay. Built-in drum `decay = 200ms` uses an exponential
time constant and reaches about −8.7 dB in that interval. Use `adsr` for
sustained keys and pads, and compare decay slopes when moving a drum recipe
between an authored graph and a built-in drum.

Use `comb(noise() * env(gate, 1ms), 1 / pitch, 0.995, 0.5)` for a plucked
string: a short noise burst excites a damped feedback loop. `1 / pitch` is
typed as milliseconds. `delay(sound, 60ms)` adds a slapback tap. Each primitive
reserves 16 KiB of ring storage, and each voice can contain at most four.
Delay and comb times use the graph's processing rate, twice the render rate in oversampled graphs (`adsr`, `pulse` or `svf`), so the longest tap halves there.
The [pluck example](../../examples/pluck.cicada) combines both operations;
[graph delay limits](../spec/edition-2.md#graph-delays-and-plucked-strings)
describe interpolation, time bounds, and current synthesis limits.

`ddsp(pitch, loudness)` renders a quantized neural reed from eight harmonics and
filtered noise. Use `env(gate, 620ms) * velocity` for linear loudness. Inside an oversampled graph DDSP still runs at the
output rate, so adding an envelope or filter never changes its pitch. The
[neural reed example](../../examples/neural-reed.cicada) runs in the native and
WASM kernels; its [model documentation](../../kernel/voice/ddsp/README.md)
describes the original CC0 training data, pinned weights, and validation.

The [instrument reference](../spec/edition-1.md#instruments-and-voices) lists
every primitive signature.

## Make an arrangement

Scenes give named patterns to any tracks they mention. A missing assignment
keeps that track's current pattern. `stop` stops a track, and `off` is an older
spelling of the same action; `keep` is an explicit no-change action. A song
plays scenes in order:

```cicada
cicada 2
track bass fm_bass {}
track drums drums {}
pattern bassline { 1 . 3 . }
pattern beat drums { bd: X... }

scene verse { bass = bassline drums = beat }
scene break { bass = bassline drums = stop }
song { verse*8 break*2 verse*8 }
```

Each song entry defaults to one bar and can last 1–999 bars. In Studio you can
launch a scene or pattern live and change the song lane without leaving the
source; the [Studio chapter](studio.md) explains those controls.

## Keep score files clear

Use `cicada fmt -w main.cicada` to write the canonical formatting. `cicada
fix main.cicada --check` reports whether legacy source spellings need
rewriting, even when the manifest already selects edition 2. `cicada fix
main.cicada` applies a meaning-preserving rewrite. If other edition-1 scores
share the folder, `fix` lists them and refuses the single-file change; run
`cicada fix --all` from the project folder to migrate them together. Both
commands check that the score parses and compiles. The specification lists every
[edition-1 spelling migration](../spec/semantic-model.md#cicada-fix-and-migrations).

The public [`examples/`](../../examples/) directory includes grooves, keyboard
patches, custom instruments, and effect routing. The
[demo songs](../../examples/songs/README.md) develop those pieces into complete
forms with composition notes and editing exercises.

## Audio assets and samplers

Use edition 2 in `cicada.mod` to describe audio files, clip regions and a sampler.
Generate a complete example and its 9,644-byte mono PCM16 WAV from the repository root:

```sh
GOWORK=off go test ./testdata/audio-assets -run TestGenerateExample -args -out /tmp/cicada-audio-example
cicada check /tmp/cicada-audio-example/main.cicada
cicada fmt /tmp/cicada-audio-example/main.cicada
```

The Go test helper writes `cicada.mod`, `main.cicada`, and `audio/example.wav`.
The generated score contains the exact hash of the generated bytes. Its core declarations are:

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

`vocal-a` trims the first 10ms from a 100ms recording. Its end is the exclusive
source frame 4800. The `vox` audio track binds that clip in `verse`; the `chops`
track plays notes through `vocal-hit`. The sampler root `c3` is MIDI note 48,
with eight voices and one-shot mode. Use `mode = loop` for a whole-asset loop.

A sampler plays a note by reading its asset faster or slower than recorded, at
0.125 to 8 times the asset's rate over the output rate. A 48 kHz asset therefore
plays from 24 semitones below its root to 34 above at every output rate (44.1,
48 and 96 kHz): `vocal-hit` plays MIDI 24 to 82, `c1` to `a#5`. `check` reports a
note outside that range as `CICADA-SAMPLER-RANGE`, with the range as `expected`:
an error when the note cannot play at 48 kHz, where `render` renders by default,
and a warning when only 44.1 or 96 kHz fails. A clip plays its asset at the
recorded pitch, so its asset must be recorded at 12 to 192 kHz.

`check` hashes every asset and checks the WAV header against the declared rate,
channels and frame count. Asset paths resolve from the directory containing the
nearest `cicada.mod`, including scores in subdirectories. Exact `frames` literals
support sample editing; seconds and milliseconds must land on exact source frames.

A clip also takes `fade_in_shape` and `fade_out_shape` (`linear`, the default,
`power` for an equal-power fade, or `smooth`) and `reverse = on` (default `off`),
which plays the region backwards: the fade-in, offsets and gain apply to the
reversed audio. In an arrangement, a placement on an audio track takes
`gain` (-60 to +24dB, added to the clip's gain; the sum must stay in that range)
and `offset` (frames, `s` or `ms`, exactly 0 to one frame less than the region),
which starts the placement that far into the clip. An offset inside the clip's
fade-in is refused (`CICADA-CLIP-RANGE`); one at or past its end starts with no
fade-in. `place a vox vocal-a { at = 480ticks length = 960ticks gain = -6dB offset = 2400frames }`
plays `vocal-a` 6dB quieter, starting 2400 frames in. A pattern placement refuses
both fields. Placement gain, offset and `reverse` play the same in the browser and
natively; a `power` or `smooth` fade renders only natively, and
`cicada check --profile browser` refuses it. A reversed region is held in memory
(it counts against the 64 MiB resident audio budget), so `reverse` refuses a region
too long to fit.

The host prepares these assets before playback. Native playback and offline rendering support audio tracks and declared samplers; project images carry prepared PCM within the 2 MiB image limit. Streamed PCM uses a separate host reader.


## Standard libraries

Cicada embeds four MIT-licensed source libraries in its host binary. Use
`cicada lib list` to see their paths alongside project and user libraries.

| Import | Contents | Complete example |
| --- | --- | --- |
| `std/afterglow` | `ember` tine keys, `current` bass, `flash` lead, `vapor` pad, `wire` pluck | [Sound desk](studio.md#build-a-sound-and-check-a-master) |
| `std/racks` | 16 effects for track inserts, sends and mastering | [Sound desk](studio.md#build-a-sound-and-check-a-master) |
| `std/synth` | `glassbass`, `nightbass`, `tymbal`, `subline`, `glass` graph instruments | [Standard synth](../../examples/std-synth/main.cicada) |
| `std/drums` | `kick`, `circuit-kick`, `snare`, `hat`; authored `steel` and `circuit` kits | [Standard drums](../../examples/std-drums/main.cicada) |
| `std/drum-machines` | `boom-kit`, `punch-kit`; original drum kits (older names `eight-oh-eight`, `nine-oh-nine` still work) | [Classic Drum Study](../../examples/drum-machines/main.cicada) |
| `std/fx` | `drive`, `delay`, `reverb`, `comp` defaults for inserts, sends, and bus compression | [Standard effects](../../examples/std-fx/main.cicada) |
| `std/presets` | `acid-squelch`, `acid-round`, `acid-bite`; built-in drum-kit `kit-tight`, `kit-roomy`, `kit-lofi` presets | [Standard presets](../../examples/std-presets/main.cicada) |

Use the same four controls across the five Afterglow instruments.
Colour adjusts brightness and motion sets the amount of movement.
Velocity, pressure and timbre shape individual notes. Try switching
`ember` to `wire` while keeping the chain and performance.

```text
cicada 2
import "std/afterglow"
import "std/racks"
track keys afterglow.ember {
  colour = 0.61
  motion = 0.34
  attack = 8ms
  release = 470ms
  insert = racks.keys-warmth -> racks.keys-chorus
  send racks.dotted-echo = -21dB
  send racks.bright-plate = -18dB
}
master {
  insert = racks.master-glue -> racks.master-width -> racks.master-clip -> racks.master-limiter
}
```

For a filtered bass graph from the Glassbass study:

```text
cicada 2
import "std/synth"
track bass synth.glassbass { cutoff = 680Hz }
```

For the three graph drum voices from Circuit kit, grouped into one kit:

```text
cicada 2
import "std/drums"
track beat drums.circuit {}
```

For a drive insert, delay and reverb sends, and music-bus compression:

```text
cicada 2
import "std/fx"
track bass fm_bass {
  insert = fx.drive
  send fx.delay = 0.3
  send fx.reverb = 0.35
}
bus music { insert = fx.comp }
```

A track line names a send by its effect (`send room = -12dB`). A scene,
`automate` lane, route or macro names it by its effect or its return: `bass.send.delay`
is the send to the delay or tape return, and `bass.send.reverb` is the send to
the first reverb the score declares. A send to a later reverb has no such path
yet and is refused there; `cicada explain` says which effect a send path feeds.
For the same reason a delay may not be named `reverb`, and a reverb other than
the first may not be named `reverb` or `delay`.

For delay and reverb sends, use `mix = 1` on the effect and set the wet amount
with the track's `send` level. The `std/fx` returns already use this setting.
A lower effect `mix` adds a dry copy through the return while reducing the
delayed or reverberated sound; it can make a send seem quieter and narrower.
For an insert, use `mix` to blend the processed signal with its dry input.

Delay `pingpong = true` folds the **wet input** to mono using the average of
left and right. Its first echo starts on the left after `time`, the next echo
crosses to the right, and later echoes continue alternating. The first echo
keeps the per-channel peak of a centered source; its energy is now on one side,
so this is not a loudness-compensated stereo return. Adjust the send level to
taste. Stereo sources are folded down too: opposite-polarity, side-only audio
cancels in that wet input. Use `pingpong = false` for independent stereo echoes
that preserve the input channels. The dry signal keeps its original stereo
image in either mode. `width = 0` centers the wet echoes, while `width = 1`
retains the full left/right movement. Changing ping-pong mode fades its input
and feedback routing rather than replacing an active tail abruptly.

All four Drive shapes (`soft`, `hard`, `fold`, and `diode`) use 2× oversampling
to reduce distortion harmonics folding back into the audible range. This also
applies to soft saturation; a low tone setting alone cannot remove distortion
that has already folded into lower frequencies.

For an acid sound and a short-decay built-in drum kit:

```text
cicada 2
import "std/presets"
track bass presets.acid-squelch {}
track beat presets.kit-tight {}
```

Add patterns, a scene, and a song as in the complete examples. Track and scene
values can override preset values. `acid-round` uses a darker cutoff and square
wave; `acid-bite` uses a brighter cutoff, more resonance, and shorter decay.
`kit-roomy` extends the drum decays; `kit-lofi` lowers the kick tuning and darkens
the snare and hats. These kit presets target built-in `drums`; authored kits keep
their source graphs. See the [std README](../../project/std/README.md) for source
origins and import paths.

Run `cicada lib update` before the first check or render, and commit `cicada.sum`
with the score. Std imports are pinned with `kind std` and a hash of the exact
embedded manifest and source bytes. Upgrading Cicada does not rewrite the pins.
If that binary ships changed std content, `cicada check` reports
`CICADA-LIB-HASH`; playback and rendering refuse it. Review the change and run
`cicada lib update std/presets` to accept the new bytes, or omit the path to
re-pin every import. Unchanged content keeps its hash. Std source compiles on the
host and leaves the WASM audio kernel unchanged.

## Reuse values with a preset

A preset keeps a named set of values for an existing sound. Define it in your score or in an imported library:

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

preset shimmer-keys {
  instrument = builtin.tine_ep
  tremolo = 0.6
  tremolo_rate = 5Hz
}

track lead glassbass.bright { bite = 0.65 }
track keys shimmer-keys { tremolo = 0.4 }
pattern melody { 1 . 3 . }
scene verse { lead = melody keys = melody }
song { verse }
```

`glassbass` must be a declared instrument. A library target can use a qualified name such as `tone.glass`. Library presets are also qualified at use: `track bell tone.soft {}`. Their source bytes are included in the library's `cicada.sum` hash, so changing a preset requires an explicit `cicada lib update`.

Values resolve in this order: registry default, instrument default, preset, track setting, scene setting. In the score above, `keys.tremolo` starts at the registry default 0, the preset raises it to 0.6, and the track setting lowers it to 0.4; a scene setting would replace all three. Run `cicada explain examples/presets/main.cicada bass.cutoff @2` to see every layer in one score: there a scene setting of 1400Hz overrides both the preset's 900Hz and the track's 1100Hz. Authored numeric parameters use their instrument defaults; they have no separate registry default. Scene settings support the engine's existing registry paths, including built-in voice and mixer parameters.

For built-in drums, target `drums` and use lane-prefixed names such as `bd_tune` and `sd_decay`. To save one lane's values, target `builtin.bd` and use `tune` or `decay`; a track using this preset resolves to the same drum track with those lane values. An authored kit can bind an authored instrument preset to a lane. Kit presets can set mixer values. Use a drums track for built-in recipe settings; kit bindings cannot change those settings yet.

For effects, use `preset warm { instrument = builtin.drive gain = 18dB mix = 0.75 }` and `fx grit warm { mix = 0.8 }`, then route the declared effect as usual. A declared effect can also supply defaults for an effect preset. An unreferenced effect used this way supplies defaults without creating a second runtime instance; a routed or scene-addressed target stays active. Existing effect instance limits still apply.

A sampler preset targets a declared sampler and can change `root`, `mode`, `voices`, and mixer values. Track settings can override those values. The asset remains the sampler's original asset. The built-in `audio` target accepts mixer values. The experimental guitar is not a score voice in this edition.

Presets cannot add DSP expressions, change routing, replace an asset, or inherit another preset. Unknown parameters, wrong types or units, out-of-range values, and a voice preset used as an effect (or an effect preset used as a track) produce typed errors with file, line, and column. Built-in bounds come from the shared registry. Authored parameters retain their declared units and must fit finite float32; authored bounds are not declared in this edition.

The language server completes preset targets and their parameters, including imported instrument parameters. `cicada fmt` preserves preset declarations; conversion to semantic JSON or generated source writes their resolved values. Try [Preset circuit](../../examples/presets/main.cicada) for an authored instrument preset, an acid preset, and a preset imported from the vendored examples library.

Studio's Library panel can save a track's stored values as a preset; see [Library](studio.md#library). You can also write the declaration in the score editor. Use the [library commands](libraries.md) to manage declarations in libraries.
