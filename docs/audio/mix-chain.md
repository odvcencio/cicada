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
| Contains a `limiter` | Ahead of the chain's last limiter, after every insert before it. Inserts after the last limiter follow it, as written. When the last limiter is the first insert, the gain goes in at the master input, which is the same place. | Your last limiter. The extra level reaches it, so it reduces peaks and a punchy mix can get louder than its natural crest allows. |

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
the chain has a limiter, `post_chain` when it has none or there is no chain),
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


## Track inserts

Track inserts accept up to eight distinct named stages in authored order.
Supported kinds are `drive`, `eq`, `comp`, `deesser`, `ampcab`, `chorus` and `gate` (see Gate and expander below). Each track owns separate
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
controls as master EQ. Track compressors detect their own stereo input and do
not accept an external sidechain. Saved chain edits rebuild independent state;
scene and live effect automation on a serial track chain are currently rejected.
The legacy single-drive insert retains its live controls. A track with exactly
one chorus also exposes `chorus_rate`, `chorus_depth`, `chorus_spread`, and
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
6. A send leaves its source before the source's `out` buses add their latency, so the engine holds each send back by the latency of its source's `out` path (a track's bus, and the buses that bus feeds). The send then reaches the aux bus with the dry signal and not before it: a parallel copy of a drum bus that has a convolution insert does not flam against the bus. The aux bus's own chain is not compensated: a gate with lookahead or a convolution on the aux bus adds that much pre-delay to the aux path. A score with no send to a bus has no such delay line, so its bytes do not change.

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
