# Proving a score

`cicada prove` states ten guarantees about one score, checks each one over
every note and hit the song plays, and prints each guarantee with its counts
and its first failing notes. It exits 0 only when all ten hold.

A proof here means: each statement was checked for the notes and hits it could
judge in this exact score revision (a track passes a measured statement when
at least `--share` percent of the notes judged pass it, and the skipped notes
are counted and named), and the render is the same on every machine. It does
not mean a listener will like the song.

Use it after `cicada check` and `cicada theory`, and before you render.
Neither reads the sound, so a voice can sound another pitch than the one you
wrote and still pass both. The score under "A score that is not proved" below
does: `cicada check` accepts it, `cicada theory --fail-on info` exits 0 on it,
and `cicada audition` reports no masked track and a heard key that agrees. Only
`cicada prove` says what is wrong.

## Run it

```text
cicada prove <score.cicada> [--profile loop|voices|modal|none] [--style <id>]
             [--timeline <track>/<lane>=<timeline>] [--role <pattern>=<role>]
             [--scene-key <scene>=<root>-<scale>] [--bass <track>]
             [--unpitched <a,b>] [--unmeasured <a,b>] [--require-measured <a,b>] [--pitch-detail <track>] [--strict]
             [--cents <n>] [--fundamental-floor <dB>] [--partial-floor <dB>] [--share <percent>]
             [--partial-cents <n>] [--tail <ms>] [--kick-cents <n>]
             [--from <bar>] [--bars <n>] [--jobs auto|<n>] [--max-resident-pcm <size>] [--json]
```

The first two lines are the declarations of [`cicada theory`](theory.md), read
the same way. `--unpitched`, `--unmeasured` and `--strict` are explained below, and the seven
thresholds have [their own table](#the-thresholds). Without `--json` the
command prints one line for each guarantee and a verdict line. With `--json` it
prints one `cicada.prove.v1` document on standard output in every case,
including a usage error or a render that failed: such a document still carries
every standard key, with empty lists, the ten guarantees (each not proved
with nothing checked) and the thresholds in force
([`agents.md`](agents.md#prove---json) lists the fields).

| Exit status | Meaning |
| --- | --- |
| 0 | every guarantee holds |
| 1 | the score could not be read or has errors, or the render failed |
| 2 | usage error or an unknown name (`unknown_track`, `unknown_profile` and the other codes of `cicada theory`) |
| 3 | the score was read and at least one guarantee fails |

The render behind the measured guarantees takes 1 to 256 bars. A longer song
is proved in ranges: run the command with `--from 1 --bars 128`, then
`--from 129 --bars 128`, and so on. Each run reads and renders only its bars.

### A score that is proved

This melody uses the settings of the `glass-bell` preset of the `presets`
library, written out in the track so the page needs no library:

<!-- agent-example-file: glass_bell.cicada -->

```cicada
cicada 2
title "Glass bell melody"
tempo 100
key c major
seed 2026
track hook bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
pattern melody notes {
  gate = 80%
  c5 . e5 . g5 . e5 . d5 . f5 . a5 . f5 . e5 . g5 . c6 . g5 . d5 . . . c5 . . .
}
scene tune { hook = melody }
song { tune*2 }
```

<!-- agent-example: prove glass_bell.cicada -->

```text
proved      rhythm.explained          14 notes and hits
proved      rhythm.order              14 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                14 notes
proved      melody.reasons            14 notes
proved      harmony.rules             14 notes
proved      pitch.sounds_written      14 notes in 1 track
proved      pitch.loudest_is_written  14 notes in 1 track
proved      pitch.harmonic_partials   14 notes in 1 track
proved      pitch.kick_in_key         no kick drum hit to measure
proved: all 10 guarantees hold (glass_bell.cicada, revision b86d1880)
```

The six rhythm and melody lines count notes and hits from the score, with no
audio. The three pitch lines count the notes measured on the render: 14 notes
on 1 track, none skipped. The last line is the kick drum: this score has none.

### A score that is not proved

The same melody on the plain `bell_keys` voice. Only the title and the track's
settings differ.

<!-- agent-example-file: bell_keys.cicada -->

```cicada
cicada 2
title "Bell keys melody"
tempo 100
key c major
seed 2026
track hook bell_keys {
  level = -6dB
}
pattern melody notes {
  gate = 80%
  c5 . e5 . g5 . e5 . d5 . f5 . a5 . f5 . e5 . g5 . c6 . g5 . d5 . . . c5 . . .
}
scene tune { hook = melody }
song { tune*2 }
```

<!-- agent-example: prove bell_keys.cicada exit=3 -->

```text
proved      rhythm.explained          14 notes and hits
proved      rhythm.order              14 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                14 notes
proved      melody.reasons            14 notes
proved      harmony.rules             14 notes
proved      pitch.sounds_written      14 notes in 1 track
proved      pitch.loudest_is_written  5 notes in 1 track, 9 skipped (9 shared)
NOT PROVED  pitch.harmonic_partials   1 of 1 tracks fails: hook 14 of 14 notes
            hook, bar 1 beat 1, written C5: the loudest partial is B6 -9.0 cents (3.756 times the note), and it belongs to no harmonic series of a sounding or ringing note
            hook, bar 1 beat 1.5, written E5: the loudest partial is D6 -25.2 cents (1.756 times the note), and it belongs to no harmonic series of a sounding or ringing note
            hook, bar 1 beat 2, written G5: the loudest partial is F6 -25.2 cents (1.756 times the note), and it belongs to no harmonic series of a sounding or ringing note
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 1 of 10 guarantees fail (bell_keys.cicada, revision cca77de3)
```

`pitch.harmonic_partials` fails on 14 of 14 notes of the track `hook`. The first
witness names the note (bar 1, beat 1, written C5) and what the render holds
instead: its loudest partial is B6 at 3.756 times the written frequency, which is
no harmonic of C5, nor half of it. The written pitch is there
(`pitch.sounds_written` holds). `pitch.loudest_is_written` holds on the
5 notes it could judge; the other 9 of the 14 notes are shared (neither reading decides them
and they are not counted as passed; see "Shared notes" below). The `--json` document carries the
numbers behind the sentence:

<!-- agent-example: prove bell_keys.cicada --json exit=3 -->

```json
{"schema": "cicada.prove.v1", "ok": true, "proved": false,
 "thresholds": {"cents": 25, "fundamental_floor_db": -6, "partial_floor_db": -12, "share_percent": 95, "partial_cents": 35, "tail_ms": 1000, "min_cycles": 16, "solo_min_cycles": 8, "solo_stability_cents": 5, "period_min_cycles": 3, "period_min_harmonics": 2, "period_min_correlation": 0.995, "kick_cents": 35, "strict": false},
 "guarantees": [
  {"id": "rhythm.explained", "kind": "exact", "proved": true, "checked": 14, "failed": 0},
  {"id": "rhythm.order", "kind": "exact", "proved": true, "checked": 14, "failed": 0},
  {"id": "rhythm.reasons", "kind": "exact", "proved": true, "checked": 0, "failed": 0},
  {"id": "melody.key", "kind": "exact", "proved": true, "checked": 14, "failed": 0},
  {"id": "melody.reasons", "kind": "exact", "proved": true, "checked": 14, "failed": 0},
  {"id": "harmony.rules", "kind": "exact", "proved": true, "checked": 14, "failed": 0},
  {"id": "pitch.sounds_written", "kind": "measured", "proved": true, "checked": 14, "failed": 0},
  {"id": "pitch.loudest_is_written", "kind": "measured", "proved": true, "checked": 5, "failed": 0},
  {
   "id": "pitch.harmonic_partials",
   "kind": "measured",
   "proved": false,
   "checked": 14,
   "failed": 14,
   "tracks": [
    {
     "track": "hook",
     "measured": 14,
     "failed": 14,
     "share_percent": 0,
     "proved": false,
     "witnesses": [
      {
       "track": "hook",
       "bar": 1,
       "beat": 1,
       "note": "C5",
       "written_hz": 523.25,
       "offset_cents": 0,
       "written_vs_loudest_db": -12.6,
       "loudest": {
        "hz": 1965.33,
        "ratio": 3.756,
        "name": "B6",
        "cents": -9,
        "level_db": 0
       },
       "message": "hook, bar 1 beat 1, written C5: the loudest partial is B6 -9.0 cents (3.756 times the note), and it belongs to no harmonic series of a sounding or ringing note"
      }
     ],
     "explained_by_ringing": 0
    }
   ]
  },
  {"id": "pitch.kick_in_key", "kind": "measured", "proved": true, "checked": 0, "failed": 0}
 ],
 "voices": [{"track": "hook", "notes": 14, "cents_median": 0, "written_vs_loudest_db_median": -12.4, "loudest_ratio": 1.76}]}
```

`voices` summarises each measured track: the median offset of the written
pitch in cents, the median level of the written-pitch peak against the loudest
partial in dB, and the most common ratio of the loudest partial to the written
frequency (to 0.01). Here the median written pitch sits 12.4 dB under the loudest
partial, and the loudest partial is usually 1.76 times the written one. It is a
summary and no guarantee.

## The guarantees

Six guarantees are exact. They read the notes playback plays, with integer
arithmetic and no audio, from the same reading as `cicada theory`. Four are
measured on the deterministic render.

| Id | Statement | How it is checked |
| --- | --- | --- |
| `rhythm.explained` | Every note and hit is a written step of its pattern, or has a stated origin. | Every event is named by a written step, or carries an origin such as `generated by arp`. |
| `rhythm.order` | Swing, nudge and humanize never move a step past the midpoint to its neighbour. | For every note or hit that names a written step: twice the distance between its played tick and its written tick is at most the length of a step of its pattern (a move of exactly half a step keeps its order). An event that names no step, or whose pattern has no step length, is counted under `skipped`. |
| `rhythm.reasons` | Every drum hit has a stated reason, and no rhythm rule is broken. | No drum hit has the reason `none`, and no rhythm finding (`timeline_broken`, `timeline_rotated`) has a failing severity. |
| `melody.key` | Every written pitch belongs to the key in force, or to a chord the reading accepts. | No finding with the code `note_outside_key` or `note_outside_mode`, of any severity. |
| `melody.reasons` | Every pitched note has a stated reason. | No pitched note has the reason `none`. |
| `harmony.rules` | No harmony or voice-leading rule of the profile is broken. | No other pitch, chord or voice finding has a failing severity. |
| `pitch.sounds_written` | Every pitched note sounds its written pitch. | See below: a peak lies within `--cents` of the written frequency. |
| `pitch.loudest_is_written` | The loudest octave of the written note is the loudest partial of its own harmonic series, or within 6 dB of it. | See below: the loudest octave of the written note is within `--fundamental-floor` dB of the loudest partial of its own series; read strictly and leniently. |
| `pitch.harmonic_partials` | Every loud partial belongs to the harmonic series of a written note. | See below: every peak within `--partial-floor` dB of the loudest lies on the note's own series or is owned by a heard note; read strictly and leniently. |
| `pitch.kick_in_key` | Every kick drum settles on a note of the key. | See "The kick" below. |

A failing severity is `warn`, and with `--strict` also `info`. A finding of
severity `info` that does not fail is listed in the document under `noted`,
with its code and its count, so a reader sees what was left alone.

### Events the exact guarantees do not test

A guarantee counts the events it tests under `checked`. An event it does not
test is counted under `skipped`, with a reason in `skipped_by_reason`:

| Reason | Guarantee | The event is |
| --- | --- | --- |
| `no_written_step` | `rhythm.order` | a note or hit that no written step names (generated by an arp, a chord or a performance) |
| `step_length_unknown` | `rhythm.order` | a step of a pattern that has no step grid |
| `free_pattern` | `melody.key`, `melody.reasons`, `harmony.rules` | a note of a pattern declared `free` with `--role` |
| `fx_or_audio_track` | `melody.key`, `melody.reasons`, `harmony.rules` | a note of an audio track or of a track that is an effect |
| `unwritten_hit` | `rhythm.reasons` | a drum hit that no written step names |
| `skipped_lane` | `rhythm.reasons` | a written drum hit on a lane the reading did not judge |
| `not_read` | the three above | any other event the reading did not test |

### What `rhythm.reasons` can fail on

`cicada theory` gives every written drum hit a reason: it belongs to the
timeline, to a repeating cell, to a home pattern, to a fill, or it is a ghost
note, a chance hit, a pickup or a free hit. `rhythm.reasons` fails on a hit that
has the reason `none`, and on a rhythm finding of failing severity. A hit gets
`none` when its lane is nearly a repeating cell, the hit stands outside the
cell, and it is no pickup, fill or ghost note. This score has one such hit in
each bar, the cowbell on step 11:

<!-- agent-example-file: odd_hit.cicada -->

```cicada
cicada 2
title "A cowbell hit no rule explains"
tempo 100
key c major
seed 2026
track kit drums {}
pattern beat drums {
  bd: x... x... x... x...
  sd: ..x. ..x. ..x. ..x.
  cb: x..x.x...xx....x
}
scene a { kit = beat }
song { a*2 }
```

<!-- agent-example: prove odd_hit.cicada exit=3 -->

```text
proved      rhythm.explained          28 notes and hits
proved      rhythm.order              28 written steps
NOT PROVED  rhythm.reasons            2 of 28 drum hits fail
            kit, bar 1 beat 3.5, pattern beat step 11, cb: a hit with no stated reason
            kit, bar 2 beat 3.5, pattern beat step 11, cb: a hit with no stated reason
proved      melody.key                0 notes
proved      melody.reasons            0 notes
proved      harmony.rules             0 notes
proved      pitch.sounds_written      no pitched track to measure
proved      pitch.loudest_is_written  no pitched track to measure
proved      pitch.harmonic_partials   no pitched track to measure
proved      pitch.kick_in_key         8 kick hits in 1 track
not proved: 1 of 10 guarantees fail (odd_hit.cicada, revision c0b57bb6)
```

A hit that has a reason cannot fail it, and a lane with no rhythm at all (a
free lane of a few hits) gets the reason `free`. `rhythm.reasons` therefore
fails only on a lane that is almost regular. Each hit counts once: a hit of
reason `none` is one failure whether or not a `hit_outside_cell` finding names it,
with or without `--strict`.

### `--strict`

By default an `info` finding is noted and does not fail. This score holds a lead
note held a semitone above a chord tone, which `cicada theory` reports as the
`info` finding `clash_semitone`:

<!-- agent-example-file: clash.cicada -->

```cicada
cicada 2
title "Glass bell lead held a semitone above a chord tone"
tempo 100
key c major
seed 2026
track pad bell_keys {
  level = -8dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
track lead bell_keys {
  level = -8dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
pattern chords notes {
  gate = 90%
  [c4 e4 g4] - - - [c4 e4 g4] - - - [c4 e4 g4] - - - [c4 e4 g4] - - -
}
pattern tune notes {
  gate = 90%
  c5 - - - f5 - - - c5 - - - g5 - - -
}
scene verse { pad = chords lead = tune }
song { verse*2 }
```

<!-- agent-example: prove clash.cicada --json -->

```json
{"schema": "cicada.prove.v1", "ok": true, "proved": true,
 "noted": [{"code": "clash_semitone", "severity": "info", "count": 2}]}
```

With `--strict` the same finding fails `harmony.rules`:

<!-- agent-example: prove clash.cicada --strict exit=3 -->

```text
proved      rhythm.explained          16 notes and hits
proved      rhythm.order              16 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                16 notes
proved      melody.reasons            16 notes
NOT PROVED  harmony.rules             2 of 16 notes fail
            lead, bar 1: clash_semitone: lead/tune step 5 (f5, f5) in bar 1 is held 1 beats a semitone from e, a tone of C
proved      pitch.sounds_written      32 notes in 2 tracks
proved      pitch.loudest_is_written  32 notes in 2 tracks
proved      pitch.harmonic_partials   32 notes in 2 tracks
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 1 of 10 guarantees fail (clash.cicada, revision a72b05b3)
```

`rhythm.reasons`, `melody.key`, `melody.reasons` and `harmony.rules` read the
findings of `cicada theory`, so they follow its profile (`--profile`, default
`loop`). With `--profile none` no rule makes a finding, so `melody.key` and
`harmony.rules` hold because nothing was tested; the document says so under
`limits`.

## The measured guarantees

For each track whose voice is pitched, that is not heard only as a key for a
compressor, and that is neither named in `--unpitched` nor left out by its
voice (see below), the command looks at every note the renderer played on it. A
chord step counts as one note for each pitch. For each note:

1. **Window.** From 15 ms after the note starts to 5 ms before its gate ends,
   but no later than the longer of 400 ms and 15 ms plus 20 cycles of the
   written pitch after the note starts (a C1 gets up to 627 ms), and no less
   than 60 ms long. Ticks become samples through the song's tempo map.
   The standard window needs 16 cycles of the written pitch. For shorter
   measurements, Cicada counts cycles after trimming 15 ms from the start
   and 5 ms from the end and drops the 60 ms minimum. For an isolated note
   with at least 8 cycles left, it compares the full window with its first
   and last three quarters. The strongest peak must stay within 5 cents
   across all three. They must agree on whether the written pitch sounds.
   If only the loudness or harmonic check disagrees, Cicada skips that
   check alone. A stable detuned note can still fail.

   For a solo note with 3 to fewer than 8 cycles left, Cicada looks for a repeated waveform.
   It reads from 5 ms after the attack to 2 ms before note-off. It estimates
   the period from the strongest peak and needs two more peaks among
   harmonics 2 through 8, each within 10 cents and 24 dB of the expected
   frequency and strongest level, respectively. In both halves of the
   overlap, shifting by one period must give a normalized correlation
   of at least 0.995. Both estimates and the strongest peak must agree
   within 5 cents. The period and the spectrum must also agree on whether
   the pitch matches the score. Cicada applies the same pitch, level and
   partial limits to the original peaks.

   A chord of 2 to 8 notes with the same start and end needs at least
   8 trimmed cycles per note. The notes must be more than 150 cents apart
   and the peaks must be separable. Cicada leaves 2 ms inside each gate
   edge and compares the full spectrum with the first and last seven
   eighths. A direct peak must stay within 5 cents across the three views
   and give the same pitch verdict. A competing harmonic blocks the reading.
   If the stem stayed below the silence floor for the preceding 60 ms,
   earlier notes no longer compete. Slides and staggered notes are excluded
   from this check.
2. **Signal.** The track's own rendered signal, before the buses and the
   master, with its inserts: left plus right, halved. A sample that is not a
   number fails the render (exit 1, an error that names the track).
3. **Spectrum.** A Hann window over the note's window, zero-padded to the next
   power of two that is at least 8 times as long, and the magnitudes from
   25 Hz to 9 kHz.
4. **Peaks.** A peak is a local maximum of the magnitudes that is the largest
   within 2 divided by the window length (in Hz) on each side. That drops the
   ripple next to a strong peak. It does not drop the first side lobe of the
   Hann window, which lies about 2.5 divided by the window length away and 31 dB
   under its peak: only the bottom of `--partial-floor` (-30 dB) keeps that
   lobe out of the statements. A peak's frequency and level come from a parabola
   through the logarithms of the peak and its two neighbours. The loudest
   partial is the highest peak.
5. **Sounding, ringing and other notes.** The sounding notes are the notes of the same
   track whose gate meets the window; the note itself is always one of them,
   even when its gate is shorter than the 15 ms before the window. The ringing
   notes are the notes of the track that ended at or before the window opens and
   less than `--tail` milliseconds before it. A voice has a release, and a
   pad's lasts more than a second: a partial of a note that is dying away is
   explained by that note. Written frequencies are 440 Hz for A4 and equal
   temperament, the formula every voice of the engine uses (the acid voice also
   has `tune` and `fine` settings, which the written pitch does not include).
   The other notes of a note are the notes of the track other than itself (more
   than 1 cent away) that sound in its window or ended within the tail.
6. **Series.** A peak lies on the proper series of a note with written
   frequency `g` when it is within `--partial-cents` of `n` times `g` for a
   whole `n` from 1 to 16. It lies on the series of the note when it is on the
   proper series, or within `--partial-cents` of 0.5, 1.5 or 2.5 times `g`: the
   fundamental and the next two harmonics of a sub-oscillator one octave below.
   The half harmonics above 2.5 are not on the series: with them a third to two
   thirds of all frequencies above four times the note would count.
7. **Heard and owned.** Another note `Y` is heard in the window when a peak lies
   within `--cents` of `Y`'s own written frequency (not its octaves), is no more
   than 30 dB under the loudest peak, and is not on the proper series of the
   note being judged. `L` is the level of the loudest such peak. A note that
   cannot be heard explains nothing in the strict reading below. A peak is owned
   by a heard note when it lies on that note's series and is at most 6 dB over
   `L` (the size of `--fundamental-floor`).

Every number is rounded before it meets a threshold: cents and dB to 0.1,
ratios to 0.001. The verdict is taken on the number the document prints.

| Id | A note passes when |
| --- | --- |
| `pitch.sounds_written` | a peak lies within `--cents` of the written frequency times 2^k for some k from -1 to 2, and is no more than 30 dB under the loudest partial |
| `pitch.loudest_is_written` | strict reading: the loudest of the k = 0 peak and the peaks at the octaves (k = -1, 1, 2) that lie on the series of no other note is no more than `--fundamental-floor` dB under the loudest peak on the note's own series, whoever else could own that peak; no such peak means the strict reading fails |
| `pitch.harmonic_partials` | strict reading: every peak within `--partial-floor` dB of the loudest lies on the note's own series, or is owned by a heard note |

Each of the two statements about partials is read twice. The strict reading is
above. The lenient reading is the one a note would get if every other note
could explain what it likes: for `pitch.loudest_is_written` it compares the
loudest octave of the written note (k from -1 to 2) with the loudest peak on the
note's series that lies on the series of no other note, and passes when there is
none; for `pitch.harmonic_partials` every such peak must lie on the series of
the note or of any other note. A note passes a statement when the strict reading
passes. It fails when the lenient reading fails: the witness names the peak. In
between it is `shared`: its partials cannot be told apart from those of the
other notes. A shared note is skipped for that statement, counted under
`skipped_by_reason`, and not proved. `pitch.sounds_written` has no shared notes.

For simultaneous chords on the native `piano`, Cicada has one more way
to check a shared verdict. It models each key separately at the velocity
the renderer played, then fits a single positive gain to their sum.
In each half of the window the unexplained signal must be at least
30 dB below even the quietest key. A missing key, sustain or processing
that changes the waveform can prevent a match.

Cicada subtracts the other modeled keys from the recorded signal and
checks the remaining audio at the original thresholds. Each key needs
its own written peak. The loudest check uses that key's spectrum, and
the harmonic check needs every separated key to pass. This can resolve a
shared verdict. It never overrides a failure or supplies a missing pitch.
Use `--pitch-detail keys --json` to see `piano_residual_db` on those notes.

`pitch.loudest_is_written` compares a note with its own harmonics. In a chord
the loudest partial of the window can be another note of the chord, and in a slow
pad it can be the chord before; that says nothing about this note, so the strict
reading looks only at what no other note could own and the note is shared
when the doubt remains. A voice whose third harmonic is 13 dB over its
fundamental, and whose second and fourth harmonics are not within 6 dB of that
third, fails when a note plays alone; in a chord it is shared and not proved.
The statement is about the pitch class: harmonics 1, 2 and 4 and the octave
below are all the written pitch, so a voice with a weak fundamental passes when
an octave of it is loud and no other note has that octave on its series. Its
witnesses carry `own_loudest` (the partial the note is compared with) and
`written_vs_own_db` (the level of the loudest octave of the written note
against that partial: the number that was compared).

The plain `sync_lead` voice fails this guarantee:

<!-- agent-example-file: sync_lead.cicada -->

```cicada
cicada 2
title "Sync lead melody"
tempo 100
key c major
seed 2026
track hook sync_lead {
  level = -6dB
}
pattern melody notes {
  gate = 80%
  c4 . e4 . g4 . e4 . d4 . f4 . a4 . f4 . e4 . g4 . c5 . g4 . d4 . . . c4 . . .
}
scene tune { hook = melody }
song { tune*2 }
```

<!-- agent-example: prove sync_lead.cicada exit=3 -->

```text
proved      rhythm.explained          14 notes and hits
proved      rhythm.order              14 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                14 notes
proved      melody.reasons            14 notes
proved      harmony.rules             14 notes
proved      pitch.sounds_written      14 notes in 1 track
NOT PROVED  pitch.loudest_is_written  1 of 1 tracks fails: hook 10 of 10 notes, 4 skipped (4 shared)
            hook, bar 1 beat 1, written C4: the loudest partial of its own series is G5 +2.1 cents (3.000 times the note); the loudest octave of the written note is 6.6 dB under it (the limit is 6.0 dB)
            hook, bar 1 beat 1.5, written E4: the loudest partial of its own series is B5 +3.5 cents (3.003 times the note); the loudest octave of the written note is 7.3 dB under it (the limit is 6.0 dB)
            hook, bar 1 beat 2, written G4: the loudest partial of its own series is D6 +1.8 cents (3.000 times the note); the loudest octave of the written note is 7.3 dB under it (the limit is 6.0 dB)
proved      pitch.harmonic_partials   14 notes in 1 track
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 1 of 10 guarantees fail (sync_lead.cicada, revision 6635792a)
```

The first witness is the written C4: its loudest own partial is the G5, 3.000
times the note, which is the third harmonic (here G5, a fifth above C5, the
octave of the written C4). That partial is 6.6 dB over the loudest octave of the
written note, and the limit is 6.0 dB, so 10 of the 10 notes judged fail
and 4 more are shared.

For each track the document gives, under `pitch.harmonic_partials`,
`explained_by_ringing`: how many of its notes passed with at least one loud peak
that only a heard note that had ended owns. A reader sees how much of the pass
rests on the tail.

A track passes a guarantee when at least `--share` percent of its judged notes
pass it: `share_percent` is passes divided by passes plus fails, and shared
notes are in neither. A guarantee is proved when every measured track passes.
The counts (`measured`, `failed`, `skipped`, `shared`) and the share are given
for each guarantee and track separately, because a note can be shared for one
statement and judged for another. Each row also gives up to 8 witnesses: the
note's bar, beat, written name and frequency, the offset in cents, the level of
the written-pitch peak against the loudest partial, and the loudest partial
with its ratio, nearest note and cents.

### Shared notes and tracks that are not measured

A track is `not_measured` for a statement, with a null `share_percent` when it
has no judged note, in two cases: none of its notes could be judged for that
statement, or its judged notes are fewer than a quarter of its judged and
shared notes (the quarter rule: exactly one quarter is measured). The statement fails for it, with a witness that says how many notes were
skipped and why, and what to do, unless every skip is `silent` (a muted track
proves nothing and fails nothing). The quarter rule only turns a pass into
`not_measured`: a track that fails on judged notes is reported failing, with
witnesses, however many notes are shared. There are two ways out, and the first
is the better one: play one note of the track alone for at least 16 cycles of
its pitch (the witness includes 20 ms for the attack and release cuts
and a margin for sample rounding at the track's lowest note), so that the gate has a note to judge; or name the track in `--unmeasured`.
A track that is an effect goes in `--unpitched` instead.

### The release tail

A voice with a release of 1.4 s plays two chords with no note in common. The
first chord still rings under the second, and its partials explain the peaks
the second chord's window holds:

<!-- agent-example-file: release.cicada -->

```cicada
cicada 2
title "Two chords whose release overlaps the next"
tempo 100
key c major
seed 2026
track pad wavetable {
  table = basic
  detune = 0
  unison = 1
  release = 1400ms
  level = -9dB
  octave = 4
}
pattern chords notes {
  step = 1/2
  gate = 90%
  [c4 e4 g4] [d4 f4 a4] [c4 e4 g4] [d4 f4 a4]
}
scene a { pad = chords }
song { a*2 }
```

<!-- agent-example: prove release.cicada -->

```text
proved      rhythm.explained          4 notes and hits
proved      rhythm.order              4 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                4 notes
proved      melody.reasons            4 notes
proved      harmony.rules             4 notes
proved      pitch.sounds_written      12 notes in 1 track
proved      pitch.loudest_is_written  12 notes in 1 track
proved      pitch.harmonic_partials   12 notes in 1 track
proved      pitch.kick_in_key         no kick drum hit to measure
proved: all 10 guarantees hold (release.cicada, revision eb585f75)
```

With `--tail 0` no note rings after its gate, and the same peaks belong to no
note:

<!-- agent-example: prove release.cicada --tail 0 exit=3 -->

```text
proved      rhythm.explained          4 notes and hits
proved      rhythm.order              4 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                4 notes
proved      melody.reasons            4 notes
proved      harmony.rules             4 notes
proved      pitch.sounds_written      12 notes in 1 track
proved      pitch.loudest_is_written  12 notes in 1 track
NOT PROVED  pitch.harmonic_partials   1 of 1 tracks fails: pad 9 of 12 notes
            pad, bar 1 beat 3, written D4: a partial at C4 -0.1 cents (0.891 times the note) is 9.5 dB under the loudest and belongs to no harmonic series of a sounding or ringing note
            pad, bar 1 beat 3, written F4: a partial at C4 -0.1 cents (0.749 times the note) is 9.5 dB under the loudest and belongs to no harmonic series of a sounding or ringing note
            pad, bar 1 beat 3, written A4: a partial at C4 -0.1 cents (0.595 times the note) is 9.5 dB under the loudest and belongs to no harmonic series of a sounding or ringing note
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 1 of 10 guarantees fail (release.cicada, revision eb585f75)
```

With the default tail, 9 of the 12 notes have a peak that only a ringing note explains; the document counts them under `explained_by_ringing`. A delay insert on a track also puts earlier notes in the window.
An echo that arrives within the tail is explained; one that arrives later is
not, so raise `--tail` or put the echo on a send.

### The kick

A kick drum starts high and sweeps down. What a listener hears as its note is
where it settles, so `pitch.kick_in_key` reads the kick 120 ms to 280 ms after
the hit: the frequency of the loudest peak from 30 Hz to 120 Hz in that window.
It reads the two halves of the window as well (120 to 200 ms, and 200 to
280 ms). If their two frequencies differ by more than `--kick-cents`, the kick
has not settled: it is still moving in the window, and the hit is skipped as
`unsettled`. The hit passes when the equal-tempered note nearest to the
frequency is a note of the key in force at the hit (the key `melody.key` uses,
`--scene-key` included), and the offset from that note is at most
`--kick-cents`. A drum track passes at `--share` percent of its measured hits.
A drum track with kick hits and none measured fails as `not_measured`, with a
witness ("N unsettled: shorten the kick's sweep, or name the track in
--unmeasured"), unless it is in `--unmeasured`. A track named in `--unpitched`
is left out. A score with no kick has nothing to check and holds.

A kick hit is the hit of a drum track on the lane `cicada midi` writes as
General MIDI note 36. It is skipped when it is `crowded`: another kick of the
track starts within 300 ms after it, or a snare or tom of the track starts
between 100 ms and 280 ms after it. It is `silent` when the window's loudest
sample is under -80 dBFS or no peak stands from 30 Hz to 120 Hz, and
`unsettled` when the two halves of the window disagree. This kit sweeps for
60 ms before it settles, and the hits are `unsettled`:

<!-- agent-example-file: kick_sweep_60ms.cicada -->

```cicada
cicada 2
title "kick bd_sweep_time = 60ms"
tempo 100
key g minor
seed 2026
track kit drums {
  bd_tune = 49Hz
  bd_sweep_time = 60ms
}
pattern floor drums {
  bd: x... x... x... x...
}
scene groove { kit = floor }
song { groove*2 }
```

<!-- agent-example: prove kick_sweep_60ms.cicada exit=3 -->

```text
proved      rhythm.explained          8 notes and hits
proved      rhythm.order              8 written steps
proved      rhythm.reasons            8 drum hits
proved      melody.key                0 notes
proved      melody.reasons            0 notes
proved      harmony.rules             0 notes
proved      pitch.sounds_written      no pitched track to measure
proved      pitch.loudest_is_written  no pitched track to measure
proved      pitch.harmonic_partials   no pitched track to measure
NOT PROVED  pitch.kick_in_key         1 of 1 tracks fails: kit none measured, 8 skipped (8 unsettled)
            kit: none of its 8 kick hits could be measured (8 unsettled); shorten the kick's sweep, or name the track in --unmeasured
not proved: 1 of 10 guarantees fail (kick_sweep_60ms.cicada, revision d09b8ffd)
```

A kick that is still moving in the window has no one note to name, so the
guarantee does not say it is in key. Shorten the sweep (`bd_sweep_time`), or
name the drum track in `--unmeasured`.

This kit has its kick tuned to 49 Hz in G minor:

<!-- agent-example-file: kick_in_key.cicada -->

```cicada
cicada 2
title "A kick tuned to the tonic"
tempo 100
key g minor
seed 2026
track kit drums {
  bd_tune = 49Hz
}
pattern floor drums {
  bd: x... x... x... x...
}
scene groove { kit = floor }
song { groove*2 }
```

<!-- agent-example: prove kick_in_key.cicada -->

```text
proved      rhythm.explained          8 notes and hits
proved      rhythm.order              8 written steps
proved      rhythm.reasons            8 drum hits
proved      melody.key                0 notes
proved      melody.reasons            0 notes
proved      harmony.rules             0 notes
proved      pitch.sounds_written      no pitched track to measure
proved      pitch.loudest_is_written  no pitched track to measure
proved      pitch.harmonic_partials   no pitched track to measure
proved      pitch.kick_in_key         8 kick hits in 1 track
proved: all 10 guarantees hold (kick_in_key.cicada, revision 62e5851c)
```

The top-level `kicks` list gives, for each drum track with kick hits, the hits,
how many were measured, the median frequency, its note, its offset in cents and
its scale degree. This kick settles on G1 13.0 cents sharp, the first degree of G minor.
The same kit with the kick tuned to 46.25 Hz, which is F sharp and not a note
of G minor, fails:

<!-- agent-example-file: kick_off_key.cicada -->

```cicada
cicada 2
title "A kick tuned outside the key"
tempo 100
key g minor
seed 2026
track kit drums {
  bd_tune = 46.25Hz
}
pattern floor drums {
  bd: x... x... x... x...
}
scene groove { kit = floor }
song { groove*2 }
```

<!-- agent-example: prove kick_off_key.cicada exit=3 -->

```text
proved      rhythm.explained          8 notes and hits
proved      rhythm.order              8 written steps
proved      rhythm.reasons            8 drum hits
proved      melody.key                0 notes
proved      melody.reasons            0 notes
proved      harmony.rules             0 notes
proved      pitch.sounds_written      no pitched track to measure
proved      pitch.loudest_is_written  no pitched track to measure
proved      pitch.harmonic_partials   no pitched track to measure
NOT PROVED  pitch.kick_in_key         1 of 1 tracks fails: kit 8 of 8 kick hits
            kit, bar 1 beat 1: the kick settles at 46.6 Hz, F#1 +13.1 cents; F# is not a note of g minor
            kit, bar 1 beat 2: the kick settles at 46.6 Hz, F#1 +13.1 cents; F# is not a note of g minor
            kit, bar 1 beat 3: the kick settles at 46.6 Hz, F#1 +13.1 cents; F# is not a note of g minor
not proved: 1 of 10 guarantees fail (kick_off_key.cicada, revision 9237371b)
```

### The thresholds

| Flag | Default | Range | Unit |
| --- | --- | --- | --- |
| `--cents` | 25 | 1 to 100 | cents |
| `--fundamental-floor` | -6 | -40 to 0 | dB |
| `--partial-floor` | -12 | -30 to -3 | dB |
| `--share` | 95 | 50 to 100 | percent |
| `--partial-cents` | 35 | 10 to 100 | cents |
| `--tail` | 1000 | 0 to 10000 | milliseconds |
| `--kick-cents` | 35 | 5 to 50 | cents |

The JSON `thresholds` include `min_cycles` (16 for a standard window),
`solo_min_cycles` (8 for an isolated note) and `solo_stability_cents` (5).
The repetition check reports `period_min_cycles` (3), `period_min_harmonics`
(2 supporting harmonics) and `period_min_correlation` (0.995). These
settings are fixed. A track's `short_windows` counts measured notes below
16 cycles, including failures. Its `period_windows` counts the subset
verified by repetition. Zero counts are omitted.

### Inspect a single track

```sh
cicada prove examples/detail/side-street.cicada --unpitched shaker --require-measured bass --pitch-detail bass
```

This prints each note's bar, tick, written pitch and the results of the
three pitch checks. Side Street has 32 short bass notes. The overlapping
spectra cover 14, and waveform repetition with supporting harmonics covers
18. The shaker plays filtered noise, so the example excludes it from pitch
checks. The detail option leaves the score and the pass thresholds alone.

Add `--json` to read [the per-note fields](agents.md#prove---json) in
`pitch_detail.notes`. A skipped note carries a reason. For a measured
note, check all three verdicts because a strong fundamental can coexist
with a stray partial.

### Require complete measurement

Use `--require-measured bass,kit` when every bass note and kick hit in
the selected bars needs a verdict. Each named pitched track must have
measurements for all three pitch checks. A drum track needs a measurement
for each kick. A single skip on a required track fails that guarantee
(exit 3). The first gap appears in the witnesses with its bar, beat and
`skip_reason`. A track with no eligible events in the range cannot satisfy
the request. Leave required tracks out of `--unpitched` and `--unmeasured`.

`--share 100` requires every measured note to pass. If one note passes and
a second is too short to measure, the pass rate is still 100%. Add
`--require-measured bass` to catch the missing measurement too. Use both
options when you need every note measured and passing.

### What a skip is

A note or kick is skipped, not judged, when it cannot be judged fairly. Each
skip is counted under `skipped_by_reason` for the statement and for each
track that had skips. A note with no sound in its window on
a track that is not muted is not skipped: it fails `pitch.sounds_written` with the
witness "no sound in the note's window", and the other two statements do not
judge it.

| Reason | A note or hit is skipped when |
| --- | --- |
| `silent` | the window's loudest sample is under -80 dBFS (or no peak stands in the range read) on a track the score mutes (`mute = on`) |
| `past_end` | the window lies past the end of the render |
| `slide` | the note starts with a slide from the note before |
| `short` | fewer than 3 usable cycles, a short chord without separable stable peaks, or too few harmonics for a period check |
| `unstable` | the estimates differ by more than 5 cents, the waveform does not repeat reliably or the short checks disagree |
| `unresolved` | another sounding note lies within 150 cents of this one, and the window is shorter than 4 over the difference of their two frequencies in Hz, so the two peaks cannot be told apart |
| `shared` | for one statement only: the note's partials cannot be told apart from those of the other notes (see above) |
| `unsettled` | a kick hit whose two halves of the window differ by more than `--kick-cents` |
| `crowded` | a kick hit has another kick within 300 ms after it, or a snare or tom between 100 ms and 280 ms after it |

This score has a muted track, a track whose notes slide, and a track of
semitone pairs in windows of 60 ms:

<!-- agent-example-file: skips.cicada -->

```cicada
cicada 2
title "Glass bell notes that prove skips"
tempo 100
key c major
seed 2026
track slid bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
track close bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
track quiet bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
  mute = on
}
pattern glide notes {
  gate = 80%
  c5~ e5 . . g5 . . . c5 . . . . . . .
}
pattern cluster notes {
  gate = 50%
  [c4 c#4] . . . [d4 d#4] . . . [c4 c#4] . . . [d4 d#4] . . .
}
pattern hush notes {
  gate = 80%
  c5 . e5 . g5 . c6 . c5 . e5 . g5 . c6 .
}
scene tune { slid = glide close = cluster quiet = hush }
song { tune*2 }
```

<!-- agent-example: prove skips.cicada exit=3 -->

```text
proved      rhythm.explained          32 notes and hits
proved      rhythm.order              32 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                32 notes
proved      melody.reasons            32 notes
proved      harmony.rules             32 notes
NOT PROVED  pitch.sounds_written      1 of 3 tracks fails: close none measured, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
            close: none of its 16 notes could be measured (12 unresolved, 4 short); hold one note of this track for at least 16 cycles (82 ms at its lowest note), or name the track in --unmeasured (in --unpitched if it is an effect)
NOT PROVED  pitch.loudest_is_written  1 of 3 tracks fails: close none measured, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
            close: none of its 16 notes could be measured (12 unresolved, 4 short); hold one note of this track for at least 16 cycles (82 ms at its lowest note), or name the track in --unmeasured (in --unpitched if it is an effect)
NOT PROVED  pitch.harmonic_partials   1 of 3 tracks fails: close none measured, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
            close: none of its 16 notes could be measured (12 unresolved, 4 short); hold one note of this track for at least 16 cycles (82 ms at its lowest note), or name the track in --unmeasured (in --unpitched if it is an effect)
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 3 of 10 guarantees fail (skips.cicada, revision b27563e3)
```

Six notes are measured and 34 are skipped. The same counts print for each
pitch guarantee, because the reasons here (`slide`, `short`, `silent`) skip a note for
all three. The track
`close` has no measured note, so the three guarantees fail for it; the muted
track `quiet` does not fail, because every one of its notes is silent. The
composer who accepts `close` as it is says so, with `--unmeasured`:

<!-- agent-example: prove skips.cicada --unmeasured close -->

```text
proved      rhythm.explained          32 notes and hits
proved      rhythm.order              32 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                32 notes
proved      melody.reasons            32 notes
proved      harmony.rules             32 notes
proved      pitch.sounds_written      6 notes in 3 tracks, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
proved      pitch.loudest_is_written  6 notes in 3 tracks, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
proved      pitch.harmonic_partials   6 notes in 3 tracks, 34 skipped (12 unresolved, 16 silent, 2 slide, 4 short)
proved      pitch.kick_in_key         no kick drum hit to measure
proved: all 10 guarantees hold (skips.cicada, revision b27563e3)
```

`--unmeasured <a,b>` names tracks that have notes or kick hits the gate cannot
judge. A named track keeps `state` `not_measured` and a null `share_percent`,
is listed under `declared.unmeasured`, and does not fail the statements for
which it is `not_measured`: no others. The flag cannot hide a failing track.
Naming a track that is measured for all three note guarantees is a usage error
(exit 2, code `measured_track`, with the count of its measured notes). On a
drum track the flag is accepted only when the track has kick hits and none was
measured, and it then waives `pitch.kick_in_key`; with a measured kick hit it is
refused with `measured_track`. A track with no pitched note and no kick hit is
refused with `nothing_to_measure`. An unknown name is `unknown_track`, as for
`--unpitched`. The starter song that `cicada new` writes holds its last bass
note for two steps for this reason: its other bass notes are sixteenth notes of
125 ms, which hold about 11 cycles of the lowest bass note.

## Effects are not notes

A riser, an impact or a sub-drop plays a note to start an effect and is not
meant to sound that pitch. The binary knows these voices and leaves their tracks
out without `--unpitched`:

- the voices of `std/transitions` that are effects (`riser`, `downlifter`,
  `impact`, `sub-drop`); `swell` sounds its pitch and is measured;
- the modeled percussion that has no pitch to name: `model_conga`,
  `model_shaker`, `model_wood`, `model_zinc`, `model_felt` and `model_marble`.

The pitched models (`model_steelpan`, `model_marimba`, `model_vibraphone`) and
every other voice are measured. The document lists each track left out this way
under `unpitched_by_voice`, with its voice, and `declared.unpitched` keeps what
the flag named. This melody has a shaker played from a note pattern, and no
`--unpitched`:

<!-- agent-example-file: shaker.cicada -->

```cicada
cicada 2
title "A glass bell with a shaker"
tempo 100
key c major
seed 2026
track hook bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
track shake model_shaker {
  level = -12dB
}
pattern melody notes {
  gate = 80%
  c5 . e5 . g5 . e5 . d5 . f5 . a5 . f5 . e5 . g5 . c6 . g5 . d5 . . . c5 . . .
}
pattern shake-loop notes {
  step = 1/8
  gate = 30%
  c4 c4 c4 c4 c4 c4 c4 c4
}
scene tune { hook = melody shake = shake-loop }
song { tune*2 }
```

<!-- agent-example: prove shaker.cicada --json -->

```json
{"schema": "cicada.prove.v1", "ok": true, "proved": true,
 "declared": {"unpitched": []},
 "unpitched_by_voice": [{"track": "shake", "voice": "model_shaker"}]}
```

A track whose voice the binary does not list, such as an instrument the score
defines itself, is measured, and fails when it does not sound its notes. Name
it in `--unpitched` and the measured guarantees skip it; the document lists it
under `declared.unpitched`. An unknown name is refused with the code
`unknown_track` and the tracks the score has, as `cicada audition --tracks`
does.

<!-- agent-example-file: riser.cicada -->

```cicada
cicada 2
title "Glass bell with a riser"
tempo 100
key c major
seed 2026
instrument riser {
  octave = 4
  param length = 2s
  voice mono {
    let rise = adsr(gate, length, 10ms, 1, 80ms)
    let air = lowpass(noise(), 250Hz * exp2(rise * 5.5))
    let tone = saw(pitch * exp2(rise)) * 0.25
    out = highpass(air + tone, 200Hz) * (rise * rise) * velocity * 0.75
  }
}
track hook bell_keys {
  level = -6dB
  op2_ratio = 2
  op3_pan = 0
  op4_ratio = 4
  op5_ratio = 3
  op5_output = 0
}
track lift riser {
  level = -12dB
  length = 4s
}
pattern melody notes {
  gate = 80%
  c5 . e5 . g5 . e5 . d5 . f5 . a5 . f5 . e5 . g5 . c6 . g5 . d5 . . . c5 . . .
}
pattern rise notes {
  c4 - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - -
}
scene tune { hook = melody lift = rise }
song { tune*2 }
```

<!-- agent-example: prove riser.cicada exit=3 -->

```text
proved      rhythm.explained          15 notes and hits
proved      rhythm.order              15 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                15 notes
proved      melody.reasons            15 notes
proved      harmony.rules             15 notes
proved      pitch.sounds_written      15 notes in 2 tracks
proved      pitch.loudest_is_written  15 notes in 2 tracks
NOT PROVED  pitch.harmonic_partials   1 of 2 tracks fails: lift 1 of 1 notes
            lift, bar 1 beat 1, written C4: the loudest partial is Eb4 +48.5 cents (1.223 times the note), and it belongs to no harmonic series of a sounding or ringing note
proved      pitch.kick_in_key         no kick drum hit to measure
not proved: 1 of 10 guarantees fail (riser.cicada, revision c0fcb4d8)
```

<!-- agent-example: prove riser.cicada --unpitched lift -->

```text
proved      rhythm.explained          15 notes and hits
proved      rhythm.order              15 written steps
proved      rhythm.reasons            0 drum hits
proved      melody.key                15 notes
proved      melody.reasons            15 notes
proved      harmony.rules             15 notes
proved      pitch.sounds_written      14 notes in 1 track
proved      pitch.loudest_is_written  14 notes in 1 track
proved      pitch.harmonic_partials   14 notes in 1 track
proved      pitch.kick_in_key         no kick drum hit to measure
proved: all 10 guarantees hold (riser.cicada, revision c0fcb4d8)
```

## What it does not check

- It does not measure the pitch of clips, or of drums other than the kick, or of a track named in --unpitched or left out by its voice (unpitched_by_voice); sample instruments are measured.
- A measured guarantee is taken on each track alone, before the buses and the master.
- Two notes closer than 150 cents in a short window are skipped, not judged.
- A note that ended within the tail explains a partial only when its own pitch is heard in the window (a peak within --cents of it, at most 30 dB under the loudest) and the partial is at most 6 dB over that peak.
- An echo that arrives later than the tail is not explained; raise --tail or put the echo on a send.
- A detuned copy closer to a note than 2 divided by the window length (5 Hz at 400 ms) merges with it; a copy 40 cents off is seen from about G3 (215 Hz) up and missed below.
- A note that dies away in the first tens of milliseconds (a 20 ms click) can fail although it is in tune; name its track in --unpitched.
- The render is the same on every machine; the measurement is floating-point analysis and its verdicts are taken on rounded numbers, so it is not pinned bit for bit across architectures.
- In a chord, or behind ringing notes, a note whose partials cannot be told apart from those of the other notes is skipped as shared and not proved; a track with fewer than a quarter of its judged and shared notes judged is not measured for that statement.
- A note doubled at the octave above another is shown present by a peak that the lower note also has.
- It proves the statements above for this revision of the score; it does not prove that a listener will like it.

These sentences are also in the `limits` list of every document.

## Where the numbers come from

Every command block on this page runs against the binary in
`make test-agent-surface`, and its output must match what the page shows. The
scores on this page are the files of `cmd/cicada/testdata/prove/`, and
`go test ./cmd/cicada -run TestProveManual` checks that they are, that the
table of thresholds is the command's, and that the numbers written in the text
are the ones the command prints for them.
