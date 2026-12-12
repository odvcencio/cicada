package render

import (
	"testing"

	"m31labs.dev/cicada/notation"
)

// An instrument parameter named like a strip setting is not a channel strip,
// so the score keeps the path it had before the strip existed.
func TestHasChannelStripIgnoresADeclaredParameter(t *testing.T) {
	src := "cicada 2\ntempo 120\ninstrument bell {\n  param stereo: unit = 1\n  voice mono {\n    out = sine(pitch) * env(gate, 600ms) * velocity * 0.3 * stereo\n  }\n}\ntrack chime bell { stereo = 0.25 }\npattern p { 1 . 5 . }\nscene main { chime = p }\nsong { main }\n"
	score, ds := notation.Parse([]byte(src))
	if score == nil {
		t.Fatal(ds)
	}
	if hasChannelStrip(score) {
		t.Fatal("a declared instrument parameter counts as a channel strip")
	}
	plain, _ := notation.Parse([]byte("cicada 2\ntempo 120\ntrack t drums { stereo = mono }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"))
	if !hasChannelStrip(plain) {
		t.Fatal("stereo = mono is not a channel strip")
	}
}
