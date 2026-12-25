# WAM2 instruments

Export a score as a Web Audio Modules 2 instrument, then load its `index.js`
in a WAM2 host:

```sh
cicada check --profile wam2 --midi-track bass examples/live-intensity.cicada
make build-wam2
cicada wam2 examples/live-intensity.cicada -o build/live-wam --midi-track bass
python3 -m http.server 8000 --directory build/live-wam
```

Open `http://localhost:8000/host.html` to try the instrument. This small host
uses the [official WAM SDK host example](https://github.com/webaudiomodules/sdk/tree/main/host)
with instrument output wiring. A host initializes its WAM group and imports
the plugin as follows:

```js
const { initializeWamHost } = await import('./live-wam/sdk.js');
const audioContext = new AudioContext();
const [groupId] = await initializeWamHost(audioContext);
const { default: Plugin } = await import('./live-wam/index.js');
const instrument = await Plugin.createInstance(groupId, audioContext);
instrument.audioNode.connect(audioContext.destination);
mount.append(await instrument.createGui());
```

The export includes the existing Cicada kernel, compiled score images for
44.1, 48, and 96 kHz, the GUI, and the official WAM SDK 0.0.12. The plugin
needs no score compiler, Studio server, or network connection after download.
`make build-wam2` downloads the SDK; `--kernel` and `--sdk` accept local build
artifacts. Export writes a new directory and refuses to replace an existing one.

Every `live` macro becomes a float `WamParameterInfo` with its score name as
the parameter ID, range 0–1, and the declared default. Changes through
`setParameterValues` or `wam-automation` use the score's smoothing duration.
Automation and MIDI events take effect at their scheduled audio sample.
The GUI refreshes its controls after host automation or state restoration.

`getState` returns JSON containing the score identity, macro values, tempo,
and playback switch. Pass that object to `setState` or `createInstance` to
restore the instrument. Restoration clears pending events and held notes,
restores macros immediately, and restarts score playback from the beginning
when requested. A state from a different compiled score is rejected. The
immutable instrument and assets stay in the exported package.

MIDI note on/off, zero-velocity note on, and controllers 120/123 are supported.
All MIDI channels play the selected track; melodic identities distinguish
channels and pitches. Piano input accepts notes 21–108; drums use the engine's
General MIDI drum notes. `--midi-track` selects a track; the default is the
first track supporting live notes. Graph polyphony and audio clip tracks
cannot be MIDI targets. The descriptor does not advertise MPE, MIDI output,
OSC, or sysex. Pitch bend, sustain, and other controllers are currently ignored.

`wam-transport` controls playback and tempo. Host timeline seeking is not
implemented. MIDI can play the instrument while score playback is stopped.
Destroy the GUI with `destroyGui(gui)` and the audio node with
`audioNode.destroy()` when the host unloads the instrument.

Run `make test-wam2` for packaging and worklet checks. Run
`go test -tags browser ./cmd/cicada -run '^TestBrowserWAM2$' -count=1`
for Chrome verification with the SDK reference host.

## Check the export limits

A portable WAM2 image holds at most 16 tracks, 32 allocated voices and 2 MiB, and it
cannot carry a `master` insert. The default `cicada check` applies the desktop
limits of 64 tracks and 256 voices, so a score can pass it and still be refused
by `cicada wam2`, whose error names the limit but not the tracks that use it.

Run `cicada check --profile wam2` with the same score and MIDI selection
you plan to export. It checks the images at 44.1, 48 and 96 kHz and the
MIDI input without writing a plugin or requiring an SDK or kernel file.
Add `--json` to read the image sizes and selected track in `wam2_profile`.

To see how many voices each track reserves, use `--profile browser`. The
browser can also load band images that the WAM2 exporter cannot use.

```text
$ cicada check --profile browser band.cicada
band.cicada
  browser profile: 4 of 16 tracks, 15 of 32 voices reserved, image 2674 of 2097152 bytes
    track  kind              voices
    lead   acid                   1
    vibes  model_vibraphone       4
    harp   harp                   4
    drums  drums                  6
```

A poly graph instrument reserves four voices when a pattern with a chord step
is assigned to one of its tracks, and eight otherwise. A keyboard patch or piano
track reserves its `voices` setting, eight by default. The starter that
`cicada new` writes reserves 22 of the 32 voices: 6 for the drums and 8 each for
the FM bass and the chords. Set `voices = 2` on a bass track that never plays
chords to leave room for more tracks.

When the image is over its 2 MiB limit, the encoder returns no image to
measure. The report then gives the audio the image holds, at 4 bytes per sample
per channel, as `image at least N of 2097152 bytes`, and suggests shortening or
removing audio assets and samples.
