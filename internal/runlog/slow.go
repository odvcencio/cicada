package runlog

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

// SlowSchema is the schema of the slow view.
const SlowSchema = "cicada.log.slow.v1"

// criticalNoteShare is the share of critical_ms one track must take for the
// note about the critical path.
const criticalNoteShare = 0.85

// SlowQuery picks the run. Run is an id, a unique id prefix or "last". With
// no Run, the last run of Command is used, and with neither, the last run.
type SlowQuery struct {
	Run     string
	Command string
}

// SlowRun is the header of the view.
type SlowRun struct {
	ID           string   `json:"id"`
	At           string   `json:"at"`
	Command      string   `json:"command"`
	Score        string   `json:"score"`
	Exit         int      `json:"exit"`
	WallMS       float64  `json:"wall_ms"`
	CPUUserMS    *float64 `json:"cpu_user_ms"`
	CPUSysMS     *float64 `json:"cpu_sys_ms"`
	PeakRSSBytes *int64   `json:"peak_rss_bytes"`
	AudioSeconds *float64 `json:"audio_seconds"`
	// TimesRealTime is audio_seconds / wall seconds.
	TimesRealTime *float64 `json:"times_real_time"`
}

// SlowStage is one stage span with its share of the wall time.
type SlowStage struct {
	Name     string           `json:"name"`
	StartMS  Num              `json:"start_ms"`
	MS       Num              `json:"ms"`
	Share    Num              `json:"share"`     // of wall_ms, 0 to 1; null when the span time is null
	TopLevel bool             `json:"top_level"` // no other span holds its interval
	Nested   bool             `json:"nested"`
	Parent   string           `json:"parent"`
	Attrs    map[string]int64 `json:"attrs"`
}

// SlowLanes is the lane summary of a render run.
type SlowLanes struct {
	Jobs       int         `json:"jobs"`
	Lanes      int         `json:"lanes"`
	LanesPeak  int         `json:"lanes_peak"`
	CriticalMS Num         `json:"critical_ms"`
	WorkMS     Num         `json:"work_ms"`
	WaitMS     Num         `json:"wait_ms"`
	Tracks     []LaneTrack `json:"tracks"` // slowest first
}

// SlowDoc is cicada.log.slow.v1.
type SlowDoc struct {
	Schema  string      `json:"schema"`
	OK      bool        `json:"ok"`
	Skipped int         `json:"skipped"`
	Run     SlowRun     `json:"run"`
	Stages  []SlowStage `json:"stages"` // slowest first
	// OutsideMS is wall time minus the union of the span intervals, never below 0.
	OutsideMS     Num        `json:"outside_ms"`
	OutsideShare  Num        `json:"outside_share"`
	StagesDropped int        `json:"stages_dropped"`
	Lanes         *SlowLanes `json:"lanes"`
	// Note is set when the slowest track holds up the whole render.
	Note string `json:"note"`
	// LanesNote says why Lanes is null. The caller sets it, for a render
	// that has no lane timings; it is empty for any other run.
	LanesNote string `json:"lanes_note"`
}

// Slow explains why one run was slow: its stages, sorted by time, with each
// share of the wall time. An unknown run gives unknown_run.
func Slow(log *Log, q SlowQuery) (SlowDoc, error) {
	var entry Entry
	switch {
	case q.Run != "":
		e, err := Show(log, q.Run)
		if err != nil {
			return SlowDoc{}, err
		}
		entry = e
	default:
		found := false
		for i := len(log.Entries) - 1; i >= 0; i-- {
			if q.Command == "" || log.Entries[i].Line.Command == q.Command {
				entry, found = log.Entries[i], true
				break
			}
		}
		if !found {
			msg := "the store has no runs"
			if q.Command != "" {
				msg = fmt.Sprintf("the store has no run of %q", q.Command)
			}
			return SlowDoc{}, &Error{Code: CodeUnknownRun, Message: msg}
		}
	}
	l := entry.Line
	doc := SlowDoc{Schema: SlowSchema, OK: true, Skipped: log.Skipped, Stages: []SlowStage{}, StagesDropped: l.StagesDropped}
	doc.Run = SlowRun{
		ID: l.ID, At: l.At, Command: l.Command, Exit: l.Exit, WallMS: l.WallMS,
		CPUUserMS: l.CPUUserMS, CPUSysMS: l.CPUSysMS, PeakRSSBytes: l.PeakRSSBytes,
	}
	if l.Score != nil {
		doc.Run.Score = l.Score.Path
	}
	if secs, ok := l.Result["audio_seconds"].(float64); ok && secs > 0 {
		doc.Run.AudioSeconds = &secs
		if l.WallMS > 0 {
			times := secs * 1000 / l.WallMS
			doc.Run.TimesRealTime = &times
		}
	}

	// A span is nested when another span's interval holds it. The time
	// outside stages is the wall time minus the union of all the intervals.
	type interval struct{ start, end float64 }
	spans := make([]interval, len(l.Stages))
	known := make([]bool, len(l.Stages))
	for i, s := range l.Stages {
		a, d := float64(s.StartMS), float64(s.MS)
		if !math.IsNaN(a) && !math.IsInf(a, 0) && !math.IsNaN(d) && !math.IsInf(d, 0) {
			spans[i], known[i] = interval{a, a + d}, true
		}
	}
	const eps = 1e-6
	for i, s := range l.Stages {
		st := SlowStage{Name: s.Name, StartMS: s.StartMS, MS: s.MS, Attrs: s.Attrs, Share: Num(math.NaN())}
		if known[i] && l.WallMS > 0 {
			st.Share = Num(float64(s.MS) / l.WallMS)
		}
		if known[i] {
			// The smallest span that holds this one. An equal interval
			// counts only for a span that comes earlier in the list.
			best := -1
			for j := range l.Stages {
				if j == i || !known[j] {
					continue
				}
				holds := spans[j].start <= spans[i].start+eps && spans[j].end >= spans[i].end-eps
				equal := math.Abs(spans[j].start-spans[i].start) <= eps && math.Abs(spans[j].end-spans[i].end) <= eps
				if !holds || (equal && j > i) {
					continue
				}
				if best < 0 || spans[j].end-spans[j].start < spans[best].end-spans[best].start {
					best = j
				}
			}
			if best >= 0 {
				st.Nested, st.Parent = true, l.Stages[best].Name
			}
		}
		st.TopLevel = !st.Nested
		doc.Stages = append(doc.Stages, st)
	}
	sort.SliceStable(doc.Stages, func(i, j int) bool { return finite(float64(doc.Stages[i].MS)) > finite(float64(doc.Stages[j].MS)) })
	if len(l.Stages) > 0 {
		var ivs []interval
		for i := range spans {
			if known[i] {
				iv := spans[i]
				iv.start = math.Max(iv.start, 0)
				if l.WallMS > 0 {
					iv.end = math.Min(iv.end, l.WallMS)
				}
				if iv.end > iv.start {
					ivs = append(ivs, iv)
				}
			}
		}
		sort.Slice(ivs, func(i, j int) bool { return ivs[i].start < ivs[j].start })
		covered, cur := 0.0, interval{}
		open := false
		for _, iv := range ivs {
			if !open || iv.start > cur.end {
				if open {
					covered += cur.end - cur.start
				}
				cur, open = iv, true
			} else if iv.end > cur.end {
				cur.end = iv.end
			}
		}
		if open {
			covered += cur.end - cur.start
		}
		outside := math.Max(l.WallMS-covered, 0)
		doc.OutsideMS = Num(finite(outside))
		if l.WallMS > 0 {
			doc.OutsideShare = Num(finite(outside / l.WallMS))
		}
	}

	if l.Lanes != nil {
		tracks := append([]LaneTrack{}, l.Lanes.Tracks...)
		sort.SliceStable(tracks, func(i, j int) bool { return finite(float64(tracks[i].MS)) > finite(float64(tracks[j].MS)) })
		doc.Lanes = &SlowLanes{Jobs: l.Lanes.Jobs, Lanes: l.Lanes.Lanes, LanesPeak: l.Lanes.LanesPeak,
			CriticalMS: l.Lanes.CriticalMS, WorkMS: l.Lanes.WorkMS, WaitMS: l.Lanes.WaitMS, Tracks: tracks}
		if len(tracks) > 0 && finite(float64(l.Lanes.CriticalMS)) > 0 &&
			finite(float64(tracks[0].MS)) >= criticalNoteShare*float64(l.Lanes.CriticalMS) {
			doc.Note = fmt.Sprintf("track %s takes %.0f ms of the %.0f ms critical path; more lanes will not make this render faster",
				tracks[0].Track, float64(tracks[0].MS), float64(l.Lanes.CriticalMS))
		}
	}
	return doc, nil
}

func finite(f float64) float64 {
	if f != f || f > 1e300 || f < -1e300 {
		return 0
	}
	return f
}

func wallText(ms float64) string {
	if ms >= 1000 {
		return fmt.Sprintf("%.2f s", ms/1000)
	}
	return fmt.Sprintf("%.0f ms", ms)
}

// RenderSlow prints the slow view (design section 4.1). The share of a span
// that another span holds in time is in parentheses: it is part of the
// larger span and does not add to the total.
func RenderSlow(w io.Writer, doc SlowDoc, t TextOptions) {
	r := doc.Run
	fmt.Fprintf(w, "run %s  %s %s  %s  exit %d%s\n", short(r.ID), dash(r.Command), dash(r.Score), t.clock(r.At), r.Exit, skippedNote(doc.Skipped))
	parts := []string{wallText(r.WallMS) + " wall"}
	if r.CPUUserMS != nil && r.CPUSysMS != nil {
		parts = append(parts, wallText(*r.CPUUserMS+*r.CPUSysMS)+" CPU")
	}
	if r.PeakRSSBytes != nil {
		parts = append(parts, fmt.Sprintf("peak %.0f MiB", float64(*r.PeakRSSBytes)/(1<<20)))
	}
	head := strings.Join(parts, ", ")
	if len(parts) == 1 {
		head += " (no CPU or memory figures)"
	}
	if r.AudioSeconds != nil {
		head += fmt.Sprintf("; %.1f s of audio", *r.AudioSeconds)
		if r.TimesRealTime != nil {
			if *r.TimesRealTime >= 10 {
				head += fmt.Sprintf(", %.0f times faster than real time", *r.TimesRealTime)
			} else {
				head += fmt.Sprintf(", %.1f times faster than real time", *r.TimesRealTime)
			}
		}
	}
	fmt.Fprintln(w, head)
	fmt.Fprintln(w)

	if len(doc.Stages) == 0 {
		fmt.Fprintln(w, "no stage timings in this run: only the wall time was recorded")
	} else {
		type row struct{ name, ms, share, extra string }
		var rows []row
		for _, s := range doc.Stages {
			share := "-"
			if f := float64(s.Share); !math.IsNaN(f) {
				share = fmt.Sprintf("%.0f%%", f*100)
			}
			if s.Nested {
				share = "(" + share + ")"
			}
			extra := ""
			if keys := sortedKeys(s.Attrs); len(keys) > 0 {
				items := make([]string, len(keys))
				for i, k := range keys {
					items[i] = fmt.Sprintf("%s %d", k, s.Attrs[k])
				}
				extra = strings.Join(items, ", ")
			}
			rows = append(rows, row{s.Name, msText(float64(s.MS)), share, extra})
		}
		rows = append(rows, row{"(outside a stage)", msText(float64(doc.OutsideMS)), fmt.Sprintf("%.0f%%", float64(doc.OutsideShare)*100), ""})
		nameW, msW, shareW := len("stage"), len("ms"), len("share")
		for _, x := range rows {
			nameW, msW, shareW = max(nameW, len(x.name)), max(msW, len(x.ms)), max(shareW, len(x.share))
		}
		fmt.Fprintf(w, "  %-*s  %*s  %*s\n", nameW, "stage", msW, "ms", shareW, "share")
		for _, x := range rows {
			line := fmt.Sprintf("  %-*s  %*s  %*s", nameW, x.name, msW, x.ms, shareW, x.share)
			if x.extra != "" {
				line += "  " + x.extra
			}
			fmt.Fprintln(w, line)
		}
		if doc.StagesDropped > 0 {
			fmt.Fprintf(w, "  (%d more stage spans were not recorded)\n", doc.StagesDropped)
		}
	}

	if doc.Lanes == nil {
		if doc.LanesNote != "" {
			fmt.Fprintln(w)
			fmt.Fprintln(w, doc.LanesNote)
		}
		return
	}
	fmt.Fprintln(w)
	ln := doc.Lanes
	fmt.Fprintf(w, "lanes: %d of %d jobs (peak %d); critical path %.0f ms, work %.0f ms, wait %.0f ms\n",
		ln.Lanes, ln.Jobs, ln.LanesPeak, float64(ln.CriticalMS), float64(ln.WorkMS), float64(ln.WaitMS))
	if len(ln.Tracks) > 0 {
		items := make([]string, len(ln.Tracks))
		for i, tr := range ln.Tracks {
			items[i] = fmt.Sprintf("%s %.0f", tr.Track, math.Round(float64(tr.MS)))
		}
		fmt.Fprintf(w, "slowest tracks (ms): %s\n", strings.Join(items, ", "))
	}
	if doc.Note != "" {
		fmt.Fprintf(w, "\nnote: %s\n", doc.Note)
	}
}

// msText prints a time with one decimal, or "-" for a null.
func msText(ms float64) string {
	if math.IsNaN(ms) || math.IsInf(ms, 0) {
		return "-"
	}
	return fmt.Sprintf("%.1f", ms)
}

func sortedKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
