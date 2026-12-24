package scoreaudition

import "testing"

func TestPitchSpectrumPeaksReusesScratch(t *testing.T) {
	mono := synth(testRate, 0.25, tone{hz: 440, db: 0}, tone{hz: 880, db: -12})
	plans := &spectrumPlans{}
	var scratch pitchScratch
	want := append([]specPeak(nil), spectrumPeaks(plans, mono, 0, len(mono), testRate, pitchLowHz, pitchHighHz, pitchKeepDB, &scratch)...)
	if len(want) == 0 {
		t.Fatal("test signal produced no peaks")
	}

	allocs := testing.AllocsPerRun(100, func() {
		got := spectrumPeaks(plans, mono, 0, len(mono), testRate, pitchLowHz, pitchHighHz, pitchKeepDB, &scratch)
		if len(got) != len(want) {
			t.Fatal("reused scratch changed the number of spectrum peaks")
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatal("reused scratch changed the spectrum peaks")
			}
		}
	})
	if allocs != 0 {
		t.Errorf("warmed spectrum analysis allocated %.2f objects per call, want 0", allocs)
	}
}

func TestStereoPitchViewMatchesMono(t *testing.T) {
	left := synth(testRate, 0.25, tone{hz: 440, db: 0}, tone{hz: 880, db: -12})
	right := synth(testRate, 0.25, tone{hz: 440, db: -6}, tone{hz: 660, db: -18})
	stem := stereo{L: left, R: right}
	mono := make([]float32, stem.Len())
	for i := range mono {
		mono[i] = (left[i] + right[i]) / 2
	}
	var scratchA, scratchB pitchScratch
	plans := &spectrumPlans{}
	want := spectrumPeaks(plans, mono, 100, len(mono)-100, testRate, pitchLowHz, pitchHighHz, pitchKeepDB, &scratchA)
	got := spectrumPeaksFrom(plans, nil, stem, 100, len(mono)-100, testRate, pitchLowHz, pitchHighHz, pitchKeepDB, &scratchB)
	if len(got) != len(want) {
		t.Fatalf("peaks: %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("peak %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}
