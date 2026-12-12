package runlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"
)

// TextOptions controls the text views. Times print in local time unless UTC
// is set.
type TextOptions struct {
	UTC bool
}

func (t TextOptions) clock(at string) string {
	return t.format(at, "2006-01-02 15:04:05")
}

func (t TextOptions) format(at, layout string) string {
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	if t.UTC {
		return parsed.UTC().Format(layout)
	}
	return parsed.Local().Format(layout)
}

func skippedNote(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "; 1 line skipped"
	}
	return fmt.Sprintf("; %d lines skipped", n)
}

// tableWriter aligns columns and strips the spaces that end a line.
type tableWriter struct {
	tw  *tabwriter.Writer
	buf bytes.Buffer
	out io.Writer
}

func table(w io.Writer) *tableWriter {
	t := &tableWriter{out: w}
	t.tw = tabwriter.NewWriter(&t.buf, 0, 0, 2, ' ', 0)
	return t
}

func (t *tableWriter) Write(p []byte) (int, error) { return t.tw.Write(p) }

func (t *tableWriter) Flush() {
	t.tw.Flush()
	for _, line := range strings.SplitAfter(t.buf.String(), "\n") {
		if line == "" {
			continue
		}
		fmt.Fprintln(t.out, strings.TrimRight(line, " \n"))
	}
	t.buf.Reset()
}

// clip shortens text to n characters, with an ellipsis when it cuts.
func clip(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	runes := []rune(text)
	return string(runes[:n-3]) + "..."
}

// maxTextSummary is the longest summary a text view prints.
const maxTextSummary = 100

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// RenderRuns prints the runs list.
func RenderRuns(w io.Writer, doc RunsDoc, t TextOptions) {
	fmt.Fprintf(w, "runs: %d shown of %d%s\n", len(doc.Runs), doc.Total, skippedNote(doc.Skipped))
	if len(doc.Runs) == 0 {
		return
	}
	fmt.Fprintln(w)
	tw := table(w)
	fmt.Fprintln(tw, "  time\tid\tcommand\tscore\trev\texit\tresult\tms")
	for _, r := range doc.Runs {
		result := "ok"
		switch {
		case r.Passed != nil && *r.Passed:
			result = "PASS"
		case r.Passed != nil:
			result = "FAIL"
		case r.Exit != 0:
			result = "exit " + fmt.Sprint(r.Exit)
		}
		if r.Summary != "" {
			result += " " + clip(r.Summary, maxTextSummary)
		}
		// A summary that already names the error code ("refused: usage")
		// does not get the code a second time.
		if r.ErrorCode != "" && !strings.Contains(r.Summary, r.ErrorCode) {
			result += " " + r.ErrorCode
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%d\t%s\t%.0f\n",
			t.clock(r.At), short(r.ID), dash(r.Command), dash(r.Score), dash(short(r.ScoreRevision)), r.Exit, result, r.WallMS)
	}
	tw.Flush()
}

// RenderShow prints one run: a short summary, then every stored field as
// indented JSON.
func RenderShow(w io.Writer, e Entry, t TextOptions) {
	l := e.Line
	fmt.Fprintf(w, "run %s  %s  %s\n", l.ID, dash(l.Command), t.clock(l.At))
	if l.Score != nil {
		fmt.Fprintf(w, "score %s  revision %s\n", dash(l.Score.Path), dash(short(l.Score.Revision)))
	}
	fmt.Fprintf(w, "exit %d, %.1f ms wall, binary %s, sound revision %d\n", l.Exit, l.WallMS, binaryLabel(l.Binary, false), l.Binary.SoundRevision)
	if l.ErrorCode != "" {
		fmt.Fprintf(w, "error code %s\n", l.ErrorCode)
	}
	if l.Panic != nil {
		fmt.Fprintf(w, "panic %s\n", l.Panic.Value)
	}
	if len(l.Stages) > 0 {
		fmt.Fprintln(w)
		tw := table(w)
		fmt.Fprintln(tw, "  stage\tstart ms\tms")
		for _, s := range l.Stages {
			fmt.Fprintf(tw, "  %s\t%.1f\t%.1f\n", s.Name, s.StartMS, s.MS)
		}
		tw.Flush()
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, e.Raw, "", "  ") == nil {
		fmt.Fprintf(w, "\n%s\n", pretty.String())
	}
}

// RenderSession prints the session view of the design (section 4.2).
func RenderSession(w io.Writer, doc SessionDoc, t TextOptions) {
	s := doc.Session
	if s.ID == "" {
		fmt.Fprintf(w, "no sessions%s\n", skippedNote(doc.Skipped))
		return
	}
	name := s.ID
	if s.Inferred {
		name += " (inferred)"
	}
	counts := fmt.Sprintf("%d %s, %d %s written, %d %s refused",
		s.Runs, plural(s.Runs, "run", "runs"),
		s.EditsWritten, plural(s.EditsWritten, "edit", "edits"),
		s.EditsRefused, plural(s.EditsRefused, "edit", "edits"))
	if s.EditsOther > 0 {
		counts += fmt.Sprintf(", %d %s by others", s.EditsOther, plural(s.EditsOther, "edit", "edits"))
	}
	fmt.Fprintf(w, "session %s  actor %s  %s to %s  %s%s\n", name, dash(strings.Join(s.Actors, ",")),
		t.clock(s.FirstAt), t.format(s.LastAt, "15:04:05"), counts, skippedNote(doc.Skipped))
	bins := make([]string, len(doc.Binaries))
	for i, b := range doc.Binaries {
		bins[i] = fmt.Sprintf("%s, sound revision %d", binaryLabel(b, false), b.SoundRevision)
	}
	fmt.Fprintf(w, "binary %s\n\n", strings.Join(bins, "; "))
	tw := table(w)
	fmt.Fprintln(tw, "  time\tcommand\tscore rev\tresult\tms")
	for _, it := range doc.Timeline {
		clock := t.format(it.At, "15:04:05")
		if it.Kind == "edit" {
			text := "edit"
			if it.Author != "" {
				text += " by " + it.Author
			}
			if it.Foreign {
				if it.EditSession == "" {
					text += " [other]"
				} else {
					text += " [session " + it.EditSession + "]"
				}
			}
			text += fmt.Sprintf(" -> %s, %d %s written", short(it.Revision), it.Intents, plural(it.Intents, "intent", "intents"))
			if it.Label != "" {
				text += " (" + it.Label + ")"
			}
			fmt.Fprintf(tw, "  %s\tedit\t%s\t%s\t-\n", clock, dash(short(it.Parent)), text)
			continue
		}
		verdict := "ok"
		switch {
		case it.Passed != nil && *it.Passed:
			verdict = "PASS"
		case it.Passed != nil:
			verdict = "FAIL"
		case it.Exit != 0:
			verdict = fmt.Sprintf("exit %d", it.Exit)
		}
		if it.Summary != "" {
			verdict += " " + clip(it.Summary, maxTextSummary)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%.0f\n", clock, dash(it.Command), dash(short(it.ScoreRevision)), verdict, it.WallMS)
	}
	tw.Flush()
	if len(doc.Gates) > 0 {
		parts := make([]string, len(doc.Gates))
		for i, g := range doc.Gates {
			parts[i] = fmt.Sprintf("%s %d of %d", g.Gate, g.Passed, g.Runs)
		}
		fmt.Fprintf(w, "\ngates: %s\n", strings.Join(parts, ", "))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// RenderTrend prints the trend view of the design (section 4.3).
func RenderTrend(w io.Writer, doc TrendDoc, t TextOptions) {
	command := doc.Command
	if command == "" {
		command = "all commands"
	}
	if doc.Runs == 0 {
		fmt.Fprintf(w, "%s: no runs%s\n", command, skippedNote(doc.Skipped))
		return
	}
	t = TextOptions{UTC: doc.UTC} // days were grouped in this zone
	order := "by binary revision in order of first use"
	if doc.By == ByDay {
		order = "by day"
	}
	fmt.Fprintf(w, "%s: %d %s, %s to %s, %s%s\n\n", command, doc.Runs, plural(doc.Runs, "run", "runs"),
		t.format(doc.FirstAt, "2006-01-02"), t.format(doc.LastAt, "2006-01-02"), order, skippedNote(doc.Skipped))
	tw := table(w)
	fmt.Fprintln(tw, "  key\tsound\truns\tfailed\tmost common error\tmedian ms\tp90 ms\tms per audio s\t")
	for _, r := range doc.Rows {
		mark := ""
		if r.Mark != nil {
			var why []string
			if r.Mark.FailedUp {
				why = append(why, fmt.Sprintf("failed up %.0f points", r.Mark.FailedPoints))
			}
			if r.Mark.MedianUp {
				why = append(why, fmt.Sprintf("median up %.0f%%", r.Mark.MedianPercent))
			}
			mark = "<- " + strings.Join(why, ", ")
		}
		perSec := ""
		if r.MSPerAudioS != nil {
			perSec = fmt.Sprintf("%.1f", *r.MSPerAudioS)
		}
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%d (%.0f%%)\t%s\t%.0f\t%.0f\t%s\t%s\n",
			r.Key, r.SoundRevision, r.Runs, r.Failed, r.FailedShare*100, dash(r.TopError), r.MedianMS, r.P90MS, perSec, mark)
	}
	tw.Flush()
	if n := len(doc.Crashes); n > 0 {
		c := doc.Crashes[n-1]
		fmt.Fprintf(w, "\n%d %s (internal_error), the last on %s: cicada log show %s\n", n, plural(n, "crash", "crashes"), c.Key, c.RunID)
	}
}

// RenderStore prints the store view.
func RenderStore(w io.Writer, doc StoreDoc, t TextOptions) {
	fmt.Fprintf(w, "store %s\n", doc.Path)
	scope := doc.Scope + " store"
	if doc.Root != "" {
		scope += " of " + doc.Root
	}
	fmt.Fprintf(w, "%s, %s\n", scope, map[bool]string{true: "writable", false: "not writable"}[doc.Writable])
	switch {
	case doc.Enabled:
		fmt.Fprintln(w, "telemetry is on")
	case doc.Reason == ReasonEnv:
		fmt.Fprintln(w, "telemetry is off: CICADA_TELEMETRY is off, 0 or false")
	case doc.Reason == ReasonUserMarker:
		fmt.Fprintln(w, "telemetry is off: the user store has an off marker")
	default:
		fmt.Fprintln(w, "telemetry is off: this store has an off marker")
	}
	if len(doc.Files) == 0 {
		fmt.Fprintln(w, "no files")
		return
	}
	fmt.Fprintln(w)
	tw := table(w)
	fmt.Fprintln(tw, "  file\tbytes\tlines")
	for _, f := range doc.Files {
		fmt.Fprintf(tw, "  %s\t%d\t%d\n", f.Name, f.Bytes, f.Lines)
	}
	tw.Flush()
}
