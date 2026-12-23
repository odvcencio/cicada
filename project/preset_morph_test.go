package project

import (
	"m31labs.dev/cicada/notation"
	"strings"
	"testing"
)

func TestPresetMorph(t *testing.T) {
	for _, extra := range []string{"", "live { macro energy = 0.2 }\n"} {
		src := `cicada 2
tempo 120
preset dark { instrument = acid cutoff = 240Hz decay = 400ms reso = 0.2 }
preset light { instrument = acid cutoff = 2400Hz decay = 100ms wave = 0.1 }
track bass acid {}
// live { preserve this text
` + extra + `pattern p { a1 . c2 . }
scene main { bass = p }
song { main*2 }
`
		score, ds := notation.Parse([]byte(src))
		if score == nil || len(ds) > 0 {
			t.Fatal(ds)
		}
		p, ds := FromScore(score)
		if p == nil || len(ds) > 0 {
			t.Fatal(ds)
		}
		plan, err := PlanMorph(p, score, src, "bass", "dark", "light", "slide", .25, 80)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan.Source, "// live { preserve this text") || len(plan.Skipped) != 2 || !strings.Contains(plan.Fragment, "240Hz..2400Hz") || !strings.Contains(plan.Fragment, "400ms..100ms") {
			t.Fatalf("%+v", plan)
		}
		updated, ds := notation.Parse([]byte(plan.Source))
		if updated == nil || len(ds) > 0 {
			t.Fatal(ds, plan.Source)
		}
		q, ds := FromScore(updated)
		if q == nil || len(ds) > 0 || len(q.Live.Macros[0].Mappings()) != 2 || q.Live.Macros[0].Default != .25 || q.Live.Macros[0].SmoothMS != 80 {
			t.Fatal(ds, plan.Source)
		}
		if _, err := PlanMorph(q, updated, plan.Source, "bass", "light", "dark", "next", 0, 80); err == nil {
			t.Fatal("duplicate targets accepted")
		}
		if _, err := PlanMorph(p, score, src, "bass", "light", "missing", "next", 0, 80); err == nil {
			t.Fatal("missing preset accepted")
		}
	}
}
