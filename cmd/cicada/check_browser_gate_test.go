package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestBrowserProfileRefusesAGate(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"track-gate", "cicada 2\nfx tight gate {}\ntrack lead acid { insert = tight }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"},
		{"keyed-gate", "cicada 2\nfx tight gate { sidechain = beat }\ntrack lead acid { insert = tight }\ntrack beat drums {}\npattern p { c3 . }\npattern d drums { bd: x... }\nscene main { lead = p beat = d }\nsong { main }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the gate: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a gate")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: effect tight is a gate, which portable images do not have"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}
