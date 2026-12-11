package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"time"
)

// LiveData is every live line of one Live: one process's run of a session. Two
// runs that share a session id are two LiveData.
type LiveData struct {
	ID      string // the session id
	LiveID  string // "" for a line written before live_id existed
	Start   *LiveSession
	End     *LiveSession
	Health  []Health
	Glitch  []Glitch
	FirstAt time.Time
	LastAt  time.Time
}

// LiveLog is the live lines of one or more stores, grouped by session.
type LiveLog struct {
	Sessions []*LiveData // in order of first line
	Skipped  int
}

// ReadLive reads live.1.jsonl and live.jsonl of each store. A line that does
// not parse, has no usable "at" or has an unknown schema is skipped and
// counted. A missing file is an empty store.
func ReadLive(stores ...Store) (*LiveLog, error) {
	log := &LiveLog{}
	byID := map[string]*LiveData{}
	seen := map[string]bool{}
	get := func(id, liveID string, at time.Time) *LiveData {
		key := "live:" + liveID
		if liveID == "" {
			key = "session:" + id // a line with no live_id: group by session
		}
		d := byID[key]
		if d == nil {
			d = &LiveData{ID: id, LiveID: liveID, FirstAt: at, LastAt: at}
			byID[key] = d
			log.Sessions = append(log.Sessions, d)
		}
		if at.Before(d.FirstAt) {
			d.FirstAt = at
		}
		if at.After(d.LastAt) {
			d.LastAt = at
		}
		return d
	}
	for _, s := range stores {
		if seen[s.Dir] {
			continue
		}
		seen[s.Dir] = true
		for _, path := range s.Segments(LiveFile) {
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
				var probe struct {
					Schema  string `json:"schema"`
					At      string `json:"at"`
					Session string `json:"session"`
					LiveID  string `json:"live_id"`
				}
				if json.Unmarshal(raw, &probe) != nil || probe.Session == "" {
					log.Skipped++
					continue
				}
				at, atErr := time.Parse(time.RFC3339Nano, probe.At)
				if atErr != nil {
					log.Skipped++
					continue
				}
				switch probe.Schema {
				case HealthSchema:
					var h Health
					if json.Unmarshal(raw, &h) != nil {
						log.Skipped++
						continue
					}
					d := get(probe.Session, probe.LiveID, at)
					d.Health = append(d.Health, h)
				case GlitchSchema:
					var g Glitch
					if json.Unmarshal(raw, &g) != nil {
						log.Skipped++
						continue
					}
					g.normalize()
					d := get(probe.Session, probe.LiveID, at)
					d.Glitch = append(d.Glitch, g)
				case LiveSessionSchema:
					var ls LiveSession
					if json.Unmarshal(raw, &ls) != nil {
						log.Skipped++
						continue
					}
					d := get(probe.Session, probe.LiveID, at)
					switch ls.Phase {
					case "start":
						d.Start = &ls
					case "end":
						d.End = &ls
					default:
						log.Skipped++
					}
				default:
					log.Skipped++
				}
			}
		}
	}
	sort.SliceStable(log.Sessions, func(i, j int) bool { return log.Sessions[i].FirstAt.Before(log.Sessions[j].FirstAt) })
	for _, d := range log.Sessions {
		sort.SliceStable(d.Health, func(i, j int) bool { return d.Health[i].At < d.Health[j].At })
		sort.SliceStable(d.Glitch, func(i, j int) bool { return d.Glitch[i].At < d.Glitch[j].At })
	}
	return log, nil
}

// GlitchQuery picks the live session. Session is a session id or a live id;
// empty means the one with the newest line. A session id that several live
// sessions share gives the latest of them: the others are listed in Siblings
// of the document, and GlitchesAll returns every one.
type GlitchQuery struct {
	Session string
}

// GlitchSession is the header of the glitches view.
type GlitchSession struct {
	ID        string  `json:"id"`
	LiveID    string  `json:"live_id"`
	Kind      string  `json:"kind"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at"`
	Rebuilt   bool    `json:"rebuilt"` // no end line: rebuilt from the health samples
	DurationS Num     `json:"duration_s"`
	PlayS     Num     `json:"play_s"`
	Device    *Device `json:"device"`
	// Devices are the other devices the session used, in order of first use
	// (empty when it used one).
	Devices  []Device  `json:"devices"`
	Load     LoadStats `json:"load"`
	Glitches int       `json:"glitches"`
	Exit     string    `json:"exit"`
	Samples  int       `json:"health_samples"`
}

// GlitchRow is one glitch event.
type GlitchRow struct {
	At            string `json:"at"`
	Source        string `json:"source"`
	Count         int    `json:"count"`
	Bar           int    `json:"bar"`
	Beat          int    `json:"beat"`
	ScoreRevision string `json:"score_revision"`
	LoadBefore    []Num  `json:"load_before"`
	LoadAt        Num    `json:"load_at"`
	Context       string `json:"context"`
}

// GlitchDoc is cicada.log.glitches.v1. With no live session in the store,
// Session is null and Events is empty.
type GlitchDoc struct {
	Schema    string         `json:"schema"`
	OK        bool           `json:"ok"`
	Skipped   int            `json:"skipped"`
	Session   *GlitchSession `json:"session"`
	Events    []GlitchRow    `json:"events"`
	Reproduce string         `json:"reproduce"`
	// Siblings are the other live sessions that share the session id.
	Siblings []GlitchSession `json:"siblings"`
}

// Glitches builds the glitches view of the last session, or the one named.
// A named session that does not exist gives unknown_session; an empty store
// gives an empty document. A session with no end line is rebuilt from its
// health samples: play time is the sum of the windows, the mean load is the
// mean weighted by window, p99 is the largest p99 of any sample (an upper
// bound) and max is the largest max.
func Glitches(log *LiveLog, q GlitchQuery) (GlitchDoc, error) {
	doc := GlitchDoc{Schema: GlitchesSchema, OK: true, Skipped: log.Skipped, Events: []GlitchRow{}, Siblings: []GlitchSession{}}
	var d *LiveData
	var matches []*LiveData
	if q.Session == "" {
		for _, s := range log.Sessions {
			if d == nil || s.LastAt.After(d.LastAt) {
				d = s
			}
		}
		if d == nil {
			return doc, nil
		}
		matches = []*LiveData{d}
	} else {
		matches = matchLive(log, q.Session)
		if len(matches) == 0 {
			return GlitchDoc{}, &Error{Code: CodeUnknownSession, Message: fmt.Sprintf("no live session has id %q", q.Session)}
		}
		d = matches[0]
		for _, s := range matches {
			if s.LastAt.After(d.LastAt) {
				d = s
			}
		}
	}
	for _, s := range log.Sessions {
		if s != d && s.ID == d.ID {
			doc.Siblings = append(doc.Siblings, *liveHeader(s))
		}
	}
	built := buildGlitchDoc(log, d)
	built.Siblings = doc.Siblings
	return built, nil
}

// GlitchesAll returns one document for each live session that matches: all
// the live sessions that share a session id, oldest first, or the one live id.
func GlitchesAll(log *LiveLog, q GlitchQuery) ([]GlitchDoc, error) {
	matches := log.Sessions
	if q.Session != "" {
		matches = matchLive(log, q.Session)
		if len(matches) == 0 {
			return nil, &Error{Code: CodeUnknownSession, Message: fmt.Sprintf("no live session has id %q", q.Session)}
		}
	}
	docs := []GlitchDoc{}
	for _, d := range matches {
		docs = append(docs, buildGlitchDoc(log, d))
	}
	return docs, nil
}

// matchLive finds the live sessions whose live id, or else session id, is id.
func matchLive(log *LiveLog, id string) []*LiveData {
	for _, s := range log.Sessions {
		if s.LiveID == id {
			return []*LiveData{s}
		}
	}
	var out []*LiveData
	for _, s := range log.Sessions {
		if s.ID == id {
			out = append(out, s)
		}
	}
	return out
}

// liveHeader is the header of a live session: kind, times, and device.
func liveHeader(d *LiveData) *GlitchSession {
	gs := &GlitchSession{ID: d.ID, LiveID: d.LiveID, Samples: len(d.Health), Devices: []Device{}}
	if d.Start != nil {
		gs.Kind = d.Start.Kind
		gs.StartedAt = d.Start.At
	} else if d.End != nil {
		gs.Kind = d.End.Kind
	}
	if gs.StartedAt == "" {
		gs.StartedAt = d.FirstAt.UTC().Format(timeFormat)
	}
	gs.EndedAt = d.LastAt.UTC().Format(timeFormat)
	if d.End != nil {
		gs.EndedAt = d.End.At
	}
	return gs
}

func buildGlitchDoc(log *LiveLog, d *LiveData) GlitchDoc {
	doc := GlitchDoc{Schema: GlitchesSchema, OK: true, Skipped: log.Skipped, Events: []GlitchRow{}, Siblings: []GlitchSession{}}
	gs := liveHeader(d)
	gs.Device, gs.Devices = sessionDevices(d)
	if d.End != nil {
		gs.EndedAt = d.End.At
		if d.End.DurationS != nil {
			gs.DurationS = *d.End.DurationS
		}
		if d.End.PlayS != nil {
			gs.PlayS = *d.End.PlayS
		}
		if d.End.Load != nil {
			gs.Load = *d.End.Load
		}
		gs.Glitches = len(d.Glitch)
		if d.End.Glitches != nil {
			gs.Glitches = *d.End.Glitches
		}
		gs.Exit = d.End.Exit
	} else {
		gs.Rebuilt = true
		gs.EndedAt = d.LastAt.UTC().Format(timeFormat)
		var play, weighted, p99, max float64
		for _, h := range d.Health {
			w := finite(float64(h.WindowS))
			play += w
			weighted += float64(finite(float64(h.Load.Mean)) * w) // rounded: no fused multiply-add
			p99 = math.Max(p99, finite(float64(h.Load.P99)))
			max = math.Max(max, finite(float64(h.Load.Max)))
		}
		gs.PlayS = Num(play)
		if play > 0 {
			gs.Load.Mean = Num(weighted / play)
		}
		gs.Load.P99, gs.Load.Max = Num(p99), Num(max)
		if start, err := time.Parse(time.RFC3339Nano, gs.StartedAt); err == nil {
			gs.DurationS = Num(d.LastAt.Sub(start).Seconds())
		}
		gs.Glitches = len(d.Glitch)
	}
	doc.Session = gs

	for i, g := range d.Glitch {
		row := GlitchRow{At: g.At, Source: g.Source, Count: g.Count, Bar: g.Pos.Bar, Beat: g.Pos.Beat,
			LoadBefore: g.LoadBefore, LoadAt: g.LoadAt, Context: glitchContext(g)}
		if g.Score != nil {
			row.ScoreRevision = g.Score.Revision
		}
		if i > 0 {
			prev := d.Glitch[i-1]
			if sameSecond(prev.At, g.At) && prev.Pos.Bar == g.Pos.Bar && prev.Pos.Beat == g.Pos.Beat && prev.Source != g.Source {
				extra := "same tick as the " + prev.Source + " above"
				if row.Context != "" {
					row.Context += "; " + extra
				} else {
					row.Context = extra
				}
			}
		}
		doc.Events = append(doc.Events, row)
	}
	if len(d.Glitch) > 0 {
		doc.Reproduce = reproduceText(d.Glitch[0], gs.Device)
	}
	return doc
}

// sessionDevices picks the session's device: the start line's when it is set
// (its sample_rate is not 0); otherwise the latest on the end line, then on
// the glitch lines, then on the health lines. The second result lists the
// other devices seen, in order of first use.
func sessionDevices(d *LiveData) (*Device, []Device) {
	var seen []Device
	add := func(dev Device) {
		if dev.SampleRate == 0 {
			return
		}
		for _, s := range seen {
			if s == dev {
				return
			}
		}
		seen = append(seen, dev)
	}
	var latest *Device
	note := func(dev Device) {
		if dev.SampleRate != 0 {
			c := dev
			latest = &c
		}
	}
	if d.Start != nil {
		add(d.Start.Device)
	}
	for _, h := range d.Health {
		if h.Device != nil {
			add(*h.Device)
			note(*h.Device)
		}
	}
	for _, g := range d.Glitch {
		add(g.Device)
		note(g.Device)
	}
	if d.End != nil {
		add(d.End.Device)
		note(d.End.Device)
	}
	var chosen *Device
	switch {
	case d.Start != nil && d.Start.Device.SampleRate != 0:
		c := d.Start.Device
		chosen = &c
	case latest != nil:
		chosen = latest
	}
	others := []Device{}
	for _, s := range seen {
		if chosen == nil || s != *chosen {
			others = append(others, s)
		}
	}
	return chosen, others
}

func sameSecond(a, b string) bool {
	return len(a) >= 19 && len(b) >= 19 && a[:19] == b[:19]
}

// glitchContext describes what was going on: a late command's track and
// ticks, the latest transport event, and a garbage-collection pause.
func glitchContext(g Glitch) string {
	var parts []string
	if g.Late != nil {
		parts = append(parts, fmt.Sprintf("%s on track %s, %d ticks late", dash(g.Late.Op), dash(g.Late.Track), g.Late.TicksLate))
	}
	if len(g.Recent) > 0 {
		r := g.Recent[len(g.Recent)-1]
		kind := strings.ReplaceAll(r.Kind, "_", " ")
		ago := fmt.Sprintf("%.0f ms before", float64(r.AgoMS))
		if r.Detail != "" {
			parts = append(parts, fmt.Sprintf("%s, %s (%s)", r.Detail, ago, kind))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s", kind, ago))
		}
	}
	if pause := float64(g.GC.PauseMaxMS); pause > 0 && !math.IsNaN(pause) {
		parts = append(parts, fmt.Sprintf("GC pause %.1f ms", pause))
	}
	return strings.Join(parts, "; ")
}

func reproduceText(g Glitch, session *Device) string {
	parts := []string{}
	if g.Score != nil && g.Score.Revision != "" {
		parts = append(parts, "revision "+short(g.Score.Revision))
	}
	if g.TempoMilli > 0 {
		parts = append(parts, floatText(float64(g.TempoMilli)/1000)+" BPM")
	}
	dev := g.Device
	if dev.SampleRate == 0 && session != nil {
		dev = *session
	}
	if dev.PeriodFrames > 0 && dev.SampleRate > 0 {
		parts = append(parts, fmt.Sprintf("%d frames at %d Hz", dev.PeriodFrames, dev.SampleRate))
	}
	if len(g.Recent) > 0 && g.Recent[len(g.Recent)-1].Kind == "engine_swap" {
		parts = append(parts, fmt.Sprintf("an edit landing at bar %d", g.Pos.Bar))
	}
	return strings.Join(parts, ", ")
}

func playedText(s float64) string {
	total := int(math.Round(s))
	if total >= 60 {
		return fmt.Sprintf("%d min %d s", total/60, total%60)
	}
	return fmt.Sprintf("%d s", total)
}

// RenderGlitches prints the glitches view (design section 4.4).
func RenderGlitches(w io.Writer, doc GlitchDoc, t TextOptions) {
	s := doc.Session
	if s == nil {
		fmt.Fprintf(w, "no live sessions%s\n", skippedNote(doc.Skipped))
		return
	}
	fmt.Fprintf(w, "session %s (%s)  %s to %s, played %s%s\n", s.ID, dash(s.Kind),
		t.clock(s.StartedAt), t.format(s.EndedAt, "15:04:05"), playedText(float64(s.PlayS)), skippedNote(doc.Skipped))
	if d := s.Device; d != nil && d.SampleRate > 0 {
		ms := ""
		if d.PeriodFrames > 0 {
			ms = fmt.Sprintf(" (%.2f ms)", float64(d.PeriodFrames)*1000/float64(d.SampleRate))
		}
		host := ""
		if d.Host != "" {
			host = " (" + d.Host + ")"
		}
		fmt.Fprintf(w, "device %s%s, %d Hz, %d frames%s, output latency %.1f ms\n", dash(d.Backend), host, d.SampleRate, d.PeriodFrames, ms, float64(d.OutputLatencyMS))
	} else {
		fmt.Fprintln(w, "device unknown")
	}
	for _, o := range s.Devices {
		host := ""
		if o.Host != "" {
			host = " (" + o.Host + ")"
		}
		fmt.Fprintf(w, "also seen: %s%s, %d Hz, %d frames\n", dash(o.Backend), host, o.SampleRate, o.PeriodFrames)
	}
	fmt.Fprintf(w, "load mean %.2f, p99 %.2f, max %.2f of the block budget; %d %s\n",
		float64(s.Load.Mean), float64(s.Load.P99), float64(s.Load.Max), s.Glitches, plural(s.Glitches, "glitch", "glitches"))
	if len(doc.Siblings) > 0 {
		fmt.Fprintf(w, "note: this is live session %s; %d other %s share the session id:\n", dash(s.LiveID), len(doc.Siblings), plural(len(doc.Siblings), "live session", "live sessions"))
		for _, sib := range doc.Siblings {
			fmt.Fprintf(w, "  %s (%s)  %s to %s\n", dash(sib.LiveID), dash(sib.Kind), t.clock(sib.StartedAt), t.format(sib.EndedAt, "15:04:05"))
		}
	}
	if s.Rebuilt {
		fmt.Fprintf(w, "note: the session has no end line (it was killed); the totals are rebuilt from %d health %s\n", s.Samples, plural(s.Samples, "sample", "samples"))
	}
	if len(doc.Events) == 0 {
		fmt.Fprintln(w, "\nno glitches")
		return
	}
	fmt.Fprintln(w)
	tw := table(w)
	fmt.Fprintln(tw, "  time\tsource\tn\tbar.beat\tscore rev\tload before -> at\tcontext")
	for _, e := range doc.Events {
		before := e.LoadBefore
		if len(before) > 3 {
			before = before[len(before)-3:]
		}
		vals := make([]string, len(before))
		for i, v := range before {
			vals[i] = fmt.Sprintf("%.2f", float64(v))
		}
		load := fmt.Sprintf("%s -> %.2f", strings.Join(vals, " "), float64(e.LoadAt))
		if len(vals) == 0 {
			load = fmt.Sprintf("-> %.2f", float64(e.LoadAt))
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%d.%d\t%s\t%s\t%s\n", t.format(e.At, "15:04:05"), e.Source, e.Count, e.Bar, e.Beat, dash(short(e.ScoreRevision)), load, e.Context)
	}
	tw.Flush()
	if doc.Reproduce != "" {
		fmt.Fprintf(w, "\nto reproduce the first: %s\n", doc.Reproduce)
	}
}
