package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

// TestStudioWorkspaceCachedResponsePreservesCompleteShape guards the warm
// response path: the cached bytes are written directly, without changing the
// public workspace document or re-encoding it on subsequent reads.
func TestStudioWorkspaceCachedResponsePreservesCompleteShape(t *testing.T) {
	handler, _, s := studioTestStudio(t)
	first := studioCall(t, handler, "/api/workspace", nil)
	if first.Code != 200 {
		t.Fatalf("first workspace response: %d %s", first.Code, first.Body)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(first.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	wantFields := []string{
		"files", "projectRevision", "source", "revision", "source_revision",
		"generation", "project", "valid", "packArticulations", "error", "filename",
	}
	if len(document) != len(wantFields) {
		t.Fatalf("workspace field count = %d, want %d", len(document), len(wantFields))
	}
	for _, field := range wantFields {
		if _, ok := document[field]; !ok {
			t.Errorf("workspace response missing %q", field)
		}
	}

	cached := bytes.Clone(s.compileCache.workspaceJSON)
	if !bytes.Equal(cached, first.Body.Bytes()) {
		t.Fatal("cold response differs from cached workspace encoding")
	}
	second := studioCall(t, handler, "/api/workspace", nil)
	if second.Code != 200 || !bytes.Equal(cached, second.Body.Bytes()) {
		t.Fatalf("warm workspace response differs: %d", second.Code)
	}
}
