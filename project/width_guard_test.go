package project

import (
	"math"
	"testing"
)

func TestMasterWidthMonoGuard(t *testing.T) {
	const guarded = "fx stereo width { amount = 1 mono_guard = 3dB }\nmaster { insert = stereo }\n"
	p := masterProject(t, masterMusic+guarded)
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	if !SemanticEqual(p, masterProject(t, string(source))) {
		t.Fatal("source lost mono_guard")
	}
	settle := func(p *Project) (float32, float32) {
		cfg, err := CompileEngine(p, 48000, 128)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MasterProcessor == nil {
			t.Fatal("missing MasterProcessor")
		}
		var l, r float32
		for i := 0; i < 48000; i++ {
			l, r = cfg.MasterProcessor.Process(.75, -.25)
		}
		return l, r
	}
	if l, r := settle(p); math.Abs(float64(l-.5)) > .01 || math.Abs(float64(r)) > .01 {
		t.Fatalf("mono_guard settled at (%v, %v), want (.5, 0)", l, r)
	}
	bypass := masterProject(t, masterMusic+"fx stereo width { amount = 1 mono_guard = 0 }\nmaster { insert = stereo }\n")
	if l, r := settle(bypass); math.Abs(float64(l-.75)) > .01 || math.Abs(float64(r+.25)) > .01 {
		t.Fatalf("plain-zero mono_guard settled at (%v, %v), want (.75, -.25)", l, r)
	}
}
