package scoretheory

import (
	"bytes"
	"encoding/json"
	"io"
)

// initLists makes every list of the document an empty list, not null.
func (r *Report) initLists() {
	r.Tracks = nonNil(r.Tracks)
	r.Rhythms = []Rhythm{}
	r.CrossRhythms = []CrossRhythm{}
	r.Polymetre = []Polymetre{}
	r.Chords = []Chord{}
	r.Harmony = []HarmonySegment{}
	r.Progressions = []Progression{}
	r.Lines = []Line{}
	r.Doublings = []Doubling{}
	r.Reasons = Reasons{ByReason: map[string]int{}}
	r.Findings = []Finding{}
	r.Limits = []string{}
}

func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// build runs the later items in the order of the text report: rhythm facts,
// chord facts, line facts, then reasons and findings. Each is one function
// below. The item that owns it replaces the body with a call into its own
// file (for example `readRhythmFacts(c, r)` in rhythm.go) and adds its text
// section to text.go in the same order.
func (r *Report) build() {
	addRhythmFacts(r.ctx, r)
	addChordFacts(r.ctx, r)
	addLineFacts(r.ctx, r)
	addPitchReasons(r.ctx, r)
	addDrumReasons(r.ctx, r)
	r.finish()
}

// addRhythmFacts fills Rhythms, CrossRhythms and Polymetre.
func addRhythmFacts(c *readCtx, r *Report) { readRhythmFacts(c, r) }

// addChordFacts fills Chords, Harmony, Key.Reading and Score.BarsWithoutChord,
// and adds the limit of bars with no written chord (limitNoChordBars).
func addChordFacts(c *readCtx, r *Report) { readChordFacts(c, r) }

// addLineFacts fills Progressions, Lines and Doublings.
func addLineFacts(c *readCtx, r *Report) {
	readProgressions(c, r)
	readLines(c, r)
	readDoublings(c, r)
}

// addPitchReasons gives each tested pitched event a reason, counts them in
// Reasons, and appends findings and their repairs.
func addPitchReasons(c *readCtx, r *Report) { readPitchReasons(c, r) }

// addDrumReasons gives each written drum hit a reason, counts them in
// Reasons, and appends findings and their repairs.
func addDrumReasons(c *readCtx, r *Report) {
	c.drums = readDrumReasons(c, r)
	c.countDrumEvents(r, c.drums)
	c.addDrumFindings(r, c.drums)
}

// finish puts the findings in the order of the table of codes, then track,
// then pattern, then step, and makes sure no list is null.
func (r *Report) finish() {
	sortFindings(r.Findings)
	for i := range r.Findings {
		if r.Findings[i].Repairs == nil {
			r.Findings[i].Repairs = []Repair{}
		}
		for j := range r.Findings[i].Repairs {
			if r.Findings[i].Repairs[j].Intents == nil {
				r.Findings[i].Repairs[j].Intents = []json.RawMessage{}
			}
		}
	}
}

// HasSeverity reports whether a finding is at the given severity or louder:
// "warn" means a warn; "info" means a warn or an info.
func (r *Report) HasSeverity(level string) bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityWarn || level == SeverityInfo && f.Severity == SeverityInfo {
			return true
		}
	}
	return false
}

// MarshalIndented writes the document as the command prints it: two-space
// indent, and <, > and & as written.
func (r *Report) MarshalIndented() ([]byte, error) {
	return marshalIndented(r)
}

func marshalIndented(v any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// EditEnvelope is the document cicada apply reads: a revision and the edit
// intents to make.
type EditEnvelope struct {
	Version  int               `json:"version"`
	Revision string            `json:"revision"`
	Intents  []json.RawMessage `json:"intents"`
}

// FixPlan is the envelope --fix-plan prints. It holds the first repair of
// each finding that has one, in finding order, with two limits. An intent on
// an entity an earlier intent already edits is left out. For voicing_jump a
// pattern gets one repair only: the revoicechords repair when a finding of
// that pattern carries one, else the first finding's repair, because two
// local revoicings of neighbouring chords undo each other.
func (r *Report) FixPlan() EditEnvelope {
	plan := EditEnvelope{Version: 1, Revision: r.Score.Revision, Intents: []json.RawMessage{}}
	edited := map[string]bool{}
	voicedPattern := map[string]bool{}
	take := func(repair Repair) {
		for _, raw := range repair.Intents {
			var head struct {
				Entity string `json:"entity"`
			}
			_ = json.Unmarshal(raw, &head)
			if head.Entity != "" {
				if edited[head.Entity] {
					continue
				}
				edited[head.Entity] = true
			}
			plan.Intents = append(plan.Intents, raw)
		}
	}
	for _, f := range r.Findings {
		if len(f.Repairs) == 0 {
			continue
		}
		if f.Code == "voicing_jump" {
			key := f.Where.Track + "/" + f.Where.Pattern
			if voicedPattern[key] {
				continue
			}
			voicedPattern[key] = true
			chosen := f.Repairs[0]
			for _, candidate := range r.revoiceRepairs(key) {
				chosen = candidate
				break
			}
			take(chosen)
			continue
		}
		take(f.Repairs[0])
	}
	return plan
}

// revoiceRepairs lists the revoicechords repairs of the voicing_jump findings
// of one track/pattern, in finding order.
func (r *Report) revoiceRepairs(key string) []Repair {
	var out []Repair
	for _, f := range r.Findings {
		if f.Code != "voicing_jump" || f.Where.Track+"/"+f.Where.Pattern != key {
			continue
		}
		for _, repair := range f.Repairs {
			for _, raw := range repair.Intents {
				var head struct {
					Kind string `json:"kind"`
				}
				if json.Unmarshal(raw, &head) == nil && head.Kind == "revoicechords" {
					out = append(out, repair)
					break
				}
			}
		}
	}
	return out
}

// WriteFixPlan writes the fix plan envelope as indented JSON and a newline.
func (r *Report) WriteFixPlan(w io.Writer) error {
	data, err := marshalIndented(r.FixPlan())
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}
