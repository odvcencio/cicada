package runlog

import (
	"fmt"
	"strings"
	"time"
)

// Schemas of the reader's documents.
const (
	RunsSchema    = "cicada.log.runs.v1"
	SessionSchema = "cicada.log.session.v1"
	TrendSchema   = "cicada.log.trend.v1"
	StoreSchema   = "cicada.log.store.v1"
)

// RunsQuery filters the runs list. The zero value lists every run.
type RunsQuery struct {
	Command string        // only this command
	Failed  bool          // only runs with a non-zero exit
	Last    int           // only the newest N of the matches; 0 means all
	Since   time.Duration // only runs started within this time before Now
	Now     time.Time     // the clock for Since; zero means time.Now
}

// RunRow is one run in the list.
type RunRow struct {
	ID            string  `json:"id"`
	At            string  `json:"at"`
	Session       string  `json:"session"`
	Actor         string  `json:"actor"`
	Command       string  `json:"command"`
	Score         string  `json:"score"`
	ScoreRevision string  `json:"score_revision"`
	Exit          int     `json:"exit"`
	ErrorCode     string  `json:"error_code"`
	WallMS        float64 `json:"wall_ms"`
	Gate          string  `json:"gate"`
	Passed        *bool   `json:"passed"`
	Binary        string  `json:"binary"`
	// Summary is the result's "summary" text, or "" when the command wrote none.
	Summary string `json:"summary"`
}

// RunsDoc is cicada.log.runs.v1.
type RunsDoc struct {
	Schema  string   `json:"schema"`
	OK      bool     `json:"ok"`
	Skipped int      `json:"skipped"`
	Total   int      `json:"total"` // runs that matched, before Last
	Runs    []RunRow `json:"runs"`
}

func (q RunsQuery) matches(e Entry, cutoff time.Time) bool {
	if q.Command != "" && e.Line.Command != q.Command {
		return false
	}
	if q.Failed && e.Line.Exit == 0 {
		return false
	}
	if q.Since > 0 && e.At.Before(cutoff) {
		return false
	}
	return true
}

func nowOr(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}

// Runs lists runs, oldest first.
func Runs(log *Log, q RunsQuery) RunsDoc {
	doc := RunsDoc{Schema: RunsSchema, OK: true, Skipped: log.Skipped, Runs: []RunRow{}}
	cutoff := nowOr(q.Now).Add(-q.Since)
	var rows []RunRow
	for _, e := range log.Entries {
		if q.matches(e, cutoff) {
			rows = append(rows, runRow(e))
		}
	}
	doc.Total = len(rows)
	if q.Last > 0 && len(rows) > q.Last {
		rows = rows[len(rows)-q.Last:]
	}
	doc.Runs = append(doc.Runs, rows...)
	return doc
}

func runRow(e Entry) RunRow {
	l := e.Line
	row := RunRow{
		ID: l.ID, At: l.At, Session: l.Session, Actor: l.Actor, Command: l.Command,
		Exit: l.Exit, ErrorCode: l.ErrorCode, WallMS: l.WallMS,
		Gate: l.Gate(), Passed: l.Passed(), Binary: binaryLabel(l.Binary, false),
	}
	row.Summary, _ = l.Result["summary"].(string)
	if l.Score != nil {
		row.Score, row.ScoreRevision = l.Score.Path, l.Score.Revision
	}
	return row
}

// Show finds one run by full id, by unique id prefix, or "last" (the newest
// run). It returns the entry, whose Raw field is the stored line. An unknown
// or ambiguous reference gives an error with code unknown_run.
func Show(log *Log, ref string) (Entry, error) {
	if ref == "" {
		return Entry{}, &Error{Code: CodeUnknownRun, Message: "no run id given"}
	}
	if ref == "last" {
		if len(log.Entries) == 0 {
			return Entry{}, &Error{Code: CodeUnknownRun, Message: "the store has no runs"}
		}
		return log.Entries[len(log.Entries)-1], nil
	}
	var found []Entry
	for _, e := range log.Entries {
		if e.Line.ID == ref {
			return e, nil
		}
		if strings.HasPrefix(e.Line.ID, ref) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return Entry{}, &Error{Code: CodeUnknownRun, Message: fmt.Sprintf("no run has id %q", ref)}
	case 1:
		return found[0], nil
	}
	ids := make([]string, len(found))
	for i, e := range found {
		ids[i] = e.Line.ID
	}
	return Entry{}, &Error{Code: CodeUnknownRun, Message: fmt.Sprintf("id prefix %q matches %d runs: %s", ref, len(found), strings.Join(ids, ", "))}
}

// binaryLabel names a binary: its 12-character revision, or its version when
// the build had no revision. plus marks a modified tree with a bare "+"; the
// long form spells it out.
func binaryLabel(b Binary, plus bool) string {
	label := b.Revision
	if label == "" {
		label = b.Version
	}
	if b.Modified {
		if plus {
			return label + "+"
		}
		return label + "+modified"
	}
	return label
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
