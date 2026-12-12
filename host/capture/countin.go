package capture

import "m31labs.dev/cicada/kernel/seq"

// CountIn uses the engine's integer clock and clicks the beats of the meter
// map's first bar.
// DefaultCountIn is one bar; zero bars skips it.
type CountIn struct {
	Frames int64
	beats  [maxCountInClicks]int64
	count  int
	perBar int // beats in a bar; the first of each is accented
}

// Click is one count-in pulse from a CountIn's native schedule. Frame is the
// absolute frame it starts on, Amplitude its (positive) level and Frames its
// pulse length before a renderer clips it to its block, as click does. A
// renderer alternates the sign from the first frame: frame Frame+k carries
// Amplitude when k is even and -Amplitude when k is odd.
type Click struct {
	Frame     int64
	Amplitude float32
	Frames    int
}

// maxCountInClicks is the longest count-in the language allows: 8 bars of a
// meter with the largest numerator, 32 beats.
const maxCountInClicks = 8 * 32

const (
	countInPulseFrames     = 32
	countInAccentAmplitude = float32(0.2)
	countInPlainAmplitude  = float32(0.12)
)

func (c CountIn) amplitude(beat int) float32 {
	if c.perBar > 0 && beat%c.perBar == 0 {
		return countInAccentAmplitude
	}
	return countInPlainAmplitude
}

// DefaultCountIn is one bar of the meter map's first bar.
func DefaultCountIn(meterMap seq.MeterMap, rate int, bpmMilli int64) (CountIn, error) {
	return NewCountIn(meterMap, rate, bpmMilli, 1)
}

// NewCountIn clicks the beats of bars bars of the meter map's first bar.
func NewCountIn(meterMap seq.MeterMap, rate int, bpmMilli int64, bars int) (CountIn, error) {
	if bars < 0 || bars > 8 {
		return CountIn{}, seq.Error("count-in must be 0 to 8 bars")
	}
	clock, err := seq.NewClock(rate, bpmMilli)
	if err != nil {
		return CountIn{}, err
	}
	perBar := int(meterMap.BeatsInBar(0))
	if bars*perBar > maxCountInClicks {
		return CountIn{}, seq.Error("count-in has more clicks than a meter can have")
	}
	c := CountIn{Frames: clock.SampleAtTick(meterMap.BarStart(int64(bars))), count: bars * perBar, perBar: perBar}
	for beat := 0; beat < c.count; beat++ {
		c.beats[beat] = clock.SampleAtTick(int64(beat) * meterMap.BeatTicks(0))
	}
	return c, nil
}

// Clicks returns a setup-only copy of the native click schedule: one Click
// per beat, with the same frames, accents and clipped 32-frame pulse click
// renders. It allocates, so call it while setting up, not from an audio
// callback; mutating the result does not affect the CountIn.
func (c CountIn) Clicks() []Click {
	clicks := make([]Click, c.count)
	for beat := 0; beat < c.count; beat++ {
		clicks[beat] = Click{Frame: c.beats[beat], Amplitude: c.amplitude(beat), Frames: countInPulseFrames}
	}
	return clicks
}

// click adds a short, deterministic count-in pulse to an already cleared output.
func (c CountIn) click(output [][]float32, cursor int64, frames int) {
	for beat := 0; beat < c.count; beat++ {
		start := c.beats[beat] - cursor
		for i := max(int64(0), start); i < min(int64(frames), start+countInPulseFrames); i++ {
			level := c.amplitude(beat)
			if (i-start)&1 != 0 {
				level = -level
			}
			for _, ch := range output {
				if i < int64(len(ch)) {
					ch[i] = level
				}
			}
		}
	}
}
