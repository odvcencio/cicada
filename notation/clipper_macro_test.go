package notation

import (
	"strings"
	"testing"
)

// A macro on a setting a clipper has, which is fixed when the score is built,
// is refused for what it is, not as an unknown setting.
func TestMacroOnAClipperSettingSaysItIsNotLive(t *testing.T) {
	source := "cicada 2\nfx peaks clipper { ceiling = -4dB }\ntrack t drums { insert = peaks }\npattern p drums { bd: x... }\nscene m { t = p }\nsong { m }\nlive {\n  macro tight -> peaks.ceiling -12dB..-2dB\n}\n"
	_, diagnostics := Parse([]byte(source))
	found := false
	for _, d := range diagnostics {
		if strings.Contains(d.Message, "effect peaks is a clipper, which has no live controls yet") {
			found = true
		}
		if strings.Contains(d.Message, "unknown setting") {
			t.Fatalf("a setting of the clipper is called unknown: %s", d.Message)
		}
	}
	if !found {
		t.Fatalf("no refusal that says the clipper has no live controls: %+v", diagnostics)
	}
}
