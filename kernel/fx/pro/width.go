package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

type WidthParams struct {
	Enabled     bool
	Amount      float64 // 0 = mono, 1 = unity, 2 = twice the side level
	BassMonoHz  float64 // 0 bypasses the side highpass; otherwise 20..500 Hz
	MonoGuardDB float64 // 0 bypasses the guard; otherwise 1..12 dB of mono loss
}

// Width preserves the mid signal exactly. A two-pole Butterworth side
// highpass optionally centers bass without filtering the mid signal.
type Width struct {
	amount float64
	filter biquad
	bass   bool
	guard  monoGuard
}

type monoGuard struct {
	ratio, average, attack, release float64
	midPower, sidePower, gain       float64
}

// Validate checks WidthParams bounds.
func (p WidthParams) Validate() error {
	if !finite(p.Amount) || !finite(p.BassMonoHz) || p.Amount < 0 || p.Amount > 2 ||
		p.BassMonoHz != 0 && (p.BassMonoHz < 20 || p.BassMonoHz > 500) ||
		!finite(p.MonoGuardDB) || p.MonoGuardDB != 0 && (p.MonoGuardDB < 1 || p.MonoGuardDB > 12) {
		return ErrParams
	}
	return nil
}

func NewWidth(sampleRate int, p WidthParams) (*Width, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	w := &Width{amount: p.Amount, bass: p.BassMonoHz != 0}
	if w.bass {
		w.filter = designBand(sampleRate, Band{Type: Highpass, FrequencyHz: p.BassMonoHz, Q: 1 / math.Sqrt2})
	}
	if p.MonoGuardDB != 0 {
		// Stereo power = mid power + side power. A loss of D dB on
		// folding down permits a side/mid power ratio of 10^(D/10)-1.
		rate := float64(sampleRate)
		w.guard = monoGuard{
			ratio:   detmath.Pow(10, p.MonoGuardDB/10) - 1,
			average: 1 - detmath.Exp(-1/(.025*rate)),
			attack:  1 - detmath.Exp(-1/(.012*rate)),
			release: 1 - detmath.Exp(-1/(.24*rate)),
			gain:    1,
		}
	}
	return w, nil
}

func (w *Width) Process(left, right float32) (float32, float32) {
	if w.amount == 1 && !w.bass && w.guard.ratio == 0 {
		return left, right
	}
	mid := float64((float64(left) + float64(right)) * .5)
	side := float64((float64(left) - float64(right)) * .5)
	if w.bass {
		side = w.filter.process(side, 0)
	}
	side = float64(side * w.amount)
	if w.guard.ratio != 0 {
		side = w.guard.process(mid, side)
	}
	return float32(mid + side), float32(mid - side)
}

func (g *monoGuard) process(mid, side float64) float64 {
	g.midPower = clean(g.midPower + float64(g.average*(float64(mid*mid)-g.midPower)))
	g.sidePower = clean(g.sidePower + float64(g.average*(float64(side*side)-g.sidePower)))
	limit := g.ratio * g.midPower
	target := 1.0
	if g.sidePower > limit && g.sidePower > 1e-12 {
		// Purely anti-phase material has no center to recover. Keep at
		// least half the side amplitude so it remains audible in stereo.
		target = math.Sqrt(max(.25, limit/g.sidePower))
	}
	speed := g.release
	if target < g.gain {
		speed = g.attack
	}
	g.gain += float64(speed * (target - g.gain))
	return float64(side * g.gain)
}

func (w *Width) Reset() {
	w.filter.z1, w.filter.z2 = [2]float64{}, [2]float64{}
	w.guard.midPower, w.guard.sidePower, w.guard.gain = 0, 0, 1
}

func (w *Width) LatencyFrames() int { return 0 }
