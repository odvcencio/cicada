//go:build !tinygo

package pro

// EQChannel names the signal an equalizer filters: the stereo pair (the
// existing EQ), or the mid or the side channel of a mid/side split.
type EQChannel uint8

const (
	EQChannelStereo EQChannel = iota
	EQChannelMid
	EQChannelSide
)

// MSEQ is an EQ that filters the mid channel or the side channel and leaves
// the other alone. It shares the EQ's four bands and its biquads; the filtered
// channel passes through them once, as a mono signal, instead of the left and
// right channels passing through twice.
//
// Encode and decode. For float32 samples l and r, in float64:
//
//	mid  = (l + r) * 0.5
//	side = (l - r) * 0.5
//	l'   = float32(mid + side)
//	r'   = float32(mid - side)
//
// With nothing changed this returns l and r bit for bit whenever the two
// samples' binary exponents differ by at most 28 (a ratio under 2^28, 168 dB),
// or one of them is zero: then l + r and l - r are whole multiples of the
// smaller sample's last bit and stay under 2^53 of them, so the float64 sums
// are exact, the halving only moves the exponent, and mid + side is l and
// mid - side is r exactly (a zero may lose its sign: -0 and +0 give +0). A float32 sum would not do: l + r of two noise
// samples needs 25 bits. Past that gap the float64 sum can round, and the quieter
// channel is off by about 2^-53 of the louder channel's size, so it can
// differ from its input. A flat MSEQ (no active band) skips the split, so it
// is exact for every input. The order (sum then halve, or halve then sum)
// makes no difference: the halving is exact either way, and the sums are the
// only rounding.
//
// Every product is wrapped in a conversion so arm64 cannot fuse it into a
// following sum, and no math function is called.
type MSEQ struct {
	eq      *EQ
	channel EQChannel
	fault   bool
}

// NewMSEQ builds a mid or side EQ. The stereo channel is refused: the stereo
// EQ is NewEQ, which the engine and the master keep using unchanged.
func NewMSEQ(sampleRate int, bands [4]Band, channel EQChannel) (*MSEQ, error) {
	if channel != EQChannelMid && channel != EQChannelSide {
		return nil, ErrParams
	}
	eq, err := NewEQ(sampleRate, bands)
	if err != nil {
		return nil, err
	}
	return &MSEQ{eq: eq, channel: channel}, nil
}

// msEncode splits a stereo pair into its mid and side signals.
func msEncode(left, right float32) (mid, side float64) {
	mid = float64((float64(left) + float64(right)) * .5)
	side = float64((float64(left) - float64(right)) * .5)
	return mid, side
}

// msDecode joins a mid and a side signal into a stereo pair.
func msDecode(mid, side float64) (float32, float32) {
	return float32(mid + side), float32(mid - side)
}

// anyActive reports whether any band does work. A band with no gain, or one
// that is off, is skipped by Process.
func (e *EQ) anyActive() bool {
	for i := range e.active {
		if e.active[i] {
			return true
		}
	}
	return false
}

// processMono runs one signal through every active band, using the state of
// channel 0.
func (e *EQ) processMono(x float64) float64 {
	for i := range e.filters {
		if e.active[i] {
			x = e.filters[i].process(x, 0)
		}
	}
	return x
}

// Process filters the chosen channel. A non-finite input sets the fault and
// the output is silence until Reset, as the master chain does.
func (m *MSEQ) Process(left, right float32) (float32, float32) {
	if m.fault || !finite(float64(left)) || !finite(float64(right)) {
		m.fault = true
		return 0, 0
	}
	if !m.eq.anyActive() {
		return left, right
	}
	mid, side := msEncode(left, right)
	if m.channel == EQChannelMid {
		mid = m.eq.processMono(mid)
	} else {
		side = m.eq.processMono(side)
	}
	l, r := msDecode(mid, side)
	if !finite(float64(l)) || !finite(float64(r)) {
		m.fault = true
		return 0, 0
	}
	return l, r
}

// SetBand updates one band without clearing filter state, as EQ.SetBand does.
func (m *MSEQ) SetBand(index int, band Band) error { return m.eq.SetBand(index, band) }

// Reset clears the filter state and the fault.
func (m *MSEQ) Reset() {
	m.eq.Reset()
	m.fault = false
}

// Fault reports a non-finite input or output since the last Reset.
func (m *MSEQ) Fault() bool { return m.fault }

// LatencyFrames is 0: every band is a minimum-phase biquad.
func (m *MSEQ) LatencyFrames() int { return 0 }

// Silent reports whether every filter holds no state, as EQ.Silent does.
func (m *MSEQ) Silent() bool { return m.eq.Silent() }

// Channel reports which channel the EQ filters.
func (m *MSEQ) Channel() EQChannel { return m.channel }
