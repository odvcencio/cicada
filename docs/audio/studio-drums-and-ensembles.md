# Studio acoustic drums and orchestral ensembles

Cicada includes a native-only studio acoustic drum engine on built-in `drums` tracks and first-class native `bowed` (string section) and `brass` (horn/brass section) track kinds. All three are opt-in and deterministically synthesized with no samples.

> **Note:** Studio drums (`kit != legacy`) and built-in `bowed` / `brass` ensembles are native-engine features and are not included in the compact core WebAssembly image (`cicada-kernel.wasm`).

## Studio acoustic drums

Built-in `drums` tracks default to `kit = legacy`, which stays bit-for-bit identical to the classic drum synthesizer. Setting `kit` to any acoustic profile switches the track to the studio drum engine, featuring dual-stage kick synthesis, multi-mode snare shells with sympathetic bottom wires, pairwise-FM B20 bronze cymbals, 4-way strike micro-variation, drummer-perspective stereo panning, a 10-tap wooden room early-reflection stage feeding a 4-line Hadamard FDN room tail, parallel transient punch, and gentle console warmth.

| Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- |
| `kit` | `legacy`, `studio`, `vintage`, `rock`, `tight`, `jazz` | `legacy` | Selects the acoustic kit profile (`legacy` keeps the classic engine) |
| `room` | `0` to `1` | `0.35` | Stereo overhead and wooden room microphone send |
| `punch` | `0` to `1` | `0.45` | Parallel transient lift and soft console saturation |
| `width` | `0` to `1` | `0.7` | Drummer-perspective stereo spread |
| `tightness` | `0` to `1` | `0.5` | Shell and cymbal decay tightness |
| `tone` | `0` to `1` | `0.5` | Overhead brightness high-shelf tilt around 3.2 kHz |

All 11 drum lanes (`bd`, `sd`, `ch`, `oh`, `cp`, `rs`, `lt`, `mt`, `ht`, `cb` ride, `cy` crash) honor per-lane level, pan, tune, and decay settings.

```text
cicada 2
tempo 96
track kit drums {
  kit = studio
  room = 0.36
  punch = 0.50
  width = 0.78
  tightness = 0.52
  tone = 0.54
  level = -6dB
}
pattern beat drums {
  bd: X... ..x4. ..x6. ....
  sd: .... x9... ...x2 x9...
  ch: x6.x4. x6.x4. x6.x4. x6..x3
  oh: .... .... .... .x5..
  cb: x5... .... x5... ....
}
scene groove { kit = beat }
song { groove*4 }
```

## Built-in `bowed` and `brass` sections

Without declaring a custom `instrument`, a track may use `bowed` or `brass` directly to instantiate Cicada's physical-modeling string and brass ensemble engines.

- **`bowed` sections**: `violin` (default), `viola`, `cello`, `contrabass`
- **`brass` sections**: `trumpet` (default), `mellophone`, `trombone`, `sousaphone`, `french_horn`, `tuba`

| Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- |
| `section` | section name above | `violin` / `trumpet` | Physical instrument family profile |
| `desks` | integer `1` to `8` | `4` | Number of players/desks in the section |
| `dynamic` | `p`, `mf`, `f`, `ff` | `mf` | Baseline musical dynamic |
| `spread` | `0` to `1` | `0.7` | Stereo seating spread across the section |
| `cohesion` | `0` to `1` | `0.35` | Player timing and pitch correlation |
| `octave` | integer `0` to `6` | `4` | Default octave for unnumbered notes |

Both `bowed` and `brass` tracks support polyphonic chords and `pressure:` note expression (timbre, pitch-bend, and vibrato expression lanes are rejected). If a score declares an explicit `instrument bowed` or `instrument brass`, the declared instrument overrides the built-in ensemble track kind.

```text
cicada 2
tempo 88
key d minor
track violins bowed {
  section = violin
  desks = 6
  dynamic = f
  spread = 0.82
  cohesion = 0.36
  level = -3dB
}
track horns brass {
  section = french_horn
  desks = 4
  dynamic = mf
  spread = 0.72
  cohesion = 0.38
  level = -4dB
}
pattern strings notes steps=16 {
  gate = 96%
  a4 - - - c5 - - . d5 - - - c5 - a4 .
  velocity: 78 . . . 86 . . . 94 . . . 88 . 76 .
  pressure: 0.45 0.50 0.58 0.65 0.72 0.78 0.74 0.68 0.84 0.80 0.72 0.66 0.60 0.55 0.50 0.45
}
pattern fifths notes steps=16 {
  gate = 94%
  [d3 a3] - - - - - - . [f3 bb3] - - - - - - .
  velocity: 76 . . . . . . . 74 . . . . . . .
}
scene swell {
  violins = strings
  horns = fifths
}
song { swell*2 }
```
