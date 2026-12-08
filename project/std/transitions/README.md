# std/transitions

Five one-voice instruments for the moments between sections: a riser and a
swell that build, an impact and a sub-drop that mark the drop, and a downlifter
that ends a section. Each is a plain authored instrument (`voice mono`), so it
plays in the browser profile like the other authored std instruments.

```cicada
cicada 2
import "std/transitions"
track up transitions.riser { length = 4s }
```

Import the library, then run `cicada lib update` in the project folder to pin
its hash in `cicada.sum`.

## How long a note lasts

`riser`, `downlifter` and `swell` follow a path over `length`, measured in
seconds, not in bars. Set `length` to the time the note is held. At 120 BPM one
bar is 2 s, so a four-bar build is `length = 8s`. Tie steps with `-` and set
`gate = 100%` so the note stays down; a pattern with a slower grid (`step = 1/4`)
keeps a long hold short to write. When the note is held longer than `length`,
the sound stays at its end value. When it is shorter, the sound stops early.

## Instruments

| Name | Home octave | Parameters (default) | Peak at velocity 1 |
| --- | --- | --- | --- |
| `riser` | 4 | `length = 2s` | -15.6 dBFS |
| `downlifter` | 4 | `length = 2s` | -17.4 dBFS |
| `impact` | 1 | `decay = 220ms` | -17.6 dBFS |
| `sub-drop` | 2 | `fall = 600ms` | -15.0 dBFS |
| `swell` | 3 | `length = 2s` | -16.7 dBFS |

Peaks are the left channel of one note through a track with default settings,
measured by `TestStdTransitionShapes`. Set the track `level` to taste.

### riser

Filtered noise and a rising saw. The level grows with the square of the rise,
and the noise cut-off climbs from 250 Hz to about 11 kHz, so it is quiet and dull
at first and loud and bright at the end. Its pitch (`pitch`) sets the saw
only; the saw rises one octave over `length`. The note ends with an 80 ms release.

```cicada
track up transitions.riser { length = 8s level = -12dB }
pattern build { step = 1/4 gate = 100% 1 - - - - - - - - - - - - - - - }
```

### downlifter

The riser in reverse: bright and loud at the start, falling to silence over
`length`. Put it on the last bars of a section.

```cicada
track out transitions.downlifter { length = 4s level = -12dB }
pattern fall { step = 1/4 gate = 100% 1 - - - - - - - }
```

### impact

A low sine thump (starting about three times above `pitch`, falling quickly to
it) and a short noise burst. The peak comes within 5 ms and the sound is 68 dB
down one second later at the default `decay`. `decay` is the time the thump
takes to fall by 40 dB. Hold the note for one beat or less.

```cicada
track hit transitions.impact { level = -8dB }
pattern on-the-one { step = 1/4 1 . . . . . . . . . . . . . . . }
```

### sub-drop

A sine that starts two octaves above `pitch` and falls to it. `fall` scales the
fall: the pitch is one octave above rest after about 0.6 x `fall` and within a
semitone of rest after about 2.7 x `fall`. The level dies away over about 5 x
`fall`. Set the track `octave` or write the note to choose the resting pitch.

```cicada
track low transitions.sub-drop { level = -8dB fall = 800ms }
pattern on-the-one { step = 1/4 1 . . . . . . . . . . . . . . . }
```

### swell

Two slightly detuned saws through a low-pass filter whose cut-off opens from
300 Hz to about 2.4 kHz as the level rises over `length`. The level peaks as the
note ends, then a 400 ms release lets it go. Use it as a pad that builds under
a riser.

```cicada
track pad transitions.swell { length = 8s level = -12dB }
pattern build { step = 1/4 gate = 100% 1 - - - - - - - - - - - - - - - }
```

## Example

[`examples/std-transitions`](../../../examples/std-transitions/main.cicada)
builds for four bars with the riser and the swell, drops with the impact and the
sub-drop, and ends with the downlifter.
