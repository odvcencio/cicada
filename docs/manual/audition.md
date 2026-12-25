# Audition: check what a score sounds like

`cicada audition` renders a score and tells you what came out, so you can check
the music without listening. A score can pass every loudness check and still
sound wrong: a part is too quiet to hear, the horns drone over the rhythm, or
the mix lands in a different key than you wrote. The audition report shows
those problems as numbers and pictures. It also shows what decides a mix: how
the loudness moves from section to section, where the band drops out, which
track owns each frequency band in each bar, and which hits set the peaks.

```sh
cicada audition song.cicada -o audition/
cicada audition song.cicada --from 9 --bars 8 --json
cicada audition song.cicada --tracks bass,kick,logdrum --json
```

| Flag | Meaning |
| --- | --- |
| `-o <dir>` | Write `spectrogram.png`, `chroma.png`, `rhythm.png` and `energy.png` to the directory, and pages of the spectrogram and chroma when the range is wider than `--image-width` ([Reading the images](#reading-the-images)). Without it, no images are written. |
| `--from <bar>` | One-based first bar (default 1). |
| `--bars <n>` | Bars to analyze; 0 means through the song end. |
| `--tracks <a,b,c>` | Analyze only these tracks and the mix, reading only their stems into memory. An unknown name fails with `unknown_track` and `valid_tracks`; an empty or repeated name with `usage`. See [Choosing tracks](#choosing-tracks). |
| `--peaks <n>` | How many true-peak moments of the mix to list, 0 to 100 (default 3; 0 lists none). |
| `--detail` | Add the per-bar and per-beat detail to the JSON ([JSON schema](#json-schema)). Without it the JSON keeps summaries, small enough for an agent to read whole. The text report always shows every table. |
| `--no-bands` | Skip band ownership, about an eighth of the audition's CPU time (see [Cost](audition-measures.md#cost)). The band fields are then absent. |
| `--image-width <px>` | Widest picture in pixels (default 1600; at least 200). 0 keeps one full-resolution strip of each picture, as before. |
| `--against <ref.wav>` | Compare the mix with a reference WAV file: loudness, loudness range, true peak, brightness, stereo width and the seven bands. Not with `--target`. |
| `--target <genre\|style>` | Compare the mix with a built-in genre target, or with the mix target of a style id from `cicada styles`, ([Mix targets](#mix-targets---target)). Not with `--against`. |
| `--json` | Print the report as JSON instead of text. |
| `--max-resident-pcm <size>` | Cap on the decoded audio of the score's sampler packs, such as `2GiB` (default 1 GiB). `CICADA_MAX_RESIDENT_PCM` sets it when the flag is omitted. A score over the cap is refused before any pack is read. |
| `--jobs auto\|<n>` | Render lanes for the stems render: tracks synthesized at once. Without it the render is serial; `auto` picks the smaller of 4 and half the CPUs. Every value gives the same stems and the same report; see [render lanes](../cli.md#render-lanes). |

The command renders the mix and the per-track stems in process with the same
engine as `cicada render` and `cicada stems`, with no tail. The same score and
options give the same report and the same image bytes. Levels and spectra
combine the left and right channels by power, so opposite-polarity stereo is
measured at its true level instead of cancelling. It needs no extra tools.
Rendering takes about as long as `cicada render`; the measures add a few
seconds for a whole song (see [Cost](audition-measures.md#cost)).

## Reading the text report

**Header.** Tempo, the key you wrote, the bar range, and one line per distinct
swing value listing the tracks that play it (`swing 56%: drums, bass`). `BPM` is the score tempo. When scenes set their own tempo, a `tempo changes` line lists each step (`bar 3: 180 BPM`). For a range that starts after a change, the first step is the tempo at the first analyzed bar. Without a step at the first bar, the score tempo applies there. Bars, chroma frames, sections and the images follow the same tempo map as the renderer, so a bar after a change is measured where it sounds.

**Heard key.** The key estimated from the pitched stems, by the
Krumhansl-Schmuckler method: their pitch-class energy is correlated with 24
major and minor key profiles. The top three are listed with their correlation
(1.0 is a perfect match). The pitched stems are the sum of every track that
plays notes (acid, keys, piano, guitar, instruments, samplers); drum tracks and
audio clips are left out, so drum noise cannot change the verdict. The line
`full mix key` gives the same estimate from the whole mix. When the two differ,
something unpitched is loud. Relative keys (A minor and E minor, C major and A
minor) score close, so read the top three, not only the first.

**Audibility.** Harmony can be right and still inaudible. The report measures
the energy of the pitched stems in the 125 Hz to 2 kHz band against the energy
of the whole mix in the same band, in dB (0 means the pitched parts are all of
the mix, -10 means a tenth of it). It is given for the whole range and for each
bar (`aud dB`). A bar is marked `MASKED` when this is below -15 dB, that is,
when the pitched parts hold under about 3% of the mix energy in the band. The
threshold is a judgment call: a part a few dB below it is quiet but usually
still audible. MASKED is separate from `DISAGREE`.

**Harmony per bar.** Each bar has two chord names:

- *written* is the chord that best matches the pitch classes of all pitched
  notes that start in that bar (drum and audio tracks are ignored). The notes
  are the ones the renderer plays, captured during the same render, so section
  chains, the phase of a pattern started by a scene change, arrangement
  placements, ties, chance and transposition are already applied. With one or
  two pitch classes the notes are listed, joined with `+`, because they do not
  decide a chord.
- *heard* is the chord that best matches the pitch-class energy of the summed
  pitched stems in that bar. The templates are major, minor, `7`, `m7` and
  `maj7`; a seventh must beat its triad by a small margin to win. Energy below
  125 Hz is ignored so bass fundamentals do not decide the chord, and only
  spectral peaks count so broadband noise adds little.

The `match` column is `agree` when the heard chord has the same root and the
same major or minor third as the written chord, or when its notes all appear in
the written set. It is `DISAGREE` otherwise, and `silent` when the pitched stems
make no sound in a bar that has written notes. `DISAGREE` means the notes
played differ from the notes written. `no-written-pitch` means no pitched note
starts in the bar. `agree MASKED` means the right notes play but cannot be
heard. This is a heuristic: dense or chromatic writing can disagree with a
correct render.

**Tracks.** One row per track, from the stems:

| Column | Meaning |
| --- | --- |
| `rms` | Level of the track's own stem in dBFS (RMS), before any group bus. |
| `vs top` | Energy of this track in the mix, in dB relative to the loudest track: each track's energy is scaled by the gain of the group buses on its `out` path first. |
| `share` | Share of the summed track energy, in percent. |
| `band dB` | Energy of the track in its own active mixing bands (every band holding at least 10% of the track's energy, or its single loudest band; `125 Hz` to `2 kHz` with `--no-bands`) relative to the whole mix in those bands, in dB, over the bars where the track sounds and scaled by the gain of its group buses. A track that sounds in no bar shows 0 and is not masked. Below -15 the track is masked. |
| `bright` | Spectral centroid in Hz: higher is brighter. |
| `attack` | Median time from the start of a note to its peak, in ms. |
| `decay20` | Median time for the level to fall 20 dB below its peak, in ms. Each note is measured only until the next detected attack on that track. A `>` means the median note did not fall 20 dB before the next attack (or 2 s), so the value is a lower bound: the note is sustained. |
| `on/bar` | Detected note starts per bar over the bars where the track plays or sounds. A bar counts when a note starts or is still held in it (a held note with no release lasts to the end of the range) or when the stem has sound in it (for a track that plays notes, sound in the first half second after a bar starts (with a declared meter, capped at half the bar) is treated as the release tail of the bar before and is ignored). A note ends when the renderer releases it: its own release, a scene that stops the track, the end of a placement, or, for a held pitched note, the next note on the track. A drum hit or a clip start has no length: it counts only the bar it starts in, and its tail counts only through the stem energy above. A note that starts mid-bar counts its first bar. |
| step | Rhythm profile (next paragraph), one cell per sixteenth note in the bar (16 in 4/4). The percentage is the swing of the track's pattern. |

A track whose stem is under -80 dBFS RMS is listed as `silent` with its level
and no other measure, for example `piano  -81.4  silent: under -80 dBFS RMS,
too quiet to measure`. Such a track still plays: raise its level or its
velocities to measure it. `silent: no signal above -120 dBFS` means the stem
holds no sound at all.

The **rhythm profile** shows where in the bar the track's attacks land. Each
cell is the mean onset strength at one sixteenth note in the bar, scaled so the
strongest is full height (`█`); `·` is none. Cells are grouped by the declared beat groups, or by beat when none are declared. For a
swung pattern the cell is read where the swing places that sixteenth, so a
shuffle shows its offbeat notes in the swung cells. Only bars where the track
plays a pattern count. A skank on the offbeats fills cells 3, 7, 11 and 15.

**Sections.** One row per song entry, or per marker in an arrangement: mix
loudness (RMS dBFS), brightness, note starts per bar over all tracks, and the
tracks in it. A section runs from its marker tick to the next marker tick, and
every measure uses exactly those ticks, so a marker inside a bar (for example
at beat 3) splits that bar between two sections. `bars` shows the bar that
holds the first tick through the bar that holds the last tick, so two sections
can share a bar number; the JSON `from_tick` and `to_tick` give the exact
boundaries (960 ticks per quarter note; `score.ticks_per_bar` gives the ticks per bar when a meter is declared, otherwise 3840). Note starts per bar is
the count divided by the section length in bars, fractional for a short
section. The range chosen with `--from` and `--bars` clips the first and last
section. A track is in a section when its stem sounds there or it played
notes there, so audio clips, samplers and sustained tails are listed.

**Energy, band owners, activity and peaks** follow; [Audition
measures](audition-measures.md) gives their methods and limits. *Energy*: the
mix's BS.1770-4 loudness over the range, per section, and per bar (the 3 s
window ending at the bar line). *Band owners*: per bar, in seven bands from
20 Hz to 20 kHz, the track with the largest share of the band's energy, its
share and the band's level (`kick 64* -38`; `*`: two tracks each over 25%).
*Activity*: where each track sounds (within 30 dB of its loudest bar), bars
that repeat the bar before or four before, and the mix's silences. *Peaks*:
the highest true peaks, each split into the signed parts of the track stems
and effect returns entering the master chain.

**Advice.** The last section of the text report lists what the measures say,
one line per finding (`warn low_end_not_mono: below 100 Hz ...`), or `advice:
none`. [Advice](#advice) lists every code.

## Reading the images

The images run left to right in time. A vertical line marks each bar; every
fourth bar (bars 4, 8, ...) is brighter.

- `spectrogram.png`: the mix, frequency from 20 Hz (bottom) to 20 kHz (top) on
  a log scale, color from dark (quiet) to yellow (loud) over a 70 dB range. The
  bar number is printed at the top of each bar line (where there is room) and
  the frequency at the left edge (30, 50, 100, 200, 500, 1k, 2k, 5k and 10k
  Hz). Kick drums show as bright low stripes, hats as noise at the top, held
  notes as horizontal lines. One column is 1,024 samples (21 ms at 48 kHz).
  Below about 100 Hz the rows fall between the FFT's 11.7 Hz bins and are
  interpolated, so the picture shows where low energy is but cannot tell 35 Hz
  from 45 Hz; the band table is the measurement.
- `chroma.png`: the pitched stems (not the full mix); the 12 pitch classes (C
  at the bottom, B at the top), three pixels per sixteenth note. A chord shows
  as the same few rows lit together. If your written notes are not lit, they
  are not audible.
- `rhythm.png`: one row per sounding track (in track order), one cell per
  sixteenth note in the bar (16 in 4/4),
  the same data as the step columns. It has no time axis, so the width cap
  does not apply.
- `energy.png`: the short-term loudness of the mix every 100 ms (white),
  drawn where each 3 s window ends; a white line and the bar number at each
  section start; each section's integrated loudness as an orange segment; grid
  lines every 6 LU, labelled in LUFS at the right edge.

No picture is wider than `--image-width` (1,600 pixels by default; an agent's
image input is scaled to about 1,568 pixels). When the range does not fit,
`spectrogram.png` and `chroma.png` show it averaged in time, and the range is
also cut into pages of 32, 16, 8, 4, 2 or 1 whole bars at full resolution,
named by their bars (`spectrogram-bars-001-008.png`). A short excerpt that
fits writes the three original pictures and `energy.png` without extra pages. The JSON `pictures` list names
every file with its bar range.

## Worked example

A ska score writes C, F, G, C over four bars. A guitar and an organ play the
chords on the offbeats, a bass plays the roots, and a kick plays four on the
floor. The report says:

```text
heard key (pitched stems): C major (0.88), G major (0.81), E minor (0.76)
full mix key: C major (0.80), F major (0.58), A minor (0.53)
audibility: pitched stems are -5.1 dB re the mix in 125 Hz-2 kHz (MASKED below -15 dB); 0 of 4 bars masked

   bar  written        heard    mix dB  aud dB  match
     1  C              C         -29.8    -5.1  agree
     2  F              F         -30.2    -5.1  agree
     3  G              G         -29.4    -5.1  agree
     4  C              C         -29.8    -5.1  agree

  track          rms  vs top  share  band dB  bright  attack  decay20  on/bar  step 1-16 (swing)
  guitar       -39.3    -6.4   9.1%      0.6    4362    19.2       63    4.00  ··█· ··█· ··▇· ··▆· (50%)
  piano        -37.1    -4.2  15.3%      3.0    3918    19.2       48    4.00  ··█· ··█· ··▇· ··▆· (50%)
  bass         -33.4    -0.5  35.5%     -3.3     137    18.4       75    3.75  ▅··· █··· ▇··· ▅··· (50%)
  kit          -32.9     0.0  40.1%     -3.1     904    17.5 >    483    4.00  ▅··· █··· █··· █··· (50%)
```

The key and chords agree with the score and nothing is masked. The guitar and
organ land on the offbeats (cells 3, 7, 11 and 15) and sit 4 to 6 dB under the
kit and bass, and the bass sits cleanly in its own low/bass register at -3.3 dB
against the mix.

The bundled `examples/first-acid.cicada` shows the other case. Its report reads
`heard key (pitched stems): E minor (0.75), A minor (0.69), ...` and
`full mix key: F# minor`, with every bar `agree`: the written harmony is
played. The drums hold 98% of the energy, the bass is 28 dB under them (`vs
top`) and 22 dB under the mix in the band, and the lead is 11 dB under, so the
whole pitched part reads -10 dB, quiet but above the -15 dB threshold. A bar
reads `agree MASKED` when the same notes play but sit under that threshold.

A part whose `decay20` reads `> 1355` next to a skank at 60 ms holds long notes
over the short ones, which sounds like a drone instead of a skank. In the skank
above, `decay20` is about 50 to 60 ms for the guitar and organ, and the kit's
`> 483` means its median sound is still sounding when the next one arrives.

## Where a track is measured: in the mix

The stems that audition reads are taken before the group buses. A group bus
(`bus name { ... }` with `out` pointing at it) can change a track's level
before the mix hears it, so `cicada audition` measures each track where it sits
in the mix and says so with `track_measures: "in_mix"`. A report without `track_measures` measured
each track on its own stem: `level_vs_loudest_db`, `energy_share_pct` and
`band_vs_mix_db` then ignored the buses, and `band_vs_mix_db` covered the
whole range.

1. For each group bus, audition computes its gain over the analyzed range: the
   energy of the bus's stem divided by the energy of the sample-wise sum of
   its inputs (the stems of the tracks whose `out` is that bus, the stems of
   buses whose `out` is that bus, and each post-fader send into it, which is
   the sender's stem times the send gain). A bus with no input energy has
   gain 1. A bus that receives a `pre` send has an input that no stem holds, so
   audition does not measure it: its gain is its written level and pan law,
   `(left^2 + right^2) / 2` of the bus's gains, and an insert or an automation
   on that bus is not counted.
2. A track's path gain is the product of the gains of the buses on its `out`
   path. `bus_gain_db` reports it (omitted when the track has no group bus).
   `rms_dbfs` stays the track's own level; `in_mix_rms_dbfs` is `rms_dbfs`
   plus `bus_gain_db`.
3. `level_vs_loudest_db`, `energy_share_pct`, `band_vs_mix_db`, `masked` and
   `masking_bands` use the in-mix energy: the track's energy and band power are
   scaled by the path gain first.
4. `band_vs_mix_db` sums the track and the mix only over the bars where the
   track sounds (exactly the bars of `sounding_spans`, the same test), so a part that plays four bars
   of twelve is not marked masked for the eight bars it rests. A track that
   sounds in no bar has `band_vs_mix_db` 0, `masked` false and no
   `masking_bands`. Within a bar the pooling is over the whole bar, so a
   part alone in part of a bar with a louder part elsewhere in that bar
   can read masked.

The bus gain is one number for the whole range. It follows level, mute and
averaged compression, not a gain that changes bar by bar. The aux path of a
track's own sends is not part of its in-mix level: only the group buses on its
`out` path count, and a send into one of them adds to that bus's input, not to
its gain. With `--tracks`, audition still reads every
track that feeds a bus to compute the bus gain. `bands_dbfs` and the other
detail fields stay the track's own stem, before the buses. A track on a muted group bus is at the -120 dB floor and has no masking verdict (`masked` false); when nothing else of it is heard, it is also a key only (see below). A bus that echoes notes played before the range (delay, tape, reverb) can have more energy than its inputs over a range that starts late; its gain is then too high.

## A key only: a track nobody hears

A track can sit in a score only to key a compressor on another track: it plays
into a group bus with `mute = on`, and the compressor's `sidechain` names it
(see [Mix chain](../audio/mix-chain.md#a-key-nobody-hears)). Such a track is
not in the mix, so `cicada audition` does not count it as part of the mix.

A track is a key only (`tracks[].key_only` is true) when every output path of
it ends at a muted bus. The paths are:

1. its `out`: `music` and `sfx` are heard; a group bus is heard when it is
   not muted and its own `out` is heard;
2. each `send` of the track to a group bus, with a level above zero: heard
   when that bus is heard;
3. each `send` of the track to a delay or reverb return, with a level above
   zero: always heard;
4. a group bus passes its signal on through its own `out` and its own sends,
   by the same three rules, and a muted bus passes nothing. `mute = on` cannot
   be lifted by a lane or a scene setting.
5. a send written at 0 (or not written), and a bus at `level = off`, count as
   heard only when something can move that level: an `automate` lane, a scene
   setting, a live macro mapping or a MIDI mapping, and for a send also a
   modulation route (a route to a bus level is refused). With none of these,
   such a send adds no heard path and such a bus is silent.

A track with one muted path and one heard path is not a key only. A track's own
`mute` is not read: it describes routing only.

For a key only, the report:

- sets `key_only` to true. The field is left out of the document when it is
  false, so the report of a score with no such track is the one earlier
  versions wrote, byte for byte (`silent` and `masked` are always written);
- gives it no `masked` verdict (`masked` is false), `energy_share_pct` 0, and
  `level_vs_loudest_db` and `band_vs_mix_db` of -120;
- leaves it out of the track shares, the band owners and collisions, the
  tracks listed as sounding in each bar and each section, the onsets per bar of
  a section, the parts of a peak, the pitched stems that give the heard key and
  chords, the rhythm picture, and the `repeat_long_run` advice;
- keeps the measures of the track's own stem: `rms_dbfs`, `centroid_hz`,
  `attack_ms`, `onsets`, `rhythm`, `sounding_spans`, the repeat counts and the
  detail fields. `silent` still says whether that stem has any signal.

The text report prints `key only` in the track's row in place of its share and
band columns.

The key is read after the track's own `mute` and `solo`, so a key only that is
muted, or whose own stem is silent, keys nothing. The report then shows both
`key_only` and `silent`, and the text row says "key only, and silent". Soloing
another track silences the key track in the same way.

## Choosing tracks

`--tracks bass,kick` renders the whole song (every track plays) but reads
only the named stems. The fields that describe tracks then cover only those
tracks: `tracks[]`, each section's `tracks`, the energy and band shares,
`level_vs_loudest_db`, the swing groups, the chords and keys, `audibility_db`,
`masked`, `masked_bars` and `match`. The mix
measures (`mix_rms_dbfs`, loudness, silences, peak levels)
are those of the whole mix; a peak's parts list the chosen tracks and the
returns, and `pre_master_rest_pct` holds the others. `selected_tracks` lists
the chosen tracks. `cicada stems --tracks` writes the chosen stems and
`master.wav`, each the same as in a full set.

## Advice

Audition reports numbers and leaves the reader to know which ones matter. The
`advice` array names the ones that cross a threshold. It is in every JSON
report (`[]` when there is nothing to say) and in a fixed order: the order of
the table below, then track name, then bar. A silent score has `advice: []`.
Advice never changes the exit code and never fails the command: a measure
that is missing, null, NaN or infinite is skipped.

Each entry has these fields. `measured`, `unit` and `threshold` are absent
when the advice is a category (`key_relative`, `key_different`); `where` and
`technique` are absent when empty.

| Field | Meaning |
| --- | --- |
| `code` | The stable name of the finding. |
| `severity` | `info` or `warn`. |
| `message` | One sentence for a person. |
| `measured`, `unit` | The value that crossed the threshold, and its unit. |
| `threshold` | `kind` is `max` (the measure should stay at or under `value`) or `min` (at or over it), and `value`. The advice fires when the measure is beyond the value, except `repeat_long_run`, which fires at `value` itself. |
| `where` | `track`, `bar` (one-based) and `section`, each present only when it applies. |
| `source` | How the threshold arose. `sourced`: the number is published by the source in `source_ref`. `derived`: Cicada read the number from published figures. `convention`: Cicada chose the number; `source_ref`, when present, names a page that describes the practice and does not give the number. |
| `source_ref`, `source_url` | The source tag and its page. A `convention` with no source has neither. |
| `technique` | The id of a `cicada styles` technique card that answers the advice. |

| Code | What it measures | Fires when | Severity | Threshold |
| --- | --- | --- | --- | --- |
| `true_peak_high` | `loudness.true_peak_dbtp` | above -1 dBTP; above -2 dBTP when `loudness.integrated_lufs` is above -14 | warn | sourced: Spotify's loudness page |
| `short_term_hot` | `loudness.max_short_term_lufs`; `where.bar` is the bar whose end line gives the highest `short_term_per_bar_lufs` | above -10 LUFS | info | sourced: Shepherd |
| `density_low_crest` | `loudness.crest_factor_db` | below 6 dB | warn | sourced: iZotope, mastering |
| `density_plr` | `loudness.plr_db` | below 8 dB | info | derived from iZotope's mastering trends |
| `range_flat` | `loudness.loudness_range_lu`; only for a window of at least 30 s that holds at least two sections | below 3 LU | warn | sourced: Sound on Sound (3 LU); the 30 s and two-section guards are Cicada conventions |
| `low_end_not_mono` | `stereo_mix.low_side_vs_mid_db` | above -20 dB | warn | convention; iZotope describes mid/side practice |
| `width_narrow` | `stereo_mix.side_vs_mid_lu` | below -11 LU | info | sourced: iZotope, mastering trends |
| `width_wide` | `stereo_mix.side_vs_mid_lu` | above -6 LU | info | sourced: iZotope, mastering trends |
| `mud_vs_target` | the `low_mid` band (160 to 400 Hz) `tilt_delta_db` in `reference.bands`, only with `--target` | above +3 dB | info | convention; iZotope describes mud |
| `repeat_long_run` | `tracks[].longest_same_run`, in bars; `where` is the track and the first bar of the run | 16 bars or more | info | convention |
| `energy_step_flat` | the `integrated_lufs` of the loudest section of at least 4 bars minus that of the nearest earlier section of at least 4 bars; needs two such sections and a loudest one that is not the first of them | below 2 LU | info | convention; Gauvin 2017 and Nobile 2022 describe the practice; the 4-bar minimum is a Cicada convention |
| `key_relative` | `key_reading.relation` is `relative` | always | info | sourced: Richards 2017 |
| `key_different` | `key_reading.agrees` is false: the relation is `different` and `key_reading.in_scale_share` is under 0.61; `measured` is the share outside the written key, in percent | above 50 % outside: `warn`; above 39 % up to 50 %: `info`, and the message says pitched percussion, risers and impacts can cause it | warn or info | convention |

Two conventions guard the advice that could mislead. `range_flat` needs a
window of at least 30 seconds and two sections, because a loudness range over a
few seconds, or over one section, says nothing. `energy_step_flat` looks at
sections of at least 4 bars only, because the integrated loudness of a one-bar
fill or a two-bar edit is not a meaningful figure: a short section is never named
the loudest, and the step is taken against the nearest earlier section of at
least 4 bars. `key_different` needs the
energy itself to lie outside the written key (see [Key
reading](audition-measures.md#key-reading)), and it warns only when over half of that energy lies outside (an `in_scale_share` under 0.50); from 0.50 up to 0.61 it is `info`: the key estimate ranks key
profiles, and a bass line of A, C, E and G can rank E minor first while every
note belongs to A minor.

A threshold marks where a mix is unusual for streaming and chart masters. It
is not a rule your score must meet: a quiet piece with a flat loudness range
is not wrong. Read the advice as a question to ask of the music. The engine
gives no advice on the limiter's gain reduction, the kick and bass
fundamentals, the tonal slope, headroom into non-linear effects or layer
timing, because it cannot measure them yet or no threshold has a source.
`mono_vs_stereo_db` stays a per-bar number with no advice.

```sh
cicada audition song.cicada --json
```

The first entry for `examples/first-acid.cicada`:

```json
{"code": "range_flat", "severity": "warn", "message": "loudness range is 0.4 LU; under 3 LU the sections do not differ in level", "measured": 0.4, "unit": "LU", "threshold": {"kind": "min", "value": 3}, "source": "sourced", "source_ref": "SOS-loud", "source_url": "https://www.soundonsound.com/techniques/end-loudness-war"}
```

## Mix targets (`--target`)

`--target <genre>` compares the whole mix with one of 10 built-in targets and
adds a `reference` object to the report (`path` reads `builtin:<genre>`) and a
`reference` section to the text report, with a few plain notes about the
largest differences. The names are `acoustic`, `ambient`, `house`, `jungle`,
`lofi`, `neosoul`, `synthpop`, `techno`, `trap` and `ukg`. A name is matched
without regard to case. An unknown name fails with `unknown_target` and the
valid names; `--against` and `--target` together fail as well.

`--target` also takes a style id from `cicada styles`, such as `deep-house`: the
style's card names its genre target, the report adds `target_style` (`style`,
`mix_target` and `fit`, `close` or `loose`) and the text report says
`target house (close fit for style deep-house)`. A style whose card has no mix
target fails with `style_without_target`. See [Writing in a style](styles.md).

The target holds one value for each of these, and the report gives the song's
value, the target's and the difference (`song` minus `reference`):

| Compared | Unit | How the song is measured |
| --- | --- | --- |
| `integrated_lufs` | LUFS | BS.1770-4 integrated loudness of the mix. |
| `loudness_range_lu` | LU | EBU R 128 loudness range; null under 3 s. |
| `true_peak_dbtp` | dBTP | True peak of the mix. |
| `centroid_hz` | Hz | Spectral centroid of the mix. |
| `stereo_correlation` | none | Correlation of the left and right channels. |
| `mono_vs_stereo_db` | dB | RMS of `(L+R)/2` against the stereo RMS. |
| `bands[]` | dB | The seven bands (`sub`, `low`, `bass`, `low_mid`, `mid`, `presence`, `air`): each band's level minus the mix's overall RMS, against the target's value. `tilt_delta_db` is the difference with the overall level removed, so it shows tonal balance and not loudness. |

| Target | Style it stands for | LUFS | LRA (LU) | True peak (dBTP) | Centroid (Hz) | Correlation | Mono vs stereo (dB) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `acoustic` | Acoustic, organic chill | -14.5 | 7.5 | -1.0 | 1150 | 0.62 | -0.9 |
| `ambient` | Ambient, atmospheric | -16.0 | 9.0 | -1.5 | 1250 | 0.40 | -1.6 |
| `house` | Classic, deep house | -9.5 | 4.5 | -1.0 | 1450 | 0.65 | -0.8 |
| `jungle` | Jungle, drum and bass | -8.5 | 4.0 | -1.0 | 1850 | 0.58 | -1.0 |
| `lofi` | Lo-fi beats, boom bap | -13.5 | 6.0 | -1.0 | 950 | 0.68 | -0.8 |
| `neosoul` | Neo-soul, R&B | -12.5 | 6.5 | -1.0 | 1050 | 0.60 | -1.0 |
| `synthpop` | Synthpop, dreamy electronic | -10.5 | 5.5 | -1.0 | 1500 | 0.54 | -1.1 |
| `techno` | Acid, warehouse techno | -9.0 | 4.0 | -1.0 | 1550 | 0.64 | -0.9 |
| `trap` | Trap, 808 hip-hop | -9.0 | 4.5 | -1.0 | 1400 | 0.66 | -0.8 |
| `ukg` | UK garage, 2-step | -10.0 | 5.0 | -1.0 | 1350 | 0.62 | -0.9 |

The numbers are Cicada's own calibration values. The code gives no source for
them, so treat a target as a rough guide to a genre, not as a published
standard; `mud_vs_target` inherits the same limit.

**Notes.** `reference.notes` (and the `note:` lines of the text report) state how
the mix differs from the target. A note names an action only when the score
holds the thing to act on:

| Difference | What the note adds |
| --- | --- |
| Quieter by 1.5 LU or more | raise the track levels, or render with `--loudness` |
| Louder by 1.5 LU or more | with a master limiter in the score, ease its input; without one, the difference only |
| True peak over the ceiling by more than 0.5 dB | with a master limiter, lower its ceiling; without one, "the score has no master limiter" |
| Loudness range narrower by 2 LU or more | the compressors and the master limiter the score inserts, named, as things that can narrow it; with none, the difference only |
| Loudness range wider by 2.5 LU or more | the compressors the score inserts, named; with none, the difference only |
| Sub and low weight against mid and presence, 3 dB or more either way | the difference only; left out when the sub or low band note says the opposite |
| A band 3 dB or more off (the two largest) | the difference only |
| Spectral centroid far above or below the target | the difference only |
| Stereo correlation 0.15 or more off | the difference only |

Where the measures cannot show why a difference exists, the note gives the
difference and stops. The built-in safety limiter is not named: a score cannot
edit it.

```sh
cicada audition song.cicada --target lofi
cicada audition song.cicada --target lofi --json
```

## JSON schema

`--json` prints one object. Field names are stable within the `format` value
`cicada.audition/1`. Decibel values are rounded to 0.1, other numbers to 2 or 3
decimals. Levels below the floor read -120.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | string | Always `cicada.audition.v1`, named as the other `--json` formats are ([agent formats](agents.md)). |
| `format` | string | Always `cicada.audition/1`. |
| `title` | string | Score title. |
| `sample_rate` | number | Render rate in Hz (48000). |
| `score.tempo_bpm` | number | Score tempo. |
| `score.meter` | string | Declared song meter, omitted when the song has no effective meter declaration. |
| `score.ticks_per_bar` | number | Ticks in a bar of the declared meter, omitted along with `score.meter`. |
| `score.written_key` | string | Key from the score, for example `A minor`. |
| `score.song_bars` | number | Bars in the whole song. |
| `score.from_bar`, `score.bars` | number | First analyzed bar (one-based) and the count. |
| `score.tempo_changes[]` | array | Scene tempo steps that govern the analyzed bars: `bar` (one-based) and `bpm`. Omitted when none. `score.tempo_bpm` stays the score tempo. |
| `score.swing[]` | array | One entry per distinct swing value, ascending: `swing_percent`, `tracks`, `patterns`. Omitted when none. |
| `heard_key[]` | array | Top three keys from the summed pitched stems: `key` (for example `C major`), `score` (correlation). |
| `full_mix_key[]` | array | The same from the whole mix. |
| `audibility_db` | number | Pitched stems against the whole mix, 125 Hz to 2 kHz, in dB. |
| `track_measures` | string | `in_mix`: the track fields are measured after the gain of the track's group buses. |
| `masked_bars` | number | Bars with `masked` true. |
| `bars[]` | array | One per analyzed bar: `bar` (one-based), `written_notes` (pitch classes), `written`, `heard` (from the pitched stems), `heard_fit` (0..1 cosine similarity of the pitch-class energy to the chosen chord), `mix_rms_dbfs`, `audibility_db`, `masked` (`audibility_db` below -15), `match` (`agree`, `disagree`, `no-written-pitch`, `silent`). |
| `harmony_mismatches` | number | Count of bars with `match` `disagree`. |
| `tracks[]` | array | One per track, in score order: `id`, `key_only` (true when every output path of the track ends at a muted bus; omitted when false: see [A key only](#a-key-only-a-track-nobody-hears)), `silent` (true under -80 dBFS; the other fields except `rms_dbfs` and `in_mix_rms_dbfs` are then zero, including `energy_share_pct`, and the silent track is left out of the other tracks' shares), `rms_dbfs` (the track's own level, before any group bus), `in_mix_rms_dbfs` (`rms_dbfs` plus `bus_gain_db`), `bus_gain_db` (gain of the group buses on the track's `out` path, omitted when it has none), `level_vs_loudest_db`, `energy_share_pct` (both from the in-mix energy), `band_vs_mix_db` (in-mix energy in `masking_bands`, or 125 Hz-2 kHz with `--no-bands`, re the mix, over the bars where the track sounds; 0 when no bar sounds), `masked` (`band_vs_mix_db` below -15), `masking_bands` (active mixing bands measured for `band_vs_mix_db`, omitted when `--no-bands` or silent), `centroid_hz`, `attack_ms`, `decay20_ms`, `decay20_lower_bound`, `onsets`, `active_bars` (bars where the track plays or sounds), `onsets_per_bar`, `swing_percent`, `rhythm` (one number per sixteenth note in the bar, 16 in 4/4, 0..1, slot 1 first). |
| `sections[]` | array | `name`, `tempo_bpm` (tempo at the section start), `from_bar` (bar holding the first tick, one-based), `to_bar` (bar holding the last tick, inclusive), `from_tick`, `to_tick` (absolute ticks, end exclusive), `rms_dbfs`, `centroid_hz`, `onsets_per_bar`, `tracks`. |
| `images[]` | array | `spectrogram.png`, `chroma.png` and `rhythm.png` when `-o` is given, as before; the other files are in `pictures`. Omitted without `-o`. |

The fields below were added within `cicada.audition/1`; the fields above keep
their values. Loudness values are LUFS or LU rounded to 0.1; dB levels are
floored at -120; null means the method cannot give a value.

| Field | Type | Meaning |
| --- | --- | --- |
| `tracks[].sounding_spans[]` | array | The runs of consecutive bars where the track sounds (the activity rule above), first first: `from_bar` and `to_bar`, one-based and inclusive. A gap between two runs is a drop-out of that track; the first `from_bar` is its entrance. Empty for a track that never sounds. |
| `tracks[].note_bars`, `same_as_previous_bar`, `same_as_four_bars_before`, `longest_same_run` | number | Bars where the track starts a note; of those, bars whose played notes equal the bar before, and the bar four before; the longest stretch of identical consecutive bars (0 when no bar equals the one before). |
| `sections[].integrated_lufs`, `loudness_range_lu`, `vs_loudest_lu` | number or null | The section's integrated loudness and loudness range (null under 3 s), from a meter started at the section start, and its integrated loudness minus the loudest section's. |
| `sections[].band_owners` | array | The owner of each band over the section, in band order; null where the band is quiet. Absent with `--no-bands`. |
| `selected_tracks` | array | Tracks chosen with `--tracks`, in score order. Absent without it. |
| `advice[]` | array | Always present, `[]` when empty. See [Advice](#advice). |
| `key_reading` | object | The written key against the heard key: `written` and `heard` (as in `score.written_key` and `heard_key[0].key`), `relation` (`same`, `relative` or `different`), `agrees` (true unless the relation is `different` and `in_scale_share` is under 0.61) and `in_scale_share` (0 to 1: the share of the pitched stems' chroma energy on the notes of the written key). Absent when the pitched stems give no key. See [Audition measures](audition-measures.md#key-reading). |
| `stereo_mix` | object | `low_side_vs_mid_db` and `side_vs_mid_lu`, each absent when it cannot be given; the object is absent when neither can. See [Audition measures](audition-measures.md#peak-to-loudness-crest-factor-and-the-side-channel). |
| `reference` | object | With `--against` or `--target`: the comparison. See [Mix targets](#mix-targets---target). |
| `loudness` | object | The mix over the range: `integrated_lufs`, `loudness_range_lu` (null under 3 s), `true_peak_dbtp`, `sample_peak_dbfs`, `max_short_term_lufs`, `max_momentary_lufs`; `plr_db` and `crest_factor_db` (null when not measurable); `loudest_section`, `quietest_section` and their `_index` (from 0 in `sections[]`: names can repeat); `section_spread_lu`; and `short_term_per_bar_lufs`, the 3 s window that ends at each bar line (null in the first 3 s). Absent at a rate the meter does not support. |
| `bands` | object | Absent with `--no-bands`. `names`, `edges_hz`, the rules (`collision_share_pct` 25, `quiet_below_band_db` 30, `quiet_below_span_db` 30, `quiet_below_range_db` 40), and `collisions[]`: per band, `band` and `pairs` (`tracks`, two in score order, and `bar_count`), most frequent first. |
| `activity` | object | `sounding_below_peak_db` (30), `tail_grace_s` (0.5, capped at half the bar when a meter is declared), `silence_below_dbfs` (-60), `silence_min_s` (0.25), and `silences[]`: `start` and `end` positions and `length_s`. |
| `peaks[]` | array | Highest true peaks first (3 by default): `rank`, `at` (position of the mix's largest sample in the peak), `true_peak_dbtp`, `sample_peak_dbfs`, `channel`; `pre_master_sample`, the signed sum there of every track and effect return before the master chain (full scale 1); `pre_master_parts[]` (`id`, `kind` `track` or `return`, `sample`, `signed_share_pct`: `sample` over `pre_master_sample` in percent, negative when it lowers the peak), at least 2% each, at most five; and `pre_master_rest_pct`, which includes extra returns without individual stems, so the parts and rest add up to 100. |
| `pictures[]` | array | Every file written to `-o`, in write order: `file`, `kind` (`spectrogram`, `chroma`, `rhythm`, `energy`), `from_bar` and `to_bar` (one-based, inclusive; absent for `rhythm`), `width` and `height` in pixels, and `scaled` (true when the time axis was averaged to fit). Omitted without `-o`. |

`--detail` adds the detail behind those summaries: `bars[].sample_peak_dbfs`,
`sounding` and `bands`; `tracks[].bands_dbfs`, `bar_level_db`, `sounding`,
`bar_bands_dbfs` and `section_bands_dbfs`; `sections[].true_peak_dbtp`,
`band_collision_bar_count` and `bands`; `bands.collisions[].bars`; and
`loudness.short_term_per_beat_lufs`. [Audition measures](audition-measures.md#detail-fields)
describes each.

The default JSON uses indentation when the result fits within 65,536 bytes.
Larger reports use compact encoding. Use `--detail` for the expanded, indented
report. The `audition-size:large` benchmark checks the default report on the
whole 181-second reference song against the same limit.

A position (`at`, `start`, `end`) has `text` (`bar.beat.sixteenth`, as an
`@` placement position), `bar`, `beat` and `sixteenth` (one-based song
positions on the song's meter; the sixteenth is counted within its beat), `tick` (absolute, 960 per quarter note) and `time_s` (seconds from
the start of the analyzed range).

## Limits

The measures are heuristics from the rendered audio, not a transcription.

The added measures' limits are in [Audition measures](audition-measures.md#limits).

Note starts come from spectral flux and miss soft notes under loud ones.
`decay20` stops at the next detected attack, so a very dense part reports a
short gap. Written chords use onsets only: a note held from an earlier bar does
not count. Energy below 125 Hz does not affect the heard chord. A sampler that plays drum hits counts as pitched.

### Stereo compatibility per bar

Each non-silent bar includes `stereo.channel_correlation` (uncentered L/R correlation, null if either channel has no energy) and `stereo.mono_vs_stereo_db` (RMS of `(L+R)/2` relative to stereo RMS, floored at -120 dB). Silent bars omit `stereo`. These are whole-band, bar-averaged indicators, not a perceptual quality score: short cancellations and frequency-specific issues can be hidden. Audition the mono mix and inspect shorter windows when needed. Measurements use the rendered audition master, not an external encoded delivery.
