//go:build !tinygo

package instrument

// ParameterMeaning says in one line what a parameter of the built-in patch
// library does, for the control catalog (cicada params and cicada explain).
// The patches share names, so one table covers them; a test fails when a
// patch declares a parameter that has no meaning here. ADSR times are
// milliseconds, as the patches declare them.
func ParameterMeaning(name string) string { return patchParameterMeanings[name] }

var patchParameterMeanings = map[string]string{
	"blend_x":       "horizontal sound map position from left (0) to right (1)",
	"blend_y":       "vertical sound map position from bottom (0) to top (1)",
	"felt":          "level of the brief thump as the felt hammer strikes the bar",
	"steel":         "level of the metallic overtones, strongest on hard strikes",
	"bark":          "depth of phase modulation in radians. Higher values add upper partials",
	"motion":        "how far the tone or level moves during a note",
	"air":           "amount of breath noise mixed into the tone",
	"vibrato_depth": "pitch modulation in octaves (0.005 is 6 cents)",
	"strike":        "level of the brief impact or ringing partials at the start of a note",
	"drive":         "gain before saturation; more drive rounds the peaks and adds harmonics",
	"drop":          "initial pitch above the written note in octaves. Deck stop uses five times this value",
	"scoop":         "initial pitch below the written note, in octaves",
	"brightness":    "resting cutoff of the patch's filter, before its own envelope opens it; higher values pass more upper harmonics",
	"resonance":     "emphasis at the filter cutoff; high values ring",
	"detune":        "pitch offset of the outer oscillators in octaves (0.005 is about 6 cents)",
	"width":         "pulse width of the pulse oscillator; 0.5 is square",
	"color":         "level of the upper partials above the fundamental",
	"attack":        "time the amplitude envelope takes to reach full level",
	"decay":         "time the amplitude envelope takes to fall to the sustain level",
	"sustain":       "level the amplitude envelope holds while the note is down, as a fraction of full level",
	"release":       "time a note takes to fade after it ends",
}

// ParameterMeaningNames lists the parameter names the table describes.
func ParameterMeaningNames() []string {
	var names []string
	for name := range patchParameterMeanings {
		names = append(names, name)
	}
	return names
}
