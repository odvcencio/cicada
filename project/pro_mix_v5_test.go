package project

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/fx/convolution"
	"m31labs.dev/cicada/notation"
)

func mustParseProject(t *testing.T, src string) *Project {
	t.Helper()
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v\nsource:\n%s", d, src)
		}
	}
	p, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("fromScore error: %+v\nsource:\n%s", d, src)
		}
	}
	return p
}

func TestSubmixBusDAGAndCycleRejection(t *testing.T) {
	// Reversed declaration order: drum_bus declared before kick_bus.
	validSrc := `cicada 2
tempo 120
bus drum_bus { out = master level = -2dB }
bus kick_bus { out = drum_bus level = -1dB }
track kick acid { out = kick_bus }
pattern p { c2 . }
scene main { kick = p }
song { main }
`
	p := mustParseProject(t, validSrc)
	if err := ValidateProject(p); err != nil {
		t.Fatalf("ValidateProject failed: %v", err)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine failed: %v", err)
	}
	if len(cfg.GroupBuses) != 2 {
		t.Fatalf("got %d group buses, want 2", len(cfg.GroupBuses))
	}
	if cfg.GroupBuses[0].OutGroupBus != 0 || !cfg.GroupBuses[0].OutMaster {
		t.Fatalf("unexpected drum_bus config: %+v", cfg.GroupBuses[0])
	}
	if cfg.GroupBuses[1].OutGroupBus != 1 || !cfg.GroupBuses[1].OutMaster {
		t.Fatalf("unexpected kick_bus config: %+v", cfg.GroupBuses[1])
	}

	// Cycle detection returns CICADA-ROUTE.
	cycleSrc := `cicada 2
tempo 120
bus a { out = b }
bus b { out = a }
track kick acid { out = a }
pattern p { c2 . }
scene main { kick = p }
song { main }
`
	score, ds := notation.Parse([]byte(cycleSrc))
	foundRoute := false
	for _, d := range ds {
		if d.Code == "CICADA-ROUTE" {
			foundRoute = true
		}
	}
	if !foundRoute {
		t.Fatalf("expected notation CICADA-ROUTE for bus cycle, got %+v", ds)
	}
	cp, _ := FromScore(score)
	if cp != nil {
		if err := ValidateProject(cp); err == nil || !strings.Contains(err.Error(), "CICADA-ROUTE") {
			t.Fatalf("expected ValidateProject CICADA-ROUTE for bus cycle, got %v", err)
		}
	}
}

func TestProceduralConvolutionPresetsMaster(t *testing.T) {
	for _, preset := range convolution.PresetNames() {
		t.Run(preset, func(t *testing.T) {
			src := "cicada 2\ntempo 120\nfx space convolution { preset = " + preset + " mix = 0.3 }\ntrack lead acid {}\nmaster { insert = space }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
			p := mustParseProject(t, src)
			if err := ValidateProject(p); err != nil {
				t.Fatalf("ValidateProject(%s): %v", preset, err)
			}
			prep, err := PrepareMaster(p, 48_000)
			if err != nil {
				t.Fatalf("PrepareMaster(%s): %v", preset, err)
			}
			bufL := make([]float32, 256)
			bufR := make([]float32, 256)
			bufL[0], bufR[0] = 0.5, 0.5
			for i := range bufL {
				bufL[i], bufR[i] = prep.Process(bufL[i], bufR[i])
			}
			var tail float64
			for _, s := range bufL[16:] {
				if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
					t.Fatalf("non-finite output on %s", preset)
				}
				tail += math.Abs(float64(s))
			}
			if tail <= 0 {
				t.Fatalf("expected wet convolution tail on %s", preset)
			}
		})
	}

	// Mutual exclusivity of asset and preset.
	both := "cicada 2\nasset ir \"ir.wav\" { sha256 = \"" + strings.Repeat("0", 64) + "\" format = wav frames = 64 rate = 48000Hz channels = 1 }\nfx space convolution { asset = ir preset = hall }\ntrack lead acid {}\nmaster { insert = space }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
	_, ds := notation.Parse([]byte(both))
	hasErr := false
	for _, d := range ds {
		if d.Severity == "error" {
			hasErr = true
		}
	}
	if !hasErr {
		t.Fatal("expected notation error when convolution specifies both asset and preset")
	}
}

func TestDynamicEQTrackBusMasterAndSidechainValidation(t *testing.T) {
	// Track + Bus dynamic EQ with sidechain.
	valid := `cicada 2
tempo 120
fx deq eq { type = peak frequency = 120Hz q = 1.5 gain = 0dB dyn_thresh = -24dB dyn_range = -6dB band2_type = peak band2_frequency = 2500Hz band2_q = 2 band2_dyn_thresh = -20dB band2_dyn_range = 3dB sidechain = kick }
fx mdeq eq { type = peak frequency = 100Hz q = 1 gain = 0dB dyn_thresh = -18dB dyn_range = -3dB }
bus bass_bus { out = master insert = deq }
track kick acid {}
track bass acid { out = bass_bus }
master { insert = mdeq }
pattern p { c2 . }
scene main { kick = p bass = p }
song { main }
`
	p := mustParseProject(t, valid)
	if err := ValidateProject(p); err != nil {
		t.Fatalf("ValidateProject failed: %v", err)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine failed: %v", err)
	}
	if len(cfg.GroupBuses) != 1 || len(cfg.GroupBuses[0].InsertChain) != 1 || cfg.GroupBuses[0].InsertChain[0].DynamicEQ == nil {
		t.Fatalf("expected compiled DynamicEQ on bass_bus")
	}
	if _, err := PrepareMaster(p, 48_000); err != nil {
		t.Fatalf("PrepareMaster dynamic EQ failed: %v", err)
	}

	// Master EQ cannot take sidechain.
	masterSC := `cicada 2
fx mdeq eq { dyn_thresh = -18dB dyn_range = -3dB sidechain = kick }
track kick acid {}
master { insert = mdeq }
pattern p { c2 . }
scene main { kick = p }
song { main }
`
	scoreMaster, dsMaster := notation.Parse([]byte(masterSC))
	for _, d := range dsMaster {
		if d.Severity == "error" {
			t.Fatalf("unexpected parse error: %+v", d)
		}
	}
	pMaster, dsMaster := FromScore(scoreMaster)
	gotMasterErr := false
	for _, d := range dsMaster {
		if d.Severity == "error" && strings.Contains(d.Message, "master EQ") {
			gotMasterErr = true
		}
	}
	if !gotMasterErr && (pMaster == nil || ValidateProject(pMaster) == nil) {
		t.Fatal("expected master dynamic EQ with sidechain to fail validation")
	}

	// Sidechain cycle across track dynamic EQ returns CICADA-ROUTE.
	cycle := `cicada 2
fx ea eq { dyn_thresh = -24dB dyn_range = -6dB sidechain = b }
fx eb eq { dyn_thresh = -24dB dyn_range = -6dB sidechain = a }
track a acid { insert = ea }
track b acid { insert = eb }
pattern p { c2 . }
scene main { a = p b = p }
song { main }
`
	scoreCycle, dsCycle := notation.Parse([]byte(cycle))
	for _, d := range dsCycle {
		if d.Severity == "error" {
			t.Fatalf("unexpected parse error: %+v", d)
		}
	}
	pCycle, dsCycle := FromScore(scoreCycle)
	gotCycleErr := false
	for _, d := range dsCycle {
		if d.Severity == "error" && strings.Contains(d.Message, "sidechain cycle") {
			gotCycleErr = true
		}
	}
	if !gotCycleErr && (pCycle == nil || ValidateProject(pCycle) == nil) {
		t.Fatal("expected sidechain cycle error for dynamic EQ cycle")
	}
}
