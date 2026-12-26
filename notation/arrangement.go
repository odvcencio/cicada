package notation

import (
	"fmt"
	gts "github.com/odvcencio/gotreesitter"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/musictime"
	"math"
	"strconv"
	"strings"
)

type Arrangement struct {
	Placements []Placement
	Markers    []Marker
	Tempos     []ArrangementTempo
	Position   Position
}
type ArrangementTempo struct {
	At, Value string
	Position  Position
}
type Placement struct {
	Name, Track, Content string
	AtTick, LengthTicks  int64
	Params               []Param
	Position             Position
	// GainDB is the placement gain of an audio placement, added to the
	// clip's gain; nil means none. OffsetFrames is the number of source frames
	// the placement skips at the start of its clip's region.
	GainDB       *float64
	OffsetFrames int64
}

// SongPhase reports whether the pattern follows the transport's pattern clock.
func (p Placement) SongPhase() bool {
	phase, ok := findParam(p.Params, "phase")
	return ok && phase.Value == "song"
}

type Marker struct {
	Name     string
	AtTick   int64
	Params   []Param
	Position Position
}

// MusicalTicks accepts exact positions, bars, ticks, or note divisions on a
// meter map, through the shared musictime division parser (decimal
// fractions with dotted/triplet factors; ambiguous leading-zero fractions
// are diagnosed with an explicit rewrite). Values outside the fixed tick
// resolution fail instead of being rounded.
func MusicalTicks(meterMap seq.MeterMap, value string, position bool) (int64, error) {
	return musictime.MusicalTicks(meterMap, value, position)
}

// parseArrangement reads an arrange block. Its ticks wait for
// resolveArrangementTicks, because the score's meter map is known only after
// every declaration in every file has been read.
func parseArrangement(w *loweringWalker, n *gts.Node) *Arrangement {
	a := &Arrangement{Position: w.position(n)}
	// NamedChild indexes by ordinal and walks from the beginning for
	// each lookup. Visit each sibling once, even after a dense split.
	for i := range n.ChildCount() {
		c := n.Child(i)
		if !c.IsNamed() {
			continue
		}
		params := audioParams(w, c)
		switch w.Type(c) {
		case "arrangement_tempo":
			a.Tempos = append(a.Tempos, ArrangementTempo{At: w.Text(w.Field(c, "at")), Value: w.Text(w.Field(c, "value")), Position: w.position(c)})
		case "place_decl":
			a.Placements = append(a.Placements, Placement{Name: w.Text(w.Field(c, "name")), Track: w.Text(w.Field(c, "track")), Content: w.Text(w.Field(c, "content")), Params: params, Position: w.position(c)})
		case "marker_decl":
			a.Markers = append(a.Markers, Marker{Name: w.Text(w.Field(c, "name")), Params: params, Position: w.position(c)})
		}
	}
	return a
}

// resolveArrangementTicks sets each placement's and marker's ticks from its
// at and length fields on the whole score's meter map. A field that does not
// parse leaves 0 for ValidateArrangement to report; the last of a repeated
// field wins.
func resolveArrangementTicks(s *Score) {
	if s.Arrange == nil {
		return
	}
	meterMap := s.MeterMap()
	ticks := func(params []Param) (at, length int64) {
		for _, p := range params {
			if p.Name == "at" {
				at, _ = MusicalTicks(meterMap, p.Value, true)
			}
			if p.Name == "length" {
				length, _ = MusicalTicks(meterMap, p.Value, false)
			}
		}
		return at, length
	}
	var media *placementMedia
	for i := range s.Arrange.Placements {
		p := &s.Arrange.Placements[i]
		p.AtTick, p.LengthTicks = ticks(p.Params)
		if _, ok := findParam(p.Params, "gain"); ok || hasParam(p.Params, "offset") {
			if media == nil {
				media = indexPlacementMedia(s.Assets, s.Clips)
			}
			p.GainDB, p.OffsetFrames, _ = media.placementAudio(p.Params, p.Content)
		}
	}
	for i := range s.Arrange.Markers {
		m := &s.Arrange.Markers[i]
		m.AtTick, _ = ticks(m.Params)
	}
}

func hasParam(params []Param, name string) bool {
	_, ok := findParam(params, name)
	return ok
}

// placementAudioIssue is one refusal of a placement's gain or offset field.
type placementAudioIssue struct {
	Code, Message string
	Position      Position
}

// Keep the first match, including in partially edited scores with duplicate
// names. The source order of diagnostics must not depend on map iteration.
func firstDeclarations[T any](items []T, name func(*T) string) map[string]*T {
	index := make(map[string]*T, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		index[name(&items[i])] = &items[i]
	}
	return index
}

type placementMedia struct {
	assets map[string]*Asset
	clips  map[string]*Clip
}

func indexPlacementMedia(assets []Asset, clips []Clip) *placementMedia {
	return &placementMedia{
		assets: firstDeclarations(assets, func(a *Asset) string { return a.Name }),
		clips:  firstDeclarations(clips, func(c *Clip) string { return c.Name }),
	}
}

// placementAudio reads the gain and offset fields of a placement of the
// named clip. It returns the values it could read and a diagnostic per error.
func (media *placementMedia) placementAudio(params []Param, content string) (*float64, int64, []placementAudioIssue) {
	var gain *float64
	var offset int64
	var issues []placementAudioIssue
	clip := media.clips[content]
	var asset *Asset
	if clip != nil {
		asset = media.assets[clip.Asset]
	}
	if f, ok := findParam(params, "gain"); ok {
		v, err := strconv.ParseFloat(strings.TrimSuffix(f.Value, "dB"), 64)
		switch {
		case err != nil || !strings.HasSuffix(f.Value, "dB") || math.IsNaN(v) || math.IsInf(v, 0) || v < -60 || v > 24:
			issues = append(issues, placementAudioIssue{"CICADA-CLIP-RANGE", "placement gain " + strconv.Quote(f.Value) + " is not in -60..24dB", f.ValuePosition})
		case clip != nil && (clip.GainDB+v < -60 || clip.GainDB+v > 24):
			issues = append(issues, placementAudioIssue{"CICADA-CLIP-RANGE", fmt.Sprintf("clip gain %gdB plus placement gain %gdB is not in -60..24dB", clip.GainDB, v), f.ValuePosition})
		default:
			gain = &v
		}
	}
	if f, ok := findParam(params, "offset"); ok {
		if asset == nil {
			// The clip or its asset is refused elsewhere; only whole frames can be read.
			if v, err := SourceFrames(f.Value, 1); err == nil && strings.HasSuffix(f.Value, "frames") {
				offset = v
			}
		} else if v, err := SourceFrames(f.Value, asset.RateHz); err != nil {
			issues = append(issues, placementAudioIssue{"CICADA-CLIP-RANGE", "placement offset " + strconv.Quote(f.Value) + " is not an exact number of source frames in frames, s, or ms", f.ValuePosition})
		} else if length := clip.PlaybackFrames(); v < 0 || v >= length {
			issues = append(issues, placementAudioIssue{"CICADA-CLIP-RANGE", fmt.Sprintf("placement offset %d frames is not in 0..%d, one frame less than the length of clip %s", v, length-1, clip.Name), f.ValuePosition})
		} else if v > 0 && v < clip.FadeInFrames {
			issues = append(issues, placementAudioIssue{"CICADA-CLIP-RANGE", fmt.Sprintf("placement offset %d frames is inside the %d-frame fade-in of clip %s, which a placement with an offset does not play; use an offset of 0 or at least %d frames", v, clip.FadeInFrames, clip.Name, clip.FadeInFrames), f.ValuePosition})
		} else {
			offset = v
		}
	}
	return gain, offset, issues
}

func ValidateArrangement(s *Score) []Diagnostic {
	if s.Arrange == nil {
		return nil
	}
	assets, clips, _, _ := resolveAudio(s)
	return validateArrangement(s, assets, clips)
}

func validateArrangement(s *Score, assets []Asset, clips []Clip) []Diagnostic {
	if s.Arrange == nil {
		return nil
	}
	var ds []Diagnostic
	add := func(code, message string, p Position) {
		ds = append(ds, Diagnostic{Code: code, Severity: "error", Message: message, Position: p})
	}
	a := s.Arrange
	meterMap := s.MeterMap()
	if s.Version != 2 {
		add("CICADA-VERSION", "arrange requires edition 2", a.Position)
	}
	if s.SongPosition.Line != 0 || len(s.Song) != 0 {
		add("CICADA-ARRANGEMENT", "song and arrange are mutually exclusive", a.Position)
	}
	if len(a.Placements) == 0 {
		add("CICADA-ARRANGEMENT", "arrange needs at least one placement", a.Position)
	}
	names := make(map[string]bool, len(a.Placements)+len(a.Markers))
	fields := func(name string, params []Param, at, length int64, placement bool, p Position) {
		if len(name) == 0 || len(name) > 64 || names[name] {
			add("CICADA-DUPLICATE", "invalid or duplicate arrangement name "+name, p)
		}
		names[name] = true
		seen := map[string]bool{}
		for _, f := range params {
			if seen[f.Name] {
				add("CICADA-DUPLICATE", "duplicate "+f.Name, f.Position)
			}
			seen[f.Name] = true
			if placement && f.Name == "phase" {
				if f.Value != "song" && f.Value != "local" {
					add("CICADA-ARRANGEMENT", "pattern phase must be local or song", f.ValuePosition)
				}
				continue
			}
			if placement && (f.Name == "gain" || f.Name == "offset") {
				continue // read by placementAudio
			}
			if f.Name != "at" && (!placement || f.Name != "length") {
				add("CICADA-ARRANGEMENT", "unknown arrangement field "+f.Name, f.Position)
				continue
			}
			v, err := MusicalTicks(meterMap, f.Value, f.Name == "at")
			if err != nil {
				add("CICADA-ARRANGEMENT", err.Error(), f.ValuePosition)
			} else if f.Name == "at" && v != at || f.Name == "length" && v != length {
				add("CICADA-ARRANGEMENT", "source and typed musical time differ", f.ValuePosition)
			}
		}
		if !seen["at"] || placement && !seen["length"] {
			add("CICADA-ARRANGEMENT", "expected at and placement length fields", p)
		}
	}
	tracks := firstDeclarations(s.Tracks, func(t *Track) string { return t.Name })
	patterns := firstDeclarations(s.Patterns, func(p *Pattern) string { return p.Name })
	drums := map[string]bool{"drums": true}
	for i := range s.Kits {
		drums[s.Kits[i].Name] = true
	}
	if !drums["handperc"] && !scoreHasSampler(s, "handperc") {
		drums["handperc"] = true
		for i := range s.Instruments {
			if s.Instruments[i].Name == "handperc" {
				drums["handperc"] = false
				break
			}
		}
	}
	var media *placementMedia
	var conflicts []bool
	if len(s.Patterns) > 0 {
		conflicts = placementOverlaps(a.Placements)
	}
	for i, p := range a.Placements {
		fields(p.Name, p.Params, p.AtTick, p.LengthTicks, true, p.Position)
		if p.AtTick < 0 || p.LengthTicks <= 0 || p.AtTick > 1<<53-1-p.LengthTicks {
			add("CICADA-ARRANGEMENT", "placement time is out of range", p.Position)
		}
		track := tracks[p.Track]
		if track == nil {
			add("CICADA-REFERENCE", "unknown placement track "+p.Track, p.Position)
			continue
		}
		if track.Kind != "audio" {
			for _, name := range []string{"gain", "offset"} {
				if f, ok := findParam(p.Params, name); ok {
					add("CICADA-ARRANGEMENT", "gain and offset need an audio placement", f.Position)
				}
			}
		}
		if track.Kind == "audio" {
			if media == nil {
				media = indexPlacementMedia(assets, clips)
			}
			gain, offset, issues := media.placementAudio(p.Params, p.Content)
			for _, issue := range issues {
				add(issue.Code, issue.Message, issue.Position)
			}
			if len(issues) == 0 && (!sameOptional(gain, p.GainDB) || offset != p.OffsetFrames) {
				add("CICADA-ARRANGEMENT", "source and typed placement gain or offset differ", p.Position)
			}
			if _, ok := findParam(p.Params, "phase"); ok {
				add("CICADA-ARRANGEMENT", "phase requires a pattern placement", p.Position)
			}
			if media.clips[p.Content] == nil {
				add("CICADA-REFERENCE", "unknown placement clip "+p.Content, p.Position)
			}
			continue
		}
		pattern := patterns[p.Content]
		if pattern == nil {
			add("CICADA-REFERENCE", "unknown placement pattern "+p.Content, p.Position)
			continue
		}
		isDrum := drums[track.Kind]
		if isDrum != (pattern.Kind == "drums") || track.Kind != "acid" && !isDrum && pattern.Kind == "acid" {
			add("CICADA-ARRANGEMENT", "placement pattern kind differs from track", p.Position)
		}
		if p.AtTick%seq.TicksPerStep != 0 {
			add("CICADA-ARRANGEMENT", "step pattern placement must start on a step", p.Position)
		}
		if conflicts != nil && conflicts[i] {
			add("CICADA-UNSUPPORTED", "overlapping step patterns on track "+p.Track, p.Position)
		}
	}
	for _, m := range a.Markers {
		fields(m.Name, m.Params, m.AtTick, 0, false, m.Position)
	}
	var end int64
	for _, p := range a.Placements {
		end = max(end, p.AtTick+p.LengthTicks)
	}
	previous := int64(-1)
	if len(a.Tempos) > 65535 {
		add("CICADA-LIMIT", "arrangement supports at most 65535 tempo steps", a.Position)
	}
	for _, tempo := range a.Tempos {
		at, err := MusicalTicks(meterMap, tempo.At, true)
		bar, offset := meterMap.BarAt(at)
		if err != nil || at <= previous || at >= end || offset != 0 || bar > 1<<20 {
			add("CICADA-POSITION", "tempo steps must increase at bar starts within the arrangement", tempo.Position)
		}
		previous = at
		value, err := strconv.ParseFloat(tempo.Value, 64)
		if err != nil || math.IsNaN(value) || value < 20 || value > 300 {
			add("CICADA-UNIT", "tempo must be a number from 20 to 300 BPM", tempo.Position)
		}
	}
	return ds
}

// SetPlacementField changes one authored time literal and retains every other
// byte, including comments and whitespace. It checks syntax only; callers
// validate the result against the whole project.
func SetPlacementField(meterMap seq.MeterMap, source []byte, name, field, value string) ([]byte, error) {
	if field != "at" && field != "length" {
		return nil, fmt.Errorf("unknown placement field %q", field)
	}
	if _, err := MusicalTicks(meterMap, value, field == "at"); err != nil {
		return nil, err
	}
	start, end, err := placementFieldBounds(source, name, field)
	if err != nil {
		return nil, err
	}
	result := make([]byte, 0, len(source)+len(value)-(end-start))
	result = append(result, source[:start]...)
	result = append(result, value...)
	result = append(result, source[end:]...)
	// Check syntax only. References and edition rules depend on the
	// whole project (peer files, manifest), so the host's project-aware
	// compile validates the candidate.
	tree, _, err := ParseSyntaxTree(result)
	if tree != nil {
		tree.Release()
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Release the old tree before checking the new bytes. Use raw child indices
// because looking up each named child scans all of its preceding siblings.
func placementFieldBounds(source []byte, name, field string) (int, int, error) {
	tree, w, err := ParseSyntaxTree(source)
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		return 0, 0, err
	}
	root := tree.RootNode()
	for i := range root.ChildCount() {
		a := root.Child(i)
		if w.Type(a) != "arrange_decl" {
			continue
		}
		for j := range a.ChildCount() {
			p := a.Child(j)
			if w.Type(p) != "place_decl" || w.Text(w.Field(p, "name")) != name {
				continue
			}
			for k := range p.ChildCount() {
				f := p.Child(k)
				if w.Type(f) != "param_decl" || w.Text(w.Field(f, "name")) != field {
					continue
				}
				v := w.Field(f, "value")
				return int(v.StartByte()), int(v.EndByte()), nil
			}
		}
	}
	return 0, 0, fmt.Errorf("placement %q has no %s field", name, field)
}
