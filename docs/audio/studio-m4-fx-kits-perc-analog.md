# Studio delay, analog chorus, modern drum kits, orchestral percussion, hand percussion, and analog keys

Cicada provides native-only studio extensions for `delay`, `chorus`, and modern electronic/cinematic `drums` kits alongside three built-in track kinds: `orch` (tuned orchestral percussion and harp), `handperc` (11-lane acoustic hand percussion), and `analog` (classic analog polysynths and electric keys). All engines are deterministically synthesized with zero external samples.

> **Note:** Built-in `orch`, `handperc`, and `analog` voices, modern drum kits (`trap`, `club`, `lofi`, `cinematic`), studio `delay` (`mode`, `mod`, `duck`, `drive`), and studio `chorus` (`mode`, `warmth`, `feedback`) are native-engine features and are not included in the compact core WebAssembly image (`cicada-kernel.wasm`).

## Built-in `orch` and `handperc` tracks

Without declaring a custom `instrument` or `kit`, a track may use `orch` or `handperc` directly. Declaring an explicit `instrument orch`, `instrument handperc`, or `kit handperc` overrides the built-in voice.

- **`orch` models** (polyphonic `notes` patterns, default `octave = 4`): `harp` (default), `celesta`, `timpani`, `kalimba`, `glockenspiel`
- **`handperc` kits** (11-lane `drums` patterns using `bd`, `sd`, `ch`, `oh`, `cp`, `rs`, `lt`, `mt`, `ht`, `cb`, `cy`): `studio` (default), `latin`, `acoustic`, `cinematic`

| Track | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `orch` | `model` | `harp`, `celesta`, `timpani`, `kalimba`, `glockenspiel` | `harp` | Tuned orchestral percussion or harp model |
| `orch` | `tone` | `0` to `1` | `0.55` | Mallet hardness and harmonic brightness |
| `orch` | `body` | `0` to `1` | `0.55` | Soundboard, copper kettle, or box resonator body |
| `orch` | `decay` | `0` to `1` | `0.55` | Sustain tail length |
| `orch` | `width` | `0` to `1` | `0.6` | Stereo register and room width |
| `orch` | `octave` | integer `0` to `6` | `4` | Default octave for unnumbered notes |
| `handperc` | `kit` | `studio`, `latin`, `acoustic`, `cinematic` | `studio` | Acoustic hand percussion kit profile |
| `handperc` | `room` | `0` to `1` | `0.35` | Studio wood room early reflections and short ambience |
| `handperc` | `tightness` | `0` to `1` | `0.5` | Decay tightness across shells, shakers, and bells |
| `handperc` | `tone` | `0` to `1` | `0.5` | High-shelf brightness tilt |
| `handperc` | `width` | `0` to `1` | `0.75` | Stereo stage placement and room spread |

```text
cicada 2
tempo 92
key d minor
fx shim delay {
  mode = shimmer
  time = 3/16
  feedback = 0.44
  damp = 5600Hz
  mod = 0.30
  width = 0.80
  mix = 1
}
track harp orch {
  model = harp
  tone = 0.58
  body = 0.60
  decay = 0.65
  width = 0.65
  send shim = -10dB
  level = -6dB
}
track kettle orch {
  model = timpani
  tone = 0.50
  body = 0.62
  decay = 0.58
  width = 0.45
  level = -5dB
}
track perc handperc {
  kit = cinematic
  room = 0.42
  tightness = 0.48
  tone = 0.54
  width = 0.80
  level = -6dB
}
pattern p_harp notes steps=16 {
  gate = 92%
  d4 . f4 . a4 . d5 . c4 . e4 . g4 . c5 .
}
pattern p_timp notes steps=16 {
  gate = 85%
  d2 . . . . . . . a1 . . . . . d2 .
}
pattern p_perc drums steps=16 {
  bd: x... .... x... ....
  ch: x.x. x.x. x.x. x.x.
  lt: ..x. .... ..x. ..x.
}
scene cue {
  harp = p_harp
  kettle = p_timp
  perc = p_perc
}
song { cue*2 }
```

## Built-in `analog` tracks and modern drum kits

Without declaring a custom `instrument`, a track may use `analog` for studio analog polysynths and electric keys (`prophet`, `juno`, `moog`, `rhodes`, `wurli`, `b3`), supporting chords, legato slides (`~`), and `pressure:` aftertouch/swell expression. Built-in `drums` tracks add four modern studio kits alongside the acoustic kits: `trap`, `club`, `lofi`, and `cinematic`.

| Track | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `analog` | `model` | `prophet`, `juno`, `moog`, `rhodes`, `wurli`, `b3` | `prophet` | Analog polysynth or classic electric keys model |
| `analog` | `tone` | `0` to `1` | `0.55` | Filter cutoff or tine/reed/drawbar brightness |
| `analog` | `res` | `0` to `0.95` | `0.22` | Analog filter resonance or reed bite |
| `analog` | `warmth` | `0` to `1` | `0.45` | Analog drift, transformer warmth, and preamp bark |
| `analog` | `chorus` | `0` to `1` | `0.35` | Built-in BBD chorus, vibrato/tremolo, or Leslie rotary |
| `analog` | `attack` | `1ms` to `2000ms` | `12ms` | Amplitude and filter envelope attack |
| `analog` | `release` | `10ms` to `4000ms` | `260ms` | Amplitude and filter envelope release |
| `analog` | `width` | `0` to `1` | `0.65` | Stereo voice and chorus/rotary width |
| `analog` | `glide` | `0ms` to `500ms` | `0ms` | Legato portamento glide time |
| `analog` | `octave` | integer `0` to `6` | `4` | Default octave for unnumbered notes |

## Studio `delay` and `chorus` extensions

Built-in `delay` and `chorus` stay bit-for-bit identical to the legacy DSP at their defaults (`mode = legacy`, `mod = 0`, `duck = 0`, `drive = 0`; `mode = legacy`, `warmth = 0`, `feedback = 0`). Opting into any native studio setting engages the studio processor on the delay return or on track and group-bus inserts.

| Effect | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `delay` | `mode` | `legacy`, `tape`, `bbd`, `duck`, `shimmer` | `legacy` | Studio delay character topology |
| `delay` | `mod` | `0` to `1` | `0` | Stereo wow, flutter, and chorus echo modulation |
| `delay` | `duck` | `0` to `1` | `0` | Dry-triggered dynamic ducking of wet echoes |
| `delay` | `drive` | `0` to `1` | `0` | Warm analog saturation inside the feedback path |
| `chorus` | `mode` | `legacy`, `juno`, `dimension`, `ensemble`, `flanger` | `legacy` | Analog chorus, ensemble, or flanger topology |
| `chorus` | `warmth` | `0` to `1` | `0` | BBD analog warmth and gentle HF smoothing |
| `chorus` | `feedback` | `0` to `0.85` | `0` | Bounded comb-filter regeneration |

```text
cicada 2
tempo 120
key a minor
fx duck_echo delay {
  mode = duck
  time = 1/8
  feedback = 0.40
  damp = 5500Hz
  duck = 0.60
  drive = 0.20
  width = 0.78
  mix = 1
}
fx juno_ch chorus {
  mode = juno
  rate = 0.6Hz
  depth = 3.0ms
  spread = 0.85
  warmth = 0.40
  mix = 0.50
}
track kit drums {
  kit = club
  room = 0.22
  punch = 0.55
  tightness = 0.60
  level = -4dB
}
track sub analog {
  model = moog
  tone = 0.46
  res = 0.24
  warmth = 0.55
  chorus = 0.0
  glide = 40ms
  octave = 2
  level = -5dB
}
track pad analog {
  model = prophet
  tone = 0.58
  res = 0.18
  warmth = 0.48
  chorus = 0.35
  insert = juno_ch
  send duck_echo = -12dB
  level = -7dB
}
pattern p_kit drums steps=16 {
  bd: x... x... x... x...
  sd: .... x... .... x...
  ch: ..x. ..x. ..x. ..x.
}
pattern p_sub notes steps=16 {
  gate = 80%
  a1 . . . a1 . c2~ d2 . . . e2 . . g1 .
}
pattern p_pad notes steps=16 {
  gate = 95%
  [a3 c4 e4] - - - - - - . [f3 a3 c4] - - - - - - .
  pressure: 0.2 0.3 0.4 0.5 0.6 0.7 0.6 0.5 0.2 0.3 0.4 0.5 0.6 0.7 0.6 0.5
}
scene club {
  kit = p_kit
  sub = p_sub
  pad = p_pad
}
song { club*2 }
```
