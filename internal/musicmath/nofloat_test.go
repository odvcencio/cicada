package musicmath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoFloats checks that no non-test file of the package names a real
// number type. The words are built in pieces so this file does not match.
func TestNoFloats(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	words := []string{"float" + "32", "float" + "64"}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, w := range words {
			if strings.Contains(string(data), w) {
				t.Errorf("%s contains %s", f, w)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no non-test files found")
	}
}
