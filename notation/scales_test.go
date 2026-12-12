package notation

import (
	"sort"
	"strings"
	"testing"
)

func TestScaleNamesSortedAndComplete(t *testing.T) {
	names := ScaleNames()
	if len(names) != 12 || !sort.StringsAreSorted(names) {
		t.Fatalf("ScaleNames() = %v, want 12 sorted names", names)
	}
}

func TestScaleNamesParse(t *testing.T) {
	for _, name := range ScaleNames() {
		_, diagnostics := Parse([]byte("cicada 2\nkey a " + name + "\n"))
		for _, d := range diagnostics {
			if d.Code == "CICADA-KEY" {
				t.Fatalf("key a %s refused: %+v", name, d)
			}
		}
	}
}

func TestScaleLockNewScales(t *testing.T) {
	for _, lock := range []string{"lydian", "locrian", "melodic", "majpent", "pent", "mixolydian"} {
		source := "cicada 2\nkey c minor\ntrack lead wavetable {}\npattern p notes {\n  scale_lock = " + lock + "\n  c4 d4\n}\nscene s { lead = p }\nsong { s*1 }\n"
		_, diagnostics := Parse([]byte(source))
		for _, d := range diagnostics {
			if d.Severity == "error" {
				t.Fatalf("scale_lock = %s refused: %+v", lock, d)
			}
		}
	}
	source := "cicada 2\nkey c minor\ntrack lead wavetable {}\npattern p notes {\n  scale_lock = bogus\n  c4 d4\n}\nscene s { lead = p }\nsong { s*1 }\n"
	_, diagnostics := Parse([]byte(source))
	found := false
	for _, d := range diagnostics {
		if d.Code == "CICADA-PARAM" && strings.Contains(d.Message, "majpent") {
			found = true
		}
	}
	if !found {
		t.Fatalf("scale_lock refusal does not list majpent: %+v", diagnostics)
	}
}

func TestMajpentDegrees(t *testing.T) {
	for _, degree := range []string{"4", "7"} {
		_, diagnostics := Parse([]byte("cicada 2\nkey a majpent\ntrack bass acid {}\npattern p acid steps=1 { " + degree + " }\nscene s { bass=p }\nsong { s }\n"))
		found := false
		for _, d := range diagnostics {
			if d.Code == "CICADA-SCALE-DEGREE" && d.Message == "scale majpent has no degree "+degree {
				found = true
			}
		}
		if !found {
			t.Fatalf("degree %s: %+v", degree, diagnostics)
		}
	}
}
