//go:build !tinygo

package engine

import (
	"math"

	"m31labs.dev/cicada/kernel/fx/convolution"
	"m31labs.dev/cicada/kernel/mix"
)

// ConvolutionInsertParams describes a convolution reverb insert on a track or
// bus. The impulse response is a procedural preset (hall, plate, room, chamber
// or spring), built when the engine is created. Mix is the wet share from 0 to
// 1; Partition is the block size in frames (a power of two, 64 to 2048), and
// it is also the insert's latency.
type ConvolutionInsertParams struct {
	Preset    string
	Mix       float64
	Partition int
}

// Validate reports a refusal that names the setting.
func (p ConvolutionInsertParams) Validate() error {
	if !convolution.ValidPreset(p.Preset) {
		return engineError("convolution preset must be one of hall, plate, room, chamber, spring")
	}
	if math.IsNaN(p.Mix) || p.Mix < 0 || p.Mix > 1 {
		return engineError("convolution mix must be 0 to 1")
	}
	if p.Partition < 64 || p.Partition > 2048 || p.Partition&(p.Partition-1) != 0 {
		return engineError("convolution partition must be a power of two from 64 to 2048 frames")
	}
	return nil
}

// convolutionInsert is the insert stage. It mixes dry and wet by the law of
// the master convolution (project.masterConvolution): the dry signal is
// delayed by the wet path's latency, and each product is rounded to float32
// before the sum, so no fused multiply-add can change a bit.
type convolutionInsert struct {
	wet    *convolution.Reverb
	dry    *mix.Delay
	amount float32
}

func newConvolutionInsert(rate int, p ConvolutionInsertParams) (*convolutionInsert, error) {
	left, right, err := convolution.SynthesizePreset(p.Preset, rate)
	if err != nil {
		return nil, engineError(err.Error())
	}
	wet, err := convolution.New(rate, left, right, p.Partition)
	if err != nil {
		return nil, engineError(err.Error())
	}
	dry, err := mix.NewDelay(wet.LatencyFrames())
	if err != nil {
		return nil, engineError(err.Error())
	}
	return &convolutionInsert{wet: wet, dry: dry, amount: float32(p.Mix)}, nil
}

func (c *convolutionInsert) Process(l, r float32) (float32, float32) {
	wl, wr := c.wet.Process(l, r)
	dl, dr := c.dry.Process(l, r)
	return float32(dl*(1-c.amount)) + float32(wl*c.amount), float32(dr*(1-c.amount)) + float32(wr*c.amount)
}

func (c *convolutionInsert) Reset() { c.wet.Reset(); c.dry.Reset() }
