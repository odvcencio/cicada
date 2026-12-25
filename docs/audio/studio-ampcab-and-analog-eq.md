# Studio guitar/bass amp and analog mastering EQ

Cicada provides native-only studio extensions for `ampcab` (multi-topology guitar and bass amplifiers, microphone placement, and mechanical spring reverb) and `eq` (analog mastering and console EQ character topologies with air, Pultec-style punch, and harmonic warmth). Leaving all studio settings omitted or at their defaults preserves bit-for-bit identical legacy DSP.

> **Note:** Studio `ampcab` (`model`, `presence`, `spring`, `mic`) and studio `eq` (`character`, `air`, `punch`, `warmth`) are native-engine features and are not included in the compact core WebAssembly image (`cicada-kernel.wasm`).

## Studio `ampcab` extensions

An `ampcab` track or group-bus insert stays bit-for-bit identical to the legacy amp and cabinet at its defaults (`model = legacy`, `presence = 0.5`, `spring = 0`, `mic = 0.5`). Selecting any studio `model` or moving `presence`, `spring`, or `mic` away from neutral activates the native studio amplifier chain while preserving the exact 31-frame latency of `ampcab`.

- **Amp models**: `twin` (clean American headroom and sparkle), `tweed` (warm vintage breakup), `british` (classic mid-forward crunch), `modern` (high-gain tight low end with alias-suppressed saturation), and `svt` (deep Ampeg-style bass stack)
- **Live controls**: `drive`, `tone`, and `output` remain live insert controls (`amp_drive`, `amp_tone`, `amp_output` or `<effect>.drive`) even when a studio model is active; `model`, `presence`, `spring`, and `mic` are fixed when the score is compiled.

| Effect | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `ampcab` | `model` | `legacy`, `twin`, `tweed`, `british`, `modern`, `svt` | `legacy` | Studio guitar or bass amp and cabinet voicing |
| `ampcab` | `presence` | `0` to `1` | `0.5` | Power-amp negative-feedback presence shimmer (~3–5 kHz) |
| `ampcab` | `spring` | `0` to `1` | `0` | Mechanical spring tank reverb blend after the amplifier |
| `ampcab` | `mic` | `0` to `1` | `0.5` | Cabinet mic placement from bright on-axis (0) to warm off-axis (1) |

```text
cicada 2
tempo 110
key e minor
fx svt_bass ampcab {
  model = svt
  drive = 0.35
  tone = 0.52
  presence = 0.48
  mic = 0.45
  output = 0dB
}
fx twin_clean ampcab {
  model = twin
  drive = 0.22
  tone = 0.56
  presence = 0.58
  spring = 0.45
  mic = 0.50
  output = 0dB
}
fx tweed_edge ampcab {
  model = tweed
  drive = 0.45
  tone = 0.50
  presence = 0.52
  spring = 0.18
  mic = 0.55
  output = -1dB
}
fx brit_crunch ampcab {
  model = british
  drive = 0.62
  tone = 0.54
  presence = 0.58
  mic = 0.42
  output = -2dB
}
fx modern_lead ampcab {
  model = modern
  drive = 0.72
  tone = 0.58
  presence = 0.62
  mic = 0.38
  output = -3dB
}
track bass bass {
  model = pick_bass
  insert = svt_bass
  level = -5dB
}
track arpg pluck {
  model = clean
  insert = twin_clean
  pan = -0.35
  level = -7dB
}
track rhythm pluck {
  model = clean
  insert = brit_crunch
  pan = 0.35
  level = -7dB
}
track edge pluck {
  model = clean
  insert = tweed_edge
  pan = -0.15
  level = -9dB
}
track lead pluck {
  model = clean
  insert = modern_lead
  pan = 0.15
  level = -9dB
}
pattern p_bass notes steps=16 {
  e1 . e1 . g1 . a1 . b1 . a1 . g1 . d1 .
}
pattern p_gtr notes steps=16 {
  gate = 88%
  [e3 g3 b3] - - . [c3 e3 g3] - - . [g3 b3 d4] - - . [d3 f#3 a3] - - .
}
pattern p_lead notes steps=16 {
  gate = 80%
  . . b4 . d5 . e5 - . . d5 . b4 . g4 .
}
scene verse {
  bass = p_bass
  arpg = p_gtr
  rhythm = p_gtr
  edge = p_gtr
  lead = p_lead
}
song { verse*2 }
```

## Studio analog mastering and console `eq` extensions

An `eq` track, group-bus, or master insert stays bit-for-bit identical to the clean digital biquad EQ at its defaults (`character = clean`, `air = 0`, `punch = 0`, `warmth = 0`). Opting into any analog character or voicing control engages the zero-latency native analog EQ path. Studio EQ character applies to static stereo `eq` stages; combine mid/side (`channel = mid|side`) or dynamic (`dyn_range`) processing in a separate `eq` insert in the chain.

- **Characters**: `pultec` (broad passive bell with 75 Hz low bloom and 220 Hz mud carve via `punch`), `neve` (1073-style proportional-Q peaking bands that tighten with gain plus inductor/transformer sheen), `ssl` (focused console bells with subtle 280 Hz focus dip and 3.8 kHz clarity lift), and `air` (broad Maag-style high-frequency shelf above 14 kHz via `air`)

| Effect | Parameter | Values / range | Default | Meaning |
| --- | --- | --- | --- | --- |
| `eq` | `character` | `clean`, `pultec`, `neve`, `ssl`, `air` | `clean` | Analog mastering or console EQ character topology |
| `eq` | `air` | `0` to `1` | `0` | Broad high-frequency air band sheen above 14 kHz |
| `eq` | `punch` | `0` to `1` | `0` | Pultec-style 75 Hz low bloom + 220 Hz mud carve |
| `eq` | `warmth` | `0` to `1` | `0` | Band-limited DC-blocked 2nd-harmonic transformer warmth |

```text
cicada 2
tempo 108
key a minor
fx neve_ch eq {
  character = neve
  type = peak
  frequency = 1400Hz
  q = 1.2
  gain = 2.5dB
  warmth = 0.30
}
fx ssl_bus eq {
  character = ssl
  type = high_shelf
  frequency = 4500Hz
  gain = 1.5dB
  warmth = 0.20
}
fx pultec_master eq {
  character = pultec
  punch = 0.50
}
fx air_master eq {
  character = air
  air = 0.45
  warmth = 0.25
}
bus music_bus {
  insert = ssl_bus
  level = 0dB
}
master {
  insert = pultec_master -> air_master
}
track kit drums {
  kit = rock
  out = music_bus
  level = -4dB
}
track keys analog {
  model = rhodes
  insert = neve_ch
  out = music_bus
  level = -6dB
}
pattern p_kit drums steps=16 {
  bd: x... .... x... ....
  sd: .... x... .... x...
  ch: x.x. x.x. x.x. x.x.
}
pattern p_keys notes steps=16 {
  gate = 90%
  [a3 c4 e4 g4] - - - - - - . [f3 a3 c4 e4] - - - - - - .
}
scene main {
  kit = p_kit
  keys = p_keys
}
song { main*2 }
```
