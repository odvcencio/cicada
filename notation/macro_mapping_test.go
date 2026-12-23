package notation

import (
	"fmt"
	"strings"
	"testing"
)

func TestMacroDestinationsShareOneControl(t *testing.T) {
	const song = "cicada 2\ntrack b acid {}\nlive {\n%s\n}\npattern p { a2 . }\nscene s { b = p }\nsong { s }\n"
	const first = "macro move = 0.25 smooth 120ms\nmacro move -> b.cutoff 4kHz..200Hz curve exp\n"
	for _, tc := range []struct{ last, want string }{
		{"macro move -> b.level -14dB..-6dB", ""},
		{"macro move -> b.level -14dB..-6dB smooth 120ms", ""},
		{"macro move -> b.level -14dB..-6dB smooth 0ms", "smoothing"},
		{"macro move -> b.level -14dB..-6dB smooth 200ms", "smoothing"},
		{"macro move -> b.cutoff 400Hz..800Hz", "duplicate mapped"},
		{"macro move -> b.level -6dB..-14dB curve exp", "positive"},
		{"macro move = 0.5", "duplicate macro"},
	} {
		_, ds := Parse([]byte(fmt.Sprintf(song, first+tc.last)))
		if tc.want == "" && len(ds) != 0 || tc.want != "" && (len(ds) == 0 || !strings.Contains(ds[0].Message, tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.last, ds, tc.want)
		}
	}
	live := &Live{}
	for i := 0; i < 16; i++ {
		live.Macros = append(live.Macros, LiveMacro{Name: fmt.Sprintf("m%d", i)})
		live.Macros = append(live.Macros, LiveMacro{Name: "m0", Target: fmt.Sprintf("t%d.pan", i)})
	}
	if ds := ValidateLive(live, nil); len(ds) > 0 {
		t.Fatal(ds)
	}
	live.Macros = append(live.Macros, LiveMacro{Name: "m0", Target: "b.pan"})
	if ds := ValidateLive(live, nil); len(ds) != 1 || ds[0].Code != "CICADA-LIVE-LIMIT" {
		t.Fatalf("17 mappings: %v", ds)
	}
}

func TestMappedMacroValidatesRangesAndTargets(t *testing.T) {
	source := `cicada 2
track bass acid {}
live { macro filter -> bass.cutoff 200Hz..4kHz curve exp smooth 150ms }
pattern p { 1 }
scene main { bass = p }
song { main }
`
	s, diagnostics := Parse([]byte(source))
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	if len(s.Live.Macros) != 1 || s.Live.Macros[0].Target != "bass.cutoff" || s.Live.Macros[0].Curve != "exp" {
		t.Fatalf("mapping lost: %+v", s.Live.Macros)
	}
	for _, bad := range []string{
		strings.Replace(source, "200Hz..4kHz", "4000Hz..4kHz", 1),
		strings.Replace(source, "200Hz..4kHz", "0Hz..4kHz", 1),
		strings.Replace(source, "curve exp", "curve spline", 1),
		strings.Replace(source, "bass.cutoff", "bass.missing", 1),
		strings.Replace(source, "bass.cutoff 200Hz..4kHz curve exp", "bass.mute 0..1 curve linear", 1),
	} {
		if _, ds := Parse([]byte(bad)); len(ds) == 0 {
			t.Fatalf("invalid mapped macro accepted: %s", bad)
		}
	}
	integer := strings.Replace(source, "track bass acid", "track bass tonewheel_organ", 1)
	integer = strings.Replace(integer, "bass.cutoff 200Hz..4kHz curve exp", "bass.drawbar1 0..8 curve linear", 1)
	_, ds := Parse([]byte(integer))
	if len(ds) != 1 || !strings.Contains(ds[0].Message, "continuous live parameter") {
		t.Fatalf("integer target should be rejected as non-continuous: %+v", ds)
	}
}

func TestSendRangesRejectDB(t *testing.T) {
	base := "cicada 2\nfx hall reverb {}\ntrack bass acid {}\npattern p { c3 }\nscene main { bass = p }\nsong { main }\n"
	for _, row := range []string{"live { macro amount -> bass.send.reverb -60dB..0dB }\n", "midi { port keys\n keys cc 74 -> bass.send.reverb -60dB..0dB\n}\n"} {
		_, ds := Parse([]byte(base + row))
		if len(ds) == 0 || !strings.Contains(ds[0].Message, "range takes linear gain") || ds[0].Position.Line < 7 {
			t.Fatalf("%s: %+v", row, ds)
		}
	}
}
