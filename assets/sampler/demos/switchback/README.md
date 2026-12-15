# Switchback

A 24-bar field march in B♭ at 144 BPM. The brass players share written
parts. French horn covers the mellophone line and tuba covers the
sousaphone line. The drumline combines recorded strikes with a quieter
modeled kit.
The march uses individual notes and hits throughout.

## Play the portable project

If the folder already contains `packs/`, open `switchback.cicada` in
Cicada Studio or run `cicada play switchback.cicada` from this folder.
Use the native player. The browser kernel cannot load sampler kit lanes.

## Build the project from the repository

From the repository root, copy the score to a fresh directory and prepare
the nine instruments. The download is about 140 MB. You can pass
`-source /path/to/VSCO-2-CE` before the instrument names to use a local
copy. Cicada verifies every WAV against the same catalog either way.

```sh
make build-core
mkdir -p build/switchback
cp assets/sampler/demos/switchback/*.cicada assets/sampler/demos/switchback/cicada.mod build/switchback/
GOWORK=off go run ./tools/sampler/prepare_acoustic.go -out build/switchback/packs \
  trumpet_short trumpet_held horn_short horn_held trombone_short trombone_held \
  tuba_short tuba_held marching_battery
build/cicada check build/switchback/switchback.cicada
build/cicada render build/switchback/switchback.cicada -o build/switchback.wav \
  --bits 24 --tail 2s --loudness -14 --true-peak-max -1.1
```

## Change the performance

- In `switchback.cicada`, change a note in `trumpets-climb-short`. All three
  trumpet players follow it. To sustain a note, move it and its velocity to
  the matching held pattern and add ties with `-`. Each group of eight brass
  cells lasts one bar.
- In `players.cicada`, use the level and pan on each chair to change the
  seating. Mute the two outside players to leave the center soloist.
  Mute `rims` to hear the recorded percussion alone.
- In `dynamics.cicada`, edit the level curves of the held notes. The curves
  control the faders during playback. Try a gentler swell in bar 24.
- Open any pack's `instrument.cicada` or `section.cicada` to start another
  piece. Keep its manifests and compressed WAVs together.

The recordings come from [Versilian Studios' VS Chamber Orchestra 2 Community Edition](https://github.com/sgossner/VSCO-2-CE/tree/440300901dfe9275fd84e0b7763af1f8443ae62e)
under [CC0](https://github.com/sgossner/VSCO-2-CE/blob/440300901dfe9275fd84e0b7763af1f8443ae62e/LICENSE).
Each manifest identifies the recording, source hash and playback settings.
