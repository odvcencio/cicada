package scoretheory

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// This file reads written chords. A written chord is a step of a
// pattern that holds two or more pitches, on a pitched track (role chords,
// bass or line). Notes that merely overlap across tracks are not a chord here;
// harmony.go joins the chords that sound together.
//
// The rule that names a set of pitch classes, in whole numbers:
//
//  1. A set of one pitch class has no reading. A set of two has one only when
//     it is a fifth (quality "5").
//  2. Otherwise the set must equal a root plus one template of chordTemplates.
//  3. When several (root, template) pairs fit, the root is, in order: the
//     bass track's pitch class at the chord's onset, if it is one of the
//     candidate roots; else the pitch class of the chord's own lowest note, if
//     it is a candidate root; else the first candidate in the table's reading
//     order (the table's left column down, then its right column
//     down), and for one template the lower root.
//  4. The numeral counts semitones from the key's tonic against the major
//     scale (numeralNames), in lower case when the template has a minor third
//     and no major third, followed by the quality's suffix without its leading
//     "m".
//
// No function is claimed for a numeral: it is a name relative to the tonic.

// chordTemplate is a quality and its pitch classes above the root.
type chordTemplate struct {
	Quality string
	Offsets []int
}

// chordTemplates is the table of qualities in reading order: the left column
// of the table down, then the right column down.
var chordTemplates = []chordTemplate{
	{"", []int{0, 4, 7}},
	{"m", []int{0, 3, 7}},
	{"dim", []int{0, 3, 6}},
	{"aug", []int{0, 4, 8}},
	{"sus4", []int{0, 5, 7}},
	{"sus2", []int{0, 2, 7}},
	{"5", []int{0, 7}},
	{"add9", []int{0, 2, 4, 7}},
	{"madd9", []int{0, 2, 3, 7}},
	{"7(no5)", []int{0, 4, 10}},
	{"maj7(no5)", []int{0, 4, 11}},
	{"m7(no5)", []int{0, 3, 10}},
	{"9", []int{0, 2, 4, 7, 10}},
	{"m9", []int{0, 2, 3, 7, 10}},
	{"7", []int{0, 4, 7, 10}},
	{"maj7", []int{0, 4, 7, 11}},
	{"m7", []int{0, 3, 7, 10}},
	{"mMaj7", []int{0, 3, 7, 11}},
	{"m7b5", []int{0, 3, 6, 10}},
	{"dim7", []int{0, 3, 6, 9}},
	{"6", []int{0, 4, 7, 9}},
	{"m6", []int{0, 3, 7, 9}},
	{"7sus4", []int{0, 5, 7, 10}},
	{"9(no5)", []int{0, 2, 4, 10}},
	{"maj9(no5)", []int{0, 2, 4, 11}},
	{"m9(no5)", []int{0, 2, 3, 10}},
	{"maj9", []int{0, 2, 4, 7, 11}},
	{"6/9", []int{0, 2, 4, 7, 9}},
}

// ChordQualities lists the qualities of the table in reading order.
func ChordQualities() []string {
	out := make([]string, len(chordTemplates))
	for i, t := range chordTemplates {
		out[i] = t.Quality
	}
	return out
}

func (t chordTemplate) set(root int) musicmath.PCSet {
	var s musicmath.PCSet
	for _, o := range t.Offsets {
		s |= musicmath.PCSetOf(root + o)
	}
	return s
}

func (t chordTemplate) has(offset int) bool {
	for _, o := range t.Offsets {
		if o == offset {
			return true
		}
	}
	return false
}

// numeralNames names the twelve semitones above the tonic against the major
// scale.
var numeralNames = [12]string{"I", "bII", "II", "bIII", "III", "IV", "#IV", "V", "bVI", "VI", "bVII", "VII"}

func templateByQuality(q string) (chordTemplate, bool) {
	for _, t := range chordTemplates {
		if t.Quality == q {
			return t, true
		}
	}
	return chordTemplate{}, false
}

// numeralOf is the numeral of a chord of the given root and quality against a
// tonic (both pitch classes).
func numeralOf(root int, quality string, tonic int) string {
	t, _ := templateByQuality(quality)
	name := numeralNames[((root-tonic)%12+12)%12]
	if t.has(3) && !t.has(4) {
		name = strings.ToLower(name)
		return name + strings.TrimPrefix(quality, "m")
	}
	return name + quality
}

// readPCSet finds the root and quality of a set of pitch classes. bass and
// lowest are pitch classes (0 to 11) or -1: the bass track's note at the
// chord's onset, and the chord's own lowest note. ok is false for an unnamed
// set.
func readPCSet(set musicmath.PCSet, bass, lowest int) (root int, quality string, ok bool) {
	type candidate struct {
		root     int
		quality  string
		priority int // reading order
	}
	var found []candidate
	for ti, t := range chordTemplates {
		if len(t.Offsets) != set.Len() {
			continue
		}
		for r := 0; r < 12; r++ {
			if t.set(r) == set {
				found = append(found, candidate{r, t.Quality, ti})
			}
		}
	}
	if len(found) == 0 {
		return 0, "", false
	}
	for _, want := range []int{bass, lowest} {
		if want < 0 {
			continue
		}
		for _, c := range found {
			if c.root == want {
				return c.root, c.quality, true
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].priority != found[j].priority {
			return found[i].priority < found[j].priority
		}
		return found[i].root < found[j].root
	})
	return found[0].root, found[0].quality, true
}

// upperName is a pitch class name in capitals with sharps: "A", "C#".
func upperName(pc int) string { return strings.ToUpper(RootName(pc)) }

var flatNames = [12]string{"C", "Db", "D", "Eb", "E", "F", "Gb", "G", "Ab", "A", "Bb", "B"}

// chordNameOf names a pitch class for a chord: with flats in a key whose parent
// major scale is F, Bb, Eb, Ab or Db (flats), else with sharps.
func chordNameOf(pc int, flats bool) string {
	if flats {
		return flatNames[((pc%12)+12)%12]
	}
	return upperName(pc)
}

// usesFlats reports whether a key is spelled with flats: its parent major
// scale starts on F, Bb, Eb, Ab or Db.
func usesFlats(k KeySpec) bool {
	switch (k.Root + parentMajorOffset[k.Scale]) % 12 {
	case 5, 10, 3, 8, 1:
		return true
	}
	return false
}

// sceneKeySpec is the key in force in a scene.
func (c *readCtx) sceneKeySpec(scene string) KeySpec {
	if k, ok := c.opts.SceneKeys[scene]; ok {
		return k
	}
	return c.key
}

// readChord reads a chord given its pitches. bassPC is the bass track's pitch
// class at the onset (-1 when none sounds); tonic is the key's tonic; flats says
// whether names are spelled with flats.
func readChord(pitches []int, bassPC, tonic int, flats bool) *ChordReading {
	if len(pitches) == 0 {
		return nil
	}
	low := pitches[0]
	for _, p := range pitches {
		low = min(low, p)
	}
	lowPC := ((low % 12) + 12) % 12
	root, quality, ok := readPCSet(musicmath.PCSetOf(pitches...), bassPC, lowPC)
	if !ok {
		return nil
	}
	reading := &ChordReading{Root: root, RootName: chordNameOf(root, flats), Quality: quality, Name: chordNameOf(root, flats) + quality, Numeral: numeralOf(root, quality, tonic)}
	if lowPC != root {
		reading.Bass = chordNameOf(lowPC, flats)
	}
	return reading
}

// modeScales are the scales a borrowed chord is tried against, in this order.
var modeScales = []string{"major", "minor", "dorian", "phrygian", "lydian", "mixo", "locrian", "harmonic", "melodic"}

// chordKeyFacts says whether a set of pitch classes is in a key, which pitch
// classes are outside it, and which scales on the tonic hold the whole set.
func chordKeyFacts(set, keySet musicmath.PCSet, tonic int) (inKey bool, outside []int, modes []string) {
	outside = (set &^ keySet).Members()
	inKey = len(outside) == 0
	modes = []string{}
	if inKey {
		return inKey, outside, modes
	}
	for _, scale := range modeScales {
		scaleSet, _ := KeySpec{Root: tonic, Scale: scale}.PCs()
		if scaleSet.Contains(set) {
			modes = append(modes, scale)
		}
	}
	return inKey, outside, modes
}

// sceneTonicSet is the tonic and note set of the key in force in a scene.
func (c *readCtx) sceneTonicSet(scene string) (int, musicmath.PCSet) {
	if k, ok := c.opts.SceneKeys[scene]; ok {
		if set, ok := c.sceneKey[scene]; ok {
			return k.Root, set
		}
	}
	return c.key.Root, c.keySet
}

// isWrittenChord reports whether an event is a written chord on a pitched
// track: two or more pitches at a named step.
func (c *readCtx) isWrittenChord(e Event) bool {
	if e.Drum || !e.Chord || !e.Named || e.Step < 0 {
		return false
	}
	switch c.roles[e.Track] {
	case TrackChords, TrackBass, TrackLine:
		return true
	}
	return false
}

// bassNotes lists the lowest pitch of each event of a role-bass track, with
// its sounding span, in tick order.
type bassNote struct {
	tick, end int64
	pc        int
}

func (c *readCtx) bassNotes(events []Event) []bassNote {
	var out []bassNote
	for _, e := range events {
		if e.Drum || c.roles[e.Track] != TrackBass || len(e.Pitches) == 0 {
			continue
		}
		out = append(out, bassNote{e.Tick, e.End, ((e.Pitches[0] % 12) + 12) % 12})
	}
	return out
}

// bassAt is the pitch class the bass track sounds at a tick (the note that
// started last and has not ended; the lowest pitch class when two start
// together), or -1.
func bassAt(notes []bassNote, tick int64) int {
	i := sort.Search(len(notes), func(i int) bool { return notes[i].tick > tick })
	for j := i - 1; j >= 0; j-- {
		if notes[j].end > tick {
			// Several notes at one tick: the lowest comes first because events
			// are ordered by tick, track, then lowest pitch; take the earliest
			// of the group.
			k := j
			for k > 0 && notes[k-1].tick == notes[j].tick && notes[k-1].end > tick {
				k--
			}
			return notes[k].pc
		}
	}
	return -1
}

type chordKey struct {
	track   int
	pattern string
	step    int
	pitches string
	tonic   int
	keySet  musicmath.PCSet
}

func chordPitchKey(p []int) string {
	b := make([]byte, 0, len(p)*3)
	for _, v := range p {
		b = append(b, byte(v), ',')
	}
	return string(b)
}

// chordFacts lists one entry for each written chord step of each played
// pattern, in the order of the track, the first tick it sounds, then step.
func (c *readCtx) chordFacts(events []Event, bass []bassNote) []Chord {
	index := map[chordKey]int{}
	var out []Chord
	for _, e := range events {
		if !c.isWrittenChord(e) {
			continue
		}
		tonic, keySet := c.sceneTonicSet(e.Scene)
		k := chordKey{e.Track, e.Pattern, e.Step, chordPitchKey(e.Pitches), tonic, keySet}
		if _, seen := index[k]; seen {
			continue
		}
		index[k] = len(out)
		set := musicmath.PCSetOf(e.Pitches...)
		spacing := make([]int, 0, len(e.Pitches))
		names := make([]string, len(e.Pitches))
		for i, p := range e.Pitches {
			names[i] = NoteName(p)
			if i > 0 {
				spacing = append(spacing, p-e.Pitches[i-1])
			}
		}
		inKey, outside, modes := chordKeyFacts(set, keySet, tonic)
		out = append(out, Chord{
			Track: e.TrackID, Pattern: e.Pattern, Step: e.Step, Written: e.Written,
			Pitches: append([]int{}, e.Pitches...), Names: names,
			PCs: set.Members(), Prime: set.Prime().Members(),
			IntervalVector: set.IntervalVector(), HuronMilli: set.HuronMilli(),
			Spacing: spacing, Reading: readChord(e.Pitches, bassAt(bass, e.Tick), tonic, usesFlats(c.sceneKeySpec(e.Scene))),
			InKey: inKey, Outside: outside, Modes: modes,
			WithBass: withBassName(set, bassAt(bass, e.Tick), tonic, usesFlats(c.sceneKeySpec(e.Scene))),
		})
	}
	trackOrder := map[string]int{}
	for i := range c.p.Tracks {
		trackOrder[c.p.Tracks[i].ID] = i
	}
	sort.SliceStable(out, func(i, j int) bool { return trackOrder[out[i].Track] < trackOrder[out[j].Track] })
	return out
}

// readChordFacts fills Chords, Harmony, Key.Reading and BarsWithoutChord and
// raises the limit of bars with no written chord.
func readChordFacts(c *readCtx, r *Report) {
	bass := c.bassNotes(r.Events)
	r.Chords = nonNil(c.chordFacts(r.Events, bass))
	for i := range r.Chords {
		r.Chords[i].Outside = nonNil(r.Chords[i].Outside)
		r.Chords[i].Spacing = nonNil(r.Chords[i].Spacing)
	}
	r.Harmony, r.Score.BarsWithoutChord = c.harmonySegments(r.Events, bass)
	r.Key.Reading = c.keyReading(r.Events)
	if n := r.Score.BarsWithoutChord; n > 0 {
		r.Limits = append(r.Limits, fmt.Sprintf(limitNoChordBars, n, r.Score.BarsRead))
	}
}

// writeChordLines writes the chord facts of the chords section: one line for
// each chord step, the harmony bar by bar (at most harmonyTextBars bars), and
// the key read from the notes.
func writeChordLines(t *textWriter, r *Report) {
	idWidth, writtenWidth, nameWidth, numeralWidth := 0, 0, 0, 0
	rows := make([][5]string, len(r.Chords))
	for i, ch := range r.Chords {
		name, numeral := "unnamed", ""
		if ch.Reading != nil {
			name, numeral = ch.Reading.Name, ch.Reading.Numeral
			if ch.Reading.Bass != "" {
				name += "/" + ch.Reading.Bass
			}
		}
		written := ch.Written
		if written == "" {
			written = strings.Join(ch.Names, " ")
		}
		set := "set " + intsText(ch.Prime)
		key := "in key"
		if !ch.InKey {
			key = "outside key: " + pcNames(ch.Outside)
			if len(ch.Modes) > 0 {
				key += "; in " + strings.Join(ch.Modes, ", ")
			}
		}
		rows[i] = [5]string{ch.Track + "/" + ch.Pattern + "  step " + strconv.Itoa(ch.Step+1), written, name, numeral, set + "  " + key}
		idWidth = max(idWidth, len(rows[i][0]))
		writtenWidth = max(writtenWidth, len(written))
		nameWidth = max(nameWidth, len(name))
		numeralWidth = max(numeralWidth, len(numeral))
	}
	for _, row := range rows {
		t.printf("  %-*s  %-*s  %-*s  %-*s  %s\n", idWidth, row[0], writtenWidth, row[1], nameWidth, row[2], numeralWidth, row[3], row[4])
	}
	writeHarmonyLines(t, r)
	if k := r.Key.Reading; k != nil {
		t.printf("  key from the notes: %s (%s to the written %s %s; %s of the note time is on the written key's notes, r %s)\n",
			k.Key, k.Relation, r.Key.Root, r.Key.Scale, permilleText(k.InKeyPermille), formatMilli(k.RMilli))
	}
}

// harmonyTextBars is the most bars the text report lists.
const harmonyTextBars = 16

func writeHarmonyLines(t *textWriter, r *Report) {
	if len(r.Harmony) == 0 {
		return
	}
	shown := 0
	lastBar := 0
	line := ""
	flush := func() {
		if line != "" {
			t.printf("%s\n", line)
		}
	}
	for _, seg := range r.Harmony {
		if seg.Bar != lastBar {
			flush()
			if shown >= harmonyTextBars {
				t.printf("  harmony continues for %d more segments\n", len(r.Harmony)-countBefore(r.Harmony, seg))
				return
			}
			shown++
			lastBar = seg.Bar
			line = fmt.Sprintf("  harmony bar %d:", seg.Bar)
		}
		name := "unnamed " + intsText(musicmath.PCSetOf(seg.PCs...).Prime().Members())
		if seg.Reading != nil {
			name = seg.Reading.Name
			if seg.Reading.Numeral != "" {
				name += " " + seg.Reading.Numeral
			}
		}
		if lastBar, _ := r.ctx.mm.BarAt(seg.ToTick - 1); int(lastBar)+1 > seg.Bar {
			name += fmt.Sprintf(" (to bar %d)", int(lastBar)+1)
		}
		line += " " + name + ";"
	}
	flush()
}

func countBefore(list []HarmonySegment, seg HarmonySegment) int {
	for i := range list {
		if list[i].FromTick == seg.FromTick {
			return i
		}
	}
	return len(list)
}

func intsText(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func pcNames(pcs []int) string {
	names := make([]string, len(pcs))
	for i, pc := range pcs {
		names[i] = RootName(pc)
	}
	return strings.Join(names, " ")
}

// permilleText writes a share in thousandths as a percentage: 990 is "99 %".
func permilleText(permille int) string { return formatMilli(permille*100) + " %" }
