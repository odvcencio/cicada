package musicmath

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// specIntervals are the "Intervals" column of the table, typed from the sources. They are claims about the rows; the rows themselves are typed
// once, in timelines.go.
var specIntervals = map[string][]int{
	"tresillo": {3, 3, 2}, "cinquillo": {2, 1, 2, 1, 2}, "habanera": {3, 1, 2, 2}, "dembow-snare": {3, 5},
	"son-clave-3-2": {3, 3, 4, 2, 4}, "rumba-clave-3-2": {3, 4, 3, 2, 4}, "bossa-nova": {3, 3, 4, 3, 3},
	"soukous": {3, 3, 4, 1, 5}, "shiko": {4, 2, 4, 2, 4}, "gahu": {3, 3, 4, 4, 2},
	"samba": {2, 3, 2, 2, 3, 2, 2}, "samba-necklace": {3, 2, 2, 3, 2, 2, 2},
	"standard-16": {3, 3, 1, 3, 2, 3, 1}, "two-step-kick": {10, 6},
	"bembe": {2, 2, 1, 2, 2, 2, 1}, "ashanti": {2, 1, 2, 2, 1, 2, 2}, "bembe-2": {1, 2, 2, 1, 2, 2, 2},
	"tambu": {2, 2, 2, 1, 2, 2, 1}, "yoruba": {2, 2, 1, 2, 2, 1, 2}, "bemba": {2, 1, 2, 2, 2, 1, 2},
	"soli": {2, 2, 2, 2, 1, 2, 1}, "tonada": {2, 1, 2, 1, 2, 2, 2}, "asaadua": {2, 2, 2, 1, 2, 1, 2},
	"sorsonet": {1, 1, 2, 2, 2, 2, 2}, "son-clave-12": {2, 2, 3, 2, 3}, "rumba-clave-12": {2, 3, 2, 2, 3},
	"venda": {3, 2, 3, 2, 2},
}

// specLength is the number of steps each group of the table has.
var specLength = map[string]int{
	"tresillo": 8, "cinquillo": 8, "habanera": 8, "dembow-snare": 8,
	"son-clave-3-2": 16, "son-clave-2-3": 16, "rumba-clave-3-2": 16, "rumba-clave-2-3": 16, "bossa-nova": 16,
	"soukous": 16, "shiko": 16, "gahu": 16, "samba": 16, "samba-bell": 16, "samba-necklace": 16, "standard-16": 16, "two-step-kick": 16,
	"bembe": 12, "ashanti": 12, "bembe-2": 12, "tambu": 12, "yoruba": 12, "bemba": 12, "soli": 12, "tonada": 12,
	"asaadua": 12, "sorsonet": 12, "son-clave-12": 12, "rumba-clave-12": 12, "venda": 12,
	"cumbia": 4, "khafif-e-ramal": 5, "ruchenitza": 7, "aksak": 9, "nawakhat": 7, "agsag-samai": 9, "bendir": 8,
}

func tlRow(t *testing.T, id string) Rhythm {
	t.Helper()
	tl, ok := TimelineByID(id)
	if !ok {
		t.Fatalf("no timeline %q", id)
	}
	r, err := ParseRow(tl.Row)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return r
}

func rowFromIntervals(iv []int) Rhythm {
	var b strings.Builder
	for _, d := range iv {
		b.WriteByte('x')
		b.WriteString(strings.Repeat(".", d-1))
	}
	r, _ := ParseRow(b.String())
	return r
}

func TestTimelineRowsParse(t *testing.T) {
	all := Timelines()
	if len(all) != 37 {
		t.Errorf("table has %d entries, the sources list 36 and the follow-up adds samba-bell (37)", len(all))
	}
	idRe := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	seenID := map[string]bool{}
	seenRow := map[string]string{}
	for _, tl := range all {
		if !idRe.MatchString(tl.ID) {
			t.Errorf("id %q does not match %s", tl.ID, idRe)
		}
		if seenID[tl.ID] {
			t.Errorf("duplicate id %q", tl.ID)
		}
		seenID[tl.ID] = true
		r, err := ParseRow(tl.Row)
		if err != nil {
			t.Errorf("%s: %v", tl.ID, err)
			continue
		}
		if r.String() != tl.Row {
			t.Errorf("%s: row %q is not in canonical form %q", tl.ID, tl.Row, r.String())
		}
		if want, ok := specLength[tl.ID]; !ok {
			t.Errorf("%s: no stated length", tl.ID)
		} else if r.N != want {
			t.Errorf("%s: %d steps, the sources group it under %d", tl.ID, r.N, want)
		}
		if other, dup := seenRow[tl.Row]; dup {
			t.Errorf("%s and %s have the same row %s", tl.ID, other, tl.Row)
		}
		seenRow[tl.Row] = tl.ID
		if iv, ok := specIntervals[tl.ID]; ok {
			if got := r.IOI(); !reflect.DeepEqual(got, iv) {
				t.Errorf("%s: intervals %v, the sources state %v", tl.ID, got, iv)
			}
		}
		switch tl.Basis {
		case BasisSourced, BasisDerived, BasisUnsourced:
		default:
			t.Errorf("%s: basis %q", tl.ID, tl.Basis)
		}
		if tl.Name == "" || tl.Tradition == "" || tl.Note == "" {
			t.Errorf("%s: name, tradition and note must be filled", tl.ID)
		}
	}
	for id := range specLength {
		if !seenID[id] {
			t.Errorf("the sources list %q; the table lacks it", id)
		}
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].ID >= all[i].ID {
			t.Errorf("Timelines not sorted at %s, %s", all[i-1].ID, all[i].ID)
		}
	}
	// The pairs the sources call "the same necklace" or a rotation by 8.
	for _, p := range [][2]string{{"son-clave-3-2", "son-clave-2-3"}, {"rumba-clave-3-2", "rumba-clave-2-3"}} {
		a, b := tlRow(t, p[0]), tlRow(t, p[1])
		if b != a.Rotate(8) {
			t.Errorf("%s is not %s rotated by 8", p[1], p[0])
		}
	}
	// Son clave is its own mirror image (R2).
	sc := tlRow(t, "son-clave-3-2")
	if sc.Necklace() != sc.Reflect().Necklace() {
		t.Error("son clave is not its own mirror image")
	}
	// Onset counts of the other lengths and of the rows with stated counts.
	for id, k := range map[string]int{"cumbia": 3, "khafif-e-ramal": 2, "ruchenitza": 3, "aksak": 4, "nawakhat": 5, "agsag-samai": 5, "bendir": 7, "venda": 5, "ashanti": 7, "tresillo": 3, "cinquillo": 5} {
		if got := tlRow(t, id).K(); got != k {
			t.Errorf("%s has %d onsets, want %d", id, got, k)
		}
	}
	// Every table row is found by id.
	for _, tl := range all {
		got, ok := TimelineByID(tl.ID)
		if !ok || got != tl {
			t.Errorf("TimelineByID(%q) = %v, %v", tl.ID, got, ok)
		}
	}
	if _, ok := TimelineByID("nope"); ok {
		t.Error("TimelineByID found a missing id")
	}
	// Timelines returns a copy.
	all[0].Row = "changed"
	if Timelines()[0].Row == "changed" {
		t.Error("Timelines returned the table itself")
	}
}

func TestTimelineEuclidLabels(t *testing.T) {
	type label struct {
		kind string // "exact": the row is Euclid(k,n); "necklace": a rotation of it, not equal; "no": not Euclidean
		k    int
	}
	// The "Euclidean" column of the sources. n is the row's length.
	labels := map[string]label{
		"tresillo": {"exact", 3}, "cinquillo": {"exact", 5}, "habanera": {"no", 0}, "dembow-snare": {"no", 0},
		"son-clave-3-2": {"no", 0}, "son-clave-2-3": {"no", 0}, "rumba-clave-3-2": {"no", 0}, "rumba-clave-2-3": {"no", 0},
		"bossa-nova": {"necklace", 5}, "soukous": {"no", 0}, "shiko": {"no", 0}, "gahu": {"no", 0},
		"samba": {"necklace", 7}, "samba-bell": {"necklace", 9}, "samba-necklace": {"exact", 7}, "standard-16": {"no", 0}, "two-step-kick": {"no", 0},
		"bembe": {"necklace", 7}, "ashanti": {"exact", 7}, "bembe-2": {"necklace", 7}, "tambu": {"necklace", 7},
		"yoruba": {"necklace", 7}, "bemba": {"necklace", 7}, "soli": {"no", 0}, "tonada": {"no", 0}, "asaadua": {"no", 0},
		"sorsonet": {"no", 0}, "son-clave-12": {"necklace", 5}, "rumba-clave-12": {"necklace", 5}, "venda": {"exact", 5},
		"cumbia": {"exact", 3}, "khafif-e-ramal": {"exact", 2}, "ruchenitza": {"exact", 3}, "aksak": {"exact", 4},
		"nawakhat": {"exact", 5}, "agsag-samai": {"exact", 5}, "bendir": {"exact", 7},
	}
	if len(labels) != len(Timelines()) {
		t.Errorf("%d labels for %d entries", len(labels), len(Timelines()))
	}
	for _, tl := range Timelines() {
		lb, ok := labels[tl.ID]
		if !ok {
			t.Errorf("%s: no Euclidean label", tl.ID)
			continue
		}
		r := tlRow(t, tl.ID)
		isE, rot := r.IsEuclidean()
		switch lb.kind {
		case "exact":
			if r != Euclid(lb.k, r.N) || !isE || rot != 0 {
				t.Errorf("%s: row %s is not E(%d,%d) at rotation 0 (IsEuclidean %v, %d)", tl.ID, tl.Row, lb.k, r.N, isE, rot)
			}
		case "necklace":
			e := Euclid(lb.k, r.N)
			if !isE || r.Necklace() != e.Necklace() {
				t.Errorf("%s: row %s is not a rotation of E(%d,%d)", tl.ID, tl.Row, lb.k, r.N)
			}
			if r == e {
				t.Errorf("%s: labelled a rotation, but equals E(%d,%d) itself", tl.ID, lb.k, r.N)
			}
			// The stated rotation: Euclid(k,n).Rotate(rot) == row, and rot is the smallest.
			if e.Rotate(rot) != r {
				t.Errorf("%s: IsEuclidean rotation %d does not rebuild the row", tl.ID, rot)
			}
		case "no":
			if isE {
				t.Errorf("%s: row %s is Euclidean (E(%d,%d) rotated by %d), but the sources say no", tl.ID, tl.Row, r.K(), r.N, rot)
			}
		}
	}
	// Stated starting points. "Started on onset j" puts onset j at step 0.
	startOn := func(e Rhythm, j int) Rhythm { return e.Rotate(-e.Onsets()[j]) }
	if got, want := tlRow(t, "bossa-nova"), startOn(Euclid(5, 16), 2); got != want {
		t.Errorf("bossa-nova %s is not E(5,16) started on its third onset (%s)", got, want)
	}
	if got, want := tlRow(t, "samba"), startOn(Euclid(7, 16), 6); got != want {
		t.Errorf("samba %s is not E(7,16) started on its last onset (%s)", got, want)
	}
	if got, want := tlRow(t, "samba-bell"), startOn(Euclid(9, 16), 3); got != want {
		t.Errorf("samba-bell %s is not E(9,16) started on its fourth onset (%s)", got, want)
	}
	if got, want := tlRow(t, "samba-bell"), row(t, "x.x.xx.x .x.x.xx."); got != want {
		t.Errorf("samba-bell %s differs from the compendium row %s", got, want)
	}
	if got, want := tlRow(t, "samba-necklace"), startOn(Euclid(7, 16), 0); got != want {
		t.Errorf("samba-necklace %s is not E(7,16)", got)
	}
	// Son clave is one step from E(5,16) (R3); so is the rumba clave? Not
	// stated: the test pins the computed value and reports it.
	if d, _ := tlRow(t, "son-clave-3-2").EuclidDistance(); d != 1 {
		t.Errorf("son clave Euclid distance %d, the sources state 1", d)
	}
	for _, id := range []string{"rumba-clave-3-2", "soukous", "shiko", "gahu"} {
		d, _ := tlRow(t, id).EuclidDistance()
		t.Logf("%s: Euclid distance %d", id, d)
	}
	// The Euclidean names are those of the literature: spot-check the k and n
	// the label implies against the name's stated E(k,n).
	if tlRow(t, "ashanti") != Euclid(7, 12) {
		t.Error("ashanti is not E(7,12)")
	}
}

// TestTimelineNecklaceGroups pins which entries share a necklace. Each group
// is one the sources state: a rotation by 8 (the clave pairs), "started on"
// (samba), or the rotations of E(7,12), E(5,12) (the two 12-step claves and Venda) and the melodic minor.
func TestTimelineNecklaceGroups(t *testing.T) {
	want := [][]string{
		{"son-clave-2-3", "son-clave-3-2"},
		{"rumba-clave-2-3", "rumba-clave-3-2"},
		{"samba", "samba-necklace"},
		{"ashanti", "bemba", "bembe", "bembe-2", "tambu", "yoruba"},
		{"asaadua", "soli", "tonada"},
		{"rumba-clave-12", "son-clave-12", "venda"},
	}
	groups := map[string][]string{}
	for _, tl := range Timelines() {
		r := tlRow(t, tl.ID)
		k := fmt.Sprintf("%d:%s", r.N, r.Necklace())
		groups[k] = append(groups[k], tl.ID)
	}
	var got [][]string
	for _, ids := range groups {
		if len(ids) > 1 {
			sort.Strings(ids)
			got = append(got, ids)
		}
	}
	sort.Slice(got, func(i, j int) bool { return got[i][0] < got[j][0] })
	sort.Slice(want, func(i, j int) bool { return want[i][0] < want[j][0] })
	if !reflect.DeepEqual(got, want) {
		t.Errorf("same-necklace groups\n got %v\nwant %v", got, want)
	}
}

func TestTwelveStepBells(t *testing.T) {
	bells := []string{"bembe", "ashanti", "bembe-2", "tambu", "yoruba", "bemba", "soli", "tonada", "asaadua", "sorsonet"}
	major := rowFromIntervals([]int{2, 2, 1, 2, 2, 2, 1}).Necklace()
	melodicMinor := rowFromIntervals([]int{2, 1, 2, 2, 2, 2, 1}).Necklace()
	e712 := Euclid(7, 12).Necklace()
	if major != e712 {
		t.Fatalf("major scale pattern %s is not the necklace of E(7,12) %s", major, e712)
	}
	var nMajor, nMM, nNeither int
	for _, id := range bells {
		r := tlRow(t, id)
		if r.N != 12 || r.K() != 7 {
			t.Errorf("%s: %d steps, %d onsets; a twelve-step seven-stroke bell has 12 and 7", id, r.N, r.K())
		}
		switch r.Necklace() {
		case major:
			nMajor++
		case melodicMinor:
			nMM++
		default:
			nNeither++
			if id != "sorsonet" {
				t.Errorf("%s has neither necklace", id)
			}
		}
	}
	if nMajor != 6 || nMM != 3 || nNeither != 1 {
		t.Errorf("major %d, melodic minor %d, neither %d; want 6, 3, 1", nMajor, nMM, nNeither)
	}
	for _, id := range []string{"son-clave-12", "rumba-clave-12"} {
		if tlRow(t, id).Necklace() != Euclid(5, 12).Necklace() {
			t.Errorf("%s is not a rotation of E(5,12)", id)
		}
	}
	for _, id := range []string{"son-clave-3-2", "rumba-clave-3-2"} {
		if ok, _ := tlRow(t, id).IsEuclidean(); ok {
			t.Errorf("%s is Euclidean; the sources say neither 16-step clave is", id)
		}
	}
}

func TestMatchPrefersExactRotation(t *testing.T) {
	cases := []struct {
		row string
		id  string
		rot int
		ok  bool
	}{
		{"x..x..x...x.x...", "son-clave-3-2", 0, true},
		{"..x.x...x..x..x.", "son-clave-2-3", 0, true},
		{"x.x..x..", "tresillo", 2, true},
		{"x..x....", "", 0, false},
		{"x..x..x.", "tresillo", 0, true},
		{"x.x.xx.x.x.x", "bembe", 0, true},
		{"x.x.x.xx.x.x", "tambu", 0, true},
		{"x..x..x...x..x..", "bossa-nova", 0, true},
		// A rotation of E(7,12) that is not a table row: sourced before relayed.
		{"xx.x.xx.x.x.", "bembe-2", 0, true},
	}
	for _, c := range cases {
		tl, rot, ok := MatchTimeline(row(t, c.row))
		if ok != c.ok || tl.ID != c.id || rot != c.rot {
			t.Errorf("MatchTimeline(%s) = %q, %d, %v; want %q, %d, %v", c.row, tl.ID, rot, ok, c.id, c.rot, c.ok)
		}
	}
	// Every table row names itself at rotation 0, and every rotation of an
	// entry that is not derived names an entry of the same necklace with a
	// rotation that rebuilds the cell.
	for _, tl := range Timelines() {
		r := tlRow(t, tl.ID)
		got, rot, ok := MatchTimeline(r)
		if !ok || got.ID != tl.ID || rot != 0 {
			t.Errorf("%s: MatchTimeline of its own row = %q, %d, %v", tl.ID, got.ID, rot, ok)
		}
		for s := 1; s < r.N; s++ {
			cell := r.Rotate(s)
			got, rot, ok := MatchTimeline(cell)
			exact := false
			for _, o := range Timelines() {
				if o.Row == cell.String() {
					exact = true
				}
			}
			switch {
			case exact:
				if !ok || rot != 0 || got.Row != cell.String() {
					t.Errorf("%s rotated by %d is a table row but matched %q rot %d ok %v", tl.ID, s, got.ID, rot, ok)
				}
			case ok:
				if got.Basis == BasisDerived {
					t.Errorf("%s rotated by %d matched derived %q at rotation %d", tl.ID, s, got.ID, rot)
				}
				if cell != got.Rhythm().Rotate(rot) {
					t.Errorf("%s rotated by %d: %q rotated by %d does not rebuild the cell", tl.ID, s, got.ID, rot)
				}
				if tl.Basis != BasisDerived && rot == 0 {
					t.Errorf("%s rotated by %d matched %q at rotation 0 but is not a table row", tl.ID, s, got.ID)
				}
			case tl.Basis != BasisDerived:
				// A rotation of a sourced or relayed row must still match
				// some non-derived entry of its necklace (that entry).
				if !hasNonDerivedInNecklace(tl) {
					break
				}
				t.Errorf("%s rotated by %d matched nothing", tl.ID, s)
			}
		}
	}
	// A derived row matches at its exact rotation only.
	for _, id := range []string{"habanera", "dembow-snare", "two-step-kick"} {
		r := tlRow(t, id)
		for s := 1; s < r.N; s++ {
			if got, rot, ok := MatchTimeline(r.Rotate(s)); ok {
				t.Errorf("%s rotated by %d matched %q at rotation %d", id, s, got.ID, rot)
			}
		}
	}
	// Rows a table entry never named, and out-of-range cells.
	for _, bad := range []Rhythm{{}, {N: 65}, {N: 8}, {N: 8, Bits: 0xff}} {
		if got, _, ok := MatchTimeline(bad); ok {
			t.Errorf("MatchTimeline(%+v) = %q", bad, got.ID)
		}
	}
	// A rotation of son clave 3-2 other than 2-3 matches son-clave-3-2 (the
	// sourced entry), with the rotation that rebuilds it.
	sc := tlRow(t, "son-clave-3-2")
	got, rot, ok := MatchTimeline(sc.Rotate(3))
	if !ok || got.ID != "son-clave-3-2" || rot != 3 {
		t.Errorf("son clave rotated by 3: %q, %d, %v", got.ID, rot, ok)
	}
}

func hasNonDerivedInNecklace(tl Timeline) bool {
	n := tl.Rhythm().Necklace()
	for _, o := range Timelines() {
		if o.Basis != BasisDerived && o.Rhythm().N == tl.Rhythm().N && o.Rhythm().Necklace() == n {
			return true
		}
	}
	return false
}

func TestTimelineSourcesHaveURLs(t *testing.T) {
	banned := []string{".md", "compendium", "skill", "/", "\\"}
	for _, tl := range Timelines() {
		for name, v := range map[string]string{"ID": tl.ID, "Name": tl.Name, "Row": tl.Row, "Tradition": tl.Tradition, "Basis": tl.Basis, "SourceRef": tl.SourceRef, "Note": tl.Note, "Grouping": tl.Grouping} {
			low := strings.ToLower(v)
			for _, w := range banned {
				// A slash may appear only in the grouping-free prose of a name
				// such as "Clave (rhythm)"; none of the table's text uses one.
				if strings.Contains(low, w) {
					t.Errorf("%s: field %s %q contains %q", tl.ID, name, v, w)
				}
			}
		}
		switch tl.Basis {
		case BasisSourced, BasisDerived:
			if tl.SourceRef == "" {
				t.Errorf("%s: a %s entry needs a source reference", tl.ID, tl.Basis)
			}
			if !strings.HasPrefix(tl.SourceURL, "https://") {
				t.Errorf("%s: source URL %q is not https://", tl.ID, tl.SourceURL)
			}
			if strings.Contains(tl.SourceURL, " ") {
				t.Errorf("%s: source URL %q holds a space", tl.ID, tl.SourceURL)
			}
		case BasisUnsourced:
			if tl.SourceRef != "" || tl.SourceURL != "" {
				t.Errorf("%s: an unsourced entry has a source: %q %q", tl.ID, tl.SourceRef, tl.SourceURL)
			}
		default:
			t.Errorf("%s: basis %q is not sourced, derived or unsourced", tl.ID, tl.Basis)
		}
	}
	// The derived rows are those worked out from a described rotation or
	// pattern; the rest are printed by a public source.
	derived := map[string]bool{"habanera": true, "dembow-snare": true, "two-step-kick": true, "son-clave-2-3": true, "rumba-clave-2-3": true, "samba-bell": true}
	for _, tl := range Timelines() {
		if (tl.Basis == BasisDerived) != derived[tl.ID] {
			t.Errorf("%s: basis %s", tl.ID, tl.Basis)
		}
	}
	// Rows a source names as rotations are those rotations.
	if tlRow(t, "tambu") != tlRow(t, "bembe").Rotate(7) {
		t.Error("tambu is not the bembe rotated by 7 (Toussaint 2005, Figure 3)")
	}
	if tlRow(t, "bembe-2") != tlRow(t, "bembe").Rotate(1) {
		t.Error("bembe-2 is not the bembe rotated by 1 (Toussaint 2005, Figure 3)")
	}
	if want := (Rhythm{N: 8, Bits: tlRow(t, "tresillo").Bits | 1<<4}); tlRow(t, "habanera") != want {
		t.Error("habanera is not the tresillo with a stroke on step 4")
	}
}

// TestTimelineGroupings checks that every entry's grouping adds up to its
// length and that the row, written in those groups, parses back to itself.
func TestTimelineGroupings(t *testing.T) {
	for _, tl := range Timelines() {
		sum := 0
		for _, part := range strings.Split(tl.Grouping, "+") {
			var v int
			if _, err := fmt.Sscanf(part, "%d", &v); err != nil || v < 1 || fmt.Sprint(v) != part {
				t.Errorf("%s: grouping %q", tl.ID, tl.Grouping)
				break
			}
			sum += v
		}
		if sum != len(tl.Row) {
			t.Errorf("%s: grouping %q adds to %d, the row has %d steps", tl.ID, tl.Grouping, sum, len(tl.Row))
		}
		groups := tl.Groups()
		if len(groups) < 2 && len(tl.Row) > 4 {
			t.Errorf("%s: no grouping for a row of %d steps", tl.ID, len(tl.Row))
		}
		var parts []string
		at := 0
		for _, g := range groups {
			parts = append(parts, tl.Row[at:at+g])
			at += g
		}
		if back, err := ParseRow(strings.Join(parts, " ")); err != nil || back != tlRow(t, tl.ID) {
			t.Errorf("%s: grouped row %q does not parse back (%v)", tl.ID, strings.Join(parts, " "), err)
		}
	}
	// 12-step rows count as four groups of three; 16 as four fours; 8 as two fours.
	for _, tl := range Timelines() {
		want := map[int]string{12: "3+3+3+3", 16: "4+4+4+4", 8: "4+4"}[len(tl.Row)]
		if want != "" && tl.Grouping != want {
			t.Errorf("%s: grouping %q, want %q", tl.ID, tl.Grouping, want)
		}
	}
	if g := (Timeline{Row: "x.x.", Grouping: "3+3"}).Groups(); !reflect.DeepEqual(g, []int{4}) {
		t.Errorf("a grouping that does not add up gives %v", g)
	}
}
