package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestBrowserProfileRefusesAConvolutionInsert(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"track", "cicada 2\nfx room convolution { preset = room }\ntrack lead acid { insert = room }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"},
		{"bus", "cicada 2\nfx room convolution { preset = hall mix = 1 }\nbus verb { insert = room }\ntrack lead acid { out = verb }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the convolution insert: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a convolution insert")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: effect room is a convolution insert, which portable images do not have"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}
