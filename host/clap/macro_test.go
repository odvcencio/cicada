//go:build !tinygo

package clap

import (
	"math"
	"testing"

	"m31labs.dev/cicada/host/claphost"
)

func TestMacroBindingControls(t *testing.T) {
	b := MacroBinding{Macro: "sweep", ParamID: 7, From: 4000, To: 40, Curve: "exp", base: 600}
	p := claphost.ParameterInfo{ID: 7, Automatable: true, Min: 40, Max: 4000}
	if err := b.Validate(p); err != nil {
		t.Fatal(err)
	}
	p.Stepped = true
	if b.Validate(p) == nil {
		t.Fatal("stepped control accepted")
	}
	s := &Slot{macroBindings: []MacroBinding{b}}
	var events [1]Event
	pos := Transport{MacroNames: &[16]string{3: "sweep"}, MacroValues: [16]float32{3: .5}}
	if n := s.macroEvents(pos, events[:]); n != 1 || events[0].Kind != EventParam || math.Abs(events[0].Value-400) > 1e-9 {
		t.Fatal(events)
	}
	pos.MacroNames = nil
	if n := s.macroEvents(pos, events[:]); n != 1 || events[0].Value != 600 {
		t.Fatal("missing control did not restore base", events)
	}
	if n := s.macroEvents(pos, nil); n != 0 || s.DroppedEvents() != 1 {
		t.Fatal("failed event budget")
	}
}
