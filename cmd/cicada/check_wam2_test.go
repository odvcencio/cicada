package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckWAM2(t *testing.T) {
	path := writeBrowserScore(t, acidSource(2))
	for _, tc := range []struct{ track, want string }{{"", "t0"}, {"t1", "t1"}, {"missing", ""}} {
		args := []string{path, "--json", "--profile", "wam2"}
		if tc.track != "" {
			args = append(args, "--midi-track", tc.track)
		}
		var out, stderr bytes.Buffer
		err := checkCommand(args, &out, &stderr)
		var doc checkDocument
		if json.Unmarshal(out.Bytes(), &doc) != nil || len(doc.Scores) != 1 || doc.Profile != "wam2" || doc.Valid != (tc.want != "") || (err == nil) != doc.Valid {
			t.Fatalf("args %v: %v %s %s", args, err, stderr.String(), out.String())
		}
		p := doc.Scores[0].WAM2
		if p == nil || p.Tracks != 2 || p.MIDITrack != tc.want || p.Images["44100"] <= 0 || p.Images["48000"] <= 0 || p.Images["96000"] <= 0 || doc.Scores[0].Browser != nil {
			t.Fatalf("unexpected report for %v: %+v", args, p)
		}
		if !doc.Valid && (!strings.Contains(out.String(), "MIDI track") || doc.Errors == 0) {
			t.Fatalf("missing refusal: %s", out.String())
		}
	}
	if _, _, err := parseCheckArgs([]string{"--profile", "browser", "--midi-track", "t1", path}); err == nil {
		t.Fatal("ignored MIDI selection")
	}
}

func TestCheckWAM2Text(t *testing.T) {
	var out, stderr bytes.Buffer
	path := writeBrowserScore(t, acidSource(1))
	if err := checkCommand([]string{"--profile", "wam2", path}, &out, &stderr); err != nil || !strings.Contains(out.String(), "MIDI input t0") || !strings.Contains(out.String(), "96000 Hz image") {
		t.Fatalf("%v: %s %s", err, out.String(), stderr.String())
	}
}
