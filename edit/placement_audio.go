package edit

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// SetPlacementAudio sets the gain and the start offset of a placement of an
// audio clip. The gain adds to the clip's gain, and the sum stays within -60
// to +24 dB. The offset is the number of source frames the placement skips at
// the start of playback; for a reversed clip that is the end of the region,
// because reverse is applied first. It is at most one frame less than the
// region, and it is 0 or at least the clip's fade-in. A field that is omitted
// keeps the score's value, and a value of 0 removes the field from the score.
// A placement of a pattern is refused.
//
// Example: {"kind":"setplacementaudio","entity":"placement:take","gaindb":-3,"offset":480}
type SetPlacementAudio struct {
	Entity EntityID `json:"entity" cicada:"required"`       // the placement, as placement:<name>
	GainDB *float64 `json:"gaindb,omitempty" unit:"dB"`     // -60 to +24, added to the clip's gain; 0 removes the field
	Offset *int64   `json:"offset,omitempty" unit:"frames"` // source frames skipped at the start of playback (the end of the region for a reversed clip); 0 removes the field
}

func (SetPlacementAudio) Kind() string { return "setplacementaudio" }

func init() {
	Register("setplacementaudio", func() Intent { return &SetPlacementAudio{} })
	Handle("setplacementaudio", editPlacementAudio)
}

func editPlacementAudio(ctx *Context, intent Intent) error {
	in := intent.(*SetPlacementAudio)
	if in.Entity.Kind() != KindPlacement {
		return entityError(fmt.Errorf("placement audio needs a placement entity, got %q", in.Entity))
	}
	if _, err := ParseEntityID(string(in.Entity)); err != nil {
		return entityError(err)
	}
	if in.GainDB == nil && in.Offset == nil {
		return refuse("invalid_value", "", "give gaindb, offset or both")
	}
	if in.GainDB != nil && (math.IsNaN(*in.GainDB) || math.IsInf(*in.GainDB, 0) || *in.GainDB < -60 || *in.GainDB > 24) {
		return refuse("value_out_of_range", "gaindb", "placement gain %g dB is not in -60 to +24 dB", *in.GainDB)
	}
	source, file, err := arrangementFile(ctx)
	if err != nil {
		return err
	}
	score, _, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	var placement *notation.Placement
	for i := range score.Arrange.Placements {
		if score.Arrange.Placements[i].Name == in.Entity.Name() {
			placement = &score.Arrange.Placements[i]
		}
	}
	if placement == nil {
		return entityError(fmt.Errorf("unknown placement %q", in.Entity.Name()))
	}
	var clip *notation.Clip
	for i := range score.Clips {
		if score.Clips[i].Name == placement.Content {
			clip = &score.Clips[i]
		}
	}
	if clip == nil {
		return refuse("not_audio_placement", "entity", "%s plays the pattern %s; gain and offset need a placement of an audio clip", in.Entity, placement.Content)
	}
	region := clip.PlaybackFrames()
	if in.GainDB != nil && *in.GainDB != 0 && (clip.GainDB+*in.GainDB < -60 || clip.GainDB+*in.GainDB > 24) {
		return refuse("value_out_of_range", "gaindb", "clip gain %g dB plus placement gain %g dB is not in -60 to +24 dB", clip.GainDB, *in.GainDB)
	}
	if in.Offset != nil {
		switch off := *in.Offset; {
		case off < 0 || off >= region:
			return refuse("value_out_of_range", "offset", "offset %d frames is not in 0 to %d, one frame less than the %d-frame region of clip %s", off, region-1, region, clip.Name)
		case off > 0 && off < clip.FadeInFrames:
			return refuse("offset_in_fade_in", "offset", "offset %d frames is inside the %d-frame fade-in of clip %s; use 0 or at least %d frames", off, clip.FadeInFrames, clip.Name, clip.FadeInFrames)
		}
	}
	decl, _, walker, err := placementDecl(source, placement.Name)
	if err != nil {
		return err
	}
	var fields []placementParam
	if in.GainDB != nil {
		fields = append(fields, placementParam{"gain", strconv.FormatFloat(*in.GainDB, 'f', -1, 64) + "dB", *in.GainDB == 0})
	}
	if in.Offset != nil {
		fields = append(fields, placementParam{"offset", strconv.FormatInt(*in.Offset, 10) + "frames", *in.Offset == 0})
	}
	spans := placementParamSpans(source, file, decl, walker, fields)
	updated, err := PatchSpans(source, file, spans)
	if err != nil {
		return err
	}
	ctx.Source = stageProjectSource(ctx, file, source, updated)
	ctx.SetLabel("Placement audio set · " + placement.Name)
	return nil
}

// placementParam is one param_decl to write: a value, or its removal.
type placementParam struct {
	name, value string
	remove      bool
}

// placementParamSpans returns the edits that write fields into a placement
// declaration, in the source's own offsets. A field that exists has its value
// replaced, or is cut out with the space before it; a missing one is added after
// the last field, on a new line when the declaration spreads over lines.
func placementParamSpans(source []byte, file string, decl *gts.Node, walker *walk.Walker, fields []placementParam) []Span {
	var spans []Span
	var last *gts.Node
	existing := map[string]bool{}
	for k := 0; k < decl.NamedChildCount(); k++ {
		param := decl.NamedChild(k)
		if walker.Type(param) != "param_decl" {
			continue
		}
		last = param
		name := walker.Text(walker.Field(param, "name"))
		for _, f := range fields {
			if f.name != name {
				continue
			}
			existing[name] = true
			if f.remove {
				start := int(param.StartByte())
				for start > 0 && bytes.IndexByte([]byte(" \t\r\n"), source[start-1]) >= 0 {
					start--
				}
				spans = append(spans, Span{start, int(param.EndByte()), "", file})
			} else {
				value := walker.Field(param, "value")
				spans = append(spans, Span{int(value.StartByte()), int(value.EndByte()), f.value, file})
			}
		}
	}
	if last == nil {
		return spans
	}
	var add []byte
	lineStart := bytes.LastIndexByte(source[:last.StartByte()], '\n') + 1
	own := len(bytes.TrimSpace(source[lineStart:last.StartByte()])) == 0 && lineStart > int(decl.StartByte())
	sep := " "
	if own {
		sep = Newline(source) + lineIndent(source, int(last.StartByte()))
	}
	for _, f := range fields {
		if !existing[f.name] && !f.remove {
			add = append(add, (sep + f.name + " = " + f.value)...)
		}
	}
	if len(add) > 0 {
		at := int(last.EndByte())
		spans = append(spans, Span{at, at, string(add), file})
	}
	return spans
}

// splitAudioPlacement cuts a placement of an audio clip in two at a tick. The
// right half starts that many source frames further into the region, so the
// halves play on from one another: its offset is the left half's offset plus
// the frames the left half plays, which the score's tempo map and the asset's
// sample rate give with the rounding the engine uses for a placement start.
// The right half keeps the gain. The split is continuous to within one source
// frame; it is not bit-identical to the unsplit placement, so no render
// comparison guards it.
func splitAudioPlacement(ctx *Context, plan *Plan, placement Placement, in *SplitClip, source []byte, file string) ([]byte, string, error) {
	atTick := in.AtTick
	if atTick <= placement.AtTick || atTick >= placement.AtTick+placement.LengthTicks {
		return nil, "", &RefusalError{Intent: "SplitClip", Cause: "split point is outside the placement"}
	}
	score, _, err := ctx.ParseProject()
	if err != nil {
		return nil, "", err
	}
	index := indexWarps(score, true)
	primary, err := index.lookup(placement.ID)
	if err != nil {
		return nil, "", err
	}
	group := []*notation.Placement{primary.Placement}
	if in.Linked {
		members, err := ResolveWarpMembers(score, EntityID("clip:"+primary.Clip.Name), nil)
		if err != nil {
			return nil, "", err
		}
		clips := make([]string, len(members))
		for i, m := range members {
			clips[i] = m.Clip.Name
		}
		group, err = warp.AlignedPlacements(clips, placement.ID, score.Arrange.Placements, func(p *notation.Placement) (string, string, int64, int64) {
			return p.Name, p.Content, p.AtTick, p.OffsetFrames
		})
		if err != nil {
			return nil, "", refuse("invalid_value", "linked", "%s", err)
		}
	}
	// Group admission guarantees the same rate, start and offset. Compute
	// the cut once, then patch every declaration in one parsed arrange block.
	rate := index.rates[primary.Clip.Asset]
	if rate == 0 {
		return nil, "", fmt.Errorf("cannot find the sample rate of %s for splitting %s", primary.Clip.Asset, placement.ID)
	}
	meter := ctx.MeterMap()
	from, err := timelineSample(plan, meter, rate, placement.AtTick)
	if err != nil {
		return nil, "", err
	}
	decl, arrange, walker, err := placementDecl(source, placement.ID)
	if err != nil {
		return nil, "", err
	}
	decls := map[string]*gts.Node{placement.ID: decl}
	if in.Linked {
		for i := range arrange.ChildCount() {
			node := arrange.Child(i)
			if walker.Type(node) == "place_decl" {
				decls[walker.Text(walker.Field(node, "name"))] = node
			}
		}
	}
	// A transient proposal cuts the same left-hand placement from right
	// to left. Each cut changes only its length and inserts one right-hand
	// copy. Work against a single tree, then append the copies in time order.
	// Stop at any other operation, placement, link mode or cut direction.
	type pieces struct {
		length, insert Span
		copies         []string
		nextName       int
	}
	parts := make([]pieces, len(group))
	created := make(map[string]string, len(group))
	reserved := make(map[string]bool, len(group))
	addedNames := make(splitNameIndex)
	nl := Newline(source)
	var label string
	var previousTick int64
	for {
		if atTick <= placement.AtTick {
			return nil, "", &RefusalError{Intent: "SplitClip", Cause: "split point is outside the placement"}
		}
		cut, err := timelineSample(plan, meter, rate, atTick)
		if err != nil {
			return nil, "", err
		}
		offset := primary.Placement.OffsetFrames + (cut - from)
		for i, p := range group {
			if atTick >= p.AtTick+p.LengthTicks {
				return nil, "", refuse("clip_boundary", "attick", "split point is outside placement %s", p.Name)
			}
			if decls[p.Name] == nil {
				return nil, "", fmt.Errorf("placement %s is not in the arrange block", p.Name)
			}
			name, nextName := boundedNameFrom(p.Name, parts[i].nextName, func(n string) bool {
				return reserved[n] || plan.Names[n] || bytes.Contains(source, []byte(n)) || addedNames.contains(n)
			})
			// Only the declaration's right edge moves on the next cut.
			left := *p
			if previousTick != 0 {
				left.LengthTicks = previousTick - p.AtTick
			}
			changes, err := splitAudioSpans(source, file, nl, walker, decls[p.Name], &left, index.clips[p.Content], name, meter, atTick, offset)
			if err != nil {
				return nil, "", err
			}
			reserved[name] = true
			created[p.Name] = name
			parts[i].nextName = nextName
			parts[i].length, parts[i].insert = changes[0], changes[1]
			parts[i].copies = append(parts[i].copies, changes[1].Text)
		}
		if in.Linked {
			label = fmt.Sprintf("Split %d phase-locked placements at %s", len(group), FormatPosition(meter, atTick))
		} else {
			label = fmt.Sprintf("Clip %s split at %s", placement.ID, FormatPosition(meter, atTick))
		}
		label += fmt.Sprintf(" (the asset is %d Hz; the split is exact only when the render rate is the same)", rate)
		next := ctx.running + len(ctx.priorLabels) + 1
		if next >= len(ctx.Envelope.Intents) {
			break
		}
		follow, ok := ctx.Envelope.Intents[next].(*SplitClip)
		if !ok || follow.Entity != in.Entity || follow.Linked != in.Linked || follow.AtTick >= atTick {
			break
		}
		// Subsequent cuts must reject a name even if it's a substring
		// of an identifier inserted by a previous cut.
		for _, p := range group {
			addedNames.add(created[p.Name])
		}
		ctx.priorLabels = append(ctx.priorLabels, label)
		previousTick, atTick = atTick, follow.AtTick
	}
	spans := make([]Span, 0, len(group)*2)
	for _, part := range parts {
		slices.Reverse(part.copies)
		part.insert.Text = strings.Join(part.copies, "")
		spans = append(spans, part.length, part.insert)
	}
	updated, err := PatchSpans(source, file, spans)
	if err != nil {
		return nil, "", err
	}
	if in.Linked {
		ctx.Respond("split_placements", created)
	}
	return updated, label, nil
}

// A generated placement is the original base (possibly shortened) and
// a decimal suffix. The source check already covers every substring in
// the base. A new collision must therefore end in a prefix of the suffix:
// "room-20" also reserves "om-2". Index those endings once per cut instead
// of rescanning all the previous names for every microphone.
type splitNameIndex map[string][]string

func (idx splitNameIndex) add(name string) {
	start := strings.LastIndexByte(name, '-') + 1
	for end := start + 1; end <= len(name); end++ {
		key := name[start:end]
		idx[key] = append(idx[key], name[:end])
	}
}

func (idx splitNameIndex) contains(name string) bool {
	for _, prefix := range idx[name[strings.LastIndexByte(name, '-')+1:]] {
		if strings.HasSuffix(prefix, name) {
			return true
		}
	}
	return false
}

func splitAudioSpans(source []byte, file, nl string, walker *walk.Walker, decl *gts.Node, placement *notation.Placement, clip *notation.Clip, name string, meter seq.MeterMap, atTick, offset int64) ([]Span, error) {
	duration := clip.PlaybackFrames()
	if offset >= duration {
		return nil, refuse("clip_boundary", "attick", "%s crosses %s after the audio of %s ends. Trim its placement to the recording before splitting", placement.Name, FormatPosition(meter, atTick), clip.Name)
	}
	if offset > 0 && offset < clip.FadeInFrames {
		return nil, refuse("clip_boundary", "attick", "the split at %s lands inside the fade-in of %s", FormatPosition(meter, atTick), clip.Name)
	}
	if offset > warp.LastCut(duration, clip.FadeOutFrames) {
		return nil, refuse("clip_boundary", "attick", "the split at %s would restart the fade-out of %s. Choose a tick at or before the fade-out starts", FormatPosition(meter, atTick), clip.Name)
	}
	start := int(decl.StartByte())
	// The right half is a copy of the declaration with its own name, start,
	// length and offset.
	var rel []Span
	id := walker.Field(decl, "name")
	rel = append(rel, Span{int(id.StartByte()) - start, int(id.EndByte()) - start, name, ""})
	var lengthSpan *Span
	for k := 0; k < decl.NamedChildCount(); k++ {
		param := decl.NamedChild(k)
		if walker.Type(param) != "param_decl" {
			continue
		}
		value := walker.Field(param, "value")
		switch walker.Text(walker.Field(param, "name")) {
		case "at":
			rel = append(rel, Span{int(value.StartByte()) - start, int(value.EndByte()) - start, FormatPosition(meter, atTick), ""})
		case "length":
			rel = append(rel, Span{int(value.StartByte()) - start, int(value.EndByte()) - start, FormatLength(meter, atTick, placement.AtTick+placement.LengthTicks-atTick), ""})
			lengthSpan = &Span{int(value.StartByte()), int(value.EndByte()), FormatLength(meter, placement.AtTick, atTick-placement.AtTick), file}
		}
	}
	if lengthSpan == nil {
		return nil, fmt.Errorf("placement %q has no length field", placement.Name)
	}
	for _, s := range placementParamSpans(source, "", decl, walker, []placementParam{{"offset", strconv.FormatInt(offset, 10) + "frames", false}}) {
		rel = append(rel, Span{s.Start - start, s.End - start, s.Text, ""})
	}
	copyText, err := PatchSpans(source[start:decl.EndByte()], "", rel)
	if err != nil {
		return nil, err
	}
	at := int(decl.EndByte())
	return []Span{*lengthSpan, {at, at, nl + lineIndent(source, start) + string(copyText), file}}, nil
}
