# CLI reference

Run `cicada help` for the command list, `cicada help COMMAND` for command usage,
or `cicada help lib COMMAND` for a library subcommand. Each command also accepts
`--help`.

## Audition

`cicada audition SCORE [-o DIR] [--from BAR] [--bars N] [--tracks IDS] [--peaks N] [--detail] [--no-bands] [--image-width N] [--max-resident-pcm SIZE] [--json]` renders the
mix and stems and reports the heard key, written and heard chords per bar,
per-track level, brightness, attack, decay and rhythm, and per-section
loudness. With `-o` it writes `spectrogram.png`, `chroma.png` and
`rhythm.png` and `energy.png`. See [Audition](manual/audition.md) for the JSON schema and [Audition measurements](manual/audition-measures.md) for measurement details.

## Measure

`cicada measure FILE... [--json] [--lufs LUFS] [--lufs-tolerance LU] [--true-peak-max DBTP] [--preset NAME]`
measures any PCM 16, 24 or 32-bit, float32 or extensible WAV and any FLAC at
44,100, 48,000 or 96,000 Hz (mono or stereo), including files Cicada did not
write. It reports integrated loudness, loudness range, maximum momentary and
short-term loudness, true and sample peak, RMS, PLR, crest factor, DC per
channel, clipped samples and `silent`, as `cicada.measure.v1` JSON with
`--json`. A value that cannot be measured is null. Another rate gives
`unsupported_sample_rate`. The exit status is 0 when every file is measured and
passes its checks, 1 otherwise, and 2 for a usage error.

## Styles

`cicada styles [<id>] [--starter] [--json]` lists the style and technique cards
built into the binary, or prints one. A style card states a style's tempo,
feel, harmony, drums, bass, palette, form and mix, and names a starter score
that `--starter` prints. A technique card states when a production move
applies, its settings and its steps, with a snippet that passes `cicada check`.
Every fact is marked `[sourced: tag url]`, `[derived from: tag url]` or
`[unsourced]`.

`cicada styles --recall "<words>" [--kind style|technique] [--limit N] [--json]`
ranks the cards against free text and prints the best 5 (1 to 20 with
`--limit`). The ranker uses whole numbers only, so the order is the same on
every machine. `--json` prints `cicada.styles.v1`, or
`cicada.styles.recall.v1` with `--recall`. Exit codes: 0 done, 2 for a usage
error, an unknown card (`unknown_card`) or a query with no usable word
(`empty_query`).

## Theory

`cicada theory SCORE [flags]` reads a score as music theory, with no audio
render: what each rhythm, chord and line is, and the notes that have no stated
reason. It prints a text report, or one `cicada.theory.v1` document with
`--json`. See [Reading a score's notes](manual/theory.md).

```
cicada theory SCORE [--profile loop|voices|modal|none] [--style ID]
    [--timeline TRACK/LANE=TIMELINE] [--role PATTERN=timeline|ostinato|pedal|fill|free]
    [--scene-key SCENE=ROOT-SCALE] [--bass TRACK] [--from BAR] [--bars N]
    [--fix-plan] [--fail-on warn|info] [--json]
cicada theory --timelines [--json]
cicada theory --codes [--json]
```

- `--profile` chooses the rules that make findings. `loop` (the default) is
  for loops of block chords, a bass and a lead; `voices` adds the voice-leading
  rules for independent voices; `modal` reads a drone or a mode; `none` makes
  no finding.
- `--style ID` takes a style card's profile (unless `--profile` is given) and
  declares the timelines its `theory` block names.
- `--timeline`, `--role` and `--scene-key` declare what a lane, a pattern or a
  scene is. Each repeats, and a declaration lasts for one run. `--bass` names
  the bass track.
- `--from` and `--bars` read part of a song (at most 256 bars are read).
- `--fix-plan` prints the first repair of each finding as one edit envelope for
  `cicada apply`, and nothing else.
- `--fail-on warn` (or `info`) exits 3 when a finding of that severity or a
  louder one exists. The report is still printed.
- `--timelines` lists the built-in named rhythms with their sources, and
  `--codes` lists the finding codes with their severity in each profile, their
  threshold and their basis.

Exit codes: 0 a report was printed, 1 the score could not be read or has
errors, 2 usage or an unknown name, 3 a report was printed and `--fail-on` was
reached.

## Prove

`cicada prove SCORE [flags]` states ten guarantees about a score and checks
each over every note and hit the song plays: six exact ones from the notes
playback plays (rhythm, melody, harmony), and four measured on the
deterministic render (does each pitched note sound its written pitch, and does
each kick settle on a note of the key). It exits 0 only when all ten hold. It prints one line for each guarantee, or one
`cicada.prove.v1` document with `--json`. See [Proving a
score](manual/prove.md).

```
cicada prove SCORE [--profile loop|voices|modal|none] [--style ID]
    [--timeline TRACK/LANE=TIMELINE] [--role PATTERN=timeline|ostinato|pedal|fill|free]
    [--scene-key SCENE=ROOT-SCALE] [--bass TRACK] [--unpitched A,B] [--unmeasured A,B] [--strict]
    [--cents N] [--fundamental-floor DB] [--partial-floor DB] [--share PERCENT]
    [--partial-cents N] [--tail MS] [--kick-cents N]
    [--from BAR] [--bars N] [--jobs auto|N] [--max-resident-pcm SIZE] [--json]
```

- `--profile`, `--style`, `--timeline`, `--role`, `--scene-key` and `--bass`
  are the declarations of `cicada theory`, read the same way.
- `--unpitched` names tracks that are effects, not notes: the measured
  guarantees skip them. The voices of `std/transitions` and the percussion
  models are skipped without it (`unpitched_by_voice`). An unknown name is refused
  with `unknown_track` and the score's track names.
- `--unmeasured` names tracks that have notes or kick hits the measure cannot
  judge (every note holds fewer than 16 cycles, or its partials are shared with
  other notes, or the kick is still sweeping): for each statement where the
  track is `not_measured`, it does not fail. A track measured for all three note
  statements, or a drum track with a measured kick hit, is refused with
  `measured_track`; a track with no pitched note and no kick hit is refused with
  `nothing_to_measure`. Holding one note of the track longer is the better repair.
- `--strict` makes a theory finding of severity `info` fail its guarantee too.
- `--cents` (default 25, 1 to 100), `--fundamental-floor` (default -6 dB,
  -40 to 0), `--partial-floor` (default -12 dB, -30 to -3), `--share`
  (default 95 percent, 50 to 100), `--partial-cents` (default 35, 10 to 100),
  `--tail` (default 1000 ms, 0 to 10000) and `--kick-cents` (default 35, 5 to
  50) are the thresholds of the measured guarantees; every threshold in force is in the document.
- `--from`, `--bars`, `--jobs` and `--max-resident-pcm` are as for
  `cicada audition`.

Exit codes: 0 every guarantee holds, 1 the score could not be read or has
errors or the render failed, 2 usage or an unknown name, 3 a guarantee fails.
With `--json` the document is printed in every case, with `ok` false and an
`error` after a usage error.

## Gen rhythm

`cicada gen rhythm --onsets K --steps N [--rotate R] [--group SIZES] [--lane NAME] [--json]`
prints one drum lane: K onsets spread as evenly as whole steps allow over N
steps (Bjorklund's algorithm). `cicada gen rhythm --timeline ID` prints a named
timeline from the built-in table instead.

```
$ cicada gen rhythm --onsets 5 --steps 16 --lane rs
rs: x..x ..x. .x.. x...
```

`--steps` is 1 to 64, `--onsets` is 0 to `--steps`, and `--rotate` delays the
row by 0 to N-1 steps (`--timeline son-clave-3-2 --rotate 8` is
`son-clave-2-3`). `--group` sets the group sizes: one size that divides N
(`--group 3`) or sizes that add up to N (`--group 2+2+3`). Without it, a
timeline prints in its tradition's groups and a bare K and N print in fours
when 4 divides N, else threes when 3 divides N, else whole. The lane is `bd`
unless `--lane` says otherwise. The output needs no seed. Paste the line into
a drum pattern and set the pattern's `step` to fit N (`step = 1/8t` for 12
steps). `cicada theory --timelines` lists the timeline ids.

## Clip timing and preview

`cicada clip transients main.cicada close --grid 1/8 --link room --json`
proposes one edit for both recordings. Use `cicada clip preview main.cicada
close --link room --mix --map 48000:60000 -o draft.wav` to hear a stretch
before saving. See [clip timing](manual/agents.md#warp-a-clip-without-rewriting-its-audio)
for placement edits, dry solos and exact preview ranges.

## Clip normalize

`cicada clip normalize <score.cicada> <clip> (--true-peak <dBTP> | --lufs <LUFS>) [--write] [--json]`
sets a clip's gain so the clip's region reaches a target level. It measures the
region of the clip's source file at unity gain (fades and reverse are not part
of the measurement), then applies a `normalizeclip` intent: gain = target -
measured, rounded to 0.01 dB. Without `--write` it prints the diff and changes
nothing. A gain outside -60 to +24 dB is refused. `--lufs` needs a region of at
least 400 ms (`region_too_short`); a silent region fails with `silent_region`.
`--json` prints one `cicada.clipnormalize.v1` document: `ok`, `written`,
`clip`, `mode` (`truepeak` or `lufs`), `target`, `measured`, `gain_db`,
`revision` (the score's revision now), `revision_before`, `diff`, `error`
(`code`, `message`, and for an intent refusal `reason` and `field`) and
`unchanged`, true when the gain already equals the target and nothing changed. Exit
codes: 0 done, 1 refused, 2 usage.

## Version

`cicada version [--json]` prints `cicada <version> (<revision>) sound revision <n>`.
A release binary prints its tag; a source build prints the module version or
`dev`. The sound revision rises when a fix changes how existing songs sound; see
[sound revisions](spec/sound-revisions.md). `--version` is the same command.

## Run log

Every command but `log`, `lsp`, `mcp`, `studio` and `play` appends one line to a
run log on this machine when it ends: its command, score revision, exit status,
error code, wall time and a short result. The log is `.cicada/telemetry/` in
the project, or the user state folder outside one. `CICADA_TELEMETRY=off`, or
`cicada log off` (inside a project, or with `--user`), stops the writing;
nothing leaves the machine, and text you typed is not kept.

`cicada log [--command NAME] [--failed] [--last N] [--since AGE]` lists runs.
`cicada log slow [--command NAME] [ID|last]` (where one run's time went), `cicada log show ID|last`, `cicada log session [ID]` (an agent's runs and edits,
with the gates that held), `cicada log glitches [--session ID]` (how live playback
went) and `cicada log trend [--by binary|day]` read it;
`cicada log path`, `prune [--keep-days N]`, `off` and `on` manage the store.
`--json` prints one `cicada.log.*.v1` document, `--utc` prints UTC times and
`--user` reads the user store. `--timing` on a command that takes `--cpuprofile` adds its stage times to its `--json` document, or prints them on standard error. Exit codes: 0 done, 1 unreadable store or
unknown run or session, 2 usage. See [the run log](manual/telemetry.md).

## Sampler pack memory

`cicada render SCORE -o FILE`, `cicada stems SCORE -o DIR`, `cicada play
[SCORE]`, `cicada audition SCORE`, `cicada check [SCORE]` and `cicada studio
[SCORE]` take `--max-resident-pcm SIZE`. It caps the decoded PCM of all sampler
packs the score loads, 1 GiB by default. When the option is omitted, the
environment variable `CICADA_MAX_RESIDENT_PCM` sets the cap, which is how to
give Studio another cap when it starts from a launcher that passes no flags.
SIZE is a whole number with a unit: `KiB`, `MiB`, `GiB` or `TiB`, or `KB`, `MB`,
`GB` or `TB`, in capitals or in lower case (`Mb` is refused, because it can
read as megabits). The cap is counted from the pack manifests before any audio
is read, so a score over the cap is refused without allocating its audio, and
the message names the cap and the size. `cicada check` reports the same
refusal as `CICADA-SAMPLER-MEMORY`, loads the packs one at a time, and reports a
pack that does not load at 44.1, 48 or 96 kHz and a note outside every zone of
its pack. See [instrument packs](sampler/packs.md#memory-limits).

```sh
cicada render song.cicada -o song.wav --max-resident-pcm 2GiB
```

## CPU profiles

`cicada render`, `cicada stems`, `cicada apply`, `cicada check`, `cicada
audition`, `cicada theory` and `cicada prove` take `--cpuprofile FILE`. The command writes a standard Go CPU
profile of its whole run to FILE, also when it fails (a loudness shortfall
included), and its other output does not change. FILE must not exist
and must not name a command input or output (through `..`, a symbolic or hard
link), so a mistyped profile path cannot truncate a score. Read the profile
with `go tool pprof`:

```sh
cicada render song.cicada -o song.wav --loudness -14 --cpuprofile render.prof
go tool pprof -top render.prof
```

## Loudness targets and repeated renders

`cicada render --loudness` searches for the export gain in up to six passes.
The first pass synthesizes the song; every later pass replays that pass's mix
from a temporary file next to the output (8 bytes per frame, about 71 MB for a
three-minute song at 48 kHz) and runs only what follows the export gain (the
last master limiter, the inserts after it and the safety limiter, or the whole
master stage when the gain goes in at the master input), the measurement and
the WAV writing again. A pass whose gain would not change the audio is not
rendered at all. The output and the reported numbers are byte for byte those of
a search that synthesizes every pass. The summary line counts the passes by how
they got their audio, and one line per pass gives its gain, loudness and true
peak:

```text
song.wav: 40 bars from bar 1, 4574770 frames at 48000 Hz, achieved -15.05 LUFS, true peak -1.05 dBTP, applied gain +11.41 dB, DC correction L +0.0000000/R +0.0000000 FS, passes 2 (full syntheses 1, cached replays 1, repeats 0), largest limiter gain reduction 0.00 dB, jobs 1, lanes 1 (serial: jobs)
song.wav: pass 1: gain +0.00 dB, -26.45 LUFS, true peak -12.46 dBTP, synthesized
song.wav: pass 2: gain +11.41 dB, -15.05 LUFS, true peak -1.05 dBTP, replayed
```

`render --json` reports the same counts and passes (see
[Agents and JSON output](manual/agents.md#render---json)). `--normalize` renders
twice in the same way: its second render replays the first one's mix. When the
temporary file cannot be written, for example on a full disk, every render runs
in full.

Set `CICADA_RENDER_NO_REUSE=1` to turn all reuse off: every loudness pass and
both normalization renders synthesize the song in full, and the counts show
only syntheses. The output must be the same byte for byte; the variable is
there to work around a difference you find, and to show whether reuse caused
it.

```sh
CICADA_RENDER_NO_REUSE=1 cicada render song.cicada -o song.wav --loudness -14
```

On Linux and macOS the stored mix has no name in the folder, so its space
returns however the render ends. On Windows it keeps its name until the render
ends. If a render is interrupted (Ctrl-C), it removes its temporary files
before it exits; files that a killed render leaves behind (names that start
with `.cicada-render-`, `.cicada-loudness-` or `.cicada-master-cache-`) are
removed by the next render in that folder once they are a day old.

## Render lanes

`cicada render`, `cicada stems` and `cicada audition` take `--jobs auto` or
`--jobs N`: several render lanes synthesize the song's tracks at the same
time. Without `--jobs` the render is serial. `auto` picks the smaller of 4 and
half the CPUs the process may use, at least 1 (`taskset` and container CPU
limits count). `N` is honoured up to the number of CPUs the process may run on
(`taskset` counts; a container's CPU quota does not). A render never sets up more
lanes than the song has tracks, so a one-track song always renders serially,
and one heavy track (an electric piano holding eight voices, say) bounds how
much faster more lanes can make a song. Every value writes the same bytes.
Every render's summary line ends with its lanes, such as `jobs 1, lanes 1
(serial: jobs)`; that line and `--json` report the lanes the render set up and
ran, and why it stayed serial if it did; see
[render --json](manual/agents.md#render---json). The renders of one cicada
process share `GOMAXPROCS` − 1 worker lanes, and each render's own goroutine
works as one more lane, so several renders in one process run at most
`GOMAXPROCS` lanes plus one for each render after the first. Other processes
are not counted: when you run several `cicada` processes at once, give each a
share with `--jobs`.

```sh
cicada render song.cicada -o song.wav --jobs auto
```

Library callers set `render.Options.Jobs` (zero is serial, `render.AutoJobs`
is automatic) and read `render.Report.LaneReport`.

## Libraries

Run library commands from the project folder, except `new`, which needs no
project. Library paths use slash-separated namespace identifiers.

| Command | Behavior |
| --- | --- |
| `cicada lib list` | List available embedded, project, and user libraries with their resolution kinds. Includes duplicate paths; does not change pins. |
| `cicada lib show PATH` | Print the resolved manifest, declarations, audio paths, SHA-256 hash, and resolution directory. Does not change pins. |
| `cicada lib new PATH [--dir DIR]` | Create an edition-2 manifest and starter source in the user library. `--dir` selects a directory while keeping the library path. Absolute or dot-prefixed `PATH` selects a directory and uses its final name. Refuses existing destinations and the `std` namespace. |
| `cicada lib update [PATH]` | Accept current bytes and resolution kind for one imported library, or all imports when omitted. Prints old/new pins; removes unused pins when updating all. |
| `cicada lib vendor` | Verify pins, stage and verify imported user libraries in project `lib/`, and publish project pins. Includes transitive imports; refuses different existing libraries. |

`CICADA_LIBRARY` overrides the default user config directory's `cicada/lib`
folder. Library identity uses hashes; remote fetching and version requirements
are not supported. See [Managing libraries](manual/libraries.md) for examples
and pinning behavior.

## Save As

`cicada save-as SCORE TARGET` copies the score, project sources, audio,
retained takes, history, and imported libraries. It automatically vendors user
and project libraries and writes target pins before publishing the score.
Dependencies with different content and existing target scores are refused.
Studio Save As uses the same operation.

`cicada bundle SCORE OUTPUT.zip` creates a portable ZIP containing the Save As
copy and a `cicada-bundle.json` inventory of file hashes and bundled library
identities. It refuses an existing output. Retained takes and recovery files
are included and may contain unpublished work; see [Managing libraries](manual/libraries.md)
for their portability limits. After extraction, run
`cicada bundle --restore-history main.cicada` to attach inventoried recovery
versions without overwriting different files.

## Inspect a musical moment

`cicada explain SCORE PATH @bar[.beat[.step]]` reports the parameter's default,
preset and track overrides, inherited scene setting, and active song automation.
The computed value includes the automation lane once it reaches its first point;
the lane holds its last value and takes precedence over later scene settings.
Positions use 4/4: bars start at 1, and beat and sixteenth values are 1–4.

```sh
cicada explain examples/songs/neon-causeway.cicada bass.cutoff @15
cicada explain examples/songs/neon-causeway.cicada bass.cutoff @17
```

The first command inspects the build; the second reaches its 2200 Hz target.
Reported automation values are float32 control targets; audio smoothing can lag
the target. Named-placement arrangements support parameter inspection within
their whole-bar export span; their live scene definitions do not contribute
settings to the arrangement.
