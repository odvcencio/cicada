# Studio solo strings, world instruments, granular clouds, mastering FX, and live voice automation

Cicada's native engine includes expressive solo bowed and world plucked instruments (`solo`), ambient cloud extensions for `granular`, analog mastering `limiter` and optical/bi-phase `phaser` modes, and click-free live `automate` and `scene` overrides across studio voices. All legacy defaults remain bit-for-bit identical, and compact WebAssembly bundles (`cicada-kernel.wasm` and `cicada-keys.wasm`) exclude these native-only extensions.

## Expressive `solo` strings and world instruments

The built-in `solo` track kind (voice budget `4`, yields to any declared `instrument solo`) models seven solo acoustic instruments with bandlimited Helmholtz bowing, waveguide cavities, legato/meend `~` slides, chords, `pressure:` swells, and `bend:` inflection:

| Model | Family | Character |
| --- | --- | --- |
| `violin` | Bowed | Solo Cremonese violin with rosin bite and delayed singing vibrato |
| `cello` | Bowed | Deep resonant solo cello with warm chest body and expressive bow swells |
| `erhu` | Bowed | Two-string Chinese fiddle with snakeskin resonance and lyrical portamento |
| `mandolin` | Plucked | Double-course teardrop body with crisp pick articulation |
| `koto` | Plucked | Long paulownia soundboard harp-zither with expressive pitch bends |
| `oud` | Plucked | Fretless pear-bowl lute with intimate wooden warmth and meend glides |
| `sitar` | Plucked | Gourd resonator with bandlimited jawari bridge shimmer and pitch slides |

Continuous parameters `tone` (0..1, default 0.55), `body` (0..1, default 0.55), `vibrato` (0..1, default 0.45), `expression` (0..1, default 0.5), and `width` (0..1, default 0.35) are live and automatable. `model` is fixed at compile time.

Use `pitch_bend` for an offset in semitones (−24 to 24, default 0). It adds to the played bend in cents, with a combined limit of two octaves in either direction. `glide` (0ms to 400ms, default 35ms) changes the slide time, including during an active legato slide. The engine keeps a 4ms minimum on slides to avoid a pitch jump.

For example, these lines bend a `lead` solo track up two semitones while shortening the next slide and bringing out the bow or pick attack. All three controls accept scene overrides, automation, and live edits. Set `lead.pitch_bend` back to zero to leave only the played bend.

```cicada
automate lead.pitch_bend { @1.1.1 0 @1.3.1 2 @2.1.1 0 }
automate lead.glide { @1.1.1 180ms @1.3.1 30ms }
automate lead.expression { @1.1.1 0.3 @1.3.1 0.8 }
```

## Studio `granular` ambient clouds

`granular.source` adds five studio ambient/cinematic textures alongside the five legacy sources: `cloud`, `tape_pad`, `crystal`, `sub_drone`, and `vocal_halo`. Three live opt-in controls (`shimmer`, `warmth`, `width`, each `0..1`, default `0`) add octave-up shimmer grains, warm analog fullness, and Hilbert quadrature stereo dispersion while keeping defaults bit-identical to the legacy granular voice.

## Studio `limiter` and `phaser` modes

- **`limiter`** (master insert): `mode = legacy | transparent | punch | analog`, `clip` (`0..1`, default `0`), and `link` (`0..1`, default `1`) add adaptive transparent release, pre-limiter soft clipping, and analog harmonic glue while preserving exact true-peak ceiling protection and lookahead latency across playback and loudness-normalized renders.
- **`phaser`** (track or group-bus insert): `mode = legacy | vintage4 | studio8 | biphase` and `warmth` (`0..1`, default `0`) add 4-stage optical, 8-stage quadrature stereo, and dual-LFO bi-phase analog topologies with JFET/optical saturation.

## Live studio voice automation and scene overrides

Continuous controls across Cicada's native studio voices now support smooth `automate` lanes, `scene` overrides, modulation `route` targets, and `live` macros:

- `analog`: `tone`, `res`, `warmth`, `chorus`, `width`
- `bass` and `pluck`: `tone`, `body`, `pluck`, `damping`, `fret_noise`, `width`
- `choir`: `breath`, `vibrato`, `warmth`, `spread`
- `wind`: `breath`, `vibrato`, `brightness`, `spread`
- `orch`: `tone`, `body`, `decay`, `width`
- `solo`: `tone`, `body`, `vibrato`, `expression`, `width`, `pitch_bend`, `glide`
- `granular`: `shimmer`, `warmth`, `width` (in addition to `density`, `grain_ms`, `position`, `spray`, `pitch`, `spread`, `gain`)

### Example: Solo cello, koto, granular cloud, and analog master limiter

```text
cicada 2
title "Cedar Chamber Sketch"
tempo 88
key d minor
seed 7

fx hall reverb {
  mode = hall
  decay = 2800ms
  damp = 6200Hz
  highpass = 180Hz
  width = 1.1
  mix = 1
}
fx lim limiter {
  mode = analog
  ceiling = -1.0dBTP
  clip = 0.20
  link = 0.90
}

track cello solo {
  model = cello
  tone = 0.48
  body = 0.65
  vibrato = 0.42
  expression = 0.55
  width = 0.35
  glide = 55ms
  send hall = 0.24
  level = -6dB
}
track koto solo {
  model = koto
  tone = 0.62
  body = 0.58
  expression = 0.55
  width = 0.45
  pan = 0.25
  send hall = 0.20
  level = -9dB
}
track cloud granular {
  source = cloud
  density = 18
  grain_ms = 140ms
  shimmer = 0.40
  warmth = 0.35
  width = 0.85
  level = -15dB
}

master {
  insert = lim
}

pattern cello_a notes steps=8 step=1/8 {
  d3 - f3~ - a3 - g3 -
  pressure: 0.40 0.55 0.72 0.80 0.75 0.60 0.50 0.42
}
pattern koto_a notes steps=8 step=1/8 {
  d4 . a4 . f4 . e4 .
}
pattern cloud_a notes steps=4 step=1/4 {
  [d3 a3 d4] - - -
}

automate cello.tone {
  @1.1.1 0.40
  @2.1.1 0.72
}

scene main {
  cello = cello_a
  koto = koto_a
  cloud = cloud_a
}

song {
  main*2
}
```

### Example: Live analog filter sweep, rotary ramp, and bi-phase phaser

```text
cicada 2
title "Live Automation Sketch"
tempo 118
key a minor
seed 19

fx phase phaser {
  mode = biphase
  rate = 0.45Hz
  depth = 0.72
  center = 950Hz
  feedback = 0.40
  stereo = 0.80
  warmth = 0.42
  mix = 0.55
}
fx lim limiter {
  mode = punch
  ceiling = -1.0dBTP
  clip = 0.30
  link = 0.75
}

track synth analog {
  model = prophet
  tone = 0.28
  res = 0.32
  warmth = 0.45
  chorus = 0.35
  width = 0.72
  level = -7dB
}
track organ analog {
  model = b3
  tone = 0.62
  chorus = 0.15
  width = 0.65
  level = -9dB
}
track keys analog {
  model = rhodes
  tone = 0.58
  insert = phase
  level = -9dB
}

master {
  insert = lim
}

pattern synth_p notes steps=8 step=1/8 {
  [a3 c4 e4] - . . [f3 a3 c4] - . .
}
pattern organ_p notes steps=4 step=1/4 {
  [a3 e4] - [g3 d4] -
}
pattern keys_p notes steps=8 step=1/8 {
  . a3 . c4 . e4 . g4
}

automate synth.tone {
  @1.1.1 0.25
  @2.4.4 0.85
}
automate organ.chorus {
  @1.1.1 0.12
  @2.1.1 0.88
}

scene intro {
  synth = synth_p
  organ = organ_p
  keys = keys_p
}
scene lift {
  synth = synth_p
  organ = organ_p
  keys = keys_p
  synth.res = 0.55
}

song {
  intro
  lift
}
```
