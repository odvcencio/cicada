package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf16"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestScoreClipLinkPreservesBlankIndentation(t *testing.T) {
	const prefix = "cicada 2\n// 🎛 pattern echo { 5 }\n \t  \npattern echo { 1 . "
	const text = prefix + "5 . }\n"
	reply := &workspace{
		Revision: "current", Filename: "test.cicada", Valid: true,
		Source: strings.ReplaceAll(text, "\n", "\r\n"),
		Project: &project.Project{Edition: 2, TempoMilli: 120000, Patterns: []project.Pattern{{
			ID: "echo", Kind: "notes", Steps: 4, Data: []*project.Step{{Note: 60}, nil, {Note: 67}, nil},
		}}},
	}
	address, client, edits := testAppWorkspace(t, reply)
	page := getPage(t, client, address+"/studio?region=code&pattern=echo&codePattern=echo&step=3")
	start := len(utf16.Encode([]rune(prefix)))
	for name, offset := range map[string]int{"start": start, "end": start + 1} {
		if !strings.Contains(page, fmt.Sprintf(`data-code-jump-%s="%d"`, name, offset)) {
			t.Fatalf("missing %s at UTF-16 offset %d", name, offset)
		}
	}
	if len(*edits) != 0 {
		t.Fatal("opening a clip in Code wrote the score")
	}
}

func TestSavedClipSourcesFollowWorkspaceRevision(t *testing.T) {
	const score = "cicada 2\r\n// 🥁\r\npattern echo { 1 . 5 . }\r\n"
	var changed atomic.Bool
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workspace" {
			http.NotFound(w, r)
			return
		}
		tag, src := `"first"`, score
		if changed.Load() {
			tag, src = `"second"`, strings.Replace(score, "echo", "lead", 1)
		}
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_ = json.NewEncoder(w).Encode(workspace{Source: src, Revision: tag})
	}))
	defer service.Close()
	client, err := newBackend(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	load := func() workspace {
		t.Helper()
		var out workspace
		if err := client.callWorkspace(t.Context(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	v := load()
	raw := v.savedClipPatterns(v.Source)
	if len(raw) != 1 || raw[0].Name != "echo" || len(raw[0].Notes) != 4 {
		t.Fatalf("ranges: %+v", raw)
	}
	again := load()
	fromCode := again.savedClipPatterns(strings.ReplaceAll(again.Source, "\r\n", "\n"))
	if len(fromCode) != 1 || &fromCode[0] != &raw[0] {
		t.Fatal("304 lost the saved ranges or parsed the editor copy again")
	}
	v.HasDraft = true
	v.Source = strings.Replace(v.Source, "echo", "draft", 1)
	if private := v.savedClipPatterns(v.Source); len(private) != 1 || private[0].Name != "draft" || len(v.clipSources.files) != 1 {
		t.Fatal("private text reached the shared cache")
	}
	changed.Store(true)
	updated := load()
	fresh := updated.savedClipPatterns(updated.Source)
	if len(fresh) != 1 || fresh[0].Name != "lead" || raw[0].Name != "echo" || updated.clipSources == v.clipSources {
		t.Fatal("stale ranges crossed a workspace revision")
	}
}

func TestSavedClipLinksDoNotSharePlacementSelection(t *testing.T) {
	const src = "cicada 2\npattern echo { 1 . 5 . }\n"
	cache := &clipSourceCache{}
	var group sync.WaitGroup
	for i := range 12 {
		group.Go(func() {
			id := fmt.Sprintf("unique_%02d", i)
			places := []project.Placement{{ID: id, Track: "bass", Content: "echo"}}
			if i%2 == 1 {
				places = append(places, project.Placement{ID: "other", Track: "bass", Content: "echo"})
			}
			v := workspace{Source: src, clipSources: cache, Project: &project.Project{Patterns: []project.Pattern{{ID: "echo"}}, Arrange: &project.Arrangement{Placements: places}}}
			out := gosx.RenderHTML(codeClipLink(v, nil))
			if !strings.Contains(out, "data-code-show-clip") || strings.Contains(out, id) != (i%2 == 0) || i%2 == 1 && strings.Contains(out, "unique_") {
				t.Errorf("wrong placement for %s: %s", id, out)
			}
		})
	}
	group.Wait()
	if ps := (workspace{clipSources: cache}).savedClipPatterns(src); len(ps) != 1 || ps[0].Placement != "" || ps[0].Track != "" {
		t.Fatalf("shared pattern mutated: %+v", ps)
	}
}

// A shell refresh builds both directions of the link. Most of this score
// follows the only pattern and should not need a UTF-16 offset per byte.
func BenchmarkClipSourceLinks(b *testing.B) {
	for _, n := range []int{16, 4096} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			p := project.Pattern{ID: "pulse", Kind: "notes", Steps: 4}
			a := &project.Arrangement{}
			var src strings.Builder
			src.WriteString("cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern pulse { 1 . . . }\narrange {\n")
			for i := range n {
				id := fmt.Sprintf("cut%d", i)
				fmt.Fprintf(&src, "  place %s bass pulse { at = %dticks length = 240ticks }\n", id, i*240)
				a.Placements = append(a.Placements, project.Placement{ID: id, Track: "bass", Content: p.ID, AtTick: int64(i * 240), LengthTicks: 240})
			}
			src.WriteString("}\n")
			v := workspace{clipSources: &clipSourceCache{}, Source: src.String(), Project: &project.Project{Patterns: []project.Pattern{p}, Arrange: a}}
			q := url.Values{"codePattern": {p.ID}, "step": {"1"}}
			b.ReportAllocs()
			for b.Loop() {
				clipCodeLink(v, q, p)
				codeClipLink(v, q)
			}
		})
	}
}
