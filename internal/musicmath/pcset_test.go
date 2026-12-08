package musicmath

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func allSets() []PCSet {
	out := make([]PCSet, 4096)
	for i := range out {
		out[i] = PCSet(i)
	}
	return out
}

func TestPrimeFormsCountSetClasses(t *testing.T) {
	prime := map[PCSet]bool{}
	primeT := map[PCSet]bool{}
	byLen := map[int]map[PCSet]bool{}
	byLenT := map[int]map[PCSet]bool{}
	for n := 0; n <= 12; n++ {
		byLen[n], byLenT[n] = map[PCSet]bool{}, map[PCSet]bool{}
	}
	for _, s := range allSets() {
		prime[s.Prime()] = true
		primeT[s.PrimeT()] = true
		byLen[s.Len()][s.Prime()] = true
		byLenT[s.Len()][s.PrimeT()] = true
	}
	if len(prime) != 224 {
		t.Errorf("set classes under T and I = %d, want 224", len(prime))
	}
	if len(primeT) != 352 {
		t.Errorf("set classes under T = %d, want 352", len(primeT))
	}
	wantI := []int{1, 1, 6, 12, 29, 38, 50, 38, 29, 12, 6, 1, 1}
	wantT := []int{1, 1, 6, 19, 43, 66, 80, 66, 43, 19, 6, 1, 1}
	for n := 0; n <= 12; n++ {
		if len(byLen[n]) != wantI[n] {
			t.Errorf("size %d: %d classes under T and I, want %d", n, len(byLen[n]), wantI[n])
		}
		if len(byLenT[n]) != wantT[n] {
			t.Errorf("size %d: %d classes under T, want %d", n, len(byLenT[n]), wantT[n])
		}
	}
}

func TestPrimeInvariant(t *testing.T) {
	for _, s := range allSets() {
		p := s.Prime()
		if p.Prime() != p {
			t.Fatalf("Prime not idempotent for %03x", uint16(s))
		}
		if p.Len() != s.Len() {
			t.Fatalf("Prime changes size for %03x", uint16(s))
		}
		pt := s.PrimeT()
		if pt.PrimeT() != pt {
			t.Fatalf("PrimeT not idempotent for %03x", uint16(s))
		}
		for n := 0; n < 12; n++ {
			if s.T(n).Prime() != p || s.I().T(n).Prime() != p {
				t.Fatalf("Prime not invariant for %03x at %d", uint16(s), n)
			}
			if s.T(n).PrimeT() != pt {
				t.Fatalf("PrimeT not invariant under T for %03x at %d", uint16(s), n)
			}
		}
		if s.T(0) != s&pcMask || s.I().I() != s || s.Complement().Complement() != s {
			t.Fatalf("T(0), I, Complement are not identities for %03x", uint16(s))
		}
		if s.Prime()&1 == 0 && s != 0 {
			t.Fatalf("Prime of %03x does not hold 0", uint16(s))
		}
	}
}

func TestPCSetBasics(t *testing.T) {
	if got := PCSetOf(-1, 13, 24, 7); !reflect.DeepEqual(got.Members(), []int{0, 1, 7, 11}) {
		t.Errorf("PCSetOf members = %v", got.Members())
	}
	if PCSetOf(0, 4, 7).T(-1) != PCSetOf(11, 3, 6) {
		t.Errorf("T(-1) wrong")
	}
	if PCSetOf(0, 4, 7).I() != PCSetOf(0, 8, 5) {
		t.Errorf("I wrong")
	}
	if !PCSetOf(0, 2, 4, 5, 7, 9, 11).Contains(PCSetOf(0, 4, 7)) || PCSetOf(0, 4, 7).Contains(PCSetOf(0, 3)) {
		t.Errorf("Contains wrong")
	}
	if PCSet(0xFFFF).Len() != 12 || PCSet(0xF000).Len() != 0 {
		t.Errorf("bits above 12 are not ignored")
	}
}

func TestPrimeExamples(t *testing.T) {
	for _, s := range []PCSet{PCSetOf(0, 4, 7), PCSetOf(0, 3, 7)} {
		if got := s.Prime(); got != 137 || !reflect.DeepEqual(got.Members(), []int{0, 3, 7}) {
			t.Errorf("Prime(%v) = %d %v, want 137 [0 3 7]", s.Members(), got, got.Members())
		}
	}
	major := PCSetOf(0, 2, 4, 5, 7, 9, 11)
	if got := major.Prime().Members(); !reflect.DeepEqual(got, []int{0, 1, 3, 5, 6, 8, 10}) {
		t.Errorf("Prime(C major) = %v", got)
	}
	// The six forms of the worked example that hold 0.
	for _, c := range []struct {
		s    PCSet
		want PCSet
	}{{PCSetOf(0, 4, 7), 145}, {PCSetOf(0, 3, 8), 265}, {PCSetOf(0, 5, 9), 545}, {PCSetOf(0, 3, 7), 137}, {PCSetOf(0, 4, 9), 529}, {PCSetOf(0, 5, 8), 289}} {
		if c.s != c.want {
			t.Errorf("%v = %d, want %d", c.s.Members(), c.s, c.want)
		}
	}
}

// forteLeftPrime packs a set to the left: among all members lists that start
// at 0, the one with the smallest first interval, then the second, and so on.
func forteLeftPrime(s PCSet) PCSet {
	var best []int
	span := func(m []int) int { return m[len(m)-1] }
	for _, base := range []PCSet{s, s.I()} {
		for n := 0; n < 12; n++ {
			m := base.T(n).Members()
			if len(m) == 0 || m[0] != 0 {
				continue
			}
			if best == nil || span(m) < span(best) || (span(m) == span(best) && lexLess(m, best)) {
				best = m
			}
		}
	}
	return PCSetOf(best...)
}

func lexLess(a, b []int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// TestPrimeFormsWhereLeftPackingDiffers pins the six set classes where Prime
// (the smallest number: compare the largest member first) and left packing
// (compare the first intervals first) choose different forms. Prime gives the
// forms printed in Forte's table (5-20 is 01568, 6-Z29 023679, 6-31 014579,
// 7-20 0125679, 7-Z18 0145679, 8-26 0134578T); left packing gives the other
// forms, which are the ones Rahn's algorithm prints (5-20 is 01378). The set
// of six is computed from the two definitions; the match to Forte's table is
// from memory of the published list, not checked against the book.
func TestPrimeFormsWhereLeftPackingDiffers(t *testing.T) {
	diff := map[string]string{}
	for _, s := range allSets() {
		if p, f := s.Prime(), forteLeftPrime(s); p != f {
			diff[fmt.Sprint(p.Members())] = fmt.Sprint(f.Members())
		}
	}
	want := map[string]string{
		"[0 1 5 6 8]":        "[0 1 3 7 8]",
		"[0 2 3 6 7 9]":      "[0 1 3 6 8 9]",
		"[0 1 4 5 7 9]":      "[0 1 3 5 8 9]",
		"[0 1 2 5 6 7 9]":    "[0 1 2 4 7 8 9]",
		"[0 1 4 5 6 7 9]":    "[0 1 2 3 5 8 9]",
		"[0 1 3 4 5 7 8 10]": "[0 1 2 4 5 7 9 10]",
	}
	if !reflect.DeepEqual(diff, want) {
		t.Errorf("differing classes = %v, want %v", diff, want)
	}
}

func TestIntervalVectors(t *testing.T) {
	cases := []struct {
		name string
		s    PCSet
		want [6]int
	}{
		{"triad", PCSetOf(0, 4, 7), [6]int{0, 0, 1, 1, 1, 0}},
		{"major", PCSetOf(0, 2, 4, 5, 7, 9, 11), [6]int{2, 5, 4, 3, 6, 1}},
		{"whole tone", PCSetOf(0, 2, 4, 6, 8, 10), [6]int{0, 6, 0, 6, 0, 3}},
		{"empty", 0, [6]int{}},
		{"full", pcMask, [6]int{12, 12, 12, 12, 12, 6}},
	}
	for _, c := range cases {
		if got := c.s.IntervalVector(); got != c.want {
			t.Errorf("%s vector = %v, want %v", c.name, got, c.want)
		}
	}
	for _, s := range allSets() {
		v := s.IntervalVector()
		sum := 0
		for _, n := range v {
			sum += n
		}
		n := s.Len()
		if sum != n*(n-1)/2 {
			t.Fatalf("%03x: vector sums to %d", uint16(s), sum)
		}
		if s.Prime().IntervalVector() != v {
			t.Fatalf("%03x: Prime changes the vector", uint16(s))
		}
		if s.I().IntervalVector() != v {
			t.Fatalf("%03x: I changes the vector", uint16(s))
		}
	}
}

// The vector of a set and its complement differ by 12-2n for interval
// classes 1 to 5 and by 6-n for class 6, where n is the size of the set.
func TestIntervalVectorComplement(t *testing.T) {
	for _, s := range allSets() {
		n := s.Len()
		v, w := s.IntervalVector(), s.Complement().IntervalVector()
		for i := 0; i < 5; i++ {
			if w[i]-v[i] != 12-2*n {
				t.Fatalf("%03x: class %d differs by %d, want %d", uint16(s), i+1, w[i]-v[i], 12-2*n)
			}
		}
		if w[5]-v[5] != 6-n {
			t.Fatalf("%03x: class 6 differs by %d, want %d", uint16(s), w[5]-v[5], 6-n)
		}
		// Hexachords: equal vectors for complements (Babbitt's hexachord theorem).
		if n == 6 && v != w {
			t.Fatalf("%03x: hexachord vector differs from its complement", uint16(s))
		}
	}
}

func TestHuron(t *testing.T) {
	if got := PCSetOf(0, 4, 7).HuronMilli(); got != 2220 {
		t.Errorf("major triad = %d, want 2220", got)
	}
	if got := PCSetOf(0, 3, 7).HuronMilli(); got != 2220 {
		t.Errorf("minor triad = %d, want 2220", got)
	}
	if got := PCSetOf(0, 1, 2).HuronMilli(); got != -3438 {
		t.Errorf("cluster = %d, want -3438", got)
	}
	if got := PCSetOf(0, 2, 4, 5, 7, 9, 11).HuronMilli(); got != 4755 {
		t.Errorf("C major = %d, want 4755", got)
	}
}

func euclid(d, shift int) PCSet {
	var s PCSet
	for k := 0; k < d; k++ {
		s |= 1 << uint((12*k+shift)/d)
	}
	return s
}

func TestMaximallyEven(t *testing.T) {
	major := PCSetOf(0, 2, 4, 5, 7, 9, 11)
	yes := map[string]PCSet{
		"major":      major,
		"pentatonic": PCSetOf(0, 2, 4, 7, 9),
		"whole tone": PCSetOf(0, 2, 4, 6, 8, 10),
		"dim7":       PCSetOf(0, 3, 6, 9),
		"white keys": PCSetOf(0, 2, 4, 5, 7, 9, 11),
		"black keys": PCSetOf(1, 3, 6, 8, 10),
		"full":       pcMask,
	}
	for name, s := range yes {
		if !s.MaximallyEven() {
			t.Errorf("%s should be maximally even", name)
		}
	}
	no := map[string]PCSet{
		"harmonic minor": PCSetOf(0, 2, 3, 5, 7, 8, 11),
		"blues":          PCSetOf(0, 3, 5, 6, 7, 10),
		"empty":          0,
		"chromatic trio": PCSetOf(0, 1, 2),
	}
	for name, s := range no {
		if s.MaximallyEven() {
			t.Errorf("%s should not be maximally even", name)
		}
	}
	// The formula floor((12k+m)/d) with m = 5 gives the major scale, m = 0 the pentatonic.
	if euclid(7, 5) != major || euclid(5, 0) != PCSetOf(0, 2, 4, 7, 9) {
		t.Errorf("worked examples of P2 disagree")
	}
	// Every offset m gives a maximally even set, and for each size the maximally
	// even sets are exactly one transposition class.
	for d := 1; d <= 12; d++ {
		classes := map[PCSet]bool{}
		for m := 0; m < 12; m++ {
			e := euclid(d, m)
			if e.Len() != d || !e.MaximallyEven() {
				t.Fatalf("d=%d m=%d: %03x not maximally even", d, m, uint16(e))
			}
			classes[e.PrimeT()] = true
		}
		if len(classes) != 1 {
			t.Errorf("d=%d: %d maximally even classes", d, len(classes))
		}
	}
	// Exhaustive cross-check: the maximally even sets of each size are those
	// with at most two consecutive sizes of every generic interval.
	count := map[int]int{}
	for _, s := range allSets() {
		if s.MaximallyEven() {
			if s.Len() > 0 && !isTwoConsecutiveSizes(s) {
				t.Fatalf("%03x: MaximallyEven but generic intervals vary too much", uint16(s))
			}
			count[s.Len()]++
		}
	}
	for d := 1; d <= 12; d++ {
		n := 0
		for _, s := range allSets() {
			if s.Len() == d && isTwoConsecutiveSizes(s) {
				n++
			}
		}
		if n != count[d] {
			t.Errorf("size %d: %d sets by definition, %d by MaximallyEven", d, n, count[d])
		}
	}
}

// isTwoConsecutiveSizes tests Clough and Douthett's definition directly: for
// every generic interval, the specific intervals span one size or two
// consecutive sizes.
func isTwoConsecutiveSizes(s PCSet) bool {
	m := s.Members()
	d := len(m)
	for k := 1; k < d; k++ {
		lo, hi := 99, -1
		for i := 0; i < d; i++ {
			size := mod12(m[(i+k)%d] - m[i])
			if size < lo {
				lo = size
			}
			if size > hi {
				hi = size
			}
		}
		if hi-lo > 1 {
			return false
		}
	}
	return true
}

func TestGenerated(t *testing.T) {
	major := PCSetOf(0, 2, 4, 5, 7, 9, 11)
	pent := PCSetOf(0, 2, 4, 7, 9)
	if !major.GeneratedBy(7) || !pent.GeneratedBy(7) {
		t.Errorf("major and pentatonic should be generated by 7")
	}
	if !major.GeneratedBy(5) || !major.GeneratedBy(-7) {
		t.Errorf("major should be generated by 5 and -7 too")
	}
	if PCSetOf(0, 2, 3, 5, 7, 8, 11).GeneratedBy(7) || PCSetOf(0, 2, 4, 6, 8, 10).GeneratedBy(7) {
		t.Errorf("harmonic minor and whole tone are not generated by 7")
	}
	// P3: 5 + 7j mod 12 for j = 0..6.
	var want []int
	for j := 0; j < 7; j++ {
		want = append(want, mod12(5+7*j))
	}
	if !reflect.DeepEqual(want, []int{5, 0, 7, 2, 9, 4, 11}) {
		t.Errorf("chain of fifths = %v", want)
	}
	// A chain of 5 or 7 fifths has Myhill's property (a chain of 4 does not:
	// {0,2,5,7} has three sizes of second).
	for _, s := range allSets() {
		if n := s.Len(); (n == 5 || n == 7) && s.GeneratedBy(7) && !hasMyhill(s) {
			t.Fatalf("%03x generated by 7 but not well-formed", uint16(s))
		}
	}
	if !PCSetOf(0, 2, 5, 7).GeneratedBy(7) || hasMyhill(PCSetOf(0, 2, 5, 7)) {
		t.Errorf("{0,2,5,7} is generated by 7 and not well-formed")
	}
	if hasMyhill(PCSetOf(0, 2, 4, 6, 8, 10)) {
		t.Errorf("whole tone has one size per generic interval and is not well-formed")
	}
	if !hasMyhill(major) {
		t.Errorf("major is well-formed")
	}
}

// hasMyhill: every generic interval 1..d-1 comes in exactly two sizes.
func hasMyhill(s PCSet) bool {
	m := s.Members()
	d := len(m)
	for k := 1; k < d; k++ {
		seen := map[int]bool{}
		for i := 0; i < d; i++ {
			seen[mod12(m[(i+k)%d]-m[i])] = true
		}
		if len(seen) != 2 {
			return false
		}
	}
	return true
}

func TestFifthsDistance(t *testing.T) {
	if FifthsDistance(0, 7) != 1 || FifthsDistance(0, 6) != 6 || FifthsDistance(7, 0) != 1 {
		t.Errorf("worked examples of P4 disagree")
	}
	for a := -12; a < 24; a++ {
		for b := -12; b < 24; b++ {
			d := FifthsDistance(a, b)
			if d < 0 || d > 6 || d != FifthsDistance(b, a) {
				t.Fatalf("FifthsDistance(%d,%d) = %d", a, b, d)
			}
		}
	}
	if mod12(7*7) != 1 {
		t.Errorf("7*7 is not 1 mod 12")
	}
}

// Cicada's twelve key scales (notation.ScaleNames; project's scaleIntervals).
// A zero after degree 1 marks a degree the scale refuses; it is skipped. The
// table is copied here because internal/musicmath does not import project.
var keyScaleTable = []struct {
	name      string
	intervals [7]int
	class     []int // Prime form
	size      int
}{
	{"major", [7]int{0, 2, 4, 5, 7, 9, 11}, []int{0, 1, 3, 5, 6, 8, 10}, 7},    // 7-35
	{"minor", [7]int{0, 2, 3, 5, 7, 8, 10}, []int{0, 1, 3, 5, 6, 8, 10}, 7},    // 7-35
	{"dorian", [7]int{0, 2, 3, 5, 7, 9, 10}, []int{0, 1, 3, 5, 6, 8, 10}, 7},   // 7-35
	{"phrygian", [7]int{0, 1, 3, 5, 7, 8, 10}, []int{0, 1, 3, 5, 6, 8, 10}, 7}, // 7-35
	{"lydian", [7]int{0, 2, 4, 6, 7, 9, 11}, []int{0, 1, 3, 5, 6, 8, 10}, 7},   // 7-35
	{"mixo", [7]int{0, 2, 4, 5, 7, 9, 10}, []int{0, 1, 3, 5, 6, 8, 10}, 7},     // 7-35
	{"locrian", [7]int{0, 1, 3, 5, 6, 8, 10}, []int{0, 1, 3, 5, 6, 8, 10}, 7},  // 7-35
	{"harmonic", [7]int{0, 2, 3, 5, 7, 8, 11}, []int{0, 1, 3, 4, 6, 8, 9}, 7},  // 7-32
	{"melodic", [7]int{0, 2, 3, 5, 7, 9, 11}, []int{0, 1, 3, 4, 6, 8, 10}, 7},  // 7-34
	{"pent", [7]int{0, 0, 3, 5, 7, 0, 10}, []int{0, 2, 4, 7, 9}, 5},            // 5-35
	{"blues", [7]int{0, 0, 3, 5, 7, 0, 10}, []int{0, 2, 4, 7, 9}, 5},           // 5-35
	{"majpent", [7]int{0, 2, 4, 0, 7, 9, 0}, []int{0, 2, 4, 7, 9}, 5},          // 5-35
}

func scaleSet(intervals [7]int) PCSet {
	var s PCSet
	for i, x := range intervals {
		if i == 0 || x != 0 {
			s |= 1 << uint(x)
		}
	}
	return s
}

func TestKeyScaleSetClasses(t *testing.T) {
	if len(keyScaleTable) != 12 {
		t.Fatalf("table holds %d scales, want 12", len(keyScaleTable))
	}
	for _, c := range keyScaleTable {
		s := scaleSet(c.intervals)
		if s.Len() != c.size {
			t.Errorf("%s: %d notes, want %d", c.name, s.Len(), c.size)
		}
		if got := s.Prime().Members(); !reflect.DeepEqual(got, c.class) {
			t.Errorf("%s: prime form %v, want %v", c.name, got, c.class)
		}
	}
	// Names of the twelve scales match notation.ScaleNames (read by the test, not imported).
	src, err := os.ReadFile(filepath.Join("..", "..", "notation", "scales.go"))
	if err != nil {
		t.Skip("notation/scales.go not readable")
	}
	for _, c := range keyScaleTable {
		if !strings.Contains(string(src), `"`+c.name+`"`) {
			t.Errorf("scale %q not in notation/scales.go", c.name)
		}
	}
	// Facts the scales share: the seven modes are rotations of one set class;
	// pent, blues and majpent are rotations of the minor pentatonic class.
	rot := func(s PCSet, deg int) PCSet {
		m := s.Members()
		return PCSetOf(m[deg:]...) | PCSetOf(m[:deg]...)
	}
	major := scaleSet(keyScaleTable[0].intervals)
	for i, name := range []string{"major", "dorian", "phrygian", "lydian", "mixo", "minor", "locrian"} {
		var want PCSet
		for _, c := range keyScaleTable {
			if c.name == name {
				want = scaleSet(c.intervals)
			}
		}
		// Mode i of C major, moved to start on 0, is the mode's set.
		m := major.Members()
		got := rot(major, i).T(-m[i])
		if got != want {
			t.Errorf("%s is not rotation %d of major", name, i)
		}
	}
	// The diatonic and pentatonic collections are maximally even and equal the
	// Euclidean distribution; harmonic and melodic minor are not maximally even.
	for _, name := range []string{"major", "minor", "dorian", "phrygian", "lydian", "mixo", "locrian", "pent", "majpent"} {
		for _, c := range keyScaleTable {
			if c.name == name && !scaleSet(c.intervals).MaximallyEven() {
				t.Errorf("%s should be maximally even", name)
			}
		}
	}
	for _, name := range []string{"harmonic", "melodic"} {
		for _, c := range keyScaleTable {
			if c.name == name && scaleSet(c.intervals).MaximallyEven() {
				t.Errorf("%s should not be maximally even", name)
			}
		}
	}
	if euclid(7, 0).Prime() != major.Prime() || euclid(5, 0).Prime() != scaleSet(keyScaleTable[9].intervals).Prime() {
		t.Errorf("diatonic and pentatonic are not the Euclidean distributions of 7 and 5 in 12")
	}
}

func TestBurnsideCounts(t *testing.T) {
	// (4096 + 64 + 2*16 + 2*8 + 2*4 + 4*2) / 12 = 352; (352 + 96) / 2 = 224.
	if (4096+64+2*16+2*8+2*4+4*2)/12 != 352 || (352+96)/2 != 224 {
		t.Errorf("Burnside arithmetic is wrong")
	}
	forte := 12 + 29 + 38 + 50 + 38 + 29 + 12
	if forte != 208 {
		t.Errorf("sizes 3 to 9 sum to %d, want 208", forte)
	}
}

func rotatedMajorProfile(root int, minor bool) [12]int64 {
	p := profileMajor
	if minor {
		p = profileMinor
	}
	var d [12]int64
	for x := 0; x < 12; x++ {
		d[x] = p[mod12(x-root)]
	}
	return d
}

func TestKeyRank(t *testing.T) {
	g := KeyCorrelationRank(rotatedMajorProfile(7, false))
	if len(g) != 24 || g[0].Root != 7 || g[0].Minor || g[0].RMilli != 1000 {
		t.Errorf("major profile on G: %+v", g[0])
	}
	m := KeyCorrelationRank(rotatedMajorProfile(9, true))
	if m[0].Root != 9 || !m[0].Minor {
		t.Errorf("minor profile on A: %+v", m[0])
	}
	var scale [12]int64
	for _, x := range []int{0, 2, 4, 5, 7, 9, 11} {
		scale[x] = 480
	}
	r := KeyCorrelationRank(scale)
	want := []KeyScore{{0, false, 0}, {9, true, 0}, {7, false, 0}}
	for i, w := range want {
		if r[i].Root != w.Root || r[i].Minor != w.Minor {
			t.Errorf("rank %d = %+v, want root %d minor %v", i, r[i], w.Root, w.Minor)
		}
	}
	for i := 1; i < len(r); i++ {
		if r[i].RMilli > r[i-1].RMilli {
			t.Errorf("RMilli not descending at %d: %d after %d", i, r[i].RMilli, r[i-1].RMilli)
		}
	}
	// The rank agrees with the real-number correlation to the printed digit.
	t.Logf("C major scale: %+v %+v %+v", r[0], r[1], r[2])
	seen := map[[2]int]bool{}
	for _, k := range r {
		b := 0
		if k.Minor {
			b = 1
		}
		seen[[2]int{k.Root, b}] = true
	}
	if len(seen) != 24 {
		t.Errorf("rank holds %d distinct keys, want 24", len(seen))
	}
	if KeyCorrelationRank([12]int64{}) != nil {
		t.Errorf("all-zero durations should give nil")
	}
	var even [12]int64
	for i := range even {
		even[i] = 5
	}
	if KeyCorrelationRank(even) != nil {
		t.Errorf("equal durations should give nil")
	}
}

// Scaling the durations changes no rank.
func TestKeyRankScaleInvariant(t *testing.T) {
	d := rotatedMajorProfile(2, true)
	a := KeyCorrelationRank(d)
	for i := range d {
		d[i] *= 1_000_003
	}
	b := KeyCorrelationRank(d)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("rank changes when durations are scaled")
	}
}

func TestNoRealNumbersInNonTestFiles(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), f, src, 0); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"float32", "float64"} {
			if strings.Contains(string(src), bad) {
				t.Errorf("%s mentions %s", f, bad)
			}
		}
	}
}
