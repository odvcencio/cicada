package project

import (
	"slices"
	"strings"
	"testing"
)

func TestSoloBendGlideAndExpressionAutomation(t *testing.T) {
	const source = `cicada 2
tempo 120
track lead solo { model = violin vibrato = 0 glide = 150ms pitch_bend = 0 expression = 0.4 }
pattern held notes steps=4 step=1/4 { d4~ f4 - - }
scene main { lead = held }
song { main }
`
	ref, _ := renderEngineBars(t, source, 1)
	for _, pair := range []struct{ param, value string }{{"pitch_bend", "2.5"}, {"glide", "15ms"}, {"expression", "0.9"}} {
		t.Run(pair.param, func(t *testing.T) {
			for _, score := range []string{
				source + "automate lead." + pair.param + " { @1.1.1 " + pair.value + " }\n",
				strings.Replace(source, "lead = held", "lead = held lead."+pair.param+" = "+pair.value, 1),
			} {
				a, _ := renderEngineBars(t, score, 1)
				b, _ := renderEngineBars(t, score, 1)
				if slices.Equal(a, ref) || !slices.Equal(a, b) {
					t.Fatalf("inaudible or nondeterministic control in %s", score)
				}
			}
		})
	}
}
