package musicmath

import (
	"reflect"
	"sort"
	"testing"
)

func row(t *testing.T, s string) Rhythm {
	t.Helper()
	r, err := ParseRow(s)
	if err != nil {
		t.Fatalf("ParseRow(%q): %v", s, err)
	}
	return r
}

// bruteNecklace is the necklace form by the definition: the greatest string
// among all rotations, built as text without the bit tricks in rhythm.go.
func bruteNecklace(s string) string {
	best := s
	for i := 1; i < len(s); i++ {
		if c := s[i:] + s[:i]; c > best {
			best = c
		}
	}
	return best
}

func reverseText(s string) string {
	// The onset at step i moves to step (n-i) mod n: step 0 stays, the rest reverse.
	if len(s) < 2 {
		return s
	}
	b := []byte(s)
	for i, j := 1, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

func rowOfBits(n int, bits uint64) string {
	return Rhythm{N: n, Bits: bits}.String()
}

func TestParseRow(t *testing.T) {
	r := row(t, "x.X. x")
	if r.N != 5 || r.Bits != 0b10101 {
		t.Fatalf("got %+v", r)
	}
	if r.String() != "x.x.x" {
		t.Fatalf("String = %q", r.String())
	}
	for _, bad := range []string{"", "   ", "x-x", "xo"} {
		if _, err := ParseRow(bad); err == nil {
			t.Errorf("ParseRow(%q) succeeded", bad)
		}
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = '.'
	}
	if _, err := ParseRow(string(long)); err == nil {
		t.Error("65 steps accepted")
	}
	if r64, err := ParseRow(string(long[:64])); err != nil || r64.N != 64 {
		t.Errorf("64 steps: %v %v", r64, err)
	}
}

func TestEuclidMatchesToussaint(t *testing.T) {
	want := []struct {
		k, n int
		row  string
	}{
		{1, 2, "x."}, {1, 3, "x.."}, {1, 4, "x..."}, {4, 12, "x..x..x..x.."},
		{2, 3, "x.x"}, {2, 5, "x.x.."}, {3, 4, "x.xx"}, {3, 5, "x.x.x"},
		{3, 7, "x.x.x.."}, {3, 8, "x..x..x."}, {4, 7, "x.x.x.x"}, {4, 9, "x.x.x.x.."},
		{4, 11, "x..x..x..x."}, {5, 6, "x.xxxx"}, {5, 7, "x.xx.xx"}, {5, 8, "x.xx.xx."},
		{5, 9, "x.x.x.x.x"}, {5, 11, "x.x.x.x.x.."}, {5, 12, "x..x.x..x.x."},
		{5, 13, "x..x.x..x.x.."}, {5, 16, "x..x..x..x..x..."}, {7, 8, "x.xxxxxx"},
		{7, 12, "x.xx.x.xx.x."}, {7, 16, "x..x.x.x..x.x.x."}, {9, 16, "x.xx.x.x.xx.x.x."},
		{11, 24, "x..x.x.x.x.x..x.x.x.x.x."}, {13, 24, "x.xx.x.x.x.x.xx.x.x.x.x."},
	}
	if len(want) != 27 {
		t.Fatalf("table has %d rows, want 27", len(want))
	}
	for _, w := range want {
		if got := Euclid(w.k, w.n).String(); got != w.row {
			t.Errorf("E(%d,%d) = %s, want %s", w.k, w.n, got, w.row)
		}
	}
}

func TestEuclidEdges(t *testing.T) {
	if got := Euclid(0, 5).String(); got != "....." {
		t.Errorf("E(0,5) = %s", got)
	}
	if got := Euclid(5, 5).String(); got != "xxxxx" {
		t.Errorf("E(5,5) = %s", got)
	}
	if got := Euclid(4, 10).String(); got != "x..x.x..x." {
		t.Errorf("E(4,10) = %s", got)
	}
	if got := Euclid(5, 13).String(); got != "x..x.x..x.x.." {
		t.Errorf("E(5,13) = %s", got)
	}
	// The same two interval sizes in the wrong order (3,3,2,2) is not Euclidean.
	if ok, _ := row(t, "x..x..x.x.").IsEuclidean(); ok {
		t.Error("intervals 3,3,2,2 reported Euclidean")
	}
	if ok, rot := row(t, "x..x.x..x.").IsEuclidean(); !ok || rot != 0 {
		t.Errorf("E(4,10) IsEuclidean = %v, %d", ok, rot)
	}
	if ok, rot := row(t, ".....").IsEuclidean(); !ok || rot != 0 {
		t.Errorf("empty row: %v, %d", ok, rot)
	}
	if ok, rot := row(t, "xxxx").IsEuclidean(); !ok || rot != 0 {
		t.Errorf("full row: %v, %d", ok, rot)
	}
}

// TestEuclidExhaustive checks every E(k,n) for 1 <= k <= n <= 64 against the
// properties of the definition, not against a second copy of the algorithm.
func TestEuclidExhaustive(t *testing.T) {
	for n := 1; n <= 64; n++ {
		for k := 1; k <= n; k++ {
			e := Euclid(k, n)
			if e.N != n {
				t.Fatalf("E(%d,%d).N = %d", k, n, e.N)
			}
			if e.K() != k {
				t.Fatalf("E(%d,%d) has %d onsets", k, n, e.K())
			}
			if e.Bits&1 == 0 {
				t.Fatalf("E(%d,%d) = %s: step 0 is not an onset", k, n, e)
			}
			lo, hi := n/k, (n+k-1)/k
			sum := 0
			for _, d := range e.IOI() {
				sum += d
				if d != lo && d != hi {
					t.Fatalf("E(%d,%d) = %s: interval %d, want %d or %d", k, n, e, d, lo, hi)
				}
			}
			if sum != n {
				t.Fatalf("E(%d,%d): intervals add to %d", k, n, sum)
			}
			// A rotation of the maximally even placement floor(j*n/k).
			f := EuclidFloor(k, n)
			found := false
			for s := 0; s < n; s++ {
				if f.Rotate(s) == e {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("E(%d,%d) = %s is no rotation of floor placement %s", k, n, e, f)
			}
			if e.Necklace() != f.Necklace() {
				t.Fatalf("E(%d,%d) necklace %s != floor necklace %s", k, n, e.Necklace(), f.Necklace())
			}
			if ok, rot := e.IsEuclidean(); !ok || rot != 0 {
				t.Fatalf("E(%d,%d).IsEuclidean = %v, %d", k, n, ok, rot)
			}
			if ok, _ := f.IsEuclidean(); !ok {
				t.Fatalf("floor placement %s of (%d,%d) not Euclidean", f, k, n)
			}
		}
	}
}

// TestEuclidFloorDefinition pins the floor placement itself.
func TestEuclidFloorDefinition(t *testing.T) {
	if got := EuclidFloor(3, 8).Onsets(); !reflect.DeepEqual(got, []int{0, 2, 5}) {
		t.Errorf("floor(3,8) = %v", got)
	}
	if got := EuclidFloor(3, 8).String(); got != "x.x..x.." {
		t.Errorf("floor(3,8) = %s", got)
	}
}

func TestNamedRhythms(t *testing.T) {
	// Rotations the sources name: bossa-nova starts on the third onset, samba
	// on the last.
	if got := Euclid(5, 16).Rotate(10).String(); got != "x..x..x...x..x.." {
		t.Errorf("bossa = %s", got)
	}
	if got := Euclid(7, 16).Rotate(2).String(); got != "x.x..x.x.x..x.x." {
		t.Errorf("samba = %s", got)
	}
}

func TestRotation(t *testing.T) {
	cases := []struct {
		got  Rhythm
		want string
	}{
		{Euclid(3, 8).Rotate(2), "x.x..x.."},
		{Euclid(6, 16).Rotate(3), "x..x..x.x..x..x."},
		{Euclid(5, 16).Rotate(10), "x..x..x...x..x.."},
	}
	for _, c := range cases {
		if c.got.String() != c.want {
			t.Errorf("got %s, want %s", c.got, c.want)
		}
	}
	r := row(t, "x.xx..x")
	if r.Rotate(-1) != r.Rotate(6) || r.Rotate(7) != r {
		t.Error("Rotate does not wrap")
	}
	full := Euclid(64, 64)
	if full.Rotate(5) != full {
		t.Error("full 64-step row changes on rotation")
	}
}

func TestReflectComplement(t *testing.T) {
	r := row(t, "x..x..x.")
	// Onsets 0,3,6 -> 0,5,2.
	if got := r.Reflect().String(); got != "x.x..x.." {
		t.Errorf("Reflect = %s", got)
	}
	if r.Reflect().Reflect() != r {
		t.Error("Reflect twice differs")
	}
	if got := r.Complement().String(); got != ".xx.xx.x" {
		t.Errorf("Complement = %s", got)
	}
	if Euclid(64, 64).Complement().Bits != 0 {
		t.Error("complement of full 64-step row")
	}
}

func TestPeriodCell(t *testing.T) {
	r := row(t, "x.xx.x.xx.x.")
	if r.Period() != 12 {
		t.Errorf("Period = %d", r.Period())
	}
	r = row(t, "x..x..x..x..")
	if p := r.Period(); p != 3 {
		t.Errorf("Period = %d", p)
	}
	if c := r.Cell(); c.String() != "x.." {
		t.Errorf("Cell = %s", c)
	}
	if p := row(t, "....").Period(); p != 1 {
		t.Errorf("empty Period = %d", p)
	}
	if p := row(t, "x").Period(); p != 1 {
		t.Errorf("single Period = %d", p)
	}
}

func TestIOI(t *testing.T) {
	if got := row(t, "....").IOI(); got != nil {
		t.Errorf("empty IOI = %v", got)
	}
	if got := row(t, "..x.").IOI(); !reflect.DeepEqual(got, []int{4}) {
		t.Errorf("single IOI = %v", got)
	}
	if got := row(t, "..x.x...").IOI(); !reflect.DeepEqual(got, []int{2, 6}) {
		t.Errorf("IOI = %v", got)
	}
}

func TestNecklaceCanonicalBruteForce(t *testing.T) {
	for n := 1; n <= 16; n++ {
		for b := uint64(0); b < uint64(1)<<uint(n); b++ {
			s := rowOfBits(n, b)
			nk := bruteNecklace(s)
			if got := (Rhythm{N: n, Bits: b}).Necklace().String(); got != nk {
				t.Fatalf("Necklace(%s) = %s, want %s", s, got, nk)
			}
			bk := nk
			if m := bruteNecklace(reverseText(s)); m > bk {
				bk = m
			}
			if got := (Rhythm{N: n, Bits: b}).Bracelet().String(); got != bk {
				t.Fatalf("Bracelet(%s) = %s, want %s", s, got, bk)
			}
		}
	}
}

func phi(n int) int {
	c := 0
	for i := 1; i <= n; i++ {
		if GCD(i, n) == 1 {
			c++
		}
	}
	return c
}

// necklaceClosed is (1/n) * sum over d | n of phi(d) * 2^(n/d).
func necklaceClosed(n int) int {
	sum := 0
	for d := 1; d <= n; d++ {
		if n%d == 0 {
			sum += phi(d) << uint(n/d)
		}
	}
	return sum / n
}

// braceletClosed is (necklaces + symmetric rows) / 2: the reflections of n
// steps fix 2^((n+1)/2) rows when n is odd, and an average of
// 3*2^(n/2)/2 when n is even.
func braceletClosed(n int) int {
	nk := necklaceClosed(n)
	if n%2 == 1 {
		return (nk + 1<<uint((n+1)/2)) / 2
	}
	return (nk + 3<<uint(n/2-1)) / 2
}

func TestNecklaceCounts(t *testing.T) {
	for n := 1; n <= 16; n++ {
		neck := map[uint64]bool{}
		brace := map[uint64]bool{}
		byK := map[int]map[uint64]bool{}
		for b := uint64(0); b < uint64(1)<<uint(n); b++ {
			r := Rhythm{N: n, Bits: b}
			nk := r.Necklace()
			neck[nk.Bits] = true
			brace[r.Bracelet().Bits] = true
			if byK[r.K()] == nil {
				byK[r.K()] = map[uint64]bool{}
			}
			byK[r.K()][nk.Bits] = true
		}
		if len(neck) != necklaceClosed(n) {
			t.Errorf("n=%d: %d necklaces, closed form %d", n, len(neck), necklaceClosed(n))
		}
		if len(brace) != braceletClosed(n) {
			t.Errorf("n=%d: %d bracelets, closed form %d", n, len(brace), braceletClosed(n))
		}
		switch n {
		case 12:
			if len(neck) != 352 || len(brace) != 224 {
				t.Errorf("n=12: %d necklaces, %d bracelets; want 352, 224", len(neck), len(brace))
			}
		case 16:
			if len(neck) != 4116 {
				t.Errorf("n=16: %d necklaces; want 4116", len(neck))
			}
			if len(byK[5]) != 273 {
				t.Errorf("n=16, K=5: %d necklaces; want 273", len(byK[5]))
			}
		}
	}
}

func TestSonClave(t *testing.T) {
	r := row(t, "x..x..x...x.x...")
	if ok, _ := r.IsEuclidean(); ok {
		t.Error("son clave reported Euclidean")
	}
	if d, rot := r.EuclidDistance(); d != 1 || rot != 0 {
		t.Errorf("EuclidDistance = (%d, %d), want (1, 0)", d, rot)
	}
	if got := r.IOI(); !reflect.DeepEqual(got, []int{3, 3, 4, 2, 4}) {
		t.Errorf("IOI = %v", got)
	}
	if r.Bracelet() != r.Necklace() {
		t.Error("son clave is not its own mirror image")
	}
	if r.Deep() {
		t.Error("son clave reported deep")
	}
	if has, def := r.Oddity(); !has || !def {
		t.Errorf("Oddity = %v, %v", has, def)
	}
	// Histogram of son clave: 2:1, 3:2, 4:2, 6:3, 7:2.
	if got, want := r.PairDistances(), []int{0, 0, 1, 2, 2, 0, 3, 2, 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("PairDistances = %v, want %v", got, want)
	}
	if row(t, "..x.x...x..x..x.").Necklace() != r.Necklace() {
		t.Error("2-3 clave is not the same necklace")
	}
	// Rumba clave is not Euclidean either.
	if ok, _ := row(t, "x..x...x..x.x...").IsEuclidean(); ok {
		t.Error("rumba clave reported Euclidean")
	}
	// Bossa nova is.
	if ok, _ := row(t, "x..x..x...x..x..").IsEuclidean(); !ok {
		t.Error("bossa nova not Euclidean")
	}
}

func TestTresillo(t *testing.T) {
	r := Euclid(3, 8)
	if got, want := r.PairDistances(), []int{0, 0, 1, 2, 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("PairDistances = %v, want %v", got, want)
	}
	if has, def := r.Oddity(); !has || !def {
		t.Errorf("Oddity = %v, %v", has, def)
	}
	if has, def := row(t, "x.x").Oddity(); has || def {
		t.Errorf("odd length Oddity = %v, %v", has, def)
	}
	if has, def := row(t, "x...x...").Oddity(); has || !def {
		t.Errorf("half-cycle pair Oddity = %v, %v", has, def)
	}
}

func TestDeep(t *testing.T) {
	for _, s := range []string{"x..x..x.", "x.x.xx.x.x.x"} {
		if !row(t, s).Deep() {
			t.Errorf("%s not deep", s)
		}
	}
	// Histogram of the 12-step standard bell: 2,5,4,3,6,1.
	if got, want := row(t, "x.x.xx.x.x.x").PairDistances(), []int{0, 2, 5, 4, 3, 6, 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("bell PairDistances = %v, want %v", got, want)
	}
	for _, s := range []string{"x", "....", "xxxx", "x.x.x.x."} {
		if row(t, s).Deep() {
			t.Errorf("%s reported deep", s)
		}
	}
}

func TestCircleMatchBasics(t *testing.T) {
	if c, p := CircleMatch(12, nil, nil); c != 0 || len(p) != 0 {
		t.Errorf("empty: %d %v", c, p)
	}
	if c, _ := CircleMatch(12, []int{0}, []int{1, 2}); c != -1 {
		t.Errorf("length mismatch cost %d", c)
	}
	in := []int{6, 0}
	c, p := CircleMatch(12, in, []int{5, 11})
	if c != 2 || !reflect.DeepEqual(p, [][2]int{{0, 11}, {6, 5}}) {
		t.Errorf("got %d %v", c, p)
	}
	if !reflect.DeepEqual(in, []int{6, 0}) {
		t.Error("CircleMatch changed its input")
	}
	// Repeats are allowed.
	if c, _ := CircleMatch(8, []int{0, 0}, []int{7, 1}); c != 2 {
		t.Errorf("repeat cost %d", c)
	}
}

func TestCircleMatchAgainstBruteForce(t *testing.T) {
	const n = 12
	// minPerm walks every permutation of b (Heap's algorithm).
	minPerm := func(a, b []int) int {
		best := -1
		perm := append([]int(nil), b...)
		var rec func(k int)
		rec = func(k int) {
			if k == 1 {
				s := 0
				for i := range a {
					s += circleDist(n, a[i], perm[i])
				}
				if best < 0 || s < best {
					best = s
				}
				return
			}
			rec(k - 1)
			for i := 0; i < k-1; i++ {
				if k%2 == 0 {
					perm[i], perm[k-1] = perm[k-1], perm[i]
				} else {
					perm[0], perm[k-1] = perm[k-1], perm[0]
				}
				rec(k - 1)
			}
		}
		rec(len(perm))
		return best
	}
	var subsets [7][][]int
	for m := 0; m < 1<<n; m++ {
		var s []int
		for i := 0; i < n; i++ {
			if m>>uint(i)&1 == 1 {
				s = append(s, i)
			}
		}
		if len(s) >= 1 && len(s) <= 6 {
			subsets[len(s)] = append(subsets[len(s)], s)
		}
	}
	for size := 1; size <= 6; size++ {
		for _, a := range subsets[size] {
			if a[0] != 0 {
				continue
			}
			for _, b := range subsets[size] {
				got, pairs := CircleMatch(n, a, b)
				want := minPerm(a, b)
				if got != want {
					t.Fatalf("CircleMatch(%v, %v) = %d, brute force %d", a, b, got, want)
				}
				sum := 0
				for _, pr := range pairs {
					sum += circleDist(n, pr[0], pr[1])
				}
				if sum != got {
					t.Fatalf("pairs %v sum %d, cost %d", pairs, sum, got)
				}
			}
		}
	}
}

// TestEuclidDistanceSmall checks EuclidDistance against a direct search over
// every rotation and every pairing of onsets, for all rows of 8 steps.
func TestEuclidDistanceSmall(t *testing.T) {
	for b := uint64(0); b < 256; b++ {
		r := Rhythm{N: 8, Bits: b}
		d, rot := r.EuclidDistance()
		if ok, _ := r.IsEuclidean(); ok != (d == 0) {
			t.Fatalf("%s: IsEuclidean %v but distance %d", r, ok, d)
		}
		if rot < 0 || rot >= 8 {
			t.Fatalf("%s: rotation %d", r, rot)
		}
		if k := r.K(); k > 0 && k < 8 {
			if c, _ := CircleMatch(8, r.Onsets(), Euclid(k, 8).Rotate(rot).Onsets()); c != d {
				t.Fatalf("%s: rotation %d costs %d, distance %d", r, rot, c, d)
			}
		}
	}
}

func TestGCDLCM(t *testing.T) {
	cases := [][3]int{{12, 16, 48}, {9, 5, 45}, {6, 4, 12}, {7, 7, 7}, {1, 9, 9}}
	for _, c := range cases {
		if got := LCM(c[0], c[1]); got != c[2] {
			t.Errorf("LCM(%d,%d) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
	if GCD(12, 18) != 6 || GCD(0, 5) != 5 || GCD(-4, 6) != 2 || LCM(0, 3) != 0 {
		t.Error("GCD/LCM edge cases")
	}
	// Cross-rhythm of 6 hits against 4 hits is 3:2.
	if g := GCD(6, 4); 6/g != 3 || 4/g != 2 {
		t.Errorf("6:4 reduces with g = %d", g)
	}
}

func TestSortedOnsets(t *testing.T) {
	for n := 1; n <= 12; n++ {
		for b := uint64(0); b < uint64(1)<<uint(n); b++ {
			on := Rhythm{N: n, Bits: b}.Onsets()
			if !sort.IntsAreSorted(on) {
				t.Fatalf("onsets not sorted: %v", on)
			}
			if fromOnsets(n, on).Bits != b {
				t.Fatalf("fromOnsets round trip failed for %b", b)
			}
		}
	}
}
