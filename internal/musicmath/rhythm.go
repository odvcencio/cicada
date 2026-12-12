package musicmath

import (
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

// MaxSteps is the most steps a Rhythm holds.
const MaxSteps = 64

// Rhythm is a row of N steps. Bit i of Bits is set when step i holds an
// onset. N is 1 to 64; bits at or above N are always zero.
type Rhythm struct {
	N    int
	Bits uint64
}

// mask returns the bits that steps 0 to n-1 occupy.
func mask(n int) uint64 {
	if n >= 64 {
		return ^uint64(0)
	}
	return (uint64(1) << uint(n)) - 1
}

// mod returns a modulo n in the range 0 to n-1, for any whole number a.
func mod(a, n int) int {
	a %= n
	if a < 0 {
		a += n
	}
	return a
}

// ParseRow reads a row of 'x' or 'X' (an onset) and '.' (a rest). Spaces are
// skipped. A row has 1 to 64 steps.
func ParseRow(row string) (Rhythm, error) {
	var r Rhythm
	for _, c := range row {
		switch c {
		case ' ':
			continue
		case 'x', 'X':
			if r.N >= MaxSteps {
				return Rhythm{}, fmt.Errorf("rhythm row has more than %d steps", MaxSteps)
			}
			r.Bits |= uint64(1) << uint(r.N)
			r.N++
		case '.':
			if r.N >= MaxSteps {
				return Rhythm{}, fmt.Errorf("rhythm row has more than %d steps", MaxSteps)
			}
			r.N++
		default:
			return Rhythm{}, fmt.Errorf("rhythm row holds %q; use 'x' for an onset and '.' for a rest", c)
		}
	}
	if r.N == 0 {
		return Rhythm{}, fmt.Errorf("rhythm row is empty")
	}
	return r, nil
}

// String writes the row with 'x' for an onset and '.' for a rest.
func (r Rhythm) String() string {
	var b strings.Builder
	for i := 0; i < r.N; i++ {
		if r.Bits>>uint(i)&1 == 1 {
			b.WriteByte('x')
		} else {
			b.WriteByte('.')
		}
	}
	return b.String()
}

// Onsets lists the steps that hold an onset, in rising order.
func (r Rhythm) Onsets() []int {
	out := make([]int, 0, r.K())
	for b := r.Bits & mask(r.N); b != 0; b &= b - 1 {
		out = append(out, bits.TrailingZeros64(b))
	}
	return out
}

// K is the number of onsets.
func (r Rhythm) K() int { return bits.OnesCount64(r.Bits & mask(r.N)) }

// fromOnsets builds a rhythm of n steps with onsets at the given steps.
func fromOnsets(n int, onsets []int) Rhythm {
	r := Rhythm{N: n}
	for _, p := range onsets {
		r.Bits |= uint64(1) << uint(mod(p, n))
	}
	return r
}

// Euclid spreads k onsets over n steps by Bjorklund's procedure (Toussaint
// 2005): start with k sequences [x] and n-k sequences [.]; while neither list
// is empty, join one sequence of the second list to each of the first m
// sequences of the first list (m is the shorter length) and keep the rest as
// the second list; stop when the second list holds at most one sequence. The
// rhythm is the first list followed by the second. k runs from 0 to n.
func Euclid(k, n int) Rhythm {
	if n < 1 || n > MaxSteps || k < 0 || k > n {
		return Rhythm{N: n}
	}
	a := make([]string, k)
	for i := range a {
		a[i] = "x"
	}
	b := make([]string, n-k)
	for i := range b {
		b[i] = "."
	}
	for {
		m := len(a)
		if len(b) < m {
			m = len(b)
		}
		if m == 0 {
			break
		}
		joined := make([]string, m)
		for i := 0; i < m; i++ {
			joined[i] = a[i] + b[i]
		}
		var rest []string
		if len(a) > m {
			rest = a[m:]
		} else {
			rest = b[m:]
		}
		a, b = joined, append([]string(nil), rest...)
		if len(b) <= 1 {
			break
		}
	}
	row := strings.Join(a, "") + strings.Join(b, "")
	r, err := ParseRow(row)
	if err != nil {
		return Rhythm{N: n}
	}
	return r
}

// EuclidFloor places onsets at floor(j*n/k) for j = 0 to k-1: a rotation of
// Euclid(k, n) (the Clough and Douthett J-function).
func EuclidFloor(k, n int) Rhythm {
	if n < 1 || n > MaxSteps || k < 0 || k > n {
		return Rhythm{N: n}
	}
	r := Rhythm{N: n}
	for j := 0; j < k; j++ {
		r.Bits |= uint64(1) << uint(j*n/k)
	}
	return r
}

// Rotate moves the onset at step i to step (i+s) mod N. s may be negative.
func (r Rhythm) Rotate(s int) Rhythm {
	if r.N < 1 {
		return r
	}
	s = mod(s, r.N)
	b := r.Bits & mask(r.N)
	if s == 0 {
		return Rhythm{N: r.N, Bits: b}
	}
	out := (b << uint(s)) | (b >> uint(r.N-s))
	return Rhythm{N: r.N, Bits: out & mask(r.N)}
}

// Reflect moves the onset at step i to step (N-i) mod N.
func (r Rhythm) Reflect() Rhythm {
	var out Rhythm
	out.N = r.N
	for _, p := range r.Onsets() {
		out.Bits |= uint64(1) << uint(mod(-p, r.N))
	}
	return out
}

// Complement turns every onset into a rest and every rest into an onset.
func (r Rhythm) Complement() Rhythm {
	return Rhythm{N: r.N, Bits: ^r.Bits & mask(r.N)}
}

// key reads the row as a binary number with step 0 as the highest digit, so
// comparing keys equals comparing String() as text with 'x' after '.'.
func (r Rhythm) key() uint64 {
	return bits.Reverse64(r.Bits&mask(r.N)) >> uint(64-r.N)
}

// Necklace is the rotation whose String() sorts last as text ('x' after '.').
func (r Rhythm) Necklace() Rhythm {
	best := r.Rotate(0)
	bestKey := best.key()
	for s := 1; s < r.N; s++ {
		c := r.Rotate(s)
		if k := c.key(); k > bestKey {
			best, bestKey = c, k
		}
	}
	return best
}

// Bracelet is the later of Necklace() and Reflect().Necklace().
func (r Rhythm) Bracelet() Rhythm {
	a := r.Necklace()
	b := r.Reflect().Necklace()
	if b.key() > a.key() {
		return b
	}
	return a
}

// Period is the smallest p that divides N with Rotate(p) equal to r.
func (r Rhythm) Period() int {
	for p := 1; p < r.N; p++ {
		if r.N%p == 0 && r.Rotate(p) == r.Rotate(0) {
			return p
		}
	}
	return r.N
}

// Cell is the first Period() steps, as a rhythm of N = Period().
func (r Rhythm) Cell() Rhythm {
	p := r.Period()
	return Rhythm{N: p, Bits: r.Bits & mask(p)}
}

// IOI lists the inter-onset intervals from the first onset round the cycle.
// The intervals add up to N. It is nil when there is no onset.
func (r Rhythm) IOI() []int {
	on := r.Onsets()
	if len(on) == 0 {
		return nil
	}
	out := make([]int, len(on))
	for i := range on {
		next := on[0] + r.N
		if i+1 < len(on) {
			next = on[i+1]
		}
		out[i] = next - on[i]
	}
	return out
}

// IsEuclidean reports whether r is a rotation of Euclid(K(), N), and the
// smallest s with r == Euclid(K(), N).Rotate(s). A row with no onset or only
// onsets is Euclidean with rotation 0.
func (r Rhythm) IsEuclidean() (ok bool, rotation int) {
	k := r.K()
	if k == 0 || k == r.N {
		return true, 0
	}
	e := Euclid(k, r.N)
	want := r.Rotate(0)
	for s := 0; s < r.N; s++ {
		if e.Rotate(s) == want {
			return true, s
		}
	}
	return false, 0
}

// circleDist is the shorter way round a circle of n points.
func circleDist(n, a, b int) int {
	d := mod(a-b, n)
	if n-d < d {
		d = n - d
	}
	return d
}

// CircleMatch pairs two lists of equal length of positions on a circle of n
// points so that the sum of shorter-way distances is least. It sorts copies
// of both lists; for each rotation t of b it sums dist(a[i], b[(i+t) mod len]);
// it keeps the smallest sum, and on a tie the smallest t. The pairs hold the
// positions. A position may appear twice in a list. Empty lists cost 0. A
// list of the wrong length, or n below 1, returns cost -1.
func CircleMatch(n int, a, b []int) (cost int, pairs [][2]int) {
	if n < 1 || len(a) != len(b) {
		return -1, nil
	}
	if len(a) == 0 {
		return 0, nil
	}
	as := append([]int(nil), a...)
	bs := append([]int(nil), b...)
	sort.Ints(as)
	sort.Ints(bs)
	m := len(as)
	bestT, best := 0, -1
	for t := 0; t < m; t++ {
		sum := 0
		for i := 0; i < m; i++ {
			sum += circleDist(n, as[i], bs[(i+t)%m])
		}
		if best < 0 || sum < best {
			best, bestT = sum, t
		}
	}
	pairs = make([][2]int, m)
	for i := 0; i < m; i++ {
		pairs[i] = [2]int{as[i], bs[(i+bestT)%m]}
	}
	return best, pairs
}

// EuclidDistance is the least CircleMatch cost between r's onsets and those of
// Euclid(K(), N).Rotate(s) over s from 0 to N-1, with the smallest such s on a
// tie. It is the fewest steps the onsets must move to reach a Euclidean row:
// 0 for a Euclidean row.
func (r Rhythm) EuclidDistance() (distance, rotation int) {
	k := r.K()
	if k == 0 || k == r.N {
		return 0, 0
	}
	on := r.Onsets()
	e := Euclid(k, r.N)
	best := -1
	for s := 0; s < r.N; s++ {
		c, _ := CircleMatch(r.N, on, e.Rotate(s).Onsets())
		if best < 0 || c < best {
			best, rotation = c, s
		}
	}
	return best, rotation
}

// PairDistances counts, for each distance d from 1 to N/2, the pairs of onsets
// that lie d steps apart the shorter way round the cycle. The slice has length
// N/2+1 and index 0 is 0.
func (r Rhythm) PairDistances() []int {
	out := make([]int, r.N/2+1)
	on := r.Onsets()
	for i := 0; i < len(on); i++ {
		for j := i + 1; j < len(on); j++ {
			out[circleDist(r.N, on[i], on[j])]++
		}
	}
	return out
}

// Deep reports whether the rhythm is Erdos-deep: it has at least two onsets,
// every distance that occurs has its own count, and the counts are 1, 2, ...,
// K()-1.
func (r Rhythm) Deep() bool {
	k := r.K()
	if k < 2 {
		return false
	}
	seen := make([]bool, k)
	n := 0
	for _, c := range r.PairDistances()[1:] {
		if c == 0 {
			continue
		}
		if c >= k || seen[c] {
			return false
		}
		seen[c] = true
		n++
	}
	return n == k-1
}

// Oddity reports whether no two onsets lie exactly half a cycle apart. It is
// defined only when N is even.
func (r Rhythm) Oddity() (has, defined bool) {
	if r.N%2 != 0 {
		return false, false
	}
	return r.PairDistances()[r.N/2] == 0, true
}

// GCD is the greatest common divisor of a and b (0 when both are 0).
func GCD(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// LCM is the least common multiple of a and b: the length of the cycle in
// which cycles of a and b ticks line up again. It is 0 when either is 0.
func LCM(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	return a / GCD(a, b) * b
}
