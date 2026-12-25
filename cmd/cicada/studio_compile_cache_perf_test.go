package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStudioPollAndWorkspaceRecoverRestoredInclude(t *testing.T) {
	s, _, parts := interactivityFixture(t)
	t.Cleanup(s.transport.stop)
	handler := s.routes()
	read := func(endpoint string, valid bool) string {
		t.Helper()
		res := interactivityCall(handler, endpoint, "")
		var body struct {
			Valid          bool   `json:"valid"`
			SourceRevision string `json:"source_revision"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Valid != valid {
			t.Fatalf("%s status=%d valid=%v, want %v", endpoint, res.Code, body.Valid, valid)
		}
		return body.SourceRevision
	}
	cold := read("/api/state", true)
	if cold == "" || read("/api/workspace", true) != cold || read("/api/state", true) != cold {
		t.Fatal("cold and warm reads must identify the same score")
	}
	data, err := os.ReadFile(parts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parts, parts+".away"); err != nil {
		t.Fatal(err)
	}
	read("/api/state", false)
	read("/api/workspace", false)
	if err := os.WriteFile(parts, append(data, []byte("\n// restored\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	restored := read("/api/workspace", true)
	if restored == "" || restored == cold || read("/api/state", true) != restored {
		t.Fatal("restored include must update the workspace and poll revisions together")
	}
}

func TestStudioCompileCacheFileBytesEqual(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imported.cicada")
	want := bytes.Repeat([]byte("0123456789abcdef"), 4097)
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}

	if equal, err := fileBytesEqual(path, want); err != nil || !equal {
		t.Fatalf("matching file: equal=%v err=%v", equal, err)
	}
	changed := bytes.Clone(want)
	changed[len(changed)/2] ^= 0xff
	for name, candidate := range map[string][]byte{
		"different byte": changed,
		"longer":         append(bytes.Clone(want), 'x'),
		"truncated":      want[:len(want)-1],
		"empty":          nil,
	} {
		t.Run(name, func(t *testing.T) {
			if equal, err := fileBytesEqual(path, candidate); err != nil || equal {
				t.Fatalf("mismatching file: equal=%v err=%v", equal, err)
			}
		})
	}
	if equal, err := fileBytesEqual(filepath.Join(t.TempDir(), "missing"), want); err == nil || equal {
		t.Fatalf("missing file: equal=%v err=%v", equal, err)
	}
}

func BenchmarkStudioCompileCacheFileBytesEqual(b *testing.B) {
	path := filepath.Join(b.TempDir(), "large-import.cicada")
	want := bytes.Repeat([]byte("large imported score\n"), 1<<16)
	if err := os.WriteFile(path, want, 0o600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(want)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		equal, err := fileBytesEqual(path, want)
		if err != nil || !equal {
			b.Fatalf("equal=%v err=%v", equal, err)
		}
	}
}
