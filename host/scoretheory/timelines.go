package scoretheory

import "m31labs.dev/cicada/internal/musicmath"

// TimelinesSchema is the schema name of the list of named timelines.
const TimelinesSchema = "cicada.theory.timelines.v1"

// TimelineEntry is one row of the table of named timelines, as
// `cicada theory --timelines --json` lists it. Source is the basis of the
// row: sourced, derived or unsourced.
type TimelineEntry struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Steps     int        `json:"steps"`
	Row       string     `json:"row"`
	Onsets    []int      `json:"onsets"`
	Euclid    EuclidFact `json:"euclid"`
	Tradition string     `json:"tradition"`
	Source    string     `json:"source"`
	SourceRef string     `json:"source_ref"`
	SourceURL string     `json:"source_url"`
	Note      string     `json:"note"`
}

// TimelineTable lists the built-in timelines, sorted by id.
func TimelineTable() []TimelineEntry {
	out := []TimelineEntry{}
	for _, t := range musicmath.Timelines() {
		row := t.Rhythm()
		fact := EuclidFact{K: row.K(), N: row.N}
		if ok, rotation := row.IsEuclidean(); ok {
			fact.Is, fact.Rotation = true, rotation
		} else {
			fact.Distance, fact.Rotation = row.EuclidDistance()
		}
		out = append(out, TimelineEntry{
			ID: t.ID, Name: t.Name, Steps: row.N, Row: t.Row, Onsets: row.Onsets(), Euclid: fact,
			Tradition: t.Tradition, Source: t.Basis, SourceRef: t.SourceRef, SourceURL: t.SourceURL, Note: t.Note,
		})
	}
	return out
}
