# Reading a score's notes

`cicada theory` reads a score the way playback plays it and says what every
rhythm, chord and line is. It renders no audio. It also lists the notes that
have no stated reason, with the measure that says so, where the limit comes
from, and edits that repair each one.

Use it to answer questions such as "is this kick a Euclidean rhythm?", "which
chord sounds in bar 3?", "how far does the pad move between chords?" and "why
is this note here?". Every decision the command makes uses whole numbers, so
the report is the same on every machine.

## Run it on a small score

This score has a drum kit, a clave, a bass, a pad and a lead. One lead note
(`4#`) does not belong to A minor.

<!-- agent-example-file: main.cicada -->

```cicada
cicada 2
tempo 100
key a minor
track kit drums {}
track clave drums {}
track bass acid {}
track keys poly_keys { octave = 3 }
track lead acid { octave = 4 }
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern son drums { rs: x..x ..x. ..x. x... }
pattern low { 1 . . 1 . . 5, . 6, . . 6, . . 3 . }
pattern pad notes { step = 1/4 gate = 100% [1 3 5] - [6, 1 3] - }
pattern tune { 5 . 4 3 . . 4# . 1 . 7, 1 . . 2 . }
scene a { kit = beat clave = son bass = low keys = pad lead = tune }
song { a*4 }
```

<!-- agent-example: theory main.cicada -->

```text
main.cicada: 4 bars of 4/4 at 100 BPM, key a minor, profile loop. Notes are read as playback plays them; nothing is rendered.
rhythm
  kit/beat   bd  x...x...x...x...  E(4,16); a hit every 4 steps; syncopation 0
  kit/beat   sd  ....x.......x...  E(2,16) delayed 4; a hit every 8 steps from step 5; syncopation 3 alone, 0 with the kit
  clave/son  rs  x..x..x...x.x...  son clave 3-2 [sourced: Toussaint 2005, Euclidean rhythms]; not Euclidean, 1 step from E(5,16); syncopation 4
  bass/low       x..x..x.x..x..x.  tresillo twice [sourced: Toussaint 2005, Euclidean rhythms]; syncopation 4
  keys/pad       x.x.              E(2,4); a hit every 2 steps; syncopation 0
  lead/tune      x.xx..x.x.xx..x.  free: nearest is cinquillo x.xx.xx., 2 steps away; syncopation 4
chords
  keys/pad  step 1  [1 3 5]   Am  i    set [0,3,7]  in key
  keys/pad  step 3  [6, 1 3]  F   bVI  set [0,3,7]  in key
  harmony bar 1: Am i; F bVI;
  harmony bar 2: Am i; F bVI;
  harmony bar 3: Am i; F bVI;
  harmony bar 4: Am i; F bVI;
  key from the notes: a minor (same to the written a minor; 99 % of the note time is on the written key's notes, r 0.944)
progressions
  keys/pad  Am to F: written motion 11 semitones, least possible 1, 2 common tones, largest move 4, Tonnetz L, 4 times
  keys/pad  F to Am: written motion 11 semitones, least possible 1, 2 common tones, largest move 4, Tonnetz L, 3 times
lines
  bass/low   6 notes: steps 16.6 %, repeats 33.3 %, leaps 50 %, largest leap 7, range 8 semitones (e2 to c3), median f2, the chord root on 100 % of 4 downbeats
  lead/tune  8 notes: steps 62.5 %, repeats 0 %, leaps 37.5 %, largest leap 6, range 9 semitones (g4 to e5), median b4, 1 leap with no turn
reasons
  bass/low   6 chord tones
  keys/pad   2 chords
  lead/tune  4 chord tones, 1 passing, 1 neighbour, 1 free scale tone, 1 none
findings
  warn note_outside_key: lead/tune step 7 (4#, d#5) in bar 1 is outside a minor, is not a tone of Am and does not move by semitone between two notes of the key [convention]
       repair 1: move it to e5 (chord tone of Am, 1 semitone up)
       repair 2: move it to d5 (escape tone, 1 semitone down)
tracks
  kit    drums   24 events
  clave  drums   20 events
  bass   bass    24 events  e2 to c3, median f2
  keys   chords  8 events  f3 to e4, median a3
  lead   line    32 events  g4 to e5, median b4
```

The report has one section for each kind of fact: `rhythm`, `chords`,
`progressions`, `lines`, `reasons` and `findings`, then `tracks`. A section
with nothing in it is left out. Steps count from 1 in the text and from 0 in
the JSON, as edit labels do.

Add `--json` to get one `cicada.theory.v1` document with the same facts and
more, described in [Agents and JSON output](agents.md).

## What it reads, and what it does not

- **Notes as playback plays them.** The reading follows the song through
  scenes, chains and arrangements, so a pattern that plays four times counts
  four times. Each note is named by its track, pattern, bar and step.
- **No audio.** Nothing is rendered, so the report says nothing about timbre,
  level or loudness. Use [Audition](audition.md) for those.
- **What is written.** A drum hit written with a chance (`x?50`) is a hit in
  its row, because the row is what the score says. The report counts such hits
  in `chance_hits`.
- **Performance patterns.** A pattern played from a performance has no steps.
  Its notes are read and counted, and the report says that they have no step to
  repair.
- **MIDI effects.** Notes made by `arp`, `chord` or `strum` are read, but they
  have no written step, so no repair is offered for them. `scale_lock` only
  changes pitches; the report says its notes are made, and offers no repair.
- **Audio tracks** are not read.
- **Bars with no written chord.** A bar where no pattern writes a chord has no
  harmony. Its notes are tested against the key only, and the report says how
  many bars that is.
- **Long songs.** A reading covers at most 256 bars. `--from <bar>` and
  `--bars <n>` read part of a song.

What the reading could not cover is in `limits`, one sentence each.

## Profiles

A profile chooses which rules make findings. Facts and reasons are the same in
every profile; only the findings change.

| Profile | For | What it switches on |
| --- | --- | --- |
| `loop` (the default) | current popular and electronic music: loops of block chords, a bass, a lead | a note outside the key needs a reason; the bass on a strong beat takes a chord tone; close intervals low in the register; drum hits against their lane's rhythm. Voice-leading rules are off, because block chords in a loop are not independent voices. |
| `voices` | music of independent voices | everything in `loop`, with the bass and low-close checks at `warn`, and the voice-leading rules: parallel fifths and octaves, a voice passing its neighbour, wide spacing, an unresolved seventh or leading tone. A non-chord note must resolve by step. |
| `modal` | a drone or a mode | the key is the mode, and chords are ignored: a note outside the mode needs a reason. |
| `none` | facts only | no finding at all; the reasons are still counted. |

The `voices` rules come from principles that Huron (2001) derives from
perception, and each finding names its principle:

| Principle | Rules it gives | Findings |
| --- | --- | --- |
| tonal fusion and pitch co-modulation | do not move two voices in parallel fifths or octaves | `parallel_fifths`, `parallel_octaves` |
| pitch proximity | keep voices from passing each other; resolve a seventh and the leading tone by step | `voice_overlap`, `seventh_unresolved`, `leading_tone_unresolved` |
| minimum masking | space chords wider at the bottom than at the top | `spacing_wide` |

Cicada's grouping of the rules under these principles is its own reading of the
paper. The `voices` rules test chords that are connected, that is, where the
first chord still sounds, or ended within one step of its pattern, when the
second starts.

## Telling it what a lane or a pattern is

The reading recognises a lane by its row. When you know what a lane is meant
to be, say so, and the reading tests the lane against it. A declaration lasts
for one run; give the same flags again next time.

| Flag | Meaning |
| --- | --- |
| `--timeline kit/rs=son-clave-3-2` | the lane `rs` on track `kit` is son clave 3-2. A row that differs is `timeline_broken`; the same necklace started elsewhere is `timeline_rotated`. `cicada theory --timelines` lists the ids. |
| `--role <pattern>=timeline` | the pattern's hits are a timeline. |
| `--role <pattern>=ostinato` or `pedal` | the pattern's notes have that reason: a repeated figure, or one held pitch class. |
| `--role <pattern>=fill` | the pattern's hits are a fill. |
| `--role <pattern>=free` | the pattern is skipped: no reasons, no findings. |
| `--scene-key bridge=a-major` | read the scene `bridge` in its own key. |
| `--bass <track>` | the bass is this track. Without it, the bass is the lowest pitched track that is not a chord track, when its median pitch is under MIDI 48. |
| `--style <id>` | take a style card's profile (unless `--profile` is given) and declare its timelines. |

A style card can carry a `theory` block: the profile it was written for and the
rows of its starter that the card states, such as `E(4,16)` for a kick or
`timeline:son-clave-3-2` for a clave. `--style` reads a score against that
block. See [Writing in a style](styles.md).

## The facts

Each fact below has its definition, and an example that the binary printed for
a style starter in this repository. A definition is Cicada's own; where it
rests on published work, the work is named. In the JSON, the field names are in
`code` type.

### Rhythm

One `rhythms[]` entry describes one lane of one drum pattern, or one pitched
pattern. The row is the written onsets: a note, hit or chord is an `x`, a rest
is `.`, a tied step is not an onset, and a ratchet is one onset.

<!-- theory-run: internal/styles/cards/styles/reggaeton/starter.cicada | sections: rhythm | match: dembow-timbal -->

```text
$ cicada theory starter.cicada
rhythm
  kit/dembow-timbal     bd  x...x...x...x...  E(4,16); a hit every 4 steps; syncopation 0
  kit/dembow-timbal     sd  ...x..x....x..x.  dembow snare twice [derived: Native Instruments blog, reggaeton tutorial]; not Euclidean, 2 steps from E(4,16); syncopation 9 alone, 0 with the kit
  kit/dembow-timbal     rs  x.x.x.x.x.x.x.x.  E(8,16); a hit every 2 steps; syncopation 0
  kit/dembow-timbal     ht  ..............x.  E(1,16) delayed 14; a hit every 16 steps from step 15; syncopation 3 alone, 0 with the kit
```

- **Euclidean rhythm** (`euclid`, `class`). `E(k,n)` spreads `k` hits over `n`
  steps as evenly as whole steps allow (Bjorklund's algorithm, as Toussaint
  2005 describes it). `E(4,16)` is a hit every 4 steps. A row is Euclidean when
  it is `E(k,n)` started on any of its hits; `delayed 4` says by how many
  steps. For a row that is not, `distance` is the least total number of steps
  its hits must move to reach one: 0 means Euclidean.
- **Named rhythm** (`timeline`). A row that matches a rhythm of the table below
  at some rotation is named, with the rotation and the source. Son clave is
  `x..x..x...x.x...`; it is not Euclidean (its gaps are 3, 3, 4, 2, 4, and
  `E(5,16)` allows only 3 and 4), and the report says it is 1 step from
  `E(5,16)`. "Not Euclidean" is never a fault in itself.
- **Class.** `silent`, `pulse` (a hit every so many steps), `timeline`,
  `euclidean`, `card` (a row a style card states) or `free` (none of these).
  For a free row, `nearest` gives the closest cell and the hits that differ.
- **Cell and period** (`cell`, `period_steps`, `repeats`). The shortest figure
  that, repeated, gives the row. The `bd` row above is `x...` four times.
- **Gaps** (`ioi`). Steps from each hit to the next, round the cycle.
- **Distances** (`pair_distances`). For every pair of hits, the shorter
  distance round the cycle, counted.
- **Density** (`density_permille`). `1000 * k / n`.
- **Evenness and balance** (`evenness_permille`, `balance_permille`). Place the
  hits on a circle of `n` points. Balance is 1000 when the hits' centre of mass
  is the circle's centre. Evenness is 1000 when the hits are equally spaced.
  The report shows them and decides nothing with them.
- **Deep and odd** (`deep`, `oddity`). A rhythm is deep when every distance
  that occurs has its own count, and the counts are 1, 2, up to `k - 1`
  (Demaine and others, 2009). A rhythm on an even number of steps has the
  oddity property when no two hits are exactly half a cycle apart.
- **Syncopation** (`syncopation`, `syncopation_kit`). Each step has a weight:
  in 4/4 on sixteenths, step 0 is 0, step 8 is -1, steps 4 and 12 are -2, the
  other even steps -3, odd steps -4. A hit followed, before the next hit, by a
  silent step of higher weight is a syncopation, valued by the difference. A
  lane's syncopation is the sum over a cycle (Longuet-Higgins and Lee, 1984).
  A backbeat snare reads 3 alone and 0 beside a four-on-the-floor kick, so the
  report gives both: `alone`, and `with the kit`.
- **Ghosts, ratchets, chances** (`ghost_hits`, `ratchet_hits`, `chance_hits`).
  A ghost is a hit at velocity 70 or less.

Syncopation has no finding. Witek and others (2014) found that listeners'
wish to move and their pleasure rose with syncopation and then fell again, and
no published number says where "too much" begins on this sum.

Two more facts compare patterns that sound together in one scene:

- **Cross-rhythm** (`cross_rhythms[]`). Two pulse rows on two tracks, with `p`
  and `q` hits in the span where their cycles meet again, form the ratio
  `p/g : q/g`, where `g` is the greatest common divisor of `p` and `q`. It is
  listed when neither term is 1. Twelve steps with a hit every 2nd step (6
  hits) against a hit every 3rd (4 hits) is 6:4, that is 3:2. `cycle_ticks`
  says how long until they meet.
- **Polymetre** (`polymetre[]`). Two patterns whose lengths do not divide one
  another meet again after `lcm` of their lengths. `realign_bars` counts the
  bars, to compare with `scene_bars`, the longest run of that scene.

<!-- agent-example-file: cross.cicada -->

```cicada
cicada 2
tempo 96
track kit drums {}
track clave drums {}
pattern twos drums {
  step = 1/8t
  bd: x.x.x.x.x.x.
}
pattern threes drums {
  step = 1/8t
  rs: x..x..x..x..
}
scene a { kit = twos clave = threes }
song { a*2 }
```

<!-- agent-example: theory cross.cicada --json -->

```json
{"cross_rhythms": [{"scene": "a", "ratio": "3:2", "cycle_ticks": 3840}]}
```

### Chords and harmony

A chord is a written step with two or more notes.

<!-- theory-run: internal/styles/cards/styles/pop/starter.cicada | sections: chords -->

```text
$ cicada theory starter.cicada
chords
  chords/axis-chords  step 1   [1 3 5]    Am  i     set [0,3,7]  in key
  chords/axis-chords  step 17  [6 1' 3']  F   bVI   set [0,3,7]  in key
  chords/axis-chords  step 33  [3 5 7]    C   bIII  set [0,3,7]  in key
  chords/axis-chords  step 49  [7 2' 4']  G   bVII  set [0,3,7]  in key
  harmony bar 1: Am i;
  harmony bar 2: F bVI;
  harmony bar 3: C bIII;
  harmony bar 4: G bVII;
  harmony bar 5: Am i;
  harmony bar 6: F bVI;
  harmony bar 7: C bIII;
  harmony bar 8: G bVII;
  key from the notes: c major (relative to the written a minor; 100 % of the note time is on the written key's notes, r 0.94)
```

- **Pitch classes and prime form** (`pcs`, `prime`). A pitch class is a note
  without its octave, 0 to 11 with C as 0. The prime form is the most compact
  way to write the set as a transposition or an inversion of itself. A major
  and a minor triad share the prime form `[0,3,7]`.
- **Interval vector** (`interval_vector`). For the interval classes 1 to 6,
  how many pairs of the chord's pitch classes lie that far apart. A triad is
  `[0,0,1,1,1,0]`.
- **Consonance index** (`huron_milli`). The interval vector times Huron's
  (1994) weights for the six interval classes, in thousandths: a major or minor
  triad is 2220, the cluster `{0,1,2}` is -3438. It suits harmonic sounds only,
  and it makes no finding: Harrison and Pearce (2020) compared 20 models and
  found that consonance depends jointly on interference, harmonicity and
  familiarity, and Marjieh and others (2024) found that timbre can reshape
  which intervals listeners prefer.
- **Spacing** (`spacing`). The gaps in semitones between neighbouring notes.
- **Reading** (`reading`). The chord's name, when its pitch classes are a root
  plus one of the shapes in this table (root as 0): major `0 4 7`, `m`
  `0 3 7`, `dim` `0 3 6`, `aug` `0 4 8`, `sus4` `0 5 7`, `sus2` `0 2 7`, `5`
  `0 7`, `add9` `0 2 4 7`, `madd9` `0 2 3 7`, `7` `0 4 7 10`, `maj7`
  `0 4 7 11`, `m7` `0 3 7 10`, `mMaj7` `0 3 7 11`, `m7b5` `0 3 6 10`, `dim7`
  `0 3 6 9`, `6` `0 4 7 9`, `m6` `0 3 7 9`, `7sus4` `0 5 7 10`, `9`
  `0 2 4 7 10`, `maj9` `0 2 4 7 11`, `m9` `0 2 3 7 10`, `6/9` `0 2 4 7 9`,
  and the seventh and ninth chords with no fifth: `7(no5)` `0 4 10`,
  `maj7(no5)` `0 4 11`, `m7(no5)` `0 3 10`, `9(no5)` `0 2 4 10`, `maj9(no5)`
  `0 2 4 11`, `m9(no5)` `0 2 3 10`. When more than one root fits, the root is
  the bass track's note at that moment, else the chord's lowest note, else the
  first fit in a fixed order of the shapes, so a chord always reads the same
  way. A chord of two notes has a reading only as a
  fifth (`5`). Other sets have none, and the report says so.
- **Numeral** (`numeral`). Semitones from the key's tonic, always against the
  major scale: `I`, `bII`, `II`, `bIII`, `III`, `IV`, `#IV`, `V`, `bVI`, `VI`,
  `bVII`, `VII`, in lower case when the chord has a minor third and no major
  third. A numeral is a name, not a claim about function.
- **In key, outside, modes** (`in_key`, `outside`, `modes`). Whether every note
  is in the key; the pitch classes that are not; and, for a chord outside the
  key, the modes (major, minor, dorian, phrygian, lydian, mixolydian, locrian,
  harmonic and melodic minor) on the song's tonic that hold it. A chord in one
  of those modes is borrowed, not a mistake.

`harmony[]` says which chord sounds at each moment. A chord held on one track
sounds until that track's next chord or its span ends; where tracks hold
chords together, the sounding chord is the union of them. A new segment starts
when the union changes.

`key.reading` is the key heard in the notes. Each pitch class is weighted by
how long it sounds, and the 12 weights are correlated with the 24 major and
minor key profiles of Krumhansl and Kessler; the best match is the reading.
It is a fact only: a loop that avoids its tonic chord reads as the relative
key, and the report says `relative` when it does.

### Motion between chords

`progressions[]` has one entry for each distinct ordered pair of chord steps
that follow each other on a track: inside a pattern, round its loop, and from
one pattern to the next. The loop's last chord is paired with its first only
when the song plays the loop again.

<!-- theory-run: internal/styles/cards/styles/pop/starter.cicada | sections: progressions -->

```text
$ cicada theory starter.cicada
progressions
  chords/axis-chords  Am to F: written motion 25 semitones, least possible 1, 2 common tones, largest move 9, Tonnetz L, 2 times
  chords/axis-chords  F to C: written motion 15 semitones, least possible 3, 1 common tone, largest move 5, Tonnetz LR, planing, 2 times
  chords/axis-chords  C to G: written motion 21 semitones, least possible 3, 1 common tone, largest move 7, Tonnetz LR, planing, 2 times
  chords/axis-chords  G to Am: written motion 31 semitones, least possible 5, 0 common tones, largest move 11, Tonnetz RLR
```

- **Written motion** (`written_motion`). Each chord's pitches sorted low to
  high; the sum of how far each voice moves. For chords of different sizes,
  the least sum of a pairing in which every note has a partner and no two pairs
  cross.
- **Least possible motion** (`minimal_motion`). The least total number of
  semitones that carries the chord's pitch classes to the next chord's, one
  voice to one voice, each voice taking the shorter way round the circle of 12
  (Tymoczko 2006). For chords of different sizes, a note may have several
  partners; this is limited to chords of 6 notes or fewer.
- **Excess** (`excess`). Written motion minus least possible motion. It is the
  number to act on: how far the hands move beyond what the chords need.
  `cicada apply` with a `revoicechords` intent repairs it.
- **Common tones** (`common_tones`). The pitch classes both chords hold.
- **Largest move** (`largest_motion`). The longest single voice move in the
  written pairing.
- **Connected** (`connected`). The first chord still sounds when the second
  starts, or ended within one step of its pattern's grid before it.
- **Planing** (`planing`). Equal sizes, and every voice moves by one same
  nonzero amount. Planing is large by the measure above, and it is a normal
  device in house and neo-soul, so it is never reported as a fault.
- **Tonnetz** (`tonnetz`). For two major or minor triads, the shortest chain
  of three moves: `P` keeps the root and swaps major and minor, `L` moves a
  major triad on `r` to the minor triad on `r + 4` and a minor triad on `r` to
  the major triad on `r + 8`, and `R` takes a major triad on `r` to the minor
  triad on `r + 9` and a minor triad on `r` to the major triad on `r + 3`. The
  chain is a word such as `LR`. The measure is coarse: C major is 2 moves from
  F major and 3 from F minor, though F minor is nearer in semitones.
- **Voices** (`voices`). Filled only in the `voices` profile: what each voice
  does.

The pop starter's chords change every bar, in wide voicings. Am to F moves 25
semitones as written, where 1 is enough, and the planing step F to C moves
every voice by the same 5.

### Lines

`lines[]` has one entry for each pattern played on a line or bass track. A
line is the pattern's single-note steps in step order, round the loop: with
`n` notes there are `n` intervals, the last from the last note back to the
first. A chord step is not a line note and is left out, so the notes on each
side of it are neighbours. A rest does not split the line.

<!-- theory-run: internal/styles/cards/styles/pop/starter.cicada | sections: lines -->

```text
$ cicada theory starter.cicada
lines
  bass/axis-roots  16 notes: steps 6.2 %, repeats 75 %, leaps 18.7 %, largest leap 8, range 10 semitones (g1 to f2), median a1, the chord root on 100 % of 8 downbeats
  lead/topline     18 notes: steps 33.3 %, repeats 0 %, leaps 66.6 %, largest leap 7, range 14 semitones (a4 to b5), median e5, 5 leaps with no turn
```

- **Intervals** (`intervals`). The next pitch minus this one, in semitones,
  signed, each size with its count.
- **Steps, repeats, leaps** (`steps_permille`, `repeats_permille`,
  `leaps_permille`). A step is 1 or 2 semitones, a repeat is 0, and a leap is 3
  or more. Each share is `1000 * count / notes`, rounded down.
- **Largest leap, leaps** (`largest_leap`, `leaps`).
- **Leaps with no turn** (`leaps_without_turn`). A leap whose next interval has
  the same direction. A repeat or the opposite direction after a leap is a
  turn. This is a fact to look at, not a fault: von Hippel and Huron (2000)
  suggest that leaps are followed by turns because leaps tend to start at the
  edges of a melody's range, where the melody has little choice but to come
  back. The count does not ask whether a leap started at an edge.
- **Range and tessitura** (`lowest`, `highest`, `range`, `median`,
  `quartile_low`, `quartile_high`). The range is the highest pitch minus the
  lowest. The median is the lower median of the sorted pitches; the quartiles
  are the lower medians of the lower and upper halves (for an odd count the
  middle note is in neither half).
- **Root on the downbeat** (`root_on_downbeat_permille`, `downbeats`). Bass
  lines only. A downbeat is a bar start where the bass starts a note of this
  pattern and a chord sounds. The share is how many of those notes are the
  chord's root.

In the example, the pop starter's bass plays the root on 100 % of 8 downbeats,
and the lead leaps 66.6 % of the time with 5 leaps that do not turn.

### Doublings and register

`doublings[]` lists pairs of pitched tracks that sound the same pitch
(`ticks`), or the same pitch class in another octave (`octave_ticks`), for 4
beats or more in total. Overlapping notes of one track count once. A bass that
doubles the chord track an octave down is common and is not a fault; the fact
tells you the two parts share their notes. Each track's `lowest`, `median` and
`highest` pitch are in `tracks[]`.

<!-- theory-run: internal/styles/cards/styles/pop/starter.cicada | sections: doublings tracks -->

```text
$ cicada theory starter.cicada
doublings
  bass and chords: the same note in other octaves for 26.2 beats
tracks
  drums   drums   121 events
  bass    bass    32 events  g1 to f2, median a1
  chords  chords  8 events  a3 to d5, median f4
  lead    line    19 events  a4 to b5, median e5
```

Close intervals low in the register muddy a sound, because the ear's critical
band is wider, as an interval, at low pitch: about a fourth at 100 Hz and a
whole tone from 1 kHz up (the equivalent rectangular bandwidth of Glasberg and
Moore, 1990). Cicada's limits are a convention,
not a sourced number, since no published table with a stated origin was found.
The lowest MIDI note the lower of the two may be, by interval: minor second
52 (e3), major second 50 (d3), minor third 48 (c3), major third 46 (a#2),
fourth 46 (a#2), tritone 47 (b2), fifth 34 (a#1).

Two notes that start together, sound together for a beat or more, and lie
between a semitone and a fifth apart with the lower note under the limit for
that interval are the finding `voicing_low_close`.

## Why a note is there

Every note and every drum hit is given one reason, the first of a list that
holds. A note with no reason is the finding. The report counts the reasons in
`reasons`, and the text report prints a `reasons` line for each pattern.

### A pitched note

`A` and `B` are the single notes just before and after the note `X` on its
track, each when it is within one bar of `X`. A step is 1 or 2 semitones; a
skip is 3 or more. `K` is the key's notes for the bar. A note is chordal when
its pitch class is in the chord that sounds at its own start.

| # | Reason | The note qualifies when |
| --- | --- | --- |
| 1 | `chord` | it is a chord step |
| 2 | `pedal` | its pattern is declared `pedal`, or holds 2 or more notes that all share one pitch class |
| 3 | `ostinato` | its pattern is declared `ostinato` |
| 4 | `chord_tone` | its pitch class is in the sounding chord |
| 5 | `passing` | a chord sounds; `X` is in `K`; `A` and `B` are chordal; `A` to `X` is a step, and `X` to `B` is a step the same way |
| 6 | `neighbour` | the same, and `B` has `A`'s pitch |
| 7 | `anticipation` | a chord sounds; `X` is in `K`, on a weak position; and `B` has `X`'s pitch and is chordal, or `X` still sounds when the next chord starts and belongs to it |
| 8 | `chromatic_passing`, `chromatic_neighbour` | `X` is outside `K`; `A` and `B` are in `K` (and chordal when a chord sounds); the moves to and from `X` are each 1 semitone, the same way or back to `A` |
| 9 | `scale_tone` | no chord sounds, and `X` is in `K` |
| 10 | `suspension`, `appoggiatura`, `escape` | a chord sounds; `X` is in `K`; `B` is chordal. Suspension: on a strong position, `A` has `X`'s pitch and was chordal, and `X` falls by a step. Appoggiatura: on a strong position, `A` is absent or a skip away, and `X` moves by a step. Escape: on a weak position, `A` is chordal and a step away, and `X` leaves by a skip the other way |
| 11 | `free_scale_tone` | `loop` profile only; a chord sounds; `X` is in `K`; and the track is not the bass or the note is not on a strong position |
| 12 | `rootless_root` | a bass-role note; a chord sounds; `X` is in `K` and not in the chord; the chord holds at least two of `X`'s third (3 or 4 semitones above), fifth (7) and seventh (10 or 11) |
| 13 | `none` | nothing above |

The table follows the types of non-chord tone that harmony teaching names:
passing, neighbour, escape, appoggiatura, suspension and anticipation. Row 11
is the melody that ignores the chords, as in pentatonic melodies and verses;
the report counts such notes so you can see how much of a line leans on that
licence. Row 12 reads the bass as the root of a rootless voicing: the chord
instruments leave the root out and the bass plays it, so pads on `[Bb D F A]`
over a bass on G sound as Gm9. The reading is a convention. The harmony keeps
the chord the written chords state (`Bbmaj7`), and its `with_bass` field names
the chord formed with the bass (`Gm9`) when the chord table has a name with the
bass as root. The bass is the root when the chord holds at least two of its
third, its fifth and its seventh: Dm over a bass on G has the fifth (D) and the
seventh (F) of G, a G9 without its third. A bass on the fourth of the chord
with no second one of the three still gets `none`. In the `modal` profile
only rows 1, 2, 3, 8, 9 and 13 are tried, with the mode in place of `K` and no
chords.

The text report prints the count for each pattern under `reasons`. The pop
starter's lead mostly ignores its chords, and says so:

<!-- theory-run: internal/styles/cards/styles/pop/starter.cicada | sections: reasons -->

```text
$ cicada theory starter.cicada
reasons
  bass/axis-roots     16 chord tones
  chords/axis-chords  4 chords
  lead/topline        10 chord tones, 2 appoggiaturas, 7 free scale tones
```

### A drum hit

A reason belongs to one written hit (pattern, lane, step), and each time the
hit plays it carries that reason. The first that holds:

| # | Reason | The hit qualifies when |
| --- | --- | --- |
| 1 | `timeline` | the lane has a declared timeline and the hit is one of its strokes; or the lane is a named rhythm; or the pattern is declared `timeline` |
| 2 | `cell` | the lane is a pulse, a Euclidean rhythm or a card's row; or its row is a shorter figure that repeats at least twice; or the lane is free, a cell lies within reach, and the hit is in it. A pattern declared `ostinato` or `pedal` gives those names |
| 3 | `home` | the pattern is not the track's home pattern, and the same step of the home pattern's lane has a hit |
| 4 | `fill` | the pattern is declared `fill` or its name says fill; or it only plays the last bars of a scene; or it is not the home pattern and the hit is in the bar's last beat group |
| 5 | `ghost` | the velocity is 70 or less |
| 6 | `chance` | the hit is written with a chance under 100 %: the writer said it may not fire |
| 7 | `pickup` | a hit of reason 1 to 3 follows 1 or 2 steps later, round the loop |
| 8 | `none` | nothing above |
| | `free` | the lane is free and no cell lies within reach: a fact, not a finding |

A lane's cell is, in order: an exact named rhythm; the same necklace at another
rotation; a Euclidean rhythm; a shorter figure that repeats; and, for a free
row, the nearest of the pulses, Euclidean rotations and named rhythms. A cell
is within reach when twice the number of steps that differ is no more than the
number of hits.

<!-- theory-run: internal/styles/cards/styles/reggaeton/starter.cicada | sections: rhythm | match: reasons -->

```text
$ cicada theory starter.cicada
rhythm
  kit/dembow-roll       reasons: 4 timeline, 12 cell, 4 fill
```

## The finding codes

A finding names a code, a severity, the measure that says the note is out of
place, the limit and where the limit comes from, and a list of repairs. The
table is the output of `cicada theory --codes` (`--codes --json` has the same
rows with more words). "Off" means the profile does not make the finding; in
the `none` profile every code is off. Findings never change the exit status
unless you give `--fail-on`.

A basis is one of three words. **Sourced**: a published source gives the rule.
**Derived**: Cicada restates a published fact in its own terms. **Convention**:
Cicada's own choice, which you may overrule; the reading says so.

| Code | What it tests | loop | voices | modal | Threshold | Basis | Repairs |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `note_outside_key` | a note outside the key with reason `none` | warn | warn | off | none | convention: a note outside the key needs a reason | `setpitch` to the nearest pitch that has a reason, up to 2 |
| `note_outside_mode` | the same, against the mode | off | off | warn | none | convention: a note outside the mode needs a reason | as above |
| `nonchord_unresolved` | a note of the key, not a chord tone, with reason `none` | off | warn | off | none | derived: the six types of non-chord tone | as above |
| `bass_off_chord` | a bass note on a strong position with reason `none` | info | warn | off | strong position | convention: the bass takes the chord's root, third or fifth | as above |
| `clash_semitone` | a free scale tone held on a strong position, a semitone from a chord tone | info | info | off | held 1 tactus or more | derived: interval class 1 has the lowest weight in Huron (1994); the length is a convention | as above |
| `chord_outside_modes` | a chord with a note outside the key and outside every mode on the tonic | info | info | off | none | convention: a chord that belongs to no key or mode needs a stated reason | none |
| `voicing_low_close` | two notes close together and low | info | warn | info | held 1 tactus or more; the lower note under the limit for its interval | convention: arranging practice, no published origin found; the direction is derived from the critical band | `setchord` raising the upper note an octave, inside one chord; else none |
| `voicing_jump` | connected chords that move more than they need | off | off | off | excess at or above 12 semitones; connected; not planing | derived: Tymoczko (2006) for the measure; 12 is the last of the thresholds tried | `setchord`, `revoicechords` (kept for the measure; the code is not made) |
| `parallel_fifths` | two voices a fifth apart move alike | off | warn | off | none | sourced: Huron (2001) for the principle; the rule is textbook practice | none |
| `parallel_octaves` | two voices an octave or a unison apart move alike | off | warn | off | none | sourced: Huron (2001) for the principle; the rule is textbook practice | none |
| `voice_overlap` | a voice passes where its neighbour was | off | info | off | none | sourced: Huron (2001) for the principle; the rule is textbook practice | none |
| `spacing_wide` | upper voices more than an octave apart | off | info | off | 12 semitones | convention: textbook | none |
| `seventh_unresolved` | a chordal seventh that neither stays nor falls by a step | off | info | off | none | convention: textbook | none |
| `leading_tone_unresolved` | the leading tone of V does not rise to the tonic of I | off | info | off | none | convention: textbook | none |
| `timeline_broken` | a lane declared as a timeline differs from it | warn | warn | warn | none | sourced: the timeline's own row, which never varies | `togglestep` when 2 or fewer steps differ; `setrhythm` |
| `timeline_rotated` | a lane declared as a timeline has its necklace at another rotation | info | info | info | none | derived: necklace arithmetic | `varyrhythm` rotating the lane |
| `hit_outside_cell` | hits with reason `none` in one lane row | info | info | info | 2 hits | convention: a hit with no stated reason in a lane that has a cell | `setstep` rests, or `setrhythm` |

A repair is a list of edit intents, so `cicada apply` previews and writes it
like any other edit. A repair on a step that comes from a shared phrase carries
`"shared": "detach"`, which detaches that use of the phrase before the edit. The
`repairs` of a finding are checked before the report offers them: the repair
gives the note a reason, creates no new finding, and forms no close low
interval.

## Fix a finding

The small score above has one `warn`. `--fail-on warn` prints the report as
usual and exits 3 when a `warn` is there, so a script can stop on it.

<!-- agent-example: theory main.cicada --fail-on warn --json exit=3 -->

```json
{"schema": "cicada.theory.v1", "ok": true, "findings": [
  {"code": "note_outside_key", "severity": "warn",
   "where": {"track": "lead", "pattern": "tune", "step": 6, "bar": 1, "written": "4#", "note": "d#5", "occurrences": 4},
   "source": "convention",
   "repairs": [{"label": "move it to e5 (chord tone of Am, 1 semitone up)", "intents": [{"kind": "setpitch", "entity": "step:tune/6", "pitch": 76}]}]}]}
```

`--fix-plan` prints the first repair of every finding as an edit envelope, and
nothing else. Where two repairs would edit one entity, the later one is left
out. For `voicing_jump` a pattern gets one repair, the `revoicechords` one,
because two local revoicings of neighbouring chords undo each other.

<!-- agent-example: theory main.cicada --fix-plan -->

```json
{"version": 1, "revision": "a3298256ac64a8a3fcff6c1c0aabeac6bbae28006c97571b6a2bc35bc87ca18e",
 "intents": [{"kind": "setpitch", "entity": "step:tune/6", "pitch": 76}]}
```

Save the envelope as `edit.json`, preview it with `cicada apply`, then add
`--write`:

<!-- agent-example-file: edit.json -->

```json
{"version": 1, "request_id": "a3c5729005a1ad4c2a10d0780e29c56c",
 "revision": "a3298256ac64a8a3fcff6c1c0aabeac6bbae28006c97571b6a2bc35bc87ca18e",
 "source_revision": "f45ab9b0d4a5a96a1c5e96773bd1b6d501a4e030d43507210961228b9c0c8849",
 "generation": "0",
 "intents": [{"kind": "setpitch", "entity": "step:tune/6", "pitch": 76}]}
```

<!-- agent-example: apply main.cicada edit.json --write --json -->

```json
{"schema": "cicada.apply.v1", "ok": true, "outcome": "committed",
 "written": true, "generation_after": "1"}
```

The lead's `4#` is now `e5`, a chord tone of Am. Run the report again: no note
is without a reason, and `--fail-on warn` exits 0.

<!-- agent-example: theory main.cicada --fail-on warn --json -->

```json
{"schema": "cicada.theory.v1", "ok": true, "reasons": {"none": 0}, "findings": []}
```

A finding you keep is a choice. Say why it stays: a blue note, a chromatic
approach, a deliberate clash. The `info` findings are remarks to read, not
errors.

## Measured

Each finding code was counted against the repository's own scores: every
score under `examples/` and every style starter that compiles, read in the
`loop` profile. The rule is that a `warn` code may fire on at most 5 % of the
scores and an `info` code on at most 15 %. A code that fires more often than
that would flag ordinary writing, so it is not made as a finding. Starters hold to a stricter rule: none has
a `warn`.

<!-- theory-measured: 220 scores -->

| Code | Severity | Scores where it fires | Share | Threshold in force |
| --- | --- | --- | --- | --- |
| `note_outside_key` | warn | 5 | 2.2 % | none |
| `bass_off_chord` | info | 5 | 2.2 % | strong position |
| `clash_semitone` | info | 2 | 0.9 % | held 1 tactus or more |
| `chord_outside_modes` | info | 0 | 0.0 % | none |
| `voicing_low_close` | info | 6 | 2.7 % | held 1 tactus or more; the lower note under the limit for its interval |
| `timeline_broken` | warn | 0 | 0.0 % | none |
| `timeline_rotated` | info | 0 | 0.0 % | none |
| `hit_outside_cell` | info | 5 | 2.2 % | 2 hits |

`voicing_jump` is the one code that failed this test. It was tried at four
least excesses, 6, 8, 10 and 12 semitones, for connected chords that do not
plane. At each one it fired on more than 15 % of the scores, which is the limit
for a remark:

<!-- theory-jump-sweep -->

| Least excess that counts | Scores where it fires | Share |
| --- | --- | --- |
| 6 semitones | 43 | 19.5 % |
| 8 semitones | 43 | 19.5 % |
| 10 semitones | 41 | 18.6 % |
| 12 semitones | 34 | 15.4 % |

Because it never came under the limit, `voicing_jump` is not a finding. The
measure stays: `progressions[].excess` reports it for every pair of chords, and
the `revoicechords` edit still repairs a progression whose chords move more
than they need. Whether chord changes of that size are worth a remark is a
choice for the writer, and the report states the number instead.

## The named rhythms

`cicada theory --timelines` prints this table, and a timeline's `id` is what
`--timeline` takes. A source with a year is a published pattern. Rows marked
derived are built from a published pattern by a stated step, or from a
tutorial that describes the rhythm in words. `cicada gen rhythm --timeline <id>`
prints the row ready to paste into a pattern.

<!-- theory-timelines -->

| Id | Row | Name | Basis | Source | Euclidean |
| --- | --- | --- | --- | --- | --- |
| `agsag-samai` | `x.x.x.x.x` | Agsag-Samai | sourced | Toussaint 2005, Euclidean rhythms | E(5,9) |
| `aksak` | `x.x.x.x..` | Aksak | sourced | Toussaint 2005, Euclidean rhythms | E(4,9) |
| `asaadua` | `x.x.x.xx.xx.` | Asaadua | sourced | Toussaint 2003, ternary timelines, Figure 3 | not Euclidean, 1 from E(7,12) |
| `ashanti` | `x.xx.x.xx.x.` | Ashanti (Mpre) | sourced | Toussaint 2005, Euclidean rhythms | E(7,12) |
| `bemba` | `x.xx.x.x.xx.` | Bemba | sourced | Toussaint 2003, ternary timelines, Figure 3 | E(7,12) delayed 7 |
| `bembe` | `x.x.xx.x.x.x` | Bembe | sourced | Toussaint 2003, ternary timelines, Figure 3 | E(7,12) delayed 9 |
| `bembe-2` | `xx.x.xx.x.x.` | Bembe 2 | sourced | Toussaint 2005, Euclidean rhythms (given as intervals 1221222) | E(7,12) delayed 10 |
| `bendir` | `x.xxxxxx` | Bendir | sourced | Toussaint 2005, Euclidean rhythms | E(7,8) |
| `bossa-nova` | `x..x..x...x..x..` | Bossa nova | sourced | Toussaint 2005, Euclidean rhythms | E(5,16) delayed 10 |
| `cinquillo` | `x.xx.xx.` | Cinquillo | sourced | Toussaint 2005, Euclidean rhythms | E(5,8) |
| `cumbia` | `x.xx` | Cumbia | sourced | Toussaint 2005, Euclidean rhythms | E(3,4) |
| `dembow-snare` | `...x..x.` | Dembow snare | derived | Native Instruments blog, reggaeton tutorial: snares on the last sixteenth of beat 1 and the third of beat 2 | not Euclidean, 1 from E(2,8) |
| `gahu` | `x..x..x...x...x.` | Gahu | sourced | Toussaint 2002, clave rhythms, Figure 3 | not Euclidean, 1 from E(5,16) |
| `habanera` | `x..xx.x.` | Habanera | derived | Wikipedia, Tresillo (rhythm): the habanera is the tresillo with the main beats; step 4 is the second | not Euclidean, 1 from E(4,8) |
| `khafif-e-ramal` | `x.x..` | Khafif-e-ramal | sourced | Toussaint 2005, Euclidean rhythms | E(2,5) |
| `nawakhat` | `x.xx.xx` | Nawakhat | sourced | Toussaint 2005, Euclidean rhythms | E(5,7) |
| `ruchenitza` | `x.x.x..` | Ruchenitza | sourced | Toussaint 2005, Euclidean rhythms | E(3,7) |
| `rumba-clave-12` | `x.x..x.x.x..` | Rumba clave, 12 steps | sourced | Wikipedia, Clave (rhythm) | E(5,12) delayed 9 |
| `rumba-clave-2-3` | `..x.x...x..x...x` | Rumba clave, 2-3 | derived | rumba-clave-3-2 delayed by 8 steps (Toussaint 2002, clave rhythms) | not Euclidean, 1 from E(5,16) |
| `rumba-clave-3-2` | `x..x...x..x.x...` | Rumba clave, 3-2 | sourced | Toussaint 2002, clave rhythms, Figure 3 | not Euclidean, 1 from E(5,16) |
| `samba` | `x.x..x.x.x..x.x.` | Samba | sourced | Toussaint 2005, Euclidean rhythms | E(7,16) delayed 2 |
| `samba-bell` | `x.x.xx.x.x.x.xx.` | Samba bell | derived | Toussaint 2005, Euclidean rhythms: E(9,16) started on its fourth onset | E(9,16) delayed 11 |
| `samba-necklace` | `x..x.x.x..x.x.x.` | Samba necklace | sourced | Toussaint 2005, Euclidean rhythms | E(7,16) |
| `shiko` | `x...x.x...x.x...` | Shiko | sourced | Toussaint 2002, clave rhythms, Figure 3 | not Euclidean, 2 from E(5,16) |
| `soli` | `x.x.x.x.xx.x` | Soli | sourced | Toussaint 2003, ternary timelines, Figure 3 | not Euclidean, 1 from E(7,12) |
| `son-clave-12` | `x.x.x..x.x..` | Son clave, 12 steps | sourced | Wikipedia, Clave (rhythm) | E(5,12) delayed 4 |
| `son-clave-2-3` | `..x.x...x..x..x.` | Son clave, 2-3 | derived | son-clave-3-2 delayed by 8 steps (Toussaint 2005, Euclidean rhythms) | not Euclidean, 1 from E(5,16) |
| `son-clave-3-2` | `x..x..x...x.x...` | Son clave, 3-2 | sourced | Toussaint 2005, Euclidean rhythms | not Euclidean, 1 from E(5,16) |
| `sorsonet` | `xxx.x.x.x.x.` | Sorsonet | sourced | Toussaint 2003, ternary timelines, Figure 3 | not Euclidean, 2 from E(7,12) |
| `soukous` | `x..x..x...xx....` | Soukous | sourced | Toussaint 2002, clave rhythms, Figure 3 | not Euclidean, 2 from E(5,16) |
| `standard-16` | `x..x..xx..x.x..x` | Standard pattern, 16 steps | sourced | Wikipedia, Bell pattern | not Euclidean, 2 from E(7,16) |
| `tambu` | `x.x.x.xx.x.x` | Tambu | sourced | Toussaint 2003, ternary timelines, Figure 3 | E(7,12) delayed 4 |
| `tonada` | `x.xx.xx.x.x.` | Tonada | sourced | Toussaint 2003, ternary timelines, Figure 3 | not Euclidean, 1 from E(7,12) |
| `tresillo` | `x..x..x.` | Tresillo | sourced | Toussaint 2005, Euclidean rhythms | E(3,8) |
| `two-step-kick` | `x.........x.....` | Two-step kick | derived | Native Instruments blog, UK garage: kick on beat 1 and halfway through beat 3 | not Euclidean, 2 from E(2,16) |
| `venda` | `x..x.x..x.x.` | Venda | sourced | Toussaint 2005, Euclidean rhythms | E(5,12) |
| `yoruba` | `x.x.xx.x.xx.` | Yoruba | sourced | Toussaint 2003, ternary timelines, Figure 3 | E(7,12) delayed 2 |

<!-- gen-run: --timeline son-clave-3-2 --lane rs -->

```text
$ cicada gen rhythm --timeline son-clave-3-2 --lane rs
rs: x..x ..x. ..x. x...
```

## What is left out, and why

- **Golden-ratio form and Fibonacci placement.** The reading of Bartók's music
  by golden sections is rejected by other scholars, no written evidence says
  that Debussy sought such proportions, and no listening study we know of shows
  that listeners prefer a climax at 61.8 % of a piece. Cicada does not place
  or test notes by it.
- **432 Hz.** There is no scientific evidence that music tuned to 432 Hz has
  any benefit.
- **Consonance as simple ratios alone.** Timbre and familiarity change what
  sounds consonant (Harrison and Pearce 2020; Marjieh and others 2024). Cicada
  reports one index (`huron_milli`) as a fact and uses no ratio measure in a
  decision.
- **"A leap must be followed by a step back."** This is a side effect of range
  (von Hippel and Huron 2000). Cicada counts leaps with no turn as a fact and
  never as a fault in the default profile.
- **Common-practice rules as universal.** Parallel fifths, resolved sevenths
  and cadences belong to music whose goal is independent voices (Huron 2001).
  Current popular music is largely loop-based and modal. These rules are in the
  `voices` profile only.
- **Tonal pitch space.** Lerdahl's chord distance needs a region for every
  chord, and in a loop of Am, F, C and G the region is exactly what is in
  doubt, so the reading does not use it.
- **Roughness.** It needs the partials of a sound and real numbers, so it
  cannot be computed from a score in whole numbers.
