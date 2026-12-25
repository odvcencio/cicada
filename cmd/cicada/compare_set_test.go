package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareSetScorePosition(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.cicada")
	for _, args := range [][]string{{missing, "--json", "-rate", "48000"}, {"--json", "-rate", "48000", missing}} {
		var stderr bytes.Buffer
		if code := compareSetCommand(args, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "missing.cicada") {
			t.Fatalf("%v did not reach the requested score: exit %d, %s", args, code, stderr.String())
		}
	}
	for _, args := range [][]string{{missing, "-o"}, {missing, "--json", "extra.cicada"}, {"--json"}} {
		if code := compareSetCommand(args, io.Discard, io.Discard); code != 2 {
			t.Fatalf("%v: expected usage error, got %d", args, code)
		}
	}
}
