package agentguide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/diagnostics"
)

// The agent front door, split by how often its inputs change. Many pull
// requests are open at once and most touch the manual or the catalogs, so a
// committed file that copied them would conflict in nearly every one:
//
//   - Committed (Build): files whose only inputs are the quick start and the
//     stable text and page table below. TestAgentFrontDoorIsCurrent fails
//     while one is stale.
//   - Built by the binary when asked (BuildReference): the core reference,
//     from the binary's own catalogs, so it is current by construction.
//   - Built on demand (BuildFull): llms-full.txt, from the manual pages, by
//     make agent-front-door and as a CI artifact; never committed.

// FrontDoorCommand rewrites the committed files and llms-full.txt.
const FrontDoorCommand = "make agent-front-door"

// The budgets, in bytes (about four bytes a token).
const (
	ReferenceBudget = 48000 // the core reference: about 12,000 tokens
	LLMsBudget      = 6000  // llms.txt
	// LLMsFullBudget bounds llms-full.txt, about 120,000 tokens. It is the
	// whole manual, built on demand and read by no agent by default, so its
	// budget must not fail an ordinary pull request that adds a diagnostic
	// code or a JSON field. It was raised from 240,000 on 12 November 2026,
	// when the file was 229,988 bytes; from 320,000 on 5 December 2026,
	// when FLAC delivery and the mixer pages made it 328,312 bytes; and from
	// 400,000 on 12 December 2026, when the file was 399,917 bytes and
	// changes documenting delivery status and edit history had begun to
	// delete accurate text to fit. The budgets that bound the minimum
	// reading, QuickStartBudget and ReferenceBudget, do not move with it.
	LLMsFullBudget = 480000
	AgentsMDBudget = 6000 // the repository's AGENTS.md, generated region included
)

// Command is one line of the command table, which package main holds.
type Command struct {
	Name, Summary string
}

// Inputs are what Build reads: the repository root.
type Inputs struct {
	Root string
}

// The region of the repository's AGENTS.md that Build writes; the rest of the
// file is written by hand.
const (
	regionBegin = "<!-- agent-front-door:begin -->"
	regionEnd   = "<!-- agent-front-door:end -->"
)

// llmsPage is one page llms.txt lists: its path, title and note, written here
// rather than copied, so a change to the page does not change llms.txt.
type llmsPage struct{ path, title, note string }

// llmsSections are the sections of llms.txt. Every page of the manual index
// (docs/manual/README.md) must be in one, or Build fails; that is the only
// thing Build reads from the index. llms-full.txt holds the full text of the
// pages outside Optional.
var llmsSections = []struct {
	name  string
	pages []llmsPage
}{
	{"Start here", []llmsPage{
		{"docs/manual/agent-quickstart.md", "Cicada quick start for agents", "the page an agent reads first, which `cicada agents` prints"},
		{"docs/manual/agents.md", "Agents and JSON output", "every `--json` format, its fields and error codes"},
	}},
	{"Language", []llmsPage{
		{"docs/manual/writing-music.md", "Writing music", "tracks, patterns, pitches, drum rows, scenes and songs"},
		{"docs/manual/composing-songs.md", "Composing a complete song", "form, chord voicing, grids and transitions"},
		{"docs/manual/styles.md", "Writing in a style", "style and technique cards, the starter, the mix target and the rules behind them"},
		{"docs/manual/theory.md", "Reading a score's notes", "cicada theory: what each rhythm, chord and line is, why each note is there, the finding codes and their repairs"},
	}},
	{"Sound and delivery", []llmsPage{
		{"docs/manual/exporting.md", "Exporting", "WAV, stems and MIDI"},
		{"docs/manual/audition.md", "Audition", "the listening report: key, chords, levels, brightness, rhythm"},
		{"docs/audio/mix-chain.md", "Opt-in mix chain", "track inserts, sends, master effects and loudness targets"},
		{"docs/manual/parameter-ranges.md", "Parameter ranges", "the allowed range of every voice, drum and effect setting"},
	}},
	{"Reference", []llmsPage{
		{"docs/cli.md", "CLI reference", "every command and flag of the cicada binary"},
	}},
	{"Optional", []llmsPage{
		{"docs/manual/prove.md", "Proving a score", "cicada prove: ten guarantees about rhythm, melody and the pitch each note sounds, how each is checked and how to read a failure"},
		{"docs/manual/telemetry.md", "The run log", "what every command records on this machine, how to read it and how to turn it off"},
		{"docs/manual/diagnostics.md", "Diagnostic codes", "every diagnostic code with its meaning and fix"},
		{"docs/manual/troubleshooting.md", "Troubleshooting", "notation, editor, playback and export problems"},
		{"docs/spec/edition-2.md", "Cicada source edition 2", "what edition 2 of the language adds and changes"},
		{"docs/manual/audition-measures.md", "Audition measures", "how audition measures loudness, band owners, activity and peaks; its limits and cost"},
		{"docs/manual/macos.md", "Cicada Studio on Mac", "the native app, files, audio devices and shortcuts"},
		{"docs/manual/studio.md", "Cicada Studio", "the editor: source, grids, scenes, arrangement and history"},
		{"docs/spec/features.md", "Language extensions", "every feature of the language, with its rules"},
		{"docs/manual/modeled-percussion.md", "Modeled percussion", "struck bars, drums and plates"},
		{"docs/manual/wavetable-granular.md", "Wavetable and granular voices", "the two built-in voices, their settings, presets and browser limits"},
		{"docs/manual/midi-fx.md", "MIDI effects on a pattern", "scale lock, chord maker, arpeggiator and strum on a note pattern"},
		{"docs/manual/sampler.md", "Pad sampler", "chop samples, play pads, record and resample"},
		{"docs/manual/editors.md", "Editors and notation tools", "the language server, editor extension, formatter and fixes"},
		{"docs/manual/libraries.md", "Managing libraries", "create, inspect, pin and vendor reusable declarations and audio"},
		{"docs/manual/next-level.md", "Live playback and mixing", "native audio, host macros, MIDI and mixer settings"},
		{"docs/manual/modulation.md", "Modulation", "modulation sources and their routes"},
		{"docs/manual/engine-host.md", "Hosting the engine", "the Go and TinyGo audio engine in another program"},
		{"docs/manual/engine-metrics.md", "Engine measurements", "CPU and render costs of synthetic sessions"},
	}},
}

// frontDoorInputs are the only repository files Build reads: the quick start,
// AGENTS.md (whose hand-written part it keeps) and the manual index (only to
// check that every page has a place in llms.txt).
// TestFrontDoorReadsOnlyStableInputs builds the front door from a copy of
// these files alone and requires the same bytes.
var frontDoorInputs = []string{"docs/manual/agent-quickstart.md", "AGENTS.md", "docs/manual/README.md"}

// Build returns the committed files of the agent front door, by path from the
// repository root. Their inputs are frontDoorInputs and the stable text in
// this package; no catalog of the binary reaches them.
func Build(in Inputs) (map[string][]byte, error) {
	text := make(map[string]string, len(frontDoorInputs))
	for _, input := range frontDoorInputs {
		data, err := os.ReadFile(filepath.Join(in.Root, filepath.FromSlash(input)))
		if err != nil {
			return nil, err
		}
		text[input] = string(data)
	}
	quickstart := text["docs/manual/agent-quickstart.md"]
	agents, err := replaceRegion(text["AGENTS.md"], frontDoorRegion(quickstart))
	if err != nil {
		return nil, fmt.Errorf("AGENTS.md: %w", err)
	}
	index := text["docs/manual/README.md"]
	if err := everyIndexedPagePlaced(index); err != nil {
		return nil, err
	}
	return map[string][]byte{
		"internal/agentguide/quickstart.md": []byte(quickstart),
		"AGENTS.md":                         []byte(agents),
		"llms.txt":                          []byte(buildLLMs()),
		"examples/first-song/AGENTS.md":     []byte(ProjectAgents()),
	}, nil
}

// ProjectAgents is the AGENTS.md cicada new writes into a project: what the
// project is, where the current guide comes from, and the rules that do not
// change. It copies nothing that goes stale as Cicada changes.
func ProjectAgents() string {
	return `# AGENTS.md

This folder is a Cicada project: ` + "`main.cicada`" + ` is the song, written as a text score,
and ` + "`cicada.mod`" + ` makes the folder a project in edition 2 of the language.

- ` + "`cicada agents`" + ` prints the quick start for the installed ` + "`cicada`" + `, and
  ` + "`cicada agents reference`" + ` the reference: every command, edit intent and
  diagnostic code.
- Check after every edit: ` + "`cicada check --json main.cicada`" + `, until ` + "`valid`" + ` is
  true.
- For a song open in Studio, call ` + "`studio_status`" + ` through MCP or run
  ` + "`cicada mcp --call studio_status`" + ` here. Preview edits with
  ` + "`studio_propose`" + ` and save through ` + "`studio_apply`" + ` with the preview's two
  revisions, generation and a fresh request ID as described below. Use
  ` + "`studio_transport`" + ` for playback and macro gestures. Use ` + "`studio_sound`" + ` to
  record a macro, morph two presets or bind a running plugin. Its ` + "`presets`" + `
  and ` + "`rack`" + ` actions list available sounds and plugin controls.
  Pass tool arguments as JSON after the
  tool name or use ` + "`-`" + ` to read them from standard input.
- For a closed score, change one revision-checked batch at a time with
  ` + "`cicada apply main.cicada edit.json --write --json`" + `. Every write carries
  four preconditions in ` + "`edit.json`" + `: a fresh ` + "`request_id`" + ` (32 lowercase hex
  characters, one per logical write; save the full request and resend it
  unchanged on an unknown outcome—` + "`outcome`" + ` says which), ` + "`revision`" + `,
  ` + "`source_revision`" + ` and ` + "`generation`" + ` from the last
  ` + "`cicada check --json main.cicada`" + `. Stale preconditions under a fresh ID are
  refused and change nothing. Without ` + "`--write`" + `, ` + "`apply`" + ` prints the diff
  and writes nothing, and takes none of the four.
`
}

// ReferenceInputs are what the binary passes to BuildReference: the parts of
// the command line that package main holds.
type ReferenceInputs struct {
	Commands    []Command
	ApplyCodes  []string // the error codes of apply --json
	RenderCodes []string // the error codes of render --json
}

// referenceConventions is the reference's summary of the JSON conventions;
// docs/manual/agents.md has them in full.
const referenceConventions = `- With ` + "`--json`" + ` a command prints one JSON document on standard output, on
  success and on failure; its ` + "`schema`" + ` names the format and version, such as
  ` + "`cicada.check.v1`" + `. Within a version fields are only added.
- A failure has ` + "`error`" + ` with a stable ` + "`code`" + ` and a ` + "`message`" + `; the exit status is
  the same as without ` + "`--json`" + `.
- Keys are snake_case; a path inside the working folder is relative to it.
`

// BuildReference returns the core reference the binary prints with cicada
// agents reference: the quick start, the JSON conventions in brief, and one
// line for every command, edit intent, diagnostic code and effect route of
// this binary. Nothing in it is committed, so it is current by construction.
func BuildReference(in ReferenceInputs) string {
	var page strings.Builder
	page.WriteString("# Cicada core reference for agents\n\n")
	page.WriteString("The quick start, the JSON conventions in brief, then one line for every\n")
	page.WriteString("command, edit intent, diagnostic code and effect route of this binary, which\n")
	page.WriteString("builds this page from its own catalogs. `cicada help --json <command>` gives a\n")
	page.WriteString("command's usage and flags, and each format's `schema` names it; the manual page\n")
	page.WriteString("Agents and JSON output (`docs/manual/agents.md` in the source) describes every\n")
	page.WriteString("format in full.\n\n")
	page.WriteString("## Quick start\n\n" + withoutTitle(exampleMarkers.ReplaceAllString(QuickStart, "")) + "\n")
	page.WriteString("## JSON conventions\n\n" + referenceConventions + "\n")
	fmt.Fprintf(&page, "Error codes of `apply --json`: %s.\n\n", codeList(in.ApplyCodes))
	fmt.Fprintf(&page, "Error codes of `render --json`: %s.\n\n", codeList(in.RenderCodes))
	page.WriteString("## Commands\n\n`cicada help --json <command>` gives a command's usage and flags.\n\n")
	for _, command := range in.Commands {
		fmt.Fprintf(&page, "- `cicada %s`: %s\n", command.Name, command.Summary)
	}
	page.WriteString("\n## Edit intents\n\n`cicada intents --json <kind>` gives a kind's fields and examples.\n\n")
	for _, info := range edits.Catalog() {
		fmt.Fprintf(&page, "- `%s`: %s\n", info.Kind, oneLine(info.Meaning))
	}
	page.WriteString("\n## Diagnostic codes\n\n`cicada diagnostics --json <code>` gives a code's fix.\n\n")
	for _, code := range diagnostics.Catalog() {
		fmt.Fprintf(&page, "- `%s` (%s): %s\n", code.Code, strings.Join(code.Severities, ", "), oneLine(code.Meaning))
	}
	page.WriteString("\n## Effect routes\n\nWhere `addeffect` may put each kind. A send return takes no `inserton`;\nraise `param:<track>.send.<name>` instead.\n\n")
	page.WriteString("| Kind | Inserted on | Send return | Only in an insert chain |\n| --- | --- | --- | --- |\n")
	for _, route := range edits.EffectRoutes() {
		on := strings.Join(route.InsertOn, ", ")
		if on == "" {
			on = "none"
		}
		fmt.Fprintf(&page, "| `%s` | %s | %s | %s |\n", route.Kind, on, yes(route.Return), yes(route.InsertsOnly))
	}
	page.WriteString("\n## Studio native voices and analog FX\n\n")
	page.WriteString("Native-only modeled instruments and opt-in analog FX extensions (portable core\n")
	page.WriteString("WASM images keep legacy defaults and refuse non-legacy studio modes; run\n")
	page.WriteString("`cicada params <owner>` for full parameter ranges):\n\n")
	page.WriteString("### Native studio voices\n\n")
	page.WriteString("- `drums { kit = studio|vintage|rock|tight|jazz|trap|club|lofi|cinematic }` (`room`, `punch`, `width`, `tightness`, `tone`)\n")
	page.WriteString("- `piano { voicing = concert|felt|bright|upright }` (`brightness`, `felt`, `body`, `width`, `voices`)\n")
	page.WriteString("- `wavetable` (12 voices, `filter = svf|ladder|bandpass|highpass`, `drive`, `sub`, LFO)\n")
	page.WriteString("- `granular` (`source = shimmer|choir|glass|warm|air|cloud|tape_pad|crystal|sub_drone|vocal_halo`; live `shimmer`, `warmth`, `width`)\n")
	page.WriteString("- `bowed { section = violin|viola|cello|contrabass }` (`desks`, `dynamic`, `spread`, `cohesion`)\n")
	page.WriteString("- `brass { section = trumpet|mellophone|trombone|sousaphone|french_horn|tuba }` (`desks`, `dynamic`, `spread`, `cohesion`)\n")
	page.WriteString("- `bass { model = pbass|jbass|upright|fretless|pick_bass }` (`tone`, `body`, `pluck`, `damping`, `fret_noise`, `width`, `glide`)\n")
	page.WriteString("- `pluck { model = steel|nylon|clean|jazz|muted }` (`tone`, `body`, `pluck`, `damping`, `fret_noise`, `width`, `glide`)\n")
	page.WriteString("- `choir { section = mixed|soprano|alto|tenor|bass|air, vowel = aah|ooh|mmm|eeh|swell }` (`desks`, `breath`, `vibrato`, `warmth`, `spread`, `attack`, `release`)\n")
	page.WriteString("- `wind { model = flute|clarinet|oboe|alto_sax|tenor_sax }` (`breath`, `vibrato`, `brightness`, `glide`, `spread`)\n")
	page.WriteString("- `orch { model = harp|celesta|timpani|kalimba|glockenspiel }` (`tone`, `body`, `decay`, `width`)\n")
	page.WriteString("- `handperc { kit = studio|latin|acoustic|cinematic }` (11-lane drum patterns; `room`, `tightness`, `tone`, `width`)\n")
	page.WriteString("- `analog { model = prophet|juno|moog|rhodes|wurli|b3 }` (`tone`, `res`, `warmth`, `chorus`, `attack`, `release`, `width`, `glide`)\n")
	page.WriteString("- `solo { model = violin|cello|erhu|mandolin|koto|oud|sitar }` (`tone`, `body`, `vibrato`, `expression`, `width`, `glide`, `pitch_bend` in semitones; supports `~` slides, `pressure:`, `bend:`)\n")
	page.WriteString("- Live `automate` and `scene` overrides work on continuous controls of `analog`, `bass`, `pluck`, `choir`, `wind`, `orch`, `solo`, `wavetable`, and `granular`.\n\n")
	page.WriteString("### Opt-in studio analog FX modes\n\n")
	page.WriteString("- `reverb { mode = hall|plate|room|chamber|shimmer }` (`early`, `diffusion`, `mod`, `bass_decay`, `width`, `shimmer`)\n")
	page.WriteString("- `comp { character = vca|opto|fet, sc_highpass, warmth }`\n")
	page.WriteString("- `drive { mode = tape|console|tube|exciter, head_bump, bias, air }`\n")
	page.WriteString("- `delay { mode = tape|bbd|duck|shimmer, mod, duck, drive, width }`\n")
	page.WriteString("- `chorus { mode = juno|dimension|ensemble|flanger, warmth, feedback }`\n")
	page.WriteString("- `ampcab { model = twin|tweed|british|modern|svt, presence, spring, mic }`\n")
	page.WriteString("- `eq { character = pultec|neve|ssl|air, air, punch, warmth }`\n")
	page.WriteString("- `phaser { mode = vintage4|studio8|biphase, warmth }`\n")
	page.WriteString("- `limiter { mode = transparent|punch|analog, clip, link }`\n")
	return page.String()
}

func codeList(codes []string) string {
	quoted := make([]string, len(codes))
	for i, code := range codes {
		quoted[i] = "`" + code + "`"
	}
	return strings.Join(quoted, ", ")
}

func frontDoorRegion(quickstart string) string {
	loop, err := section(quickstart, "## The loop")
	if err != nil {
		loop = ""
	}
	loop = strings.TrimSpace(strings.TrimPrefix(loop, "## The loop"))
	if before, _, found := strings.Cut(loop, "\n\n"); found && strings.HasPrefix(loop, "1.") {
		loop = before
	}
	loop = strings.ReplaceAll(loop, "(next section)", "(the quick start's next section)")
	var region strings.Builder
	region.WriteString(regionBegin + "\n")
	region.WriteString("## Using Cicada to make music\n\n")
	region.WriteString("<!-- Generated from docs/manual/agent-quickstart.md; run " + FrontDoorCommand + " -->\n\n")
	region.WriteString("An agent that makes music with an installed `cicada` binary starts with\n")
	region.WriteString("`cicada agents`, which prints the quick start\n")
	region.WriteString("([docs/manual/agent-quickstart.md](docs/manual/agent-quickstart.md)). Its loop:\n\n")
	region.WriteString(loop + "\n\n")
	region.WriteString("`cicada agents reference` prints the core reference, which the binary builds\n")
	region.WriteString("from its own catalogs, and [llms.txt](llms.txt) lists the manual for agents.\n")
	region.WriteString(regionEnd)
	return region.String()
}

func replaceRegion(file, region string) (string, error) {
	start := strings.Index(file, regionBegin)
	end := strings.Index(file, regionEnd)
	if start < 0 || end < start {
		return "", fmt.Errorf("no %s ... %s region", regionBegin, regionEnd)
	}
	return file[:start] + region + file[end+len(regionEnd):], nil
}

func buildLLMs() string {
	var llms strings.Builder
	llms.WriteString("# Cicada\n\n")
	llms.WriteString("> Cicada is a music workstation in which a song is a readable text score. The\n")
	llms.WriteString("> same score renders to the same audio on every machine and in the browser.\n\n")
	llms.WriteString("An agent starts with `cicada agents`, which prints the quick start: write a\n")
	llms.WriteString("score, `cicada check --json`, `cicada render --json`, `cicada audition --json`,\n")
	llms.WriteString("then edit it with `cicada apply`. `cicada agents reference` prints the core\n")
	llms.WriteString("reference from the binary, and `make agent-front-door` builds llms-full.txt,\n")
	llms.WriteString("the full text of the pages outside Optional.\n")
	for _, section := range llmsSections {
		fmt.Fprintf(&llms, "\n## %s\n\n", section.name)
		for _, page := range section.pages {
			fmt.Fprintf(&llms, "- [%s](%s): %s\n", page.title, page.path, page.note)
		}
	}
	return llms.String()
}

var indexEntry = regexp.MustCompile(`(?m)^- \[[^\]]+\]\(([^)]+)\) — `)

// everyIndexedPagePlaced fails when a page of the manual index is in no
// section of llms.txt.
func everyIndexedPagePlaced(index string) error {
	placed := map[string]bool{}
	for _, section := range llmsSections {
		for _, page := range section.pages {
			placed[page.path] = true
		}
	}
	for _, match := range indexEntry.FindAllStringSubmatch(index, -1) {
		if page := "docs/manual/" + match[1]; !placed[page] {
			return fmt.Errorf("llms.txt: %s is in the manual index but in no section; add it to llmsSections", page)
		}
	}
	return nil
}

// BuildFull returns llms-full.txt: the quick start and the full text of every
// page llms.txt lists outside Optional, read from the repository at root.
func BuildFull(root string) ([]byte, error) {
	var full strings.Builder
	full.WriteString("# Cicada: the manual for agents\n\n")
	full.WriteString("<!-- Built by " + FrontDoorCommand + "; not committed. -->\n\n")
	full.WriteString("The full text of the manual pages that llms.txt lists outside Optional.\n")
	full.WriteString("Links are relative to the repository root.\n")
	for _, section := range llmsSections {
		if section.name == "Optional" {
			continue
		}
		for _, page := range section.pages {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(page.path)))
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&full, "\n# %s\n\n%s", page.path, compactPage(rebaseLinks(string(data), path.Dir(page.path), ".")))
		}
	}
	return []byte(full.String()), nil
}

// The source pages keep readable table padding and directives for the
// documentation tests. The concatenated manual needs neither. Preserve
// all prose, links, examples and other HTML comments.
var manualDirective = regexp.MustCompile(`^<!-- (agent-example(-file|-folder)?|theory-run|gen-run): [^\n]* -->$`)

func compactPage(page string) string {
	lines := strings.Split(compactExamples(page), "\n")
	out := lines[:0]
	fence := ""
	table := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if trimmed == fence {
				fence = ""
			}
		} else if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			table = false
		} else if manualDirective.MatchString(line) {
			continue
		} else if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			if !table && i+1 < len(lines) {
				divider := lines[i+1]
				table = strings.HasPrefix(divider, "|") && strings.Contains(divider, "-") && strings.Trim(divider, " |-:") == ""
			}
			if table && !strings.Contains(line, `\|`) {
				// A pipe inside a code span is not cell padding.
				cells := strings.Split(line, "|")
				for j, cell := range cells {
					if strings.Count(cell, "`")%2 != 0 {
						break
					}
					cells[j] = strings.TrimSpace(cell)
				}
				line = strings.Join(cells, "|")
			}
		} else {
			table = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// Preserve the manual and every example in llms-full.txt. Omit only
// insignificant JSON whitespace in complete fenced examples. Compact
// preserves number spellings, key order, escapes and strings verbatim.
var jsonExample = regexp.MustCompile("(?ms)^```json\n.*?\n```$")

func compactExamples(page string) string {
	return jsonExample.ReplaceAllStringFunc(page, func(block string) string {
		const open, close = "```json\n", "\n```"
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(block[len(open):len(block)-len(close)])); err != nil {
			return block // A partial example can include placeholders or comments.
		}
		return open + compact.String() + close
	})
}

// section returns the text of a page from the heading line to the next
// heading of the same or a higher level, outside fenced blocks. For a page's
// title (level 1) it is the page's opening, up to its first section.
func section(text, heading string) (string, error) {
	level := max(strings.Count(strings.Fields(heading)[0], "#"), 2)
	lines := strings.Split(text, "\n")
	start := -1
	fenced := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if fenced {
			continue
		}
		if start < 0 {
			if line == heading {
				start = i
			}
			continue
		}
		if hashes := len(line) - len(strings.TrimLeft(line, "#")); hashes > 0 && hashes <= level && strings.HasPrefix(line[hashes:], " ") {
			return strings.TrimRight(strings.Join(lines[start:i], "\n"), "\n") + "\n", nil
		}
	}
	if start < 0 {
		return "", fmt.Errorf("no heading %q", heading)
	}
	return strings.TrimRight(strings.Join(lines[start:], "\n"), "\n") + "\n", nil
}

// demote adds one level to every heading outside fenced blocks.
func demote(text string) string {
	lines := strings.Split(text, "\n")
	fenced := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "#") {
			lines[i] = "#" + line
		}
	}
	return strings.Join(lines, "\n")
}

// withoutTitle drops a page's first heading line and the blank lines after it.
func withoutTitle(text string) string {
	if strings.HasPrefix(text, "#") {
		_, text, _ = strings.Cut(text, "\n")
	}
	return demote(strings.TrimLeft(text, "\n"))
}

var markdownLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// exampleMarkers are the lines of the quick start that the documentation
// harness reads (agent-example markers and the blank line after each); the
// reference leaves them out.
var exampleMarkers = regexp.MustCompile(`(?m)^<!-- agent-example[^>]*-->\n\n?`)

// rebaseLinks rewrites relative links of text, written for a page in from,
// so they resolve from the folder to (both relative to the repository root).
func rebaseLinks(text, from, to string) string {
	return markdownLink.ReplaceAllStringFunc(text, func(link string) string {
		target := link[2 : len(link)-1]
		if strings.Contains(target, "://") || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "mailto:") {
			return link
		}
		file, anchor, _ := strings.Cut(target, "#")
		rebased := relative(to, path.Join(from, file))
		if anchor != "" {
			rebased += "#" + anchor
		}
		return "](" + rebased + ")"
	})
}

// relative returns the slash path of target relative to the folder dir.
func relative(dir, target string) string {
	dirParts := strings.Split(path.Clean(dir), "/")
	targetParts := strings.Split(path.Clean(target), "/")
	if dirParts[0] == "." {
		dirParts = nil
	}
	common := 0
	for common < len(dirParts) && common < len(targetParts)-1 && dirParts[common] == targetParts[common] {
		common++
	}
	var parts []string
	for range dirParts[common:] {
		parts = append(parts, "..")
	}
	return strings.Join(append(parts, targetParts[common:]...), "/")
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
