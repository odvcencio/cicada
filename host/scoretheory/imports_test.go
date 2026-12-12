package scoretheory

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImportsAndFloats checks the package's two layering rules: no non-test
// file imports render or host/scoreaudition, and only fourier.go
// may hold real numbers.
func TestImportsAndFloats(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "m31labs.dev/cicada/render" || path == "m31labs.dev/cicada/host/scoreaudition" {
				t.Errorf("%s imports %s", file, path)
			}
		}
		if file == "fourier.go" {
			continue
		}
		data, _ := os.ReadFile(file)
		if strings.Contains(string(data), "float32") || strings.Contains(string(data), "float64") {
			t.Errorf("%s holds a real number type; only fourier.go may", file)
		}
	}
}
