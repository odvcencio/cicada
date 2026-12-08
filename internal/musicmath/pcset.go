package musicmath

import (
	"math/big"
	"math/bits"
	"sort"
)

// PCSet is a set of pitch classes held as a 12-bit mask: bit x is set when
// pitch class x is a member. Only the low 12 bits count; the methods ignore
// the others.
type PCSet uint16

const pcMask PCSet = 0xFFF

// mod12 returns n reduced into 0..11, also for negative n.
func mod12(n int) int {
	n %= 12
	if n < 0 {
		n += 12
	}
	return n
}

// PCSetOf builds a set from any whole numbers, each reduced modulo 12.
func PCSetOf(pitches ...int) PCSet {
	var s PCSet
	for _, p := range pitches {
		s |= 1 << uint(mod12(p))
	}
	return s
}

// Members lists the pitch classes of the set in ascending order.
func (s PCSet) Members() []int {
	s &= pcMask
	out := make([]int, 0, bits.OnesCount16(uint16(s)))
	for x := 0; x < 12; x++ {
		if s&(1<<uint(x)) != 0 {
			out = append(out, x)
		}
	}
	return out
}

// Len is the number of members.
func (s PCSet) Len() int { return bits.OnesCount16(uint16(s & pcMask)) }

// T transposes the set: x becomes x+n modulo 12.
func (s PCSet) T(n int) PCSet {
	s &= pcMask
	k := uint(mod12(n))
	return ((s << k) | (s >> (12 - k))) & pcMask
}

// I inverts the set about 0: x becomes -x modulo 12.
func (s PCSet) I() PCSet {
	var out PCSet
	for _, x := range s.Members() {
		out |= 1 << uint(mod12(-x))
	}
	return out
}

// Complement holds the pitch classes that are not in the set.
func (s PCSet) Complement() PCSet { return ^s & pcMask }

// Prime is the smallest value among T(n) and I().T(n) for n = 0..11. Read as
// a number it compares the largest member first. For six set classes (5-20,
// 6-Z29, 6-31, 7-20, 7-Z18, 8-26) this differs from packing by the first
// intervals; see TestPrimeFormsWhereLeftPackingDiffers.
func (s PCSet) Prime() PCSet {
	best := s.PrimeT()
	if inv := s.I().PrimeT(); inv < best {
		best = inv
	}
	return best
}

// PrimeT is the smallest value among T(n) for n = 0..11: the set class under
// transposition alone.
func (s PCSet) PrimeT() PCSet {
	s &= pcMask
	best := s
	for n := 1; n < 12; n++ {
		if t := s.T(n); t < best {
			best = t
		}
	}
	return best
}

// IntervalVector counts, for interval classes 1 to 6, the pairs of members
// that far apart. Index 0 holds interval class 1.
func (s PCSet) IntervalVector() [6]int {
	var v [6]int
	m := s.Members()
	for i := 0; i < len(m); i++ {
		for j := i + 1; j < len(m); j++ {
			d := m[j] - m[i]
			if d > 6 {
				d = 12 - d
			}
			v[d-1]++
		}
	}
	return v
}

// huronWeights are Huron's (1994) interval-class weights times 1,000.
var huronWeights = [6]int{-1428, -582, 594, 386, 1240, -453}

// HuronMilli is the interval vector times Huron's weights, in thousandths.
func (s PCSet) HuronMilli() int {
	v := s.IntervalVector()
	total := 0
	for i, n := range v {
		total += n * huronWeights[i]
	}
	return total
}

// MaximallyEven reports whether some transposition of the set equals
// {floor(12*j/Len()) : j = 0..Len()-1}. The empty set is not maximally even.
func (s PCSet) MaximallyEven() bool {
	d := s.Len()
	if d == 0 {
		return false
	}
	var even PCSet
	for j := 0; j < d; j++ {
		even |= 1 << uint(12*j/d)
	}
	s &= pcMask
	for n := 0; n < 12; n++ {
		if even.T(n) == s {
			return true
		}
	}
	return false
}

// GeneratedBy reports whether, for some start a, the set equals
// {a + g*j mod 12 : j = 0..Len()-1}.
func (s PCSet) GeneratedBy(g int) bool {
	d := s.Len()
	s &= pcMask
	for a := 0; a < 12; a++ {
		var got PCSet
		for j := 0; j < d; j++ {
			got |= 1 << uint(mod12(a+g*j))
		}
		if got == s {
			return true
		}
	}
	return false
}

// Contains reports whether every member of t is in s.
func (s PCSet) Contains(t PCSet) bool {
	s, t = s&pcMask, t&pcMask
	return s&t == t
}

// FifthsDistance is the number of steps on the circle of fifths between two
// pitch classes: min(d, 12-d) with d = 7*(b-a) mod 12.
func FifthsDistance(a, b int) int {
	d := mod12(7 * (b - a))
	if d > 6 {
		d = 12 - d
	}
	return d
}

// KeyScore is one key's place in a key ranking. RMilli is the correlation
// times 1,000, truncated toward zero; it is for printing only.
type KeyScore struct {
	Root   int
	Minor  bool
	RMilli int
}

// Krumhansl-Kessler key profiles times 100, from C.
var (
	profileMajor = [12]int64{635, 223, 348, 233, 438, 409, 252, 519, 239, 366, 229, 288}
	profileMinor = [12]int64{633, 268, 352, 538, 260, 353, 254, 475, 398, 269, 334, 317}
)

type keyCandidate struct {
	score KeyScore
	cov   *big.Int // 12*sum(d*p) - sum(d)*sum(p)
	vp    *big.Int // 12*sum(p*p) - sum(p)^2
}

// KeyCorrelationRank orders the 24 keys by the Pearson correlation of the
// pitch-class durations with each key's profile, best first. The ranking uses
// whole numbers only. It returns nil when the durations are all zero or all
// equal, because the correlation is then undefined. Ties keep major before
// minor, then the lower root.
func KeyCorrelationRank(durations [12]int64) []KeyScore {
	var sumD int64
	for _, d := range durations {
		sumD += d
	}
	bigSumD := big.NewInt(sumD)
	var sumDD int64
	for _, d := range durations {
		sumDD += d * d
	}
	// 12*sum(d*d) - sum(d)^2, the counterpart of vp below. int64 holds it for
	// durations up to about 2^28 ticks each; a larger input needs big.Int here.
	vd := new(big.Int).Mul(big.NewInt(12), big.NewInt(sumDD))
	vd.Sub(vd, new(big.Int).Mul(bigSumD, bigSumD))
	if vd.Sign() == 0 {
		return nil
	}
	cands := make([]keyCandidate, 0, 24)
	for _, minor := range []bool{false, true} {
		profile := profileMajor
		if minor {
			profile = profileMinor
		}
		var sumP, sumPP int64
		for _, p := range profile {
			sumP += p
			sumPP += p * p
		}
		vp := big.NewInt(12*sumPP - sumP*sumP)
		for root := 0; root < 12; root++ {
			cov := new(big.Int)
			for x := 0; x < 12; x++ {
				p := profile[mod12(x-root)]
				cov.Add(cov, new(big.Int).Mul(big.NewInt(durations[x]), big.NewInt(p)))
			}
			cov.Mul(cov, big.NewInt(12))
			cov.Sub(cov, new(big.Int).Mul(bigSumD, big.NewInt(sumP)))
			cands = append(cands, keyCandidate{
				score: KeyScore{Root: root, Minor: minor},
				cov:   cov,
				vp:    vp,
			})
		}
	}
	// signedSquare is sign(c)*c^2 times the other candidate's variance.
	signedSquare := func(c, otherVP *big.Int) *big.Int {
		v := new(big.Int).Mul(c, c)
		v.Mul(v, otherVP)
		if c.Sign() < 0 {
			v.Neg(v)
		}
		return v
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		return signedSquare(a.cov, b.vp).Cmp(signedSquare(b.cov, a.vp)) > 0
	})
	out := make([]KeyScore, len(cands))
	for i, c := range cands {
		den := new(big.Int).Mul(vd, c.vp)
		den.Sqrt(den)
		num := new(big.Int).Mul(c.cov, big.NewInt(1000))
		r := 0
		if den.Sign() > 0 {
			r = int(num.Quo(num, den).Int64()) // Quo truncates toward zero
		}
		c.score.RMilli = r
		out[i] = c.score
	}
	return out
}
