package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

// A track's sound panel lists the voice's own controls and never an insert
// slot: slot addresses carry the owning track, but their settings belong to
// the effect's strip, and a slot row has no path of its own to write.
func TestTrackSoundPanelSkipsInsertSlots(t *testing.T) {
	source := `cicada 2
tempo 120
fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }
fx sweep eq { type = lowpass frequency = 18kHz q = 0.7 }
fx glue comp {}
track lead acid { insert = tone -> sweep -> glue }
pattern line { 1 . 1 5 }
scene main { lead = line }
song { main }
`
	score, diagnostics := notation.Parse([]byte(source))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatal(diagnostics)
	}
	slots := 0
	for _, a := range project.ParamAddresses(p) {
		if strings.HasPrefix(a.Param, "insert.track.") && a.Track == "lead" {
			slots++
		}
	}
	if slots < 7 {
		t.Fatalf("the fixture lists %d slot addresses, so the test proves little", slots)
	}
	s := &studioApp{}
	var html strings.Builder
	for _, node := range s.builtinTrackParameters(workspace{Project: p}, "token", p.Tracks[0]) {
		html.WriteString(gosx.RenderHTML(node))
	}
	if !strings.Contains(html.String(), "cutoff") {
		t.Fatalf("the panel lost the voice's own controls: %.200s", html.String())
	}
	for _, leaked := range []string{"insert_s", "insert.track", "-100000", "100000"} {
		if strings.Contains(html.String(), leaked) {
			t.Errorf("the sound panel shows %q", leaked)
		}
	}
}
