# Managing libraries

A library holds reusable instruments, patterns, phrases, presets, effects,
kits, samplers, and audio assets. Import it by its slash-separated path:

```text
import "demo/tone"
track lead tone.tone {}
```

## Create and inspect a library

```sh
cicada lib new demo/tone
cicada lib list
cicada lib show demo/tone
```

`new` creates a valid edition-2 `cicada.mod` and a starter instrument in
`main.cicada`. Edit the source and set the manifest's license and author before
sharing it. Names beginning with `_` are private. Library audio belongs under
`audio/` and asset declarations carry the same SHA-256 metadata as score assets.

The user library defaults to `os.UserConfigDir()` plus `cicada/lib`: the user
config folder on Linux, Application Support on macOS, and AppData on Windows.
Set `CICADA_LIBRARY` to use another directory. Paths in imports and manifests
always use `/`; the commands convert them to the operating system's disk paths.

To keep the full library name in a chosen directory, use:

```sh
cicada lib new demo/tone --dir ./lib/demo/tone
```

An absolute or dot-prefixed directory also works as `PATH`; its final directory
name becomes the library name. Existing destinations are refused. The `std`
namespace belongs to embedded libraries.

`list` reports all available library paths and their resolution kinds (`std`,
`project`, or `user`), including duplicate locations. `show` resolves one path
and prints its original manifest, declaration names (including private names),
audio file paths, content hash, and resolution directory. Neither changes pins.

## Play and edit the standard palette

Open [Prism](../../examples/std-palette/main.cicada) in Studio. Swap
`palette.hairline` for `palette.relay` on the `arc` track. The notes, pressure
gestures, room sends and tone changes stay in place.

| Instrument | Morph at 0 | Morph at 1 |
| --- | --- | --- |
| `hairline` | Bowed wire | Glass harmonics |
| `bellows` | Airy reed | Brass buzz |
| `kiln` | Wooden mallet | Ceramic ring |
| `relay` | Electric tines | Saturated pickup |
| `undertow` | Sub bass | Detuned saws |
| `veil` | Vowel filters | Tape strings |

Each instrument has three controls from 0 to 1. `morph` blends the two
sounds, `colour` shapes the spectrum and `motion` sets movement or detuning.
`release` sets the tail in milliseconds. Write a setting on the track to
automate it. Here the sound changes over two bars.

```text
import "std/palette"
track lead palette.hairline { morph = 0 colour = 0.65 motion = 0.4 release = 320ms }
automate lead.morph { @1.1.1 0 @2.4.1 1 smooth }
```

In **Project libraries**, choose **Explore the six morphing instruments**.
Select a sound and choose **Preview sound**. The desktop preview sweeps
through the blend without changing your score. Portable previews
repeat the same two notes at the two ends of the blend. Use native playback
for continuous instrument automation.

To build a new instrument from any bundled library, copy its source into
your project. For example, run this from your project directory.

```sh
cicada lib new lab/tones --dir lib/lab/tones --from std/palette
```

1. Open `lib/lab/tones/palette.cicada`. Duplicate the `instrument kiln` block,
   rename the copy to `porcelain` and try changing the clay ratio `2.71` to `3.12`.
2. Import `"lab/tones"` and use `track lead tones.porcelain { morph = 1 }`.
   Keep the four parameter names to get the same Studio preview.
3. Run `cicada lib update lab/tones` and `cicada check main.cicada`. Repeat
   after editing the copied library. Each version has its own content hash.

The copy keeps the original license and credits. It is independent of the
embedded library. Leave out `--dir` to make a user library for multiple
projects. Cicada refuses to overwrite an existing directory.

## Pin an intended change

After adding an import, run these commands from the project folder:

```sh
cicada lib update
cicada check
```

`cicada.sum` records each imported library's resolution kind and SHA-256 hash
over its manifest, declared sources, and every audio file. Imports include
transitive dependencies. A changed or missing pin is a `CICADA-LIB-HASH` error;
the score cannot silently pick up a different sound. Inspect the change before
running `cicada lib update demo/tone` to accept it. With no path, `update` pins
all imported libraries and removes unused pins. Versions and remote fetching
are not available.

## Keep a project portable

```sh
cicada lib vendor
cicada check
```

`vendor` verifies the current pins, copies imported user libraries (including
transitive imports) into project `lib/`, verifies copied hashes, and changes
their pins from `user` to `project`. Hashes and source bytes stay the same.
Embedded standard libraries stay in the host binary.

Copies are staged before directory renames; the sum is published last. A
failure removes newly published copies and leaves the sum unchanged. An
existing library at the same path must have the same hash; different content
is refused. Repeating the command is safe. A project pin explicitly selects
its vendored library even while a user copy exists or changes. Unpinned
duplicate locations still produce a shadowing error.

Studio Save As and `cicada save-as` automatically copy imported user and project
libraries and write project pins before publishing the target score. The copy
then loads and renders without the original project or user library.

`cicada bundle main.cicada song.zip` packages that portable copy as a ZIP.
`cicada-bundle.json` lists its files with byte counts and SHA-256 hashes, and
records the bundled library identities. Extract the archive and open
`main.cicada`; embedded standard libraries still come from the Cicada host.
The archive also contains the retained takes and recovery files copied by Save
As, which may include unpublished work. After extracting a bundle, run
`cicada bundle --restore-history main.cicada` from its directory to attach
inventoried recovery versions to the extracted score. The command verifies
their hashes, retains the extracted originals and refuses conflicting files;
it can be repeated safely. It also accepts bundles made before this command
was added. For new multi-file bundles, it also restores recovery versions for
other owned source files. Restored files appear beside their source with
`.cicada-studio-` names; keep each `.revision` receipt with its version. These
files do not restore Studio's undo stack. Older bundles cannot restore versions
that were never included in them.
Existing bundle files are never overwritten.

See the [library CLI reference](../cli.md#libraries) for command syntax.
