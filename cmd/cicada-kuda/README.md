# Cicada with Kuda and Shimu

Open the starter score in Studio to hear it, seek through the mix and
download the rendered WAV. The native process compiles the score, schedules
notes, runs the instruments and mixes the result. Studio and the CLI use the
same Kuda renderer. Playback uses the browser's audio player.

## Build and run

From the Cicada root, use Kuda 0.12.0 and sibling checkouts of Kuda and
Shimu. Set `KUDA` to the compiler path and `KUDA_ROOT` to the Kuda checkout
if needed. The manifest resolves Shimu at `../shimu` from the Cicada root.

```sh
make build-kuda
./build/cicada-kuda studio examples/first-song/main.cicada
```

Open [Cicada Studio](http://127.0.0.1:8461/) when the address appears.
Studio takes a snapshot of the score and its linked sources and listens on loopback. Select an
index entry to find its declaration. Supported scores render before the
listener opens. For other scores with valid syntax the viewer shows the
source and explains why playback is unavailable. Stop with Ctrl+C or use
`--port` to choose a port from 1024 through 65535.

## Check or export a score

```sh
./build/cicada-kuda parse examples/first-song/main.cicada --json
./build/cicada-kuda check examples/first-song/main.cicada --json
./build/cicada-kuda render examples/first-song/main.cicada -o build/song.wav --json
./build/cicada-kuda render examples/acid-voice.cicada -o build/part.wav \
  --from 2 --bars 2 --bits 16 --rate 44100 --tail 250ms --dither=false
```

The [native JSON interface](../../docs/manual/agents.md#native-kuda-commands)
uses its own schemas for the supported command set.

- `parse` returns the named syntax tree. JSON version 1 contains `sexpr`
  or a syntax `error`.
- `check` builds the native schedule. JSON version 1 reports `tracks`,
  `bars`, `rate` and `frames` before the tail.
- `render` writes a new WAV and refuses existing paths. Score JSON adds
  `bits` and `bytes` and counts the tail in `frames`. A failed schedule
  reports an `error`. Exit codes 1 and 2 mean processing and usage errors.

Choose 44100, 48000 or 96000 Hz and 16-bit or 24-bit PCM or 32-bit float.
Defaults are 48000 Hz, 24-bit PCM, deterministic dither and a three-second
tail. Use seconds or milliseconds for tails from zero to 60 seconds.
`--from` starts at bar 1 by default. `--bars 0` runs through the song end.
An excerpt processes earlier bars to preserve instrument, limiter and
dither state. The WAV includes the `cica` timing chunk.

Open a project through its entry file or one of its declared parts.
The player reads the nearest `cicada.mod` and assembles the entry first.
`parse` still inspects just the file you pass. Use trusted local projects.
Standard libraries are embedded at build time. Project libraries live
under `lib/`. Imports must match the SHA-256 pins in `cicada.sum`,
including any documented compatible predecessor pins. Rebuild after
changing an embedded library.

The scheduler plays scenes, chains, arrangements, notes, chords, slides,
strums and automation. Graph instruments can use note-relative and song
clocks. For example, `step = 1/8t` at 120 BPM lasts 320 ticks or 8000
frames at 48 kHz. A tied step updates expression each time the chain
repeats. In `examples/grid-expression-chain.cicada`, the bends occur at
frames 14000, 68000, 122000 and 176000. Earlier renders can omit the
later bends because they use a sixteenth-note cutoff.

Studio scores can combine analog, bass, pluck, solo, wind, choir, bowed
strings, brass and percussion tracks with up to eight effect returns.
Play [Starlight Overture](../../examples/songs/starlight-overture.cicada)
to hear nine tracks, including violin and cello sections, French horns
and a three-note choir chord.
Try `./build/cicada-kuda studio examples/songs/silk-and-cedar.cicada`
to hear a solo bend, hand percussion and an automated granular texture.
An omitted pressure row gives wind, choir and solo voices neutral pressure
(0.5). A written zero stays zero.

A schedule holds up to 32 tracks, 128 patterns, 64 scenes, 256 song
entries, 8192 events per track and 131072 prepared controls. Tracks
share a budget of 256 voices, including muted tracks. The compiler
accepts up to 1 MiB of assembled source and 32768 named nodes.
An empty `audio` track is silent until you record a take. The player
rejects clip placements and instruments it cannot play. Run `check`
before exporting.

Studio holds the preview in memory, up to 128 MiB of audio. Larger CLI
exports stream in 65536-frame blocks up to the RIFF size limit. On Windows
Kuda 0.12.0 lacks the socket and positional write support for Studio and
large streaming exports. Use the CLI there for in-memory renders.

## Play a sample pack

Use a trusted project with the score and the matching `packs/` directory
side by side. Keep the relative paths and SHA-256 pins in the score.
For instance, with the [bass demo](../../assets/sampler/demos/bass.cicada)
and its [recordings](../../assets/sampler/README.md) in `demo/`, run

```sh
./build/cicada-kuda check demo/bass.cicada --json
./build/cicada-kuda render demo/bass.cicada -o build/bass.wav
```

The player verifies the manifest, compressed files, decoded WAVs and
sample dimensions before playback. A missing or changed file fails
validation. The checkout includes manifests. Recordings must be
available locally. Use a new output path for each render.

Up to 32 banks share 512 MiB of decoded audio. Each compressed file and
each decoded WAV must fit in 16 MiB. Tracks sharing a bank keep separate
playback positions. Drum lanes can share a voice pool to choke open hats.
Pitched sections support 1–16 players, up to 32 voices, and attack and
release overrides. Each seat keeps its stereo position across slurs.
For performed notes, use `pizzicato`, `spiccato` or `tremolo` to choose
recordings, or `legato` and `staccato` to shape the default recording.
Pressure can blend two held layers. A single layer retains its
velocity-scaled gain.

## Mix tracks

Try `./build/cicada-kuda studio examples/fx/bitcrush.cicada` for a drum
track with a sample-rate and bit-depth reducer. Each track can run up to
eight named inserts in order. Use a distinct name for each stage.

```cicada
fx grit bitcrush { bits = 12 rate = 26.04kHz mix = 50% }
fx wide width { amount = 1.25 bass_mono = 100Hz mono_guard = 2dB }
track pad poly_keys { trim = -3dB insert = grit -> wide stereo = balance }
```

Trim and polarity apply before the inserts. Stereo mode, pan and level
apply afterward. Choose `balance`, `mono` or `dual`. In dual mode, use
`pan_left` and `pan_right` and leave `pan` at zero. Tracks can share effect
declarations. Each track keeps its own filter and sample history.

## Edit a clip

```sh
./build/cicada-kuda inspect circuit-kit.wav
./build/cicada-kuda render circuit-kit.wav build/clip.wav --start 12000 --end 300000 \
  --fade-in 24000 --fade-out 36000 --gain 85 --reverse --json
./build/cicada-kuda studio circuit-kit.wav
```

`inspect` emits version 1 JSON with the rate, channels, bits, frames and
encoding (1 for PCM or 3 for floating point). Input may be up to 64 MiB.
Shimu reads mono and stereo RIFF or RF64, integer PCM at 16, 24 or 32 bits,
and finite 32-bit floats at 8 to 384 kHz. Clip export preserves the rate
and writes stereo 16-bit PCM without dither. Mono supplies both channels.

The start frame is inclusive and the end frame is exclusive. Fades follow
playback order, including when reversed. Overlapping fades take the smaller
gain. Gain ranges from 0 to 200 percent. The defaults select the full clip
at 100 percent gain with no fades or reversal. Studio accepts these options
at startup. **Apply changes** refreshes the waveform, player and export.
**Reset** restores the startup settings. **Export WAV** downloads a copy.

## Build inputs and tests

Run `make test-kuda` to check the grammar, parser, scheduler, instruments,
mixer, clip edits and HTTP routes. The renderer tests use a 440 Hz tone,
silence, impulse responses, known frame counts and independently decoded
RIFF fields. They compare a seek with continuous playback at 44100, 48000
and 96000 Hz.

On Linux, `make test-kuda-scores` builds the CLI with FTLC and Clang. It
renders every tracked song at 48000 Hz as stereo float with a three-second
tail and dither off. It compares every byte, checks RIFF fields and scans
every sample for non-finite values, clipping and unexpected silence.
Both builds must reject negative fixtures and inputs that cannot play
standalone. Agreement establishes reproducibility. The timing and signal
tests above check what the renderer should do.

Have the pinned packs available next to the scores. You can also place
copies of `examples/keys/sampled/` in `build/keys-pinned/` and the sampler
tree in `build/verified-samples/assets/sampler/` with their matching packs.
The test compares local score copies to the tracked files before rendering.
Missing samples fail the test.

Run `make test-kuda-compat` separately to compare selected WAVs and kernels against
hashes from the earlier renderer. A changed hash identifies a difference
to investigate. Check timing against the notation and inspect the signal
before deciding which behavior to keep.

The build converts `notation/cicada.bin` into embedded grammar
tables and selects the required functions from `kernel/internal/kudadsp`
and the sibling Kuda standard library with `cmd/kuda-pack`. The shared
keyboard kernel declares its single-precision intermediates explicitly.
All generated modules stay under `build/`. Only grammar changes require
`make grammar`.
