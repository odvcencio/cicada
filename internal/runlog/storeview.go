package runlog

import (
	"bytes"
	"os"
	"path/filepath"
)

// FileInfo describes one file of a store.
type FileInfo struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Lines int    `json:"lines"`
}

// StoreDoc is cicada.log.store.v1.
type StoreDoc struct {
	Schema   string `json:"schema"`
	OK       bool   `json:"ok"`
	Skipped  int    `json:"skipped"`
	Path     string `json:"path"`
	Scope    string `json:"scope"` // "project" or "user"
	Root     string `json:"root"`
	Writable bool   `json:"writable"`
	Enabled  bool   `json:"enabled"`
	// Reason is empty when the store is on; otherwise env, marker or
	// user_marker.
	Reason string     `json:"reason"`
	Files  []FileInfo `json:"files"`
}

// StoreInfo describes a store without creating it.
func StoreInfo(o Options, s Store) StoreDoc {
	o = o.fill()
	doc := StoreDoc{Schema: StoreSchema, OK: true, Path: s.Dir, Scope: "project", Root: s.Root, Files: []FileInfo{}}
	if s.User {
		doc.Scope = "user"
	}
	doc.Enabled, doc.Reason = s.Status(o)
	doc.Writable = writable(s.Dir)
	for _, name := range StoreFiles {
		for _, path := range s.Segments(name) {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			lines := 0
			for _, raw := range bytes.Split(data, []byte("\n")) {
				if len(bytes.TrimSpace(raw)) > 0 {
					lines++
				}
			}
			doc.Files = append(doc.Files, FileInfo{Name: filepath.Base(path), Bytes: int64(len(data)), Lines: lines})
		}
	}
	return doc
}

// writable probes the store folder, or the closest existing folder above it,
// with a temporary file that it removes at once.
func writable(dir string) bool {
	for {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			f, err := os.CreateTemp(dir, ".probe-*")
			if err != nil {
				return false
			}
			name := f.Name()
			f.Close()
			os.Remove(name)
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
