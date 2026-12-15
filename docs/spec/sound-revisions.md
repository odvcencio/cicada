# Sound revisions

A sound revision is a whole number that `cicada version` prints. It goes up
when a fix changes how existing songs sound: the same score, rendered by the
newer binary, gives different audio bytes. It does not go up for a new feature,
for a change that leaves every existing score's bytes alone, or for a change
to what a score means (those are gated by language edition).

To reproduce the sound of an old render, install the binary version that
printed that sound revision and render with it. `cicada version --json` gives
the version in `version` and the number in `sound_revision`.

```
$ cicada version
cicada v0.2.0 (0123456789ab) sound revision 2
```

## Revisions

| Revision | First release | Change |
| --- | --- | --- |
| 1 | v0.1.0 | The baseline: how every voice and processor sounded at v0.1.0. |
| 2 | next release after v0.1.0 | Granular voice tuning fix: the granular voice now plays at the written pitch at every sample rate. Before, it was flat at 44.1 kHz and sharp at 96 kHz. Songs without a granular track render the same bytes. |
| 3 | unreleased | A slurred recorded section enters the sustain at a different position for each player. |

### Revision 3 and recorded sections

On native playback, a recorded sampler with `players` greater than one
used to start every player at the same sample on a successful legato join.
The copies reinforced each other before drifting apart. Each player now
enters at a repeatable position in the loop. Its pressure layers share that
position. Single players, fresh attacks and unjoined notes keep their timing.

In an eight-bar study for 16 violins, the median level difference between
the start and body of 20 joined notes fell from +6.1 dB to −0.1 dB at
48 kHz. The comparison uses stereo RMS from 40 to 170 ms and from 270 to
540 ms after each onset. It excludes notes shorter than those windows.

### Revision 2: granular tuning

The built-in granular sources hold 179 whole cycles in 32,768 samples at
48,000 Hz, so their fundamental is 179 × 48,000 / 32,768 = 262.207 Hz, not C4.
The old voice assumed a C4 source and never corrected the read rate for the
output rate. The new read increment is noteHz / 262.207 × (48,000 / rate).
Granular voices that play a user buffer keep their root-note behaviour and
their bytes.

Pitch error of A4 (440 Hz), measured by FFT with parabolic interpolation on one
grain with spray 0 (`kernel/dsp/granular/tuning_test.go`):

| Output rate | Before | After |
| --- | --- | --- |
| 44,100 Hz | -142.86 cents | 0.00 cents |
| 48,000 Hz | +3.84 cents | 0.00 cents |
| 96,000 Hz | +1,203.84 cents | 0.00 cents |

Every granular track that uses a built-in source changes at every rate.

## Adding a revision

1. Raise `SoundRevision` in `internal/buildinfo/buildinfo.go` in the same commit
   as the fix.
2. Re-pin the outputs the fix changes, and say why in the commit.
3. Add a row above and a short section that names what changed, which scores
   are affected, and the measured before and after.
