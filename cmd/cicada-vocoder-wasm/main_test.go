//go:build wasm_integration

package main

import (
	"math"
	"os"
	"testing"

	"github.com/tetratelabs/wazero"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

// Exercise the shipped TinyGo module with real callback sizes. Compare every
// sample across initialisation, reconfiguration and new sample rates.
func TestVocoderMatchesNative(t *testing.T) {
	ctx := t.Context()
	bin, err := os.ReadFile("../../build/vocoder/voice.wasm")
	if err != nil {
		t.Fatal(err)
	}
	r := wazero.NewRuntime(ctx)
	defer r.Close(ctx)
	module, err := r.Instantiate(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args ...uint64) []uint64 {
		t.Helper()
		result, err := module.ExportedFunction(name).Call(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	call("_initialize")
	mem := module.Memory()
	var p vocoder.Processor
	for _, rate := range []int{24000, 44100, 48000} {
		for i := range 4 {
			s := vocoder.Default()
			s.Root, s.Chord, s.Wave = 45+5*i, 2*i, i
			var initRate uint64
			if i == 0 {
				initRate = uint64(rate)
				p.Init(rate, s)
			} else {
				p.Configure(s)
			}
			ptr := uint32(call("configure", initRate, uint64(s.Root), uint64(s.Chord), uint64(s.Wave),
				uint64(s.Mix), uint64(s.Attack), uint64(s.Release), uint64(s.Brightness), uint64(s.Clarity))[0])
			if ptr == 0 {
				t.Fatal("valid settings rejected")
			}
			var want [128]float32
			for frame := 0; frame < 8192; frame += len(want) {
				for j := range want {
					x := float32((frame+j)*31177%16384-8192) / 32768
					want[j] = p.Tick(x)
					if !mem.WriteFloat32Le(ptr+uint32(4*j), x) {
						t.Fatal("invalid scratch buffer")
					}
				}
				call("process", uint64(len(want)))
				for j, y := range want {
					v, ok := mem.ReadFloat32Le(ptr + uint32(4*j))
					if !ok || math.Float32bits(v) != math.Float32bits(y) {
						t.Fatalf("%d Hz wave %d frame %d: wasm %g, native %g", rate, i, frame+j, v, y)
					}
				}
			}
		}
	}
}
