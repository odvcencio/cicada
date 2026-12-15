# When the Snow Lifts

Open `snow.cicada` in Cicada Studio. This 24-bar chamber waltz borrows
a figure from Tchaikovsky’s *Dance of the Sugar Plum Fairy*. Each of
the three string sections changes stroke on a single track. The fourth
track plays the editable celesta in `players.cicada`.

## Try a different performance

1. In `strings.cicada`, find `cello-returning`. Change the first
   `spiccato` to `pizzicato`. Compare the two attacks in bar 17.
2. In `violin-flight`, change the middle pressure point of a tremolo
   note. Listen to the string swell around the cello line in bars 13–16.
3. In `players.cicada`, lower the celesta’s `steel` from 0.31 to 0.18
   to soften the hammer. Adjust the level and pan of each section here.

The D sharps belong to the B dominant chords in E minor. The G sharps
turn the final two bars to E major.

## Prepare the recordings

The portable project includes its `packs` folder. If you are starting
from the source checkout, run these commands from the repository root
to prepare the packs and make a listening copy.

```sh
mkdir -p build/symphony/Snow
cp assets/sampler/demos/snow/*.cicada assets/sampler/demos/snow/cicada.mod build/symphony/Snow/
GOWORK=off go run ./tools/sampler/prepare_acoustic.go -out build/symphony/Snow/packs orchestral_violin orchestral_viola orchestral_cello
build/cicada check build/symphony/Snow/snow.cicada --profile browser
build/cicada render build/symphony/Snow/snow.cicada -o build/symphony/Snow.wav --bits 24 --tail 3s --loudness -18 --true-peak-max -1.4
```

The strings use [VS Chamber Orchestra 2 Community Edition](https://github.com/sgossner/VSCO-2-CE/tree/440300901dfe9275fd84e0b7763af1f8443ae62e)
by Versilian Studios. Each pack includes the CC0 notice and pins its
recordings by SHA-256.
