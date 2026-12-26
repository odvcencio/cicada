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

func TestStudioWorkspaceStatusDoesNotEncodeScore(t *testing.T) {
	handler, _, s := studioTestStudio(t)
	status := studioCall(t, handler, "/api/workspace?view=status", nil)
	if status.Code != 200 || len(s.compileCache.workspaceJSON) != 0 {
		t.Fatalf("status encoded a full workspace: HTTP %d, cache %d", status.Code, len(s.compileCache.workspaceJSON))
	}
	var receipt struct {
		Revision       string             `json:"revision"`
		SourceRevision string             `json:"source_revision"`
		Generation     string             `json:"generation"`
		Project        *workspaceOverview `json:"project"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &receipt); err != nil || receipt.Project == nil || len(receipt.Project.Tracks) == 0 || receipt.Revision == "" || receipt.SourceRevision == "" || receipt.Generation == "" {
		t.Fatalf("missing status: %s (%v)", status.Body, err)
	}
	for _, wantAbsent := range []string{`"source":`, `"files":`, `"arrange":`, `"lanes":`, `"clips":`} {
		if bytes.Contains(status.Body.Bytes(), []byte(wantAbsent)) {
			t.Fatalf("status included %s", wantAbsent)
		}
	}
	full := studioCall(t, handler, "/api/workspace", nil)
	if full.Code != 200 || full.Header().Get("ETag") == status.Header().Get("ETag") || !bytes.Contains(full.Body.Bytes(), []byte(`"source":`)) {
		t.Fatal("workspace and status shared a representation")
	}
	again := studioCall(t, handler, "/api/workspace?view=status", nil)
	if !bytes.Equal(again.Body.Bytes(), status.Body.Bytes()) || !bytes.Equal(s.compileCache.workspaceJSON, full.Body.Bytes()) || s.compileCache.workspaceETag != full.Header().Get("ETag") {
		t.Fatal("status changed the cached workspace")
	}
}
