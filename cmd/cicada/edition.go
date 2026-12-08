package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/internal/agentguide"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/internal/styles"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func scoreEdition(scorePath string) (int, string, error) {
	return edition.ScoreEdition(scorePath)
}

func parseManifest(data []byte) (int, error) {
	return edition.ParseManifest(data)
}

func checkScoreEdition(path string) error {
	_, _, err := scoreEdition(path)
	return err
}

func parseScoreForPath(path string, source []byte) (*notation.Score, []notation.Diagnostic, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	return project.LoadScore(path, map[string][]byte{absolute: source})
}

// newSchema names the format of cicada new --json.
const newSchema = "cicada.new.v1"

const newUsage = "usage: cicada new [--template <id>] [--json] <name>\n       cicada new --list-templates [--json]"

// newDocument is cicada new --json: the project folder, its score, every file
// written (sorted), and whether one of them is the project's AGENTS.md.
type newDocument struct {
	Schema          string              `json:"schema"`
	Project         string              `json:"project,omitempty"`
	Score           string              `json:"score,omitempty"`
	Template        string              `json:"template,omitempty"`
	Templates       []createStarterMeta `json:"templates,omitempty"`
	Styles          []styleListEntry    `json:"styles,omitempty"`
	Style           string              `json:"style,omitempty"`
	NativeOnly      bool                `json:"native_only,omitempty"`
	Files           []string            `json:"files,omitempty"`
	AgentsMDWritten bool                `json:"agents_md_written"`
	Error           *jsonError          `json:"error,omitempty"`
}

func newCommand(args []string) error {
	asJSON := hasJSONFlag(args)
	listTemplates := false
	templateQuery := ""
	var names []string
	fail := func(code string, err error) error {
		if asJSON {
			if writeErr := writeAgentJSON(os.Stdout, newDocument{Schema: newSchema, Error: &jsonError{Code: code, Message: err.Error()}}); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json" || arg == "--json=true":
			continue
		case arg == "--list-templates" || arg == "--list-templates=true":
			listTemplates = true
		case arg == "--template":
			if i+1 >= len(args) {
				return fail("usage", fmt.Errorf("%s", newUsage))
			}
			i++
			templateQuery = args[i]
		case strings.HasPrefix(arg, "--template="):
			templateQuery = strings.TrimPrefix(arg, "--template=")
		default:
			names = append(names, arg)
		}
	}
	if listTemplates {
		if len(names) != 0 || templateQuery != "" {
			return fail("usage", fmt.Errorf("%s", newUsage))
		}
		metas := make([]createStarterMeta, len(createStarters))
		for i, s := range createStarters {
			metas[i] = s.createStarterMeta
		}
		if asJSON {
			return writeAgentJSON(os.Stdout, newDocument{Schema: newSchema, Templates: metas, Styles: styleList()})
		}
		for _, m := range metas {
			fmt.Printf("%-18s  %-20s  %3d BPM  %-9s  %s\n", m.ID, m.Title, m.BPM, m.Key, m.Description)
		}
		if entries := styleList(); len(entries) > 0 {
			fmt.Println("\nstyles (cicada new --template <id>):")
			for _, e := range entries {
				fmt.Printf("%-18s  %-20s  %3d BPM  %s\n", e.ID, e.Name, e.TempoBPM, e.Key)
			}
		}
		return nil
	}
	if len(names) != 1 || strings.HasPrefix(names[0], "-") {
		return fail("usage", fmt.Errorf("%s", newUsage))
	}
	starterID := ""
	var style *styles.StyleCard
	if strings.TrimSpace(templateQuery) != "" {
		starter, card, ok := resolveTemplate(templateQuery)
		if !ok {
			return fail("unknown_template", unknownTemplateError(templateQuery))
		}
		starterID, style = starter.ID, card
	}
	name := names[0]
	files, err := newProjectFilesWithTemplate(name, starterID, os.WriteFile)
	if err != nil {
		switch {
		case !edition.ValidProjectName(name):
			return fail("invalid_name", err)
		case errors.Is(err, os.ErrExist):
			return fail("destination_exists", err)
		}
		return fail("write", err)
	}
	nativeOnly := style != nil && style.Starter.NativeOnly
	if nativeOnly {
		fmt.Fprintln(os.Stderr, nativeOnlyNewNote)
	}
	if !asJSON {
		fmt.Println(filepath.Join(name, "main.cicada"))
		return nil
	}
	document := newDocument{Schema: newSchema, Project: jsonPath(name), Score: jsonPath(filepath.Join(name, "main.cicada")), Template: starterID, NativeOnly: nativeOnly}
	if style != nil {
		document.Style = style.ID
	}
	for _, file := range files {
		document.Files = append(document.Files, jsonPath(file))
		document.AgentsMDWritten = document.AgentsMDWritten || filepath.Base(file) == "AGENTS.md"
	}
	sort.Strings(document.Files)
	return writeAgentJSON(os.Stdout, document)
}

// resolveStarterTemplate finds a starter by exact starter id, then exact style
// id, then keyword alias (see resolveTemplate).
func resolveStarterTemplate(query string) (createStarter, bool) {
	starter, _, ok := resolveTemplate(query)
	return starter, ok
}

func renderStarterTemplateSource(starter createStarter, title string) string {
	src := starter.Source
	if strings.TrimSpace(title) != "" {
		lines := strings.Split(src, "\n")
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "title ") {
				lines[i] = "title " + strconv.Quote(strings.TrimSpace(title))
				break
			}
		}
		src = strings.Join(lines, "\n")
	}
	return src
}

// starterBody is the score `cicada new` writes after its title line: drums, an
// FM bass line and poly-keys chords, in two scenes that differ so the song has
// a break. It is already formatted and passes `cicada fix --check`, which is
// why the break stops the drums with `stop`, the canonical word, not `off`.
// examples/first-song holds the same score under a fixed title, and
// TestStarterMatchesFirstSongExample keeps the two identical.
const starterBody = `
tempo 120

key a minor

track drums drums {}

track bass fm_bass {}

track chords poly_keys {
  octave = 3
}

pattern beat drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.x.
}

pattern pulse {
  1 . . 1 . . 1 . 6, . . 6, . . 7, .
}

pattern progression {
  [1 3 5] - - - - - - . [6, 1 3] - - - - - - .
}

scene main {
  drums = beat
  bass = pulse
  chords = progression
}

scene break {
  drums = stop
  bass = pulse
  chords = progression
}

song {
  main*4
  break*4
}
`

func newProject(name string, writeFile func(string, []byte, os.FileMode) error) error {
	_, err := newProjectFiles(name, writeFile)
	return err
}

// newProjectFiles creates the project and returns the files it wrote.
func newProjectFiles(name string, writeFile func(string, []byte, os.FileMode) error) ([]string, error) {
	return newProjectFilesWithTemplate(name, "", writeFile)
}

// newProjectFilesWithTemplate creates the project using either the default
// browser-safe starter or a named curated template.
func newProjectFilesWithTemplate(name, templateID string, writeFile func(string, []byte, os.FileMode) error) ([]string, error) {
	if !edition.ValidProjectName(name) {
		return nil, fmt.Errorf("project name must use letters, digits, hyphen, or underscore")
	}
	var main []byte
	if templateID != "" {
		starter, ok := resolveStarterTemplate(templateID)
		if !ok {
			return nil, fmt.Errorf("unknown template %q", templateID)
		}
		main = []byte(renderStarterTemplateSource(starter, name))
	} else {
		main = []byte("title \"" + name + "\"\n" + starterBody)
	}
	target, err := filetarget.Create(name)
	if err != nil {
		return nil, err
	}
	dir := target.Physical
	if err := os.Mkdir(dir, 0755); err != nil {
		return nil, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(filepath.Join(dir, "main.cicada"))
			_ = os.Remove(filepath.Join(dir, "cicada.mod"))
			_ = os.Remove(filepath.Join(dir, ".gitignore"))
			_ = os.Remove(filepath.Join(dir, "AGENTS.md"))
			_ = os.Remove(dir)
		}
	}()
	manifest := []byte("project " + name + "\ncicada 2\n")
	document, err := notation.ParseDocument(main)
	if err != nil {
		return nil, err
	}
	main, err = notation.Format(document)
	if err != nil {
		return nil, err
	}
	gitignore := []byte(".cicada-studio-*\n*.revision\n.cicada/\ncicada.local\n")
	files := []string{filepath.Join(name, "cicada.mod"), filepath.Join(name, "main.cicada"), filepath.Join(name, ".gitignore")}
	for i, data := range [][]byte{manifest, main, gitignore} {
		if err := writeFile(filepath.Join(dir, filepath.Base(files[i])), data, 0644); err != nil {
			return nil, err
		}
	}
	// An agent that opens the project reads its AGENTS.md first: a short
	// pointer to the quick start of the installed binary. One already there
	// is never replaced.
	if _, err := os.Lstat(filepath.Join(dir, "AGENTS.md")); errors.Is(err, os.ErrNotExist) {
		if err := writeFile(filepath.Join(dir, "AGENTS.md"), []byte(agentguide.ProjectAgents()), 0644); err != nil {
			return nil, err
		}
		files = append(files, filepath.Join(name, "AGENTS.md"))
	}
	complete = true
	return files, nil
}
