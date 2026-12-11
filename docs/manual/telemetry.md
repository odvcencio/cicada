# The run log

Every `cicada` command appends one line to a log on your machine when it
ends. The log answers four questions: what ran, what failed, what an agent
did in one session, and whether a new binary got slower or failed more often.
`cicada log` reads it.

Nothing leaves the machine. Cicada opens no network connection for the log,
and no line holds score text, edit intents, environment variables, a host name
or a user name. Before a command is recorded, a path under your home folder is
written `~/...`, and some arguments are replaced with `<text>`; the table row
for `command`, `args` says which. File names, folder names outside your home
folder and the name given to `cicada new` are kept as typed.

## What a line holds

One line is one JSON object, schema `cicada.run.v1`. It holds:

| Field | Meaning |
| --- | --- |
| `id`, `at`, `session`, `actor`, `via` | a random id, the start time (UTC, milliseconds), the session and actor (see below), and `cli` or `mcp` |
| `binary` | `version`, the first 12 characters of the source `revision`, `modified`, and the `sound_revision` |
| `command`, `args` | the command (`render`, `asset add`) and its arguments, each cut to 256 bytes and 2 KiB in all. A first word that is not a command of Cicada is recorded as the command `unknown`, with no arguments; so is a command of `asset`, `clip`, `gen`, `lib` or `plugin` whose action word is not one of its own (`asset adx`). A path under your home folder is `~/...`. These are replaced with `<text>`: the value of a flag that takes free text (`styles --recall`, `render --meta` and `stems --meta`, `apply --author` and `--session`, `--name` of `asset add`, `fit-model`, `record-kit` and `record-pack`); any other argument that has white space, `://` or `@`, starts with `{` or `[`, or is longer than 128 bytes (written `<text N bytes>`). Everything else is kept as typed: file names, folder names outside your home folder, track and macro names, and the name given to `cicada new` |
| `score` | the score `path` as the command was given it, its `revision` (the SHA-256 that `cicada apply` checks), and for a written `apply` the `revision_after` |
| `exit`, `error_code` | the exit status, and the `error.code` of the document, or `internal_error` for a panic |
| `wall_ms`, `host` | wall time in milliseconds, and `os`, `arch` and `cpus` |
| `stages`, `lanes`, `lane_use` | stage spans (at most 48; `stages_dropped` counts the rest) and, for a render with 2 lanes or more, the time of the 8 slowest tracks; `lane_use` (`jobs`, `lanes`, `serial_reason`) for every render: see "Where the time went" |
| `result` | what the command found: a `gate` (the check the quick start names) and whether it held (`passed`), with the numbers below |
| `panic` | for a crash: the `value`, up to 8 function names, and the crash file |

The `result` of each command:

| Command | `gate` | Holds when | Other keys |
| --- | --- | --- | --- |
| `check` | `check` | the score is valid | `valid`, `errors`, `warnings` |
| `theory` | `theory` | no finding is a warning | `warn`, `info`, `codes` (the first 5) |
| `render`, `stems` | `render`, `stems` | the command succeeded and, when a target is set, the target was met | `outputs`, `frames`, `audio_seconds`, `passes`, `target_lufs`, `integrated_lufs`, `target_met`, `warnings` |
| `apply` | `apply` | the edit was accepted | `written`, `changed`, `intents`, `refused` (`index` and `kind`) |
| `audition` | none | | `key_agrees`, `masked_tracks`, `advice_warn` |

Each `result` that a command records from its document also has a `summary`, one line of at most 256 bytes that the
views of `cicada log` print in place of the other keys: `valid` or `3 errors,
1 warning` for `check`; `0 warn, 1 info` or `2 warn: bass_off_chord,
note_outside_key` for `theory`; `-14.0 LUFS, target met, 2 passes`, `-15.2
LUFS, target -14 missed` or `1 output, 96.0 s` for `render` and `stems`; `key
agrees, 0 masked tracks` for `audition`; `-> 7be210d4, 2 intents written`,
`previewed 2 intents` or `refused intents[0] (setparam): intent_refused` for
`apply`.

Other commands record no `result`. Without `--json`, `render` and `stems`
record only the `gate` and `passed`, and no `summary`, because no document is
built.

A span's `ms` can be null when the measured value was not a finite number.
Cicada writes null then, and a reader should accept it.

`cicada log` itself, `cicada lsp`, and the long-running `mcp`, `studio` and
`play` processes write no run line of their own; the section "Playback health" below describes the
playback lines of `studio` and `play`. `cicada mcp` writes one line per
tool call, with `via` set to `mcp`, the tool's name as the `command`, and no
arguments.

## Where it is stored

| Where the command runs | Store |
| --- | --- |
| In a project (a `cicada.mod` at or above the score's folder, or the working folder when no score is named) | `<project>/.cicada/telemetry/` |
| Anywhere else: `cicada agents`, `cicada new demo`, a loose score | the `telemetry` folder of the user state folder (`~/.config/Cicada Studio` on Linux; `CICADA_STATE_DIR` moves it) |

The store chooses itself when the command ends, so a loose score gets no new
folder beside it. The store writes its own `.gitignore` that holds `*`, and
`cicada new` ignores `.cicada/` too. In the user store, a path under your home
folder is written as `~/...`.

Files: `runs.jsonl` holds the run lines. When it passes 4 MiB it is renamed
to `runs.1.jsonl`, and the older copy is dropped, so a store keeps
roughly 6,000 to 25,000 runs. A crash writes `crashes/<run id>.txt` (at most 64 KiB; the
newest 20 are kept). Writing never fails a command: a full disk, a read-only
folder or a missing home folder is ignored, and a command waits at most 50 ms
for its line.

## Turn it off

- `CICADA_TELEMETRY=off` (or `0` or `false`) stops all writing for that
  command. Cicada reads it when the command starts and again when it ends.
- `cicada log off` writes an `off` marker in the project store. Outside a
  project it refuses with a usage error that names `--user`; with `--user` it
  writes the marker in the user store, which turns every store off.
  `cicada log on` removes the marker, and follows the same rule: outside a
  project it needs `--user`.
- `CICADA_TELEMETRY=debug` prints to standard error the reason a line could
  not be written.

Reading the log with `cicada log` works when writing is off.

## Sessions and actors

Set `CICADA_SESSION` to a name for the work in hand, and `CICADA_ACTOR` to who
is working. Every line then carries them. `cicada apply` (a written edit,
`--undo` and `--redo`), `cicada asset add` and `cicada clip normalize` use them
for the edit log too when `--session`, `--author` and the envelope leave them
empty (the author is the flag, then the envelope, then `CICADA_ACTOR`, then
`cli`), so
the edit log and the run log share the session. A written edit also joins by
revision: the run line's `score.revision` and `score.revision_after` equal the
edit log record's `parent` and `revision`.

Lines without a session are grouped by gaps of 30 minutes, and `cicada log
session` marks such a group `inferred`.

## Reading the log

The examples below read this fixture store. They add `--utc` so that the times
do not depend on your time zone. The store is in a project folder:

<!-- agent-example-file: cicada.mod -->

```text
project demo
cicada 2
```

<!-- agent-example-file: .cicada/telemetry/runs.jsonl -->

```jsonl
{"schema":"cicada.run.v1","id":"5f0c9a1e7b2d4c01","at":"2026-12-07T09:30:12.100Z","session":"","actor":"cli","via":"cli","binary":{"version":"dev","revision":"3a4cfa79b210","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"render","args":["main.cicada","-o","mix.wav","--loudness","-14","--json"],"cwd":".","score":{"path":"main.cicada","revision":"a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2"},"exit":1,"error_code":"loudness_target_missed","wall_ms":2480.5,"stages":[{"name":"inspect","start_ms":0.4,"ms":1984.4}],"result":{"gate":"render","passed":false,"outputs":1,"frames":4608000,"audio_seconds":96,"passes":3,"target_lufs":-14,"integrated_lufs":-15.2,"target_met":false,"warnings":[],"summary":"-15.2 LUFS, target -14 missed"}}
{"schema":"cicada.run.v1","id":"1a2b3c4d5e6f7081","at":"2026-12-08T14:02:40.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"check","args":["main.cicada","--json"],"cwd":".","score":{"path":"main.cicada","revision":"a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2"},"exit":0,"error_code":"","wall_ms":58.2,"stages":[{"name":"inspect","start_ms":0.4,"ms":46.56}],"result":{"gate":"check","passed":true,"valid":true,"errors":0,"warnings":0,"summary":"valid"}}
{"schema":"cicada.run.v1","id":"2b3c4d5e6f708192","at":"2026-12-08T14:02:44.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"theory","args":["main.cicada","--json"],"cwd":".","score":{"path":"main.cicada","revision":"a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2"},"exit":0,"error_code":"","wall_ms":71.4,"stages":[{"name":"inspect","start_ms":0.4,"ms":57.12}],"result":{"gate":"theory","passed":false,"warn":2,"info":0,"codes":["bass_off_chord","note_outside_key"],"summary":"2 warn: bass_off_chord, note_outside_key"}}
{"schema":"cicada.run.v1","id":"3c4d5e6f708192a3","at":"2026-12-08T14:03:30.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"apply","args":["main.cicada","edit.json","--write","--json"],"cwd":".","score":{"path":"main.cicada","revision":"a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2a41f09c2","revision_after":"7be210d47be210d47be210d47be210d47be210d47be210d47be210d47be210d4"},"exit":0,"error_code":"","wall_ms":49.1,"stages":[{"name":"inspect","start_ms":0.4,"ms":39.28}],"result":{"gate":"apply","passed":true,"written":true,"changed":true,"intents":2,"refused":[],"summary":"-> 7be210d4, 2 intents written"}}
{"schema":"cicada.run.v1","id":"4d5e6f708192a3b4","at":"2026-12-08T14:03:33.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"check","args":["main.cicada","--json"],"cwd":".","score":{"path":"main.cicada","revision":"7be210d47be210d47be210d47be210d47be210d47be210d47be210d47be210d4"},"exit":0,"error_code":"","wall_ms":55.0,"stages":[{"name":"inspect","start_ms":0.4,"ms":44.0}],"result":{"gate":"check","passed":true,"valid":true,"errors":0,"warnings":0,"summary":"valid"}}
{"schema":"cicada.run.v1","id":"5e6f708192a3b4c5","at":"2026-12-08T14:05:12.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"apply","args":["main.cicada","edit.json","--json"],"cwd":".","score":{"path":"main.cicada","revision":"7be210d47be210d47be210d47be210d47be210d47be210d47be210d47be210d4"},"exit":1,"error_code":"intent_refused","wall_ms":31.0,"stages":[{"name":"inspect","start_ms":0.4,"ms":24.8}],"result":{"gate":"apply","passed":false,"written":false,"changed":false,"intents":1,"refused":[{"index":0,"kind":"setparam"}],"summary":"refused intents[0] (setparam): intent_refused"}}
{"schema":"cicada.run.v1","id":"6f708192a3b4c5d6","at":"2026-12-08T14:05:50.000Z","session":"song-42","actor":"claude","via":"cli","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"host":{"os":"linux","arch":"amd64","cpus":8},"command":"render","args":["main.cicada","-o","mix.wav","--loudness","-14","--json"],"cwd":".","score":{"path":"main.cicada","revision":"7be210d47be210d47be210d47be210d47be210d47be210d47be210d47be210d4"},"exit":0,"error_code":"","wall_ms":1853.2,"stages":[{"name":"inspect","start_ms":0.4,"ms":61.2},{"name":"inspect.parse","start_ms":3.6,"ms":21.5},{"name":"render.pass.1.synthesize","start_ms":62,"ms":1388.5},{"name":"render.pass.1.measure","start_ms":1450.8,"ms":142.9},{"name":"render.pass.2.replay","start_ms":1603.5,"ms":88.3},{"name":"render.pass.2.measure","start_ms":1692,"ms":139.8},{"name":"describe","start_ms":1841.4,"ms":4.1}],"lanes":{"jobs":4,"lanes":4,"lanes_peak":4,"segment_ms":1301.2,"wait_ms":41,"critical_ms":1301,"work_ms":3124,"mix_ms":52,"tracks":[{"track":"pad","ms":1190},{"track":"drums","ms":801},{"track":"bass","ms":540},{"track":"lead","ms":413},{"track":"keys","ms":180}]},"result":{"gate":"render","passed":true,"outputs":1,"frames":4608000,"audio_seconds":96,"passes":2,"target_lufs":-14,"integrated_lufs":-14,"target_met":true,"warnings":[],"summary":"-14.0 LUFS, target met, 2 passes"}}
```

Every `--json` document of `cicada log` has `schema`, `ok` and `skipped` (how
many lines of the store could not be read). These documents carry `at` times.
That is an exception to the rule that no document carries a timestamp: they
report recorded events, and a view is a pure function of the store's files.

### What ran

`cicada log` lists runs, oldest first. `--command <name>`, `--failed` (a
non-zero exit), `--last <n>` and `--since <age>` (`36h`, `90m`, `7d` or `2w`)
narrow the list.

<!-- agent-example: log --utc -->

```text
runs: 7 shown of 7

  time                 id        command  score        rev       exit  result                                                     ms
  2026-12-07 09:30:12  5f0c9a1e  render   main.cicada  a41f09c2  1     FAIL -15.2 LUFS, target -14 missed loudness_target_missed  2480
  2026-12-08 14:02:40  1a2b3c4d  check    main.cicada  a41f09c2  0     PASS valid                                                 58
  2026-12-08 14:02:44  2b3c4d5e  theory   main.cicada  a41f09c2  0     FAIL 2 warn: bass_off_chord, note_outside_key              71
  2026-12-08 14:03:30  3c4d5e6f  apply    main.cicada  a41f09c2  0     PASS -> 7be210d4, 2 intents written                        49
  2026-12-08 14:03:33  4d5e6f70  check    main.cicada  7be210d4  0     PASS valid                                                 55
  2026-12-08 14:05:12  5e6f7081  apply    main.cicada  7be210d4  1     FAIL refused intents[0] (setparam): intent_refused         31
  2026-12-08 14:05:50  6f708192  render   main.cicada  7be210d4  0     PASS -14.0 LUFS, target met, 2 passes                      1853
```

<!-- agent-example: log --failed --utc -->

```text
runs: 2 shown of 2

  time                 id        command  score        rev       exit  result                                                     ms
  2026-12-07 09:30:12  5f0c9a1e  render   main.cicada  a41f09c2  1     FAIL -15.2 LUFS, target -14 missed loudness_target_missed  2480
  2026-12-08 14:05:12  5e6f7081  apply    main.cicada  7be210d4  1     FAIL refused intents[0] (setparam): intent_refused         31
```

<!-- agent-example: log --last 2 --json --utc -->

```json
{
  "schema": "cicada.log.runs.v1",
  "ok": true,
  "skipped": 0,
  "total": 7,
  "runs": [
    {
      "id": "5e6f708192a3b4c5",
      "at": "2026-12-08T14:05:12.000Z",
      "session": "song-42",
      "actor": "claude",
      "command": "apply",
      "score": "main.cicada",
      "exit": 1,
      "error_code": "intent_refused",
      "gate": "apply",
      "passed": false,
      "binary": "58f19b05a1c2",
      "summary": "refused intents[0] (setparam): intent_refused"
    },
    {
      "id": "6f708192a3b4c5d6",
      "at": "2026-12-08T14:05:50.000Z",
      "command": "render",
      "exit": 0,
      "error_code": "",
      "wall_ms": 1853.2,
      "gate": "render",
      "passed": true,
      "summary": "-14.0 LUFS, target met, 2 passes"
    }
  ]
}
```

`cicada log show <run id|last>` prints one run: a summary, its spans, and the
stored line. An unambiguous prefix of the id is enough. With `--json` it
wraps the stored line in `cicada.log.show.v1`:

<!-- agent-example: log show 6f70 --json -->

```json
{
  "schema": "cicada.log.show.v1",
  "ok": true,
  "skipped": 0,
  "run": {
    "schema": "cicada.run.v1",
    "id": "6f708192a3b4c5d6",
    "command": "render",
    "exit": 0,
    "score": {
      "path": "main.cicada"
    },
    "result": {
      "gate": "render",
      "passed": true,
      "outputs": 1,
      "audio_seconds": 96,
      "passes": 2,
      "target_lufs": -14,
      "integrated_lufs": -14,
      "target_met": true,
      "warnings": [],
      "summary": "-14.0 LUFS, target met, 2 passes"
    }
  }
}
```

### What an agent did

`cicada log session [<id>]` lists the runs of one session in order, with the
edits of the edit log that no run explains (for example edits made in Studio),
and counts how often each gate held. Without an id it shows the session with
the newest run. It reads the project store and the user store together, so a
session that began with `cicada new` is whole.

<!-- agent-example: log session --utc -->

```text
session song-42  actor claude  2026-12-08 14:02:40 to 14:05:50  6 runs, 1 edit written, 1 edit refused
binary 58f19b05a1c2, sound revision 2

  time      command  score rev  result                                              ms
  14:02:40  check    a41f09c2   PASS valid                                          58
  14:02:44  theory   a41f09c2   FAIL 2 warn: bass_off_chord, note_outside_key       71
  14:03:30  apply    a41f09c2   PASS -> 7be210d4, 2 intents written                 49
  14:03:33  check    7be210d4   PASS valid                                          55
  14:05:12  apply    7be210d4   FAIL refused intents[0] (setparam): intent_refused  31
  14:05:50  render   7be210d4   PASS -14.0 LUFS, target met, 2 passes               1853

gates: check 2 of 2, theory 0 of 1, apply 1 of 2, render 1 of 1
```

<!-- agent-example: log session song-42 --json --utc -->

```json
{
  "schema": "cicada.log.session.v1",
  "ok": true,
  "skipped": 0,
  "session": {
    "id": "song-42",
    "inferred": false,
    "actors": [
      "claude"
    ],
    "runs": 6,
    "edits_written": 1,
    "edits_refused": 1
  },
  "timeline": [
    {
      "kind": "run",
      "command": "check",
      "exit": 0,
      "gate": "check",
      "passed": true,
      "summary": "valid"
    },
    {
      "kind": "run",
      "command": "theory",
      "gate": "theory",
      "passed": false,
      "summary": "2 warn: bass_off_chord, note_outside_key"
    }
  ],
  "gates": [
    {
      "gate": "check",
      "passed": 2,
      "runs": 2
    },
    {
      "gate": "theory",
      "passed": 0,
      "runs": 1
    }
  ]
}
```

### Where the time went

Seven commands record stage spans: `check`, `theory`, `prove`, `audition`, `render`, `stems` and `apply`. A span has a `name`, `start_ms` (from the start of the run) and `ms`; `N` in a name is a pass number. A dotted name does not always mean a parent: only `inspect.*` are inside `inspect`. A reader tells parent from child by time: a span whose interval lies inside another span's is part of it, and `cicada log slow` shows its share in parentheses.

| Stages | Time |
| --- | --- |
| `inspect`, `inspect.read`, `inspect.parse`, `inspect.semantic`, `inspect.compile` | reading, parsing, converting and compiling the score |
| `theory.read` | reading the theory (`theory`, `prove`) |
| `analyze.compile`, `analyze.stems`, `analyze.measure`, `analyze.pitch` | the analysis of `prove` and `audition` |
| `prove.judge`, `audition.pictures` | judging the guarantees; drawing the pictures |
| `render.synthesize`, `render.measure` | a plain render; measuring its file |
| `render.normalize.preview`, `render.normalize.final` | the two renders of `--normalize` |
| `render.pass.N.synthesize`, `render.pass.N.replay`, `render.pass.N.measure`, `render.copy_best` | pass N of a loudness or true-peak search: synthesized, or replayed from pass 1; measured; the best file kept |
| `render.stems`, `describe`, `deliver` | writing stems; reading back a WAV; FLAC or metadata |
| `apply.plan`, `apply.write`, `apply.render_check`, `apply.log` | computing the edit; writing it; checking the render; the edit log |

`--timing` on `check`, `theory`, `prove`, `audition`, `render`, `stems` or `apply` adds a last key `timing` to the `--json` document: `run_id` (empty when telemetry is off), `wall_ms`, `peak_rss_bytes` and `stages`. Nothing else in the document changes. Without `--json` it prints a stage table on standard error. `--timing=true` is the bare flag and `--timing=false` is no flag; any other value (`yes`, `1`) is refused by the command like an unknown flag, with its usual `usage` error. `render --help --timing` prints the help and nothing else. If more spans were made than a run line holds (48), `timing` has `stages_dropped`. MCP tools take no `--timing`.

`cicada log slow [--command <name>] [<run id|last>]` lists the stages of one run, slowest first, with their share of the wall time. A share in parentheses is part of a larger stage. A render with 2 lanes or more also gets the time of its 8 slowest tracks. A render that ran on one lane (no `--jobs`, `--jobs 1`, or a one-track score) has no per-track times and the view says "this render ran on one lane", with the reason when the render knew it; a run that is not a render or stems run gets no word about lanes. `--json` is `cicada.log.slow.v1`; its `lanes_note` says why `lanes` is null for a render, and is empty for any other run.

<!-- agent-example: log slow --command render --utc -->

```text
run 6f708192  render main.cicada  2026-12-08 14:05:50  exit 0
1.85 s wall (no CPU or memory figures); 96.0 s of audio, 52 times faster than real time

  stage                         ms  share
  render.pass.1.synthesize  1388.5    75%
  render.pass.1.measure      142.9     8%
  render.pass.2.measure      139.8     8%
  render.pass.2.replay        88.3     5%
  inspect                     61.2     3%
  inspect.parse               21.5   (1%)
  describe                     4.1     0%
  (outside a stage)           28.4     2%

lanes: 4 of 4 jobs (peak 4); critical path 1301 ms, work 3124 ms, wait 41 ms
slowest tracks (ms): pad 1190, drums 801, bass 540, lead 413, keys 180

note: track pad takes 1190 ms of the 1301 ms critical path; more lanes will not make this render faster
```

### Failure rate and duration by binary

`cicada log trend` groups runs by binary revision in order of first use, or
by day with `--by day`. A row is marked when its failure share rises by 10
points or its median wall time by 20% over the row before it, with at least 20
runs in each. `--command <name>` narrows it to one command.

<!-- agent-example: log trend --command render --utc -->

```text
render: 2 runs, 2026-12-07 to 2026-12-08, by binary revision in order of first use

  key           sound  runs  failed    most common error       median ms  p90 ms  ms per audio s
  3a4cfa79b210  2      1     1 (100%)  loudness_target_missed  2480       2480    25.8
  58f19b05a1c2  2      1     0 (0%)    -                       1853       1853    19.3
```

<!-- agent-example: log trend --command render --json --utc -->

```json
{
  "schema": "cicada.log.trend.v1",
  "ok": true,
  "skipped": 0,
  "command": "render",
  "by": "binary",
  "runs": 2,
  "rows": [
    {
      "key": "3a4cfa79b210",
      "runs": 1,
      "failed": 1,
      "top_error": "loudness_target_missed"
    },
    {
      "key": "58f19b05a1c2",
      "runs": 1,
      "failed": 0,
      "top_error": ""
    }
  ]
}
```

### The store

`cicada log path` prints where the store is, whether it is writable and on, and
its files. `cicada log prune [--keep-days <n>]` rewrites the files without lines
older than `n` days (30 by default; at most 106751, the longest span the
clock can count, and a longer one is refused before any file changes). A line that is appended while `prune`
rewrites a file can be lost. `prune` takes the store's rotation lock and
refuses when another process holds it. `cicada log off` and `cicada log on`
are described above. All four accept `--user`.

<!-- agent-example: log path --json -->

```json
{
  "schema": "cicada.log.store.v1",
  "ok": true,
  "scope": "project",
  "writable": true,
  "files": [
    {
      "name": "runs.jsonl",
      "bytes": 5654,
      "lines": 7
    }
  ]
}
```

### Refusals

A refusal exits with a status and, with `--json`, prints one document with
`error.code`:

| `error.code` | Exit | Meaning |
| --- | --- | --- |
| `usage` | 2 | a flag or an operand is wrong, or a flag does not apply to the view (`--keep-days` with `trend`) |
| `store_unreadable` | 1 | a store file cannot be read, or a folder of the store is a symbolic link |
| `unknown_run` | 1 | no run, or more than one, has that id |
| `unknown_session` | 1 | no session has that id |

<!-- agent-example: log show nope --json exit=1 -->

```json
{
  "schema": "cicada.log.show.v1",
  "ok": false,
  "error": {
    "code": "unknown_run"
  }
}
```

<!-- agent-example: log session nope --json exit=1 -->

```json
{
  "schema": "cicada.log.session.v1",
  "ok": false,
  "error": {
    "code": "unknown_session"
  }
}
```

<!-- agent-example: log --last=-1 --json exit=2 -->

```json
{
  "schema": "cicada.log.runs.v1",
  "ok": false,
  "error": {
    "code": "usage",
    "message": "--last must not be negative"
  }
}
```

## Playback health

When Studio or `cicada play` plays a score, it keeps a second record in the same
store, in `live.jsonl` (4 MiB a segment, two segments, like `runs.jsonl`). It
holds:

- Two session lines, `cicada.session.v1`: `start` and `end`. `kind` is `studio`
  or `play`. Studio's `session` is its own session id, the one it writes to the
  edit log. The `end` line holds the play time, the total of every counter, the
  number of glitches, the load, the edits written, and the HTTP requests of
  Studio (how many, how many failed, and the 3 slowest routes by name, never by
  path or query).
- One health line, `cicada.health.v1`, for every 10 s of playback, and a
  shorter one when playback stops. It holds the load of the engine (`mean`,
  `p99`, `max`, as a fraction of the time a block plays: 1.0 is the whole
  budget), the blocks rendered, the blocks that overran, late commands, device
  callbacks, dropouts and late callbacks, and the garbage collector's cycles and
  longest pause.
- One glitch line, `cicada.glitch.v1`, for each glitch.

The device is described by the audio library and the audio API (for example
`tymbal` on `alsa`), the sample rate, the period and the latency. No device
name, host name or user name is stored.

`cicada play` that you stop with Ctrl-C or SIGTERM writes its `end` line with
`exit` `signal`. Ctrl-C then exits with status 0, and SIGTERM with status 143, as
a process stopped by it reports. `play` exits with status 143 after SIGTERM once
it has written its end line; a second signal while it does so ends it at once.

A glitch has one of these sources:

| Source | It means |
| --- | --- |
| `engine_overload` | the engine took longer to render a block than the block plays |
| `late_command` | a command reached the engine after its tick; the line names the track, the command and the ticks late |
| `device_dropout` | the audio device reported a dropout |
| `device_late` | the audio device reported a late callback |
| `stream_missing` | the sample stream could not supply frames in time |

A tick of 500 ms is the unit: `n` counts the glitches of one source since the last
line, and at most one line of a source is written each second, so a burst is one
line with a count. A line also holds the score that was playing (an edit that
landed changes it), the position (`bar`, `beat`, `tick`, `sample_frame`), the
tempo, the device, the load of the 10 half-seconds before (`load_before`, the
mean of each) and of the half-second that saw it (`load_at`, its largest block),
up to 3 transport events of the last 2 s (an edit that landed is an
`engine_swap`), and the garbage collector's pause in that half-second. A glitch
names no track for an overload: the engine does not time its tracks on the live
path.

The position is read at the 500 ms tick that saw the glitch, so it can be up to
500 ms after the glitch, and it is ahead of what you hear by the output latency.
`tick` is the tick within the beat, not within the bar. In Studio the start line
has no device, because the audio device opens when you press play; the lines
after it carry the device. The score revision is the revision of the
entry file: an edit to a secondary file changes the music without changing it.

`underruns` and `dropped_notifications` are 0 in a health line because they are
not measured yet, not because none happened.

`p99` comes from a histogram of 16 buckets, so it is the top edge of a bucket. A
window's `max` is exact when it is a new largest load, and otherwise the top
edge of the highest bucket the window reached, never above the largest load seen.

### Reading the glitches

`cicada log glitches` prints the newest live session, or the one named by
`--session` (a session id or a live id). It reads the project store and the user
store. A session that has no `end` line, because the process was killed, is shown
as rebuilt from its health lines. This fixture is read below.

<!-- agent-example-file: .cicada/telemetry/live.jsonl -->

```jsonl
{"schema":"cicada.session.v1","id":"a1d4c7e92b3f6058","at":"2026-12-08T20:14:03.000Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","actor":"studio","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"phase":"start","kind":"studio","score":{"path":"main.cicada","revision":"c09d5e1100000000000000000000000000000000000000000000000000000000"},"device":{"backend":"","host":"","sample_rate":0,"period_frames":0,"requested_period_frames":0,"output_latency_ms":0,"audio_priority":""}}
{"schema":"cicada.health.v1","at":"2026-12-08T20:31:08.000Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","window_s":10,"position":{"bar":33,"beat":1,"tempo_milli":174000},"load":{"mean":0.33,"p99":0.4,"max":1.42},"blocks":1875,"overloads":2,"late_commands":0,"callbacks":1875,"dropouts":1,"device_late":0,"underruns":0,"stream_missing_frames":0,"dropped_notifications":0,"callback_max_us":2100,"gc":{"cycles":3,"pause_max_ms":0.4}}
{"schema":"cicada.health.v1","at":"2026-12-08T20:48:47.000Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","window_s":10,"position":{"bar":97,"beat":3,"tempo_milli":174000},"load":{"mean":0.3,"p99":0.4,"max":0.5},"blocks":1875,"overloads":0,"late_commands":1,"callbacks":1875,"dropouts":0,"device_late":0,"underruns":0,"stream_missing_frames":0,"dropped_notifications":0,"callback_max_us":2100,"gc":{"cycles":2,"pause_max_ms":3.1}}
{"schema":"cicada.glitch.v1","id":"7c2e91ab0d45f3e6","at":"2026-12-08T20:31:17.500Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","source":"engine_overload","count":2,"score":{"path":"main.cicada","revision":"c09d5e1100000000000000000000000000000000000000000000000000000000"},"position":{"bar":33,"beat":1,"tick":0,"sample_frame":0},"tempo_milli":174000,"device":{"backend":"tymbal","host":"alsa","sample_rate":48000,"period_frames":256,"requested_period_frames":256,"output_latency_ms":10.7,"audio_priority":"realtime"},"tracks":5,"load_before":[0.34,0.35,0.33,0.34,0.36,0.35,0.34,0.33,0.34,0.35],"load_at":1.42,"recent":[{"ago_ms":4,"kind":"engine_swap","detail":"Edit landed at bar 33"}],"gc":{"cycles":0,"pause_max_ms":0}}
{"schema":"cicada.glitch.v1","id":"0f3a6d19c8b2e754","at":"2026-12-08T20:31:17.500Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","source":"device_dropout","count":1,"score":{"path":"main.cicada","revision":"c09d5e1100000000000000000000000000000000000000000000000000000000"},"position":{"bar":33,"beat":1,"tick":0,"sample_frame":0},"tempo_milli":174000,"device":{"backend":"tymbal","host":"alsa","sample_rate":48000,"period_frames":256,"requested_period_frames":256,"output_latency_ms":10.7,"audio_priority":"realtime"},"tracks":5,"load_before":[0.34,0.35,0.33,0.34,0.36,0.35,0.34,0.33,0.34,0.35],"load_at":1.42,"recent":[{"ago_ms":4,"kind":"engine_swap","detail":"Edit landed at bar 33"}],"gc":{"cycles":0,"pause_max_ms":0}}
{"schema":"cicada.glitch.v1","id":"5d8b1e47a3c9f620","at":"2026-12-08T20:48:52.000Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","source":"late_command","count":1,"score":{"path":"main.cicada","revision":"e17b40aa00000000000000000000000000000000000000000000000000000000"},"position":{"bar":97,"beat":3,"tick":0,"sample_frame":0},"tempo_milli":174000,"device":{"backend":"tymbal","host":"alsa","sample_rate":48000,"period_frames":256,"requested_period_frames":256,"output_latency_ms":10.7,"audio_priority":"realtime"},"tracks":5,"load_before":[0.29,0.3,0.31,0.3,0.3,0.29,0.3,0.31,0.3,0.3],"load_at":0.3,"recent":[],"gc":{"cycles":1,"pause_max_ms":3.1},"late":{"track":"lead","op":"note_on","ticks_late":12}}
{"schema":"cicada.session.v1","id":"e6a2f0b8d1947c35","at":"2026-12-08T21:02:40.000Z","session":"9f3a1c0e7d224b10","live_id":"3b8e2f6a41c07d95","actor":"studio","binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"phase":"end","kind":"studio","score":{"path":"main.cicada","revision":"e17b40aa00000000000000000000000000000000000000000000000000000000"},"device":{"backend":"tymbal","host":"alsa","sample_rate":48000,"period_frames":256,"requested_period_frames":256,"output_latency_ms":10.7,"audio_priority":"realtime"},"duration_s":2917,"play_s":1872,"totals":{"blocks":351000,"overloads":2,"late_commands":1,"callbacks":351000,"dropouts":1,"device_late":0,"underruns":0,"stream_missing_frames":0,"dropped_notifications":0,"callback_max_us":2100,"gc":{"cycles":412,"pause_max_ms":3.1}},"glitches":3,"load":{"mean":0.31,"p99":0.75,"max":1.42},"edits_written":14,"requests":{"count":2210,"errors":0,"slowest":[{"route":"POST /api/intents","ms":84.2},{"route":"GET /api/state","ms":31.6},{"route":"POST /api/source","ms":22.9}]},"exit":"clean"}
```

<!-- agent-example: log glitches --utc -->

```text
session 9f3a1c0e7d224b10 (studio)  2026-12-08 20:14:03 to 21:02:40, played 31 min 12 s
device tymbal (alsa), 48000 Hz, 256 frames (5.33 ms), output latency 10.7 ms
load mean 0.31, p99 0.75, max 1.42 of the block budget; 3 glitches

  time      source           n  bar.beat  score rev  load before -> at       context
  20:31:17  engine_overload  2  33.1      c09d5e11   0.33 0.34 0.35 -> 1.42  Edit landed at bar 33, 4 ms before (engine swap)
  20:31:17  device_dropout   1  33.1      c09d5e11   0.33 0.34 0.35 -> 1.42  Edit landed at bar 33, 4 ms before (engine swap); same tick as the engine_overload above
  20:48:52  late_command     1  97.3      e17b40aa   0.31 0.30 0.30 -> 0.30  note_on on track lead, 12 ticks late; GC pause 3.1 ms

to reproduce the first: revision c09d5e11, 174 BPM, 256 frames at 48000 Hz, an edit landing at bar 33
```

With `--json` the document is `cicada.log.glitches.v1`: `session` (its `kind`,
`rebuilt`, `play_s`, `device` and `load`), `events`, `reproduce` and `siblings`
(other live sessions that share the session id). An empty store prints an empty
list and exits 0. A session id that nothing wrote exits 1:

<!-- agent-example: log glitches --session nope --json --utc exit=1 -->

```json
{
  "schema": "cicada.log.glitches.v1",
  "ok": false,
  "error": {
    "code": "unknown_session"
  }
}
```

### While Studio runs

`GET /api/health` on Studio's own address, and the MCP tool `studio_health` (it
takes a loopback `studio_url`, like `studio_status`), return one document,
`cicada.studio_health.v1`: `current` (the newest 500 ms sample), `history` (up to
120 samples, oldest first), `totals`, `device` and `glitches` (the last 20).
Before any playback the history is empty and the totals are zero. The route
answers when telemetry is off; the files are not written then.

Both the files and the route stop at the machine: Studio opens no new listener
for them.

## When a command crashes

A panic prints the panic and its stack on standard error, writes them to the
crash file, and exits with status 1. The crash file keeps the whole stack, with
your home folder written `~`; the `value` of the run line is cut to 512 bytes
and has the same rewrite. A command run with `--json` prints one
document with its own `schema`, `ok` false (where its documents have one) and
`error.code` `internal_error`, so a client that reads standard output still
gets valid JSON. The run line has `error_code` `internal_error` and a `panic`
object; `cicada log show <id>` names the crash file. A panic on a goroutine
other than the main one is not caught.

When `GOTRACEBACK` is `all`, `system` or `crash` (or `2`, `3` or `4`), Cicada
writes the crash file and the run line (with exit status 2) and then panics
again with the original value, so Go prints its own traceback, or dumps core,
as it does for any Go program. No `--json` document is printed then, so the
output and the exit status are what Go gives (status 2, or the signal that
`crash` raises). In every other case a panic exits with status 1 and prints
the one `internal_error` document.

When a command is interrupted (Ctrl-C or SIGTERM), the run log waits at most 5
ms for its line, so a slow or blocked store can lose it. The command exits with
status 130 and removes its work files.
