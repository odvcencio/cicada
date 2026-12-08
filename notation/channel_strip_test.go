package notation

import (
	"strings"
	"testing"
)

func stripScore(track, rest string) string {
	return "cicada 2\ntempo 120\n" + rest + "track t drums { " + track + " }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
}

func stripErrors(t *testing.T, source string) string {
	t.Helper()
	_, diagnostics := Parse([]byte(source))
	var messages []string
	for _, d := range diagnostics {
		if d.Severity == "error" {
			messages = append(messages, d.Code+": "+d.Message)
		}
	}
	return strings.Join(messages, "\n")
}

func TestChannelStripSettingsValidate(t *testing.T) {
	for _, tc := range []struct{ name, track, rest, want string }{
		{"all", "trim = -4dB polarity = invert stereo = mono", "", ""},
		{"trim top", "trim = 24dB", "", ""},
		{"trim bottom", "trim = -24dB", "", ""},
		{"dual", "stereo = dual pan_left = -0.4 pan_right = 0.9", "", ""},
		{"dual ends", "stereo = dual pan_left = -1 pan_right = 1", "", ""},
		{"dual with pan 0", "stereo = dual pan = 0", "", ""},
		{"trim above", "trim = 24.5dB", "", "trim must be -24 to +24 dB"},
		{"trim below", "trim = -25dB", "", "trim must be -24 to +24 dB"},
		{"trim unit", "trim = 3", "", "trim must be -24 to +24 dB"},
		{"polarity word", "polarity = flipped", "", "polarity must be normal or invert"},
		{"stereo word", "stereo = wide", "", "stereo must be balance, mono or dual"},
		{"pan_left needs dual", "pan_left = -0.4", "", "pan_left needs stereo = dual"},
		{"pan_right needs dual", "stereo = mono pan_right = 0.4", "", "pan_right needs stereo = dual"},
		{"pan_left range", "stereo = dual pan_left = 1.5", "", "pan_left must be -1 to 1"},
		{"dual pan", "stereo = dual pan = 0.3", "", "pan must be 0 or absent with stereo = dual"},
		{"duplicate", "trim = 1dB trim = 2dB", "", "duplicate"},
		{"bus", "", "bus room { trim = -3dB }\n", "trim is a track setting"},
		{"group bus polarity", "", "bus room { out = master polarity = invert }\n", "polarity is a track setting"},
		{"music bus", "", "bus music { stereo = mono }\n", "stereo is a track setting"},
		{"master", "", "master { pan_left = 0.5 }\n", "pan_left is a track setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stripErrors(t, stripScore(tc.track, tc.rest))
			if tc.want == "" && got != "" {
				t.Fatalf("refused: %s", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

const declaredStripInstrument = `cicada 2
tempo 120
instrument bell {
  param %[1]s: unit = 1
  voice mono {
    let carrier = sine(pitch)
    out = carrier * env(gate, 600ms) * velocity * 0.3 * %[1]s
  }
}
track chime bell { level = -6dB %[1]s = 0.25 }
pattern p { 1 . 5 . }
scene main { chime = p }
song { main }
`

// A channel strip name that the track's instrument declares is the
// instrument's parameter, as glide is: the declaration wins.
func TestInstrumentParameterNamedLikeAStripSetting(t *testing.T) {
	for _, name := range []string{"trim", "polarity", "stereo", "pan_left", "pan_right"} {
		src := strings.ReplaceAll(declaredStripInstrument, "%[1]s", name)
		if got := stripErrors(t, src); got != "" {
			t.Errorf("%s declared by the instrument is refused: %s", name, got)
		}
		// With no declaration the same line is the strip setting and is checked as one.
		plain := "cicada 2\ntempo 120\ntrack t drums { " + name + " = 0.25 }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
		if stripErrors(t, plain) == "" {
			t.Errorf("%s = 0.25 on a drum track is accepted", name)
		}
	}
	// A declared stereo does not make pan_left legal.
	src := strings.ReplaceAll(declaredStripInstrument, "%[1]s", "stereo")
	src = strings.Replace(src, "stereo = 0.25", "stereo = 0.25 pan_left = 0.1", 1)
	if got := stripErrors(t, src); !strings.Contains(got, "pan_left needs stereo = dual") {
		t.Errorf("pan_left next to a declared stereo: %q", got)
	}
}

// A scene setting, an automate lane or a route cannot move the balance pan of
// a track in stereo = dual; the refusal names the track.
func TestDualTrackRefusesAPanMove(t *testing.T) {
	base := "cicada 2\ntempo 120\ntrack bass drums { stereo = dual }\ntrack lead drums {}\npattern p drums steps=1 { bd: x }\n"
	for _, tc := range []struct{ name, rest, want string }{
		{"scene", "scene s { bass = p lead = p bass.pan = 0.6 }\nsong { s }\n", "scene s setting moves pan of track bass"},
		{"automation", "scene s { bass = p lead = p }\nsong { s }\nautomate bass.pan {\n  @1.1.1 -0.5\n  @2.1.1 0.5\n}\n", "an automate lane moves pan of track bass"},
		{"other track", "scene s { bass = p lead = p lead.pan = 0.6 }\nsong { s }\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stripErrors(t, base+tc.rest)
			if tc.want == "" && strings.Contains(got, "stereo = dual") {
				t.Fatalf("refused a non-dual track: %s", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}
