# std/dynamics

Nine compressor, saturation and limiter settings whose numbers come from
published production practice. Each one is a ready `fx` effect, except
`kick-duck` and `pump`, which are presets the score completes with a sidechain. Import the
library, then run `cicada lib update` in the project folder to pin its hash in
`cicada.sum`.

```cicada
cicada 2
import "std/dynamics"
track bass acid { insert = dynamics.parallel }
pattern line { 1 . . . }
scene main { bass = line }
song { main }
```

Every setting below is marked **sourced** (with the tag and the page it comes
from), **derived** (a sourced number written in another unit or scale, or the
nearest value Cicada accepts; the entry names the source and the reason) or
**unsourced** (the library's own choice, which a source does not state). A
sourced number is the number the source gives; the library does not round or
retune it.

## Names

| Name | Declared as | Where it goes | Browser profile |
| --- | --- | --- | --- |
| `kick-duck` | preset on `builtin.comp` | track insert, through an `fx` line | refused (external track sidechain) |
| `pump` | preset on `builtin.comp` | track insert, through an `fx` line | refused (threshold under -40 dB, and external track sidechain) |
| `parallel` | `fx comp` | track insert | plays |
| `bus-glue` | `fx comp` | track insert or master insert | plays as a track insert; a master insert is refused |
| `ott-drums` | `fx multiband` | track insert | refused (multiband) |
| `ott-master` | `fx multiband` | master insert | refused (multiband) |
| `soft-clip` | `fx drive` | track insert or master insert | plays as a track insert; a master insert is refused |
| `sp-1200` | `fx bitcrush` | track insert | refused (bitcrusher) |
| `limiter` | `fx limiter` | master insert | refused (a master insert) |

The browser column was measured with `cicada check --profile browser` on a
score that uses each name once. A master insert needs a separately loaded
master processor, so no master insert plays in a portable browser image.

## Settings and sources

| Name | Setting | Value | Basis |
| --- | --- | --- | --- |
| `kick-duck` | `ratio` | 5 | sourced, EDM-sc: https://www.edmprod.com/sidechain-compression/ |
| `kick-duck` | `attack` | 4ms | sourced, EDM-sc |
| `kick-duck` | `release` | 60ms | sourced, EDM-sc |
| `kick-duck` | `detect` | peak | unsourced |
| `kick-duck` | `threshold` | -24dB | unsourced |
| `pump` | `ratio` | 12 | sourced, EDM-sc |
| `pump` | `threshold` | -45dB | sourced, EDM-sc |
| `pump` | `attack` | 3ms | sourced, EDM-sc |
| `pump` | `release` | 16ms | sourced, EDM-sc |
| `pump` | `detect` | peak | unsourced |
| `pump` | `makeup` | 0dB | unsourced; automatic makeup would add 20.6 dB at -45 dB and 12:1, so a duck that should leave the signal alone between kicks writes 0dB |
| `parallel` | `mix` | 0.3 | derived, EDM-par: https://www.edmprod.com/parallel-compression/ ("about 30 %", written as a fraction) |
| `parallel` | `ratio` | 8 | unsourced |
| `parallel` | `threshold` | -30dB | unsourced |
| `parallel` | `attack` | 1ms | unsourced |
| `parallel` | `release` | 100ms | unsourced |
| `bus-glue` | `detect` | rms | unsourced; the source gives no detector type |
| `bus-glue` | `ratio` | 2 | sourced, iZ-master: https://izotope.com/community/blog/how-to-master-a-song-from-start-to-finish ("2:1 to 2.5:1", the low end) |
| `bus-glue` | `attack` | 30ms | sourced, iZ-master |
| `bus-glue` | `release` | 30ms | sourced, iZ-master |
| `bus-glue` | `threshold` | -14dB | unsourced |
| `ott-drums` | `low_xover` | 88.3Hz | sourced, EDM-ott: https://www.edmprod.com/ott/ |
| `ott-drums` | `high_xover` | 2500Hz | derived, EDM-ott (the source writes 2.5 kHz) |
| `ott-drums` | `ratio` | 4 | derived, EDM-ott: the source gives an upward ratio of 4:1, which has no exact Cicada form (`multiband.ratio` is the compression ratio of the three bands, and `multiband.upward` is a 0 to 1 amount), so 4 is the nearest value |
| `ott-drums` | `low_gain`, `mid_gain`, `high_gain` | 10.3dB, 5.7dB, 10.3dB | sourced, EDM-ott (output +10.3 dB low and high, +5.7 dB mid) |
| `ott-drums` | `mix` | 0.3 | derived, EDM-ott (depth for drums, 30 %, written as a fraction) |
| `ott-drums` | `upward`, `low_thresh`, `mid_thresh`, `high_thresh`, `attack`, `release` | 0.5, -24dB, -22dB, -24dB, 5ms, 100ms | unsourced; copied from `ott-glue` in `std/fx` |
| `ott-master` | `low_xover` | 88.3Hz | sourced, EDM-ott |
| `ott-master` | `high_xover`, `ratio` | 2500Hz, 4 | derived, EDM-ott, for the reasons given for `ott-drums` |
| `ott-master` | `low_gain`, `mid_gain`, `high_gain` | 10.3dB, 5.7dB, 10.3dB | sourced, EDM-ott |
| `ott-master` | `mix` | 0.1 | derived, EDM-ott ("no more than 20 %", usually about 10 %, written as a fraction) |
| `ott-master` | the other six | as `ott-drums` | unsourced; copied from `ott-glue` in `std/fx` |
| `soft-clip` | `shape`, `gain`, `tone`, `mix` | soft, 2dB, 18kHz, 1 | unsourced numbers; the practice (a soft clip before the limiter) is iZ-limit: https://izotope.com/community/blog/an-introduction-to-limiters-and-how-to-use-them |
| `sp-1200` | `bits` | 12 | sourced, W:E-mu SP-1200: https://en.wikipedia.org/wiki/E-mu_SP-1200 |
| `sp-1200` | `rate` | 26040Hz | derived, W:E-mu SP-1200 (the source writes 26.04 kHz) |
| `sp-1200` | `mix` | 1 | unsourced |
| `limiter` | `ceiling` | -1dBTP | sourced, Spotify: https://support.spotify.com/us/artists/article/loudness-normalization/ |
| `limiter` | `lookahead` | 4ms | unsourced |
| `limiter` | `release` | 100ms | unsourced |

`ott-drums` and `ott-master` set the cross-over points, the three band output
gains (+10.3 dB low and high, +5.7 dB mid), the ratio and the depth the source
states. The gains add level: audition the song and lower the track if the true
peak comes close to the limit.

## Pump

The source gives an audible-pump compressor: ratio 12, threshold -45 dB,
attack 3 ms, release 16 ms (EDM-sc). `pump` is a preset like `kick-duck`: the
score keys it with `fx duck dynamics.pump { sidechain = kick }`. A native build
takes a threshold down to -60 dB on a track or a group bus; the music bus's
compressor stops at -40 dB, so `bus music { insert = duck }` is refused with
`effect duck: threshold is -45 dB; the music bus's compressor takes -40 dB to 0 dB; put the
compressor on a track or a group bus for -60 dB`; the portable browser kernel stops at -40 dB,
so `cicada check --profile browser` refuses it with `effect duck sets threshold
-45 dB; portable images take -40 dB to 0 dB`. `TestStdDynamicsPump` measures it:
the bass is 18.6 dB down in the 60 ms after the kick. The kick's tail stays
above -45 dB, so the duck lasts; the source's own fix is to high-pass the key at
200 Hz, which a score adds as `fx duck dynamics.pump { sidechain = kick
key_highpass = 200Hz }`.

## Kick duck

A library cannot name your track, so `kick-duck` is a preset and the score adds
the key. Give the kick its own track, declare an `fx` on the preset with
`sidechain` set to that track, and insert it on the bass:

```cicada
cicada 2
import "std/dynamics"
tempo 124
key a minor
fx duck dynamics.kick-duck { sidechain = kick }
track kick drums {}
track bass acid { insert = duck }
pattern four drums { bd: X... X... X... X... }
pattern line { gate = 100% 1 - - - - - - - - - - - - - - - }
scene main { kick = four bass = line }
song { main*2 }
```

Without the `sidechain` line the compressor listens to the bass, and the bass
does not duck. `TestStdDynamicsRender` measures both: the bass drops 3.55 dB in
the 60 ms after the kick compared with 200 ms later, and moves 0.19 dB without
the line.

## Mastering chain

Three names in order: glue, soft clip, limiter last.

```cicada
cicada 2
import "std/dynamics"
tempo 124
key a minor
track bass acid {}
pattern line { 1 . . . }
scene main { bass = line }
song { main }
master { insert = dynamics.bus-glue -> dynamics.soft-clip -> dynamics.limiter }
```

The order follows iZ-master and iZ-limit: compression, then an optional soft
clip, then the limiter at the end. Check the gain reduction: more than about
3 dB of compression or limiting brings artifacts (iZ-master, iZ-limit).

## Parallel compression and drums

`parallel` blends 30 % of a heavily compressed copy with the dry signal, because
`mix = 0.3` is the wet share. Put it on a drum track:

```cicada
cicada 2
import "std/dynamics"
track kit drums { insert = dynamics.parallel }
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... }
scene main { kit = beat }
song { main*2 }
```

`sp-1200` goes on a drum track too: `track kit drums { insert = dynamics.sp-1200 }`.
Nothing filters the signal before it is held, so the highs fold back as
aliasing; that is the sound.

## Example

`examples/std-dynamics` is an eight-bar song with a kick duck on the bass,
parallel compression on the drums and the mastering chain. It is native only.
