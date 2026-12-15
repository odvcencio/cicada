# Dance of the Sugar Plum Fairy

Open `dance.cicada` in Cicada Studio. Listen for the celesta at bar 5,
then jump to bar 41. The same tune returns an octave higher, and the
strings trade their plucks for pairs of light bow strokes.

This chamber arrangement covers the complete dance from Tchaikovsky’s
*Nutcracker Suite*, Op. 71a, II b. It follows the
[orchestral score in the Sibley Music Library](https://sibleydigitalscores.lib.rochester.edu/files/original/430472/39087009433006score.pdf#page=48).
The bassoon takes the low bass clarinet replies. An oboe covers the
English horn line. All parts use concert pitch.

## Play or change the music

With the portable project, keep `packs/` next to the score. From this
folder, run `cicada play dance.cicada` or use Studio’s native player.

| Bars | What to try |
| --- | --- |
| 1–16 | In `strings.cicada`, follow the offbeats against the cellos and basses. In `winds.cicada`, look for the bassoon’s first answer at the end of bar 8. |
| 17–32 | In `dynamics.cicada`, change how quickly the bowed strings fade after the accent in bar 20. Listen for the celesta underneath. |
| 32–40 | Solo `tenor` and `treble` to hear how the two hands share the cadenza. The pickup begins in bar 32. The next eight bars give the free passage a tempo map you can edit in `dance.cicada`. |
| 41–56 | Mute `violin_tips`, `viola_tips` and `cello_tips` to hear what the short bow strokes add to the reprise. The last chord brings back the plucked strings. |

Both hands play the editable `sugar` instrument in `players.cicada`. Try
lowering `steel` from 0.42 to 0.2 to soften the strike. Change `release`
to shorten or extend the ring. Each hand has its own fader.

The parts use performance patterns. Pitch 60 is middle C. Each quarter
note lasts 960 ticks, a sixteenth lasts 240, and a bar of 2/4 lasts 1,920.
Each pattern counts from zero. Small offsets between players are written
into the notes. You can edit the notes, their timing and the tempo separately.

## Prepare the packs from a source checkout

Skip this step if the project already has its `packs/` folder. Otherwise,
run the following from the repository root. The 15 instruments use about
468 MB of source recordings. To use a local copy, add
`-source /path/to/VSCO-2-CE` before the instrument names.

```sh
make build-core
mkdir -p build/sugar-plum
cp assets/sampler/demos/sugar-plum/*.cicada assets/sampler/demos/sugar-plum/cicada.mod build/sugar-plum/
GOWORK=off go run ./tools/sampler/prepare_acoustic.go -out build/sugar-plum/packs \
  violin_pizzicato viola_pizzicato cello_pizzicato upright_bass_pizzicato \
  violin_spiccato viola_spiccato cello_spiccato \
  violin_section viola_section cello_section \
  concert_oboe concert_bassoon concert_flute concert_clarinet horn_held
cd build/sugar-plum
../cicada check dance.cicada
../cicada render dance.cicada -o dance.wav --bits 24 --tail 3s --loudness -18 --true-peak-max -1.4
../cicada midi dance.cicada -o dance.mid
```

The MIDI file carries the tempo map, performances and velocities. Use the
Cicada project for the celesta graph, recorded players, faders and hall.
To start another piece with a single recorded instrument, open its
`packs/<instrument>/instrument.cicada` and keep the pack files together.

The [VS Chamber Orchestra 2 Community Edition recordings](https://github.com/sgossner/VSCO-2-CE/tree/440300901dfe9275fd84e0b7763af1f8443ae62e)
come from Versilian Studios under [CC0](https://github.com/sgossner/VSCO-2-CE/blob/440300901dfe9275fd84e0b7763af1f8443ae62e/LICENSE).
The pack manifests list the source files and their hashes.
