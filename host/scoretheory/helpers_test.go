package scoretheory

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// repoRoot is the repository's folder.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// loadFile reads, parses and compiles one score file. ok is false when the
// score has errors (some scores under examples need files a test does not set up).
func loadFile(t testing.TB, path string) (*notation.Score, *project.Project, bool) {
	t.Helper()
	sources, err := project.ReadSources(path, nil)
	if err != nil {
		return nil, nil, false
	}
	score, diagnostics := sources.Parse()
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Logf("%s: %s", path, d.Error())
			return nil, nil, false
		}
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		for _, d := range diagnostics {
			t.Logf("%s: %s", path, d.Error())
		}
		return nil, nil, false
	}
	return score, p, true
}

// mustRead reads a score file or fails the test.
func mustRead(t testing.TB, path string, o Options) *Report {
	t.Helper()
	score, p, ok := loadFile(t, path)
	if !ok {
		t.Fatalf("%s does not compile", path)
	}
	r, err := ReadProject(score, p, o)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return r
}

func demoPath() string { return filepath.Join("testdata", "demo.cicada") }

// writeScore writes a score into a temporary folder and returns its path.
func writeScore(t testing.TB, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
