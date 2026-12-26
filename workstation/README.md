# Cicada's GoSX workstation

Studio is a GoSX server application. Tymbal opens native audio devices; Cicada's
allocation-free kernel renders their buffers. The workstation handles the score
editor, session, pattern grid, pad sampler, generator, live performance, mixer, takes,
history, audio settings, and export.
It does not put a web framework inside the realtime callback.

Session records full songs or punch ranges, retains up to eight looped passes,
and offers waveform phrase selection with gain, timing, fades, and crossfades.
Audio settings include a residual recording timing correction. Mixer provides
ordered track effects and an EQ/compressor/de-esser vocal chain. Session also
edits continuous automation points by pointer, touch, keyboard, or unit-aware
fields; saved changes use the same source revision and Undo history.

In **Clip**, choose **Generate pattern** to open Pattern Machine. Select an
instrument for a circular arpeggio or a drum track for a breakbeat, then pick
one, two, or four bars and adjust density and motion. **Update preview** shows
the resulting steps; **New variation** changes the seed. With playback and
recording stopped, **Loop part** auditions the idea using the selected sound
without saving it. **Keep pattern** creates an ordinary editable pattern; it
does not replace the song. If a scene was selected, you can explicitly assign
the pattern to that scene while keeping it. One Undo removes the new pattern
and assignment together. The generator uses the project's key and scale;
the minor-key dominant deliberately includes its raised third. It generates
one track at a time rather than a complete multi-track arrangement.

The single-window Studio shell uses **Space** for play/pause and **Home** to
return to the start. **Cmd+S** saves the score on Mac; **Cmd+Z** and
**Cmd+Shift+Z** undo and redo saved edits when focus is outside a text field.
Text fields keep their own editing history. Use **Cmd+Shift+R** (or **F9**) to
record the selected vocal track or finish its active take. Windows and Linux
use **Ctrl** for these shortcuts. In Session, **F1–F8** launch the corresponding
scene from the launch matrix. The Shortcuts dialog lists available commands.

On Mac, choose the microphone and output in **Audio**, select **Enable input**,
and apply the settings before recording. macOS requests microphone permission
at that point. If it was denied, allow Cicada Studio in **System Settings →
Privacy & Security → Microphone** and reopen the app. Device settings unlock
after playback or capture stops; timing readouts update while Audio is open.

## Framework conventions

The implementation was checked against GoSX 0.57.5 source and compiler tests,
rather than assuming that examples on `main` are supported by the pinned version.

- Author strict components in `app/ui/components.gsx`, with same-file props,
  scalar fields, slots, and boolean conditions. Generated Go is a projection.
  `go generate ./...` transpiles components, includes their stylesheet, and
  builds the content-addressed Go/WASM engine module. Generation is part of the
  GoSX build hook and CI checks that checked-in projections remain reproducible.
  The shared UI module has a working size limit (see "UI engine size"). Keep
  host compiler and storage dependencies out of it: sampler controls use
  `host/padsampler/protocol`, and position controls use `musictime` for exact
  tick conversion. Send requests with `nativeRequest`
  (`engine/native_request.go`), not `net/http`.
- Use GoSX's programmatic `server.Page` API for this private, single-score
  workspace. Navigation changes the selected panel without a client router.
  The framework handles history, managed forms, runtime loading, and disposal.
- Mutations are typed GoSX server actions behind encrypted cookie sessions and
  CSRF protection. Native forms use POST-redirect-GET. The registered GoSX
  workspace engine serializes enhanced edits and applies the canonical response
  through GoSX's `vm.ReconcileTrees` and framework DOM patch receiver, without
  a document fetch or navigation. Every source mutation carries a disk revision;
  Cicada's existing CST patchers remain authoritative.
- The `/studio` shell is split into update regions: wrappers with an id, a
  content digest and the revision they were rendered at. Piano-roll cells,
  Undo and Redo go through the shell engine's serial edit queue: the cell or
  button paints pending at once, and the action response carries HTML only
  for the visible regions whose digest changed. Hidden regions are marked
  stale and read again from `GET /__studio/regions` when they open or the
  queue is idle. A region's revision fields advance only when the server
  rendered it at the new revision, so a stale region's write is refused.
  Other forms keep GoSX's managed navigation, which refreshes every region.
  A submit from a stale region is held while its region is read. It goes out
  by itself only when the read returns the revision of the tab's own writes
  and the form would send what it showed; after another client's change the
  user sees the refreshed panel and a notice, and submits again. Forms that act
  on an item by its position (a song block, a contour point, a played note, a
  gesture point, a shared lane) carry `target_key`, and an action refuses a
  key that no longer names the item at that position.
- Routine edits must preserve page and nested-grid scroll, focus, selection,
  expanded controls, unrelated unsaved fields, and mounted audio/input engines.
  Same-panel selection uses a workspace projection and replaces only the deep
  link in browser history. A save conflict stops queued writes and retains the
  draft; refreshing saved state is an explicit recovery action. A failed UI
  projection after a successful save must never blindly repeat the mutation.
  Focus does not make a clean field an unsaved draft: canonical Undo/Redo must
  update clean values in place. The Score editor receives its own input event
  when canonical text changes, retaining its mount and true unsaved edits.
  Its clean baseline follows the editor's own whitespace-only-line normalization;
  the exact canonical source remains separate so Undo still preserves file bytes.
  New editing features must pass the browser continuity check as well as source
  persistence, validation, and Undo checks.
- Arrangement blocks, the piano roll, drum lanes, step dynamics, range edits,
  pattern variations, and project metadata use server-rendered GoSX controls
  and these same actions. Step numbers are one-based in the UI and lowered once
  at the action boundary. Phrase uses expand inside the edited pattern rather
  than modifying a shared definition. Variations preserve current MIDI pitches
  and drop explicit slot placement; scene assignment allocates a free slot.
  Copy/reverse/rotate/transpose/clear and resize are atomic source edits with one
  Undo entry. No additional application JavaScript is required.
- Export delivery uses GoSX live text and attribute bindings for progress,
  measurements, button availability, and the completed WAV link. Rendering
  carries the displayed revision; an opaque job ID can select only the current
  finished artifact. The server streams it privately without exposing a client
  filesystem selector, placing audio in public/, or limiting it to JSON size.
- The GoSX editor supplies the code surface, gutter, keyboard behavior, form
  submission, and initial parser-derived highlighting. Parser byte offsets are
  mapped to UTF-16 in one pass. Invalid enhanced submissions retain the draft;
  native submissions store a bounded, session-owned draft with a small receipt.
- Transport and export use GoSX live bindings. Output meters use a registered
  GoSX Go/WASM engine and reactive signals. Each mount owns its watcher and
  polling context; disposal cancels both. Meter code never produces audio.
- Live keyboard, pointer, and explicitly permitted Web MIDI input run in a
  registered GoSX Go/WASM engine. MIDI curves come from the domain parameter
  registry. Ordered mount leases release owned notes on blur or disposal and
  reject late commands; releasing one mount cannot stop another's held pitch.
  Session-owned note previews require explicit commit and retain revision
  conflicts. Native sample audition stays a private, no-store WAV stream,
  rendered by the existing sample voice. GoSX disposal stops its media element.
  Bend, pressure and timbre retain per-note identity through live polyphonic
  playing, sustain, take checkpoints and played-timing edits. MIDI 1 input
  follows RPN bend ranges and MPE zones; a manual zone selector supports
  controllers without setup messages. Controller sends batch between gates,
  while raw recordings retain every received snapshot.
  Live performance controls retain their engine mount across workspace edits;
  launch forms and retained-note previews receive canonical projections beside
  it. Takes projects its forms while keeping mounted media and capture polling.
  Confirmed workspace edits advance the live concurrency token without releasing
  held notes.
- Native capture forms work without browser scripting. A GoSX engine polls a
  compact capture projection for count-in, durable frames, and incomplete-input
  status. It never transfers PCM or retained source candidates in polling data.
- GoSX managed/native forms create edition-2 audio tracks, edit clip regions,
  gain and fades, and place clips in scenes. Source edits preserve comments and
  check revisions before committing. The native host verifies short assets
  into bounded immutable PCM and streams long audio clips through a bounded
  cache. Reader work stays outside the callback. Prepared stereo voices join the
  sequencer and existing mixer/effects; Tymbal owns output. The same prepared
  voices supply offline WAV/stems renders. No PCM enters the GoSX asset bundle.
- Use `gosx build --prod` from the pinned module for production runtimes and
  content hashes. Scene3D, video, payments, and relay are excluded. Keep scores,
  recordings, and secrets outside `public/` and the deployment bundle.
- Mark workspace responses `no-store`. During GoSX static export, start a
  private readiness page without a score or audio service. Export cannot bake
  session tokens, devices, project source, or recordings into shared HTML.
- Package the GoSX runtime beside the executable, and locate it at runtime.
  No source-checkout path is built into the installed workstation. The desktop
  host and workstation pin their GoSX dependencies independently.

The native process starts the workstation with an ephemeral loopback service
origin and a per-launch credential. The browser talks to GoSX; the workstation
alone can call the private domain service. Parent EOF ends the workstation.
GoSX sessions, request limits, and loopback host checks apply before actions.

## Audio and compatibility boundaries

Tymbal is the default on macOS (Core Audio), Windows (WASAPI), and Linux (ALSA). `--audio null` permits
device-free transport testing; it is not hardware qualification. The existing
explicit Oto fallback remains available. The pinned Core Audio driver supports
native input and output selection, timing, and thread priority. Microphone
recording requires permission and a usable input device; the Audio panel
disables recording controls when the selected backend cannot open an input
stream. Device-free checks do not qualify physical-device recording.

The native service saves audio preferences per backend in the computer's app
data. Desktop `--data-dir` isolates this setup along with the host state;
`CICADA_AUDIO_SETTINGS_DIR` selects the CLI's settings folder. Restoring a
setup never starts transport or capture, and monitoring starts muted. A save
failure is returned to the form instead of acknowledging an unsaved change.

GoSX (pinned in `go.mod`) provides canvas, fetch, signals, Go/WASM, and the `game/audio/worklet`
(`gosx-wasm-audio`) processor and `game/audio/host` browser AudioWorklet host.
Studio is pure GoSX (`0` application JS files, keeping only the 80-line
pre-WASM watchdog `studio-startup.js`) and uses the supported
`enginewasm.Register` API rather than automatic `//gosx:engine` discovery. Studio
mounts GoSX's `worklet.Handler()` at `/_gosx/audio/` alongside the typed
`StudioAudioBackend()` descriptor (`gosx_audio_*` reactor ABI) while keeping the
root `go.mod` free of GoSX. GoSX's sample audio player does not replace Tymbal or
Cicada's audio kernel.

Legacy `host/web/` browser audio/MIDI adapters remain intact for portable-host
qualification. Both Studio's public GoSX server and its private production domain
service exclude the old `studio-*.js` application, WebSocket audio bridge,
kernel WASM, and browser capture adapters. The explicit core `--service` mode
supports the existing host qualification fixtures. Browser AudioWorklet input is
not an alternate production recording path: recording uses Tymbal's selected
native input. Web MIDI is explicitly feature-detected inside the unrestricted
Go/WASM engine; no nonexistent framework MIDI capability is declared.

The **Collaborate** panel shares a score draft over a GoSX hub. The desktop's
one-use startup URL restores the local owner, including after browser cookie
loss. Other sessions start as viewers. The owner can
create single-use editor or viewer invitation codes that expire after 15 minutes.
The server checks roles on every score operation, save, and workspace action.
Presence shows each connected editor's role and cursor line. **Undo my edit**
and **Redo my edit** affect that editor's operations and preserve other users'
insertions and deletions.

Disconnected editors keep their text, pending operations, and undo history in
private tab storage and merge on reconnect. Studio stores the shared draft in a
private `.collaboration` file beside the score, including invalid drafts. **Save
shared score** validates the current synchronized draft and checks the disk
revision before changing the score. File changes from another editor produce a
conflict and retain the shared draft. Compare the current saved score and shared
draft in the conflict panel. Edit the shared draft to combine changes, then save
again. If you intend to replace the current score, select **I reviewed both
versions — save shared draft**. Another change to either version requires a
fresh comparison. Older drafts without complete revision information also
require review. If storing edits fails, **Retry sync** resends the retained
operations. Access remains loopback-only. Desktop
membership and private note performances persist in the local profile across
restarts; checkpoint recovery opens a review copy and keeps the score unchanged.
Applied and dismissed performances remain available in Live's history.
Shared draft history is bounded to
20,000 operations and 8 MiB of inserted text; automatic compaction is not yet
available. Run `make test-collaboration` for the seeded convergence, offline
PCM24, role, undo, and reconnect checks, and `make test-studio-collaboration`
against a disposable Studio for browser interaction checks.

Optional CMS, admin, payments, and simulation packages are not dependencies of
this editor. GoSX's `engine/wasm` package still imports its Scene3D package
(`gosx/scene`), so the UI engine links Scene3D's initialization without using
it; `make engine-size-report` shows the cost.

## UI engine size

Every Studio surface shares one Go WebAssembly module, built by `go generate`
from `engine/` with the build tags in `internal/enginebuild` (`Tags`; GoSX's
`gosx_runtime_core` leaves out its canvas-board adapter and the image decoders
it imports). The generator fails when the file is larger than the working
limit in `internal/enginebuild` (`MaxBytes`). To see what fills it:

```sh
make engine-size-report   # or: cd workstation && go run ./internal/enginesize
```

The report builds the engine with the generator's exact command, then once
more without `-s` (to keep function names) and with `-dumpdep` (the linker's
reason for keeping each symbol). It prints, and writes to
`workstation/build/engine-size.json`:

- the shipped size, raw and compressed (gzip level 9, Brotli quality 11), and
  the headroom under the limit;
- the file's sections: `code` is compiled functions, `data` is everything the
  program reads from memory;
- the data section split into read-only data (type descriptors, strings,
  tables), the pclntab (function names and tables for stack traces and the
  garbage collector), the PC-to-function lookup table (`findfunctab`), and
  initialized variables. A js/wasm function occupies 64 KiB of program
  counters, so each function adds up to 320 bytes to the lookup table on top
  of its code: removing functions saves more than their code;
- bytes per Go package and per module. Code bytes are exact. Type and other
  data come from the package archives' symbol sizes (`go tool nm`) for the
  symbols the linker kept. The pclntab column counts each function's name
  exactly and shares the rest by code size, and the lookup column shares the
  lookup table by function count, so both are estimates;
- for the largest packages, the linker's first path to them from the program's
  roots, one line per package boundary. A path through `init` or `inittask`
  means the package is kept by package initialization, not by a call Studio
  makes;
- two floors built the same way: an empty `main` (the Go runtime alone) and a
  `main` that registers one no-op GoSX engine.

`ENGINE_SIZE_ARGS='-overlay file.json'` (or `-modfile file.mod`, for a
modified copy of a dependency) measures a change without editing the
checkout; `-wasm file` also keeps the shipped engine file. A pull request that changes the engine shows the report's top lines
before and after; a new import that adds more than 64 KiB needs its line.

## Checks

```sh
make test-workstation
make build-workstation-release
```

The browser continuity gate runs against a disposable, marked score. It refuses
to edit an ordinary user score. With Playwright and Chrome available:

```sh
node workstation/browser/continuity.test.cts --write-fixture /tmp/cicada-continuity.cicada
./build/cicada studio /tmp/cicada-continuity.cicada --audio null --listen 127.0.0.1:8190
# In another terminal:
CICADA_STUDIO_URL=http://127.0.0.1:8190 make test-studio-continuity
```

Use CICADA_PLAYWRIGHT_MODULE for an existing Playwright package or require
anchor, and CICADA_CHROME_PATH for an installed Chrome. On Windows, keep the
disposable score on NTFS so the native atomic-save contract is available. The
gate checks Select versus Draw, serialized rapid edits, Undo, validation and
conflict recovery, scroll and draft continuity, playback, mounted meters, Live
note leases and take review, and Score saves and canonical Undo.

Piano-roll interaction follows established DAW conventions: Select is the
default, Draw is explicit, B toggles tools, and keyboard edits use the existing
atomic source commands and Undo history. A selected-step draft stays associated
with that step when the inspector changes. Short patterns fill the available
grid width; wider screens keep note controls beside the grid, with a stacked
layout on smaller screens. See the official
[Ableton MIDI editing manual](https://www.ableton.com/en/live-manual/12/editing-midi/)
and [Bitwig note-event manual](https://www.bitwig.com/userguide/latest/working_with_note_events/).

Core tests still run from the root module; workstation and desktop tests run
from their separate modules. The CI workstation job checks generation, races,
vet, a production build, Windows cross-compilation, and this browser continuity
gate with pinned Playwright and Chrome. Kernel WASM and golden
audio gates remain in the core jobs.

## Primary sources

- [GoSX architecture and production API](https://github.com/odvcencio/gosx/blob/v0.57.5/README.md)
- [Strict component checker](https://github.com/odvcencio/gosx/tree/v0.57.5/strictcheck)
- [Server actions](https://github.com/odvcencio/gosx/tree/v0.57.5/action)
- [Sessions and CSRF](https://github.com/odvcencio/gosx/tree/v0.57.5/session)
- [Engine registration and lifecycle](https://github.com/odvcencio/gosx/tree/v0.57.5/engine/wasm)
- [Build and private static-export handling](https://github.com/odvcencio/gosx/tree/v0.57.5/cmd/gosx)
- [GoSX editor](https://github.com/odvcencio/gosx/tree/main/editor)
- [Tymbal platform backends](https://github.com/odvcencio/tymbal/tree/23968cefb0c6)
