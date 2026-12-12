package musicmath

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Timeline is one named rhythm of the built-in table. Row is the printed
// form ('x' onset, '.' rest).
//
// Basis says how the row is known. There are three words:
//
//   - "sourced": a public source prints the row, or its intervals, in text or
//     in a figure. SourceRef names the source and SourceURL points to it.
//   - "derived": the row is worked out from a sourced description, for example
//     a rotation that a source names in words, or a pattern a source describes
//     in beats. SourceRef says what the row was worked out from. A derived
//     entry matches a cell at its exact rotation only (see MatchTimeline).
//   - "unsourced": no public source for the row is known. SourceRef and
//     SourceURL are empty. No entry has this basis today.
//
// The table cites public sources only: papers and web pages a reader can
// open. Note states the Euclidean class and any convention of direction or
// starting point.
type Timeline struct {
	ID, Name, Row, Tradition, Basis, SourceRef, SourceURL, Note string
	// Grouping is how the tradition counts the row: group sizes joined by
	// "+" that add up to the row's length ("3+3+3+3" for a 12-step bell).
	Grouping string
}

// Basis values of a Timeline.
const (
	BasisSourced = "sourced"
	BasisDerived = "derived"
	// BasisUnsourced marks a row with no public source; its SourceRef and
	// SourceURL are empty.
	BasisUnsourced = "unsourced"
)

const (
	urlToussaint05 = "https://cgm.cs.mcgill.ca/~godfried/publications/banff.pdf"
	urlToussaint02 = "https://cgm.cs.mcgill.ca/~godfried/publications/clave.pdf"
	urlToussaint03 = "https://cgm.cs.mcgill.ca/~godfried/publications/ternary.pdf"
	urlClave       = "https://en.wikipedia.org/wiki/Clave_(rhythm)"
	urlBellPattern = "https://en.wikipedia.org/wiki/Bell_pattern"
	urlTresillo    = "https://en.wikipedia.org/wiki/Tresillo_(rhythm)"
	urlNIReggaeton = "https://www.native-instruments.com/blogs/blog/reggaeton"
	urlNIUKG       = "https://www.native-instruments.com/blogs/blog/uk-garage-music"
)

const (
	noteStart8  = "Convention: the 3-2 form starts on the three side; the 2-3 form is the same row delayed by 8 steps."
	noteBellRow = "Convention: the row starts where the source prints it."
)

// timelineTable is the built-in table. The tests check each row against the
// mathematics, and each source against the rules in the Timeline comment.
var timelineTable = []Timeline{
	// 8 steps
	{"tresillo", "Tresillo", "x..x..x.", "Cuba; West African bells; the first half of son clave", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(3,8), rotation 0.", "4+4"},
	{"cinquillo", "Cinquillo", "x.xx.xx.", "Cuba; started on the second onset, the \"Spanish Tango\"", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(5,8), rotation 0.", "4+4"},
	{"habanera", "Habanera", "x..xx.x.", "\"tresillo with the second main beat\"", BasisDerived, "Wikipedia, Tresillo (rhythm): the habanera is the tresillo with the main beats; step 4 is the second", urlTresillo, "Not Euclidean.", "4+4"},
	{"dembow-snare", "Dembow snare", "...x..x.", "the snare of the dembow riddim: steps 4 and 7 of each half bar", BasisDerived, "Native Instruments blog, reggaeton tutorial: snares on the last sixteenth of beat 1 and the third of beat 2", urlNIReggaeton, "Not Euclidean. Steps are counted from 1 in the source; the row has onsets at steps 3 and 6 counted from 0.", "4+4"},

	// 16 steps
	{"son-clave-3-2", "Son clave, 3-2", "x..x..x...x.x...", "Cuba; kpanlogo bell (Ghana); highlife", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Not Euclidean; 1 step from E(5,16). " + noteStart8, "4+4+4+4"},
	{"son-clave-2-3", "Son clave, 2-3", "..x.x...x..x..x.", "the same pattern started on its two-side", BasisDerived, "son-clave-3-2 delayed by 8 steps (Toussaint 2005, Euclidean rhythms)", urlToussaint05, "Same necklace as son-clave-3-2. " + noteStart8, "4+4+4+4"},
	{"rumba-clave-3-2", "Rumba clave, 3-2", "x..x...x..x.x...", "Cuba; processional bell (Ibo, Yoruba)", BasisSourced, "Toussaint 2002, clave rhythms, Figure 3", urlToussaint02, "Not Euclidean. " + noteStart8, "4+4+4+4"},
	{"rumba-clave-2-3", "Rumba clave, 2-3", "..x.x...x..x...x", "the same pattern started on its two-side", BasisDerived, "rumba-clave-3-2 delayed by 8 steps (Toussaint 2002, clave rhythms)", urlToussaint02, "Same necklace as rumba-clave-3-2. " + noteStart8, "4+4+4+4"},
	{"bossa-nova", "Bossa nova", "x..x..x...x..x..", "Brazil", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Necklace of E(5,16): E(5,16) started on its third onset, as the source says the actual rhythm usually starts.", "4+4+4+4"},
	{"soukous", "Soukous", "x..x..x...xx....", "Congolese dance music", BasisSourced, "Toussaint 2002, clave rhythms, Figure 3", urlToussaint02, "Not Euclidean.", "4+4+4+4"},
	{"shiko", "Shiko", "x...x.x...x.x...", "Nigeria", BasisSourced, "Toussaint 2002, clave rhythms, Figure 3", urlToussaint02, "Not Euclidean.", "4+4+4+4"},
	{"gahu", "Gahu", "x..x..x...x...x.", "Ewe gahu bell", BasisSourced, "Toussaint 2002, clave rhythms, Figure 3", urlToussaint02, "Not Euclidean.", "4+4+4+4"},
	{"samba", "Samba", "x.x..x.x.x..x.x.", "Brazil", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Necklace of E(7,16): E(7,16) started on its last onset, as the source says the actual rhythm starts.", "4+4+4+4"},
	{"samba-bell", "Samba bell", "x.x.xx.x.x.x.xx.", "Brazil; West and Central Africa; E(9,16) started on its fourth onset, a cow-bell pattern in the Brazilian samba", BasisDerived, "Toussaint 2005, Euclidean rhythms: E(9,16) started on its fourth onset", urlToussaint05, "Necklace of E(9,16): E(9,16) started on its fourth onset, as the source says.", "4+4+4+4"},
	{"samba-necklace", "Samba necklace", "x..x.x.x..x.x.x.", "Brazil; started on the fifth onset, a clapping pattern from Ghana", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(7,16), rotation 0.", "4+4+4+4"},
	{"standard-16", "Standard pattern, 16 steps", "x..x..xx..x.x..x", "the duple form of the standard bell pattern", BasisSourced, "Wikipedia, Bell pattern", urlBellPattern, "Not Euclidean. " + noteBellRow, "4+4+4+4"},
	{"two-step-kick", "Two-step kick", "x.........x.....", "2-step and drum and bass kick", BasisDerived, "Native Instruments blog, UK garage: kick on beat 1 and halfway through beat 3", urlNIUKG, "Not Euclidean.", "4+4+4+4"},

	// 12 steps
	{"bembe", "Bembe", "x.x.xx.x.x.x", "the standard pattern: Ewe and Yoruba; Agbekor, Agbadza; bembe in Cuba", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Necklace of E(7,12). " + noteBellRow, "3+3+3+3"},
	{"ashanti", "Ashanti (Mpre)", "x.xx.x.xx.x.", "Mpre rhythm of the Ashanti", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(7,12), rotation 0.", "3+3+3+3"},
	{"bembe-2", "Bembe 2", "xx.x.xx.x.x.", "hand-clap pattern, Ghana and Tanzania", BasisSourced, "Toussaint 2005, Euclidean rhythms (given as intervals 1221222)", urlToussaint05, "Necklace of E(7,12). " + noteBellRow, "3+3+3+3"},
	{"tambu", "Tambu", "x.x.x.xx.x.x", "the \"long\" bell; Tambu of Curacao", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Necklace of E(7,12). " + noteBellRow, "3+3+3+3"},
	{"yoruba", "Yoruba", "x.x.xx.x.xx.", "Yoruba sacred music", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Necklace of E(7,12). " + noteBellRow, "3+3+3+3"},
	{"bemba", "Bemba", "x.xx.x.x.xx.", "Bemba", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Necklace of E(7,12). " + noteBellRow, "3+3+3+3"},
	{"soli", "Soli", "x.x.x.x.xx.x", "Soli (West Africa)", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Not Euclidean: the melodic-minor necklace (intervals 2,1,2,2,2,2,1 in some rotation). " + noteBellRow, "3+3+3+3"},
	{"tonada", "Tonada", "x.xx.xx.x.x.", "Ashanti, Akan Adowa; Mandiani", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Not Euclidean: the melodic-minor necklace. " + noteBellRow, "3+3+3+3"},
	{"asaadua", "Asaadua", "x.x.x.xx.xx.", "Akan processional music", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Not Euclidean: the melodic-minor necklace. " + noteBellRow, "3+3+3+3"},
	{"sorsonet", "Sorsonet", "xxx.x.x.x.x.", "Baga (Guinea)", BasisSourced, "Toussaint 2003, ternary timelines, Figure 3", urlToussaint03, "Not Euclidean, and not a rotation of the major or melodic-minor interval pattern. " + noteBellRow, "3+3+3+3"},
	{"son-clave-12", "Son clave, 12 steps", "x.x.x..x.x..", "the triple-pulse son clave", BasisSourced, "Wikipedia, Clave (rhythm)", urlClave, "Necklace of E(5,12). " + noteBellRow, "3+3+3+3"},
	{"rumba-clave-12", "Rumba clave, 12 steps", "x.x..x.x.x..", "the triple-pulse rumba clave", BasisSourced, "Wikipedia, Clave (rhythm)", urlClave, "Necklace of E(5,12). " + noteBellRow, "3+3+3+3"},
	{"venda", "Venda", "x..x.x..x.x.", "Venda clapping pattern of a children's song", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(5,12), rotation 0.", "3+3+3+3"},

	// other lengths
	{"cumbia", "Cumbia", "x.xx", "Colombia; calypso, Trinidad", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(3,4), rotation 0.", "4"},
	{"khafif-e-ramal", "Khafif-e-ramal", "x.x..", "Persia, 13th century", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(2,5), rotation 0.", "2+3"},
	{"ruchenitza", "Ruchenitza", "x.x.x..", "Bulgaria", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(3,7), rotation 0.", "2+2+3"},
	{"aksak", "Aksak", "x.x.x.x..", "Turkey", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(4,9), rotation 0.", "2+2+2+3"},
	{"nawakhat", "Nawakhat", "x.xx.xx", "Arab", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(5,7), rotation 0.", "2+2+3"},
	{"agsag-samai", "Agsag-Samai", "x.x.x.x.x", "Arab", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(5,9), rotation 0.", "2+2+2+3"},
	{"bendir", "Bendir", "x.xxxxxx", "Tuareg, Libya", BasisSourced, "Toussaint 2005, Euclidean rhythms", urlToussaint05, "Euclidean: E(7,8), rotation 0.", "4+4"},
}

type parsedTimeline struct {
	t Timeline
	r Rhythm
	n Rhythm // necklace of r
}

var (
	timelineOnce   sync.Once
	timelineSorted []Timeline
	timelineParsed []parsedTimeline
)

func loadTimelines() {
	timelineOnce.Do(func() {
		timelineSorted = append([]Timeline(nil), timelineTable...)
		sort.Slice(timelineSorted, func(i, j int) bool { return timelineSorted[i].ID < timelineSorted[j].ID })
		for _, t := range timelineSorted {
			r, err := ParseRow(t.Row)
			if err != nil {
				continue // TestTimelineRowsParse fails on such a row
			}
			timelineParsed = append(timelineParsed, parsedTimeline{t: t, r: r, n: r.Necklace()})
		}
	})
}

// Timelines lists the table, sorted by id. The caller may change the copy.
func Timelines() []Timeline {
	loadTimelines()
	return append([]Timeline(nil), timelineSorted...)
}

// TimelineByID returns the entry with the given id.
func TimelineByID(id string) (Timeline, bool) {
	loadTimelines()
	i := sort.Search(len(timelineSorted), func(i int) bool { return timelineSorted[i].ID >= id })
	if i < len(timelineSorted) && timelineSorted[i].ID == id {
		return timelineSorted[i], true
	}
	return Timeline{}, false
}

func basisRank(b string) int {
	switch b {
	case BasisSourced:
		return 0
	case BasisDerived:
		return 1
	}
	return 2
}

// Groups lists the group sizes of the entry's Grouping. It returns one group
// of the whole row when the grouping is empty or does not add up to the length.
func (t Timeline) Groups() []int {
	var out []int
	sum := 0
	for _, part := range strings.Split(t.Grouping, "+") {
		v, err := strconv.Atoi(part)
		if err != nil || v < 1 {
			out = nil
			break
		}
		out = append(out, v)
		sum += v
	}
	if len(out) == 0 || sum != len(t.Row) {
		return []int{len(t.Row)}
	}
	return out
}

// Rhythm parses the row of a table entry. A row of the table always parses.
func (t Timeline) Rhythm() Rhythm {
	r, _ := ParseRow(t.Row)
	return r
}

// MatchTimeline names a rhythm. Among entries with the same length and the
// same necklace as cell it prefers one that matches at rotation 0, then the
// better basis (sourced, derived, unsourced), then the smaller rotation, then
// the smaller id. rotation is the smallest s with cell equal to the entry's
// row rotated by s (Rotate delays by s steps). A derived entry matches at
// rotation 0 only.
func MatchTimeline(cell Rhythm) (t Timeline, rotation int, ok bool) {
	loadTimelines()
	if cell.N < 1 || cell.N > MaxSteps {
		return Timeline{}, 0, false
	}
	cell.Bits &= mask(cell.N)
	nk := cell.Necklace()
	found := false
	var bestRank, bestRot int
	var best Timeline
	better := func(rank, rot int, id string) bool {
		if !found {
			return true
		}
		if (rot == 0) != (bestRot == 0) {
			return rot == 0
		}
		if rank != bestRank {
			return rank < bestRank
		}
		if rot != bestRot {
			return rot < bestRot
		}
		return id < best.ID
	}
	for _, p := range timelineParsed {
		if p.r.N != cell.N || p.n != nk {
			continue
		}
		s := -1
		for i := 0; i < cell.N; i++ {
			if p.r.Rotate(i) == cell {
				s = i
				break
			}
		}
		if s < 0 || (p.t.Basis == BasisDerived && s != 0) {
			continue
		}
		rank := basisRank(p.t.Basis)
		if better(rank, s, p.t.ID) {
			found, best, bestRank, bestRot = true, p.t, rank, s
		}
	}
	return best, bestRot, found
}
