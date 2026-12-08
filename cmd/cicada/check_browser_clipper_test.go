package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestBrowserProfileRefusesClipper(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"track-clipper", "cicada 2\nfx peaks clipper { ceiling = -4dB }\ntrack beat drums { insert = peaks }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"},
		{"bus-clipper", "cicada 2\nfx peaks clipper {}\nbus grit { insert = peaks }\ntrack beat drums { out = grit }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"},
		{"master-clipper", "cicada 2\nfx peaks clipper {}\nfx lim limiter {}\ntrack beat drums {}\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\nmaster { insert = peaks -> lim }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the clipper: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a clipper")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: effect peaks is a clipper, which portable images do not have"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

// The encoder's refusal maps to the clipper feature, so a refused image names
// what failed.
func TestImageFeatureKindNamesTheClipper(t *testing.T) {
	if got := imageFeatureKind("clipper inserts are not supported in portable browser images"); got != featureClipper {
		t.Fatalf("imageFeatureKind = %q, want %q", got, featureClipper)
	}
	if got := imageFeatureKind("bitcrush inserts are not supported in portable browser images"); got != featureBitcrush {
		t.Fatalf("the bitcrush mapping moved: %q", got)
	}
}
