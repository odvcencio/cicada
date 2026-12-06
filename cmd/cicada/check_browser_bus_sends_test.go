package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// A send to a bus needs a user bus, which the browser profile already refuses
// with the group bus message. This pins that a send adds no way around it.
func TestBrowserProfileRefusesASendToABus(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"track-send", "cicada 2\nbus room { level = -6dB }\ntrack lead acid { send room = -12dB }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"},
		{"bus-send", "cicada 2\nbus room { level = -6dB }\nbus drums { send room = -15dB }\ntrack beat drums { out = drums }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"},
		{"bus-mute", "cicada 2\nbus room { mute = on }\ntrack lead acid { out = room }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the send: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a send to a bus")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: bus room is a custom group bus, which portable images do not support"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}
