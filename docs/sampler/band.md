# Sample bands in the browser

A marching band is thirteen instruments, 60 to 70 sampled voices at once and
about 300 seconds of recordings. This page says how Cicada plays one in a
browser from its score, what it costs and what it gives up. Read
[Sampler packs](packs.md) first.

## Parts

| Part | What it does | Where |
| --- | --- | --- |
| Band packs and the bank | `cicada-band-bank` turns instrument packs into band packs (48 kHz, short filter, shorter sustain loops, the loudest layer of a sustained instrument) and writes the sample bank: one Opus file per recording and `bank.json` | `cmd/cicada-band-bank` |
| Band image | A kernel image with the chords, kit lanes bound to packs and up to 128 voices a band needs, and no audio: each asset is an ID | `kernelimage.EncodeBand`, `gamescore.BuildBand` |
| Band kernel | The core kernel built with `-tags band`: 128 voices, sampler chords, pack kit lanes and `gosx_audio_pcm_alloc` | `make build-band-wasm`, `cicada-band.wasm` |
| Score pack | `gosxhost.Pack` with `Kernel` 5 and a `Needs` list of the assets to load | `sdk/gosxhost` |
| Check | `cicada check --profile browser` accepts such a score and says it needs the band kernel | `cmd/cicada` |

## The bank

```sh
cicada-band-bank -packs <folder of packs> -out <folder> [-taps 32] [-kbps 64]
```

For the thirteen real-band packs (VSCO 2 CE, CC0) the bank holds 85 recordings,
144.6 s of audio, 1.30 MiB of Opus at 64 kb/s. It writes `<out>/packs/<name>`
(the band packs a score declares) and `<out>/bank/` (`bank.json` and
`samples/<id>.opus`). `<id>` is the 16 hex digits of the asset ID: the first
eight bytes, little endian, of the SHA-256 of the recording's float32 PCM as the
band pack decodes it. A score that declares the band packs compiles to an image
that lists these IDs.

Four choices make the bank smaller than the packs. Each changes the sound a
little, and each has a flag.

| Choice | Effect | Flag |
| --- | --- | --- |
| 48 kHz instead of 32 kHz | Browsers decode Opus at the page's rate (48 kHz), so the bank is stored at it; frames are 1.5 times as many | `-rate` |
| Sustain loop cut to 1 s | A looped recording keeps its attack and 1 s of loop instead of 2 s: 144.6 s of audio instead of 189.6 s | `-loop-seconds` (0 keeps the loop) |
| Loudest layer only | A sustained instrument (wind or brass) keeps its loud recording. Wind notes carry no velocity and play at 100, a blend of 15 % of the soft layer and 85 % of the loud one, so the loss is the soft layer's 15 %. Percussion keeps every layer | `-loud-layer=false` |
| Opus at 64 kb/s | Lossy; decoders round differently, so a browser's output is close to `cicada render` of the band pack and not bit for bit. The tool decodes each file and refuses one whose length changed | `-kbps` |

The image keeps only the recordings the score's notes can start (see
`host/kernelimage/prune.go`): a fight song needs 14 to 71 of the 85, 5 to 22 MiB
as float32. Pruning is lossless: an unreached zone keeps a one-frame silent stub
so that the instrument still sees every layer of a note, and
`TestBandImageKeepsNoPCMAndRendersTheSameAsTheWholePack` compares the bits.

## The short resampler filter

The sampler resamples with a Kaiser-windowed sinc of 96 to 768 taps. A band
instrument has nothing near its Nyquist, so a pack can name a shorter family in
its manifest: `"FilterTaps": 48` or `32` (`sample.InstrumentConfig.FilterTaps`).
Each family has five banks for playback ratios up to 2; a pack that plays a note
higher than that is refused when it loads. A short family builds 5 tables of
about 0.1 to 0.2 MB instead of eight of 8.6 MB.

Measured by `go test ./kernel/voice/sample -run Short -v`, source tones in
kilohertz of the 32 kHz recordings, played at 48 kHz (ratio 2/3):

| Filter | Gain at 10 kHz | 11 kHz | 12 kHz | 13 kHz | 14 kHz | Alias rejection, ratio 1.19 / 1.5 |
| --- | --- | --- | --- | --- | --- | --- |
| 96 taps | 0.00 dB | 0.00 | 0.00 | 0.00 | -1.29 | 124 / 122 dB |
| 48 taps | 0.00 dB | 0.00 | -0.06 | -2.46 | -14.4 | 95 / 97 dB |
| 32 taps | 0.00 dB | -0.29 | -2.94 | -11.3 | -30.8 | 77 / 77 dB |

A note at exactly the root's pitch with a source at the output rate bypasses the
filter and copies the bits.

## CPU

`tools/sampler/band_image_cpu.mjs` runs a band image in `cicada-band.wasm` under
Node (V8) and times each `gosx_audio_render(128)`: a block lasts 2.667 ms at
48 kHz. The kernel does everything: voices, mixer, reverb and compressor. For
`music/schools/s00/fight.cicada` of the game (12 tracks, 114 voices reserved,
a 75 s song, 66 recordings), on a host with a load average of 11 to 14:

| Filter | p50 | p99 |
| --- | --- | --- |
| 96 taps | 22.8 % | 38.3 % |
| 48 taps | 18.5 % | 40.8 % (noisy; two runs gave 31 and 41) |
| 32 taps | 12 to 14 % | 19 to 24 % |

`gosx_audio_init` takes 41 ms with 32 taps (204 ms with 96): the image decode,
the engine and the tables. It runs on the audio thread when a node is created.

## What it does not do

- It does not stream. All the recordings an image needs sit in the kernel as
  float32 before it starts: 5 to 22 MiB per score.
- Each score is its own kernel instance, so a host stages the next one ahead.
- A band image does not run in the portable kernels. `gosxhost.Pack.Kernel` is 5
  and `RequiredCapabilities` has `CapabilityBand`, so a host that has no band
  kernel refuses the pack by capability.
