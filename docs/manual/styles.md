# Writing in a style

A style card is a page of facts about one kind of music: its tempo, feel,
drums, harmony and mix, each fact marked with where it came from. Each card also
carries a starter score and, for most styles, a mix target. This page shows how
to use them, then gives the seven rules behind the cards, each with its sources,
and an example that passes `cicada check`.

## The loop

1. Recall. `cicada styles --recall "dusty drums"` ranks the style and technique
   cards against your words. `cicada styles` lists them all.
2. Read the card. `cicada styles deep-house` prints every fact with its basis
   and its source.
3. Start from the starter. `cicada new demo --template deep-house` makes the
   project `demo` with the style's starter score in `main.cicada`. The
   starter imports no library and passes `cicada check`. If the card says
   `native_only`, the starter renders natively only: `new` says so on stderr
   and sets `native_only` in its JSON, and the browser profile refuses it.
4. Write. Change the starter into your song.
5. Audition against the style. `cicada audition demo/main.cicada --target
   deep-house` compares your mix with the target the card names. The report
   says which target and how well it fits the style:

   ```text
   target house (close fit for style deep-house)
   ```

   A `close` fit means the target stands for the style; a `loose` fit means it
   is the nearest of the 10 targets and the match is rough. A style without a
   target fails with `style_without_target` and lists the genre targets, which
   you can pass instead. A genre name such as `house` always means the genre
   target.
6. Read the advice. The `advice` list at the end of the report says which
   measures crossed a threshold, and for some of them names a technique card
   to read next ([Advice](audition.md#advice)).

`cicada new --list-templates` lists the 10 starters and, under `styles`, one
entry for every style. `--template` takes an exact starter id first, then an
exact style id, then a keyword such as `jungle`. A name that matches none fails
with `unknown_template` and names the closest style id when there is one.

A card can also carry a `theory` block: the profile its starter is written for
and the rows of the starter that the card states, such as `E(4,16)` for a kick or
`timeline:son-clave-3-2` for a clave. `cicada theory main.cicada --style
afrobeats` reads your score in the card's profile and declares the card's
timelines on the drum tracks that play those lanes, so a clave that no longer
matches the card is the finding `timeline_broken` instead of a row the reading
only describes. A test holds every starter to its card's rows. See [Reading a
score's notes](theory.md).

<!-- theory-run: internal/styles/cards/styles/afrobeats/starter.cicada --style afrobeats | sections: rhythm | match: son-clave -->

```text
$ cicada theory starter.cicada --style afrobeats
rhythm
  clave/son-clave   rs  x..x..x...x.x...                  son clave 3-2 [sourced: Toussaint 2005, Euclidean rhythms]; not Euclidean, 1 step from E(5,16); syncopation 4
```

## What the marks mean

Every fact on a card shows one of three marks.

| Mark | Meaning |
| --- | --- |
| `[sourced: <tag> <url>]` | A published source states it. The tag names the source and the URL is its page. |
| `[derived from: <tag> <url>]` | The card restates a sourced fact in Cicada's terms, or it was worked out from a sourced description (a drum grid, for example). |
| `[unsourced]` | No source was found: the author's background knowledge. Treat it as a starting guess. |

The rules below carry the same source tags as the cards. A tag such as `dCT11` or
`Richards17` names a paper; its URL is in the list at the end of the page.

## Seven rules

### 1. Write a loop, not a progression

A current song is a short chord loop, 2 to 4 chords over 1 to 4 bars, with no
required cadence. A corpus study of 99 Rolling Stone songs found that five
roots make up 87 % of all chords, that IV is more common than V before the
tonic. Its authors say one might conclude that rock "is not governed by rules
of 'progression' at all" (`dCT11`). A pop textbook teaches harmony as "stock progressions, or schemata"
in "cyclical patterns" (`OMT-harmony`). The corpus is rock from the 1950s to
the 1990s, not 2020s pop.

```cicada
cicada 2
title "Loop"
tempo 100
key c major
track chords poly_keys { octave = 3 }
pattern loop {
  step = 1/4
  [1 3 5] - - - | [5 7 2] - - - | [6 1 3] - - - | [4 6 1] - - -
}
scene main { chords = loop }
song { main*4 }
```

The loop is four bars, I, V, vi, IV, and the song repeats it. Nothing resolves.

### 2. Let the loop leave the key open

The four chords Am, F, C and G, in any rotation, are "tonally ambiguous": heard
as vi, IV, I, V in major or as i, VI, III, VII in minor, and the key "depends
primarily on the melodic content" (`Richards17`; `OMT-sscp` says the same).
Some songs weaken the tonic or never sound it (`Spicer17`), and loops of IV, V
and vi that never reach I appear in songs from 2015 to 2019 (`Duinker19`). So
writing `key a minor` over an Am, F, C, G loop is a choice of reading, not a
fact about the music. `cicada audition` expects this: when the heard key is the
relative major or minor of the written key it gives the `key_relative` advice,
which is information.

```cicada
cicada 2
title "Axis"
tempo 96
key a minor
track chords poly_keys { octave = 3 }
pattern axis {
  step = 1/4
  [1 3 5] - - - | [6 1 3] - - - | [3 5 7] - - - | [7 2 4] - - -
}
scene main { chords = axis }
song { main*4 }
```

In A minor the degrees `1 3 5`, `6 1 3`, `3 5 7` and `7 2 4` are Am, F, C and
G.

### 3. Use modes and borrowed chords

The textbook modal schemas are the Aeolian i, VI, III, VII, the lament i, VII,
VI, V, and the plagal chain I, VII, IV, I (`OMT-harmony`). The flat VII is the
fourth most common root in the rock corpus and is "quite rare in common-practice
music" (`dCT11`). "Get Lucky" is a Dorian loop, i7, III, v7, IV (`Spicer17`).
Write the mode in the `key` line.

```cicada
cicada 2
title "Dorian loop"
tempo 116
key a dorian
track chords poly_keys { octave = 3 }
pattern dorian-loop {
  step = 1/4
  [1 3 5 7] - - - | [3 5 7 2] - - - | [5 7 2 4] - - - | [4 6 1 3] - - -
}
scene main { chords = dorian-loop }
song { main*4 }
```

No source was found for the Phrygian or harmonic-minor colour of trap
and drill, and none for lists of neo-soul chord extensions (`unsourced`). The
cards mark those facts `[unsourced]`.

### 4. Let the melody ignore the chords

Rock melodies often hold notes that are not in the chord and do not resolve by
step, "usually in pentatonically based melodies, and in verses rather than
choruses" (`Temperley07`). A topline over an independent loop is normal, and
`Spicer17` extends this to a melody that ignores a whole loop. Do not judge a
melody by counting notes outside the chord.

```cicada
cicada 2
title "Topline"
tempo 100
key a minor
track chords poly_keys { octave = 3 }
track lead poly_keys { octave = 4 }
pattern loop {
  step = 1/4
  [1 3 5] - - - | [6 1 3] - - - | [3 5 7] - - - | [7 2 4] - - -
}
pattern topline {
  1 . . 3 . . 5 . 3 . . 1 . . . . | 5 . . 3 . . 1 . 3 . . 5 . . . .
}
scene main { chords = loop lead = topline }
song { main*4 }
```

The topline uses only the degrees `1 3 5`, a pentatonic subset of A minor. It
runs two bars and the loop four, so each pass of the topline meets different
chords.

### 5. Name the style with its rhythm

A rhythm cell names a style. These are the cells with a source:

| Cell | What the sources say | Source |
| --- | --- | --- |
| Tresillo, 3+3+2 | "The most fundamental duple-pulse rhythmic cell in Latin American music". | `W:Tresillo (rhythm)` |
| Dembow | "3+3+2 (tresillo) rhythm, complemented by a bass drum in 4/4". | `W:Reggaeton` |
| Half-time | The snare moves to beat 3. Trap is "around 70 (140) BPM". | `W:Half-time (music)`, `W:Trap music` |
| 2-step | "The removal of the second and fourth kick drum from each bar". | `W:UK garage`, `W:2-step garage` |

```cicada
cicada 2
title "Cells"
tempo 96
key a minor
track drums drums {}
pattern dembow drums {
  bd: X... X... X... X...
  sd: X... ..X. .... X...
}
pattern half-time drums {
  bd: X... .... .X.. ....
  sd: .... .... X... ....
  ch: x.x. x.x. x.x. x.x.
}
pattern two-step drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
  ch: xxxx xxxx xxxx xxxx
}
scene a { drums = dembow }
scene b { drums = half-time }
scene c { drums = two-step }
song { a*2 b*2 c*2 }
```

The `sd` lane of `dembow` is the tresillo, steps 1, 7 and 13 of 16.

**Swing.** Roger Linn defines swing as the delay of the second 16th note of
each 8th: 50 % is none, 66 % is a triplet, and 54 % "will loosen up the feel
without it sounding like swing" (`Linn`). At 90 BPM, 62 % feels looser than
66 %. J Dilla "disabled the quantize feature" and "juxtaposed straight and
swung styles" (`W:J Dilla`). Fixed swing ratios and deliberate, repeated
offsets have support; random timing offsets do not (`Linn` found them
unhelpful). So give a lane its own swing or a fixed nudge, not a random one.

```cicada
cicada 2
title "Swung"
tempo 90
key a dorian
track drums drums {}
pattern beat drums {
  swing = 57%
  swing_ch = 74%
  nudge_sd = 8ms
  bd: X... .... X.x. ....
  sd: .... X... .... X...
  ch: xxxx xxxx xxxx xxxx
}
scene main { drums = beat }
song { main*4 }
```

The hats swing at 74 % and the rest of the kit at 57 %; the snare lands 8 ms
late. Cicada's swing delays the odd steps of the pattern's grid.

### 6. Let texture carry the form

From 1991, timbre, texture and vocal delivery drive the form of a pop song more
than harmony; from 2010 the chorus can be the lowest-energy section, and a drop
can follow the chorus or replace it (`Nobile22`). Ableton's *Making Music*
teaches subtractive arrangement: fill the timeline, then remove parts
(`MM-sub`), and shape a dramatic arc whose climax is "a sudden increase in
textural density" (`MM-arc`). In Cicada, a scene is a texture: change which
tracks play, and the form changes.

```cicada
cicada 2
title "Texture"
tempo 124
key a minor
track drums drums {}
track bass fm_bass {}
track chords poly_keys { octave = 3 }
pattern beat drums {
  bd: X... X... X... X...
  cp: .... X... .... X...
}
pattern pulse { 1, . 1, . . 1, . . 1, . 1, . . 1, . . }
pattern pad {
  step = 1/4
  [1 3 5] - - - | [6 1 3] - - -
}
scene intro { chords = pad }
scene build { drums = beat chords = pad }
scene drop { drums = beat bass = pulse chords = pad }
scene breakdown { chords = pad }
song { intro*2 build*2 drop*4 breakdown*2 drop*4 }
```

The song adds one layer at a time, drops them all for the breakdown, and
brings them back.

### 7. Come in early

A study of 303 US top-10 singles from 1986 to 2015 measured title length,
tempo, the time before the voice enters, the time before the title is sung and
self-focus, and concluded that hits became more attention-grabbing (`Gauvin17`).
Only the paper's abstract was read, so the often-quoted intro lengths in
seconds are not verified. Start the first scene with the hook.

```cicada
cicada 2
title "Early hook"
tempo 120
key a minor
track drums drums {}
track lead poly_keys { octave = 4 }
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern hook { 1 . 3 . 5 . 3 . 1 . . . . . . . }
scene verse { drums = beat lead = hook }
song { verse*8 }
```

The first bar already plays the drums and the hook.

## Facts without a source

- The Phrygian or harmonic-minor colour of trap and drill, the usual list of
  neo-soul chord extensions, and the figures of the amapiano log drum.
- The claim that songs are shorter: the average chart length near 3 minutes in
  the 2020s has no fetched source.
- That a section changes "every 4 or 8 bars".

A card marks these `[unsourced]`. A drum grid worked out from a sourced
description is marked `[derived from: ...]`.

## Sources

| Tag | Page |
| --- | --- |
| `Temperley07` | http://davidtemperley.com/wp-content/uploads/2015/11/temperley-pm07.pdf |
| `dCT11` | http://rockcorpus.midside.com/2011_paper/declercq_temperley_2011.pdf |
| `Spicer17` | https://mtosmt.org/issues/mto.17.23.2/mto.17.23.2.spicer.html |
| `Richards17` | https://mtosmt.org/issues/mto.17.23.3/mto.17.23.3.richards.html |
| `Duinker19` | https://mtosmt.org/issues/mto.19.25.4/mto.19.25.4.duinker.html |
| `Nobile22` | https://mtosmt.org/issues/mto.22.28.3/mto.22.28.3.nobile.html |
| `OMT-harmony` | https://openmusictheory.github.io/popRockHarmony.html |
| `OMT-sscp` | https://openmusictheory.github.io/popRockHarmony-sscp.html |
| `Gauvin17` | Crossref record for DOI 10.1177/1029864917698010: https://api.crossref.org/works?query.bibliographic=Drawing+listener+attention+in+popular+music+Testing+five+musical+features+attention+economy&rows=2&select=title,author,abstract,DOI,issued,container-title |
| `Linn` | https://www.attackmagazine.com/features/interview/roger-linn-swing-groove-magic-mpc-timing/ |
| `MM-sub` | https://makingmusic.ableton.com/arranging-as-a-subtractive-process |
| `MM-arc` | https://makingmusic.ableton.com/dramatic-arc |
| `W:<Title>` | `https://en.wikipedia.org/wiki/` plus the title, spaces as underscores |

`cicada styles <id> --json` gives the same tags with their URLs for every fact
on a card.
