# AGENTS.md

This folder is a Cicada project: `main.cicada` is the song, written as a text score,
and `cicada.mod` makes the folder a project in edition 2 of the language.

- `cicada agents` prints the quick start for the installed `cicada`, and
  `cicada agents reference` the reference: every command, edit intent and
  diagnostic code.
- Check after every edit: `cicada check --json main.cicada`, until `valid` is
  true.
- For a song open in Studio, call `studio_status` through MCP or run
  `cicada mcp --call studio_status` here. Preview edits with
  `studio_propose` and save through `studio_apply` with the preview's two
  revisions, generation and a fresh request ID as described below. Use
  `studio_transport` for playback and macro gestures. Use `studio_sound` to
  record a macro, morph two presets or bind a running plugin. Its `presets`
  and `rack` actions list available sounds and plugin controls.
  Pass tool arguments as JSON after the
  tool name or use `-` to read them from standard input.
- For a closed score, change one revision-checked batch at a time with
  `cicada apply main.cicada edit.json --write --json`. Every write carries
  four preconditions in `edit.json`: a fresh `request_id` (32 lowercase hex
  characters, one per logical write; save the full request and resend it
  unchanged on an unknown outcome—`outcome` says which), `revision`,
  `source_revision` and `generation` from the last
  `cicada check --json main.cicada`. Stale preconditions under a fresh ID are
  refused and change nothing. Without `--write`, `apply` prints the diff
  and writes nothing, and takes none of the four.
