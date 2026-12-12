package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestBrowserProfileRefusesMidSideEQ(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"track-side", "cicada 2\nfx sides eq { channel = side type = highpass frequency = 100Hz q = 0.5412 }\ntrack beat drums { insert = sides }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n", "browser profile: effect sides processes the side channel only, which portable images do not have"},
		{"track-mid", "cicada 2\nfx mud eq { channel = mid type = peak frequency = 250Hz gain = -2dB }\ntrack beat drums { insert = mud }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n", "browser profile: effect mud processes the mid channel only, which portable images do not have"},
		{"bus-side", "cicada 2\nfx sides eq { channel = side type = highpass frequency = 100Hz }\nbus grit { insert = sides }\ntrack beat drums { out = grit }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n", "browser profile: effect sides processes the side channel only, which portable images do not have"},
		{"master-side", "cicada 2\nfx sides eq { channel = side type = highpass frequency = 100Hz }\ntrack beat drums {}\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\nmaster { insert = sides }\n", "browser profile: effect sides processes the side channel only, which portable images do not have"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the mid/side EQ: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a mid/side EQ")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", tc.want} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

// A stereo EQ, and one that writes channel = stereo, keep playing in the
// browser: the profile adds no refusal for them.
func TestBrowserProfileKeepsStereoEQ(t *testing.T) {
	for _, channel := range []string{"", "channel = stereo"} {
		src := "cicada 2\nfx tone eq { " + channel + " type = high_shelf frequency = 8kHz gain = 1.5dB }\ntrack beat drums { insert = tone }\npattern d drums { bd: x... }\nscene main { beat = d }\nsong { main }\n"
		path := t.TempDir() + "/main.cicada"
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
			t.Fatalf("%q: browser check refused a stereo EQ: %v\n%s%s", channel, err, stderr.String(), out.String())
		}
	}
}

// An eq that writes dyn_attack, dyn_release or key_highpass has a dynamic band,
// so the browser profile refuses it with the dynamic EQ sentence; the desktop
// check accepts it.
func TestBrowserProfileRefusesDynamicEQTiming(t *testing.T) {
	src := "cicada 2\nfx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick dyn_attack = 1ms dyn_release = 300ms key_highpass = 150Hz }\ntrack kick drums {}\ntrack bass acid { insert = duck }\npattern d drums { bd: x... }\npattern b acid { 1 . }\nscene main { kick = d bass = b }\nsong { main }\n"
	path := t.TempDir() + "/main.cicada"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{path}, &out, &stderr); err != nil {
		t.Fatalf("desktop check refused it: %v\n%s", err, stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
		t.Fatal("--profile browser accepted a dynamic EQ with timing settings")
	}
	got := stderr.String() + out.String()
	if !strings.Contains(got, "browser profile: effect duck uses dynamic EQ, which portable images do not have") {
		t.Fatalf("browser refusal:\n%s", got)
	}
}
