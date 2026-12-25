# Exporting

The renderer and exporters use the same validated project model as Studio.
Choose the format that fits your next step.

In the Mac app, a WAV, MIDI, or stems download opens **Save Cicada export**.
Choose a filename and folder, then save. Canceling the dialog leaves the export
available to download again. When using Studio in a browser, downloads follow
that browser's download settings.

## WAV

Render stereo PCM16 or PCM24 (the default), or IEEE float32:

```sh
cicada render examples/first-song/main.cicada -o first-song.wav --rate 48000 --bits 24
cicada verify-wav first-song.wav --rate 48000 --bits 24 --bars 8 --tail 3s
```

The engine supports 44.1, 48, and 96 kHz. A render includes a three-second
tail by default. Integer PCM output uses deterministic triangular dither.
`--normalize` peak-normalizes the finished file to −1 dBFS; it does not target
a loudness standard. A range with nothing a 24-bit file can show (an output
peak below one 24-bit step, 2^-23: rests only, a silent track's stem, or the
end of a decayed tail) is not normalized: the file is written at unity gain,
the same bytes as without `--normalize`, and the command prints a warning
that names the bars.

`--loudness -14`, or an `export` block with `loudness`, renders to a loudness
target. The gain it finds is makeup gain into the master chain's last limiter,
not gain into the mix: every master insert ahead of that limiter, such as a glue
compressor, an EQ or a transient shaper, runs exactly as in playback, so the
export has the dynamics you hear in Studio. Inserts after the last limiter also receive the export gain, so a compressor there works harder than in playback. Until November 2026 the gain went in
ahead of the whole chain, so a master compressor worked up to 12 dB harder in
the export than in playback. What that changes for a song exported at a target:

- It is compressed less, so its loudness range is larger: `anywhere-you-are` at
  -14 LUFS went from 6.07 to 6.93 LU. If you raised the compressor's threshold
  to make up for the old export, lower it back to what sounds right in
  playback.
- At an ambitious target it can stop further short than before. The compressor
  no longer flattens the peaks, so the last limiter reaches its 6 dB maximum at
  a lower gain: one song went from -15.00 to -15.31 LUFS at a -14 LUFS target.
  The error names the limit that stopped it.
- A song on the scheduled renderer (arrangements, audio clips, serial track
  effects, sample packs) whose master chain has no limiter changed too: the
  gain now goes in after the chain, not ahead of it. It is compressed less, and
  since the gain stops at the true-peak ceiling, it can miss a target it used
  to meet; a limiter as the last master insert is the fix.

Renders without a target, songs without master inserts, and songs whose limiter
is the first master insert are unchanged. See
[export loudness targets](../audio/mix-chain.md#export-loudness-targets) for
where the gain goes in each kind of chain and the limits the search keeps.

`--true-peak-max` without `--loudness` holds the render to that ceiling: the
render adds gain in at most 4 passes and writes no file if the true peak is
still above it. An export block with `true_peak` and no `loudness` does the
same. `render -o` must end in `.wav` or `.flac`; any other extension is refused. See
[true-peak ceiling without a loudness target](../audio/mix-chain.md#true-peak-ceiling-without-a-loudness-target).

Use `--from N` and `--bars M` to select a range. Bar numbers start at 1, so
`--from 1` selects the first bar. The legacy value `--from 0` still selects the
first bar and prints a deprecation warning. `--bars 0` renders from that bar
through the end of the song. Cicada processes
the earlier bars before writing the selected range, so instruments and effects
have the state they would have reached in a full render. Pass the same range
options to `verify-wav`.

`cicada check` warns when a whole-song render exceeds 256 bars on the direct
mixer or 256 tempo changes. The score remains valid; render shorter ranges
with `--from` and `--bars`.

The render summary reports duration, pre-limiter peak, limiter activity, and
output clipping. `verify-wav` checks sample rate, bit depth, duration, peak,
DC offset, finite float data, and full-scale integer samples.

A score that plays instrument packs (a `sampler` with `pack = ...`) keeps their
audio in memory as decoded float32 PCM. `--max-resident-pcm` caps the total at
1 GiB unless you give another size, such as `--max-resident-pcm 2GiB`. A
project over the cap is refused before it renders, and before its audio is
read; see [instrument packs](../sampler/packs.md#memory-limits). Packs are found
from the project folder (the folder of `cicada.mod`), so a score in a subfolder
renders the same packs as the entry score.

## Delivery presets, FLAC and metadata

`--export <name>` takes a built-in delivery preset when the score declares no
export of that name; an export block of the same name in the score wins.
Each option resolves on its own: an explicit `--loudness`, `--true-peak-max`,
`--loudness-tolerance` or `--normalize` (including `=false` and a tolerance of
0) wins over the preset or score export, which wins over the defaults. The
same resolution serves render, stems, `measure --preset` and MCP renders, and
the render and measure reports name the effective tolerance.
`--normalize=false` wins over an export block's `normalize = on`, and
`--normalize` over `normalize = off`. `--normalize` with an export that sets a
loudness target or a true-peak ceiling, which every built-in preset sets, is
refused (`export_settings`).

| Preset | Integrated loudness | True-peak ceiling | Tolerance | Rate and bits |
| --- | --- | --- | --- | --- |
| `streaming` | -14 LUFS | -1 dBTP | 0.5 LU | the render's |
| `apple` | -16 LUFS | -1 dBTP | 0.5 LU | the render's |
| `ebu-r128` | -23 LUFS | -1 dBTP | 0.5 LU | the render's |
| `atsc-a85` | -24 LUFS | -2 dBTP | 2 LU | the render's |
| `cd` | no target | -1 dBTP | none | 44,100 Hz, 16 bits |

```sh
cicada render main.cicada --export streaming -o master.flac --meta title="Night Drive" --meta isrc=USRC17607839
```

An `-o` name that ends in `.flac` renders the WAV through the same pipeline,
loudness search included, and encodes it losslessly, so the FLAC holds the same
samples. FLAC takes `--bits 16` or `24`. `--meta key=value` (repeatable) tags
the file with `title`, `artist`, `album`, `date`, `isrc`, `track`, `comment`,
`originator`, `originator_reference`, `description` or `time_reference`. A WAV
gets a Broadcast Wave `bext` chunk, whose loudness fields come from the render's
measurement, and a `LIST/INFO` chunk; a FLAC gets Vorbis comments. Values are
checked before the render starts: an unknown key, a malformed ISRC or text that
is not UTF-8, or an empty value, is refused with `flag_out_of_range`. An export
block with `bits = 32` and an `-o` name that ends in `.flac` is refused before
the render starts (code `export_settings`, naming the export), because FLAC
holds integer samples; pass `--bits 16` or `--bits 24` to override the block.

A `date` of the form `YYYY-MM-DD` also fills the `bext` OriginationDate, and
`YYYY-MM-DDTHH:MM:SS` also fills OriginationTime. `time_reference` (a sample
count) fills OriginationTime with the time of day it names at the file's sample
rate, unless the date gave one, and leaves it empty at 24 hours or more. Any
other `date` text goes into `LIST/INFO` `ICRD` only. The ISRC goes in
`LIST/INFO` `ISRC`; the RIFF 1991 specification names that field "Source", so
some readers show the code under that name.

After a loudness shortfall (`--loudness` that no pass reaches), a `.flac` or
`--meta` render behaves like a `.wav` render: the best pass is written as the
delivered file, encoded or tagged, listed in `outputs`, and the command exits 1
with the shortfall error. A true-peak ceiling that is exceeded writes no file,
in every format. If delivering that best pass then fails, the shortfall stays
the error and a `delivery` report beside it names the destination, the failed
stage (`flac_encode`, `metadata`, `rename` or `permission`) and the error,
with status `unpublished` (nothing new reached disk; an old destination is
preserved) or `published_with_error` (the file is on disk, a later step
failed). A render that writes nothing by policy, such as one over its
true-peak ceiling, reports `withheld`: by policy, nothing new was written; a
file already at the path is left as it was. Text output prints both errors.

## Measure any file

`cicada measure <file>...` reports the loudness and peaks of any WAV or FLAC,
including files Cicada did not write. It reads PCM 16, 24 and 32-bit, float32
and extensible WAV, and FLAC, at 44,100, 48,000 or 96,000 Hz, mono or stereo.
It prints integrated loudness, loudness range, maximum momentary and short-term
loudness, true and sample peak, RMS, PLR, crest factor, DC per channel and the
count of clipped samples. A value that cannot be measured is null, such as every
level of a silent file, and the range and short-term loudness of a file under
3 s. `--lufs <target>` (with `--lufs-tolerance`, default 0.5 LU) and
`--true-peak-max <dBTP>` add checks; the exit status is 0 when every file is
measured and passes, and 1 otherwise. `--preset <name>` checks a file against
one of the delivery presets above. `--json` prints one `cicada.measure.v1`
document.

### Find a volume jump or a part that disappears in mono

```sh
cicada measure concert.wav --burst-max 6 --mono-loss-max 4
```

For each check the meter prints the largest change, its start time and
the original RMS level of the 250 ms window. Play from a second before
that time to hear the lead-in. The meter checks a window every 50 ms.

- **Burst** measures how far the window's RMS level rises above the louder
  of the two surrounding half seconds. It leaves 50 ms on either side of
  the window. All three levels must exceed −50 dBFS. A sustained
  increase has a loud neighbor, so a crescendo can pass this check.
- **Mono loss** compares the average power of the stereo channels with
  the power of their mono mix, `(L + R) / 2`. Identical channels lose
  0 dB. A signal in just one channel loses about 3 dB. The reading stops
  at 120 dB for cancellation. Only stereo windows above −50 dBFS qualify.

The example limits are listening prompts. An intentional drum accent can
exceed the burst limit. Omit the flags to report both values without
enforcing a limit. A requested check fails if there is no eligible window,
including a burst check on a clip shorter than 1.35 seconds.

### Keep a wide mix clear in mono

If the stereo image sounds right except for a few wide passages, try
`mono_guard` on the affected track's `width` insert. For an orchestra
recorded as a stereo pair, try it before the final limiter on the master.

```cicada
cicada 2
fx stage width { amount = 1 mono_guard = 2.5dB }
fx ceiling limiter { ceiling = -1.5dBTP }
master { insert = stage -> ceiling }

track left acid { pan = -1 }
track right acid { pan = 1 }
pattern question acid { 1 . 3 . 5 . 3 . }
pattern answer acid { . 5 . 3 . 1 . 3 }
scene main { left = question right = answer }
song { main*4 }
```

The guard measures the center and sides after the bass filter and width
setting. When the estimated loss in mono exceeds the setting, it turns
down the sides by up to 6 dB. It leaves the center alone. A 25 ms power
average, 12 ms attack and 240 ms release let the image narrow and reopen
without a sudden switch. The effect adds no latency.

Choose 1–12 dB. Higher values let more width through. Omit `mono_guard`
or set it to `0` for fixed width. Render again and compare the same
passage in stereo and mono at matched loudness. The setting is a target.
The meter uses a longer window, and a fully cancelling signal still needs
attention at the source.

## Stems

Studio chooses a bounded worker count for WAV and stems exports when idle.
If playback, monitoring or recording is active at the start of an export,
Studio uses one render lane. The command line still uses one lane unless
you pass `--jobs`.

Stems are stereo float32 WAV files rendered in one pass. In Studio, open
**Export → Individual tracks (stems)**, choose a sample rate, and select
**Render stems**. **Download stems ZIP** delivers the whole saved song with a
three-second effects tail. Every file begins at the same song position and has
the same duration, so the tracks line up when imported into another DAW.

Stems retain the track effects, fader levels, and pan without applying a separate
loudness target to each track. Save Code edits and keep recorded takes before
rendering. Studio checks all saved score files and library definitions; review
the saved song again if they changed elsewhere. The previous successful ZIP
remains downloadable during another render or after a failed attempt. Saved
edits label it as an earlier export. WAV and MIDI deliveries remain available
independently.

From the command line, the destination directory must not already exist:

```sh
cicada stems examples/sfx-bus.cicada -o sfx-stems --bars 4
cicada verify-stems sfx-stems --tap pre-comp --residual-max-db -80
```

The directory contains numbered `01-<track>.wav` files, then `return-a.wav`,
`return-b.wav`, `music.wav`, `sfx.wav`, and `master.wav`, plus
`manifest.json`. The manifest records the routing and selected song range.
The music stem is tapped before the music-bus compressor; the master includes
compression and limiting. The verifier checks timing, finite samples, and the
sum of component stems against the bus taps. This table says which processing
each file holds and leaves out. `verify-stems --tap pre-comp`, the only tap,
checks exactly these taps.

| File | Holds | Leaves out |
| --- | --- | --- |
| `NN-<track>.wav` | the track after its inserts, fader and pan | the track's sends (the wet signal is in the return files), group buses, the music-bus compressor, the master chain |
| `return-a.wav`, `return-b.wav`, `return-<n>.wav` | the wet output of one send effect | the music-bus compressor, the master chain |
| `bus-<id>.wav` (group bus) | the tracks routed to the bus, after the bus's level, pan and inserts | the music-bus compressor, the master chain |
| `music.wav` | the music tracks, the group buses routed to music and every return, summed | the music-bus compressor, the master chain |
| `sfx.wav` | the sfx tracks, summed | the master chain |
| `master.wav` | everything: the music bus after its compressor, the sfx bus, the returns, the master inserts and the limiter | nothing, except that an export target adds its gain here only |

So `music.wav` is the sound the music-bus compressor receives, not the sound
after it. A compressor on the music bus, including one that ducks from a track
with `sidechain =`, is audible only in `master.wav`. To hear it on separate
files in another program, load the numbered tracks and the returns and put
your own compressor on them. The music bus takes compressors only (any other
insert is refused) and has no level setting, so `music.wav` leaves out no fader.

These rows were checked on rendered stems. In one score a kick on `sfx`, a bass
with a send and a track insert, a ducking compressor on `bus music` and an EQ
and a limiter on `master` gave a `music.wav` equal to the bass stem plus
`return-b.wav` (largest difference 1e-8), an `sfx.wav` equal to the kick
stem, and a `master.wav` that did not equal their sum. In a second score a
group bus with a high-pass insert and `level = -6dB` held a stem 19 dB below
its track, and `music.wav` equalled that bus stem. The `return-a.wav` row was not
rendered.

Stems are 32-bit float by default. `--bits 24` or `--bits 16` writes PCM
instead, with the same deterministic TPDF dither as `cicada render` unless
`--dither=false`; a sample beyond full scale clips, which a float stem would
keep. `--tracks bass,kick` writes only those tracks' stems and `master.wav`:
every track still plays, so each file equals the one in a full set, and an
analysis of a few tracks costs a fraction of the disk. A name the score does
not have fails with the score's track names (`unknown_track` with
`valid_tracks` under `--json`). `verify-stems` needs a full float32 set and
refuses a chosen or PCM one.

`--export <name>`, `--loudness <LUFS>` and `--true-peak-max <dBTP>` run the
same search `render` runs and apply its gain to `master.wav` only, so
`master.wav` holds the same samples as the file `render` writes with those
flags and the same `--bits`, to the byte of the `data` chunk: the search runs at
the stems' own bit depth, a float stem (`--bits 32`, the default) compares with
`render --bits 32`, and the master stem draws the render's dither whenever a
target is given. The track, return and bus stems stay at mix level. A target the search
cannot reach writes no stems, and a stem folder that already exists is refused
before the search runs. `--loudness-tolerance`, `--max-limiter-reduction` and
`--max-input-gain` tune that search. With no target, `--loudness-tolerance`
has no effect and stems warns; the other two are refused. An out-of-range
`--loudness-tolerance` is refused when a target or an export is given. The manifest, written once with the set, records `rate`, `bars`,
`tail_seconds`, `returns` (each return file and the effect behind it) and, for a
delivered set, `export`. `verify-stems` refuses a delivered set, because its
master no longer sums from the other stems. A group bus that receives a send has
`has_sends` in the manifest, and `verify-stems` does not check that bus's own
sum, since its input is not only the tracks whose `out` it is.

For a new mix, import the numbered tracks and both effect returns at the same
start position. `music.wav` and `sfx.wav` are grouped alternatives, and
`master.wav` is the processed reference mix: do not add those files on top of
the individual tracks. The pre-compressor stems do not include the master's
nonlinear compression and limiting, so their sum need not sound identical to
the processed reference.

## MIDI

MIDI export writes a Standard MIDI File type 1. Note-only exports use 960 pulses
per quarter note; expressive performances can use a higher resolution, as
described below.

In Studio, open **Export → Notes and timing (MIDI)**, choose **Prepare MIDI**,
then **Download MIDI**. It exports saved instrument and sampler notes, tempo,
and arrangement markers. The completed WAV stays available. Saved edits label
the previous MIDI file as an earlier export; prepare it again for the new version.
Unsaved Code changes stay in the editor and are excluded from the file.

From the command line:

```sh
cicada midi examples/first-song/main.cicada -o first-song.mid
cicada verify-midi first-song.mid --ppq 960 --type 1
```

The file contains one track per Cicada track, tempo, meter, key signature, and
General MIDI drum notes. A scene that sets `tempo` adds a tempo event at its
first bar. Swing and ratchets affect tick positions; a slide
creates a one-tick note overlap. `--pattern NAME` exports one pattern loop
instead of the full song. Imported patterns accept the alias used in the score,
such as `--pattern tone.melody`. The file holds the notes and velocities the
renderer plays: chance steps (`?N`) and `humanize` draw from the pattern seed,
track, slot, pass and step, as playback does, so each pass keeps its own chance
decisions and velocity offsets. A test compares the exported notes with the
events the renderer plays for scores that use both.

Named `arrange` pattern placements also export through their shared start/release
schedule. Each pattern restarts locally; note-offs are bounded by the
placement's exclusive end, including tied chords. Arrangement markers become
MIDI marker events. A partial final bar is included, and `--bars` can shorten
the export. MIDI contains notes and timing, not rendered instruments, effects,
or continuous sound-parameter automation. Songs can combine recordings, sampler
instruments, and synthesized sounds: MIDI exports their instrument notes without
decoding the audio files. Recording tracks remain named, empty MIDI tracks and
do not consume melodic channels. Audio placements still count toward the song's
length, so a recording after the last note does not shorten the exported timeline.
The command reports omitted audio tracks; `--report` lists their names in
`audio_tracks_omitted`. Use WAV or stems to carry the recordings and exact sound.
Source validation still checks the referenced audio files and pinned libraries;
missing files or changed library contents remain errors.

Import a type 0 or type 1 MIDI file into a new score:

```sh
cicada import-midi idea.mid -o idea.cicada --report
cicada check idea.cicada
```

The importer infers an exact onset grid at 960 PPQ, including triplets.
`--quantize 1/16` or `--quantize 1/8t` explicitly allows onset quantization.
Quantization goes once from the file's exact tick ratios to the destination
grid, never through a rounded 960 PPQ step.
Melodic notes retain their MIDI velocities through `velocity:` rows; dots
hold the preceding row value. Each MIDI track keeps its own score tracks, in
file order, named after the MIDI track (`Lead Synth` becomes `lead-synth`; a
track with no usable name becomes `midi-N`), and a type 1 file's conductor
track name becomes the title. Notes of one MIDI track that start together and
last as long become a chord of up to four pitches, which plays at the loudest
note's velocity; other overlapping notes get another piano track, such as
`bass-2`. General MIDI drums of one MIDI track share one drums track with a
row per built-in lane; two hits of one drum in the same step keep the louder,
and `merged_hits` counts them. Each MIDI channel of a track gets its own score
tracks. A MIDI track whose kit or chords would need more than 16 distinct bar
patterns is split into a track per drum and single-note tracks. Other MIDI
tracks keep their kits and chords. If the one-bar phrases still exceed the
track's 16 slots, the importer tries longer phrases of up to 64 grid steps. The
final phrase ends at the song's last bar. A
track name the score cannot use falls back to `midi-N` for that track only.
The import report counts onset and duration edits, cross-bar note retriggers,
and velocity edits. Each source note counts once per changed attribute,
comparing its original interval with the final scheduled one (minimum gate
included), so the totals match a MIDI re-export of the imported score.

The importer reads the file's time signature and writes `meter N/D`: 6/8 and
3/4 files import as 6/8 and 3/4. A file can have one meter: a second, different
time signature is refused with its tick, because a Cicada song has one meter. A
tempo event on a bar line becomes a `tempo` setting on the scene that starts at
that bar, so the files `cicada midi` writes for songs with tempo steps import
and export again with equal notes and tempo (`cicada compare-midi` says
`equal`). A tempo event inside a bar is refused with its bar and tick;
`--snap-tempo` moves it to the nearest bar line and counts it in
`snapped_tempo_changes`. Whether a tempo event is inside a bar is decided in
the file's own ticks, before rounding: one tick short of a bar line is inside
the bar. When a song needs phrases longer than one
bar, tempo steps must fall on phrase starts, and the importer shortens the phrase to fit;
if no phrase length fits, it refuses and names the bar. Controller, program,
pitch-bend and pressure events cannot become score data, so a file with any of
them is refused with their counts. `--drop-controllers` imports the notes and
counts the dropped events by kind in `dropped`. The importer also accepts four
common defects and counts each in `decoder_repairs`: note-offs with no note-on
(ignored), notes that start and end on one tick (kept at one tick), tracks with
no end-of-track event (they end at their last event), and notes never closed
(they end with the track).

Import supports 60–960 ticks per cell, at most 64
tracks within the 256-voice native budget, 256 bars, and 16 distinct patterns per track. Pitch spellings
support MIDI 12–95; the modeled piano supports 21–95 in imported scores.
Cicada's own MPE exports carry expression rows, so they need
`--drop-controllers`, and the expression is lost. Keep the source MIDI or
render it to audio if you need it.

Performed gestures export bend, channel pressure, and CC74 timbre on separate
MPE member channels. Each expressive track uses named logical devices; more
than 15 simultaneous notes creates additional named devices and chunks.
Route these to separate MPE instances when importing into another DAW.
Exports include standard Device Name metadata and the widely supported
nonstandard numeric MIDI Port metadata. A receiver that merges those devices
onto one port cannot keep their gestures independent.

Shared gesture lanes use separate logical MPE ports, with their snapshots
on each zone's master channel. Master changes after note-off remain in the
file. Final member snapshots precede note-off so they freeze before a channel
is reused. A lane with more than 15 simultaneous notes copies its master
stream to additional ports. Export refuses combined bends that require the
engine's ±9600-cent clamp; reduce the bend or render audio.
MIDI member bend messages end at note-off, and receivers supply their own
release envelopes. Use WAV or stems for the exact sound of a vibrato tail.

The file uses the highest exact integer multiple of its original PPQ below
32768, so authored note and controller ticks stay exact. MIDI 1 pressure and
timbre have 7-bit precision, and bend has 14-bit precision. Vibrato is rendered
to pitch messages in real time across tempo changes, at least 240 samples per
second and 32 samples per cycle. Export refuses envelopes exceeding 96
semitones, conflicting pre-routed channel data, or more than 1,048,576
controller samples. WAV and stems retain the engine's rendered sound.

The routing follows the MIDI Association's [MPE specification](https://midi.org/mpe-midi-polyphonic-expression)
and [SMF Device Name recommendation](https://midi.org/smf-device-name-and-program-name-meta-events).
Variable tempo or meter and unsupported drum pitches are rejected.
The output path must be new, so an import cannot replace an existing score.

To package a score as a browser instrument with live macros and MIDI input,
see [WAM2 instruments](wam2.md).

## Semantic JSON

If another tool needs the typed project instead of audio, use
`cicada convert score.cicada -o score.json`. JSON is a semantic interchange
format: note spellings are resolved to MIDI notes, source layout is omitted,
and defaults are materialized. Convert it back to normalized Cicada source and
use `cicada compare --semantic` to check that both files mean the same thing.
The [semantic model](../spec/semantic-model.md#semantic-json) documents the
schema, field catalog, and round-trip rules.

Pattern `step` divisions, including `1/8t` and `1/16t`, export on exact integer ticks at 960 PPQ. Divisions such as `1/28` are rejected because they do not fit that clock.

## Freeze a CLAP or VST3 plugin

On Linux, macOS or Windows, play a track through an installed instrument
or effect and save the result as a stereo WAV. Anyone with the score and
its audio files can then play the frozen track without installing the plugin.

1. Build the CLI and worker from the checkout. Use a native C compiler.
   On Windows, use a Bash shell with Make and MinGW-w64. Build the CLI with
   `go build -o build/cicada.exe ./cmd/cicada` and the worker with
   `make build-plugin-worker`. On Linux and macOS, run

   ```sh
   make build-core build-plugin-worker
   build/cicada plugin list
   ```

2. Inspect a **trusted** plugin. Listing only reads files. Inspection,
   preview and freeze run native code with your account's permissions in
   a separate process. A worker crash leaves the host running.

   ```sh
   build/cicada plugin inspect ~/.vst3/Nekobi.vst3 --json
   ```

3. Preview a freeze of the `bass` track in an edition-2 score. This writes
   the WAV and sidecar files and shows the proposed score changes.
   Add `--write` to apply the change. Each run chooses a new filename.

   ```sh
   build/cicada plugin freeze my-song/main.cicada --track bass \
     --plugin ~/.vst3/Nekobi.vst3 --param Cutoff=0.35 --tail 1s
   ```

4. To process the track's existing sound through an effect, pass
   `--effect`. For example, this freezes a reverb on the track.

   ```sh
   build/cicada plugin freeze my-song/main.cicada --track bass \
     --plugin ~/.vst3/MVerb.vst3 --effect --param Mix=0.3 --write
   build/cicada plugin unfreeze my-song/main.cicada --track bass --write
   ```

### Render a plugin chain

Use `--insert` for each effect in playback order. This example sends a
Nekobi bass through an equalizer and then a reverb.

```sh
build/cicada plugin freeze my-song/main.cicada --track bass \
  --plugin ~/.vst3/Nekobi.vst3 --param Cutoff=0.42 \
  --insert ~/.vst3/3BandEQ.vst3 --param Low=0.68 --param Master=0.42 \
  --insert ~/.vst3/MVerb.vst3 --param Mix=0.48 --tail 800ms --json
```

The first plugin can also be an effect on the original track. Pass
`--effect` in that case. Add up to eight inserts in either mode. Each
`--id`, `--param` or `--state` applies to the most recent plugin. You can mix
plugin formats and use the same effect more than once. Cicada saves each
instance's state separately when supported. It compensates for the latency
of each stage and applies one tail to the whole chain.

To render a trusted [Studio preset](studio.md), use its local name.

```sh
build/cicada plugin presets
build/cicada plugin freeze my-song/main.cicada --track bass \
  --preset "Bass room" --tail 800ms --write
```

A preset supplies all the plugin settings, including insert order. Bypassed
inserts stay in the preset and are skipped during freeze. The WAV travels
with your project. The live preset stays in this user's Studio profile.

### Automate a plugin parameter

To sweep a synth filter and bring in reverb after two quarter notes, run

```sh
build/cicada plugin freeze my-song/main.cicada --track bass \
  --plugin ~/.vst3/Nekobi.vst3 --automate 'Cutoff=0:0.2,2:0.9,4:0.3' \
  --insert ~/.vst3/MVerb.vst3 --automate 'Mix=hold@0:0,2:0.45' --json
```

Each pair is a quarter-note position and a value. Start at 0. Use
increasing positions, including fractions such as 1.5. Linear curves
connect points with ramps. Use `hold@` for jumps or switches. Both keep
the last value through the tail. A lane controls its parameter during
playback, including after a seek. It takes precedence over `--param`.

Repeat `--automate` for up to eight controls per plugin and 128 points
per control. Use the name or numeric ID from `plugin inspect`. Pick a
visible, writable parameter marked automatable. VST3 uses 0 to 1.
CLAP and Audio Units use their reported ranges. Cicada sends breakpoints at their sample
offsets and updates ramps every 32 samples or sooner at block boundaries.
Plugins can smooth or quantize these changes.

### Play an Audio Unit on macOS

This example plays Apple's DLS synthesizer through AUDelay. The delay
mix rises from 6% to 30% over the first two quarter notes. Keep the space
after `dls` inside the quoted ID.

```sh
au=/System/Library/Components/CoreAudio.component
build/cicada plugin inspect "$au"
build/cicada plugin inspect "$au" --id aufx.dely.appl
build/cicada plugin freeze my-song/main.cicada --track keys \
  --plugin "$au" --id 'aumu.dls .appl' \
  --insert "$au" --id aufx.dely.appl --param 1=0.2 --param 2=32 \
  --automate '0=0:6,2:30' --tail 900ms --json
```

Cicada hosts native AUv2 instruments and effects that expose their factory
in a `.component` bundle and accept stereo, non-interleaved float audio.
It reads global parameters in the unit's own range. Pick a class by ID if
a bundle contains several. AUv3 app extensions and older components without
an exported factory are unsupported.

### Run Windows plugins from WSL

With Windows interoperability enabled, Cicada running in WSL can use
Windows and Linux plugins in the same chain. Build both workers and set
`CICADA_WINDOWS_WORKER` to the absolute Linux path of the Windows executable.
For example, on x86-64 with Zig installed, run

```sh
make build-core build-plugin-worker
make build-plugin-worker PLUGIN_OS=windows CC="zig cc -target x86_64-windows-gnu"
export CICADA_WINDOWS_WORKER="$PWD/build/cicada-clap-worker.exe"
build/cicada plugin list
```

Start Studio from the same shell. Use Linux paths like
`/mnt/c/Program Files/Common Files/VST3/Synth.vst3`. Cicada uses `wslpath`
to pass files to the Windows worker. Each stage keeps its original Linux
path and file hash. A bundle with both binaries uses the native Linux one.
Unset `CICADA_WINDOWS_WORKER` to disable Windows hosting.

### Plugin locations and limits

Use a path from `plugin list` or the bundle itself. Each worker needs a
plugin built for its operating system and processor.

| Platform | Standard search locations |
| --- | --- |
| Linux | `~/.vst3`, `/usr/local/lib/vst3`, `/usr/lib/vst3` and the corresponding `clap` directories |
| Windows | `VST3` and `CLAP` under `%CommonProgramFiles%` and `%LOCALAPPDATA%\Programs\Common` |
| macOS | `VST3`, `CLAP` and `Components` under `~/Library/Audio/Plug-Ins` and `/Library/Audio/Plug-Ins`, plus Apple's `CoreAudio.component` and `AudioDSP.component` |

Set `VST3_PATH` or `CLAP_PATH` to add directories. Separate them with a
semicolon on Windows or a colon on Linux and macOS. Use
`plugin list --dir /path/to/plugins` to scan only that directory. The
[VST3 bundle layout](https://steinbergmedia.github.io/vst3_dev_portal/pages/Technical%2BDocumentation/Locations%2BFormat/Plugin%2BFormat.html)
puts the binary for a 64-bit Intel or AMD machine in
`Name.vst3/Contents/x86_64-linux/Name.so`.

If a VST3 or Audio Unit bundle contains several plugins, `inspect` first lists the classes.
Pass `--id` with the chosen class ID to inspect its controls.
Use the parameter IDs or names from `inspect` and repeat `--param` for
each change. VST3 values range from 0 to 1. The display text can use
different units. CLAP and Audio Unit values use the plugin's reported range.
Pass `--state` a saved `.vst3-state`, `.clap-state` or `.au-state` file to
recall settings before applying overrides. Cicada stores the class ID with
VST3 and Audio Unit state. These files are specific to Cicada and the plugin.

The worker renders 32-bit float audio at 48 kHz, compensates for reported
latency and captures the main mono or stereo output. Instruments receive
scheduled notes and velocities on the first event input. The schedule
includes tempo changes. Effects receive a rendered track stem. Every
instrument and effect receives tempo, meter, bar and song position during
live preview and freeze. In Studio, a looping playback range also sends the
loop boundaries. Enable sync in a plugin that supports it to follow the
song. Cicada does not open the vendor's editor or automate MIDI controller
lanes. Use `--tail` for up to 30 seconds of
release. Plugins can vary between renders. The saved WAV and its hash
identify the take that plays in the score.

In [Studio](studio.md), freezing a live instance captures its current state
when supported. A capture failure or rejected edit leaves the preview
attached. A successful freeze detaches only the instance used by that edit.
Unfreezing restores the editable track and leaves the files on disk.

For a standalone WAV without a score edit, `make build-clap-freeze` also
builds the legacy helper. For example, run the following command with a
new output path.

```sh
build/cicada-clap-freeze -track keys -plugin /path/to/instrument.clap \
  -o my-song/frozen-keys.wav my-song/main.cicada
```
