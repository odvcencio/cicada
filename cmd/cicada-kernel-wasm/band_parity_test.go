//go:build wasm_integration

package main

import (
	"context"
	"math"
	"os"
	"testing"

	"github.com/tetratelabs/wazero"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/testband"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
)

// TestBandKernelMatchesNativeWithExternalPCM plays a band image in the band
// kernel (CICADA_BAND_WASM_PATH, built by make build-band-wasm) after the host
// has filled each asset through gosx_audio_pcm_alloc, and compares its output
// with the native engine on the same compiled score. Both read one image, so
// the test covers the image's chord, kit lane and external PCM records, the
// 128 voice limit and the short resampler filter in TinyGo.
func TestBandKernelMatchesNativeWithExternalPCM(t *testing.T) {
	path := os.Getenv("CICADA_BAND_WASM_PATH")
	if path == "" {
		t.Skip("CICADA_BAND_WASM_PATH is not set; run make build-band-wasm")
	}
	wasm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		taps    int
		strings bool
	}{{0, false}, {32, false}, {48, false}, {0, true}} {
		taps, fixture := tc.taps, testband.Project
		if tc.strings {
			fixture = testband.Strings
		}
		p, dir := fixture(t)
		cfg, err := schedule.CompileResident(p, dir, 48000, 128)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < cfg.Tracks; i++ {
			if pack, ok := cfg.Track[i].Prepared.(*engine.PackFactory); ok {
				pack.Config.FilterTaps = taps
			}
			if kit := cfg.Track[i].Kit; kit != nil {
				for lane := range kit {
					if kit[lane].Pack != nil {
						kit[lane].Pack.Config.FilterTaps = taps
					}
				}
			}
		}
		image, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true})
		if err != nil {
			t.Fatal(err)
		}
		byID := map[uint64]kernelimage.Need{}
		for _, n := range needs {
			byID[n.ID] = n
		}
		kernelimage.ExternalPCM = func(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
			n, ok := byID[id]
			return n.Left, n.Right, ok
		}
		var decoded engine.Config
		if err := kernelimage.DecodeInto(image, 48000, 128, &decoded); err != nil {
			t.Fatal(err)
		}
		kernelimage.ExternalPCM = nil
		native, err := engine.New(decoded)
		if err != nil {
			t.Fatal(err)
		}

		ctx := context.Background()
		runtime := wazero.NewRuntime(ctx)
		module, err := runtime.Instantiate(ctx, wasm)
		if err != nil {
			t.Fatal(err)
		}
		call := func(name string, args ...uint64) uint64 {
			t.Helper()
			fn := module.ExportedFunction(name)
			if fn == nil {
				t.Fatalf("missing WASM export %s", name)
			}
			result, err := fn.Call(ctx, args...)
			if err != nil {
				t.Fatalf("WASM %s: %v", name, err)
			}
			if len(result) == 0 {
				return 0
			}
			return result[0]
		}
		call("_initialize")
		if call("gosx_audio_capabilities")&uint64(kernelimage.CapabilityBand) == 0 {
			t.Fatal("the kernel does not advertise the band capability")
		}
		// Init without the audio refuses; the host fills the bank first.
		imagePtr := uint32(call("gosx_audio_project_alloc", uint64(len(image))))
		if imagePtr == 0 || !module.Memory().Write(imagePtr, image) {
			t.Fatal("project image buffer unavailable")
		}
		if int32(call("gosx_audio_init", 48000, 128, 2)) != -1 {
			t.Fatal("init succeeded without the sample bank")
		}
		module, err = runtime.Instantiate(ctx, wasm)
		if err != nil {
			t.Fatal(err)
		}
		call = func(name string, args ...uint64) uint64 {
			t.Helper()
			result, err := module.ExportedFunction(name).Call(ctx, args...)
			if err != nil {
				t.Fatalf("WASM %s: %v", name, err)
			}
			if len(result) == 0 {
				return 0
			}
			return result[0]
		}
		call("_initialize")
		for _, n := range needs {
			stereo := uint64(0)
			if n.Stereo {
				stereo = 1
			}
			ptr := uint32(call("gosx_audio_pcm_alloc", n.ID&0xffffffff, n.ID>>32, uint64(n.Rate), uint64(n.Frames), stereo))
			if ptr == 0 {
				t.Fatalf("pcm_alloc refused asset %016x", n.ID)
			}
			if again := uint32(call("gosx_audio_pcm_alloc", n.ID&0xffffffff, n.ID>>32, uint64(n.Rate), uint64(n.Frames), stereo)); again != ptr {
				t.Fatalf("a repeated pcm_alloc moved asset %016x", n.ID)
			}
			for i, x := range n.Left {
				if !module.Memory().WriteFloat32Le(ptr+uint32(4*i), x) {
					t.Fatal("pcm write out of bounds")
				}
			}
		}
		imagePtr = uint32(call("gosx_audio_project_alloc", uint64(len(image))))
		if imagePtr == 0 || !module.Memory().Write(imagePtr, image) {
			t.Fatal("project image buffer unavailable")
		}
		if int32(call("gosx_audio_init", 48000, 128, 2)) != 0 {
			t.Fatalf("taps %d: band init failed", taps)
		}
		play := cmd.Command{Op: cmd.OpPlay, Track: 0xff}
		record, _ := cmd.EncodeCommand(play, uint8(decoded.Tracks))
		module.Memory().Write(uint32(call("gosx_audio_cmd_ptr")), record[:])
		call("gosx_audio_cmd_commit", 1)
		native.Push(play)
		out := uint32(call("gosx_audio_out_ptr"))
		var l, r [128]float32
		var peak, worst, nativePeak float64
		for block := 0; block < 400; block++ {
			call("gosx_audio_render", 128)
			native.Render(l[:], r[:])
			for ch, native := range [][128]float32{l, r} {
				for i := 0; i < 128; i++ {
					got, _ := module.Memory().ReadFloat32Le(out + uint32((ch*128+i)*4))
					worst = math.Max(worst, math.Abs(float64(got)-float64(native[i])))
					peak = math.Max(peak, math.Abs(float64(got)))
					nativePeak = math.Max(nativePeak, math.Abs(float64(native[i])))
				}
			}
		}
		if peak == 0 && nativePeak == 0 {
			t.Fatalf("taps %d: the band kernel rendered silence", taps)
		}
		if worst > 1e-6 || tc.strings && worst != 0 {
			t.Fatalf("taps %d: native and band kernel differ by %g (peaks %g and %g)", taps, worst, peak, nativePeak)
		}
		t.Logf("METRIC band kernel parity taps=%d needs=%d image=%d bytes max_difference=%g peak=%.3f strings=%t", taps, len(needs), len(image), worst, peak, tc.strings)
		_ = runtime.Close(ctx)
	}
}
