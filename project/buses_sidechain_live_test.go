package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/notation"
)

func TestGroupBusesSidechainAndLiveSerialControlsCompileAndRoundTrip(t *testing.T) {
	src := `cicada 2
tempo 120

fx room reverb { size = 0.5 mix = 0.2 }
fx bus_eq eq { type = highpass frequency = 60Hz q = 0.7 gain = 0dB }
fx eq1 eq { type = peak frequency = 1000Hz q = 1.5 gain = 3dB }
fx drv1 drive { shape = soft gain = 6dB tone = 8000Hz mix = 0.7 }
fx duck comp { threshold = -24dB ratio = 6 attack = 2ms release = 80ms sidechain = kick }

bus drums {
  level = -2dB
  pan = -0.2
  out = master
  insert = bus_eq
  send room = 0.25 pre
}

track kick acid {
  out = drums
}

track bass acid {
  insert = eq1 -> drv1 -> duck
}

track pad poly_keys {}
track str string_machine {}
track fm fm_bass {}

lfo wobble { rate = 1bar wave = sine }
mod wobble -> eq1.frequency depth = 200Hz
mod wobble -> pad.cutoff depth = 500Hz

pattern p1 acid steps=4 { 1 . 5 . }
pattern p2 notes steps=4 { c3 . g3 . }

scene main {
  kick = p1
  bass = p1
  pad = p2
  str = p2
  fm = p2
  pad.resonance = 0.4
  str.cutoff = 1800Hz
  fm.op2_level = 2.5
  bass.drive_gain = 12dB
}

automate eq1.frequency {
  @1.1.1 400Hz
  @1.3.1 2400Hz linear
}

automate drv1.mix {
  @1.1.1 0.2
  @1.4.1 0.9 linear
}

song { main }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("unexpected notation diagnostic: %+v", d)
		}
	}
	p, ds := FromScore(score)
	if p == nil {
		t.Fatalf("FromScore failed: %+v", ds)
	}
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("unexpected project diagnostic: %+v", d)
		}
	}
	if err := ValidateProject(p); err != nil {
		t.Fatalf("ValidateProject failed: %v", err)
	}
	if !SameParameterPath(p, "bass.eq_frequency", "eq1.frequency") {
		t.Fatal("expected bass.eq_frequency and eq1.frequency to resolve identically")
	}
	if !SameParameterPath(p, "bass.drive_mix", "drv1.mix") {
		t.Fatal("expected bass.drive_mix and drv1.mix to resolve identically")
	}
	rEQ, err := ResolveParameterPath(p, "eq1.frequency")
	if err != nil || rEQ.ID != kernel.ParamTrackEqFrequency || rEQ.Track != 1 {
		t.Fatalf("unexpected eq1.frequency resolution: %+v err=%v", rEQ, err)
	}
	rDrv, err := ResolveParameterPath(p, "drv1.mix")
	if err != nil || rDrv.ID != kernel.ParamTrackDriveMix || rDrv.Track != 1 {
		t.Fatalf("unexpected drv1.mix resolution: %+v err=%v", rDrv, err)
	}

	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine failed: %v", err)
	}
	if len(cfg.GroupBuses) != 1 || cfg.GroupBuses[0].Name != "drums" || !cfg.GroupBuses[0].OutMaster || cfg.GroupBuses[0].GainDB != -2 {
		t.Fatalf("unexpected compiled group buses: %+v", cfg.GroupBuses)
	}
	if cfg.Track[0].GroupBus != 1 {
		t.Fatalf("expected kick GroupBus=1, got %d", cfg.Track[0].GroupBus)
	}
	if len(cfg.Track[1].InsertChain) != 3 || cfg.Track[1].InsertChain[2].SidechainTrack != 1 {
		t.Fatalf("expected bass comp sidechain track 1 (kick), got %+v", cfg.Track[1].InsertChain)
	}

	// JSON round-trip preserves group buses and sidechain cleanly.
	raw, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(decoded); err != nil {
		t.Fatalf("decoded project failed validation: %v", err)
	}
	roundSrc, err := ToSource(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(roundSrc), "bus drums") || !strings.Contains(string(roundSrc), "out = master") {
		t.Fatalf("ToSource lost group bus details:\n%s", string(roundSrc))
	}
}

func TestSidechainCycleRejectedByProject(t *testing.T) {
	src := `cicada 2
fx c1 comp { sidechain = b }
fx c2 comp { sidechain = a }
track a acid { insert = c1 }
track b acid { insert = c2 }
pattern p acid steps=1 { 1 }
scene main { a = p b = p }
song { main }
`
	score, _ := notation.Parse([]byte(src))
	p, _ := FromScore(score)
	if p != nil && ValidateProject(p) == nil {
		t.Fatal("expected sidechain cycle to be rejected")
	}
}
