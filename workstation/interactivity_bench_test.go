package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestBackendWorkspaceETagCache(t *testing.T) {
	var hits atomic.Int64
	var seenIfNoneMatch []string
	currentETag := `"rev-1"`
	currentTitle := "Song One"
	sendETag := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workspace" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hits.Add(1)
		inm := r.Header.Get("If-None-Match")
		seenIfNoneMatch = append(seenIfNoneMatch, inm)
		if sendETag {
			w.Header().Set("ETag", currentETag)
			if inm != "" && inm == currentETag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(workspace{
			Filename:        "main.cicada",
			Source:          "cicada 2\ntitle \"" + currentTitle + "\"\n",
			Revision:        strings.Trim(currentETag, `"`),
			SourceRevision:  "src-1",
			Generation:      "1",
			ProjectRevision: "proj-1",
			Valid:           true,
			Files:           []projectFile{{Name: "main.cicada", Source: "cicada 2\n", Revision: "f1"}},
			Project:         &project.Project{Title: currentTitle, TempoMilli: 120000},
		})
	}))
	defer srv.Close()

	b, err := newBackend(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	var first workspace
	if err := b.call(context.Background(), http.MethodGet, "/api/workspace", nil, &first); err != nil {
		t.Fatal(err)
	}
	if first.Project == nil || first.Project.Title != "Song One" {
		t.Fatalf("first workspace = %+v", first)
	}

	// Second call sends If-None-Match and reuses cached Project without second JSON body.
	var second workspace
	second.File = "stale-request-field"
	if err := b.call(context.Background(), http.MethodGet, "/api/workspace", nil, &second); err != nil {
		t.Fatal(err)
	}
	if second.Project == nil || second.Project.Title != "Song One" || len(second.Files) != 1 {
		t.Fatalf("cached workspace missing fields: %+v", second)
	}
	if second.File != "" {
		t.Fatalf("cached hit leaked per-request File field: %q", second.File)
	}
	if seenIfNoneMatch[1] != `"rev-1"` {
		t.Fatalf("second request If-None-Match = %q, want %q", seenIfNoneMatch[1], `"rev-1"`)
	}

	// Changing ETag invalidates and refreshes cached Project.
	currentETag = `"rev-2"`
	currentTitle = "Song Two"
	var third workspace
	if err := b.call(context.Background(), http.MethodGet, "/api/workspace", nil, &third); err != nil {
		t.Fatal(err)
	}
	if third.Project == nil || third.Project.Title != "Song Two" || third.Revision != "rev-2" {
		t.Fatalf("invalidated workspace = %+v", third)
	}

	// Mock servers without ETag must bypass cache completely.
	bNoTag, err := newBackend(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	sendETag = false
	currentTitle = "Mock Live"
	var a, c workspace
	if err := bNoTag.call(context.Background(), http.MethodGet, "/api/workspace", nil, &a); err != nil {
		t.Fatal(err)
	}
	currentTitle = "Mock Updated"
	if err := bNoTag.call(context.Background(), http.MethodGet, "/api/workspace", nil, &c); err != nil {
		t.Fatal(err)
	}
	if c.Project == nil || c.Project.Title != "Mock Updated" {
		t.Fatalf("no-ETag response was cached: %+v", c)
	}
}

func TestShellRegionsLazyCodeAndServerTiming(t *testing.T) {
	address, client, _ := testApp(t)
	_ = getPage(t, client, address+"/studio")

	resp, err := client.Get(address + "/__studio/regions?ids=actions:&location=/studio")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("regions status %d: %s", resp.StatusCode, body)
	}
	serverTiming := resp.Header.Get("Server-Timing")
	for _, metric := range []string{"load;dur=", "render;dur=", "total;dur="} {
		if !strings.Contains(serverTiming, metric) {
			t.Fatalf("Server-Timing %q missing %q", serverTiming, metric)
		}
	}
	var projection workspaceProjection
	if err := json.NewDecoder(resp.Body).Decode(&projection); err != nil {
		t.Fatal(err)
	}
	if projection.Timing == nil || projection.Timing.TotalMS < 0 || projection.Timing.PayloadBytes <= 0 {
		t.Fatalf("unexpected projection timing: %+v", projection.Timing)
	}

	// Verify non-code region refresh keeps FileRevision from memory without restoring
	// the saved code draft, while code region refresh restores it.
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{
				Filename:        "main.cicada",
				Source:          "cicada 2\ntempo 120\n",
				Revision:        "rev-1",
				SourceRevision:  "src-1",
				Generation:      "1",
				ProjectRevision: "proj-1",
				Valid:           true,
				Files:           []projectFile{{Name: "main.cicada", Source: "cicada 2\ntempo 120\n", Revision: "file-rev-1"}},
				Project:         &project.Project{Title: "DraftTest", TempoMilli: 120000},
			})
		case "/api/files":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"error":"1:1 CICADA-SYNTAX: invalid score"}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backendSrv.Close()
	b, _ := newBackend(backendSrv.URL)
	h, err := newConfiguredApp(b, workspaceOptions{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, h)
	srv := httptest.NewServer(h)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	page := getPage(t, hc, srv.URL+"/studio")
	csrf := tokenFromPage(t, page)

	// Store a rejected source draft via /__actions/source.
	res := post(t, hc, srv.URL+"/__actions/source", urlValues(map[string]string{
		"csrf_token": csrf, "revision": "rev-1", "file": "main.cicada", "fileRevision": "file-rev-1", "content": "edited unsaved draft",
	}), false, srv.URL)
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("source draft store status = %d", res.StatusCode)
	}

	// Refreshing non-code region preserves FileRevision and skips code draft restoration.
	rNoCode, err := hc.Get(srv.URL + "/__studio/regions?ids=actions:&location=/studio")
	if err != nil {
		t.Fatal(err)
	}
	var projNoCode workspaceProjection
	if err := json.NewDecoder(rNoCode.Body).Decode(&projNoCode); err != nil {
		t.Fatal(err)
	}
	rNoCode.Body.Close()
	if projNoCode.FileRevision != "file-rev-1" {
		t.Fatalf("non-code FileRevision = %q, want file-rev-1", projNoCode.FileRevision)
	}

	// Refreshing code region restores the unsaved draft text.
	rCode, err := hc.Get(srv.URL + "/__studio/regions?ids=code:&location=/studio")
	if err != nil {
		t.Fatal(err)
	}
	var projCode workspaceProjection
	if err := json.NewDecoder(rCode.Body).Decode(&projCode); err != nil {
		t.Fatal(err)
	}
	rCode.Body.Close()
	if len(projCode.Regions) != 1 || !strings.Contains(projCode.Regions[0].HTML, "edited unsaved draft") {
		t.Fatalf("code region did not restore unsaved draft: %+v", projCode.Regions)
	}
}

func urlValues(m map[string]string) map[string][]string {
	out := make(map[string][]string, len(m))
	for k, v := range m {
		out[k] = []string{v}
	}
	return out
}

func TestPerformedRollOmitsEmptyExpressionSVGs(t *testing.T) {
	notes := make([]project.PerformedNote, 1500)
	for i := range notes {
		tick := int64(i * 120)
		notes[i] = project.PerformedNote{
			Tick:     tick,
			EndTick:  tick + 90,
			Note:     uint8(48 + (i % 24)),
			Velocity: 100,
		}
		if i < 10 {
			notes[i].Expressions = []project.PerformedExpression{
				{Tick: 0, Value: project.NoteExpression{PitchCents: 0, Pressure: 0.2, Timbre: 0.5}},
				{Tick: 60, Value: project.NoteExpression{PitchCents: 100, Pressure: 0.8, Timbre: 0.9}},
			}
		}
	}
	pat := project.Pattern{
		ID: "piano_perf",
		Performance: &project.Performance{
			LengthTicks: 1500 * 120,
			Notes:       notes,
		},
	}
	ws := workspace{
		Revision:       "rev-perf",
		SourceRevision: "src-perf",
		Generation:     "1",
		Project: &project.Project{
			TempoMilli: 120000,
		},
	}

	start := time.Now()
	node := performedRoll(ws, "csrf-tok", pat, 0, "keys", "0", "/studio?dock=clip", func(i int) string {
		return "/studio?dock=clip&note=" + string(rune('0'+i%10))
	})
	html := gosx.RenderHTML(node)
	elapsed := time.Since(start)

	exprDivCount := strings.Count(html, `class="played-expr-note"`)
	svgCount := strings.Count(html, "<svg ")
	if exprDivCount != 1500*3 {
		t.Fatalf("played-expr-note count = %d, want %d", exprDivCount, 1500*3)
	}
	if svgCount != 10*3 {
		t.Fatalf("<svg count = %d, want %d (empty expression SVGs must be omitted)", svgCount, 10*3)
	}
	t.Logf("1500-note performedRoll render: elapsed=%s bytes=%d expr_divs=%d svgs=%d", elapsed, len(html), exprDivCount, svgCount)
}
