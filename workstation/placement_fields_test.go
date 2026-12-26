package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
)

func TestShellPlacementFieldsLoadOneInspectorAtTheCurrentRevision(t *testing.T) {
	p := &project.Project{
		Edition: 2, TempoMilli: 120000,
		Tracks:   []project.Track{{ID: "keys", Kind: "piano"}, {ID: "voice", Kind: "audio"}},
		Patterns: []project.Pattern{{ID: "parent", Kind: "notes", Steps: 4}},
		Clips:    []project.Clip{{Name: "take", EndFrame: 96000}},
		Arrange:  &project.Arrangement{},
	}
	for i := range 64 {
		p.Arrange.Placements = append(p.Arrange.Placements, project.Placement{ID: fmt.Sprintf("cut%d", i), Track: "keys", Content: "parent", AtTick: int64(i * 3840), LengthTicks: 3840})
	}
	p.Arrange.Placements = append(p.Arrange.Placements, project.Placement{ID: "vocal", Track: "voice", Content: "take", LengthTicks: 3840})
	v := &workspace{Revision: "score", SourceRevision: "all-sources", ProjectRevision: "project-v1", Generation: "7", Valid: true, Project: p}
	address, client, edits := testAppWorkspace(t, v)
	page := getPage(t, client, address+"/studio?placement=cut12")
	if got := strings.Count(page, "data-placement-deferred"); got != 64 {
		t.Fatalf("%d deferred placements, want 64", got)
	}
	if got := strings.Count(page, `data-placement-command="duplicate"`); got != 1 || !strings.Contains(page, `data-placement-copy-name="cut12-copy"`) {
		t.Fatalf("expected only the selected inspector to render, got %d", got)
	}
	for _, want := range []string{`data-placement-source="all-sources"`, `data-placement-project="project-v1"`, `href="/studio?placement=cut51#placement-cut51"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %s", want)
		}
	}
	legacy := getPage(t, client, address+"/?panel=session&placement=cut12")
	if strings.Contains(legacy, "data-placement-deferred") || strings.Count(legacy, `data-placement-command="duplicate"`) != 65 {
		t.Fatal("standalone controls are incomplete")
	}
	get := func(location string) workspaceProjection {
		t.Helper()
		query := url.Values{"location": {location}, "ids": {placementFieldsRegion + ":"}}
		r, err := client.Get(address + "/__studio/regions?" + query.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var projection workspaceProjection
		if r.StatusCode != http.StatusOK || !strings.Contains(r.Header.Get("Cache-Control"), "no-store") || json.NewDecoder(r.Body).Decode(&projection) != nil || projection.Revision != v.Revision || projection.SourceRevision != v.SourceRevision || projection.Generation != v.Generation {
			t.Fatalf("invalid inspector response for %s: HTTP %d", location, r.StatusCode)
		}
		return projection
	}
	for _, name := range []string{"cut51", "vocal"} {
		reply := get("/studio?dock=device&placement=" + name)
		if len(reply.Regions) != 1 || reply.Regions[0].ID != placementFieldsRegion || len(reply.Unchanged) != 0 {
			t.Fatalf("missing %s inspector", name)
		}
		body := reply.Regions[0].HTML
		checks := []string{`data-placement-fields="` + name + `"`, `name="source_revision" value="all-sources"`, `name="revision" value="score"`, `name="generation" value="7"`, `name="__gosx_return_to" value="/studio?dock=device&amp;placement=` + name + `"`, `data-placement-copy-name="` + name + `-copy"`, `action="/__actions/split-placement"`}
		if name == "vocal" {
			checks = append(checks, `data-clip-settings-box="take"`, "Warp audio")
		} else {
			checks = append(checks, `data-placement-variation="cut51"`, `data-placement-open`, `value="@65.1.1"`)
		}
		for _, want := range checks {
			if !strings.Contains(body, want) {
				t.Errorf("missing %s in %s inspector", want, name)
			}
		}
		if strings.Contains(body, `data-placement-inspector=`) || strings.Contains(body, `data-placement-copy-name="cut12-copy"`) || strings.Count(body, `data-placement-command="duplicate"`) != 1 {
			t.Fatal("inspector returned the whole arrangement")
		}
	}
	for _, q := range []string{"", "placement=missing", "placement=cut0&placement=cut1", "placement=vocal&warp=take"} {
		if got := get("/studio?" + q); len(got.Regions) != 0 {
			t.Fatalf("unexpected inspector for %q", q)
		}
	}
	if _, err := parseRegionRequest(placementFieldsRegion + ":"); err == nil {
		t.Fatal("edit accepted a nested fragment as a shell update")
	}
	if len(*edits) != 0 {
		t.Fatal("loading an inspector wrote a score edit")
	}
}
