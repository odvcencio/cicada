# Cicada standard libraries

These MIT-licensed libraries ship as source embedded in the Cicada host binary.
Import a library, use its qualified names, then run `cicada lib update` from your
project directory to pin the exact bytes:

```cicada
cicada 2
import "std/synth"
track bass synth.glassbass { cutoff = 680Hz }
```

The layout groups related declarations into nine libraries. Each directory has
its own `cicada.mod`, source edition 2, license `MIT`, and author `Cicada project`.

| Import | Public declarations | Source |
| --- | --- | --- |
| `std/synth` | `glassbass`, `nightbass`, `tymbal`, `subline`, `glass`, `vox-chop`, `reese-bass`, `sub-808`, `warm-pluck`, `supersaw-lead` instruments | `examples/glassbass.cicada`, `examples/cicada-chorus.cicada`, `examples/circuit-kit.cicada`, `examples/multifile/parts/voices.cicada`, studio synth graphs |
| `std/drums` | `kick`, `circuit-kick`, `snare`, `hat`, UKG (`ukg-*`), 808 (`*-808`), 909 (`*-909`), DnB (`*-dnb`) instruments; `steel`, `circuit`, `ukg`, `kit-808`, `kit-909`, `kit-dnb` kits | `examples/authored-kit.cicada`, `examples/circuit-kit.cicada`, studio drum graphs |
| `std/drum-machines` | `boom-kit`, `punch-kit` original drum kits (older names `eight-oh-eight`, `nine-oh-nine` still work) | [Classic Drum Study](../../examples/drum-machines/main.cicada), [sound design and limits](drum-machines/README.md) |
| `std/dynamics` | `kick-duck` and `pump` compressor presets; `parallel`, `bus-glue`, `ott-drums`, `ott-master`, `soft-clip`, `sp-1200`, `limiter` effects | [Dynamics presets and their sources](dynamics/README.md), `examples/std-dynamics/main.cicada` |
| `std/fx` | `drive`, `delay`, `reverb`, `comp`, `master-air`, `master-glue`, `master-clip`, `master-limiter`, `master-width`, `master-clean`, `drum-punch`, `drum-glue`, `drum-snap`, `warm-drive`, `sub-clean`, `pump-sidechain`, `wide-chorus`, `track-wide`, `vocal-deess`, `vocal-presence`, `mud-cut`, `slap-delay`, `dub-delay`, `plate-room`, `lush-hall`, `ott-glue`, `stereo-phaser`, `ir-hall`, `ir-plate`, `ir-room` effects | `examples/fx-bus.cicada`, `examples/fx/compressor-bus.cicada`, `examples/std-fx/main.cicada`, studio FX chains |
| `std/keys` | 21 original native keyboard presets: electric pianos, Clav, tonewheel organ, FM, analog poly keys, ensemble strings | [Keyboard patches](keys/README.md) |
| `std/palette` | `hairline`, `bellows`, `kiln`, `relay`, `undertow`, `veil` instruments, `gallery` reverb and `centre` width | [Prism](../../examples/std-palette/main.cicada), [edit the instruments](../../docs/manual/libraries.md#play-and-edit-the-standard-palette) |
| `std/presets` | `acid-squelch`, `acid-round`, `acid-bite`, `mono-lead`; `kit-tight`, `kit-roomy`, `kit-lofi`, `kit-ukg`, `kit-909`, `kit-808`, `kit-boom-bap`, `kit-jungle`, `kit-neosoul`; `glass-bell`, `m1-organ-bass`, `sub-808`, `reese-fm`, `slap-fm`, `ukg-sub`, `suitcase-rhodes`, `dusty-wurli`, `juno-pad`, `solina-strings`, `prophet-stabs`, `warm-brass`, `velvet-piano`; `wt-reese`, `wt-formant-lead`, `wt-evolving-pad`, `gran-shimmer`, `gran-choir-pad` | Acid voice, built-in drum kit, curated keyboard, wavetable, and granular presets |
| `std/transitions` | `riser`, `downlifter`, `impact`, `sub-drop`, `swell` instruments | [Transition instruments](transitions/README.md), `examples/std-transitions/main.cicada` |

The graph voices preserve their example definitions. `circuit-kick` renames the
Circuit kit's kick so it can coexist with the Authored kit's pitched `kick`.
`steel` keeps its original bindings; `circuit` groups the three Circuit kit
voices. `glassbass` uses the Glassbass study's definition. Other examples have
score-specific variations of that voice.

The effects provide reusable defaults for a drive insert, delay and reverb sends,
and a music-bus compressor. Route them in the score to form a chain; libraries
cannot declare buses or track routing. The compressor uses the music bus as its
detector instead of depending on an example's track name. The kit presets target
built-in `drums`, whose lane recipe settings support presets. Authored kits retain
their graph definitions. `roomy` lengthens the built-in kit's decays; add the
standard reverb send when you also want space.

Resolution checks embedded std, project `lib/`, then the user library. A duplicate
path produces `CICADA-LIB-SHADOW`. `cicada lib list` shows paths and resolution
kinds, including duplicates; it does not change pins.

`cicada.sum` records `kind std` and a SHA-256 over the embedded manifest and source
bytes using the same sorted, length-prefixed format as other libraries. Libraries
are versioned with the binary. Upgrading Cicada leaves score pins unchanged. If
an imported std library's content changed, `cicada check` reports
`CICADA-LIB-HASH`, and playback and rendering refuse the changed content. Review
the change, then run `cicada lib update std/synth` (or omit the path for all
imports) to accept and re-pin it. A byte-identical std library needs no re-pin.

Try the new examples under `examples/std-synth`, `examples/std-drums`,
`examples/std-fx`, `examples/std-presets`, and `examples/keys/std`. Existing
examples remain unchanged.
The [manual](../../docs/manual/writing-music.md#standard-libraries) includes one
usage example for each library. Libraries compile on the host; they add no source
or bytes to the core WASM audio kernel. `std/keys` uses the separately loaded
keyboard module in the browser; its manifest requires capability bit 9 (512).
