package sample

import (
	"math"
	"strconv"
	"testing"
)

// Offsets exercise unaligned reads and non-table phases. The short families
// include a 54-tap filter that cannot be handled in groups of four.
func TestStereoInterpolationAllBanks(t *testing.T) {
	var left, right [1024]float32
	for i := range left {
		left[i] = float32(math.Sin(float64(i) * .7))
		right[i] = float32(math.Cos(float64(i) * .33))
	}
	prepareBanks()
	v := Voice{region: Region{Left: left[:], Right: right[:], End: len(left)}}
	for _, family := range []int{FilterTapsFull, FilterTaps48, FilterTaps32} {
		prepareFamily(family)
		for _, ratio := range []float64{1, 1.125, 1.25, 1.5, 2, 3, 4, 8} {
			if ratio > maxFamilyRatio(family) {
				break
			}
			v.bank = bankIn(family, ratio)
			for i := 0; i < 64; i++ {
				v.phase = float64(512+i) + float64(i*16+1)/1025
				l, r := v.interpolate()
				wantL, wantR := genericInterpolate(&v)
				if math.Float64bits(l) != math.Float64bits(wantL) || math.Float64bits(r) != math.Float64bits(wantR) {
					t.Fatalf("%d taps at %v: got (%v, %v), want (%v, %v)", v.bank.taps, v.phase, l, r, wantL, wantR)
				}
			}
		}
	}
}

func BenchmarkStereoInterpolation(b *testing.B) {
	prepareBanks()
	var left, right [2048]float32
	for i := range left {
		left[i], right[i] = float32(i)/2048, float32(2048-i)/2048
	}
	for _, ratio := range []float64{1, 1.125, 2, 8} {
		v := Voice{bank: bankFor(ratio), region: Region{Left: left[:], Right: right[:], End: len(left)}}
		b.Run(strconv.Itoa(v.bank.taps), func(b *testing.B) {
			v.phase = 512.123
			b.ReportAllocs()
			for b.Loop() {
				v.interpolate()
				v.phase += .987
				if v.phase >= 1536 {
					v.phase -= 1024
				}
			}
		})
	}
}

// genericInterpolate keeps the frame-mapping path as an independent oracle.
// It includes zero padding, crossfade rounding, and periodic loop mapping.
func genericInterpolate(v *Voice) (float64, float64) {
	bank := v.bank
	base := int(v.phase)
	position := (v.phase - float64(base)) * phases
	index := int(position)
	fraction := position - float64(index)
	row := bank.coeff[index*bank.taps : (index+1)*bank.taps]
	next := bank.coeff[(index+1)*bank.taps : (index+2)*bank.taps]
	first := base - bank.taps/2 + 1
	var left, right float64
	for i, a := range row {
		c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
		l, r := genericFrame(v, first+i)
		left += float64(float64(l) * c)
		right += float64(float64(r) * c)
	}
	return left, right
}

// Keep the original per-frame mapping and blend arithmetic independent from
// all optimized branches, so the oracle cannot silently acquire a fast path.
func genericFrame(v *Voice, index int) (float32, float32) {
	r := &v.region
	if r.Loop && (index >= r.LoopEnd || (v.looped && index < r.LoopStart+r.Crossfade)) {
		length := r.LoopEnd - r.LoopStart - r.Crossfade
		index = (index - r.LoopStart - r.Crossfade) % length
		if index < 0 {
			index += length
		}
		index += r.LoopStart + r.Crossfade
	}
	if index < r.Start || index >= r.End {
		return 0, 0
	}
	left := r.Left[index]
	right := left
	if len(r.Right) != 0 {
		right = r.Right[index]
	}
	if r.Crossfade > 0 && index >= r.LoopEnd-r.Crossfade && index < r.LoopEnd {
		head := r.LoopStart + index - (r.LoopEnd - r.Crossfade)
		blend := float64(index-(r.LoopEnd-r.Crossfade)) / float64(r.Crossfade)
		left = float32(float64(left)*(1-blend) + float64(r.Left[head])*blend)
		h := r.Left[head]
		if len(r.Right) != 0 {
			h = r.Right[head]
		}
		right = float32(float64(right)*(1-blend) + float64(h)*blend)
	}
	return left, right
}

func TestCrossfadedLoopSRCMatchesGenericMapping(t *testing.T) {
	var left, right [2049]float32
	seed := uint32(0x47ace109)
	for i := range left {
		seed = seed*1664525 + 1013904223
		left[i] = float32(int32(seed>>8)-(1<<23)) / (1 << 24)
		seed = seed*1664525 + 1013904223
		right[i] = float32(int32(seed>>8)-(1<<23)) / (1 << 24)
	}
	comparisons := 0
	for _, stereo := range []bool{false, true} {
		for _, fade := range []int{0, 1, 31, 256, 700, 771} {
			region := Region{Left: left[:], SampleRate: 48000, RootKey: 60, Start: 9, End: 2043, Loop: true, LoopStart: 257, LoopEnd: 1800, Crossfade: fade}
			if stereo {
				region.Right = right[:]
			}
			for _, ratio := range []float64{.125, .25, .75, 1, math.Exp2(1. / 12), 1.125, 1.25, 1.5, 2, 3, 4, 8} {
				v, err := New(48000, region)
				if err != nil {
					t.Fatal(err)
				}
				v.ratio, v.bank = ratio, bankFor(ratio)
				for _, looped := range []bool{false, true} {
					v.looped = looped
					// Every source position includes intro, both loop limits, and
					// every FIR-window transition at the crossfade boundaries.
					for base := 0; base <= len(left); base++ {
						for _, fraction := range []float64{0, .25, .375, .99999} {
							v.phase = float64(base) + fraction
							l, r := v.interpolate()
							wantL, wantR := genericInterpolate(v)
							if math.Float64bits(l) != math.Float64bits(wantL) || math.Float64bits(r) != math.Float64bits(wantR) {
								t.Fatalf("stereo=%v fade=%d ratio=%g looped=%v phase=%g optimized=(%016x,%016x) generic=(%016x,%016x)", stereo, fade, ratio, looped, v.phase, math.Float64bits(l), math.Float64bits(r), math.Float64bits(wantL), math.Float64bits(wantR))
							}
							comparisons++
						}
					}
				}
			}
		}
	}
	t.Logf("crossfaded loop FIR comparisons=%d all_float64_bits_identical=true", comparisons)
}

func TestCrossfadedLoopRenderAllocations(t *testing.T) {
	pcm := make([]float32, 4096)
	for i := range pcm {
		pcm[i] = float32((i*17)%101-50) / 100
	}
	r := Region{Left: pcm, Right: pcm, SampleRate: 48000, RootKey: 60, End: len(pcm), Loop: true, LoopStart: 300, LoopEnd: 4000, Crossfade: 512}
	v, err := New(48000, r)
	if err != nil {
		t.Fatal(err)
	}
	if allocations := testing.AllocsPerRun(100, func() {
		v.Reset()
		if err := v.NoteOn(61, 102); err != nil {
			t.Fatal(err)
		}
		for range 8192 {
			v.NextStereo()
		}
		v.NoteOff()
		for range 128 {
			v.NextStereo()
		}
	}); allocations != 0 {
		t.Fatalf("crossfaded loop trigger/render allocations=%g", allocations)
	}
}

// Sequential playback and SeekFrames must land on the same phase and
// looped state, around the first wrap, later wraps and backward seeks.
// After the first wrap the loop period is shortened by the crossfade.
func TestSeekFramesMatchesSequentialLoopPlayback(t *testing.T) {
	const frames = 240
	pcm := make([]float32, 64)
	for i := range pcm {
		pcm[i] = float32((i*29)%97-48) / 64
	}
	cases := []struct {
		name                 string
		region               Region
		ratio                float64
		note                 uint8
		exactPhase, exactPCM bool
	}{
		{name: "brief example unity", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, End: 32, Loop: true, LoopStart: 0, LoopEnd: 8, Crossfade: 2}, ratio: 1, note: 60, exactPhase: true, exactPCM: true},
		{name: "nonzero loop start fractional", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, Start: 3, End: 48, Loop: true, LoopStart: 11, LoopEnd: 29, Crossfade: 4}, ratio: 1.5, note: 60, exactPhase: true, exactPCM: true},
		{name: "nonzero loop start slow", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, Start: 3, End: 48, Loop: true, LoopStart: 11, LoopEnd: 29, Crossfade: 4}, ratio: .75, note: 60, exactPhase: true, exactPCM: true},
		{name: "no crossfade at loop start", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, End: 48, Loop: true, LoopStart: 0, LoopEnd: 16}, ratio: 1.25, note: 60, exactPhase: true, exactPCM: true},
		{name: "maximum crossfade", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, Start: 2, End: 48, Loop: true, LoopStart: 10, LoopEnd: 26, Crossfade: 8}, ratio: 2.5, note: 60, exactPhase: true, exactPCM: true},
		{name: "pitched fractional", region: Region{Left: pcm, SampleRate: 48000, RootKey: 60, Start: 5, End: 48, Loop: true, LoopStart: 9, LoopEnd: 27, Crossfade: 3}, note: 61},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newVoice := func() *Voice {
				v, err := New(48000, tc.region)
				if err != nil {
					t.Fatal(err)
				}
				if err := v.NoteOn(tc.note, 127); err != nil {
					t.Fatal(err)
				}
				if tc.ratio != 0 {
					v.ratio, v.bank = tc.ratio, bankFor(tc.ratio)
				}
				return v
			}
			seq := newVoice()
			type snapshot struct {
				phase  float64
				looped bool
			}
			snaps := make([]snapshot, frames+1)
			wantL, wantR := make([]float32, frames+16), make([]float32, frames+16)
			for k := 0; k < frames; k++ {
				snaps[k] = snapshot{seq.phase, seq.looped}
				wantL[k], wantR[k] = seq.NextStereo()
			}
			snaps[frames] = snapshot{seq.phase, seq.looped}

			check := func(v *Voice, k int) {
				if tc.exactPhase {
					if math.Float64bits(v.phase) != math.Float64bits(snaps[k].phase) {
						t.Fatalf("seek %d: phase %v, sequential %v", k, v.phase, snaps[k].phase)
					}
				} else if math.Abs(v.phase-snaps[k].phase) > 1e-9 {
					t.Fatalf("seek %d: phase %v, sequential %v", k, v.phase, snaps[k].phase)
				}
				if v.looped != snaps[k].looped {
					t.Fatalf("seek %d: looped %v, sequential %v (phase %v)", k, v.looped, snaps[k].looped, v.phase)
				}
			}
			sought := newVoice()
			for k := 0; k <= frames; k++ {
				sought.SeekFrames(int64(k))
				check(sought, k)
			}
			// Backward seeks restore the pre-wrap state, then forward again.
			for k := frames; k >= 0; k-- {
				sought.SeekFrames(int64(k))
				check(sought, k)
			}
			// PCM after a random-access seek matches sequential playback.
			for _, k := range []int{0, 1, 5, 17, 40, 63, 100, 199} {
				sought.SeekFrames(int64(k))
				for j := 0; j < 8; j++ {
					l, r := sought.NextStereo()
					if tc.exactPCM {
						if math.Float32bits(l) != math.Float32bits(wantL[k+j]) || math.Float32bits(r) != math.Float32bits(wantR[k+j]) {
							t.Fatalf("seek %d frame %d: got (%g,%g), sequential (%g,%g)", k, j, l, r, wantL[k+j], wantR[k+j])
						}
					} else if math.Abs(float64(l-wantL[k+j])) > 1e-5 || math.Abs(float64(r-wantR[k+j])) > 1e-5 {
						t.Fatalf("seek %d frame %d: got (%g,%g), sequential (%g,%g)", k, j, l, r, wantL[k+j], wantR[k+j])
					}
				}
			}
		})
	}
}

// The brief's concrete example: [0,8) with a two-frame crossfade at unity
// rate reaches source frame 4 after ten output frames.
func TestSeekFramesBriefExample(t *testing.T) {
	pcm := make([]float32, 8)
	for i := range pcm {
		pcm[i] = float32(i + 1)
	}
	v, err := New(48000, Region{Left: pcm, SampleRate: 48000, RootKey: 60, End: 8, Loop: true, LoopStart: 0, LoopEnd: 8, Crossfade: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.NoteOn(60, 127); err != nil {
		t.Fatal(err)
	}
	v.SeekFrames(10)
	if v.phase != 4 || !v.looped {
		t.Fatalf("seek 10 into [0,8) crossfade 2: phase=%v looped=%v, want 4,true", v.phase, v.looped)
	}
	v.SeekFrames(3)
	if v.phase != 3 || v.looped {
		t.Fatalf("backward seek 3: phase=%v looped=%v, want 3,false", v.phase, v.looped)
	}
}
