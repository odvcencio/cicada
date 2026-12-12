//go:build !tinygo

package pro

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/rand"
	"testing"
)

// exponentField is the biased binary exponent of a float32 (0 for zero and
// subnormals).
func exponentField(x float32) int { return int(math.Float32bits(x) >> 23 & 0xff) }

// withinMSExactGap reports whether l and r are in the range where the
// float64 mid/side sum is exact: one of them zero, or exponents at most 28
// apart (see MSEQ).
func withinMSExactGap(l, r float32) bool {
	if l == 0 || r == 0 {
		return true
	}
	d := exponentField(l) - exponentField(r)
	return d <= 28 && d >= -28
}

func checkRoundTrip(t *testing.T, l, r float32) bool {
	t.Helper()
	m, s := msEncode(l, r)
	gl, gr := msDecode(m, s)
	// The sign of a zero is the one thing the split can lose: (-0) + (+0) is +0.
	// Every other value must come back with the same bits.
	same := func(a, b float32) bool { return math.Float32bits(a) == math.Float32bits(b) || a == 0 && b == 0 }
	if !same(gl, l) || !same(gr, r) {
		t.Errorf("round trip of (%08x, %08x) gave (%08x, %08x)", math.Float32bits(l), math.Float32bits(r), math.Float32bits(gl), math.Float32bits(gr))
		return false
	}
	return true
}

// TestMSEncodeDecodeIsExact is the proof that the mid/side split loses
// nothing where its float64 sums are exact. It sweeps every pair of exponent
// fields up to 28 apart with edge and interior mantissas and all four sign
// pairs, then 20 million pairs from a fixed seed.
func TestMSEncodeDecodeIsExact(t *testing.T) {
	mantissas := []uint32{0, 1, 2, 0x3fffff, 0x400000, 0x400001, 0x555555, 0x7ffffe, 0x7fffff}
	build := func(sign uint32, exp int, mant uint32) float32 {
		return math.Float32frombits(sign<<31 | uint32(exp)<<23 | mant)
	}
	pairs := 0
	for ea := 0; ea <= 254; ea++ {
		for eb := max(0, ea-28); eb <= min(254, ea+28); eb++ {
			for _, ma := range mantissas {
				for _, mb := range mantissas {
					for sign := uint32(0); sign < 4; sign++ {
						l, r := build(sign&1, ea, ma), build(sign>>1, eb, mb)
						if !withinMSExactGap(l, r) {
							continue
						}
						pairs++
						if !checkRoundTrip(t, l, r) {
							return
						}
					}
				}
			}
		}
	}
	rng := rand.New(rand.NewSource(20261208))
	random := 0
	for random < 20_000_000 {
		l, r := math.Float32frombits(rng.Uint32()), math.Float32frombits(rng.Uint32())
		if exponentField(l) == 255 || exponentField(r) == 255 || !withinMSExactGap(l, r) {
			continue
		}
		random++
		if !checkRoundTrip(t, l, r) {
			return
		}
	}
	t.Logf("exact for %d swept pairs and %d random pairs", pairs, random)
}

// TestMSEncodeDecodeBeyondTheGapIsNotExact records the limit of the claim: a
// quiet channel more than 2^28 under a loud one is rounded by the float64 sum.
func TestMSEncodeDecodeBeyondTheGapIsNotExact(t *testing.T) {
	l, r := float32(1e-10), float32(0.5)
	m, s := msEncode(l, r)
	gl, gr := msDecode(m, s)
	if gl == l {
		t.Fatalf("expected the quiet channel to round, got %v back", gl)
	}
	if gr != r {
		t.Fatalf("the loud channel changed: %v, want %v", gr, r)
	}
	if got := math.Abs(float64(gl) - float64(l)); got > float64(r)*math.Pow(2, -52) {
		t.Fatalf("error %g is more than 2^-52 of the loud channel", got)
	}
}

// TestMSEQFlatIsBitExact checks that a mid or side EQ whose bands do nothing
// returns every input bit for bit, with noise in both channels and with
// values from zero to the largest float32.
func TestMSEQFlatIsBitExact(t *testing.T) {
	flat := map[string][4]Band{
		"no bands":      {},
		"zero-gain eq":  {{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1, GainDB: 0}, {Enabled: true, Type: HighShelf, FrequencyHz: 8000, Q: 1, GainDB: 0}},
		"disabled band": {{Enabled: false, Type: Highpass, FrequencyHz: 100, Q: .707}},
	}
	for name, bands := range flat {
		for _, channel := range []EQChannel{EQChannelMid, EQChannelSide} {
			for _, rate := range []int{44100, 48000, 96000} {
				mseq, err := NewMSEQ(rate, bands, channel)
				if err != nil {
					t.Fatal(err)
				}
				state := uint32(rate) + 7
				for i := 0; i < 200000; i++ {
					l, r := digestNoise(&state), digestNoise(&state)
					gl, gr := mseq.Process(l, r)
					if math.Float32bits(gl) != math.Float32bits(l) || math.Float32bits(gr) != math.Float32bits(r) {
						t.Fatalf("%s, channel %d, %d Hz: frame %d changed (%v, %v) to (%v, %v)", name, channel, rate, i, l, r, gl, gr)
					}
				}
				for _, pair := range [][2]float32{{0, 0}, {math.MaxFloat32, -math.MaxFloat32}, {1e-10, 0.5}, {1e-45, 1}, {-1e-45, 3e38}, {float32(math.Copysign(0, -1)), 1}} {
					gl, gr := mseq.Process(pair[0], pair[1])
					if math.Float32bits(gl) != math.Float32bits(pair[0]) || math.Float32bits(gr) != math.Float32bits(pair[1]) {
						t.Fatalf("%s: extreme pair %v changed to (%v, %v)", name, pair, gl, gr)
					}
				}
			}
		}
	}
}

// butterworth4 is the side high-pass the manual teaches: two second-order
// sections at one corner with Q 0.5412 and 1.3066.
func butterworthHighpass(freq float64, qs ...float64) [4]Band {
	var bands [4]Band
	for i, q := range qs {
		bands[i] = Band{Enabled: true, Type: Highpass, FrequencyHz: freq, Q: q}
	}
	return bands
}

// sineAmplitudes feeds a sine through mseq and returns the amplitude of the
// mid and the side of the output, measured over whole cycles after the filter
// has settled. gainL and gainR set the amplitude in each channel.
func sineAmplitudes(t *testing.T, mseq *MSEQ, rate int, freq, gainL, gainR float64) (mid, side float64) {
	t.Helper()
	cycles := 400
	n := int(float64(cycles) * float64(rate) / freq)
	var sm, ss float64
	count := 0
	for i := 0; i < n; i++ {
		x := math.Sin(2 * math.Pi * freq * float64(i) / float64(rate))
		l, r := mseq.Process(float32(gainL*x), float32(gainR*x))
		if i < n/2 {
			continue
		}
		m, s := (float64(l)+float64(r))/2, (float64(l)-float64(r))/2
		sm += m * m
		ss += s * s
		count++
	}
	return math.Sqrt(2 * sm / float64(count)), math.Sqrt(2 * ss / float64(count))
}

func db(x float64) float64 { return 20 * math.Log10(x) }

// TestMSEQSideHighpass24 measures the 24 dB per octave side high-pass of the
// manual: a signal in the left channel only, so mid and side have the same
// size, goes through the two sections at 100 Hz. One octave below the corner
// the side falls 1/sqrt(1+2^8), 24.1 dB; one octave above it falls 0.02 dB.
// The mid does not change.
func TestMSEQSideHighpass24(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		bands := butterworthHighpass(100, 0.5412, 1.3066)
		for _, tc := range []struct {
			freq, wantDB, tol float64
		}{
			{50, -24.1, 0.5},
			{200, -0.02, 0.1},
		} {
			mseq, err := NewMSEQ(rate, bands, EQChannelSide)
			if err != nil {
				t.Fatal(err)
			}
			mid, side := sineAmplitudes(t, mseq, rate, tc.freq, 1, 0)
			// With the sine in the left channel only, the input mid and side
			// both have amplitude 0.5.
			if got := db(side / 0.5); math.Abs(got-tc.wantDB) > tc.tol {
				t.Errorf("%d Hz: side at %g Hz is %.3f dB, want %.2f within %.1f", rate, tc.freq, got, tc.wantDB, tc.tol)
			}
			if rel := math.Abs(mid-0.5) / 0.5; rel > 1e-6 {
				t.Errorf("%d Hz: mid at %g Hz changed by %g relative", rate, tc.freq, rel)
			}
		}
	}
}

// TestMSEQSlopes measures the attenuation one octave under the corner for the
// orders the four bands can build: 12, 24, 36 and 48 dB per octave, each as
// Butterworth sections. The Butterworth magnitude at half the corner is
// 1/sqrt(1+2^(2n)) for order n.
func TestMSEQSlopes(t *testing.T) {
	qs := map[int][]float64{
		2: {0.7071},
		4: {0.5412, 1.3066},
		6: {0.5176, 0.7071, 1.9319},
		8: {0.5098, 0.6013, 0.9000, 2.5629},
	}
	for _, order := range []int{2, 4, 6, 8} {
		want := -10 * math.Log10(1+math.Pow(2, float64(2*order)))
		for _, rate := range []int{44100, 48000, 96000} {
			mseq, err := NewMSEQ(rate, butterworthHighpass(100, qs[order]...), EQChannelSide)
			if err != nil {
				t.Fatal(err)
			}
			_, side := sineAmplitudes(t, mseq, rate, 50, 1, 0)
			got := db(side / 0.5)
			if math.Abs(got-want) > 0.5 {
				t.Errorf("order %d at %d Hz: %.2f dB one octave below the corner, want %.2f within 0.5", order, rate, got, want)
			}
			t.Logf("order %d (%d dB per octave), %d Hz: %.2f dB at half the corner (theory %.2f)", order, 6*order, rate, got, want)
		}
	}
}

// TestMSEQMidLeavesSide boosts the mid by 1.5 dB at 6 kHz, the example in the
// source of the practice, and checks that the side does not move.
func TestMSEQMidLeavesSide(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		bands := [4]Band{{Enabled: true, Type: Peak, FrequencyHz: 6000, Q: 1, GainDB: 1.5}}
		mseq, err := NewMSEQ(rate, bands, EQChannelMid)
		if err != nil {
			t.Fatal(err)
		}
		mid, side := sineAmplitudes(t, mseq, rate, 6000, 1, 0)
		if got := db(mid / 0.5); math.Abs(got-1.5) > 0.1 {
			t.Errorf("%d Hz: mid at 6 kHz is %.3f dB, want 1.5 within 0.1", rate, got)
		}
		if rel := math.Abs(side-0.5) / 0.5; rel > 1e-6 {
			t.Errorf("%d Hz: side changed by %g relative", rate, rel)
		}
	}
}

// TestMSEQSideLeavesMid shelves the side up and checks that the mid does not
// move.
func TestMSEQSideLeavesMid(t *testing.T) {
	bands := [4]Band{{Enabled: true, Type: HighShelf, FrequencyHz: 8000, Q: 1, GainDB: 1.5}}
	mseq, err := NewMSEQ(48000, bands, EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	mid, side := sineAmplitudes(t, mseq, 48000, 12000, 1, 0)
	if rel := math.Abs(mid-0.5) / 0.5; rel > 1e-6 {
		t.Errorf("mid changed by %g relative", rel)
	}
	if got := db(side / 0.5); got < 1.2 || got > 1.6 {
		t.Errorf("side at 12 kHz is %.3f dB, want about 1.5", got)
	}
}

// TestMSEQMatchesTheStereoEQOnAMonoSide checks the filter itself: with the
// same signal in both channels the side is empty and a side EQ changes
// nothing, and with opposite channels the mid is empty and a side EQ acts
// like the stereo EQ on a single channel.
func TestMSEQMatchesTheStereoEQOnAMonoSide(t *testing.T) {
	bands := butterworthHighpass(100, 0.5412, 1.3066)
	mseq, err := NewMSEQ(48000, bands, EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NewEQ(48000, bands)
	if err != nil {
		t.Fatal(err)
	}
	state := uint32(99)
	for i := 0; i < 50000; i++ {
		x := digestNoise(&state)
		// Opposite channels: mid is 0, side is x.
		l, r := mseq.Process(x, -x)
		want, _ := ref.Process(x, 0)
		if l != want || r != -want {
			t.Fatalf("frame %d: got (%v, %v), want (%v, %v)", i, l, r, want, -want)
		}
	}
}

// Process and the live SetBand allocate nothing.
func TestMSEQAllocatesNothing(t *testing.T) {
	mseq, err := NewMSEQ(48000, butterworthHighpass(100, 0.5412, 1.3066), EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	band := Band{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1, GainDB: 3}
	state := uint32(1)
	allocs := testing.AllocsPerRun(1000, func() {
		mseq.Process(digestNoise(&state), digestNoise(&state))
		_ = mseq.SetBand(2, band)
	})
	if allocs != 0 {
		t.Fatalf("Process and SetBand allocate %v times per call", allocs)
	}
}

func TestMSEQRefusesTheStereoChannel(t *testing.T) {
	if _, err := NewMSEQ(48000, [4]Band{}, EQChannelStereo); err == nil {
		t.Fatal("NewMSEQ accepted the stereo channel")
	}
	if _, err := NewMSEQ(48000, [4]Band{}, 3); err == nil {
		t.Fatal("NewMSEQ accepted channel 3")
	}
	if _, err := NewMSEQ(48000, [4]Band{{Enabled: true, Type: Peak, FrequencyHz: 5, Q: 1, GainDB: 3}}, EQChannelMid); err == nil {
		t.Fatal("NewMSEQ accepted a band under 10 Hz")
	}
}

func TestMSEQFaultAndReset(t *testing.T) {
	bands := [4]Band{{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1, GainDB: 3}}
	mseq, err := NewMSEQ(48000, bands, EQChannelMid)
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := NewMSEQ(48000, bands, EQChannelMid)
	if l, r := mseq.Process(float32(math.NaN()), 0.1); l != 0 || r != 0 || !mseq.Fault() {
		t.Fatalf("NaN input gave (%v, %v), fault %v", l, r, mseq.Fault())
	}
	if l, r := mseq.Process(0.2, 0.2); l != 0 || r != 0 {
		t.Fatalf("a faulted MSEQ output (%v, %v), want silence", l, r)
	}
	mseq.Reset()
	if mseq.Fault() {
		t.Fatal("Reset left the fault set")
	}
	state := uint32(5)
	for i := 0; i < 2000; i++ {
		l, r := digestNoise(&state), digestNoise(&state)
		gl, gr := mseq.Process(l, r)
		wl, wr := fresh.Process(l, r)
		if gl != wl || gr != wr {
			t.Fatalf("frame %d after Reset differs from a fresh MSEQ", i)
		}
	}
	if mseq.LatencyFrames() != 0 {
		t.Fatal("MSEQ reports latency")
	}
}

// TestMSEQSetBandKeepsState checks the live path: a band changed between
// frames keeps the filter memory, so the side channel follows a stereo EQ that
// gets the same SetBand calls (the side of (x, -x) is x), and a band turned off
// makes the EQ an exact bypass.
func TestMSEQSetBandKeepsState(t *testing.T) {
	first := Band{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1, GainDB: 6}
	mseq, err := NewMSEQ(48000, [4]Band{first}, EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NewEQ(48000, [4]Band{first})
	if err != nil {
		t.Fatal(err)
	}
	state := uint32(3)
	step := func(i int) {
		x := digestNoise(&state)
		l, r := mseq.Process(x, -x)
		want, _ := ref.Process(x, 0)
		if l != want || r != -want {
			t.Fatalf("frame %d: got (%v, %v), want (%v, %v)", i, l, r, want, -want)
		}
	}
	for i := 0; i < 1000; i++ {
		step(i)
	}
	moved := Band{Enabled: true, Type: Peak, FrequencyHz: 1200, Q: 1, GainDB: 6}
	if err := mseq.SetBand(0, moved); err != nil {
		t.Fatal(err)
	}
	if err := ref.SetBand(0, moved); err != nil {
		t.Fatal(err)
	}
	// A fresh MSEQ with the moved band starts with empty filter memory. The
	// MSEQ that took SetBand keeps its memory, so it must differ from the fresh
	// one on the next frame, and still equal the stereo EQ that took SetBand.
	fresh, err := NewMSEQ(48000, [4]Band{moved}, EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	probe := digestNoise(&state)
	freshL, _ := fresh.Process(probe, -probe)
	keptL, _ := mseq.Process(probe, -probe)
	refL, _ := ref.Process(probe, 0)
	if keptL != refL {
		t.Fatalf("after SetBand the MSEQ gives %v, the stereo EQ that took the same SetBand gives %v", keptL, refL)
	}
	if keptL == freshL {
		t.Fatalf("after SetBand the MSEQ gives %v, the same as a fresh MSEQ: the filter memory was cleared", keptL)
	}
	for i := 1001; i < 2000; i++ {
		step(i)
	}
	moved.GainDB = 40
	if err := mseq.SetBand(0, moved); err == nil {
		t.Fatal("SetBand accepted 40 dB")
	}
	if err := mseq.SetBand(0, Band{}); err != nil {
		t.Fatal(err)
	}
	l, r := mseq.Process(0.25, -0.125)
	if l != 0.25 || r != -0.125 {
		t.Fatalf("a bypassed MSEQ changed (0.25, -0.125) to (%v, %v)", l, r)
	}
}

// mseqDigest pins the output of a mid and a side EQ with every band type, at
// every supported rate. It is the same on amd64 and arm64 because the biquad
// wraps its products, the design uses detmath, and the split is two sums and a
// halving.
const mseqDigest = "3c3bb4a325af6d0fd3158fd0bcdffbf336aefa4592122f934cd51dbe26419ef2"

func TestMSEQDigestIsIdenticalOnEveryTarget(t *testing.T) {
	sum := sha256.New()
	var word [8]byte
	bands := [4]Band{
		{Enabled: true, Type: Highpass, FrequencyHz: 100, Q: 0.5412},
		{Enabled: true, Type: Highpass, FrequencyHz: 100, Q: 1.3066},
		{Enabled: true, Type: HighShelf, FrequencyHz: 8000, Q: 1, GainDB: 1.5},
		{Enabled: true, Type: Peak, FrequencyHz: 300, Q: 1.3, GainDB: -4.5},
	}
	for _, rate := range []int{44100, 48000, 96000} {
		for _, channel := range []EQChannel{EQChannelMid, EQChannelSide} {
			mseq, err := NewMSEQ(rate, bands, channel)
			if err != nil {
				t.Fatal(err)
			}
			state := uint32(rate) + uint32(channel)<<20 + 1
			for i := 0; i < 24000; i++ {
				left, right := mseq.Process(digestNoise(&state), digestNoise(&state))
				binary.LittleEndian.PutUint32(word[:4], math.Float32bits(left))
				binary.LittleEndian.PutUint32(word[4:], math.Float32bits(right))
				sum.Write(word[:])
			}
		}
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != mseqDigest {
		t.Fatalf("mid/side EQ digest = %s, want %s", got, mseqDigest)
	}
}
