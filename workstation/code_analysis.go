package main

import (
	"encoding/json"
	"net/http"

	"m31labs.dev/cicada/language"
)

// A small score can include syntax colors in the initial HTML.
const initialHighlightBytes = 8192

// Analysis decorates the submitted buffer, including incomplete notation. It
// never compiles, saves or changes the active song. The default response
// carries parser byte ranges. Studio can opt into compact UTF-16 ranges.
func codeAnalysis(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "Invalid score analysis request", http.StatusBadRequest)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	spans, err := language.Highlight([]byte(input.Content))
	if err != nil {
		http.Error(w, "Score highlighting unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	if query.Get("format") == "utf16-v1" {
		result := scoreRanges(input.Content, spans)
		if query.Get("offsets") == "relative" {
			result.relativeOffsets()
		}
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	type highlight struct {
		StartByte int    `json:"startByte"`
		EndByte   int    `json:"endByte"`
		Capture   string `json:"capture"`
	}
	result := struct {
		Highlights []highlight `json:"highlights"`
		HasErrors  bool        `json:"hasErrors"`
	}{Highlights: make([]highlight, 0, len(spans))}
	for _, span := range spans {
		result.Highlights = append(result.Highlights, highlight{span.Start, span.End, span.Capture})
		result.HasErrors = result.HasErrors || span.Capture == language.ErrorCapture
	}
	_ = json.NewEncoder(w).Encode(result)
}
