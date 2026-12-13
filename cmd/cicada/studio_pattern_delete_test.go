package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestStudioPatternDeleteGuardsReferencesAndRestoresThemInOneUndo(t *testing.T) {
	h, path, s := studioTestStudio(t)
	t.Cleanup(func() { _ = s.shutdown() })
	read := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := read()
	req := studioEdit{Revision: studioRevision([]byte(before)), Action: "delete", Pattern: "pulse"}
	for _, stale := range []string{"stale-receipt", strings.Repeat("0", 64)} {
		req.SourceRevision = stale
		if r := studioCall(t, h, "/api/pattern", req); r.Code != http.StatusConflict || read() != before {
			t.Fatalf("accepted absent or stale project receipt: %d", r.Code)
		}
	}
	req.SourceRevision = studioProjectReceipt(t, path)
	if r := studioCall(t, h, "/api/pattern", req); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), "pattern_in_use") || read() != before {
		t.Fatalf("delete without permission to remove bindings: %d %s", r.Code, r.Body)
	}
	req.Cascade = true
	r := studioCall(t, h, "/api/pattern", req)
	after := read()
	if r.Code != http.StatusOK || strings.Contains(after, "pattern pulse") || !strings.Contains(after, "bass=off") {
		t.Fatalf("delete pattern and binding: %d %s\n%s", r.Code, r.Body, after)
	}
	if r = studioCall(t, h, "/api/undo", studioEdit{Revision: studioRevision([]byte(after)), SourceRevision: studioProjectReceipt(t, path)}); r.Code != http.StatusOK || read() != before {
		t.Fatal("one Undo must restore the pattern and its uses", r.Code)
	}
}
