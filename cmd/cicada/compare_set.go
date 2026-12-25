package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/render"
)

// compare-set (CICADA-17): export a reproducible comparison set for a
// score: matched-gain master + stems, section solos, isolated release,
// events.json and provenance.json (see render.ExportComparisonSet).
// Wired into main's early dispatch alongside wam2/director/game-score
// via runCompareSet below.
//
// Usage: cicada compare-set [-o dir] [-rate 48000] [-bits 16]
//        [-bars N] [-tail 0.5] [-lufs -14] [-true-peak -1] [-json] <score>

func compareSetCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compare-set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outDir := fs.String("o", "", "output directory for the comparison set")
	outDirLong := fs.String("out", "", "output directory (alias for -o)")
	rate := fs.Int("rate", 48000, "sample rate")
	bits := fs.Int("bits", 16, "output bits (16, 24 or 32)")
	bars := fs.Int("bars", 0, "bars to render (0 = whole song)")
	tail := fs.Float64("tail", 0.5, "tail seconds")
	lufs := fs.Float64("lufs", -14, "integrated loudness target (LUFS)")
	ceiling := fs.Float64("true-peak", -1, "true-peak ceiling (dBTP)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	// Also accept a leading score as other commands do. flag stops at a positional
	// argument, so take that score out before parsing any trailing flags.
	var path string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if path == "" && fs.NArg() == 1 {
		path = fs.Arg(0)
	} else if path == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: cicada compare-set [-o dir] [-json] <score>")
		return 2
	}
	dir := *outDir
	if dir == "" {
		dir = *outDirLong
	}
	if dir == "" {
		base := "comparison"
		if stem := filepath.Base(path); stem != "" && stem != "." {
			dir = stem + "-" + base
		} else {
			dir = base
		}
	}
	inspection, err := inspectScore(path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if hasDiagnosticErrors(inspection.diagnostics) {
		for _, d := range inspection.diagnostics {
			if d.Severity == "error" {
				fmt.Fprintln(stderr, d.Error())
			}
		}
		return 1
	}
	report, err := render.ExportComparisonSet(inspection.semantic, render.ComparisonOptions{
		Dir: dir, OutputDir: dir, SampleRate: *rate, Bits: *bits,
		Bars: *bars, TailSec: *tail, LoudnessTargetLUFS: *lufs,
		TruePeakCeilingDBTP: *ceiling,
		AssetRoot: inspection.root(path), AssetDir: inspection.root(path),
		Score: inspection.score,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		data, _ := json.MarshalIndent(report, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	fmt.Fprintf(stdout, "comparison set: %s\n", report.Dir)
	fmt.Fprintf(stdout, "master: %s\n", report.Master)
	fmt.Fprintf(stdout, "matched stems: %d, sections: %d, events: %d\n", len(report.MatchedStems), len(report.Sections), report.EventCount)
	fmt.Fprintf(stdout, "matched gain: %.2f dB (target %.1f LUFS, ceiling %.1f dBTP)\n", report.MatchedGainDB, report.TargetLUFS, report.TruePeakCeilingDBTP)
	fmt.Fprintf(stdout, "isolated release: %s\nprovenance: %s\n", report.IsolatedRelease, report.ProvenancePath)
	return 0
}

// runCompareSet is the os.Exit-shaped entry point for main dispatch.
func runCompareSet(args []string) int {
	return compareSetCommand(args, os.Stdout, os.Stderr)
}
