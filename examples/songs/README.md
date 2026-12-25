# Demo songs

Complete, editable compositions for exploring Cicada beyond a single
loop. Each score is self-contained and uses the edition-2 manifest in this
folder. No audio packs or library downloads are needed.

| Song | Form | Musical focus | Cicada features |
| --- | --- | --- | --- |
| [Silk and Cedar](silk-and-cedar.cicada) | 18 bars at 88 BPM; about 49 seconds | Intimate D-minor World / Chamber Cinema piece with prologue, dialogue, blossom, sanctuary interlude, radiance finale, and epilogue | Native studio engine: solo cello, solo violin, concert koto, fretless oud & singing erhu (`solo`) with `~` slides, `pressure:` swells, `bend:` & live automation, granular ambient cloud (`granular` `cloud` + live `shimmer`), acoustic hand percussion (`handperc`), ducked delay, concert hall reverb, Pultec + Air EQ & Analog mastering limiter (`limiter`) |
| [Neon Overdrive](neon-overdrive.cicada) | 20 bars at 118 BPM; about 41 seconds | Driving A-minor Nu-Disco / Synthwave track with intro build, verse, chorus, breakdown filter sweep, peak drop, and outro | Native studio engine: club 909 kit (`drums`), Moog bass, Prophet stabs, Juno pad & Hammond B3 rotary (`analog`) with dramatic live `automate` filter/resonance sweeps, slow→fast Leslie rotary ramp & scene overrides, Rhodes & muted funk guitar (`pluck`) through Bi-Phase analog phaser (`phaser`) and ducked delay (`delay`), Pultec + Air EQ, VCA comp & Punch mastering limiter (`limiter`) |
| [Velvet Hour](velvet-hour.cicada) | 18 bars at 86 BPM; about 50 seconds | Warm A-minor Neo-Soul / R&B pocket with intro, groove, chorus, breakdown interlude, tenor sax solo, and outro | Native studio engine: Rhodes Mk I & Juno pad (`analog`), J-Bass (`bass`), lo-fi kit (`drums`), studio hand percussion (`handperc`), tenor sax (`wind`) with `pressure:` & slides, ducking delay, plate/hall reverb, opto comp, tape drive |
| [Midnight Pulse](midnight-pulse.cicada) | 20 bars at 122 BPM; about 39 seconds | Driving G-minor Synthpop / French House club track with intro lift, verse, chorus, breakdown build, peak drop, and outro | Native studio engine: club 909 kit (`drums`), Moog bass, Prophet stabs, Juno pad & Hammond B3 rotary (`analog`), Juno BBD chorus, muted funk guitar (`pluck`), ducked tape delay, plate/hall reverb, VCA bus/master comp, console drive |
| [Starlight Overture](starlight-overture.cicada) | 18 bars at 90 BPM; 48 seconds | Sweeping D-minor cinematic film score from quiet prologue through ascent, climax, starlit interlude, grand finale, and epilogue | Native studio engine: concert harp, celesta & timpani (`orch`), cinematic kit (`drums`), bowed violins & cellos (`bowed`), French horns (`brass`), mixed choir vowel swells (`choir`), solo flute (`wind`), shimmer delay, concert hall reverb, VCA comp, console & tape drive |
| [Copper Horizon](copper-horizon.cicada) | 18 bars at 110 BPM; about 39 seconds | Driving A-minor Indie / Alternative Rock arrangement with clean arpeggio intro, verse, crunch chorus, atmospheric bridge, final chorus, and spring-tailed outro | Native studio engine: rock kit (`drums`), pick bass (`bass`) through Ampeg SVT amp, clean guitars (`pluck`) through Fender Twin spring-reverb & Marshall British crunch amps (`ampcab`), Hammond B3 Leslie organ (`analog`), Neve & SSL console EQ, Pultec + Air + VCA + Tape mastering chain (`eq`, `comp`, `drive`) |
| [Sea Glass](sea-glass.cicada) | 8 bars, 81–98 BPM | A reed calls and a sung vowel answers | Editable felt piano, bowed strings, picked guitar and Cantabile. Try Ensemble on `call` or `tide`. |
| [Switchback](switchback.cicada) | 24 bars at 144 BPM, 40 seconds | A B-flat field march with a mellophone answer, a low brass feature and a two-bar drum break | Four modeled brass sections, marching battery, stadium acoustics and editable breath pressure |
| [Anywhere You Are](anywhere-you-are.cicada) | 80 bars at 108 BPM; about 178 seconds | Original D-major electronic soul love song for Danilo; optional vocal melody guide | Tine and reed EPs, moving strings, two-part synth choir, bespoke bass, pad, plucked string and bell, empty vocal recording track |
| [Neon Causeway](neon-causeway.cicada) | 40 bars at 126 BPM; about 76 seconds | Acid groove with a melodic hook, breakdown, return, and fade | Phrases, slides, drum dynamics, PM synthesis, delay/reverb, continuous cutoff and level lanes |
| [Lanterns After Rain](lanterns-after-rain.cicada) | 40 bars at 104 BPM; about 92 seconds | D-minor keyboard groove with extended chords and an A7 turnaround | Modeled tine EP, four-note chords, quarter/eighth/sixteenth grids, velocity rows, two- and four-bar patterns |
| [Tidal Glass](tidal-glass.cicada) | 24 bars at 80 BPM; 72 seconds | Sparse Dorian plucks, slow harmony, and an offbeat answering voice | Graph comb synthesis, polyphonic pad, triplet grid, named placements, markers, stereo space |

Durations exclude the exported effect tail. These are authored compositions,
not generated seed variations. The drum grooves repeat, but the arrangements
change density, harmony, timbre, or register between sections.

[Silk and Cedar](silk-and-cedar.cicada),
[Neon Overdrive](neon-overdrive.cicada),
[Velvet Hour](velvet-hour.cicada), [Midnight Pulse](midnight-pulse.cicada),
[Starlight Overture](starlight-overture.cicada), and
[Copper Horizon](copper-horizon.cicada) showcase Cicada's native studio
engine (built-in modeled voices including expressive solo strings and world
instruments, granular studio clouds, live studio voice automation, modern drum
and hand-percussion kits, studio guitar/bass amps, analog mastering EQ and
limiters, studio modulating delays, choruses, and bi-phase phasers, character
compressors, and console/tape drive) and require the native host rather than
the compact portable WebAssembly image.

## Play and edit

From the repository root:

```sh
make build
./build/cicada check examples/songs/neon-causeway.cicada
./build/cicada studio examples/songs/neon-causeway.cicada
```

Choose **Play** after Studio opens. Use `--audio null` for a silent, device-free
editing session. On a PulseAudio desktop, including WSLg, select the system
output explicitly with `--audio oto`. Substitute any score in the table to open it. The native host renders the
keyboard voice in Lanterns; the legacy portable host needs its keyboard module.

With the binary on your PATH, `cicada check` and `cicada fmt --check` from this
folder check the independent scores.

To keep a personal version, use Save As:

```sh
mkdir -p /tmp/my-neon
./build/cicada save-as examples/songs/neon-causeway.cicada /tmp/my-neon/main.cicada
```

## Render the full arrangements

```sh
mkdir -p build/demo-songs
./build/cicada render examples/songs/switchback.cicada -o build/demo-songs/Switchback.wav --bits 24 --tail 2s --loudness -14 --true-peak-max -1.1 --meta title=Switchback
./build/cicada render examples/songs/neon-causeway.cicada -o build/demo-songs/neon-causeway.wav --bits 16 --loudness -16
./build/cicada render examples/songs/lanterns-after-rain.cicada -o build/demo-songs/lanterns-after-rain.wav --bits 16 --loudness -18
./build/cicada render examples/songs/tidal-glass.cicada -o build/demo-songs/tidal-glass.wav --bits 16 --loudness -20
```

Leaving out `--bars` renders the whole arrangement. The default sample rate is
48 kHz and the default effect tail is three seconds. WAVs stay in the ignored
build folder; the score files are the reusable examples.

Export a note arrangement for another sequencer:

```sh
./build/cicada midi examples/songs/tidal-glass.cicada -o build/demo-songs/tidal-glass.mid
./build/cicada verify-midi build/demo-songs/tidal-glass.mid --ppq 960 --type 1
./build/cicada stems examples/songs/neon-causeway.cicada -o build/neon-return-stems --from 29 --bars 4
./build/cicada verify-stems build/neon-return-stems
```

MIDI keeps the placement starts, bounded note lengths, chords, and section
markers. It carries notes rather than Cicada's instrument sounds or effects.
The stems command isolates the four-bar return, including its effect state
from the preceding sections; use a new destination for each stem render.

## Follow the form

Neon's sections begin at bars 1, 5, 13, 17, 25, 29, and 37. The breakdown at
25 removes the drums; the return at 29 restores the full hook. Inspect the
cutoff at the start of the first chorus and during the preceding lift:

```sh
./build/cicada explain examples/songs/neon-causeway.cicada bass.cutoff @17
./build/cicada explain examples/songs/neon-causeway.cicada bass.cutoff @15
```

Lanterns changes section at bars 1, 5, 13, 21, 25, and 37. Its four-bar harmony
is Dm9, Gm9, Bbmaj7, then C9. The answer changes the final bar to A7, including
an explicit C# that is outside D natural minor. Keep bass and chord changes
aligned when changing the section lengths.

Tidal's markers name the sections. In **Session**, the named-placement view
shows each instance's exact start and exclusive end. `far-in` begins at
`@5.2.1`, one beat after the new harmony. Its pattern restarts there; moving
that placement changes the relationship between the voices without rewriting
their notes. Select the block in **Session** to change its start or length,
or drag it directly in the timeline. The pluck
blends a noise-excited comb with a sine body so it stays audible under the pad;
the sub supports that harmony. Stem comparison is useful here: a brief peak
does not tell you how much energy a part contributes across the phrase.

## Composition exercises and remaining friction

- **Neon:** change `answer`, then compare both bass patterns. Change the
  incoming `smooth` at `@17.1.1` to `step` to hear a jump instead of the build.
  A song-level lane wins over scene settings once its first point is reached.
  Editing a track cutoff while its lane is active therefore does not change
  that moment's target.
- **Lanterns:** replace one chord pitch in the grid, then Undo. Change the
  first bar's velocity values while keeping its pitches. Chord input through
  live note-take commit is still unavailable; authored chords can be edited in
  the grid or Score. Velocity rows need an initial number, even if the first
  melodic cell is a rest.
- **Tidal:** move `far-in` from `@5.2.1` to `@5.3.1`, then restore it. The
  **Start** field in Session makes the beat change exact; dragging the block
  moves it in sixteenth steps. Use Undo to compare, then try copying the
  placement to the ending. A placement loop starts locally; song-scene patterns use the shared
  transport phase. Comparing them makes that distinction audible.
- **Endings:** master level is static in the current kernel. Neon and Lanterns
  fade supported track levels; their post-fader sends fade with them while
  existing effect tails decay. A shared master fade remains useful follow-up
  work.

For a method you can apply to your own song, read
[Composing a complete song](../../docs/manual/composing-songs.md).

## Switchback

Start at bar 7 to hear the mellophones answer the trumpets. At bar 11 the
trombones and sousaphones take the tune. The drum break at bar 15 passes
the figure down the tenors before the brass comes back in.

Try editing the last chord in `trumpets-home`. Keep the notes and velocity
in place and lower the last two pressure values. Listen for the brass
backing off before the cutoff. In `line-crossing`, change a lowercase
`x` to `X` to accent a drum hit without moving it.

## Anywhere You Are

Draco Skysong's original love-song backing for Danilo has a spacious verse,
a rising pre-chorus, a wider chorus, a half-time bridge, and a resolved outro.
The harmony moves through Dmaj9, A/C#, Bm9 and Gmaj9, with Em9/A13 in the chorus.
The `guide` track suggests a melody in F#3–F#4; mute it for a clean backing.
A possible hook is “Anywhere you are / I can find my way back home.”
The guide is synthesized and contains no recorded human vocal.

The 12-track arrangement adds syncopated reed replies, a moving string line,
and two complementary wordless synth voices. Eight piano voices and polyphonic
plucks let notes overlap. Serial EQ inserts separate the foreground instruments;
a dark echo and predelayed room place the ensemble behind them. The second verse
and final chorus introduce different parts, then bar 77 begins a four-bar coda
that resolves to D. Allow six seconds of render tail for the room to decay.

Open Session, select the empty `danilo` audio track, choose your microphone,
and record the full song or punch a phrase. Keep **Follow song tempo (keep pitch)**
enabled to try different tempos after comping. In Automation, select
`danilo.level` and record a level ride while playing the song. Raw takes remain
available when either edit is undone. The disposable album workflow test also
records four bars of the synthesized guide to exercise this path without opening
a microphone.

## Native studio engine showcase songs

Four self-contained studio compositions demonstrate Cicada's native studio
engine across contrasting genres without external samples:

- **Velvet Hour** (`velvet-hour.cicada`, 18 bars at 86 BPM, A minor): opens with
  Rhodes Mk I extended chords (`Am9 -> Dm9 -> Fmaj7 -> Em7`) and 16th-note
  studio hand percussion, locks in a lo-fi kit and gliding J-Bass groove at bar
  3, brings in a Juno pad lift at bar 6 and a breath-shaped tenor sax hook at
  bar 7, pulls back for an intimate interlude at bar 11, and climbs through an
  upper-register sax solo at bar 13 before resolving into a two-bar outro.
- **Midnight Pulse** (`midnight-pulse.cicada`, 20 bars at 122 BPM, G minor):
  layers a club 909 kick tuned to G1 (49 Hz), octave-pumping Moog bass, and
  Juno-chorused Prophet chord stabs (`Gm -> Eb -> Cm -> Dm`), adds muted funk
  guitar at bar 3, blooms with a wide Juno pad at bar 5 and Hammond B3 rotary
  stabs at bar 9, drops the kick for a tension build at bars 13–14, and hits a
  lifted peak drop at bar 15.
- **Starlight Overture** (`starlight-overture.cicada`, 18 bars at 90 BPM,
  D minor): contrasts *piano* concert harp, celesta, cello, and solo flute in
  the prologue (bars 1–2) and starlit interlude (bars 11–12) against *forte*
  cinematic percussion, concert timpani, bowed violins, heroic French horns, and
  mixed choir vowel swells across the ascent (bars 3–6), first climax (bars
  7–10), and grand finale (bars 13–16).
- **Copper Horizon** (`copper-horizon.cicada`, 18 bars at 110 BPM, A minor):
  pairs a Fender Twin spring-reverb clean arpeggio guitar (left) and Marshall
  British crunch rhythm guitar (right) with an Ampeg SVT pick bass, studio rock
  drums tuned to A1 (55 Hz), and a Hammond B3 Leslie organ across an intro,
  verse, crunch chorus, half-time bridge build, lifted final chorus, and
  spring-tailed outro, shaped by Neve/SSL console EQ and a Pultec, Air, VCA,
  and Tape mastering chain.
