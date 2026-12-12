# Cicada User Manual

This manual takes you from your first score to editing, arranging, and exporting
music in Cicada. You write a score as text, then use Studio's grids and
arrangement views to edit the same source.

The [Cicada Language Specification](../spec/README.md) documents source
editions 1 and 2, with edition 2 used by new projects.

For game integration, see [Game Director and the Go/JS SDKs](game-director.md) and, for GoSX games, [Use a score in a GoSX game](gosx-game.md).

## Start here

### Install and hear a score

On Mac, a packaged **Cicada Studio.app** includes the engine and interface.
See [Cicada Studio on Mac](macos.md) for opening projects, audio setup, microphone
permission, recording, and Command-key shortcuts.

Cicada requires Go 1.25 or newer and `make`. Clone the public repository and
build the command-line tool and the Studio workstation:

```sh
git clone https://github.com/odvcencio/cicada.git
cd cicada
make build
./build/cicada validate examples/first-song/main.cicada
./build/cicada play examples/first-song/main.cicada
```

`make build` writes `build/cicada`, `build/cicada-workstation`, and the
workstation's browser files in `build/workstation`. `cicada studio` starts the
workstation, so it looks for `cicada-workstation` next to `cicada` and then on
your `PATH`. If you move `cicada`, move those three together. The workstation
module pins Go 1.27.3, which Go downloads when it needs it. To build only the
command-line tool, run `make build-core`.

`play` opens the system audio device and loops the score. Press Ctrl-C to stop.
If you want a file instead, `render` writes a WAV without opening an audio
device; see [Exporting](exporting.md).

### Start a project

`new` makes a directory with a manifest and `main.cicada`. From the repository
root, run:

```sh
./build/cicada new night-circuit
cd night-circuit
../build/cicada check
../build/cicada studio main.cicada
```

The starter plays three tracks: drums, an FM bass line, and chords on the
poly keys patch. Its second scene, `break`, stops the drums, so the song has
two parts. The bass and chords use built-in keyboard patches, which `play`,
Studio and `render` run natively. A browser page needs the separate keyboard
module for them: the portable AudioWorklet and WAM host use the module built
with `make build-keys-wasm`, and the [browser demo](browser-demo.md) runs only
the core kernel, which refuses them (see
[Electronic keyboards](keys.md#native-and-browser-playback)).

The manifest selects edition 2, so `main.cicada` does not need an edition
header. A loose score without a manifest still defaults to edition 1. Run
`cicada fix score.cicada` to migrate legacy spellings; if other edition-1
scores share the project folder, use `cicada fix --all` to migrate them
together.

## Manual chapters

- [Cicada Studio on Mac](macos.md) — use the native app, files, CoreAudio devices,
  recording, and Mac shortcuts.
- [Writing music](writing-music.md) — build a score from tracks, patterns,
  pitches, drum rows, scenes, and songs.
- [Composing a complete song](composing-songs.md) — develop a loop into a form,
  voice chords, align grids, shape transitions, and study three demo songs.
- [MIDI effects on a pattern](midi-fx.md) — add a scale lock, a chord maker,
  an arpeggiator or a strum to a note pattern.
- [Wavetable and granular voices](wavetable-granular.md) — play the two
  built-in voices for pads, leads and evolving bass, with every setting.
- [Studio](studio.md) — edit source and grids, launch scenes, arrange the song,
  and inspect edit history.
- [Modeled percussion](modeled-percussion.md) — play struck bars, drums and
  plates, and work the vibraphone's damper pedal.
- [Pad sampler](sampler.md) — chop samples, play sixteen pads, apply effects,
  record performances, and resample them into Session.
- [Editors and notation tools](editors.md) — use the LSP, VS Code extension,
  formatter, quick fixes, highlighting, and symbol lookup.
- [Managing libraries](libraries.md) — create, inspect, pin, and vendor reusable
  declarations and audio; copy projects with Save As.
- [Exporting](exporting.md) — render WAV, stems, and MIDI.
- [Audition](audition.md) — check what a score sounds like: heard key, chords,
  per-track level, brightness, decay and rhythm, with images.
- [Writing in a style](styles.md) — find a style or technique card, start from
  its starter, audition against its mix target, and read the rules behind the
  cards.
- [Reading a score's notes](theory.md) — run `cicada theory` to name every
  rhythm, chord and line, see why each note is there, and repair the notes that
  have no reason.
- [Proving a score](prove.md) — run `cicada prove` to check ten guarantees
  about rhythm, melody and the pitch each note sounds, and read the notes that
  fail.
- [The run log](telemetry.md) — what each command records on this machine, how
  to read it with `cicada log`, and how to turn it off.
- [Audition measures](audition-measures.md) — how audition measures loudness,
  band owners, activity and peaks, its detail fields, limits and cost.
- [Live playback and mixing](next-level.md) — use native audio, host macros, MIDI, and mixer settings.
- [Modulation](modulation.md) — create sources and route them to track controls.
- [Hosting the engine](engine-host.md) — integrate Cicada's Go or TinyGo audio
  engine.
- [Engine scaling measurements](engine-metrics.md) — run synthetic sessions
  and compare CPU and offline render costs between builds.
- [Parameter ranges](parameter-ranges.md) — the allowed range of every voice,
  drum and effect setting, as the diagnostics report it.
- [Troubleshooting](troubleshooting.md) — diagnose notation, editor, playback,
  and export problems.
- [Diagnostic codes](diagnostics.md) — every `CICADA-*` code with its meaning
  and fix.
- [Agents and JSON output](agents.md) — drive Cicada from a program: the JSON
  of `help`, `intents`, `diagnostics`, `check`, `apply` and `render`.
- [Quick start for agents](agent-quickstart.md) — the one page an AI agent
  reads first, which `cicada agents` prints: the loop, a song, the edit
  envelope, refusals and the listening report. `cicada agents reference`
  prints the core reference from the binary's own catalogs.

The manual's `cicada` examples are checked by the real score validator in the
Go test suite. The specification explains the [example checks and
conformance](../spec/semantic-model.md#conformance).
