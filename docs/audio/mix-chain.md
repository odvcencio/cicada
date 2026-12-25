# Opt-in mix chain

The new `kernel/fx/pro` package prepares a stereo chain in this order: four-band parametric EQ, linked compression, transient shaping, stereo width with optional bass centering, early reflections plus an eight-line FDN tail, and a true-peak lookahead limiter. Controls are fixed when the chain is prepared; `Process` and `Reset` allocate no memory. Zero parameters are an exact zero-latency bypass.

Native hosts assign a prepared chain to `engine.Config.MasterProcessor` before `engine.New`. The engine runs it after master gain and before the existing master safety limiter. `MasterProcessorLatencyFrames` reports its additional delay. Project image encoding rejects a prepared processor, because it contains host-owned state that cannot be silently omitted.

Browser hosts can load the optional `cicada-mix.wasm` companion module separately from the core. `host/promix/processor.mjs` prepares it before the AudioWorklet starts and copies stereo blocks of up to 128 frames without making new typed-array views during processing. Preparation, compilation, fetches and controls belong outside the callback. The companion adds download bytes and memory; its size is reported separately and does not change the default core's size gate of 332,139 bytes raw and 120,863 bytes Brotli. The core retains these size gates; saved track effects use a separately negotiated project-image capability.

Build and exercise the actual TinyGo module:

```sh
make -f tools/audio/mix.mk mix-wasm mix-wasm-test
```

Audition every processor with the same score, `examples/pro-mix.cicada`:

```sh
go run ./cmd/cicada-mix -score examples/pro-mix.cicada -preset dry -o before.wav
go run ./cmd/cicada-mix -score examples/pro-mix.cicada -preset mastering -lufs -14 -o after.wav
```

Other presets are `eq`, `compressor`, `transient`, `width`, `reverb`, and `limiter`. `-gain-db` sets the input gain for a limiter stress audition. The offline adapter compensates processor latency and drains delayed final samples, so paired files remain aligned.

The EQ implements peaking, shelving, highpass and lowpass biquads using the [W3C Audio EQ Cookbook](https://www.w3.org/TR/audio-eq-cookbook/). Compression reuses Cicada's existing soft-knee stereo detector. Transient shaping has 1 ms of lookahead. Width preserves the mid signal and optionally removes low-frequency side energy. The reverb adds independently timed stereo early reflections and wet width to the existing modulated FDN. These are useful controls, not measured emulations of a named commercial processor.

The limiter reconstructs intersample peaks with a finite polyphase windowed-sinc detector, applies linked smoothed gain, and leaves a conservative reserve below the requested ceiling. Finite reconstruction cannot guarantee a universal brickwall ceiling. The default limiter adds interpolation and lookahead latency; the API returns the exact number of frames.

`NormalizeStereo` is a two-pass host operation. It measures BS.1770 integrated loudness, applies a static gain within the true-peak constraint, and reports the achieved result and whether the target is reachable. It preserves crest factor and can therefore miss an ambitious target. Live limiting does not normalize a programme to LUFS. Review the JSON report rather than assuming the requested LUFS was reached.

Integrated loudness requires a complete 400 ms gating block; shorter programmes report no integrated loudness.

## Score master effects

A score can declare each processor and order it on the master. Native playback,
WAV export, and stems export prepare these effects before audio rendering.
Studio shows the saved chain, followed by the built-in safety limiter.

```cicada
cicada 2
track bass fm_bass {}
pattern pulse { 1 . 3 . 5 . 3 . }
scene main { bass = pulse }
song { main*16 }
fx tone eq { type = highpass frequency = 25Hz q = 0.707 }
fx glue comp { threshold = -18dB ratio = 2 makeup = 1dB }
fx punch transient { attack = 2dB sustain = -1dB }
fx stereo width { amount = 1.08 bass_mono = 100Hz }
fx ceiling limiter { ceiling = -1dBTP lookahead = 3ms release = 100ms }
master { insert = tone -> glue -> punch -> stereo -> ceiling }
export broadcast { loudness = -23LUFS true_peak = -1dBTP normalize = off }
```

### Choosing `bass_mono`

`bass_mono` removes side signal below the frequency you give. The audition's
`low_end_not_mono` advice fires when `stereo_mix.low_side_vs_mid_db`, the side
level below 100 Hz against the mid level, is above -20 dB. The example above
needs no `bass_mono` at all: its bass is in the centre, and the audition reads
-37.8 dB without it. A bass that is panned has side energy in every band, and
`bass_mono = 100Hz` does not clear it.

Measured with one `fm_bass` track at octave 2 playing A2, `amount = 1`, and the
width effect as the only master insert, in `cicada audition --json` (the value
is `low_side_vs_mid_db`; a value above -20 fires the advice):

| Bass `pan` | No `bass_mono` | 100 Hz | 150 Hz | 200 Hz | 300 Hz |
| --- | --- | --- | --- | --- | --- |
| 0 (centre) | -37.8 | -44.9 | -49.8 | -54.2 | -60.9 |
| 0.3 | -12.8 | -20.0 | -24.9 | -29.3 | -36.0 |
| 0.6 | -6.0 | -13.2 | -18.1 | -22.5 | -29.2 |
| 1 (hard right) | 0.0 | -7.2 | -12.1 | -16.5 | -23.2 |

Read it this way:

- A centred bass needs nothing; leave `bass_mono` at 0.
- A bass panned 0.3 passes at 100 Hz only by rounding (-20.0 dB); use 150 Hz.
- A bass panned 0.6 still fires at 100 Hz and at 150 Hz; it passes at 200 Hz.
- A hard-panned bass needs 300 Hz, which also centres the low mids. Move the
  bass toward the centre instead.

So a panned or wide low part needs `bass_mono` of 150 to 200 Hz for a moderate
pan, and more as the pan grows. Measure your own mix: the figure depends on how
much of the part's energy sits below 100 Hz, and this table covers a panned bass only.

For a steeper filter (24 or 48 dB per octave), use a side EQ: see EQ on the
mid or the side below.

Run `cicada render score.cicada --export broadcast --bars 16 -o broadcast.wav`.
The export target uses the existing iterative BS.1770 loudness renderer and
measures the delivered WAV. Live playback does not apply programme normalization.
An unreachable target returns an error instead of claiming success. This
one-track bass cannot reach a −14 LUFS streaming target, because the renderer
adds at most 12 dB of export gain, so the example asks for the −23 LUFS
broadcast level.

### Export loudness targets

A loudness target (`--loudness`, or an `export` block with `loudness`) renders
the score in up to six passes. Each pass measures the delivered WAV and adjusts
one static gain. That gain is makeup gain into the master chain's last limiter,
not gain into the mix: every master insert ahead of that limiter (an EQ, a
compressor, a transient shaper, a width stage, a convolution) runs exactly as
it does in playback, sample for sample, so the export keeps the dynamics you
mixed and heard. Both renderers place the gain the same way.

| Master chain | Where the gain goes | What holds the true-peak ceiling |
| --- | --- | --- |
| None | At the master input, with the master `level`. | The search cuts the gain until the true peak is at or under the ceiling. It keeps crest factor, so an ambitious target can miss and returns a shortfall error. |
| No limiter | After the whole chain, ahead of the safety limiter. | The same as with no chain. |
| Contains a `limiter` | Ahead of the chain's last limiter, after every insert before it, except that a `clipper` directly before that limiter takes the gain first (see [Clipper](#clipper)). Inserts after the last limiter follow it, as written. When the last limiter is the first insert, or the clipper before it is, the gain goes in at the master input, which is the same place. | Your last limiter. The extra level reaches it, so it reduces peaks and a punchy mix can get louder than its natural crest allows. |

Until November 2026 the gain went in at the master input whenever the chain had
a limiter, and on the scheduled renderer (arrangements, audio clips, serial
track effects, sample packs) also when it had none. A compressor ahead of the limiter then met a signal up to 12 dB hotter in
the export than in playback, compressed harder, and the export came out flatter
than the mix. A song whose master compressor's threshold was raised to make up
for that is now compressed less in the export than before; lower the threshold
back to what sounds right in playback. Exports of chains with nothing ahead of
the limiter, and renders without a loudness target, are unchanged.

Without a limiter the always-on safety limiter holds the samples at -0.3 dBFS,
so a hot mix shows almost the same true peak whatever the gain, and cutting by
the true-peak excess alone moves it slowly. When a pass's pre-limiter peak
(`levels.pre_limiter_peak` in `cicada render --json`) is above that ceiling,
the search cuts by the largest of: the true-peak excess plus 0.05 dB, the
loudness overage, and the pre-limiter peak over the lower of -0.3 dBFS and the
true-peak ceiling plus 0.05 dB. When the pre-limiter peak is at or under it,
the cut is the true-peak excess plus 0.05 dB, as before. A render that ends
over the true-peak ceiling is not kept: no file is written at the output path,
and the error `true_peak_over_ceiling` says so. Other shortfalls still write
the best pass.

Without a limiter, a target that the render misses at the true-peak ceiling
ends its error with the fix: add a limiter at the export's true-peak ceiling
as the last master insert, such as `fx ceiling limiter { ceiling = -1dBTP }`
with `master { insert = ceiling }`. `cicada render --json` reports it as the
code `loudness_shortfall_at_true_peak_ceiling` with a `remedy` that holds the
exact score text for that score and ceiling, and the `addeffect` intent that
makes the same change with `cicada apply`
([agent formats](../manual/agents.md#render---json)).

With a limiter in the chain, the renderer keeps two guard rails:

- The export gain is capped at +12 dB. All of it reaches the last limiter: no
  compressor ahead of it takes part of it back, so the same cap now buys more
  loudness than it did when the gain drove the whole chain.
- The last limiter's gain reduction is held to 6 dB or less. Ordinary
  streaming masters use a few dB of limiting; 6 dB is the upper end. Only the
  last limiter counts, because only it sees the export gain: a limiter ahead
  of it runs as in playback, whatever the target.

A target that needs more than either limit stops short and returns a shortfall
error that names the limit that bound. The WAV from the best pass is still
written (Studio keeps it as a separate shortfall file). When even a render
that breaks a limit is too quiet for the target, and the best render is within
0.5 dB of the reduction maximum, the search stops instead of using all six
passes: more gain into the last limiter would only limit harder.

Every missed target names the limit that stopped it. Besides the two guard
rails and the true-peak ceiling, there are two more: without a limiter the
gain never exceeds +24 dB, so a very quiet mix stops there
(`loudness_shortfall_at_gain_maximum`: raise the mix level), and the search
stops after six passes (`loudness_target_missed_at_pass_limit`: the message
gives the tolerance that would accept the best pass). When a louder pass broke
a limit, the message says which, at what gain and loudness. The render
summary reports the applied gain, the gain stage (`before_last_limiter` when
the chain has a limiter, `before_clipper` when a clipper directly before the
last limiter takes the gain, `master_input` when nothing in the chain runs
ahead of it, `post_chain` when the chain has no limiter),
the last limiter's largest gain reduction, and the largest gain reduction of
any limiter, the safety limiter included. Review these numbers and run
`cicada verify-wav` on the result.

Only the first pass synthesizes the mix, on both renderers and with or without
a master chain. It stores the signal at the gain point in a temporary file next
to the output, and later passes play that signal back through the export gain
and everything after it. When the gain goes in inside the chain, that signal is
the output of the inserts ahead of the gain point, so a later pass runs only
the gain, the last limiter, any inserts after it and the safety limiter. Without
a chain, when the last limiter is the first insert, or when a limiter runs
ahead of the last one (its reading counts in the report), the stored signal is
the summed buses before the master `level`, and a later pass runs the whole
master stage again. A pass whose gain differs from an earlier pass's by less
than the renderer's gain can show is not rendered at all: it reuses that pass's
audio and measurement. The result matches rendering every pass in full, byte
for byte. The render summary counts the full syntheses, the cached replays and
the repeated passes, and lists each pass's gain, loudness and true peak.
`CICADA_RENDER_NO_REUSE=1` turns the reuse off, so every pass synthesizes the
song (see the [CLI reference](../cli.md)).

The file takes about 23 MB per minute at 48 kHz, counted from the start of the
song to the end of the exported range plus its tail, so an export of the last
bars of a long song stores the whole song up to them. It stays until the export
ends, on the same disk as the export's two other temporary WAV files (one holds
the pass being rendered, the other the best pass so far). On a nearly full disk
it can take space that those files need, so the export frees it as follows:

- If the export cannot create the file, or a write to it fails, it renders every
  pass in full.
- If a pass, or the copy of a pass to the best-pass file, fails while the file
  exists, the export deletes the file, repeats that step without it, and renders
  every later pass in full. A pass fails when its render, its sync to disk or its
  close fails, or when the stored signal cannot be read back.
- If the repeated step fails too, the export stops with that error.

Passes rendered without the file take longer, but the WAV and the report are the
same.

The same renderer serves `cicada render --export`, `--loudness`, and Studio's
export. `cicada stems` does not apply loudness targets. The built-in safety
limiter (ceiling -0.3 dBFS) still follows the chain in both modes.

| Kind | Controls (defaults; ranges) |
| --- | --- |
| `eq` | `type = peak` (`peak`, `low_shelf`, `high_shelf`, `highpass`, `lowpass`); `frequency = 1000Hz` (10 Hz to 0.45 × render rate); `q = 1` (0.1–20); `gain = 0dB` (−24 to +24 dB). Declare separate EQ effects for multiple bands. |
| `comp` | Existing compressor controls: `threshold`, `ratio`, `knee`, `attack`, `release`, `makeup`, `detect`, `mix`. Master compression detects its own stereo input. |
| `transient` | `attack = 0dB`, `sustain = 0dB` (−18 to +18 dB); `fast = 1ms` (0.1–10 ms), `slow = 30ms` (10–100 ms, greater than fast), `release = 120ms` (20–1000 ms). |
| `width` | `amount = 1` (0–2); `bass_mono = 0Hz` (bypass, or 20–500 Hz). |
| `limiter` | `ceiling = -1dBTP` (−12 to 0 dBTP); `lookahead = 3ms` (1–10 ms); `release = 100ms` (20–1000 ms). |
| `convolution` | An `asset` name, or a built-in `preset` (`hall`, `plate`, `room`, `chamber`, `spring`); `mix = 0.15` (0–1); `partition = 128frames` (power of two, 64–2048). See [score impulses](convolution.md#score-impulses). |

A convolution can also sit on a track or a group bus: declare
`fx hall convolution { preset = hall mix = 0.3 }`, then `insert = hall` on the
track or bus. A track or bus insert takes a preset; an impulse response from an
asset works on the master only. Its `partition` is also its latency, and the
engine delays every other track to match. That delay is at most 4096 frames, so
`check` refuses a score in which one track's inserts, with those of the buses it
feeds, run more than 4096 frames longer than another track's, at 44,100, 48,000
or 96,000 Hz; the message names the rate, the tracks, the inserts and the
frames. A project holds at most 4 convolution inserts on tracks and buses, and
`check --profile browser` refuses them.

The chain accepts at most 16 distinct effect names, in any order. Processing and
reset allocate no memory. Offline export removes the summed processor latency
and drains delayed final samples. Omission or `insert = none` preserves legacy
output. Tracks accept eight serial inserts; the music bus still accepts one compressor. Master effects have
fixed controls until recompilation; scene settings and live parameter paths for
them are rejected. A compressor cannot share state between music and master.

Prepared processors cannot be encoded into a core WASM project image. Browser
score playback needs the companion modules connected by its host; that wiring
is separate from native playback and Studio's saved-chain display. The master companion remains separate from core track processing.


## Master polish

Select **Master → Device → Master polish** in Studio, or pass
`{"kind":"masterpolish","name":"finish"}` to `cicada apply`. The edit adds
three native inserts before the first master limiter, or at the end if you
have no limiter. Each remains editable. Undo removes all three together.

- `finish_bands` compresses three bands at 1.5:1, with crossovers at 120 Hz
  and 3 kHz, a 25 ms attack, 150 ms release and no upward compression.
- `finish_exciter` adds a parallel harmonic signal at 15% mix. A 3 kHz
  high-pass feeds a 2× oversampled soft rectifier. Another high-pass
  rejects low-frequency products. The original signal stays at unity.
- `finish_width` widens the side signal by 8%, centers bass below 120 Hz
  and sets the mono guard to 3 dB.

To use just the exciter, insert `fx shine drive { mode = exciter gain = 12dB tone = 18000Hz mix = 0.15 }`.
`gain` drives the harmonics, `bias` adds odd harmonics, and `tone` rolls
off the return. At zero mix you hear the dry signal with the drive’s usual
21-frame delay. Check peak levels after adding harmonics. The chain does
not add a limiter or set a loudness target.

## Track inserts

Track inserts accept up to eight distinct named stages in authored order.
Supported kinds are `drive`, `eq`, `comp`, `deesser`, `ampcab`, `chorus`, `gate` (see Gate and expander below) and `bitcrush` (see Bitcrush below). Each track owns separate
filter and detector state. The chain runs before the fader and both send taps,
so vocal reverb and delay receive the processed voice. All processing and resets
allocate no memory. The engine aligns tracks to the longest drive-insert delay;
EQ, compression, and de-essing add no latency.

```cicada
cicada 2
fx cleanup eq { type = highpass frequency = 80Hz q = 0.707 }
fx leveler comp { threshold = -18dB ratio = 3 makeup = 0dB }
fx sibilance deesser { frequency = 6000Hz threshold = -24dB ratio = 4 range = 9dB }
track lead piano { insert = cleanup -> leveler -> sibilance }
pattern phrase { 1 . 3 . 5 . 3 . }
scene main { lead = phrase }
song { main*4 }
```

The same chain can be inserted on recorded `audio` tracks. Add one EQ declaration
per band; track EQ frequency is 10–19845 Hz, with the same type, Q, and gain
controls as master EQ. A track compressor detects its own input, or another track
when `sidechain` names one. A track that uses an external sidechain renders
through the scheduled engine. Here the kick track keys a compressor on the
bass:

```cicada
cicada 2
tempo 124
key a minor
track kick drums {}
track bass acid { insert = duck }
fx duck comp { sidechain = kick ratio = 5 attack = 4ms release = 60ms threshold = -24dB }
pattern four drums { bd: X... X... X... X... }
pattern line { 1 . 1 . 1 . 1 . 1 . 1 . 1 . 1 . }
scene main { kick = four bass = line }
song { main }
```

Saved chain edits rebuild independent state; a score that edits the chain
while it plays is rebuilt. The settings of an insert are live by the effect's
name, as described under [Live insert controls](#live-insert-controls). The
legacy single-drive insert keeps its own controls. A track with exactly one
chorus also exposes `chorus_rate`, `chorus_depth`, `chorus_spread`, and
`chorus_mix` for scene settings, automation, and modulation routes.

The stereo chorus uses one to three voices. `rate` is 0.05–5 Hz (default
0.6 Hz), `depth` is 0–8 ms (default 3 ms), and `spread` and `mix` are 0–1
(defaults 1 and 0.5). `voices` is an integer from 1 to 3 (default 3). The
four continuous controls use a 10 ms smoother. Settled `mix = 0` passes the
dry signal exactly while maintaining the delay history. `mix` crossfades the
dry signal with the average of the delayed voices (16 to 19 ms behind it), so
at `mix = 0.5` a part plays about 4 to 6 dB quieter in RMS: measured on the
grand-piano pack, an A major chord lost 4.1 dB and a low F#1 and F#2 octave
about 6 dB, its 92 Hz fundamental 12.6 dB, because the delays cancel part of
it. Raise the track `level` to compensate.

```cicada
cicada 2
fx wide chorus { voices = 3 rate = 0.6Hz depth = 3ms spread = 1 mix = 0.5 }
track lead acid { insert = wide }
pattern phrase { 1 . 3 . }
lfo drift { wave = triangle rate = 2bars }
mod drift -> lead.chorus_mix depth = 0.25
scene main { lead = phrase }
song { main*4 }
```

Browser and WAM playback select the optional modular kernel for chorus. Portable
chorus projects have a conservative 8 MiB effect-working-storage limit;
externally prepared master processors cannot yet be included in that budget.

The stereo-linked de-esser uses a complementary first-order split: it attenuates
the high-frequency band while retaining the vocal body. `range` caps detector
gain reduction; it does not guarantee that every frequency is attenuated by
that amount. Set `mix = 0` for exact bypass.

| De-esser control | Unit | Range | Default |
| --- | --- | --- | --- |
| `frequency` | Hz | 2000–12000 | 6000 |
| `threshold` | dBFS (write `dB`) | −60–0 | −24 |
| `ratio` | unitless | 1–20 | 4 |
| `range` | dB | 0–24 | 9 |
| `attack` | ms | 0.1–20 | 1 |
| `release` | ms | 10–500 | 80 |
| `mix` | unitless | 0–1 | 1 |

Studio's **Add vocal chain** creates an 80 Hz highpass, a compressor at −18 dB
with ratio 3 and zero makeup, and the default de-esser in one undoable save. It
keeps existing inserts and leaves an existing EQ → compressor → de-esser trio
unchanged. Adjust the threshold to the recorded signal; these defaults are a
starting point, not automatic leveling. Finish an active take before saving
Mixer changes.

Native playback, export, and portable playback use the same saved track stages.
Core images require `TrackEffectsCapability` (bit 11). Studio automatically loads
`cicada-vocals.wasm` for those images; scores using modeled keyboard voices load
`cicada-keys.wasm`, which also includes track processing. The default portable
core rejects the track-processing requirement. Missing optional modules return
an error instead of silently playing without the effects.

Build the optional processing variant with `make build-vocals-wasm`. Its raw and
Brotli bytes are reported separately; the default core retains the 332,139-byte
raw and 120,863-byte Brotli gates. WAM2 export automatically packages the required variant
from beside the configured core file. `make build-wam2` prepares both the core
and vocal modules; modeled keys require `make build-keys-wasm`.

### Live insert controls

The registry holds 48 rows, `insert.track.s0.c0` to `insert.track.s7.c5`: one
for each of the eight stages of a track's insert chain and each of six
controls. A stage is the effect's position in the chain, counted from 0. The
kind of the effect at that stage says which setting a control is. A score does
not write the rows: it writes `<effect>.<setting>` and the compiler picks the
row.

| Kind | c0 | c1 | c2 | c3 | c4 | c5 |
| --- | --- | --- | --- | --- | --- | --- |
| `eq` | `frequency` | `q` | `gain` | | | |
| `drive` | `gain` | `tone` | `mix` | | | |
| `comp` | `threshold` | `ratio` | `attack` | `release` | `makeup` | `mix` |
| `ampcab` | `drive` | `tone` | `output` | | | |
| `chorus` | `rate` | `depth` | `spread` | `mix` | | |
| `delay` | `feedback` | `mix` | `damp` | `width` | | |
| `reverb` | `mix` | `decay` | `damp` | `size` | `predelay` | `highpass` |

Where an older row moves the same control (`track.eq.*`, `track.drive.*`,
`track.comp.*`, `amp.*`, `chorus.*`) and the track has one effect of that kind,
the older row answers and keeps its id, so no saved score changes. The slot row
answers for a second effect of a kind, for a delay or a reverb, and for the
compressor's `mix`, which has no older row. A preview, lane, scene setting or
macro addressed by the slot id of a control that has an older row is refused,
and the refusal names the older row to use: one control has one id. A route
reaches only the older EQ, drive and chorus rows. The slot rows are native only; a
portable image refuses them with "portable images do not support live insert
controls; play and render the score natively".

A group bus has the same table on its own rows, `insert.bus.s0.c0` to
`insert.bus.s7.c5` (ids 302 to 349, after the track rows), which follow the
track rows in stage and control order and have the bus scope: a command for one
carries the bus's index in its track byte, as `mix.bus.level` does. No older row
moves an insert setting on a bus, so every live setting of an effect inserted on
exactly one group bus is a slot, and none is refused as an alias. An effect on a
bus and on a track, on two buses, or on the music bus, has no owner and is
refused with the places named. A compressor on a group bus takes the native
range; the music bus's compressor keeps the written limits. A route reaches no
bus slot. The master has no slots: a lane, a scene setting or a macro on a master effect
is refused with one sentence that names the way out, one group bus that carries
the mix (manual: "Move an effect over the whole mix"). A group bus carries only
what plays through it: a send to a delay or reverb return, and the sfx bus,
bypass it, so a lane on the bus's EQ leaves a return stem unchanged (0.0 dB
against 50.2 dB on the bus stem, in bar 8 of `examples/fx/bus-sweep.cicada`
with a reverb return added). A send to an aux bus that plays into the same bus
is swept with it.

A setting that cannot change while audio runs without a click, a new
allocation or a change of latency has no slot: the EQ's filter type, a
compressor's detector and key, a drive's shape, an amp's cabinet, a chorus's
voice count, a delay's time, and every setting of a de-esser, transient shaper,
width effect, multiband compressor, phaser, gate, bitcrusher and convolution
reverb. The refusal names the setting and the reason.

### Compressor range and key filter

A native build takes a compressor threshold down to -60 dB, a ratio up to 100
and an attack down to 0.01 ms. The browser's portable kernel keeps the old
limits.

| Setting | Native builds | Portable images | Basis |
| --- | --- | --- | --- |
| `threshold` | -60 to 0 dB | -40 to 0 dB | the audible pump is -45 dB |
| `ratio` | 1 to 100 | 1 to 20 | a ratio at infinity; 100 is a slope of 0.99, so 39 dB over the threshold is cut by 38.61 dB |
| `attack` | 0.01 to 100 ms | 0.1 to 100 ms | an instant attack |
| `key_highpass` | `off`, or 20 to 2000 Hz | refused | "high-pass the key at 200 Hz so a long kick does not over-duck" |
| `key_lowpass` | `off`, or 200 to 20000 Hz | refused | no source; it lets the key ignore hats |

A value outside these ranges is refused when you write it, with its range. The
music bus's compressor (`bus music { insert = ... }`, or a compressor declared
and inserted nowhere) keeps the old limits for a written value too, because its
live controls, the registry rows `comp.threshold`, `comp.ratio` and
`comp.attack` that a scene setting, an `automate` lane or a macro moves, stop at
-40 dB, 20 and 0.1 ms, and a lane returns to the written value at each loop. A
value outside them is refused with the value, the limit and the way out:
`CICADA-PARAM: effect duck: threshold is -50 dB; the music bus's compressor takes -40 dB to 0 dB; put the compressor on a track or a group bus for -60 dB`
(a ratio and an attack are refused the same way). A track compressor's live
rows (`glue.threshold`, `bass.comp_ratio` and the others in Live insert
controls) take the new range. A lane inside the old range compiles to the same
controls as before the range widened.

A MIDI controller mapping without a range, such as
`keys cc 21 -> duck.threshold`, spans the control's full range, so the three
track compressor rows now span -60 dB to 0 dB, 1 to 100 and 0.01 ms to 100 ms
(they spanned -40 dB to 0 dB, 1 to 20 and 0.1 ms to 100 ms before this change; these rows have
never been released). Write a range (`keys cc 21 -> duck.threshold -40dB..-6dB`)
to fix the span.

`makeup = auto` adds `-threshold * (1 - 1 / ratio) / 2` dB, which is 20.6 dB at
-45 dB and a ratio of 12, capped at 24 dB (the limit of a written `makeup`; at
-60 dB and 100:1 the formula gives 29.7 dB). The old ranges reach 19 dB, so the
cap changes no earlier render. A duck that should leave the signal alone
between hits writes `makeup = 0dB`.

The key filter shapes the signal the detector hears. It is a second-order
Butterworth filter (12 dB per octave) on the key, ahead of the compressor's own
80 Hz one-pole high-pass, so a `key_highpass` under about 100 Hz adds little.
It acts on the key only: the audio path is not touched. With `makeup = 0dB`
and a key that stays more than half the knee below the threshold (3 dB with the
default 6 dB knee; allow 4.5 dB with a key filter, whose overshoot at the start of
a loud key adds up to about 1 dB), the output equals the input bit for bit.
The soft knee starts to reduce half the knee under the threshold: with the key
1 dB under a -20 dB threshold and the default knee, the reduction is 0.23 dB. A
compressor without `key_highpass` or `key_lowpass` has the detector it had
before, to the bit.

```cicada
cicada 2
tempo 124
key a minor
track kick drums {}
track pad poly_keys { insert = pump }
fx pump comp { sidechain = kick threshold = -45dB ratio = 12 attack = 3ms release = 16ms makeup = 0dB key_highpass = 200Hz }
pattern four drums { bd: X... X... X... X... }
pattern chord { gate = 100% [1 3 5] - - - - - - - - - - - - - - - }
scene main { kick = four pad = chord }
song { main*2 }
```

What the numbers show (measured with the tests in `kernel/engine` and with
`cicada stems`; the pad here is `poly_keys` and the key is the default kick):

- A 0 dBFS sine of 60 Hz as the key, threshold -30 dB, ratio 4: the
  reduction settles at 19.1 dB without a filter and 3.4 dB with
  `key_highpass = 200Hz` (a 200 Hz second-order high-pass takes 20.9 dB off a
  60 Hz tone).
- A key track with hats and kicks, threshold -30 dB, ratio 6: the largest
  reduction on the hats is 11.8 dB without a filter and 0.00 dB with
  `key_lowpass = 300Hz`; on the kicks it is 14.8 dB and 13.7 dB.
- The sourced pump alone (-45 dB, 12:1, 3 ms, 16 ms) keeps the pad 19 dB down
  even 380 to 480 ms after the kick, because the kick's tail stays above -45 dB.
  With `key_highpass = 200Hz` the pad is back to 1.2 dB under its level by
  then; at 500 Hz it is back to 0.0 dB after 120 ms.

The filter runs for a compressor on a track or a group bus that has a
`sidechain`. These cases are refused, and each prints one diagnostic code:

- bus music, the master, or an effect inserted nowhere:
  `CICADA-UNSUPPORTED: effect duck: key_highpass is for a compressor on a track or a group bus`;
- a track or group bus compressor with no `sidechain`:
  `CICADA-PARAM: effect duck: key_highpass needs a sidechain track: add sidechain = <track>`;
- a frequency outside its range: `compressor key_highpass must be off or 20 to 2000 Hz`
  (`key_lowpass`: 200 to 20000 Hz), as `CICADA-PARAM`;
- a high-pass at or above the low-pass:
  `CICADA-PARAM: effect duck: compressor key_highpass must be below key_lowpass`;
- the master with a `sidechain`: `CICADA-UNSUPPORTED: master compressor uses its own input; external sidechain is unavailable`.

Writing the default, `key_highpass = off`, is accepted everywhere a compressor
is.
It is not a live control: a lane, a scene setting or a macro on
`glue.key_highpass` is refused, and a song start, a seek or a loop clears the
filter's state with the compressor's. `cicada check --profile browser` refuses
a threshold under -40 dB, a ratio over 20, an attack under 0.1 ms and a key
filter, and the image encoder refuses the same.

### A key nobody hears

A compressor keys from a track's signal after that track's fader, so a track
can key a compressor and still be absent from the mix. Three lines make the
form:

1. a group bus with `mute = on`: a muted bus is silent and sends nothing;
2. a track that plays only into that bus (`out = ghost`);
3. a compressor on another track whose `sidechain` names the track.

```cicada
cicada 2
tempo 120
key a minor
bus ghost { mute = on }
fx duck comp { sidechain = trig threshold = -30dB ratio = 8 attack = 2ms release = 60ms makeup = 0dB }
instrument drone { voice mono { out = saw(pitch) * velocity * 0.25 } }
track kick drums {}
track trig drums { out = ghost level = -6dB bd_decay = 150ms }
track bass drone { insert = duck }
pattern hits drums { bd: X... X... X... X... }
pattern line { 1 - - - - - - - - - - - - - - - }
scene full { kick = hits trig = hits bass = line }
scene gap { kick = stop trig = hits bass = line }
song { full*2 gap*2 }
```

`examples/fx/ghost-key.cicada` is this score with a lead-in bar. Measured on
it with `cicada stems`, against the same score with the compressor removed, in
the 60 ms after each hit:

- The bass is lower on all 16 hits, in the bars where the kick plays and in the
  two where it is silent: every one of the 16 hits ducks the bass between 11.6 dB and 11.7 dB.
  The `bus-ghost.wav` stem is all zeros, and the master equals the kick stem
  plus the bass stem to within 2e-8. The measure of the standard dynamics test
  (the bass in the 60 ms after a hit against the 60 ms that start 200 ms later)
  gives 8.0 dB to 8.1 dB, because the later window is still ducked.
- The track's `level` sets how hard it drives the compressor, because the key
  is taken after the fader. With everything else unchanged:

  | `trig` level | 0 dB | -6 dB | -12 dB | -18 dB | -24 dB | -30 dB |
  | --- | --- | --- | --- | --- | --- | --- |
  | Bass lower by | 14.8 dB | 11.7 dB | 7.8 dB | 3.5 dB | 0.3 dB | 0.0 dB |

  A drum track written with no `level` gave the same 11.7 dB as `-6dB`.
- A pump that continues when the kick drops out: the compressor keys from
  `trig`, not from the kick, so the duck goes on in a bar where the kick does
  not play.
- A short key keeps every hit alike. `bd_decay = 150ms` shortens the key
  track's kick. A hit that lands while the last one still sounds keys harder,
  and with the default 400 ms kick the first hit ducks 11.9 dB and the other 15 hits 13.4 dB.
- A clean key: `key_highpass` takes the low end out of the key. Bass lower by,
  in the first 60 ms and in the 60 ms that start 0.2 s after the hit:

  | Compressor key | First 60 ms | 0.2 s later |
  | --- | --- | --- |
  | no filter | 11.7 dB | 3.6 dB |
  | `key_highpass = 100Hz` | 11.6 dB | 0.9 dB |
  | `key_highpass = 200Hz` | 10.2 dB | 0.5 dB |

What silences the key: it is read after the track's `mute` and `solo`. Muting
the key track, or soloing another track (for example the bass, to hear its
pump), stops the duck.

`cicada stems` also writes the key track's own stem (`02-trig.wav` here). It is
in no output, so a set of stems summed by hand includes the kick; `--tracks
kick,bass` writes only those stems and `master.wav`, which stays the full mix.

`cicada audition` marks such a track `key_only` and leaves it out of the mix's
shares, band owners and masking verdicts ([Audition](../manual/audition.md#a-key-only-a-track-nobody-hears)).
A track that also sends to a delay or reverb return, or to a group bus that is
not muted, is heard through that send and is not marked.

A score with a group bus is refused by `cicada check --profile browser`:
`CICADA-UNSUPPORTED: browser profile: bus ghost is a custom group bus, which portable images do not support`.
The score renders through the scheduled engine only. A score that does not use
this form renders the same bytes as before.

## Channel strip: trim, polarity and stereo mode

A track has three settings that act before and after its inserts. They are
native only: `cicada check --profile browser` refuses a track that sets one.

```cicada
track snare-bottom audio {
  trim = -4dB          // -24 to +24 dB, default 0
  polarity = invert    // normal or invert, default normal
  stereo = mono        // balance, mono or dual, default balance
}
track piano piano { stereo = dual pan_left = -0.4 pan_right = 0.9 }
```

The signal runs in this order: the voice, trim and polarity, the insert chain,
the stereo mode, then the fader and pan. Trim sets the level into the inserts,
so a compressor works harder or softer without a change to the fader.
`polarity = invert` flips the waveform; two tracks of the same source, one
inverted, cancel to silence. `stereo = mono` folds both channels to one, and the
pan then places it. `stereo = dual` places the left and right channels
separately with `pan_left` and `pan_right` (-1 to 1); they need `stereo = dual`,
and `pan` must then be absent or 0. With the default pans (-1 and 1), dual
sounds the same as balance at centre. A bus or the master takes none of the
five ("trim is a track setting"). A track that sets none of them renders exactly
as before. `setparam` writes them (`{"kind":"setparam","entity":"param:vox.trim","value":"-6dB"}`).
See `examples/fx/channel-strip.cicada`.

## Gate and expander

A `gate` insert cuts a track or group bus while its level is low. With `ratio = 100` it is a gate. With `ratio = 2` it is a gentle expander that lowers quiet sound by one dB for each dB the level falls under the threshold. Put it in a track's or a group bus's `insert` list. Master and the `music` bus refuse it.

The detector is the largest absolute value of the key over the last 20 ms, which then falls with a time constant of 8 ms. A steady sine of 30 Hz or more has a peak inside every 20 ms window, so the detector reads its peak level whatever the pitch and sample rate, with no dip at its zero crossings (measured at 30, 40, 55, 70, 82.41, 110 and 220 Hz at 44.1, 48 and 96 kHz: the detector stays within 0.01 dB of the peak, and a sine 10 dB over the threshold, with `hold = 0` and `release = 5ms`, leaves the gain at exactly 0 dB). A sine of a few Hz does dip. The cost is a late close: a loud signal that stops needs about 54 ms before the detector is below `threshold` less `hysteresis` (measured for a -6 dBFS signal against a -40 dB threshold with 3 dB hysteresis), and `hold` starts after that.

The gate opens when the level reaches `threshold` and closes when it falls below `threshold` less `hysteresis`. After it closes, the gain holds at 0 dB for `hold`, then falls toward the cut the ratio asks for (never more than `range`), moving at the `release` rate. It rises again at the `attack` rate. An open gate stays open for a sine that sits above `threshold` less `hysteresis`: a 200 Hz sine 1.5 dB under the threshold keeps a gate with 6 dB of hysteresis open after a louder passage, and closes a gate with 0 dB.

| Setting | Unit | Range | Default |
| --- | --- | --- | --- |
| `threshold` | dB | -80 to 0 | -40 |
| `range` | dB | 0 to 90 | 60 |
| `ratio` | unitless | 1 to 100 | 100 |
| `hysteresis` | dB | 0 to 12 | 3 |
| `attack` | ms | 0.05 to 250 | 1 |
| `hold` | ms | 0 to 2000 | 50 |
| `release` | ms | 5 to 4000 | 120 |
| `lookahead` | ms | 0 to 10 | 0 |
| `key_highpass` | Hz or `off` | 20 to 2000 | off |
| `key_lowpass` | Hz or `off` | 200 to 20000 | off |
| `sidechain` | track name | a track other than its own | the gate's own input |

`key_highpass` and `key_lowpass` shape only the signal the detector hears, not the audio. Each is two one-pole stages. A `key_highpass` of 150 Hz keeps a low rumble from opening the gate.

`lookahead` delays the audio behind the detector, so the gate can open before a loud sound arrives. The gate reports the delay, and the engine delays every other track by the same number of frames, so the tracks stay aligned. `attack` is a time constant of the gain in dB, so after a lookahead `L` the cut left on the first sample of a burst is `range` x e^(-L / attack): with `attack = 1ms` and `range = 60dB`, a `lookahead` of 1 ms leaves 22 dB of cut, 2 ms leaves 8 dB, 5 ms leaves 0.4 dB and 10 ms leaves 0.00 dB (the test measures 5 ms against a 0.05 ms attack, and the formula gives the rest). The cut left after a `lookahead` of five times the `attack` is `range` x e^-5, which is 0.4 dB at `range = 60dB` and 0.6 dB at 90 dB. This holds for a gate that keys from its own input.

A gate keyed from another track reads the key track before the track's alignment delay, so the lookahead works as it does for a self-keyed gate. The tests measure it: with a 5 ms `lookahead`, the gate is open on the frame where the key's first sound would reach it, and the first 10 ms of a note after a long silence carry 1.0000 of the energy of an always-open gate. The result is bit for bit the self-keyed result, delayed by the key track's own insert latency (a drive stage on the key track adds that many frames to the gate's delay). A gate on a group bus keyed from a track works the same way. If the key track has more insert latency than the gated chain has before the gate, the gate delays its audio by the difference, and its reported latency grows by it.

With `sidechain = hats`, the gate follows the level of the track `hats` instead of its own input. That is how a pad is chopped by a hi-hat. A gate cannot key off its own track, and a loop of keyed tracks is refused.

The key is the key track's signal before its fader, pan, mute, solo and alignment delay, so muting the key track, soloing another track, or moving the key track's `level` does not change what the gate hears. (A keyed compressor or dynamic EQ still reads the signal after the fader and mute, as before.) Move the key track's `level` and the gate sees the change.

```cicada
cicada 2
fx chop gate { threshold = -40dB range = 60dB hold = 30ms release = 80ms lookahead = 2ms key_highpass = 2000Hz sidechain = hats }
track pad poly_keys { insert = chop }
track hats drums {}
pattern chord { [1 3 5] - - - - - - - }
pattern tick drums { ch: x.x.x.x.x.x.x.x. }
scene main { pad = chord hats = tick }
song { main*2 }
```

The browser profile refuses a gate: `cicada check --profile browser` reports `effect chop is a gate, which portable images do not have`. A score with a gate renders through the native engine only. A gate does not change the bytes of a score that has none.

## Bitcrush

A `bitcrush` insert holds the signal at a lower sample rate and rounds each held sample to fewer bits. The sound is that of an early 12-bit sampler. Put it in a track's or a group bus's `insert` list. Master and the `music` bus refuse it.

| Setting | Range | Default | What it does |
| --- | --- | --- | --- |
| `bits` | 4 to 16, whole numbers | 12 | bits kept in each held sample |
| `rate` | 2000 Hz to 48000 Hz | 26040 Hz | how often a sample is held |
| `mix` | 0 to 1 | 1 | 0 is the dry signal, 1 the crushed signal |

All three are optional. A `rate` at or above the sample rate holds nothing and leaves only the bit reduction. A held sample is rounded to the nearest step, and values past the range of the chosen bit depth are clipped to its largest and smallest codes.

There is no anti-alias filter in front of the hold. Content above half of `rate` folds back into the audible range as aliasing. The aliasing is the sound: do not add a filter in front of the insert to remove it.

```cicada
cicada 2
fx crush bitcrush { bits = 12 rate = 26040Hz mix = 1 }
track beat drums { insert = crush }
pattern beat-a drums { bd: X...x...X...x... ch: x.x.x.x.x.x.x.x. }
scene main { beat = beat-a }
song { main*2 }
```

A bitcrush is native only. `cicada check --profile browser` reports `effect crush is a bitcrusher, which portable images do not have`. The insert adds no latency. A score with no bitcrush renders the same bytes as before.

## Clipper

A `clipper` insert cuts the tops of peaks off at a ceiling. Put it in a track's or a group bus's `insert` list, or in the master chain, which is where it does the most for loudness. The `music` bus refuses it.

| Setting | Range | Default | What it does |
| --- | --- | --- | --- |
| `ceiling` | -24 dB to 12 dB | 0 dB | the level the clip holds, in dB relative to full scale at the clipper's input |
| `shape` | `hard`, `soft` | `hard` | `hard` cuts flat at the ceiling; `soft` leaves the line at the knee and approaches the ceiling along a tanh |
| `knee` | 0 dB to 12 dB | 3 dB | how far below the ceiling a soft clip leaves the line; used by `soft` only, and with 0 a soft clip is a hard one |
| `oversample` | `on`, `off` | `on` | `on` shapes the signal at twice the sample rate, which aliases less, and delays the clipper's signal by 31 frames; `off` clips at once and aliases |
| `mix` | 0 to 1 | 1 | 0 is the dry signal, 1 the clipped signal |

All five are optional. The ceiling reaches above 0 dB because an insert sees peaks above full scale: the signal is a float and has no limit there, and the export gain of a loudness target (up to 12 dB) reaches a master clipper.

Which numbers come from a source and which are conventions of this program:

- Drums: take no more than 1 dB off the peaks of the kick and snare, then limit (iZotope, "What is top-down mixing?", 10 April 2024).
- Master: clip, then limit, so the limiter has less to do for the same loudness; some engineers clip, limit, clip; oversample unless aliasing is wanted; a clipped snare is acceptable and a clipped piano is not (Production Expert, "What Are Clipper Plugins And Why Use Them?", 14 February 2025). I found no source for how many dB to clip on a master, so any master `ceiling` is a choice you make by ear and by the numbers below. The limiter still takes 2 to 3 dB (iZotope, "How to master a song from start to finish").
- Conventions, with no source: the default `ceiling` of 0 dB, `shape = hard`, `knee = 3dB`, the range of the ceiling and the 5 ms glide of a live `ceiling` change. `oversample = on` follows the Production Expert advice above.

### Clipping a drum track

`ceiling` counts from full scale at the clipper's input. On a track or group bus the input is ahead of the track's `level`, so the lane levels of a drum kit and the instrument's own level decide where the peaks sit. A kit on one track is clipped as a sum: the clip sees the kick and the snare together, not each drum. With the default lane levels the peaks of this kit are above full scale at the insert, so even `ceiling = 0dB` cuts them.

Nothing reports yet how far the clip cut. A later item will make `cicada audition` report the largest reduction. Until then the recipe is: lower the ceiling until `cicada audition --json` shows `loudness.crest_factor_db` about 1 dB lower than with no cut (the iZotope figure above). For this score, the crest factor and the sample peak of the whole mix against the ceiling (a ceiling of 12 dB cuts nothing, so its row is the unclipped track):

```cicada
cicada 2
tempo 124
key a minor
seed 4242
fx peaks clipper { ceiling = 0dB }
track beat drums { insert = peaks }
pattern beat-a drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
scene main { beat = beat-a }
song { main*2 }
```

| Ceiling | Crest factor (dB) | Sample peak (dBFS) |
| --- | --- | --- |
| 12 dB | 11.4 | -10.4 |
| 1 dB | 11.0 | -10.9 |
| 0 dB | 10.3 | -11.5 |
| -1 dB | 9.3 | -12.5 |

So `ceiling = 0dB` takes the crest factor 1.1 dB down: about the 1 dB that the source names. These numbers come from `cicada audition --json` on the score above; a test renders the score from this page and checks the table.

### On the master, before the last limiter

```cicada
cicada 2
fx glue comp { threshold = -14dB ratio = 2 attack = 30ms release = 120ms }
fx mclip clipper { ceiling = -3dB shape = soft knee = 3dB }
fx ceiling limiter { ceiling = -1dBTP lookahead = 3ms release = 100ms }
track beat drums { bd_level = -3dB }
pattern beat-a drums { bd: X...X...X...X... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
scene main { beat = beat-a }
song { main*4 }
master { insert = glue -> mclip -> ceiling }
```

The gain-point rule: when the insert directly before the last master limiter is a clipper, the loudness gain of an export (`--loudness`, or an `export` block with `loudness`) enters ahead of that clipper, not ahead of the limiter. So the clipper sees the same hot signal that the limiter would have seen, cuts its peaks, and the limiter takes less. `cicada render --json` reports it in `loudness.gain_stage`: `before_clipper`, or `master_input` when the clipper is the first insert and the gain joins the master level ahead of the chain. A clipper anywhere else in the chain, including two in a row (only the one next to the limiter takes the gain), leaves the rule as it was. A score with no clipper in the master chain renders the same bytes as before.

On `examples/fx/clipper.cicada`, measured on 12 December 2026 with `cicada render --loudness`, against the same score with the master clipper taken out (the drum clipper stays):

| Target | Without the master clipper | With it |
| --- | --- | --- |
| -9 LUFS | -9.47 LUFS at +10.24 dB of input gain; the last limiter reduces 4.06 dB | -9.19 LUFS at +9.17 dB; the last limiter reduces 0.00 dB |
| -8 LUFS | stops short at -8.88 LUFS with the gain at its 12 dB cap and the limiter at 5.82 dB (`loudness_shortfall_at_limiter_maximum`) | reached: -8.37 LUFS at +10.17 dB; the last limiter reduces 0.30 dB |

Those are numbers for one score. Soft clipping also changes the sound: it adds harmonics as it flattens the peaks. The numbers do not say how it sounds, and nobody has listened to this example; listen to it before you trust it. The same example, run through `cicada audition --json` with and without the drum clipper (the master clipper does not show: audition reads the raw mix, without the export gain), has crest factor 11.7 dB and 10.5 dB, PLR 11.3 dB and 10.1 dB, sample peak -6.8 dBFS and -8.0 dBFS, and integrated loudness -18.1 LUFS both times.

### How far the output can pass the ceiling

At `mix = 1` and with oversampling off, the output never passes the ceiling, not by one bit. At `mix = 1` and with oversampling on, the output can pass the ceiling by up to 5.5 dB on fast peaks, never more, and a limiter after the clipper holds the final peak. Below `mix = 1` the dry part passes uncut, so there is no such bound (a lone pulse of 16 times a -6 dB ceiling comes out 19.0 dB over at `mix = 0.5`). The 5.5 dB is a fixed margin: the clipper limits its clipped signal to the ceiling plus 5.5 dB, for both shapes and every setting. The number comes from the filters (the sum of their absolute taps is 5.49 dB) and from a fuzz over lone pulses, sines from 1 kHz to 0.49 of the sample rate, and noise, at 44.1, 48 and 96 kHz; the worst case found was 5.47 dB. A `soft` clip can pass the ceiling too, by the same bound.

For a hard clip at -6 dB at 48 kHz: a 1 kHz sine at full scale passes it by 0.04 dB, a 5 kHz sine by 0.64 dB, a 12 kHz sine by 1.64 dB, a lone pulse of full scale by 3.23 dB, and a 23 kHz sine at 4 times full scale or a lone pulse of 4 times full scale by the full 5.5 dB. Content near half the sample rate (the 23 kHz sine above) is not cut by the oversampling filters at all; the limit is what holds it. Where the limit acts, which is on content near half the sample rate and on pulses of more than about 4.4 times the ceiling, it clips at the base rate and aliases like `oversample = off` (a 22 kHz sine 24 dB over the ceiling gives an alias at -10.0 dB, at 18 kHz, either way). A 12 kHz sine 12 dB over the ceiling never reaches the limit.

With oversampling on, a signal that stays under the ceiling, also between samples, comes out bit for bit as it went in, 31 frames later. The filters are 63 taps at twice the sample rate; the pair is flat within 0.01 dB up to 18 kHz and 0.9 dB down at 20 kHz, and they act on the part that was cut, not on the dry signal.

A clipper aliases. A hard clip makes harmonics above half the sample rate, which fold back into the audible range. In a test of a 5 kHz sine 12 dB over the ceiling at 48 kHz, the largest component that is not a harmonic of 5 kHz was 16.1 dB below the fundamental with `oversample = off` and 37.7 dB below with it on: oversampling lowers it by 21.6 dB. Turn it off only when the aliasing is the sound you want.

### Latency

With `oversample = on` the clipper reports 31 frames of latency (0.65 ms at 48 kHz); with `off` there is none. The engine delays every other track by the same amount, so a clipped track stays in time with the others, and so do a group bus fed by `out`, the master chain and the stems. Two paths are not lined up, and this holds for every insert that has latency (the drive, the gate's lookahead, the convolution), not only the clipper: an aux bus fed by sends, whose own chain is not compensated, has its clipped copy 31 frames late against the dry track (see rule 6 below), and a compressor keyed from a track that has a latent insert ducks late by that insert's own latency (21 frames for a drive, 31 for a clipper). For parallel clipping on an aux bus, use `oversample = off`.

### Native only

A clipper is native only. `cicada check --profile browser` reports `effect peaks is a clipper, which portable images do not have`, and an image encoder refuses it with `clipper inserts are not supported in portable browser images`. A scene setting, a lane or a macro that names a clipper setting is refused with `effect peaks is a clipper, which has no live controls yet`. `cicada audition` reads the raw mix at the score's own levels, so for a master clipper that the export gain drives it shows no cut. With a loudness target, `cicada render --json` reports the last limiter's reduction in `loudness.last_limiter_reduction_db`, which falls when a clipper takes the peaks.

## EQ on the mid or the side

An `eq` can filter the middle of the stereo image, the sides, or the left and right channels as before. The `channel` setting picks one:

| `channel` | What the bands filter |
| --- | --- |
| `stereo` (default) | left and right, as an EQ always did |
| `mid` | the sum of the channels, `(L + R) / 2`; the side passes through unchanged |
| `side` | the difference of the channels, `(L - R) / 2`; the mid passes through unchanged |

A score that does not write `channel` renders the same bytes as before. A mid or side `eq` takes the same four bands, types, ranges and slopes as the stereo EQ (`type`, `frequency`, `q`, `gain`, and `band2_` to `band4_` for the others), and it works on a track insert, a group bus insert and the master. It adds no latency. A mid or side EQ takes no dynamic band: an `eq` that sets `channel` to `mid` or `side` together with `dyn_thresh`, `dyn_range` or `sidechain` is refused with `CICADA-UNSUPPORTED: eq sides sets channel and a dynamic band; split them into two eq effects`.

```cicada
title "Mid/side EQ"

tempo 100

key a minor

seed 4242

// A wide low pad (the chord A1, E2, A2 and C3, then A1, E2, A2 and E3, each held
// for a bar, panned 0.6) under a lead.
// An eq with channel = side filters only the side of the mix, the difference
// between the channels; channel = mid filters only the middle, their sum. The
// other channel passes through unchanged.
//
// sides: a side high-pass at 150 Hz, 24 dB per octave. Two high-pass bands at
// one corner, with q 0.5412 and 1.3066, make a fourth-order Butterworth. In
// `cicada audition` this pad's stereo_mix reads low_side_vs_mid_db = -7.0 with
// no effect, over the -20 dB at which low_end_not_mono warns. With the three
// effects below it reads -25.8 and no advice fires. A corner of 100 Hz, the
// usual advice, leaves -16.2 for this pad, and the advice still fires.
fx sides eq {
  channel = side
  type = highpass
  frequency = 150Hz
  q = 0.5412
  band2_type = highpass
  band2_frequency = 150Hz
  band2_q = 1.3066
}

// mud: a cut in the middle only. The sides keep their low mids.
fx mud eq {
  channel = mid
  type = peak
  frequency = 250Hz
  q = 1
  gain = -2dB
}

// air: a high shelf on the sides for width. A boost that lives only in the
// side disappears when the mix is summed to mono.
fx air eq {
  channel = side
  type = high_shelf
  frequency = 8kHz
  gain = 1.5dB
}

track pad poly_keys {
  pan = 0.6
  octave = 2
}

track lead acid {
  level = -3dB
  pan = 0.7
  octave = 4
}

pattern low {
  [a1 e2 a2 c3] - - - - - - - | [a1 e2 a2 e3] - - - - - - -
}

pattern top {
  e5 . g5 . a5 . g5 .
}

scene main {
  pad = low
  lead = top
}

song {
  main*4
}

master {
  insert = sides -> mud -> air
}
```

The same score is `examples/fx/mid-side-eq.cicada`.

### Where to put it

A track's insert chain runs before the track's fader and pan. A side EQ on a track therefore filters the width the sound makes itself, such as a stereo sample or a chorus, and not the width the pan makes. To filter the width of panned tracks, put the EQ on a group bus that carries them, or on the master. Measured on the pad of the example above (`pan = 0.6`, with its lead), with `low_side_vs_mid_db` read from `cicada audition` and a side high-pass at 150 Hz (24 dB per octave) in each place:

| Where the side high-pass at 150 Hz sits | `low_side_vs_mid_db` |
| --- | --- |
| nowhere | -7.0 dB |
| on the pad track's insert | -5.9 dB (the pan comes after the insert and still makes the side) |
| on a group bus the pad plays into | -25.9 dB |
| on the master | -25.9 dB |

On a mono voice the side is silent at the insert, so a side EQ there changes nothing: the same pad on the `acid` voice reads -5.9 dB with and without the EQ, and the two renders have the same SHA-256. On a stereo voice that is then panned, removing the voice's own low side can widen the low end: the `poly_keys` pad above goes from -7.0 to -5.9 dB. The same filter on a `poly_keys` pad at the centre (`pan = 0`) takes it from -15.5 to -35.2 dB, because the pan adds no side there.

### A side high-pass

The practice is to high-pass the side channel at 100 Hz with a slope of 24 dB per octave, so that the low end stays in the centre (iZ-ms). A fourth-order Butterworth high-pass is two second-order sections at one corner with `q` 0.5412 and 1.3066, so two bands make it, as in the score above. Four bands, with the `q` values below, give the steepest slope. The measured loss one octave under the corner, from a sine in one channel at 44.1, 48 and 96 kHz (`TestMSEQSlopes`), matches the Butterworth value to 0.02 dB:

| Order | Slope | Bands (`q`) | Loss at half the corner |
| --- | --- | --- | --- |
| 2 | 12 dB per octave | 0.7071 | -12.3 dB |
| 4 | 24 dB per octave | 0.5412, 1.3066 | -24.1 dB |
| 6 | 36 dB per octave | 0.5176, 0.7071, 1.9319 | -36.1 dB |
| 8 | 48 dB per octave | 0.5098, 0.6013, 0.9000, 2.5629 | -48.2 dB |

Every band is a minimum-phase filter. The practice names a linear-phase filter, and warns that a minimum-phase one shifts the image above its cutoff (iZ-ms). Cicada has no linear-phase EQ.

### Which corner

`cicada audition` reports `stereo_mix.low_side_vs_mid_db`, the side level against the mid level below 100 Hz, and warns with `low_end_not_mono` above -20 dB. It measures through a 100 Hz low-pass, so a note at 110 Hz still counts. The pad is the example's: the chord A1, E2, A2 and C3 held for a bar, then A1, E2, A2 and E3 (`cicada events` lists MIDI notes 33, 40, 45 and 48, then 33, 40, 45 and 52), panned 0.6, with the lead above it, and a filter on the master. The `width` effect's `bass_mono` is one second-order section (12 dB per octave); the side EQ above is two (24 dB per octave):

| Corner | `width` with `bass_mono` | side EQ, 24 dB per octave |
| --- | --- | --- |
| none | -7.0 dB | -7.0 dB |
| 100 Hz | -13.9 dB | -16.2 dB |
| 150 Hz | -19.3 dB | -25.9 dB |
| 200 Hz | -23.8 dB | -34.1 dB |

For this pad, `low_end_not_mono` fires with `bass_mono` at 100 and 150 Hz and with the side EQ at 100 Hz. It stops firing with the side EQ at 150 Hz (-25.9 dB) and with `bass_mono` at 200 Hz (-23.8 dB). At 150 Hz the 24 dB per octave filter leaves 6.6 dB more room than the 12 dB per octave one. Measure your own mix: these figures are for this pad.

### A shelf on the side, a cut on the mid

A high shelf on the side widens the top of the mix. A cut on the mid widens it too, because it lowers the mid. `side_vs_mid_lu` is the loudness of the side minus the loudness of the mid. In 54 chart songs, half had the side 6 to 10.9 LU under the mid (iZ-2024), and the audition's `width_wide` advice fires above -6. On the same pad and lead:

| Effect on the master | `side_vs_mid_lu` |
| --- | --- |
| none | -6.3 LU |
| side high shelf at 2 kHz, -6 dB | -6.7 LU |
| side high shelf at 2 kHz, +6 dB | -5.2 LU (`width_wide` fires) |
| mid high shelf at 2 kHz, -6 dB | -5.9 LU (`width_wide` fires) |

A boost that lives only in the side channel disappears when the mix is summed to mono (iZ-ms): check a mix with a side shelf in mono. The mid and side amounts in the example (a 2 dB cut at 250 Hz on the mid, 1.5 dB at 8 kHz on the side) are starting points, not sourced numbers.

### Exactness, limits and the browser

- With every band flat (no band, a band that is off, or a peak or shelf at 0 dB) a mid or side EQ returns each input sample bit for bit, for any finite input. A NaN or an infinite input gives silence and latches a fault until the chain is reset, as for every track insert.
- When a band does work, the split is two sums and a halving in 64-bit floating point: `mid = (L + R) * 0.5`, `side = (L - R) * 0.5`, and after the filter `L = mid + side`, `R = mid - side`. These sums are exact when the two samples are within 2^28 of each other (168 dB), so the channel that is not filtered changes only by the rounding of a 32-bit sample: under one part in a million in the tests (`TestMSEQMidLeavesSide`, `TestMSEQSideLeavesMid`).
- A mid or side EQ has no live controls. A scene setting, an `automate` lane or a macro that names it is refused when the score is compiled; `channel` itself gives `effect sides has no live controls: a dynamic EQ, or an EQ on the mid or side channel, has no live controls`.
- It is native only. `cicada check --profile browser` reports `effect sides processes the side channel only, which portable images do not have`, and the image encoder refuses it too. A stereo EQ keeps playing in the browser as before.

Sources: iZ-ms, https://izotope.com/community/blog/what-is-midside-processing; iZ-2024, https://izotope.com/community/blog/mastering-trends.

## Dynamic EQ: timing and the key filter

An `eq` band with a `dyn_range` other than 0 moves its gain with the level of a key: the EQ's own input, or, with `sidechain = <track>`, the signal of another track. Three settings belong to the whole effect, not to one band:

| Setting | Range | Default | What it does |
| --- | --- | --- | --- |
| `dyn_attack` | 0.1 to 100 ms | 5 ms | the time constant of the detector when the key rises |
| `dyn_release` | 10 to 1000 ms | 80 ms | the time constant of the detector when the key falls |
| `key_highpass` | `off`, or 20 to 2000 Hz | `off` | a high-pass filter on the key that comes from another track: second order, 12 dB per octave, the same filter as a compressor's `key_highpass`; the audio is not filtered |

A score that writes none of the three renders the bytes it rendered before (`TestDynamicEQDefaultsDigestUnchanged`); writing a default (`5ms`, `80ms`, `off`) is always accepted. After a step in the key the envelope covers 63 % of its way in the attack time plus the delay of the detector's own filter, and falls to 1/e of its value in the release time (`TestDynamicEQAttack` and `TestDynamicEQRelease` measure both: 1/e after 80, 300 and 1000 ms). The detector's filter is a low-pass for a low shelf, a band-pass for a peak band and a high-pass for a high shelf, so its delay depends on the band. Measured with `dyn_attack = 20ms`, how much later than that the envelope reaches 63 %, and with `dyn_attack = 0.1ms` how long it takes after the key starts (`TestDynamicEQAttackDetectorDelayTableIsMeasured`; a tone key in the band's passband, and the envelope compared with the same envelope of the bare key, so that the tone's rectified ripple is not counted):

| Band | Key | Extra delay at 20 ms | Time to 63 % at 0.1 ms |
| --- | --- | --- | --- |
| low shelf at 100 Hz | a constant | 2.25 ms | 3.02 ms |
| low shelf at 300 Hz | a constant | 0.75 ms | 1.08 ms |
| peak at 100 Hz, Q 1 | a 100 Hz tone | 4.38 ms | 6.29 ms |
| peak at 1 kHz, Q 1 | a 1000 Hz tone | 0.42 ms | 0.71 ms |
| high shelf at 2 kHz | a 7919 Hz tone | 0.00 ms | 0.23 ms |
| high shelf at 8 kHz | a 15877 Hz tone | 0.00 ms | 0.25 ms |

For a low band, a short attack does not react faster than the detector's own delay: a low shelf at 100 Hz takes 3.02 ms to reach 63 % even with the attack at its 0.1 ms minimum.

What you hear on release is the cut, in dB, which is 0.75 times the envelope's level above `dyn_thresh`. The envelope falls 8.69 dB for each release time, so once the cut is no longer held at `dyn_range` it shrinks by about 6.5 dB for each release time, whatever the release (`TestDynamicEQCutShrinksByAboutSixPointFiveDBPerRelease` measured 6.51 dB at 80, 300 and 1000 ms).

The release times the detector, not the key. While the key stays above `dyn_thresh` the band stays cut, so a kick with a long tail holds the cut whatever the release is. The score below keys a low-shelf band on a bass from the kick. The band is cut in the low end, and `key_highpass = 100Hz` keeps the kick's tail out of the key:

```cicada
cicada 2
tempo 124
key a minor
track kick drums {}
track bass acid { insert = lowduck }
fx lowduck eq { type = low_shelf frequency = 300Hz q = 0.707 gain = 0dB dyn_thresh = -26dB dyn_range = -9dB sidechain = kick key_highpass = 100Hz }
pattern four drums { bd: X... X... X... X... }
pattern line { gate = 100% 1 - - - - - - - - - - - - - - - }
scene main { kick = four bass = line }
song { main*2 }
```

Level of the bass stem's band under 300 Hz, against the same score without the insert, as the mean over kicks 2 to 7, in three windows after each kick (`TestDynamicEQManualTablesAreMeasured` renders it from this block, in 48 kHz float stems; the band is a fourth-order low-pass at 300 Hz):

| Setting | 30 to 80 ms | 150 to 200 ms | 275 to 325 ms |
| --- | --- | --- | --- |
| none (default) | -8.5 dB | -8.0 dB | -6.8 dB |
| `key_highpass = 100Hz` | -7.8 dB | -3.1 dB | 0.0 dB |
| `key_highpass = 150Hz` | -6.3 dB | -0.4 dB | 0.0 dB |
| `key_highpass = 200Hz` | -4.5 dB | 0.0 dB | 0.0 dB |
| `key_highpass = 300Hz` | -1.0 dB | 0.0 dB | 0.0 dB |
| `dyn_release = 10ms` | -7.8 dB | -6.9 dB | -5.5 dB |

With a shorter kick (`bd_decay = 120ms` on the kick track, nothing else changed), the release decides how long the band stays cut:

| Setting | 30 to 80 ms | 150 to 200 ms | 275 to 325 ms |
| --- | --- | --- | --- |
| `dyn_release = 20ms` | -7.4 dB | -2.8 dB | 0.0 dB |
| 80 ms (default) | -8.1 dB | -4.7 dB | -0.2 dB |
| `dyn_release = 300ms` | -8.4 dB | -7.2 dB | -5.4 dB |

A setting on an `eq` that has no dynamic band is refused (`effect duck: dyn_attack needs a dynamic band: set dyn_range to a value other than 0 on a band`), and so is `key_highpass` without a sidechain (`effect duck: key_highpass needs a sidechain track: add sidechain = <track>`) and on a master `eq`, which listens to its own input. A dynamic band together with `channel = mid` or `side` stays refused. The three settings are not live: a lane, a scene setting or a macro that names one is refused, as for every dynamic EQ. A dynamic EQ is native only: `cicada check --profile browser` reports `effect duck uses dynamic EQ, which portable images do not have`.

## Reverb returns

An edition-2 score can route up to seven `reverb` returns, so a short room and a long hall can sit side by side. Each track reaches a reverb by name with its own `send`, post-fader unless it says `pre`:

```cicada
cicada 2
tempo 72
fx hall reverb { size = 1.4 decay = 6s damp = 3500Hz }
fx room reverb { size = 0.5 decay = 600ms damp = 7000Hz }
track keys piano { send hall = -12dB send room = -18dB pre }
pattern chords { [c4 e4 g4] - - - | [a3 c4 e4] - - - }
scene main { keys = chords }
song { main*2 }
```

The first reverb a score declares is return slot B, as it always was; each later one takes the next of slots C to H. The mix adds the returns in slot order (the delay or tape echo, then slot B, then C to H), so a score with one echo and one reverb renders the same bytes as before. A score with more than one reverb renders through the scheduled engine (`render`, `play` and Studio's native playback).

What a later reverb does not have yet: scenes, `automate`, routes and macros reach only the first reverb's controls and its send, so a path such as `room.decay`, or a send path such as `keys.send.room`, is refused with `CICADA-UNSUPPORTED` (`keys.send.reverb` is the send to the first reverb, not to `room`); Studio meters only the first reverb, and its knob for a send to a later reverb shows the written level but cannot preview a change while it plays; `cicada stems` refuses the score, because the stems folder has a `return-b.wav` and no file for the others; and a portable (browser or WAM2) image refuses it with "portable images hold one reverb return until image version 19", rather than drop the later reverbs' sends. `cicada check --profile browser` names each later reverb, for example `effect room is reverb return 2 of 2`. Edition 1 addresses returns by kind (`send_b`), so a second reverb there reports `CICADA-VERSION`, and an eighth reverb reports `CICADA-LIMIT` at its declaration.

## Sends to buses

A track or a group bus can send to a group bus. A bus that other sources send to is an aux bus: it has its own level, pan and `insert` chain, so it is also the return strip. Use it for a shared room with an EQ after the reverb, for parallel compression, or for a feed that ignores the fader.

```cicada
cicada 2
tempo 96
fx verb reverb { size = 1 decay = 2.2s mix = 1 }
fx air eq { frequency = 8kHz gain = 3dB }
bus room { insert = verb -> air level = -6dB }
bus drums { send room = -15dB }
track vox acid { send room = -12dB }
track snare drums { out = drums send room = -9dB pre }
pattern line acid steps=4 { c3 . . . }
pattern hits drums { sd: x... }
scene main { vox = line snare = hits }
song { main*2 }
```

The rules:

1. The target is a group bus you declared. A send to `music`, `sfx` or `master` stays refused with `CICADA-UNSUPPORTED`.
2. The level is a unitless number from 0 to 1, or -60 to 0 dB, as for a send to a return. A send is post-fader unless it says `pre`; a bus's `pre` send is taken before the bus's level and pan.
3. A source has at most one send to each bus, and a score has at most eight group buses.
4. A track or a bus may not send to the bus that is its `out` (it would feed the bus twice): `CICADA-ROUTE`.
5. `out` and `send` edges together must not form a cycle: `CICADA-ROUTE` names the buses. A bus never has to be declared before the buses that send to it; the engine runs each bus after every bus that feeds it, so a send arrives on the same frame.
6. A send leaves its source before the source's `out` buses add their latency, so the engine holds each send back by the latency of its source's `out` path (a track's bus, and the buses that bus feeds). The send then reaches the aux bus with the dry signal and not before it: a parallel copy of a drum bus that has a convolution insert does not flam against the bus. The aux bus's own chain is not compensated: a gate with lookahead, a convolution or an oversampling clipper on the aux bus adds that much pre-delay to the aux path (31 frames for the clipper). A compressor keyed from a track with a latent insert is not compensated either: its key is late by that insert's own latency. A score with no send to a bus has no such delay line, so its bytes do not change.

`mute = on` now works on a group bus. A muted bus is silent and so are its sends. Unlike `level = off`, no automation of the bus level can lift it. A bus that sets both `level = off` and `mute = on` is refused (`CICADA-PARAM`): keep one. `solo` is still refused.

`send.<bus>` paths are saved and recompiled: `setparam` and the Studio mixer write the level (`vox.send.room`), but `automate`, scenes, routes and macros are refused with "send to bus room is fixed until the score is recompiled". `cicada audition` measures a track on a bus by the bus's gain; see [audition](../manual/audition.md) for how it counts sends into the bus. The aux path of a track's own send is not added to that track's in-mix level.

A score with a group bus is refused by `cicada check --profile browser` (`CICADA-UNSUPPORTED`, "bus room is a custom group bus, which portable images do not support"), with or without a send. A score with sends to buses renders through the scheduled engine only, and does not change the bytes of a score that has none. The stems folder holds a `bus-<name>.wav` for each bus. A bus that receives a send is recorded in `manifest.json` with `"has_sends": true`; `cicada verify-stems` does not check that bus's own sum (its input is more than the tracks routed to it), as it does not for a bus with inserts or automation, and still checks the music and sfx sums. `verify-stems` passes on `examples/fx/aux-bus.cicada` and on a plain bus that receives sends. A track's stem is taken before its `out` bus adds latency, so it leads the bus stem and the master by that latency; the sends are held back, the stem is not.

## Tape echo

`tape` is a delay return that behaves like a tape echo. Declare it where you
would declare a `delay`, send tracks to it the same way, and a score has one
delay return: either `delay` or `tape`.

```cicada
cicada 2
tempo 74
fx echo tape { time = 3/16 feedback = 0.6 wow = 0.5 flutter = 0.2 saturation = 0.4 damp = 3200Hz }
track rim drums { send echo = 0.8 pre }
pattern hit drums { rs: x... .... .... .... }
automate echo.time { @1.1.1 608ms @3.1.1 300ms smooth }
scene main { rim = hit }
song { main*4 }
```

In this score the repeats start at 608 ms and, over two bars, slow their
spacing down to 300 ms. The pitch of the repeats rises while the time shortens
and falls while it lengthens, as it does when you turn the delay knob on a tape
machine.

| Control | Unit | Range | Default |
| --- | --- | --- | --- |
| `time` | note division or ms | 1/32 up to 2 s, 1 ms to 2000 ms | 1/8 |
| `feedback` | unitless | 0–0.95 | 0.4 |
| `wow` | unitless | 0–1 | 0.4 |
| `flutter` | unitless | 0–1 | 0.2 |
| `saturation` | unitless | 0–1 | 0.3 |
| `damp` | Hz | 1000–16000 | 5000 |
| `highpass` | Hz, or `off` | 20–2000 | off |

All seven controls take scene settings (`echo.feedback = 0.3`) and `automate`
lanes (`echo.time`, `echo.wow`, `echo.flutter`, `echo.feedback`,
`echo.saturation`, `echo.damp`, `echo.highpass`). Each moves through a 5 ms
smoother, except `time`, which glides as described below. `highpass` is
described in [Echo highpass](#echo-highpass).

**What it models.**

- One read head over a 2-second stereo buffer. A change of `time`, from
  automation, a scene, or a tempo change on a synced time, moves the head at up
  to half a sample per sample, so the repeats play between 0.5x and 1.5x speed
  during the move. Nothing crossfades. A jump of 300 ms takes 0.6 s.
- Wow: slow drift of the head (two sines near 0.37 and 1.3 Hz), up to 3 ms of
  excursion at `wow = 1`. Flutter: fast ripple (near 7 and 11 Hz), up to 0.25 ms
  at `flutter = 1`.
- A one-pole `damp` filter and a `tanh` limiter inside the feedback loop.
  `saturation` drives that limiter harder and divides the drive back out, so
  quiet repeats keep the `feedback` gain and loud repeats compress.
- With `wow`, `flutter` and `saturation` at 0, `tape` matches a stereo `delay`
  that has the same time, feedback and `damp`, no ping-pong, width 1 and mix 1.
  The match is byte for byte when the time is a whole number of frames. For
  other times it differs by float rounding, under -120 dB.

**What it does not model.** There is no tape-head frequency response, no
hiss, no bias or print-through, and no motor inertia beyond the fixed glide
rate. There is no ping-pong, width or mix control: the return is always
wet-only and stereo-preserving. It cannot be a track insert or a master stage.
Modulation routes to its controls are not supported yet. Portable browser kernel
images refuse a score that declares `tape`, with a clear error; native playback
and offline `render` and `stems` support it.

## Echo highpass

`highpass` puts a one-pole high-pass filter where the signal enters the echo
line of the `delay` and `tape` returns: the send and the feedback together.
The first repeat has passed it once, and every later repeat once more, so the
echo is thin from its first repeat and thins further to its snap: the dub echo
throw. The `damp` low-pass sits in the feedback alone, so repeat n has passed
the high-pass n times and `damp` n − 1 times. It is off unless you set it.

```cicada
cicada 2
tempo 74
fx echo tape { time = 3/16 feedback = 0.75 damp = 4kHz highpass = 250Hz }
track rim drums { send echo = 0.8 pre }
pattern hit drums { rs: ..x. ..x. ..x. ..x. }
scene main { rim = hit }
song { main*8 }
automate echo.highpass { @1.1.1 250Hz @5.1.1 1200Hz exponential @8.1.1 120Hz exponential }
```

`examples/fx/dub-echo-highpass.cicada` plays the same move with an off-beat
stab.

| Control | Unit | Range | Default |
| --- | --- | --- | --- |
| `highpass` | Hz, or `off` | 20–2000 | off |

It takes the same paths as `damp`: the effect block (`highpass = 300Hz`, or
`highpass = off`), scene settings (`echo.highpass = 600Hz`, or `= off`) and
`automate echo.highpass` lanes, which interpolate on a logarithmic curve. A
cutoff glides through the echo's 5 ms smoother; turning the filter on or off
fades its effect in or out over the same time. Like `damp`, it takes no `mod`
route: routes reach track mixer and voice parameters, and a route to an echo
control reports `CICADA-ROUTE`.

What it does to each repeat, measured by
`TestEchoHighpassRepeatsLoseTheirLows` in `kernel/measure` at 48 kHz (250 ms,
feedback 0.8, `damp` at 16 kHz; the first repeat's level below the burst, then
the dB each later repeat loses against the one before; 44.1 and 96 kHz agree
within 0.3 dB):

| `highpass` | 80 Hz: first repeat | 80 Hz: per repeat | 2 kHz: first repeat | 2 kHz: per repeat |
| --- | --- | --- | --- | --- |
| off | 0 | 1.9 | 0 | 2.0 |
| 100 Hz | 4.2 | 6.1 | 0.1 | 2.1 |
| 300 Hz | 11.9 | 13.8 | 0.3 | 2.3 |
| 1000 Hz | 22.5 | 24.4 | 1.5 | 3.5 |

Off, the first repeat is the send at full level and each later one falls by
the feedback alone. With a cutoff, the low burst loses the one-pole response
at 80 Hz on the way into the line and again on every pass, while the high
burst keeps nearly all of its level.

An echo without `highpass` never runs the filter: its output is the same bits
as before the control existed. The filter rounds every product before it adds
it and takes its coefficient from `kernel/dsp/detmath`, so it gives the same
bits on amd64 and arm64. Portable kernels refuse the parameter. With wow, flutter and saturation at 0, a
`tape` with `highpass` still matches a `delay` with the same settings byte for
byte at a whole-frame time.

Portable browser and WAM images refuse a score that sets or moves `highpass`
(`portable images have no echo highpass`), and `cicada check --profile browser`
lists each use. Native playback, `render` and `stems` play it.

## Same bits on every machine

**The rule.** A score renders to the same bits on amd64 (any CPU and any
`GOAMD64` level), arm64 and WebAssembly, from voice to exported file. Two
things in Go can break it, and both are ruled out everywhere on that path.

- **Fused multiply-add.** Go may compute `x*y + z` with one rounding instead
  of two on arm64 and with `GOAMD64=v3`. What is guaranteed: the compiler
  reports no product it would fuse in `kernel/`, `render/`, `cmd/cicada` and
  every package of this module they import, on arm64 and with `GOAMD64=v3`
  (`scripts/check-fma.sh` builds them with `-d=fmahash=vy`; CI runs it for
  both targets and fails on any report). The script names its exemptions:
  offline modal fitting, audition measurements, transcription and the editor
  theme's note colours, none of which produces audio. A product is rounded
  with an explicit `float32(...)` or `float64(...)`, for example
  `a + float64(b*c)`.
  Go may also fuse across statements, so a conversion of a plain value is
  needed where that value is itself a product: a variable set from a product
  in an earlier statement (`s1 := state*inv` then `float64(g*u) + float64(s1)`),
  a parameter of a function the compiler inlines into a caller that passes a
  product, and `v` in `2*v`, which the compiler rewrites as `v + v`. Elsewhere
  such a conversion prevents nothing and is left out; the compiler's report
  decides which are needed. This covers the live monitor mix in Studio, the
  vocal comp and elastic prints, and the pad sampler, as well as rendering.
- **Math library functions.** `math.Exp`, `math.Log`, `math.Pow`, `math.Sin`
  and the others can differ in the last bit by target: `math.Exp` even uses an
  FMA instruction only on amd64 CPUs that have one. Every processor in
  `kernel/fx` and its subpackages (the master EQ, compressor, limiter,
  transient shaper, width, room and normalizer, the convolution FFT, and the
  track effects: amp and cabinet, chorus, compressor, de-esser, delay, drive,
  reverb and tape), the mix in `kernel/mix`, the loudness meter and the export
  gain use `kernel/dsp/detmath` instead, whose functions return the same bits
  everywhere and are within 1 ULP of the exact result. So do the engine
  (master gain, track gains, parameter smoothing), the automation curves, the
  graph interpreter (oscillators, filters, ladder, comb), vibrato, spatial
  audio, the export schedule, every voice in `kernel/voice`, and the host and
  project code that prepares what they play: sample and impulse assets, send
  and clip gains in dB, recorded kits, the pad sampler, the expressive voices
  and time stretching. No file on the path from voice to exported file calls
  an architecture-dependent `math` function; the source guard below enforces
  it.

Still to come: a digest per voice on all three targets (the processors have
theirs).

**How to check it.**

```
go test -count=1 ./kernel/dsp/detmath ./kernel/fx/... ./kernel/mix ./kernel/loudness
```

pins each processor's output as a SHA-256 digest; CI runs the same tests on
arm64 and with `GOAMD64=v3`. To list fusable expressions, build for arm64 with
the compiler's FMA report:

```
GOARCH=arm64 go build -gcflags='m31labs.dev/cicada/...=-d=fmahash=vy' ./kernel/... ./render/...
```

Each `fmahash triggered FILE:LINE` line is a product that arm64 fuses;
`GOARCH=arm64 scripts/check-fma.sh` runs the same build over the whole render
path and fails on any line outside its exemptions.
`TestRenderPathAvoidsMathLibrary` in `kernel/dsp/detmath` asks `go list -deps`
for every package of this module
that `./render`, `./cmd/cicada` or a browser kernel (`./cmd/cicada-*-wasm`)
imports, reads every Go file in them, and fails on any `math` or `math/cmplx`
function outside a short list of exact ones (`Sqrt`, `Abs`, `Floor`, `Ldexp`,
bit conversions and the like) and on a dot import of either. Files that never
produce audio (Studio's meters, audition and analysis code, transcription,
modal fitting, `render/fingerprint.go`) are exempt, each with its reason in
`notRenderPath`.

The exported file itself is compared too. `TestExampleWAVParity` in
`cmd/cicada` runs `cicada render` on example scores four ways (plain,
`--normalize`, -14 LUFS / -1 dBTP, -9 LUFS / -1.5 dBTP) and hashes each WAV:

```
CICADA_WAV_PARITY_OUT=$PWD/build/wav-hashes.txt go test ./cmd/cicada -run '^TestExampleWAVParity$' -count=1 -v
CICADA_WAV_PARITY_REFERENCE=$PWD/build/wav-hashes.txt go test ./cmd/cicada -run '^TestExampleWAVParity$' -count=1 -v
```

The first command writes the hashes (CI runs it on amd64), the second compares
another machine's renders with them (CI runs it on arm64). Pull requests
render a subset; the nightly run sets `CICADA_WAV_PARITY_ALL=1` and renders
every score under `examples/`. A render known to differ is listed, with the
date and the cause, in `knownWAVDifferences`; the list can only shrink.

### True-peak ceiling without a loudness target

`--true-peak-max <dBTP>` without `--loudness`, and an `export` block with
`true_peak` and no `loudness`, hold the render to that ceiling and set no
loudness. Pass 1 renders at unity gain, as a plain render does. When its true
peak is at or under the ceiling, that file is kept, byte for byte as a plain
render writes it. Otherwise the gain is cut by the rule above and the song is
rendered again, in at most 4 passes in all and never with a positive gain. If
the ceiling is still not met, the render fails with `true_peak_over_ceiling`
and writes no file. `cicada render --json` reports a `true_peak` object with
`max_dbtp`, `measured_dbtp`, `applied_gain_db`, `passes` and `met`.

### What every render reports

Every `cicada render` measures the WAV it wrote. The text line and `levels` in
`--json` carry the integrated loudness (`integrated_lufs`), the loudness range
(`loudness_range_lu`) and the true peak (`true_peak_dbtp`); a value that does
not exist, such as the loudness of a silent file, is `null`. A `warnings` array
lists what the file shows without failing the render, and `ok` stays true:

| Code | When |
| --- | --- |
| `true_peak_over_full_scale` | The true peak is above 0 dBTP, so the file can clip on a converter or a lossy encode. |
| `safety_limiter_engaged` | The safety limiter held at least one sample at its ceiling (`levels.pre_limiter_overs` above 0): the mix is too hot before the master. |

A default render does not change its audio. `render -o` takes a `.wav` or a
`.flac` name; any other extension is refused with `unsupported_output_format`. `--bits`
takes 16, 24 or 32 and `--rate` takes 44100, 48000 or 96000; other values give
`flag_out_of_range`. A new rendered file has mode 0644.

## Studio reverb

Optional native `fx <name> reverb` settings (defaults keep `legacy` bit-identity; static, refused by browser/WASM):

- `mode`: `legacy`, `hall`, `plate`, `room`, `chamber`, `shimmer` (`legacy`)
- `early` 0–1 (0): early reflections
- `diffusion` 0–1 (0.7): input diffuser
- `mod` 0–1 (0): tank modulation
- `bass_decay` 0.25–2 (1): <250 Hz decay
- `width` 0–2 (1): wet width
- `shimmer` 0–1 (0): +1 octave feedback

```cicada
cicada 2
fx h reverb { mode = hall early = 0.5 diffusion = 0.8 mod = 0.3 bass_decay = 0.8 width = 1.2 }
track p piano { send h = -12dB }
pattern m notes steps=4 { c4 e4 g4 c5 }
scene s { p = m }
song { s }
```
