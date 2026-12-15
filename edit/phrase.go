package edit

// ShapeTouch draws a velocity ramp over played onsets. Each chord keeps its
// internal balance. The same seed gives the same offsets in musical ticks.
//
// Example: {"kind":"shapetouch","entity":"pattern:phrase","start_velocity":60,"end_velocity":105,"looseness":4,"accent":30,"seed":42}
type ShapeTouch struct {
	Entity        EntityID `json:"entity" cicada:"required"`         // the performance pattern, as pattern:<name>
	StartVelocity int      `json:"start_velocity" cicada:"required"` // target velocity at the first onset, 1–127
	EndVelocity   int      `json:"end_velocity" cicada:"required"`   // target velocity at the last onset, 1–127
	Looseness     int      `json:"looseness,omitempty" unit:"ticks"` // maximum time shift, 0–120 ticks
	Accent        int      `json:"accent,omitempty"`                 // percentage of each onset's original mean velocity to keep, 0–100
	Seed          int      `json:"seed,omitempty"`                   // repeatable timing seed, 0–65535
}

// PickChords spreads simultaneous notes into guitar strokes. Alternation
// starts with a downstroke and skips single notes. Mute shortens every gate.
//
// Example: {"kind":"pickchords","entity":"pattern:phrase","direction":"alternate","spacing":18,"mute":25}
type PickChords struct {
	Entity    EntityID `json:"entity" cicada:"required"`               // the performance pattern, as pattern:<name>
	Direction string   `json:"direction" cicada:"required"`            // down (low to high), up or alternate
	Spacing   int      `json:"spacing" unit:"ticks" cicada:"required"` // ticks between strings, 1–120
	Mute      int      `json:"mute,omitempty"`                         // percentage to trim from each remaining gate, 0–90
}

// DevelopMotif reverses the gates or adds a softer answer. Contrary motion
// mirrors the melody around its first pitch before shifting it. The loop
// grows to fit the answer. Existing placements keep their length.
//
// Example: {"kind":"developmotif","entity":"pattern:phrase","operation":"contrary","delay":960,"semitones":12}
type DevelopMotif struct {
	Entity    EntityID `json:"entity" cicada:"required"`     // the performance pattern, as pattern:<name>
	Operation string   `json:"operation" cicada:"required"`  // answer, contrary or retrograde
	Semitones int      `json:"semitones,omitempty"`          // shift the answer by −48 to +48 semitones, 0 for retrograde
	Delay     int64    `json:"delay,omitempty" unit:"ticks"` // delay the answer by up to one loop, 0 for retrograde
}

// SingSyllables maps a syllable per played onset to editable note gestures
// for the Cantabile patch. The score stores the gestures, not the text.
//
// Example: {"kind":"singsyllables","entity":"pattern:phrase","lyrics":"oo ah ee _","glide":24}
type SingSyllables struct {
	Entity EntityID `json:"entity" cicada:"required"`     // the performance pattern, as pattern:<name>
	Lyrics string   `json:"lyrics" cicada:"required"`     // separate syllables with spaces or hyphens, use _ to carry the preceding vowel
	Glide  int      `json:"glide,omitempty" unit:"cents"` // pitch scoop on the attack, 0–100 cents
}

func (ShapeTouch) Kind() string    { return "shapetouch" }
func (PickChords) Kind() string    { return "pickchords" }
func (DevelopMotif) Kind() string  { return "developmotif" }
func (SingSyllables) Kind() string { return "singsyllables" }

func init() {
	Register("shapetouch", func() Intent { return &ShapeTouch{} })
	Register("pickchords", func() Intent { return &PickChords{} })
	Register("developmotif", func() Intent { return &DevelopMotif{} })
	Register("singsyllables", func() Intent { return &SingSyllables{} })
	Handle("shapetouch", editPerformance)
	Handle("pickchords", editPerformance)
	Handle("developmotif", editPerformance)
	Handle("singsyllables", editPerformance)
}
