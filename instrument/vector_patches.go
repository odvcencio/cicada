package instrument

import "fmt"

// A map blends overtones at audio rate inside a single voice. A shared
// fundamental and envelope hold the note together as the player moves.
// Keep the four sources running so crossing an edge never restarts a tone.
type soundMap struct {
	id, name, description string
	corners               [4]string // bottom left, bottom right, top left, top right
	tones                 [4]string
	attack, decay         int
	sustain               float64
	release               int
	color                 float64
	fund, contour         string
}

var soundMaps = []soundMap{
	{
		"canopy", "Canopy", "A woody mallet strike with a short, hollow ring.",
		[4]string{"Rosewood", "Bamboo", "Gourd", "Porcelain"},
		[4]string{"sine(pitch * 4.1) + sine(pitch * 9.8) * 0.36", "sine(pitch * 2.76) + sine(pitch * 5.4) * 0.5", "sine(pitch * 1.51)", "sine(pitch * 2.37) + sine(pitch * 5.16) * 0.62"},
		3, 720, 0.08, 310, 0.52, "sine(pitch)", "env(gate, 145ms)",
	},
	{
		"circuit", "Circuit", "Electric keys with a percussive bite on hard strikes.",
		[4]string{"Suitcase", "Clav", "Tine", "Drawbar"},
		[4]string{"sine(pitch * 2.015)", "pulse(pitch * 2, 0.26)", "sine(pitch * 5.15) + sine(pitch * 2.35) * 0.54", "sine(pitch * 3) + sine(pitch * 5) * 0.58"},
		6, 620, 0.42, 190, 0.44, "pm(pitch, sine(pitch * 2), env(gate, 120ms) * velocity)", "0.32 + env(gate, 260ms)",
	},
	{
		"harbour", "Harbour", "A breathy pipe that opens into a bright reed.",
		[4]string{"Flute", "Ocarina", "Clarinet", "Double reed"},
		[4]string{"sine(pitch * 2) * 0.4 + noise() * 0.12", "sine(pitch * 3) * 0.28", "sine(pitch * 3) + sine(pitch * 5) * 0.48", "pulse(pitch * 2, 0.35)"},
		120, 850, 0.72, 620, 0.38, "sine(pitch * exp2(lfo(4.8Hz, sine, note) * 0.004))", "0.85",
	},
	{
		"frost", "Frost", "High, slowly beating partials over a long bell tail.",
		[4]string{"Celesta", "Crotale", "Chime", "Glass"},
		[4]string{"sine(pitch * 2.76) + sine(pitch * 5.4) * 0.42", "sine(pitch * 6.38) + sine(pitch * 8.2) * 0.68", "sine(pitch * 3.99)", "sine(pitch * 2.71) + sine(pitch * 2.717) * 0.64"},
		8, 1700, 0.18, 950, 0.52, "sine(pitch)", "0.18 + env(gate, 830ms)",
	},
	{
		"orbit", "Orbit", "A wide dance lead with a bright attack.",
		[4]string{"Hollow", "Brass", "Organ", "Laser"},
		[4]string{"pulse(pitch * 2, 0.48)", "saw(pitch * 2.01)", "sine(pitch * 2) + sine(pitch * 4) * 0.72", "pulse(pitch * 3, 0.17)"},
		8, 420, 0.48, 220, 0.52, "saw(pitch) + saw(pitch * 1.006) * 0.42", "0.6 + env(gate, 190ms)",
	},
	{
		"undertone", "Undertone", "A round low end with a choice of string attack or growl.",
		[4]string{"Sub", "Electric", "Upright", "Growl"},
		[4]string{"sine(pitch * 2) * 0.16", "sine(pitch * 2) + sine(pitch * 3) * 0.52", "sine(pitch * 3) + noise() * env(gate, 34ms)", "pulse(pitch * 3, 0.31)"},
		9, 560, 0.72, 140, 0.42, "sine(pitch)", "0.52 + env(gate, 220ms)",
	},
	{
		"loom", "Loom", "Bowed tones with slow pitch drift and a sustained sheen.",
		[4]string{"Cellos", "Fiddle", "Flautando", "At bridge"},
		[4]string{"saw(pitch * 2.005)", "saw(pitch * 3) + noise() * 0.045", "sine(pitch * 2) * 0.52", "sine(pitch * 3) + saw(pitch * 7) * 0.75"},
		220, 850, 0.72, 1100, 0.42, "sine(pitch) + saw(pitch * exp2(lfo(4.1Hz, sine, note) * 0.006)) * 0.45", "0.94",
	},
	{
		"ember", "Ember", "A plucked string with a bright attack and a lingering octave.",
		[4]string{"Harp", "Mandolin", "Koto", "Twelve-string"},
		[4]string{"sine(pitch * 2) + sine(pitch * 3) * 0.32", "saw(pitch * 2.01)", "sine(pitch * 3.04) + sine(pitch * 6.1) * 0.72", "sine(pitch * 1.994) + sine(pitch * 2.006) * 0.82"},
		4, 1100, 0.16, 480, 0.52, "sine(pitch)", "0.25 + env(gate, 315ms)",
	},
}

// Corners returns the names at (0,0), (1,0), (0,1), (1,1) for a sound map.
func (p Patch) Corners() ([4]string, bool) {
	for _, m := range soundMaps {
		if p.ID == m.id {
			return m.corners, true
		}
	}
	return [4]string{}, false
}

func vectorPatches() []Patch {
	result := make([]Patch, 0, len(soundMaps))
	for _, m := range soundMaps {
		body := fmt.Sprintf(`  param blend_x = 0.32
  param blend_y = 0.25
  param color = %g
  param attack = %dms
  param decay = %dms
  param sustain = %g
  param release = %dms
  voice poly {
    let bottom = mix(%s, %s, blend_x)
    let top = mix(%s, %s, blend_x)
    let overtones = mix(bottom, top, blend_y)
    let body = %s
    let response = color * (velocity + pressure * 0.5) * (%s)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = (body + overtones * response) * amp * velocity * 0.12
  }
`, m.color, m.attack, m.decay, m.sustain, m.release, m.tones[0], m.tones[1], m.tones[2], m.tones[3], m.fund, m.contour)
		result = append(result, Patch{ID: m.id, Name: m.name, Family: "Sound maps", Description: m.description, Mode: "poly", body: body})
	}
	return result
}
