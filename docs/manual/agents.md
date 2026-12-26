# Agents and JSON output

An agent can run the whole loop from the command line and read every result as
JSON: discover the commands, learn the edit intents, check a score, edit it,
render it to a loudness target and listen to it. This page describes each JSON
format, with an example that the binary produced.

The `--json` formats share these rules:

- Every run with `--json` prints exactly one JSON document on standard output,
  on success and on every failure, a usage error included. Warnings,
  diagnostics as text and error messages go to standard error.
- Every document has a `schema` field that names its format and version, in
  the form `cicada.<format>.v<version>`, such as `cicada.check.v1`. A field is
  added in a compatible way; a change that would break a reader gets a new
  version. `cicada audition --json` also keeps its older `format` field
  (`cicada.audition/1`) beside `schema` (`cicada.audition.v1`).
- Keys are snake_case. Lists whose order has no meaning are sorted, and no
  document carries a timestamp, except those of `cicada log`, which report
  recorded events with their `at` times. The one older format outside these
  rules is
  `cicada symbols --json`: a list of symbols without a schema, whose positions
  use the keys `Line` and `Column`.
- Paths follow one rule in every document: a path inside the working folder is
  relative to it, with forward slashes (`sub/song.cicada`); a path outside it
  is absolute.
- A failure carries an `error` object with a stable `code` and the `message`
  the command prints. `check` also reports `valid` false, and its diagnostics.
- The exit status is the same as without `--json`:

  | Command | Success | Failure | Usage error or unknown name |
  | --- | --- | --- | --- |
  | `check`, `apply`, `intents`, `diagnostics`, `audition` | 0 | 1 | 1 |
  | `render`, `stems` | 0 | 1 | 2 |
  | `params`, `explain` | 0 | 1 | 2 for a usage error, 1 for an unknown name |
  | `help`, `agents` | 0 | — | 2 |
  | `styles` | 0 | — | 2 |
  | `theory` | 0 (3 when `--fail-on` is reached) | 1 | 2 |
  | `prove` | 0 (3 when a guarantee fails) | 1 | 2 |
  | `gen rhythm` | 0 | 1 | 1 |

Usage errors and unknown names have the codes `usage`, `unknown_kind`
(`intents`), `unknown_code` (`diagnostics`), `unknown_command` (`help`),
`no_match` (`params`), `unknown_thing` and `unknown_track` (`explain`), and
`unknown_card` and `empty_query` (`styles`). `theory` adds `unreadable_score`,
`invalid_score`, `unknown_profile`, `unknown_style`, `unknown_timeline`,
`unknown_track`, `unknown_pattern`, `unknown_scene` and `bad_key`; `prove` has
those of `theory` and `prove_failed` (the render failed); `gen rhythm`
has `param`, `unknown_timeline` and `usage`.

Any `--json` command can also end with `error.code` `internal_error`: it hit a
bug, printed this one document and exited 1 (not with `GOTRACEBACK=all`,
`system` or `crash`: Go then prints its own trace and no document). Every
command writes a line to a local run log, and a crash leaves a file there that names the stack. Set
`CICADA_SESSION` and `CICADA_ACTOR` to name your work in that log; `apply`
uses them for the edit log too. `CICADA_TELEMETRY=off` stops the writing.
[The run log](telemetry.md) describes `cicada log`, which reads it. `--timing` adds a `timing` key (stage times) to a document; `cicada log slow` shows where a run's time went.

`cicada audition --json` is described in [Audition](audition.md), and
`cicada verify-wav --report` in [Exporting](exporting.md). The loudness fields
use the names of `verify-wav --report` (`integrated_lufs`, `true_peak_dbtp`,
`clipped_count`); Studio's export report calls the integrated loudness
`achieved_lufs`.

## Reading the formats

A client that reads these documents should:

1. Check `schema` first and refuse a version it does not know: compare the
   whole string, such as `cicada.check.v1`.
2. Ignore fields it does not know.
3. Rely on this: within one version, fields are only added. A field's meaning
   or type changes only with a new version.

Every example below is checked: `make test-agent-surface` writes the files this
page shows into an empty folder, runs the commands in page order with the built
binary, and fails if a value shown here differs from the output. Long outputs
are shortened: an object may leave out fields and a list may stop early, but
nothing shown is changed.

## The example score

The examples edit this score, saved as `song.cicada`:

<!-- agent-example-file: song.cicada -->

```cicada
cicada 2
title "Agent example"
tempo 120
key a minor

track bass acid { cutoff = 620Hz }
track drums drums {}

pattern riff { a1 . c2 . e2 . a1 . a1 . c2 . g2 . e2 . }
pattern beat drums {
  bd: x... x... x... x...
  ch: ..x. ..x. ..x. ..x.
}

scene main { bass = riff drums = beat }
song { main*4 }
```

## agents --json

`cicada agents` prints the [quick start for agents](agent-quickstart.md): the
one page an agent that has never seen Cicada reads first. The binary carries
it, so it needs no repository checkout. `cicada agents reference` prints the
core reference, which the binary builds from its own catalogs, so it is always
current: the quick start, the JSON conventions in brief, and one line for every
command, edit intent, diagnostic code and effect route.

`cicada new <name>` also writes a short `AGENTS.md` into the project, which
points an agent to `cicada agents`; it never replaces one already there.
`cicada new --json <name>` reports the `project`, its `score`, the `files` it
wrote and `agents_md_written` (schema `cicada.new.v1`; failures have the codes
`usage`, `invalid_name`, `unknown_template`, `destination_exists` and `write`).
With `--template <id>`, `template` is the starter or style id used.
`--template` tries an exact starter id, then an exact style id from
`cicada styles`, then a keyword. For a style id, `style` repeats the id and the
score is that style's starter; `native_only` is true when the starter renders
natively only (the browser profile refuses it), and `new` says so on standard
error. `cicada new --list-templates --json` gives `templates` (the 10
starters) and `styles`, one `{id, name, tempo_bpm, key, native_only}` entry per
style.

`cicada agents --json` gives the page asked for as `guide`, its name as `page`
(`quickstart` or `reference`) and its size in bytes as `guide_bytes`; in
`commands`, the commands the quick start offers for looking up the rest, each
with the `summary` of what it answers (placeholders such as `<kind>` are in
angle brackets); and in `pages`, each page the binary carries with its `name`,
`title` and `bytes`. The agent task suite reads this document and runs every
command in it.

## help --json

`cicada help --json` lists every command, sorted by name, with its one-line
summary, its usage lines and its flags. `argument` names the value a flag takes
and is absent for a switch. `cicada help <command> --json` gives one command.

<!-- agent-example: help --json -->

```json
{
  "schema": "cicada.help.v1",
  "usage": "cicada <command> [arguments]",
  "commands": [
    {
      "name": "agents",
      "summary": "print the quick start for AI agents"
    },
    {
      "name": "apply",
      "summary": "apply, undo or redo typed edit intents on a score",
      "usage": [
        "cicada apply <score.cicada> (<intents.json> | --undo | --redo) [--write] [--json] [--author <name>] [--session <id>] [--request-id <hex>] [--revision <hex>] [--source-revision <hex>] [--generation <n>]"
      ],
      "flags": [
        {
          "name": "--undo",
          "description": "preview or restore the score before its last written apply"
        },
        {
          "name": "--redo",
          "description": "preview or reapply the last undone write"
        },
        {
          "name": "--write",
          "description": "write the validated edit, undo or redo (default: print a diff only); a write requires request_id, revision, source_revision and generation (the envelope fields, or the four flags on undo/redo)"
        }
      ]
    }
  ]
}
```

## intents --json

`cicada intents` lists every edit intent that `cicada apply` accepts, with its
meaning; `cicada intents <kind>` shows one with its fields and an example. The
catalog is generated from the intent registry, so it lists every kind the
binary has.

Try `cicada intents --json pickchords` for an example of an Ensemble edit.
Other phrase edits include `applygroove`, `shapetouch`, `developmotif` and `singsyllables`.
Use `setsectionsize` for a recorded sampler. To double a passage in one
`cicada apply` envelope, use `addpreset` to create the instrument and track,
`duplicatepattern` for a private copy, and `copyplacement` with the original
start time, new track and pattern. Apply phrase edits to the copy.
Conducting uses `setarrangementtempo` and `setautomationpoint`. Stage uses
`addeffect` and `setparam` for the room, sends, levels and pan.

Use `rhythmfx` for [ducking and synced movement](modulation.md#rhythmic-effects)
and `masterpolish` for [three native master inserts](../audio/mix-chain.md#master-polish).
On `solo` tracks, automate `pitch_bend` in semitones, `glide` in ms and
`expression` from 0 to 1. For four-operator FM patches, run
`cicada lib show std/dx --json`.

To follow a recorded phrase called `pocket`, put this intent in an edit
envelope. Preview it with `apply` or `studio_propose` before writing.

```json
{"kind":"applygroove","entity":"pattern:bassline","guide":"pocket","step_ticks":240,"timing":75,"velocity":40}
```

Both patterns must use played timing. The guide loops. Only matching grid
positions change. At 960 ticks per beat, 240 means sixteenths. A timing or
velocity value of 100 closes the full difference, and 0 keeps that aspect
of the target. To swing the phrase without a guide, replace `"guide":"pocket"`
with `"swing":58` and omit `velocity`. Use 50 for straight timing.
Repeat the intent for other target patterns in the same envelope for one
Undo step. Use `cicada intents --json applygroove` for the field limits
and machine-readable refusals.

`cicada intents --json` writes the whole catalog, and `cicada intents --json
<kind>` one kind. `envelope` describes the object that carries the intents.
For each intent:

- `meaning` is one line; `notes` adds what else the intent's documentation
  says.
- `reasons` lists the codes the intent's refusals can carry, the `reason` of
  an `apply --json` error (below). A test derives the list from the code, so
  an agent can match on it.
- Each field has its JSON `name`, its `type` (`string`, `integer`, `number`,
  `boolean`, `entity`, `object`, `array` with `items`, or `any`), whether it is
  `required`, and its `unit`, allowed `values` and `meaning` where the code
  knows them. An `entity` is a string such as `pattern:riff`,
  `step:riff/3` (steps count from 0), `step:beat/bd/0`, `param:bass.cutoff`,
  `placement:intro`, `song:0` or `setting:main/bass.cutoff`.
- `required` is true when `cicada apply` refuses the intent without the
  field. A field that is not required may be left out: it is then read as its
  zero value (0, "", false or empty), which the intent takes as the default
  its meaning states.
- `required_when` names a condition under which an optional field becomes
  required: another field of the intent has one of `values`, or, with
  `present`, is given at all. In the example below `setstep` needs
  `velocity` when its `mode` is `hit`.
- `one_of` lists groups of fields of which the intent needs at least one,
  always or only while its `when` holds. Field names in `one_of`, and in a
  condition's `field`, are dotted paths from the intent's top level; a path
  through a list, such as `notes.pitch`, names a field of each element.
- `values` is the list the intent's handler checks, so a string outside it is
  refused. A field the catalog does not list is refused too.
- `selects` marks a field that chooses the intent's mode or operation, such
  as `mode` or `op`.
- `examples` are payloads that `cicada apply` accepts: one for each value of
  every field that `selects`, the first also given as `example`. Examples name
  the entities of a small test score (track `bass`, pattern `riff`, scene
  `main`); use the names of your own score.

A test applies every example, removes each field it sets and checks that the
intent is refused exactly when the catalog says the field is required (or
required by a `required_when` or `one_of` the example meets), and replaces each
listed value with one outside the list.

<!-- agent-example: intents --json setstep -->

```json
{
  "schema": "cicada.intents.v1",
  "envelope_version": 1,
  "envelope": [
    {
      "name": "version"
    }
  ],
  "intents": [
    {
      "kind": "setstep",
      "fields": [
        {
          "name": "entity"
        },
        {
          "name": "mode",
          "type": "string",
          "selects": true,
          "required": true,
          "values": [
            "note",
            "hit",
            "tie",
            "rest"
          ]
        },
        {
          "name": "pitch"
        },
        {
          "name": "accent"
        },
        {
          "name": "slide"
        },
        {
          "name": "ratchet"
        },
        {
          "name": "chance"
        },
        {
          "name": "velocity",
          "type": "string",
          "required": false,
          "required_when": {
            "field": "mode",
            "values": [
              "hit"
            ]
          }
        }
      ]
    }
  ]
}
```

`editnotes` names each note in `notes` by its pitch or, in a drum pattern, its
lane, and its `velocity` operation takes a new value or a change:

<!-- agent-example: intents --json editnotes -->

```json
{
  "schema": "cicada.intents.v1",
  "envelope_version": 1,
  "envelope": [
    {
      "name": "version"
    }
  ],
  "intents": [
    {
      "kind": "editnotes",
      "one_of": [
        {
          "fields": [
            "notes.pitch",
            "notes.lane"
          ]
        },
        {
          "fields": [
            "velocity",
            "dv"
          ],
          "when": {
            "field": "op",
            "values": [
              "velocity"
            ]
          }
        }
      ]
    }
  ]
}
```

<!-- agent-example: intents --json setpatternsettings -->

```json
{
  "schema": "cicada.intents.v1",
  "envelope_version": 1,
  "envelope": [
    {
      "name": "version",
      "type": "integer",
      "required": true,
      "values": [
        "1"
      ],
      "meaning": "envelope format version"
    }
  ],
  "intents": [
    {
      "kind": "setpatternsettings",
      "meaning": "changes a pattern's swing, gate and transpose without changing its note text",
      "notes": "A drum pattern keeps transpose 0.",
      "fields": [
        {
          "name": "entity",
          "type": "entity",
          "required": true,
          "meaning": "the pattern, as pattern:<name>"
        },
        {
          "name": "swing100",
          "type": "integer",
          "required": true,
          "unit": "0.01 percent",
          "meaning": "swing in hundredths of a percent, 5000–7500 (50% to 75%)"
        },
        {
          "name": "gate",
          "type": "integer",
          "required": true,
          "unit": "percent",
          "meaning": "gate length, 10–100"
        },
        {
          "name": "transpose",
          "type": "integer",
          "required": false,
          "unit": "semitones",
          "meaning": "−24 to +24"
        }
      ],
      "example": {
        "kind": "setpatternsettings",
        "entity": "pattern:riff",
        "swing100": 5600,
        "gate": 60,
        "transpose": 0
      }
    }
  ]
}
```

`cicada intents --json --index` lists only each `kind` and its one-line
`meaning`, in less than a tenth of the bytes of the whole catalog, so an agent
can choose a kind before it asks for that kind in full. It is a format of its
own, `cicada.intents_index.v1`, with `index` in place of `envelope` and
`intents`. `--index` needs `--json`: `cicada intents` alone already lists each
kind with its meaning.

<!-- agent-example: intents --json --index -->

```json
{
  "schema": "cicada.intents_index.v1",
  "envelope_version": 1,
  "index": [
    {
      "kind": "addasset",
      "meaning": "declares an audio file as an asset"
    }
  ]
}
```

## diagnostics --json

`cicada diagnostics` lists every diagnostic code; `cicada diagnostics <code>`
shows one with its fix. The [diagnostic code reference](diagnostics.md) is
generated from the same catalog. `severities` holds `error`, `warning` or both.
`scopes` says where the code is reported: `score` (checking a score), `command`
(a command's error), `studio` (Studio and browser responses) or `edit` (a
refused intent). `CICADA-NOTES` also lists the `reasons` its refusals carry.

<!-- agent-example: diagnostics --json slide-rest -->

```json
{
  "schema": "cicada.diagnostics.v1",
  "diagnostics": [
    {
      "code": "CICADA-SLIDE-REST",
      "severities": [
        "warning"
      ],
      "scopes": [
        "score"
      ],
      "meaning": "a slide leads into a rest, so it has no effect",
      "fix": "slide into a note, or remove the slide"
    }
  ]
}
```

## check --json

`cicada check --json` runs the checks `cicada check` runs and reports, for each
score, whether it is valid, its `revision` and its diagnostics. Without a score
it checks the project. When `cicada.mod` lists the project's `source` files,
the project is one score: `scores` has one entry, the entry score, whose
diagnostics cover every listed file (each names its `file`) and whose
`revision` is that of the entry file alone. Otherwise each score in the project
folder is checked on its own and `scores` lists every one. `revision` is the
SHA-256 of the score file's bytes in hex, the form `cicada apply` compares with
an envelope's `revision`: put it in the next envelope for that score. It is
absent only when the score cannot be read. Each entry also carries
`source_revision` (over the score files, the manifest and imported library
definitions, sample payloads excluded), `generation` (the project
generation beside the revisions, an unsigned decimal string, `"0"` when the
project has none) and `file_revisions` (each source file's revision by
project-relative `path`, the manifest included). Send them back in a write
envelope (`source_revision`, `generation`, and `revisions` for the files)
and `cicada apply` refuses, naming the file, any definition changed since
the check. All are absent only when the project cannot be read.

Each diagnostic has its `code`, `severity`, `message` and `file`. `start` is
the position the checker reports: `line` and `column` count from 1, columns
count Unicode characters, and `offset` is the byte offset from the start of the
file. The checker reports a point, so `end` marks the end of the character at
`start`, as the language server does. `related` points at the first declaration
of a duplicate. `expected` and `found`, when the checker knows them, are the
value it wanted and the value it found, as short text such as `MIDI 24 to 82`
and `MIDI 119`. `hint` is the advice `cicada check` prints. With
`--profile browser`, `browser_profile` lists the voices each track reserves
and the kernel the browser needs. For an instrument export, use
`cicada check --profile wam2 --midi-track bass --json main.cicada`.
The optional `wam2_profile` gives the track count in `tracks`, the selected
track ID in `midi_track` and encoded byte counts in `images`, keyed by sample
rate in Hz. Omit `--midi-track` to select the first eligible track. A band
score can play in the browser and still exceed WAM2 limits. The check
requires no SDK or kernel files. A score with sampler packs lists each pack that
loaded in `packs`: its `sampler`, its `manifest` path and the `velocity_law` it
plays by, `recorded` or `velocity/127` (see
[how velocity sets the level](../sampler/packs.md#how-velocity-sets-the-level)).

`fix`, where the checker knows one, is a repair: `intents` for `cicada apply`,
or a `command` to run. A fix is offered only when it is proven on the score
as it is: applying it alone removes its diagnostic and adds no other, even
when other errors remain. It holds only at `revision`, the score's revision
it was computed for: put that revision in the envelope, and check again after
applying. `cicada apply` refuses a batch that leaves the score invalid, so
when several errors have fixes, apply the fixes of one revision together in
one batch.

<!-- agent-example: check --json song.cicada -->

```json
{
  "schema": "cicada.check.v1",
  "profile": "desktop",
  "valid": true,
  "errors": 0,
  "warnings": 0,
  "scores": [
    {
      "file": "song.cicada",
      "revision": "a62c420996d8d6468a2dd2b27ef40cd8d3ea867e5c6a53b9746d4f841dedeca2",
      "valid": true,
      "diagnostics": []
    }
  ]
}
```

A placement of a step pattern must start on a step. In `snap.cicada` it starts
at tick 100:

<!-- agent-example-file: snap.cicada -->

```cicada-invalid CICADA-ARRANGEMENT
cicada 2
tempo 120
track bass acid {}
pattern pulse { a1 . . . e2 . . . }
arrange {
  place intro bass pulse { at = 100ticks length = 1bars }
}
```

The check fails and offers the intent that moves the placement to the nearest
step:

<!-- agent-example: check --json snap.cicada exit=1 -->

```json
{
  "schema": "cicada.check.v1",
  "profile": "desktop",
  "valid": false,
  "errors": 1,
  "warnings": 0,
  "scores": [
    {
      "file": "snap.cicada",
      "revision": "bb00827b7a0ef325edda51ba13ac8910483dd63feb59db92701fd5c7875c6852",
      "valid": false,
      "diagnostics": [
        {
          "code": "CICADA-ARRANGEMENT",
          "severity": "error",
          "message": "step pattern placement must start on a step",
          "file": "snap.cicada",
          "start": {
            "line": 6,
            "column": 3,
            "offset": 86
          },
          "end": {
            "line": 6,
            "column": 4,
            "offset": 87
          },
          "fix": {
            "summary": "move placement intro to the nearest step, tick 0",
            "intents": [
              {
                "attick": 0,
                "entity": "placement:intro",
                "kind": "moveclip"
              }
            ],
            "revision": "bb00827b7a0ef325edda51ba13ac8910483dd63feb59db92701fd5c7875c6852"
          }
        }
      ]
    }
  ]
}
```

## song --json

`cicada song --json` lists every score of the project with its `revision`.
`cicada song --json <score>` gives the score's `revision` and, as `--include`
asks (a comma-separated list), its `source` text (the default), the names it
defines as `symbols` (each `kind`, `name`, `line` and `column`), and its
compiled meaning as semantic JSON in `structure`. A score that cannot be read
is refused with `unreadable_score`, and one that does not compile, when
`symbols` or `structure` is asked for, with `invalid_score`.

<!-- agent-example: song --json --include symbols song.cicada -->

```json
{
  "schema": "cicada.song.v1",
  "file": "song.cicada",
  "revision": "a62c420996d8d6468a2dd2b27ef40cd8d3ea867e5c6a53b9746d4f841dedeca2",
  "symbols": [
    {
      "kind": "track",
      "name": "bass",
      "line": 6,
      "column": 7
    }
  ]
}
```

`cicada lib list --json` lists the libraries a score can import, each with its
`path` and `kind` (`std`, `project` or `user`), in `libraries`;
`cicada lib show <path> --json` gives one in `library`: its `kind`, `root`,
`sha256`, `manifest` text, `declarations` and `assets` (schema
`cicada.library.v1`; an unknown library is refused with `unknown_library`).
`cicada explain <construct> --json` and `cicada explain <construct>.<field>
--json` add `"schema": "cicada.explain.v1"` to the construct and its fields,
or to the one field.

## apply --json

`cicada apply <score> <intents.json> --json` reports what the batch did:
`revision_before` and `revision_after` (the SHA-256 of the score's bytes),
`source_revision` (the project revision the apply read) and
`source_revision_after` (the candidate's),
`generation` (the project generation the write targets) and, on a committed
receipt, `generation_after`; a replay also carries `current_generation`.
Every write reply carries `outcome` (table below), its `request_id`, and
`replayed: true` when a resend returned the stored receipt instead of
writing. It also reports whether the score `changed` and was `written`,
the unified `diff`, any other `files` the batch changes, and
`file_revisions` with the revision of every source file the apply read, the
manifest included (send them back as `revisions`, with `source_revision`,
to refuse any definition changed since; see [Editors](editors.md)).

Every write (apply `--write`, undo, redo, revert and every Studio mutation)
carries four preconditions, in the envelope or, for undo/redo, as flags:
`request_id` (`--request-id`, 32 lowercase hexadecimal characters, one per
logical write), `revision` (`--revision`, the entry score's revision only),
`source_revision` (`--source-revision`, the project revision; `check --json`
reports it as `scores[].source_revision`) and `generation` (`--generation`,
the project generation `check --json` reports beside the revisions).
Previews, dry runs and reads take none of them. A write missing one is
refused with code `usage`, naming the missing field.
Each intent reports its `index` (from 0), `kind`, the
`label` the edit history records and, when the intent made a change its flag
accepted (such as `reseed`), `warnings` with one line for each. The batch is
one revision, so the diff covers all of it. Without `--write` nothing is
written. `written` is true once files reached disk; `published`,
`history_recorded` and `log_appended` report the score exchange, history
entry/cursor and edit-log record independently. `operation_id` is printed
only when a pending record exists (below), so identical runs stay
byte-identical; `recovery_pending` marks one awaiting reconciliation. It
names a pending record for diagnosis; it never decides a write's outcome.

When the batch fails, `error.code` is one of:

<!-- apply-error-codes -->
- `usage`: the arguments are wrong.
- `read`: the score or the intents file cannot be read.
- `decode`: the JSON does not match the envelope or an intent's kind.
- `revision_mismatch`: the envelope's `revision` (or `--revision`/`--source-revision`/`--generation` for `--undo`/`--redo`, or the MCP undo/redo `revision`/`source_revision`/`generation`) is not the current revision or generation, or a file in `revisions`, the `source_revision` or a saved definition changed before the write. It names the changed `file` where it can, with `expected` and `found` revisions (else the project revisions).
- `intent_refused`: an intent is refused.
- `invalid_result`: the edited score does not compile.
- `nothing_to_undo`: no prior written edit exists in history for `--undo`.
- `nothing_to_redo`: no undone edit exists in history for `--redo`.
- `write`: the edit could not be written.
- `publication_busy`: another publication for this project is in progress; nothing was changed and no pending record was reconciled.
- `recovered`: this writing command first reconciled an earlier pending operation and stopped before its own work; the receipt's `recovered` object names it. Its outcome is `unknown`: retry the identical request (below).
- `request_id_conflict`: the same `request_id` arrived with a different request (a different request hash); nothing executed. Use a fresh ID for a different logical write.
- `recovery_conflict`: a file matches neither the pending record's before nor after revision; the pending record is kept. Stop and inspect the named conflict.
- `source_unavailable`: the score or an included file cannot produce a valid project `source_revision`; repair the project, then preview again.
<!-- /apply-error-codes -->

Every write reply carries `outcome`:

| outcome | codes | the client |
| --- | --- | --- |
| `committed` | success, original or replay | done; refresh before another edit |
| `unchanged` | success that changed nothing (still a terminal receipt, no Undo step) | done |
| `refused` | `usage`, `decode`, `intent_refused`, `invalid_result`, `nothing_to_undo`, `nothing_to_redo`, `revision_mismatch`, `source_unavailable` | did not commit: fix and send with a new `request_id` |
| `unknown` | no reply, `publication_busy`, `recovered`, `read`, `write` | resend the identical request, up to three times with backoff |
| `conflict` | `request_id_conflict`, `recovery_conflict` | stop and read the named conflict |

Give each write a fresh `request_id` and save the full request. On no reply, `publication_busy`,
`recovered`, `read` or `write`, retry unchanged up to three times with backoff. Count `committed` even
after Undo, fix `refused` with a new ID and stop on any unresolved outcome.

A resend whose `request_id` has a terminal receipt returns that receipt
with `replayed: true`, `written: false` and `current_generation`, whatever
the current preconditions are; it never writes, never moves the history
cursor and never advances the generation. Undo never releases a request
ID: replaying an undone edit still counts `committed` and changes nothing,
so refresh before another edit and use a new ID to write again. The same
`request_id` with a different request returns `request_id_conflict`
without executing. Decide from `outcome` alone.

Passing `--undo` or `--redo` instead of `<intents.json>` previews or
restores the byte-exact snapshots recorded by `apply --write` (stored
under `.cicada/snapshots` with a per-score cursor). Without `--write`,
only the unified diff is returned; a preview reports `revision_after`,
`source_revision_after` and `generation`, like a preview of apply. With
`--write`, the exact bytes are restored if the disk revision matches the
cursor. A write sends all four preconditions as flags: `--request-id
<request_id>`, `--revision <revision>`, `--source-revision
<source_revision>` and `--generation <generation>` (the MCP `undo`/`redo`
tools take `request_id`, `revision`, `source_revision` and `generation`):
a write whose score, project or generation moved since the preview
refuses with `revision_mismatch` and writes nothing; a missing flag
refuses with `usage`, naming it. Previews take none of the four. (A
multi-file restore
is not atomic as a set: the entry score is exchanged first, then each
auxiliary file, under the pending record described below.)

`apply --undo`/`--redo` (and the MCP `undo`/`redo` tools) restore every
file the edit changed, not only the entry score. One edit that changed
`main.cicada` and `parts/tracks.cicada` is one undo step. Before it
writes, the command checks that every one of those files is still at
the revision the edit left. If you changed any by hand, it refuses with
`revision_mismatch`, names the file, and writes nothing. A snapshot
whose contents no longer match its name refuses with `read`, naming
the file, the snapshot and both digests. The entry records every file
the edit changed, so the restore brings back that exact earlier
state, even one that did not compile. The JSON gains `label` (the
label of the entry undone or redone) and `files` (the auxiliary files
restored); `diff` shows
every file. An entry written by an older Cicada records only the entry file:
undoing it restores that one file, so the command first compiles the restored
project in memory and refuses with `invalid_result`, writing nothing, if that
would leave a valid project invalid.

A `--write` stages verified snapshots and a pending record
(`.cicada/history/<score>.json.pending.json`: expected/destination
revisions, cursor move), publishes, then finalizes idempotently.
Publications for one project are serialized by an OS lock held from
reconcile through the log append and clear (cooperating writers, one OS
user, one machine); a writer that cannot take it within a few seconds
refuses with `publication_busy` and reconciles nothing. Only writing
commands reconcile: after an interruption the next writing apply, undo
or redo (`--write`) for that score, holding the lock, reconciles by
hashing the files: unpublished discards it; a complete or mixed new
state rolls forward to exactly one history entry and log record; a file
at neither revision refuses with `recovery_conflict`, naming file and
operation and preserving the hand edit and the pending record. When that reconcile completes or discards an
operation, the writing command stops before its own work and refuses
with code `recovered`: the receipt's `recovered` object names the
operation (`operation_id`, `outcome` and `files_changed`, whether the
recovery changed any score or auxiliary file), and its `written`,
`published`, `history_recorded` and `log_appended` say what the
recovery itself did. The rule above governs every write: a resend is
the identical request (same `request_id` and preconditions), whoever
reconciled first and whether or not a reply arrived; a resent undo
replays its committed receipt and takes no second Undo step. If a
reconcile changes files and then fails, the receipt
still says so (`written`/`published` from the recovery) and sets
`operation_id` and `recovery_pending` whenever the pending record
still exists. A preview or dry
run never reconciles and writes nothing: it reports an existing record
with `recovery_pending` and its `operation_id`, and computes its diff
from the files on disk. A write refused before the exchange (for
example a stale render approval) also removes the snapshots and pending
record it staged. Studio takes the same lock and reconciles the same
way before publishing, and answers a save it reconciled with 409
`{"code": "recovered", "recovered": {"operation_id": …, "outcome": …,
"files_changed": …}}` (the same `recovered` object as the CLI); an
unrecoverable pending record answers 409 with the shared code
`recovery_conflict`, its `operation_id`, `recovery_pending` when a record
still exists, and `written`/`files_changed` for what the failed
reconcile changed. Studio's replies carry the same top-level `code` (and
`outcome`) as the CLI for every write outcome: `committed`, `unchanged`,
`refused` codes, `publication_busy`/`recovered` (outcome `unknown`), and
`request_id_conflict`/`recovery_conflict` (outcome `conflict`, HTTP 409).
A Studio lock failure that is not busy answers 500 with code `write` too.

`index`, `kind` and, where the code knows it, `field` name the intent
at fault. When an intent states why it refused, `reason` carries a
stable code from the intent's `reasons` list in
`cicada intents --json`. Where they apply, `uses` lists what still
refers to the entity, `file` names another source file of the project
that holds what the edit would have to change (an edit may write
several project files, but `file` is a file this intent cannot change
itself), and `range` gives the `parameter`, the `value` given, `min`,
`max` and `unit` of a value outside its range (reason
`value_out_of_range`). A refused `editnotes` batch also carries
`diagnostic` `CICADA-NOTES`, its `reason` and the `note` (see
[Editors](editors.md)). When a batch leaves the score with an error
that `cicada check` reports with a code, `diagnostic` is that code,
and `expected` and `found` are its values when it has them. The text
error names the intent the same way: `intents[1].entity (togglestep):
unknown pattern "rif"`.

<!-- agent-example-file: bad.json -->

```json
{"version": 1, "intents": [
  {"kind": "setparam", "entity": "param:bass.cutoff", "value": "900Hz"},
  {"kind": "togglestep", "entity": "step:rif/3"}
]}
```

<!-- agent-example: apply song.cicada bad.json --json exit=1 -->

```json
{
  "schema": "cicada.apply.v1",
  "score": "song.cicada",
  "ok": false,
  "written": false,
  "published": false,
  "history_recorded": false,
  "log_appended": false,
  "dry_run": false,
  "changed": false,
  "revision_before": "a62c420996d8d6468a2dd2b27ef40cd8d3ea867e5c6a53b9746d4f841dedeca2",
  "intents": [
    {
      "index": 0,
      "kind": "setparam"
    },
    {
      "index": 1,
      "kind": "togglestep"
    }
  ],
  "diff": "",
  "error": {
    "code": "intent_refused",
    "message": "unknown pattern \"rif\"",
    "index": 1,
    "kind": "togglestep",
    "field": "entity"
  }
}
```

The same batch with the pattern's settings instead applies and writes:

<!-- agent-example-file: edit.json -->

```json
{"version": 1, "request_id": "0123456789abcdef0123456789abcdef",
 "revision": "a62c420996d8d6468a2dd2b27ef40cd8d3ea867e5c6a53b9746d4f841dedeca2",
 "source_revision": "0a6a7ff362f363b731f23adf20230af80e2ef05ae6d631dd13212220974aeadf",
 "generation": "0", "intents": [
  {"kind": "setparam", "entity": "param:bass.cutoff", "value": "900Hz"},
  {"kind": "setpatternsettings", "entity": "pattern:riff", "swing100": 5600, "gate": 60, "transpose": 0}
]}
```

<!-- agent-example: apply song.cicada edit.json --write --json -->

```json
{
  "schema": "cicada.apply.v1",
  "score": "song.cicada",
  "ok": true,
  "outcome": "committed",
  "request_id": "0123456789abcdef0123456789abcdef",
  "generation": "0",
  "generation_after": "1",
  "written": true,
  "published": true,
  "history_recorded": true,
  "log_appended": true,
  "dry_run": false,
  "changed": true,
  "revision_before": "a62c420996d8d6468a2dd2b27ef40cd8d3ea867e5c6a53b9746d4f841dedeca2",
  "revision_after": "b4e6d37792e21a8f001b0f4e44401e14157070748178f0cea330bf4627f2b6c7",
  "intents": [
    {
      "index": 0,
      "kind": "setparam",
      "label": "Set bass.cutoff"
    },
    {
      "index": 1,
      "kind": "setpatternsettings",
      "label": "Pattern · riff timing and transpose changed"
    }
  ],
  "diff": "--- a/song.cicada\n+++ b/song.cicada\n@@ -3,10 +3,10 @@\n tempo 120\n key a minor\n \n-track bass acid { cutoff = 620Hz }\n+track bass acid { cutoff = 900Hz }\n track drums drums {}\n \n-pattern riff { a1 . c2 . e2 . a1 . a1 . c2 . g2 . e2 . }\n+pattern riff { swing = 56% gate = 60% transpose = 0  a1 . c2 . e2 . a1 . a1 . c2 . g2 . e2 . }\n pattern beat drums {\n   bd: x... x... x... x...\n   ch: ..x. ..x. ..x. ..x.\n"
}
```

## render --json

`cicada stems ... --json` includes `clipped_count` on each integer PCM output, counting clipped samples.

Every render measures the WAV it wrote. `levels` gains `true_peak_dbtp`,
`integrated_lufs` and `loudness_range_lu`, each null when the file cannot be
measured. A top-level `warnings` array of `{code, message}` holds
`true_peak_over_full_scale` (the true peak is above 0 dBTP) and
`safety_limiter_engaged` (`levels.pre_limiter_overs` is above 0); `ok` stays
true. `--true-peak-max` without `--loudness`, or an export block with
`true_peak` and no `loudness`, holds the render to that ceiling in at most 4
passes and adds a `true_peak` object: `max_dbtp`, `measured_dbtp` (null if
unmeasurable), `applied_gain_db`, `passes` and `met`. If the ceiling is not met,
the render writes no file and fails with `true_peak_over_ceiling`. `--true-peak-max`
with `--normalize` is a usage error. New output files have mode 0644.

`cicada render ... --json` describes what it rendered: each file in `outputs`
as its WAV header gives it (`sample_rate`, `bit_depth`, `encoding` `pcm` or
`float`, `channels`, `frames`, `duration_seconds` and `tail_end_peak_dbfs`), and the bar range
(`from_bar`, `bars`). `tail_end_peak_dbfs` is the sample peak of the last 100 ms in dBFS, or null for digital silence; it helps identify a tail cut off while still sounding. A render without a loudness target adds `levels`: the
pre-limiter peak and overs, the output peak, and the counts of samples at the
ceiling and clipped (`ceiling_count`, `clipped_count`, as `verify-wav
--report` names them), with peaks as linear full-scale values. When the output
is a `.flac` or `--meta` was given, each entry in `outputs` also has `format`
(`wav` or `flac`) and `metadata` (the tags written). `cicada stems ... --json`
lists every stem file, with `role` `stem:<file name>`. With `--export`,
`--loudness` or `--true-peak-max`, stems also has `export`: `name`,
`target_lufs`, `true_peak_max_dbtp`, `applied_gain_db`, `gain_stage`,
`integrated_lufs` and `true_peak_dbtp`, as the stem manifest records them; only
`master.wav` carries that gain.

Every `render --json` that names an output file reports `delivery` (`path`
always; `stage` and `error` only for the failure statuses); usage errors and
`stems` have none. `published`: the file is in place, in every format (a plain
`.wav` too). `published_with_error`: the file is in place and listed in
`outputs`; a later step failed (`stage: permission`, with `error`). A plain
`.wav` render whose new file is in place but cannot be read back also reports
`published_with_error`, at `stage: metadata`, and is not listed in `outputs`.
`unpublished`: nothing new reached the path, and a file already there is left
as it was; `stage` is `render` when the render itself failed (the top-level
`error` says why and `delivery` has no `error`), or `flac_encode`, `metadata`
or `rename` with `error` (describing the rendered WAV of a `.flac` or
`--meta` render is `metadata`).
`withheld`: by policy, nothing new was written; a file already at the path is
left as it was (the true-peak ceiling, or a loudness shortfall whose candidate
may not be written). After a loudness shortfall, `error.code` stays the
shortfall code and `delivery` reports the file.

With `--normalize`, `normalize` says what it did: `applied` and the `gain_db`
it applied. A range whose output peak is below one 24-bit step (2^-23: rests
only, a silent track's stem, or the end of a decayed tail) is not normalized.
The render still succeeds and writes the file at unity gain, the same bytes as
without `--normalize`; `normalize` then has `applied` `false`, `gain_db` `0`,
`code` `normalize_skipped_silent_range` and a `reason` that names the bars, and
the command prints the reason as a warning.

With a loudness target (`--loudness`, or `--export` with a profile that sets
one), `loudness` gives the target and tolerance, the measured
`integrated_lufs`, `true_peak_dbtp` and `sample_peak_dbfs`, the
`applied_gain_db`, whether `target_met`, the passes, where the gain went
(`gain_stage`), the limiters' gain reduction and the DC correction.
`tolerance_lu` is the effective tolerance: an explicit `--loudness-tolerance`
(0 is kept), else the built-in preset's (atsc-a85: 2 LU), else 0.5; a score
export block supplies none. A
measurement is `null` when there is none. `gain_stage` says where the gain
enters: `master_input` when there is no master chain, or the last limiter, or
a clipper directly before it, is the first insert (the gain joins the master
level ahead of the chain); `before_last_limiter` when inserts precede the last
limiter; `before_clipper` when the insert directly before the last limiter is
a clipper and an insert precedes the clipper (the gain enters ahead of the
clipper, so the clipper sees it); and `post_chain` when a chain has no
limiter. New values may be added. `master_limiter_reduction_db`
is the largest reduction of any master limiter. `last_limiter_reduction_db` is
the reduction of the last master limiter, which the 6 dB guard bounds.
`largest_limiter_reduction_db` also includes the safety limiter.

The search runs up to six passes and synthesizes the song only once.
`syntheses`, `replays` and `repeats` count how the `passes` got their audio,
and add up to `passes`: a synthesis renders the song in full; a replay runs
again only what follows the export gain, on the first pass's stored mix; a
repeat is not rendered, because its gain differs from an earlier pass's by less
than the renderer can show, so its audio and measurement are that pass's. `pass_log`
has one entry per pass, in order: the `gain_db` it applied, its measured
`integrated_lufs` and `true_peak_dbtp`, and `render`, which is `synthesized`,
`replayed` or `repeated` (with `same_as`, the number of the pass it repeats).
The audio and every other number are the same as when each pass synthesizes
the song. With the environment variable `CICADA_RENDER_NO_REUSE=1` every pass
does: `syntheses` equals `passes` and nothing is replayed or repeated. Use it
to check whether reuse caused a difference you see.

For a silent file ending, an output includes `"tail_end_peak_dbfs": null`; otherwise it contains the measured dBFS peak.

<!-- agent-example: render song.cicada -o song.wav --bars 2 --loudness -14 --json -->

```json
{
  "schema": "cicada.render.v1",
  "command": "render",
  "score": "song.cicada",
  "ok": true,
  "from_bar": 1,
  "bars": 2,
  "outputs": [
    {
      "path": "song.wav",
      "role": "mix",
      "sample_rate": 48000,
      "bit_depth": 24,
      "encoding": "pcm",
      "channels": 2,
      "frames": 336000,
      "duration_seconds": 7
    }
  ],
  "loudness": {
    "target_lufs": -14,
    "tolerance_lu": 0.5,
    "true_peak_max_dbtp": -1,
    "integrated_lufs": -13.999999856123383,
    "true_peak_dbtp": -5.974329358809015,
    "applied_gain_db": 10.963850844317331,
    "target_met": true,
    "passes": 2,
    "syntheses": 1,
    "replays": 1,
    "repeats": 0,
    "pass_log": [
      {
        "gain_db": 0,
        "integrated_lufs": -24.96385084431733,
        "true_peak_dbtp": -16.938175787527175,
        "render": "synthesized"
      },
      {
        "gain_db": 10.963850844317331,
        "integrated_lufs": -13.999999856123383,
        "true_peak_dbtp": -5.974329358809015,
        "render": "replayed"
      }
    ],
    "gain_stage": "master_input"
  }
}
```

`--jobs` lets a render synthesize tracks on several lanes at once. Without it
the render is serial, as it is for every library caller that leaves
`render.Options.Jobs` at zero; `--jobs auto` picks the smaller of 4 and half
the CPUs (at least 1), and `--jobs N` is honoured up to the number of CPUs.
Every value writes the same bytes: lanes only synthesize each track's own
signal between notes and other control changes, and the tracks are always
mixed in track order, so an agent can choose `--jobs` for speed alone. The
document says what the render chose and what happened:

- `jobs`: the most lanes allowed, after the CPU cap; `jobs_auto` is true when
  `--jobs auto` chose it.
- `lanes_requested`: the lanes asked for, before the CPU and track caps (the
  `--jobs` count, the automatic choice, or 1 for serial).
- `lanes`: the lanes the render set up, `jobs` capped at the song's tracks.
- `lanes_peak`: the most lanes that rendered one segment at once. A segment is
  a run of frames between control changes; one with too little work runs on
  fewer lanes. The renders of one cicada process share `GOMAXPROCS` − 1 worker
  lanes, and each render's own goroutine works as one more lane. Other
  processes are not counted, so give each of several concurrent `cicada`
  processes a smaller `--jobs`.
- `segments` and `parallel_segments`: the segments offered to the lanes and
  those that ran on two or more.
- `serial_reason`, present when no segment ran on two or more lanes:

<!-- render-serial-reasons -->
- `jobs`: the job count is 1: no `--jobs`, `--jobs 1`, or `--jobs auto` on a machine with three CPUs or fewer.
- `one_track`: the song has one track; lanes split tracks.
- `graph_lfo`: a graph LFO shares the scheduled renderer's serial frame clock.
- `track_external_sidechain` indicates that a track needs another track’s signal in order.
- `pre_align_bus_send` indicates that a send taps audio before track alignment.
- `parallel_disabled` indicates a build without parallel rendering.
- `replay`: the render replayed a stored mix and synthesized nothing.
- `no_processor`: lanes were set up but no processor was free for them.
- `light`: every segment had too little work to pay for waking a lane.
<!-- /render-serial-reasons -->

With a loudness target or `--normalize`, the counts describe the render that
synthesized the song, not the passes that replayed it.

<!-- agent-example: render song.cicada -o song-serial.wav --bars 2 --json -->

```json
{
  "schema": "cicada.render.v1",
  "command": "render",
  "score": "song.cicada",
  "ok": true,
  "jobs": 1,
  "lanes_requested": 1,
  "lanes": 1,
  "lanes_peak": 1,
  "parallel_segments": 0,
  "serial_reason": "jobs",
  "outputs": [
    {
      "path": "song-serial.wav",
      "role": "mix"
    }
  ]
}
```

<!-- agent-example: render song.cicada -o song-two-lanes.wav --bars 2 --jobs 2 --json -->

```json
{
  "schema": "cicada.render.v1",
  "command": "render",
  "score": "song.cicada",
  "ok": true,
  "from_bar": 1,
  "bars": 2,
  "jobs": 2,
  "lanes_requested": 2,
  "lanes": 2,
  "outputs": [
    {
      "path": "song-two-lanes.wav",
      "role": "mix",
      "frames": 336000
    }
  ]
}
```

A lane count above 1 is a request, not a promise: this two-track song is
light, so a given machine may run it with `lanes_peak` 1 and `serial_reason`
`light`.

A render that fails carries `error`, with a stable `code`, the `message` the
command prints and, when the documentation gives a fix for that cause, a
`remedy`. The codes are:

<!-- render-error-codes -->
- `usage`: the arguments are wrong.
- `flag_out_of_range`: a flag value is outside the range the command takes;
  `flag`, `value`, `bound` (`maximum` or `minimum`) and `limit` name it, as
  in `--tail 61s` against the `60s` maximum. It also covers `--bits` and
  `--rate`; for a value between the allowed ones, `bound` is absent. It also
  covers `--bits 32` with a `.flac` output (`limit` 24) and `--meta`: `flag` is
  `--meta <key>` and `value` the refused text, or, for an unknown key, `flag`
  is `--meta` and `value` the key. Exit status 2, as for `usage`.
- `unsupported_output_format`: `render -o` names a file that ends in neither
  `.wav` nor `.flac`; `error.value` is the extension and `error.limit` is
  `.wav, .flac`. Exit status 2.
- `unreadable_score`: the score cannot be read.
- `invalid_score`: the score has errors; `diagnostics` lists them.
- `export_settings`: the `--export` profile is unknown or cannot be applied.
- `output_exists`: the stems folder already exists.
- `output_not_writable`: the folder of the `-o` WAV is missing and cannot be
  created; `path` names that folder, in the form the document's other paths
  use. A missing folder that can be created is created, as by every command
  that writes to `-o`.
- `sampler_memory`: the sampler packs exceed the resident PCM cap.
- `unknown_track`: `stems --tracks` names a track the score does not have; `valid_tracks` lists the score's tracks.
- `no_live_block`: `--macro` or `--state` was passed for a score without a `live` block.
- `unknown_macro`: `--macro` names a macro the score's `live` block does not declare.
- `unknown_state`: `--state` names a state the score's `live` block does not declare.
- `macro_out_of_range`: `--macro` value is outside 0 to 1.
- `state_requires_scenes`: `--state` was passed for a score that uses an `arrange` block instead of scenes.
- `render_failed`: another render or write error; the message says which.
- `true_peak_and_dc_unmet`: no pass met the true-peak ceiling and the DC limit.
- `loudness_unmeasurable`: the render has no measurable loudness.
- `true_peak_over_ceiling`: the render ended above its true-peak ceiling, so no file was written and `outputs` is empty.
- `limiter_reduction_over_maximum`: the master chain's last limiter would reduce more than 6 dB.
- `loudness_shortfall_at_limiter_maximum`: the target needs more than the 6 dB maximum of the master chain's last limiter.
- `loudness_shortfall_at_input_gain_cap`: the target needs more than +12 dB of gain into the master chain's last limiter; the message names track and master levels (the master is limited to +6 dB), and a lower target.
- `loudness_shortfall_at_true_peak_ceiling`: the gain stops at the true-peak ceiling: without a master limiter at the best pass, or, with one, a louder pass went over the ceiling while still too quiet.
- `loudness_shortfall_at_gain_maximum`: without a master limiter, the gain reached its maximum and the mix is still too quiet. The maximum is +24 dB minus any positive master level.
- `loudness_target_missed_at_pass_limit`: the search used all six passes before it came within the tolerance; the message names the nearest louder pass that broke a limit, if one did.
- `loudness_target_missed`: the best pass is outside the tolerance and none of the limits above stopped the search; the search's rules do not produce it today.
- `internal_error`: the command panicked; the exit status is 1 and no file is promised.
<!-- /render-error-codes -->

After a shortfall the best pass is still written and listed in `outputs`.
A shortfall that names a limit gives it in `limit` as well, as a value with its
unit: `6dB` for the last limiter's maximum reduction, `+12dB` for the gain cap
into it, `+24dB` for the maximum export gain without a limiter, the export's
ceiling in `dBTP` for the true-peak ceiling, and `6` for the passes.

`remedy` has a `summary`, the `file` to change, the file's `revision` when the
render read it (the form `cicada apply` uses), and the `score_text` to put in
it: when `replaces` is set, `score_text` replaces that text, which occurs
exactly once in the file at that revision (the declaration it changes);
otherwise it goes at the end of the file. The remedy holds only while the file
is at `revision`: after any other change, render again. `intents`,
when present, makes the same change through `cicada apply`; it is absent when
no intent can. Today only `loudness_shortfall_at_true_peak_ceiling` has a
remedy: a limiter at the export's true-peak ceiling as the last master
insert. Its `intents` hold the `addeffect` intent that adds that limiter; put
them in an envelope with the remedy's `revision` and run `cicada apply
<score> <envelope> --write`. `score_text` describes the same change as text.
In an edition-1 score the intent carries `confirmupgrade`, because a mixer
write upgrades the score to edition 2, and `summary` says so; `score_text`
keeps edition 1. When the master chain already holds 16 inserts, the most it
takes, the remedy has neither `score_text` nor `intents`: `summary` says to
remove a master insert first.

This score has no master limiter, so its export to −9 LUFS stops at the
true-peak ceiling:

<!-- agent-example-file: loud.cicada -->

```cicada
cicada 2
tempo 138
key a minor
seed 4242
track bass acid { cutoff = 620Hz reso = 0.62 envmod = 0.7 decay = 380ms accent = 0.8 drive = 0.25 filter = diode }
track drums drums { bd_tune = 55Hz bd_decay = 400ms ch_decay = 60ms }
pattern bass-a { 1^ . 1~ 5 . 1 7, . | 1^ . 1'~ 1 5^ 3 1 . }
pattern beat-a drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
}
scene main { bass = bass-a drums = beat-a }
song { main*4 }
fx tone eq { type = highpass frequency = 25Hz q = 0.707 }
master { level = 6dB insert = tone }
export loud { loudness = -9LUFS true_peak = -1dBTP normalize = off }
```

<!-- agent-example: render loud.cicada -o loud.wav --bars 4 --export loud --json exit=1 -->

```json
{
  "schema": "cicada.render.v1",
  "command": "render",
  "score": "loud.cicada",
  "ok": false,
  "outputs": [
    {
      "path": "loud.wav",
      "frames": 477914
    }
  ],
  "loudness": {
    "target_lufs": -9,
    "integrated_lufs": -10.862548607135627,
    "true_peak_dbtp": -1.050000030698375,
    "target_met": false,
    "gain_stage": "post_chain"
  },
  "error": {
    "code": "loudness_shortfall_at_true_peak_ceiling",
    "message": "loudness target shortfall 1.86 LU: achieved -10.86 LUFS at true-peak ceiling -1.05 dBTP (target -9.00 LUFS)",
    "limit": "-1dBTP",
    "remedy": {
      "summary": "add a limiter with ceiling = -1dBTP, the export's true-peak ceiling, as the last master insert, so the gain goes in ahead of it and it holds that ceiling (docs/audio/mix-chain.md, Export loudness targets): cicada apply with an addeffect intent (effectkind limiter, inserton master, settings ceiling), or the same in the score text",
      "file": "loud.cicada",
      "revision": "9a1336e210d4e6fddfde19678baf455fd45a31dbb38177789e133de2ac384d5f",
      "replaces": "master { level = 6dB insert = tone }",
      "score_text": "fx ceiling limiter { ceiling = -1dBTP }\nmaster { level = 6dB insert = tone -> ceiling }",
      "intents": [
        {
          "effectkind": "limiter",
          "inserton": "master",
          "kind": "addeffect",
          "name": "ceiling",
          "settings": {
            "ceiling": "-1dBTP"
          }
        }
      ]
    }
  }
}
```

The remedy is the one [the mix chain](../audio/mix-chain.md#export-loudness-targets)
describes. With its `score_text` in place of the master declaration, the same
export meets its target:

<!-- agent-example-file: loud-limited.cicada -->

```cicada
cicada 2
tempo 138
key a minor
seed 4242
track bass acid { cutoff = 620Hz reso = 0.62 envmod = 0.7 decay = 380ms accent = 0.8 drive = 0.25 filter = diode }
track drums drums { bd_tune = 55Hz bd_decay = 400ms ch_decay = 60ms }
pattern bass-a { 1^ . 1~ 5 . 1 7, . | 1^ . 1'~ 1 5^ 3 1 . }
pattern beat-a drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
}
scene main { bass = bass-a drums = beat-a }
song { main*4 }
fx tone eq { type = highpass frequency = 25Hz q = 0.707 }
fx ceiling limiter { ceiling = -1dBTP }
master { level = 6dB insert = tone -> ceiling }
export loud { loudness = -9LUFS true_peak = -1dBTP normalize = off }
```

<!-- agent-example: render loud-limited.cicada -o loud.wav --bars 4 --export loud --json -->

```json
{
  "schema": "cicada.render.v1",
  "command": "render",
  "score": "loud-limited.cicada",
  "ok": true,
  "outputs": [
    {
      "path": "loud.wav"
    }
  ],
  "loudness": {
    "target_lufs": -9,
    "integrated_lufs": -9.292844705303455,
    "true_peak_dbtp": -1.7798955682713633,
    "applied_gain_db": 7.778148313688162,
    "target_met": true,
    "gain_stage": "before_last_limiter",
    "master_limiter_reduction_db": 3.3088424114728503,
    "last_limiter_reduction_db": 3.3088424114728503
  }
}
```

## plugin --json

The [plugin commands](exporting.md#freeze-a-clap-or-vst3-plugin)
return `cicada.plugin.v1`. Read `error.code` and `error.message` on failure.

1. `plugin list --json` returns installed files in `plugins`. Each entry
   includes `format` (`clap`, `vst3` or `au`), binary `path`, optional `bundle`,
   `sha256` and `size` in bytes. An absent list means no matches.
2. `plugin inspect PATH --json` runs the trusted plugin in a worker.
   Choose a class by `descriptors[].id` and `features` (`instrument` or
   `audio-effect`). Pass `--id` to inspect a single class. Use numeric
   parameter IDs, skip read-only controls and respect `min` and `max`.
   On macOS, [Audio Unit IDs](exporting.md#play-an-audio-unit-on-macos) may contain spaces. Keep them intact.
3. `plugin freeze SCORE --track TRACK --plugin PATH --json` writes the
   audio and reports `format`, `plugin_id`, `plugin_sha256`, `wav`, `wav_sha256`,
   `frames`, `rate`, `metadata_file` and any saved `state`. Use `--effect` for
   a stem, or omit it for notes. Inspect `diff` before applying a change.
4. `plugin unfreeze SCORE --track TRACK --json` takes the original track ID.
   Both score commands require `--write` to change the score. Check
   `score_written` before reporting a saved edit.
5. Repeat `--insert PATH` in signal order, up to eight times. Each following
   `--id`, `--param`, `--automate` or `--state` belongs to that insert. The ordered
   `inserts` array records each processed instance's plugin ID, binary hash,
   overrides, latency and optional saved state. Top-level `latency_frames`
   is the total. Alternatively, list local `presets` with
   `plugin presets --json` and freeze with `--preset NAME` in place of the
   plugin flags.
6. Use `--automate 'Cutoff=0:0.2,4:0.8'` for a ramp or
   `--automate 'Mix=hold@0:0,2:0.5'` for a step. Each stage's
   `automation` array reports the resolved numeric `param_id`, `curve`
   and `points` with `beat` and `value`. See [plugin automation](exporting.md#automate-a-plugin-parameter).

Studio's `GET /api/plugins` and successful `POST /api/plugins/preview`
responses use `cicada.plugin.preview.v1`. Only inspect and load trusted
local binaries. For example, to add a reverb to a live bass preview, send

```json
{"action":"add_insert","track":"bass","plugin":"/usr/lib/vst3/MVerb.vst3","slot_generation":1}
```

Read `slot_generation` from `live_slots[track].generation`. Set `id` for
a bundle with several plugins. Use the returned `inserts[].insert_id`
to target `set_param` (`param_id`, `value`), `bypass` (`bypass` boolean),
`move_insert` (`step` of -1 or 1), `restart` or `remove_insert`. IDs stay
with each instance when it moves. For `save_preset` or `load_preset`,
send `track` and the local `preset` name. Re-read the generation and
insert IDs after loading. A failed load preserves the previous preview.

To edit one lane on the instrument or first effect, send this request
with the current `slot_generation` and numeric parameter ID.

```json
{"action":"set_automation","track":"bass","slot_generation":1,"param_id":2084,"curve":"linear","points":[{"beat":0,"value":0.2},{"beat":4,"value":0.9}]}
```

For an insert, include its `insert_id`. Choose `linear` or `hold`. Send
`clear_automation` with the same track, generation, parameter and optional
insert ID to restore the manual value. Inspect `automation` on the target
instance after either edit. An invalid curve leaves the previous one in
place. Save a chain preset to keep the automation after preview ends.

## asset add --json

`cicada asset add <file.wav> main.cicada --place --track gtr --at @1.1.1 --json`
reads the file's sample rate, frame count, channel count and SHA-256, so you do
not copy them by hand. Without `--write` it previews the diff; add `--write` to
apply it as one edit that `cicada apply main.cicada --undo --write` with the four write flags reverses.
The file must be inside the project folder, or pass `--copy` to copy it to
`audio/`. `--place` also declares a clip named `<name>-clip` and places it on
the audio track `--track` (created when missing); it needs an edition-2 score
with an arrange block. The document (`cicada.asset-add.v1`) has `ok`,
`written`, `copied`, `asset`, and the nested `apply` document; a refusal sets
`error.code` (`not_wav`, `outside_project`, `destination_exists`, or an apply
stage) and `error.field`. Undo restores the score but leaves a copied file in
`audio/`. The same change is available as the `addasset` intent.

## Clip intents and clip normalize --json

`setclipsettings` also takes `fadeinshape` and `fadeoutshape` (`linear`,
`power`, `smooth`) and `reverse` (true or false); an omitted field keeps the
score's value. `setplacementaudio`
(`{"kind":"setplacementaudio","entity":"placement:take","gaindb":-3,"offset":480}`)
sets a placement's gain (-60 to +24 dB, added to the clip's gain) and offset
(source frames skipped at the start of playback, which for a reversed clip is
the end of its region); a field you omit
stays, and 0 removes it. It refuses a pattern placement (`not_audio_placement`),
an out-of-range value (`value_out_of_range`) and an offset inside the clip's
fade-in (`offset_in_fade_in`). `splitclip` cuts an audio placement at any tick:
the right half gets an `offset` that continues the audio where the left half
ends, and keeps the gain. The halves are continuous to within one source frame
but not bit-identical to the unsplit placement, so the cut is not
render-checked; a cut inside the fade-in or after the audio ends is refused
(`clip_boundary`). `normalizeclip`
(`{"kind":"normalizeclip","entity":"clip:vocal-a","mode":"truepeak","target":-1,"measured":-7.42}`)
writes the clip gain `target - measured`; the caller measures.

`cicada clip normalize <score> <clip> (--true-peak T | --lufs T) [--write]
--json` measures the clip's region and applies `normalizeclip` as one
revision-checked edit. It prints `cicada.clipnormalize.v1`: `ok`, `written`,
`clip`, `mode`, `target`, `measured`, `gain_db`, `revision`, `revision_before`,
`diff` and `error`, and `unchanged` true when the clip's gain already equals
the target, so nothing was written. Its error codes are `usage` (exit 2), and `read`,
`invalid_score`, `unknown_clip`, `unknown_asset`, a measure code,
`region_too_short`, `silent_region` and the apply codes such as
`intent_refused` and `revision_mismatch` (exit 1).

### Warp a clip without rewriting its audio

Run `cicada clip transients main.cicada loop --grid 1/8 --strength 75 --json`.
The `cicada.transients.v1` reply gives the trimmed region length, playback
length, sample rate and `hits` in playback order. `placement_count` tells
you how many arrangement placements reference this clip. Both analysis
interfaces return the revisions and `generation` even when the clip is
already on the grid. Each hit reports `source`,
`current` and proposed `target` frames. `pinned` preserves an existing marker.
`skipped` means the grid point would violate a timing or marker limit. The
hit still follows the line between nearby markers. Positions start at zero
after trimming and reversal. Without a placement, the grid starts there
using the initial tempo. Each bar starts a new grid, including in odd meters.
Use `1/1` through `1/64`, or add `t` for triplets and `.` for dotted values
from `1/2` through `1/32`. For example, `--grid 1/8t` snaps to eighth-note triplets.

If `request` is present, save that object as `edit.json`. Preview it with
`cicada apply main.cicada edit.json --json`, then repeat with `--write`.
No request means no timing change was proposed. Analysis never
writes the score. Studio exposes the same analysis plus waveform peaks at
`GET /api/clip/transients?clip=loop&grid=1%2F8&strength=75`.
Add `&detail=1` for a denser waveform of up to 131072 peaks. The timing
and proposed edits stay the same. For display alone, `&overview=1` returns
`cicada.clip_overview.v1` with `attack_frames`, the map, revisions, group
choices and `envelope` (one character per peak, ASCII 48 to 85).

Add `--placement take` to snap against the arrangement where `take` plays.
This uses its offset and the song's tempo steps. Add `--independent` to
give just `take` a copy of the clip settings. Both clips use the same
recording. Without that flag, saving a warp changes every use of the clip.
The Studio query takes `placement=take&independent=true`. Hits outside that
placement report `outside` and do not add pins. Each `cuts` entry
gives an `at_tick` and its `lead_frames` before the attack. The optional
`split_request` lists `splitclip` edits from last to first. Keep that order
to cut the saved timing in one pass with one Undo. Cuts skip fades.
Choose either request. Analyze again after a write.

To cut a saved group, add `--split-group` with `--placement`
(`split_group=true` in Studio or MCP). Check `split_placements` before
applying. Each `splitclip` has `"linked":true` and cuts all listed
placements at one tick. Every other clip needs one match with the same
start and offset. Only cuts outside all fades qualify.

To fit a duration, use `--beats 2.5` in place of `--grid` and `--strength`.
One beat is a quarter note. With `--placement`, counting starts at the
placement start and the offset is added back to `proposed_frames`. A fit
scales the whole map, including existing pins. Hits report `scaled`.
The reply can include a request even for audio with no detected attacks.
The equivalent Studio query is `?clip=loop&placement=take&beats=2.5`.

The read-only MCP tool `clip_timing` accepts `score`, `clip` and optional
`placement`, `grid`, `strength` or `beats`. For example, run
`cicada mcp --call clip_timing '{"score":"main.cicada","clip":"loop","beats":2.5}'`.
For one placement, include `"placement":"take","independent":true`.
The `cicada.clip_timing.v1` reply lists up to 256 hits. Pass `next` as
`offset` for the next page. Copy `intents` to preview the whole warp,
or use `split_intents` for just this page of attacks. Call `apply` with
the score, chosen intents, returned revisions and generation and a fresh
request ID. Set `write` to true only after preview. For an open session,
send those intents to `studio_propose` and `studio_apply` with matching
Studio revisions.

To set timing directly, pass one `warpclip` intent in a checked envelope.

```json
{"kind":"warpclip","entity":"clip:loop","map":"11800:12000,48000:60000"}
```

This moves frame 11800 to 12000 and stretches the 48000-frame region to
60000 frames. Both coordinates must increase by at least one frame per
marker. The playback end can reach 1073741824 frames. Omit interior
pairs for a uniform stretch. To copy the clip settings and change only
one placement, replace `"entity":"clip:loop"` with `"entity":"placement:take"`.
Recheck the placement's clip name after writing. Use `"map":"off"` to reset. Gain, fades and
placement offsets survive the edit. Offsets and fades count playback
frames at the source rate. A placement still ends at its own boundary.

For a phase-locked group, start with `clip transients`. Choose other
clips from `linkable` and pass `--link room,overhead`, or use
`"link":["room","overhead"]` with `clip_timing`. With `--placement take
--independent`, choose placement IDs instead. Studio accepts `&link=room`
and returns `aligned` placement choices when inspecting a shared clip
at a placement. `members` lists the selected or saved group, guide first.
All microphones contribute attacks. They share grain positions and keep
their own gain and fades.

In `warpclip`, pass the other clip names in `link`. To change
only aligned placements, target `placement:take` and list the other
placement IDs. Their starts and offsets must match. For example, use
`{"kind":"warpclip","entity":"clip:close","link":["room"],"map":"48000:60000"}`.
The target guides the group. Editing any member changes all linked clips.
`"map":"unlink"` keeps the pins and restores independent alignment, which
can change phase. `"map":"off"` removes the group and its timing.

A score sets `warp_guide = "close"` on 2 to 64 clips, including `close`.
Only `close` declares `warp`. Use the same rate, trimmed frame count and
direction.

Preview audio without writing the score with
`cicada clip preview main.cicada loop --map 11800:12000,48000:60000 -o draft.wav --json`.
Use `--map off` to hear the original and omit `--map` for the saved timing.
Start at a source frame in playback order with `--from-frame N` or at an
exact output frame with `--from-playback-frame N`. The default streams to
the end. Use `--frames N` for at most N output frames. The
`cicada.clip_preview.v1` reply gives `playback_frame`, sample rate and frame
count. Choose a new file. You get dry stereo float WAV before gain, fades
and effects. Files too large for RIFF use RF64.

Preview a saved group from any member. For a new group, use the same
`--link` options as analysis. For placement IDs include both `--placement`
and `--independent`. The selected recording plays by default. Use `--solo room`
to hear another member or `--mix` for their average.

Studio's `POST /api/clip/preview` takes `clip`, `revision`, `source_revision`
and optional `map`, `frames`, `from_frame` or `from_playback_frame`, `link`
(array), `placement`, `independent`, `mix` or `solo`. It returns WAV or
a JSON error. A stale revision returns HTTP 409.

## measure --json and version --json

`cicada measure <file>... [--json] [--lufs T] [--lufs-tolerance 0.5]
[--true-peak-max X] [--burst-max dB] [--mono-loss-max dB] [--preset name]`
measures any PCM 16, 24 or 32-bit, float32 or extensible
WAV and any FLAC at 44,100, 48,000 or 96,000 Hz (mono or stereo), including
files Cicada did not write. With `--json` it prints one `cicada.measure.v1`
document with integrated loudness, loudness range, maximum momentary and
short-term loudness, true and sample peak, RMS, PLR, crest factor, DC per
channel, clipped samples and `silent`. A value that cannot be measured is
null. Another sample rate gives `unsupported_sample_rate`. `--preset` (`streaming`,
`apple`, `ebu-r128`, `atsc-a85` or `cd`) adds that delivery preset's checks;
`--lufs` and `--true-peak-max` override its values; the preset's tolerance
applies even when `--lufs` is given, `--lufs-tolerance` (0 included) overrides
it, and each `integrated_lufs` check carries `tolerance`, the effective
tolerance in LU. The exit status is 0
when every file is measured and every check passes, 1 otherwise, and 2 for a
usage error.

`max_burst_db` and `max_mono_loss_db` give the largest local level rise and
the largest level loss on summing to mono. `burst_at_seconds` and
`mono_loss_at_seconds` give the start of the first 250 ms window with that
value. `burst_rms_dbfs` and `mono_loss_rms_dbfs` report the original level
in each window before any mono conversion. All three fields of a measurement
are null if no window qualifies. The optional
`--burst-max` and `--mono-loss-max` limits accept nonnegative dB values.
An unavailable or excessive value fails the requested check. See
[the measurement windows](exporting.md#find-a-volume-jump-or-a-part-that-disappears-in-mono).

`cicada version [--json]` (also `--version`) prints `cicada <version>
(<revision>) sound revision <n>`. With `--json` it prints `cicada.version.v1`:
`version`, `revision`, `modified`, `go` and `sound_revision`. The sound revision
rises when a fix changes how existing songs sound.

## styles --json

`cicada styles` reads the style and technique cards built into the binary. A
style card states what a style needs (tempo, feel, harmony, drums, bass,
palette, form, mix) and names a starter score; a technique card states when a
production move applies, its settings and the steps to write it, with a
snippet that passes `cicada check`. Every fact carries a `basis`: `sourced`
(with `sources`, a list of keys), `derived` (restated in Cicada's terms from a
named source) or `unsourced`. The document's `sources` list gives each key's
`title` and `url`. Treat an unsourced fact as a starting point, not a rule.

- `cicada styles --json` prints `cicada.styles.v1` with `styles[]` (`id`,
  `name`, `summary`, `tempo_bpm` as `[min, max]`, `tempo_basis`, `mix_target`,
  `native_only`) and `techniques[]` (`id`, `name`, `summary`), both sorted by
  id.
- `cicada styles <id> --json` prints `cicada.styles.v1` with `kind` (`style`
  or `technique`), the whole `card` and `sources` (`key`, `title`, `url`,
  sorted by key). A style's `tempo` marks its range (`basis`, `sources`) and
  its typical tempo (`typical_basis`, `typical_sources`) separately. A
  technique's `snippets[]` carry each snippet's text in `source`. With
  `--starter` the document has `kind` `starter`, the `id` and the starter
  score in `source`; without `--json`, `--starter` prints the score alone,
  ready to save.
- `cicada styles --recall <words> [--kind style|technique] [--limit N]
  --json` prints `cicada.styles.recall.v1`: the cards ranked against free
  text. Each result has `rank`, `kind`, `id`, `name`, `score`, `matched` (the
  query words that matched) and `summary`. The ranker uses whole numbers only,
  so the order is the same on every machine. `ranker` is always `lexical`.

An unknown id fails with `unknown_card`, and the message names the closest
ids when the name is near one. A query with no usable word fails with
`empty_query`, and a bad flag with `usage`. All three exit 2; an error under
`--recall` carries the schema `cicada.styles.recall.v1`.

<!-- agent-example: styles --recall sidechain --kind technique --limit 1 --json -->

```json
{
  "schema": "cicada.styles.recall.v1",
  "ok": true,
  "query": "sidechain",
  "ranker": "lexical",
  "results": [{"rank": 1, "kind": "technique", "id": "sidechain-pump", "name": "Pump a track with the kick"}]
}
```

## theory --json

`cicada theory <score> --json` reads a score as music theory, with no audio
render, and prints one `cicada.theory.v1` document. [Reading a score's
notes](theory.md) says what each fact means; this section lists the fields.
The command prints the report and exits 0, whatever it finds. `--fail-on warn`
(or `info`) exits 3 when a finding of that severity or a louder one exists, and
still prints the whole document. Usage errors and unknown names exit 2; a score
that cannot be read, or has errors, exits 1.

The top-level keys are `schema`, `ok`, `profile`, `options` (every flag as
given), `score` (with `revision`, the SHA-256 of the score file, which an edit
from `--fix-plan` sends), `declared` (the style, timelines, roles, scene keys
and bass in force; each timeline says `flag` or `style`), `meter`, `key` (with
`reading`, the key heard in the notes), `tracks` (role, event count and
register), `rhythms`, `cross_rhythms`, `polymetre`, `chords`, `harmony`,
`progressions`, `lines`, `doublings`, `reasons`, `findings` and `limits`. Every
list is present, and is `[]` when empty. Steps count from 0 in the JSON and
from 1 in the text, as edit labels do. `reasons.by_reason` counts every played
note and hit by its reason, and `limits` says in one sentence each what the
reading did not cover.

A finding has `code`, `severity` (`warn` or `info`), `message`, `where` (`track`,
`pattern`, `lane`, `step`, `steps`, `bar`, `scene`, `written`, `pitch`, `note`
and `occurrences`, with empty fields left out), `source` (`sourced`, `derived`
or `convention`), `source_ref`, `source_url`, `principle` (for the `voices`
rules), `measured`, `unit` and `threshold` (`kind` and `value`; left out when
the finding is a category), and `repairs`. A repair has a `label` and
`intents`, a list of edit intents that `cicada apply` takes, so the first
repair of a finding goes straight into an edit envelope. The reason names are
`chord`, `pedal`, `ostinato`, `chord_tone`, `passing`, `neighbour`,
`anticipation`, `chromatic_passing`, `chromatic_neighbour`, `scale_tone`,
`suspension`, `appoggiatura`, `escape`, `free_scale_tone` and `none` for notes,
and `timeline`, `cell`, `home`, `fill`, `ghost`, `chance`, `pickup`, `none` and
`free` for drum hits.

<!-- agent-example-file: theory.cicada -->

```cicada
cicada 2
tempo 100
key a minor
track keys poly_keys { octave = 3 }
track lead acid { octave = 4 }
pattern pad notes { step = 1/4 gate = 100% [1 3 5] - [6, 1 3] - }
pattern tune { 5 . 4 3 . . 4# . 1 . 7, 1 . . 2 . }
scene a { keys = pad lead = tune }
song { a*2 }
```

<!-- agent-example: theory theory.cicada --json -->

```json
{
  "schema": "cicada.theory.v1",
  "ok": true,
  "profile": "loop",
  "options": {"profile": "loop", "from": 1, "bars": 0},
  "score": {"path": "theory.cicada", "revision": "7e9ebc364c00adfdeca7bf9a9aee0fe968487fd30070171208ea67fef0df154c", "from_bar": 1, "bars_read": 2, "bars_without_chord": 0, "tempo_milli": 100000, "meter": "4/4", "key": "a minor"},
  "declared": {"style": "", "timelines": [], "roles": [], "scene_keys": [], "bass": ""},
  "meter": {"beats": 4, "unit": 4, "bar_ticks": 3840, "beat_ticks": 960},
  "key": {"root": "a", "scale": "minor", "reading": {"key": "a minor", "relation": "same", "in_key_permille": 989}},
  "tracks": [{"id": "keys", "role": "chords", "events": 4, "lowest": 53, "median": 57, "highest": 64}],
  "rhythms": [{"track": "keys", "pattern": "pad", "steps": 4, "step_ticks": 960, "row": "x.x.", "onsets": [0, 2], "class": "pulse", "euclid": {"k": 2, "n": 4, "is": true, "distance": 0, "rotation": 0}, "syncopation": 0}],
  "cross_rhythms": [],
  "polymetre": [],
  "chords": [{"track": "keys", "pattern": "pad", "step": 0, "written": "[1 3 5]", "pitches": [57, 60, 64], "prime": [0, 3, 7], "interval_vector": [0, 0, 1, 1, 1, 0], "huron_milli": 2220, "reading": {"root": 9, "name": "Am", "numeral": "i"}, "in_key": true}],
  "harmony": [{"from_tick": 0, "to_tick": 1920, "bar": 1, "reading": {"name": "Am", "numeral": "i"}, "tracks": ["keys"]}],
  "progressions": [{"track": "keys", "from": {"name": "Am"}, "to": {"name": "F"}, "count": 2, "written_motion": 11, "minimal_motion": 1, "excess": 10, "common_tones": 2, "largest_motion": 4, "connected": true, "planing": false, "tonnetz": {"path": "L", "distance": 1}}],
  "lines": [{"track": "lead", "pattern": "tune", "notes": 8, "steps_permille": 625, "leaps_permille": 375, "largest_leap": 6, "leaps_without_turn": 1, "lowest": 67, "highest": 76, "range": 9, "median": 71}],
  "doublings": [],
  "reasons": {"events": 20, "by_reason": {"chord_tone": 8, "none": 2}, "none": 2},
  "findings": [{"code": "note_outside_key", "severity": "warn", "where": {"track": "lead", "pattern": "tune", "step": 6, "bar": 1, "written": "4#", "note": "d#5", "occurrences": 2}, "source": "convention", "repairs": [{"label": "move it to e5 (chord tone of Am, 1 semitone up)", "intents": [{"kind": "setpitch", "entity": "step:tune/6", "pitch": 76}]}]}],
  "limits": []
}
```

- `cicada theory <score> --fix-plan` prints one edit envelope and nothing else:
  `{"version": 1, "revision": ..., "intents": [...]}`. It holds the first repair
  of each finding that has one, in finding order. An intent on an entity that an
  earlier one edits is left out, and for `voicing_jump` a pattern gets one
  repair only. Save it as `edit.json` and run `cicada apply`.
- `cicada theory --timelines --json` prints `cicada.theory.timelines.v1`: the
  built-in named rhythms, each with `id`, `name`, `steps`, `row`, `onsets`,
  `euclid`, `tradition`, `source`, `source_ref`, `source_url` and `note`.
- `cicada theory --codes --json` prints `cicada.theory.codes.v1`: each finding
  code with `tests`, `severity` for each profile, `threshold`, `unit`, `source`
  and `source_ref`.
- A refusal prints `{"schema": "cicada.theory.v1", "ok": false, "error":
  {"code", "message"}}`. The codes are `usage`, `unreadable_score`,
  `invalid_score`, `unknown_profile`, `unknown_style`, `unknown_timeline`,
  `unknown_track`, `unknown_pattern`, `unknown_scene` and `bad_key`.

## prove --json

`cicada prove <score> --json` states ten guarantees about a score and prints
one `cicada.prove.v1` document. [Proving a score](prove.md) says what each
guarantee means and how it is checked; this section lists the fields. The
document is printed in every case: exit 0 when `proved` is true, 3 when a
guarantee fails (`ok` is still true: the command ran), 1 when the score cannot
be read or the render fails, and 2 on a usage error or an unknown name, with
`ok` false and an `error` object (`code`, `message`, and for `unknown_track`
the score's names in `valid_tracks`). Every error document carries every
top-level key listed next, with empty lists, the ten guarantees (each not
proved, with `checked` 0) and the thresholds in force (the defaults when the
flags could not be read), so a reader never finds a key missing or null.

The top-level keys are `schema`, `ok`, `proved`, `score` (`path`, `revision`,
`key`, `tempo_milli`, `meter`, `from_bar`, `bars_read`), `declared` (the
declarations of `cicada theory`, `unpitched`, the tracks named in
`--unpitched`, and `unmeasured`, those named in `--unmeasured`), `thresholds` (`cents`, `fundamental_floor_db`,
`partial_floor_db`, `share_percent`, `partial_cents`, `tail_ms`, `min_cycles`,
`solo_min_cycles`, `solo_stability_cents`, `period_min_cycles`,
`period_min_harmonics`, `period_min_correlation`, `kick_cents` and `strict`, as in force), `guarantees`, `noted`, `voices`,
`kicks`, `unpitched_by_voice` and `limits`. Every list is present, and is `[]` when empty.

Add `--pitch-detail bass` to inspect one pitched track. This adds
`pitch_detail` with `track` and `notes` to a completed proof. The score,
verdicts and counts stay the same. Each note includes `bar`, `tick`,
`note`, `written_hz` and `method`. Its `sounds_written`, `loudest_is_written`
and `harmonic_partials` each give `pass`, `fail` or a skip reason such as
`short` or `shared`. Check these separately because a note can be measurable
for just one guarantee.

| Method | Evidence |
| --- | --- |
| `spectrum` | A standard window |
| `overlap` | Three agreeing views of a short note's pitch |
| `chord` | `fundamental_hz` tracked directly in three views of a simultaneous chord. `spread_cents` gives the largest difference between the estimates. |
| `period` | `period_hz` from waveform repetition, the weaker half's `correlation`, the count of supporting `harmonics` and the pitch estimates' `spread_cents` |
| `silent` | No sound on an unmuted track. The written pitch fails. |
| `skipped` | The verdicts give the reason. There is no pitch estimate. |

When `piano_residual_db` is present, Cicada resolved at least one shared
verdict by subtracting the other piano keys from the recorded stem.
This is the worst residual level relative to the weakest key in either
half of the window. It must be at most −30 dB. The `method` still
describes how Cicada measured the written pitch.

`loudest_hz` gives the strongest peak when measured. A peak near the
written pitch or an octave of it gives `offset_cents` relative to
`offset_name`. A zero offset means in tune. An absent offset means no
such peak. Use `--from` and `--bars` to limit the proof to a passage.
An unknown or excluded detail track returns `unknown_track`.

To reject gaps, pass `--require-measured bass,kit` or the MCP argument
`"require_measured":["bass","kit"]`. The proof echoes the names in
`declared.require_measured`. Any skipped note or kick on these tracks
sets `proved` to false for that guarantee. The first gap on the track
has a witness with `skip_reason` and `tick`. A skip only increments
`skipped`. The pass rate and `failed` still describe measured events.
The default accepts partial coverage under the rules below. A track
cannot be both required and waived.

`guarantees` holds ten objects in a fixed order: `rhythm.explained`,
`rhythm.order`, `rhythm.reasons`, `melody.key`, `melody.reasons`,
`harmony.rules`, `pitch.sounds_written`, `pitch.loudest_is_written`, `pitch.harmonic_partials` and `pitch.kick_in_key`.
Each has `id`, `kind` (`exact` or `measured`),
`statement`, `proved`, `checked`, `failed`, `skipped`, `skipped_by_reason` (a
count for each reason that occurred, of `silent`, `past_end`, `slide`, `short`, `unstable`,
`unresolved`, `shared`, `no_sound`, `crowded` and `unsettled`, for a measured
guarantee; `checked`, `failed`, `skipped` and the share are counted for each
statement separately, since a note can be `shared` for one; for an exact one the reasons `no_written_step`,
`step_length_unknown`, `free_pattern`, `fx_or_audio_track`, `unwritten_hit`,
`skipped_lane` and `not_read`), `witnesses` (up to 8 of the
failures, earliest first) and `tracks`. For a measured guarantee `tracks` has one
row for each measured track, with `track`, `measured`, `failed`, `skipped`,
`shared`, `share_percent` (passes divided by passes plus fails; null when nothing
was measured), `state` (`measured`, or `not_measured` when no note was judged
for the statement or fewer than a quarter of its judged and shared notes were judged), `proved`, for `pitch.harmonic_partials` `explained_by_ringing`,
and that track's own `witnesses`. The optional `short_windows` counts
measured notes including failures that used the isolated-note check.
Below `min_cycles` (16), an isolated note with `solo_min_cycles` (8)
cycles can use three overlapping spectra. With 3 to fewer than 8 cycles
it needs two supporting harmonics and a repeatable waveform in both
halves (correlation at least 0.995). Those notes appear in `period_windows`,
a subset of `short_windows`. The pitch estimates must agree within
`solo_stability_cents` (5).
Check each row's `skipped_by_reason` when `skipped` is positive. A
`short` note lacked a usable window. An `unstable` note gave conflicting
measurements. Both are excluded from the pass rate. For an exact
guarantee `tracks` is `[]`. A witness has `track`, `message` (one sentence) and, where they apply,
`pattern`, `bar`, `beat` (from 1), `tick`, `step` (from 0), `note`,
`written_hz`, `offset_cents`, `written_vs_loudest_db`, `loudest` and, for
`pitch.loudest_is_written`, `own_loudest` and `written_vs_own_db` (the loudest octave of the written note against it), for
`pitch.harmonic_partials`, `stray`, and for `pitch.kick_in_key` `hz`, `name`,
`cents` and `degree` (1-based in the key, null when the note is not in it). `loudest` and `stray` are partials with
`hz`, `ratio` (to the written frequency), `name`, `cents` (from that note) and
`level_db` (against the loudest partial). `noted` lists the findings of
severity `info` that did not fail, as `code`, `severity` and `count`. `voices`
has one row for each measured track: `notes`, `cents_median`,
`written_vs_loudest_db_median` and `loudest_ratio`. `kicks` has one row for each drum track with kick hits: `track`,
`hits`, `measured`, `hz_median`, `name`, `cents_median` and `degree`.
`unpitched_by_voice` lists each track left out because of its voice, as `track`
and `voice`.

This score has one note outside A minor. The block shows part of the output:

<!-- agent-example: prove theory.cicada --json exit=3 -->

```json
{
  "schema": "cicada.prove.v1",
  "ok": true,
  "proved": false,
  "score": {"path": "theory.cicada", "revision": "7e9ebc364c00adfdeca7bf9a9aee0fe968487fd30070171208ea67fef0df154c", "key": "a minor", "tempo_milli": 100000, "meter": "4/4", "from_bar": 1, "bars_read": 2},
  "declared": {"unpitched": [], "unmeasured": []},
  "thresholds": {"cents": 25, "fundamental_floor_db": -6, "partial_floor_db": -12, "share_percent": 95, "partial_cents": 35, "tail_ms": 1000, "min_cycles": 16, "solo_min_cycles": 8, "solo_stability_cents": 5, "period_min_cycles": 3, "period_min_harmonics": 2, "period_min_correlation": 0.995, "kick_cents": 35, "strict": false},
  "guarantees": [
    {"id": "rhythm.explained", "kind": "exact", "proved": true, "checked": 20, "failed": 0},
    {"id": "rhythm.order", "kind": "exact", "proved": true, "checked": 20, "failed": 0},
    {"id": "rhythm.reasons", "kind": "exact", "proved": true, "checked": 0, "failed": 0},
    {"id": "melody.key", "kind": "exact", "proved": false, "checked": 20, "failed": 2, "skipped": 0, "skipped_by_reason": {},
     "witnesses": [{"track": "lead", "pattern": "tune", "bar": 1, "step": 6, "note": "d#5", "message": "lead, bar 1: note_outside_key: lead/tune step 7 (4#, d#5) in bar 1 is outside a minor, is not a tone of Am and does not move by semitone between two notes of the key"}]}
  ],
  "noted": [],
  "voices": [{"track": "keys", "notes": 12}, {"track": "lead", "notes": 16}],
  "kicks": [],
  "unpitched_by_voice": [],
  "limits": ["It does not measure the pitch of clips, or of drums other than the kick, or of a track named in --unpitched or left out by its voice (unpitched_by_voice); sample instruments are measured."]
}
```

- `cicada prove --unpitched <a,b>` skips the named tracks (effects such as
  risers) in the measured guarantees; the voices of `std/transitions` and the
  percussion models are skipped without it. `--strict` makes a finding of severity
  `info` fail its guarantee. `--cents`, `--fundamental-floor`, `--partial-floor`,
  `--share`, `--partial-cents`, `--tail` and `--kick-cents` set the thresholds.
- A refusal prints `{"schema": "cicada.prove.v1", "ok": false, "proved":
  false, "error": {"code", "message"}, "guarantees": [...]}`.

## gen rhythm --json

`cicada gen rhythm --json` prints one `cicada.gen.rhythm.v1` document: a drum
lane for `k` onsets spread as evenly as whole steps allow over `n` steps
(Bjorklund's algorithm), or for a named timeline (`--timeline <id>`).

<!-- agent-example: gen rhythm --onsets 5 --steps 16 --lane rs --json -->

```json
{
  "schema": "cicada.gen.rhythm.v1",
  "ok": true,
  "name": "E(5,16)",
  "k": 5,
  "n": 16,
  "rotate": 0,
  "lane": "rs",
  "row": "x..x..x..x..x...",
  "grouping": [4, 4, 4, 4],
  "onsets": [0, 3, 6, 9, 12],
  "ioi": [3, 3, 3, 3, 4],
  "necklace": "x..x..x..x..x...",
  "timeline": null
}
```

`row` is the lane to paste after `<lane>: `, and `grouping` lists the group
sizes used to print the text row with spaces. `ioi` lists the steps from each
onset to the next, round the cycle from the first onset. `necklace` is the
rotation of the row that sorts last as text (`x` after `.`). With `--timeline`,
`name` is the id and `timeline` holds `id`, `name`, `basis` (`sourced`,
`relayed` or `derived`), `source` (the source's tag and URL as one string),
`source_ref`, `source_url`, `tradition` and `note`. `--rotate <r>` delays the
row by `r` steps, and `--group <sizes>` sets the group sizes. A refusal prints
`{"schema": "cicada.gen.rhythm.v1", "ok": false, "error": {"code", "message"}}`
and exits 1; the codes are `param`, `unknown_timeline` and `usage`.

## params --json and explain --json

`cicada params --json` lists every sound control Cicada has: those of each
built-in voice, keyboard patch, library patch, sampler and kit lane, of each
effect kind, and of the track, bus and master strips (`cicada.params.v1`).
Each control has:

- `id`, `<owner>.<name>`, such as `fm_bass.op2_level`; `owner` and `name`.
- `type`: `number`, `integer`, `enum`, `toggle` or `name`; `unit`; `min` and
  `max`, which are null when the language sets no range; `default`; `example`,
  a value in source form; `values`, the words it takes.
- `route_min`, `route_max`: the minimum or maximum on a named route when it differs from `min` or `max`, such as `{"bus_music": -40}` (a higher minimum) or `{"bus_music": 20}` (a lower maximum) for a compressor on bus music, or `{"master": 21600}` (a higher maximum) for a master EQ.
- `set_in`: where a score sets it (`track`, `instrument`, `effect`, `sampler`,
  `bus`, `master`, `score`, `pattern`, `scene`, `automation`, `modulation`), and
  `live`, true when it can change while the song plays.
- `meaning`: what it does, in one line.
- `directions`: which way it moves what `cicada audition --json` measures for
  the track when the control rises. `property` is `level`, `brightness`,
  `attack` or `decay` (the track's `rms_dbfs`, `centroid_hz`, `attack_ms` and
  `decay20_ms`); `change` is `up`, `down`, `mixed`, `none` or `unknown`; `basis`
  is `stated` (certain from the signal path, such as an output gain),
  `measured`, or `unknown`. A direction is `unknown` when the probe did not
  exercise the control or fewer than two of its renders were audible, and
  `reason` then says which. A measured direction also gives `at`, the audible
  values among the low, default and high values the probe rendered, and
  `measured`, the property at each, in `unit`. A control with no direction
  has none known.

The measurements come from a probe that renders two bars of a fixed phrase at
each of the three values. They are checked in, so `params` answers at once;
`cicada explain <control> --probe --json` measures again (`cicada.probe.v1`).
The browser demo WebAssembly build includes the catalog; the kernel
WebAssembly build and the UI engine, which have size budgets, do not.

Filters keep part of the list, and combine: `--voice <voice>` one voice or
patch, such as `acid` or `fm_bass`, or one family, such as `fm`;
`--scope <kind>` one owner kind, such as `effect`; and a last argument the
controls whose `id` starts with it. `--index` lists only the owners, with the
`scopes` and `families` the filters take (`cicada.params_index.v1`). A filter
that selects nothing fails with `no_match`; a scope that is not an owner kind
with `usage`. `cicada params` without arguments prints the live-parameter
registry, a JSON array of the paths scenes, automation and modulation reach,
as it always has.

Use `cicada params --scope library_patch --json` to list the factory sounds
and `cicada params --voice felt-tines --json` to read one sound's controls.
The Studio designer uses the same `addpreset` intent as `cicada apply`.
This example blends in a plucked string as the player strikes harder.

```json
{"version": 1, "intents": [
  {"kind": "addpreset", "preset": "felt-tines", "instrument": "night",
   "track": "night-keys", "params": {"attack": 9},
   "layer": {"preset": "wire-harp", "params": {"release": 540},
             "soft": 0.1, "hard": 0.7}}
]}
```

Each optional `params` object sets numeric defaults in that sound's units
(both times above use milliseconds). Omit `layer` for one sound. With two
sounds, the first sets the octave and voice mode. `soft` and `hard` are the
second sound's share at the ends of the velocity range. Each runs from 0 to
1 and defaults to 0.5. The result is a regular instrument declaration with
`soft_mix` and `hard_mix` first for live control, then the two sets of
controls prefixed with `a_` and `b_`. The track and instrument share one Undo.

For a sound map, set `params` to `{"blend_x": 0.5, "blend_y": 0.5}` to
start in the center. Both coordinates run from 0 to 1. X increases to
the right and Y increases upward. The four corners of each preset are
listed below. [Automating a map](studio.md#blend-four-tones-in-one-voice)
uses the same controls.

| Preset | (0, 0) | (1, 0) | (0, 1) | (1, 1) |
| --- | --- | --- | --- | --- |
| `canopy` | Rosewood | Bamboo | Gourd | Porcelain |
| `circuit` | Suitcase | Clav | Tine | Drawbar |
| `harbour` | Flute | Ocarina | Clarinet | Double reed |
| `frost` | Celesta | Crotale | Chime | Glass |
| `orbit` | Hollow | Brass | Organ | Laser |
| `undertone` | Sub | Electric | Upright | Growl |
| `loom` | Cellos | Fiddle | Flautando | At bridge |
| `ember` | Harp | Mandolin | Koto | Twelve-string |

`cicada explain <owner>.<name> --json` gives one control and its owner, and
`cicada explain <owner> --json` an owner and its controls (`cicada.explain.v1`,
with `kind` `control` or `owner`). When a name is also a language construct
or field, the construct's response has a `catalog` field that holds the
control's or owner's response without its `schema`.
`cicada explain track:<track> <score> --json`
gives what one track takes (`kind` `track`): the controls of its voice and of
its mixer strip, each with its current `value`, `value_source` (`track`,
`preset`, `instrument` or `default`) and `overridden`, true when the track block sets it.

`setparam` takes every control that `explain track:` lists for the track, as
`param:<track>.<name>`. A value outside the range is refused with reason
`value_out_of_range`, and `range` names the control, the value given, `min`,
`max` and `unit`.

The acid bass's cutoff, with what the probe measured: raising it from 300Hz
to 1200Hz moves the bass's brightness from 1741Hz to 3456Hz and leaves its
level where it was.

<!-- agent-example: params --json --voice acid acid.cutoff -->

```json
{
  "schema": "cicada.params.v1",
  "filter": {"voice": "acid", "control": "acid.cutoff"},
  "counts": {"owners": 1, "controls": 1, "directions": {"stated": 0, "measured": 1, "unknown": 0}},
  "owners": [{"name": "acid", "kind": "voice", "controls": 21}],
  "controls": [
    {
      "id": "acid.cutoff",
      "type": "number",
      "unit": "Hz",
      "min": 20,
      "max": 8000,
      "default": 600,
      "example": "600Hz",
      "set_in": ["track", "scene", "automation", "modulation"],
      "live": true,
      "meaning": "resting cutoff frequency of the filter, before the envelope opens it",
      "directions": [
        {"property": "level", "change": "none", "basis": "measured", "at": [300, 600, 1200], "measured": [-47.5, -47.6, -47.6], "unit": "dB"},
        {"property": "brightness", "change": "up", "basis": "measured", "at": [300, 600, 1200], "measured": [1741, 2547, 3456], "unit": "Hz"}
      ]
    }
  ]
}
```

What the bass track of the example score takes, after the edit above set its
cutoff (the list goes on with the rest of the acid's controls and the mixer
strip's):

<!-- agent-example: explain track:bass song.cicada --json -->

```json
{
  "schema": "cicada.explain.v1",
  "kind": "track",
  "score": "song.cicada",
  "track": {
    "track": "bass",
    "kind": "acid",
    "owner": "acid",
    "owner_kind": "voice",
    "controls": [
      {"id": "acid.tune"},
      {"id": "acid.fine"},
      {"id": "acid.wave"},
      {"id": "acid.pw"},
      {"id": "acid.detune"},
      {"id": "acid.sub"},
      {"id": "acid.cutoff", "value": 900, "written": "900Hz", "value_source": "track", "overridden": true}
    ]
  }
}
```

A cutoff above the range is refused with the range as data:

<!-- agent-example-file: too-bright.json -->

```json
{"version": 1, "intents": [
  {"kind": "setparam", "entity": "param:bass.cutoff", "value": "12kHz"}
]}
```

<!-- agent-example: apply song.cicada too-bright.json --json exit=1 -->

```json
{
  "schema": "cicada.apply.v1",
  "score": "song.cicada",
  "ok": false,
  "written": false,
  "published": false,
  "history_recorded": false,
  "log_appended": false,
  "dry_run": false,
  "changed": false,
  "intents": [{"index": 0, "kind": "setparam"}],
  "diff": "",
  "error": {
    "code": "intent_refused",
    "message": "cutoff 12kHz is above the maximum 8000Hz (range 20Hz to 8000Hz)",
    "field": "value",
    "reason": "value_out_of_range",
    "range": {"parameter": "cutoff", "value": "12kHz", "min": 20, "max": 8000, "unit": "Hz"}
  }
}
```

## audition --json

`cicada audition --json` renders a score and reports what it sounds like:
key, chords, levels, loudness per bar and section, band owners and
collisions, where each track sounds, repeats, silences and the highest peaks
split into the stems that make them. [Audition](audition.md) describes every
field. The default document is a summary small enough to read whole;
`--detail` adds the per-bar and per-beat detail. Pass `--against <ref.wav>` to
compare the rendered mix's integrated loudness, true peak, loudness range,
7-band spectral tilt, centroid, and stereo width against any 16/24/32-bit PCM or
float32 reference WAV (added under `reference`). A track whose
every output path ends at a muted group bus (a track that only keys a
compressor) has `tracks[].key_only: true`; the field is omitted when false, and
that track has no share of the mix, no band ownership and no masking verdict.
`advice[]` is always present
and lists what the measures suggest changing: each entry has `code`,
`severity` (`info` or `warn`), `message` and `source` (`sourced`, `derived` or
`convention`), and may have `measured`, `unit`, `threshold` (`kind`, `value`),
`where` (`track`, `bar`, `section`), `source_ref`, `source_url` and
`technique`. Advice never changes the exit code. `loudness` also carries
`plr_db` and `crest_factor_db`; `stereo_mix` (`low_side_vs_mid_db`,
`side_vs_mid_lu`) and `key_reading` (`written`, `heard`, `relation`, `agrees`)
appear when they can be measured. `--target` takes a genre target or a
style id from `cicada styles`, which stands for that style's mix target; the
report then has `target_style` (`style`, `mix_target`, and `fit`, `close` or
`loose`). A style without a mix target fails with `style_without_target` and
lists the genre targets. An unknown `--tracks` name
fails with `unknown_track` and `valid_tracks`; an unreadable or invalid
`--against` file fails with `invalid_reference`; an empty or repeated track name
fails with `usage`.

This example reads the page's score after the edit above. The rules the
report applies are in `bands` and `activity`, so a client need not hard-code
them:

<!-- agent-example: audition song.cicada --bars 2 --json -->

```json
{
  "schema": "cicada.audition.v1",
  "format": "cicada.audition/1",
  "title": "Agent example",
  "sample_rate": 48000,
  "score": {"bars": 2},
  "heard_key": [],
  "full_mix_key": [],
  "audibility_db": -20.7,
  "masked_bars": 2,
  "bars": [{"bar": 1}],
  "loudness": {"loudest_section": "main", "loudest_section_index": 0},
  "bands": {
    "names": ["sub", "low", "bass", "low_mid", "mid", "presence", "air"],
    "edges_hz": [20, 40, 80, 160, 400, 1600, 5000, 20000],
    "collision_share_pct": 25,
    "quiet_below_band_db": 30,
    "quiet_below_span_db": 30,
    "quiet_below_range_db": 40
  },
  "activity": {
    "sounding_below_peak_db": 30,
    "tail_grace_s": 0.5,
    "silence_below_dbfs": -60,
    "silence_min_s": 0.25,
    "silences": []
  },
  "tracks": [{"id": "bass", "sounding_spans": [{"from_bar": 1, "to_bar": 2}]}],
  "sections": [{"name": "main", "band_owners": [null, "drums"]}],
  "harmony_mismatches": 2,
  "track_measures": "in_mix",
  "peaks": [{"rank": 1, "pre_master_parts": [{"id": "drums", "kind": "track"}]}],
  "advice": []
}
```

## Sound desk and master check

From the source checkout, run the production tool with one of these commands.

```sh
go run ./cmd/cicada-production -list
go run ./cmd/cicada-production -preset blank -share
go run ./cmd/cicada-production -preset glass-taxi -zip glass.zip
go run ./cmd/cicada-production -preset motor-glass -borrow glass.zip -part rack
go run ./cmd/cicada-production -preset redline -wav lead.wav
go run ./cmd/cicada-production -patch patch.json -wav edited.wav
go run ./cmd/cicada-production -check mix.wav -target -14 -ceiling -1
go run ./cmd/cicada-production -check mix.wav -reference ref.wav
go run ./cmd/cicada-production -patch glass.zip -mode rack -track keys -prefix dusk
```

The output uses `cicada.production.v1`. Check `ok` before reading `kind`.
Errors return `ok: false`, an `error` message and a nonzero exit status.
The tool creates new files only. Use one output flag per invocation.

- `list` returns `presets`, `instruments` and the ordered insert names in
  `chains`. Each preset has an audition phrase. To borrow one, copy its
  `notes` into another patch. For mono instruments, keep one note at a time.
- `patch` returns `patch` and the score text in `score`. With an output flag
  it adds `artifact` with `path`, `sha256` and `bytes`. A ZIP contains
  `main.cicada`, `cicada.mod`, `cicada.sum` and `patch.json`.
  Pass the patch object or the ZIP to `-patch`. Only the root `patch.json`
  is read from an archive. The file and decompressed patch are each capped
  at 1 MiB.
- `edit` returns an `edit` envelope for `cicada apply`. Use `-mode new` for
  a new empty track with its sound and mix, `-mode voice` to replace an
  existing instrument or `-mode rack` to append the inserts and sends.
  All three require `-track NAME`. Optionally supply `-prefix NAME` for
  the new declarations. By default the patch leaves out the audition phrase
  and master effects. Pass `-score main.cicada` with `-keepphrase` to include
  editable notes over two bars in the session meter. Use `-keepmaster` with
  `-score` to append the mastering chain.
  Preview the resulting envelope against the same score before writing.
- `check` returns `master` with schema `cicada.mastercheck.v1`. It measures
  stereo PCM at 16, 24 or 32 bits or 32-bit float at 44.1, 48 or 96 kHz.
  `integrated_lufs`, `true_peak_dbtp`, `mono_loss_db` and `safe_gain_db`
  use JSON null when unavailable. Check `lra_stable` before interpreting
  `loudness_range_lu` and inspect `warnings` and `sections` even on success.
  Each `bands` entry has `low_hz`, `high_hz`, `share_percent` and
  `mono_loss_db`. The analysis spans 20 Hz to the lower of 20 kHz and
  45% of the sample rate. With `-reference`, the result also contains
  `reference` and `comparison`. Differences are mix minus reference.
  `trim_a_db` and `trim_b_db` are suggested listening gains for the mix
  and reference. Neither file is changed.

Use `colour` and `motion` from 0 to 1, `attack_ms` from 1 to 2000,
`release_ms` from 10 to 5000, `level_db` from −36 to 0, `pan` from −1 to 1,
and `delay_db` and `plate_db` from −60 (off) to 0. The `dry` chain omits
the inserts and master processing. For a custom rack, set `chain` to
`custom` and supply `inserts` in signal order. Choose one to six distinct
IDs from `-list` → `inserts`. Omit `inserts` on a named factory chain.
Each of 1–64 notes has a zero-based
`step` and a positive `length` in sixteenths within 32 steps, a `midi`
pitch from 0 to 127 and a `velocity` from 1 to 127. Up to four different
pitches may overlap on a polyphonic instrument.

#### Build and exchange editable patches

Start with the `blank` object from `-list` or use `-preset blank`. Edit
the `patch` object in a patch response. For example, with `jq` and the
production binary on your path, add a second oscillator tuned seven cents
above the first.

```sh
cicada-production -preset blank |
  jq '.patch | .synth.sources += [{"wave":"saw","semitones":0,"cents":7,"level":0.24}]' |
  cicada-production -patch - -share -zip duet.zip
```

For `instrument: "synth"`, supply a `synth` object. Omit it on factory
instruments. The patch's four live controls remain `colour` (cutoff),
`motion` (modulation depth), `attack_ms` and `release_ms`.

| Synth field | Values |
| --- | --- |
| `mode` | `poly` or `mono` |
| `sources` | One to three objects. Set `wave` to `sine`, `saw`, `square`, `pulse` or `noise`. Set integer `semitones` from −24 to 24, integer `cents` from −100 to 100 and `level` from 0 to 1. At least one level must be positive. |
| `filter`, `resonance` | `svf`, `ladder`, `bandpass` or `highpass`. Resonance ranges from 0 to 0.85. High pass ignores it. |
| `decay_ms`, `sustain`, `sweep` | 1–3000 whole milliseconds, 0–1 and −3 to 3 octaves of envelope movement |
| `route`, `rate_hz` | `pitch`, `filter` or `volume`, with a rate of 0.05–18 Hz |

For `chain: "rack"`, omit `inserts`. Set `rack` to an ordered array of up
to six objects. Each has a `kind` from `-list` → `stages[].id`, a `values`
object with one number per control ID, and an optional `bypass` boolean.
The catalog supplies units, bounds and defaults. Bit depth is an integer.
Repeated effects are independent. Bypassed stages stay in the file and
take no session slots. With no active inserts the audition skips the
master chain.

Use `-share` to include a self-contained `share_code` in the response.
The optional `author` and `description` fields travel with the patch and
allow 64 and 240 printable characters respectively. Read a code, JSON or
ZIP with `-patch FILE` or `-patch -` for stdin. Use `-borrow FILE` with
`-part voice` or `-part rack` to replace just that component. Rack includes
the two sends. The base patch's identity, level, pan and notes stay intact.

Extract the `edit` field alone for a preview. This example assumes a
track named `keys` and a locally built production tool.

```sh
cicada-production -preset glass-taxi -mode voice -track keys | jq -e .edit > edit.json
cicada apply main.cicada edit.json --json
```

For a write, set `revision` to the preview’s `revision_before`, copy
`source_revision` and `generation` and add a fresh `request_id`. Review any
`voice_params_unsupported` or `voice_changes_sound` refusal before generating
a new plan with `-dropparams` or `-acceptchanges`. Preview that plan against
the reviewed revision before writing. The `settrackvoice` intent can supply
a new instrument in `declaration`. Its graph must be self-contained and
its name must match `voice`. Omit the field for an existing instrument.

The Studio core provides a read-only `POST /api/production/preview`. Supply
`patch`, `target` (with `mode` set to `voice` or `rack`, `track` and optional
`prefix`, `dropparams` and `acceptchanges`), `revision`, `source_revision`,
`generation`, one-based `bar` and `bars` (1–4). A successful response holds
two stereo WAVs in order, saved then proposed. Read `X-Cicada-Monitor` as
JSON (`cicada.monitor.v1`). Split the response at `a_bytes` and verify the
remaining length against `b_bytes`. Apply `trim_a_db` and `trim_b_db` only
for matched listening. A 409 means the project changed or capture is active.

## Game sound banks

Run these commands from the repository root to get the factory recipe
and build a new archive. The exporter refuses to overwrite a file.

```sh
go run ./cmd/cicada-sfx > game.json
go run ./cmd/cicada-sfx -manifest game.json -out game.zip
```

The JSON document has `schema` equal to `cicada.sfx.v1`, integer `takes`
from 1 to 16 and a nonempty `designs` array. Use each family at most once.
For example, this recipe produces four different cleat steps.

```json
{
  "schema": "cicada.sfx.v1",
  "takes": 4,
  "designs": [
    {"family": "cleat", "material": "turf", "seed": 2112,
     "pitch": 0, "length": 100, "texture": 100, "spread": 45}
  ]
}
```

Use `cleat`, `punt`, `pads`, `whistle`, `flag`, `chain`, `horn`, `score` or
`crowd` with `turf`, `leather`, `polymer` or `metal`. All controls are integers.
Seed runs from 1 to 999999, pitch from −12 to 12 semitones, length from
40 to 150 percent, texture from 0 to 200 percent and spread from 0 to
100 percent. A zero spread locks all takes to the same sound.

Read `manifest.json` in the ZIP to repeat an export. Each pair, such as
`cleat/cleat-01.wav` and `cleat/cleat-01.cicada`, contains a 48 kHz,
24-bit stereo render and its score. Crowd exports also include
`vocals/terraces.cicada`, a guide for recording live performers.

In a running Studio session, GET `/media/sfx/v1` takes the same design
fields as query parameters. Choose `format=manifest` for the JSON recipe,
`format=zip&count=4` for a family, `format=terraces` for the vocal template,
or `format=score`, `format=wav` or `format=preview` with `take=1` through
`take=16` for one sound. The default family is cleat. Invalid settings
return HTTP 400. Retry HTTP 503 after a render slot becomes free.

Studio stores sounds kept in the song in `audio/prints`. The WAV’s `cicr`
chunk holds JSON with `schema` set to `cicada.recipe.v1`, `kind` set to
`foley` or `vocoder`, and a `settings` object. Read it with
`audioasset.ReadRecipe`. An owner or editor can also POST a single
`print` file (up to 66 MiB) and the session’s `csrf_token` as multipart
form data to `/media/song-recipe/v1` to download just the settings.

## Vocal sessions

Save the following as `session.json` alongside your three WAV files.
Run `go run ./cmd/cicada-vocals -out chant.wav session.json` from the
repository root. The output must be a new file.

```json
{
  "schema": "cicada.vocals.v1",
  "duration_ms": 6000,
  "seed": 2112,
  "stadium_pct": 72,
  "bank": {
    "fans": [
      {"file": "soft.wav", "root": 60, "velocity": 45},
      {"file": "west.wav", "root": 60, "velocity": 100},
      {"file": "east.wav", "root": 60, "velocity": 100}
    ]
  },
  "cues": [
    {"voice": "fans", "at_ms": 200, "note": 60, "velocity": 45},
    {"voice": "fans", "at_ms": 1800, "note": 61, "velocity": 96,
     "people": 96, "spread_ms": 140, "detune": 220, "pan": 15, "width": 70}
  ]
}
```

The nearest MIDI root wins, then the closest velocity. Equally close takes
rotate in file declaration order. Omit `note` or `velocity` to ignore that
dimension. Zero means unset. Set roots on pitched samples. The combined
transposition must stay within one octave and the stretch ratio within
0.5 to 2.0. Each cue can override the following integer controls.

| Field | Range and meaning |
| --- | --- |
| `at_ms` | Start within the mix, starting at 0 |
| `start_ms`, `end_ms` | Source trim, 0 for the original boundary |
| `cents`, `length_pct` | −600 to 600 cents, 70 to 140 percent of trimmed length |
| `gain_db`, `pan` | −60 to 12 dB, −100 left to 100 right |
| `people`, `width` | 1 to 512 copies, 0 to 100 pan spread |
| `spread_ms`, `detune` | 0 to 1500 ms additional delay, 0 to 400 cents of pitch variation |

Set `pa` to true for a loudspeaker effect. Mix duration is 100–60000 ms.
Use 0–100 for `stadium_pct`. The mixer reduces the overall gain if the
sample peak would exceed 0.8. The seed controls timing, pitch, panning
and dither. Sessions accept up to 128 takes and 256 cues. Use plain WAV
filenames in the session directory. Processing limits also apply to total
decoded frames, stretch work and crowd size over time.

### Vocoder settings

Add a `vocoder` object to any cue in a `cicada.vocals.v1` session.
For example, this cue sings a C minor chord over the first take in the
`fans` bank at the start of the mix.

```json
{
  "voice": "fans", "at_ms": 0,
  "vocoder": {
    "root": 48, "chord": 3, "wave": 2, "mix": 100,
    "attack": 5, "release": 65, "brightness": 50, "clarity": 45
  }
}
```

All settings are integers. Omit the object or set `mix` to 0 for the
original sound. The synth follows the trimmed, pitch-adjusted phrase.
Its root stays independent of the source note. Crowd detuning, pan,
PA processing and room sound follow the vocoder.

| Field | Values |
| --- | --- |
| `root` | MIDI 24–84 (C1–C6) |
| `chord` | 0 single, 1 octave, 2 fifth, 3 minor, 4 major, 5 minor seventh, 6 major seventh |
| `wave` | 0 saw, 1 pulse, 2 ensemble, 3 unpitched noise |
| `attack`, `release` | 1–80 ms and 10–600 ms respectively |
| `mix` | 0–100% processed sound |
| `brightness`, `clarity` | 0–100% tone balance and consonant level |

The mixer allows 25,165,824 vocoder frames per session. Copies of the
same take and pitch share the result within a cue. The portable
[keyboard instrument](studio.md#play-the-vocoder-with-keys) saves this same
`vocoder` object beside `"schema": "cicada.vocoder.v1"` in each patch.

### Change the vocoder during a phrase

Keep the starting `vocoder` on the cue. Add `vocoder_changes` to switch
patches at exact frames without resetting the filters or oscillators.
This example changes the chord one second into a phrase.

```json
{
  "voice": "fans", "at_ms": 0,
  "vocoder": {"root":48,"chord":3,"wave":2,"mix":100,"attack":5,"release":65,"brightness":50,"clarity":45},
  "vocoder_changes": [
    {"frame":48000,"patch":{"root":53,"chord":5,"wave":2,"mix":92,"attack":5,"release":85,"brightness":60,"clarity":50}}
  ]
}
```

Use up to 4,095 changes per cue. Count 48 kHz frames from the start of the
trimmed, pitch-adjusted and stretched phrase, before crowd spread and
detuning. Each frame must be greater than zero, strictly later than the
previous change and inside the remaining mix duration.

The [portable instrument](studio.md#fix-a-chord-without-singing-again)
stores a performance as JSON with `schema` set to
`cicada.vocoder.performance.v1`, `rate` set to 48000, `frames` from 1 to
8,640,000 and an `events` array. The first event has `frame` 0 and its
`patch` becomes the cue's `vocoder`. The remaining events become
`vocoder_changes`. Each event has a complete patch. Performance files
contain no audio and accept up to 1 MiB.

### Render a vocal session in Studio

Studio accepts a CSRF-protected multipart POST to `/media/vocals/v1`
with a `session` JSON text field and repeated `takes` WAV files, up to
64 MiB for the whole request. Owners and editors receive a stereo
48 kHz, 24-bit WAV. Malformed sessions return 400, unavailable files or
unrenderable cues return 422, and occupied render slots return 503.

## Studio layouts

`GET /api/studio-layouts` lists the owner's named layouts. To save one, POST
`version` 1, `name` and a copy of an entry's `layout` to the same service.
Set `code_open` to true and `code_split` to false for full width or true
for split view. Reusing a name requires `"replace":true` or you get 409.
Recall the saved profile setting from **Layouts**.

## Studio history requests

Studio's local HTTP service accepts version-1 intent envelopes at
`POST /api/intents`; see [Editor integration](editors.md) for the workspace
revision and source-revision receipts. A committed `rename` intent targeting a
track is refused with HTTP 422 while the native playback stream exists, audio
capture is active, or browser playback is reported active. Stop the transport
before retrying. Dry runs can still preview the edit. Proposal acceptance uses
the same guard. These service refusals include `"code":"track_identity_busy"`.
The Studio shell's rename action uses its action response's `data.code` for
`retained_take_pending` and `saved_notes_unreadable` refusals.

Every Studio song edit (`POST /api/intents` writes, undo/redo/revert,
the grid and mixer routes, Create Mode commits and `studio_apply` through
the MCP bridge) is a write under the same contract: it carries `request_id`,
`revision`, `source_revision` and `generation`, follows the outcome table
above, and Studio answers with the same codes in its top-level `code`
field (`request_id_conflict` and `recovery_conflict` at HTTP 409) beside
`outcome`, `replayed` and `generation_after` on committed receipts.
Previews and dry runs take none of the four.

`POST /api/undo`, `POST /api/redo`, and `POST /api/history/{id}/revert` take a
JSON object containing the current `request_id`, `revision`,
`source_revision` and `generation`. The optional boolean
`protect_track_identities` defaults to false. When true, a history transition
that removes a track ID is refused with HTTP 422 and
`"code":"retained_take_track_required"`; commit or discard unsaved performances first.
When native playback or capture is active, a transition that both removes and
adds track IDs is refused with HTTP 422 and `"code":"track_identity_busy"`.
Other history edits remain available. The Studio shell sets the flag for
locally held engine work and for retained note checkpoints owned by the current
workspace session. A client must set it when it needs this protection for its
own unsaved work; the service cannot inspect a browser's local drafts. A
checkpoint created by another tab after the workstation checks its store is not
serialized with the history request. Browser AudioWorklet playback is reported
asynchronously in qualification mode, so its start is not covered by the native
transport's commit lock.

## Studio automation recording recovery

`GET /api/automation/recording` returns the retained pass (or `null`) and a
`recovery` object with `state`, `path` and, for a damaged draft, `error` and
the resolving `actions`. `state` is `missing` (no draft), `recovered` (a
valid draft; `recording.state` is `draft`, `prepared`, `invalid` or
`capturing`, and an active pass reports `active`), `invalid` (truncated or
trailing JSON, an unknown field, a bad header or bad point ticks or values)
or `inaccessible` (unreadable). In the last two `recording.state` is
`damaged`, with `recovery`, `recoveryError` and `recoveryPath`; the damaged
bytes are kept exactly, no checkpoint overwrites them, and `start`/`prepare`
is refused with HTTP 409 naming the state, cause and path. Only
`POST /api/automation/recording` with `{"action":"archive-recovery"}`
(renames the draft to `automation-take.damaged-<timestamp>.json` beside it
and replies `archived`) or `{"action":"discard"}` (deletes it) clears the
block, and only when that rename or removal succeeds. Studio's recorder
shows the cause and offers both.

While recording, the current tick stays mutable until the transport
advances (a value repeated at one tick replaces the last point) and only
finalized points are simplified. The tail is finalized on Keep, stop and
loop or seek, so a peak such as `(0,0) (240,0.5) (480,1) (480,0)` survives
restart, Keep and one Undo.

## Studio Create Mode endpoints

The same revision-checked edit loop backs Studio's Create tab through five JSON
endpoints (each write carries the four preconditions above):

- `GET /api/create/starters` lists the curated edition-2 starter songs
  (`id`, `title`, `genre`, `bpm`, `key`, `description`, `tracks`).
- `POST /api/create/starter` takes `{"revision","id","dryRun"}` and replaces
  the score with the named starter via `replacetext` as one Undo step.
- `POST /api/create/shape` takes `{"revision","track","direction","strength","dryRun"}`
  for plain-English directions (`brighter`, `darker`, `punchier`, `softer`,
  `longer`, `tighter`, `louder`, `quieter`) resolved against `internal/controls`
  and applied as bounded `setparam` intents.
- `POST /api/create/progression` takes `{"revision","source_revision","pattern","key","preset","octave","dryRun"}`
  and places a 4-chord scale-locked progression (`dreamy`, `driving`, `lift`,
  `tension`) via `setchord`.
- `POST /api/create/polish` takes `{"revision","dryRun","confirmUpgrade"}`, runs
  `host/scoreaudition`, adds a `-1 dBTP` master limiter if missing, trims peak
  overloads, lifts masked tracks, and commits the fixes as one Undo step.

## The MCP server

`cicada mcp [--root <dir>] [--allow-user-library]` serves the Cicada toolset
and guide resources to an agent host that speaks the Model Context Protocol (MCP).
The host starts it as a subprocess and talks to it on standard input and
output, one JSON-RPC message per line, for example with this entry in the
host's server list:

```text
{"command": "cicada", "args": ["mcp", "--root", "my-song"]}
```

The server answers protocol revision 2026-07-28, which is stateless: each
request carries `_meta` with `io.modelcontextprotocol/protocolVersion` and
`io.modelcontextprotocol/clientCapabilities`, and `server/discover` lists the
versions the server supports. An `initialize` request selects 2025-11-25 or
2025-06-18 instead, for the rest of the stream. Another version is refused with
error -32022, which lists the supported ones.

**Call one tool from the shell**

From the project folder, use `--call` to run a tool once and print its JSON
document. This works with the same tools and project limits as the MCP server.

```sh
cicada mcp --call studio_status
cicada mcp --call studio_transport '{"action":"play"}'
printf '%s\n' '{"action":"stop"}' | cicada mcp --call studio_transport -
```

Pass `--root` and other options before `--call`. The arguments default to
`{}`. Give `-` to read one JSON object of up to 4 MiB from standard input.
Exit 0 means success, 1 means the tool failed, and 2 means the root,
tool name or argument document was invalid. A tool refusal includes
`error.code`. The single call prints the document without a JSON-RPC wrapper.

**Edit the song open in Studio**

1. Start `cicada studio main.cicada` in the song folder. For silent editing,
   add `--audio null`. Run `cicada mcp --root /path/to/song` from the agent
   host on the same machine, under the same user profile.
2. Call `studio_status` with `{}`. Studio finds the project entry or
   `main.cicada`. For another score, pass `{"score":"verse.cicada"}` on
   each Studio call. The returned revisions describe the saved song.
3. Call `studio_propose` with `revision`, `source_revision` and your
   `intents`. Review the diff. A successful preview includes the generation.
4. Send the same intents to `studio_apply`, with the two revisions and
   generation from the preview and a fresh 32-character lowercase hex
   `request_id`. Retry a lost reply with the identical request. If someone
   else saved, refresh status and preview again. Studio records one Undo step.
5. To undo the latest Studio edit, read `studio_status` again. Call
   `studio_apply` with its two revisions and generation, a new `request_id`
   and `"history":"undo"`. Use `"history":"redo"` to restore it. This is
   the window's shared history, which includes edits made by the musician.
   Check that the latest revision is the one you intend to change.

**Control playback**

Call `studio_transport` with an `action`. Use native audio or `--audio null`.
Browser audio runs in the tab and returns `browser_audio` for these commands.
Studio returns `recording_active` while a take is armed or recording. Only
the person recording should decide when to finish it.

| Action | Other fields | Result |
| --- | --- | --- |
| `play`, `pause`, `stop`, `home` | Optional `revision` | Start or resume, pause, stop, or return to the start |
| `launch` | `revision`, `scene` | Queue a scene during playback |
| `slot` | `revision`, `track`, `pattern` | Queue a pattern assigned to that track during playback |
| `loop` | `revision`, `start`, `end` | Play a range on repeat, for example `@1.1.1` to `@3.1.1` |
| `macro` | `revision`, `macro`, `value` | Move a named live macro during playback. The value runs from 0 to 1. |

Take `revision` and the available `scenes`, `tracks` and `patterns` from
`studio_status`. Both tools report `playing`, one-based `bar` and `step`,
and the current `scene`. A launch can wait for the next musical boundary.
Check `pending_scene` or `pending_slots` and read status again to confirm
what played. Check `playback_error` before treating silence as a stopped
transport. Read `studio_health` for dropouts. Playback leaves the score
and its Undo history unchanged.

**Perform a sound change**

In a song with [mapped macros](next-level.md#move-several-controls-with-one-macro),
`studio_status` lists the names, defaults, smoothing times in milliseconds
and every destination in `macros`. The `from` and `to` values include units
and correspond to 0 and 1 respectively. Either value can be higher.

For [Bloom](../../examples/detail/bloom.cicada), call `studio_transport`
with `{"action":"play"}`, then send the following arguments to the same tool
using the revision from `studio_status`.

```json
{"action":"macro","macro":"bloom","value":0.75,"revision":"<revision>"}
```

The reply echoes the accepted name and value. Read `macro_targets` again
in `studio_status` to confirm the audio engine has picked up the target.
The current sound can still be moving toward it. A stopped transport
reports `not_playing`. If a score change is waiting to take effect,
wait for it to land and refresh the revision before trying again.
To render that setting offline, give `render` the same value in
`"macros":{"bloom":0.75}`.

**Calibrate native recording timing**

Call `studio_sound` with `{"action":"calibration","mode":"status"}`.
Read `result.calibration` (`cicada.calibration.v1`). Status discovers
the current `route` and saved `profiles` without starting a stream.
`enabled` describes the input setting. `active` is the matching profile
when in use. `offset_ms` is the effective correction. A nonzero
`manual_ms` overrides a profile. `persistent` means the local settings
file is available across projects.

Only run a probe when the user has authorized playback and input
capture. Stop playback and finish any take. Confirm the route, mute
monitoring and connect a line output to the first line input. Copy
`route.profile_id` from status into this `studio_sound` call.

```json
{"action":"calibration","mode":"auto","profile_id":"<profile_id>"}
```

`auto` plays three probes and saves the median residual when all three
pass. It clears the manual override. Each return needs a valid clock
mapping, at least 18 dB signal to noise, no clipping or ambiguous echo,
and an offset within ±500 ms. The spread must be at most 2 ms.
A changed route, dropout or failed measurement leaves saved profiles
untouched. Read the refusal before retrying. No profile stores audio.

- `check` uses the current `profile_id` and one probe. Read
  `calibration.check.change_ms` and `drift`. A change of at least 2 ms
  or a different granted buffer triggers the warning. Checking never
  replaces a profile.
- `forget` removes the specified `profile_id` from `profiles` without
  playing audio. Profiles match the native host, both endpoint IDs,
  both rates and the requested buffer. Studio checks the granted period
  when it opens the device. The local limit is 32 profiles.
- `clock_drift.state` is `unavailable`, `warming`, `stable` or `drift`.
  Live timestamps measure changes in input age after rate conversion.
  A positive `change_ms` means the input arrived later. Read `window_ms`
  and `ppm` for the interval and estimated rate of change. A warning
  never changes timing mid-take. Use `check` to verify physical delay.

**Perform and export Wingbeat visuals**

With the song open in Studio, call `studio_sound` with
`{"action":"wingbeat"}`. Its `result` is `cicada.wingbeat.v1`. Read
`presets`, `mix`, `frame` (tick, bar, beat and sounding voices),
`source_revision`, `movie` and the last completed `artifact`. Set both
presets and their blend in one call.

```json
{"action":"wingbeat","mode":"mix","preset_a":"Iris","preset_b":"Halo","position":0.35}
```

Use `mode` of `open`, `perform` or `close` to cue the Studio view. A cue
is a request to the open editor. Its ID confirms dispatch, not browser
fullscreen permission. Performance fills the workspace. Use Studio’s
fullscreen button for OS fullscreen. Playback stays under `studio_transport`.
The mix changes visuals only and lasts for the Studio session.

To capture a live set, check `can_record` and copy `source_revision`
from status. Send the following calls to `studio_sound`.

```json
{"action":"wingbeat","mode":"record","source_revision":"<source_revision>"}
```

The call above excludes all device input. To include a microphone or
instrument, first read `input.channels`, `input.name`, `input.offset_ms`
and any `input.reason`. Zero channels means the user needs to check
**Audio** in Studio. The agent cannot grant microphone access. With
permission and an enabled device, explicitly select a dry input.

On Windows, when `input.source_rate` and `input.rate` differ, Studio
converts the native input to the output rate. Both are in Hz. Count
`advance_frames` at the output rate. Windows settings stay unchanged.

```json
{"action":"wingbeat","mode":"record","source_revision":"<source_revision>","input":"mono1","input_gain":0.7}
```

`mono1` through `mono64` copy one available channel to both sides.
`stereo` keeps inputs 1 and 2 in order. Check `input.channels` first. `input_gain` defaults to 1,
must exceed 0 and may reach 2. Monitoring is independent. A missing
channel or invalid gain returns `input`. Select the source and gain
when arming the take.

Read `movie.input` for the recorded source, gain, peak, dropouts and
`advance_frames`. Positive values move input earlier. `timing` starts
at `waiting` and becomes `timestamps`, `reported` or `period`. The last
means the device gave no usable latency mapping. The manual recording
offset still applies. None of these labels proves acoustic alignment.

Save `movie.id`. With `movie.state` of `recording`, use `studio_transport`
to play, launch scenes or trigger slots. Use `studio_sound` to change
rack parameters or send Wingbeat `mix` calls. Watch `frame.live` and
`frame.voices` to see when a clip lands. `frame.plugins` counts active
hosted slots. `frame.plugin_changes` counts changes observed by this
player, including attachment and bypass. `movement` decays after an
edit. `level` and `brightness` follow the stereo mix. Absent numeric
fields on the frame mean zero.

`movie.progress.samples` counts stereo frames at `movie.sample_rate`,
which appears after playback starts. Pausing or stopping the transport
leaves the take armed. After the last sound, send the original ID.

```json
{"action":"wingbeat","mode":"finish","take_id":"<movie.id>"}
```

The state moves to `rendering`. The live movie uses the native player's
32-bit float stereo output after hosted processing, including jumps,
loops, visual mix moves and any selected dry input. It excludes
monitor effects and paused time. Keep one player rate divisible by 30 throughout the set.
An empty recording, lost audio block or rate change fails the take.
Closing the panel keeps recording. Quitting Studio saves captured
audio for recovery. `cancel` during recording discards that take.

**Route and arm recording tracks**

Use `studio_sound` with `{"action":"wingbeat"}`. Read `input.channels`,
`input.name` and `routing`. The interface exposes up to 64 channels.
`score.tracks` suggests names. A recording track names a WAV and can
share a name with a score track. It does not write to the score or
change the playback mixer.

1. Pass `routing.revision` as `revision` on every route or arm command.
   Read the new value after each response. `input` is a one-based channel
   or an ordered pair. For example, `"8+3"` selects input 8 on the left
   and input 3 on the right. Track names start with a letter or digit
   and use up to 48 ASCII letters, digits, underscores or hyphens.

```json
{"action":"wingbeat","mode":"route","track":"keys","input":"8+3","input_gain":0.7,"revision":"<routing.revision>"}
```

2. Inspect `routing.tracks`. Each entry has `track`, `channel`, optional
   `right`, `gain` and `armed`. The movie gain defaults to 1. Routing a
   track again replaces its settings and disarms it. Use `arm` only for
   sources the user wants to record. `disarm` keeps the assignment.
   `unroute` removes it. These modes take the same fields as `arm`.

```json
{"action":"wingbeat","mode":"arm","track":"keys","revision":"<routing.revision>"}
```

3. Repeat for other tracks. Check the armed set. Its total width must
   fit `routing.max_channels`. Start `multitrack` without `input`, using
   both the routing revision and the score's `source_revision`.

```json
{"action":"wingbeat","mode":"multitrack","revision":"<routing.revision>","source_revision":"<source_revision>"}
```

The snapshot in `movie.input.routes` contains only armed tracks.
`movie.input.track_peaks` reports each track's peak after gain in the
same order while recording. By default `finish` or `finish_audio` writes one dry WAV
per armed track, in routing order after `program.wav`. The first track
in the example produces `track-01-keys.wav`. Recovery uses the captured
routes even after a device change. Saved routes belong to the workspace
and input interface. New Studio sessions start disarmed.

On `stale_routing` refresh status and check the routing before retrying.
`input` reports unavailable channels, invalid gains or an empty armed
set. `busy` means a job is using the controls. A request with an explicit
`input` records only that selection, independent of the armed set.

**Place and comp synchronized takes**

Call `studio_sound` with `{"action":"wingbeat","mode":"lanes"}`.
The `cicada.wingbeat.lanes.v1` reply lists multitrack exports and
retained passes for the open score in `groups`. Each group lists
`id`, `sample_rate`, `frames`, `parts`, `start`, `end`, `retained` and `tracks`.
Before placement, `part_frames` lists frame counts in order. Each track's
`files` lists its WAV names in the same order. `file` names the first one.
Place the group once. All parts become one retained take per input, so
a single comp can cross a file boundary. If a part is missing, reordered
or misaligned, restore the complete export and refresh `lanes`. Check
`error` and the target track names. An input named `Keys` targets
`keys`. If `keys` is an instrument, the target is `keys-in`. A leading
digit gets the prefix `in-`. The stereo program stays out of the score.

1. To set a punch before recording, include `from` and `to` on the
   `multitrack` call. Use whole song ticks, start inclusive and end
   exclusive, at 960 ticks per quarter note. Record across the range
   and finish as usual. The dry recording includes the audio on both
   sides so you can move the boundaries later.
2. Refresh `lanes`. To place a group with `retained:false`, use
   `place`. Copy its `id` and `plan_id` and the three top-level
   revisions below. Use a fresh 32-hex request ID. Omit `from` and
   `to` to use the saved punch or, without a punch, the covered range.
   Supply both to override it. This creates one Session take per
   input track, adds any missing audio tracks and selects the same
   phrase on all of them in a single edit. A song of scenes becomes
   an arrangement. Retry a lost reply with the identical request.

```json
{"action":"wingbeat","mode":"place","take_id":"<group.id>","plan_id":"<group.plan_id>","revision":"<revision>","source_revision":"<source_revision>","generation":"<generation>","request_id":"<new id>"}
```

3. Refresh `lanes` and check `tracks[].take_id` and `selected`. To
   replace a phrase from a retained group, use its **group** ID as
   `take_id`. Omit `track` to switch all its tracks together. Supply a
   target track name for an independent edit. `value` is gain in dB,
   default 0. `smooth_ms` requests a crossfade of 0 to 100 ms using
   the available handles. Both options also work with `place`.

```json
{"action":"wingbeat","mode":"comp","take_id":"<group.id>","track":"keys","from":960,"to":1920,"value":-2,"smooth_ms":10,"revision":"<revision>","source_revision":"<source_revision>","generation":"<generation>","request_id":"<new id>"}
```

A stale score or generation returns `revision_mismatch`. A stale
plan, unavailable channel file or uncovered range returns
`intent_refused`. Refresh `lanes` and inspect the group before retrying.
See [recording limits](studio.md#edit-synchronized-takes) for clock,
format and duration limits.

**Recover recordings and export separate tracks**

For the first two inputs, this shorter call saves both channels as
separate mono WAVs alongside the stereo program.

```json
{"action":"wingbeat","mode":"multitrack","source_revision":"<source_revision>","input":"stereo","input_gain":0.7}
```

`movie.recording_id` identifies the private recording. `movie.saved_samples`
counts frames flushed to disk, zero when absent. `finish` creates the movie
and, for multitrack, aligned 32-bit float WAVs. `finish_audio` skips video.
Use `movie.id` as `take_id` for either. In a mixed recording, audio-only
export writes `mix.wav`. Multitrack export writes `program.wav` and one mono
WAV per directly selected input or one WAV per armed track, with timing correction and unity gain. `input_gain`
affects the movie mix. Read `movie.files` for the WAV paths relative to the
score. Long WAVs split into numbered parts at common sample boundaries.

To split a multitrack export every 30 minutes, send

```json
{"action":"wingbeat","mode":"finish_audio","take_id":"<movie.id>","part_seconds":1800}
```

`finish`, `finish_audio`, `recover` and `recover_audio` accept `part_seconds`
in multiples of 0.5 seconds. Zero or omission uses the largest safe RIFF
part. The RIFF limit always takes precedence. The movie stays continuous.
`movie.files` lists the program followed by its inputs for each part,
starting with `program-001.wav` and `track-01-keys-001.wav` for the example
above. If the split would exceed 1,024 WAV files, retry recovery with
longer parts. Comp prints and retained takes use RF64 above the RIFF limit.
The agent bridge allows up to one hour for `place` and `comp`. Reuse
the original request ID and preconditions to check an interrupted write.

After a crash, failed write or cancelled render, open the same workspace
and ask `studio_sound` for its interrupted sets.

```json
{"action":"wingbeat","mode":"recoveries"}
```

This returns `cicada.wingbeat.recovery.v1` with `movie`, any previous
`artifact` and `recoveries`. Each entry identifies a closed recording by
`id`. Check `created`, `source_revision`, `samples`, `sample_rate`,
`multitrack` and any `input`. `torn_tail` means the last incomplete packet
was excluded. Skip entries with `error`. Export verifies the checksums.
Use the recording ID to start a new job, even if the score has changed.

```json
{"action":"wingbeat","mode":"recover_audio","take_id":"<recording id>"}
```

Use `recover` for video plus any separate tracks. Both return the recovery
schema and a new `movie.id`. Poll `recovery_status` and match that job ID.
This skips rescanning other recordings and works with an invalid score.
The original revision stays in `movie.source_revision`. Recovered input
reports `timing` of `recovered` without live metering. To cancel rendering,
send `cancel` with the new job ID. Failed and cancelled renders retain
the recording. Success removes it. Only use `forget_recording` with a
recording ID when the user asks to discard the original. An unknown,
damaged or still-open recording can refuse recovery with `recovery`.
These operations do not edit the score or reopen devices or plugins.

To render the saved song with a sweep from the current mix to preset B,
copy the revision returned by Wingbeat into the next call.

```json
{"action":"wingbeat","mode":"export","source_revision":"<source_revision>","to":1}
```

Omit `to` for a constant blend. Both positions range from 0 (A) to 1 (B).
Supply `preset_a`, `preset_b` and `position` together to override the
live mix for this movie alone. Poll `{"action":"wingbeat"}` until
`movie.state` is `ready`, `cancelled` or `failed`. Check `movie.error`
on failure. Match `artifact.id` to `movie.id` before using `artifact.path`,
relative to the score’s directory. A previous success remains available
during another render. To cancel, send `mode` of `cancel` and the running
`movie.id` as `take_id`. Refresh status on `stale_source` or `stale_job`.
Only one recording or render runs at a time.

Studio exposes the same document through `GET /api/wingbeat` and
`POST /api/wingbeat` with the same fields. Get the live JPEG from
`/api/wingbeat/frame` or append `?tick=960` to preview the saved score.
Download the last completed movie at `/api/wingbeat/movie/{id}`.
For WAVs from the last successful job, use its `movie.id` and append
`?track=0` for the first entry in `movie.files`, counting from zero.
Both modes produce 1280 × 720 JPEG video at 30 fps. The saved-song
export uses 48 kHz stereo PCM with a three-second tail. It follows the
saved tempo map and excludes live launches and unsaved device changes.

**Morph between presets**

Open [Tide](../../examples/detail/tide.cicada) and send `studio_sound`
`{"action":"presets"}`. Each entry in `result.tracks` lists a track and
the matching instrument presets declared in the main score. Preview a pair.

```json
{"action":"plan_morph","track":"bass","preset_a":"undertow","preset_b":"crest","macro":"rise","position":0.25,"smooth_ms":120}
```

Inspect `result.fragment` and `result.skipped`. To add those mappings, use
`action: "morph"` with the same arguments and the four write fields from
the recording instructions below. The new knob starts at `position` (default
0) and takes `smooth_ms` (default 120) to complete a live move. `new_macro`
takes the knob name, optional position and smoothing, and the same write
fields. Omit the track and presets to make an unassigned control.

**Record a performance**

1. Start playback. Send `studio_sound` the following arguments. To overwrite
   an existing `macro.bloom` curve, also pass `"replace":true`.

   ```json
   {"action":"record","macro":"bloom","revision":"<revision>","source_revision":"<source_revision>"}
   ```

2. Read `result.take_id`. Move the knob using `studio_transport` as above.
   `studio_sound` with `{"action":"status"}` returns the draft points.
   Movements within one sixteenth replace the last point on that step.
3. Send `studio_sound` `action: "keep"` with `take_id`, `revision`,
   `source_revision`, `generation` and a fresh `request_id`. This writes one
   editable `automate macro.bloom` curve in one Undo step. To drop the draft,
   use `discard` with the take ID and both revisions.

**Drive a running plugin**

1. Have a plugin running in Studio. Call `studio_sound` with
   `{"action":"rack","track":"bass"}`. Pick a stage from `result.stages`.
   Copy its `slot_generation`, `insert_id` (0 for the first device) and a
   numeric parameter ID. The catalog lists free and macro-bound continuous
   controls in plugin units. Read fresh IDs each time the rack reopens.
2. Send `bind`. Here the gain control moves from 0.5 to 2. The IDs and
   range in this example are specific to the running device.

   ```json
   {"action":"bind","track":"bass","slot_generation":7,"insert_id":0,"param_id":0,"macro":"rise","from":0.5,"to":2,"curve":"linear","revision":"<revision>"}
   ```

3. Use `studio_transport` to move the macro or replay its score curve.
   With the same track, generation, insert, parameter, macro and revision,
   use `print` to replace the binding with a plugin lane from the saved
   curve. Use `unbind` to restore the manual value instead.

For a pair of local rack presets, replace `param_id`, `from`, `to` and
`curve` with `preset_a` and `preset_b` from `result.presets`. Use
`plan_bind` to inspect the numeric endpoints, then `bind_presets` to apply
them to the selected stage. A plugin lane already driving a control takes
precedence. A binding never opens a module on its own. See [hosted plugin macros](studio.md#hosted-plugin-macros)
for the limits on printing curves.

**Discover and manage hosted plugins**

Use `studio_sound` against a running Studio. The following requests use a
discovered effect on `bass`. First run `studio_status` and `rack` to read
the score revision and any existing rack.

1. Call `{"action":"plugins","query":"3BandEQ"}`. Omit `query` for a
   full scan. Studio searches its configured plugin directories without
   opening modules and returns names, formats and `plugin_key` values.
2. Call `{"action":"inspect_plugin","plugin_key":"<plugin_key>"}`
   to list classes, vendors and capabilities in a supervised worker.
   Use `classes[].id` as `plugin_id` for a multi-class module.
3. Open the selected class on an empty, unfrozen track.

```json
{"action":"load_plugin","track":"bass","revision":"<revision>","plugin_key":"<plugin_key>","plugin_id":"<class_id>","mode":"effect"}
```

Use `mode: "instrument"` for an instrument. Studio accepts only keys
from this session’s catalog and verifies the binary before opening it.
A plugin path is never an agent argument. Only open plugins the user
trusts. A worker runs native code on the user's machine.

4. Call `{"action":"rack","track":"bass"}` again. Use the returned
   `rack_id` and `slot_generation` for the next edit. `stages` lists
   live parameter IDs, ranges and values. Match `display_name` and the
   selected module, since different plugins can report the same class ID.

```json
{"action":"add_insert","track":"bass","revision":"<revision>","rack_id":"<rack_id>","slot_generation":7,"plugin_key":"<effect_key>"}
```

Each rack edit needs the track, revision and current IDs. Refresh `rack`
after every edit. For an insert, use its live `insert_id`. Zero selects
the first device. These operations save changes to the local workspace.

| Action | Additional fields |
| --- | --- |
| `set_param` | `param_id` and `value` in plugin units. Release macro or lane ownership first. |
| `bypass` | `bypass` set to `true` or `false`. |
| `move_insert` | `insert_id` and `step` of -1 or 1. |
| `remove_insert` | `insert_id`. Removes bindings on that insert. |
| `restart` | Optional `insert_id`. Restarts that worker. |
| `save_preset` | `preset` with a new name. For live bindings, use `save_rack` instead. |
| `load_preset` | `preset` from the local `presets` list in `rack`. |

Close a running rack before choosing a different plugin or preset.
To replace an existing closed rack, `load_plugin` and `load_preset` need
its `rack_id` and `replace: true`. Retain a named preset first if you
want to keep the old sound.

**Save and reopen a track rack**

Call `studio_sound` with `{"action":"rack","track":"bass"}`. The
`saved_racks` array lists each track’s last local chain, including the
instrument or effect, ordered inserts, bypass switches, state availability
and automation counts. Omit `track` to see every rack. No module path or
binary state crosses the agent bridge.

Studio saves the rack on changes and at shutdown. To reload a closed
rack, use its current `rack_id` and the score revision from `studio_status`.

```json
{"action":"load_rack","track":"bass","rack_id":"<rack_id>","revision":"<revision>"}
```

For a running rack, include its current `slot_generation` too.

```json
{"action":"save_rack","track":"bass","rack_id":"<rack_id>","slot_generation":7,"revision":"<revision>","resume":true}
```

Set `resume` only when the user wants Studio to reopen these devices on
launch. The default is off. A new module needs a fresh opt-in. Omit
`resume` to keep the current choice. `close_rack` saves, unloads and
turns off startup recall. `forget_rack` removes a closed rack and its
state. Named presets and saved macro bindings remain separate. Use
`forget` to remove an inactive binding.

Refresh `rack` after changes. A stale ID, generation or revision refuses
the command. If `rack_error` is present, check the local workspace and
plugins before closing Studio. A failed capture leaves the previous save
intact. Missing or changed plugins and damaged state block loading the
chain. These controls leave the score and Undo history unchanged.

**Share a plugin rack**

```json
{"action":"export_rack","track":"bass","preset":"Space Echo","revision":"<revision>","rack_id":"<rack_id>","slot_generation":7}
```

`export_rack` captures the live devices or uses the last closed rack.
It creates `racks/Space Echo.cicadarack` beside the score. Use a fresh
name without the extension. Set `library:true` to share a rack across
projects in the local Studio profile. `rack_files` lists `presets` in
the chosen folder. The export reply includes the file's SHA-256.
The 64 MiB file limit includes embedded plugin state. Share files only
with people you trust. State can contain private plugin data and references
to external samples. Install plugins and sample libraries separately.

**Import or repair a rack**

1. Copy a trusted file into `racks/` beside the receiving score, or set
   `library:true` for a file in the local library. Read `rack` on the
   destination. Close any live rack and refresh its `rack_id`. Omit
   `rack_id` for an empty track.
2. Call `plan_import`. Omit `preset` to repair this track’s saved rack
   in place. Planning inspects matching installed devices in workers
   without loading the file’s state or changing the track.

```json
{"action":"plan_import","track":"bass","revision":"<revision>","preset":"Space Echo"}
```

3. Check each zero-based `stage`. `exact` matches the saved binary.
   `platform_match` matches the format, class, product, vendor and version
   across operating systems or architectures. A new platform still needs
   the plugin installed in the original format.
4. For `missing` or `ambiguous`, use `plugins` and `inspect_plugin`,
   then pass the chosen `plugin_key` under `resolve`. For
   `version_mismatch`, `version_unknown` or `binary_changed`, review the
   installed identity and choose a policy. Run `plan_import` again.
   This example accepts the head’s new version and drops a missing insert.

```json
{"action":"plan_import","track":"bass","revision":"<revision>","preset":"Space Echo","resolve":{"0":{"plugin_key":"<key>","policy":"accept"},"1":{"policy":"skip"}}}
```

| Policy | Effect |
| --- | --- |
| `accept` | Try the saved state on this build of the same product. |
| `controls_only` | Discard opaque state. Keep compatible controls, lanes and bindings. |
| `reset` | Use defaults, dropping the device’s controls, lanes, bindings and state. Required for a different product. Include `plugin_id` to choose another class. |
| `skip` | Omit an insert and all its settings. The head cannot be skipped. |

5. Review `missing_macros`, `replaced_bindings` and any discarded data
   with the user. Missing macros leave their bindings inactive. If `ready`
   is true, repeat the exact request with `action:"import_rack"` and
   the returned `plan_id`. Include `replace:true` only to authorize
   `replace_required`. Replan after a change to the file, choices,
   installations, bindings, rack or score.
6. Import tests the complete chain in temporary workers, pins local
   binaries and saves a closed rack with startup disabled. If a device
   rejects its state, the previous save remains available. Use `load_rack`
   with the new `rack_id` to hear it. Keep the original file for retries.
   A successful restore cannot guarantee identical sound on two platforms.

**Resume a saved binding**

Both `bind` and `bind_presets` return `persisted: true` when saved.
Call `studio_sound` with `{"action":"rack"}` after reconnecting. In
`result.saved_bindings`, `binding_id` identifies one saved destination.
`stage` is its position in the chain, with 0 for the head. Use the
current `insert_id` and `slot_generation` to address live controls.

| `status` | What to do |
| --- | --- |
| `active` | Play the song or send a macro gesture. |
| `offline` | Open the matching plugin or rack preset in Studio. The binding reconnects automatically. |
| `device_changed` | Check the rack order, plugin class, path and binary version. |
| `macro_missing`, `track_unavailable` | Restore the named macro or track in the score. |
| `automated`, `control_in_use`, `parameter_unavailable` | Check existing lanes, ownership and parameter availability. |
| `ready` | Retry the binding after resolving the conflict. |

For a ready control, call `studio_sound` with the current IDs and revision.

```json
{"action":"restore_binding","track":"bass","binding_id":"<binding_id>","slot_generation":12,"insert_id":0,"revision":"<revision>"}
```

Use `{"action":"forget","track":"bass","binding_id":"<binding_id>"}`
to delete an inactive binding. For active controls, `unbind` and `print`
remove the saved binding as well. If `rack` reports `binding_error`,
check the local workspace before making more changes. These actions
leave score text and Undo history alone.

The connection uses a private per-launch credential in the user's Cicada
cache. Studio removes it on normal exit and checks the live instance before
sending any edits. Keep the cache outside the song. The browser startup URL
and the workstation credential stay private. Set `CICADA_STUDIO_AGENT=off`
when starting Studio to disable this connection. A missing session reports
`studio_unreachable`. If two windows host the same score, close one before
retrying `multiple_studios`. The tools never fall back to a file edit.

For an explicit `--service` test server, pass its loopback origin as
`studio_url` instead of a score. Do not paste a desktop startup link.

**The root.** `--root` (default: the working folder) is the one folder the
tools read, and every path in their documents is relative to it, with forward
slashes. It must be a project's own folder: the server refuses to start when
`--root` is a folder inside a project whose `cicada.mod` lies above it, when it
is a library folder, or when its `cicada.mod` or `lib` folder leaves it through
a symbolic link. The user library outside the root is not read: the server
points `CICADA_LIBRARY` at an empty temporary folder, which it removes when it
stops: when its input closes, on SIGINT, SIGTERM or SIGHUP, and when a reply
cannot be written because the host closed the server's output (only SIGKILL
leaves the folder behind). `--allow-user-library` lets the tools read the user library; `library`
then gives a user library's `root` as an empty string, so no folder outside
the root is named.

**Start here.** Two resources hold the guide, so an agent that has only the
server can begin: `cicada://guide/quickstart` (what `cicada agents` prints)
and `cicada://guide/reference` (what `cicada agents reference` prints), both
`text/markdown`. `resources/list` gives each one's size in bytes. An unknown
URI is error -32602 (-32002 after `initialize`).

| Tool | Arguments | Returns, as the command line prints it |
| --- | --- | --- |
| `song` | `score`, `include` | `cicada.song.v1` (`song --json`) |
| `check` | `score`, `profile`, `midi_track` (wam2 only) | `cicada.check.v1` (`check --json`) |
| `intents` | `kinds`, up to 8 | `cicada.intents_index.v1` without kinds (`intents --json --index`), `cicada.intents.v1` with them |
| `explain` | `diagnostic` or `construct` | `cicada.diagnostics.v1` (`diagnostics --json`) or `cicada.explain.v1` (`explain --json`) |
| `library` | `path` | `cicada.library.v1` (`lib list --json`, `lib show --json`) |
| `params` | `voice`, `scope`, `control` | `cicada.params_index.v1` without arguments (`params --json --index`, about 19 KB), `cicada.params.v1` with them (`params --json --voice <voice> --scope <kind> <control>`) |
| `new_song` | `path`, `title`, `limiter` | `cicada.new_song.v1` — scaffolds a valid edition-2 score inside `--root` without overwriting existing files |
| `apply` | `score`, `request_id`, `revision`, `source_revision`, `generation`, `revisions`, `intents`, `write`, `author`, `session` | `cicada.apply.v1` (`apply --json`) — previews or writes revision-checked edits and records undo history; with `write`, all four preconditions are required, the reply carries `outcome`/`replayed`/`generation_after`, and resending the same `request_id` replays its receipt |
| `undo` | `score`, `request_id`, `revision`, `source_revision`, `generation`, `write`, `author`, `session` | `cicada.apply.v1` (`apply --undo --json`) — previews or restores the score before its last written edit; awrite requires the four preconditions, and a resent undo replays instead of stepping again |
| `redo` | `score`, `request_id`, `revision`, `source_revision`, `generation`, `write`, `author`, `session` | `cicada.apply.v1` (`apply --redo --json`) — previews or reapplies the last undone edit; a write requires the four preconditions |
| `render` | `score`, `output`, `from`, `bars`, `tail`, `rate`, `bits`, `loudness`, `true_peak_max`, `loudness_tolerance`, `normalize`, `export`, `macros`, `state` | `cicada.render.v1` (`render --json`) — renders a WAV inside `--root`, optionally with `--macro` / `--state` overrides; `loudness_tolerance` (0 to 10 LU, passed as `--loudness-tolerance`) and `normalize: false` are passed on |
| `prove` | `score`, `from`, `bars`, `pitch_detail` (one track name), `unpitched`, `unmeasured` and `require_measured` (arrays of track names), `strict`, `cents` | [`cicada.prove.v1`](#prove---json) with per-note evidence on request |
| `audition` | `score`, `from`, `bars`, `tracks`, `against`, `macros`, `state`, `peaks`, `detail`, `no_bands` | `cicada.audition.v1` (`audition --json`) — analyzes key, harmony, masking, loudness, true peaks, and optional reference WAV comparison (`--against`) |
| `studio_status` | `score`, `studio_url` | `cicada.studio_status.v1` — reads current revision, tracks, patterns, and transport status from a running loopback Studio instance |
| `studio_health` | `score`, `studio_url` | `cicada.studio_health.v1`, the document of `GET /api/health`: engine load, overloads, late commands, dropouts and recent glitches of a running Studio |
| `studio_propose` | `score`, `studio_url`, `revision`, `source_revision`, `intents`, `author`, `session`, `diff_page` | `cicada.studio_propose.v1` — previews checked edits via `POST /api/intents` (`dryRun: true`) |
| `studio_apply` | `score`, `studio_url`, `request_id`, `revision`, `source_revision`, `generation`, `intents`, `create_action`, `history`, `params`, `author`, `session` | `cicada.studio_apply.v1` — applies intents, a Create Mode action (`starter`, `shape`, `progression`, `polish`), or a history action (`undo`, `redo`). All writes require the four preconditions. An identical retry replays the receipt. |
| `studio_sound` | `score`, `studio_url`, `action`, `revision`, `source_revision`, `generation`, `request_id`, `macro`, `take_id`, `replace`, `track`, `preset_a`, `preset_b`, `position`, `smooth_ms`, `slot_generation`, `insert_id`, `binding_id`, `rack_id`, `resume`, `query`, `plugin_key`, `plugin_id`, `mode`, `profile_id`, `input`, `input_gain`, `preset`, `step`, `bypass`, `value`, `param_id`, `from`, `to`, `curve` | `cicada.studio_sound.v1` — create controls, morph between presets, record passes, manage local racks, map running plugins, calibrate audio and record Wingbeat visuals |
| `studio_transport` | `score`, `studio_url`, `action`, `revision`, `scene`, `track`, `pattern`, `start`, `end`, `macro`, `value` | `cicada.studio_transport.v1` — controls playback and live macros and reports the playhead, active and pending launches, and engine status |

A tool returns
its document in `structuredContent` and the same JSON as the one text block.
Each tool's `outputSchema` names every field its documents can hold, with its
JSON type, and describes the units the names do not give (a position's `line`
counts from 1, `offset` counts bytes); the server builds it from the same Go
types that print the documents. Repeated objects use local JSON Schema
`$ref` entries pointing into that tool's `$defs`.

For example, inspect the bass in a project that uses a noise shaker.

```sh
cicada mcp --call prove '{"score":"main.cicada","pitch_detail":"bass","unpitched":["shaker"],"require_measured":["bass"]}'
```

When a proof finds a musical failure (CLI exit 3), the tool succeeds with
`proved: false`. Read `guarantees[].witnesses` before editing. A refusal
sets `isError` and gives the reason in `error.code`. A score path that is
absolute, contains `..`, leaves the root through a symbolic link or does not
end in `.cicada` is refused with `path_outside_root`; a field a tool does not
take, or a value that starts with `-`, with `usage`. A result over 256 KiB
(262,144 bytes of JSON) is refused with `too_large`, in the tool's own format,
with a hint. For a large `studio_propose` diff, set `diff_page` to `"first"`,
then to `next_diff` until absent. Keep other inputs fixed. Join `diff` parts
in order (`diff_bytes` total). Restart on conflict. An unknown tool or non-object
arguments give JSON-RPC error -32602.

Malformed input does not stop the server. A line that is not JSON gets -32700;
JSON that is not a request object, an `id` that is not a string or a number,
or a missing or non-string `method` gets -32600, with the request's `id` when
it can be read; a line over 4 MiB is skipped and gets -32600. A tool that fails unexpectedly gets -32603 for that request alone, and its stack goes to
standard error. Every file read or written by `new_song`, `apply`, `undo`, `redo`,
`render`, `audition` and `prove` stays confined inside `--root` via `mcpPath`, with one
exception: `apply`, `undo` and `redo` write the score inside `--root`, and they
also keep the displaced score and a `.revision` receipt in the user state
folder named by `appdirs.StateDir()` (on Linux, `~/.config/Cicada Studio/revisions`;
set `CICADA_STATE_DIR` to move it). Studio keeps the newest 32 verified
recovery files per score and any file under 15 minutes old, and never removes
a file whose receipt does not match. The
Studio tools validate an explicit
`studio_url` as strict loopback HTTP(S) (`localhost`, `127.0.0.1`, or `::1`),
refuse redirects, and apply every edit through Studio's single-step undo history.

## The agent task suite

`make test-agent-surface` builds `build/cicada` and runs the agent task suite
in `internal/agentsuite`. It starts as a new agent does: it reads the quick
start from `cicada agents`, runs its loop with its score and its batch, and
makes its three mistakes, each of which must be refused as the quick start
says; every command, field and refusal it relies on must be named in the quick
start. Then it copies `examples/first-acid.cicada` into an empty folder and
drives the binary the way an agent does, reading only JSON: `help --json`,
`intents --json`, `symbols --json`, `check --json`, an `apply` of two intents
built from the catalog's examples, `render --json` to −14 LUFS and
`audition --json`. It then drives `cicada mcp` through the protocol in both
eras and requires every tool to return, by value, the document its command
prints, and each guide resource to be the text `cicada agents` prints. It
also runs the examples on this page and on the quick start, and the task "make
this bass brighter without clipping" on `examples/keys/fm_bass.cicada`: it
reads the bass track's controls from `explain track:keys --json`, picks the one
whose measured brightness rises most without raising the level, checks its
range with `params --json --voice fm_bass`, sets it with `setparam`, and
requires the track's `centroid_hz` in `audition --json` to rise by a quarter
and the render to clip no sample, with its peak under −1 dBFS. CI runs it on every pull request; it must finish in under two minutes.
