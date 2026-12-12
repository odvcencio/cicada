# Cicada quick start for agents

Cicada turns a text score into audio. `--json` prints one JSON document on
stdout, success or failure: decide from it and the exit status (0 success).

## The loop

1. Start: `cicada new demo` makes the project folder `demo` with a song in
   `main.cicada`. Run every other command inside `demo`.
2. Write: replace `main.cicada` with your score (next section).
3. Check: `cicada check --json main.cicada`. Go on when `valid` is true.
   `scores[0].revision` (and `source_revision`) is what your next edit must send.
4. Theory: `cicada theory main.cicada --json`. Fix each `warn` in `findings`, or say why it stays.
5. Prove: `cicada prove main.cicada --json`. Go on when `proved` is true. Read
   `witnesses` on failure. Effects go in `--unpitched`; unmeasurable tracks:
   hold a note longer or use `--unmeasured`.
6. Render: `cicada render main.cicada -o mix.wav --loudness -14 --json`. Go on
   when `ok` and `loudness.target_met` are true.
7. Listen: `cicada audition main.cicada --json`.
8. Edit: put intents in `edit.json`, preview with
   `cicada apply main.cicada edit.json --json`, then add `--write`. Go on when
   `ok` and `written` are true; repeat from step 3.

Named style: `cicada styles --recall "<words>"`, then
`cicada new demo --template <style id>`.

Step 1 prints:

<!-- agent-example: new demo -->

```text
demo/main.cicada
```

<!-- agent-example-folder: demo -->

## The score

Eight bars, three tracks:

<!-- agent-example-file: main.cicada -->

```cicada
cicada 2
tempo 120
key a minor

track drums drums {}
track bass acid { cutoff = 700Hz }
track keys piano { octave = 3 level = -8dB }

pattern beat drums {
  bd: X... .... X... ..x.
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.xx
}
pattern line { 1 . 1 . 5, . 1 . 1 . 1 . 3 . 5, - }
pattern chords { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }

scene verse { drums = beat bass = line keys = chords }
scene drop { drums = stop bass = line keys = chords }
song { verse*4 drop*2 verse*2 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
```

- Start with `cicada 2`; without it (outside a project) some edits are refused.
- `track <name> <voice> { settings }`. Voices include `drums`, `acid`, `piano`,
  `fm_bass` and `poly_keys`. Values carry units.
- A pattern is 1 to 64 steps and repeats; 16 steps fill one bar. `.` is a
  rest, `-` holds the note before it, `|` only groups steps.
- `1` to `7` are degrees of the key's scale; `'` raises one an octave and `,`
  lowers it; they sound in the track's `octave` (default 2). `a1` and `c#3`
  are absolute (C4 is MIDI 60). `[1 3 5]` is a chord (on `acid`, three fast
  notes).
- A drum pattern has a row per lane (`bd sd ch oh cp rs lt mt ht cb cy`), all
  the same length: `x` hit, `X` accent, `.` silence.
- A scene gives each track a pattern (`stop` silences it). `song` plays scenes
  in order: `verse*4` is four bars of `verse`.
- The last two lines are a master limiter. Keep them (mistake 1).

<!-- agent-example: check --json main.cicada -->

```json
{"schema": "cicada.check.v1", "valid": true, "scores": [
  {"file": "main.cicada", "valid": true,
   "revision": "4e5faea7bebf088c54c07c5de37eab27616c365f133d57a7d81c848b0a8a14a0"}]}
```

## Hearing the result

<!-- agent-example: render main.cicada -o mix.wav --loudness -14 --json -->

```json
{"schema": "cicada.render.v1", "ok": true,
 "loudness": {"target_lufs": -14, "target_met": true}}
```

<!-- agent-example: audition main.cicada --json -->

```json
{"schema": "cicada.audition.v1", "score": {"written_key": "A minor"},
 "heard_key": [{"key": "A minor"}], "harmony_mismatches": 0, "tracks": [
  {"id": "drums", "masked": false},
  {"id": "bass", "masked": true, "level_vs_loudest_db": -26.8}]}
```

- Too quiet: `tracks[].masked` (buried), or `level_vs_loudest_db`
  far below 0: here the bass is 26.8 dB under the drums.
- Too bright or dull: `tracks[].centroid_hz`; higher is brighter.
- Silent: `tracks[].silent`, or a bar in `bars` whose `match` is `silent`.
- Out of key: `heard_key[0].key` differs from `score.written_key`, or
  `harmony_mismatches` has a bar whose `match` is `disagree`.
- Clipping: `target_met` includes a true peak at or below
  `true_peak_max_dbtp`. Without `--loudness`, `levels.clipped_count` must be 0.
- `--from <bar> --bars <n>` limits `render` and `audition` to some bars.

## The envelope

A batch is checked whole and written as one revision, or not at all:

<!-- agent-example-file: edit.json -->

```json
{"version": 1, "revision": "4e5faea7bebf088c54c07c5de37eab27616c365f133d57a7d81c848b0a8a14a0", "intents": [
  {"kind": "setparam", "entity": "param:bass.level", "value": "6dB"},
  {"kind": "setparam", "entity": "param:drums.level", "value": "-10dB"},
  {"kind": "replacedeclaration", "declaration": "pattern", "name": "line",
   "text": "pattern line { 1 . 1 . 5, . 1 . 1 . 3 . 5 . 1' . }"}
]}
```

<!-- agent-example: apply main.cicada edit.json --write --json -->

```json
{"schema": "cicada.apply.v1", "ok": true, "written": true,
 "revision_after": "157ddfb89b2ad22a8ce78f68ca2e0a8d65881efeb189390352474943261b9c2c"}
```

- `revision` is the entry file's SHA-256 in hex. Send it with
  `source_revision`, which covers every project file: apply refuses
  (`revision_mismatch`) if either changed.
- Without `--write`, apply writes nothing and returns the `diff`.
- `entity` names what an intent changes: `param:<track>.<control>`,
  `pattern:<name>`, `step:<pattern>/<index>` (from 0), or on drums
  `step:<pattern>/<lane>/<index>`.
- When no intent fits, `replacedeclaration` replaces one declaration
  (`declaration` is `pattern`, `track_decl`, `scene_decl` or `song_decl`) and
  `replacetext` the whole score (`source`).

## Reading a refusal

A refusal exits non-zero; `apply` and `render` give `error` with a stable
`code` (branch on it) and a `message`.

- `check`: `scores[].diagnostics` each have `code`, `message`,
  `start.line`, `start.column`, often a `hint`, and sometimes a `fix` whose
  `intents` you apply with `fix.revision`.
- `apply`: `error.code` is <!-- apply-error-codes -->`intent_refused`,
  `invalid_result` (the result does not check), `revision_mismatch`,
  `nothing_to_undo`, `nothing_to_redo`, `decode`, `read`, `write`,
  `publication_busy` (nothing changed; retry), `recovered` (recovered; below) or `usage`<!-- /apply-error-codes -->. `error.index` (from
  0), `error.kind` and, when known, `error.field` name the intent at fault, and
  `error.reason` a stable code for why. Resend a write that did not return ok unchanged, with the same revision. Never put a new revision on a resend. On revision_mismatch, read the revision: if it equals the revision_after your preview reported, your edit is in; otherwise the score changed under you: read it again and decide. (Undo/redo: `--revision`/`--source-revision`.)
- `render`: `error.code` names the cause. A missed target still writes its best
  try; `loudness.integrated_lufs`/`true_peak_dbtp` say what it reached: with
  no `remedy`, aim there or lower.

## Three mistakes

1. A loudness target with no master limiter: the song `cicada new` writes
   fails at -14 LUFS with `loudness_shortfall_at_true_peak_ceiling`. Apply
   `error.remedy.intents` with `remedy.revision` and `--write`, then render again. The project then fails
   `check --profile browser` (images cannot carry a master insert); for
   the browser, keep targets at/below `loudness.integrated_lufs`.
2. Reusing a revision: `revision_mismatch`. Send `revision_after`, or run
   `check --json`.
3. Guessing a name or a control: `apply` exits 1 with `intent_refused` and a
   message such as `unknown pattern "lines"` (`field` is `entity`) or
   `track keys does not expose sound parameter "cutoff"`. Way out: names from
   `symbols --json`; controls (range, unit, value, brightness) from
   `cicada explain track:<track> <score> --json`. `level`/`pan` fit any track.

## Look things up

- `cicada intents --json --index`: every kind and its meaning.
- `cicada intents --json <kind>`: a kind's fields and examples.
- `cicada symbols --json <score>`: the names a score defines.
- `cicada explain <score> <track>.<control>`: a control's value.
- `cicada params --json --voice <voice>`: a voice's controls.
- `cicada diagnostics --json <code>`: a code's meaning and fix.
- `cicada help --json <command>`: a command's usage and flags.
