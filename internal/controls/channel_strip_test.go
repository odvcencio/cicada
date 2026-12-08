package controls_test

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/controls"
)

func stripScore(setting string) string {
	return "cicada 2\ntempo 120\ntrack t drums { " + setting + " }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
}

// The catalog lists the five channel strip settings as mix controls of a
// track, fixed at write time: none moves while the song plays.
func TestCatalogListsTheChannelStrip(t *testing.T) {
	catalog := controls.All()
	for _, tc := range []struct {
		id, typ  string
		min, max float64
		values   []string
	}{
		{"mix.trim", "number", -24, 24, nil},
		{"mix.polarity", "enum", 0, 1, []string{"normal", "invert"}},
		{"mix.stereo", "enum", 0, 2, []string{"balance", "mono", "dual"}},
		{"mix.pan_left", "number", -1, 1, nil},
		{"mix.pan_right", "number", -1, 1, nil},
	} {
		c, ok := catalog.Control(tc.id)
		if !ok {
			t.Errorf("%s is not in the catalog", tc.id)
			continue
		}
		if c.Owner != "mix" || c.Live || c.Refused || c.Meaning == "" {
			t.Errorf("%s: owner %q live %v refused %v meaning %q", tc.id, c.Owner, c.Live, c.Refused, c.Meaning)
		}
		if tc.typ == "number" && (c.Min == nil || c.Max == nil || *c.Min != tc.min || *c.Max != tc.max) {
			t.Errorf("%s range %v..%v, want %v..%v", tc.id, c.Min, c.Max, tc.min, tc.max)
		}
		if strings.Join(c.Values, ",") != strings.Join(tc.values, ",") {
			t.Errorf("%s values %v, want %v", tc.id, c.Values, tc.values)
		}
	}
	for _, id := range []string{"mix.pan_left", "mix.pan_right", "mix.stereo"} {
		c, _ := catalog.Control(id)
		if !strings.Contains(c.Meaning, "dual") {
			t.Errorf("%s meaning does not mention dual: %q", id, c.Meaning)
		}
	}
	if pan, _ := catalog.Control("mix.pan_left"); pan.Default == nil || pan.Default.(float64) != -1 {
		t.Errorf("pan_left default = %v, want -1", pan.Default)
	}
}

func TestChannelStripRangesAtTheEdges(t *testing.T) {
	for _, tc := range []struct{ setting, want string }{
		{"trim = -24dB", ""},
		{"trim = 24dB", ""},
		{"trim = 0dB", ""},
		{"trim = -24.01dB", "trim must be -24 to +24 dB"},
		{"trim = 24.01dB", "trim must be -24 to +24 dB"},
		{"polarity = normal", ""},
		{"polarity = invert", ""},
		{"polarity = off", "polarity must be normal or invert"},
		{"stereo = balance", ""},
		{"stereo = mono", ""},
		{"stereo = dual", ""},
		{"stereo = wide", "stereo must be balance, mono or dual"},
		{"stereo = dual pan_left = -1 pan_right = 1", ""},
		{"stereo = dual pan_left = -1.01", "pan_left must be -1 to 1"},
		{"stereo = dual pan_right = 1.01", "pan_right must be -1 to 1"},
		{"pan_left = 0", "pan_left needs stereo = dual"},
		{"stereo = dual pan = 0.5", "pan must be 0 or absent with stereo = dual"},
	} {
		joined := strings.Join(build(stripScore(tc.setting)), "\n")
		if tc.want == "" && joined != "" {
			t.Errorf("%q refused: %s", tc.setting, joined)
		}
		if tc.want != "" && !strings.Contains(joined, tc.want) {
			t.Errorf("%q: want %q, got %q", tc.setting, tc.want, joined)
		}
	}
}
