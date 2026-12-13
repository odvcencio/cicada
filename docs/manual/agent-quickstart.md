# Cicada quick start for agents

`--json` prints one JSON document; decide from it and exit status (0).

## The loop

1. Start: `cicada new demo`; run other commands inside `demo`.
2. Write your score into `main.cicada` (next section).
3. Check: `cicada check --json main.cicada`; go on when `valid` is true.
   `scores[0].revision`, `source_revision`, `generation`: three of the four
   write preconditions (the fourth: a fresh `request_id`).
4. Theory: `cicada theory main.cicada --json`. Fix each `warn` in `findings`, or say why it stays.
5. Prove: `cicada prove main.cicada --json`. Go on when `proved` is true.
   On failure read `witnesses`; effects `--unpitched`, unmeasurable tracks
   hold longer or `--unmeasured`.
6. Render: `cicada render main.cicada -o mix.wav --loudness -14 --json`; go
   on when `ok` and `loudness.target_met` are true.
7. Listen: `cicada audition main.cicada --json`.
8. Edit: intents in `edit.json`; preview with
   `cicada apply main.cicada edit.json --json`, then `--write`; go on when
   `outcome` is `committed`; repeat from step 3.

Style: `cicada styles --recall "<words>"`, then `cicada new demo
--template <style id>`.

<!-- agent-example: new demo -->

```text
demo/main.cicada
```

<!-- agent-example-folder: demo -->

## The score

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

- `cicada 2` first.
- `track <name> <voice> { settings }` (`drums`/`acid`/`piano`/`fm_bass`/
  `poly_keys`); values carry units.
- Pattern 1 to 64 steps, repeating; 16 steps fill one bar. `.` rest, `-`
  holds, `|` groups only.
- `1` to `7`: scale degrees (`'` up, `,` down), in track `octave`
  (default 2). `a1`/`c#3` absolute (C4 is MIDI 60); `[1 3 5]` chord
  (`acid`: three fast notes).
- Drums: equal rows per lane (`bd sd ch oh cp rs lt mt ht cb cy`): `x` hit,
  `X` accent, `.` silence.
- Scene = pattern/track (`stop` silences); `song` in order: `verse*4` =
  four bars of `verse`. Keep the master limiter (mistake 1).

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

- Quiet: `tracks[].masked`, or `level_vs_loudest_db` far below 0: here
  the bass is 26.8 dB under the drums. Bright/dull: `tracks[].centroid_hz`.
- Silent: `tracks[].silent`, or a `bars` entry with `match` `silent`.
- Key: `heard_key[0].key` vs `score.written_key`, or a `harmony_mismatches`
  bar with `match` `disagree`.
- Clipping: `target_met` needs peak <= `true_peak_max_dbtp`; without
  `--loudness`, `levels.clipped_count` = 0. `--from <bar> --bars <n>` limits.

## The envelope

Checked whole, written as one revision or not at all:

<!-- agent-example-file: edit.json -->

```json
{"version": 1, "request_id": "0123456789abcdef0123456789abcdef",
 "revision": "4e5faea7bebf088c54c07c5de37eab27616c365f133d57a7d81c848b0a8a14a0",
 "source_revision": "382b84fdaf35f07e3102412f113d156d10a94fab24ab9962ace40064e18ae90c",
 "generation": "0", "intents": [
  {"kind": "setparam", "entity": "param:bass.level", "value": "6dB"},
  {"kind": "setparam", "entity": "param:drums.level", "value": "-10dB"},
  {"kind": "replacedeclaration", "declaration": "pattern", "name": "line",
   "text": "pattern line { 1 . 1 . 5, . 1 . 1 . 3 . 5 . 1' . }"}
]}
```

<!-- agent-example: apply main.cicada edit.json --write --json -->

```json
{"schema": "cicada.apply.v1", "ok": true, "outcome": "committed",
 "written": true, "generation_after": "1"}
```

- Four write preconditions: `request_id` (32 lowercase hex, fresh per
  logical write), `revision` (entry SHA-256), `source_revision` (project),
  `generation` (decimal string, `"0"` if none). Missing: `usage`, naming
  it. Changed: `revision_mismatch`. Previews/dry runs take none.
- Give each write a fresh `request_id` and save the full request. On no reply, `publication_busy`,
  `recovered`, `read` or `write`, retry unchanged up to three times with backoff. Count `committed` even
  after Undo, fix `refused` with a new ID and stop on any unresolved outcome.
- No `--write`: returns `diff`, writes nothing. Undo/redo writes:
  `cicada apply main.cicada --undo --write --json --request-id <id>
  --revision <R> --source-revision <S> --generation <G>` (or `--redo`).
- `entity`: `param:<track>.<control>`, `pattern:<name>`,
  `step:<pattern>/<index>` (from 0), drums `step:<pattern>/<lane>/<index>`.
Every write reply carries `outcome`:

| outcome | codes | you |
| --- | --- | --- |
| `committed` | success/replay | done; refresh |
| `unchanged` | success, no change | done; no Undo step |
| `refused` | `usage`/`decode`/`intent_refused`/`invalid_result`/`nothing_to_undo`/`nothing_to_redo`/`revision_mismatch` | fix, new ID |
| `unknown` | no reply/`publication_busy`/`recovered`/`read`/`write` | retry, 3x |
| `conflict` | `request_id_conflict`/`recovery_conflict` | stop, read it |

Resend with a stored `request_id` replays its receipt (`replayed` true,
`written` false, `current_generation`, original `generation_after`), never
writing again; same ID,
different request: `request_id_conflict`.

- No fitting intent: `replacedeclaration` (its `declaration`: `pattern`/
  `track_decl`/`scene_decl`/`song_decl`), or `replacetext` (`source`).

## Reading a refusal

Refusals exit non-zero; `apply`/`render` give `error` (`code`, `message`).

- `check`: `scores[].diagnostics`: `code`, `message`, `start.line`,
  `start.column`, often `hint`, sometimes `fix` (`intents`, `fix.revision`).
- `apply`: `error.code` is <!-- apply-error-codes -->`intent_refused`,
  `invalid_result` (the result does not check), `revision_mismatch`,
  `nothing_to_undo`, `nothing_to_redo`, `decode`, `read`, `write`,
  `publication_busy`, `recovered`, `request_id_conflict`,
  `recovery_conflict`, `source_unavailable` or `usage`<!-- /apply-error-codes -->. `error.index`
  (from 0), `error.kind`/`error.field` name the intent, `error.reason` why.
  Branch on `outcome`, never score text/after-revisions.
- `render`: `error.code` names the cause; a missed target still writes its
  best try—aim at `loudness.integrated_lufs`/`true_peak_dbtp`, no `remedy`.

## Three mistakes

1. No master limiter: `cicada new`'s song fails -14 LUFS with
   `loudness_shortfall_at_true_peak_ceiling`. Apply `error.remedy.intents`
   (`remedy.revision`, fresh preconditions, `--write`), render again. For
   browser keep targets at/below `loudness.integrated_lufs` (then
   `check --profile browser` fails: no master insert).
2. Stale preconditions, fresh ID: `revision_mismatch`; same ID resent
   replays. Refresh all four via `check --json`.
3. Guessed name/control: `intent_refused`, e.g. `unknown pattern "lines"`
   (`field` `entity`) or `track keys does not expose sound parameter "cutoff"`.
   Names: `symbols --json`; controls: `cicada explain track:<track> <score> --json`.
   `level`/`pan` fit any track.

## Look things up

- `cicada intents --json --index` / `cicada intents --json <kind>`: kinds.
- `cicada symbols --json <score>`: defined names.
- `cicada explain <score> <track>.<control>`: a control's value.
- `cicada params --json --voice <voice>`: a voice's controls.
- `cicada diagnostics --json <code>`: meaning/fix.
- `cicada help --json <command>`: usage/flags.
