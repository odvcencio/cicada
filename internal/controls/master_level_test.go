package controls_test

import (
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/controls"
)

func masterScore(extra, settings string) string {
	return "cicada 2\ntempo 120\ntrack t drums {}\npattern p drums steps=1 { bd: x }\nscene s { t = p " + settings + " }\nmaster { level = 0dB }\n" + extra + "song { s }\n"
}

// The catalog says the master level is live: a scene setting and an automate
// lane move it. A route cannot, and the entry does not say it can.
func TestCatalogSaysMasterLevelIsLive(t *testing.T) {
	c, ok := controls.All().Control("master.level")
	if !ok {
		t.Fatal("master.level is not in the catalog")
	}
	if !c.Live || c.Refused || c.Owner != "master" || c.RegistryID != "mix.master.level" {
		t.Fatalf("master.level: live %v refused %v owner %q registry %q", c.Live, c.Refused, c.Owner, c.RegistryID)
	}
	for _, place := range []string{controls.InMaster, controls.InScene, controls.InAutomation} {
		if !slices.Contains(c.SetIn, place) {
			t.Errorf("master.level is not settable in %s: %v", place, c.SetIn)
		}
	}
	if slices.Contains(c.SetIn, controls.InModulation) {
		t.Errorf("master.level lists modulation, which a route cannot reach: %v", c.SetIn)
	}
	if c.Min == nil || c.Max == nil || *c.Min != -60 || *c.Max != 6 {
		t.Errorf("master.level range %v..%v, want -60..6", c.Min, c.Max)
	}
	if !strings.Contains(c.Note, "fade the song out") || !strings.Contains(c.Note, "browser") {
		t.Errorf("master.level note does not name the fade and the browser refusal: %q", c.Note)
	}
	// The music bus level stays fixed: -3 dB or off, and no lane moves it.
	m, ok := controls.All().Control("bus.level")
	if !ok {
		t.Fatal("the catalog has no bus.level control")
	}
	if m.Live {
		t.Errorf("bus music level became live: %+v", m)
	}
}

// The master level takes -60 to +6 dB in the master block, in a scene and in an
// automate lane, and refuses a value outside that range.
func TestMasterLevelRangesAtTheEdges(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"block 0", masterScore("", "") + "", ""},
		{"block -60", strings.Replace(masterScore("", ""), "level = 0dB", "level = -60dB", 1), ""},
		{"block +6", strings.Replace(masterScore("", ""), "level = 0dB", "level = 6dB", 1), ""},
		{"block -60.01", strings.Replace(masterScore("", ""), "level = 0dB", "level = -60.01dB", 1), "level"},
		{"block +6.01", strings.Replace(masterScore("", ""), "level = 0dB", "level = 6.01dB", 1), "level"},
		{"scene -60", masterScore("", "master.level = -60dB"), ""},
		{"scene +6", masterScore("", "master.level = 6dB"), ""},
		{"scene +6.01", masterScore("", "master.level = 6.01dB"), "master.level"},
		{"lane", masterScore("automate master.level {\n  @1.1.1 0dB\n  @1.3.1 -60dB\n}\n", ""), ""},
		{"lane +6.01", masterScore("automate master.level {\n  @1.1.1 6.01dB\n}\n", ""), "master.level"},
		{"lane -60.01", masterScore("automate master.level {\n  @1.1.1 -60.01dB\n}\n", ""), "master.level"},
	} {
		joined := strings.Join(build(tc.source), "\n")
		if tc.want == "" && joined != "" {
			t.Errorf("%s refused: %s", tc.name, joined)
		}
		if tc.want != "" && !strings.Contains(joined, tc.want) {
			t.Errorf("%s: want a refusal naming %q, got %q", tc.name, tc.want, joined)
		}
	}
}
