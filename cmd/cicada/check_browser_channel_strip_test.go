package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const channelStripScore = "cicada 2\ntrack lead acid { %s }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"

// The browser profile refuses each channel strip setting by name, in both
// layers: check lists the track, and the image encoder refuses the same score.
func TestBrowserProfileRefusesAChannelStrip(t *testing.T) {
	for _, tc := range []struct{ name, setting, want string }{
		{"trim", "trim = -4dB", "track lead sets trim, which portable images do not have"},
		{"polarity", "polarity = invert", "track lead sets polarity, which portable images do not have"},
		{"stereo", "stereo = mono", "track lead sets stereo, which portable images do not have"},
		{"dual", "stereo = dual pan_left = -0.4 pan_right = 0.9", "track lead sets stereo, which portable images do not have"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(channelStripScore, "%s", tc.setting, 1)
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the channel strip: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a channel strip")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: " + tc.want} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}

			score, _ := notation.Parse([]byte(src))
			p, diagnostics := project.FromScore(score)
			if p == nil {
				t.Fatal(diagnostics)
			}
			cfg, err := project.CompilePortableEngine(p, 48000, 128)
			if err != nil {
				t.Fatal(err)
			}
			_, err = kernelimage.Encode(cfg)
			if err == nil || !strings.Contains(err.Error(), "portable images do not support trim, polarity or stereo mode; play and render the score natively") || imageFeatureKind(err.Error()) != featureChannelStrip {
				t.Fatalf("encoder error %v, kind %q", err, imageFeatureKind(err.Error()))
			}
		})
	}
}

// A track that writes no strip setting is still accepted for the browser.
func TestBrowserProfileAcceptsATrackWithoutAChannelStrip(t *testing.T) {
	src := strings.Replace(channelStripScore, "%s", "level = -3dB pan = 0.2", 1)
	path := t.TempDir() + "/main.cicada"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("--profile browser refused a plain track: %v\n%s%s", err, stderr.String(), out.String())
	}
}

// A default written out (0 dB, normal, balance) changes nothing and the image
// encoder accepts it, so the browser profile accepts it too.
func TestBrowserProfileAcceptsDefaultStripValues(t *testing.T) {
	src := strings.Replace(channelStripScore, "%s", "trim = 0dB polarity = normal stereo = balance", 1)
	path := t.TempDir() + "/main.cicada"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("--profile browser refused default strip values: %v\n%s%s", err, stderr.String(), out.String())
	}
	// A non-default value next to defaults is still named alone.
	src = strings.Replace(channelStripScore, "%s", "trim = 0dB polarity = invert", 1)
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
		t.Fatal("--profile browser accepted polarity = invert")
	}
	got := stderr.String() + out.String()
	if !strings.Contains(got, "track lead sets polarity") || strings.Contains(got, "sets trim") {
		t.Fatalf("unexpected refusal text:\n%s", got)
	}
}
