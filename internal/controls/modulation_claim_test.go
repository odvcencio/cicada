package controls_test

import (
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
)

// A control lists "modulation" among the places it can be set only when the
// engine takes a route to its registry row.
func TestModulationClaimMatchesWhatTheEngineRoutes(t *testing.T) {
	checked := 0
	for _, c := range controls.All().Controls {
		if !c.Live || c.RegistryID == "" {
			continue
		}
		id, ok := kernel.FindParam(c.RegistryID)
		if !ok {
			continue
		}
		checked++
		if claims := slices.Contains(c.SetIn, controls.InModulation); claims != engine.RouteSupported(id) {
			t.Errorf("%s.%s (%s): set_in modulation = %v, engine routes it = %v", c.Owner, c.Name, c.RegistryID, claims, engine.RouteSupported(id))
		}
	}
	if checked < 100 {
		t.Fatalf("only %d controls checked", checked)
	}
}
