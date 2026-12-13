# AGENTS.md

This folder is a Cicada project: `main.cicada` is the song, written as a text score,
and `cicada.mod` makes the folder a project in edition 2 of the language.

- `cicada agents` prints the quick start for the installed `cicada`, and
  `cicada agents reference` the reference: every command, edit intent and
  diagnostic code.
- Check after every edit: `cicada check --json main.cicada`, until `valid` is
  true.
- Change the score one revision-checked batch at a time with
  `cicada apply main.cicada edit.json --write --json`. Every write carries
  four preconditions in `edit.json`: a fresh `request_id` (32 lowercase hex
  characters, one per logical write; save the full request and resend it
  unchanged on an unknown outcome—`outcome` says which), `revision`,
  `source_revision` and `generation` from the last
  `cicada check --json main.cicada`. Stale preconditions under a fresh ID are
  refused and change nothing. Without `--write`, `apply` prints the diff
  and writes nothing, and takes none of the four.
