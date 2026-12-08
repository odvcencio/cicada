package scoretheory

import (
	"math"
	"math/big"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// This file holds the only real numbers of the package. It builds tables of
// cosines and sines as whole numbers (the angle's cosine times 2^30, rounded),
// once, with the deterministic sine and cosine of kernel/dsp/detmath, and every
// later step is whole-number arithmetic. The two results, balance and
// evenness, are reported and never compared with a threshold (they describe a row; no rule
// depends on them).
//
// Each table entry is one multiplication or one division, so no fused
// multiply-add can form, and the table is the same on every architecture.
// The sums can pass 2^36 for a row of 64 onsets, so X*X + Y*Y can pass 2^64:
// the square root is taken with math/big, which is exact.

// fourierScale is 2^30: the table's unit.
const fourierScale = 1 << 30

// angleTable holds, for a circle of n equal angles, the cosine and sine of
// angle j times 2^30, rounded to a whole number.
type angleTable struct {
	cos, sin []int64
}

var (
	angleMu     sync.Mutex
	angleTables = map[int]*angleTable{}
)

// anglesOf returns the table for a circle of n points, building it on first
// use. n is 1 or more.
func anglesOf(n int) *angleTable {
	angleMu.Lock()
	defer angleMu.Unlock()
	if t, ok := angleTables[n]; ok {
		return t
	}
	t := &angleTable{cos: make([]int64, n), sin: make([]int64, n)}
	for j := 0; j < n; j++ {
		s, c := detmath.Sincos(2 * math.Pi * float64(j) / float64(n))
		t.cos[j] = int64(math.Round(c * fourierScale))
		t.sin[j] = int64(math.Round(s * fourierScale))
	}
	angleTables[n] = t
	return t
}

// isqrt128 is the floor of the square root of x*x + y*y.
func isqrt128(x, y int64) int64 {
	bx, by := big.NewInt(x), big.NewInt(y)
	bx.Mul(bx, bx)
	by.Mul(by, by)
	bx.Add(bx, by)
	return bx.Sqrt(bx).Int64()
}

// balanceEvenness returns balance and evenness in permille (thousandths) for
// onsets (steps, rising, from 0) of a row of n steps. It needs 1 or more
// onsets and n from 1 to musicmath.MaxSteps; otherwise it returns false.
//
// Balance is 1 - |sum of z_j| / k with z_j the onset's point on the unit
// circle. Evenness is |sum of z_j * exp(-2*pi*i*j/k)| / k. Both round down.
func balanceEvenness(n int, onsets []int) (balance, evenness int, ok bool) {
	k := len(onsets)
	if k == 0 || n < 1 || n > 64 {
		return 0, 0, false
	}
	table := anglesOf(n)
	var x, y int64
	for _, p := range onsets {
		x += table.cos[p]
		y += table.sin[p]
	}
	balance = 1000 - int(1000*isqrt128(x, y)/(int64(k)<<30))

	// The angle of onset j after it is turned back by j/k of a turn is
	// 2*pi*(p_j*k - j*n)/(n*k): an index into a circle of L = n*k points.
	l := n * k
	table = anglesOf(l)
	x, y = 0, 0
	for j, p := range onsets {
		at := ((p*k-j*n)%l + l) % l
		x += table.cos[at]
		y += table.sin[at]
	}
	evenness = int(1000 * isqrt128(x, y) / (int64(k) << 30))
	return balance, evenness, true
}
