package musicmath

import (
	"fmt"
	"reflect"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

// meterEvery lists 0, d, 2d, ... below limit.
func meterEvery(d, limit int64) []int64 { return tickMultiples(d, limit) }

// The tests take the resolution from kernel/seq, as a caller does.
func meterMust(t testing.TB, numerator, denominator int, groups []int) Grid {
	t.Helper()
	g, err := NewGrid(seq.TicksPerWhole, seq.MaxBarTicks, numerator, denominator, groups)
	if err != nil {
		t.Fatalf("NewGrid(%d, %d, %v): %v", numerator, denominator, groups, err)
	}
	return g
}

// meterRow reads a row such as "x..x" into onset offsets for a step.
func meterRow(row string, step int64) []int64 {
	var out []int64
	for i, c := range row {
		if c == 'x' {
			out = append(out, int64(i)*step)
		}
	}
	return out
}

// meterDivisors lists every positive divisor of n.
func meterDivisors(n int64) []int64 {
	var out []int64
	for d := int64(1); d <= n; d++ {
		if n%d == 0 {
			out = append(out, d)
		}
	}
	return out
}

func TestDefaultGroups(t *testing.T) {
	rep := func(size, count int) []int {
		out := make([]int, count)
		for i := range out {
			out[i] = size
		}
		return out
	}
	cases := []struct {
		beats, unit int
		want        []int
	}{
		{4, 4, rep(2, 2)}, {3, 4, rep(1, 3)}, {2, 4, rep(1, 2)}, {1, 4, rep(1, 1)},
		{6, 8, rep(3, 2)}, {9, 8, rep(3, 3)}, {12, 8, rep(3, 4)}, {7, 8, rep(1, 7)},
		{5, 4, rep(1, 5)}, {6, 4, rep(2, 3)}, {9, 4, rep(3, 3)}, {8, 8, rep(2, 4)},
		{12, 16, rep(3, 4)}, {6, 16, rep(3, 2)}, {10, 8, rep(2, 5)}, {32, 2, rep(2, 16)},
		{3, 8, rep(1, 3)}, {4, 8, rep(2, 2)}, {15, 4, rep(3, 5)}, {15, 8, rep(3, 5)},
	}
	for _, c := range cases {
		got := DefaultGroups(c.beats, c.unit)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("DefaultGroups(%d, %d) = %v; want %v", c.beats, c.unit, got, c.want)
		}
	}
	// Every default grouping adds up to the beats.
	for beats := 1; beats <= 32; beats++ {
		for _, unit := range []int{2, 4, 8, 16} {
			sum := 0
			for _, n := range DefaultGroups(beats, unit) {
				sum += n
			}
			if sum != beats {
				t.Errorf("DefaultGroups(%d, %d) adds up to %d", beats, unit, sum)
			}
		}
	}
}

func TestNewGrid(t *testing.T) {
	g := meterMust(t, 7, 8, []int{2, 2, 3})
	if g.BarTicks != 3360 || g.BeatTicks != 480 {
		t.Fatalf("7/8: bar %d beat %d", g.BarTicks, g.BeatTicks)
	}
	if g := meterMust(t, 4, 4, nil); !reflect.DeepEqual(g.Groups, []int{2, 2}) {
		t.Fatalf("4/4 default groups %v", g.Groups)
	}
	bad := []struct {
		n, d   int
		groups []int
	}{
		{0, 4, nil}, {33, 4, nil}, {4, 3, nil}, {4, 1, nil}, {4, 32, nil}, {32, 2, nil}, // 32/2 is 61,440 ticks
		{7, 8, []int{2, 2, 2}}, {7, 8, []int{2, 2, 4}}, {7, 8, []int{0, 7}}, {7, 8, []int{-1, 8}},
	}
	for _, c := range bad {
		if _, err := NewGrid(seq.TicksPerWhole, seq.MaxBarTicks, c.n, c.d, c.groups); err == nil {
			t.Errorf("NewGrid(%d, %d, %v) accepted", c.n, c.d, c.groups)
		}
	}
	// A beat group of 33 beats cannot add up in a meter of at most 32 beats,
	// so the group limit is reached through the sum check alone.
	if _, err := NewGrid(seq.TicksPerWhole, seq.MaxBarTicks, 32, 4, []int{33}); err == nil {
		t.Error("a group of 33 accepted")
	}
}

func TestLevelsTable(t *testing.T) {
	cases := []struct {
		name   string
		n, d   int
		groups []int
		want   [][]int64
	}{
		{"4/4", 4, 4, nil, [][]int64{{0}, {0, 1920}, meterEvery(960, 3840), meterEvery(480, 3840), meterEvery(240, 3840)}},
		{"3/4", 3, 4, nil, [][]int64{{0}, meterEvery(960, 2880), meterEvery(480, 2880), meterEvery(240, 2880)}},
		{"6/8", 6, 8, nil, [][]int64{{0}, {0, 1440}, meterEvery(480, 2880), meterEvery(240, 2880)}},
		{"7/8 2+2+3", 7, 8, []int{2, 2, 3}, [][]int64{{0}, {0, 960, 1920}, meterEvery(480, 3360), meterEvery(240, 3360)}},
		{"9/8 2+2+2+3", 9, 8, []int{2, 2, 2, 3}, [][]int64{{0}, {0, 960, 1920, 2880}, meterEvery(480, 4320), meterEvery(240, 4320)}},
		{"12/8 3+3+3+3", 12, 8, []int{3, 3, 3, 3}, [][]int64{{0}, {0, 2880}, {0, 1440, 2880, 4320}, meterEvery(480, 5760), meterEvery(240, 5760)}},
		{"5/4 3+2", 5, 4, []int{3, 2}, [][]int64{{0}, {0, 2880}, meterEvery(960, 4800), meterEvery(480, 4800), meterEvery(240, 4800)}},
	}
	for _, c := range cases {
		g := meterMust(t, c.n, c.d, c.groups)
		got := g.Levels(240)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: levels\n got %v\nwant %v", c.name, got, c.want)
		}
	}
	// Default groups give the same table rows for 12/8 and 9/8.
	if got := meterMust(t, 12, 8, nil).Levels(240); len(got) != 5 || !reflect.DeepEqual(got[1], []int64{0, 2880}) {
		t.Errorf("12/8 default levels %v", got)
	}
	// Eight equal groups add two halving levels (strides 4 and 2), then the group starts.
	g := meterMust(t, 16, 4, nil)
	got := g.Levels(960)
	want := [][]int64{{0}, {0, 7680}, {0, 3840, 7680, 11520}, meterEvery(1920, 15360), meterEvery(960, 15360)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("16/4 at 960:\n got %v\nwant %v", got, want)
	}
}

func TestWeights44(t *testing.T) {
	g := meterMust(t, 4, 4, nil)
	levels := g.Levels(240)
	want := []int{0, -4, -3, -4, -2, -4, -3, -4, -1, -4, -3, -4, -2, -4, -3, -4}
	for i, w := range want {
		if got := g.Weight(levels, int64(i)*240); got != w {
			t.Errorf("step %d: weight %d; want %d", i, got, w)
		}
	}
	// An offset on no level gets minus the number of levels; an offset in a
	// later bar reads inside its bar.
	if got := g.Weight(levels, 100); got != -5 {
		t.Errorf("off-grid weight %d; want -5", got)
	}
	if got := g.Weight(levels, 3840+1920); got != -1 {
		t.Errorf("weight one bar later %d; want -1", got)
	}
	// Strong positions: beats for unit 4.
	if sl := g.StrongLevel(levels, 4); sl != 2 {
		t.Errorf("StrongLevel 4/4 = %d; want 2", sl)
	}
	for i := range want {
		if got, wantStrong := g.IsStrong(levels, 4, int64(i)*240), i%4 == 0; got != wantStrong {
			t.Errorf("4/4 step %d strong = %v", i, got)
		}
	}
}

func TestStrongLevel(t *testing.T) {
	cases := []struct {
		name   string
		n, d   int
		groups []int
		want   int
	}{
		{"4/4", 4, 4, nil, 2}, {"3/4", 3, 4, nil, 1}, {"6/8", 6, 8, nil, 1},
		{"7/8 2+2+3", 7, 8, []int{2, 2, 3}, 1}, {"12/8", 12, 8, nil, 2},
		{"5/4 3+2", 5, 4, []int{3, 2}, 2}, {"7/8 ungrouped", 7, 8, []int{1, 1, 1, 1, 1, 1, 1}, 1},
		{"1/4", 1, 4, nil, 0},
	}
	for _, c := range cases {
		g := meterMust(t, c.n, c.d, c.groups)
		if got := g.StrongLevel(g.Levels(240), c.d); got != c.want {
			t.Errorf("%s: StrongLevel = %d; want %d", c.name, got, c.want)
		}
	}
	// 5/4 3+2 at unit 4: the beats level (index 2); at unit 8 the same bar
	// would use the group starts (index 1).
	g := meterMust(t, 5, 4, []int{3, 2})
	if got := g.StrongLevel(g.Levels(240), 8); got != 1 {
		t.Errorf("5/4 3+2 with unit 8: %d; want 1", got)
	}
}

func TestTactus(t *testing.T) {
	cases := []struct {
		name   string
		n, d   int
		groups []int
		want   int64
	}{
		{"4/4", 4, 4, nil, 960}, {"6/8", 6, 8, nil, 1440}, {"7/8 2+2+3", 7, 8, []int{2, 2, 3}, 960},
		{"12/8", 12, 8, nil, 1440}, {"3/4", 3, 4, nil, 960}, {"9/8 2+2+2+3", 9, 8, []int{2, 2, 2, 3}, 960},
		{"7/8 3+2+2", 7, 8, []int{3, 2, 2}, 960}, {"7/8 default", 7, 8, nil, 480}, {"5/4 3+2", 5, 4, []int{3, 2}, 960},
		{"2/2", 2, 2, nil, 1920}, {"6/16", 6, 16, nil, 720},
	}
	for _, c := range cases {
		g := meterMust(t, c.n, c.d, c.groups)
		if got := g.TactusTicks(c.d); got != c.want {
			t.Errorf("%s: tactus %d; want %d", c.name, got, c.want)
		}
	}
}

// meterGroupings returns the groupings a meter test runs. Every composition
// of the numerator is run when it has up to 11 beats (1,024 of them for
// 11); for more beats the set is the default, one group per beat, every
// equal grouping, every "k+...+k+r" grouping and a fixed pseudo-random
// sample of 150 compositions.
func meterGroupings(n int) [][]int {
	var out [][]int
	if n <= 11 {
		for mask := 0; mask < 1<<(n-1); mask++ {
			var comp []int
			run := 1
			for bit := 0; bit < n-1; bit++ {
				if mask&(1<<bit) != 0 {
					comp = append(comp, run)
					run = 1
				} else {
					run++
				}
			}
			out = append(out, append(comp, run))
		}
		return out
	}
	ones := make([]int, n)
	for i := range ones {
		ones[i] = 1
	}
	out = append(out, ones, []int{n})
	for k := 2; k < n; k++ {
		var comp []int
		rest := n
		for rest >= k {
			comp = append(comp, k)
			rest -= k
		}
		if rest > 0 {
			comp = append(comp, rest)
		}
		out = append(out, comp)
	}
	seed := uint32(12345 + n)
	for s := 0; s < 150; s++ {
		var comp []int
		rest := n
		for rest > 0 {
			seed = seed*1664525 + 1013904223
			part := 1 + int(seed>>16)%5
			if part > rest {
				part = rest
			}
			comp = append(comp, part)
			rest -= part
		}
		out = append(out, comp)
	}
	return out
}

// meterCheckLevels checks the properties every Levels result holds.
func meterCheckLevels(t *testing.T, name string, g Grid, unit int, step int64) {
	t.Helper()
	levels := g.Levels(step)
	if len(levels) == 0 {
		t.Fatalf("%s step %d: no levels", name, step)
	}
	if !reflect.DeepEqual(levels[0], []int64{0}) {
		t.Fatalf("%s step %d: level 0 is %v", name, step, levels[0])
	}
	for i, level := range levels {
		for j, off := range level {
			if off < 0 || off >= g.BarTicks || (j > 0 && off <= level[j-1]) {
				t.Fatalf("%s step %d: level %d is not sorted inside the bar: %v", name, step, i, level)
			}
		}
		if i > 0 {
			prev := levels[i-1]
			j := 0
			for _, off := range prev {
				for j < len(level) && level[j] < off {
					j++
				}
				if j == len(level) || level[j] != off {
					t.Fatalf("%s step %d: level %d lacks %d of level %d", name, step, i, off, i-1)
				}
			}
			if len(level) <= len(prev) {
				t.Fatalf("%s step %d: level %d is not larger than level %d", name, step, i, i-1)
			}
		}
	}
	if w := g.Weight(levels, 0); w != 0 {
		t.Fatalf("%s step %d: weight of step 0 is %d", name, step, w)
	}
	strong := g.StrongLevel(levels, unit)
	if strong < 0 || strong >= len(levels) {
		t.Fatalf("%s step %d: StrongLevel %d of %d levels", name, step, strong, len(levels))
	}
	groupStart := map[int64]bool{}
	for _, s := range g.groupStarts() {
		groupStart[s] = true
	}
	minBeat, maxNonBeat := 1, -len(levels)-1
	minGroup, maxOtherBeat := 1, -len(levels)-1
	for p := int64(0); p < g.BarTicks; p += step {
		w := g.Weight(levels, p)
		if w > 0 || w < -len(levels) {
			t.Fatalf("%s step %d: weight %d at %d", name, step, w, p)
		}
		if p%g.BeatTicks == 0 {
			if w < minBeat {
				minBeat = w
			}
			if groupStart[p] {
				if w < minGroup {
					minGroup = w
				}
			} else if w > maxOtherBeat {
				maxOtherBeat = w
			}
		} else if w > maxNonBeat {
			maxNonBeat = w
		}
		// A position is strong exactly when its weight reaches the strong level.
		if g.IsStrong(levels, unit, p) != (w >= -strong) {
			t.Fatalf("%s step %d: IsStrong disagrees at %d", name, step, p)
		}
	}
	// Every beat start outranks every non-beat step.
	if minBeat != 1 && maxNonBeat != -len(levels)-1 && minBeat <= maxNonBeat {
		t.Fatalf("%s step %d: a beat start has weight %d, a non-beat step has %d", name, step, minBeat, maxNonBeat)
	}
	// Every group start outranks every other beat start.
	if minGroup != 1 && maxOtherBeat != -len(levels)-1 && minGroup <= maxOtherBeat {
		t.Fatalf("%s step %d: a group start has weight %d, another beat has %d", name, step, minGroup, maxOtherBeat)
	}
	// The strong positions are the beats (unit 2, 4) or the group starts (unit 8, 16)
	// when the grid holds them.
	for p := int64(0); p < g.BarTicks; p += step {
		wantStrong := p%g.BeatTicks == 0
		if unit == 8 || unit == 16 {
			wantStrong = groupStart[p]
			if len(groupStart) < 2 {
				wantStrong = p%g.BeatTicks == 0
			}
		}
		if g.IsStrong(levels, unit, p) != wantStrong {
			t.Fatalf("%s step %d unit %d: strong at %d is %v", name, step, unit, p, !wantStrong)
		}
	}
}

func TestLevelsEveryMeter(t *testing.T) {
	meters, groupings, checks := 0, 0, 0
	for n := 1; n <= 32; n++ {
		for _, d := range []int{2, 4, 8, 16} {
			accepted := seq.ValidMeter(int64(n), int64(d))
			g, err := NewGrid(seq.TicksPerWhole, seq.MaxBarTicks, n, d, nil)
			if accepted != (err == nil) {
				t.Fatalf("%d/%d: seq.ValidMeter %v but NewGrid error %v", n, d, accepted, err)
			}
			if !accepted {
				continue
			}
			meters++
			if g.BarTicks != int64(n)*seq.TicksPerWhole/int64(d) {
				t.Fatalf("%d/%d: bar %d", n, d, g.BarTicks)
			}
			// Every step that divides the bar, with the default grouping.
			name := fmt.Sprintf("%d/%d", n, d)
			for _, step := range meterDivisors(g.BarTicks) {
				meterCheckLevels(t, name, g, d, step)
				checks++
			}
			// Every grouping, at the steps a pattern uses.
			steps := []int64{240, 160, 192, 480, g.BeatTicks, g.BeatTicks / 2, g.BarTicks}
			for _, groups := range meterGroupings(n) {
				gg := meterMust(t, n, d, groups)
				groupings++
				for _, step := range steps {
					if step < 1 || g.BarTicks%step != 0 {
						if gg.Levels(step) != nil || gg.CheckStep(step) == nil {
							t.Fatalf("%s %v: step %d divides no bar but was not refused", name, groups, step)
						}
						continue
					}
					meterCheckLevels(t, fmt.Sprintf("%s %v", name, groups), gg, d, step)
					checks++
				}
			}
		}
	}
	// 32 numerators and 4 denominators, minus the bars over 30,720 ticks:
	// 32/2 up to 17/2 (n*1920 > 30720 for n > 16), and 32/4 fits exactly.
	if meters != 128-16 {
		t.Errorf("%d meters accepted; want 112", meters)
	}
	t.Logf("%d meters, %d groupings, %d (grid, step) checks", meters, groupings, checks)
}

func TestLevelsRefuseStepsThatDoNotDivide(t *testing.T) {
	for n := 1; n <= 32; n++ {
		for _, d := range []int{2, 4, 8, 16} {
			if !seq.ValidMeter(int64(n), int64(d)) {
				continue
			}
			g := meterMust(t, n, d, nil)
			for step := int64(-3); step <= g.BarTicks+3; step++ {
				divides := step >= 1 && g.BarTicks%step == 0
				err := g.CheckStep(step)
				levels := g.Levels(step)
				if divides != (err == nil) || divides != (levels != nil) {
					t.Fatalf("%d/%d step %d: divides %v, error %v, levels nil %v", n, d, step, divides, err, levels == nil)
				}
				if !divides {
					if sum, at := Syncopation(g, levels, step, g.BarTicks, []int64{0}); sum != 0 || at != nil {
						t.Fatalf("%d/%d step %d: syncopation answered on a refused step", n, d, step)
					}
				}
			}
		}
	}
	// A grid whose groups do not fill the bar is refused too.
	bad := Grid{BarTicks: 3840, BeatTicks: 960, Groups: []int{2, 3}}
	if bad.CheckStep(240) == nil || bad.Levels(240) != nil {
		t.Error("groups 2+3 in 4/4 accepted")
	}
	if (Grid{BarTicks: 3840, BeatTicks: 1000}).CheckStep(240) == nil {
		t.Error("a bar that is not whole beats accepted")
	}
}

func TestSyncopation(t *testing.T) {
	g := meterMust(t, 4, 4, nil)
	levels := g.Levels(240)
	const bar = 3840
	cases := []struct {
		name string
		row  string
		want int
		at   []SyncAt
	}{
		{"son clave", "x..x..x...x.x...", 4, []SyncAt{{720, 2}, {1440, 2}}},
		{"rumba clave", "x..x...x..x.x...", 5, []SyncAt{{720, 2}, {1680, 3}}},
		{"four on the floor", "x...x...x...x...", 0, nil},
		{"backbeat snare alone", "....x.......x...", 3, []SyncAt{{960, 1}, {2880, 2}}},
		{"tresillo twice", "x..x..x.x..x..x.", 4, []SyncAt{{720, 2}, {2640, 2}}},
		{"one onset on the downbeat", "x...............", 0, nil},
	}
	for _, c := range cases {
		sum, at := Syncopation(g, levels, 240, bar, meterRow(c.row, 240))
		if sum != c.want || !reflect.DeepEqual(at, c.at) {
			t.Errorf("%s %s: got %d %v; want %d %v", c.name, c.row, sum, at, c.want, c.at)
		}
	}
	// The backbeat snare alone is 3 and with a four-on-the-floor kick is 0.
	kit := append(meterRow("x...x...x...x...", 240), meterRow("....x.......x...", 240)...)
	if sum, _ := Syncopation(g, levels, 240, bar, kit); sum != 0 {
		t.Errorf("kick and snare together: %d; want 0", sum)
	}
	// The unsorted and repeated onsets read the same as the sorted list.
	if sum, _ := Syncopation(g, levels, 240, bar, []int64{2880, 720, 0, 1440, 2400, 720}); sum != 4 {
		t.Errorf("unsorted son clave: %d; want 4", sum)
	}
	// A cycle of two bars: the same onsets twice give twice the sum.
	twice := append(meterRow("x..x..x...x.x...", 240), meterRow("x..x..x...x.x...", 240)...)
	for i := len(twice) / 2; i < len(twice); i++ {
		twice[i] += bar
	}
	if sum, _ := Syncopation(g, levels, 240, 2*bar, twice); sum != 8 {
		t.Errorf("two bars of son clave: %d; want 8", sum)
	}
	// One onset, off the beat: it is followed by the next downbeat, one cycle later.
	if sum, at := Syncopation(g, levels, 240, bar, []int64{240}); sum != 4 || !reflect.DeepEqual(at, []SyncAt{{240, 4}}) {
		t.Errorf("one onset on step 1: %d %v; want 4", sum, at)
	}
	// Other meters, worked by hand from the levels in TestLevelsTable.
	g68 := meterMust(t, 6, 8, nil)
	l68 := g68.Levels(240)
	if sum, _ := Syncopation(g68, l68, 240, 2880, []int64{240}); sum != 3 { // -3 then the downbeat at 0
		t.Errorf("6/8 onset on step 1: %d; want 3", sum)
	}
	if sum, _ := Syncopation(g68, l68, 240, 2880, []int64{0, 960}); sum != 1 { // 960 is -2; the group start 1440 is -1
		t.Errorf("6/8 onsets 0 and 960: %d; want 1", sum)
	}
	g34 := meterMust(t, 3, 4, nil)
	l34 := g34.Levels(240)
	if sum, _ := Syncopation(g34, l34, 240, 2880, []int64{0, 720}); sum != 2 { // 720 is -3; the beat at 960 is -1
		t.Errorf("3/4 onsets 0 and 720: %d; want 2", sum)
	}
}

func TestSyncopationRefusals(t *testing.T) {
	g := meterMust(t, 4, 4, nil)
	levels := g.Levels(240)
	if err := CheckSyncopation(g, 240, 3840, []int64{0, 720}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		step, cycle int64
		onsets      []int64
	}{
		{250, 3840, []int64{0}}, {240, 3000, []int64{0}}, {240, 1920, []int64{0}},
		{240, 3840, []int64{-240}}, {240, 3840, []int64{3840}},
	} {
		if CheckSyncopation(g, bad.step, bad.cycle, bad.onsets) == nil {
			t.Errorf("accepted %+v", bad)
		}
		if sum, at := Syncopation(g, levels, bad.step, bad.cycle, bad.onsets); sum != 0 || at != nil {
			t.Errorf("%+v answered %d %v", bad, sum, at)
		}
	}
	if sum, at := Syncopation(g, levels, 240, 3840, nil); sum != 0 || at != nil {
		t.Errorf("no onsets: %d %v", sum, at)
	}
}

// TestSyncopationFullGrid checks that an onset on every step is never
// syncopated, in every meter and at every step of a spread of sizes.
func TestSyncopationFullGrid(t *testing.T) {
	checks := 0
	for n := 1; n <= 32; n++ {
		for _, d := range []int{2, 4, 8, 16} {
			if !seq.ValidMeter(int64(n), int64(d)) {
				continue
			}
			for _, groups := range [][]int{nil, DefaultGroups(n, d), meterGroupings(n)[len(meterGroupings(n))/2]} {
				g := meterMust(t, n, d, groups)
				for _, step := range meterDivisors(g.BarTicks) {
					if g.BarTicks/step > 4096 {
						continue
					}
					levels := g.Levels(step)
					for _, bars := range []int64{1, 2} {
						var onsets []int64
						for p := int64(0); p < g.BarTicks*bars; p += step {
							onsets = append(onsets, p)
						}
						if sum, at := Syncopation(g, levels, step, g.BarTicks*bars, onsets); sum != 0 || at != nil {
							t.Fatalf("%d/%d %v step %d, %d bars: full grid gave %d %v", n, d, groups, step, bars, sum, at)
						}
						checks++
					}
				}
			}
		}
	}
	t.Logf("%d full-grid checks", checks)
}

// TestSyncopationNeverNegative checks that every size is positive and that
// the sum is the sum of the sizes, over every one-onset and two-onset
// pattern of 4/4 at sixteenths.
func TestSyncopationNeverNegative(t *testing.T) {
	g := meterMust(t, 4, 4, nil)
	levels := g.Levels(240)
	for a := int64(0); a < 16; a++ {
		for b := int64(0); b < 16; b++ {
			sum, at := Syncopation(g, levels, 240, 3840, []int64{a * 240, b * 240})
			total := 0
			for _, s := range at {
				if s.Size < 1 {
					t.Fatalf("onsets %d,%d: size %d", a, b, s.Size)
				}
				total += s.Size
			}
			if total != sum {
				t.Fatalf("onsets %d,%d: sizes add up to %d, sum is %d", a, b, total, sum)
			}
		}
	}
}
