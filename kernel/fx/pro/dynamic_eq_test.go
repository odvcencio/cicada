//go:build !tinygo

package pro

import (
	"math"
	"testing"
)

func TestDynamicEQStaticEquivalenceAndModulation(t *testing.T) {
	const rate = 48000
	var staticBands [4]Band
	var dynZeroBands [4]DynamicBand
	staticBands[0] = Band{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1.5, GainDB: 6}
	dynZeroBands[0] = DynamicBand{Band: staticBands[0], DynThreshDB: -24, DynRangeDB: 0}

	staticEQ, err := NewEQ(rate, staticBands)
	if err != nil {
		t.Fatal(err)
	}
	dynZeroEQ, err := NewDynamicEQ(rate, dynZeroBands)
	if err != nil {
		t.Fatal(err)
	}

	leftA := make([]float32, 1024)
	rightA := make([]float32, 1024)
	leftB := make([]float32, 1024)
	rightB := make([]float32, 1024)
	for i := range leftA {
		s := float32(0.4 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
		leftA[i], rightA[i] = staticEQ.Process(s, s)
		leftB[i], rightB[i] = dynZeroEQ.Process(s, s)
		if math.Abs(float64(leftA[i]-leftB[i])) > 1e-6 || math.Abs(float64(rightA[i]-rightB[i])) > 1e-6 {
			t.Fatalf("dyn_range=0 diverged from static EQ at frame %d: static=%g dyn=%g", i, leftA[i], leftB[i])
		}
	}

	// Dynamic cut above threshold reduces loud 1 kHz tone.
	var cutBands [4]DynamicBand
	cutBands[0] = DynamicBand{
		Band:        Band{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1.2, GainDB: 0},
		DynThreshDB: -30,
		DynRangeDB:  -12,
	}
	cutEQ, err := NewDynamicEQ(rate, cutBands)
	if err != nil {
		t.Fatal(err)
	}
	loudL := make([]float32, 2048)
	loudR := make([]float32, 2048)
	for i := range loudL {
		s := float32(0.6 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
		loudL[i], loudR[i] = cutEQ.Process(s, s)
	}
	var tailRMS float64
	for _, s := range loudL[1024:] {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			t.Fatal("non-finite dynamic EQ output")
		}
		tailRMS += float64(s) * float64(s)
	}
	tailRMS = math.Sqrt(tailRMS / 1024)
	inRMS := 0.6 / math.Sqrt2
	if tailRMS >= inRMS*0.6 {
		t.Fatalf("expected dynamic cut to attenuate loud 1kHz signal: inRMS=%g outRMS=%g", inRMS, tailRMS)
	}

	// External sidechain ducks band even when main input is quiet.
	cutEQ.Reset()
	mainL := make([]float32, 2048)
	mainR := make([]float32, 2048)
	keyL := make([]float32, 2048)
	keyR := make([]float32, 2048)
	for i := range mainL {
		m := float32(0.01 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
		k := float32(0.6 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
		mainL[i], mainR[i] = cutEQ.ProcessSidechain(m, m, k, k)
		keyL[i], keyR[i] = k, k
	}
	var scTailRMS float64
	for _, s := range mainL[1024:] {
		scTailRMS += float64(s) * float64(s)
	}
	scTailRMS = math.Sqrt(scTailRMS / 1024)
	if scTailRMS >= (0.01/math.Sqrt2)*0.6 {
		t.Fatalf("expected sidechain dynamic EQ to attenuate main signal: outRMS=%g", scTailRMS)
	}

	if allocs := testing.AllocsPerRun(5, func() {
		for i := 0; i < 256; i++ {
			_, _ = cutEQ.ProcessSidechain(mainL[i], mainR[i], keyL[i], keyR[i])
		}
	}); allocs != 0 {
		t.Fatalf("ProcessSidechain allocs = %v, want 0", allocs)
	}

	// Dynamic range on highpass/lowpass is rejected.
	if _, err := NewDynamicEQ(rate, [4]DynamicBand{{Band: Band{Enabled: true, Type: Highpass, FrequencyHz: 100, Q: 0.707}, DynThreshDB: -24, DynRangeDB: -6}}); err == nil {
		t.Fatal("expected dynamic range on highpass to fail")
	}
}
