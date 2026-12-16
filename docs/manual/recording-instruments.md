# Record your own instrument

## Generate a sample from a synth graph

Open **Sounds → Build an instrument**, load a synth starter, and edit its
graph. Expand **Generate a sample** and choose a root MIDI note, velocity, and
hold time. **Render into Visual Sampler** opens the generated waveform with a
zone mapped around its root. Trim, slice, or loop it, then save the map to a
track or the soundpack library. **Edit source graph** reopens the graph and
generation settings from the 30-minute draft. **Add to song** saves the graph
as an editable instrument in the score.

## Generate a soundpack from a synth graph

Expand **Generate soundpack** under the instrument graph. Set the MIDI key
range, root spacing, recorded velocities, and hold and release times. The
velocities are the strengths Cicada plays when it records each root. The map
covers every key in the range and blends neighboring velocity layers during
playback. **Render soundpack** opens the mapped recordings in Visual Sampler.

Use **Save to library** to keep a version in **Sounds → Saved soundpacks** or
**Save sample map** to use the instrument in the song. The source graph and its
render settings travel with every saved version and downloaded ZIP. Choose a
saved version and select **Edit soundpack**, or open **Edit sample map** from
the track.

In **Source graph**, edit the graph and choose **Rerender audio**. Rerendering
keeps the current key and velocity mappings, trim points, slices, loops, and
imported recordings. It uses the saved hold and release times so frame edits
still refer to the same positions. Use **Play prior render** in **Map** to
compare the same key and velocity. Save the result to the song with one Undo
step or save it as another library version. Older songs keep their original pins.

### Rerender selected recordings

In **Source graph**, open **Recordings to rerender**. Clear the selection,
then check a recorded root, a velocity column, or individual cells. Each cell
shows its graph revision and how many zones use the recording. Slices that
share that recording all get the updated audio, with their own mappings and
waveform edits intact.

Edit the graph and choose **Rerender selected**. A pack can keep recordings
from several graph revisions. Use **View earlier graph** to inspect an older
source, or select its recordings and rerender them with the current graph.

**Audition rerendered recording** opens a mapped region in Waveform. Use
**Audition zone** and **Audition prior zone** to compare the same trim and
loop. In **Map**, **Play prior render** compares a note in context with the
whole bank. **Restore prior render** rolls back the last rerender while
keeping any waveform edits you made during audition.

### Extend a graph soundpack

Open **Source graph → Extend soundpack**. Enter a wider MIDI range, additional
recorded velocities separated by commas, or both. **Preview expansion** shows
which recordings will be added and which velocity bands will split.

New keys fill empty keys beyond the previous range. Studio uses the saved
root spacing where the sampler can reach every new key. An added velocity
splits the automatic band that contains it, keeping
that band's root, recording, trims and loop. Customized key and velocity
mappings, imported zones, slices, and gaps from removed zones are kept. The
preview lists the keys it skips.

Choose **Render new recordings**, then **Audition an added layer**. The new
zones are marked in **Map**, where you can also play the prior render. Save to
the song in one Undo step or save a new library version. You can discard the
expansion draft before making further map edits.

## Visual Sampler

Open **Visual sampler** in Sounds, Device, or a pitched Clip. Drop a mono or
stereo WAV up to 64 MiB, choose **Add WAV files**, or record up to 60 seconds
with **Record microphone**. Capture keeps the whole sample and uses the
browser's microphone permission. The first sample maps around the note in its
filename, such as `Bell_C4.wav`, or around C4. A drop on a piano key maps to
that key.

The map puts semitones on the horizontal axis and MIDI velocity on the vertical
axis. Select a zone to set its root, key span, velocity range, and One shot
setting. Drag a selected zone's edges on a wider screen. On phones, scroll the
keyboard and set exact values in **Zones**. To map a second strength to the same
keys, choose a different sample and select **Split velocity**. Play the keyboard
or try **Soft**, **Medium**, and **Hard**. Audition labels unmapped keys and
velocities. A conflicting overlap identifies both zones.

**Code** edits the same `cicada.instrument-pack/1` JSON as the map. Switch back
to **Map** to see the changes. **Save sample map** pins the map in the score and
returns to the originating clip, or opens a blank clip when you create a track.
Use **Record over clip** to play a new layer with that sound. Reopen **Edit
sample map** from Clip or Device. Each save takes one Undo, including the new
track and clip when created together. Earlier pins and imported sample audio
stay in the project for Undo and offline playback.

### Edit the waveform

Select a zone and open **Waveform**. Drag the amber trim handles or enter
exact source-frame bounds. **Zoom to trim** lets you see the selected audio
more closely. Turn on **Loop while held** to add a sustain loop, then move the
mint loop handles and set the crossfade in frames. **Audition zone** plays the
selected edit and holds a loop long enough to hear the seam and release.

Tap or click the waveform to place the slice marker. **Create two slices**
maps the halves of the current trim to two unused adjacent keys as one-shots.
The original zone and both slices reference the same recording. Change the
slice keys and ranges in Map or Code. Trim and loop points are source-file
frames and end points are exclusive. **Save sample map** applies the edits
to the song in one Undo step.

### Perform legato, staccato, and vibrato

On a sample-pack track, open **Live** or **Record over clip**. The
**Articulation** selector applies to new notes in the take. **Legato** blends
from an overlapping or adjacent looped note into the next note's sustain.
**Staccato** gives the note a quicker release while keeping its played duration.

When the pack contains separate recordings, the selector also offers
**Pizzicato**, **Spiccato** or **Tremolo**. Pick a stroke before striking
the next note. A ringing pluck can finish under a sustained bow. Both
notes keep the same pan, effects and fader.

Load **Orchestral viola** on a track. In Code, add this pattern to your
score and assign `melody` to the viola track in a scene. The pitch stays
on D4 so you can hear what changes with each stroke.

```cicada-sampler-pattern
pattern melody performance length = 3840ticks {
  note 62 at = 0ticks length = 880ticks velocity = 86;
  note 62 at = 960ticks length = 380ticks velocity = 86 articulation = pizzicato;
  note 62 at = 1920ticks length = 380ticks velocity = 86 articulation = spiccato;
  note 62 at = 2880ticks length = 880ticks velocity = 86 articulation = tremolo;
}
```

Each short stroke cycles through its own takes. Tremolo plays a recorded
sequence of bow changes for as long as you hold the note. Add pressure
points to shape a swell. If a recording is missing, `cicada check` names
the technique, pitch and velocity.

Move **Vibrato depth** while holding a note, or use an unassigned MIDI
mod wheel (CC1). Studio records changes per note at 5 Hz. Use **Keep played
timing** in Live or **Keep as new layer** after a clip pass. Select a note in
Clip to set its articulation. In **Note gestures**, edit vibrato depth and
rate, or edit the same `articulation` and gesture values in Code.

In a performance pattern, set **Timbre** on an individual sample-pack
note to change its tone as it plays. Try 0.32 at the entrance, 0.65 at
the crest and 0.4 at the release. The shelf is neutral at 0.5 and affects
both stereo channels together. Single-asset samplers and portable
sample-pack images require 0.5.

### Shape recorded players

Open **Ensemble → Players** and select a part. Studio highlights every
track that uses the same pack sampler. Reserve enough voices for chords
and overlapping releases. Try four players and twelve voices.

| Control | Try | What changes |
| --- | --- | --- |
| Pressure depth | 0.8 | Draw a pressure curve on a long note. The note grows louder and brighter as pressure rises, even with a single recorded layer. |
| Breath | 0.6 | Detached starts and releases soften. A connected slur keeps its air. |
| Independence | 0.5 | Players vary their timing within a swell and their sustained level. On notes with vibrato, each player follows the written rate with up to 8.5% variation at full independence. Each render repeats the same variation. |

Values range from 0 to 1. Zero disables each control. Missing pressure
gestures preserve the recorded dynamics. An explicit zero pressure plays
softly. The controls use existing voices and require native playback.
Choose **Preview score** to see all changes, then **Apply** for one Undo step.

In Code, add `pressure_depth = 0.8 breath = 0.6 independence = 0.5` to a
pitched pack sampler with `players = 4 voices = 12`. The `setsectionsize`
edit accepts the same optional controls. Omit a control to keep its value.
Set independence to zero when changing back to one player.

### Reuse the instrument in another song

Choose **Save to library** in Visual Sampler. In any edition-2 song, open
**Sounds → Saved soundpacks** to search by name or description. Select an
instrument and choose **Preview**. If a name has several saved versions, the
latest is selected first. Choose a different one in **Saved version**.

Under **Load on**, choose a pitched track or **New track**, then select
**Load soundpack**. The song gets its own copy of the chosen version for
offline playback. One Undo restores the track's previous sound or removes the
new track. Open **Edit sample map** from Device or Clip to keep editing it.

**Save soundpack** downloads a `.cicada-pack.zip` with the current map and its
WAVs. Both save buttons can use a draft before you apply it to the song.
To add an existing ZIP, select **Import soundpack** and keep **Keep in Saved
soundpacks** checked. The library belongs to the local Studio owner's profile.

### Organize saved soundpacks

Select a pack and use the star to favorite it. The **Favorites** button shows
your starred packs. Open **Manage soundpack** to rename the pack in the
library or enter comma-separated tags. Search matches names, descriptions,
and tags. Select a tag chip or use **Filter by tag** to narrow the list.

To remove a version, choose it in **Saved version**, select **Remove version**,
then confirm **Remove from library**. Use **Removed versions** to restore the
exact version with its pack details. Songs use their own pinned copies, so
library changes apply across your library without rewriting a song.

### Compare versions in the mix

Choose a **Saved version**, then open **Song and track usage**. Studio checks
saved songs opened in this profile, including closed songs, and counts scores
it could not read. Reopen older songs in Studio to include them. Under
**Removed versions**, use **Usage** to check a removed version.

Choose **Compare & update** and select the tracks to change. **Hear current**
and **Hear newer** audition the same passage through the saved mixer. Studio
looks for a bar where the selected tracks play together. Set **Start bar** to
hear a different passage. The preview plays up to eight seconds and keeps
the song's effects, levels and mute settings. Starting an audition pauses
song playback.

For one track, switch **Playback** to **Solo track** to compare its pattern
at matched peaks. A track without notes plays a short demo from its map.

Choose **Update tracks** when the selection is ready. Studio checks the new
map against the song's notes and updates the selected sampler tracks together.
One **Undo** restores all their previous pins and sampler declarations.

## Slice a recording into hits

In the Windows app, open **Instruments → Record an instrument**. Enable input
in **Audio**, then choose **Record microphone**. Record several clear taps,
from soft to loud, and choose **Stop and review hits**. The default instrument
name is `recorded`. Capture uses Tymbal's native input and the durable take
journal, with silent monitoring and no accompaniment or count-in.

You can also import PCM16/24/32 or float32 WAV files. Review the detected hits:
each has playback controls and **Remove hit**. The gate rejects onsets below
10% of the take's loudest smoothed energy or six times its measured noise floor.
Onsets must be at least 120 ms apart. Studio reports the number of hits kept.
Choose the current scene and **Build kept hits** to save the sampled pack and
add its pinned sampler declaration, track and starter pattern to the project.
**Undo** removes this score edit; the immutable pack remains available for Redo.
The portable qualification host uses browser microphone capture and the same
analysis, review, pack builder and project insertion.

The default is three velocity layers. Fifteen similar-pitch taps produce five
round robins per layer. Hits are sorted by their first 40 ms RMS before
normalization. The pack restores each hit's relative peak gain, so normalizing
the files does not erase the recorded dynamic differences. Pitch is estimated for every hit. By default, taps share the fallback root so
variations in resonance keep their round robins. Enable **Map detected note
pitches** (CLI `--auto-pitch=true`) for pitched takes: estimates with at least
80% periodicity confidence set individual note roots and tuning; unpitched hits
use the fallback root. The key map covers up to two octaves on
either side of each root, subject to source-rate and resampling bounds.

**Detected hits and pinned score declaration** shows the source-frame slices,
pitch estimates, confidence and measured loudness. **Download score** writes a
starter score beside which the pack's relative `assets/recorded/` directory
must be available. An `instrument.cicada` score is also saved inside each pack
directory and renders immediately with `cicada render`. Studio displays its
relative path. Pinned pack scores use the sampler-pack playback capability;
the recording panel's audition uses the original sample voice.

![Sampled and approximation packs appear as project instruments, captured at 1440 px.](screenshots/studio-recorded-instruments-1440.png)

## Offline WAV packs

```sh
cicada record-pack -o assets/recorded/recorded --name recorded --root 60 --layers 3 taps.wav
cicada record-pack -o assets/recorded/notes --name notes --auto-pitch=true take-a.wav take-b.wav
cicada record-pack -o assets/recorded/taps --auto-pitch=false taps.wav
```

Put flags before file names. The command prints the hit count and the exact
sampler declaration. Packs are immutable: an existing directory is reused only
when every generated file is identical. Different contents require a new
directory. The CLI and Studio share the same analysis and writer. To turn
several pieces into one drum kit, see
[Record your own drum kit](#record-your-own-drum-kit).

Each pack contains `manifest.json`, `analysis.json`, `instrument.cicada`,
`LICENSE.txt` and one
losslessly compressed float32 WAV per hit. The manifest pins each compressed
file, decoded WAV and original input WAV with SHA-256. Its own checksum pins
the zone map and configuration. No input file names, absolute paths or device
identifiers are written into a pack. The license label is **user recording**;
it records the supplied audio's provenance and grants no public redistribution
rights.

Admission limits are 32 WAV files, 64 MiB input, 8,388,608 total source frames,
256 hits, eight layers and 32 takes per layer. Browser capture stops after
60 seconds; native capture uses the frame limit and retains its raw journal.
Incomplete capture and non-finite PCM are rejected. Capture
timing is uncalibrated; hit detection uses source-frame coordinates rather than
claiming calibrated score placement.

Your sound, room, and microphone can require a different fallback root or layer count. The panel selects one layer at a time; the sampler-pack host can blend neighbouring velocity centres when playing a pinned score.

See the [recorded desktop](screenshots/recorded-instrument-1440.png) and [mobile](screenshots/recorded-instrument-390.png) views for the controls.

## Record your own drum kit

`record-pack` makes one instrument per pack. A drum kit needs one pack for all
its pieces, each on its own MIDI note, so that a sampler can play any piece by
its note and a closed hi-hat can cut off an open one. `cicada record-kit`
builds that pack from your own takes and a short recipe. Louder hits play louder
takes, repeated hits cycle through your round robins, and the pack carries the
**owner recording** license label.

A kit usually has these pieces. The notes are General MIDI numbers, so a score
written for one kit also plays on another. Record the pieces you play.

| Piece | Note | In a score |
| --- | ---: | --- |
| Kick | 36 | `c2` |
| Cross-stick | 37 | `db2` |
| Snare | 38 | `d2` |
| Floor tom | 41 | `f2` |
| Closed hi-hat | 42 | `gb2` |
| Pedal hi-hat | 44 | `ab2` |
| Rack tom | 45 | `a2` |
| Open hi-hat | 46 | `bb2` |
| Crash | 49 | `db3` |
| High tom | 50 | `d3` |
| Ride | 51 | `eb3` |
| Ride bell | 53 | `f3` |

Any note from 12 to 95 (`c0` to `b6`) works, so a splash (55) or a second crash
(57) fits too.

1. **Choose the sound.** This step is a matter of taste; skip it for a roomier
   kit. For the dry sound of a 1970s studio, use a small room with carpet and
   blankets over the hard walls, and record no room sound: no room microphones
   and no reverb. Use old heads tuned low. Shorten the ring of the snare and
   toms with tape or a folded cloth on the head. Press a folded blanket against
   the kick's beater-side head and play it with a felt beater. A damped kit also
   suits the command, because short rings are easy to tell apart from the next
   hit.
2. **Choose the microphones.** Use one close microphone on each piece if you
   have the inputs, or move one microphone from piece to piece. These are
   starting points; move a microphone a few centimetres until the hit sounds as
   you want.
   - Kick: a dynamic microphone inside the shell, 10 to 15 cm from the beater
     head, or just outside the port hole.
   - Snare and toms: a dynamic microphone 3 to 5 cm above the rim, aimed at the
     middle of the head.
   - Hi-hats: a small condenser 10 to 15 cm above the edge, pointed away from
     the snare.
   - Crash and ride: a condenser 40 to 60 cm above the cymbal.

   With one microphone, dynamic or condenser, use it for every piece and move it
   to the distances above. Record flat, with no compression, EQ, gate or reverb.
   You can shape the sound later, in the score.
3. **Set the levels.** Record 48 kHz, 24-bit WAV files. Stereo files are mixed
   down to mono. The kit keeps the levels you record: the loudest hit anywhere
   plays at full scale, every other hit keeps its recorded level against it, and
   then the piece's `gain_db` applies. Choose one of two ways to get the balance
   between pieces.
   - **One gain for the whole session.** Record every piece through the same
     input at the same gain. Strike the piece that records loudest as hard as
     you ever will, and set the gain so that it peaks near -6 dBFS. With close
     microphones that piece is usually the snare or the kick, not the crash.
     Then leave the gain alone. The balance between pieces is the balance the
     microphone heard, distance included: the same sound is about 22 dB quieter
     from 50 cm than from 4 cm. A soft hit on a quiet piece can end up near the
     room noise. If it does, move the microphone closer or use the second way.
   - **One gain per input.** Give each piece its own input. Set each input so
     that its piece's hardest hit peaks near -6 dBFS, and write down each gain
     in dB. Choose one input as the reference. In the recipe, set each piece's
     `gain_db` to the reference gain minus the piece's own gain. With the crash
     at +10 dB as the reference, a kick recorded at +28 dB gets a `gain_db` of
     -18. A knob is rarely exact, so step 9 finishes the job by ear. A trim must
     stay within -24 to +12 dB; if a piece needs more, move its microphone or
     use the first way.

   Either way, watch the meter on the hardest hit of every piece, not only the
   loudest. A hit that reaches full scale clips, and nothing later can repair
   it. The command finds clipped hits, which are runs of samples stuck at the
   same full-scale value, and warns about them after the build. Lower the gain
   and record that take again. A peak that touches full scale and falls away is
   not clipped, and neither is a peak above full scale in a 32-bit float file,
   so the command says nothing about them.
4. **Record three dynamics of each piece, five hits each.** Soft, medium and
   hard: a light tap, a normal hit and full force. Fifteen hits make three
   velocity layers of five round robins. Put each dynamic in its own WAV file.
   The command sorts a piece's hits by the loudness of their first 40 ms and
   splits them into equal layers, so overlapping dynamics make overlapping
   layers. It also ignores any hit about 20 dB quieter than the loudest hit in
   the same file, and any hit under six times the noise floor; separate files
   keep soft hits from being ignored. If a soft take is lost in the room noise,
   the command says that the take has no hits: record it closer to the
   microphone or in a quieter room. If you play a wrong hit, record that take
   again.
5. **Leave room tone, and let every hit ring out.** Start every take with about
   three seconds of silence. The command reads the room's noise from the
   quietest 200 ms of each take. It warns you when a take does not open with
   200 ms of room tone, because the quietest stretch may then be a tail that
   was still ringing when you stopped recording, and every hit would end where
   that tail passes it. A take that opens with a second or more of steady room
   tone is read from that room tone, even if the file ends in silence that an
   export added after the last tail, or in a fade-out, which are quieter than
   any room. That holds only for a file that ends under -90 dBFS, in silence
   or at the end of a fade-out. A take that ends in room tone has its room
   read from its quietest stretch, so a take that opens on a slow ring and ends in room tone gets the warning. A take
   that opens on a slow ring and ends in silence is read as if it opened with
   room tone, so let a ring die away before you start recording. A click or a
   knock at the very start, such as the recorder starting, does not break the
   room tone if some 200 ms of the first half second is as quiet as the rest of
   it. Digital silence at the start of a file, which an export that begins
   before your clip adds, does not count as room tone: the room tone is what
   follows it. Dither does not count either when it is under -90 dBFS, as plain
   16-bit dither is, and the room tone after it is ten times as loud;
   noise-shaped dither is louder, and is read as room tone, so export without
   it. The command also warns when no part of a take is quiet, or the room is
   within 20 dB of the loudest sound.
   Hits must start at least half a second apart. That is stricter than
   `record-pack`'s 120 ms rule, because bass drums and toms swell again after
   the first impact, and the command must not count the swell as a second hit.
   An attack that comes between 0.12 and 0.5 seconds after a hit is kept inside
   that hit, which then plays as a double strike, and the command warns you. A
   strike within 0.12 seconds of a hit, such as a flam or a beater bounce,
   counts as part of that hit, and the command does not warn about it. Leave a
   second after drums. Leave cymbals and the open hi-hat all the time they need
   to die away, often 5 to 10 seconds, and keep the room quiet until then. A
   hit that lands on a loud ring, such as a soft hit on the ring of a louder
   one or a tom struck again within a second, can go unseen, so check the hit
   count in step 8.

   A hit keeps its tail until the tail is 60 dB below the loudest hit in its
   file, or twice the room's noise level if that is higher. If the next hit, or
   the end of the file, comes first, the command cuts the hit there and fades it
   out over 5 ms. If the tail was still more than 6 dB above the level where
   tails end, the command warns you and gives the level at the cut. It reads
   that level as the tail's average over the 90 ms before the last 4 ms of the
   hit, which spans a beat of a tom or a kick whose tail swells and fades
   against itself at 4 Hz or faster, so a lull at the cut does not hide a tail
   that is still ringing. A tail that beats at 3 Hz or slower can still hide in
   a lull, and a tail that dies away fast may read a few dB above its level at
   the cut. Leave more time and record that take again.

   Each hit's slice starts 3 to 5 ms before its attack, whatever its tail was
   doing before the hit, so the sampler plays the hit when its note starts and
   every round robin of a piece starts that close to its attack. If a hit opens
   with a click or a soft first stage, such as a stick tick before a snare's
   body or the thud of a muted bass drum, the attack is that first sound, and
   the slice starts before it when the body follows within about 16 ms; a first
   sound further ahead is left out. In our tests on 89 recorded kicks, snares,
   toms, hi-hats and hand drums, 50 to 70 dB over the room, the attack landed 2
   to 6 ms into the slice for 996 hits in 1,000, and no slice started after the
   attack. Soft takes lose their first stage in the room: with the hits 45 dB
   over the room no slice started after the attack, at 40 dB over the room 25 of
   2,662 slices did, at 35 dB 56, and at 30 dB 153. The command judges a first
   stage against the room's loudest 2 ms window, and only when the take opens
   with room tone, so it finds a stage about 8 dB over the room, and one about
   5 dB over it that stays above the room until the body. That recovered 31 of
   the 184 late slices at 30 dB over the room, and a few more on bass drums and
   timpani at 40 dB. In a room with far more low frequencies than high, such as
   a fan or street noise, it joins less, so that noise is not taken for a first
   stage. A first stage that stands only a few dB over the room is lost in it,
   so record soft takes 40 dB or more over the room where you can. A hit that
   lands on a ring that is still within 26 dB of it can hide its own attack in
   the ring. In our tests on 23 concert bass drums, timpani and frame drums
   struck again before they had rung out, 15 slices in 100 started up to 6 ms after the
   attack, and 10 in 100 more than 6 ms before it. Leave those drums more time
   between hits.

   A piece's takes together may hold 8,388,608 frames, which is 175 seconds at
   48 kHz or 190 seconds at 44.1 kHz. For a long cymbal, multiply the seconds
   each hit needs by the hits per dynamic and by the dynamics, room tone
   included, and keep the product under the limit for your sample rate. At
   48 kHz, a crash that needs 12 seconds a hit, played 5 times in each of 3
   dynamics, takes 180 seconds, which is too long. Four hits per dynamic take
   144 seconds and fit. The command refuses a piece over the limit and says how
   much its takes hold.
6. **Name and gather the files.** Name each file for its piece and dynamic, such
   as `kick-soft.wav`, `kick-medium.wav` and `kick-hard.wav`, and put them in one
   folder with the recipe. The names appear only in the recipe; no file name or
   path is written into the pack.
7. **Write the recipe.** A recipe is a JSON file, `kit.json`, in the same
   folder. It lists the pieces and where their takes are. This one has a kick, a
   snare, the three hi-hats and a crash:

   ```json
   {
     "format": "cicada.kit-recipe/1",
     "pieces": [
       {"name": "kick", "note": 36, "takes": ["kick-soft.wav", "kick-medium.wav", "kick-hard.wav"]},
       {"name": "snare", "note": 38, "takes": ["snare-soft.wav", "snare-medium.wav", "snare-hard.wav"]},
       {"name": "closed_hat", "note": 42, "choke": "hat", "takes": ["closed-soft.wav", "closed-medium.wav", "closed-hard.wav"]},
       {"name": "pedal_hat", "note": 44, "choke": "hat", "takes": ["pedal-soft.wav", "pedal-medium.wav", "pedal-hard.wav"]},
       {"name": "open_hat", "note": 46, "choke": "hat", "takes": ["open-soft.wav", "open-medium.wav", "open-hard.wav"]},
       {"name": "crash", "note": 49, "choke_note": 26, "takes": ["crash-soft.wav", "crash-medium.wav", "crash-hard.wav"]}
     ]
   }
   ```

   Add the toms, ride and bell the same way. Each piece takes these fields:

   | Field | Meaning |
   | --- | --- |
   | `name` | A lowercase name: letters, digits and underscores, starting with a letter. |
   | `note` | The MIDI note the piece plays, 12 to 95. No two pieces, or a piece and a choke note, may share a note. |
   | `takes` | The WAV files, written relative to the recipe's folder, such as `takes/kick-soft.wav` with no leading `./`. A piece takes up to 32 files. Two pieces may name the same file, so one recorded tom can play on two notes. A file may be a relative link to another file in the folder. A link to a file outside the folder, and an absolute link even to a file inside it, are refused. |
   | `layers` | Velocity layers, 1 to 8. The default is 3; set it to the number of dynamics you recorded. The piece needs at least this many hits. |
   | `choke` | A group name. A hit on any piece in the group cuts off the group's older hits within 2 ms. Give the closed, pedal and open hi-hats the same name. |
   | `choke_note` | For a cymbal: its hits ring together, and this note, which plays no sound, cuts them all off. Use it instead of `choke`, and pick a note no piece uses, such as 26 (`d1`). Play it on the cymbal's own track. A browser host needs a sampler module from the same release for a pack that uses it; older modules refuse it. |
   | `one_shot` | `true` (the default) plays each hit through, whatever the note length. `false` stops the hit, with a short fade, when its note ends. |
   | `gain_db` | A level trim for the piece, -24 to 12 dB. The default is 0. Step 3 says how to work it out, and step 9 how to adjust it by ear. |

   The command refuses a misspelled field, a field written twice or with
   capital letters, two pieces on one note, a take that is missing or holds no
   hits, and a piece with fewer hits than layers.
8. **Build the kit.** Put flags before the recipe:

   ```sh
   cicada record-kit -o assets/kits/studio --name studio session/kit.json
   ```

   The command prints a table with the hits and layers it found for each piece,
   then any warnings, then the exact sampler declaration and the path of the
   starter score. For a three-piece session of 15 hits each it prints:

   ```text
   3 pieces · 45 hits · 46 zones · owner recording
   piece       note    hits  layers (hits at first-40-ms level, dBFS)       choke
   kick        c2 36   15    5 at -28..-27 · 5 at -17..-16 · 5 at -8..-8    -
   closed_hat  gb2 42  15    5 at -36..-34 · 5 at -25..-24 · 5 at -17..-16  hat
   crash       db3 49  15    5 at -25..-24 · 5 at -16..-15 · 5 at -7..-7    note 26 (d1)
   ```

   Check that each piece shows the hits you played and that its layers sit at
   clearly different levels. The 46th zone is the silent choke note.

   A warning names a piece and the takes to record again, and the pack is
   written anyway. A clean session prints none.

   | Warning | What happened | What to do |
   | --- | --- | --- |
   | Hits were cut off while still ringing | The next hit, or the end of the file, came while the tail was still more than 6 dB above the level where tails end. The line gives the level at the cut and the level where a finished tail ends. | Leave more time after each hit, and keep recording until the last one has died away. |
   | Attacks within 0.5 s of an earlier hit | The take holds a double strike, or hits that are too close together. A strike within 0.12 s of a hit counts as part of it and is not reported. | Leave 0.5 s or more between hits. |
   | Hits clip at full scale | A hit holds a flat top: three or more samples in a row stuck at the same full-scale value. The input gain was too high. | Lower the gain and record the take again. |
   | A take does not start with room tone | No 200 ms before the take's first hit is as quiet as its quietest 200 ms, and it does not open with a second or more of steady room tone, so the command read the room's noise from the quietest stretch elsewhere in the take. If a tail was still ringing there, every hit ended too soon, and no cut was reported. | Start the take with three seconds of silence. |
   | A take has no quiet stretch | No 200 ms of the take is more than 26 dB below its loudest sound, and the take does not open with room tone, so the command cannot tell the room's noise from a ring that never faded. It ends tails 20 dB below the loudest sound and may miss the softer hits. | Start the take with three seconds of silence. If it already does, play harder, move the microphone closer, or record in a quieter room. |
   | A take was recorded in a room only N dB below its loudest sound | The take opens with room tone, but the room is less than 20 dB below its loudest sound. The command finds the hits against an assumed floor, ends each tail where it reaches the room, and may miss the softer hits. | Play louder, move the microphone closer, or record in a quieter room. |

   `analysis.json` records, for each hit, whether it was cut off and at what
   level, and how many of its frames clipped.

   Like `record-pack`, the command writes an immutable pack. An existing
   directory is reused only when every generated file is identical; a changed
   take needs a new directory. The pack holds `manifest.json`, `analysis.json`,
   `instrument.cicada`, `LICENSE.txt` and one compressed WAV per hit. Its audio
   carries the **owner recording** label: you made the recordings, and, as with
   **user recording**, the label records provenance and grants no public
   redistribution rights.

   A kit holds up to 64 pieces. A piece takes up to 32 files, 256 hits, 8 layers
   and 32 hits per layer, and 8,388,608 source frames (175 seconds at 48 kHz;
   see step 5). The pack limits also apply: 256 MiB of audio after trimming and
   a 2 MiB map.
9. **Listen and balance.** Render the starter score that the build wrote, and
   listen to it at the loudness you will use:

   ```sh
   cicada render assets/kits/studio/instrument.cicada -o studio-groove.wav --bars 4
   ```

   Compare the pieces. A piece that is too loud or too quiet against the rest
   gets a `gain_db` in the recipe: -3 is a little quieter, +3 a little louder,
   and 6 dB halves or doubles the level. A pack never changes once it is
   written, so build into a new folder, such as `assets/kits/studio-2`, and
   render again. Repeat until the groove sounds balanced. The table from step 8
   shows where each piece sits before any trim. With one gain for the whole
   session it shows the balance the microphones heard. With a gain per input,
   the arithmetic of step 3 gets you close and your ears do the rest.
10. **Play the kit in your score.** The starter score, `instrument.cicada`, has
    one sampler track and a two-bar groove. To use the kit in your own score,
    copy the `sampler` block that the build printed, not the one inside the
    starter: the starter's `pack` path is relative to the kit folder, and the
    printed one points at the folder you built into.

    A sampler track plays one piece at a time. Write each hit as its note name
    from the table, and let the velocity choose the layer: with three layers,
    velocities 1 to 42 play the soft takes, 43 to 84 the medium ones and 85 to
    127 the hard ones. Velocity also sets the level, in proportion to
    velocity/127, so a hit at velocity 34 plays about 11 dB below the same take
    at velocity 127.

    ```cicada
    cicada 2
    tempo 100
    sampler studio {
      pack = "assets/kits/studio/manifest.json"
      sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
      root = c2
      voices = 16
    }

    track drums studio { level = -3dB }
    pattern groove notes {
      c2 . gb2 . d2 . gb2 . c2 . gb2 . d2 d2 bb2 .
      c2 . gb2 . d2 c2 gb2 . c2 . gb2 . d2 . gb2 gb2
      velocity: 112 . 72 . 104 . 60 . 100 . 72 . 108 34 84 . 112 . 72 . 104 90 60 . 100 . 72 . 108 . 70 40
    }
    scene main { drums = groove }
    song { main*4 }
    ```

    Replace `sha256` with the pin the command printed. This is the starter groove.
    The open hi-hat (`bb2`) ends bar one, and the closed hi-hat (`gb2`) that
    follows it in bar two cuts it off, as a hi-hat pedal would. The soft snare
    (`d2` at velocity 34) is a ghost note from the soft layer.

A sampler track plays one note per step, so a groove on one track never hits
two pieces at once. To play the kick and a hi-hat together, add a second track
that names the same sampler. Keep the closed, pedal and open hi-hats on one
track, because a choke cuts only the notes of its own track. For the same
reason, play a cymbal's choke note on the cymbal's own track.

## Fit a playable model

After recording or importing hits, choose a **Take** and press **Fit model**.
Studio estimates up to ten resonant frequencies, their relative amplitudes and
their decay times. Studio saves both packs. **Sampled** stays selected; the model
is labeled as an approximation and added as a separate muted track. Taps, clicks
and knocks often contain noisy transients that a modal fit cannot reproduce.
Audition the approximation explicitly before choosing it for a track. The
source WAV hash and the exact trimmed-hit WAV hash remain in
`model.json`, with the `user recording` license.

The fitted voice uses the modal engine's bounded contact, resonator, glide and
four-strike variation paths. Measured ratios and decay poles replace the built-in
profile's poles. It accepts every MIDI note, omits modes above the passband, and
allocates no memory during note handling or rendering. Fitting, file admission,
WAV auditions and pack construction happen outside audio rendering.

For immediate score playback, Studio also bakes the fitted engine at five root
notes and three dynamics into a standard pinned sampler pack. The manifest pins
the model JSON checksum as well as the generated audio. **Download score** and
the saved `instrument.cicada` use this pack. Between baked roots, score playback
resamples the modal renders; decay duration changes with that resampling. Studio
audition evaluates the fitted resonators directly at the requested pitch.

The offline equivalent uses the same fitter and bank builder:

```sh
GOWORK=off go run ./cmd/cicada fit-model -o assets/recorded_model \
  --name recorded_model --hit 1 recordings/taps.wav
GOWORK=off go run ./cmd/cicada render assets/recorded_model/instrument.cicada \
  -o recorded-model.wav
```

Put flags before the WAV path. `--hit` is one-based after automatic slicing.
Fitting rejects silent, invalid or very short input. A 60 ms attack spectrum
identifies separated modes; windowed amplitude measurements estimate exponential
decay. Closely spaced modes, rapidly changing pitch, noisy rooms and nonlinear
impacts can reduce fit quality. The displayed decay confidence describes that
regression, not perceptual similarity. Try another take when a fit sounds poor.

See the [modeled desktop](screenshots/modeled-instrument-1440.png) and [mobile](screenshots/modeled-instrument-390.png) views for the controls.
