package project

import (
	"m31labs.dev/cicada/notation"
	"strings"
	"testing"
)

func TestRecordedPhrasingRoundTrip(t *testing.T) {
	source := `cicada 2
tempo 120
sampler desk { pack="packs/horn.json" sha256="` + strings.Repeat("a", 64) + `" root=c4 voices=8 players=3 pressure_depth=0.8 independence=0.3 breath=0.65 }
track brass desk {}
pattern hit notes steps=4 { c4 . . . }
scene main { brass = hit }
song { main }
`
	p := masterProject(t, source)
	s := p.Samplers[0]
	if s.PressureDepth != .8 || s.Independence != .3 || s.Breath != .65 {
		t.Fatalf("lost controls: %+v", s)
	}
	src, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	if !SemanticEqual(p, masterProject(t, string(src))) {
		t.Fatalf("source round trip: %s", src)
	}
	data, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeJSON(data)
	if err != nil || !SemanticEqual(p, decoded) {
		t.Fatalf("JSON round trip: %v", err)
	}
	for old, replacement := range map[string]string{"players=3": "players=1", "0.8": "-0.1", "0.3": "1.01", "0.65": "10ms"} {
		score, _ := notation.Parse([]byte(strings.Replace(source, old, replacement, 1)))
		if score != nil {
			if bad, _ := FromScore(score); bad != nil {
				t.Fatalf("accepted %s", replacement)
			}
		}
	}
}

func TestPerformedPackTimbreRoundTrip(t *testing.T) {
	source := `cicada 2
tempo 120
sampler desk { pack="packs/horn.json" sha256="` + strings.Repeat("a", 64) + `" root=c4 voices=4 }
track brass desk {}
pattern swell performance length = 3840ticks {
  note 60 at = 0ticks length = 2100ticks velocity = 90 {
    gesture at = 0ticks bend = 0ct pressure = 0.36 timbre = 0.24;
    gesture at = 720ticks bend = 0ct pressure = 0.92 timbre = 0.78;
  }
}
arrange { place horn brass swell { at = @1.1.1 length = 1bars } }
`
	p := masterProject(t, source)
	points := p.Patterns[0].Performance.Notes[0].Expressions
	if len(points) != 2 || points[0].Value.Timbre != .24 || points[1].Value.Timbre != .78 {
		t.Fatal(points)
	}
	src, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	if !SemanticEqual(p, masterProject(t, string(src))) {
		t.Fatalf("lost timbre: %s", src)
	}
}
