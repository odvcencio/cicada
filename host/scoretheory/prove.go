package scoretheory

import "sort"

// This file is the surface cicada prove reads. It adds no analysis: it hands
// out what the reading already worked out (the reason of each event, the grid
// of each pattern and the class of each finding code).

// setReason records the stated reason of the event at index i of Events.
func (r *Report) setReason(i int, reason string) {
	if r.reasonOf == nil {
		r.reasonOf = map[int]string{}
	}
	r.reasonOf[i] = reason
}

// ReasonNone is the reason of a note or hit that has no stated reason.
const ReasonNone = reasonNone

// EventReason returns the stated reason of the event at index i of Events, and
// false when the reading did not test the event (a note of an audio or fx
// track, a note of a pattern declared free, or a drum hit with no written
// step).
func (r *Report) EventReason(i int) (string, bool) {
	reason, ok := r.reasonOf[i]
	return reason, ok
}

// StepTicks returns the length in ticks of one step of a pattern, and false
// for a pattern that is unknown or is a performance pattern (it has no step
// grid).
func (r *Report) StepTicks(pattern string) (int, bool) {
	if r.ctx == nil {
		return 0, false
	}
	proj := r.ctx.pattern(pattern)
	if proj == nil || proj.Performance != nil || proj.Steps < 1 {
		return 0, false
	}
	if proj.StepTicks == 0 {
		return defaultStepTicks, true
	}
	return int(proj.StepTicks), true
}

// rhythmFindingCodes are the finding codes that test a rhythm. Every other code of
// the table tests a pitch, a chord or a voice.
var rhythmFindingCodes = map[string]bool{
	"timeline_broken":  true,
	"timeline_rotated": true,
	"hit_outside_cell": true,
}

// IsRhythmCode reports whether a finding code tests a rhythm.
func IsRhythmCode(code string) bool { return rhythmFindingCodes[code] }

// Occurrences is how many notes, hits or chords a finding stands for: its
// Where.Occurrences, or 1.
func (f Finding) Occurrences() int {
	if f.Where.Occurrences > 0 {
		return f.Where.Occurrences
	}
	return 1
}

// UntestedReason says why the reading did not test the event at index i of
// Events (EventReason returned false for it): "unwritten_hit" for a drum hit
// with no written step, "skipped_lane" for a written drum hit whose lane the
// reading did not judge, "fx_or_audio_track" for a note of a track that is not
// a pitched part, "free_pattern" for a note of a pattern declared free, and
// "not_read" for any other.
func (r *Report) UntestedReason(i int) string {
	if i < 0 || i >= len(r.Events) {
		return "not_read"
	}
	e := r.Events[i]
	switch {
	case e.Drum && (!e.Named || e.Step < 0):
		return "unwritten_hit"
	case e.Drum:
		return "skipped_lane"
	case e.Track >= len(r.Tracks) || !pitchedRole(r.Tracks[e.Track].Role):
		return "fx_or_audio_track"
	case r.ctx != nil && r.ctx.opts.Roles[e.Pattern] == RoleFree:
		return "free_pattern"
	}
	return "not_read"
}

// KeyAt returns the key in force at a tick, as melody.key reads it (the song's
// key, or the --scene-key of the scene that plays then): its name ("g minor"),
// its tonic pitch class and the notes of its scale, as semitones above the
// tonic in rising order. ok is false when the report has no key.
func (r *Report) KeyAt(tick int64) (name string, tonic int, steps []int, ok bool) {
	c := r.ctx
	if c == nil {
		return "", 0, nil, false
	}
	scene := ""
	if bar, _ := c.mm.BarAt(tick); bar >= 0 && int(bar) < len(c.barScene) {
		scene = c.barScene[bar]
	}
	spec := c.sceneKeySpec(scene)
	for _, pc := range c.keyAt(tick).Members() {
		steps = append(steps, ((pc-spec.Root)%12+12)%12)
	}
	sort.Ints(steps)
	return RootName(spec.Root) + " " + spec.Scale, spec.Root, steps, len(steps) > 0
}
