package musicmath

import (
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

// vlPermutations calls fn with every permutation of 0..n-1 (Heap's algorithm).
func vlPermutations(n int, fn func(p []int)) {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	var gen func(k int)
	gen = func(k int) {
		if k == 1 {
			fn(p)
			return
		}
		gen(k - 1)
		for i := 0; i < k-1; i++ {
			if k%2 == 0 {
				p[i], p[k-1] = p[k-1], p[i]
			} else {
				p[0], p[k-1] = p[k-1], p[0]
			}
			gen(k - 1)
		}
	}
	gen(n)
}

func vlDist(a, b int) int {
	d := mod12(a - b)
	if d > 6 {
		d = 12 - d
	}
	return d
}

// vlBrute is the minimum over every one-to-one pairing of a with b.
func vlBrute(a, b []int) int {
	best := -1
	vlPermutations(len(a), func(p []int) {
		sum := 0
		for i := range a {
			sum += vlDist(a[i], b[p[i]])
		}
		if best < 0 || sum < best {
			best = sum
		}
	})
	return best
}

// vlSubsets lists every subset of 0..11 of size k as sorted members; with
// holdZero only those holding 0.
func vlSubsets(k int, holdZero bool) [][]int {
	var out [][]int
	for mask := 0; mask < 1<<12; mask++ {
		s := PCSet(mask)
		if s.Len() != k || (holdZero && mask&1 == 0) {
			continue
		}
		out = append(out, s.Members())
	}
	return out
}

func TestVoiceLeadingExamples(t *testing.T) {
	cases := []struct {
		name string
		a, b []int
		want int
	}{
		{"C to F major", []int{0, 4, 7}, []int{0, 5, 9}, 3},
		{"C major to A minor", []int{0, 4, 7}, []int{9, 0, 4}, 2},
		{"C major to E minor", []int{0, 4, 7}, []int{4, 7, 11}, 1},
		{"C major to C minor", []int{0, 4, 7}, []int{0, 3, 7}, 1},
		{"A minor to F major", []int{9, 0, 4}, []int{9, 0, 5}, 1},
		{"F# half-diminished to F dominant seventh", []int{6, 9, 0, 4}, []int{5, 9, 0, 3}, 2},
		{"C minor to F minor, a hand-worked limit", []int{0, 4, 7}, []int{0, 5, 8}, 2},
		{"doubled note", []int{0, 0, 4, 7}, []int{11, 2, 5, 7}, 4},
		{"tritone substitution G7 to Db7", []int{7, 11, 2, 5}, []int{1, 5, 8, 11}, 2},
		{"same chord", []int{0, 4, 7}, []int{7, 0, 4}, 0},
		{"one voice, the short way", []int{11}, []int{1}, 2},
		{"empty", nil, nil, 0},
	}
	for _, c := range cases {
		got, pairs := VoiceLeading(c.a, c.b)
		if got != c.want {
			t.Errorf("%s: VoiceLeading(%v, %v) = %d, want %d", c.name, c.a, c.b, got, c.want)
		}
		sum := 0
		for _, p := range pairs {
			sum += vlDist(p[0], p[1])
		}
		if sum != got {
			t.Errorf("%s: pairs %v sum to %d, size %d", c.name, pairs, sum, got)
		}
	}
	// Negative and large pitches reduce modulo 12.
	if got, _ := VoiceLeading([]int{-12, 52, 67}, []int{0, 5, 9}); got != 3 {
		t.Errorf("unreduced input: got %d, want 3", got)
	}
	// Dominant seventh to its tonic: four notes to three, an uneven case.
	if got, _ := VoiceLeadingUneven([]int{7, 11, 2, 5}, []int{0, 4, 7}); got != 4 {
		t.Errorf("G7 to C major: got %d, want 4", got)
	}
	// H2 limit: F minor is nearer than F major in semitones, farther in moves.
	if got, _ := VoiceLeading([]int{0, 4, 7}, []int{0, 5, 9}); got != 3 {
		t.Errorf("C to F major: %d", got)
	}
	if d := TonnetzDistance(Triad{0, false}, Triad{5, false}); d != 2 {
		t.Errorf("C major to F major in moves: %d, want 2", d)
	}
	if d := TonnetzDistance(Triad{0, false}, Triad{5, true}); d != 3 {
		t.Errorf("C major to F minor in moves: %d, want 3", d)
	}
}

func TestVoiceLeadingAgainstBruteForce(t *testing.T) {
	// Exhaustive: for sizes 1 to 6, every pair of pitch-class sets where the
	// first holds 0 (transposition invariance, tested below, covers the rest).
	total := 0
	for k := 1; k <= 6; k++ {
		sets := vlSubsets(k, true)
		all := vlSubsets(k, false)
		for _, a := range sets {
			for _, b := range all {
				got, _ := VoiceLeading(a, b)
				if want := vlBrute(a, b); got != want {
					t.Fatalf("VoiceLeading(%v, %v) = %d, brute force %d", a, b, got, want)
				}
				total++
			}
		}
	}
	t.Logf("exhaustive: %d ordered pairs of pitch-class sets of size 1 to 6, first holding 0", total)

	// Exhaustive without the 0 restriction for sets up to 4 notes.
	total = 0
	for k := 1; k <= 4; k++ {
		all := vlSubsets(k, false)
		for _, a := range all {
			for _, b := range all {
				got, _ := VoiceLeading(a, b)
				if want := vlBrute(a, b); got != want {
					t.Fatalf("VoiceLeading(%v, %v) = %d, brute force %d", a, b, got, want)
				}
				total++
			}
		}
	}
	t.Logf("exhaustive: %d ordered pairs of sets of size 1 to 4, any transposition", total)

	// Fixed-seed sample of chords that may repeat a class, sizes 1 to 6.
	rng := rand.New(rand.NewSource(20261208))
	const samples = 200000
	for i := 0; i < samples; i++ {
		n := 1 + rng.Intn(6)
		a := make([]int, n)
		b := make([]int, n)
		for j := range a {
			a[j] = rng.Intn(12)
			b[j] = rng.Intn(12)
		}
		got, pairs := VoiceLeading(a, b)
		if want := vlBrute(a, b); got != want {
			t.Fatalf("VoiceLeading(%v, %v) = %d, brute force %d", a, b, got, want)
		}
		// pairs use every note of each chord exactly once
		var pa, pb []int
		for _, p := range pairs {
			pa = append(pa, p[0])
			pb = append(pb, p[1])
		}
		sort.Ints(pa)
		sort.Ints(pb)
		sa := append([]int(nil), a...)
		sb := append([]int(nil), b...)
		sort.Ints(sa)
		sort.Ints(sb)
		if !reflect.DeepEqual(pa, sa) || !reflect.DeepEqual(pb, sb) {
			t.Fatalf("pairs %v do not use each note once for %v %v", pairs, a, b)
		}
	}
	t.Logf("fixed-seed sample: %d pairs of chords of 1 to 6 notes, classes may repeat", samples)
}

func TestVoiceLeadingProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	randChord := func(n int) []int {
		c := make([]int, n)
		for i := range c {
			c[i] = rng.Intn(12)
		}
		return c
	}
	equalMulti := func(a, b []int) bool {
		x := reduce12(a)
		y := reduce12(b)
		sort.Ints(x)
		sort.Ints(y)
		return reflect.DeepEqual(x, y)
	}
	const samples = 100000
	for i := 0; i < samples; i++ {
		n := 1 + rng.Intn(6)
		a, b, c := randChord(n), randChord(n), randChord(n)
		ab, _ := VoiceLeading(a, b)
		ba, _ := VoiceLeading(b, a)
		if ab != ba {
			t.Fatalf("not symmetric: d(%v,%v)=%d d(b,a)=%d", a, b, ab, ba)
		}
		if (ab == 0) != equalMulti(a, b) {
			t.Fatalf("zero iff equal fails for %v %v: %d", a, b, ab)
		}
		bc, _ := VoiceLeading(b, c)
		ac, _ := VoiceLeading(a, c)
		if ac > ab+bc {
			t.Fatalf("triangle: d(%v,%v)=%d > %d + %d", a, c, ac, ab, bc)
		}
		k := rng.Intn(24) - 12
		ta, tb := make([]int, n), make([]int, n)
		for j := range a {
			ta[j] = a[j] + k
			tb[j] = b[j] + k
		}
		if d, _ := VoiceLeading(ta, tb); d != ab {
			t.Fatalf("transposition by %d changes d(%v,%v): %d vs %d", k, a, b, d, ab)
		}
	}
	// Triangle, symmetry and zero over every pair and triple of triads and
	// seventh chords of one kind (small, exhaustive).
	var chords [][]int
	for r := 0; r < 12; r++ {
		chords = append(chords, []int{r, r + 4, r + 7}, []int{r, r + 3, r + 7}, []int{r, r + 3, r + 6}, []int{r, r + 4, r + 8})
	}
	for _, a := range chords {
		for _, b := range chords {
			ab, _ := VoiceLeading(a, b)
			ba, _ := VoiceLeading(b, a)
			if ab != ba {
				t.Fatalf("not symmetric on triads: %v %v", a, b)
			}
			for _, c := range chords {
				bc, _ := VoiceLeading(b, c)
				ac, _ := VoiceLeading(a, c)
				if ac > ab+bc {
					t.Fatalf("triangle on triads: %v %v %v", a, b, c)
				}
			}
		}
	}
	t.Logf("properties: %d random sextuple-size samples plus all triples of %d triads", samples, len(chords))
}

// vlCoverBrute is the least size over every set of pairs in which each note of
// each chord is in some pair (the definition of a voice leading, H1).
func vlCoverBrute(a, b []int) int {
	m, n := len(a), len(b)
	edges := m * n
	best := -1
	for mask := 1; mask < 1<<uint(edges); mask++ {
		var ca, cb int
		sum := 0
		for e := 0; e < edges; e++ {
			if mask>>uint(e)&1 == 1 {
				i, j := e/n, e%n
				ca |= 1 << uint(i)
				cb |= 1 << uint(j)
				sum += vlDist(a[i], b[j])
			}
		}
		if ca == 1<<uint(m)-1 && cb == 1<<uint(n)-1 && (best < 0 || sum < best) {
			best = sum
		}
	}
	return best
}

func TestUneven(t *testing.T) {
	a, b := []int{0, 4, 7}, []int{0, 4, 7, 10}
	size, pairs := VoiceLeadingUneven(a, b)
	if size != 2 {
		t.Fatalf("(0,4,7) to (0,4,7,10) = %d, want 2", size)
	}
	if !vlCovers(pairs, a, b) {
		t.Fatalf("pairs %v do not use every note of both chords", pairs)
	}
	if size2, _ := VoiceLeadingUneven(b, a); size2 != 2 {
		t.Fatalf("reverse: %d", size2)
	}

	rng := rand.New(rand.NewSource(99))
	randChord := func(n int) []int {
		c := make([]int, n)
		for i := range c {
			c[i] = rng.Intn(12)
		}
		return c
	}
	// Against the definition itself (every edge cover, 2^(m*n) subsets) when
	// m*n <= 15; against the order-free symmetric and covering checks for all
	// sizes up to 6.
	checked, covered := 0, 0
	for m := 1; m <= 6; m++ {
		for n := 1; n <= 6; n++ {
			if m == n {
				continue
			}
			samples := 2000
			if m*n <= 15 {
				samples = 600
			}
			for i := 0; i < samples; i++ {
				x, y := randChord(m), randChord(n)
				got, pairs := VoiceLeadingUneven(x, y)
				if !vlCovers(pairs, x, y) {
					t.Fatalf("pairs %v do not cover %v %v", pairs, x, y)
				}
				sum := 0
				for _, p := range pairs {
					sum += vlDist(p[0], p[1])
				}
				if sum != got {
					t.Fatalf("pair sum %d != size %d for %v %v", sum, got, x, y)
				}
				rev, _ := VoiceLeadingUneven(y, x)
				if rev != got {
					t.Fatalf("not symmetric for %v %v: %d vs %d", x, y, got, rev)
				}
				if m*n <= 15 {
					if want := vlCoverBrute(x, y); got != want {
						t.Fatalf("VoiceLeadingUneven(%v, %v) = %d, every edge cover gives %d", x, y, got, want)
					}
					covered++
				}
				checked++
			}
		}
	}
	t.Logf("uneven: %d fixed-seed pairs of sizes (1..6, 1..6, unequal); %d of them against every edge cover", checked, covered)

	// Zero only when the two chords hold the same classes.
	for m := 1; m <= 4; m++ {
		for _, x := range vlSubsets(m, false) {
			for _, y := range vlSubsets(m+1, true) {
				got, _ := VoiceLeadingUneven(x, y)
				if (got == 0) != (PCSetOf(x...) == PCSetOf(y...)) {
					t.Fatalf("zero iff same set fails for %v %v: %d", x, y, got)
				}
			}
		}
	}
	// Limits.
	if s, p := VoiceLeadingUneven([]int{0}, nil); s != -1 || p != nil {
		t.Errorf("empty against one note: %d %v", s, p)
	}
	if s, _ := VoiceLeadingUneven([]int{0, 1, 2, 3, 4, 5, 6}, []int{0}); s != -1 {
		t.Errorf("seven notes: %d", s)
	}
	// VoiceLeading with different lengths forwards to the uneven case.
	if s, _ := VoiceLeading(a, b); s != 2 {
		t.Errorf("VoiceLeading forwards: %d", s)
	}
}

// vlCovers reports whether every note of a and of b is in some pair, and each
// pair joins a note of a to a note of b.
func vlCovers(pairs [][2]int, a, b []int) bool {
	usedA := map[int]bool{}
	usedB := map[int]bool{}
	for _, p := range pairs {
		usedA[p[0]] = true
		usedB[p[1]] = true
	}
	for _, x := range a {
		if !usedA[mod12(x)] {
			return false
		}
	}
	for _, y := range b {
		if !usedB[mod12(y)] {
			return false
		}
	}
	return true
}

func TestCommonTones(t *testing.T) {
	if got := CommonTones([]int{0, 4, 7}, []int{9, 0, 4}); !reflect.DeepEqual(got, []int{0, 4}) {
		t.Errorf("C major, A minor: %v", got)
	}
	if got := CommonTones([]int{0, 4, 7}, []int{0, 3, 7}); !reflect.DeepEqual(got, []int{0, 7}) {
		t.Errorf("C major, C minor: %v", got)
	}
	if got := CommonTones([]int{0, 4, 7}, []int{1, 5, 8}); got != nil {
		t.Errorf("no common tones: %v", got)
	}
	if got := CommonTones([]int{12, 16}, []int{-8, 5}); !reflect.DeepEqual(got, []int{4}) {
		t.Errorf("unreduced: %v", got)
	}
}

func TestTriads(t *testing.T) {
	c := Triad{0, false}
	if got := c.R(); got != (Triad{9, true}) {
		t.Errorf("R(C major) = %v", got)
	}
	if got := c.L(); got != (Triad{4, true}) {
		t.Errorf("L(C major) = %v", got)
	}
	if got := c.P(); got != (Triad{0, true}) {
		t.Errorf("P(C major) = %v", got)
	}
	// Minor side: A minor R is C major, E minor L is C major, C minor P is C major.
	if got := (Triad{9, true}).R(); got != c {
		t.Errorf("R(A minor) = %v", got)
	}
	if got := (Triad{4, true}).L(); got != c {
		t.Errorf("L(E minor) = %v", got)
	}

	var all []Triad
	for r := 0; r < 12; r++ {
		all = append(all, Triad{r, false}, Triad{r, true})
	}
	for _, x := range all {
		if x.P().P() != x || x.L().L() != x || x.R().R() != x {
			t.Errorf("a move is not an involution at %v", x)
		}
		// Each move keeps two notes and moves the third by 1 or 2 semitones.
		for name, y := range map[string]Triad{"P": x.P(), "L": x.L(), "R": x.R()} {
			if n := len(CommonTones(x.Tones(), y.Tones())); n != 2 {
				t.Errorf("%s from %v keeps %d notes", name, x, n)
			}
			if d, _ := VoiceLeading(x.Tones(), y.Tones()); d < 1 || d > 2 {
				t.Errorf("%s from %v moves %d semitones", name, x, d)
			}
		}
	}
	// One orbit: every triad is reachable from C major.
	seen := map[Triad]bool{c: true}
	queue := []Triad{c}
	for len(queue) > 0 {
		x := queue[0]
		queue = queue[1:]
		for _, y := range []Triad{x.L(), x.P(), x.R()} {
			if !seen[y] {
				seen[y] = true
				queue = append(queue, y)
			}
		}
	}
	if len(seen) != 24 {
		t.Errorf("orbit of C major has %d triads, want 24", len(seen))
	}

	// Named paths worked by hand.
	for _, tc := range []struct {
		a, b Triad
		want string
	}{
		{c, Triad{7, false}, "LR"},
		{c, Triad{5, false}, "RL"},
		{Triad{9, true}, Triad{5, false}, "L"},
		{c, c, ""},
		{c, Triad{0, true}, "P"},
	} {
		if got := TonnetzPath(tc.a, tc.b); got != tc.want {
			t.Errorf("TonnetzPath(%v, %v) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
	}

	// The table: symmetric, zero only on the diagonal, each path walks to its
	// target, and the diameter is printed.
	diameter := 0
	var far [2]Triad
	counts := map[int]int{}
	for _, a := range all {
		for _, b := range all {
			d := TonnetzDistance(a, b)
			if d != TonnetzDistance(b, a) {
				t.Fatalf("table not symmetric at %v %v", a, b)
			}
			if (d == 0) != (a == b) {
				t.Fatalf("zero off the diagonal at %v %v", a, b)
			}
			cur := a
			for _, ch := range TonnetzPath(a, b) {
				switch ch {
				case 'L':
					cur = cur.L()
				case 'P':
					cur = cur.P()
				case 'R':
					cur = cur.R()
				}
			}
			if cur != b {
				t.Fatalf("path %q from %v ends at %v, not %v", TonnetzPath(a, b), a, cur, b)
			}
			if a == c {
				counts[d]++
			}
			if d > diameter {
				diameter, far = d, [2]Triad{a, b}
			}
		}
	}
	t.Logf("longest shortest path over all 576 pairs: %d moves (e.g. %v to %v: %q); triads at each distance from C major: %v", diameter, far[0], far[1], TonnetzPath(far[0], far[1]), counts)
	// The definition gives 5, found by computing the table; the 3-regular
	// graph on 24 triads has 1, 3, 6, 8, 5, 1 triads at distances 0 to 5.
	if diameter != 5 {
		t.Errorf("diameter %d, want 5", diameter)
	}
	if !reflect.DeepEqual(counts, map[int]int{0: 1, 1: 3, 2: 6, 3: 8, 4: 5, 5: 1}) {
		t.Errorf("distance counts from C major: %v", counts)
	}
}

func TestMotion(t *testing.T) {
	for _, tc := range []struct {
		u, v []int
		want int
	}{
		{[]int{57, 60, 64}, []int{53, 57, 60}, 11},
		{[]int{57, 60, 64}, []int{57, 60, 65}, 1},
		{[]int{53, 57, 60}, []int{52, 57, 60}, 1},
		{[]int{60, 64, 67}, []int{60, 64, 67, 72}, 5},
		{[]int{60, 64, 67, 72}, []int{60, 64, 67}, 5},
		{nil, nil, 0},
		{[]int{60}, nil, 0},
	} {
		if got := Motion(tc.u, tc.v); got != tc.want {
			t.Errorf("Motion(%v, %v) = %d, want %d", tc.u, tc.v, got, tc.want)
		}
	}
	if MaxMotion([]int{57, 60, 64}, []int{53, 57, 60}) != 4 || MaxMotion([]int{1}, []int{1, 2}) != -1 {
		t.Errorf("MaxMotion wrong")
	}
	// Equal lengths: sorted pairing is the best of all pairings.
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 20000; i++ {
		n := 1 + rng.Intn(6)
		u, v := make([]int, n), make([]int, n)
		for j := range u {
			u[j], v[j] = 40+rng.Intn(40), 40+rng.Intn(40)
		}
		sort.Ints(u)
		sort.Ints(v)
		best := -1
		vlPermutations(n, func(p []int) {
			s := 0
			for j := range u {
				s += absInt(u[j] - v[p[j]])
			}
			if best < 0 || s < best {
				best = s
			}
		})
		if got := Motion(u, v); got != best {
			t.Fatalf("Motion(%v, %v) = %d, brute force %d", u, v, got, best)
		}
	}
	// Different lengths: the table equals the least order-preserving cover.
	for i := 0; i < 5000; i++ {
		m, n := 1+rng.Intn(4), 1+rng.Intn(4)
		if m == n {
			continue
		}
		u, v := make([]int, m), make([]int, n)
		for j := range u {
			u[j] = 40 + rng.Intn(40)
		}
		for j := range v {
			v[j] = 40 + rng.Intn(40)
		}
		sort.Ints(u)
		sort.Ints(v)
		best := -1
		edges := m * n
		for mask := 1; mask < 1<<uint(edges); mask++ {
			var ca, cb, s int
			for e := 0; e < edges; e++ {
				if mask>>uint(e)&1 == 1 {
					ca |= 1 << uint(e/n)
					cb |= 1 << uint(e%n)
					s += absInt(u[e/n] - v[e%n])
				}
			}
			if ca == 1<<uint(m)-1 && cb == 1<<uint(n)-1 && (best < 0 || s < best) {
				best = s
			}
		}
		if got := Motion(u, v); got != best {
			t.Fatalf("Motion(%v, %v) = %d, every edge cover gives %d", u, v, got, best)
		}
	}
}

func TestVoicings(t *testing.T) {
	o := RevoiceOptions{Low: 55, High: 67, Spacing: 12}
	got := Voicings([]int{0, 4, 7}, o)
	for _, v := range got {
		if len(v) != 3 {
			t.Fatalf("voicing %v", v)
		}
		for i := range v {
			if v[i] < 55 || v[i] > 67 || (i > 0 && (v[i] <= v[i-1] || v[i]-v[i-1] > 12)) {
				t.Fatalf("voicing %v breaks a limit", v)
			}
		}
		if PCSetOf(v...) != PCSetOf(0, 4, 7) {
			t.Fatalf("voicing %v has wrong classes", v)
		}
	}
	if !sort.SliceIsSorted(got, func(i, j int) bool {
		a, b := got[i], got[j]
		for k := range a {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	}) {
		t.Errorf("voicings out of order")
	}
	// Independent count: every rising triple in the range with the right classes.
	want := 0
	for a := 55; a <= 67; a++ {
		for b := a + 1; b <= 67 && b-a <= 12; b++ {
			for c := b + 1; c <= 67 && c-b <= 12; c++ {
				pcs := []int{mod12(a), mod12(b), mod12(c)}
				sort.Ints(pcs)
				if reflect.DeepEqual(pcs, []int{0, 4, 7}) {
					want++
				}
			}
		}
	}
	if len(got) != want || want == 0 {
		t.Errorf("got %d voicings, independent count %d", len(got), want)
	}
	// Bass: the lowest written pitch class stays lowest.
	for _, v := range Voicings([]int{64, 67, 72}, RevoiceOptions{Low: 55, High: 79, Spacing: 12, Keep: "bass"}) {
		if mod12(v[0]) != 4 {
			t.Fatalf("bass moved: %v", v)
		}
	}
	// A doubled class is used twice.
	for _, v := range Voicings([]int{0, 0, 7}, RevoiceOptions{Low: 48, High: 72, Spacing: 12}) {
		n := 0
		for _, p := range v {
			if mod12(p) == 0 {
				n++
			}
		}
		if n != 2 {
			t.Fatalf("doubled class used %d times in %v", n, v)
		}
	}
	if Voicings(nil, o) != nil || Voicings([]int{0}, RevoiceOptions{Low: 10, High: 5}) != nil {
		t.Errorf("empty cases")
	}
}

func TestRevoiceSequence(t *testing.T) {
	chords := [][]int{{57, 60, 64}, {53, 57, 60}}
	out, before, after, err := RevoiceSequence(chords, RevoiceOptions{Low: 48, High: 72, Spacing: 12, Keep: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, [][]int{{57, 60, 64}, {57, 60, 65}}) || before != 22 || after != 2 {
		t.Errorf("got %v before %d after %d", out, before, after)
	}
	if !reflect.DeepEqual(chords, [][]int{{57, 60, 64}, {53, 57, 60}}) {
		t.Errorf("input changed: %v", chords)
	}

	// An error names the first chord with no voicing.
	_, _, _, err = RevoiceSequence([][]int{{57, 60, 64}, {53, 57, 60}}, RevoiceOptions{Low: 60, High: 61, Spacing: 12})
	if err == nil {
		t.Errorf("expected an error")
	} else {
		t.Logf("error text: %v", err)
	}
	if _, _, _, err = RevoiceSequence(chords, RevoiceOptions{Low: 48, High: 72, Keep: "x"}); err == nil {
		t.Errorf("expected an error for Keep")
	}
	if out, b, a, err := RevoiceSequence(nil, RevoiceOptions{}); out != nil || b != 0 || a != 0 || err != nil {
		t.Errorf("empty sequence")
	}

	// Against brute force over every combination, for several keep modes.
	prog := [][]int{{48, 52, 55}, {53, 57, 60}, {55, 59, 62}, {48, 52, 55}}
	for _, keep := range []string{"none", "bass", "first"} {
		o := RevoiceOptions{Low: 50, High: 70, Spacing: 12, Keep: keep}
		got, _, after, err := RevoiceSequence(prog, o)
		if err != nil {
			t.Fatal(err)
		}
		lists := make([][][]int, len(prog))
		for i := range prog {
			lists[i] = Voicings(prog[i], o)
			if i == 0 && keep == "first" {
				lists[0] = [][]int{prog[0]}
			}
		}
		best := -1
		var walk func(i int, cur [][]int)
		walk = func(i int, cur [][]int) {
			if i == len(prog) {
				if s := cyclicSum(cur); best < 0 || s < best {
					best = s
				}
				return
			}
			for _, v := range lists[i] {
				walk(i+1, append(cur, v))
			}
		}
		walk(0, nil)
		if after != best || cyclicSum(got) != best {
			t.Errorf("keep %s: after %d, brute force %d", keep, after, best)
		}
		t.Logf("keep %s: %v after %d (voicings per chord %d, %d, %d, %d)", keep, got, after, len(lists[0]), len(lists[1]), len(lists[2]), len(lists[3]))
	}
}

func TestVoiceLeadingCost(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	const pairs = 10000
	as := make([][]int, pairs)
	bs := make([][]int, pairs)
	for i := range as {
		as[i], bs[i] = make([]int, 6), make([]int, 6)
		for j := 0; j < 6; j++ {
			as[i][j], bs[i][j] = rng.Intn(12), rng.Intn(12)
		}
	}
	start := time.Now()
	sum := 0
	for i := range as {
		s, _ := VoiceLeading(as[i], bs[i])
		sum += s
	}
	elapsed := time.Since(start)
	bstart := time.Now()
	bsum := 0
	for i := range as {
		bsum += vlBrute(as[i], bs[i])
	}
	belapsed := time.Since(bstart)
	if sum != bsum {
		t.Fatalf("rotation sum %d, brute force sum %d", sum, bsum)
	}
	t.Logf("%d six-note pairs: rotation method %v; brute force over 720 pairings %v", pairs, elapsed, belapsed)
}

func BenchmarkVoiceLeadingSixNotes(b *testing.B) {
	x := []int{0, 2, 4, 5, 7, 9}
	y := []int{1, 3, 5, 6, 8, 10}
	for i := 0; i < b.N; i++ {
		VoiceLeading(x, y)
	}
}
