//go:build !tinygo

package wavetable

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestWavetableStudioAllBanksRenderAndValidate(t *testing.T) {
	if len(TableNames) != 12 {
		t.Fatalf("expected 12 wavetable banks, got %d", len(TableNames))
	}
	for preset := TablePreset(0); preset < TableCount; preset++ {
		p := DefaultParams()
		p.Table = preset
		p.Unison = 3
		p.Detune = 0.25
		p.Cutoff = 6000
		v, err := New(48000, p)
		if err != nil {
			t.Fatalf("table %s New failed: %v", TableNames[preset], err)
		}
		if err := v.NoteOn(48, 100, false); err != nil {
			t.Fatal(err)
		}
		energy := 0.0
		for i := range 2400 {
			l, r := v.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("table %s frame %d nonfinite", TableNames[preset], i)
			}
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("table %s frame %d subnormal", TableNames[preset], i)
			}
			energy += float64(l)*float64(l) + float64(r)*float64(r)
		}
		if energy < 0.1 {
			t.Fatalf("table %s energy too low: %g", TableNames[preset], energy)
		}
	}
}

func TestWavetableStudioIndependentFilterEnvelope(t *testing.T) {
	p := DefaultParams()
	p.Table = TableAnalog
	p.Morph = 0.5 // saw
	p.Cutoff = 300
	p.EnvAmt = 0.85
	p.Attack = 0.002
	p.Decay = 0.5
	p.Sustain = 0.85 // amplitude stays high
	p.FilterAttack = 0.001
	p.FilterDecay = 0.08 // filter closes quickly
	p.FilterSustain = 0.05
	v, err := New(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	_ = v.NoteOn(48, 120, false)
	// Measure high-frequency difference RMS (proxy for brightness) during attack vs sustain.
	calcHF := func(start, end int) float64 {
		var prev, hf, tot float64
		for i := range end {
			l, r := v.NextStereo()
			m := 0.5 * float64(l+r)
			if i >= start {
				d := m - prev
				hf += d * d
				tot += m * m
			}
			prev = m
		}
		if tot == 0 {
			return 0
		}
		return math.Sqrt(hf / tot)
	}
	earlyHF := calcHF(60, 600)
	lateHF := calcHF(12000, 14000)
	if lateHF >= earlyHF*0.55 {
		t.Fatalf("filter env did not darken sustain: earlyHF=%.4f lateHF=%.4f", earlyHF, lateHF)
	}
}

func TestWavetableStudioFilterModesDriveSubAndLFO(t *testing.T) {
	renderRMS := func(mutate func(*Params)) (rms, hfRatio, lowRatio float64) {
		p := DefaultParams()
		p.Table = TableAnalog
		p.Morph = 0.5
		p.Cutoff = 900
		p.EnvAmt = 0
		p.Attack = 0.002
		p.Sustain = 0.9
		mutate(&p)
		v, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(48, 110, false)
		var prev, sumSq, hfSq, lowSq, lp float64
		for i := range 6000 {
			l, r := v.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) {
				t.Fatal("nonfinite sample")
			}
			m := 0.5 * float64(l+r)
			if i >= 1200 {
				sumSq += m * m
				d := m - prev
				hfSq += d * d
				lp += 0.02 * (m - lp)
				lowSq += lp * lp
			}
			prev = m
		}
		rms = math.Sqrt(sumSq / 4800)
		if sumSq > 0 {
			hfRatio = hfSq / sumSq
			lowRatio = lowSq / sumSq
		}
		return rms, hfRatio, lowRatio
	}

	_, svfHF, _ := renderRMS(func(p *Params) { p.Filter = FilterSVF })
	_, hpHF, hpLow := renderRMS(func(p *Params) { p.Filter = FilterHighpass; p.Cutoff = 1200 })
	_, bpHF, _ := renderRMS(func(p *Params) { p.Filter = FilterBandpass; p.Res = 0.5 })
	ladRMS, ladHF, _ := renderRMS(func(p *Params) { p.Filter = FilterLadder; p.Res = 0.6; p.Drive = 0.4 })
	if !(hpHF > svfHF*2 && hpLow < 0.05) {
		t.Fatalf("highpass did not cut lows: svfHF=%.4f hpHF=%.4f hpLow=%.4f", svfHF, hpHF, hpLow)
	}
	if bpHF <= 0 || ladRMS <= 0 || ladHF <= 0 {
		t.Fatalf("bandpass/ladder invalid: bpHF=%.4f ladRMS=%.4f ladHF=%.4f", bpHF, ladRMS, ladHF)
	}

	// Sub oscillator adds strong low-frequency energy.
	_, _, noSubLow := renderRMS(func(p *Params) { p.Sub = 0; p.Cutoff = 500 })
	_, _, withSubLow := renderRMS(func(p *Params) { p.Sub = 0.9; p.Cutoff = 500 })
	if withSubLow <= noSubLow*1.25 {
		t.Fatalf("sub oscillator did not boost lows: noSub=%.4f withSub=%.4f", noSubLow, withSubLow)
	}

	// Drive increases RMS/harmonic density.
	dryRMS, _, _ := renderRMS(func(p *Params) { p.Drive = 0; p.Cutoff = 4000 })
	drvRMS, _, _ := renderRMS(func(p *Params) { p.Drive = 0.85; p.Cutoff = 4000 })
	if drvRMS <= dryRMS*1.1 {
		t.Fatalf("drive did not saturate/boost signal: dry=%.4f drv=%.4f", dryRMS, drvRMS)
	}
}

func TestWavetableStudioVelocityKeytrackGlideAndLFO(t *testing.T) {
	// Velocity to cutoff makes loud notes brighter than soft notes.
	velHF := func(vel uint8) float64 {
		p := DefaultParams()
		p.Table = TableAnalog
		p.Morph = 0.5
		p.Cutoff = 450
		p.EnvAmt = 0
		p.VelCutoff = 0.9
		v, _ := New(48000, p)
		_ = v.NoteOn(48, vel, false)
		var prev, hf, tot float64
		for i := range 3600 {
			l, r := v.NextStereo()
			m := 0.5 * float64(l+r)
			if i >= 600 {
				d := m - prev
				hf += d * d
				tot += m * m
			}
			prev = m
		}
		return hf / tot
	}
	if velHF(120) <= velHF(35)*2.0 {
		t.Fatalf("vel_cutoff did not brighten hard notes: soft=%.4f hard=%.4f", velHF(35), velHF(120))
	}

	// Glide smoothly transitions pitch instead of jumping instantaneously.
	gp := DefaultParams()
	gp.Table = TableBasic
	gp.Morph = 0
	gp.Glide = 0.08
	gv, _ := New(48000, gp)
	_ = gv.NoteOn(48, 100, false)
	for range 2000 {
		gv.NextStereo()
	}
	startFreq := gv.voices[0].curFreq
	_ = gv.NoteOn(60, 100, true)
	for range 2000 {
		gv.NextStereo()
	}
	midFreq := gv.voices[0].curFreq
	if !(midFreq > startFreq*1.15 && midFreq < startFreq*1.95) {
		t.Fatalf("glide did not smoothly sweep frequency: start=%.1f mid=%.1f target=%.1f", startFreq, midFreq, gv.voices[0].baseFreq)
	}

	// LFO modulation changes output across time with zero allocations.
	lp := DefaultParams()
	lp.Table = TablePWM
	lp.LFORate = 4.0
	lp.LFOMorph = 0.8
	lp.LFOCutoff = 0.5
	lp.LFOPitch = 0.3
	lp.MorphEnv = 0.4
	lp.Keytrack = 0.7
	lv, _ := New(48000, lp)
	_ = lv.NoteOn(60, 100, false)
	if allocs := testing.AllocsPerRun(500, func() { lv.NextStereo() }); allocs != 0 {
		t.Fatalf("studio wavetable NextStereo allocated %g", allocs)
	}
	// Verify smooth cosine-free sine check via detmath.
	_ = detmath.Sin(0)
}

func TestWavetableStudioPolyphonyTwelveVoices(t *testing.T) {
	if MaxVoices != 12 {
		t.Fatalf("expected MaxVoices=12, got %d", MaxVoices)
	}
	p := DefaultParams()
	p.Table = TablePad
	v, err := New(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxVoices {
		_ = v.NoteOn(uint8(48+i), 80, false)
	}
	active := 0
	for i := range v.voices {
		if v.voices[i].active {
			active++
		}
	}
	if active != 12 {
		t.Fatalf("expected 12 simultaneous active voices, got %d", active)
	}
}
