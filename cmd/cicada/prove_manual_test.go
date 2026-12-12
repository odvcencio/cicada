package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docs/manual/prove.md shows scores, outputs and numbers. The command blocks
// run against the binary in internal/agentsuite (make test-agent-surface);
// these tests keep the rest of the page equal to the command:
//
//   - the scores the page shows are the files of testdata/prove;
//   - the table of thresholds is the command's;
//   - the statements and the limits are the document's;
//   - every number the text states is what the command prints.

const proveManualPath = "docs/manual/prove.md"

func proveManual(t testing.TB) string { return pageText(t, proveManualPath) }

func squash(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(text, "`", "")), " ")
}

func TestProveManualScoresAreTheTestScores(t *testing.T) {
	text := proveManual(t)
	found := map[string]bool{}
	for _, m := range regexp.MustCompile("(?s)<!-- agent-example-file: ([^ ]+) -->\n\n```cicada\n(.*?)```").FindAllStringSubmatch(text, -1) {
		name, body := m[1], m[2]
		data, err := os.ReadFile(filepath.Join("testdata", "prove", name))
		if err != nil {
			t.Errorf("the page shows %s, which testdata/prove does not hold: %v", name, err)
			continue
		}
		if string(data) != body {
			t.Errorf("the page's %s differs from testdata/prove/%s", name, name)
		}
		found[name] = true
	}
	for _, name := range []string{"glass_bell.cicada", "bell_keys.cicada", "skips.cicada", "riser.cicada", "clash.cicada", "release.cicada", "kick_in_key.cicada", "odd_hit.cicada", "shaker.cicada", "kick_off_key.cicada", "sync_lead.cicada", "kick_sweep_60ms.cicada"} {
		if !found[name] {
			t.Errorf("the page does not show %s", name)
		}
	}
}

func TestProveManualThresholdTable(t *testing.T) {
	text := proveManual(t)
	_, after, ok := strings.Cut(text, "### The thresholds\n")
	if !ok {
		t.Fatal("the page has no table of thresholds")
	}
	var rows []string
	for _, line := range strings.Split(after, "\n") {
		if strings.HasPrefix(line, "|") {
			rows = append(rows, line)
		} else if len(rows) > 0 {
			break
		}
	}
	if len(rows) != 2+len(proveThresholdRows) {
		t.Fatalf("the table has %d lines, want %d", len(rows), 2+len(proveThresholdRows))
	}
	for i, row := range proveThresholdRows {
		cells := tableCells(rows[2+i])
		want := []string{"`" + row.Flag + "`", trimFloat(row.Default), fmt.Sprintf("%s to %s", trimFloat(row.Min), trimFloat(row.Max)), row.Unit}
		if strings.Join(cells, "|") != strings.Join(want, "|") {
			t.Errorf("row %d = %v, the command's threshold is %v", i+1, cells, want)
		}
	}
	// The defaults the command echoes are the table's.
	_, doc, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	th := doc.Thresholds
	got := []float64{th.Cents, th.FundamentalFloorDB, th.PartialFloorDB, th.SharePercent, th.PartialCents, th.TailMs, th.KickCents}
	for i, row := range proveThresholdRows {
		if got[i] != row.Default {
			t.Errorf("%s: the command echoes %v, the table says %v", row.Flag, got[i], row.Default)
		}
	}
}

func TestProveManualStatementsAndLimits(t *testing.T) {
	text := squash(proveManual(t))
	_, doc, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	for _, g := range doc.Guarantees {
		if !strings.Contains(text, "| "+g.ID+" | "+g.Statement+" |") {
			t.Errorf("the page's table does not give %s with the statement %q", g.ID, g.Statement)
		}
	}
	for _, limit := range doc.Limits {
		if !strings.Contains(text, squash(limit)) {
			t.Errorf("the page does not state the limit %q", limit)
		}
	}
	for _, sentence := range []string{
		"A proof here means: each statement was checked for the notes and hits it could judge in this exact score revision (a track passes a measured statement when at least --share percent of the notes judged pass it, and the skipped notes are counted and named), and the render is the same on every machine. It does not mean a listener will like the song.",
	} {
		if !strings.Contains(text, sentence) {
			t.Errorf("the page does not say %q", sentence)
		}
	}
}

func TestProveManualNumbers(t *testing.T) {
	text := proveManual(t)
	_, bell, _ := proveJSON(t, proveScorePath("bell_keys.cicada"))
	harmonic := bell.guarantee(t, "pitch.harmonic_partials")
	bellLoudest := bell.guarantee(t, "pitch.loudest_is_written")
	w := harmonic.Tracks[0].Witnesses[0]
	voice := bell.Voices[0]
	for _, want := range []string{
		fmt.Sprintf("`pitch.harmonic_partials` fails on %d of %d notes of the track `hook`", harmonic.Failed, harmonic.Checked),
		fmt.Sprintf("%d of the %d notes are shared", bellLoudest.SkippedByReason["shared"], bellLoudest.Checked+bellLoudest.Skipped),
		fmt.Sprintf("holds on the %d notes it could judge", bellLoudest.Checked),
		fmt.Sprintf("its loudest partial is %s at %.3f times the written frequency", w.Loudest.Name, w.Loudest.Ratio),
		fmt.Sprintf("the median written pitch sits %.1f dB under the loudest", -*voice.WrittenVsLoudestDBMedian),
		fmt.Sprintf("the loudest partial is usually %.2f times the written one", voice.LoudestRatio),
	} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), want) {
			t.Errorf("the page does not say %q", want)
		}
	}
	// The rest of the page's text is about the glass-bell score and the skips.
	_, glass, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	g := glass.guarantee(t, "pitch.sounds_written")
	if want := fmt.Sprintf("%d notes\non 1 track, none skipped", g.Checked); !strings.Contains(text, want) || g.Skipped != 0 {
		t.Errorf("the page does not say %q for the glass-bell score", want)
	}
	_, skips, _ := proveJSON(t, proveScorePath("skips.cicada"))
	s := skips.guarantee(t, "pitch.sounds_written")
	if want := fmt.Sprintf("Six notes are measured and %d are skipped", s.Skipped); !strings.Contains(text, want) || s.Checked != 6 {
		t.Errorf("the page does not say %q (measured %d)", want, s.Checked)
	}
}
