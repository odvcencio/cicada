# Modulation

Modulation moves a track parameter using a control source. A source can be a
periodic LFO, a smooth random sway, a drawn contour, or an envelope that follows
another track. The score stores both the source and its routes, so playback,
seek, and offline rendering use the same declarations.

```cicada
cicada 2
tempo 118
track lead acid { level = -8dB }
track beat drums { level = -6dB }
pattern line acid { 1 . 3 . 5 . 3 . }
pattern pulse drums { bd: x... x... x... x... }

lfo drift { wave = triangle rate = 8bars }
sway wander { rate = 2bars octaves = 2 }
envelope drums-level { source = beat attack = 5ms release = 120ms }
contour swell { period = 4bars @0 -1 @1/4 1 smooth @1 -1 }

mod drift -> lead.pan depth = 0.5
mod wander -> lead.level depth = 2dB
mod swell -> lead.cutoff depth = 500Hz
mod drums-level -> lead.level depth = -4dB

scene groove { lead = line beat = pulse }
song { groove*8 }
```

For more sources and routes, see
[`examples/detail/modulators.cicada`](../../examples/detail/modulators.cicada).

LFO waves are `sine`, `triangle`, `square`, and `sample-hold`. LFO and sway
rates accept note lengths such as `1/4`, bar counts such as `8bars`, or
frequencies such as `0.25Hz`. A contour's period uses a note length or bar
count; its positions run from `@0` to `@1`, and its point shapes are `step`,
`linear`, `smooth`, and `exponential`. Sway accepts one to four octaves.
An envelope follows the named track after its fader; following a track and
modulating that same track is rejected to avoid a feedback cycle.

An omitted route mode means `add`: depth has the target's unit, as in `2dB`
or `500Hz`. A `multiply` route uses a plain factor instead. Routes to the same
target apply in declaration order, after the saved base and automation, then
the engine clamps and smooths the result. A source that moves a target faster
than 20 Hz at the song's fastest tempo is refused. A score supports at most 32
sources and 64 routes.

The current route targets are track level, pan, sends A and B, the acid
cutoff, resonance, envelope amount, decay, and accent controls, and the first
eight parameters an authored instrument declares, such as `bass.cutoff` (see
[live instrument parameters](#live-instrument-parameters)), and the continuous
settings of a modeled keyboard patch (see
[keyboard patch targets](#keyboard-patch-targets)). Legacy delay
and reverb settings cannot be routed. A routed track's level and pan use a
table-based calculation and can differ slightly from an unrouted track even
at zero depth. Registered-parameter routes are control-rate, not audio-rate.

Sources default to `loop = wrap`, which restarts them at the song loop. Set
`loop = continue` to fit whole cycles to the loop; Cicada warns if that moves
the authored rate by more than 10%. The envelope follower resets at load,
seek, and loop wrap.

## Rhythmic effects

In Studio, select a track and open **Device → Rhythmic effects**. Pick a
different track to trigger ducking, or set a cycle for gate, tremolo or
auto-pan. The gate closes for half a cycle with short ramps. Tremolo fades
smoothly down and back. Neither raises the level above its starting value.
Auto-pan sweeps around the saved pan position and stops at the stereo limits.

Agents can use one `rhythmfx` intent per movement in `cicada apply`. For
the tracks above, try these inside the envelope’s `intents` array.

```json
[
  {"kind":"rhythmfx","effect":"duck","track":"lead","sidechain":"beat","name":"pump"},
  {"kind":"rhythmfx","effect":"autopan","track":"lead","rate":"2bars","depth":"0.6","name":"orbit"}
]
```

Duck inserts an 8:1 compressor at −30 dB with 2 ms attack and 120 ms
release. Adjust `pump.release` with `setparam`. The synced effects create
a modulation source and route. Use `editmodulator` for timing and
`modulationroute` for depth. Run `cicada intents --json` for all four examples.

## Sources in authored instruments

An authored instrument can read a named source with `mod(name)`. It returns a
unitless value held between the engine's 128-frame control-grid updates. All
voices read the same song-positioned source, including after a seek:

```cicada
cicada 2
lfo breath { wave = triangle rate = 2bars }
instrument lead {
  voice mono { out = sine(pitch) * (0.5 + 0.4 * mod(breath)) }
}
track voice lead {}
pattern line { c4 . e4 . }
scene verse { voice = line }
song { verse }
```

The source must be declared in the project. Graph modulation inside authored
drum-kit lanes is not supported: an instrument that a kit lane plays may not
read `mod(name)` or `lfo(...)`, and `cicada check` refuses it with
`CICADA-UNSUPPORTED`, naming the kit, the lane and the instrument. To move a
drum voice with a modulation source, play its instrument on its own track
with a note pattern.
For a playable example, see
[`examples/detail/instrument-modulation.cicada`](../../examples/detail/instrument-modulation.cicada).

For a per-sample oscillator local to an authored instrument, use
`lfo(rate, wave)`. The rate is a fixed frequency from `0.01Hz` to `20Hz`;
the waveform is `sine`, `triangle`, `square`, or `sample-hold`. It follows
the song position by default, holding its phase while transport is stopped
and restarting at a song loop. Add `note` as the third argument to restart
the oscillator for each new note; a slide keeps its current phase.

```cicada
cicada 2
instrument lead {
  voice mono { out = sine(pitch) * (0.5 + 0.4 * lfo(2Hz, triangle, note)) }
}
track voice lead {}
pattern line { c4 . e4 . }
scene verse { voice = line }
song { verse }
```

Graph LFOs count toward the 32 stateful-node limit and use the optional
modular browser kernel. They are not supported inside authored drum-kit lanes.

## Keyboard patch targets

A track that plays a modeled keyboard patch (`poly_keys`, `fm_ep`, `tonewheel_organ`
and the others in `cicada params --scope patch`) takes a route to the settings
below. Name the setting on the track, as with any live row: `keys.cutoff` for a
track `keys`. The list is the continuous live rows of the registry
(`project/params.json`, ids `keys.<family>.<setting>`), and `check` refuses a
route to any other setting of a patch.

| Patches | Settings you can route | Depth unit |
| --- | --- | --- |
| `tine_ep`, `tine_bell`, `tine_bark`, `tine_tremolo`, `reed_ep`, `reed_tremolo` | `tremolo` (0 to 1), `tremolo_rate` (0.1 to 12 Hz), `auto_pan` (0 to 1), `gain` (0 to 2), `drive` (0 to 1) | Hz for `tremolo_rate`, a plain number for the others |
| `clav`, `clav_muted`, `clav_hollow` | `gain`, `drive` | a plain number |
| `tonewheel_organ`, `organ_jazz`, `organ_full`, `organ_soft` | `rotary_mix` (0 to 1), `gain`, `drive` | a plain number |
| `fm_ep`, `bell_keys`, `fm_bass` | `gain` (0.001 to 2), `op1_level` to `op6_level` (0 to 8) | a plain number |
| `brass_stab`, `soft_pad`, `poly_keys`, `sync_lead` | `cutoff` (20 to 18000 Hz), `resonance` (0 to 0.95), `drive` (0 to 1), `output` (-60 to +6 dB) | Hz for `cutoff`, dB for `output`, a plain number for the others |
| `string_machine` | `cutoff` (200 to 16000 Hz), `output` (-60 to +6 dB) | Hz for `cutoff`, dB for `output` |

The organ's drawbars and `rotary_fast` change while a note plays, but they are
not continuous automatable rows, and `sustain` is not a row the engine routes:
`check` refuses a route to any of them with `CICADA-ROUTE`. Settings that are not live
at all, such as `octave`, `voices`, `decay` or the FM routing, give
`CICADA-PARAM: unknown setting in parameter path`. The depth is limited to the
range of the setting, as for any route.

```cicada
cicada 2
tempo 124
key a minor
track keys poly_keys { octave = 3 }
pattern hold notes { step = 1/4 [1 3 5 7] - - - }
lfo wob { wave = sine rate = 1/4 }
mod wob -> keys.cutoff depth = 400Hz
scene main { keys = hold }
song { main*2 }
```

With this route the filter of `poly_keys` opens and closes four times a bar; the
same score without the `mod` line renders different audio.

## Live instrument parameters

An authored instrument's own parameters can move while it plays. A scene
setting, an automation lane, a modulation route or a macro mapping names the
parameter on the track that plays the instrument, including a track that plays
a preset of it:

```cicada
cicada 2
tempo 112
instrument pmbass {
  param cutoff = 420Hz
  voice mono { out = lowpass(saw(pitch), cutoff) * env(gate, 300ms) * 0.4 }
}
track bass pmbass { cutoff = 480Hz }
pattern line { c2 . . c2 . . eb2 . }
lfo lift { wave = triangle rate = 4bars }
mod lift -> bass.cutoff depth = 300Hz
scene verse { bass = line }
scene open { bass = line bass.cutoff = 1600Hz }
song { verse*4 open*4 }
automate bass.cutoff {
  @5.1.1 1600Hz
  @8.4.4 3000Hz exponential
}
```

The track's static setting (`cutoff = 480Hz`) is the authored value that a
scene restore or a seek returns to. A moved value glides over 20 ms. The
parameter keeps its declared unit, and its range comes from that unit:
`hz` 1–20,000 Hz on a log curve, `ms` 0–60,000 ms, `db` −60 to +24 dB,
and a unitless parameter −1,000 to 1,000; a default outside that range widens
it. Only the first eight parameters an instrument declares can move, in
declaration order; a later one is refused with the limit named. Cicada checks
the instrument at the lowest and highest values the scenes, automation, routes
and macros can give a parameter, as it checks a track's static setting, so a
delay time or comb feedback out of range is refused rather than clamped while
it plays. A seek or a scene restore also returns a routed parameter's base to
the authored value. MIDI controls cannot reach an authored parameter yet.

Native playback, `render` and `stems` move these parameters. The
portable browser and WAM images refuse a score that moves one. Reading a
modulation source inside the instrument with `mod(name)` still works there.
Drum-kit graph lanes have neither: they take no live parameters and cannot
read `mod(name)` or `lfo(...)` (see above).

## Studio and inspection

Open the **Automation** detail dock. **Modulation** lists sources and routes;
add a source, then choose a target, mode, and depth. Save a depth or remove a
route from its row. Expand a source to edit its settings or contour points, or
remove it after removing its routes. These edits validate before saving and
support Undo. Imported library sources remain read-only. A rejected edit
leaves the saved score intact.

`cicada explain score.cicada lead.cutoff @1` lists matching modulation routes
in order and labels the computed value before modulation. The actual playback
value also depends on the source signals, live state, and smoothing.

Studio plays these scores through its native audio service. The optional
AudioWorklet host and WAM export need `make build-modular-wasm`; a score that
also uses modeled keyboard voices needs `make build-keys-modular-wasm`. The
existing core and keyboard modules retain their own size budgets. The public
browser demo uses the modular module and includes the Drift sketch; keyboard
instruments and external assets remain unavailable there.
