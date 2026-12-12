package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
	"time"
)

// Entry is one run line read from a store.
type Entry struct {
	Line Line
	At   time.Time
	// Raw is the line as stored, without the newline.
	Raw json.RawMessage
	// Store is the store the line came from.
	Store Store
}

// Log is every readable run line of one or more stores, sorted by at, then
// id.
type Log struct {
	Entries []Entry
	// Skipped counts lines that did not parse or had an unknown schema.
	Skipped int
	Stores  []Store
}

// knownSchemas are the run-line versions the reader understands: the newest
// two. Only v1 exists so far.
var knownSchemas = map[string]bool{RunSchema: true}

// Read reads runs.1.jsonl and runs.jsonl of each store. A missing file or
// folder is an empty store. A line that does not parse, has no usable "at",
// or has an unknown schema is skipped and counted. An error is returned only
// when a file exists and cannot be read.
func Read(stores ...Store) (*Log, error) {
	log := &Log{}
	seen := map[string]bool{}
	for _, s := range stores {
		if seen[s.Dir] {
			continue
		}
		seen[s.Dir] = true
		log.Stores = append(log.Stores, s)
		for _, path := range s.Segments(RunsFile) {
			data, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, &Error{Code: CodeStoreUnreadable, Message: "cannot read " + path, Err: err}
			}
			for _, raw := range bytes.Split(data, []byte("\n")) {
				if len(bytes.TrimSpace(raw)) == 0 {
					continue
				}
				var line Line
				if json.Unmarshal(raw, &line) != nil || !knownSchemas[line.Schema] {
					log.Skipped++
					continue
				}
				at, err := line.Time()
				if err != nil {
					log.Skipped++
					continue
				}
				line.normalize()
				log.Entries = append(log.Entries, Entry{Line: line, At: at, Raw: append(json.RawMessage(nil), raw...), Store: s})
			}
		}
	}
	sort.SliceStable(log.Entries, func(i, j int) bool {
		a, b := log.Entries[i], log.Entries[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.Line.ID < b.Line.ID
	})
	return log, nil
}
