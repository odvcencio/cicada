# MIDI effects on a pattern

A note pattern can carry four small effects that change its notes before they
play: a scale lock, a chord maker, an arpeggiator and a strum. You turn each one
on with an attribute inside the pattern's braces, next to `step` and `gate`.
The score stays readable text: the effect is in the pattern, not in a separate
file, and the same score gives the same notes every time.

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  arp = up
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

Here `arp = up` turns each held chord into a run of single notes, C3 E3 G3 C3
E3 G3 and so on, one every sixteenth note, for as long as the chord is held.

## The attributes

| Attribute | Accepts | Default | What it does |
| --- | --- | --- | --- |
| `scale_lock` | `off`, `on`, or `minor`, `major`, `dorian`, `phrygian`, `lydian`, `locrian`, `melodic`, `mixolydian`, `pent`, `majpent`, `blues`, `harmonic_minor` | `off` | Moves each note to the nearest note of a scale. |
| `chord` | `off`, `triad`, `maj7`, `min7`, `dom7`, `sus2`, `sus4`, `fifth`, `octaves`, `dim`, `aug` | `off` | Builds a chord on each note. |
| `arp` | `off`, `up`, `down`, `updown`, `random`, `chord` | `off` | Plays the notes of a held chord one after another. |
| `arp_rate` | a step size such as `1/16`, `1/8`, `1/8t`, `1/4.` | `1/16` | How long each arpeggio note lasts. |
| `arp_octaves` | a whole number, 1 to 4 | `1` | How many octaves the arpeggio climbs. |
| `arp_gate` | 10 to 100, with or without `%` | `80%` | How much of each `arp_rate` slot a note sounds. |
| `strum` | `0`, `-120ms` to `120ms`, or `-240ticks` to `240ticks` | `0` | Spreads the notes of a chord in time. |

All of them go in `notes` and `acid` patterns. A drum pattern refuses them:

```cicada-invalid CICADA-UNSUPPORTED
cicada 2
track beat drums {}
pattern groove drums {
  arp = up
  bd: x... x... x... x...
}
scene main { beat = groove }
song { main }
```

`cicada check` prints `drum patterns do not support arp` for this score, and
the same sentence with the attribute's own name for each of the others. A value
outside the table is refused with `CICADA-PARAM` (or `CICADA-GRID` for an
`arp_rate` that is not a step size), and the message names the accepted values.
For example, `arp_octaves = 5` gives `arp_octaves must be an integer from 1 to 4`.

An attribute left at its default, or set to `off`, does nothing. A pattern with
none of the four effects active plays as it always did.

## The order the effects apply in

The effects always run in this order, whatever order you write the attributes:

1. `scale_lock` moves the written notes onto the scale.
2. `chord` builds a chord on each of those notes.
3. `arp` plays the chord notes one at a time.
4. `strum` offsets the notes that start together.

The order has one consequence worth knowing: the lock runs before the chord, so
it does not correct the notes the chord adds. This pattern locks to A minor and
then builds a major triad on each note:

```cicada
cicada 2
tempo 120
key a minor
track keys poly_keys {}
pattern pluck notes {
  step = 1/8
  scale_lock = on
  chord = triad
  arp = up
  arp_rate = 1/16
  arp_octaves = 2
  arp_gate = 60%
  a2 - - - e3 - - -
}
scene main { keys = pluck }
song { main*2 }
```

The first note, A2, stays A2 under the lock. The triad then adds C#3 and E3,
and C# is not in A minor. The arpeggio plays A2 C#3 E3, then the same three
notes an octave higher, and starts over. If you want a chord that stays in the
scale, write the chord notes yourself.

`transpose` applies before the effects: `transpose = 12` on the first block
above plays the same run an octave higher. With `arp` on, `arp_gate` takes the
place of the pattern's `gate`.

## `scale_lock`

`scale_lock` moves every note to the nearest note of a scale that starts on the
key's root. A note already in the scale stays. When a note sits exactly halfway
between two scale notes, it moves down.

`on` uses the scale of the score's `key` line. A name uses that scale on the
key's root, whatever the key's own scale is.

```cicada
cicada 2
tempo 100
key d dorian
track lead acid {}
pattern wander acid {
  scale_lock = on
  d3 e3 f3 g3 a3 b3 c4 db4 d4 . . . d4 c4 a3 g3
}
scene main { lead = wander }
song { main*2 }
```

D dorian has no Db. The Db4 moves down to C4, so the run reads D E F G A B C C D
(MIDI notes 50 52 53 55 57 59 60 60 62).

A named scale locks to that scale on the key's root:

```cicada
cicada 2
tempo 100
key a minor
track lead acid {}
pattern wander acid {
  scale_lock = pent
  a3 b3 c4 d4 e4 f4 g4 a4 . . . . a4 g4 e4 c4
}
scene main { lead = wander }
song { main*2 }
```

A minor pentatonic is A C D E G. B3 moves to C4 and F4 moves to E4, so the run
becomes A C C D E E G A.

`scale_lock` spells two scales differently from `key`: `harmonic_minor` and
`mixolydian` where the `key` line says `harmonic` and `mixo` (see
[Writing music](writing-music.md#tracks-and-patterns) for the `key` names).

## `chord`

`chord` replaces each written note with a chord that starts on that note. The
table gives the semitones above the written note.

| Value | Semitones | Value | Semitones |
| --- | --- | --- | --- |
| `triad` | 0 4 7 | `fifth` | 0 7 |
| `maj7` | 0 4 7 11 | `octaves` | 0 12 |
| `min7` | 0 3 7 10 | `dim` | 0 3 6 |
| `dom7` | 0 4 7 10 | `aug` | 0 4 8 |
| `sus2` | 0 2 7 | `sus4` | 0 5 7 |

```cicada
cicada 2
tempo 100
key a minor
track keys poly_keys {}
pattern roots notes {
  step = 1/8
  chord = min7
  a2 - - - d3 - - -
}
scene main { keys = roots }
song { main*4 }
```

A2 becomes A2 C3 E3 G3, and D3 becomes D3 F3 A3 C4. A chord note above MIDI note
127 is dropped.

## `arp`

`arp` plays the notes of a held chord one at a time, in a repeating cycle, until
the chord ends. One note is its own chord: `c3` with `arp = up` repeats C3 at
every `arp_rate` for as long as it is held. Notes that start on the same step
count as one chord.

| Value | Order |
| --- | --- |
| `up` | lowest to highest, then again |
| `down` | highest to lowest, then again |
| `updown` | up, then back down without repeating the top or bottom note |
| `random` | any chord note at each slot, picked from the pattern's `seed` |
| `chord` | the whole chord at once, repeated at each slot |

The first block on this page is `up`. This is `down` at a slower rate:

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  arp = down
  arp_rate = 1/8
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

Each chord plays G3 E3 C3 G3 (then F3 A3 C4 in reverse: C4 A3 F3 C4) at one note per
eighth. `updown` goes C3 E3 G3 E3 and then repeats. `random` picks with the
pattern's `seed`, so the same score always picks the same notes:

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  seed = 7
  arp = random
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

`chord` does not break the chord up. It re-strikes it at every slot, which
gives a pulsing pad:

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  arp = chord
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

### `arp_rate`

`arp_rate` is a step size written like the pattern's `step`: `1/4`, `1/8`,
`1/16`, `1/16t` for a triplet, `1/8.` for a dotted note. It must come out as a
whole number of ticks between 30 and 3840 (960 ticks to the quarter note).
`1/7` is refused with `CICADA-GRID`. The example for `arp = down` above sets
`arp_rate = 1/8`.

### `arp_octaves`

`arp_octaves` stacks copies of the chord one octave higher, up to four in all.
With 2 the pool of notes is the chord and the chord an octave up. Notes above
MIDI note 127 are dropped.

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  arp = updown
  arp_octaves = 2
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

The first chord plays C3 E3 G3 C4 E4 G4 E4 C4 and ends there; the arpeggio goes
on to the next chord before it gets back to the bottom.

### `arp_gate`

`arp_gate` sets how long each arpeggio note sounds, as a share of its
`arp_rate` slot. 100% joins the notes; 40% leaves a gap.

```cicada
cicada 2
tempo 112
key c major
track keys poly_keys {}
pattern held notes {
  step = 1/8
  arp = up
  arp_gate = 40%
  [c3 e3 g3] - - - [f3 a3 c4] - - -
}
scene main { keys = held }
song { main*2 }
```

`arp_gate = 80` and `arp_gate = 80%` mean the same. A value under 10% or over
100% is refused.

## `strum`

`strum` spreads the notes that start together, as if a hand played a guitar
chord. The value is the whole time from the first note to the last, so a larger
value is a slower strum. A positive value plays the lowest note first. A negative
value plays the highest note first, a down-strum from the high strings.

You give it in milliseconds or in ticks. Milliseconds are turned into ticks at
the score's `tempo`, so at 90 BPM `30ms` is 43 ticks (960 ticks to the quarter note).

```cicada
cicada 2
tempo 90
key c major
track keys poly_keys {}
pattern strummed notes {
  step = 1/4
  strum = 30ms
  [c3 e3 g3 c4] - [f3 a3 c4 f4] -
}
scene main { keys = strummed }
song { main*2 }
```

The four notes of the first chord start 0, 14, 29 and 43 ticks after the beat.

```cicada
cicada 2
tempo 90
key c major
track keys poly_keys {}
pattern strummed notes {
  step = 1/4
  strum = -60ticks
  [c3 e3 g3 c4] - [f3 a3 c4 f4] -
}
scene main { keys = strummed }
song { main*2 }
```

With `-60ticks` the first chord plays C4 first, then G3, E3, C3 at ticks 0, 20,
40 and 60. A single note has nothing to spread, so `strum` leaves it alone.
`strum = 0` is the same as leaving it out. A strum over 120 ms or 240 ticks is
refused.

## How these patterns play

A score with an active effect renders through the scheduled engine, the same
engine that plays modulators, arrangements and group buses, and not through the
direct mixer. `cicada render` and `cicada midi` both apply the effects; the MIDI
file holds the notes the effects made.

A pattern with one of these effects takes no `nudge`. `cicada check` refuses it
with `CICADA-UNSUPPORTED`: `pattern p uses nudge with arp, chord, scale_lock or
strum, which is not implemented`. See [Feel](writing-music.md#feel).
