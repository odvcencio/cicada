package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A render too short to measure loudness, whose peak is over the ceiling, must
// not leave a file at the output path whatever the shortfall reason code.
func TestExportSafetyUnmeasurableOverCeilingLeavesNoFile(t *testing.T) {
	ignoreGain(t)
	score := writeSafetyScore(t, strings.Replace(exportSafetyHotScore, "tempo 120", "tempo 300\nmeter 1/4", 1))
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--loudness", "-14", "--true-peak-max", "-1", "--bars", "1", "--tail", "0s")
	var stdout, stderr bytes.Buffer
	code := renderJSONCommand("render", score, out, opts, target, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("a render over its ceiling succeeded: %s", stdout.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("an over-ceiling file was left at the output path: %v\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "loudness_unmeasurable") {
		t.Skipf("the render did not reach the unmeasurable branch: %s", stdout.String())
	}
}

func TestStemsRefuseTruePeakMax(t *testing.T) {
	_, _, _, err := parseRenderArgs([]string{"-o", t.TempDir(), "--true-peak-max", "-1"}, 32, nil)
	if err == nil || !strings.Contains(err.Error(), "--true-peak-max") {
		t.Fatalf("want a usage error naming --true-peak-max, got %v", err)
	}
}
