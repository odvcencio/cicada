package project

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestVelocityRowHoldsAndRoundTrips(t *testing.T) {
	score, ds := notation.Parse([]byte("cicada 2 track lead piano {} pattern notes { c3 e3 g3 velocity: 64 . 127 } scene main {lead=notes} song {main}"))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	for i, want := range []uint8{64, 64, 127} {
		if p.Patterns[0].Data[i].Velocity != want {
			t.Fatalf("step %d: %+v", i, p.Patterns[0].Data[i])
		}
	}
	if _, err := ToSource(p); err != nil {
		t.Fatal(err)
	}
}

func TestVelocityRowRejectsInvalidValuesAndLengths(t *testing.T) {
	for _, row := range []string{". 64", "0 64", "128 64", "64", "64Hz 100"} {
		score, ds := notation.Parse([]byte("track lead piano {} pattern notes {c3 e3 velocity: " + row + "} scene main {lead=notes} song {main}"))
		if len(ds) > 0 {
			continue
		}
		if p, _ := FromScore(score); p != nil {
			t.Fatalf("row %q accepted", row)
		}
	}
}

func TestVelocityAndExpressionRowsRoundTrip(t *testing.T) {
	score, ds := notation.Parse([]byte("cicada 2 track lead acid {} pattern notes { step = 1/8t 1 - 5 velocity: 64 . 127 bend: 0ct 200ct 0ct } scene main {lead=notes} song {main}"))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	parsed, ds := notation.Parse([]byte(source))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	roundTrip, ds := FromScore(parsed)
	if roundTrip == nil || !reflect.DeepEqual(p.Patterns, roundTrip.Patterns) {
		t.Fatalf("velocity/expression roundtrip changed patterns: %+v", ds)
	}
}

func TestVelocityRowLeadingDotOnRestAndTieSteps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pattern  string
		velocity string
		want     []uint8
	}{
		{"leading rests", ". . c3 .", ". . 90 .", []uint8{0, 0, 90, 0}},
		{"leading rest then hold", ". c3 e3 .", ". 80 . .", []uint8{0, 80, 80, 0}},
		{"leading tie", "- c3 .", ". 72 .", []uint8{0, 72, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, ds := notation.Parse([]byte("cicada 2 track lead piano {} pattern notes { " + tc.pattern + " velocity: " + tc.velocity + " } scene main {lead=notes} song {main}"))
			if len(ds) != 0 {
				t.Fatal(ds)
			}
			p, ds := FromScore(score)
			if p == nil || len(ds) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", ds)
			}
			for i, want := range tc.want {
				if want == 0 {
					continue
				}
				if p.Patterns[0].Data[i] == nil || p.Patterns[0].Data[i].Velocity != want {
					t.Fatalf("step %d: got %+v, want velocity %d", i, p.Patterns[0].Data[i], want)
				}
			}
		})
	}

	for _, tc := range []struct {
		name     string
		pattern  string
		velocity string
	}{
		{"rest then note with dot", ". c3 e3", ". . 90"},
		{"chord onset with dot", "[c3 e3] g3", ". 90"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, ds := notation.Parse([]byte("cicada 2 track lead piano {} pattern notes { " + tc.pattern + " velocity: " + tc.velocity + " } scene main {lead=notes} song {main}"))
			if len(ds) != 0 {
				t.Fatal(ds)
			}
			p, ds := FromScore(score)
			if p != nil || len(ds) == 0 || ds[0].Code != "CICADA-ROW" || !strings.Contains(ds[0].Message, "a velocity dot needs an earlier value") {
				t.Fatalf("expected CICADA-ROW dot error, got p=%v ds=%+v", p, ds)
			}
		})
	}
}
