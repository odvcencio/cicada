package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// explain answers for the effects and voices that once had no entry: it named
// "unknown semantic construct" for all four.
func TestExplainAnswersForMultibandPhaserWavetableAndGranular(t *testing.T) {
	for name, want := range map[string]struct {
		kind  string
		first string
		count int
	}{
		"multiband": {"effect", "multiband.low_xover", 13},
		"phaser":    {"effect", "phaser.rate", 7},
		"bitcrush":  {"effect", "bitcrush.bits", 3},
		"clipper":   {"effect", "clipper.ceiling", 5},
		"wavetable": {"voice", "wavetable.table", 13},
		"granular":  {"voice", "granular.source", 13},
	} {
		var stdout bytes.Buffer
		if err := explainCommand([]string{name, "--json"}, &stdout); err != nil {
			t.Errorf("explain %s --json: %v", name, err)
			continue
		}
		var document struct {
			Kind  string `json:"kind"`
			Owner struct {
				Name, Kind string
			} `json:"owner"`
			Controls []catalogControl `json:"controls"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
			t.Errorf("explain %s --json: %v", name, err)
			continue
		}
		if document.Kind != "owner" || document.Owner.Name != name || document.Owner.Kind != want.kind || len(document.Controls) != want.count || document.Controls[0].ID != want.first {
			t.Errorf("explain %s: kind %q owner %+v, %d controls, first %q", name, document.Kind, document.Owner, len(document.Controls), document.Controls[0].ID)
		}
		for _, c := range document.Controls {
			if c.Meaning == "" || c.Min == nil && c.Type == "number" {
				t.Errorf("explain %s: control %s has no meaning or range: %+v", name, c.ID, c)
			}
		}
		stdout.Reset()
		if err := explainCommand([]string{name}, &stdout); err != nil || !strings.HasPrefix(stdout.String(), name+" (") {
			t.Errorf("explain %s: %v\n%s", name, err, stdout.String())
		}
	}
}

// explain answers for a single control of each of the four, and for an EQ
// band beyond the first and a group bus.
func TestExplainAnswersForTheNewControls(t *testing.T) {
	for _, name := range []string{"multiband.ratio", "phaser.stages", "wavetable.cutoff", "granular.density", "eq.band2_frequency", "group_bus.level", "group_bus"} {
		var stdout bytes.Buffer
		if err := explainCommand([]string{name}, &stdout); err != nil || !strings.HasPrefix(stdout.String(), name) {
			t.Errorf("explain %s: %v\n%s", name, err, stdout.String())
		}
	}
}

// params lists the four owners, so params --voice and --scope find them.
func TestParamsListsMultibandPhaserWavetableAndGranular(t *testing.T) {
	for _, voice := range []string{"wavetable", "granular"} {
		var stdout bytes.Buffer
		if err := paramsCommand([]string{"--voice", voice, "--json"}, &stdout); err != nil {
			t.Errorf("params --voice %s: %v", voice, err)
		}
	}
	for _, name := range []string{"multiband", "phaser", "bitcrush", "clipper"} {
		var stdout bytes.Buffer
		if err := paramsCommand([]string{name + ".", "--json"}, &stdout); err != nil {
			t.Errorf("params %s.: %v", name, err)
		}
	}
}
