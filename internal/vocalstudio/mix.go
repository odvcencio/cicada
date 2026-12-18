package vocalstudio

import (
	"context"
	"fmt"
	"math"

	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

// Stretch first, then transpose by resampling. This keeps the chosen phrase
// duration independent of its nominal pitch. Individual fans drift around it.
func prepare(ctx context.Context, a recording.Audio, c Cue, pitch int) ([]float32, error) {
	start, end := c.Start*a.Rate/1000, len(a.PCM)
	if c.End != 0 {
		end = c.End * a.Rate / 1000
	}
	if start >= end || end > len(a.PCM) {
		return nil, fmt.Errorf("trim outside recording")
	}
	src := a.PCM[start:end]
	length := c.Length
	if length == 0 {
		length = 100
	}
	n := int(float64(len(src))*float64(length)/100*detmath.Exp2(float64(pitch)/1200) + .5)
	if n == len(src) {
		return src, nil
	}
	cfg := elastic.Config{Rate: a.Rate, SourceFrames: int64(len(src)), TargetFrames: int64(n), Anchors: []elastic.Anchor{{}, {Source: int64(len(src)), Target: int64(n)}}}
	if n < 1 || n > 2*len(src) || 2*n < len(src) {
		return nil, fmt.Errorf("combined length and transposition require more than 2x stretch")
	}
	dst := make([]float32, n)
	err := elastic.Render(ctx, cfg, func(_ context.Context, i int64, b []float32) error { copy(b, src[i:]); return nil }, func(_ context.Context, i int64, b []float32) error { copy(dst[i:], b); return nil })
	return dst, err
}

type mixer struct {
	pcm           [][2]float32
	seed          uint32
	work          int64
	vocoderFrames int64
}

// Process each trimmed take once per cue. The carrier keeps its MIDI root
// when the singer is transposed. Crowd detuning still spreads the result.
func (m *mixer) vocode(ctx context.Context, src []float32, sr int, c Cue, pitch int) ([]float32, error) {
	step := float64(sr) / rate * detmath.Exp2(float64(pitch)/1200)
	speech := int(float64(len(src)) / step)
	// A detuned voice may consume the processed take faster than real time.
	available := int(float64(len(m.pcm)-48*c.At)*detmath.Exp2(float64(c.Detune)/1200) + 1)
	// Keep enough silence after the phrase for the longest configured release,
	// including patches that turn on the effect after a dry start.
	release := c.Vocoder.Release
	for _, change := range c.VocoderChanges {
		release = max(release, change.Patch.Release)
	}
	n := min(available, speech+4*release*(rate/1000))
	m.vocoderFrames += int64(n)
	if m.vocoderFrames > 24<<20 {
		return nil, fmt.Errorf("session exceeds 24 Mi frames of vocoder processing")
	}
	var processor vocoder.Processor
	processor.Init(rate, *c.Vocoder)
	dst := make([]float32, n)
	changeIndex := 0
	for i := range dst {
		if i%4096 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var x float32
		if i < speech {
			x = interpolate(src, float64(i)*step)
		}
		if changeIndex < len(c.VocoderChanges) && i == c.VocoderChanges[changeIndex].Frame {
			processor.Configure(c.VocoderChanges[changeIndex].Patch)
			changeIndex++
		}
		dst[i] = processor.Tick(x)
	}
	return dst, nil
}

func interpolate(x []float32, v float64) float32 {
	j := int(v)
	return x[j] + float32(float32(v-float64(j))*(x[min(j+1, len(x)-1)]-x[j]))
}

func (m *mixer) rand() float64 {
	m.seed = m.seed*1664525 + 1013904223
	return float64(m.seed>>8) / 16777216
}

func (m *mixer) add(ctx context.Context, x []float32, sr int, c Cue, pitch int) error {
	pos := 48*c.At + int(m.rand()*float64(c.Spread*48))
	pan := min(1., max(-1., (float64(c.Pan)+(2*m.rand()-1)*float64(c.Width))*.01))
	cents := float64(pitch) + (m.rand()+m.rand()-1)*float64(c.Detune)
	step := float64(sr) / rate * detmath.Exp2(cents/1200)
	gain := detmath.Exp10(float64(c.Gain)/20) / math.Sqrt(float64(max(c.People, 1)))
	if c.People > 1 {
		gain *= .72 + .48*m.rand()
	}
	l, r := float32(gain*math.Sqrt(1-pan)), float32(gain*math.Sqrt(1+pan))
	n := min(len(m.pcm)-pos, int(float64(len(x))/step))
	if n <= 0 {
		return nil
	}
	m.work += int64(n)
	if m.work > 320000000 {
		return fmt.Errorf("crowd exceeds 320 million mixed frames")
	}
	// Distant voices lose more top end. The PA has a narrower passband.
	cutoff := min(16000., float64(sr)*.46)
	if c.People > 1 {
		cutoff = min(cutoff, 2400+5200*m.rand())
	}
	if c.PA {
		cutoff = 4900
	}
	coeff := float32(1 - detmath.Exp(-2*math.Pi*cutoff/rate))
	var low, dc float32
	for i := 0; i < n; i++ {
		if i%16384 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		a := interpolate(x, float64(i)*step)
		low += float32(coeff * (a - low))
		y := low
		if c.PA {
			dc += float32(.024 * (low - dc))
			y = detmath.Tanh32((low-dc)*2) * .72
		}
		y *= float32(min(144, i, n-1-i)) / 144
		frame := &m.pcm[pos+i]
		frame[0] += float32(l * y)
		frame[1] += float32(r * y)
	}
	return nil
}

func (m *mixer) finish(room int) {
	// Cross-fed stadium wall returns with unequal distances on each side.
	var damp [2]float32
	var peak float32
	wet := float32(room) * .01
	for i := range m.pcm {
		for ch := range 2 {
			y := m.pcm[i][ch]
			if wet > 0 {
				var echo float32
				if j := i - 3613 - ch*557; j >= 0 {
					echo += float32(.28 * m.pcm[j][ch])
				}
				if j := i - 6431 + ch*953; j >= 0 {
					echo += float32(.33 * m.pcm[j][1-ch])
				}
				if j := i - 10703 - ch*1541; j >= 0 {
					echo += float32(.26 * m.pcm[j][ch])
				}
				damp[ch] += float32(.29 * (echo - damp[ch]))
				y += float32(wet * damp[ch])
			}
			m.pcm[i][ch] = y
			peak = max(peak, y, -y)
		}
	}
	gain := float32(.8) / max(.8, peak)
	for i := range m.pcm {
		g := gain * float32(min(1440, len(m.pcm)-1-i)) / 1440
		for ch := range 2 {
			m.pcm[i][ch] *= g
		}
	}
}
