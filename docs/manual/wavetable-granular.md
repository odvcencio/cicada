# Wavetable and granular voices

Cicada has two built-in voices for pads, leads and evolving bass. A `wavetable`
track morphs between the frames of a built-in wavetable and can stack up to
seven detuned copies of each note. A `granular` track builds a note from many
short overlapping grains cut from a built-in texture. A `wavetable` track plays
up to twelve notes at once and a `granular` track plays up to six; both are
played by the native engine only: the browser refuses
them (see [In the browser](#in-the-browser)).

You use either one as a track kind, like `acid` or `piano`:

```cicada
cicada 2
tempo 110
key e minor
track pad wavetable {}
pattern line notes {
  step = 1/8
  1 - - - 5 - - - 3 - - - 4 - - -
}
scene main { pad = line }
song { main*2 }
```

With no settings, a `wavetable` track uses the defaults in the table below.
Write notes as in any `notes` pattern; a bracket plays a chord.

## The wavetable voice

| Setting | Unit | Range | Default | What it does |
| --- | --- | --- | --- | --- |
| `table` | name | `basic`, `reese`, `formant`, `bell`, `vocal`, `analog`, `pwm`, `acid`, `fm_bass`, `pluck`, `organ`, `pad` | `basic` | The built-in wavetable. |
| `morph` | 0 to 1 | 0 to 1 | 0.25 | Position across the table's eight frames. |
| `unison` | whole number | 1 to 7 | 1 | Copies of each note played together. |
| `detune` | 0 to 1 | 0 to 1 | 0.15 | How far the unison copies spread apart. |
| `cutoff` | Hz | 20 to 18000 | 2400 | Filter cutoff. |
| `res` | 0 to 1 | 0 to 0.98 | 0.2 | Filter resonance. |
| `env_amt` | -1 to 1 | -1 to 1 | 0.35 | Depth of the envelope's effect on the cutoff. |
| `attack` | ms | 1 to 10000 | 10 | Amplitude envelope attack. |
| `decay` | ms | 5 to 10000 | 350 | Amplitude envelope decay. |
| `sustain` | 0 to 1 | 0 to 1 | 0.7 | Amplitude envelope sustain level. |
| `release` | ms | 5 to 10000 | 250 | Amplitude and filter envelope release. |
| `gain` | linear | 0 to 2 | 0.8 | Output level, as a multiplier. |
| `octave` | whole number | 0 to 6 | 4 | Home octave for the track's patterns. |
| `filter` | name | `svf`, `ladder`, `bandpass`, `highpass` | `svf` | Filter topology (`ladder` is a 4-pole ZDF analog ladder with feedback saturation). |
| `drive` | 0 to 1 | 0 to 1 | 0 | Pre-filter soft analog saturation. |
| `sub` | 0 to 1 | 0 to 1 | 0 | Clean mono sub oscillator one octave down. |
| `filter_attack` | ms | 0 to 10000 | 0 | Independent filter envelope attack when `filter_decay` is above 0. |
| `filter_decay` | ms | 0 to 10000 | 0 | Independent filter envelope decay; 0 follows the amplitude envelope. |
| `filter_sustain` | 0 to 1 | 0 to 1 | 0 | Independent filter envelope sustain when `filter_decay` is above 0. |
| `vel_cutoff` | 0 to 1 | 0 to 1 | 0 | Velocity sensitivity opening the filter cutoff and envelope punch. |
| `keytrack` | 0 to 1 | 0 to 1 | 0 | Keyboard tracking shifting filter cutoff relative to C4. |
| `glide` | ms | 0 to 2000 | 0 | Exponential portamento glide time constant on slid notes (`~`). |
| `morph_env` | -1 to 1 | -1 to 1 | 0 | Envelope modulation depth sweeping the wavetable morph position. |
| `lfo_rate` | Hz | 0.05 to 20 | 1.5 | Built-in sine LFO rate. |
| `lfo_morph` | 0 to 1 | 0 to 1 | 0 | LFO modulation depth sweeping the wavetable morph position. |
| `lfo_cutoff` | 0 to 1 | 0 to 1 | 0 | LFO modulation depth sweeping the filter cutoff. |
| `lfo_pitch` | 0 to 1 | 0 to 1 | 0 | LFO vibrato depth (±50 cents at 1). |

The amplitude envelope shapes loudness; when `filter_decay` is above 0, an
independent filter envelope shapes `env_amt` and `morph_env`. `table`, `filter`,
`unison`, `attack`, `decay`, `sustain`, `release`, `filter_attack`,
`filter_decay`, `filter_sustain`, `glide` and `octave` are set on the track.
`morph`, `detune`, `cutoff`, `res`, `env_amt`, `gain`, `drive`, `sub`,
`vel_cutoff`, `keytrack`, `morph_env`, `lfo_rate`, `lfo_morph`, `lfo_cutoff`
and `lfo_pitch` can also be set in a scene, automated and driven by a modulation
route (see [Modulation](modulation.md)). The ranges and defaults come from
`cicada params --json --voice wavetable`, which lists the same table.

Give values their unit: `cutoff = 700Hz`, `attack = 8ms`. A bare `cutoff = 700`
is refused with `cutoff requires hz, got unit`.

```cicada
cicada 2
tempo 110
key e minor
track bass wavetable {
  table = reese
  morph = 0.6
  unison = 5
  detune = 0.4
  cutoff = 700Hz
  res = 0.3
  env_amt = 0.5
  attack = 8ms
  decay = 400ms
  sustain = 0.75
  release = 200ms
  gain = 0.8
  octave = 2
}
pattern line notes {
  step = 1/8
  1 - - - 1 - 3 - 4 - - - 5 - - -
}
scene main { bass = line }
song { main*2 }
```

## The granular voice

| Setting | Unit | Range | Default | What it does |
| --- | --- | --- | --- | --- |
| `source` | name | `shimmer`, `choir`, `glass`, `warm`, `air` | `shimmer` | The built-in texture the grains are cut from. |
| `density` | grains per second | 1 to 60 | 16 | How often a new grain starts. |
| `grain_ms` | ms | 10 to 400 | 80 | Length of each grain. |
| `position` | 0 to 1 | 0 to 1 | 0.35 | Where in the texture the grains are read. |
| `spray` | 0 to 1 | 0 to 1 | 0.25 | Random-looking jitter of grain timing and position. It is the same on every render. |
| `pitch` | semitones | -24 to 24 | 0 | Transposes the grains. |
| `spread` | 0 to 1 | 0 to 1 | 0.65 | How far the grains spread across the stereo field. |
| `attack` | ms | 1 to 10000 | 40 | Envelope attack. |
| `decay` | ms | 5 to 10000 | 400 | Envelope decay. |
| `sustain` | 0 to 1 | 0 to 1 | 0.85 | Envelope sustain level. |
| `release` | ms | 5 to 10000 | 450 | Envelope release. |
| `gain` | linear | 0 to 2 | 0.8 | Output level, as a multiplier. |
| `octave` | whole number | 0 to 6 | 4 | Home octave for the track's patterns. |

`source`, `attack`, `decay`, `sustain`, `release` and `octave` are set on the
track. `density`, `grain_ms`, `position`, `spray`, `pitch`, `spread` and `gain`
can also be set in a scene, automated and routed. `pitch` is a plain number of
semitones with no unit: `pitch = 12`. A granular track takes no `unison`.

```cicada
cicada 2
tempo 80
key d minor
track cloud granular {
  source = choir
  density = 24
  grain_ms = 120ms
  position = 0.5
  spray = 0.3
  pitch = 12
  spread = 0.8
  attack = 200ms
  decay = 900ms
  sustain = 0.85
  release = 700ms
  gain = 0.8
  octave = 4
}
pattern line notes {
  step = 1/8
  [1 3 5] - - - [6 1' 3'] - - -
}
scene main { cloud = line }
song { main*2 }
```

## Values the score refuses

`cicada check` names the setting and the range. Some of what it prints:

| Setting | Message |
| --- | --- |
| `unison = 8` | `wavetable unison 8 is above the maximum 7 (range 1 to 7)` |
| `unison = 2.5` | `wavetable unison must be a whole number` |
| `table = glass` | `wavetable table glass is not one of basic, reese, formant, bell, vocal` |
| `cutoff = 20000Hz` | `wavetable cutoff 20000Hz is above the maximum 18000Hz (range 20Hz to 18000Hz)` |
| `res = 0.99` | `wavetable res 0.99 is above the maximum 0.98 (range 0 to 0.98)` |
| `density = 0` | `granular density 0 is below the minimum 1 (range 1 to 60)` |
| `grain_ms = 5ms` | `granular grain_ms 5ms is below the minimum 10ms (range 10ms to 400ms)` |
| `source = piano` | `granular source piano is not one of shimmer, choir, glass, warm, air` |

Each of these is a `CICADA-PARAM` error.

## Ready-made presets

`std/presets` has five presets that use these voices. Import the library, run
`cicada lib update std/presets` once, and name a preset on the track:

| Preset | Voice | What it is |
| --- | --- | --- |
| `wt-reese` | wavetable | A detuned `reese` table bass: `unison = 5`, `cutoff = 680Hz`, octave 2. |
| `wt-formant-lead` | wavetable | A `formant` table lead: `unison = 3`, `cutoff = 3600Hz`, octave 4. |
| `wt-evolving-pad` | wavetable | A slow `vocal` table pad: `unison = 7`, `attack = 450ms`, `release = 1200ms`. |
| `gran-shimmer` | granular | A `shimmer` texture an octave up (`pitch = 12`), `density = 24`. |
| `gran-choir-pad` | granular | A slow `choir` pad: `density = 20`, `attack = 380ms`, `release = 1100ms`. |

```text
cicada 2
import "std/presets"
tempo 110
key e minor
track bass presets.wt-reese { cutoff = 900Hz }
pattern line notes {
  step = 1/8
  1 - - - 1 - 3 - 4 - - - 5 - - -
}
scene main { bass = line }
song { main*2 }
```

These two blocks are fences of `text`, not `cicada`, because the import needs the pinned `cicada.sum` that `cicada lib update` writes. I checked both after pinning. A setting on the track replaces the preset's value. Here `cutoff = 900Hz`
replaces the preset's 680 Hz; `cicada explain` shows the preset's value and the
track's. A granular preset works the same way:

```text
cicada 2
import "std/presets"
tempo 80
key d minor
track cloud presets.gran-choir-pad { spread = 1 }
pattern line notes {
  step = 1/8
  [1 3 5] - - - [6 1' 3'] - - -
}
scene main { cloud = line }
song { main*2 }
```

See [Standard libraries](writing-music.md#standard-libraries) for how the pinned
imports work.

## In the browser

A score that uses either voice renders and plays natively. The browser's
portable image has neither voice, so `cicada check --profile browser` refuses
the score. This is what the binary prints for a wavetable track:

```text
wt-defaults.cicada:1:1: error CICADA-UNSUPPORTED: browser profile: track pad uses wavetable synthesis, which portable images do not have
```

and for a granular track:

```text
gran-defaults.cicada:1:1: error CICADA-UNSUPPORTED: browser profile: track cloud uses granular synthesis, which portable images do not have
```

Neither score is invalid; the same file passes a plain `cicada check`. A score
that uses either voice also renders through the scheduled engine, not through
the direct mixer.
