# External sample instrument packs

A pack is a pinned JSON map plus encoded audio. New downloads default to scaled PCM16 FLAC; the exact tier uses FLAC with gzip WAV fallbacks for float32 recordings that integer FLAC cannot preserve. Existing gzip packs remain supported. All file access, hashing, decompression and map validation finish before playback. The core kernel stays unchanged. `cmd/cicada-sampler-wasm` is an optional 64 KiB-budget kernel for one prepared bank per instance; the same DSP renders offline.

## Graph-generated soundpacks

A generated Visual Sampler map carries `graph_recipe` version 1. It stores the
instrument `declaration`, inclusive `key_low` and `key_high`, `key_step`,
recorded `velocities`, `hold_ms`, and `release_ms`. Each `generated` asset
stores its original MIDI `note`, `velocity`, and `recipe_sha256`. The hash
is SHA-256 over the typed recipe encoded as compact JSON in field order.
Generated WAVs are stereo at 48 kHz with `(hold_ms + release_ms) × 48`
frames. The recipe and origin fields are optional for existing packs.

Rerender edits the declaration and replaces recordings by asset ID. Zone
references, bounds, and configuration carry forward into the new version as
authored. The manifest pin covers the graph as well as the audio and map.
[Generate and edit a graph in Studio](../manual/recording-instruments.md#generate-a-soundpack-from-a-synth-graph).

An expanded recipe includes an optional `extension` object with the current
range, added `roots`, and new recorded `velocities`. The `recipe_sha256` hash
uses the original recipe fields. The manifest pin covers the extension as
well. Optional `graph_bounds` on newly placed or split zones record their
last automatic bounds so later expansion can recognize user mapping edits.

After a selective rerender, `graph_recipe.declaration` is the current graph.
Optional `previous_declarations` stores earlier declarations under their
`recipe_sha256` for recordings that still use them. The hash uses the original
recipe fields with the declaration for that revision. The extension and
earlier sources are included in the manifest pin.

## Recorded acoustic packs

Find these instruments in **Sounds → Sample packs → Recorded acoustic instruments**.
**Prepare** downloads the source WAVs and verifies their exact bytes. **Use sample
pack** writes the pinned sampler to the score. The installed bank plays offline.

| Instrument | Playable range | Response |
| --- | --- | --- |
| Concert flute | C4–A6 | Two recorded dynamics, with a crossfaded sustain and keyed release |
| Oboe | B♭3–F6 | Sustained notes with crossfaded loops |
| Clarinet | D3–F6 | Sustained notes with crossfaded loops or separate staccato takes |
| Bassoon | B♭1–C5 | Sustained notes with crossfaded loops |
| French horn | C2–E4 | Two recorded dynamics, with a crossfaded sustain and keyed release |
| Violin section | G3–D6 | Sustained vibrato, spiccato, pizzicato and tremolo |
| Viola section | C3–D6 | Sustained vibrato, spiccato, pizzicato and tremolo |
| Cello section | C2–F5 | Recorded vibrato, spiccato, pizzicato and tremolo |
| Pizzicato upright bass | E1–B3 | Two alternate takes per layer, with two recorded layers in the low register |
| Marimba | C3–C7 | Mallet strikes with natural decay |
| Trumpet · short and held | G3–B♭5 | Two short takes per dynamic, up to three dynamics. Two sustained dynamics |
| Horn · short and held | B♭2–D5 | Separate tongued and sustained recordings. The upper register has fewer sampled pitches |
| Trombone · short and held | E2–F4 | Three short dynamics with alternate takes. Two sustained dynamics |
| Tuba · short and held | F1–F3 | Two short takes per dynamic. Looping low notes |
| Marching battery | C2–E♭3 | Two strikes per layer, including bass drums, snare, tenors, sticks, rim and crash |

Choose **Orchestral violin**, **Orchestral viola** or **Orchestral cello**
for all four techniques on one track. In the
[Snow project](../../assets/sampler/demos/snow/README.md), hear the cello
switch from spiccato to pizzicato in bar 17. Both short articulations
alternate takes. Use the single-technique packs for separate faders,
as in [Sugar Plum Fairy](../../assets/sampler/demos/sugar-plum/README.md).
For a slurred line, try [Arc](../../assets/sampler/demos/arc/README.md).
It uses 16 virtual players on one recorded violin track.

To build a pack with your own recordings, set the optional `articulation`
field of a zone to `"pizzicato"`, `"spiccato"` or `"tremolo"`. Leave
the field out for the default bow. Give each technique its own round-robin
group numbers. Use the same technique on a matching release zone. Two
techniques can cover the same keys and velocities. Legato and staccato
shape the default attack and release.

For browser playback of a combined pack, use the band kernel and an
external sample bank. `cicada check --profile browser` reports the assets
needed by the score. The encoder keeps every velocity layer and alternate
take of each performed pitch and technique so that pressure still works.
The inline browser image used by the Studio worklet has a separate 2 MiB
limit. Use native Studio playback for these full packs.

For a brass part, put quick notes on **short** and tied notes on **held**.
Short notes keep the recorded release. Held notes loop until you lift the
key. To turn a solo into a section, open `section.cicada` in the prepared
pack folder. Edit the `call` pattern once to change every part. Adjust
each track's level and pan separately. The players share the audio files.
The second player reverses the take order where alternates exist. The third
brass player uses a softer take where available. Each has its own timing
and tuning. Open `instrument.cicada` for a single player.

For a drum pattern, map the kit lanes to the following keys.

| C2 | D2 | E2 | G2 | A2 | B2 | D♭3 | E♭3 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Muted bass | Snare | Low tenor | High tenor | Sticks | Rim | Crash | Open bass |

The [Switchback project](../../assets/sampler/demos/switchback/README.md)
uses these nine packs with a modeled percussion track. It plays in native Cicada.

The flute and horn play the recorded attack before entering a loop in the steady
part of the tone. The bass keeps its plucked decay and damps on key release.
The zone map pins the tuning, trim, and loop points alongside the original
recording hashes. The flute and horn retain the original PCM through the end
of each loop to reduce the memory used in playback. [Versilian recordings and credits](https://github.com/sgossner/VSCO-2-CE/tree/440300901dfe9275fd84e0b7763af1f8443ae62e) · [CC0 license](https://github.com/sgossner/VSCO-2-CE/blob/440300901dfe9275fd84e0b7763af1f8443ae62e/LICENSE)

## Play a recorded section

In a pitched pack sampler, set `players = 8` alongside `voices = 24` to
play eight seats per note with space for three overlapping notes. Each seat
uses its own sample voice and stereo position. Players vary their entrances,
tuning and dynamics from a repeatable seed. A slur joins each seat to its
own previous note. Overlapping releases also use the voice reserve.

The native player accepts 1–16 players and 1–32 voices per track. Omit
`players` for the original single voice per note. A drum kit or a browser
image needs a single player. Studio's **Ensemble → Players** and the
`setsectionsize` edit update the sampler declaration without modifying
the recordings or the pack manifest.

## SFZ import

In Studio, open **Sounds → Sample packs → Import an SFZ instrument**.
Give the SFZ path relative to the project, including its WAV folder, and
choose a sound name. Studio lists an unsupported header or opcode before
installing the sound. The imported WAVs are stored losslessly with their
source checksums. Sample use and distribution follow the source license.

The importer accepts `<global>`, `<group>`, `<region>`, and
`<control> default_path`. It supports `sample`, `key`, `lokey`,
`hikey`, `pitch_keycenter`, `lovel`, `hivel`, `seq_length`,
`seq_position`, `tune`, `offset`, `end`, `trigger=attack`,
`trigger=release`, and the loop modes `no_loop`, `one_shot`, and
`loop_continuous`. Continuous loops need `loop_start` and `loop_end`.
Use standard MIDI numbering or key names such as `c4` for MIDI 60.
Cicada uses each velocity band's midpoint for its normal layer blending.

Includes, macros, switches, and arbitrary SFZ processing opcodes require
another SFZ host.

```cicada
cicada 2
sampler grand {
  pack = "packs/grand/manifest.json"
  sha256 = "EXACT_64_HEX_DIGIT_MANIFEST_HASH"
  root = c4
  voices = 16
}
track piano grand { level = -6dB }
pattern melody { c4 . e4 . g4 . c5 . }
scene main { piano = melody }
song { main*4 }
```

`root` supplies the home octave for relative score pitches; each pack zone has its own recorded root. `voices` limits simultaneous notes; each note can blend two attack layers and two release layers. The manifest hash pins the exact map, configuration, provenance and asset hashes. Packs cannot also declare `asset` or loop `mode`. Existing single-file sampler declarations retain their syntax.

## Override the pack envelope

A pack carries an amplitude envelope in its manifest. A `sampler` declaration can replace any part of it, so a sampled piano can play a short reggae "chk" or a pad can ring longer.

```cicada
cicada 2
sampler chk {
  pack = "packs/grand/manifest.json"
  sha256 = "EXACT_64_HEX_DIGIT_MANIFEST_HASH"
  root = c4
  voices = 8
  release = 30ms
}
track skank chk { level = -6dB }
pattern offbeat { . c4 . c4 }
scene main { skank = offbeat }
song { main*4 }
```

| Field | Range | Unit |
|---|---|---|
| `attack` | 0 ms to 5 s | `ms` or `s` |
| `decay` | 0 ms to 10 s | `ms` or `s` |
| `sustain` | 0 to 1 | none |
| `release` | 1 ms to 10 s | `ms` or `s` |

A field you leave out keeps the manifest value, so a score without these fields renders exactly as before. A value outside its range, a time without a unit, or a field on a single-asset sampler reports `CICADA-SAMPLER-PARAM`. The values travel in the project JSON as `attack_ms`, `decay_ms`, `sustain` and `release_ms`, and in browser images through the pack configuration.

`cicada render score.cicada -o after.wav` resolves packs inside the project folder, including confined symlink traversal. A symlink that leads outside the project is refused, so to share one pack between projects, copy or hard-link its folder into each project (`cp -al` makes hard links, which only works on the same file system). Audio assets, such as an impulse response in `ir/`, follow the same rule, and the error names the symlink: `asset room_ir: expected readable regular file inside project; actual ir/room.wav goes through the symlink ir, which leads outside the project folder`. The project folder is the one that holds `cicada.mod`, or the score's own folder when there is none, so a score in a subfolder such as `songs/theme.cicada` finds `packs/...` at the project root, as it finds its audio assets. `check`, `stems`, `audition`, `play` and Studio resolve packs the same way. `--sampler-baseline` renders the same events through the existing single-region DSP using the same key maps, one fixed recorded dynamic, the first take and the original 2 ms release. The baseline has a separate pool for each key map and is an offline listening reference, not a performance comparison. Stems retain stereo sampler output. The host refuses missing/corrupt packs instead of substituting a synth.

## How velocity sets the level

Velocity picks the recorded layers that play, and a pack's soft layers are already recorded soft, so the sampler does not scale them a second time. This recorded-dynamics law applies to a pack whose sounding zones all share one `Gain` (equal to within one part in a million), as in the catalog's CC0 packs and the full acoustic kit; that common gain still applies. For a note with two or more recorded layers:

- at a layer's centre velocity (its `Layer`), the recording plays at its recorded level;
- between two centres, the two recordings crossfade, so the level moves from one recording to the next. Layers count per note: when a pack splits the velocity range between layers (1-63 and 64-127, say), the sampler still blends the neighbouring centres across the split, so the level stays continuous and rises with velocity;
- above the loudest centre, the loudest recording plays at its recorded level, so velocity 127 sounds as it always has;
- below the softest centre, velocity scales the softest recording by velocity/centre. With the grand's softest centre at 24, velocity 12 plays 6 dB under the pp recording and velocity 1 about 28 dB under it.

An attack with one recorded layer (the `nylon` guitar, the open hi-hat, the full kit's cross-stick) has no other dynamics and keeps a level proportional to velocity/127. A release recording follows its note's attack. When the attack has two or more layers, the release follows the same rule as the attack, and a release with one layer plays at min(1, velocity/centre), so it keeps its balance with the attack. When the attack has one layer, the release keeps velocity/127, as the attack does.

The band-capable sampler supports up to 16 velocity centres per note and playing technique in a held attack or release map. Pressure can move between these centres while the note rings. The sampler refuses larger held maps at load time. One-shot maps without releases can use more centres because they do not need a held-pressure morph.

A pack's own `Humanize.Velocity` moves each played velocity by a seeded amount. With recorded dynamics the moved velocity is kept whenever an attack recording of the note covers it, even when that moves the note across a layer boundary into a layer of another group: the layers blend continuously across the boundary, so the move changes the level by about what the same velocity change would anywhere else. A pack whose zone gains differ keeps the earlier rule, in which a move into another group's zone is undone and the written velocity plays.

That shifts the balance between one-layer and layered keys of the same pack, because only the layered keys get louder at low velocity. Measured at `x1`: in `full-kit-shells` the snare (`d2`) went from 12.6 dB under the cross-stick (`c#2`) to 5.4 dB over it, and in the catalog `kit` the closed hi-hat gains up to 14.5 dB on the open hi-hat. Rebalance with the kit lanes' levels if a groove relied on the old balance.

A pack whose zones carry different gains keeps velocity/127 for every key: it has shaped its velocity response against that multiplier. `cicada-keys-pack` sets each zone's gain to 127 over its centre for that reason, and `cicada record-pack` kits keep the level described in [Record your own drum kit](../manual/recording-instruments.md#record-your-own-drum-kit). A zone gain of 0 is a choke command and does not count. `cicada check --json` names the law each declared pack uses, in `packs[].velocity_law`: `recorded` or `velocity/127`.

For the grand at A4, a 0 dB fader and no effects, this rule plays velocity 24 at -57 dBFS peak (it was -71), velocity 56 at -40 (was -47) and velocity 88 at -24 (was -27); velocity 120 and above are unchanged within 0.5 dB. From velocity 30 to 120 the level now spans 34 dB of peak level, where it spanned 47. Just above a centre the level can dip where two takes are not time-aligned and partly cancel: at A4 it falls about 1.5 dB in RMS (3 dB in peak) from velocity 56 to 58 before it rises, because the grand's 56 and 88 takes are offset by about 1 ms. Listen across a layer boundary when that matters.

## Memory limits

A sampler band for the browser follows its own rules: see [Sample bands in the browser](band.md).


A host keeps a pack's audio in memory as decoded float32 PCM, four bytes per sample and channel. For the catalog's six CC0 packs that is 461.8 MB, about six times their 75.8 MB PCM16 FLAC download. The limit depends on where the pack plays:

| Where | Limit on pack audio in memory |
| --- | --- |
| `cicada render`, `stems`, `play`, `audition`, `check` and Studio | One cap shared by every pack in the project, 1 GiB by default. `--max-resident-pcm <size>` sets it on each of these commands. `CICADA_MAX_RESIDENT_PCM` sets it when the option is omitted, which is how a launcher that passes no flags gives Studio another cap. |
| Browser image and WAM2 export (`cicada wam2`, `cicada check --profile browser`) | 64 MiB for all packs and sampler assets together. The image that holds them is limited to 2 MiB. |
| `cmd/cicada-sampler-wasm` | 256 MiB for the one bank an instance holds. |

Each pack also stays under the 256 MiB limit described below, so the default cap holds up to four packs of that size. Sampler assets that are not packs keep their own 64 MiB limit.

```sh
cicada render song.cicada -o song.wav --max-resident-pcm 2GiB
```

A size is a whole number with `B`, `KiB`, `MiB`, `GiB` or `TiB` (powers of 1024), or `KB`, `MB`, `GB` or `TB` (powers of 1000). Write a unit in capitals or in lower case, as above; `Mb` is refused because it can read as megabits.

The cap is counted from the pack manifests, which list the frames and channels of each asset, before any audio is read. A project whose packs would decode to more than the cap is refused without allocating its audio. The message names the cap and the size when the cap was crossed:

```text
sampler packs exceed the native resident PCM cap (--max-resident-pcm): loading packs/bass/manifest.json would hold 139.35 MiB (146117712 bytes) of decoded PCM, cap 100 MiB (104857600 bytes)
```

Samplers that name one pack share one decoded copy, and the cap counts it once.

### One copy in a process

A process decodes a pack once. `cicada play` reloads, Studio requests and exports, and `cicada audition` (which compiles the score and then renders it) reuse the copy that an earlier compile decoded, when the pack has the same folder, manifest path and manifest bytes. The manifest pins every audio file by hash, so the same manifest means the same audio; an audio file changed on disk behind an unchanged manifest does not change the copy in memory until the process restarts. The output rate is not part of that identity, because the audio does not depend on it. Each rate is checked once.

The process keeps decoded packs after a compile returns, so that the next compile finds them. It drops the least recently used pack when it holds more than the cap and a newer pack needs the room. A reload that leaves the packs alone therefore adds no pack memory. A reload that points a sampler at another pack holds both packs until the new score takes over at the next bar. Edits saved in quick succession can leave the playing score, the score waiting for the next bar and the score being compiled each holding packs of its own, so if every edit changes a pack the worst case is three times the cap for a short time.

Studio checks that the score compiles on every state request and every edit. That check reads the manifests, counts the declared size against the cap and confirms that each audio file is present at its declared size. It decodes no audio. Damage inside an audio file (a corrupt file of the right size) shows when the engine decodes the pack: when Studio starts playback, builds a render or runs an export.

## Checking a score against its packs

`cicada check` reads every pack that a score declares and reports three kinds of problem. It resolves pack paths from the project folder, where it finds audio assets.

- `CICADA-SAMPLER-PACK`, at the `sampler` declaration: the pack does not load (a missing file, a damaged file or a manifest that differs from its `sha256` pin), or it cannot play at 44.1, 48 or 96 kHz, the rates that the browser exports. A pack whose lowest zone key is far below its root can play at 48 kHz and not at 96 kHz, because the playback ratio is the recording's rate over the output rate and must stay within 0.125 to 8.
- `CICADA-SAMPLER-MEMORY`, at the declaration of the sampler whose pack takes the total past the cap: the manifests declare more PCM than `--max-resident-pcm` allows (1 GiB unless you give another size), so `render`, `stems` and `play` would refuse the score. The check reads the figure from the manifests, as they do.
- `CICADA-SAMPLER-ZONE`, at the note in the source: a scored note falls outside every zone of its track's pack.

```text
song.cicada:24:8: error CICADA-SAMPLER-ZONE: pitch c0 (MIDI 12) on track lead, pattern demo, is outside every zone of the pack for sampler sound (packs/bass/manifest.json, which covers MIDI 23-66)
```

Check proves that each pack loads by decoding it, one pack at a time: it keeps the zone table, lets the audio go, and only then reads the next pack. Its memory use follows the largest single pack, not the total.

Without the zone check the note stops the render later, with engine fault 29, and stops the music in a browser. The check applies the pattern's `transpose` and each step's velocity, and a note can be outside every zone because of its velocity when the pack's zones leave a gap there (the message then adds `at velocity N`). Release zones do not start a sound, so they do not count. A note that a phrase use supplies is reported at the `use`, with the phrase's name and the use's transpose, because the use can be what moved it out of the pack's keys. A pattern that no scene, arrangement placement, chain or live stinger plays on the track is not checked.

## Manifest version 1

`format` is `cicada.instrument-pack/1`. `config` holds `sample.InstrumentConfig` (`FilterTaps` 0, 48 or 32 selects the resampler filter family; see [Sample bands in the browser](band.md)); `Humanize.Seed` is an exact uint64 decimal string. `assets` declare unique IDs, relative audio paths, byte counts and SHA-256 hashes, source URLs/hashes, source rate/frame/channel dimensions, SPDX licence, licence URL and any required attribution. Accepted licences are CC0-1.0 and CC-BY-4.0; CC-BY needs attribution. Each pack is limited to 256 MiB decoded planar float32 PCM, 4096 assets/zones and 2 MiB JSON. Each asset is limited to 8 million frames. Code remains MIT; audio retains its own licence.

`encoding: "flac"` assets include `pcm_sha256` and a positive float32 power-of-two `scale`, with `.flac` paths. The PCM pin hashes channel-major float32 values in little-endian order after applying the scale. Declared frames, rate and channels must match the stream before PCM can reach playback. Exact FLAC uses scale 1. `encoding: "wav-gzip"` fallbacks also include `wav_bytes` and `wav_sha256`; scale is 1. Legacy assets omit `encoding`, `scale` and `pcm_sha256` and retain their existing compressed/WAV pins. Encoded bytes, dimensions and canonical PCM are admitted by the host APIs from `host/audioencoding`.

Zones name an asset and declare `Root`, `KeyLow/High`, `VelocityLow/High`, velocity centre `Layer`, key `Group`, zero-based round-robin `Position` and `Count`, `Release`, linear `Gain`, `TuneCents`, source-frame region/loop bounds and `Crossfade`. `ChokeGroup` zero disables choking; matching nonzero groups release old notes in 2 ms. `OneShot` ignores key-up. Group maps may not overlap ambiguously; each declared cycle must be complete. Velocity crossfades use the neighbouring centres and linear amplitude weights. This preserves coherent recordings; unrelated samples can produce phase cancellation and still require listening review.

`ChokeSustain: true` keeps a zone in its choke group while allowing successive strikes to overlap. A dedicated choke zone with the same group and `ChokeSustain: false` damps all those strikes. Omitted/false retains exclusive hat behavior. The optional sampler WASM packs this flag into descriptor word 19 bit 9. Older modules reject the new flag during preparation.

## Catalog tiers

Catalog entries retain their legacy manifest and pin and add a `tiers` map containing each alternate manifest, pin and download size, choosing `hq16` by default, `lossless` for exact PCM or `gzip` for the original bank. Distribute catalogs as trusted metadata; native downloads require an explicit catalog SHA-256 pin. Studio's Instruments panel offers PCM16 FLAC and Exact download choices and provides the pinned sampler declaration after verification. Existing score declarations always load their explicit manifest/pin.
