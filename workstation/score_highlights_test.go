package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/language"
	"m31labs.dev/cicada/notation"
)

// Studio resolves its own Go module graph. A UI dependency update must
// keep the same score syntax and pitch boundaries as the CLI.
func TestScoreParserCompatibility(t *testing.T) {
	src := []byte(`cicada 2
kit bells {
  ht = std.drums.ht-808
  cb = std.drums.cb-808
  c2 = std.drums.bd-808
}
pattern chime notes { c6 . [e6 g6 c7] . [e6 g6 c6'] . }
`)
	spans, err := language.Highlight(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range spans {
		if s.Capture == language.ErrorCapture {
			t.Errorf("unexpected syntax error at %d..%d", s.Start, s.End)
		}
	}
	score, diagnostics := notation.Parse(src)
	if score == nil || len(score.Kits) != 1 || len(score.Patterns) != 1 {
		t.Fatalf("expected one kit and one pattern: %v", diagnostics)
	}
	var lanes []string
	for _, binding := range score.Kits[0].Bindings {
		lanes = append(lanes, binding.Lane)
	}
	if !slices.Equal(lanes, []string{"ht", "cb", "c2"}) {
		t.Fatalf("kit lanes %v, diagnostics %v", lanes, diagnostics)
	}
	steps := score.Patterns[0].Steps
	if len(steps) != 6 {
		t.Fatalf("got %d steps: %v", len(steps), diagnostics)
	}
	// In a chord, c7 has historically parsed as two adjacent pitches.
	// c6 with an octave shift is a single pitch.
	for index, want := range map[int][]string{2: {"e6", "g6", "c", "7"}, 4: {"e6", "g6", "c6'"}} {
		var pitches []string
		for _, pitch := range steps[index].ChordPitches {
			pitches = append(pitches, pitch.Text)
		}
		if !slices.Equal(pitches, want) {
			t.Errorf("step %d pitches %q, want %q", index+1, pitches, want)
		}
	}
}

func TestScoreHighlightsMatchTheInitialEditor(t *testing.T) {
	// The parser emits the outer span first. The editor gives priority
	// to a narrower span starting at the same character.
	got := scoreRanges("🎧éx 1!", []language.Span{
		{Start: 0, End: 7, Capture: "wide"},
		{Start: 0, End: 4, Capture: "narrow"},
		{Start: 4, End: 6, Capture: language.ErrorCapture},
		{Start: 8, End: 9, Capture: "narrow"},
		{Start: 9, End: 10, Capture: "wide"},
	})
	if !got.HasErrors || !slices.Equal(got.Captures, []string{"narrow", "wide"}) ||
		!slices.Equal(got.Ranges, []int{0, 2, 0, 2, 4, 1, 5, 6, 0, 6, 7, 1}) {
		t.Fatalf("nested Unicode ranges: %+v", got)
	}
}

func TestScoreHighlightsMissingTokenPreservesUnicodeOffsets(t *testing.T) {
	for i := 0; i < 4; i++ {
		missing := language.Span{Start: i, End: i + 1, Capture: language.ErrorCapture}
		text := "🎧x"
		if start, end := scoreSpanBounds(text, missing); text[start:end] != "🎧" {
			t.Fatalf("missing byte %d split a character at %d..%d", i, start, end)
		}
		got := scoreRanges(text, []language.Span{missing, {Start: 4, End: 5, Capture: "variable"}})
		if !slices.Equal(got.Ranges, []int{0, 2, 0, 2, 3, 1}) {
			t.Errorf("byte %d shifted the next token: %+v", i, got)
		}
	}
}

func TestScoreHighlightsLargeUnsavedBuffer(t *testing.T) {
	original := "cicada 2\n" + strings.Repeat("// 🎧 vocal\n", 1200)
	address, client, edits := testAppWorkspace(t, &workspace{
		Source: original, Revision: "r", SourceRevision: "s", Generation: "1",
		Files: []projectFile{{Name: "main.cicada", Source: original, Revision: "r"}},
	})
	page := getPage(t, client, address+"/studio")
	if !strings.Contains(page, "🎧 vocal") || strings.Contains(page, `class="syntax-comment"`) {
		t.Fatal("large score did not start as plain text")
	}
	res, err := client.Get(address + "/editor/code-intelligence.js")
	if err != nil {
		t.Fatal(err)
	}
	script, err := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || err != nil || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") || !bytes.Contains(script, []byte("utf16-v1")) {
		t.Fatal("Studio did not load its score provider")
	}

	draft := original + "pattern pulse { 1 . . . }\n"
	data, _ := json.Marshal(map[string]string{"content": draft})
	request, _ := http.NewRequest(http.MethodPost, address+"/__code/analysis?format=utf16-v1", bytes.NewReader(data))
	request.Header.Set("X-CSRF-Token", tokenFromPage(t, page))
	request.Header.Set("Content-Type", "application/json")
	r, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var analysis scoreHighlights
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Cache-Control"), "no-store") || json.NewDecoder(r.Body).Decode(&analysis) != nil || len(analysis.Ranges)%3 != 0 || len(analysis.Ranges) < 3600 {
		t.Fatalf("invalid highlight response (HTTP %d, %d ranges)", r.StatusCode, len(analysis.Ranges)/3)
	}
	units := utf16Offsets(draft)
	first := strings.LastIndex(draft, "pattern")
	found := false
	last := 0
	for i := 0; i < len(analysis.Ranges); i += 3 {
		a, b, c := analysis.Ranges[i], analysis.Ranges[i+1], analysis.Ranges[i+2]
		if a < last || a >= b || b > units[len(draft)] || c < 0 || c >= len(analysis.Captures) {
			t.Fatalf("invalid range %d, %d, %d", a, b, c)
		}
		last = b
		if a == units[first] && b == units[first+7] && analysis.Captures[c] == "keyword.function" {
			found = true
		}
	}
	if !found || len(*edits) != 0 {
		t.Fatalf("keyword found %v, writes %d", found, len(*edits))
	}
}

func TestScoreHighlightRelativeOffsets(t *testing.T) {
	source := "cicada 2\ntempo 120\n" + strings.Repeat("// 🎧 a very long comment with accents é\n", 4096) +
		"pattern pulse { 1 . . . }\n* invalid"
	body, err := json.Marshal(map[string]string{"content": source})
	if err != nil {
		t.Fatal(err)
	}
	read := func(query string) (scoreHighlights, int) {
		t.Helper()
		w := httptest.NewRecorder()
		codeAnalysis(w, httptest.NewRequest(http.MethodPost, "/__code/analysis?format=utf16-v1"+query, bytes.NewReader(body)))
		var result scoreHighlights
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("analysis status %d (%d bytes)", w.Code, w.Body.Len())
		}
		return result, w.Body.Len()
	}
	full, initial := read("")
	compact, final := read("&offsets=relative")
	if full.Relative || !compact.Relative || !compact.HasErrors || len(compact.Ranges) < 3*4096 || len(compact.Ranges)%3 != 0 {
		t.Fatalf("bad response: %d values, relative %t, errors %t", len(compact.Ranges), compact.Relative, compact.HasErrors)
	}
	// Reconstruct like the editor: advance by the gap, then by the length.
	end := 0
	for i := 0; i < len(compact.Ranges); i += 3 {
		if compact.Ranges[i] < 0 || compact.Ranges[i+1] <= 0 {
			t.Fatalf("negative gap or empty token at %d", i)
		}
		compact.Ranges[i] += end
		compact.Ranges[i+1] += compact.Ranges[i]
		end = compact.Ranges[i+1]
	}
	compact.Relative = false
	if !reflect.DeepEqual(full, compact) {
		t.Fatal("relative offsets changed highlights or diagnostics")
	}
	if final*2 >= initial {
		t.Fatalf("relative response %d bytes vs %d absolute", final, initial)
	}
	t.Logf("%d ranges: %d absolute bytes, %d relative bytes", len(full.Ranges)/3, initial, final)
}
