package runlog

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// RunSchema is the schema name of a run line.
const RunSchema = "cicada.run.v1"

// Caps on a run line (design section 2.2 and section 3).
const (
	MaxLineBytes    = 16 << 10 // a whole line, without the newline
	MaxArgBytes     = 256      // one argument
	MaxArgsBytes    = 2 << 10  // all arguments together
	MaxStages       = 48
	MaxFrames       = 8
	MaxNameBytes    = 256 // command, session and actor
	MaxSummaryBytes = 256 // result.summary
	maxValueText    = 1 << 10
)

// timeFormat is the format of "at": RFC 3339, UTC, milliseconds.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Line is one run line, cicada.run.v1. The fields CPUUserMS to Lanes,
// FidelityID and Panic are filled by later buckets; the reader ignores
// fields it does not know and the writer only adds fields.
type Line struct {
	Schema  string `json:"schema"`
	ID      string `json:"id"`
	At      string `json:"at"`
	Session string `json:"session"`
	Actor   string `json:"actor"`
	Via     string `json:"via"`
	Binary  Binary `json:"binary"`
	Host    Host   `json:"host"`

	Command string   `json:"command"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
	Score   *Score   `json:"score"`

	Exit      int     `json:"exit"`
	ErrorCode string  `json:"error_code"`
	WallMS    float64 `json:"wall_ms"`

	CPUUserMS    *float64 `json:"cpu_user_ms,omitempty"`
	CPUSysMS     *float64 `json:"cpu_sys_ms,omitempty"`
	PeakRSSBytes *int64   `json:"peak_rss_bytes,omitempty"`

	Stages        []Stage        `json:"stages"`
	StagesDropped int            `json:"stages_dropped,omitempty"`
	Lanes         *Lanes         `json:"lanes,omitempty"`
	LaneUse       *LaneUse       `json:"lane_use,omitempty"`
	Result        map[string]any `json:"result,omitempty"`
	FidelityID    string         `json:"fidelity_id,omitempty"`
	Panic         *Panic         `json:"panic,omitempty"`

	// Truncated is true when the writer dropped lists or text to stay under
	// the caps.
	Truncated bool `json:"truncated,omitempty"`
}

// Binary names the program that wrote the line.
type Binary struct {
	Version       string `json:"version"`
	Revision      string `json:"revision"`
	Modified      bool   `json:"modified"`
	SoundRevision int    `json:"sound_revision"`
}

// Host is the machine class. It holds no host name and no user name.
type Host struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	CPUs int    `json:"cpus"`
}

// Score is the score a command read. Revision is the SHA-256 of the entry
// file; RevisionAfter is set by a written apply.
type Score struct {
	Path          string `json:"path"`
	Revision      string `json:"revision"`
	RevisionAfter string `json:"revision_after,omitempty"`
}

// Stage is one stage span. Name is dotted; a prefix is the parent.
type Stage struct {
	Name    string           `json:"name"`
	StartMS Num              `json:"start_ms"`
	MS      Num              `json:"ms"`
	Attrs   map[string]int64 `json:"attrs,omitempty"`
}

// Lanes holds the lane timings of a render command.
type Lanes struct {
	Jobs       int         `json:"jobs"`
	Lanes      int         `json:"lanes"`
	LanesPeak  int         `json:"lanes_peak"`
	SegmentMS  Num         `json:"segment_ms"`
	WaitMS     Num         `json:"wait_ms"`
	CriticalMS Num         `json:"critical_ms"`
	WorkMS     Num         `json:"work_ms"`
	MixMS      Num         `json:"mix_ms"`
	Tracks     []LaneTrack `json:"tracks"`
}

// LaneUse says how many lanes a render used and, when it stayed on one, why.
// Unlike Lanes it is recorded for every render, so the reader can say why a
// render has no lane timings. SerialReason is the render document's
// serial_reason, or empty.
type LaneUse struct {
	Jobs         int    `json:"jobs"`
	Lanes        int    `json:"lanes"`
	SerialReason string `json:"serial_reason,omitempty"`
}

// LaneTrack is the time one track took.
type LaneTrack struct {
	Track string `json:"track"`
	MS    Num    `json:"ms"`
}

// Panic describes a recovered panic.
type Panic struct {
	Value     string   `json:"value"`
	Frames    []string `json:"frames"`
	CrashFile string   `json:"crash_file,omitempty"`
}

// Num is a millisecond value. A NaN or an infinity is written as null, so
// one bad measurement cannot cost the whole line. null reads back as NaN.
type Num float64

// MarshalJSON writes the number, or null when it is not finite.
func (n Num) MarshalJSON() ([]byte, error) {
	f := float64(n)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	// The same text encoding/json writes, with one allocation.
	format := byte('f')
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		format = 'e'
	}
	out := strconv.AppendFloat(make([]byte, 0, 24), f, format, -1, 64)
	if format == 'e' {
		// clean up e-09 to e-9
		if n := len(out); n >= 4 && out[n-4] == 'e' && out[n-3] == '-' && out[n-2] == '0' {
			out[n-2] = out[n-1]
			out = out[:n-1]
		}
	}
	return out, nil
}

// UnmarshalJSON reads a number, or null as NaN.
func (n *Num) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*n = Num(math.NaN())
		return nil
	}
	var f float64
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	*n = Num(f)
	return nil
}

// Gate is the quick-start gate the command named in its result, or "".
func (l *Line) Gate() string {
	g, _ := l.Result["gate"].(string)
	return g
}

// Passed reports whether the gate held; nil when the command has no gate.
func (l *Line) Passed() *bool {
	if p, ok := l.Result["passed"].(bool); ok {
		return &p
	}
	return nil
}

// Time parses At.
func (l *Line) Time() (time.Time, error) {
	return time.Parse(time.RFC3339Nano, l.At)
}

func (l *Line) normalize() {
	if l.Args == nil {
		l.Args = []string{}
	}
	if l.Stages == nil {
		l.Stages = []Stage{}
	}
	if l.Lanes != nil && l.Lanes.Tracks == nil {
		l.Lanes.Tracks = []LaneTrack{}
	}
	if l.Panic != nil && l.Panic.Frames == nil {
		l.Panic.Frames = []string{}
	}
}

// cutUTF8 shortens s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// encode marshals the line and, when it exceeds MaxLineBytes, drops its
// longest lists and sets Truncated until it fits.
func (l *Line) encode() ([]byte, error) {
	l.normalize()
	data, err := json.Marshal(l)
	if err != nil {
		return l.minimal()
	}
	if len(data) <= MaxLineBytes {
		return data, nil
	}
	l.Truncated = true
	steps := []func() bool{
		func() bool {
			if len(l.Stages) == 0 {
				return false
			}
			l.StagesDropped += len(l.Stages)
			l.Stages = []Stage{}
			return true
		},
		func() bool {
			if l.Lanes == nil || len(l.Lanes.Tracks) == 0 {
				return false
			}
			l.Lanes.Tracks = []LaneTrack{}
			return true
		},
		l.dropLargestResultList,
		func() bool {
			if l.Panic == nil || len(l.Panic.Frames) == 0 {
				return false
			}
			l.Panic.Frames = []string{}
			return true
		},
		func() bool {
			if len(l.Args) == 0 {
				return false
			}
			l.Args = []string{}
			return true
		},
		func() bool {
			// Last resort: shorten the free text.
			changed := false
			if l.Panic != nil && len(l.Panic.Value) > 128 {
				l.Panic.Value = cutUTF8(l.Panic.Value, 128)
				changed = true
			}
			if len(l.Cwd) > 256 {
				l.Cwd = cutUTF8(l.Cwd, 256)
				changed = true
			}
			if l.Score != nil && len(l.Score.Path) > 256 {
				l.Score.Path = cutUTF8(l.Score.Path, 256)
				changed = true
			}
			return changed
		},
		func() bool {
			if len(l.Result) == 0 {
				return false
			}
			l.Result = nil
			return true
		},
	}
	for _, step := range steps {
		for step() {
			data, err = json.Marshal(l)
			if err != nil {
				return l.minimal()
			}
			if len(data) <= MaxLineBytes {
				return data, nil
			}
		}
	}
	return l.minimal()
}

// minimal encodes the few fields that always fit: the line a command gets
// when the full one cannot be written.
func (l *Line) minimal() ([]byte, error) {
	return json.Marshal(struct {
		Schema    string  `json:"schema"`
		ID        string  `json:"id"`
		At        string  `json:"at"`
		Session   string  `json:"session"`
		Via       string  `json:"via"`
		Binary    Binary  `json:"binary"`
		Command   string  `json:"command"`
		Exit      int     `json:"exit"`
		ErrorCode string  `json:"error_code"`
		WallMS    float64 `json:"wall_ms"`
		Truncated bool    `json:"truncated"`
	}{l.Schema, l.ID, l.At, cutUTF8(l.Session, MaxNameBytes), cutUTF8(l.Via, MaxNameBytes), l.Binary.capped(), cutUTF8(l.Command, MaxNameBytes), l.Exit,
		cutUTF8(l.ErrorCode, MaxNameBytes), l.WallMS, true})
}

// dropLargestResultList removes the biggest list or object from Result.
func (l *Line) dropLargestResultList() bool {
	bestKey, bestSize := "", -1
	for k, v := range l.Result {
		switch v.(type) {
		case []any, map[string]any:
		default:
			continue
		}
		raw, _ := json.Marshal(v)
		if len(raw) > bestSize || (len(raw) == bestSize && k < bestKey) {
			bestKey, bestSize = k, len(raw)
		}
	}
	if bestSize < 0 {
		return false
	}
	delete(l.Result, bestKey)
	return true
}

// capArgs applies the argument caps to the arguments after the program name.
// It reports whether anything was cut.
func capArgs(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	total := 0
	cut := false
	for _, a := range args {
		if len(a) > MaxArgBytes {
			a = strings.ToValidUTF8(cutUTF8(a, MaxArgBytes), "")
			cut = true
		}
		if total+len(a) > MaxArgsBytes {
			return out, true
		}
		total += len(a)
		out = append(out, a)
	}
	return out, cut
}

// capped shortens the text fields of a binary so the minimal line stays small.
func (b Binary) capped() Binary {
	b.Version = cutUTF8(b.Version, 64)
	b.Revision = cutUTF8(b.Revision, 64)
	return b
}
