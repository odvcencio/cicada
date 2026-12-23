package project

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const macroLaneSong = `cicada 2
tempo 120
track bass acid {}
live {
 macro bloom = 0.35 smooth 150ms
 macro bloom -> bass.cutoff 160Hz..3200Hz curve exp
 macro bloom -> bass.level -6dB..-12dB
}
automate macro.bloom {
 @1.1.2 0
 @1.1.3 1 smooth
}
pattern p { a1 . c2 . }
scene main { bass = p }
song { main*2 }
`

func TestMacroAutomationRoundTrip(t *testing.T) {
	score, ds := notation.Parse([]byte(macroLaneSong))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if p == nil || len(ds) != 0 {
		t.Fatal(ds)
	}
	data, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := DecodeJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	text, err := ToSource(q)
	if err != nil || !strings.Contains(string(text), "automate macro.bloom") {
		t.Fatalf("%v %s", err, text)
	}
	cfg, err := CompileEngine(q, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := kernelimage.Decode(image, 48000, 128)
	if err != nil || !reflect.DeepEqual(decoded.Automation, cfg.Automation) {
		t.Fatalf("image %v", err)
	}
	a := decoded.Automation
	if len(a) < 3 || a[0].Op != cmd.OpSetMacro || a[0].Tick != 0 || math.Float32frombits(a[0].Arg0) != .35 || a[len(a)-1].Tick != 480 {
		t.Fatal(a)
	}
	e, err := engine.New(decoded)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatal("play")
	}
	run := func(n int) float32 {
		var l, r [128]float32
		for n > 0 {
			size := min(n, len(l))
			e.Render(l[:size], r[:size])
			n -= size
		}
		v, _ := e.MacroValue(0)
		return v
	}
	if v := run(100); v != .35 {
		t.Fatal(v)
	}
	if v := run(8900); math.Abs(float64(v)-.5) > .04 {
		t.Fatal(v)
	}
	e.HoldMacroAutomation(1)
	if !e.Push(cmd.Command{Op: cmd.OpSetMacro, Track: 255, Arg0: math.Float32bits(.2)}) {
		t.Fatal("gesture")
	}
	if v := run(3500); v != .2 {
		t.Fatal(v)
	}
	e.HoldMacroAutomation(0)
	if v := run(1); v != 1 {
		t.Fatal(v)
	}
}

func TestMacroAutomationRejectsInvalidPoints(t *testing.T) {
	for _, entry := range []string{"2", "-0.1", "5Hz", "0.3dB", "off"} {
		score, ds := notation.Parse([]byte(strings.Replace(macroLaneSong, "@1.1.2 0", "@1.1.2 "+entry, 1)))
		if len(ds) > 0 {
			continue
		}
		if p, _ := FromScore(score); p != nil {
			t.Fatal("accepted", entry)
		}
	}
}
