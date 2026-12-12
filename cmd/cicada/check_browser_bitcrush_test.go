package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestBrowserProfileRefusesBitcrush(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"track-bitcrush", "cicada 2\nfx crush bitcrush { bits = 12 rate = 26040Hz mix = 1 }\ntrack beat drums { insert = crush }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"},
		{"bus-bitcrush", "cicada 2\nfx crush bitcrush {}\nbus grit { insert = crush }\ntrack beat drums { out = grit }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the bitcrush: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a bitcrush")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: effect crush is a bitcrusher, which portable images do not have"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}
