package runlog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

// InferGap is the quiet time that ends an inferred session.
const InferGap = 30 * time.Minute

// SessionQuery picks a session. An empty ID means the session with the
// newest run.
type SessionQuery struct {
	ID string
	// Since keeps only runs started within this time before Now. Zero keeps
	// every run. Now defaults to time.Now.
	Since time.Duration
	Now   time.Time
	// Home is the home folder that "~/" in a stored path stands for. Empty
	// means os.UserHomeDir.
	Home string
}

// SessionInfo is the header of a session.
type SessionInfo struct {
	ID           string   `json:"id"`
	Inferred     bool     `json:"inferred"`
	Actors       []string `json:"actors"`
	FirstAt      string   `json:"first_at"`
	LastAt       string   `json:"last_at"`
	Runs         int      `json:"runs"`
	EditsWritten int      `json:"edits_written"` // the session's own: its apply runs and its own records
	EditsOther   int      `json:"edits_other"`   // records in the window from another session
	EditsRefused int      `json:"edits_refused"`
}

// SessionItem is one row of the timeline: a run, or an edit-log record that
// no run in the session wrote (for example an edit made in Studio).
type SessionItem struct {
	Kind string `json:"kind"` // "run" or "edit"
	At   string `json:"at"`

	// Run fields.
	RunID         string  `json:"run_id,omitempty"`
	Command       string  `json:"command,omitempty"`
	Exit          int     `json:"exit"`
	ErrorCode     string  `json:"error_code,omitempty"`
	Gate          string  `json:"gate,omitempty"`
	Passed        *bool   `json:"passed"`
	WallMS        float64 `json:"wall_ms"`
	Summary       string  `json:"summary"`
	ScoreRevision string  `json:"score_revision,omitempty"`

	// Edit fields. EditSession is the record's own session id when it
	// differs from the session's (an edit made in Studio, for example).
	// Foreign is true for a record whose session is not this one, an empty
	// session included.
	EditSession string `json:"edit_session,omitempty"`
	Foreign     bool   `json:"foreign,omitempty"`
	Score       string `json:"score,omitempty"`
	Parent      string `json:"parent,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Author      string `json:"author,omitempty"`
	Label       string `json:"label,omitempty"`
	Intents     int    `json:"intents,omitempty"`
}

// GateTally says how often a gate held: "check 2 of 2".
type GateTally struct {
	Gate   string `json:"gate"`
	Passed int    `json:"passed"`
	Runs   int    `json:"runs"`
}

// SessionDoc is cicada.log.session.v1.
type SessionDoc struct {
	Schema   string        `json:"schema"`
	OK       bool          `json:"ok"`
	Skipped  int           `json:"skipped"`
	Session  SessionInfo   `json:"session"`
	Binaries []Binary      `json:"binaries"`
	Timeline []SessionItem `json:"timeline"`
	Gates    []GateTally   `json:"gates"`
}

type sessionGroup struct {
	id       string
	inferred bool
	entries  []Entry
}

// groupSessions splits the log into sessions. A run with a session id joins
// that session. Runs without one are grouped by gaps of InferGap.
func groupSessions(log *Log) []*sessionGroup {
	var groups []*sessionGroup
	named := map[string]*sessionGroup{}
	var open *sessionGroup
	for _, e := range log.Entries {
		if id := e.Line.Session; id != "" {
			g := named[id]
			if g == nil {
				g = &sessionGroup{id: id}
				named[id] = g
				groups = append(groups, g)
			}
			g.entries = append(g.entries, e)
			continue
		}
		if open == nil || e.At.Sub(open.entries[len(open.entries)-1].At) > InferGap {
			open = &sessionGroup{id: "inferred-" + e.Line.ID, inferred: true}
			groups = append(groups, open)
		}
		open.entries = append(open.entries, e)
	}
	return groups
}

// Session builds the session view: the runs of one session in order, merged
// with the edit-log records of the scores they name, and a tally per gate.
// Pass the project store and the user store to Read so a session that began
// with "cicada new" is whole.
//
// An edit-log record joins the session when its time falls inside the
// session's window (first run to last run), whatever its own session id: a
// Studio edit carries Studio's id. A record that an apply run already
// covers is shown once, as the run. With no id the session with the newest
// run is shown; an empty store gives an empty document. An id that matches
// no session gives unknown_session.
func Session(log *Log, q SessionQuery) (SessionDoc, error) {
	if q.Since > 0 {
		cutoff := nowOr(q.Now).Add(-q.Since)
		filtered := *log
		filtered.Entries = nil
		for _, e := range log.Entries {
			if !e.At.Before(cutoff) {
				filtered.Entries = append(filtered.Entries, e)
			}
		}
		log = &filtered
	}
	groups := groupSessions(log)
	var group *sessionGroup
	if q.ID == "" {
		for _, g := range groups {
			if group == nil || g.entries[len(g.entries)-1].At.After(group.entries[len(group.entries)-1].At) {
				group = g
			}
		}
		if group == nil {
			return SessionDoc{Schema: SessionSchema, OK: true, Skipped: log.Skipped,
				Session:  SessionInfo{Actors: []string{}},
				Binaries: []Binary{}, Timeline: []SessionItem{}, Gates: []GateTally{}}, nil
		}
	} else {
		for _, g := range groups {
			if g.id == q.ID {
				group = g
			}
		}
		if group == nil {
			return SessionDoc{}, &Error{Code: CodeUnknownSession, Message: fmt.Sprintf("no session has id %q", q.ID)}
		}
	}

	home := q.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	doc := SessionDoc{Schema: SessionSchema, OK: true, Skipped: log.Skipped, Binaries: []Binary{}, Timeline: []SessionItem{}, Gates: []GateTally{}}
	first, last := group.entries[0].At, group.entries[len(group.entries)-1].At
	doc.Session = SessionInfo{
		ID: group.id, Inferred: group.inferred, Actors: []string{},
		FirstAt: first.UTC().Format(timeFormat), LastAt: last.UTC().Format(timeFormat),
		Runs: len(group.entries),
	}

	actors := map[string]bool{}
	binaries := map[Binary]bool{}
	gateIndex := map[string]int{}
	type linkKey struct{ log, parent, revision string }
	linked := map[linkKey]bool{}
	logs := map[string]string{}  // edit-log path -> absolute score path
	written := map[string]bool{} // distinct revisions the session wrote
	other := map[string]bool{}   // distinct revisions others wrote in the window
	var items []SessionItem

	for _, e := range group.entries {
		l := e.Line
		if l.Actor != "" && !actors[l.Actor] {
			actors[l.Actor] = true
			doc.Session.Actors = append(doc.Session.Actors, l.Actor)
		}
		if !binaries[l.Binary] {
			binaries[l.Binary] = true
			doc.Binaries = append(doc.Binaries, l.Binary)
		}
		item := SessionItem{
			Kind: "run", At: l.At, RunID: l.ID, Command: l.Command, Exit: l.Exit, ErrorCode: l.ErrorCode,
			Gate: l.Gate(), Passed: l.Passed(), WallMS: l.WallMS, Summary: resultSummary(l),
		}
		var logPath string
		if l.Score != nil {
			item.ScoreRevision = l.Score.Revision
			if abs := absScore(e, home); abs != "" {
				logPath = editlog.Path(abs)
				if _, ok := logs[logPath]; !ok {
					logs[logPath] = abs
				}
			}
		}
		if item.Passed != nil {
			i, ok := gateIndex[item.Gate]
			if !ok {
				i = len(doc.Gates)
				gateIndex[item.Gate] = i
				doc.Gates = append(doc.Gates, GateTally{Gate: item.Gate})
			}
			doc.Gates[i].Runs++
			if *item.Passed {
				doc.Gates[i].Passed++
			}
		}
		if l.Command == "apply" {
			if w, _ := l.Result["written"].(bool); w {
				key := "run:" + l.ID
				if l.Score != nil && l.Score.RevisionAfter != "" {
					key = l.Score.RevisionAfter
					if logPath != "" {
						linked[linkKey{logPath, l.Score.Revision, l.Score.RevisionAfter}] = true
					}
				}
				written[key] = true
			}
			if refused, _ := l.Result["refused"].([]any); len(refused) > 0 {
				doc.Session.EditsRefused++
			}
		}
		items = append(items, item)
	}

	// Merge each edit log once, whatever number of scores share it.
	paths := make([]string, 0, len(logs))
	for p := range logs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		records, _, err := editlog.ReadLog(p)
		if err != nil {
			continue
		}
		for _, rec := range records {
			if rec.At.Before(first) || rec.At.After(last) {
				continue
			}
			// A record is the session's own when its session id equals the
			// id. In an inferred session an empty session id is its own too.
			own := rec.Session == group.id || (group.inferred && rec.Session == "")
			if own {
				written[rec.Revision] = true
			} else {
				other[rec.Revision] = true
			}
			if linked[linkKey{p, rec.Parent, rec.Revision}] {
				continue
			}
			item := SessionItem{
				Kind: "edit", At: rec.At.UTC().Format(timeFormat), Score: filepath.ToSlash(logs[p]),
				Parent: rec.Parent, Revision: rec.Revision, Author: rec.Author, Label: rec.Label,
				Intents: len(rec.Intents),
			}
			if !own {
				item.Foreign, item.EditSession = true, rec.Session
			}
			items = append(items, item)
		}
	}
	doc.Session.EditsWritten = len(written)
	doc.Session.EditsOther = len(other)
	sort.SliceStable(items, func(i, j int) bool { return items[i].At < items[j].At })
	doc.Timeline = items
	return doc, nil
}

// absScore resolves the score path of an entry: a project-store path is
// relative to its root; a user-store path is already absolute.
func absScore(e Entry, home string) string {
	p := e.Line.Score.Path
	if p == "" {
		return ""
	}
	// "~" stands for the home folder only in the user store; in a project
	// store it is a folder name.
	if e.Store.Root == "" {
		p = ExpandHome(p, home)
	}
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return p
	}
	if e.Store.Root == "" {
		return ""
	}
	return filepath.Join(e.Store.Root, p)
}

// resultSummary is the one-line description of a run's result. When the
// command wrote a string "summary", that is the line, and nothing else from
// the result is shown. Otherwise it is the fields the command wrote, in key
// order, with floats at 3 decimals at most and without gate and passed, then
// the revision a written apply produced and the error code. The reader holds
// no per-command logic.
func resultSummary(l Line) string {
	if text, ok := l.Result["summary"].(string); ok {
		return text
	}
	var parts []string
	keys := make([]string, 0, len(l.Result))
	for k := range l.Result {
		if k != "gate" && k != "passed" && k != "summary" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if text := valueText(l.Result[k]); text != "" {
			parts = append(parts, k+"="+text)
		}
	}
	if l.Score != nil && l.Score.RevisionAfter != "" {
		parts = append(parts, "-> "+short(l.Score.RevisionAfter))
	}
	if l.ErrorCode != "" {
		parts = append(parts, "error_code="+l.ErrorCode)
	}
	text := strings.Join(parts, " ")
	if len(text) > 80 {
		text = cutUTF8(text, 77) + "..."
	}
	return text
}

// floatText prints a number with at most 3 decimals and no trailing zeros.
func floatText(f float64) string {
	text := strconv.FormatFloat(f, 'f', 3, 64)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		text = "0"
	}
	return text
}

func valueText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return fmt.Sprint(x)
	case float64:
		return floatText(x)
	case []any:
		items := make([]string, 0, len(x))
		for _, it := range x {
			if s := valueText(it); s != "" {
				items = append(items, s)
			}
		}
		return strings.Join(items, ",")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		items := make([]string, 0, len(keys))
		for _, k := range keys {
			if s := valueText(x[k]); s != "" {
				items = append(items, k+":"+s)
			}
		}
		return strings.Join(items, ",")
	}
	return fmt.Sprint(v)
}
