# Cicada with Kuda and Shimu

Open the starter score in Studio to edit it, hear the mix and download
the score or WAV. The native process compiles the score, schedules
notes, runs the instruments and mixes the result. Studio and the CLI use the
same Kuda renderer. The browser can play the mix directly or route it
through Shimu's WebAssembly monitor. Both editors can record up to eight
inputs on one interface. In the score editor you can route each input,
record a loop into take lanes, trim a take or comp a performance. Save the
original WAVs alongside the score to keep every edit reversible.

## Build and run

On Linux x86-64, put the self-hosted Kuda 0.15.1 executable on your
path as `kuda`, or set `KUDA_SEED` to its absolute path. The first build
compiles the pinned Kuda compiler and checks that its second and third
builds match byte for byte. Make caches that compiler under `build/`.

Make reads the compiler, grammar tools and Shimu audio sources from sibling
Git repositories without switching branches. Fetch the branches once if
the pinned revisions are missing.

```sh
git -C ../kuda fetch origin feat/cicada-selfhost feat/cicada-native-kuda
git -C ../shimu fetch origin feat/cicada-shimu-audio
```

The Shimu revision comes from `cmd/cicada-kuda/kuda.toml`. Its local
replacement includes the WAV, FLAC, level meter, playback and Web Audio
modules. Studio uses Kuda's `std.http`. The build compiles Shimu's
playback and recording controls, their two audio worklets and Cicada's
placement controls with
`--target=browser`. It compiles the `shimu.audio.playback` kernel with
`--target=wasm32`. All six assets come from Kuda source. The native
build uses `--embed` for each output, so you can move the executable
without copying browser assets. For local development, set `SHIMU_ROOT` to the
Shimu source directory, `KUDA_ROOT` to the grammar and library sources,
or `KUDA` to an already built compiler. Run these commands from Cicada's root.

```sh
make build-kuda
app="$PWD/build/cicada-kuda"
"$app" new night-circuit
cd night-circuit
"$app" fmt --check
"$app" check
"$app" render -o mix.wav
"$app" measure mix.wav
"$app" studio
```

### Apple silicon (experimental)

Use a native arm64 shell, Python 3, Git, Make and a native Kuda seed
(tested with 0.24.2). Keep the sibling Kuda and Shimu repositories
described above. Kuda also needs commit `2941207e` from its main branch.

```sh
git -C ../kuda fetch origin main
make build-kuda-macos KUDA_SEED="$PWD/../kuda/dist/kuda"
app="$PWD/build/cicada-kuda-macos-arm64"
"$app" new night-circuit
"$app" check night-circuit
"$app" render night-circuit -o night-circuit.wav
"$app" studio night-circuit
```

Open the printed loopback URL and press Play. Use Ctrl+C to stop Studio.
If your seed is on `PATH` as `kuda`, omit `KUDA_SEED`.

`make test-kuda-macos` builds the same executable, creates a project
and checks, renders and measures it. It also runs the drums, keys,
strip and acid compatibility checks plus WAV, playback and engine tests.
Pass the same seed to either target. Both targets bootstrap the
compiler from scratch and compare stages two and three before building
the application.

The Linux compiler pin lacks the macOS sockets and file mapping needed
by Studio. The Mac target uses a Darwin-capable Kuda revision with the
pin's typed checkpoint operations. In temporary copies it selects the
fork-based render path, uses the staged Shimu modules directly and
makes the browser callbacks' result types explicit. It leaves the sibling
checkouts and the other platforms' build outputs untouched.

### Linux ARM64 and Windows

For Linux ARM64, run `make build-kuda-arm64` on the same x86-64 host.
The build runs the grammar and DSP tools locally, then cross-compiles
`build/cicada-kuda-arm64`. The host executable stays at `build/cicada-kuda`.
With QEMU installed, check the target before copying it to an ARM device.

```sh
qemu-aarch64-static ./build/cicada-kuda-arm64 check examples/first-song --json
```

For Windows x64, run `make build-kuda-windows` on the Linux build host.
Copy `build/cicada-kuda-windows-amd64.exe` to Windows. In PowerShell,
start in a directory where you can create a project.

```powershell
$app = ".\cicada-kuda-windows-amd64.exe"
& $app new night-circuit
& $app check .\night-circuit
& $app studio .\night-circuit\main.cicada
```

Windows accepts native separators in command-line paths. Use a full path
such as `C:\Music\night-circuit` or a path relative to the current directory.
Project members still use forward slashes. The Windows runtime uses
write-through file replacement. It can check the parent directory but
cannot flush its metadata as on Linux.

`new` creates an edition 2 project using the bundled First Song score and
the directory name as the title. It refuses existing destinations. Create
each project in a fresh location with one writer. A failed write can leave
a partial directory. Add `--json` for the `cicada.kuda_new.v1` file list.

`parse`, `check`, `render` and `studio` accept a score path, project directory
or `cicada.mod`. Omit the path to use the current directory. Studio and the CLI
read the declared entry, or `main.cicada` when no entry or source is listed.
To explore without creating a project, run
`./build/cicada-kuda studio examples/first-song` from the repository root.

Open [Cicada Studio](http://127.0.0.1:8461/) when the address appears.
Studio listens on loopback. Select an index entry to find its declaration.
Press Play to start rendering. Use `--port` to choose a port from 1024 to
65535. Ctrl+C ends the session.

### Monitor playback

The score timeline shows drum hits and note lengths for each track.
Vertical lines mark bars. The dark area at the end allows notes and effects
to decay. Dense tracks show the highest active pitch in each interval
when drawing every note would exceed the page's 4,096-mark budget.

Click a track lane to seek. The white playhead follows the player across
all tracks, including when you loop a selection. Clicking outside a
selection seeks to its nearest edge. You can also use the player's
keyboard controls. Seeking works before you enable the monitor.

In either the score or clip editor, select **Enable monitor** and press
Play. Drag **Gain** to lower the level or select **Mute** to silence the
output while playback continues. The left and right meters show the
post-gain peak and root mean square (RMS) of a recent audio block.
These monitor controls affect only this page. Exports and measurements
use the track mix before monitor gain and mute.

**Audio buffer** and **Output** show the browser's estimates in milliseconds.
**Underruns** counts gaps reported by the monitor's audio context. A browser
that omits a statistic shows **Unknown**. Use **Measure round trip** in
the recording panel to time the full path.

Kuda generates five browser modules from Shimu's player, recorder and
AudioWorklet bindings and Cicada's placement controls. Gain, mute and metering run in WebAssembly on the
audio thread. Standard playback, the track mixer, range selection and
export also work with scripts disabled.

### Set two headphone mixes

1. Enable the monitor. Open **Headphone mix** and select **Cue A**.
   Set each track from 0 to 100% or mute it. Press **Use cue A** to hear it.
2. Choose **Cue B** and set up the second balance. Switching between
   controls keeps each set of levels and mutes. Apply the mix you want
   to hear, or choose **Use main mix** to return to the system output.
3. To hear both together, use **Choose output** on each cue. Pick two
   different devices, then press **Use both cues**. If output selection
   is unavailable, use one mix at a time on the system output.

Open Studio with `--write` to save both mixes automatically. For
`main.cicada`, Studio stores track levels, mutes and send curves in
`main.cicada.cues`. Wait for **Both cues saved** before leaving the page.
**Reset cue A** or **Reset cue B** restores just that mix to 100% with
no mutes or automation.

Studio also loads saved cues in read-only sessions. Edits in those
sessions last until navigation. Reordering tracks preserves their
mixes. Studio matches the track name, instrument kind and take identity.
New or renamed tracks start at the default level. A shorter score
restores only points within its range. A conflicting file stops the save
and leaves your changes on the page.

Playback starts on the main mix. Choose outputs again after reopening.
Device IDs and permissions stay out of the cue file. Both cues ignore
mixer solos and mutes. Score mutes still apply. Cue changes leave the
score, undo history and exports alone. Studio never sends the live input
to the headphones.

During a punch or loop, the two backing buffers share the recording
clock. During ordinary playback the second stream follows the first
and can drift. Separate devices can add different delays.

### Automate a headphone send

Open **Headphone mixes**, choose **Cue A** or **Cue B** and expand
**Automate cue sends**. Choose a track, enter a project frame and set
**Send (%)**. Press **Set point**. Choose a draft point to replace it
at the same frame or use **Remove point**. **Clear lane** removes all
points for the selected track in this cue.

For example, set the track level to 80%. Add points at frame 0 with 100%
and frame 48,000 with 50%. Over the first second that performer hears
the track fade from 80% to 40%. The other cue keeps its own curve.
Apply the cue to hear changes. Each cue holds up to 128 points per
track and 256 total. The curves follow the project clock through a
selection and recording pre-roll.

### Automate track gain

In **Track gain automation**, enter a project frame and a whole percentage
from 0 to 200. Press **Set point**. Set the same frame again to change it,
or select it and press **Remove point**. Each edit has one undo step.

For a one-second fade down and back up, put
`gain_lane = "0:100 48000:0 96000:100"` inside the track. Use up to
128 points in increasing frame order. The mixer interpolates linearly
on the 48 kHz project clock, including at other render rates. It holds
the nearest value before the first point and after the last. At 100%
the track keeps its existing level. The curve applies after track effects
and follows the score into playback, cue mixes and exports.

### Automate a bus or send

Use **Bus and send automation** to edit a whole bus or just one track's
contribution. The point controls and timing work like track gain. A 50%
send point halves the existing send level. It preserves pre-fader or
post-fader routing. The dry track and other sends keep their own levels.

To automate a named bus, use `bus aux { gain_lane = "0:100 48000:75" }`.
In a track with `send aux = 0.5 pre`, add
`send_lane = "aux 0:0 48000:100"` to fade up that send over one second.
Each send uses its own target name. The two legacy slots use `send_a`
and `send_b`. Add `gain_lane` inside `master` to control the final mix.

### Record fader moves

1. Open an editable track, bus or send. Select a playback range to
   work on a passage. Choose a mode from the table below.
2. For live feedback, return to **Use main mix**, select **Enable monitor**
   and choose **Live monitor** on the fader. Wait for the ready message.
   You can also write moves while listening to the saved mix.
3. Press **Record moves**. Playback starts if paused. Use the slider or
   its adjustment keys. **Stop writing**, pause or seek to end the pass.
4. Review the graph and frame range. **Apply pass** writes the entire
   pass in one undo step. **Discard** leaves the score unchanged.

| Mode | When it writes |
| --- | --- |
| Touch | Hold the fader or an adjustment key. Releasing it returns to the saved lane. Touch again to write a second interval in the same pass. |
| Latch | The first move starts writing. The last level holds until you stop. This is the default. |
| Write | Writing starts immediately at the displayed level, even if you never move the fader. |

**Live monitor** runs fader moves through Studio's native effects at
normal playback speed. It renders up to 1,024 frames at a time, about
21 ms at 48 kHz. Fader changes ramp over 64 input frames. You can
monitor a passage of any length. Audio already queued, effects with
lookahead and your output device all add delay.

You can move the fader while Studio exports a WAV or renders a headphone
mix. Fader moves stay out of the download. On Linux and Windows you can
listen to a selection while a longer WAV downloads. After Play or a seek,
Shimu aims to fetch audio about 53 ms ahead of playback. It then adjusts
the queue between 40 and 64 ms. When a late timer or a slow response
uses 12 ms of that lead, Shimu requests the next block earlier. It
returns to the shorter queue over about two seconds of steady playback.
The saved mix plays until live audio is ready. If the first live block
arrives late, Studio processes up to seven elapsed blocks per request.
The synths and effects keep their history while Shimu catches up.

Only one live stream can run at a time. If another tab takes over,
re-enable **Live monitor**. Use **Stop monitor** to return to the saved
mix. Changing the playback source or starting an audio recording also
stops live monitoring. Monitoring fader moves needs no microphone.

The recorder uses the player's position plus the selection start.
A pass accepts up to 2,048 fader readings. Studio simplifies each interval
separately within one percentage point and keeps its endpoints. All
points outside the written intervals stay in the score. Where needed,
Studio samples the original curve on the adjacent frames and rounds
to whole percentages. An empty lane returns to 100%. If the result
exceeds 128 points, Studio refuses the edit without changing the score.

### Record one or more inputs

1. Open Studio on the loopback address it prints. Expand **Record audio**
   in the score or clip editor. You need a browser with microphone access,
   Web Audio and AudioWorklet support.
2. Choose one audio interface and set **Tracks** to 1 through 8.
   Press **Record** and grant access. Each selected input becomes a mono
   track on the same clock. Studio stops if the browser cannot supply the
   requested channels. The recorder never routes the input to the speakers.
3. Watch the input peak and elapsed time. **Dropped** counts frames
   replaced with silence, including invalid samples. The rate is the
   recording context's sample rate. Input latency comes from the microphone
   track settings when available.
4. Press **Stop** to review the take or **Cancel** to abandon it.
   Recording ends at five minutes or 16 million samples across all tracks,
   whichever comes first. Eight inputs at 48 kHz allow about 41 seconds.
5. Choose each input to review it and use **Download WAV** to keep a
   local copy. **Discard take** releases the whole group. Open a downloaded
   WAV with `./build/cicada-kuda studio /path/to/input-1.wav`.

### Route inputs to tracks

Open **Input routing**. Each row produces one mono WAV. For example,
choose two tracks and set the sources to input 6 and input 2. The first
track gets input 6, the second gets input 2. The browser must expose
at least six discrete inputs on that interface. **Auto mono** uses the
browser's mono mix. Select a numbered input to isolate that channel.

- **New track** keeps the existing mix. To replace a passage, select an
  unmuted original recording as the destination. The new recording plays
  over it where the two overlap. Use each source and destination once.
- Under **Recorded takes**, expand **Recording input** on an original
  track and choose **Set input** to save a preference in the score. Choosing that destination
  in the recorder recalls the preference. This never changes recorded audio.
- Review the result before placing it. Clear **Replace selected tracks in
  range** to place the whole group as independent tracks instead.

### Measure round-trip latency

Pause playback and choose the audio interface before measuring.

- For a cable, connect the default line output to a line input on that
  interface. Turn off direct monitoring. Expand **Wired loopback**, set
  **Return channel** to the input number (1–8) and choose **Measure wired
  loopback**. Shimu waits for that channel before it sends a probe.
- For an acoustic check, put the microphone near a speaker and choose
  **Measure round trip**.

Both checks play three quiet pulses and discard the input. The delay
includes output, the return path and input. Studio only offers compensation
when all three returns agree. If the reading is unavailable, check the
routing and signal level. Measure again after changing the audio path.

### Place a take on the score

1. Record a take in a playable score. The take stays in the tab until
   you place or download it. Leaving the page discards the preview.
2. Choose a start frame. The field starts at the selection's first frame
   or zero for the full score. **Use playhead** copies the current
   position. At 48 kHz, frame `96000` starts two seconds into the score.
   After a successful measurement you can subtract the displayed delay
   in project frames. Studio never shifts the start automatically.
3. Choose **Place on timeline** for mono or **Place 2 tracks** for a
   pair. Studio sends the group to the local session in routing row
   order. All tracks start at the same frame and share one undo step.
   The review selector only changes which input you hear or download.
   Choose **Solo** to hear a track alone or **Trim & move** to move it.
4. With `--write`, choose **Save to disk** to keep the score and its WAVs.
   Otherwise, download the score and each **Original WAV** to one folder.
   Keep the filenames intact when moving the score.

Each `take` field identifies a mono PCM16 WAV by its SHA-256 digest.
Studio looks for `cicada-take-<digest>.wav` beside the score. It keeps
the original sample rate on disk and resamples during playback. Missing
or changed files prevent playback. Saving never overwrites a different
WAV. Save writes recordings first, so a failed save or a later undo can
leave an unused WAV in the folder.

The session holds up to 64 distinct recordings or 64 MiB, whichever
comes first. This includes takes in history. Save or download the mix
and its source files before reopening Studio to free the session storage.

### Trim or move a recording

1. In **Recorded takes**, open **Trim & move**. Set **Source in** to
   the first frame you want to hear and **Source out** to the first one
   to leave out. The frame numbers refer to the original WAV. On a
   44.1 kHz recording, `4410` to `8820` keeps the second tenth of a second.
2. Set **Timeline start** in 48 kHz project frames. For example, `96000`
   plays the chosen in point two seconds into the score. **Apply trim**
   changes the source range and position in one undo step.
3. To use the playback range instead, choose **Set range** or **Set bars**
   and then **Trim to selection**. This keeps complete source frames in
   the overlap and places them at the start of that overlap.
4. **Restore full WAV** expands an ordinary take at its current position.
   **Undo** restores the previous position and range together. A punch
   remains capped at the number of project frames recorded.

A trim changes the score and waveform. The **Original WAV** download
still includes everything outside the audible range.

### Split and rejoin a recording

Under **Recorded takes**, expand **Split & join**. Enter an absolute
48 kHz project frame inside the take, then press **Split take**. A take
can have up to 32 parts. Use **Set part gain** to change a part from
0% to 200%. Zero silences that part. Match neighboring levels to reveal
**Join at frame**. Each edit can be undone and redone.

The score stores part starts relative to the take. For example,
`clip_parts = "0:100 2400:50"` turns down the recording 50 ms after it
starts. Moving a take moves its parts. The WAV, resampling position,
fades and effects stay continuous. Join boundaries that would fall
outside a new trim before you shorten the take.

For a standalone WAV, apply the desired range, reverse and fades first.
Under **Split clip**, enter the number of frames from the start of
playback and press **Split applied clip**. Set **First** and **Second**
levels, then apply the edit. **Export first** and **Export second** save
`first.wav` and `second.wav`. The full export keeps both parts. Use
**Join parts** at equal levels or use Back and Forward to undo and redo.
The standalone edit lives in the page URL.

For a standalone export, add `split` to the existing `/export.wav` query.
Set `gain` for the first part and `tail` for the second. Omitting `tail`
uses the first gain for both. Add `part=1` or `part=2` to download just
one part. The split offset counts playback frames even with `reverse=1`.

### Punch in a replacement

1. Select the passage with **Set range** or **Set bars**. Leave playback
   at normal speed. Headphones help keep the mix out of the recording.
2. Open **Record audio**. After a successful [round-trip measurement](#measure-round-trip-latency),
   you can select **Use measured delay**. This changes which input frames
   you hear. The punch still starts at the first selected project frame.
3. Set **Pre-roll (s)** to hear up to 10 seconds before the selection,
   in tenths of a second. The default is zero. The lead-in starts no earlier
   than the beginning of the score. A loop plays the lead-in only once.
   The WAV keeps it, and placement skips it.
4. Press **Punch in**. Studio arms the input, plays the selection once and
   stops recording automatically. **Stop** keeps the part recorded so far.
   **Cancel** abandons the take. Studio restores your loop setting.
5. Review the original WAV. It includes the input lead-in and any extra
   audio captured for delay compensation. Check the displayed punch range.
   For mono, choose **Layer with existing tracks** or replace an
   overlapping take and set the crossfade. **Place punch** sends the WAV
   to the local session. A multitrack punch layers new
   tracks unless you chose replacement destinations under **Input routing**.
6. Mute a replacement to hear the earlier performance. The blend happens
   before effects, so a tail can still ring out. **Undo** removes the
   placement in one step.

Studio aligns playback and capture using the browser's clocks. Audition
the result before saving, especially after changing devices. Use
**Trim & move** for a final adjustment.

### Record a loop and choose a pass

1. Select a passage with **Set range** or **Set bars**. Wait for the
   player to load. Under **Record audio**, set the inputs and **Passes**
   (2–8). If you measured the current route, you can use its delay.
2. Choose **Record loop**. Shimu loads the backing passage once and repeats
   it on the capture clock. The progress indicator shows the current pass.
   **Cancel** discards everything. **Stop** keeps complete passes only.
3. Review the continuous WAV for each input. Choose **Place 3 passes**
   for a three-pass take. Each input uses one track and one original WAV.
   Studio selects the last complete pass. With just one complete pass,
   the result is a single punch. The WAV can include lead-in and an
   unfinished pass, even though neither plays in the mix.
4. In **Take lanes**, choose **Use pass** to switch the whole track.
   To borrow a phrase, select the range and press **Comp selection** on
   a different pass. The new section keeps that pass's audio even if you
   later switch the main pass. **Undo** reverses one choice at a time.

The five-minute and 16-million-sample limits include all passes, tracks
and lead-in. Choose a shorter range or fewer passes if the group cannot
fit. For a loop, use the lane controls in place of trimming the full WAV.

### Edit linked recordings together

A multitrack upload links its recordings automatically. Open **Recorded takes**
and expand **Group** on the first member. To create a group manually
or add another track, open **Link recordings** on an independent take.
Link up to eight recordings. **Unlink group** makes them independent again.

- Move the first member to a project frame to shift the whole group by the
  same amount. **Trim group** sets the same source range on each ordinary
  take at the same sample rate. Loop and comp sections have separate controls.
- **Split group** cuts every member at the same 48 kHz project frame.
  That frame must be inside each recording and clear of existing cuts.
  **Set group part gain** changes parts that share both boundaries.
  Use 0% to mute a phrase across all microphones. **Join group at frame**
  removes a shared cut when the levels on its two sides match on each
  recording. The original WAVs stay intact.
- Use **Mute group** or **Unmute group** to change score mutes together.
- For a loop, choose **Use pass on group** to switch all members. Select a
  range and choose **Comp group selection** to borrow a common inactive
  pass. The new sections form a separate group and reuse the original WAVs.

Group edits succeed or fail together. One **Undo** reverses the whole
operation. Each member's own controls still edit that recording alone.

### Comp a performance from several takes

1. Place two recordings over the same passage. Under **Recorded takes**,
   choose **Set aside as alternate** to silence a full take while you
   choose sections. **Return to mix** brings the full take back.
2. Use **Set range** or **Set bars** to mark a passage that both takes
   cover. On the alternate, choose the main recording under **Comp over**.
   The main recording must be unmuted in the score.
3. Set **Crossfade (frames per edge)** and press **Use selection**. Studio
   mutes the alternate in the score and adds a track for just the passage.
   The section reads the original WAV at its original timing. One **Undo**
   restores both changes. Each selection uses one of the score's 32 tracks.
4. Repeat for another passage. Where selections overlap, the newest one
   plays over the earlier mix. Mute it to hear the previous choice.

For replacements and comps, Studio starts with a linear fade of 240 project
frames (5 ms) at each edge. Short passages shorten the ramps. Enter zero
for a hard cut. Choose **Apply fade** on the section to change it later.
All edits leave the WAVs intact.

### Measure a mix

In Studio, choose **Measure mix** to check the 24-bit export, including
the tail and dither. The first request renders the whole score in blocks.
Other requests wait until it finishes. Studio reuses the report for the
same revision and rejects stale report links. A muted score can still have
a low dither signal. Studio labels only exact zeros as silence.

```sh
"$app" measure mix.wav --lufs -24 --lufs-tolerance 0.5 --true-peak-max -9
"$app" measure mix.wav reference.flac --json
```

The first command checks integrated loudness within 0.5 LU of −24 LUFS
and true peak at or below −9 dBTP. Choose defaults with `--preset` and
one of `streaming`, `apple`, `ebu-r128`, `atsc-a85` or `cd`. Explicit flags
override preset values. Use `--burst-max` to limit how far a 250 ms window
rises above both adjacent 500 ms windows, and `--mono-loss-max` to limit
the drop when folding stereo to mono. Both limits use dB.

Pass up to 1,024 mono or stereo files at 44.1, 48 or 96 kHz. Shimu reads
WAV and RF64 (16-, 24- or 32-bit PCM or 32-bit float) and FLAC. The FLAC
reader checks frame CRCs and declared sample counts. It skips the optional
STREAMINFO MD5. Cicada measures in blocks of up to 4,096 frames.

`--json` returns `cicada.measure.v1` with one result per input. Unavailable
measurements are `null`. A failed input or check gives exit code 1 after
processing the remaining files. Success returns 0 and invalid usage returns 2.

### Find definitions and references

```sh
"$app" symbols                  # definitions in the project entry
"$app" symbols --refs --json    # include references in source order
```

Pass a score path to inspect a particular part. Each position uses a
one-based line and column. A Unicode character such as `é` counts as
one column. Built-in instruments can have references without a definition
in the file.

In Studio, follow an underlined name to its definition without stopping
playback. In First Song, follow `pulse` in either scene to line 21.
Studio links names across the parts of its editable score. Names from
external libraries stay plain.

### Format a score

```sh
"$app" fmt main.cicada       # print the formatted score
"$app" fmt --check           # list changed project files and exit 1 if any
"$app" fmt -w                # replace changed files
```

With no switches, `fmt` prints just the entry. For a project, `--check`,
`-w` and `--json` process the entry and each distinct declared source.
An explicit score path always selects one file. Add `--json` for a
`cicada.kuda_fmt.v1` summary with file, change and write counts.
Only `-w` writes. The formatter works on syntax, so a score can be
formatted before its instruments or sample packs are installed.

The formatter checks the original and formatted syntax trees and runs a
second pass before writing any files. The input and output each have a
1 MiB limit across all selected files. Each replacement has the same
single-writer and file-mode constraints as Studio. A later disk error can
leave earlier replacements in place.

### Edit a score

1. Choose **Edit score**. In the starter score, change `tempo 120` to `tempo 100`.
2. Choose **Apply changes** or **Format & apply**. Formatting and the edit
   share one undo step. Studio checks the draft and renders the first audio
   block before accepting it. The new preview lasts 22.2 seconds including the
   tail. If compilation fails, the editor keeps your draft for repair and
   the previous revision stays active.
3. Use **Undo** and **Redo** in the editor to move through up to eight changes.
   **Download score** saves the active revision. **Export WAV** saves the mix.

To rehearse a phrase, open **Choose whole bars**, enter the first and
last bars, select **Repeat**, then choose **Set bars**. Bars start at 1.
The last bar plays in full. The range ends at the following bar boundary,
so it excludes the effects tail.

To hear just the second and third seconds, enter `48000` for **Start frame**
and `144000` for **End (exclusive)**. Select **Loop**, choose **Set range**,
then press Play. **Export selection** saves those 96,000 stereo frames.
**Full score** restores the whole mix. The range belongs to this tab's URL.
It leaves the score and undo history unchanged. The browser handles
repetition, so it can pause briefly between loops.

Use **Track mixer** to audition one or more tracks with **Solo**. **Mute**
wins even on a soloed track. Tracks muted in the score stay muted.
Playback, measurements and WAV exports use this mix across the session.
**Reset mix** restores the authored mix. Changing the score, Undo and Redo
also reset the mix. Mixer changes leave the score and its undo history
intact and preserve the selected range and loop.

Edits live in memory by default. Download the applied score before closing
Studio or open one original file with `"$app" studio main.cicada --write`.
After applying an edit, choose **Save to disk** on the score page. Studio
refuses to overwrite a file that has changed since it was opened or saved.
Download your work before reopening it. Undo changes the preview. Save
again to put that revision on disk.

Use `--write` only with regular files in a trusted directory and a single
writer. Studio checks the old bytes and renames a private file over the path.
This replaces symlinks and permissions. A concurrent writer could still
change the file between the final check and rename. Studio refuses to write
a combined project back to a single member.

A project download combines the edition header,
entry and declared parts in project order. It keeps import statements.
Keep the project's lockfile, libraries and sample packs with the download.
New edits use LF line endings. Unchanged submissions preserve the original
bytes and history.

### Automate the session

Read `GET /api/v1/score` for `cicada.studio.score.v1`. The JSON contains
`revision`, `size` in source bytes, `can_undo`, `can_redo`, `playable`,
`writable`, `unsaved`, `wav_bytes`, `frames` including the tail, `sample_rate`
in Hz, `reason` for unavailable playback and `error` for a rejected
action. Revisions start at 1 and increase on each change, including undo.

```sh
base=http://127.0.0.1:8461
curl -fsS "$base/api/v1/score"
curl -fsS "$base/score.cicada?r=1" | sed 's/^tempo 120$/tempo 100/' |
  curl -fsS -H "Origin: $base" -d 'action=apply&revision=1' \
    --data-urlencode 'source@-' "$base/api/v1/score"
curl -fsS -H "Origin: $base" -d 'action=undo&revision=2' "$base/api/v1/score"
```

Send a fixed-length URL-encoded POST with the exact loopback Origin.
`apply` and `format` take the full UTF-8 source. Omit `source` for `undo`, `redo` or `save`.
`save` keeps the current revision and history. It returns 403 without
`--write` and 409 if the file on disk changed. A sync error after replacement
returns 500 with `unsaved` set to false. Check the message before retrying.
A stale revision or unavailable history step returns 409. A rejected
draft returns 422. Oversized source returns 413. Read the current revision
before retrying. Pin downloads and playback to that revision with `?r=N`
on `/score.cicada`, `/preview.wav` or `/export.wav`. The preview accepts a
single HTTP byte range. Requests without a revision use the active score.

To place a take, send the recorder's 44-byte WAV header and mono PCM16
samples as a single fixed-length body. The following command assumes a
fresh session with a score at least two seconds long.

```sh
curl -fsS -H "Origin: $base" -H 'Content-Type: audio/wav' \
  --data-binary @cicada-take.wav "$base/api/v1/takes?r=1&at=96000"
```

Use the current revision for `r`. The start frame `at` may equal the
score length. The response is the updated score state. A stale revision
returns 409, the wrong media type returns 415 and an invalid frame or
recording returns 422. On the timeline, `take.sha256`, `source_rate` and
`source_frames` identify the original. Its `trim_in` and exclusive
`trim_out` are source frames. The audible `start` and exclusive `end`
are project frames. Fetch `/api/v1/takes/<sha256>.wav?r=N` for the
original. Only recordings used by the active score are available.

For 2 through 8 synchronized inputs, concatenate the complete mono WAVs
in routing row order. Use the same sample rate, frame count and 44-byte header
format for every input. A rejected group leaves the score unchanged.

```sh
cat input-1.wav input-2.wav | curl -fsS -H "Origin: $base" \
  -H 'Content-Type: application/octet-stream' --data-binary @- \
  "$base/api/v1/takes?r=1&at=96000&channels=2"
```

Use `routes` to name each WAV's physical input (1–8) in order. Without
`routes`, groups support 2, 4 or 8 inputs in their original order. For
one discrete input, use `audio/wav` and `routes=6` without `channels`.

With `targets`, each destination is a **one-based** track number, where
zero creates an independent track. For example, `routes=6,2&targets=4,0`
replaces the overlapping part of the fourth track with input 6 and
places input 2 on a new track. Omit `targets` to create only independent
tracks. Do not combine `targets` and `over`. A malformed list, a repeated
input or destination, or a non-overlapping target rejects the group.

To trim a take, use its zero-based timeline track and the current revision.
This example keeps source frames 10 through 8799 on the fourth track.

```sh
curl -fsS -H "Origin: $base" \
  -d 'action=trim&revision=2&track=3&in=10&out=8800&at=96001' "$base/api/v1/score"
```

Omit `at` to keep the current start. The score stores these points as
`trim_in`, `trim_out` and `at` with a `frames` suffix. An unchanged edit
keeps its revision. An empty or out-of-bounds interval returns 422.
Edit inherited settings in the original score or preset.

To place a punch, send the full WAV with a source interval and a positive
`length` in 48 kHz project frames. The recording must cover that length.
The following example uses a 44.1 kHz recording at revision 6. It replaces
the overlapping part of track 3 for 4,800 project frames.

```sh
curl -fsS -H "Origin: $base" -H 'Content-Type: audio/wav' \
  --data-binary @punch.wav "$base/api/v1/takes?r=6&at=97000&in=12&out=4422&length=4800&over=3"
```

Append `&fade=240` to blend both edges of the replacement. Omit `over`
and `fade` to layer the punch. A group punch uses `channels`, `in`, `out`
and `length` for all inputs. Keep `r` and `at` first. A missing endpoint
or duplicate field returns 400. An invalid target or a punch past the
score end returns 422.

For a loop, add `passes=2` through `passes=8` to a punch request.
`length` is one pass in 48 kHz project frames. In each WAV the source
interval must span exactly `passes × ceil(length × source_rate / 48000)`
frames. Round each pass separately. At 44.1 kHz, three 4,801-frame passes
use 13,233 source frames. This example skips seven lead-in frames.

```sh
cat input-8.wav input-3.wav | curl -fsS -H "Origin: $base" \
  -H 'Content-Type: application/octet-stream' --data-binary @- \
  "$base/api/v1/takes?r=1&at=96000&channels=2&routes=8,3&in=7&out=13240&length=4801&passes=3"
```

In the score, `loop_passes` counts the complete passes, `loop_pass`
selects one and `trim_in` to `trim_out` spans them all. On the timeline,
the take's trim points identify the active pass. The `lanes` array lists
all source intervals with one-based pass numbers. The optional
`input_channel` is the track's preferred input.

Send these forms to `/api/v1/score` using the current revision. As with
other score edits, `track` and `over` are **zero-based**.

- `action=lane&revision=2&track=3&pass=2` selects pass 2.
- `action=route&revision=3&track=3&input=4` saves input 4.
- `action=comp&revision=4&track=3&over=3&pass=1&start=96100&end=96200&fade=0`
  replaces just those 100 frames with pass 1, keeping pass 2 elsewhere.

The timeline reports a linked recording's `take_group` number in its
`take` object and a track's `gain_lane` as frame and gain pairs. Send
the following actions to the same score endpoint with `track` and the
current `revision`. A group action takes any member as its anchor.

| Action | Extra fields |
| --- | --- |
| `link` | `over` names another track to join |
| `unlink`, `group_park`, `group_return` | None |
| `group_move` | `at` sets the anchor's project frame |
| `group_split`, `group_join` | `frame` at the common cut |
| `group_part_gain` | `frame` at the common part start and `gain` in percent |
| `group_trim` | `in` and exclusive `out` in source frames, optional `at` |
| `group_lane` | `pass` starting at 1 |
| `group_comp` | `pass`, `start`, exclusive `end`, optional `fade` in project frames |
| `gain` | `frame` and `gain` in percent |
| `remove_gain` | `frame` |
| `record_gain` | `points` containing space-separated `frame:percent` pairs |
| `split`, `join` | `frame` at the cut on the project timeline |
| `part_gain` | `frame` at the start of the part, plus `gain` |

Each split recording exposes `take.parts` in the timeline. Each entry
gives absolute `start`, exclusive `end` and `gain`. The score stores the
same cuts relative to the recording so that moving it preserves the cuts.

For all three gain actions, use `track` alone, `track` with a zero-based
`send` index, or `bus` alone. Read the indexes from the timeline's
`tracks[].sends` and `buses` arrays. Both expose `gain_lane` points.
For example, post
`action=record_gain&revision=5&bus=0&points=24000:50+48000:100`
to write a half-second rise on the music bus. A stale revision returns
409. Out-of-order frames or a curve that cannot fit return 422.

For multiple touches, separate ascending runs with a URL-encoded
vertical bar (`%7C`). For example,
`points=0:100+24000:50%7C48000:50+72000:100` leaves the original
curve between the two gestures. Each run needs at least one point.

For realtime monitoring, request
`/api/v1/monitor?r=2&lane=0&start=0&end=1024&gain=137&stream=7&first=1`.
Use the current revision and the fader's `data-lane` ID. The response is
raw 48 kHz stereo audio in interleaved little-endian float32 pairs.
Each block contains 1 to 1,024 frames. Use 0 through 200 for a whole
percentage or 201 for the saved curve. Choose a positive 32-bit stream
number. Continue with `first=0` and the previous exclusive end as the
next start. On seek or a displaced stream, start again with `first=1`.
A stale revision or mismatched continuation returns 409. An export, cue
preview or byte range request can run between pulls without restarting
the stream. Overlapping WAV responses use the same saved revision. Each
can have its own cue mix, audition gain and byte range. After an edit
or mixer change, use the new revision and send a new first block.

If playback has passed whole blocks while the first request was in
flight, append `&advance=2048` to a continuation to process two elapsed
blocks at the requested gain. For example, after a response ending at
frame 1,024, send `start=3072&end=4096` with `first=0&advance=2048`.
Studio returns only frames 3,072 through 4,095. Use a multiple of 1,024
from 1,024 to 7,168. Omit `advance` for ordinary pulls.

For a fixed reference, `/audition.wav?r=2&start=0&end=96000&lane=0&gain=100`
accepts a range up to 5,760,000 frames and a gain of 0, 100 or 200.

To save headphone mixes, POST a same-origin form to `/api/v1/cues`
in a writable Studio. Use `revision` and `version` from the cue panel,
then `a` and `b` in that order. Each mix contains one comma-separated
row per track. The row `80:0:0:100:48000:50` means an 80% level, mute
off, and two frame and percentage pairs. Use the returned 64-character
version for your next change. Reopen on 409 to load the latest settings.

For a separate cue render, request
`/cue.wav?r=2&start=0&end=96000&levels=100,80,100&mutes=4` on a
three-track score at revision 2. Supply one level per track in order.
The decimal mute mask uses bit zero for track zero. This example mutes
track two. Omit both range fields to hear the whole score. Append
`&lanes=0:0:100,0:48000:50` to halve the first track's cue send over
the first second. Each triple is a track index, an absolute project
frame and a percentage from 0 to 100. Sort by track and then by frame.
Keep frames strictly increasing within each track.

To comp, use `track` for the alternate and `over` for the main recording.
Both recordings must cover the range from `start` up to but excluding
`end`. This example takes a section from track 4 and places it over track 3.

```sh
curl -fsS -H "Origin: $base" \
  -d 'action=comp&revision=7&track=4&over=3&start=97001&end=99006&fade=240' \
  "$base/api/v1/score"
```

Use `action=park` or `action=return_take` with `revision` and `track` to
change the alternate's score mute. Send `action=fade` with the section's
track, revision and `fade` to change both edges. On the timeline,
`take.punch_over` names the earlier track. The fields `punch_length`,
`crossfade` and `comp_offset` use 48 kHz project frames. The offset
preserves the alternate's position even between source samples.

The `mixer` array follows timeline order. Each track reports `score_muted`,
`mix_muted`, `solo` and the effective `muted` flag. Send `action=solo`,
`unsolo`, `mute` or `unmute` with `revision` and a zero-based `track`.
Send `action=reset_mix` with just the revision to clear the mixer.
A change advances the revision. Repeating an active setting keeps it.
Missing tracks and tracks muted in the score return 422.

The browser plays `/play.wav?r=N`. It places the `cica` timing chunk before
the audio so Chromium can start without seeking to the end. The samples and
timing bytes are identical. Byte offsets differ. Use `/preview.wav` for
ranges that must match the CLI or downloaded WAV.

Read `/api/v1/timeline?r=N` for `cicada.studio.timeline.v1`. It returns
`revision`, `sample_rate`, `frames`, `bars`, `bar_frames` and `tracks`.
Each track includes its name, muted state and every note attack in schedule
order with `frame`, `pitch` and `velocity`. The first boundary is zero and
the final boundary excludes the tail. Use the returned frame positions
to avoid accumulating rounding errors at fractional tempos.

For whole bars, request `/play.wav?r=N&first_bar=2&last_bar=3`.
Both bar numbers are inclusive. To select by frame instead, request
`/play.wav?r=N&start=48000&end=144000`.
The same parameters work on `/preview.wav` and `/export.wav`. Use the current
revision first, followed by one pair of bar or frame numbers. Frame zero is the start,
and the end is exclusive. An empty or out-of-bounds range returns 400.
A stale revision returns 409. The selected WAV has a 44-byte header and the
original PCM bytes. It omits the full score's timing metadata. HTTP byte
ranges on playback and preview refer to that smaller WAV.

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
A leading minus sign is invalid, including in `-0s`. Use `--tail 0s` to
end the render at the last bar.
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
An empty `audio` track is silent. Each audio track can play one
[recorded take](#place-a-take-on-the-score). The player rejects
unsupported clip placements and instruments. Run `check`
before exporting.

Studio serves audio up to the RIFF file size limit. It checks for live
monitor requests and audio assets between render steps of up to 2,048
input frames and while a download waits for its reader. On Linux and
Windows, Studio can render up to three WAVs at once. Each has its own
playback position and effect history. All use the same score revision,
including unsaved changes and recordings. You can keep monitoring while
edits wait for those renders to finish.

Linux gives each extra worker a copy of the running session. Windows
starts a fresh worker with the linked score, mixer settings and referenced
recordings. Keep any external sampler packs available. Windows workers
recheck their contents when they load them. If Studio cannot start a
worker, the request stays in the queue. A download that makes no progress
for two seconds closes. Large CLI exports stream in 65,536-frame blocks.

### Seeking through long recordings

Studio can jump directly through silence and through dry recordings when
the track and bus levels prove that the limiter stayed below its ceiling.
This includes pre- and post-fader sends to groups without effects.

On a first seek, Studio can also skip a silent introduction before the
first note, drum hit or recording on an unmuted track. It advances the
synth and effect clocks and rebuilds the limiter window before playback.
A quiet passage after a note still needs its history because a reverb
tail or held note can sound later. Wavetable voices share the same
tables, so adding another voice no longer builds another copy.

Studio saves checkpoints as it renders the saved mix and during idle
time. On a seek it restores the nearest checkpoint at or before the
requested frame and renders the remaining gap. For eligible recordings
with gain curves, master drive or compression, it keeps up to 1,024
checkpoints spaced 8,192 frames apart, about 175 seconds at 48 kHz.

More complex mixes can use up to 128 checkpoints. These preserve active
notes, modulation, automation and effect tails, including delay, reverb
and limiter history. Supported voices include FM, PolyKeys, electric
piano, clavinet, organ, modal, wavetable, granular, acid and synthesized
drums. Longer scores and larger effect buffers spread checkpoints farther
apart.

The first jump can take longer while Studio builds history. If a voice
or routing needs state that Studio cannot save, or a checkpoint exceeds
the fixed memory budget, Studio replays the preceding passage. Both
paths preserve timing, effects and dither. Changing the score, samples
or saved mix clears history. Live fader moves and temporary headphone
mixes never enter it.

### Reuse seek positions after restarting Studio

Choose a private cache path and use it again on the next launch.

```sh
"$app" studio main.cicada --checkpoint ./main.dsp
```

After a seek, pause long enough for Studio to print `checkpoint saved`
on the first write. It waits for 120 ms without a pending request before
writing. If you leave Studio idle, it can also save a position after it
finishes preparing the score. At the next launch, `checkpoint restored`
means the file passed validation. Studio keeps up to four positions in
8 MiB. It can still replay the gap from the nearest earlier position.

This option writes only the cache. Add `--write` separately to save score
edits. Unsaved changes, session mutes and solos stay out of the cache.
Studio checks the linked score, executable, mix, sample rate, effect
layout and file checksum. A missing, stale or damaged cache falls back
to ordinary playback. Delete the file while Studio is closed to start
over. Without `--checkpoint`, history stays in memory.

Use one writer and a trusted directory. The file contains synth and effect
state, including recent samples in delay lines. Its checksum detects
accidental damage. Never load a cache from someone else. The disk format
supports stock drums, FM, PolyKeys and acid with compatible inserts such
as drive, compression, chorus and reverb. Recordings, external samples,
custom graphs and unsupported processors use the normal in-memory path.

## Check playback

Run `make test-kuda` for the in-process tests. Run `make test-kuda-studio`
to exercise a fresh listener, including rejected edits and sample-exact undo.
It checks that a recorder worklet can load during a stream and that the
full WAV stays byte-identical. It also checks the monitor, timeline and
mixer in live sessions. A synthetic take tests placement, exact download,
the first mixed frame, undo, redo and rejected requests. The trim and
punch tests check both sides of the cut, the replacement samples, the
duration cap and restoration on mute. A group test checks 2, 4 and 8
inputs, rejection of a malformed second WAV, atomic undo, comp selection
and both edges of a crossfade. Loop tests cover routed channels, fractional
pass lengths, same-track comps, incomplete passes and undo. Group edits
check offsets, crossfades, rejection and rollback. Gain tests check the
curve at multiple sample rates. Cue tests check isolation from the main
mix. Studio also tests rollback at 64 recordings and 32 tracks. Separate
sessions check that a conflicting WAV survives a failed save and that a
saved take reopens in place. These tests never
open the microphone.
Set `STUDIO_TEST_PORT` if port 18461 is busy.

With the sample packs installed, use `make test-kuda-native-studio-scores`
to compare 24-bit Studio output with the native Kuda CLI. Use
`make test-kuda-native-scores` for float32 signal checks. Limit either
sweep with `KUDA_SCORE_GLOB='examples/first-song/*.cicada'`. See
[Build inputs and tests](#build-inputs-and-tests) for cross-compiler checks.

```sh
make bench-kuda-playback SCORE=examples/first-song/main.cicada
```

The benchmark accepts a self-contained score. It times the first read and
subsequent 65536-frame reads at 48 kHz. The first block primes the queue.
Each following full block has about 1.365 seconds of playback time.
The benchmark excludes compilation, browser buffering and the audio device.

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

Use `make test-kuda-native-scores` for a full float32 signal check with
just the native Kuda compiler. Use `make test-kuda-native-studio-scores`
to compare Studio's full 24-bit preview, download and browser playback
with the CLI. The test reads each response in blocks. It compares playback
against the same WAV with its timing chunk before the samples. It also
checks the monitor assets and byte ranges, including a seek at frame 1024.
For a quick run on one score, try

```sh
make test-kuda-native-studio-scores KUDA_SCORE_GLOB=examples/first-song/main.cicada
```

On Linux, `make test-kuda-scores` compares native Kuda with FTLC and
Clang builds of the same source. Set `KUDA_CROSS` to a compiler with the
two C backends if it is not installed as `kuda-stage0`. The test
renders every tracked song at 48000 Hz as stereo float with a three-second
tail and dither off. It compares every byte, checks RIFF fields and scans
every sample for non-finite values, clipping and unexpected silence.
All three builds must reject negative fixtures and inputs that cannot play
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
