package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/render"
)

func inTempWorkingDirectory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	return dir
}

func TestNewProjectIsFormattedAndChecksWithStarterTracksAndScenes(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("fresh", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	projectDir := filepath.Join(root, "fresh")
	if err := os.Chdir(projectDir); err != nil {
		t.Fatal(err)
	}
	if err := formatProjectCommand(true, &stdout, &stderr); err != nil {
		t.Fatalf("cicada fmt --check: %v\n%s", err, stderr.String())
	}
	mainPath := filepath.Join(root, "fresh", "main.cicada")
	if err := checkCommand(nil, &stdout, &stderr); err != nil {
		t.Fatalf("cicada check: %v\n%s", err, stderr.String())
	}
	inspection, err := inspectScore(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if hasDiagnosticErrors(inspection.diagnostics) {
		t.Fatalf("starter diagnostics: %+v", inspection.diagnostics)
	}
	if len(inspection.score.Tracks) != 3 || len(inspection.score.Scenes) != 2 {
		t.Fatalf("starter has %d tracks and %d scenes", len(inspection.score.Tracks), len(inspection.score.Scenes))
	}
	trackKinds := map[string]string{}
	for _, track := range inspection.score.Tracks {
		trackKinds[track.Name] = track.Kind
	}
	if trackKinds["drums"] != "drums" || trackKinds["bass"] != "fm_bass" || trackKinds["chords"] != "poly_keys" {
		t.Fatalf("starter tracks: %v", trackKinds)
	}
	if bytes.Contains(inspection.source, []byte("steps = 16")) {
		t.Fatal("starter has a redundant steps = 16 header")
	}
	if bytes.Contains(bytes.ToLower(inspection.source), []byte("acid")) {
		t.Fatalf("starter names the acid voice:\n%s", inspection.source)
	}
	// The two scenes must differ, or the song has no break.
	sceneBindings := func(index int) map[string]string {
		bound := map[string]string{}
		for _, binding := range inspection.score.Scenes[index].Bindings {
			bound[binding.Track] = binding.Pattern
		}
		return bound
	}
	if reflect.DeepEqual(sceneBindings(0), sceneBindings(1)) {
		t.Fatal("starter scenes main and break bind the same patterns")
	}
	// A new project must need no migration: fix --check reports "already fixed".
	if err := fixCommand([]string{mainPath, "--check"}); err != nil {
		t.Fatalf("cicada fix --check on a new project: %v", err)
	}
	// The three starter tracks must fit the browser profile's track and voice
	// limits. The profile does not tell you that fm_bass and poly_keys also need
	// the separate keyboard module, which the core-kernel browser demo lacks.
	var profile bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser"}, &profile, &stderr); err != nil {
		t.Fatalf("cicada check --profile browser: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(profile.String(), "3 of 16 tracks") {
		t.Fatalf("browser profile report: %s", profile.String())
	}
	ignore, err := os.ReadFile(filepath.Join(root, "fresh", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{".cicada-studio-*", "*.revision", ".cicada/", "cicada.local"} {
		if !strings.Contains(string(ignore), pattern) {
			t.Errorf(".gitignore is missing %q", pattern)
		}
	}
}

// TestNewProjectPassesEveryCheckProfile keeps what cicada new writes valid
// under every check profile, with and without --json: a new project must
// not start with an error, however it will be played. (A master limiter
// would let the starter render to a loudness target, but a browser image
// cannot carry a master insert, so the starter has none.)
func TestNewProjectPassesEveryCheckProfile(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("fresh", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Join(root, "fresh")); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []string{profileDesktop, profileBrowser} {
		for _, args := range [][]string{{"--profile", profile}, {"--profile", profile, "main.cicada"}, {"--profile", profile, "--json", "main.cicada"}} {
			var stdout, stderr bytes.Buffer
			if err := checkCommand(args, &stdout, &stderr); err != nil {
				t.Fatalf("cicada check %v on a new project: %v\n%s%s", args, err, stdout.String(), stderr.String())
			}
		}
	}
}

func TestManualMixingExampleWorksInFreshProject(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("fresh", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(repositoryRoot(), "docs", "manual", "next-level.md")
	examples, err := readDocumentationExamples(docPath)
	if err != nil {
		t.Fatal(err)
	}
	var source string
	for _, example := range examples {
		if example.kind == "cicada" {
			source = example.source
			break
		}
	}
	if source == "" {
		t.Fatal("next-level manual has no runnable Cicada mixing example")
	}
	mainPath := filepath.Join(root, "fresh", "main.cicada")
	if err := os.WriteFile(mainPath, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	if err := fixCommand([]string{mainPath}); err != nil {
		t.Fatalf("cicada fix: %v", err)
	}
	if err := checkPaths([]string{mainPath}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("cicada check after fix: %v", err)
	}
	inspection, err := inspectScore(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	var wav bytes.Buffer
	if _, err := render.WAV(inspection.score, render.Options{SampleRate: 48_000, Bits: 32, Bars: 1, TailSec: 0, Block: 4096}, &wav); err != nil {
		t.Fatalf("cicada render after fix and check: %v", err)
	}
	if wav.Len() < 44 {
		t.Fatalf("render returned only %d WAV bytes", wav.Len())
	}
}

func TestNewCommandTemplatesAndList(t *testing.T) {
	root := inTempWorkingDirectory(t)

	// --list-templates --json returns all 10 templates.
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	cmdErr := newCommand([]string{"--list-templates", "--json"})
	_ = w.Close()
	os.Stdout = origStdout
	if cmdErr != nil {
		t.Fatalf("new --list-templates --json failed: %v", cmdErr)
	}
	var listOut bytes.Buffer
	_, _ = listOut.ReadFrom(r)
	var listDoc newDocument
	if err := json.Unmarshal(listOut.Bytes(), &listDoc); err != nil {
		t.Fatalf("decode --list-templates --json: %v\n%s", err, listOut.String())
	}
	if listDoc.Schema != newSchema || len(listDoc.Templates) != 10 {
		t.Fatalf("expected 10 templates in %s, got %+v", newSchema, listDoc)
	}

	// --template accepts keyword aliases and IDs.
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w2
	cmdErr = newCommand([]string{"--template", "jungle", "--json", "my-dnb"})
	_ = w2.Close()
	os.Stdout = origStdout
	if cmdErr != nil {
		t.Fatalf("new --template jungle --json my-dnb failed: %v", cmdErr)
	}
	var createOut bytes.Buffer
	_, _ = createOut.ReadFrom(r2)
	var createDoc newDocument
	if err := json.Unmarshal(createOut.Bytes(), &createDoc); err != nil {
		t.Fatalf("decode new --template --json: %v\n%s", err, createOut.String())
	}
	if createDoc.Template != "liquid-jungle" || createDoc.Project != "my-dnb" {
		t.Fatalf("unexpected template createDoc: %+v", createDoc)
	}
	scorePath := filepath.Join(root, "my-dnb", "main.cicada")
	var checkOut, checkErr bytes.Buffer
	if err := checkPathsProfile([]string{scorePath}, profileDesktop, &checkOut, &checkErr); err != nil {
		t.Fatalf("templated project check failed: %v\n%s\n%s", err, checkOut.String(), checkErr.String())
	}

	// Unknown template fails cleanly.
	if err := newCommand([]string{"--template", "polka-core", "bad-proj"}); err == nil {
		t.Fatal("expected unknown template error")
	}
}
