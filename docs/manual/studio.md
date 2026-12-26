# Cicada Studio

Studio is a GoSX workstation for projects on disk. The Windows app starts
without a score by creating an untitled project in Documents\Cicada; **File → New**
creates another project. Explicit `cicada.mod` projects can contain several
score files. Its editor, forms, navigation, meters, and live performance use
GoSX; Tymbal handles native audio devices.
Changes to patterns, mixer settings, and arrangements write back to the score.

In the desktop app, **Arrange** opens on the song timeline, with a **Record & comp vocals** link to the Takes dock for Edition-2 scores.
**Session** contains the launch matrix and live playing;
**Mixer** contains mix controls. The left Library has Sounds, Samples, and
Takes tabs. Search and select a sound to audition it or add it to the song;
project instruments, preset saving, recording, and Generate are below the sounds.
Samples opens the sampler. The detail dock's **Clip** tab edits patterns, **Device**
edits the selected track's sound and processing, and **Automation** contains
curve and scene-point editors. **Takes** contains vocal recording and comping. Open **Code** to edit the score. Older
screenshots show these tools as standalone panels.

Studio shows **Opening Studio controls…** while its interactive controls load.
If loading takes longer or fails, **Reload Studio** offers a fresh attempt.
Save or copy unsaved edits and finish recording before reloading. Code typed
during startup remains protected when arranging controls become ready.

The Library and its Generate section keep their open/closed state through saves, navigation, and reopening Studio.

**Code** opens across the workbench. The transport stays visible. Choose
**Back to song** to return to your previous view. **Split view** puts the
score beside the song. Drag the divider to resize it or choose **Full width**
to expand it again. Studio remembers your choice. Switch views without
losing your draft, text selection or Undo history.

Click a panel header to collapse it or its rail to reopen it. Below 800 px,
choose **Code** in the bottom bar. Each region fills the screen.

### Save and recall desktop layouts

Open **Layouts** in the desktop toolbar.

- **Arrange** gives the timeline the main workspace with Library at the side.
- **Piano Roll** opens a large Clip editor below the arrangement.
- **Mix** gives the Mixer the main workspace and folds the detail dock.
- **Code** opens the full-width score editor.

Recall these layouts with **Ctrl+Alt+1** through **Ctrl+Alt+4**. On Mac, use
**Command+Option+1** through **Command+Option+4**. Repeat the Code shortcut
to return to the song. Use **Detail** or click a detail tab to reopen the dock.

Set the panes, tabs, and splitter sizes you want, then give the layout a
name and choose **Save current layout**. Named layouts are available in
other songs opened in your Studio profile. Recall a named layout, adjust
it, and choose **Update** followed by its name to save those changes.
Recall keeps the current track, clip, playhead, and unsaved Code draft.

**Sampler** adds sixteen stereo pads, waveform chopping, pitch and reverse,
effects, and performance resampling. A placement's **Sample into pads** link
opens it as a source; printed performances become regular arrangement audio
placements. See the [pad sampler guide](sampler.md).

From a source checkout, build both executables and open a score:

```sh
make build
./build/cicada studio examples/first-song/main.cicada
```

On Linux, the desktop launcher (`Cicada Studio`) uses XDG data directories
(`XDG_DATA_HOME`, `XDG_CONFIG_HOME`, or `~/.local/share/Cicada Studio`),
discovers Chromium-based browsers (`chromium`, `chromium-browser`,
`google-chrome`, `brave-browser`, `microsoft-edge`, or `CICADA_DESKTOP_BROWSER`)
to open a frameless `--app` window (falling back to `xdg-open`), and starts the
local workstation process automatically.

Open the printed loopback URL. Playback starts only when you select **Play**.
`--audio null` exercises transport without an output device, and
`--audio browser` runs Cicada's compiled WASM kernel inside GoSX's
`gosx-wasm-audio` AudioWorklet processor (`/_gosx/audio/`) for zero-install
browser playback (recording input and native hardware devices remain unavailable
in `--audio browser` mode). Tymbal is the
default on Windows, Linux, and macOS. Use **Audio** to select devices while
stopped. macOS uses Core Audio for selectable inputs, playback outputs,
and native timing reports. Windows and Linux also expose native recording
and monitoring.

On macOS, select **Enable input**, then **Apply audio settings** to request
microphone access. Device discovery never requests permission or starts
recording. Input stays closed until playback or a take starts. If access is
denied, allow Cicada Studio in **System Settings → Privacy & Security →
Microphone**, then refresh devices. Playback can continue without input;
recording refuses to arm without microphone access.

Development bundles are signed ad hoc. macOS can reject a microphone grant
from a previous build when its signature changes, even while the saved
permission switch remains on. A stable signing identity is needed to retain
authorization across app updates.

Audio device, input, buffer, and timing choices survive restarts and apply to
other songs on the same computer. Each backend keeps its own setup. A missing
saved device remains selected so playback cannot silently move to another
output. New sessions start stopped with headphone monitoring muted.

The desktop app stores these choices in the `audio` folder under its data
directory (`--data-dir` selects a separate profile). For the CLI,
`CICADA_AUDIO_SETTINGS_DIR` can select a different settings folder. Song files
do not contain machine-specific device IDs.

The null backend is silent. In WSL or on a Linux desktop using PulseAudio,
select the system output explicitly with `--audio oto`. Rendered WAV and MP3
files can also be played in your usual music player.

![Arrange opens on the song timeline, with the selected acid track's Sound controls in Device.](screenshots/studio-arrange-device-1280.png)

On a narrow window, choose **Center** for the
[song timeline](screenshots/studio-arrange-390.png) or **Detail** for
[Device Sound controls](screenshots/studio-device-sound-390.png).

## Transport, Arrange, and Session

In Arrange, choose **Draw** and pick a pattern from its track. A click in a scene cell assigns the pattern wherever that scene plays. A click in an empty placement lane adds one pattern at the snap position, ending earlier if another placement starts. Focus a lane and press Enter to use its first gap. Each draw has one Undo step. **Select** restores ordinary clip selection and dragging.

For a named arrangement, open **Edit time** in Arrange. Choose a named
**Section** with bar-aligned boundaries, or set **First bar** and **Bars**.
**Insert bars** makes space before the first bar. **Duplicate bars** repeats
the range immediately after it. **Delete bars** closes the range. The edit
applies across all tracks, including tempo, automation and markers, and one
Undo restores the whole arrangement. A loop on a retained section follows
its marker as the edit lands.

Clips crossing a cut can become two placements. Audio continuations reference
the original recording at the new start frame. A cut that would change an
existing fade, automation ramp or pattern phase can require a different bar
line. Studio names the boundary in its message when the score cannot express
the cut.

**Play**, **Pause**, **Stop**, and **Return to start** control native playback.
The bar, step, backend, and errors update through GoSX live bindings. Valid
score edits become active at the next bar; during a shorter loop they become
active when the loop restarts. An invalid external edit leaves the last valid
score playing.

**Session** shows a scene-by-track matrix. Select a scene header to launch its
assignments, a pattern cell to queue one track, or **Stop** to stop a track.
Launches use the score's `live { land = ... }` timing, or the next bar if it is
not set. **Keep** preserves that track's slot.

**F1** to **F8** launch the first to the eighth scene, as selecting its header does. They work only while the Session view is showing; in Arrange or Mixer they do nothing.

**Arrange** shows scene blocks across all tracks, their bar ranges, and inherited
patterns. Click a scene header to play from that block, or a pattern clip to
open its editor. Edit beside a scene name opens that block’s controls without
stopping playback or leaving the page; after a song edit, choose Edit again.
Expand a block to replace its scene, set its length, duplicate it, remove it,
or move it earlier or later.
**Add to arrangement** appends an existing scene. At least one block remains.

Arrange timelines, bar/beat snap steps, step grids, vocal rulers, and melody
transcription follow the score's `MeterMap` directly, so non-4/4 meters such as
`3/4`, `5/4`, `6/8`, and `7/8` keep exact bar lengths and grid positions across
every Studio surface.

### Warp audio and split at attacks

1. In Arrange, open an audio placement and choose **Warp audio**. For an
   unplaced clip, open **Audio tracks and clips** in Takes. Analysis reads
   the trimmed region in playback order, including reverse.
2. Drag an attack marker or double-click the waveform to add your own.
   With a marker selected, press Left or Right to move it by 1 ms. Hold
   Shift for one frame. Delete releases a pin. The green waveform follows
   the draft timing. The gray waveform shows the original on the same time
   axis. **Revert draft** drops unsaved changes without editing the score.
3. To align several hits, set **Grid** and **Strength** and choose
   **Preview snap**. Arrange follows the selected placement's offset, bar
   lines and tempo steps. In Takes the grid starts at the clip start, using
   the initial tempo. Pinned markers stay put. A skipped hit follows the
   line between neighboring pins.
4. To resize, enter **Beats** in quarter notes and choose **Fit length**.
   This scales the whole map, including pins. In Arrange the beat count
   starts at the placement start and excludes the skipped frames. For
   exact edits, enter [frame pairs](agents.md#warp-a-clip-without-rewriting-its-audio).
5. Compare **Hear original** and **Hear draft** before saving. Both play
   from the same source position to the end, before gain, fades and
   effects. Set **From (s)** to listen later in a take. Long previews
   stream as you listen. Pause, seek or stop with the controls next
   to the preview buttons. Editing the draft stops playback.
6. Choose **Save warp**. If the clip repeats in Arrange, **Apply to**
   defaults to **This placement**. Cicada copies its settings and keeps
   the same recording. Choose **All uses** to change the repeats together.
   Takes edits the shared clip. **Reset warp** follows the same choice.
   One Undo reverses the edit. A longer clip may need a longer placement.
   Reset the warp before trimming.
7. Save or revert timing changes before slicing. Click a marker or choose
   **Attack in saved placement**, then **Split at attack**. To cut at every
   attack in the menu, choose **Split at N listed attacks**. One Undo restores
   all tracks. Each cut uses the last whole tick at or before the attack.
   The picker shows how early it falls and skips cuts inside fades.

Stretch or compress each interval to any positive number of frames. Keep the
total length within 1,073,741,824 playback frames at up to 192 kHz. Extreme
ratios can repeat textures or merge attacks. Compare the draft before saving.
Native playback prepares long warps in private temporary storage before starting. Portable images keep the audio
in their existing resident budget.

For a dense take, choose a shorter **View**. Set **From (s)** in the original
clip or step half a window with **Earlier** and **Later**. The waveform shows
playback time and up to 256 handles, pins first. The menu lists up to 256
attacks in view. Zoom to narrow the list. **Preview snap** and **Fit length**
still cover the full clip.

### Clip fades and gain

Audio clip blocks on the Arrange timeline render SVG fade-in and fade-out
envelope curves alongside a horizontal unity-referenced clip-gain bar. Drag the
top-left or top-right corner fade handles, or drag the clip-gain bar vertically
(or nudge focused slider handles with arrow keys), to preview live envelope and
dB readouts; releasing commits once through the revision-checked `setclipsettings`
edit intent (`/__actions/clip`) as a single Undo step.

Scenes can live in any source listed in `cicada.mod`. Assigning a pattern or
scene recording, starting a new part, and editing scene automation update the
file that owns the scene. New part and take declarations stay in the entry
file. Undo restores every file affected by the edit. If saved sources or
libraries changed in another editor, refresh Studio before retrying.
Structural changes to songs with intervening comments require a Score edit
so those comments keep their attachment. Local scene and bar edits preserve them.

For an edition-2 score using `arrange`, **Arrange** shows named placements on
a track timeline with section markers. Select a block to open its controls.
Drag it horizontally to move it, or drag its right edge to resize it. Arrow
keys on a block or edge change its start or length by **Snap step**; hold Shift
for a whole bar. Choose bars, beats, straight or triplet divisions (T), or Off
for individual ticks. Snap changes the movement amount, preserving any existing
timing offset. Pattern starts remain on sixteenth boundaries, using the smallest
increment shared by that grid and Snap step. Audio starts and all trims allow
exact ticks. Hold Shift while dragging to bypass Snap step within these limits. Drag previews are saved only when released; Escape cancels.
Focus stays on the block or edge after saving, so arrow-key nudges can continue.
These gestures work directly in the Studio shell as well as the panel view.
Placement and marker edits also work when the arrangement is in another score
file listed by the project. They update that file; Undo and Redo restore its
exact saved text. If score files or libraries change outside Studio, refresh
before trying another edit.
Small pointer movements are treated as selection, so a click does not shift a
phrase. Save or discard unsaved Code edits before moving placements; finish
recording and wait for a pending save before starting another edit.

Option/Alt-drag a block to copy it directly to another position. Enable **Copy
drag** to do the same with touch or without a modifier. The dashed outline keeps
the original position visible; release saves one copy and selects it. Escape
cancels. Edges always trim, including in Copy drag mode. Overlapping pattern
copies are rejected with the usual form error and no score change. Snap step
and Copy drag stay in place through saves, Undo, and Arrange/Session switches.

Use **Select clips** above the timeline to work with several placements.
Click the clips across tracks, or focus their checkboxes and press Space.
Enter the new position of the earliest clip in **Start at**, then choose
**Move selected** or **Duplicate selected**. Leaving **Start at** empty
duplicates just after the selection. With clips selected, **Command-D**
on Mac or **Control-D** elsewhere duplicates the selection.

All selected clips keep their tracks, lengths, and timing relative to each
other, including audio clips between grid lines. A selection that includes
patterns moves in whole sixteenth-note increments. If a pattern would overlap
another on its track, Studio refuses the whole edit. The copied clips become
the new selection, and one Undo restores the previous arrangement.
Copies reuse the original pattern or audio clip. Use **Vary this phrase**
when a copied pattern needs independent notes.

While dragging or trimming, hold the pointer near either timeline edge to
scroll through the song. Scrolling starts after a brief pause and gets faster
closer to the edge; the placement preview follows your held pointer. Move
back into the middle or outside the visible timeline to stop scrolling.
Release to save the entire gesture as one edit. Escape restores the placement
and its original horizontal view. Changing the timeline view, hiding or
resizing the window, or switching away from the window cancels the gesture safely.

Both the scene matrix and placement lanes have a view strip. Use **Zoom** for
1×–8× detail and **Fit song** for an overview. A scene song opens fitted, or
at 1× in a phone-width window. Hold Ctrl or Cmd and turn the wheel over the
timeline to zoom around the pointer. The playhead shows the transport position.
**Follow song** advances the view near its edge. A manual scroll or zoom at the
pointer pauses Follow; click it once to resume. Dragging a block or pressing
**Show selected** reveals the selected placement at the current zoom.
**Zoom to clip** centers it at the most detailed zoom level that fits its full
length. Both controls turn Follow off. Placements also offer **Snap step** and
**Copy drag**. Each view (the scene arrangement and the placement editor)
remembers its zoom, Follow and scroll position in the current window. These
controls leave the score and unsaved Code drafts unchanged.

The placement controls change the track, pattern or clip, exact **Start**,
and **Length**. Start accepts `@bar.beat.step` or exact ticks. Length accepts
bars, note divisions, or ticks, such as `4bars`, `1/8`, or `320ticks`.
**Make a copy**, **Remove placement**, **Add a placement**, and **Edit markers**
keep arrangement work in Arrange. At least one placement must remain.
Overlapping pattern placements, incompatible content, and stale writes are
rejected without changing the score; audio placements may overlap. Every edit
supports Undo.

Open **Placement list** to see exact starts and exclusive ends. Boundaries
between sixteenth notes show their exact ticks. In arrangements with more
than 96 placements, filter by placement name, track, pattern or clip. Use
**Previous** and **Next** to move through 32 results at a time. Choose a
placement name to bring its controls into view. A placement with an unsaved
field stays available while you inspect another one. Choose a pattern or
clip name to open its editor. Returning from Code reads the saved project.

Open **Split placement** in the placement inspector. For step and performed-note
patterns, choose a pattern-length boundary strictly between the start and end.
The picker shows the first 128 boundaries. Studio compares the original and
split renders before saving and refuses the edit if the sound would change.
For an audio clip, enter a whole tick inside the placement. Studio refuses cuts
inside the fade-in or beyond the recording. The split is continuous within one
source frame and is exact when the render rate matches the recording rate.
A successful split is one Undo step. Refresh a changed project or placement
before retrying.

With a placement inspected in Arrange, **Command-D** on Mac (**Control-D**
elsewhere) duplicates it after the existing placements on its track.
**Backspace** or **Delete** removes it; the last placement remains protected.
**Command-L** (**Control-L**) or the toolbar's **Loop** button loops that
placement in song context; repeat the command to stop the loop. These commands
respect text/editor focus, unsaved work, and active recording. Use Undo to
restore a duplicated or removed placement.

Click a section name in the placement ruler, or focus it and press **Enter**,
to loop from that marker to the next marker or the end of the arrangement.
The ruler marks the active section and brackets the exact loop range. The
**Section** picker and **Loop section** reach the same markers at any zoom. For scene-based songs, **Loop block** repeats
the selected song block. **Loop an exact range** accepts `@bar.beat.step` or
ticks for both boundaries; the end is exclusive. A loop can start between bars
and can be shorter than a bar.

Each placement offers **Audition solo**, **Audition in song**, **Loop solo**,
and **Loop in song**. Solo auditions play just that placement; song-context
auditions play every part active over the same range. Solo listening keeps the
song's tempo changes and full automation curves, including points after the
selected phrase; it also isolates overlapping audio clips on the same track.
Once-through auditions
stop at the placement's exclusive end. These controls use native playback and
leave the score, mixer solo/mute settings, and Undo history unchanged.

The transport shows the target, mode, and exact boundaries. **Pause** retains
the selection; **Play** resumes it, or restarts a completed audition. Moving
or trimming a placement, moving a section marker, and Undo update the selected
listening range at the next bar or loop restart. Removing the target stops
playback. **Play full song** restores all parts and starts at the beginning;
**Stop listening** clears the listening selection and stops playback.

![Tidal Glass placement editing and listening controls, captured from the release build at 1440 px.](screenshots/studio-session-listening-1440.png)

For a scene song, the Arrange tool strip provides playback, exact looping, **Zoom**, **Fit song**, **Follow song**, **Add section**, and **Project**. Choose a section’s **Edit** link to open its controls below the lanes. For every project with scenes, the scene launch grid is in Session.

The section inspector shows how many sections use its scene. Rename the scene or duplicate it there; a duplicate is not added to the song. **Add section** can create an empty scene, place a scene in the song, and delete unused scenes. A scene used by a section cannot be deleted. The track rail action panel can delete a track; Undo restores it, and Studio explains if the track cannot be deleted.

**Project** can convert a scene song to placements that can be moved and trimmed freely; Undo restores the song. Studio explains if conversion cannot preserve the sound.

**Project** opens project settings for the title, tempo, key, and scale. Tempo keeps up
to three decimal places. Changing the key retunes scale-degree notes; explicit
letter pitches keep their pitch. Every edit validates and checks the current
disk revision before saving, and has an Undo entry.

To rename a track, open the rename button (✎) in its Arrange rail, enter the new name,
and choose **Rename track**. Stop playback and finish recording first; a paused
transport must also be stopped. Commit or discard unfinished or retained note
performances before renaming. The rename updates references throughout the
project, including other score files, and one Undo restores them. If a name is
invalid, already in use, or the project has changed since the form was shown,
Studio refuses the edit and reports why.

![GoSX Studio's arrangement timeline and block controls.](screenshots/studio-arrangement-1440.png)

**Automation → Scene automation** shows parameter lanes alongside the song's scene
blocks. Choose a parameter and **Inspect parameter**, then choose a scene and
**Add or replace point**. Track level and pan, sends, supported synth controls,
and effect parameters use the shared parameter catalog. Values accept their units
(for example `1.25kHz`, `250ms`, or `-6.25dB`), and controls report the allowed
range and alternatives. Existing points can be edited or removed.

A point applies each time its scene starts, with the engine's parameter
smoothing. **●** marks an explicit point; **↳** carries the previous value.
Removing a point keeps that inherited value; add the score's default value
explicitly to reset it. Repeated uses of a scene share its points. Playback,
seek reconstruction, WAV exports, and stems use the same scene settings.
The scene tempo (`tempo`) can be added, changed, and removed the same way; it steps at the scene boundary and the arrangement length is the sum of the steps. Edits preserve surrounding source comments and support Undo. Scene lanes place
points at scene boundaries. **Automation curves** edits continuous `automate`
lanes across song or arrangement time: choose a parameter, double-click to add
a point, drag points, or use arrow keys. Points snap to sixteenths and stay
between their neighbors. **Transition** selects linear, smooth, step,
exponential or tension-controlled curves. A point's transition describes the incoming segment that ends at that point, not the segment that starts there: with points at @1.1.1, @2.1.1 and @3.1.1, step on the @2.1.1 point holds the @1.1.1 value until @2.1.1, and the following segment keeps the @3.1.1 point's transition. **Save point** makes one Undo step;
**Remove selected point** removes it. Escape cancels a drag. The numerical fields
retain unit-aware entry, and **All saved curves** shows the complete overview.
Existing curves are edited in the project file that owns them. **Curve recalls**
lists positions where playback returns to the curve after a live adjustment.
In Code, add `recall @7.1.1` inside an `automate` block to set such a cue without
changing the curve's shape. A recall must fall on a sixteenth at or after the
lane's first point and within the song. Recall positions must be unique.
To record a movement, choose the parameter, start native playback, and click
**Record movements**. Move **Perform** with a pointer or the keyboard, then
**Keep recorded curve**. The saved points use the sixteenth-note grid and remain
editable; one Undo restores the previous curve. Replacing an existing lane
requires **Replace saved curve**. Only the selected parameter is replaced.
**Discard pass** releases its temporary live adjustment without changing source.
A loop restart, backwards seek, or changed playback ends the pass. Keep or
discard it before starting another. A retained pass survives reopening Studio;
a conflicting source edit leaves it available for recovery. This is one-parameter
Write recording; Touch/Latch modes are not yet supported. To record a movement
while recording audio, start the audio take first, then start the automation
pass. Finish the take before keeping the curve. Keeping the curve is one Undo
step; the recorded take remains separately available.

In **Live**, open **Preset morph & macro setup** on an edition 2 score.
Try the two bass presets in [Tide](../../examples/detail/tide.cicada).
Choose A and B, name the knob, set its starting position, then choose
**Create morph for bass**. Move the new slider while playing to hear the
filter open as its decay shortens. You can record this movement while the
song's pan curve keeps playing. One Undo removes the new mappings.

Choose a macro such as `macro.bloom` in the parameter picker to record
all its destinations together. In Write mode, move the recording slider,
the Live control or the agent's `studio_transport` knob during playback.
Keep the pass to save a single curve. You can still change the mapping
ranges without recording again.

On a track with exactly one amp insert, the playback amp's
Drive, Tone and Output are available in the parameter picker. **Automate Drive**,
**Automate Tone**, and **Automate Output** in the track's guitar sound controls
open the matching curve. Automation belongs to the track even if its amp
declaration is shared; changing the declaration itself affects its users.
These curves normally change the track's playback, while input monitoring uses
separate settings. To hear the movement on the input while recording, select
the destination track's amp parameter in the Automation tab and choose **Link Perform to the live
input amp**, then choose **Prepare linked recording**. Open the Takes tab,
choose **Record take**, and move **Perform** in Automation; the linked pass begins
with recording. The monitor temporarily follows the track amp and cabinet and
its other saved amp curves; other track effects are
heard only on playback. The monitor's previous settings return after
the pass. Choose one recording pass; linked Write is unavailable during
multi-pass loop recording. The take stays dry and uses the selected mono or
stereo input. Changes
follow at the device period and through
the amp's smoothing, so this does not promise sample-identical monitoring or
physical input latency. The movement control starts from the saved value at the
pass's grid position; it is not a continuous meter of playback changes.

![Recorded vocal level curve in the Studio Detail dock, using the original Anywhere You Are test project.](screenshots/studio-elastic-automation-1280.png)

The controls also wrap in the [phone Detail view](screenshots/studio-elastic-automation-390.png).
[Verification report](verification/studio-elastic-automation.json) records the
synthetic-fixture checks and physical-audio limits. To reproduce the native check,
create a fresh fixture with `CICADA_ELASTIC_ALBUM_FIXTURE=/absolute/new/directory
go test ./cmd/cicada -run '^TestElasticAlbumWorkflow$' -count=1`, then use
`desktop/smoke.py --mode normal --app /path/to/Cicada\ Studio.app --output /path/to/proof
--project-fixture /absolute/new/directory/anywhere-you-are.cicada
--workflow desktop/testdata/native-elastic-automation-workflow.ts --timeout 120`.
The smoke app uses null audio, isolated browser/state directories, and a disposable
project copy. It never opens a microphone or edits the original project.

![Continuous automation editor, captured with a test project.](screenshots/studio-producer-automation-1440.png)

The editor also supports [touch editing on phone screens](screenshots/studio-producer-automation-390.png).

![GoSX scene automation with explicit points and inherited levels.](screenshots/studio-automation-1440.png)

![Project files open in Studio’s score editor, captured at 1440 px.](screenshots/studio-project-files-1440.png)

### Plugin racks

Open a plugin preview in **Device**, then add effects. In **Live**, open
**Plugin racks** to see the chain on each track. Studio saves one rack
per track in this score’s local workspace. It remembers the main device,
insert order, bypass switches, manual settings, automation and any
private state the plugins supply. The score and its Undo history stay
unchanged. These racks stay on this computer when you share the song.

- **Save now** captures the current sound. Studio also saves after rack
  edits and on normal shutdown. A new preview replaces this track’s
  previous rack. Save a named preset first to keep another version.
- **Open rack** starts the saved chain and reconnects matching macros.
  **Reopen on launch** does this each time you open the score. Only
  enable it for trusted plugins. **Open manually** turns it off.
- **Save and close** saves the chain, unloads the devices and turns off
  automatic loading. Under **Remove saved rack**, **Forget rack** deletes
  that closed rack and its state. Named presets and macro bindings remain.

Studio checks the plugin files and saved state before loading a rack.
If a device is missing or has changed, restore the original version or
choose a replacement. A track that is frozen or missing will not reopen
its rack automatically. Agents can [manage racks through
`studio_sound`](agents.md#the-mcp-server).

#### Move a rack between projects or computers

1. Under **Share rack**, give it a new name. Choose **Library** to use it
   in other projects on this computer. Choose **Project** to write a
   `.cicadarack` file in `racks/` beside the score. Click **Export rack**.
2. For a transfer, copy that file to `racks/` beside the destination
   score. Install the same plugins in the same formats on that computer.
   Plugin state can contain private information or refer to samples.
   Move the samples separately and open files only from trusted sources.
3. In **Plugin racks**, pick the file and a track, then **Review import**.
   Close any running rack on that track first. To repair an existing
   closed rack, use **Check plugins** instead.
4. Review the installed versions. A Windows VST3 can match its Mac VST3
   build. For a changed or unknown version, **Try saved state** asks the
   device to restore it. **Controls only** omits the private state.
   **Reset device** drops settings and mappings. **Drop insert** removes
   that stage. Choose **Check choices** after making changes.
5. Confirm the import, including any replacements, then choose **Open rack**.
   Automatic loading stays off. Bindings wait for matching macros in the
   new score. Keep the original file in case you need to try another build.

An agent can also [find a moved plugin or choose a substitute](agents.md#the-mcp-server).
An Audio Unit needs macOS. A substitute starts with its own defaults.

### Hosted plugin macros

Start a plugin preview, then open **Hosted plugin macros** in **Live**.
Choose a knob, the device or insert, and a continuous parameter. Enter
its values at 0 and 1. Reverse the endpoints for an opposing movement.
**exp** requires two positive values. Use **Add unassigned macro** if
you want a control that moves only the plugin.

**Bind preset pair** maps differing numeric controls shared by two
local rack presets on the same plugin version at the same chain position.
Older presets can supply only the settings they explicitly saved. Binary
state, switches, stepped controls and existing automation stay untouched.
You can bind up to eight controls per device. Studio saves each mapping
with this score’s local workspace. The mapping stays on this computer
when you share the score. **Unbind** restores the device's manual value
and removes the saved mapping.

Reopen the [saved rack](#plugin-racks) to use the same sound next time.
Studio reconnects the matching controls even if you changed a macro
curve. If you move an insert, its bindings follow it.
Removing an insert removes its bindings.

Open **Hosted plugin macros** even while the rack is closed to see which
devices to reopen. Studio checks the track, plugin location, class,
binary version, insert position and parameter. If a match fails, Studio
leaves the binding inactive and shows the reason. Once the control is
available, use **Restore binding**. **Forget binding** deletes an
inactive mapping. Both actions are available through
[`studio_sound`](agents.md#the-mcp-server).

Live devices receive the knob position once per audio block. For
[freeze](exporting.md#freeze-a-clap-or-vst3-plugin) or a new named preset, keep
your recorded macro pass and choose **Print saved curve** on each bound
control. This replaces that binding with a plugin automation lane. Later
edits to the score curve leave the printed lane alone. Printing keeps
the original points, approximates curved moves with up to 16 linear
segments per interval and draws steps over one tick. If the result exceeds
128 points, simplify the score curve first. The binding remains active
when printing fails.

## Patterns

In the Clip tab, use the pattern picker to switch patterns. The toolbar shows
the pattern's timing and preview controls; **New** creates a pattern,
**Generate pattern** opens Pattern Machine, and **More** holds variation and
song placement or scene assignment controls. The grid fills the dock below.
Select a step to edit its fields below the grid.

**More → Delete pattern** removes a local pattern in one Undo step. If the
pattern is in use, Studio names the references. Select the placements and
scene bindings option to remove those placements and set the bindings to
`off`. Track chains, stingers, and MIDI mappings must be edited first. A
separate option accepts changes to chance or humanize choices in other
patterns. Undo restores the definition and its references together.

Use **New** in the Clip tab (or **Create pattern** in the pattern editor) to start a new grid. Choose its
track, name, and length (1–64 steps). The track supplies the appropriate notes,
acid, or drum pattern type, including a custom kit's lanes. Choose a scene to
create and assign together in one Undo step, or **Library only** to leave the
arrangement unchanged. The new grid opens immediately for editing. An authored
instrument's card also offers **Create pattern** for that track.

**Generate pattern** uses the song's key, scale, and meter. Choose **New idea**
for a fresh pattern, **Keep source rhythm** to reuse the onsets and velocities
of a sixteenth-note source, or **Add a final-beat fill** to replace the last
beat. Pitches are generated in the song's key. **New variation** changes the
seed. Preview or loop the idea before keeping it. Keeping creates an editable
pattern and leaves existing patterns unchanged. Source rhythms are copied into
the preview, so later source edits do not change the generated idea.

**Start with** keeps the grid empty or fills it with an editable idea: a
**Pulse**, an **Arpeggio**, **Held chords** for a polyphonic instrument, or a
drum **Backbeat**. Pitched ideas follow the song's key and the sound's home register,
including a track octave override. Backbeats use the kit's kick, snare, and
closed hat when present; other kits receive a pulse on their first lane.
The notes and any scene assignment share one Undo step. Existing parts and the
arrangement stay intact unless you choose to assign the new pattern to a scene.

Pause the song, choose a compatible track under **Hear with**, then press
**Loop part** to hear the selected grid or played performance on its own.
Library-only patterns can preview before you assign them to a scene. The
preview preserves your paused song position, score, Undo history, and unsaved
Code draft. Press the same button or Escape to stop. Changing **Hear with**
stops the previous preview; press **Loop part** again for the new sound.
Saving changes stops the old loop so you can restart with the saved notes.

In a notes grid, select a step and open **Build a chord** in its inspector.
Choose the root, chord type, root octave, inversion, and **Hold (steps)**.
**Place chord** writes the onset and holds in one Undo step. It replaces that
span; shortening clears its old trailing holds while keeping the next onset.
Use a polyphonic sound, such as Warm pad, for a chord's two to four voices.

Every chord tone appears in the grid. In Draw mode, click one to remove it or
another pitch at that step to add a voice, up to four. The inspector's **First
pitch** moves the whole voicing. Range transposition and variations also retain
all its voices and shared dynamics.

In **Variations and scene assignment**, **Assign to scene** plays the selected
pattern on the chosen track. **Stop in this scene** releases that track;
**Carry previous pattern** keeps its previous selection. Scene choices carry
forward until a later scene changes or stops them. Each assignment has Undo.

Choose a pattern from the library. The piano roll shows pitched patterns;
drum patterns show their authored lanes.

Both step patterns and played takes open in **Clip**. **Fit clip** shows the
whole phrase across the available width. **Zoom in** makes short notes easier
to grab. **Expand roll** gives the editor most of the window. Close it with
Escape. On a phone, open the **Edit** region to reach these controls.

Drag a note to move it, or drag the handle at its right edge to change its
length. Step patterns move by authored steps. Played notes keep their
original timing offset when moved with **Snap**. Choose **Off** or hold
Shift while dragging for tick-by-tick movement. In a played pattern, use
**Draw notes** to add by tapping, or open **Note list and exact values** for
numeric edits. Arrow keys nudge a focused played note. Shift with Left or
Right changes its length. One Undo restores the whole gesture.

**Show in Code** reveals the selected note or step in its owning score file.
A pattern that calls a shared phrase reveals its declaration. In Code,
place the cursor inside a pattern and select **Show clip at cursor**. Save
the draft first so the source coordinates match the saved clip.

With browser scripting on, the **Piano-roll tools** start on **Select**. Click
a cell to inspect its step without changing it, or double-click an empty cell
to add a note or hit. Choose **Draw (B)** and a click writes or erases a cell.
Press **B** to switch between the two tools. With a cell focused, **Delete** or
**Backspace** clears its step, and the left and right arrow keys select the
neighboring step. In a notes pattern, with the selected note's cell focused, the
up and down arrows transpose it by a semitone; hold **Shift** for an octave.
Without browser scripting there are no tools: a click on a cell writes or
clears it. In either mode, choose a step number (starting at **1**) to inspect
that step without changing it.

The **Velocity** lane sits beneath the pitches. Each bar lines up with a note
onset. Drag a bar or focus it and use the arrow keys to set its MIDI velocity
from 1 to 127. Editing the bar selects its step. For an exact value, use
**Set velocity** in the step inspector. Chord tones at one step share a
velocity. Held notes extend along their pitch rows. Grid lines mark beats and
bars at the pattern's step resolution. Drag the top edge of the Detail dock
upward to see more pitches while keeping the velocity lane in view.

**View register** moves the piano roll to another octave; the editor reports
notes outside the displayed register.

The step inspector sets note, tie, or rest; MIDI pitch; accent and slide;
ratchet from 1–8; and chance from 1–100%. Drum hits offer velocity levels
**1–9**, normal **x** (100), or accented **X** (127). Melodic dynamics use the
voice's accent behavior. **Pattern timing** edits swing, gate, and transpose,
and resizes patterns to 1–64 steps. Shortening removes the ending steps from
every lane; Undo restores them.

**Range editing** copies, clears, reverses, rotates, or transposes selected
steps. Copy writes at its destination without extending the pattern; overlapping
copies read the original range. Rotate wraps inside the selection. Transpose
changes note pitches while retaining articulation, rests, and ties. Drum lanes
support the first four operations. Each operation commits as one Undo entry.

**Create variation** duplicates a pattern with independent notes and no reserved
slot. Its current pitches are written explicitly, including a custom voice's
home octave. **Assign to scene** places it on a compatible track. Editing a
phrase-based pattern expands its phrase uses locally, preserving the shared
phrase and other patterns. Comments inside a phrase-use expression require a
Score edit instead of being discarded.

![GoSX Studio's piano roll and step inspector.](screenshots/studio-piano-roll-1440.png)

### Quantize

**Quantize** in the Clip tab moves every note of the pattern to the nearest
line of the chosen grid and keeps each note's length and velocity, as a
recorded take is snapped. Choose the grid, then select **Quantize**, or press
**Ctrl+U** (**Cmd+U** on Mac) while the Clip tab is on screen. In a narrow
window, open the **Edit** region first; elsewhere the shortcut does nothing.

- A played performance offers Bar, Beat, 1/8, 1/8T, 1/16 (the default), 1/16T
  and 1/32, each shorter than the loop, and a **Strength** from 1 to 100%: at
  50% each note moves half way to its grid line. A note that rounds to the
  loop end starts the loop.
- A step pattern or drum lanes offer Beat and Bar when they are coarser than
  the pattern's step and shorter than the pattern. Each note moves with its
  hold, accent, chance, ratchet, slide and velocity. Quantize never turns a
  step pattern into a performance.
- Notes that land on one step join a chord only when they have the same
  length, accent, chance and velocity, the chord stays at four pitches or
  fewer, and none of them slides or ratchets. Otherwise nothing changes, and
  the message names the note and what it would lose, for example
  `step 2, e4: after quantize, it would join c4 in a chord on step 1 and lose
  its 50% chance`.
- The velocity row moves with each note. Expression rows (`bend:`,
  `vibrato:`, `pressure:` and `timbre:`) stay on their steps, because they
  describe the step rather than the note.
- A hold (`-`) after a rest is silent. When a note lands just before one,
  Quantize writes a rest there, so the note keeps its length and the hold
  stays silent.
- When the result would not fit, nothing changes and the message names the
  note and the reason: two notes of one pitch would overlap, a note would end
  past the loop or the pattern, two selected notes would land on one pitch or
  one drum cell, or an acid step would need two pitches. Choose a finer grid,
  or move the notes apart first.
- Notes already on the grid report **Already on the grid.** and add nothing to
  the history.

Each Quantize is one source edit with one Undo entry, however many notes move.
Other programs can send the same batch edits; see
[Note batches](editors.md#note-batches-editnotes).

## Phrase generation

**Generate** creates deterministic bass phrases from a 64-bit seed, key,
scale, structure, voice, density, articulation, swing, and gate. The voice is
FM bass unless you choose another keyboard patch, the piano, or acid. Eight
scales and 8, 16, 32, or 64 steps are available. Seeds remain exact even above
JavaScript's integer precision limit. The articulation settings write accents
and slides for every voice, but only acid sounds an accent.

**Preview phrase** leaves the open score unchanged. The preview belongs to
your browser session and expires after thirty minutes. Open **Mutate or evolve
the first bar** to select an operation or generation index. Check the steps
that must remain locked. A variation preserves those steps and the preview's
other patterns and arrangement. If an operation requires changing a lock,
Studio reports the conflict.

**Replace open score with this phrase** applies the complete reviewed preview.
It checks the original revision; it cannot overwrite another editor's save.
**Undo** restores the previous score.

## Wingbeat visuals

Open [Side Street](../../examples/detail/side-street.cicada) in Studio
and choose **Wingbeat** beside **Export**. Press **Play**. Watch the low
notes light the center, the higher voices trace wings and the drums
send out rings. During native playback, Wingbeat follows notes as clips
and scenes start. Turning a hosted plugin control sends a ripple through
the wings. The output level and brightness shape the ribbons as the sound
changes. The readout shows played notes. Use [proof](agents.md) to
measure pitch in the rendered audio.

1. Choose **A** and **B** from Iris, Ember, Tidal and Halo. Drag **Morph**
   to blend their shapes and colors. The mix lasts for this session.
2. Select **Fullscreen**. The controls fade out. Use the left and right
   arrows to morph, Space to play or pause and Escape to return. Move
   the pointer to reveal **Exit performance**. If the host blocks
   fullscreen, the performance fills the Studio window.
3. Leave **Record** on **Playback only** to exclude external sound.
   For a mic or instrument, enable input in **Audio** and apply the
   settings. In Wingbeat, choose **Playback + input 1**, **Playback +
   input 2**, another available input or **Playback + stereo**. Set
   **Input gain** for the movie.
   A single input plays in both channels. Stereo keeps left and right.
   Check **Separate WAVs** to save the stereo program and a dry mono
   track for each selected input. Input gain changes the movie mix.
   The separate tracks keep the original input level.
4. Choose **Record set** before pressing **Play** or during playback.
   Close Wingbeat to launch clips and adjust racks. The red dot on its
   button stays on. Reopen Wingbeat to change the blend or presets.
   Pause and resume to skip a break. Loops and jumps stay in the movie.
5. Let the last effects ring out, then choose **Finish & export**.
   Playback can continue. Choose **Download MOV** when ready. Studio
   also keeps the file in `exports/` beside the score. Choose **Finish
   WAVs** instead to skip the video and save just the audio. Without
   **Separate WAVs**, this writes a single stereo mix.

**Record set** captures the native player’s stereo output after hosted
plugins, with the visual changes you made. A selected input adds the
dry signal once. Muting the headphone monitor still records it. Monitor
gain, amp and vocoder settings affect listening only. Use headphones
to keep the backing out of a live microphone.

If the Windows microphone and speakers run at different rates, Studio
converts the input to the speaker rate for monitoring and recording.
For example, **48 → 44.1 kHz** means the mic runs at 48 kHz and the
movie uses 44.1 kHz. Windows device settings stay unchanged.

The input meter shows the selected signal after gain. Wingbeat uses
device timing and the recording offset from **Audio**. Positive offsets
move late input earlier. **Device latency unknown** means only the
callback period and manual offset are available. Check a loopback
recording before a show. Finish or discard before changing devices,
buffer size or timing.

Time with playback paused or stopped stays out of the movie. The
separate browser audio engine cannot record a set. **Discard** asks
for confirmation before dropping the current recording.

### Route and arm an interface

To record vocals on input 6 and stereo keys on inputs 7 and 8, select
your interface in **Audio**, enable input and apply the settings.

1. In Wingbeat, open **Input routing**. Type `Vocal` in **Track**. Choose
   input 6 and leave **Right** on **Mono**. Choose **Add track**.
2. Add `Keys` with **Input** 7 and **Right** 8. You can select any two
   distinct channels in either order. Choose **Arm** on each track you
   want in this recording. **Disarm** leaves the track ready for later.
3. Check that **Record** says **Playback + armed tracks**. Choose
   **Record armed** and start playback. Watch each armed track's meter.
   The movie mixes mono tracks to both sides and keeps stereo pairs in
   order. **Gain %** changes that mix. Reusing an input on multiple tracks
   adds it to the movie once per track.
4. Choose **Finish WAVs** for the stereo program and the dry recordings,
   or **Finish & export** to include the movie. For this setup you get
   `program.wav`, `track-01-Vocal.wav` and `track-02-Keys.wav`.

For a long set, leave **WAV parts** on **Auto** to split just before the
stereo WAV reaches the RIFF size limit, or choose 10, 30 or 60 minutes.
The setting applies when you finish or recover a multitrack set. Every
track splits at the same sample. The movie stays in one piece. Choose a
part in **Last WAV export** to download its program and inputs. If a
split would produce more than 1,024 WAV files, recover the original set
with longer parts or **Auto**.

Track names can match score tracks or identify new recording tracks.
Export leaves the score alone. **Edit** changes an assignment
and disarms it on save. **Remove** clears the assignment. Routing stays
with this score, input device and channel count on this computer.
Reopening Studio starts with all tracks disarmed. Routing stays fixed
during recording and export.

Cicada accepts up to 64 inputs from one native interface. Arm up to
64 mono channels in total, counting each stereo pair as two. The
operating system may expose fewer channels than the physical interface
has. The headphone monitor and individual vocal and scene takes still use
the first input pair. To capture a different input, use Wingbeat.

### Edit synchronized takes

Record two passes with the same input names, then use the middle
of the second pass for both tracks.

1. In **Wingbeat**, finish the first multitrack recording. Open
   **Take lanes**, select the export and check its target tracks.
   Choose **Place in arrangement**. Studio keeps one dry Session take
   per track. It creates missing audio tracks and converts a song of
   scenes to an arrangement. The stereo program stays out of the score.
2. To punch in on the second pass, select **Playback + armed tracks**
   or an input with **Separate WAVs**. Check **Punch in** and enter
   the start and end in song ticks. For example, 960 to 1920 selects
   the second quarter note of the song. Play through both boundaries.
   Finish the recording and place it. Only the selected range changes.
   Recording continues until you finish. Both sides of the punch stay
   available for trimming and crossfades.
3. In **Take lanes**, choose either retained pass. The green bars show
   which parts are in the current comp. Drag across a waveform or type
   the **In** and **Out** ticks. A selection includes its first tick and
   stops just before the last. **All tracks** switches the pass together.
   Choose a single track to replace just its phrase.
4. Adjust **Gain dB** and **Crossfade ms**, then choose **Comp selection**.
   A crossfade uses the audio available on both sides of a cut.
   Each placement or comp is one Undo step. You can also edit the
   retained phrases in **Takes**. The original recordings stay intact.

Track names become lowercase. An instrument named `bass` keeps playing
and the recording goes to `bass-in`. The first recorded transport tick
anchors all tracks. A seek or loop during recording stays in the linear
performance. Older exports without timing metadata start at tick zero.
Keep all numbered WAVs and `lanes.json` together under `exports/` beside
the score. Studio checks each part against its stereo program before
placement. It joins the dry parts into one retained take per track. You
can punch or comp across a split and reopen the project without the export.

Use the recorded tempo, meter and sample rate. Stereo comps preserve
both channels and use fixed timing. Studio prints in blocks and uses RF64
when the audio outgrows a standard WAV. Allow disk space for the originals,
retained copies and new prints. Placement stops at the end of the
arrangement. The project keeps the full dry recordings on disk.

### Recover an interrupted set

1. Reopen the same score on the same computer. Open **Wingbeat**.
   Interrupted sets appear automatically. Choose **Recovery** to refresh.
2. Select the set by date and time. Check its duration and input.
   **Incomplete ending skipped** means Studio found a partial last write.
3. Choose **Recover video** for the original performance and any separate
   WAVs, or **Recover WAVs** for audio alone. You can disconnect the
   interface before recovery. The recording contains the played sound
   and visual changes. You can recover it without reopening the plugins.
   Recovery leaves the score unchanged.
4. Download the files or find them in `exports/` beside the score. Each
   multitrack set has a folder with `program.wav` and named tracks or
   numbered input files. A video export adds `performance.mov`. All WAVs
   are 32-bit float at the player rate. Long files split before 4 GiB.
   Join numbered parts of each track in order, without crossfades.

**Saved** shows how much of your performance has reached disk. Studio
writes a checkpoint every half second of aligned sound. A crash can lose
the unfinished checkpoint, input waiting for timing correction and audio
still queued for disk. Quitting normally flushes the last partial block.
A set that ends before the first complete write may have no usable audio.

Studio keeps interrupted sets in your local profile, including any
selected mic or instrument audio. Cancelling an export or running out
of disk space leaves saved checkpoints available for another attempt.
A checksum failure stops export and keeps the original. A successful
export or confirmed **Discard** removes the recovery copy.

Allow room for both the recording and the export. At 48 kHz, the audio
in the recovery copy takes about 23 MB per minute for a stereo mix or
46 MB per minute with the direct **Separate WAVs** option. For routed
tracks, allow 23 MB per minute for the program plus 11.5 MB per minute
per armed channel. Visual data and the finished export take extra space.
A single set can span up to 4,294,967,295 sample frames, about 24 hours
51 minutes at 48 kHz. Finish a set before reaching this limit.

### Export the arrangement

**Export video** renders the saved arrangement at 48 kHz with a
three-second tail. Choose **Sweep to B** first for a gradual change
to B across the song. This render uses the saved tempo map and skips
live launches and unsaved plugin changes.

Both options produce 720p JPEG video at 30 frames per second. Allow
space for the movie and temporary audio. Live audio uses 32-bit float
stereo at the player rate, about 23 MB per minute at 48 kHz before
video. Cancelling a render keeps the last completed download.
[Agents](agents.md) can perform and record through `studio_sound`.

## Live performance

![GoSX Live performance with scene launches, note input, and MIDI learning.](screenshots/studio-live-1440.png)

**Live** plays the track you choose under **Keys play** from the A/W/S/E/D/F/T/G/Y/H/U/J/K
keys or the onscreen keyboard. That list offers piano, modeled keyboards,
authored instruments, acid, and pitched samplers. The named drum pads play
the track you choose under **Pads play** and show their General MIDI
note numbers. The live input header shows the selected destinations and MIDI state. Press **Play** first; changing tracks, leaving the panel, or losing focus
releases held notes, and **Release notes** releases them on demand.
The launch matrix queues scenes or individual slots with the selected timing;
mint marks a playing slot and amber marks a queued slot. Its forms also work
without browser scripting.

Select **Enable MIDI** and use **MIDI setup** to choose expression and launch timing, learn mappings, or bind score ports to devices. **Enable MIDI** connects the macOS app directly to CoreMIDI when Web MIDI is
unavailable. Inputs appear automatically when connected and disappear when
unplugged; their held notes are released. **Disconnect MIDI** closes the input
port. Leaving Live or closing the app also closes it. Bluetooth MIDI inputs
already connected in macOS appear through the same CoreMIDI path; Cicada does
not pair Bluetooth devices.

Held notes keep a short lease in the audio service. If the Live client crashes
or stops responding, the service releases its notes after five seconds and
rejects late commands from that client. Notes held by another connected Live
client continue sounding.

In browsers with Web MIDI, **Enable MIDI** asks for browser permission without
system-exclusive access. Both paths retain note on/off, control changes, pitch bend, channel and
polyphonic pressure, sustain, and MPE setup. Notes play the selected pitched
track. On channel 10, General MIDI drum notes play the selected drum track and
other notes are ignored. Live honors All Sound Off and All Notes Off for the
sending device and channel. The selected expression mode separates ordinary
channel controls from MPE member and master controls. The native input requests
MIDI 1 protocol conversion from CoreMIDI; it does not claim MIDI 2 expression
support. Web MIDI also supplies MIDI 1 packets. System-exclusive messages are ignored.

Single-asset sampler tracks support live and recorded pitch bend and pressure.
Playback speed saturates at the sampler's supported limits. Sample-pack tracks
support note articulation and per-note vibrato capture with the depth slider
or an unassigned MIDI mod wheel. [Perform legato, staccato, and vibrato](recording-instruments.md#perform-legato-staccato-and-vibrato)

#### Record over a loop

1. Select a pitched placement in Clip and choose **Record over clip**. Studio
   starts the backing loop and opens recording controls above the piano roll.
2. Play when the loop restarts. The next restart ends the pass and releases
   held notes at the boundary. You can also select **Finish pass** early.
3. Review the captured notes in Clip, then choose **Keep as new layer**.
   Studio adds a companion track with the selected
   track's sound and opens the performed clip. The clip starts at the
   loop's start so late entries keep their place in the song. Record again
   to keep another layer. Each kept pass has one Undo entry.

For a loop you set in Arrange, open Session, choose a pitched track and use
**Record into loop** and **Finish note take**.

For a scene-based song, Studio first checks that converting the arrangement
to placements preserves the backing audio. If the check fails, the take
stays available for review. **Record notes** remains available when you
want to replace a destination pattern.

For microphone or instrument audio, select **Use song loop** in Takes to
copy the range into Punch in and Punch out. The audio recorder uses its
usual count-in and pass controls.

#### Record and Arm

Select a parameter, scene, slot, track stop, or transport target, then **Learn
next input**. Parameters learn controller messages; launches learn note
messages. **MIDI launch timing** uses the score's `live { land = ... }` setting
by default, or chooses next beat, next bar, or one, two, or four bars. The Live
launch matrix also offers the score default and timing overrides. Mapping and
track selections are saved in this browser. **Clear mappings**
removes them. Browsers without Web MIDI can still use keyboard and drum pads.

Choose the pattern destinations after **Keys play** and **Pads play**. Each picker
lists patterns on that track first, then unused compatible local patterns marked
**library**. Use **Create pattern** in Live to make an empty library pattern
without assigning a scene. A pattern used only by another track is not offered
as an unused destination. Imported patterns need a local copy before recording;
patterns in another project source still require that file's revision receipt.

Press **Play**, then select **Record notes**. **Finish note take** retains a private copy for
review. The trace shows original note starts, held lengths, and velocities;
**Inspect notes** shows exact timing at 960 ticks per beat. Estimated releases
are marked. A local desktop profile also keeps interrupted takes and recovery
copies across restarts; closing a browser tab does not apply a take to the score.
Keeping a take replaces its selected patterns. An unused destination stays in
the library and uses no launch slot until you arrange or assign it. The take is
checked against the selected sound again before commit; unsupported notes or
expression leave the retained take available for review.

Transport observations retain the time and tempo of the rendered position.
Polling an old observation does not refresh its clock. Native MIDI correlates
that time with the input timestamp; browser clocks include the reported render
age and estimate response transit from half the request's round trip. Note
timing extrapolates at most 250 ms from the observation. An upcoming authored
bar tempo is carried with the observation when it is within 350 ms, so notes
and playheads cross that boundary at the new tempo before the next poll. This
does not predict a later live edit or scene launch. A moving playhead
becomes unavailable when its audio clock stops updating; a paused position
remains visible. This software alignment does not measure device latency.

**Keep played timing** writes independent note starts, releases, velocities,
and supported controller gestures as a performance pattern. Chords can have
different starts, held lengths, bends, pressure, and timbre. MPE member controls
remain attached to individual notes; master bend, pressure and timbre become
shared lanes. Ordinary MIDI channel bend, channel pressure and CC74 use a
shared lane too; polyphonic aftertouch stays with its note. Channel pressure
and polyphonic aftertouch remain independent, with the larger value heard.
Movement after note-off is retained without stretching the gate.
Finish the take after the release-tail movement you want to keep.
All destinations use the first note or shared gesture's bar as a common
origin. The final release or shared movement rounds the loop up to a whole bar.
A zero-length hit gets a one-tick gate. Existing pattern transpose, swing,
and gate settings do not alter the
captured pitches or timings. Scene assignments and the song's lengths stay as
authored; a short song block can end before a long performance finishes.

In **Patterns**, select the performance to inspect its trace, edit each note's
MIDI pitch, start tick, end tick, and velocity, add or remove notes, or change
the loop length. **Note gestures** shows the selected note's held controller
values. Select a point to edit its tick after the note starts, bend in cents,
pressure, timbre, vibrato depth, and rate. Add or remove points with Undo.
Large takes use a paged table; the overview retains local extrema without
changing the recorded data. Moving a note carries its gesture offsets.
Shortening refuses to discard held notes or gesture points. Choose **Hear with**
and **Loop part** to audition its full loop independently of the arrangement.
Each edit has Undo. WAV, stems,
MIDI, and the portable audio kernel retain the performed gates and velocities.
WAV and stems render the gestures. MIDI exports them as independent MPE
channels with MIDI 1 controller precision; see [MIDI export](exporting.md).

Grid notes, chords, drum hits and dynamics, range edits, timing and resizing
save to the pattern's owning project file. Drum lanes and shared-phrase guidance
remain visible when their definitions live in another file. Rapid drawing and
Undo advance through their own confirmed saves; an outside source save stops
queued gestures for an explicit refresh. Failed grid inputs stay available
beside the editor's feedback. Imported definitions need a local variation first.

Performed note edits, individual and shared gestures, lane creation and binding, and
loop-length edits save to the project file that owns the performance. Each
change has one Undo step, including phrases in secondary files. Studio checks
the full project version shown by the form; an outside save refuses the edit
and keeps the outside file intact. Inline feedback keeps failed inputs
available to review before refreshing. Imported library definitions remain
protected; create a local variation before editing them.

**Hear with** stays with the phrase as you select and edit notes, individual
gestures, shared lanes and timing. Changing the audition sound keeps local
draft inputs mounted and adds no browser history entry. The choice is carried
in the editor URL for refresh and reopening; it does not change the song's
track assignments. Destination pickers remain independent choices.

**Shape pitch** develops a played melody without editing notes one by one.
**Shift notes** moves every note by a nonzero −48 to +48 semitones. Select a
note, then **Mirror around** that pitch to turn rising intervals into falling
ones and falling intervals into rising ones. Chords mirror with the melody.
Timing, gates, velocity, shared lanes, vibrato and recorded pitch bends stay
as played; mirroring note intervals does not reverse a bend's direction.
The editor refuses a transformation that would put a stored or sounding
note outside MIDI 0–127, including the pattern's existing transpose. Each
operation has one Undo step and affects every use of the pattern. Create a
variation first to keep the original. Imported phrases offer that local-copy
workflow instead of changing their library.

**Shape time** develops a played phrase at a different pace: choose half,
two thirds, one and a half, or twice its current duration. The loop, note
starts, gates, individual gestures and shared gesture lanes move together.
Pitch, velocity, controller levels, vibrato rate and project tempo stay the
same. **Loop part** auditions the new full loop; one Undo restores the exact
previous score. Owned secondary score files are supported too.

Times round to the nearest tick. Controller samples that land on the same
tick keep the later value; every note retains at least a one-tick gate.
Compression refuses overlapping repeated pitches instead of discarding notes.
Existing song blocks keep their start and length, so lengthen a block when
you want to hear a newly expanded phrase in full. Make an independent variation
first when only one use should change. Imported library patterns remain
unchanged; **Create a local variation** opens their variation form directly.

Open **Use this pattern** in either the grid or played-timing editor to bring
the phrase into your song. **Create variation** copies the complete pattern
without changing its existing uses. This also works for unused patterns in
secondary files and pinned libraries. **Hear with** chooses the sound whose
register resolves the copy's relative notes; that sound stays selected when
the local copy opens. The copy contains resolved notes, phrases, timing and
gestures, with absolute pitches and a free slot when assigned. Instrument
settings remain shared. A sound check confirms that creating the copy leaves
the existing song intact. The original files and library pins stay unchanged;
one Undo removes the local copy. For a scene song, choose a compatible
track and scene, then **Assign to scene**. The assignment replaces that track's
part everywhere the scene is used; Stop releases the track and Carry keeps
its earlier selection.

The grid editor shows its cell timing and full loop duration. Triplet,
dotted, and tuplet grids keep their authored timing; fractional beats are shown
exactly. The step numbers count cells, whose lengths can differ between patterns.

For a named arrangement, **Place in song** adds a use of the selected pattern.
Its default start is after the last placement, and its length is the phrase's
exact loop length, including its authored grid. Choose another start or length
before placing it. Existing uses link to their arrangement blocks. Editing a
pattern changes all its uses;
create a variation first when you want an independent phrase. Assignment,
placement, and variation each have one Undo step.

To develop just one block, select it in a named arrangement and use
**Vary this phrase** → **Make independent variation**. The new local pattern
replaces that block's content while its start, length, track and other uses
stay intact. **Edit _name_** then opens the copy in the pattern editor. Its
notes, velocities, gestures, grid and timing remain editable. Sound settings
still belong to the same instrument.

The copy includes the resolved musical material, so a phrase in another
project file or an imported library can become an editable local variation.
The copied notes use their current absolute pitches.
The original definitions and library stay unchanged. A render check verifies
that creating the copy preserves the song's sound; a failed check saves
nothing. One Undo restores both the pattern and the placement assignment.

**Shared gestures** lets one lane shape several notes and their release
tails. Create a lane, select each note and choose **Bind note**, then edit
the lane's bend, pressure and timbre points. Times are measured from the loop
start. Moving a note keeps its binding and leaves the shared curve in place.
Each note retains its own gestures and vibrato. Bend adds, pressure uses the
larger value, and timbre adds around its neutral center of 0.5. The curve
starts neutral on each loop unless a point at tick zero sets its initial
values. Unbind all member notes before removing a lane. Every edit has Undo.
Live MIDI capture creates these lanes automatically, with separate identities
for each input, ordinary channel or MPE zone, and reconnect. Ordinary channel
lanes are named `midi-1`, `midi-2`, and so on; MPE lanes use `mpe-1`, `mpe-2`.
The retained-take review shows each lane's
membership, point count and final movement. Keeping played timing coalesces
samples at the same musical tick; private recovery keeps every raw sample.
Lanes that stayed neutral need no binding in the saved pattern. Shared movement
requires **Keep played timing**; the step-grid option refuses to discard it.
During live input, ordinary channel and MPE master controls keep shaping
release tails on authored synths and acid. Note controls freeze at key release,
including polyphonic aftertouch under sustain. Reconnecting an input starts
a separate shared address; old tails retain their last controls. The saved lane
uses the same layering during playback and export.

Played timing supports modeled keyboards and piano, authored pitched
instruments, samplers, sample packs, and acid. Each uses its voice's mono or
polyphonic policy.
It supports up to 512 notes and 65,536 gesture samples per pattern, subject
to playback density limits. Acid keeps pitch and vibrato; authored synths
also expose pressure and timbre to their graph. Polyphonic authored synths
with gestures use the four-voice pool and its existing stealing policy.
Modeled piano and keyboard voices currently accept notes without gestures.
Both timing choices write each destination in its owning project file, including
takes spanning several files. One Undo restores the whole take. Imported library
sources remain read-only; create a local variation before recording into them.
Overlapping gates of the same pitch need separate
tracks. Drum performances and unsupported expression are refused
with the retained take intact. Values hold between gesture points. Capture
coalesces samples at the same musical tick to their final state while the
private raw take keeps every original sample. For step patterns, expand **Snap to the
existing step grid** and choose **Commit notes to patterns**. This quantizes
starts, uses the destination's saved length, and checks for collisions before
writing. Drum hits retain their separate lanes in this grid workflow.

**Check current patterns** validates both timing choices without changing the
score. A take remembers the project version from the start of recording, even
if another editor saves while a note is held. Review warns when any source has
changed or an older recovery copy has no project version. Check the current
instrument and destinations before keeping played timing or choosing
**Apply notes to current score**. A further save refuses the edit and retains
the take. **Undo** restores the previous pattern source;
**Discard note take** closes the retained copy without writing notes. Recovery
history remains private to the workspace owner.

## Mixer and instruments

### Arrange a passage in Ensemble

Open [Sea Glass](../../examples/songs/sea-glass.cicada) and choose **Library →
Sounds → Ensemble**. You can also open Ensemble from a played pattern.
Select a pattern and press **Load**. Brighter marks show harder attacks.

1. Load `call` and choose **Voice**. Pick `question`, type `oo-ah ee oh`
   and set **Harmony** to −12. Press **Preview score** to see the changes.
   **Apply** adds an editable Cantabile instrument, track and copy of the
   melody. The reprise stays as written. One Undo removes the whole edit.
2. Load `tide` in **Guitar**. Try alternate strokes 18 ticks apart with
   30% mute. The picking order reverses on chords and skips single notes.
   A zero drive leaves the amp out. A zero bend keeps existing gestures.
3. In **Section**, double the same passage with two bowed players. Each gets
   an independent sound and part. Select both tracks in **Stage** to place
   them left and right. Depth changes their direct levels and room sends.
   The next section in the same room uses the existing reverb settings.

**Touch** reshapes the original pattern's dynamics and timing. **Motif**
adds a quieter answer or reverses the phrase. These edits affect every
placement of the pattern. To hear an answer that extends past a placement,
lengthen the placement. **Conductor** writes a tempo at each bar line and
optional level curves for up to six tracks over up to sixteen bars.

**Voice** uses one vowel per onset. A chord shares a vowel. Hyphens and spaces
split syllables and `_` carries the last vowel. The score stores editable
bend, pressure and timbre points. It does not synthesize consonants or keep
the lyric text. Start with notes free of existing gestures.

For a recorded sample pack, **Players** lists the section sizes in the
current score. Select a part to see its settings. Other parts that share
its sampler light up too. Set **Players per note** and **Voice reserve** together.
A section of eight needs sixteen voices to overlap two notes. All tracks
using that sampler inherit the edit. Multiple players use the native engine.

#### Give several parts the same groove

Try [Side Street](../../examples/detail/side-street.cicada). Load `riff`, use
`pocket` as the guide and check `low`. Set timing to 100% and velocity
to 65%. Listen for the piano and bass falling behind the kick on the
offbeats. To check the pitches, run
`cicada prove examples/detail/side-street.cicada --unpitched shaker`.
The shaker plays filtered noise.

1. In **Ensemble → Groove**, load a played pattern such as a bass line.
   Choose another played pattern as **Groove source**. Try a loose hi-hat
   take on a 1/16 grid with 80% timing and 50% velocity. Each target follows
   the guide from the start of its own loop. Empty guide steps leave notes
   alone. Set either amount to zero to keep that part of the performance.
2. For swing without a guide, choose **Grid swing**. Try 58% swing, or use
   50% swing and 100% timing to straighten the attacks.
3. Check any other parts to change together, up to 16 including the loaded
   pattern. Leave the guide unchecked. **Preview groove** shows the timing
   and velocity changes for each part. Choose one to four bars that contain
   the parts and press **Prepare A/B**. Press **Play** and switch between
   the saved song, the preview and the difference.
4. **Apply reviewed groove** saves the preview across all placements in one
   Undo step. If you adjust the controls, preview again to hear and save the
   new settings. If any part would stay unchanged, overlap another note of
   the same pitch or run past its loop, the batch stops without writing.

Chords keep their spread and relative accents. Pitches and note lengths
stay the same. This tool works on played patterns. For the equivalent
agent edit, see [the `applygroove` example](agents.md#intents---json).

### Build a sound that changes with your touch

1. Open **Library → Sounds**, choose **Keys** and search for `felt`. Select
   **Felt tines** and choose **Shape & layer**. Each of the 50 factory sounds opens
   in the designer. You can also open **Sound designer**
   directly to start with two layers.
2. Choose **Wire harp** for **Layer B**. Try **Rise** to bring out the
   strings on harder notes. **Soft** and **Hard** set the percentage of B
   at either end of the velocity range. **Fall** reverses the fade.
   **Even** mixes both sounds equally at every velocity.
3. Adjust each layer separately. **Reset** restores that sound's defaults.
   Choose **Off** on B to keep A alone. Layer A sets the octave and whether
   you can play chords. A mono sound in B follows each note of the chord.
4. Choose **Render preview**, then play the result. Compare the soft and
   hard notes or switch to the held note to hear the release. Changing a
   control clears the old preview. The song stays unchanged.
5. Name the instrument and track. **Edit graph** opens the full source so
   you can replace oscillators, change the filter or add modulation.
   **Add to song** writes the instrument and track in one Undo step.
   Your score owns the complete sound. Edits leave the library original intact.

### Blend four tones in one voice

In **Sound designer**, choose **Canopy · Sound maps** for Layer A. Tap
**Rosewood** and render a preview. Then drag the dot toward **Porcelain**
and render again. Use the two **Blend** sliders for precise changes with
the arrow keys. The center gives each corner a quarter of the blend.

The four tones share a pitch and envelope. Play harder or add pressure to
bring out the overtones. You can put a different map in Layer B and use
**Rise** to move between the two maps as you play harder.

After **Add to song**, automate `blend_x` and `blend_y` to move across
the map during a held note. For example, on a single-layer track named
`bells`, these lanes start at the lower left and end at the upper right.

Here is a complete example with four simple tones.

```cicada
cicada 2
tempo 96
instrument corners {
  param blend_x = 0.5
  param blend_y = 0.5
  voice poly {
    let lower = sine(pitch) * (1 - blend_x) + sine(pitch * 2) * blend_x
    let upper = sine(pitch * 3) * (1 - blend_x) + sine(pitch * 4) * blend_x
    let tone = lower * (1 - blend_y) + upper * blend_y
    out = tone * adsr(gate, 8ms, 100ms, 0.8, 400ms) * velocity * 0.3
  }
}
track bells corners {}
pattern ring { c4 - - - - - - - - - - - - - - - }
scene phrase { bells = ring }
song { phrase*2 }
automate bells.blend_x { @1.1.1 0 @2.1.1 1 smooth }
automate bells.blend_y { @1.1.1 0 @2.1.1 1 smooth }
```

On a two-layer track, use `a_blend_x` and `a_blend_y` for A or
`b_blend_x` and `b_blend_y` for B. Open **Edit graph** to substitute
your own oscillators for any of the four tones.

### Make a family of game sounds

Open **SFX designer** from the instrument library or Ensemble. Try **Pad
collision**, set pitch to −4 semitones and press **Preview**. Use **Next
take** to compare related hits. Change the material from polymer to leather
to soften the high frequencies. Length changes the envelope inside a fixed
two-second file. Texture controls the noise layer. Each family opens with
its factory settings, so save a sound before switching families.

**Save WAV** and **Save score** export the selected take. The score contains
an editable instrument, a pattern and a track routed to the SFX bus.
**Export family ZIP** always starts at take 1 and includes the requested
number of takes, up to 16. Keep the same seed and controls to reproduce
a take. Variation at zero makes every take identical. See the
[batch commands](agents.md#game-sound-banks) to regenerate a bank.

To put a sound on the timeline, choose a placement name, an audio track
and a start such as `@3.1.1` under **Place in arrangement**. Choose
**Keep in song**. Studio saves the selected take as a stereo WAV in
`audio/prints` with a copy of its settings. A scene song converts to an
arrangement in the same edit. **Undo** restores the score. The WAV stays
available for **Redo**. To retrieve the settings, select the print in
**Recover recipe from a local WAV** and choose **Recover settings**.

**Download crowd vocal template** opens up a separate recording project.
Save the score, open it in Studio and choose **Record & comp vocals**.
Use the two synthesized vowel tracks as timing guides. Record the caller,
then record independent responses for the west and east stands. Try letting
the second stand enter about 100 ms later. Record a separate swell on
`roar`. Mute both guide tracks to hear only the performances. Use **Add
vocal chain** on the caller if the consonants need more control.

### Build a sound and check a master

Open a track’s **Device** panel and choose **Open Sound desk**. Studio keeps
that track selected as you try sounds. You can also start from Instruments
or Project libraries.

1. Pick a factory sound, start with **+ New instrument**, or choose **Open
   a saved patch**. Paste a patch code, select a JSON file or open a Sound
   desk ZIP up to 1 MiB. Studio reads only the root `patch.json` from a ZIP.
2. Choose an instrument and phrase. The audition lasts two bars at 128 BPM.
   Mono voices play the highest note at each attack and end the previous
   note when a new one starts. Saving the patch saves this reduced phrase.
3. Set the tone, level and pan. Choose an insert chain and set the echo
   and plate sends. A send at −60 dB is off. Choose **custom** and expand
   **Edit insert order** to combine up to six distinct factory inserts.
   **Customize effects** makes the settings editable and allows repeats.
4. Choose **Update sound** to refresh the player, note display and score.
   **Prepare A/B** uses your current settings to compare the processed
   sound with a dry copy. The dry copy bypasses inserts, sends and the
   audition master. **Play** starts the comparison.
5. **Rename patch** sets the display title and file name. **Save patch**
   downloads JSON with the current settings and phrase. **Save WAV** gives
   you a 48 kHz, 24-bit stereo audition. **Save project** includes the
   editable score, library pins and patch. Save files before leaving Studio
   if you want to keep working on them later.

#### Build your first synth

1. Choose **+ New instrument**. Press C4 on **Try your edits** to hear the
   single sine wave. The first press renders the note in Studio. The keys
   play one at a time, even for a polyphonic patch. Use **−** and **+** to
   shift octaves. Choose a chord phrase to check polyphony.
2. Turn Source 2 on by selecting **sine**. Set Fine to 7 cents. Play the
   same key and listen for a slow pulse as the two pitches drift apart.
   Turn on Source 3 for a third layer. Noise ignores tuning.
3. Try a saw wave. In Filter, lower Colour and raise Sweep to hear the
   filter open as the note starts. Set the attack, decay, sustain and
   release in Envelope. In Modulation choose pitch and slowly raise Motion
   to introduce vibrato. The rate sets how fast it moves.
4. Under **Effects chain**, choose **Soft drive** and press **Add effect**.
   Add **Low cut**. Move it earlier to cut the bass before distortion.
   Duplicate a processor to give the copy its own settings. **Bypass**
   leaves the controls in the patch and skips that processor during playback
   and session edits. **Remove** deletes it from the current design.
5. Choose **Update sound** to refresh the full phrase. The keyboard,
   **Prepare A/B**, downloads and session edits use your current controls
   even before you refresh. Use **Rename patch** to set a title and file name.

On a factory sound, **Build a synth** replaces the instrument with a sine
source and keeps the tone controls, phrase and mix. **Customize effects**
opens the current processors with their existing settings. **Start empty
rack** clears the inserts and turns off both sends.

#### Share a sound or borrow one part

1. Open **Share & remix**. Optionally add your name and a playing tip.
   Choose **Create share code**, then **Copy code**. A code includes the
   patch settings, credit, tip and audition notes. Anyone with the code can
   read and edit them. Send it through a channel you choose.
2. To open a whole sound, paste the code into **Open a saved patch** and
   select **Open code**. You can also exchange files with **Save patch**.
3. To combine sounds, open your own patch first. Paste a code or the JSON
   text under **Borrow from another patch**. Choose **Use its instrument**
   or **Use its effects**. Your title, level, pan and notes stay in place.
   If the new voice cannot play your chords, choose a single-note phrase
   first. The effects include the inserts and both sends.

**Save patch** or keep a copy of the code before leaving. The private
Studio draft expires. Your browser's address bar is not a sharing link.

#### Use the sound in the open session

Expand **Use in this session**. Choose a name prefix for a separate copy
of the instrument or rack. By default the desk uses the track name.

| Action | What changes |
| --- | --- |
| **Add instrument** | Creates an empty track with an editable graph, its controls, level, pan, inserts and sends. Play it live or add notes. |
| **Change voice** | Attaches a local copy of the instrument and sets its four tone controls. Keeps the existing mixer and patterns. |
| **Append effects** | Adds the inserts after existing effects and creates independent returns for enabled sends. Keeps the existing voice, level and pan. |

By default the desk leaves the phrase and mastering chain behind. Select
**Keep the two-bar audition phrase** to add editable notes at the end of the
song. The phrase's timing is scaled to fit two bars of the song's meter,
with pitches and velocities preserved. In an arrangement the phrase starts on
a bar boundary after the last clip. The song keeps its tempo. For a patch
with mastering enabled, you can also append the desk's mastering chain
after the current master inserts. This affects the whole mix.

On the review screen, inspect the score changes. Confirm any settings that
must be removed or changes to how the notes play. **Keep editing** takes
you back without writing. **Apply to session** saves one edit and opens
the destination in Device. **Undo** restores the previous score.

For voice and effects changes, use **Listen in this session** to compare
the saved mix with the proposed one. Pick a start bar and one to four
bars where the track plays, then press **Prepare A/B**. Each passage can
last up to 24 seconds, starting within bars 1–512 and ending within ten
minutes. Rendering preserves earlier effect tails and leaves the Studio
transport alone. If the project changes, review again before applying.

**A** and **B** switch at the same point in playback. **Level match**
turns the louder signal down and respects a −1 dBTP ceiling on both.
When either signal is below the loudness gate, only peak protection
applies. **Difference** plays half of A minus half of B, using the current
monitoring gains. **Mono** plays the average of left and right. **Sides**
plays half their difference in both speakers. These are listening controls.
They leave the saved score and audio unchanged.

#### Compare a mix with a reference

Open **Master check** and select your stereo WAV, or choose **Analyze
latest export** to check a completed Studio mix. If the saved song has
changed since that export, render it again first. Either way, you can
add a reference WAV. Studio sends uploaded files to the current Studio
server for analysis.
Each file can be up to 64 MiB at 44.1, 48 or 96 kHz. The two files can
have different lengths or sample rates.

Check the mix against your loudness target and peak ceiling. **Safe static
gain** estimates how much you can raise or lower the entire mix under the
ceiling. When the target is out of reach, lower individual peaks in the
mix or choose a quieter target. Measure the new export again.

The reference table shows mix minus reference and gives listening trims.
The six frequency ranges show each band’s share of the file’s stereo
energy. A large mono loss in one range can reveal a part that disappears
on a single speaker even when the full mix folds down well. Review the
time windows to find abrupt level changes. For larger WAV files use the
[production command](agents.md#sound-desk-and-master-check).

### Direct a stadium chant in Vocal Studio

1. In **SFX designer**, open **Vocal Studio**. Choose WAV files in one
   selection. For an announcer and three fan takes, try `caller.wav`,
   `fans#1.wav`, `fans#2.wav` and `fans#3.wav`. Files with the same name
   before `#` rotate as alternate performances of one phrase. To build
   velocity layers, choose a file in **Sample mapping**, set its recorded
   intensity and repeat for each file. Set **Velocity layer** under
   Performance to choose the closest match. Recorded MIDI root and MIDI
   note work the same way for pitched material.
2. Select the caller. Choose **Stadium PA** for the narrower loudspeaker
   sound. Keep **Clean** to hear the original tone. Set the start time,
   trim the recording and shape its pitch and length. The length control
   changes timing independently of the nominal pitch. Large pitch changes
   also shift the character of the voice.
3. Select the fans. Try 80 voices, 120 ms of arrival spread, 180 cents of
   pitch spread, pan −50 and width 35. **Duplicate phrase** adds a second
   entrance two seconds later. Move it closer and pan it right for a reply.
   Stadium sets reflections across the entire mix.
4. Set the duration long enough for the final phrase and reflections.
   **Render preview**, press play, then **Save WAV**. The renderer folds
   stereo takes to mono before placing them in the stands.
5. **Save session JSON** stores the cues and filenames. Keep the original
   recordings beside it. To reopen, select the JSON and WAV files together.
   To replace a performance, substitute a WAV with the same filename.

Preview sends the files to the Studio server for rendering and leaves the
song untouched. **Keep in song** places the stereo mix in the arrangement
with its session JSON inside the WAV. Use **Recover settings** to retrieve
the session. Keep the source takes so you can edit it again. For several
pitches and intensities per voice, see [vocal sessions](agents.md#vocal-sessions).

### Sing through the vocoder

Your voice shapes the sound of a synthesizer. **Root** and **Chord** set
the notes the synth plays. Start with **Midnight choir** for harmony or
**Robot** for a single note. Choose **Whisper** to shape noise instead.
Raise **Consonants** for clearer words. Shorten **Release** for fast lyrics,
or lengthen it to blend adjacent syllables.

1. Put on headphones and turn the monitor gain down. In **Audio**, select
   a recording input, enable it and choose the channel carrying your mic.
2. Open **Live vocoder**, enable the effect and pick a preset. Unmute
   monitoring and apply your settings. Arm a take or start playback.
3. Raise the monitor gain gradually. You hear the vocoder before the
   optional guitar amp. Cicada records the original input. Stop playback
   and disarm before changing device settings.

Live monitoring needs the native audio engine with input support. For a
take you already recorded, select it in **Takes** and choose **Vocode
whole take**. Change the settings and choose **Update preview** to
compare both players. **Save processed WAV** uses the current controls
and leaves the original take intact. **Keep in song** places the last
updated preview with its settings. Update the preview after adjusting
controls so the saved effect matches what you hear. The take preview
limit is 8,388,608
frames, about 175 seconds at 48 kHz.

For a file or a layered arrangement, open **Vocal Studio**. Select the
phrase and check **Enable on selected phrase**. Use **Duplicate phrase**
to layer a second sound. Render a preview, then save the WAV or save the
session JSON to keep editing the [settings](agents.md#vocoder-settings).

### Play the vocoder with keys

Run `make build-vocoder` with TinyGo, Go and Node.js 22.18 or newer.
Open `build/vocoder/Cicada-Vocoder.html` in Chrome. This instrument runs
locally, even offline. No song or Studio server is required.

1. Use headphones. Choose **Start mic** or **Open audio**. You can drop
   an audio file onto the instrument. Files can be up to 80 MiB.
2. Play the on-screen keys or the letter keys printed on them. The last
   note stays active. Press **Z** or **X** to move an octave. If your
   browser offers **MIDI input**, you can use an external keyboard.
3. **Record** captures up to three minutes of performance, including
   changes to the sound. With a file loaded and playback stopped,
   **Record** starts from the beginning. Choose **End take** and save
   **Dry take** and **Wet take** before closing or recording again.
   **Stop mic** releases the microphone.
4. Stop playback and choose **Render file** to export the current sound.
   With **Play changes** on, the render follows the timed sounds in
   **Performance**. **Bypass** gives you the dry signal. Monitor level
   only changes what you hear.
5. Exports are 48 kHz PCM16 WAVs. The portable instrument mixes inputs
   down to mono. Choose **Studio stereo** to put the same signal on both
   channels. Save inside your project and use **Takes → Place a stereo
   WAV** to add the performance to the timeline.

**Save patch** stores the synth settings in a small JSON file. Load it
again or drop it on the instrument to restore the sound.

### Fix a chord without singing again

1. Stop the mic or file and choose **Edit take**. The instrument loads
   a copy of your dry recording and the sounds you played. **Wet take**
   still downloads your original performance.
2. Select a timed step, play the right note, then press **Update**.
   Change **Time** in milliseconds to move the step. **Add** inserts
   the current sound at a new time. The first step stays at zero.
   **Undo** and **Redo** apply to sequence edits.
3. Turn on **Play changes** and press **Play**. Choose **Render file**
   to save the corrected audio. When **Play changes** is off, the current
   sound applies to the whole file.
4. Keep **Dry take** and **Save performance** together. The JSON stores
   the exact timing and settings for up to 4,096 steps. Open the dry WAV
   and load the JSON to edit it later. A different vocal follows the same
   timing. Playback ends with the audio.

For a starting point, open **Performance**, choose one of 16 four-bar
patterns and set the tempo from 40 to 240 BPM. **Fill pattern** repeats
the phrase across your loaded audio. With no file loaded, it fills three
minutes. Recording from the microphone restarts the pattern on beat one.

To layer a performance in **Vocal Studio**, open the dry WAV and select
its phrase. Set the mix duration to fit the changes, then import the
performance JSON under **Vocoder**. The controls edit the starting sound.
**Remove changes** keeps this sound for the whole phrase. Turning the
vocoder off removes the timed sounds too. Vocal Studio mixes up to one
minute, so use the portable instrument to render longer performances.

### Generate a take with a local Eos voice

1. Start Eos speech on `127.0.0.1` with `--open-text` and a voice you have
   permission to use. Use a trusted machine. Other local applications can
   also reach this port.
2. Start Studio in the project directory with your port and voice name.
   For example, run
   `CICADA_EOS_PORT=28461 CICADA_EOS_VOICE=announcer cicada studio main.cicada`.
3. As the Studio owner, open **Vocal Studio**. Enter one short line
   (up to 360 UTF-8 bytes) in **Announcer script** and press **Generate take**.
   Play the dry recording and save the WAV before generating the next line.
4. Adjust the new cue, then render the preview. Save the session JSON and
   keep its WAV files together. The session uses those files on replay
   so listeners need neither Eos nor your voice model.

The Studio host sends the script to its loopback speech service. It keeps
the model out of the song. Generation requires a complete mono 24 kHz PCM
response. If a phrase cuts off, split it into shorter lines.

### Record, import and reuse sounds

Use **Visual sampler** to record or drop your own WAV sounds and map them to
keys and velocity layers. Its Code view edits the same map. Save and return to
Clip to record over it with the new sound. [Visual Sampler](recording-instruments.md#visual-sampler)

**Saved soundpacks** in Sounds searches the Studio owner's local instrument
library. Filter by tags or favorites, preview a saved version, and load it
onto a track in the open song.
[Reuse a sampled instrument](recording-instruments.md#reuse-the-instrument-in-another-song)

In **Sounds → Sample packs**, prepare a recorded acoustic instrument.
Choose **Orchestral violin**, **Orchestral viola** or **Orchestral cello**
to switch between sustained bows, short bouncing strokes (spiccato),
plucks (pizzicato) and repeated bow strokes (tremolo) on one track.
In Live, choose **Articulation** before you play. In Clip, select a note
to change its stroke. Single-technique packs are available for smaller
downloads. The upright bass plays pizzicato. For winds, try flute, oboe,
clarinet or bassoon. The
catalog also includes staccato clarinet, French horn, marimba, marching
battery and short and held trumpet, horn, trombone and tuba. The marching packs include
`section.cicada` for playing a shared phrase with separate players.
Studio shows the playable range,
articulation, and download size. Use **Choose a sample pack** in Device to
keep that track selected as the destination. The preview favors a note with
recorded dynamics near the middle of the range. It plays three velocities
and holds the last note longer on looped instruments. Previews match peak
levels across packs. The score uses the pack's saved gain.
[Recorded acoustic packs](../sampler/packs.md#recorded-acoustic-packs)
**Use sample pack** installs the pinned sound and applies
it to an eligible track or creates a new track. The full kit maps the
standard drum lanes and uses Cicada's clap and cowbell for those two
unrecorded lanes. Installing a sound is one Undo step.
If another track shares the old sound, Studio reports any change to that
track. Check the notice before applying it under **Review playback changes**.
The octave selector beside the Keys destination in Live and Record over clip
shifts the typing keys and on-screen keyboard together. Use it to reach the
flute's upper register or the upright bass's low notes. MIDI keeps the pitches
sent by your controller.

**Use another catalog** accepts a catalog URL and its SHA-256 pin. Use `grand`
with the piano catalog, or `full-kit` with the drum catalog to prepare both
banks together.

**Import an SFZ instrument** in the same panel prepares mapped WAV samples
from a project-relative SFZ file. Preview the result and apply it through the
same controls. See the [SFZ support list](../sampler/packs.md#sfz-import).

Choose **Build an instrument** in Sounds to edit a native `instrument` graph.
Start with a synth patch or paste your own declaration. **Preview sound**
prepares a velocity ladder with two octaves or a held note with its release.
Play the preview in that view. **Add to song** writes the graph and its new
track in one Undo step and opens the track in Device. The graph stays editable
in Code. Save the track as a preset to reuse the sound in another song.
For a sound made from your own audio, open **Record an instrument** alongside
the builder and record hits or import WAVs.

**Mixer** shows one strip for each track, bus and return, with the master
pinned at the right end while the others scroll. Every strip has the same rows,
lined up across strips: its name, what it is (a track's instrument, **Bus**,
**Return** or **Master**), its inserts in order, its sends with their levels,
**M** and **S**, pan, then the meter beside the fader and its dB value. The
fader, the pan slider, **M** and **S** save as you use them, one Undo step for
each gesture. Open a channel's dB readout, type an exact level and press
Enter or **Set**. **0 dB** restores unity gain. Each level change has its own
Undo step. A bus level takes only the values the score supports, so its
fader shows the level and does not move; set it in Device.

Above the strips, **Show** limits the view to tracks or to buses and returns,
**Meter** shows peak, RMS or both, and **Reset peaks** clears the held peaks
and clip marks at once. These change only what this tab shows, never the
score. **Add effect** holds **Create chorus**, which adds a chorus declaration,
and **Send return**, and lists each effect that is on no insert chain.

To add an insert, open a channel in Device, choose a kind under Insert
effects, then select Add insert. The effect appears at the end of the chain;
open it there to adjust its parameters. Convolution also needs the name of a
declared impulse asset. To add a send return, open Add effect in the Mixer
tool strip, choose a return kind under Send return, and select Add return. The
new return has its own Mixer strip. It receives no signal until a track sends
to it: open the track in Device and use Send to and Add send to set its level.
A name is optional in both forms: when the field is empty, Studio names the effect after its kind (`comp`, then `comp2`).
Both changes support Undo; edition 1 asks for confirmation to upgrade the
score.

Select a strip's name to open that channel in **Device**; its strip takes an
amber edge. Selecting a placement in Arrange opens its track, and **Channel**
with **Inspect channel** chooses any other track, bus, return, effect or the
master. For a track, **Sound** includes controls for built-in voices and
declared instrument parameters. Units, ranges, and menu choices show the
values each control accepts. **Apply** saves the setting; **Use default**
removes that track's override. Each change supports Undo.

**Mix and routing** in Device holds the exact values of the selected track, bus
or master: level, pan, mute, solo, **out** and each send level. A track level
also takes `off`. Each **Set** writes one parameter. A control the source
patcher does not support shows **Not available** with the reason, and remains
available in **Score**. Ranges, units, enum choices, and On/Off controls come
from Cicada's parameter registry. A return, or an effect on no insert chain,
opens in Device with its own parameters.

**Insert effects** in Device holds the ordered **Insert chain**. Add a declared
effect such as a new chorus, move or remove stages, and follow each effect
name to its parameter controls.
Audio tracks offer **Add vocal chain**: a high-pass EQ, compressor and de-esser
in that order. A second click retains the existing vocal chain. These
processors have independent state per track;
changes are saved and recompiled. Finish a vocal take before changing saved
mixer settings. See [track inserts](../audio/mix-chain.md#track-inserts) for
processor syntax and supported controls.

In **Device → CLAP and VST3 plugins** (**CLAP, VST3 and Audio Units** on
macOS), select a trusted plugin or enter its path and click **Inspect**.
On macOS, try **CoreAudio** for [Apple's built-in instruments and effects](exporting.md#play-an-audio-unit-on-macos).
If the bundle contains several
plugins, choose one under **Plugin in bundle**. Use **Instrument** to play
the track's notes or **Effect** to process its sound. VST3 controls run
from 0 to 1. **Live preview** starts a separate worker. Use **Test note**
for an instrument or **Bypass** to compare the whole chain.

1. Choose an **Insert effect** and click **Add effect**. Repeat for up to
   eight effects. The numbered buttons show the signal order.
2. Select a numbered button to edit that instance. Use **Move earlier**,
   **Move later**, **Bypass effect** or **Remove** on a selected insert.
   If an effect crashes, the other stages keep playing. Refresh the rack
   and use **Restart effect** to try it again.
3. During **Live preview**, click **Automate** beside a control. Click the
   graph to add a point, drag it, or type its **Beat** and **Value**. Beat 0
   starts the song. Each beat is a quarter note. Use **Linear** for a sweep
   or **Hold** for jumps and switches. **Apply lane** updates playback.
   **Cancel** discards your edits. To return to the slider, reopen the lane
   with **Edit** and click **Clear lane**. See the
   [automation example](exporting.md#automate-a-plugin-parameter) for the CLI.
4. To reuse the sound, enter a new **Chain name** and click **Save preset**.
   After stopping preview, select a **Saved chain** and click **Load preset**.
   Presets store local binary paths, hashes, controls, automation lanes,
   insert bypass choices and any state the plugins can save. Recall checks
   those files first.
   Opening a score never loads a preset automatically.
5. **Freeze chain** saves the processed audio in the arrangement as one
   edit. It applies the lanes and skips bypassed inserts. **Unfreeze** restores
   the editable track. Save a preset before freezing or stopping if you want
   to bring back the live setup. See [plugin setup and limits](exporting.md#freeze-a-clap-or-vst3-plugin).

![An ordered EQ, compressor and de-esser chain on a test vocal track.](screenshots/studio-producer-vocal-chain-1440.png)
An edition 1 score shows its levels and pan on the strips without faders or
**M** and **S**. Make each change in Device, and first check **Upgrade score
to edition 2 for this change**.
The domain service performs the migration and parameter edit together.
#### PCM capture and shared sampler audition

For tap slicing, velocity layers and round robins, use **Record your own
instrument** in the Record panel. See [recording instruments](recording-instruments.md)
for microphone, WAV import and offline pack commands.

Add an edition-2 audio track and a scene, stop transport, and open **Record**.
Choose the target **Audio track** and **Scene** before arming. The backing
includes synths, samplers and existing audio clips; capture retains device input
before monitoring and mixing.
The GoSX meter surface shows track and master peaks, RMS, momentary,
short-term and integrated LUFS, loudness range, true peak, and dropped blocks.
**Reset live loudness** begins a new measurement. While the song plays,
`/api/meters` also returns an `analysis` object for the master output. Its
`spectrum` holds 64 levels in dBFS (`bands_db`), spaced evenly on a log scale
from `low_hz` (20 Hz) to `high_hz` (20 kHz, or 0.45 times the sample rate when
that is lower). Each level is the power of the mono mix, (L+R)/2, inside the
band, on a scale where a full-scale sine carries 0 dB. The bands add up to the
signal's power, so steady noise reads evenly across them. A sine in the middle
of a band reads its level from about 350 Hz up, and one on a band edge splits
across two bands. The analysis resolves about 12 Hz, so a lower tone spreads
over neighbouring bands that still add up to its level: a full-scale 50 Hz
sine reads about -5.5 dB in its own band. A sound in one channel only reads
6 dB below its level, and channels in opposite polarity cancel. Its
`correlation` is the stereo phase correlation over about 300 ms: +1 means
identical channels, 0 unrelated channels, and -1 opposite polarity. It is
`null` when either channel's level over that window is below -90 dBFS, so it
keeps its last value for a few seconds after the sound stops. Both update
about 30 times a second and restart when you reset live loudness. In Studio's
Device EQ view and Master meter strip, the 64-band FFT trace overlays the
parametric EQ response (`20 Hz–20 kHz`, `-90–0 dBFS`) beside rolling
compressor/limiter gain-reduction (`GR`) hold meters and the stereo phase
correlation bar. The surface stops polling
when you leave the mixer. Offline export still provides the final loudness
verification.

Try **Keys → Celesta** in the sound library. Play the same note softly
and firmly. The harder strike brings out the steel bar. In **Shape & layer**,
lower **Steel** to soften that metallic edge or raise **Felt** to hear more
of the hammer. **Release** sets how long the note rings after you lift a key.

**Add instrument and track** saves an editable graph and its track in one
Undo step. Choose the new track in **Live** to play
it using the on-screen keyboard, typing keyboard, or MIDI. Bind a notes pattern
in **Arrange** to sequence it and include it in WAV exports.

Declared parameters show their default and current track override. Apply a
value to shape just that track; **Use default** removes its override. Values
use the parameter's declared unit. Each change is revision checked and can be
undone. Edit the complete graph in **Score**. Notes patterns support two- to
four-pitch chords, editable in the grid or source. **Keep played timing** stores captured chords with independent note lengths;
step-grid commits continue to check for collisions before writing.

## Score and history

The local Studio profile keeps private Code recovery copies while you type.
Wait for **Recovery copy kept on this device** before closing or switching
projects. This keeps a draft; **Save file** applies it to the song. When the
editor holds exactly the text of the file, there is nothing to keep, and the
status says **No unsaved Code edits. The score file has this text.** Playback and
exports continue to use saved music. A restart restores the most recent copy
for each file, including unfinished syntax. **Other recovery copies** opens
versions kept by another window. Saving or discarding the selected copy does
not erase a different window's changes. If the saved file changed, review the
current file before choosing **Save combined draft**.

The **Code** editor provides live syntax highlighting, a gutter,
and two-space indentation. **Tab** indents and **Shift-Tab** unindents the current
line or selected lines. **Enter** carries indentation into the new line and
indents inside braces. Editing incomplete notation keeps the text visible;
highlighting does not save or change the playing song.

Use **Command-F** on Mac (**Control-F** elsewhere) to find text. Replace uses
**Command-Option-F** on Mac or **Control-H** elsewhere. **Command-/**
(**Control-/**) toggles line comments. While the score text has focus,
**Command-Z** / **Command-Shift-Z** (**Control-Z** / **Control-Shift-Z**)
undo and redo text edits, including indentation and replacement. The Mac
**Edit** menu uses the same text history. The Studio toolbar's **Undo** and
**Redo** operate on saved project edits.

Typing in Find keeps the search field focused. **Enter** or **F3** visits the
next match; **Shift-Enter** or **Shift-F3** visits the previous match and wraps
at the ends of the file. **Replace** changes the selected match first; each
replacement can be undone as one text edit.

Use **Go to line** or **Control-G** on every platform to jump within a long
score. Enter a line number, or `line:column`, then press **Enter**. Lines and
columns start at one, and columns count Unicode characters. Columns past the
end of a line land at its end. An invalid line stays in the jump field with an
explanation; **Escape** returns to the previous selection and scroll position.
Navigation never saves or changes the score.

![Go to line in split view.](screenshots/studio-code-navigation-1280.png)

Jump controls and validation also fit the [Code pane on a phone](screenshots/studio-code-navigation-390.png).

Open any score in a project and choose the file to edit in **Code**.
**Check file** tests your draft with the other files saved on disk. If a check
finds issues, click the message to go to its line or open **Issues** to pick
one. With the cursor in the editor, **F8** moves forward through the issues
and **Shift-F8** moves back. A message for another file shows its name.
Select that file and check it before editing. Editing the text clears the list.

A successful check says **File check passed. Draft is not saved.**
The editor still shows **Unsaved**. Use **Save file** (**Command-S** on Mac,
**Control-S** elsewhere) to validate and write just that file. Other files
keep their exact bytes. Studio keeps saved revisions in the app data folder.

If another window saves while you have a draft, open **Current file** to
review the saved text beside your draft. On a phone or in Split view, it
appears above the draft. Scroll either version separately. Click the heading
again to give the draft the whole editor. Copy in the changes you want to keep
and choose **Save combined draft**.

![Recovered draft with Unsaved status and compact Code controls.](screenshots/studio-code-recovery-1280.png)

Recovery and editing controls also fit the [Code pane on a phone](screenshots/studio-code-recovery-390.png).

![Code in split view with Save and Check.](screenshots/studio-code-editor-1280.png)

Find and Replace also fit the [Code pane on a phone](screenshots/studio-code-editor-390.png).

Every Studio edit is an intent: a small, named change such as toggling a step,
moving a song block, changing an arrangement placement, setting an automation
point, adding the vocal chain, comping a vocal take or placing a resampled
print. Studio records each committed edit, with its author and session, in the
edit log at `.cicada/edits.jsonl` next to the score. Undo, redo and restoring a
revision record the restore itself, with no intents, because they replay saved
bytes. A Session take recovered after a crash from its stored candidate source
is also logged without intents, because the journal keeps the candidate bytes
but not the edit that built them.
The `cicada apply` command runs intents through the same API, so a scripted
edit and a click in Studio produce the same bytes.

The file remains authoritative. If another editor saves first, Studio reports
a conflict and retains your draft. Reload **Score** to see the current file
beside it, combine the changes in the editor, and select **Save combined draft**.
Another save in the meantime causes a new conflict. **Discard draft** restores
the file without writing to it.

**History** shows source diffs and transport events. **Restore this revision**
restores a selected edit. **Undo** and **Redo** are available in the toolbar.
History changes also check the disk revision.

## Audio, takes, and export

Open **Takes → Place a stereo WAV** to add a project-relative WAV to the
timeline. Choose an audio track name and the start position. Studio pins
the file by SHA-256 and sets the clip length using the song's tempo changes.
Use this for a [standalone plugin render](exporting.md#freeze-a-clap-or-vst3-plugin)
or other rendered stems alongside their editable parts.

**Audio** names the selected microphone and playback output and explains missing
or disconnected devices. **Refresh devices** checks the current list without
changing your routing; a disconnected saved choice stays selected until you
choose a replacement. Route controls unlock automatically after playback stops.
Technical errors are available under **Audio details**.

![Microphone and playback setup with actionable device status.](screenshots/studio-audio-setup-1440.png)

The controls also fit [phone screens](screenshots/studio-audio-setup-390.png).

**Audio** selects input and output devices, input enablement, monitoring mute,
gain, and stereo or mono channel selection. Stop playback before applying these
settings. Device errors stay visible; Cicada does not silently switch engines.

**Buffer size** offers 64, 128, 256, 512, or 1024 frames. Start with 128 for
recording, use 64 when your device and song meet that deadline, and increase
the buffer if playback drops out. Buffer size changes monitoring delay and
processing headroom while retaining the selected device sample rate and sound
quality. Stop playback and finish or disarm capture before changing it.

**Buffer and timing** updates the requested and granted buffer, audio thread
priority, peak callback cost, device deadlines and dropouts. Devices can grant a
larger period, including a period shared by the microphone and output. Native
rendering follows the actual callback demand without retaining an extra
256-frame render block. Input and output latency are driver reports; reported
round trip is their sum, and stays unknown when either report is unavailable.
A hardware loopback measurement is needed to confirm microphone-to-headphone
delay. Status polling does not open endpoints or repeatedly rediscover devices.

While a song plays, Studio also keeps a local record of how playback went: the
engine load, overloads, late commands and device dropouts, each glitch with the
bar it happened at. `cicada log glitches` shows it after the session, and
`GET /api/health` and the MCP tool `studio_health` show it while Studio runs.
Nothing leaves the machine; see [the run log](telemetry.md#playback-health).

Unmuted native monitoring continues while capture is armed and through count-in.
Its gain only changes what you hear. Raw input is retained before monitoring,
and a period-sized capture queue gives the disk writer at least one second of
headroom without adding headphone latency.

The detail dock’s **Takes** tab records across the full song, including
arrange-only scores. The toolbar's **Record** button, **F9**, or
**Command-Shift-R** on Mac (**Control-Shift-R** elsewhere) reveals these controls.
When recording is available, the same command starts a take or finishes the
active take. With no audio track, it shows **Recording setup**.

Earlier scene recordings appear under **Scene takes** for the selected audio
track. Preview a pass, then choose **Use in _scene_** to change that scene's
recording. The selected pass reads **In _scene_**. Undo and Redo restore the
selection; the original recordings remain available. Selection resolves imported
sounds and secondary score files. **Save As** carries both selected and unused
takes, audio assets, and pinned sound libraries into the copied project.

In **Recording setup**, choose a microphone and output in **Audio**,
enable input, and add an audio track such as `danilo`. Use headphones and leave
monitoring muted if the device delay is distracting. Native recording requires
Tymbal (`cicada studio score.cicada --audio tymbal`); Oto provides playback.

Recording setup explains whether your microphone is configured, off, or
unavailable. **Choose microphone and output** opens Audio with **Apply and return
to recording**, which returns to the same vocal track. Monitoring mute only
affects what you hear; it does not mute the recorded microphone.

**Microphone level** shows live mono or stereo input in dBFS while playback or
capture opens your configured input. Play the song and sing a phrase before
recording. Aim for peaks around −18 to −6 dBFS; adjust the microphone's input
volume or your distance from it. Monitoring gain changes headphone volume and
does not reduce input clipping. A peak marker keeps short overloads visible
between updates and after Stop, and resets with the next playback or take.
Polling microphone status does not open the device or create a recording.

![Microphone levels and clipping feedback, using simulated input.](screenshots/studio-recording-levels-1440.png)

The same controls fit [phone screens](screenshots/studio-recording-levels-390.png).

The default **Punch in** and **Punch out** cover the complete song. **Full song**
resets both fields after a punch. Set either
to `@bar.beat.step` or exact ticks for a phrase, then **Record take**. A one-bar
count-in precedes playback by default; set `count_in = 0bars` through `8bars`
in the score's `live` block to change it. A punch starts its backing up to one bar earlier.
The previous vocal on that track is silent during capture. Recording stops
automatically at the mapped input frame for Punch out. **Finish take** ends a
pass early. The global **Stop & save take** button also drains and saves the
current native take. Conflicting playback commands are disabled during capture
across every panel; native requests enforce the same rule. Count-in is part of
that protected recording period. Count-in and backing pre-roll remain in the raw recording and are
excluded from the chosen vocal. Reported device timing compensates input delay;
**Recording timing** in Audio adds a manual correction for the remaining delay.
Positive **Recording timing correction (ms)** advances late input; negative
values delay it. The range is −500 to +500 ms. This preserves raw PCM and does
not reduce the latency of headphone monitoring.

**Calibrate an input and output pair**

1. Stop playback, finish any take and open **Audio**. Select the native
   devices, enable input, mute monitoring and apply the settings.
2. Connect a line output to the first line input with a loopback cable.
   Use a low output level. Room noise and reflections can make a speaker
   and microphone test unreliable.
3. Choose **Calibrate this pair**. Studio plays three short probes.
   It saves the median remaining delay if the returns agree within 2 ms,
   have enough signal and map to the device clock. A failed measurement
   leaves the previous correction in place.
4. Disconnect the loopback cable before recording. Studio applies the
   correction to new takes and Wingbeat input. It keeps the raw take
   intact and leaves system device settings alone.

Profiles follow the input and output devices, sample rates and buffer
setting across projects on this computer. A change to the system default
can select a different profile. A nonzero manual correction overrides
automatic matching. Set it to zero to use the matching profile again.
Successful calibration clears the manual override. Expand **Calibration
profiles** to remove a saved pair.

While the devices run, Studio compares input and output timestamps.
After about ten seconds it can warn if timing changes by 2 ms or more
over eight seconds. A stable clock can still have a fixed delay. If a
warning persists after startup, stop playback, reconnect the cable and
choose **Check timing**. This plays one probe and compares it with the
saved correction. It leaves the profile unchanged. Recalibrate if the
delay or the granted buffer size has changed.

Choose **Passes** from 2 to 8 to record a punch range repeatedly. There is one
initial count-in; subsequent passes loop the selected backing without another
count-in or pre-roll. Every pass becomes a retained take lane. Stop saves the
current partial pass, and clean completion chooses the last usable pass while
keeping the earlier passes available for comping.

For a named section in **Arrange**, choose it in the **Section** picker and
click **Record section**. This opens the Takes dock on that range. **Loop
section** lets you hear the backing first. Choose an audio track and the
number of **Passes**, then click **Record take**. Each pass gets a labeled
lane at the section's song position. The recorder uses one count-in and
**Finish take** keeps any recorded part of the current pass.

Named-section capture keeps the saved comp available for playback. Drag a
phrase in a take lane, use **Hear selection** or **Loop selection** to compare
it in the mix, then click **Use selection** to commit that phrase. One Undo
restores that choice and its playback audio. Repeating the section adds lanes
to the same track.

A clean completed pass replaces only its covered range in the vocal. Each take
remains under **Choose the best phrases**, in a waveform lane aligned to the
song's bars. Drag across a waveform to select a phrase. Drag either edge to trim
it, or the middle handle to move it. **Zoom** shows the whole song or fewer bars
for tighter edits; **Snap** offers sixteenth notes, beats, bars, or free ticks.

A playhead shows where playback is in the take lanes. **Loop selection** repeats
the selected phrase in your chosen listening mode until **Stop audition**; neither audition
changes the score. Space while focused on a waveform hears or stops the phrase.
**Follow song** advances the visible timeline at its edge when zoomed in.
Follow is optional and remembered with the other lane preferences.

![Looping a vocal phrase with its playhead and follow controls.](screenshots/studio-session-phrase-loop-1440.png)

**Hear selection** auditions the selected phrase with backing without changing
the score. Set **Hear with** to **Vocal only** to hear the selected vocal without
backing; both modes use the track's effects. The same choice applies to loops
and waveform Space auditioning. It leaves track mute/solo settings unchanged.

**Phrase gain (dB)** adjusts a selection from −24 to +18 dB. Use the slider,
its arrow keys, or the number field to bring quieter and louder passes into
balance. **Hear selection** previews that level; **Use selection** saves it to
the chosen interval while preserving its neighbors and their levels. **Reset
gain** restores 0 dB in the editor; choose **Use selection** to save the reset.
Original recordings keep their PCM. **Use whole take** uses the pass's complete
covered interval at its original level.

![Phrase gain and vocal-only auditioning, using simulated vocal takes.](screenshots/studio-vocal-levels-1440.png)

The level controls also fit [phone screens](screenshots/studio-vocal-levels-390.png).

Color-coded regions show which pass supplies each part, both in the **Chosen
vocal** master summary lane above the take lanes and on the take lanes
themselves, with each chosen phrase's gain beside its take name, join crossfade
duration badges (`⇄ ms`), and click-to-audition (`▶`) buttons. Dragging across
take lanes live-highlights the hovered lane and previews a ghost segment in the
master summary strip; press **`[`** and **`]`** to cycle a selected phrase
across takes. Use the **Join crossfade** quick bar (`0`, `5`, `15`, `30`, `50 ms`
presets, `−5`/`+5 ms` nudges, and **Apply crossfade**) or click a join badge to
adjust transitions without opening collapsed fields. Clicking
a chosen region recalls its range and saved gain. **Set punch range** copies
the selection into the recording fields; phrase gain does not change input gain.
Selections support Undo and Redo, and each join has a short fade to prevent clicks.

**Timing and transitions** gives the selected phrase its own **Advance phrase
(ms)**, **Edge fade (ms)** and **Join crossfade (ms)**. **Earlier 5 ms** and
**Later 5 ms** nudge timing without changing the selected song interval. Positive
advance reads later source samples so the voice arrives earlier. The native
editor rejects shifts without enough retained audio; it does not silently crop
or pad them. Edge fades accept 0–100 ms (default 5 ms); crossfades accept
0–100 ms (default 0). Joins use available recorded handles and clamp the overlap
to their coverage. Audition previews all these settings; **Use selection** saves
them, and clicking a chosen phrase recalls them. Raw recordings stay unchanged.

Arrow keys on a selection edge trim it; Shift moves four grid steps. Arrow keys
on the waveform move the phrase; Home/End move it to the take's boundaries.
Escape or a canceled touch gesture restores the range before a drag. **Exact
positions** retains the numerical range controls. Zoom, snap and unsaved
selection and uncommitted gain survive auditions and panel changes within the
browser tab. Undo/Redo restore the chosen phrase's saved level.

Open **Edit comp in Code** under the chosen phrases and open the entry score.
Edit the `segments` array on its `// cicada-vocal-comp` line. Copy the
selected lane's **Take ID for Code** from **Exact positions**. Each phrase
specifies its take and a start and exclusive end in song ticks, at 960 ticks
per quarter note. Optional `gainDB`, `offsetMS`, `fadeMS` and
`crossfadeMS` match the phrase controls. Keep phrases in song order and
within their takes' recorded ranges.

**Save file** validates the choices and rebuilds the pinned comp audio. Keep
the generated asset, clip and placement around the recipe. Undo restores the
previous recipe and audio together, including when the arrangement lives in
another source file. If a take is missing or a range overlaps, Studio keeps
the draft and reports the error. The saved comp remains playable.

Waveforms use bounded peak summaries of the same mono signal as the comp,
excluding count-in and pre-roll and keeping punch takes at their song position.
Each waveform scales independently for visibility; its height does not compare
recording levels between takes. Waveform analysis does not edit or load the
entire recording into browser memory. If a waveform is unavailable, the take
stays retained and Exact positions remains available.

![Waveform take lanes with a dragged phrase and chosen vocal assembled from three retained takes.](screenshots/studio-vocal-lanes-1440.png)

The same controls wrap for [phone-sized recording views](screenshots/studio-vocal-lanes-390.png).

Studio retains raw takes and their tempo/origin in the durable journal. The
chosen vocal is printed as a mono WAV (stereo input is averaged). Native playback
streams long audio clips from verified files through a bounded prefetch cache;
separate lead, double and harmony prints no longer consume the shared resident
sample budget. Short sampler assets retain a 64 MiB resident limit.
Studio verifies long takes and prints both comps and elastic vocals in
blocks. Failed or conflicting passes remain available for selection.
**Follow song tempo (keep pitch)** is enabled for new Session recordings. It
keeps the raw recording and its journal unchanged, and prints a pitch-preserving
elastic version when you change the song's tempo or tempo steps in Studio.
The tempo and replacement vocal print save as one edit and undo together.
You can enable it on an existing chosen vocal in its phrase controls. With it
disabled, restore the recording's tempo map before combining mismatched takes.
Elastic processing runs outside the audio callback and supports mono vocal
prints at 8–192 kHz within the same frame limit as ordinary comps. It is intended
for vocal timing; extreme stretching, dense polyphonic material, and transient
percussion need listening checks. For manual timing changes, open
[Warp audio](#warp-audio-and-split-at-attacks) on the printed clip. The
warp map controls timing only. It does not correct pitch.

A scene-based song becomes ordinary arrangement placements on its first vocal
selection. Explicit part starts and **Keep** continuity carry over, and block
boundaries become markers. The original scene definitions remain available.
If scenes and the song are in separate project files, Studio converts only the
file containing the song. **Undo** restores its original song block and comments
together with the entry score. Numeric scene parameter changes become stepped
automation. Existing curves keep their shapes and take over at their original
first points; recall cues retain scene-boundary returns to those curves.
Tempo changes become bar-boundary steps inside `arrange`. Open **Tempo steps**
to change a step's **Bar** or **Tempo (BPM)**, add a step, or remove one.
**Save tempo step** moves and changes it in one edit; Undo restores that edit.
Steps start at bar boundaries, use 20–300 BPM, and cannot share a bar. The base
tempo in **Project settings** applies before the first step. Chosen vocals with
**Follow song tempo** enabled are reprinted for these edits. You can also write
`tempo @3.1.1 96` in the entry score in Studio's Code editor and save it.
Tempo edits in auxiliary Code files, external editors, and the standalone CLI
do not automatically reprint a vocal; select its
phrase again in Studio before playback/export. Recordings retain their original
tempo map for recovery and waveform analysis.
Toggle or symbolic values such as delay divisions still require
manual arrangement work; Studio refuses a conversion that cannot retain them.
Selecting a short phrase keeps a quiet song ending intact. Its arrangement span
can outlast the recorded audio without stretching or padding the recording.
Arrangement-only scores keep their existing placements and markers. Original
PCM and previous comp prints remain on disk for recovery and Undo.
Vocal takes use one source at a time. To capture simultaneous inputs,
[route and arm tracks in Wingbeat](#route-and-arm-an-interface).

When the arrangement lives in a separate project source, a vocal selection
updates its placement there. Generated audio declarations and comp metadata
remain in the entry score. Previewing a selection leaves both sources unchanged;
**Undo** and **Redo** restore the committed sources together. Vocal effects and
automation remain editable after printing.

**Takes** retains the scene-based recording and sample audition workflow:
choose an audio track and scene, then **Arm take**, **Record**, and **Finish take**.
**Select take** commits a selected pass; **Recover take** retries publication
against the current revision. Arrangement takes can also be selected there.

Use **Add audio track** to create a recording lane in an edition-2 score. An
edition-1 score uses the explicit upgrade option in Mixer first. The Audio
tracks and clips section edits the source-frame start, exclusive end, gain, and
linear fades of each recorded region. **Place clip in scene** assigns it to an
audio track without modifying the recorded file. Region and assignment edits
check the source revision and support Undo. Arrangement audio blocks link here.

![GoSX audio track, clip region, gain, fade, and scene assignment controls.](screenshots/studio-audio-clips-1440.png)

**Audition sample** opens a private preview of a published take. Choose its
root and playback MIDI notes and optional full-region looping, then **Update
audition** and use the audio controls. The native sample voice renders the WAV;
audition leaves the score unchanged and stops when you leave the panel.

Audio clips and declared sampler instruments play through the native mixer,
effects, meters, and Tymbal output, and are included in WAV and stems exports.
An explicit clip assignment starts its region when the scene is launched or a
song entry begins; `keep` continues it, and `off` releases it. A multi-bar entry
does not retrigger the clip each bar. Pause retains the source position, and
playing from a later block reconstructs an inherited clip's elapsed position.
Clips play once at their source rate; they are not stretched to fit scene bars.
Sampler patterns use the declared root pitch, voice budget, and oneshot or loop
mode; note gates release their voices. Supported playback ratios are 0.125–8.
Sampler and sample-pack tracks are available in [Live](#live-performance).

Assets are verified before playback, confined to the project directory, and
shared immutably between regions. Native playback streams long clip assets;
resident sampler-asset PCM is limited to 64 MiB, with 16 clips per audio track.
Sampler packs are not counted in that limit; native playback holds them under a
separate cap, 1 GiB by default, which `cicada studio --max-resident-pcm` or
`CICADA_MAX_RESIDENT_PCM` changes (see [instrument packs](../sampler/packs.md#memory-limits)).
Studio reads a pack's audio once, when the engine first needs it, and reuses that copy for every later request, edit and export. File
I/O and decoding never run in the audio callback. Offline WAV and stems exports
wait for pages outside rendering and fail explicitly on missing audio. While a new native take
records, the full project plays as accompaniment, including sampler tracks
and earlier audio takes. Capture stores device input before monitoring and
mixing, so the backing and monitoring gain are not printed into the take.
The portable AudioWorklet image uses the same sample-capable engine and
verified pack map as native playback and offline render. The portable image
keeps its 2 MiB size limit and its 64 MiB resident-PCM budget for assets and
packs together.

Resident stereo and sampler assets allow 8,388,608 frames. Resident
recorded mono assets allow 16,777,216 frames. Native playback streams
longer audio clips from disk. Portable AudioWorklet/WAM projects retain
their resident image limits. Native Session streaming does not provide browser
worker page transfer.

![Phrase timing, fades and crossfades, using simulated retained takes.](screenshots/studio-producer-vocal-timing-1440.png)

The same controls fit [phone screens](screenshots/studio-producer-vocal-timing-390.png).

### Library

In the Studio shell, open **Library → Sounds → Browse project libraries**.
Search by name or path, filter by kind, then choose an item and type or select
its target track. **Insert on track** returns to the same song selection. If a
voice changes how the track plays, review the specific changes before choosing
**Accept changes and insert**. Undo restores the track and its library pins.

The Library panel lists public instruments, kits, FX chains and presets from
standard, project and user libraries. Filter by kind or search by name and
library path. Select a track, or enter a new track name, then choose **Insert**.
Studio adds the import once and updates the library pins before committing the
validated source. Drive binds as an insert, delay and reverb bind as sends, and
compression binds on the music bus. Unsupported combinations leave the score
unchanged.

Inserting an instrument or kit on an existing track changes what the track
plays, with the same checks as the `settrackvoice` edit intent. When the new
voice would play the track's patterns differently (notes an octave apart
because a pitch written without an octave takes it from the voice, accents or
rows the voice ignores, drum lanes it does not play), Studio lists each change
and asks before it inserts; **Cancel** leaves the score unchanged. After a yes,
the status line names what changed, and **Undo** restores the old voice in one
step. A track setting the new voice does not have is refused: remove the
setting first.

**Preview** plays a fixed one-bar phrase at 120 BPM through the selected audio
engine without changing the score. Only one preview plays at a time; starting
transport or switching audio mode stops it. Stop playback and recording before
previewing. Browser previews use the same kernel and AudioWorklet processor as
score playback.

To save a track's sound, select its Mixer strip, open **Device → Sound**, and
expand **Save … as a preset**. Enter the preset name and choose **Save preset**.
Studio resolves any existing preset and writes the current instrument settings
and non-default mix values into a new declaration in the score. Set up sends,
buses and inserts on the destination track. Source edits
and preset saves support History undo and redo. Pins remain available for redo.

### Import MIDI

Open **Library → Sounds → Import MIDI file** and choose a fixed-tempo 4/4 MIDI
file. **Exact onsets** is the default. Choose a grid division to allow timing
changes. **Preview import** shows the generated score and counts moved onsets,
rounded durations, changed velocities, cross-bar retriggers, and merged drum hits.
Melodic parts use piano, and channel 10 plays the built-in drums.

**Download .cicada** saves a separate editable score. **Replace open score**
applies the preview to the entry file in one Undo step. A change to the entry
or its project sources requires a fresh preview. The command-line equivalent
and format limits are in [MIDI interchange](exporting.md).

### Export

**Export** renders the saved song with a target LUFS value, true-peak ceiling,
tolerance, sample rate, and PCM depth. Save Code changes and keep retained
performances to include them in the render. Select **Render WAV** to start a
background job. Export stays open while progress, measured LUFS, true peak,
applied gain, limiter reduction, and the output filename update. **Download WAV**
appears when the current job completes. A shortfall render is labeled explicitly
for inspection before delivery. Export states whether the render matches the
saved score files and library definitions. If you save more edits, its link
changes to **Download earlier render**;
the earlier WAV remains available while you start another render and after a
failed attempt, and is replaced only when the new render succeeds. Undoing back
to the rendered score restores the matching label without rendering again.
Rendering checks the saved score files and library definitions loaded by Studio.
If they change before the job starts, refresh Studio and review the saved song
before rendering again. A rejected request keeps the previous WAV available.
Each job renders into a private per-job artifact that Studio owns; the familiar
name (such as `score-minus14LUFS.wav`, or `...-shortfall.wav` for a shortfall) is
the download filename, published when you download. Studio never writes to,
moves, or deletes that friendly path itself, so files already in the exports
folder — including an earlier `score-minus14LUFS.wav` or
`score-minus14LUFS-shortfall.wav` that Studio did not create — are left alone.
Only the previous artifact Studio itself created is retired, and only once its
replacement has succeeded. Audio stays outside
the public asset bundle, and long downloads stream through the private service.
Offline rendering uses the same Cicada kernel as Tymbal playback. See
[exporting](exporting.md) for stems, MIDI, and verification commands.

On Mac, selecting a WAV, MIDI, or stems download opens **Save Cicada export**.
Choose the destination and filename; canceling keeps the export available.
Studio in a browser uses the browser's download settings.

**Individual tracks (stems)** prepares the song for collaboration or a new mix
in another DAW. Choose 44.1, 48, or 96 kHz, select **Render stems**, and download
the ZIP when it completes. It contains aligned stereo float32 WAVs for every
track, the shared effect returns — `return-a.wav` and `return-b.wav`, plus any
extra returns such as `return-c.wav` when a second reverb takes the next slot —
a `bus-<id>.wav` stem for every group bus, the music and SFX buses, and a master
reference, plus a routing manifest. All files include the whole song and a
three-second tail. Track effects, levels, and pan are retained; stems do not
receive separate loudness normalization. The status reports the WAV count,
extra returns, and group buses from the completed ZIP and its manifest, with
reconstruction instructions for that delivery. Import the numbered tracks and
all return stems together at the same start to reconstruct the mix; a group
bus stem is a processed sum of the tracks routed to it (a nested bus already
includes the buses inside it), so use a group bus instead of those tracks
rather than stacking both; and use the music, SFX, and master files as
alternatives or references, so the mix is not doubled.

The previous successful stems ZIP stays available while a new job runs or if
it fails. Saved edits mark the old ZIP as an earlier export. As with WAV, Studio
requires the saved project version you reviewed; a change in another score
file rejects the request and preserves the earlier download. WAV and MIDI
exports remain independent of the stems job.

## Browser support

Forms, editing, navigation, and transport commands also work with JavaScript
disabled. Studio runs a Pure-GoSX architecture with `0` hand-written application
JavaScript files: only the 80-line `workstation/assets/studio-startup.js`
pre-WASM startup watchdog, the GoSX framework runtime, and GoSX's
`gosx-wasm-audio` AudioWorklet loader (when `--audio browser` is enabled) run in
the page alongside the single shared Go/WebAssembly UI module. Live bindings,
editor enhancements, MIDI, note input, interactive timeline/comping drags, and
meters run inside that Go/WASM module. The native audio service continues to run
with Tymbal unless `--audio browser` or `--audio null` is selected.

## Safe editing

Studio edits the same `.cicada` source you can open in a text editor. It
validates a proposed change before writing, checks that the file revision has
not changed, and refuses writes when it detects an unresolved external
recovery file. If Studio reports a conflict, read the message, compare the
named recovery file with your current score, and resolve the edits before
continuing.

If you want Studio beside VS Code, install or run the extension described in
[Editors and notation tools](editors.md#vs-code).

Continuous automation appears below the Song lane. Each graph labels its parameter, range and musical endpoints; point descriptions retain positions, values and shapes for assistive technology. Edit `automate` blocks in the score and reload to update the curves. See [automation blocks](../spec/features.md#automation-blocks) and [the runnable example](../../examples/continuous-automation.cicada).

Input recording uses the native device selected in **Audio**. The current
Tymbal backend does not run in a browser AudioWorklet; native playback and
capture are independent of browser microphone permission. Legacy portable-host
adapters remain qualification fixtures and are excluded from Studio's
production routes.
