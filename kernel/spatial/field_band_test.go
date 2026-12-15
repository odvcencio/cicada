//go:build !tinygo

package spatial

import (
	"math"
	"testing"
)

const fieldTestRate = 48000

func renderImpulse(b *FieldBus, frames int) (outL, outR []float32) {
	outL = make([]float32, frames)
	outR = make([]float32, frames)
	for n := 0; n < frames; n++ {
		var in float32
		if n == 0 {
			in = 1
		}
		outL[n], outR[n] = b.ProcessSample(in, in)
	}
	return outL, outR
}

func windowEnergy(samples []float32, start, end int) float64 {
	var e float64
	for i := start; i < end && i < len(samples); i++ {
		e += float64(samples[i]) * float64(samples[i])
	}
	return e
}

// peakNear returns the index of the largest |sample| in [target-window, target+window].
func peakNear(samples []float32, target, window int) int {
	best, bestVal := target, -1.0
	for i := target - window; i <= target+window; i++ {
		if i < 0 || i >= len(samples) {
			continue
		}
		if v := math.Abs(float64(samples[i])); v > bestVal {
			bestVal, best = v, i
		}
	}
	return best
}

func TestFieldBusDirectFrameCrisp(t *testing.T) {
	for _, view := range []FieldView{FieldViewNearStand, FieldViewField} {
		cfg := DefaultFieldConfig(view)
		cfg.DistanceMeters = 1 // unity distance gain, highest air cutoff
		bus := NewFieldBus(fieldTestRate, cfg)
		outL, outR := renderImpulse(bus, fieldTestRate/10)
		// Zero predelay: frame 0 is the direct peak, within 1 dB of the dry
		// impulse at 1 m (only the 20 kHz one-pole air rolloff trims it).
		if outL[0] <= 0 {
			t.Fatalf("view %v: frame 0 = %g, want positive direct peak", view, outL[0])
		}
		if db := 20 * math.Log10(float64(outL[0])); db < -1 || db > 0.1 {
			t.Fatalf("view %v: frame 0 = %g (%.2f dB rel dry), want within 1 dB", view, outL[0], db)
		}
		if outL[0] != outR[0] {
			t.Fatalf("view %v: L/R frame 0 differ: %g vs %g", view, outL[0], outR[0])
		}
		for n := 1; n < 1000; n++ {
			if outL[n] >= outL[0] {
				t.Fatalf("view %v: sample %d (%g) rivals direct frame 0 (%g): smeared transient", view, n, outL[n], outL[0])
			}
		}
	}
}

func TestFieldBusEarlyTapTiming(t *testing.T) {
	for _, view := range []FieldView{FieldViewNearStand, FieldViewField} {
		cfg := DefaultFieldConfig(view)
		cfg.DistanceMeters = 1
		bus := NewFieldBus(fieldTestRate, cfg)
		outL, outR := renderImpulse(bus, fieldTestRate/5)
		search := int(0.005 * fieldTestRate) // sift ±5 ms, require the peak within ±2 ms
		tol := int(0.002 * fieldTestRate)
		for i := 0; i < FieldEarlyTapCount; i++ {
			idxL := int(FieldEarlyTapMsL[i] * 0.001 * fieldTestRate)
			peakL := peakNear(outL, idxL, search)
			if d := peakL - idxL; d < -tol || d > tol {
				t.Fatalf("view %v tap L%d at %d: peak at %d (%d frames off, %.2f ms)",
					view, i, idxL, peakL, d, float64(d)/fieldTestRate*1000)
			}
			if outL[peakL] <= 0 {
				t.Fatalf("view %v tap L%d: peak %g not positive (mono-unsafe)", view, i, outL[peakL])
			}
			idxR := int(FieldEarlyTapMsR[i] * 0.001 * fieldTestRate)
			peakR := peakNear(outR, idxR, search)
			if d := peakR - idxR; d < -tol || d > tol {
				t.Fatalf("view %v tap R%d at %d: peak at %d (%d frames off, %.2f ms)",
					view, i, idxR, peakR, d, float64(d)/fieldTestRate*1000)
			}
			if outR[peakR] <= 0 {
				t.Fatalf("view %v tap R%d: peak %g not positive (mono-unsafe)", view, i, outR[peakR])
			}
			if FieldEarlyTapMsL[i] < 35 || FieldEarlyTapMsL[i] > 110 || FieldEarlyTapMsR[i] < 35 || FieldEarlyTapMsR[i] > 110 {
				t.Fatalf("view %v tap %d outside 35-110 ms: L=%g R=%g", view, i, FieldEarlyTapMsL[i], FieldEarlyTapMsR[i])
			}
		}
	}
}

func airAlphaFor(distance float64) float64 {
	d := math.Max(1, distance)
	cutoff := math.Max(700, 20000/(1+0.45*(d-1)))
	return 1 - math.Exp(-2*math.Pi*cutoff/fieldTestRate)
}

func TestFieldBusReturnLevelsWithin1dB(t *testing.T) {
	start := int(0.035 * fieldTestRate)
	end := int(0.300 * fieldTestRate)
	returnEnergy := func(cfg FieldConfig) float64 {
		bus := NewFieldBus(fieldTestRate, cfg)
		outL, outR := renderImpulse(bus, end)
		return windowEnergy(outL, start, end) + windowEnergy(outR, start, end)
	}

	// StandReturnGain doubling must raise the summed returns by 6.02 dB.
	base := DefaultFieldConfig(FieldViewNearStand)
	base.DistanceMeters = 5
	base.StandReturnGain = 0.25
	louder := base
	louder.StandReturnGain = 0.5
	ratioDB := 10 * math.Log10(returnEnergy(louder)/returnEnergy(base))
	if math.Abs(ratioDB-6.0206) > 1 {
		t.Fatalf("stand gain doubling: summed returns %+.2f dB, want +6.02 dB ±1", ratioDB)
	}

	// Distance 5 m -> 10 m: the first tap peak scales exactly with the
	// wet feed peak, distGain*airAlpha, so its level follows that ratio.
	far := base
	far.DistanceMeters = 10
	firstTapPeak := func(cfg FieldConfig) float64 {
		bus := NewFieldBus(fieldTestRate, cfg)
		outL, _ := renderImpulse(bus, int(0.04*fieldTestRate))
		idx := int(FieldEarlyTapMsL[0] * 0.001 * fieldTestRate)
		return float64(outL[peakNear(outL, idx, 2)])
	}
	feedPeak := func(d float64) float64 { return airAlphaFor(d) / math.Max(1, d) }
	wantDB := 20 * math.Log10(feedPeak(10)/feedPeak(5))
	gotDB := 20 * math.Log10(firstTapPeak(far)/firstTapPeak(base))
	if math.Abs(gotDB-wantDB) > 1 {
		t.Fatalf("distance 5->10 m: first tap %+.2f dB, want %+.2f dB ±1", gotDB, wantDB)
	}
}

func TestFieldBusAirRolloffWithin1dB(t *testing.T) {
	// With the returns nearly muted, a sustained sine measures the direct
	// air path: distGain * |one-pole(f)|. Compare against theory to 1 dB,
	// and require the distant Field view to be far darker at HF than Near.
	steadyRMS := func(cfg FieldConfig, freq float64) float64 {
		bus := NewFieldBus(fieldTestRate, cfg)
		frames := fieldTestRate / 2
		var sum float64
		count := 0
		for n := 0; n < frames; n++ {
			s := float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			out, _ := bus.ProcessSample(s, s)
			if n >= frames-fieldTestRate/10 {
				sum += float64(out) * float64(out)
				count++
			}
		}
		return math.Sqrt(sum / float64(count))
	}
	theory := func(distance, freq float64) float64 {
		a := airAlphaFor(distance)
		omega := 2 * math.Pi * freq / fieldTestRate
		mag := a / math.Sqrt(1+(1-a)*(1-a)-2*(1-a)*math.Cos(omega))
		return (1 / math.Max(1, distance)) * mag / math.Sqrt2
	}
	near := DefaultFieldConfig(FieldViewNearStand)
	near.DistanceMeters = 2
	near.StandReturnGain = 0.001
	field := DefaultFieldConfig(FieldViewField)
	field.DistanceMeters = 25
	field.StandReturnGain = 0.001

	for _, freq := range []float64{500, 8000} {
		for _, tc := range []struct {
			name string
			cfg  FieldConfig
			dist float64
		}{{"near", near, 2}, {"field", field, 25}} {
			got := steadyRMS(tc.cfg, freq)
			want := theory(tc.dist, freq)
			if db := 20 * math.Log10(got/want); math.Abs(db) > 1 {
				t.Fatalf("%s %.0f Hz: RMS %g vs theory %g (%+.2f dB), want within 1 dB", tc.name, freq, got, want, db)
			}
		}
	}
	nearHF := steadyRMS(near, 8000) / steadyRMS(near, 500)
	fieldHF := steadyRMS(field, 8000) / steadyRMS(field, 500)
	if nearHF < 2*fieldHF {
		t.Fatalf("HF/LF: near %g not at least 2x field %g (near-stand must be brighter)", nearHF, fieldHF)
	}
}

func TestFieldBusMonoFoldAndWidth(t *testing.T) {
	cfg := DefaultFieldConfig(FieldViewNearStand)
	cfg.DistanceMeters = 2
	bus := NewFieldBus(fieldTestRate, cfg)
	frames := fieldTestRate / 4
	outL, outR := renderImpulse(bus, frames)
	mono := make([]float32, frames)
	for i := range mono {
		mono[i] = outL[i] + outR[i]
	}
	start, end := int(0.035*fieldTestRate), frames
	eMono := windowEnergy(mono, start, end)
	eLR := windowEnergy(outL, start, end) + windowEnergy(outR, start, end)
	// Positive asymmetric taps fold down constructively: the mono sum keeps
	// essentially all return energy (no destructive cancellation).
	if eMono < 0.8*eLR {
		t.Fatalf("mono fold energy %g vs L+R energy %g: destructive cancellation", eMono, eLR)
	}
	for i := 0; i < FieldEarlyTapCount; i++ {
		idx := int(FieldEarlyTapMsL[i] * 0.001 * fieldTestRate)
		peak := peakNear(mono, idx, int(0.002*fieldTestRate))
		if mono[peak] <= 0 {
			t.Fatalf("mono tap L%d: peak %g not positive", i, mono[peak])
		}
	}

	// Width scales the wet side signal: 0.25 vs 1.0 quarters the side energy
	// amplitude (-12.04 dB), leaving mono untouched.
	sideEnergy := func(width float64) float64 {
		c := cfg
		c.Width = width
		b := NewFieldBus(fieldTestRate, c)
		l, r := renderImpulse(b, frames)
		var e float64
		for i := start; i < end; i++ {
			side := float64(l[i]-r[i]) * 0.5
			e += side * side
		}
		return e
	}
	ratioDB := 10 * math.Log10(sideEnergy(0.25)/sideEnergy(1))
	if math.Abs(ratioDB+12.0412) > 1 {
		t.Fatalf("width 0.25 vs 1: side energy %+.2f dB, want -12.04 dB ±1", ratioDB)
	}
}

func TestFieldBusLateFieldDecayAndDamping(t *testing.T) {
	tailEnergy := func(cfg FieldConfig, startMs, endMs int) float64 {
		bus := NewFieldBus(fieldTestRate, cfg)
		end := int(float64(endMs) * 0.001 * fieldTestRate)
		outL, outR := renderImpulse(bus, end)
		s := int(float64(startMs) * 0.001 * fieldTestRate)
		return windowEnergy(outL, s, end) + windowEnergy(outR, s, end)
	}
	base := DefaultFieldConfig(FieldViewField)
	base.DistanceMeters = 5

	longDecay := base
	longDecay.LateDecaySec = 1.6
	shortDecay := base
	shortDecay.LateDecaySec = 0.7
	longE := tailEnergy(longDecay, 400, 900)
	shortE := tailEnergy(shortDecay, 400, 900)
	if longE < 2*shortE {
		t.Fatalf("late tail 400-900 ms: decay 1.6s energy %g not >= 2x decay 0.7s %g", longE, shortE)
	}
	if got := NewFieldBus(fieldTestRate, FieldConfig{LateDecaySec: 5}).Config().LateDecaySec; got != 1.6 {
		t.Fatalf("LateDecaySec 5 clamped to %g, want 1.6", got)
	}
	if got := NewFieldBus(fieldTestRate, FieldConfig{LateDecaySec: 0.1}).Config().LateDecaySec; got != 0.7 {
		t.Fatalf("LateDecaySec 0.1 clamped to %g, want 0.7", got)
	}

	hfRatio := func(dampHz float64) float64 {
		c := base
		c.LateDampHz = dampHz
		bus := NewFieldBus(fieldTestRate, c)
		outL, _ := renderImpulse(bus, fieldTestRate/2)
		s, e := int(0.2*fieldTestRate), int(0.4*fieldTestRate)
		var diff, power float64
		for i := s + 1; i < e; i++ {
			d := float64(outL[i] - outL[i-1])
			diff += d * d
			power += float64(outL[i]) * float64(outL[i])
		}
		if power == 0 {
			t.Fatalf("damp %g: silent late field", dampHz)
		}
		return diff / power
	}
	if dark, bright := hfRatio(500), hfRatio(12000); dark >= bright {
		t.Fatalf("late damping: 500 Hz HF ratio %g not below 12000 Hz %g", dark, bright)
	}
}

func TestFieldBusZeroAllocAndReset(t *testing.T) {
	bus := NewFieldBus(fieldTestRate, DefaultFieldConfig(FieldViewField))
	// Warm up, then prove the per-sample path allocates nothing.
	bus.ProcessSample(0.5, -0.5)
	if allocs := testing.AllocsPerRun(100, func() {
		bus.ProcessSample(0.25, -0.25)
	}); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() {
		bus.SetConfig(DefaultFieldConfig(FieldViewNearStand))
	}); allocs != 0 {
		t.Fatalf("SetConfig allocs = %v, want 0", allocs)
	}
	bus.Reset()
	out, _ := bus.ProcessSample(0, 0)
	if out != 0 {
		t.Fatalf("after Reset, silent input gave %g", out)
	}
	// A zero-value bus is a safe dry passthrough.
	var zero FieldBus
	if l, r := zero.ProcessSample(0.3, -0.2); l != 0.3 || r != -0.2 {
		t.Fatalf("zero FieldBus = (%g,%g), want dry passthrough", l, r)
	}
	zero.Reset()
}

func mustSectionStage(t *testing.T, seats [RankGroupCount]SeatConfig, busCfg FieldConfig, driveLatency int) *SectionStage {
	t.Helper()
	stage, err := NewSectionStage(fieldTestRate, seats, busCfg, driveLatency)
	if err != nil {
		t.Fatalf("NewSectionStage: %v", err)
	}
	return stage
}

func sectionTestSeats() [RankGroupCount]SeatConfig {
	return [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 1, Pan: -0.6, BellAngleDeg: 20, EarlyGain: 1},
		{Group: RankInner, DistanceMeters: 2, Pan: -0.2, BellAngleDeg: 35, EarlyGain: 1},
		{Group: RankLow, DistanceMeters: 3, Pan: 0.3, BellAngleDeg: 45, EarlyGain: 1},
		{Group: RankBattery, DistanceMeters: 4, Pan: 0.6, BellAngleDeg: 60, EarlyGain: 1},
	}
}

func sectionTestBusCfg() FieldConfig {
	cfg := DefaultFieldConfig(FieldViewNearStand)
	cfg.DistanceMeters = 1
	return cfg
}

// renderSectionImpulse feeds a single-sample impulse to one rank. mode 0=L
// only, 1=R only, 2=mono (both channels).
func renderSectionImpulse(stage *SectionStage, group RankGroup, mode, frames int) (outL, outR []float32) {
	outL = make([]float32, frames)
	outR = make([]float32, frames)
	for n := 0; n < frames; n++ {
		var in [RankGroupCount][2]float32
		if n == 0 {
			if mode == 0 || mode == 2 {
				in[group][0] = 1
			}
			if mode == 1 || mode == 2 {
				in[group][1] = 1
			}
		}
		outL[n], outR[n] = stage.ProcessRanks(in)
	}
	return outL, outR
}

func expectedSectionDelayFrames(driveLatency int, distance, minDistance float64) int {
	relMs := (distance - minDistance) / 343.0 * 1000
	if relMs < 0 {
		relMs = 0
	}
	if relMs > 10 {
		relMs = 10
	}
	return driveLatency + int(relMs*0.001*fieldTestRate+0.5)
}

func TestSectionStageArrivalFramesAndEnergyWindows(t *testing.T) {
	const driveLatency = 37
	seats := sectionTestSeats()
	stage := mustSectionStage(t, seats, sectionTestBusCfg(), driveLatency)
	frames := fieldTestRate / 4
	for g := RankGroup(0); g < RankGroupCount; g++ {
		want := expectedSectionDelayFrames(driveLatency, seats[g].DistanceMeters, 1)
		if got := stage.DelayFrames(g); got != want {
			t.Fatalf("rank %v: DelayFrames = %d, want %d", g, got, want)
		}
		for mode := 0; mode < 3; mode++ {
			stage.Reset()
			outL, outR := renderSectionImpulse(stage, g, mode, frames)
			// Nothing may arrive before the exact arrival frame.
			for n := 0; n < want; n++ {
				if outL[n] != 0 || outR[n] != 0 {
					t.Fatalf("rank %v mode %d: pre-arrival sample %d = (%g,%g), want silence", g, mode, n, outL[n], outR[n])
				}
			}
			check := func(name string, samples []float32) {
				peak := peakNear(samples, want, 2)
				if d := peak - want; d < -1 || d > 1 {
					t.Fatalf("rank %v mode %d %s: peak at %d, want arrival %d ±1", g, mode, name, peak, want)
				}
				if samples[peak] <= 0 {
					t.Fatalf("rank %v mode %d %s: arrival peak %g not positive", g, mode, name, samples[peak])
				}
			}
			switch mode {
			case 0:
				check("L", outL)
			case 1:
				check("R", outR)
			default:
				check("L", outL)
				check("R", outR)
			}
			// Ground/row taps: measurable energy 4-22 ms after arrival.
			earlyStart := want + int(0.004*fieldTestRate)
			earlyEnd := want + int(0.022*fieldTestRate)
			earlyE := windowEnergy(outL, earlyStart, earlyEnd) + windowEnergy(outR, earlyStart, earlyEnd)
			if earlyE <= 1e-7 {
				t.Fatalf("rank %v mode %d: early-tap energy 4-22ms = %g, want measurable", g, mode, earlyE)
			}
			// Stand returns: measurable energy 35-110 ms after arrival.
			standStart := want + int(0.035*fieldTestRate)
			standEnd := want + int(0.115*fieldTestRate)
			standE := windowEnergy(outL, standStart, standEnd) + windowEnergy(outR, standStart, standEnd)
			if standE <= 1e-7 {
				t.Fatalf("rank %v mode %d: stand-return energy 35-110ms = %g, want measurable", g, mode, standE)
			}
		}
	}
}

func TestSectionStageMonoFoldLowAndMid(t *testing.T) {
	seats := sectionTestSeats()
	for g := range seats {
		seats[g].Pan = 0
		seats[g].HighShelfDB = 0
	}
	seats[RankLead].DistanceMeters = 1
	for g := RankGroup(1); g < RankGroupCount; g++ {
		seats[g].ExplicitMute = true
	}
	foldLossDB := func(freq float64) (lossDB, lrDiffDB float64) {
		stage := mustSectionStage(t, seats, sectionTestBusCfg(), 0)
		frames := fieldTestRate / 2
		settle := frames - fieldTestRate/5
		var eMono, eL, eR float64
		for n := 0; n < frames; n++ {
			s := float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			var in [RankGroupCount][2]float32
			in[RankLead] = [2]float32{s, s}
			l, r := stage.ProcessRanks(in)
			if n >= settle {
				m := float64(l+r) * 0.5
				eMono += m * m
				eL += float64(l) * float64(l)
				eR += float64(r) * float64(r)
			}
		}
		eStereo := (eL + eR) * 0.5
		lossDB = -10 * math.Log10(eMono/eStereo)
		lrDiffDB = math.Abs(20 * math.Log10(math.Sqrt(eL/eR)))
		return lossDB, lrDiffDB
	}
	if loss, lr := foldLossDB(80); loss > 1.0 {
		t.Fatalf("80 Hz mono-fold loss %.2f dB, want <= 1.0 dB (L/R diff %.2f dB)", loss, lr)
	} else if lr > 1.0 {
		t.Fatalf("80 Hz L/R RMS diff %.2f dB, want < 1.0 dB (low fundamentals centred)", lr)
	}
	if loss, _ := foldLossDB(700); loss > 2.0 {
		t.Fatalf("700 Hz mono-fold loss %.2f dB, want <= 2.0 dB", loss)
	}
}

func TestSectionStageExplicitMuteZeroAllocAndReset(t *testing.T) {
	seats := sectionTestSeats()
	seats[RankLead].ExplicitMute = true
	stage := mustSectionStage(t, seats, sectionTestBusCfg(), 13)
	outL, outR := renderSectionImpulse(stage, RankLead, 2, fieldTestRate/5)
	for n := range outL {
		if outL[n] != 0 || outR[n] != 0 {
			t.Fatalf("explicitly muted lead: sample %d = (%g,%g), want silence", n, outL[n], outR[n])
		}
	}
	stage.Reset()
	outL, outR = renderSectionImpulse(stage, RankInner, 2, fieldTestRate/5)
	if windowEnergy(outL, 0, len(outL))+windowEnergy(outR, 0, len(outR)) <= 0 {
		t.Fatalf("unmuted inner rank produced silence")
	}
	// The nearest unmuted rank (inner, 2 m after muting lead) has zero
	// relative delay; the muted lead is excluded from the minimum.
	if got, want := stage.DelayFrames(RankInner), 13; got != want {
		t.Fatalf("DelayFrames(inner) = %d, want %d (drive only)", got, want)
	}

	// Constructor validation.
	if _, err := NewSectionStage(0, seats, sectionTestBusCfg(), 0); err == nil {
		t.Fatalf("sample rate 0: want error")
	}
	if _, err := NewSectionStage(fieldTestRate, seats, sectionTestBusCfg(), -1); err == nil {
		t.Fatalf("negative drive latency: want error")
	}
	bad := seats
	bad[0].Group = RankGroup(9)
	if _, err := NewSectionStage(fieldTestRate, bad, sectionTestBusCfg(), 0); err == nil {
		t.Fatalf("out-of-range seat group: want error")
	}

	// Zero-valued seats are usable defaults, not mutes.
	var zeroSeats [RankGroupCount]SeatConfig
	zeroStage := mustSectionStage(t, zeroSeats, sectionTestBusCfg(), 5)
	if got := zeroStage.DelayFrames(RankLead); got != 5 {
		t.Fatalf("zero-seat lead DelayFrames = %d, want 5", got)
	}
	if got := zeroStage.DelayFrames(RankBattery); got <= 5 {
		t.Fatalf("zero-seat battery DelayFrames = %d, want > 5", got)
	}

	// Block rendering must match frame-by-frame rendering exactly.
	frameCount := 4096
	stage.Reset()
	var blkIn [RankGroupCount][2][]float32
	for g := range blkIn {
		blkIn[g][0] = make([]float32, frameCount)
		blkIn[g][1] = make([]float32, frameCount)
	}
	blkIn[RankLow][0][0] = 1
	blkIn[RankLow][1][0] = 1
	blkL := make([]float32, frameCount)
	blkR := make([]float32, frameCount)
	freshA := mustSectionStage(t, sectionTestSeats(), sectionTestBusCfg(), 29)
	freshB := mustSectionStage(t, sectionTestSeats(), sectionTestBusCfg(), 29)
	bL := make([]float32, frameCount)
	bR := make([]float32, frameCount)
	freshB.ProcessRanksBlock(blkIn, bL, bR)
	for n := 0; n < frameCount; n++ {
		var in [RankGroupCount][2]float32
		in[RankLow][0] = blkIn[RankLow][0][n]
		in[RankLow][1] = blkIn[RankLow][1][n]
		l, r := freshA.ProcessRanks(in)
		if l != bL[n] || r != bR[n] {
			t.Fatalf("block vs frame at %d: (%g,%g) vs (%g,%g)", n, l, r, bL[n], bR[n])
		}
	}

	// Zero allocations on every hot path.
	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanksBlock(blkIn, blkL, blkR) }); allocs != 0 {
		t.Fatalf("ProcessRanksBlock allocs = %v, want 0", allocs)
	}
	leadSeat := sectionTestSeats()[RankLead]
	if allocs := testing.AllocsPerRun(10, func() { stage.SetSeat(RankLead, leadSeat) }); allocs != 0 {
		t.Fatalf("SetSeat allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { stage.SetFieldConfig(sectionTestBusCfg()) }); allocs != 0 {
		t.Fatalf("SetFieldConfig allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { stage.Reset() }); allocs != 0 {
		t.Fatalf("Reset allocs = %v, want 0", allocs)
	}
	stage.Reset()
	var silence [RankGroupCount][2]float32
	for n := 0; n < 1024; n++ {
		if l, r := stage.ProcessRanks(silence); l != 0 || r != 0 {
			t.Fatalf("after Reset, silent input at %d gave (%g,%g)", n, l, r)
		}
	}
}

// TestSectionStageLateStadiumTailEnergy verifies that an impulse through a
// SectionStage configured with the compiled band-score stadium field
// settings (see defaultBandStageConfig in project/runtime.go) leaves a
// measurable late reflection tail well after the discrete stand returns
// end, and that the hot path stays allocation-free.
func TestSectionStageLateStadiumTailEnergy(t *testing.T) {
	cfg := FieldConfig{View: FieldViewField, DistanceMeters: 1.8, StandReturnGain: 0.72, LateDecaySec: 1.35, LateDampHz: 3400, Width: 1.25}
	stage := mustSectionStage(t, sectionTestSeats(), cfg, 0)
	outL, outR := renderSectionImpulse(stage, RankLead, 2, fieldTestRate)
	// Late stadium tail: measurable energy 150-600 ms after the impulse,
	// long after the 35-110 ms discrete stand returns have finished.
	start := int(0.150 * fieldTestRate)
	end := int(0.600 * fieldTestRate)
	tailE := windowEnergy(outL, start, end) + windowEnergy(outR, start, end)
	if tailE <= 1e-7 {
		t.Fatalf("late stadium tail energy 150-600ms = %g, want measurable", tailE)
	}
	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks allocs = %v, want 0", allocs)
	}
}

// TestDefaultBandSeatsSpreadAndLateStadiumTail verifies that the exported
// marching-band defaults place every rank off-centre (no dead-centre mono
// seats) and that a stage built from them turns a 150 ms brass burst into
// a clear, audible late stadium tail 250-650 ms later, allocation-free.
func TestDefaultBandSeatsSpreadAndLateStadiumTail(t *testing.T) {
	seats := DefaultBandSeats()
	for g, seat := range seats {
		if seat.Group != RankGroup(g) {
			t.Fatalf("seat %d: Group = %v, want %v", g, seat.Group, RankGroup(g))
		}
		if seat.Pan == 0 {
			t.Fatalf("seat %v: Pan = 0, want stereo section spread (non-centre)", seat.Group)
		}
	}
	if got, want := DefaultBandFieldConfig(), (FieldConfig{View: FieldViewField, DistanceMeters: 14.0, StandReturnGain: 0.94, LateDecaySec: 1.58, LateDampHz: 2350, Width: 1.46}); got != want {
		t.Fatalf("DefaultBandFieldConfig() = %+v, want %+v", got, want)
	}
	stage := mustSectionStage(t, seats, DefaultBandFieldConfig(), 0)
	// 150 ms brass burst on the lead rank, then silence to 650 ms.
	burstFrames := int(0.150 * fieldTestRate)
	total := int(0.650 * fieldTestRate)
	outL := make([]float32, total)
	outR := make([]float32, total)
	for n := 0; n < total; n++ {
		var in [RankGroupCount][2]float32
		if n < burstFrames {
			s := float32(0.5 * math.Sin(2*math.Pi*700*float64(n)/fieldTestRate))
			in[RankLead] = [2]float32{s, s}
		}
		outL[n], outR[n] = stage.ProcessRanks(in)
	}
	// Late stadium tail: clear energy 250-650 ms after the burst start,
	// long after the burst and the 35-110 ms stand returns have ended.
	start := int(0.250 * fieldTestRate)
	tailE := windowEnergy(outL, start, total) + windowEnergy(outR, start, total)
	if tailE <= 1e-3 {
		t.Fatalf("late stadium tail energy 250-650ms = %g, want clear audible tail (> 1e-3)", tailE)
	}
	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks allocs = %v, want 0", allocs)
	}
}

// TestDefaultBandSeatsWidened verifies the wider/deeper marching-band
// defaults: exact seats, exact field config, no centre seats.
func TestDefaultBandSeatsWidened(t *testing.T) {
	wantSeats := [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 3.2, Pan: -0.58, BellAngleDeg: 6, HighShelfDB: 1.0, EarlyGain: 0.95},
		{Group: RankInner, DistanceMeters: 4.8, Pan: 0.56, BellAngleDeg: 22, HighShelfDB: -0.5, EarlyGain: 1.05},
		{Group: RankLow, DistanceMeters: 6.4, Pan: -0.34, BellAngleDeg: 28, HighShelfDB: -1.5, EarlyGain: 1.10},
		{Group: RankBattery, DistanceMeters: 8.5, Pan: 0.44, BellAngleDeg: 14, HighShelfDB: 0.2, EarlyGain: 1.20},
	}
	if got := DefaultBandSeats(); got != wantSeats {
		t.Fatalf("DefaultBandSeats() = %+v, want %+v", got, wantSeats)
	}
}

// TestFieldBusConcertHallShoeboxTaps verifies the warm shoebox early
// reflections for FieldViewConcertHall, the 2.05 s lush late tail,
// concert-hall decay clamping, mono safety and zero allocations.
func TestFieldBusConcertHallShoeboxTaps(t *testing.T) {
	wantCfg := FieldConfig{View: FieldViewConcertHall, DistanceMeters: 2.4, StandReturnGain: 1.25, LateDecaySec: 2.65, LateDampHz: 3400, Width: 1.42}
	if got := DefaultConcertHallConfig(); got != wantCfg {
		t.Fatalf("DefaultConcertHallConfig() = %+v, want %+v", got, wantCfg)
	}
	if got := DefaultFieldConfig(FieldViewConcertHall); got != wantCfg {
		t.Fatalf("DefaultFieldConfig(FieldViewConcertHall) = %+v, want %+v", got, wantCfg)
	}
	// Decay clamp widens to 3.0 s only for the concert hall.
	cfg := wantCfg
	cfg.LateDecaySec = 5
	if got := NewFieldBus(fieldTestRate, cfg).Config().LateDecaySec; got != 3.0 {
		t.Fatalf("concert-hall LateDecaySec 5 clamped to %g, want 3.0", got)
	}
	fieldCfg := DefaultFieldConfig(FieldViewField)
	fieldCfg.LateDecaySec = 2.05
	if got := NewFieldBus(fieldTestRate, fieldCfg).Config().LateDecaySec; got != 1.6 {
		t.Fatalf("field LateDecaySec 2.05 clamped to %g, want 1.6", got)
	}

	cfg = wantCfg
	cfg.DistanceMeters = 1
	bus := NewFieldBus(fieldTestRate, cfg)
	outL, outR := renderImpulse(bus, fieldTestRate/4)
	wantL := [FieldEarlyTapCount]float64{16, 23, 31, 41, 52, 64}
	wantR := [FieldEarlyTapCount]float64{19, 27, 36, 46, 57, 68}
	search := int(0.0025 * fieldTestRate)
	tol := int(0.002 * fieldTestRate)
	for i := 0; i < FieldEarlyTapCount; i++ {
		idxL := int(wantL[i] * 0.001 * fieldTestRate)
		peakL := peakNear(outL, idxL, search)
		if d := peakL - idxL; d < -tol || d > tol {
			t.Fatalf("concert tap L%d at %d: peak at %d (%d frames off)", i, idxL, peakL, d)
		}
		if outL[peakL] <= 0 {
			t.Fatalf("concert tap L%d: peak %g not positive (mono-unsafe)", i, outL[peakL])
		}
		idxR := int(wantR[i] * 0.001 * fieldTestRate)
		peakR := peakNear(outR, idxR, search)
		if d := peakR - idxR; d < -tol || d > tol {
			t.Fatalf("concert tap R%d at %d: peak at %d (%d frames off)", i, idxR, peakR, d)
		}
		if outR[peakR] <= 0 {
			t.Fatalf("concert tap R%d: peak %g not positive (mono-unsafe)", i, outR[peakR])
		}
	}
	// Mono fold keeps the shoebox returns (positive taps).
	frames := len(outL)
	start := int(0.016 * fieldTestRate)
	var eMono, eLR float64
	for i := start; i < frames; i++ {
		m := float64(outL[i]+outR[i]) * 0.5
		eMono += m * m
	}
	eLR = windowEnergy(outL, start, frames) + windowEnergy(outR, start, frames)
	if 2*eMono < 0.25*eLR {
		t.Fatalf("concert mono fold energy %g vs L+R %g: destructive cancellation", 2*eMono, eLR)
	}

	// Lush late hall: 2.05 s decay leaves far more 400-1000 ms tail energy
	// than a 0.7 s decay at the same other settings.
	tailEnergy := func(decay float64) float64 {
		c := wantCfg
		c.LateDecaySec = decay
		b := NewFieldBus(fieldTestRate, c)
		l, r := renderImpulse(b, int(1.2*fieldTestRate))
		s, e := int(0.400*fieldTestRate), int(1.000*fieldTestRate)
		return windowEnergy(l, s, e) + windowEnergy(r, s, e)
	}
	lush, dry := tailEnergy(2.05), tailEnergy(0.7)
	if lush <= 1e-7 {
		t.Fatalf("concert-hall late tail 400-1000ms = %g, want measurable", lush)
	}
	if lush < 2*dry {
		t.Fatalf("concert-hall late tail: 2.05s energy %g not >= 2x 0.7s %g", lush, dry)
	}

	bus.ProcessSample(0.5, -0.5)
	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("concert ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { bus.SetConfig(wantCfg) }); allocs != 0 {
		t.Fatalf("concert SetConfig allocs = %v, want 0", allocs)
	}
	bus.Reset()
	if out, _ := bus.ProcessSample(0, 0); out != 0 {
		t.Fatalf("concert after Reset, silent input gave %g", out)
	}
}

// TestDefaultOrchestraSeatsSpreadMonoAndZeroAlloc verifies canonical
// symphonic seating, stereo spread at the arrival frame, mono-fold safety
// through a concert-hall stage, and zero allocations.
func TestDefaultOrchestraSeatsSpreadMonoAndZeroAlloc(t *testing.T) {
	seats := DefaultOrchestraSeats()
	wantDist := [RankGroupCount]float64{2.5, 3.5, 5.5, 7.0}
	wantPan := [RankGroupCount]float64{-0.52, 0.44, 0.22, -0.28}
	for g, seat := range seats {
		if seat.Group != RankGroup(g) {
			t.Fatalf("seat %d: Group = %v, want %v", g, seat.Group, RankGroup(g))
		}
		if seat.DistanceMeters != wantDist[g] || seat.Pan != wantPan[g] {
			t.Fatalf("seat %v: dist %g pan %g, want dist %g pan %g", seat.Group, seat.DistanceMeters, seat.Pan, wantDist[g], wantPan[g])
		}
		if seat.Pan == 0 {
			t.Fatalf("seat %v: Pan = 0, want stereo spread", seat.Group)
		}
	}
	stage := mustSectionStage(t, seats, DefaultConcertHallConfig(), 0)
	// At the direct arrival frame the panned high band decides L vs R.
	wantLeft := [RankGroupCount]bool{true, false, false, true}
	for g := RankLead; g < RankGroupCount; g++ {
		stage.Reset()
		outL, outR := renderSectionImpulse(stage, g, 2, fieldTestRate/10)
		at := stage.DelayFrames(g)
		lAt, rAt := float64(outL[at]), float64(outR[at])
		if wantLeft[g] && !(lAt > rAt) {
			t.Fatalf("rank %v arrival L=%g R=%g, want L>R (left seat)", g, lAt, rAt)
		}
		if !wantLeft[g] && !(rAt > lAt) {
			t.Fatalf("rank %v arrival L=%g R=%g, want R>L (right seat)", g, lAt, rAt)
		}
	}
	// Mono fold: all ranks fed the same sine, measured in steady state.
	foldLossDB := func(freq float64) float64 {
		st := mustSectionStage(t, DefaultOrchestraSeats(), DefaultConcertHallConfig(), 0)
		frames := fieldTestRate / 2
		settle := frames - fieldTestRate/5
		var eMono, eL, eR float64
		for n := 0; n < frames; n++ {
			s := float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			var in [RankGroupCount][2]float32
			for g := range in {
				in[g] = [2]float32{s, s}
			}
			l, r := st.ProcessRanks(in)
			if n >= settle {
				m := float64(l+r) * 0.5
				eMono += m * m
				eL += float64(l) * float64(l)
				eR += float64(r) * float64(r)
			}
		}
		return -10 * math.Log10(eMono/((eL+eR)*0.5))
	}
	if loss := foldLossDB(80); loss > 1.0 {
		t.Fatalf("orchestra 80 Hz mono-fold loss %.2f dB, want <= 1.0 dB", loss)
	}
	if loss := foldLossDB(700); loss > 2.0 {
		t.Fatalf("orchestra 700 Hz mono-fold loss %.2f dB, want <= 2.0 dB", loss)
	}
	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("orchestra ProcessRanks allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { stage.SetFieldConfig(DefaultConcertHallConfig()) }); allocs != 0 {
		t.Fatalf("orchestra SetFieldConfig allocs = %v, want 0", allocs)
	}
	stage.Reset()
	var silence [RankGroupCount][2]float32
	for n := 0; n < 1024; n++ {
		if l, r := stage.ProcessRanks(silence); l != 0 || r != 0 {
			t.Fatalf("orchestra after Reset, silent input at %d gave (%g,%g)", n, l, r)
		}
	}
}

func TestSectionStageDepthAndConcertHallTail(t *testing.T) {
	seats := DefaultOrchestraSeats()
	renderStageTail := func(cfg FieldConfig, rank RankGroup) (directE, tailE float64) {
		st := mustSectionStage(t, seats, cfg, 0)
		burst := int(0.100 * fieldTestRate)
		total := int(0.900 * fieldTestRate)
		for n := 0; n < total; n++ {
			var in [RankGroupCount][2]float32
			if n < burst {
				s := float32(0.45 * math.Sin(2*math.Pi*880*float64(n)/fieldTestRate))
				in[rank] = [2]float32{s, s}
			}
			l, r := st.ProcessRanks(in)
			e := float64(l)*float64(l) + float64(r)*float64(r)
			if n < burst {
				directE += e
			} else if n >= int(0.250*fieldTestRate) {
				tailE += e
			}
		}
		return directE, tailE
	}

	leadDirect, leadTail := renderStageTail(DefaultConcertHallConfig(), RankLead)
	rearDirect, rearTail := renderStageTail(DefaultConcertHallConfig(), RankBattery)
	if leadDirect == 0 || rearDirect == 0 {
		t.Fatalf("stage rendered zero direct energy lead=%g rear=%g", leadDirect, rearDirect)
	}
	leadRatio := leadTail / leadDirect
	rearRatio := rearTail / rearDirect
	t.Logf("ConcertHall wet/direct ratio lead=%.4f rear=%.4f", leadRatio, rearRatio)
	if !(rearRatio > leadRatio*1.15) {
		t.Fatalf("rear rank wet/direct ratio %.4f not meaningfully higher than front rank %.4f", rearRatio, leadRatio)
	}

	_, hallTail := renderStageTail(DefaultConcertHallConfig(), RankLead)
	_, fieldTail := renderStageTail(DefaultBandFieldConfig(), RankLead)
	t.Logf("Lead tail energy ConcertHall=%.4f StadiumField=%.4f", hallTail, fieldTail)
	if !(hallTail > fieldTail*1.25) {
		t.Fatalf("ConcertHall tail %.4f not stronger than StadiumField %.4f", hallTail, fieldTail)
	}
}

// TestFieldViewStadiumCutoffCarryVsConcertHall verifies the per-view
// stand-return lowpass cutoffs (dark 2.9 kHz field, warm 6.5 kHz concert
// hall, crisp 12 kHz near-stand), that the stadium field still carries a
// clear late bowl tail after a burst without destructive mono fold-down,
// and that the hot paths stay allocation-free.
func TestFieldViewStadiumCutoffCarryVsConcertHall(t *testing.T) {
	alphaFor := func(view FieldView) float32 {
		bus := NewFieldBus(fieldTestRate, DefaultFieldConfig(view))
		return bus.earlyAlpha
	}
	fieldAlpha := alphaFor(FieldViewField)
	concertAlpha := alphaFor(FieldViewConcertHall)
	nearAlpha := alphaFor(FieldViewNearStand)
	if !(fieldAlpha < concertAlpha && concertAlpha < nearAlpha) {
		t.Fatalf("earlyAlpha ordering field=%g concert=%g near=%g, want field < concert < near", fieldAlpha, concertAlpha, nearAlpha)
	}
	for _, tc := range []struct {
		name  string
		got   float32
		cutHz float64
	}{
		{"field", fieldAlpha, 2900},
		{"concert", concertAlpha, 6500},
		{"near", nearAlpha, 12000},
	} {
		want := 1 - math.Exp(-2*math.Pi*tc.cutHz/fieldTestRate)
		if math.Abs(float64(tc.got)-want) > 0.01 {
			t.Fatalf("%s earlyAlpha = %g, want ~%g (%.0f Hz cutoff)", tc.name, tc.got, want, tc.cutHz)
		}
	}

	// The dark stadium early returns carry less HF than the concert-hall
	// shoebox returns at equal distance/width.
	hfRatio := func(cfg FieldConfig) float64 {
		bus := NewFieldBus(fieldTestRate, cfg)
		outL, _ := renderImpulse(bus, int(0.200*fieldTestRate))
		s, e := int(0.035*fieldTestRate), int(0.110*fieldTestRate)
		var diff, power float64
		for i := s + 1; i < e; i++ {
			d := float64(outL[i] - outL[i-1])
			diff += d * d
			power += float64(outL[i]) * float64(outL[i])
		}
		if power == 0 {
			t.Fatalf("early HF ratio: silent early returns for %v", cfg.View)
		}
		return diff / power
	}
	fieldCfg := DefaultBandFieldConfig()
	fieldCfg.DistanceMeters = 1
	fieldCfg.Width = 1
	concertCfg := DefaultConcertHallConfig()
	concertCfg.DistanceMeters = 1
	concertCfg.Width = 1
	fieldHF, concertHF := hfRatio(fieldCfg), hfRatio(concertCfg)
	t.Logf("early HF ratio stadium=%.4f concert=%.4f", fieldHF, concertHF)
	if !(fieldHF < concertHF) {
		t.Fatalf("stadium early HF ratio %g not below concert hall %g (2.9 kHz vs 6.5 kHz cutoff)", fieldHF, concertHF)
	}

	// Warm stadium bowl carry: a 150 ms lead burst through the band
	// defaults leaves clear late tail energy 250-650 ms, and the tail
	// folds to mono without destructive cancellation.
	stage := mustSectionStage(t, DefaultBandSeats(), DefaultBandFieldConfig(), 0)
	burstFrames := int(0.150 * fieldTestRate)
	total := int(0.650 * fieldTestRate)
	outL := make([]float32, total)
	outR := make([]float32, total)
	for n := 0; n < total; n++ {
		var in [RankGroupCount][2]float32
		if n < burstFrames {
			s := float32(0.5 * math.Sin(2*math.Pi*700*float64(n)/fieldTestRate))
			in[RankLead] = [2]float32{s, s}
		}
		outL[n], outR[n] = stage.ProcessRanks(in)
	}
	start := int(0.250 * fieldTestRate)
	tailE := windowEnergy(outL, start, total) + windowEnergy(outR, start, total)
	if tailE <= 1e-3 {
		t.Fatalf("stadium bowl tail energy 250-650ms = %g, want clear carry (> 1e-3)", tailE)
	}
	var monoE float64
	for i := start; i < total; i++ {
		m := float64(outL[i] + outR[i])
		monoE += m * m
	}
	t.Logf("stadium tail stereo=%g monoSum=%g ratio=%.3f", tailE, monoE, monoE/tailE)
	if monoE < 0.5*tailE {
		t.Fatalf("stadium tail mono fold %g vs stereo %g: destructive cancellation", monoE, tailE)
	}

	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks allocs = %v, want 0", allocs)
	}
	bus := NewFieldBus(fieldTestRate, DefaultBandFieldConfig())
	bus.ProcessSample(0.5, -0.5)
	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
}

// TestFieldBusStadiumFarBowlReturnDistinctAndZeroAlloc verifies that the
// far stadium-bowl returns (176-296 ms) are present and darker than the
// near-stand returns in FieldViewField, absent in FieldViewNearStand,
// mono-safe, and allocation-free. The diffuse late FDN is made short and
// dark in both views so the discrete far bowl can be isolated from the
// late tail the two views share.
func TestFieldBusStadiumFarBowlReturnDistinctAndZeroAlloc(t *testing.T) {
	frames := int(0.350 * fieldTestRate)
	render := func(view FieldView) (outL, outR []float32, bus *FieldBus) {
		cfg := DefaultBandFieldConfig()
		cfg.View = view
		cfg.DistanceMeters = 1
		cfg.StandReturnGain = 1.2
		cfg.Width = 1
		cfg.LateDecaySec = 0.7
		cfg.LateDampHz = 400
		bus = NewFieldBus(fieldTestRate, cfg)
		outL, outR = renderImpulse(bus, frames)
		return outL, outR, bus
	}
	fieldL, fieldR, fieldBus := render(FieldViewField)
	nearL, nearR, _ := render(FieldViewNearStand)

	nearStart, nearEnd := int(0.035*fieldTestRate), int(0.110*fieldTestRate)
	farStart, farEnd := int(0.172*fieldTestRate), int(0.305*fieldTestRate)
	energy := func(l, r []float32, start, end int) float64 {
		return windowEnergy(l, start, end) + windowEnergy(r, start, end)
	}
	fieldNearE := energy(fieldL, fieldR, nearStart, nearEnd)
	fieldFarE := energy(fieldL, fieldR, farStart, farEnd)
	nearNearE := energy(nearL, nearR, nearStart, nearEnd)
	nearFarE := energy(nearL, nearR, farStart, farEnd)
	if fieldNearE <= 0 || nearNearE <= 0 {
		t.Fatalf("silent near returns: field=%g near=%g", fieldNearE, nearNearE)
	}
	// Present in FieldViewField, and a far larger share of its returns
	// than the far window carries in FieldViewNearStand (where the far
	// bowl is absent and only the damped late FDN remains).
	if fieldFarE < 0.01*fieldNearE {
		t.Fatalf("far-bowl energy 172-305ms = %g, want present (>= 1%% of near returns %g)", fieldFarE, fieldNearE)
	}
	if fieldFarE/fieldNearE < 1.5*(nearFarE/nearNearE) {
		t.Fatalf("far share field=%g near=%g: far bowl not distinct from near-stand", fieldFarE/fieldNearE, nearFarE/nearNearE)
	}
	if fieldFarE <= nearFarE {
		t.Fatalf("far-bowl energy field=%g not above near-stand %g at equal stand gain", fieldFarE, nearFarE)
	}
	// Darker than the near-stand returns: the far bowl passes through its
	// own 1300 Hz lowpass, behind the brighter stand returns.
	hfRatio := func(samples []float32, start, end int) float64 {
		var diff, power float64
		for i := start + 1; i < end; i++ {
			d := float64(samples[i] - samples[i-1])
			diff += d * d
			power += float64(samples[i]) * float64(samples[i])
		}
		if power == 0 {
			t.Fatalf("hfRatio: silent window [%d,%d)", start, end)
		}
		return diff / power
	}
	fieldFarHF := hfRatio(fieldL, farStart, farEnd)
	if !(fieldFarHF < hfRatio(nearL, nearStart, nearEnd)) {
		t.Fatalf("far-bowl HF ratio %g not darker than near-stand returns %g", fieldFarHF, hfRatio(nearL, nearStart, nearEnd))
	}
	if !(fieldFarHF < hfRatio(fieldL, nearStart, nearEnd)) {
		t.Fatalf("far-bowl HF ratio %g not darker than field near returns %g", fieldFarHF, hfRatio(fieldL, nearStart, nearEnd))
	}
	// Mono-safe: the mono sum keeps the far energy and every far tap
	// peaks positive in mono (all far gains are positive).
	mono := make([]float32, frames)
	for i := range mono {
		mono[i] = fieldL[i] + fieldR[i]
	}
	if monoFarE := windowEnergy(mono, farStart, farEnd); monoFarE < 0.5*fieldFarE {
		t.Fatalf("far-bowl mono energy %g vs stereo %g: destructive cancellation", monoFarE, fieldFarE)
	}
	checkTap := func(tapMs float64) {
		idx := int(tapMs * 0.001 * fieldTestRate)
		peak := mono[idx]
		for n := idx - int(0.002*fieldTestRate); n <= idx+int(0.004*fieldTestRate); n++ {
			if mono[n] > peak {
				peak = mono[n]
			}
		}
		if peak <= 0 {
			t.Fatalf("far tap at %.0f ms: mono peak %g not positive", tapMs, peak)
		}
	}
	for _, ms := range fieldFarTapMsL {
		checkTap(ms)
	}
	for _, ms := range fieldFarTapMsR {
		checkTap(ms)
	}
	// Opposite-bowl cross-feed: a left-only impulse must answer
	// measurably on R in the far-bowl window — the far side of the
	// stadium answering back — not only on the driven side.
	crossCfg := DefaultBandFieldConfig()
	crossCfg.View = FieldViewField
	crossCfg.DistanceMeters = 1
	crossCfg.StandReturnGain = 1.2
	crossCfg.Width = 1
	crossCfg.LateDecaySec = 0.7
	crossCfg.LateDampHz = 400
	crossBus := NewFieldBus(fieldTestRate, crossCfg)
	crossR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var in float32
		if n == 0 {
			in = 1
		}
		_, crossR[n] = crossBus.ProcessSample(in, 0)
	}
	if crossFarRE := windowEnergy(crossR, farStart, farEnd); crossFarRE <= 1e-7 {
		t.Fatalf("left-only far-bowl R energy 172-305ms = %g, want measurable opposite-bowl cross-feed", crossFarRE)
	}
	if allocs := testing.AllocsPerRun(100, func() { crossBus.ProcessSample(0.25, 0) }); allocs != 0 {
		t.Fatalf("cross-feed ProcessSample allocs = %v, want 0", allocs)
	}

	// Zero allocations on the hot paths, and Reset clears the far state.
	fieldBus.ProcessSample(0.5, -0.5)
	if allocs := testing.AllocsPerRun(100, func() { fieldBus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { fieldBus.SetConfig(DefaultBandFieldConfig()) }); allocs != 0 {
		t.Fatalf("SetConfig allocs = %v, want 0", allocs)
	}
	fieldBus.Reset()
	if out, _ := fieldBus.ProcessSample(0, 0); out != 0 {
		t.Fatalf("after Reset, silent input gave %g", out)
	}
}

// TestFieldBusV21DiffusedFarBowlSubBassHPAndMonoLateTail verifies the
// FieldViewField far bowl is diffused (no sharp rimshot crest in the
// 172-305 ms window), sub-bass attenuated by its 240 Hz highpass relative
// to 600 Hz, and that the width-capped late tail stays mono-safe
// (Mid >= Side) after a sustained 784 Hz burst cuts off.
func TestFieldBusV21DiffusedFarBowlSubBassHPAndMonoLateTail(t *testing.T) {
	farCfg := func() FieldConfig {
		cfg := DefaultBandFieldConfig()
		cfg.DistanceMeters = 1
		cfg.StandReturnGain = 1.2
		cfg.Width = 1
		cfg.LateDecaySec = 0.7
		cfg.LateDampHz = 400
		return cfg
	}
	// Sub-bass: a 60 ms sine burst is over before the far bowl arrives
	// (176-356 ms), so the 180-360 ms window isolates the far return (the
	// suppressed late FDN is the only other contributor). The 240 Hz
	// highpass must leave <120 Hz far weaker than 600 Hz.
	burstFarEnergy := func(freq float64) float64 {
		bus := NewFieldBus(fieldTestRate, farCfg())
		frames := int(0.400 * fieldTestRate)
		burstEnd := int(0.060 * fieldTestRate)
		outL := make([]float32, frames)
		outR := make([]float32, frames)
		for n := 0; n < frames; n++ {
			var s float32
			if n < burstEnd {
				s = float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			}
			outL[n], outR[n] = bus.ProcessSample(s, s)
		}
		start, end := int(0.180*fieldTestRate), int(0.360*fieldTestRate)
		return windowEnergy(outL, start, end) + windowEnergy(outR, start, end)
	}
	e80 := burstFarEnergy(80)
	e600 := burstFarEnergy(600)
	t.Logf("far-bowl burst energy: 80 Hz=%g 600 Hz=%g ratio=%.3f", e80, e600, e80/e600)
	if e600 <= 0 {
		t.Fatalf("600 Hz far-bowl energy = %g, want measurable", e600)
	}
	if !(e80 < 0.5*e600) {
		t.Fatalf("sub-bass far bowl not attenuated: 80 Hz energy %g vs 600 Hz %g, want < 50%%", e80, e600)
	}
	// Crest factor of the diffused impulse response in the far window:
	// allpass smearing must keep the peak low relative to the smeared RMS
	// (a discrete tap would spike far higher).
	bus := NewFieldBus(fieldTestRate, farCfg())
	outL, outR := renderImpulse(bus, int(0.350*fieldTestRate))
	farStart, farEnd := int(0.172*fieldTestRate), int(0.305*fieldTestRate)
	var peak, eFar float64
	for i := farStart; i < farEnd; i++ {
		for _, s := range []float32{outL[i], outR[i]} {
			if a := math.Abs(float64(s)); a > peak {
				peak = a
			}
		}
	}
	eFar = windowEnergy(outL, farStart, farEnd) + windowEnergy(outR, farStart, farEnd)
	if eFar <= 0 || peak <= 0 {
		t.Fatalf("far-bowl impulse window silent: energy=%g peak=%g", eFar, peak)
	}
	rms := math.Sqrt(eFar / float64(2*(farEnd-farStart)))
	crest := peak / rms
	t.Logf("far-bowl impulse crest factor=%.2f (peak=%g rms=%g)", crest, peak, rms)
	if crest >= 20 {
		t.Fatalf("far-bowl crest factor %.2f, want < 20 (diffused, no sharp rimshot copy)", crest)
	}
	// Mono late tail: a sustained 784 Hz mono burst, then silence. In the
	// tail 200-350 ms after cutoff the capped late width must keep
	// Mid >= Side so a mono fold cannot collapse or invert the tail.
	tailCfg := DefaultFieldConfig(FieldViewField)
	tailCfg.DistanceMeters = 5
	tailBus := NewFieldBus(fieldTestRate, tailCfg)
	burstEnd := int(0.800 * fieldTestRate)
	frames := burstEnd + int(0.400*fieldTestRate)
	var midE, sideE float64
	tailStart := burstEnd + int(0.200*fieldTestRate)
	tailEnd := burstEnd + int(0.350*fieldTestRate)
	for n := 0; n < frames; n++ {
		var s float32
		if n < burstEnd {
			s = float32(math.Sin(2 * math.Pi * 784 * float64(n) / fieldTestRate))
		}
		l, r := tailBus.ProcessSample(s, s)
		if n >= tailStart && n < tailEnd {
			mid := float64(l+r) * 0.5
			side := float64(l-r) * 0.5
			midE += mid * mid
			sideE += side * side
		}
	}
	t.Logf("784 Hz tail 200-350ms post-cutoff: midE=%g sideE=%g", midE, sideE)
	if midE <= 0 {
		t.Fatalf("784 Hz late tail silent: mid energy = %g", midE)
	}
	if midE < sideE {
		t.Fatalf("mono tail collapse: mid %g < side %g in 200-350ms post-cutoff tail", midE, sideE)
	}
	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
}

// TestSectionStageV22FieldBatteryLessFarEchoThanBrass verifies the V22
// section-aware wet scaling: in FieldViewField the battery rank's shared
// wet send is scaled by 0.62, so RankLead (brass) delivers a stronger
// diffused 175-305 ms far-bowl tail relative to its direct energy than
// RankBattery, while DefaultConcertHallConfig() keeps the rear battery
// rank wetter than the lead (depth scaling untouched there).
func TestSectionStageV22FieldBatteryLessFarEchoThanBrass(t *testing.T) {
	// farRatio renders a mono impulse on rank and returns the energy in
	// the 175-305 ms far-bowl window (relative to that rank's arrival)
	// divided by the direct-arrival window energy (arrival to +35 ms,
	// before the first stand return).
	farRatio := func(stage *SectionStage, rank RankGroup) (ratio, directE, farE float64) {
		stage.Reset()
		arrival := stage.DelayFrames(rank)
		const totalMs = 450
		outL, outR := renderSectionImpulse(stage, rank, 2, int(totalMs*0.001*fieldTestRate))
		directStart := arrival
		directEnd := arrival + int(0.035*fieldTestRate)
		farStart := arrival + int(0.175*fieldTestRate)
		farEnd := arrival + int(0.305*fieldTestRate)
		directE = windowEnergy(outL, directStart, directEnd) + windowEnergy(outR, directStart, directEnd)
		farE = windowEnergy(outL, farStart, farEnd) + windowEnergy(outR, farStart, farEnd)
		if directE == 0 {
			t.Fatalf("rank %v: zero direct energy (arrival %d)", rank, arrival)
		}
		return farE / directE, directE, farE
	}

	// Field view: equal-distance, centred seats isolate the section
	// scaling (identical depth, delay and air absorption per rank), so
	// any lead/battery far-tail difference comes from the 0.62 field
	// battery send — including after toggling via SetFieldConfig.
	var equalSeats [RankGroupCount]SeatConfig
	for g := range equalSeats {
		equalSeats[g] = SeatConfig{Group: RankGroup(g), DistanceMeters: 4, Pan: 0, BellAngleDeg: 0, EarlyGain: 1}
	}
	fieldStage := mustSectionStage(t, equalSeats, DefaultConcertHallConfig(), 0)
	fieldStage.SetFieldConfig(DefaultBandFieldConfig())
	leadRatio, _, leadFar := farRatio(fieldStage, RankLead)
	battRatio, _, battFar := farRatio(fieldStage, RankBattery)
	t.Logf("Field far/direct ratio lead=%.4f battery=%.4f (farE lead=%g battery=%g)",
		leadRatio, battRatio, leadFar, battFar)
	if leadFar == 0 || battFar == 0 {
		t.Fatalf("Field far-bowl tail silent: lead farE=%g battery farE=%g", leadFar, battFar)
	}
	if !(leadRatio > battRatio*1.25) {
		t.Fatalf("Field view: lead far/direct ratio %.4f not stronger than battery %.4f", leadRatio, battRatio)
	}

	// Concert hall: canonical orchestra seating keeps the rear battery
	// rank wetter (relative to direct) than the lead rank.
	concertStage := mustSectionStage(t, DefaultOrchestraSeats(), DefaultConcertHallConfig(), 0)
	cLeadRatio, _, cLeadFar := farRatio(concertStage, RankLead)
	cBattRatio, _, cBattFar := farRatio(concertStage, RankBattery)
	t.Logf("ConcertHall far/direct ratio lead=%.4f battery=%.4f (farE lead=%g battery=%g)",
		cLeadRatio, cBattRatio, cLeadFar, cBattFar)
	if cLeadFar == 0 || cBattFar == 0 {
		t.Fatalf("ConcertHall tail silent: lead farE=%g battery farE=%g", cLeadFar, cBattFar)
	}
	if !(cBattRatio > cLeadRatio*1.15) {
		t.Fatalf("ConcertHall: battery far/direct ratio %.4f not wetter than lead %.4f", cBattRatio, cLeadRatio)
	}

	// Zero allocations on the hot paths, including the config toggle
	// that re-derives the field battery scaling.
	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	fieldStage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { fieldStage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { fieldStage.SetFieldConfig(DefaultBandFieldConfig()) }); allocs != 0 {
		t.Fatalf("SetFieldConfig allocs = %v, want 0", allocs)
	}
}

// TestSectionStageV23BatteryFreeOfFarEchoAndBrassBowlAudible verifies the
// V23 split brass/battery far-bowl routing: in FieldViewField, with
// equal centred seats isolating the routing, RankLead (brass) far/direct
// ratio (175-340 ms) exceeds RankBattery by >= 2.5x while battery far
// energy stays > 0 (tiny 0.06 farBuf presence plus diffuse FDN, no
// discrete 180-290 ms rimshot echo), brass carries out to 300-340 ms,
// and a 784 Hz late tail (400-650 ms post-cutoff, late FDN only) keeps
// midE > 2*sideE, allocation-free.
func TestSectionStageV23BatteryFreeOfFarEchoAndBrassBowlAudible(t *testing.T) {
	var equalSeats [RankGroupCount]SeatConfig
	for g := range equalSeats {
		equalSeats[g] = SeatConfig{Group: RankGroup(g), DistanceMeters: 4, Pan: 0, BellAngleDeg: 0, EarlyGain: 1}
	}
	stage := mustSectionStage(t, equalSeats, DefaultBandFieldConfig(), 0)

	renderRank := func(rank RankGroup) (directE, farE, lateE float64) {
		stage.Reset()
		arrival := stage.DelayFrames(rank)
		outL, outR := renderSectionImpulse(stage, rank, 2, int(0.450*fieldTestRate))
		directE = windowEnergy(outL, arrival, arrival+int(0.035*fieldTestRate)) +
			windowEnergy(outR, arrival, arrival+int(0.035*fieldTestRate))
		farE = windowEnergy(outL, arrival+int(0.175*fieldTestRate), arrival+int(0.340*fieldTestRate)) +
			windowEnergy(outR, arrival+int(0.175*fieldTestRate), arrival+int(0.340*fieldTestRate))
		lateE = windowEnergy(outL, arrival+int(0.300*fieldTestRate), arrival+int(0.340*fieldTestRate)) +
			windowEnergy(outR, arrival+int(0.300*fieldTestRate), arrival+int(0.340*fieldTestRate))
		if directE == 0 {
			t.Fatalf("rank %v: zero direct energy", rank)
		}
		return directE, farE, lateE
	}

	leadDirect, leadFar, leadLate := renderRank(RankLead)
	battDirect, battFar, battLate := renderRank(RankBattery)
	leadRatio := leadFar / leadDirect
	battRatio := battFar / battDirect
	t.Logf("V23 Field far/direct lead=%.4f battery=%.4f (farE lead=%g battery=%g, 300-340ms lead=%g battery=%g)",
		leadRatio, battRatio, leadFar, battFar, leadLate, battLate)
	if battFar <= 0 {
		t.Fatalf("battery far energy = %g, want > 0 (tiny continuous farBuf/FDN presence)", battFar)
	}
	if !(leadRatio >= battRatio*2.5) {
		t.Fatalf("lead far/direct %.4f not >= 2.5x battery %.4f", leadRatio, battRatio)
	}
	if leadLate <= 0 || leadLate <= battLate {
		t.Fatalf("brass 300-340ms far bowl = %g, want > battery %g and > 0", leadLate, battLate)
	}

	// 784 Hz late tail: sustained RankLead burst, then silence; measure
	// 400-650 ms after cutoff where only the width-capped (0.56) late
	// FDN remains (discrete far bowl ends by 328 ms).
	stage.Reset()
	burstEnd := int(0.800 * fieldTestRate)
	frames := burstEnd + int(0.650*fieldTestRate)
	tailStart := burstEnd + int(0.400*fieldTestRate)
	var midE, sideE float64
	for n := 0; n < frames; n++ {
		var in [RankGroupCount][2]float32
		if n < burstEnd {
			s := float32(math.Sin(2 * math.Pi * 784 * float64(n) / fieldTestRate))
			in[RankLead] = [2]float32{s, s}
		}
		l, r := stage.ProcessRanks(in)
		if n >= tailStart {
			mid := float64(l+r) * 0.5
			side := float64(l-r) * 0.5
			midE += mid * mid
			sideE += side * side
		}
	}
	t.Logf("V23 784 Hz late tail 400-650ms post-cutoff: midE=%g sideE=%g", midE, sideE)
	if midE <= 0 {
		t.Fatalf("784 Hz late tail silent: midE=%g", midE)
	}
	if !(midE > 2.0*sideE) {
		t.Fatalf("784 Hz late tail midE %g not > 2*sideE %g", midE, sideE)
	}

	var frame [RankGroupCount][2]float32
	frame[RankLead] = [2]float32{0.25, -0.25}
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("ProcessRanks (split Field path) allocs = %v, want 0", allocs)
	}
}

// TestFieldBusV24DirectionalFarWallAndLowMidMonoCoherence verifies the
// V24 FieldViewField fixes: (a) the <260 Hz low-mono side attenuation
// keeps a 197 Hz burst's late (post-burst, early+late wet only, before
// the first far tap at 174 ms) L/R correlation positive instead of the
// -0.32 phase opposition from the ~6 ms stand-tap spacing, (b) the far
// bowl is a genuine angled opposite-wall arrival: every R tap leads
// its L pair by 8 ms with higher gain, all taps within 174-336 ms, and
// the rendered far window carries more R than L energy, and
// (c) the hot path stays allocation-free.
func TestFieldBusV24DirectionalFarWallAndLowMidMonoCoherence(t *testing.T) {
	// (a) 197 Hz burst, then silence. The 65-165 ms window is after the
	// burst ends (60 ms) and before the first far-bowl tap (174 ms), so
	// it isolates the early+late wet the low-mono tracking acts on.
	cfg := DefaultFieldConfig(FieldViewField)
	cfg.DistanceMeters = 5
	bus := NewFieldBus(fieldTestRate, cfg)
	burstEnd := int(0.060 * fieldTestRate)
	frames := int(0.170 * fieldTestRate)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float32
		if n < burstEnd {
			s = float32(math.Sin(2 * math.Pi * 197 * float64(n) / fieldTestRate))
		}
		outL[n], outR[n] = bus.ProcessSample(s, s)
	}
	winStart, winEnd := int(0.065*fieldTestRate), int(0.165*fieldTestRate)
	var meanL, meanR float64
	for n := winStart; n < winEnd; n++ {
		meanL += float64(outL[n])
		meanR += float64(outR[n])
	}
	count := float64(winEnd - winStart)
	meanL /= count
	meanR /= count
	var cov, varL, varR float64
	for n := winStart; n < winEnd; n++ {
		dl := float64(outL[n]) - meanL
		dr := float64(outR[n]) - meanR
		cov += dl * dr
		varL += dl * dl
		varR += dr * dr
	}
	if varL == 0 || varR == 0 {
		t.Fatalf("197 Hz late window silent: varL=%g varR=%g", varL, varR)
	}
	corr := cov / math.Sqrt(varL*varR)
	t.Logf("197 Hz late L/R correlation (65-165 ms) = %.3f", corr)
	if !(corr > 0) {
		t.Fatalf("197 Hz late L/R correlation = %.3f, want positive (low-mono side attenuation)", corr)
	}

	// (b) Angled opposite-wall geometry: R leads L by 8 ms at every tap
	// with ~1.1 dB more gain, all taps strictly within 174-336 ms.
	for i := range fieldFarTapMsL {
		if d := fieldFarTapMsL[i] - fieldFarTapMsR[i]; d != 8 {
			t.Fatalf("far tap %d: L-R lead = %g ms, want 8 ms (L=%g R=%g)", i, d, fieldFarTapMsL[i], fieldFarTapMsR[i])
		}
		if !(fieldFarGainR[i] > fieldFarGainL[i]) {
			t.Fatalf("far tap %d: gainR %g not above gainL %g (want ~+1.1 dB R)", i, fieldFarGainR[i], fieldFarGainL[i])
		}
		if fieldFarTapMsL[i] > 336 || fieldFarTapMsR[i] < 174 {
			t.Fatalf("far tap %d outside 174-336 ms: L=%g R=%g", i, fieldFarTapMsL[i], fieldFarTapMsR[i])
		}
	}
	// Rendered asymmetry: mono impulse, FDN damped short (as in the V21
	// far-bowl test) so the discrete far bowl dominates its window.
	farCfg := DefaultBandFieldConfig()
	farCfg.DistanceMeters = 1
	farCfg.StandReturnGain = 1.2
	farCfg.Width = 1
	farCfg.LateDecaySec = 0.7
	farCfg.LateDampHz = 400
	farBus := NewFieldBus(fieldTestRate, farCfg)
	fL, fR := renderImpulse(farBus, int(0.350*fieldTestRate))
	farStart, farEnd := int(0.174*fieldTestRate), int(0.320*fieldTestRate)
	eL := windowEnergy(fL, farStart, farEnd)
	eR := windowEnergy(fR, farStart, farEnd)
	// First arrival: the R tap at 174 ms lands in 172-180 ms while the
	// first L tap (182 ms) has not arrived yet.
	firstStart, firstEnd := int(0.172*fieldTestRate), int(0.180*fieldTestRate)
	feL := windowEnergy(fL, firstStart, firstEnd)
	feR := windowEnergy(fR, firstStart, firstEnd)
	t.Logf("V24 far window 174-320 ms: eL=%g eR=%g; first arrival 172-180 ms: eL=%g eR=%g", eL, eR, feL, feR)
	if !(eR > eL) {
		t.Fatalf("far-bowl R energy %g not above L %g in 174-320 ms (directional R-lead asymmetry)", eR, eL)
	}
	if !(feR > feL) {
		t.Fatalf("first far arrival R energy %g not above L %g in 172-180 ms (R tap leads by 8 ms)", feR, feL)
	}

	// (c) Allocation-free hot path.
	if allocs := testing.AllocsPerRun(100, func() { farBus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
}

// TestFieldBusV25StadiumFarWallWidthAndLowMidCoherence verifies the V25
// stadium upgrades: (a) the far-wall geometry is unchanged (R leads L by
// 8 ms, far highpass at 220 Hz), (b) lateral far-bowl width is restored
// (farWidth cap 0.90 beats the old 0.62 cap in side energy while the
// mono mid stays dominant), (c) the crisp 56 ms right rim tap survives,
// (d) the <195 Hz low-mono narrowing (weight 0.50, primarily on late)
// keeps the 197 Hz late correlation strictly positive, and (e) the hot
// path stays allocation-free.
func TestFieldBusV25StadiumFarWallWidthAndLowMidCoherence(t *testing.T) {
	for i := range fieldFarTapMsL {
		if d := fieldFarTapMsL[i] - fieldFarTapMsR[i]; d != 8 {
			t.Fatalf("far tap %d: L-R lead = %g ms, want 8 ms", i, d)
		}
	}
	bus := NewFieldBus(fieldTestRate, DefaultFieldConfig(FieldViewField))
	wantHP := 1 - math.Exp(-2*math.Pi*220/fieldTestRate)
	if math.Abs(float64(bus.farHPAlpha)-wantHP) > 0.01 {
		t.Fatalf("farHPAlpha = %g, want ~%g (220 Hz)", bus.farHPAlpha, wantHP)
	}
	wantLow := 1 - math.Exp(-2*math.Pi*195/fieldTestRate)
	if math.Abs(float64(bus.fieldLowMonoAlpha)-wantLow) > 0.01 {
		t.Fatalf("fieldLowMonoAlpha = %g, want ~%g (195 Hz)", bus.fieldLowMonoAlpha, wantLow)
	}

	// (b) Wider lateral far bowl: at the default band width the far
	// window side energy must beat a bus capped at the old 0.62 width,
	// while the mono mid does not collapse.
	farSideMid := func(width float64) (midE, sideE float64) {
		cfg := DefaultBandFieldConfig()
		cfg.DistanceMeters = 1
		cfg.StandReturnGain = 1.2
		cfg.Width = width
		cfg.LateDecaySec = 0.7
		cfg.LateDampHz = 400
		b := NewFieldBus(fieldTestRate, cfg)
		oL, oR := renderImpulse(b, int(0.350*fieldTestRate))
		s, e := int(0.174*fieldTestRate), int(0.320*fieldTestRate)
		for i := s; i < e; i++ {
			mid := float64(oL[i]+oR[i]) * 0.5
			side := float64(oL[i]-oR[i]) * 0.5
			midE += mid * mid
			sideE += side * side
		}
		return midE, sideE
	}
	midWide, sideWide := farSideMid(DefaultBandFieldConfig().Width)
	_, sideNarrow := farSideMid(0.62)
	t.Logf("V25 far window: midE=%g sideWide=%g sideNarrow06=%g", midWide, sideWide, sideNarrow)
	if midWide <= 0 {
		t.Fatalf("far window mid energy = %g, want measurable", midWide)
	}
	if !(sideWide > sideNarrow) {
		t.Fatalf("far side energy wide %g not above old-cap %g (width recovery)", sideWide, sideNarrow)
	}
	if !(midWide > 0.5*sideWide) {
		t.Fatalf("mono fold collapse: mid %g not dominant over side %g", midWide, sideWide)
	}

	// (c) Crisp 56 ms right rim reflection: R early tap 1 stays at
	// 56 ms with a positive peak.
	if FieldEarlyTapMsR[1] != 56 {
		t.Fatalf("FieldEarlyTapMsR[1] = %g ms, want 56 ms", FieldEarlyTapMsR[1])
	}
	rimCfg := DefaultBandFieldConfig()
	rimCfg.DistanceMeters = 1
	rimCfg.Width = 1
	rimBus := NewFieldBus(fieldTestRate, rimCfg)
	rL, rR := renderImpulse(rimBus, int(0.120*fieldTestRate))
	_ = rL
	idxR := int(FieldEarlyTapMsR[1] * 0.001 * fieldTestRate)
	peakR := peakNear(rR, idxR, int(0.005*fieldTestRate))
	if rR[peakR] <= 0 {
		t.Fatalf("56 ms R rim peak = %g at %d, want positive", rR[peakR], peakR)
	}

	// (d) 197 Hz burst, then silence; 65-165 ms isolates early+late wet.
	cfg := DefaultFieldConfig(FieldViewField)
	cfg.DistanceMeters = 5
	burstBus := NewFieldBus(fieldTestRate, cfg)
	burstEnd := int(0.060 * fieldTestRate)
	frames := int(0.170 * fieldTestRate)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float32
		if n < burstEnd {
			s = float32(math.Sin(2 * math.Pi * 197 * float64(n) / fieldTestRate))
		}
		outL[n], outR[n] = burstBus.ProcessSample(s, s)
	}
	winStart, winEnd := int(0.065*fieldTestRate), int(0.165*fieldTestRate)
	var meanL, meanR float64
	for n := winStart; n < winEnd; n++ {
		meanL += float64(outL[n])
		meanR += float64(outR[n])
	}
	count := float64(winEnd - winStart)
	meanL /= count
	meanR /= count
	var cov, varL, varR float64
	for n := winStart; n < winEnd; n++ {
		dl := float64(outL[n]) - meanL
		dr := float64(outR[n]) - meanR
		cov += dl * dr
		varL += dl * dl
		varR += dr * dr
	}
	if varL == 0 || varR == 0 {
		t.Fatalf("197 Hz late window silent: varL=%g varR=%g", varL, varR)
	}
	corr := cov / math.Sqrt(varL*varR)
	t.Logf("V25 197 Hz late L/R correlation (65-165 ms) = %.3f", corr)
	if !(corr > 0) {
		t.Fatalf("197 Hz late L/R correlation = %.3f, want positive", corr)
	}

	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("ProcessSample allocs = %v, want 0", allocs)
	}
}

// TestFieldBusV25ConcertHallOpeningMonoAndBloom verifies the V25 concert
// upgrades: (a) defaults (2.65 s / 3400 Hz, lateFactor 1.38 via lateGain),
// (b) opening timpani (87.3+131 Hz) L/R correlation is cleanly positive
// both in the opening and in the post-burst wet-only window, (c) the
// SectionStage centres <185 Hz in the concert hall (and follows a
// SetFieldConfig view toggle), (d) midrange hall bloom lingers while
// sub-155 Hz FDN residue clears much faster, and (e) zero allocations.
func TestFieldBusV25ConcertHallOpeningMonoAndBloom(t *testing.T) {
	if cfg := DefaultConcertHallConfig(); cfg.LateDecaySec != 2.65 || cfg.LateDampHz != 3400 {
		t.Fatalf("DefaultConcertHallConfig decay/damp = %g/%g, want 2.65/3400", cfg.LateDecaySec, cfg.LateDampHz)
	}
	bus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
	if got, want := bus.Config().LateDecaySec, 2.65; got != want {
		t.Fatalf("normalized concert LateDecaySec = %g, want %g", got, want)
	}
	if want := float32(1.25 * 1.38); math.Abs(float64(bus.lateGain)-float64(want)) > 1e-6 {
		t.Fatalf("concert lateGain = %g, want %g (stand 1.25 x lateFactor 1.38)", bus.lateGain, want)
	}
	wantMono := 1 - math.Exp(-2*math.Pi*180/fieldTestRate)
	if math.Abs(float64(bus.hallMonoAlpha)-wantMono) > 0.01 {
		t.Fatalf("hallMonoAlpha = %g, want ~%g (180 Hz)", bus.hallMonoAlpha, wantMono)
	}
	wantHP := 1 - math.Exp(-2*math.Pi*155/fieldTestRate)
	if math.Abs(float64(bus.hallFdnHPAlpha)-wantHP) > 0.01 {
		t.Fatalf("hallFdnHPAlpha = %g, want ~%g (155 Hz)", bus.hallFdnHPAlpha, wantHP)
	}

	corrOf := func(oL, oR []float32, start, end int) float64 {
		var mL, mR float64
		for n := start; n < end; n++ {
			mL += float64(oL[n])
			mR += float64(oR[n])
		}
		cnt := float64(end - start)
		mL /= cnt
		mR /= cnt
		var cv, vL, vR float64
		for n := start; n < end; n++ {
			dl := float64(oL[n]) - mL
			dr := float64(oR[n]) - mR
			cv += dl * dr
			vL += dl * dl
			vR += dr * dr
		}
		if vL == 0 || vR == 0 {
			return 0
		}
		return cv / math.Sqrt(vL*vR)
	}

	// (b) Opening timpani: mono 87.3+131 Hz burst, then silence.
	timpBus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
	burstEnd := int(0.180 * fieldTestRate)
	frames := int(0.400 * fieldTestRate)
	oL := make([]float32, frames)
	oR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float32
		if n < burstEnd {
			s = float32(0.5 * (math.Sin(2*math.Pi*87.3*float64(n)/fieldTestRate) + math.Sin(2*math.Pi*131*float64(n)/fieldTestRate)))
		}
		oL[n], oR[n] = timpBus.ProcessSample(s, s)
	}
	corrOpen := corrOf(oL, oR, int(0.010*fieldTestRate), int(0.170*fieldTestRate))
	corrWet := corrOf(oL, oR, int(0.185*fieldTestRate), int(0.285*fieldTestRate))
	t.Logf("V25 concert timpani corr opening=%.3f wet-only=%.3f", corrOpen, corrWet)
	if !(corrOpen > 0) {
		t.Fatalf("opening timpani L/R correlation = %.3f, want positive (<180 Hz narrowing)", corrOpen)
	}
	if !(corrWet > 0) {
		t.Fatalf("post-burst wet timpani L/R correlation = %.3f, want positive", corrWet)
	}

	// (c) SectionStage <185 Hz centring in the concert hall.
	concertStage := mustSectionStage(t, DefaultOrchestraSeats(), DefaultConcertHallConfig(), 0)
	want185 := 1 - math.Exp(-2*math.Pi*185/fieldTestRate)
	if math.Abs(float64(concertStage.lowAlpha)-want185) > 0.01 {
		t.Fatalf("concert stage lowAlpha = %g, want ~%g (185 Hz)", concertStage.lowAlpha, want185)
	}
	fieldStage := mustSectionStage(t, DefaultOrchestraSeats(), DefaultBandFieldConfig(), 0)
	want140 := 1 - math.Exp(-2*math.Pi*140/fieldTestRate)
	if math.Abs(float64(fieldStage.lowAlpha)-want140) > 0.01 {
		t.Fatalf("field stage lowAlpha = %g, want ~%g (140 Hz)", fieldStage.lowAlpha, want140)
	}
	fieldStage.SetFieldConfig(DefaultConcertHallConfig())
	if math.Abs(float64(fieldStage.lowAlpha)-want185) > 0.01 {
		t.Fatalf("after SetFieldConfig(concert) lowAlpha = %g, want ~%g (185 Hz)", fieldStage.lowAlpha, want185)
	}

	// (d) Midrange bloom vs sub-155 Hz clearing in the late tail.
	tailEnergy := func(freq, startSec, endSec float64) float64 {
		b := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
		total := int(2.6 * fieldTestRate)
		bEnd := int(0.300 * fieldTestRate)
		s, e := int(startSec*fieldTestRate), int(endSec*fieldTestRate)
		var en float64
		for n := 0; n < total; n++ {
			var x float32
			if n < bEnd {
				x = float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			}
			l, r := b.ProcessSample(x, x)
			if n >= s && n < e {
				en += float64(l)*float64(l) + float64(r)*float64(r)
			}
		}
		return en
	}
	midTail := tailEnergy(440, 0.8, 1.3)
	lowTail := tailEnergy(87.3, 0.8, 1.3)
	midLater := tailEnergy(440, 1.8, 2.3)
	t.Logf("V25 concert tails: 440Hz 0.8-1.3s=%g 87Hz=%g ratio=%.3f; 440Hz 1.8-2.3s=%g", midTail, lowTail, lowTail/midTail, midLater)
	if midTail <= 0 || midLater <= 0 {
		t.Fatalf("midrange hall bloom silent: 0.8-1.3s=%g 1.8-2.3s=%g", midTail, midLater)
	}
	if !(lowTail < 0.5*midTail) {
		t.Fatalf("sub-155 Hz residue not clearing: 87 Hz tail %g vs 440 Hz %g, want < 50%%", lowTail, midTail)
	}

	// (e) Allocation-free hot paths.
	var frame [RankGroupCount][2]float32
	frame[RankBattery] = [2]float32{0.25, -0.25}
	concertStage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("concert ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { concertStage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("concert ProcessRanks allocs = %v, want 0", allocs)
	}
}

// TestFieldBusV26Quad4LowMidCoherenceAndConcertMidrangeSpread verifies the
// V26 upgrades: (a) in FieldViewField a 196 Hz burst has strongly positive
// late L/R correlation with low mono fold loss (cascaded 240 Hz HPF on the
// early+late side) while a 4 kHz right-only burst keeps a crisp,
// right-dominant stand return near the 56 ms tap, (b) in
// FieldViewConcertHall the 290-1500 Hz late tail at 4.40-5.40 s is wider
// than -7.0 dB S/M while the opening 87/131 Hz timpani stays positively
// correlated and sub-155 Hz residue clears faster than 440 Hz bloom, and
// (c) both views remain allocation-free per ProcessSample.
func TestFieldBusV26Quad4LowMidCoherenceAndConcertMidrangeSpread(t *testing.T) {
	corrOf := func(oL, oR []float32, start, end int) float64 {
		var mL, mR float64
		for n := start; n < end; n++ {
			mL += float64(oL[n])
			mR += float64(oR[n])
		}
		cnt := float64(end - start)
		mL /= cnt
		mR /= cnt
		var cv, vL, vR float64
		for n := start; n < end; n++ {
			dl := float64(oL[n]) - mL
			dr := float64(oR[n]) - mR
			cv += dl * dr
			vL += dl * dl
			vR += dr * dr
		}
		if vL == 0 || vR == 0 {
			return 0
		}
		return cv / math.Sqrt(vL*vR)
	}
	monoLossDB := func(oL, oR []float32, start, end int) float64 {
		var monoE, stereoE float64
		for n := start; n < end; n++ {
			l, r := float64(oL[n]), float64(oR[n])
			m := 0.5 * (l + r)
			monoE += m * m
			stereoE += 0.5 * (l*l + r*r)
		}
		if monoE <= 0 || stereoE <= 0 {
			return 999
		}
		return -10 * math.Log10(monoE/stereoE)
	}

	// (a1) Quad 4: 196 Hz mono burst, then silence. The 65-165 ms window
	// isolates early+late wet before the first far tap (174 ms).
	fieldCfg := DefaultFieldConfig(FieldViewField)
	fieldCfg.DistanceMeters = 5
	fieldBus := NewFieldBus(fieldTestRate, fieldCfg)
	if want := 1 - math.Exp(-2*math.Pi*240/fieldTestRate); math.Abs(float64(fieldBus.fieldLowMonoAlpha)-want) > 0.01 {
		t.Fatalf("fieldLowMonoAlpha = %g, want ~%g (240 Hz)", fieldBus.fieldLowMonoAlpha, want)
	}
	quadEnd := int(0.060 * fieldTestRate)
	quadFrames := int(0.170 * fieldTestRate)
	qL := make([]float32, quadFrames)
	qR := make([]float32, quadFrames)
	for n := 0; n < quadFrames; n++ {
		var s float32
		if n < quadEnd {
			s = float32(math.Sin(2 * math.Pi * 196 * float64(n) / fieldTestRate))
		}
		qL[n], qR[n] = fieldBus.ProcessSample(s, s)
	}
	qStart, qEnd := int(0.065*fieldTestRate), int(0.165*fieldTestRate)
	quadCorr := corrOf(qL, qR, qStart, qEnd)
	quadLoss := monoLossDB(qL, qR, qStart, qEnd)
	t.Logf("V26 Quad4 196 Hz late corr=%.3f monoLoss=%.2f dB (65-165 ms)", quadCorr, quadLoss)
	if !(quadCorr > 0.30) {
		t.Fatalf("196 Hz late L/R correlation = %.3f, want strongly positive (>0.30)", quadCorr)
	}
	if !(quadLoss < 1.5) {
		t.Fatalf("196 Hz mono fold loss = %.2f dB, want < 1.5 dB", quadLoss)
	}

	// (a2) 4 kHz right-only burst: the stand return must stay crisp and
	// right-dominant (the >240 Hz side is untouched by the v26 HPF).
	rimCfg := DefaultFieldConfig(FieldViewField)
	rimCfg.DistanceMeters = 2
	rimBus := NewFieldBus(fieldTestRate, rimCfg)
	rimBurstEnd := int(0.005 * fieldTestRate)
	rimFrames := int(0.160 * fieldTestRate)
	rL := make([]float32, rimFrames)
	rR := make([]float32, rimFrames)
	for n := 0; n < rimFrames; n++ {
		var s float32
		if n < rimBurstEnd {
			s = float32(math.Sin(2 * math.Pi * 4000 * float64(n) / fieldTestRate))
		}
		rL[n], rR[n] = rimBus.ProcessSample(0, s)
	}
	winStart, winEnd := int(0.035*fieldTestRate), int(0.115*fieldTestRate)
	eR, eL := windowEnergy(rR, winStart, winEnd), windowEnergy(rL, winStart, winEnd)
	target := int(0.0585 * fieldTestRate) // 56 ms tap + burst centre
	pk := peakNear(rR, target, int(0.006*fieldTestRate))
	pkWindow := windowEnergy(rR, int(0.050*fieldTestRate), int(0.065*fieldTestRate))
	pkRMS := math.Sqrt(pkWindow / float64(int(0.015*fieldTestRate)))
	pkAmp := math.Abs(float64(rR[pk]))
	crest := pkAmp / pkRMS
	t.Logf("V26 4 kHz right stand return: eR=%g eL=%g peakAt=%.1f ms amp=%g crest=%.2f", eR, eL, float64(pk)/fieldTestRate*1000, pkAmp, crest)
	if !(eR > 1.5*eL) {
		t.Fatalf("4 kHz stand return not right-dominant: eR=%g eL=%g, want eR > 1.5*eL", eR, eL)
	}
	if na := pk - target; na < -int(0.006*fieldTestRate) || na > int(0.006*fieldTestRate) {
		t.Fatalf("4 kHz stand return peak at frame %d, want near 56 ms tap (target %d ±6 ms)", pk, target)
	}
	if !(crest > 1.5) {
		t.Fatalf("4 kHz stand return crest = %.2f, want > 1.5 (crisp discrete tap)", crest)
	}

	// (b1) Concert opening timpani: 87.3+131 Hz mono burst, then silence.
	concertBus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
	timpEnd := int(0.180 * fieldTestRate)
	timpFrames := int(0.400 * fieldTestRate)
	oL := make([]float32, timpFrames)
	oR := make([]float32, timpFrames)
	for n := 0; n < timpFrames; n++ {
		var s float32
		if n < timpEnd {
			s = float32(0.5 * (math.Sin(2*math.Pi*87.3*float64(n)/fieldTestRate) + math.Sin(2*math.Pi*131*float64(n)/fieldTestRate)))
		}
		oL[n], oR[n] = concertBus.ProcessSample(s, s)
	}
	openStart, openEnd := int(0.010*fieldTestRate), int(0.170*fieldTestRate)
	openCorr := corrOf(oL, oR, openStart, openEnd)
	openLoss := monoLossDB(oL, oR, openStart, openEnd)
	t.Logf("V26 concert opening timpani corr=%.3f monoLoss=%.2f dB (10-170 ms)", openCorr, openLoss)
	if !(openCorr > 0) {
		t.Fatalf("concert opening timpani L/R correlation = %.3f, want positive", openCorr)
	}

	// (b2) Midrange bloom spread: mono 290-1500 Hz burst, then silence;
	// measure S/M of the pure late tail at 4.40-5.40 s.
	spreadBus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
	spreadFrames := int(5.5 * fieldTestRate)
	spreadBurstEnd := int(0.300 * fieldTestRate)
	bandFreqs := []float64{290, 440, 660, 1000, 1500}
	var midE, sideE float64
	spStart, spEnd := int(4.40*fieldTestRate), int(5.40*fieldTestRate)
	for n := 0; n < spreadFrames; n++ {
		var x float32
		if n < spreadBurstEnd {
			var v float64
			for _, f := range bandFreqs {
				v += math.Sin(2 * math.Pi * f * float64(n) / fieldTestRate)
			}
			x = float32(0.2 * v)
		}
		l, r := spreadBus.ProcessSample(x, x)
		if n >= spStart && n < spEnd {
			m := 0.5 * (float64(l) + float64(r))
			s := 0.5 * (float64(l) - float64(r))
			midE += m * m
			sideE += s * s
		}
	}
	if midE <= 0 {
		t.Fatalf("concert late midrange tail silent at 4.40-5.40 s: midE=%g", midE)
	}
	smDB := 10 * math.Log10(sideE/midE)
	t.Logf("V26 concert 290-1500 Hz tail 4.40-5.40 s: midE=%g sideE=%g S/M=%.2f dB", midE, sideE, smDB)
	if !(smDB > -7.0) {
		t.Fatalf("concert late tail S/M = %.2f dB, want > -7.0 dB", smDB)
	}

	// (b3) Sub-155 Hz residue still clears faster than midrange bloom.
	tailEnergy := func(freq, startSec, endSec float64) float64 {
		b := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
		total := int(2.6 * fieldTestRate)
		bEnd := int(0.300 * fieldTestRate)
		s, e := int(startSec*fieldTestRate), int(endSec*fieldTestRate)
		var en float64
		for n := 0; n < total; n++ {
			var x float32
			if n < bEnd {
				x = float32(math.Sin(2 * math.Pi * freq * float64(n) / fieldTestRate))
			}
			l, r := b.ProcessSample(x, x)
			if n >= s && n < e {
				en += float64(l)*float64(l) + float64(r)*float64(r)
			}
		}
		return en
	}
	midTail := tailEnergy(440, 0.8, 1.3)
	lowTail := tailEnergy(87.3, 0.8, 1.3)
	t.Logf("V26 concert tails 0.8-1.3 s: 440Hz=%g 87Hz=%g ratio=%.3f", midTail, lowTail, lowTail/midTail)
	if midTail <= 0 || !(lowTail < 0.5*midTail) {
		t.Fatalf("sub-155 Hz residue not clearing: 87 Hz tail %g vs 440 Hz %g, want < 50%%", lowTail, midTail)
	}

	// (c) Allocation-free hot paths in both views.
	if allocs := testing.AllocsPerRun(100, func() { fieldBus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("FieldViewField ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { concertBus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("FieldViewConcertHall ProcessSample allocs = %v, want 0", allocs)
	}
}

func v27CorrOf(oL, oR []float32, start, end int) float64 {
	var mL, mR float64
	for n := start; n < end; n++ {
		mL += float64(oL[n])
		mR += float64(oR[n])
	}
	cnt := float64(end - start)
	mL /= cnt
	mR /= cnt
	var cv, vL, vR float64
	for n := start; n < end; n++ {
		dl := float64(oL[n]) - mL
		dr := float64(oR[n]) - mR
		cv += dl * dr
		vL += dl * dl
		vR += dr * dr
	}
	if vL == 0 || vR == 0 {
		return 0
	}
	return cv / math.Sqrt(vL*vR)
}

func v27MonoLossDB(oL, oR []float32, start, end int) float64 {
	var monoE, stereoE float64
	for n := start; n < end; n++ {
		l, r := float64(oL[n]), float64(oR[n])
		m := 0.5 * (l + r)
		monoE += m * m
		stereoE += 0.5 * (l*l + r*r)
	}
	if monoE <= 0 || stereoE <= 0 {
		return 999
	}
	return -10 * math.Log10(monoE/stereoE)
}

func v27GoertzelPower(samples []float32, start, end int, freq float64) float64 {
	var re, im float64
	for n := start; n < end; n++ {
		phase := 2 * math.Pi * freq * float64(n-start) / fieldTestRate
		x := float64(samples[n])
		re += x * math.Cos(phase)
		im -= x * math.Sin(phase)
	}
	scale := 2 / float64(end-start)
	return (re*re + im*im) * scale * scale
}

// TestFieldBusV27ConcertHallNarrowbandChannelBalance verifies the v27
// Hadamard FDN readout/injection: a 300 ms multi-tone burst in the concert
// hall leaves a late tail (0.4-1.4 s) with no per-tone L/R lean, no
// concentrated 359-379 Hz cluster, and broadband side energy above -7 dB S/M.
func TestFieldBusV27ConcertHallNarrowbandChannelBalance(t *testing.T) {
	tones1 := []float64{200, 280, 300, 340, 360, 380, 400, 500}
	tones2 := []float64{290, 440, 660, 1000, 1500}
	tones := append(append([]float64{}, tones1...), tones2...)
	bus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
	frames := int(1.4 * fieldTestRate)
	burstEnd := int(0.300 * fieldTestRate)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float64
		if n < burstEnd {
			for _, f := range tones {
				s += 0.07 * math.Sin(2*math.Pi*f*float64(n)/fieldTestRate)
			}
		}
		outL[n], outR[n] = bus.ProcessSample(float32(s), float32(s))
	}
	start, end := int(0.4*fieldTestRate), int(1.4*fieldTestRate)
	var denom float64
	for _, f := range tones {
		pL := v27GoertzelPower(outL, start, end, f)
		pR := v27GoertzelPower(outR, start, end, f)
		if pL <= 0 || pR <= 0 {
			t.Fatalf("v27 tone %.0f Hz: Goertzel power L=%g R=%g, want positive", f, pL, pR)
		}
		diffDB := math.Abs(10 * math.Log10(pR/pL))
		t.Logf("v27 concert tone %.0f Hz L/R diff = %.2f dB", f, diffDB)
		if diffDB > 2.5 {
			t.Fatalf("v27 tone %.0f Hz L/R Goertzel diff = %.2f dB, want <= 2.5 dB", f, diffDB)
		}
		if f >= 155 && f <= 1000 {
			denom += 0.5 * (pL + pR)
		}
	}
	var cluster float64
	for _, f := range []float64{359, 364, 369, 374, 379} {
		cluster += 0.5 * (v27GoertzelPower(outL, start, end, f) + v27GoertzelPower(outR, start, end, f))
	}
	share := 100 * cluster / (denom + cluster)
	t.Logf("v27 concert 359-379 Hz cluster share = %.2f%%", share)
	if share > 25 {
		t.Fatalf("v27 359-379 Hz cluster share = %.2f%%, want <= 25%% of 155-1000 Hz", share)
	}
	var monoE, sideE float64
	for n := start; n < end; n++ {
		l, r := float64(outL[n]), float64(outR[n])
		m := 0.5 * (l + r)
		sd := 0.5 * (l - r)
		monoE += m * m
		sideE += sd * sd
	}
	smDB := 10 * math.Log10(sideE/monoE)
	t.Logf("v27 concert broadband S/M = %.2f dB", smDB)
	if !(smDB > -7.0) {
		t.Fatalf("v27 concert broadband S/M = %.2f dB, want > -7.0 dB", smDB)
	}
}

// TestSectionStageV27Quad4BatteryDecayBalance verifies the v27 Quad 4
// battery wet-pan compression: a right-panned battery burst keeps its
// attack bias but decays channel-balanced and mono-coherent.
func TestSectionStageV27Quad4BatteryDecayBalance(t *testing.T) {
	seats := DefaultBandSeats()
	seats[RankBattery].Pan = 0.34
	stage := mustSectionStage(t, seats, DefaultBandFieldConfig(), 0)
	frames := int(0.250 * fieldTestRate)
	burstEnd := int(0.030 * fieldTestRate)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float32
		if n < burstEnd {
			s = float32(math.Sin(2 * math.Pi * 196 * float64(n) / fieldTestRate))
		}
		var in [RankGroupCount][2]float32
		in[RankBattery] = [2]float32{s, s}
		outL[n], outR[n] = stage.ProcessRanks(in)
	}
	attackEnd := int(0.030 * fieldTestRate)
	eL := windowEnergy(outL, 0, attackEnd)
	eR := windowEnergy(outR, 0, attackEnd)
	t.Logf("v27 Quad4 battery attack 0-30ms L=%g R=%g", eL, eR)
	if !(eR > eL) {
		t.Fatalf("v27 Quad4 battery attack: R energy %g not > L energy %g (right bias lost)", eR, eL)
	}
	// Measure wet decay after RankBattery arrival (15.5 ms) + direct burst (30 ms)
	// + SectionStage 4..22 ms ground taps finish (at 67.5 ms): 75-190 ms.
	start, end := int(0.075*fieldTestRate), int(0.190*fieldTestRate)
	dL := windowEnergy(outL, start, end)
	dR := windowEnergy(outR, start, end)
	if dL <= 0 || dR <= 0 {
		t.Fatalf("v27 Quad4 battery decay: L=%g R=%g, want positive", dL, dR)
	}
	diffDB := math.Abs(10 * math.Log10(dR/dL))
	corr := v27CorrOf(outL, outR, start, end)
	loss := v27MonoLossDB(outL, outR, start, end)
	t.Logf("v27 Quad4 battery decay 75-190ms diff=%.2f dB corr=%.3f monoLoss=%.2f dB", diffDB, corr, loss)
	if !(corr >= 0.40) {
		t.Fatalf("v27 Quad4 battery decay corr = %.3f, want >= 0.40", corr)
	}
	if !(loss <= 1.5) {
		t.Fatalf("v27 Quad4 battery decay mono loss = %.2f dB, want <= 1.5 dB", loss)
	}
}

// TestFieldBusV27FieldTailMonoVsFarWidth verifies the v27 field tail
// low-mid side attenuation: a sustained low-mid pitched burst keeps a
// mono-safe tail beyond 400 ms, and the hot paths stay allocation-free.
func TestFieldBusV27FieldTailMonoVsFarWidth(t *testing.T) {
	cfg := DefaultBandFieldConfig()
	bus := NewFieldBus(fieldTestRate, cfg)
	tones := []float64{180, 196, 220}
	frames := fieldTestRate
	burstEnd := int(0.300 * fieldTestRate)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	for n := 0; n < frames; n++ {
		var s float64
		if n < burstEnd {
			for _, f := range tones {
				s += 0.2 * math.Sin(2*math.Pi*f*float64(n)/fieldTestRate)
			}
		}
		outL[n], outR[n] = bus.ProcessSample(float32(s), float32(s))
	}
	// Measure true late tail (0.65-1.10s, after 336ms far bowl finishes at 636ms).
	frames = int(1.15 * fieldTestRate)
	outL = make([]float32, frames)
	outR = make([]float32, frames)
	bus.Reset()
	for n := 0; n < frames; n++ {
		var s float64
		if n < burstEnd {
			for _, f := range tones {
				s += 0.2 * math.Sin(2*math.Pi*f*float64(n)/fieldTestRate)
			}
		}
		outL[n], outR[n] = bus.ProcessSample(float32(s), float32(s))
	}
	start, end := int(0.650*fieldTestRate), int(1.100*fieldTestRate)
	loss := v27MonoLossDB(outL, outR, start, end)
	t.Logf("v27 field tail mono loss 650-1100ms = %.2f dB", loss)
	if !(loss <= 1.6) {
		t.Fatalf("v27 field tail mono loss = %.2f dB, want <= 1.6 dB", loss)
	}
	stage := mustSectionStage(t, DefaultBandSeats(), cfg, 0)
	var frame [RankGroupCount][2]float32
	frame[RankBattery] = [2]float32{0.25, -0.25}
	bus.ProcessSample(0.25, -0.25)
	stage.ProcessRanks(frame)
	if allocs := testing.AllocsPerRun(100, func() { bus.ProcessSample(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("v27 ProcessSample allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { stage.ProcessRanks(frame) }); allocs != 0 {
		t.Fatalf("v27 ProcessRanks allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { bus.SetConfig(cfg) }); allocs != 0 {
		t.Fatalf("v27 SetConfig allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() { stage.SetFieldConfig(cfg) }); allocs != 0 {
		t.Fatalf("v27 SetFieldConfig allocs = %v, want 0", allocs)
	}
}

// Equal power in the two channels can hide cancellation when the two
// channels are summed. Check the pitch itself in the late hall return.
func TestConcertHallLowMidMonoFold(t *testing.T) {
	const start, end = fieldTestRate / 2, 3 * fieldTestRate / 2
	for _, freq := range []float64{290, 369, 440} {
		bus := NewFieldBus(fieldTestRate, DefaultConcertHallConfig())
		left, right, mid := make([]float32, end), make([]float32, end), make([]float32, end)
		for n := 0; n < end; n++ {
			var x float32
			if n < fieldTestRate/3 {
				x = float32(0.35 * math.Sin(2*math.Pi*freq*float64(n)/fieldTestRate))
			}
			left[n], right[n] = bus.ProcessSample(x, x)
			mid[n] = (left[n] + right[n]) * 0.5
		}
		energy := func(y []float32) float64 {
			// The diffuse return can shift a peak a few hertz either side.
			var total float64
			for f := freq - 10; f <= freq+10; f++ {
				total += v27GoertzelPower(y, start, end, f)
			}
			return total
		}
		stereo, mono := (energy(left)+energy(right))/2, energy(mid)
		if stereo <= 0 || mono < 0.5*stereo {
			t.Errorf("%.0f Hz fold-down loses more than 3 dB: mono=%g stereo=%g", freq, mono, stereo)
		}
	}
}
