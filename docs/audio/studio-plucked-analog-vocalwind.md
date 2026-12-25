# Studio plucked bass, guitar, choir, woodwinds and analog dynamics

Cicada includes native-only physical-modeling engines for `bass`, `pluck`, `choir`, and `wind` tracks alongside opt-in analog studio extensions on built-in `comp` and `drive` effects. All are deterministically synthesized with zero external samples.

> **Note:** Built-in `bass`, `pluck`, `choir`, and `wind` voices, studio `comp` (`character`, `sc_highpass`, `warmth`), and studio `drive` (`mode`, `head_bump`, `bias`, `air`) are native-engine features and are not included in the compact core WebAssembly image (`cicada-kernel.wasm`).

## Built-in `bass` and `pluck` tracks

Without declaring a custom `instrument`, a track may use `bass` or `pluck` directly to instantiate Cicada's phase-compensated waveguide plucked-string engine. If a score declares an explicit `instrument bass` or `instrument pluck`, the declared instrument overrides the built-in voice.

- **`bass` models**: `pbass` (default), `jbass`, `upright`, `fretless`, `pick_bass` (default `width = 0.25`, `octave = 2`; sub-140 Hz stays mono-coherent)
- **`pluck` models**: `steel` (default), `nylon`, `clean`, `jazz`, `muted` (default `width = 0.45`, `octave = 4`)

| Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- |
| `model` | model name above | `pbass` / `steel` | Physical bass or guitar model |
| `tone` | `0` to `1` | `0.55` | Pickup and wood tone brightness |
| `body` | `0` to `1` | `0.5` | Resonant wood body or cabinet presence |
| `pluck` | `0` to `1` | `0.5` | Pluck position from warm neck (`0`) to crisp bridge (`1`) |
| `damping` | `0` to `1` | `0.45` | String and palm-mute damping |
| `fret_noise` | `0` to `1` | `0.35` | Pick click, fret slide, and release cues |
| `width` | `0` to `1` | `0.25` / `0.45` | Stereo microphone width |
| `glide` | `0ms` to `500ms` | `0ms` | Pitch glide time on slid notes (`~`) |
| `octave` | integer `0` to `6` | `2` / `4` | Default octave for unnumbered notes |

Both `bass` and `pluck` support polyphonic chords, legato slides (`~`), accents (`^`), and `bend:` note expression.

```text
cicada 2
tempo 96
key a minor
fx glue comp {
  character = vca
  threshold = -14dB
  ratio = 3
  attack = 15ms
  release = 100ms
  sc_highpass = 100Hz
  warmth = 0.28
}
fx tape_bus drive {
  mode = tape
  gain = 4dB
  head_bump = 0.30
  bias = 0.20
  air = 0.55
  mix = 0.65
}
bus rhythm {
  insert = glue -> tape_bus
  level = 0dB
}
track low bass {
  model = pbass
  tone = 0.54
  body = 0.58
  pluck = 0.46
  damping = 0.42
  fret_noise = 0.32
  out = rhythm
  level = -4dB
}
track gtr pluck {
  model = steel
  tone = 0.62
  body = 0.55
  pluck = 0.56
  damping = 0.38
  width = 0.52
  out = rhythm
  level = -6dB
}
pattern bassline notes steps=16 {
  gate = 82%
  a1 - - . a1 . c2~ d2 - - . e2 - . g1 .
}
pattern chords notes steps=16 {
  gate = 88%
  [a3 c4 e4] - - . [a3 c4 e4] . . . [g3 b3 d4] - - . [e3 g3 b3] - . .
}
scene pocket {
  low = bassline
  gtr = chords
}
song { pocket*2 }
```

## Built-in `choir` and `wind` tracks

Without declaring a custom `instrument`, a track may use `choir` (bandlimited LF glottal vocal ensemble with 5-formant vowel shaping) or `wind` (solo woodwind bore and formant model).

- **`choir` sections**: `mixed` (default), `soprano`, `alto`, `tenor`, `bass`, `air`
- **`choir` vowels**: `aah` (default), `ooh`, `mmm`, `eeh`, `swell` (expressive `ooh` to `aah` swell)
- **`wind` models**: `flute` (default), `clarinet`, `oboe`, `alto_sax`, `tenor_sax`

| Track | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `choir` | `section` | `mixed`, `soprano`, `alto`, `tenor`, `bass`, `air` | `mixed` | Vocal ensemble voicing |
| `choir` | `vowel` | `aah`, `ooh`, `mmm`, `eeh`, `swell` | `aah` | Vowel tract resonance shape |
| `choir` | `desks` | integer `1` to `8` | `4` | Singers per note |
| `choir` | `breath` | `0` to `1` | `0.32` | Aspirated breath air halo |
| `choir` | `vibrato` | `0` to `1` | `0.45` | Staggered human vibrato depth |
| `choir` | `warmth` | `0` to `1` | `0.55` | Chest warmth and upper-formant softness |
| `choir` | `spread` | `0` to `1` | `0.75` | Stereo seating spread |
| `choir` | `attack` | `10ms` to `1500ms` | `140ms` | Vocal onset time |
| `choir` | `release` | `30ms` to `2500ms` | `320ms` | Vocal release tail |
| `wind` | `model` | `flute`, `clarinet`, `oboe`, `alto_sax`, `tenor_sax` | `flute` | Solo woodwind model |
| `wind` | `breath` | `0` to `1` | `0.40` | Breath halo, attack chiff, and subtone air |
| `wind` | `vibrato` | `0` to `1` | `0.45` | Delayed singing vibrato depth |
| `wind` | `brightness` | `0` to `1` | `0.55` | Embouchure and reed brilliance |
| `wind` | `glide` | `0ms` to `300ms` | `28ms` | Legato slide glide time |
| `wind` | `spread` | `0` to `1` | `0.25` | Stereo room microphone width |

Both `choir` and `wind` default to `octave = 4` and support polyphonic notes, legato slides (`~`), and `pressure:` note expression.

```text
cicada 2
tempo 84
key d minor
fx console_sat drive {
  mode = console
  gain = 3dB
  bias = 0.25
  air = 0.62
  mix = 0.55
}
fx opto_glue comp {
  character = opto
  threshold = -16dB
  ratio = 3
  attack = 20ms
  release = 160ms
  sc_highpass = 90Hz
  warmth = 0.22
}
master {
  insert = opto_glue -> console_sat
}
track vox choir {
  section = mixed
  vowel = swell
  desks = 4
  breath = 0.34
  vibrato = 0.48
  warmth = 0.60
  spread = 0.78
  attack = 180ms
  release = 420ms
  level = -6dB
}
track solo wind {
  model = alto_sax
  breath = 0.42
  vibrato = 0.52
  brightness = 0.58
  glide = 36ms
  spread = 0.28
  level = -4dB
}
pattern pad notes steps=16 {
  gate = 96%
  [d3 a3 f4] - - - - - - . [c3 g3 e4] - - - - - - .
  pressure: 0.35 0.45 0.55 0.68 0.78 0.85 0.80 0.70 0.40 0.50 0.62 0.74 0.82 0.86 0.75 0.60
}
pattern melody notes steps=16 {
  gate = 90%
  a4 - - c5~ d5 - - . f5 - e5~ d5 c5 - a4 .
  pressure: 0.48 0.58 0.66 0.76 0.84 0.80 0.72 0.64 0.88 0.82 0.76 0.70 0.65 0.60 0.55 0.45
}
scene refrain {
  vox = pad
  solo = melody
}
song { refrain*2 }
```

## Studio `comp` and `drive` extensions

Built-in `comp` and `drive` effects stay bit-for-bit identical to the legacy DSP at their defaults (`character = clean`, `sc_highpass = 0Hz`, `warmth = 0`; `mode = legacy`, `head_bump = 0`, `bias = 0`, `air = 0.5`). Opting into any native studio setting engages the studio processor on tracks, group buses, the music bus, or the master chain.

| Effect | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `comp` | `character` | `clean`, `vca`, `opto`, `fet` | `clean` | Analog detector, envelope, and knee topology |
| `comp` | `sc_highpass` | `0Hz` to `300Hz` | `0Hz` | 2-pole Butterworth sidechain highpass (`0Hz` disables) |
| `comp` | `warmth` | `0` to `1` | `0` | Level-compensated harmonic warmth on the compressed path |
| `drive` | `mode` | `legacy`, `tape`, `console`, `tube` | `legacy` | Analog saturation curve topology |
| `drive` | `head_bump` | `0` to `1` | `0` | Additive 85 Hz magnetic tape head-bump warmth |
| `drive` | `bias` | `0` to `1` | `0` | Asymmetric DC-blocked 2nd-harmonic bias |
| `drive` | `air` | `0` to `1` | `0.5` | Analog 6.5 kHz high-shelf sheen and tape rolloff balance |
