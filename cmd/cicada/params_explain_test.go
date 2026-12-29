package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const keysScore = "cicada 2\ntempo 120\ntrack keys fm_bass {\n  op3_level = 4\n  op1_attack = 0.01\n}\npattern p notes { c3 . }\nscene s { keys = p }\nsong { s }\n"

type catalogControl struct {
	ID         string   `json:"id"`
	Owner      string   `json:"owner"`
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Unit       string   `json:"unit"`
	Min        *float64 `json:"min"`
	Max        *float64 `json:"max"`
	Default    any      `json:"default"`
	Example    string   `json:"example"`
	SetIn      []string `json:"set_in"`
	Live       bool     `json:"live"`
	RegistryID string   `json:"registry_id"`
	Meaning    string   `json:"meaning"`
	Directions []struct {
		Property string `json:"property"`
		Change   string `json:"change"`
		Basis    string `json:"basis"`
	} `json:"directions"`
	Value       any    `json:"value"`
	ValueSource string `json:"value_source"`
	Overridden  bool   `json:"overridden"`
}

// params --json lists every keyboard patch control, which the registry rows
// alone never did, with its range, default and meaning.
func TestParamsJSONListsEveryPatchControl(t *testing.T) {
	var stdout bytes.Buffer
	if err := paramsCommand([]string{"--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	document := oneJSONDocument(t, "params --json", stdout.Bytes())
	var catalog struct {
		Schema string `json:"schema"`
		Counts struct {
			Controls int `json:"controls"`
			Owners   int `json:"owners"`
		} `json:"counts"`
		Controls []catalogControl `json:"controls"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Schema != paramsSchema || catalog.Counts.Controls != len(catalog.Controls) || catalog.Counts.Controls < 800 || document["owners"] == nil {
		t.Fatalf("params --json: schema %q, %d controls counted, %d listed", catalog.Schema, catalog.Counts.Controls, len(catalog.Controls))
	}
	byID := map[string]catalogControl{}
	for _, c := range catalog.Controls {
		byID[c.ID] = c
	}
	op2 := byID["fm_bass.op2_level"]
	if op2.Type != "number" || op2.Min == nil || *op2.Min != 0 || *op2.Max != 8 || op2.Default != 0.6 || op2.Meaning == "" || op2.SetIn[0] != "track" {
		t.Fatalf("fm_bass.op2_level: %+v", op2)
	}
	if gain := byID["fm_bass.gain"]; gain.RegistryID != "keys.fm.gain" || !gain.Live || gain.Default != 0.35 {
		t.Fatalf("fm_bass.gain keeps its registry row and the patch default: %+v", gain)
	}
	stdout.Reset()
	if err := paramsCommand([]string{"fm_bass.op3", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &catalog); err != nil || len(catalog.Controls) != 12 {
		t.Fatalf("filter fm_bass.op3 keeps operator 3's 12 controls: %d, %v", len(catalog.Controls), err)
	}
}

// The filters: --voice keeps one voice or family, --scope one owner kind,
// <control> an ID prefix, all of them together; --index lists the owners.
func TestParamsFilters(t *testing.T) {
	type document struct {
		Schema string `json:"schema"`
		Filter struct {
			Voice   string `json:"voice"`
			Scope   string `json:"scope"`
			Control string `json:"control"`
		} `json:"filter"`
		Scopes   []string `json:"scopes"`
		Families []string `json:"families"`
		Owners   []struct {
			Name     string `json:"name"`
			Kind     string `json:"kind"`
			Family   string `json:"family"`
			Controls int    `json:"controls"`
		} `json:"owners"`
		Controls []catalogControl `json:"controls"`
	}
	run := func(args ...string) document {
		t.Helper()
		var stdout bytes.Buffer
		if err := paramsCommand(append([]string{"--json"}, args...), &stdout); err != nil {
			t.Fatalf("params --json %v: %v", args, err)
		}
		oneJSONDocument(t, "params", stdout.Bytes())
		var d document
		if err := json.Unmarshal(stdout.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	owners := func(d document) map[string]bool {
		names := map[string]bool{}
		for _, c := range d.Controls {
			names[c.Owner] = true
		}
		return names
	}

	index := run("--index")
	if index.Schema != paramsIndexSchema || len(index.Controls) != 0 || len(index.Owners) < 50 || !slices.Contains(index.Scopes, "patch") || !slices.Contains(index.Families, "fm") {
		t.Fatalf("params --json --index: %+v", index)
	}
	for _, owner := range index.Owners {
		if owner.Controls == 0 {
			t.Errorf("the index lists %s with no controls", owner.Name)
		}
	}

	voice := run("--voice", "fm_bass")
	if voice.Schema != paramsSchema || voice.Filter.Voice != "fm_bass" || len(voice.Owners) != 1 || len(owners(voice)) != 1 || !owners(voice)["fm_bass"] {
		t.Fatalf("--voice fm_bass keeps only fm_bass: %v", owners(voice))
	}
	family := run("--voice", "fm")
	if got := owners(family); len(got) < 2 || !got["fm_bass"] || got["tine_ep"] {
		t.Fatalf("--voice fm keeps the FM patches only: %v", got)
	}
	scope := run("--scope", "effect")
	for _, owner := range scope.Owners {
		if owner.Kind != "effect" {
			t.Fatalf("--scope effect keeps %s, a %s", owner.Name, owner.Kind)
		}
	}
	if !owners(scope)["delay"] || owners(scope)["fm_bass"] {
		t.Fatalf("--scope effect: %v", owners(scope))
	}
	both := run("--voice", "fm", "--scope", "patch", "fm_bass.op2")
	if len(both.Controls) != 12 || both.Filter.Control != "fm_bass.op2" {
		t.Fatalf("--voice fm --scope patch fm_bass.op2 keeps operator 2's 12 controls: %d", len(both.Controls))
	}

	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"--voice", "delay"}, "no_match"},
		{[]string{"--voice", "nosuch"}, "no_match"},
		{[]string{"--scope", "nosuch"}, "usage"},
		{[]string{"--voice", "fm_bass", "--scope", "effect"}, "no_match"},
		{[]string{"--index", "--voice", "fm_bass"}, "usage"},
		{[]string{"--voice"}, "usage"},
	} {
		var stdout bytes.Buffer
		err := paramsCommand(append([]string{"--json"}, tc.args...), &stdout)
		var coded *paramsError
		if !errors.As(err, &coded) || coded.code != tc.code || errorCode(oneJSONDocument(t, "params", stdout.Bytes())) != tc.code {
			t.Errorf("params --json %v: %v, want %s", tc.args, err, tc.code)
		}
	}
}

func TestExplainJSONForControlsOwnersAndTracks(t *testing.T) {
	dir := resolvedTempDir(t)
	t.Chdir(dir)
	writeContractFile(t, filepath.Join(dir, "song.cicada"), keysScore)
	var stdout bytes.Buffer
	if err := explainCommand([]string{"fm_bass.op3_level", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var control struct {
		Schema  string         `json:"schema"`
		Kind    string         `json:"kind"`
		Control catalogControl `json:"control"`
		Owner   struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"owner"`
	}
	oneJSONDocument(t, "explain control", stdout.Bytes())
	if err := json.Unmarshal(stdout.Bytes(), &control); err != nil || control.Kind != "control" || control.Control.ID != "fm_bass.op3_level" || control.Owner.Kind != "patch" {
		t.Fatalf("explain fm_bass.op3_level --json: %v %+v", err, control)
	}
	stdout.Reset()
	if err := explainCommand([]string{"delay", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var owner struct {
		Kind     string           `json:"kind"`
		Controls []catalogControl `json:"controls"`
	}
	oneJSONDocument(t, "explain owner", stdout.Bytes())
	if err := json.Unmarshal(stdout.Bytes(), &owner); err != nil || owner.Kind != "owner" || len(owner.Controls) != 11 {
		t.Fatalf("explain delay --json: %v %+v", err, owner)
	}
	stdout.Reset()
	if err := explainCommand([]string{"track:keys", "song.cicada", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var track struct {
		Kind  string `json:"kind"`
		Score string `json:"score"`
		Track struct {
			Track     string           `json:"track"`
			Owner     string           `json:"owner"`
			OwnerKind string           `json:"owner_kind"`
			Controls  []catalogControl `json:"controls"`
		} `json:"track"`
	}
	oneJSONDocument(t, "explain track", stdout.Bytes())
	if err := json.Unmarshal(stdout.Bytes(), &track); err != nil || track.Kind != "track" || track.Score != "song.cicada" || track.Track.Owner != "fm_bass" {
		t.Fatalf("explain track:keys: %v %+v", err, track)
	}
	values := map[string]catalogControl{}
	for _, c := range track.Track.Controls {
		values[c.Owner+"."+c.Name] = c
	}
	if c := values["fm_bass.op3_level"]; c.Value != 4.0 || !c.Overridden || c.ValueSource != "track" {
		t.Fatalf("op3_level: %+v", c)
	}
	if c := values["fm_bass.op1_attack"]; c.Value != 10.0 || c.Unit != "ms" || !c.Overridden {
		t.Fatalf("op1_attack: a plain keyboard time is seconds, shown in ms: %+v", c)
	}
	if c := values["fm_bass.op2_level"]; c.Value != 0.6 || c.Overridden || c.ValueSource != "default" {
		t.Fatalf("op2_level keeps the patch default: %+v", c)
	}
	if c := values["mix.level"]; c.Owner != "mix" {
		t.Fatalf("the mixer strip is listed: %+v", c)
	}
}

func TestExplainCatalogAndConstructCollisions(t *testing.T) {
	for _, name := range []string{"sampler.mode", "sampler.voices", "sampler.sustain", "bus", "master", "sampler"} {
		var out bytes.Buffer
		if err := explainCommand([]string{name, "--json"}, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc["catalog"]) == 0 || (len(doc["construct"]) == 0 && len(doc["name"]) == 0) {
			t.Errorf("%s: %s", name, out.String())
		}
	}
}

func TestExplainSuggestions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"fm_bass.op9_level", "--json"}, []string{"owner", "exists", "fm_bass.op1_level"}},
		{[]string{"fm_bass.op9_level", "--probe", "--json"}, []string{"did you mean", "fm_bass.op1_level"}},
		{[]string{"mix.pan", "--probe", "--json"}, []string{"fm_bass.gain"}},
	} {
		var out bytes.Buffer
		if err := explainCommand(tc.args, &out); err == nil {
			t.Fatalf("%v: expected refusal", tc.args)
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v: missing %q in %s", tc.args, want, out.String())
			}
		}
	}
}
