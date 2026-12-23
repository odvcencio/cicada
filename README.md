# Cicada

Cicada is a music language and workstation. A score describes tracks, patterns,
scenes, and a song. New projects use source edition 2.

## Quick start

Build Cicada and its GoSX workstation, then create and check a project.
The realtime core uses Go 1.25; the workstation module pins Go 1.27.3 and
GoSX 0.57.5. Go downloads its pinned toolchain when needed.

```sh
make build
./build/cicada new night-circuit
cd night-circuit
../build/cicada fmt --check
../build/cicada check
```

The starter score has drums, an FM bass line, chords, and two scenes; the
second scene drops the drums. Open it in Studio:

```sh
../build/cicada studio main.cicada --audio null
```

The null backend lets you use Studio transport and meters without opening an
audio device. For WAV output, render the score:

```sh
../build/cicada render main.cicada -o mix.wav --bars 8
```

Studio uses GoSX components, server actions, managed navigation, and the GoSX
score editor. Live meters, keyboard/MIDI input, note takes, and capture status
run as GoSX Go/WASM engines. HTML forms also work with JavaScript disabled.
`make build-workstation-release` builds the
production framework runtime with TinyGo. See [workstation architecture](workstation/README.md).

For command-line rendering alone, `make build-core` needs no workstation build.
With a native C compiler, `make build` includes the [plugin worker](docs/manual/exporting.md#freeze-a-clap-or-vst3-plugin).
Use CLAP and VST3 on Linux, Windows and macOS, or Audio Units on macOS.
Run `build/cicada plugin list` to find installed plugins, or open **Device**
in Studio to preview and freeze a track. [WSL can also host Windows plugins](docs/manual/exporting.md#run-windows-plugins-from-wsl).

## Work with an agent in Studio

With Studio open, start the agent's MCP server with the command
`cicada mcp --root /path/to/night-circuit`. The agent can inspect the open
song, preview edits, save through Studio's Undo history and control playback.
It finds the window by score under the same user profile.

An agent with shell access can call the same tools directly. From the
`night-circuit` folder, try these commands in a second terminal.

```sh
../build/cicada mcp --call studio_status
../build/cicada mcp --call studio_transport '{"action":"play"}'
../build/cicada mcp --call studio_transport '{"action":"stop"}'
```

See [the agent guide](docs/manual/agents.md#the-mcp-server) for the server
configuration, edit preconditions and playback commands. Try
[Tide](examples/detail/tide.cicada) to [morph two bass presets](docs/manual/next-level.md#morph-between-two-instrument-presets)
and record the knob with `studio_sound`. The same performance can drive
[hosted plugin controls](docs/manual/studio.md#hosted-plugin-macros).

## Audio

Cicada's example scores render to byte-identical PCM24 across its native amd64
and arm64 kernels and its TinyGo WASM kernel. CI enforces this with the
**PCM24 parity (amd64, arm64, WASM)** gate on GitHub-hosted runners. It renders every
`examples/*.cicada` arrangement at 44.1 and 48 kHz, including a three-second
tail, and compares every undithered stereo PCM24 byte across all three targets.
The gate also requires zero WASM render allocations or memory growth. Run
`make test-parity` locally to compare the native and WASM kernels; CI supplies
the amd64 PCM reference to the native arm64 run.

`cicada play` and Studio use Tymbal by default: Core Audio on macOS, WASAPI
shared mode on Windows, and ALSA on Linux. Cicada reports device errors and does
not switch engines silently. Use `--audio oto` to select Oto explicitly, or
`--audio null` for real-time transport without an output device.
`CICADA_AUDIO` selects a backend when `--audio` is omitted. Tymbal supports
native recording on macOS, Windows, and Linux. On macOS, enable input and
apply the Audio settings to allow microphone access. Playback remains
available when microphone permission is missing; recording requires access.

## Learn Cicada

- [User manual](docs/manual/README.md) — write scores, use Studio, and export
  audio.
- [Language specification](docs/spec/README.md) — edition 1 and 2 syntax,
  defaults, diagnostics, and supported language extensions.
- [Examples](examples/) — complete Cicada scores, including
  [first song](examples/first-song/main.cicada), the project `cicada new`
  creates, and [circuit kit](examples/circuit-kit.cicada).
- [Demo songs](examples/songs/README.md) — three complete arrangements with
  composition notes, editing exercises, and full render commands.

Run `cicada help` for the command list or `cicada help COMMAND` for usage and
flags.

## License

MIT. See [LICENSE](LICENSE).
