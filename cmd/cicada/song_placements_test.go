package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
)

func checkSongResultSchema(t *testing.T, document map[string]any) {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(mcpSongSchema(), &schema); err != nil {
		t.Fatal(err)
	}
	for _, problem := range validateSchema(expandToolSchema(t, schema), document, "song") {
		t.Error(problem)
	}
}

func TestSongPlacementPagesCLIAndAgent(t *testing.T) {
	startMCPIn(t, t.TempDir(), false)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("cicada.mod", "project paged\ncicada 2\nentry \"main.cicada\"\nsource \"parts.cicada\"\n")
	const parts = "track bass fm_bass {}\ntrack keys poly_keys {}\npattern pulse { . . . . }\n"
	write("parts.cicada", parts)
	var score strings.Builder
	score.WriteString("cicada 2\ntempo 120\narrange {\n")
	// Source order differs from timeline order and two tracks start together.
	for i := 134; i >= 0; i-- {
		fmt.Fprintf(&score, "  place k%d keys pulse { at = %dticks length = 240ticks }\n", i, i*240)
		fmt.Fprintf(&score, "  place b%d bass pulse { at = %dticks length = 240ticks }\n", i, i*240)
	}
	score.WriteString("}\n")
	write("main.cicada", score.String())
	read := func(match, token string) songDocument {
		t.Helper()
		args := []string{"--json", "--include", "placements", "main.cicada"}
		input := map[string]any{"score": "main.cicada", "include": []string{"placements"}}
		for key, value := range map[string]string{"match": match, "page": token} {
			if value != "" {
				args = append(args, "--"+key, value)
				input[key] = value
			}
		}
		var buf bytes.Buffer
		err := songCommand(args, &buf)
		var doc songDocument
		if json.Unmarshal(buf.Bytes(), &doc) != nil || doc.Schema != songSchema || (err != nil) != (doc.Error != nil) {
			t.Fatalf("CLI: %s: %v", buf.String(), err)
		}
		got, failed := mcpDocument(t, "song", string(mustMarshal(input)))
		var want map[string]any
		if json.Unmarshal(buf.Bytes(), &want) != nil || !reflect.DeepEqual(got, want) || failed != (err != nil) {
			t.Fatalf("song and MCP disagree: %v / %v", err, documentError(got))
		}
		checkSongResultSchema(t, got)
		if doc.Structure != nil || doc.Source != nil || len(doc.Symbols) != 0 {
			t.Fatal("a placement page included the rest of the project")
		}
		if doc.Error == nil && (doc.SourceRevision == "" || doc.Revision == "" || doc.Placements == nil) {
			t.Fatalf("missing placement receipt: %v", err)
		}
		return doc
	}
	seen := 0
	var token, second, rev string
	for {
		doc := read("PULSe", token)
		if doc.Error != nil {
			t.Fatal(doc.Error)
		}
		page := doc.Placements
		if page.Total != 270 || len(page.Items) == 0 || len(page.Items) > songPlacementLimit {
			t.Fatal("bad page", page.Total, len(page.Items))
		}
		for _, p := range page.Items {
			want := fmt.Sprintf("%s%d", []string{"k", "b"}[seen%2], seen/2)
			if p.ID != want || p.Kind != "pattern" || p.Content != "pulse" || p.AtTick != int64(seen/2)*240 || p.EndTick != p.AtTick+240 {
				t.Fatalf("placement %d: %+v", seen, p)
			}
			seen++
		}
		if token == "" {
			second = page.NextPage
			rev = doc.Revision
		}
		if page.NextPage == "" {
			break
		}
		if page.NextPage == token || seen >= 270 {
			t.Fatal("paging did not advance")
		}
		token = page.NextPage
	}
	if seen != 270 || second == "" {
		t.Fatalf("read %d placements", seen)
	}
	if p := read(" KEYS ", "").Placements; p.Total != 135 || p.Items[0].ID != "k0" {
		t.Fatal("track filter")
	}
	if p := read("B134", "").Placements; p.Total != 1 || p.Items[0].ID != "b134" {
		t.Fatal("name filter")
	}
	if p := read("absent", "").Placements; p.Total != 0 || p.Items == nil || p.NextPage != "" {
		t.Fatal("empty result")
	}
	for _, args := range [][2]string{{"keys", second}, {"pulse", second + "x"}, {"pulse", "bad"}} {
		if d := read(args[0], args[1]); d.Error == nil || d.Error.Code != "stale_page" {
			t.Fatal("accepted mismatched page")
		}
	}
	if got, failed := mcpDocument(t, "song", `{"score":"main.cicada","include":["placements"],"page":"-1"}`); !failed || documentError(got) != "usage" {
		t.Fatal("MCP accepted a flag-shaped page token")
	}
	write("parts.cicada", parts+"// external edit\n")
	if d := read("pulse", second); d.Error == nil || d.Error.Code != "stale_page" {
		t.Fatal("accepted another source revision")
	}
	if d := read("pulse", ""); d.Revision != rev || d.Placements.NextPage == second {
		t.Fatal("the cursor ignored a changed project file")
	}
	if err := songCommand([]string{"--match", "x", "main.cicada"}, io.Discard); err == nil {
		t.Fatal("accepted a filter without placements")
	}
	var text bytes.Buffer
	if err := songCommand([]string{"--include", "placements", "--match", "B134", "main.cicada"}, &text); err != nil || !strings.Contains(text.String(), "b134\tbass\tpattern\tpulse\t32160\t32400") {
		t.Fatalf("placement text: %q, %v", text.String(), err)
	}
}

func TestSongPlacementPagesBoundEscapedAudioDetails(t *testing.T) {
	gain := -6.0
	p := &project.Project{Tracks: []project.Track{{ID: "mic", Kind: "audio"}}, Arrange: &project.Arrangement{}}
	for i := range songPlacementLimit {
		p.Arrange.Placements = append(p.Arrange.Placements, project.Placement{ID: fmt.Sprintf("cut%d", i), Track: "mic", Content: strings.Repeat("&", 640), AtTick: int64(i) * 160, LengthTicks: 160, OffsetFrames: 100, GainDB: &gain})
	}
	var page string
	got := 0
	for {
		doc := songDocument{Schema: songSchema, File: "main.cicada", SourceRevision: "sources"}
		if _, err := doc.readPlacements(p, "", page); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(mustMarshal(doc), &result); err != nil {
			t.Fatal(err)
		}
		checkSongResultSchema(t, result)
		if len(mustMarshal(doc)) > mcpResultCap || len(doc.Placements.Items) == 0 {
			t.Fatal("failed to page large escaped fields")
		}
		for _, row := range doc.Placements.Items {
			if row.Kind != "clip" || row.OffsetFrames != 100 || row.GainDB == nil || *row.GainDB != -6 || row.EndTick != int64(got+1)*160 {
				t.Fatalf("incomplete clip %d", got)
			}
			got++
		}
		if page = doc.Placements.NextPage; page == "" {
			break
		}
	}
	if got != songPlacementLimit {
		t.Fatalf("%d placements", got)
	}
}
