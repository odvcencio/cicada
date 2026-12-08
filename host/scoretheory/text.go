package scoretheory

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// textWriter writes the text report. Steps count from 1 in text.
type textWriter struct {
	w io.Writer
}

func (t *textWriter) printf(format string, args ...any) {
	fmt.Fprintf(t.w, format, args...)
}

func (t *textWriter) heading(name string) { t.printf("%s\n", name) }

// The text sections, in the order of the report: the first
// line, rhythm, chords, lines, findings. After them come the tracks and the
// limits of the reading. Each section prints nothing when its list is empty.
// The item that fills a list writes the body of its section function.

// WriteText writes the text report.
func (r *Report) WriteText(w io.Writer) {
	t := &textWriter{w: w}
	writeFirstLine(t, r)
	writeRhythmSection(t, r)
	writeChordSection(t, r)
	writeLineSection(t, r)
	writePitchReasons(t, r)
	writeFindingsSection(t, r)
	writeTracksSection(t, r)
	writeLimitsSection(t, r)
}

// formatMilli writes thousandths as a decimal without trailing zeros: 100000
// is "100", 98500 is "98.5".
func formatMilli(milli int) string {
	whole, frac := milli/1000, milli%1000
	if frac == 0 {
		return strconv.Itoa(whole)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%03d", whole, frac), "0")
}

func writeFirstLine(t *textWriter, r *Report) {
	span := fmt.Sprintf("%d bars", r.Score.BarsRead)
	if r.Score.BarsRead == 1 {
		span = "1 bar"
	}
	if r.Score.FromBar > 1 {
		span = fmt.Sprintf("bars %d to %d", r.Score.FromBar, r.Score.FromBar+r.Score.BarsRead-1)
	}
	t.printf("%s: %s of %s at %s BPM, key %s, profile %s. Notes are read as playback plays them; nothing is rendered.\n",
		r.Score.Path, span, r.Score.Meter, formatMilli(r.Score.TempoMilli), r.Score.Key, r.Profile)
}

// writeRhythmSection prints the rhythm section.
func writeRhythmSection(t *textWriter, r *Report) {
	if len(r.Rhythms) == 0 && len(r.CrossRhythms) == 0 && len(r.Polymetre) == 0 {
		return
	}
	t.heading("rhythm")
	nameWidth, laneWidth, rowWidth := 0, 0, 0
	for _, x := range r.Rhythms {
		nameWidth = max(nameWidth, len(x.Track)+1+len(x.Pattern))
		laneWidth = max(laneWidth, len(x.Lane))
		rowWidth = max(rowWidth, len(rowWords(x)))
	}
	for i, x := range r.Rhythms {
		line := fmt.Sprintf("  %-*s  %-*s  %-*s  %s", nameWidth, x.Track+"/"+x.Pattern, laneWidth, x.Lane, rowWidth, rowWords(x), rhythmSentence(x))
		if x.Class != "silent" && x.Class != "" {
			line += "; " + syncopationWords(x)
		}
		t.printf("%s\n", strings.TrimRight(line, " "))
		if i+1 == len(r.Rhythms) || r.Rhythms[i+1].Track != x.Track || r.Rhythms[i+1].Pattern != x.Pattern {
			if words := drumReasonsLine(r, x.Track, x.Pattern); words != "" {
				t.printf("  %-*s  %s\n", nameWidth, x.Track+"/"+x.Pattern, words)
			}
		}
	}
	var bar int64
	if r.ctx != nil {
		bar = r.ctx.grid.BarTicks
	}
	for _, x := range r.CrossRhythms {
		t.printf("  cross-rhythm %s: %s against %s, %s; they meet again after %s\n",
			sceneWords(x.Scene), laneRefText(x.A), laneRefText(x.B), x.Ratio, barsWords(x.CycleTicks, bar))
	}
	for _, x := range r.Polymetre {
		t.printf("  polymetre %s: %s against %s; they meet again after %s, and the scene runs %s\n",
			sceneWords(x.Scene), laneRefText(x.A), laneRefText(x.B), barsWords(int64(x.RealignBars)*bar, bar), barsWords(int64(x.SceneBars)*bar, bar))
	}
}

// writeChordSection prints the chords section.
func writeChordSection(t *textWriter, r *Report) {
	if len(r.Chords) == 0 && len(r.Harmony) == 0 && r.Key.Reading == nil {
		return
	}
	t.heading("chords")
	writeChordLines(t, r)
}

// writeLineSection prints the lines section.
func writeLineSection(t *textWriter, r *Report) { writeMotionText(t, r) }

// writeFindingsSection prints the findings section.
func writeFindingsSection(t *textWriter, r *Report) {
	if len(r.Findings) == 0 {
		return
	}
	t.heading("findings")
	writeFindingList(t, r)
}

func writeTracksSection(t *textWriter, r *Report) {
	if len(r.Tracks) == 0 {
		return
	}
	idWidth, roleWidth := 0, 0
	for _, track := range r.Tracks {
		idWidth = max(idWidth, len(track.ID))
		roleWidth = max(roleWidth, len(track.Role))
	}
	t.heading("tracks")
	for _, track := range r.Tracks {
		line := fmt.Sprintf("  %-*s  %-*s  %d %s", idWidth, track.ID, roleWidth, track.Role, track.Events, plural(track.Events, "event", "events"))
		if track.LowestName != "" {
			line += fmt.Sprintf("  %s to %s, median %s", track.LowestName, track.HighestName, track.MedianName)
		}
		t.printf("%s\n", line)
	}
}

func writeLimitsSection(t *textWriter, r *Report) {
	if len(r.Limits) == 0 {
		return
	}
	t.heading("limits")
	for _, limit := range r.Limits {
		t.printf("  %s\n", limit)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
