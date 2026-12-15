package controls_test

import (
	"testing"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/controls"
)

func BenchmarkFactoryControls(b *testing.B) {
	patch, ok := instrument.FindPatch("felt-tines")
	if !ok {
		b.Fatal("missing felt-tines")
	}
	b.ReportAllocs()
	for b.Loop() {
		if len(controls.PatchParams(patch)) == 0 {
			b.Fatal("missing controls")
		}
	}
}

func TestPatchControlsStayIndependent(t *testing.T) {
	p, _ := instrument.FindPatch("felt-tines")
	q, _ := instrument.FindPatch("warm-pad")
	params := controls.PatchParams(p)
	first := params[0]
	params[0].Default = "replaced"
	if got := controls.PatchParams(p)[0]; got != first {
		t.Fatal("designer edit changed the library")
	}
	q.ID = p.ID
	if controls.PatchParams(q)[0].Name == first.Name {
		t.Fatal("lookup used the ID instead of the patch")
	}
}
