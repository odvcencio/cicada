# Composing a complete song

A useful song example needs a musical idea, contrast, a return, and an ending.
Build those from a few reusable parts before adding more instruments. The
[demo songs](../../examples/songs/README.md) provide three different starting
points, including full render commands and focused editing exercises.

## Give each track a job

Start with rhythm, a low part, harmony, and a recognizable lead. They do not all
need to play at once. A sparse opening makes the later entrance of the groove
audible without changing the master volume.

[Neon Causeway](../../examples/songs/neon-causeway.cicada) uses an acid bass,
drum kit, and PM bell. [Lanterns After Rain](../../examples/songs/lanterns-after-rain.cicada)
adds extended keyboard chords. [Tidal Glass](../../examples/songs/tidal-glass.cicada)
uses two copies of one pluck instrument at different levels and pan positions.

Use the existing sound controls first. When you need an authored instrument,
scale its output to leave room for the other tracks and chords. Increasing a
voice count changes capacity; it is not a substitute for balancing the mix.

## Match pattern length to the musical phrase

The default cell is a sixteenth note. In 4/4, sixteen cells fill one bar.
`step = 1/8` makes eight cells one bar; `step = 1/4` makes four. Eighth-note
triplets, `step = 1/8t`, use twelve cells per bar. Patterns have at most 64
expanded cells, so a quarter-note grid can hold sixteen bars.

Different track grids can coexist. Lanterns has a two-bar drum groove and
four-bar chord, bass, and melody patterns. Its section lengths are multiples
of four bars, keeping their phrase boundaries together.

For chords, use a polyphonic graph instrument or a supported keyboard voice,
and declare the pattern as `notes`. Brackets on an acid pattern subdivide a
cell into a tuplet instead. This complete example plays a four-bar phrase:

```cicada
cicada 2
tempo 104
key d minor
track keys tine_ep { voices = 4 level = -6dB }
pattern harmony notes {
  step = 1/4
  gate = 85%
  [d3 f3 a3 e4] - - .
  [g3 bb3 d4 f4] - - .
  [bb3 d4 f4 a4] - - .
  [a2 c#3 e3 g3] - - .
  velocity: 84 . . . 88 . . . 82 . . . 96 . . .
}
scene main { keys = harmony }
song { main*4 }
```

Letter pitches make the chord voicing explicit. Scale degrees are convenient
for phrases that should retune with the score's key. The A7 above deliberately
uses C# as a leading note back to D; changing `key` does not retune that letter
pitch. A velocity-row dot holds its preceding value, and the row must begin
with a number. A tie holds the current chord's pitches together.

## Choose scenes or named placements

Use `song` when the form is a sequence of repeatable scenes. Start from an
opening, verse, fuller section, breakdown, return, and closing. Inspect the
arrangement's bar ranges in Studio's **Session** panel.

A scene binding selects a pattern. An omitted binding or `keep` carries the
previous selection; `off` releases it. Scene settings also carry forward.
When a scene should work as a standalone live launch, explicitly assign or
silence its tracks rather than depending on what happened before it.

Scene patterns follow the shared transport phase. A section entrance halfway
through a four-bar phrase need not restart that phrase. Align section lengths
with phrase lengths when you want their beginnings together. A scene that
binds a pattern at a step inside one of its held notes, such as a tie, does
not start that note: the track is silent until the pattern's next note, and
`cicada check` warns with `CICADA-SCENE-ENTRY`, naming the pattern, the bar
and the step. To start a pattern from its first step at a section, place it
with `arrange` (next paragraph); scenes have no restart option.

Use edition-2 `arrange` when individual parts need their own starts and lengths.
Named placements restart a pattern at their own origin, and markers label the
form. Tidal Glass places its answering voice one beat after a section begins.
The placement's exclusive end is the first position outside its region.
Patterns on one track must not overlap; use another track for a simultaneous
voice. Choose one arrangement authority per score: `song` or `arrange`.
See [named placements](../spec/arrangement.md) for exact timing rules.

In Studio, select a placement in **Session** to edit its track, content,
start, or length. Drag blocks to move them and their right edges to resize;
use the time fields for an exact beat or triplet duration. Copy, add, remove,
and marker controls share the same revision checks and Undo as score edits.

Use **Loop section** to hear the transition and groove while arranging. Open
a placement and choose **Audition solo** to check its phrase, or **Audition in
song** to hear how it fits with overlapping parts. **Loop solo** and **Loop in
song** repeat the same range while you work. Moves, trims, and Undo follow at
the next bar or loop restart. **Loop an exact range** is useful for a pickup
or short transition. **Play full song** returns to the complete arrangement.
See [Session listening](studio.md#transport-and-session) for the controls.

## Develop the sound over time

Change one dimension at a time: note density, register, harmony, drum detail,
or filter brightness. Repeat a hook often enough to recognize it, then change
its answer or accompaniment. A breakdown can remove the rhythmic anchor while
keeping the hook, making its return sound larger.

Scene parameter settings make discrete changes with the engine's smoothing.
For a planned song sweep, use an `automate` lane. Positions are one-based
`@bar.beat.sixteenth`, with beats and sixteenths each from 1 to 4. The shape on
a point describes the segment arriving at that point:

```cicada
cicada 2
fx warm drive { tone = 2kHz }
track bass fm_bass { insert = warm }
pattern line { 1 . 1 5 }
scene main { bass = line }
automate warm.tone {
  @1.1.1 2kHz
  @5.1.1 8kHz smooth
}
song { main*4 }
```

Before its first point a lane contributes no value. Afterward it overrides
scene settings on that path and holds its last value. Frequency and time
parameters interpolate in logarithmic control space; this sweep's halfway
target is 4 kHz. `cicada explain score.cicada warm.tone @3` shows the
automation contribution and final target, alongside any scene setting.
The target is a prepared control value; smoothing can make the instantaneous
audio parameter lag it. Continuous lanes currently use `song` time.

A send lane takes the unit of its points, and every point of one lane uses the
same one. Written in dB, from `-60dB` to `0dB`, it ramps linearly in dB, as a
`level` lane does: a fade from `-60dB` to `0dB` passes `-30dB` halfway. Write
`off` for silence; a segment that starts or ends at `off` ramps linearly in
gain, since silence has no level in dB. Written as linear gains from 0 to 1, a
lane ramps linearly in gain, as it always has. A lane that mixes dB and linear
points is refused with `CICADA-UNIT`, naming both points. The path may name
the send by the return's effect, as the track block does: with
`fx hall reverb {}` and `send hall = -12dB`, `bass.send.hall` and
`bass.send.reverb` are the same control. The built-in paths `send.delay` and
`send.reverb` always address the delay and first reverb returns.

```cicada
cicada 2
fx hall reverb { decay = 4s }
track bass fm_bass { send hall = -24dB }
pattern line { 1 . 1 5 }
scene main { bass = line }
automate bass.send.hall {
  @1.1.1 -24dB
  @3.1.1 0dB smooth
  @5.1.1 off
}
song { main*4 }
```

### Live insert controls

A setting of an effect inserted on a track or on a group bus is live by the
effect's name:
`glue.threshold`, `sweep.frequency`. A scene setting, an `automate` lane, a
`live` macro and a Studio fader move it while the song plays. Each effect
needs one name of its own, so two EQs on a track are `fx tone eq` and
`fx sweep eq`, and each is addressed by its own name. The effect sits on
exactly one track or exactly one group bus, and nowhere else.

| Kind | Live settings |
| --- | --- |
| `eq` | `frequency`, `q`, `gain` of band 1 |
| `drive` | `gain`, `tone`, `mix` |
| `comp` | `threshold`, `ratio`, `attack`, `release`, `makeup`, `mix` |
| `ampcab` | `drive`, `tone`, `output` |
| `chorus` | `rate`, `depth`, `spread`, `mix` |
| `delay` | `feedback`, `mix`, `damp`, `width` |
| `reverb` | `mix`, `decay`, `damp`, `size`, `predelay`, `highpass` |

Each takes the unit and range its `fx` setting takes. A lane moves a setting
from the value the `fx` block writes. `cicada params` lists them under the
effect kind, and `cicada explain <path>` on a track or an effect shows the
spelling.

```cicada
cicada 2
tempo 120
fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }
fx glue comp { threshold = -20dB ratio = 3 makeup = auto }
fx sweep eq { type = lowpass frequency = 18kHz q = 0.7 }
track pad poly_keys { octave = 3 insert = tone -> glue -> sweep }
pattern held { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene build { pad = held }
scene drop { pad = held glue.threshold = -30dB }
automate sweep.frequency {
  @1.1.1 400Hz
  @5.1.1 18kHz smooth
}
song { build*4 drop*2 }
```

The runnable version, with a bass under the pad, is
[`examples/fx/insert-lanes.cicada`](../../examples/fx/insert-lanes.cicada).

How a setting moves: each stage uses the glide it already has. A compressor,
a drive and a delay or reverb setting glide over about 5 ms, a chorus over
10 ms and an amp over 20 ms. A track EQ has no glide: it changes its filter at
once and keeps the filter's state, so write `smooth` between lane points for a
sweep. Writing the compressor's `makeup` live turns automatic makeup off for
that control, so a Studio fader on `makeup` is refused while the score says
`makeup = auto`: write `makeup = <dB>` to ride it live.

What puts a setting back: the song start puts every written setting back,
automatic makeup included. A loop puts back what an `automate` lane moves. A
scene setting holds, as every scene setting does, until another scene sets it
or the song starts again, so a setting in the chorus is still in force in the
next pass's verse. A preview that ends puts the written value back.

Where it does not reach:

- A setting outside the table is refused, with the reason and the live ones
  named: `sweep.type cannot change while the score plays: ...; the live eq
  settings are frequency, q and gain of band 1`. The refused settings of the
  live kinds are the EQ's `type`, `channel` and bands 2 to 4 (and a dynamic
  or mid/side EQ), the drive's `shape`, the compressor's `knee`, `detect`,
  `sidechain` and key filters, the amp's `cabinet` and `bypass`, the chorus's `voices`, the delay's
  `time`, `pingpong` and `highpass`, and the reverb's studio settings (`mode`, `early`, `diffusion`, `mod`, `bass_decay`, `width` and `shimmer`).
- The kinds `deesser`, `transient`, `width`, `multiband`, `phaser`, `gate`,
  `bitcrush`, `convolution`, `tape` and `clipper` have no live setting: their processors have no
  setter, and a gate's lookahead or a convolution's partition changes the
  track's latency. A refusal says which.
- An effect inserted on two tracks is refused, naming the tracks. Declare one
  effect for each track. For an EQ, a drive, a compressor, an amp or a chorus
  the track's own name also works while the track has one effect of that kind:
  `chords.comp_threshold`, `chords.eq_frequency`, `chords.amp_drive`,
  `chords.chorus_rate`, and `chords.drive_gain` when the track has more than
  one insert. It is the same control as the effect-name spelling. The
  compressor's `mix` has no track spelling: it is always a slot.
- A modulator route reaches only the one EQ, drive or chorus of a track
  (`bass.eq_frequency`, `bass.drive_gain`, `bass.chorus_mix`). A route to any
  other insert setting is refused, and the sentence depends on the setting:
  a setting that has an older by-kind row says, for `glue.threshold`,
  `comp_threshold is not a row the engine routes yet; routes reach track
  level, pan, sends and the acid voice` (for `cab.drive` it names
  `amp_drive`); any other live insert setting, such as a second EQ's
  `sweep.frequency`, `glue.mix`, or the `mix` of an inserted delay or reverb,
  says `a route cannot move sweep.frequency yet; lanes, scene settings and
  macros can`; and the settings of a delay or reverb that is a send return say
  that it is a legacy setting whose every change rebuilds the effect.
- The master's effects have no live controls: a lane, a scene setting or a
  macro on one is refused with `effect lim is inserted on the master, whose
  effects have no live controls; to move it while the song plays, put the
  effect on a group bus that carries the mix (the manual's "Move an effect
  over the whole mix")`, and `cicada check --profile browser` says `the browser
  profile has no live master effects` instead, because the browser refuses a
  group bus too. The next section shows the way out.
- Native playback and render only, with one exception: a track's one amp and
  one chorus take lanes in the browser as before. For every other live insert
  setting the browser profile refuses a lane, a scene setting or a macro,
  `cicada check --profile browser` names it, and the browser build never
  receives the control. A score with a group bus is refused by that profile
  for the bus itself.

### Move an effect over the whole mix

Route every track through one group bus (`out = premaster` in each track) and
put the effect on that bus. Its settings are live by name, as a track's are, so
a lane on a high-pass moves the whole mix: the build of a drop thins the low
end of every track together.

```cicada
cicada 2
tempo 120
fx cut eq { type = highpass frequency = 30Hz q = 0.7 }
bus premaster { insert = cut }
track bass fm_bass { out = premaster }
track chords poly_keys { octave = 3 out = premaster }
pattern groove { 1 . . 1 . . 1 . 6, . . 6, . . 7, . }
pattern held { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene build { bass = groove chords = held }
automate cut.frequency {
  @1.1.1 30Hz
  @8.4.4 1.2kHz smooth
  @9.1.1 30Hz step
}
song { build*8 }
```

A group bus carries what plays through it, and only that. A track's send to a
delay or reverb return does not pass through the bus, and neither does a track
that plays into the sfx bus. In the example with a reverb return added
(`fx room reverb { decay = 2s mix = 1 }` and `send room = -6dB` on the bass),
the lane takes the energy under 100 Hz in bar 8 down by 50.2 dB on the bus
stem, 0.0 dB on the return stem and 42.0 dB on the master: the return is not
swept. To sweep a send too, send to an aux bus that plays into the same bus
(`bus aux { insert = room out = premaster }` and `send aux = -6dB`); the
master then falls 50.1 dB, as the bus does.

The runnable version, with drums, is
[`examples/fx/bus-sweep.cicada`](../../examples/fx/bus-sweep.cicada). A bus
has no older rows for its insert settings, so every live setting of an effect
on a bus is reached the one way, and the kinds, the settings and the refusals
are those of a track's table above. The compressor on a group bus takes the
native range (threshold down to -60 dB); only the music bus's compressor keeps
the narrower one. A preview of a bus setting in Studio names the effect it
moves and is retired when an edit moves or replaces that effect, as a track's
is. Only a group bus has these settings: the music bus's compressor keeps its
`comp.*` controls.

## Finish and export

Write an ending into the form: remove parts, hold a final harmony, or fade
supported track levels. To fade the whole song out, automate the master
level; the move has 5 ms of smoothing, so the fade has no steps:

```cicada
cicada 2
track bass fm_bass {}
pattern line { 1 . 1 5 }
scene main { bass = line }
master { level = 0dB }
automate master.level {
  @5.1.1 0dB
  @9.1.1 -60dB
}
song { main*8 }
```

An `automate master.level` lane needs a `master` block in the score. Playback
starts at the master block's level and moves to the lane's first value through
the 5 ms smoothing, so for a fade-in set the master block's level to the lane's
first value: write `master { level = -60dB }` with a lane from `-60dB` to
`0dB`.

The lane moves only the master level that the score writes. A loudness
target's export gain stays apart from it, so `--loudness` keeps both the fade
and the target. A fade to `-60dB` is 60 dB under the song, not silence;
bar by bar it falls through every level on the way. A score that moves the
master level plays and renders natively; the browser profile refuses it
(`cicada check --profile browser`). The music bus level stays at `-3dB`
or `off`. A track-level lane fades one track instead. Post-fader sends follow
those levels, while existing reverb and delay tails decay. Pre-fader sends
keep feeding an effect through a fader fade, which can be useful but
produces a different ending.

Check the score and formatting, then render the whole arrangement before
judging one isolated loop:

```sh
cicada check main.cicada
cicada fmt --check main.cicada
cicada render main.cicada -o song.wav --bits 24 --loudness -16
```

Leaving out `--bars` renders through the end. The default three-second tail
adds decay after the musical form. Loudness targeting adjusts delivery level;
it does not repair a crowded arrangement. Compare the intro, densest section,
transition into the breakdown, return, and final tail. Inspect stems when it
is unclear which track is masking another; see [Exporting](exporting.md).

Use Save As before personal experiments. Small edits such as changing the
answer, moving a placement, or changing one velocity row make clearer
comparisons than replacing the entire score at once.
