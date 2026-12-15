# Arc

Play the first four bars, then listen to the same leap in bar 5.
After the short rest, the section takes a fresh bow and climbs to F5.
The C♯ in bar 4 belongs to the A major chord that leads back to D minor.

Open `main.cicada` in the native build of Cicada Studio. In **Sounds →
Ensemble → Players**, try 4 players, then 16. Keep 32 voices so the old
and new pitches can overlap. These are virtual players using the same
recorded violin section. Listen for the level through the slurs.

## Render and check

A portable copy includes the pack. To assemble a copy from this checkout,
run these commands from the repository root.

```sh
mkdir -p build/Arc
cp assets/sampler/demos/arc/main.cicada assets/sampler/demos/arc/cicada.mod build/Arc/
GOWORK=off go run ./tools/sampler/prepare_acoustic.go -out build/Arc/packs orchestral_violin
build/cicada check build/Arc/main.cicada
build/cicada render build/Arc/main.cicada -o build/Arc.wav --tail 1s
build/cicada measure build/Arc.wav --json
```

The render uses the section alone, without reverb or level automation.
The [meter](../../../../docs/manual/exporting.md#find-a-volume-jump-or-a-part-that-disappears-in-mono)
shows where to listen for a brief level rise or a drop on folding to mono.
The strings come from the CC0 edition of Versilian Studios’ VS Chamber
Orchestra 2. The pack contains its license and source credits.
