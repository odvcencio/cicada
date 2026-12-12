package musicmath

import (
	"fmt"
	"sort"
)

// reduce12 returns a copy of notes with every value reduced to 0..11.
func reduce12(notes []int) []int {
	out := make([]int, len(notes))
	for i, n := range notes {
		out[i] = mod12(n)
	}
	return out
}

// VoiceLeading is the smallest total motion, in semitones, that carries the
// pitch classes of a to the pitch classes of b one voice to one voice, each
// voice moving the shorter way round the 12-note circle. A class may repeat.
// The pairs hold pitch classes, in order of a's sorted classes. It is
// CircleMatch(12, a, b) on the reduced classes. When the lengths differ it
// returns VoiceLeadingUneven(a, b).
//
// Cost: sorting plus n rotations of n distances, O(n^2) for n voices.
func VoiceLeading(a, b []int) (size int, pairs [][2]int) {
	if len(a) != len(b) {
		return VoiceLeadingUneven(a, b)
	}
	return CircleMatch(12, reduce12(a), reduce12(b))
}

// VoiceLeadingUneven is the voice leading between chords of different size,
// each of at most 6 notes. Every note of each chord is in at least one pair,
// and the size is the sum of the circle distances of the pairs (the definition
// of H1, so a note may be in several pairs). The least such set of pairs is
// found by enumeration: each note of the longer chord picks one partner in the
// shorter chord (at most 5^6 picks); each note of the shorter chord that no
// pick used then takes its cheapest partner in the longer chord (the first one
// on a tie). The least total wins; a tie goes to the first pick in
// lexicographic order of partner index (notes in the order given). Pairs are
// listed in the order of the longer chord's notes, then the extra pairs in the
// order of the shorter chord's notes; each holds (note of a, note of b) as
// pitch classes. When the lengths are equal it returns VoiceLeading(a, b).
// When either chord is empty or longer than 6 notes it returns -1 and nil.
//
// The extra pairs are needed: picking only one partner per longer note, as a
// plain assignment, can cost more than the definition allows, for example
// (2, 7, 1) against (5, 2, 5, 7) is 5, not 6.
func VoiceLeadingUneven(a, b []int) (size int, pairs [][2]int) {
	if len(a) == len(b) {
		return VoiceLeading(a, b)
	}
	if len(a) == 0 || len(b) == 0 || len(a) > 6 || len(b) > 6 {
		return -1, nil
	}
	ra, rb := reduce12(a), reduce12(b)
	long, short := ra, rb
	aLong := true
	if len(rb) > len(ra) {
		long, short = rb, ra
		aLong = false
	}
	n, m := len(long), len(short)
	choice := make([]int, n)
	best := -1
	var bestChoice, bestExtra []int
	extra := make([]int, m)
	var walk func(i, sum int, used int)
	walk = func(i, sum int, used int) {
		if best >= 0 && sum > best {
			return
		}
		if i == n {
			total := sum
			for j := 0; j < m; j++ {
				extra[j] = -1
				if used>>uint(j)&1 == 1 {
					continue
				}
				bi, bd := 0, circleDist(12, long[0], short[j])
				for k := 1; k < n; k++ {
					if d := circleDist(12, long[k], short[j]); d < bd {
						bi, bd = k, d
					}
				}
				extra[j] = bi
				total += bd
			}
			if best < 0 || total < best {
				best = total
				bestChoice = append(bestChoice[:0], choice...)
				bestExtra = append(bestExtra[:0], extra...)
			}
			return
		}
		for j := 0; j < m; j++ {
			choice[i] = j
			walk(i+1, sum+circleDist(12, long[i], short[j]), used|1<<uint(j))
		}
	}
	walk(0, 0, 0)
	add := func(li, si int) {
		if aLong {
			pairs = append(pairs, [2]int{long[li], short[si]})
		} else {
			pairs = append(pairs, [2]int{short[si], long[li]})
		}
	}
	for i := 0; i < n; i++ {
		add(i, bestChoice[i])
	}
	for j := 0; j < m; j++ {
		if bestExtra[j] >= 0 {
			add(bestExtra[j], j)
		}
	}
	return best, pairs
}

// CommonTones lists the pitch classes that both chords hold, once each, in
// rising order.
func CommonTones(a, b []int) []int {
	var inA, inB [12]bool
	for _, x := range a {
		inA[mod12(x)] = true
	}
	for _, x := range b {
		inB[mod12(x)] = true
	}
	var out []int
	for pc := 0; pc < 12; pc++ {
		if inA[pc] && inB[pc] {
			out = append(out, pc)
		}
	}
	return out
}

// Motion is the least total motion, in semitones, between two chords of
// pitches, each sorted low to high. Equal lengths: the sum of |v[i]-u[i]|.
// Different lengths: the table D[i][j] = |u[i]-v[j]| + min(D[i-1][j],
// D[i][j-1], D[i-1][j-1]), and the answer is D[last][last], so every note of
// both chords is in some pair and no pair crosses another. There is no octave
// displacement: a pitch is a pitch, not a class. Two empty chords, or one
// empty chord, cost 0.
//
// Cost: O(len(u) * len(v)) for different lengths, O(n) for equal lengths.
func Motion(u, v []int) int {
	if len(u) == len(v) {
		sum := 0
		for i := range u {
			sum += absInt(v[i] - u[i])
		}
		return sum
	}
	if len(u) == 0 || len(v) == 0 {
		return 0
	}
	const inf = int(^uint(0) >> 2)
	prev := make([]int, len(v)+1)
	cur := make([]int, len(v)+1)
	for j := range prev {
		prev[j] = inf
	}
	prev[0] = 0
	for i := 1; i <= len(u); i++ {
		cur[0] = inf
		for j := 1; j <= len(v); j++ {
			m := prev[j]
			if cur[j-1] < m {
				m = cur[j-1]
			}
			if prev[j-1] < m {
				m = prev[j-1]
			}
			cur[j] = m + absInt(u[i-1]-v[j-1])
		}
		prev, cur = cur, prev
	}
	return prev[len(v)]
}

// MaxMotion is the largest single voice motion between two chords of pitches
// of equal length, each sorted low to high: the largest |v[i]-u[i]|. It is -1
// when the lengths differ.
func MaxMotion(u, v []int) int {
	if len(u) != len(v) {
		return -1
	}
	m := 0
	for i := range u {
		if d := absInt(v[i] - u[i]); d > m {
			m = d
		}
	}
	return m
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Triad is a major or minor triad on a root pitch class.
type Triad struct {
	Root  int
	Minor bool
}

// norm returns the triad with its root reduced to 0..11.
func (t Triad) norm() Triad { return Triad{Root: mod12(t.Root), Minor: t.Minor} }

// P keeps the root and swaps major and minor: C major <-> C minor.
func (t Triad) P() Triad {
	t = t.norm()
	t.Minor = !t.Minor
	return t
}

// L takes a major triad on r to the minor triad on r+4 and a minor triad on r
// to the major triad on r+8: C major <-> E minor.
func (t Triad) L() Triad {
	t = t.norm()
	if t.Minor {
		return Triad{Root: mod12(t.Root + 8)}
	}
	return Triad{Root: mod12(t.Root + 4), Minor: true}
}

// R takes a major triad on r to the minor triad on r+9 and a minor triad on r
// to the major triad on r+3: C major <-> A minor.
func (t Triad) R() Triad {
	t = t.norm()
	if t.Minor {
		return Triad{Root: mod12(t.Root + 3)}
	}
	return Triad{Root: mod12(t.Root + 9), Minor: true}
}

// Tones returns the three pitch classes of the triad, root first.
func (t Triad) Tones() []int {
	t = t.norm()
	third := 4
	if t.Minor {
		third = 3
	}
	return []int{t.Root, mod12(t.Root + third), mod12(t.Root + 7)}
}

// index numbers the 24 triads: majors 0..11, minors 12..23.
func (t Triad) index() int {
	t = t.norm()
	if t.Minor {
		return 12 + t.Root
	}
	return t.Root
}

func triadFromIndex(i int) Triad { return Triad{Root: i % 12, Minor: i >= 12} }

// TonnetzPath is the shortest word in the letters L, P and R that takes a to
// b, applying the letters left to right. Among words of the least length it
// returns the first in text order (L before P before R). It is "" when a and b
// are the same triad.
func TonnetzPath(a, b Triad) string {
	// Distance of every triad to b; each move undoes itself, so distance
	// from b equals distance to b.
	var dist [24]int
	for i := range dist {
		dist[i] = -1
	}
	start := b.index()
	dist[start] = 0
	queue := []int{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		t := triadFromIndex(cur)
		for _, nx := range [3]Triad{t.L(), t.P(), t.R()} {
			k := nx.index()
			if dist[k] < 0 {
				dist[k] = dist[cur] + 1
				queue = append(queue, k)
			}
		}
	}
	word := make([]byte, 0, 4)
	cur := a.norm()
	for dist[cur.index()] > 0 {
		d := dist[cur.index()]
		for _, mv := range [3]struct {
			letter byte
			to     Triad
		}{{'L', cur.L()}, {'P', cur.P()}, {'R', cur.R()}} {
			if dist[mv.to.index()] == d-1 {
				word = append(word, mv.letter)
				cur = mv.to
				break
			}
		}
	}
	return string(word)
}

// TonnetzDistance is the length of TonnetzPath(a, b): the fewest L, P and R
// moves between the two triads.
func TonnetzDistance(a, b Triad) int { return len(TonnetzPath(a, b)) }

// RevoiceOptions bound a revoicing: every note lies in Low..High, adjacent
// notes are at most Spacing apart (Spacing <= 0: no limit), and Keep says what
// stays as written: "first" (the first chord of a sequence), "bass" (each
// chord's lowest note keeps its written pitch class) or "none" (or "").
type RevoiceOptions struct {
	Low, High, Spacing int
	Keep               string
}

func (o RevoiceOptions) checkKeep() error {
	switch o.Keep {
	case "", "none", "first", "bass":
		return nil
	}
	return fmt.Errorf("musicmath: unknown Keep %q (want first, bass or none)", o.Keep)
}

// Voicings lists every voicing of chord: the same number of notes, each
// written pitch class used as often as written, every note from o.Low to
// o.High, strictly rising, adjacent notes at most o.Spacing apart (no limit
// when Spacing <= 0). With Keep "bass" the lowest note has the pitch class of
// the lowest written pitch. The chord's notes may be pitches or pitch classes;
// only their classes (and, for "bass", the lowest value) count. The list is in
// order of the pitch lists read as numbers. An empty chord has no voicings.
func Voicings(chord []int, o RevoiceOptions) [][]int {
	n := len(chord)
	if n == 0 || o.High < o.Low {
		return nil
	}
	var need [12]int
	lowest := chord[0]
	for _, p := range chord {
		need[mod12(p)]++
		if p < lowest {
			lowest = p
		}
	}
	bassPC := -1
	if o.Keep == "bass" {
		bassPC = mod12(lowest)
	}
	var out [][]int
	cur := make([]int, 0, n)
	var walk func(from int)
	walk = func(from int) {
		if len(cur) == n {
			out = append(out, append([]int(nil), cur...))
			return
		}
		lo := from
		hi := o.High
		if len(cur) > 0 && o.Spacing > 0 && cur[len(cur)-1]+o.Spacing < hi {
			hi = cur[len(cur)-1] + o.Spacing
		}
		for p := lo; p <= hi; p++ {
			pc := mod12(p)
			if need[pc] == 0 {
				continue
			}
			if len(cur) == 0 && bassPC >= 0 && pc != bassPC {
				continue
			}
			need[pc]--
			cur = append(cur, p)
			walk(p + 1)
			cur = cur[:len(cur)-1]
			need[pc]++
		}
	}
	walk(o.Low)
	return out
}

// cycleCost holds the sum and the largest single Motion over the neighbours of
// a closed sequence of chords.
type cycleCost struct{ sum, max int }

func (c cycleCost) less(d cycleCost) bool {
	if c.sum != d.sum {
		return c.sum < d.sum
	}
	return c.max < d.max
}

func (c cycleCost) add(m int) cycleCost {
	c.sum += m
	if m > c.max {
		c.max = m
	}
	return c
}

// RevoiceSequence picks one voicing per chord so that the sum of Motion over
// neighbours, last chord to first included, is least. With Keep "first" the
// first chord stays as written (sorted low to high), even outside the limits.
// For each allowed first voicing a table over the chords finds the best
// closed sequence. Ties: the smaller largest single Motion between
// neighbours, then the earlier voicing list (the earliest voicing index at
// the first chord, then the second, and so on). before and after are the sums
// as written (each chord sorted) and as chosen. The error names the first
// chord with no voicing, or an unknown Keep. The chords are not changed.
//
// Cost: with V voicings per chord and c chords, O(V^3 * c) Motion calls
// (V^2 * c when Keep is "first").
func RevoiceSequence(chords [][]int, o RevoiceOptions) (out [][]int, before, after int, err error) {
	if err := o.checkKeep(); err != nil {
		return nil, 0, 0, err
	}
	c := len(chords)
	if c == 0 {
		return nil, 0, 0, nil
	}
	written := make([][]int, c)
	for i, ch := range chords {
		w := append([]int(nil), ch...)
		sort.Ints(w)
		written[i] = w
	}
	lists := make([][][]int, c)
	for i := range chords {
		if i == 0 && o.Keep == "first" {
			lists[i] = [][]int{written[0]}
			continue
		}
		lists[i] = Voicings(chords[i], o)
		if len(lists[i]) == 0 {
			return nil, 0, 0, fmt.Errorf("musicmath: chord %d %v has no voicing within %d..%d (spacing %d)", i, chords[i], o.Low, o.High, o.Spacing)
		}
	}
	before = cyclicSum(written)

	var bestSeq []int
	var bestCost cycleCost
	have := false
	g := make([][]cycleCost, c)
	for i := range g {
		g[i] = make([]cycleCost, len(lists[i]))
	}
	for f := range lists[0] {
		first := lists[0][f]
		// g[i][v]: best cost of the edges from chord i (voicing v) on to the
		// closing edge back to first.
		last := c - 1
		for v := range lists[last] {
			g[last][v] = cycleCost{}.add(Motion(lists[last][v], first))
		}
		for i := last - 1; i >= 1; i-- {
			for v := range lists[i] {
				bestW := cycleCost{}
				for w := range lists[i+1] {
					cand := g[i+1][w].add(Motion(lists[i][v], lists[i+1][w]))
					if w == 0 || cand.less(bestW) {
						bestW = cand
					}
				}
				g[i][v] = bestW
			}
		}
		var total cycleCost
		if c > 1 {
			for w := range lists[1] {
				cand := g[1][w].add(Motion(first, lists[1][w]))
				if w == 0 || cand.less(total) {
					total = cand
				}
			}
		}
		if !have || total.less(bestCost) {
			have = true
			bestCost = total
			bestSeq = bestSeq[:0]
			bestSeq = append(bestSeq, f)
			if c > 1 {
				// Walk forward choosing the earliest voicing that reaches
				// the optimum.
				prevV := first
				remaining := total
				for i := 1; i < c; i++ {
					for w := range lists[i] {
						step := Motion(prevV, lists[i][w])
						cand := g[i][w].add(step)
						if cand == remaining {
							bestSeq = append(bestSeq, w)
							prevV = lists[i][w]
							remaining = g[i][w]
							break
						}
					}
				}
			}
		}
	}
	out = make([][]int, c)
	for i := range out {
		out[i] = append([]int(nil), lists[i][bestSeq[i]]...)
	}
	return out, before, cyclicSum(out), nil
}

// cyclicSum adds Motion over neighbours of a closed sequence, last to first
// included.
func cyclicSum(chords [][]int) int {
	sum := 0
	for i := range chords {
		sum += Motion(chords[i], chords[(i+1)%len(chords)])
	}
	return sum
}
