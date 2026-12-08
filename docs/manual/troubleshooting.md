# Troubleshooting

Start with the command that reports the source location and stable diagnostic:

```sh
cicada check
cicada check main.cicada
cicada validate main.cicada
```

`check` validates all scores under the nearest `cicada.mod`. `validate` checks
one score. Both parse and compile the project; a score can be grammatically
valid but still fail a name, type, unit, range, or engine check.

## Notation errors

Every code, with its meaning and fix, is in [Diagnostic codes](diagnostics.md);
`cicada diagnostics <code>` prints one. The most common:

- **`CICADA-SYNTAX`** — check braces, spelling, separators, and whether the
  construct exists in edition 2; see the [language reference](../spec/README.md).
- **`CICADA-REFERENCE`** — check that a track, pattern, scene, instrument, kit,
  or phrase name exists and is spelled consistently.
- **`CICADA-PARAM`** or **`CICADA-UNIT`** — check the field's range and unit in
  the [edition-1 reference](../spec/edition-1.md). For example, frequency uses
  `Hz` or `kHz` and time uses `ms` or `s`.
- **`CICADA-SCALE-DEGREE`** — degrees 2 and 6 are not part of the `pent` or
  `blues` scale, and degrees 4 and 7 are not part of `majpent`. Use a degree
  the scale has, or choose another scale.
- **`CICADA-SLIDE-REST`** — a slide has no adjacent playable target. Check the
  next cell, pattern loop, and any scene switch that should provide the note.
- **Too many or mismatched steps** — each pitch pattern has 1–64 expanded
  cells; drum rows in a pattern must have equal lengths. A declared `steps`
  value is a check and must match the expanded pattern.
- **`CICADA-SAMPLER-ZONE`** — a note falls outside every zone of its track's
  sampler pack. `cicada check` shows the note's place in the source, its track
  and pattern, and the keys the pack covers. A note that a phrase supplies is
  shown at the `use`, with the phrase's name and the use's transpose. Move the
  note, write it in another octave, change the pattern's `transpose`, or use a
  pack that covers it. The sampler's `root` moves only a pitch written without
  an octave. Without the check, the render stops with engine fault 29.
- **`CICADA-SAMPLER-PACK`** — a pack does not load: its manifest or an audio
  file is missing or damaged, the manifest differs from the `sha256` pin in
  the `sampler` declaration, or the pack cannot play at 44.1, 48 or 96 kHz (the
  message then says `at 96000 Hz`). Build the pack again, or update the pin if
  you changed the pack on purpose. Pack paths are relative to the project
  folder, the one that holds `cicada.mod`.
- **`CICADA-SAMPLER-MEMORY`** — the packs of the score declare more decoded
  audio than the cap allows, so `render`, `stems` and `play` would refuse it.
  Use smaller packs or raise the cap; see the next section.

## Sampler packs use too much memory

- **`sampler packs exceed the native resident PCM cap`** — the packs of a
  `render`, `stems`, `audition`, `play` or Studio session would decode to more
  audio than the cap allows, 1 GiB by default. The message gives the cap and the
  size. It comes before any audio is read. Raise the cap, for example
  `cicada render song.cicada -o song.wav --max-resident-pcm 2GiB`, or
  `cicada studio --max-resident-pcm 2GiB`, or set `CICADA_MAX_RESIDENT_PCM=2GiB`
  where a command cannot take the option, or use smaller packs.
  `cicada check --max-resident-pcm 2GiB` checks against the same cap.
- **`project audio exceeds the 64 MiB resident PCM budget`** — sampler assets
  and clips held in memory together, or the packs and assets of a browser image
  or WAM2 export, pass 64 MiB. A native render does not count packs in this
  budget. For a browser score, use a smaller pack; see
  [instrument packs](../sampler/packs.md#memory-limits).

## Browser export is refused

A score can pass `cicada check` against the desktop limits (64 tracks, 256
voices) and still be refused for a browser image. Run
`cicada check --profile browser` to see which limit it reaches. The report lists
the voices each track reserves.

- **`portable browser/WAM exports support at most 16 tracks and 32 allocated
  voices`** — remove or merge tracks, or lower `voices` on keys tracks and
  sampler packs.
- **`project image exceeds 2 MiB`** or **`project image exceeds limit`** — the
  image stores audio at 4 bytes per sample per channel. Shorten or remove audio
  assets and samples. The report shows the audio as `image at least N of
  2097152 bytes`; the whole image is that size or larger.
- **`prepared master processor must be loaded separately`** — a browser image
  cannot carry a `master` insert. The `bus music` insert takes one compressor and
  no other effect, so put a compressor there and move any other effect to a track
  insert, which processes only that track. A track insert makes the image need
  the processing kernel `cicada-vocals.wasm`; see the
  [mix chain](../audio/mix-chain.md).

## Studio does not start

- **`GoSX workstation executable is missing`** — Studio runs as two programs,
  `cicada` and `cicada-workstation` (`cicada-workstation.exe` on Windows).
  `cicada studio` looks for the workstation next to `cicada`, then on `PATH`.
  `go build ./cmd/cicada` builds only `cicada`. From the repository root, run
  `make build`, then start Studio with `./build/cicada studio main.cicada`;
  both programs are in `build/`. If you move `cicada`, move
  `cicada-workstation` and the `workstation` folder with it, because the
  workstation reads its browser files from that folder. The VS Code extension
  needs the same files, so set `cicada.serverPath` to the absolute path of
  `build/cicada`.

## Studio or editor does not update

- If a source save is rejected, read the status line. Studio validates before
  writing; correct the error or discard the draft.
- If Studio says the file changed on disk, reload the page and combine your
  changes with the external edit before trying again.
- If the LSP does not start, confirm that `cicada lsp` runs in a terminal and
  that your editor launches the correct binary. In VS Code, set
  `cicada.serverPath` when the executable is not on `PATH`.
- When Studio is open beside VS Code, save one editor at a time. Studio and
  the extension exchange changes through the score file.
- Windows Studio needs a filesystem that supports its atomic replacement
  operation. A WSL UNC share can report `ReplaceFileW: The request is not
  supported`; the score remains unchanged. Run Studio inside WSL for that
  checkout, or use a Windows filesystem for a native Windows score.

## No sound or unexpected sound

- On Windows, Linux, and macOS, `cicada play` and Studio use Tymbal by default: WASAPI
  on Windows, ALSA on Linux, and CoreAudio on macOS. If Tymbal cannot open a device, Cicada names it
  and suggests `--audio oto`. On Linux, no ALSA default device or a device held
  by PipeWire or Pulse can cause this error. Use `--audio oto` or set
  `CICADA_AUDIO=oto` to select Oto explicitly. Use `--audio null` for real-time
  transport without an output device. Oto does not support microphone recording.
- On Mac, enable input in Audio and allow Cicada Studio under **System Settings →
  Privacy & Security → Microphone**. If a saved device was disconnected, refresh
  devices and reconnect it or choose a replacement. See the [Mac setup guide](macos.md).
- To check a score without live playback, render a WAV.
- If WSL has no ALSA playback device, use a native Windows build with Tymbal
  and WASAPI to audition the instruments. Keep its editable score on a Windows
  filesystem, as described above.
- If playback continues after an invalid save, Studio or `play` is keeping the
  last valid compiled score. Correct the reported diagnostic and save again.
- If a scene sounds incomplete, check that each track has a compatible
  pattern assignment. A missing track assignment means keep its previous
  pattern; it does not mean stop.
- If a sound is too quiet or clips, inspect track levels and the render summary.
  `--normalize` sets the file's sample peak; it does not balance the mix or
  control perceived loudness.

## Export problems

- A stem export's destination directory must not already exist. Choose a new
  name, then run `verify-stems` on the completed directory.
- When checking a WAV range, pass the same `--from`, `--bars`, and `--tail`
  values to `verify-wav` that you used for `render`. Bar numbers start at 1;
  `--from 1` selects the first bar. The old `--from 0` input still selects bar
  1 and prints a deprecation warning.
- MIDI chance and humanize output is deterministic: the exporter draws each
  pass as playback does, so the file holds the notes and velocities you hear.
  It does not encode a live probability generator.
- If a typed JSON field is rejected, inspect the public schema and field
  catalog using `cicada fields` or the links in
  [Semantic JSON](../spec/semantic-model.md#semantic-json).
