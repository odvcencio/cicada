package edit

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/notation"
)

// WarpClip replaces a clip's timing map in one edit. Give a source:target pair
// for each marker and the exclusive end, relative to the trimmed, optionally
// reversed region. Frame zero is implicit. Keep each coordinate increasing
// up to 1073741824 playback frames. A clip target changes all uses. A placement
// target copies the clip settings and changes only that placement. Both clips
// read the same audio file. List other names of the same kind in link
// to share timing and phase. The target guides the group. Editing any
// member updates the shared map. Use unlink to keep the map on each clip
// with independent timing, or off to reset the entire group.
//
// Example: {"kind":"warpclip","entity":"clip:loop","map":"4800:6000"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"1180:1200,4800:4800"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"off"}
// Example: {"kind":"warpclip","entity":"placement:take","map":"4800:6000"}
// Example: {"kind":"warpclip","entity":"clip:close","link":["room"],"map":"4800:6000"}
// Example: {"kind":"warpclip","entity":"clip:close","map":"unlink"}
type WarpClip struct {
	Entity EntityID `json:"entity" cicada:"required"` // clip:<name> for all uses or placement:<id> for an independent copy
	Map    string   `json:"map" cicada:"required"`    // comma-separated source:target frame pairs ending with region length:output length, off or unlink
	Link   []string `json:"link,omitempty"`           // other clip names, or aligned placement IDs for independent copies
}

func (WarpClip) Kind() string { return "warpclip" }
func init() {
	Register("warpclip", func() Intent { return &WarpClip{} })
	Handle("warpclip", func(ctx *Context, in Intent) error { return editWarpClip(ctx, in.(*WarpClip)) })
}

func editWarpClip(ctx *Context, in *WarpClip) error {
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return fmt.Errorf("score must validate before warping audio")
	}
	members, err := ResolveWarpMembers(score, in.Entity, in.Link)
	if err != nil {
		return err
	}
	primary := members[0].Clip
	text := in.Map
	switch text {
	case "":
		return refuse("invalid_value", "map", "give source:target frames, off or unlink")
	case "off":
		if len(in.Link) > 0 {
			return refuse("invalid_value", "link", "choose a map to link recordings")
		}
		if primary.Warp == "" {
			return refuse("invalid_value", "map", "clip %s has no warp to reset", primary.Name)
		}
		text = ""
	case "unlink":
		if len(in.Link) > 0 || primary.WarpGuide == "" {
			return refuse("invalid_value", "map", "unlink needs a saved warp group")
		}
		text = primary.Warp
	}
	m, err := warp.Parse(text, primary.EndFrame-primary.StartFrame)
	if err != nil {
		return refuse("invalid_value", "map", "%s", err)
	}
	if text != "" {
		text = m.String()
	}
	affected := make(map[string]bool, len(members))
	for _, v := range members {
		if max(v.Clip.FadeInFrames, v.Clip.FadeOutFrames) > m.Duration() {
			return refuse("invalid_value", "map", "shorten the fades on clip %s before reducing its duration", v.Clip.Name)
		}
		affected[v.Clip.Name] = true
	}
	local := in.Entity.Kind() == KindPlacement
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			if affected[p.Content] && (!local || p.Name == in.Entity.Name() || slices.Contains(in.Link, p.Name)) && p.OffsetFrames >= m.Duration() {
				return refuse("invalid_value", "map", "the offset of placement %s reaches past the new end", p.Name)
			}
		}
	}
	linked := len(members) > 1 && in.Map != "off" && in.Map != "unlink"
	names, err := writeWarpMembers(ctx, score, members, text, linked)
	if err != nil {
		return err
	}
	if len(names) > 1 {
		ctx.Respond("clips", names)
		if linked {
			ctx.Respond("warp_guide", names[0])
		}
	}
	label := fmt.Sprintf("Warp %s · %d frames", primary.Name, m.Duration())
	switch {
	case in.Map == "unlink":
		label = fmt.Sprintf("Unlink %d clips · independent alignment", len(names))
	case in.Map == "off" && len(names) > 1:
		label = fmt.Sprintf("Reset timing on %d clips", len(names))
	case linked:
		label = fmt.Sprintf("Warp %d clips together · %s guides · %d frames", len(names), names[0], m.Duration())
	case local:
		label = fmt.Sprintf("Warp %s only · %s · %d frames", in.Entity.Name(), names[0], m.Duration())
	}
	if local {
		ctx.Respond("clip", names[0])
	}
	ctx.SetLabel(label)
	return nil
}

// Parse each owning file once, even for a 64-track edit. Collect every
// change before staging the first file. No intermediate score can have a
// half-linked group or an arrangement that names a missing private copy.
type warpOwner struct {
	file          string
	source        []byte
	walker        *walk.Walker
	clips, places map[string]*gts.Node
	changes       []Span
}

func writeWarpMembers(ctx *Context, score *notation.Score, members []WarpMember, text string, linked bool) ([]string, error) {
	files := map[string]*warpOwner{}
	var owners []*warpOwner
	load := func(file string) (*warpOwner, error) {
		if file == "" {
			file = ctx.Options.Path
		}
		if f := files[file]; f != nil {
			return f, nil
		}
		source, ok := ctx.FileSource(file)
		if !ok {
			return nil, refuse("invalid_value", "entity", "%s is outside the editable project", file)
		}
		root, w, err := notation.ParseTree(source)
		if err != nil {
			return nil, err
		}
		f := &warpOwner{file: file, source: source, walker: w, clips: map[string]*gts.Node{}, places: map[string]*gts.Node{}}
		for i := 0; i < root.NamedChildCount(); i++ {
			n := root.NamedChild(i)
			switch w.Type(n) {
			case "clip_decl":
				f.clips[w.Text(w.Field(n, "name"))] = n
			case "arrange_decl":
				for j := 0; j < n.NamedChildCount(); j++ {
					child := n.NamedChild(j)
					if w.Type(child) == "place_decl" {
						f.places[w.Text(w.Field(child, "name"))] = child
					}
				}
			}
		}
		files[file] = f
		owners = append(owners, f)
		return f, nil
	}
	var timeline *warpOwner
	names := make([]string, len(members))
	if members[0].Placement != nil {
		plan, err := ctx.CurrentPlan()
		if err != nil {
			return nil, err
		}
		timeline, err = load(score.Arrange.Position.File)
		if err != nil {
			return nil, err
		}
		reserved := timeline.source[:len(timeline.source):len(timeline.source)]
		for i, v := range members {
			names[i] = freePlacementName(plan, reserved, v.Clip.Name)
			reserved = append(reserved, "\n"+names[i]...)
		}
	} else {
		for i, v := range members {
			names[i] = v.Clip.Name
		}
	}
	var clones []string
	for i, v := range members {
		guide, warpMap := "", text
		if linked {
			guide = names[0]
			if i != 0 {
				if v.Clip.WarpGuide == guide {
					continue
				}
				warpMap = ""
			}
		}
		owner, err := load(v.Clip.Position.File)
		if err != nil {
			return nil, err
		}
		node := owner.clips[v.Clip.Name]
		if node == nil {
			return nil, fmt.Errorf("unknown clip declaration %s", v.Clip.Name)
		}
		spans := owner.warpFields(node, warpMap, guide)
		if timeline == nil {
			owner.changes = append(owner.changes, spans...)
			continue
		}
		name := owner.walker.Field(node, "name")
		spans = append(spans, Span{int(name.StartByte()), int(name.EndByte()), names[i], owner.file})
		start := int(node.StartByte())
		for k := range spans {
			spans[k].Start -= start
			spans[k].End -= start
		}
		clone, err := PatchSpans(owner.source[start:node.EndByte()], owner.file, spans)
		if err != nil {
			return nil, err
		}
		clones = append(clones, string(clone))
		place := timeline.places[v.Placement.Name]
		if place == nil {
			return nil, fmt.Errorf("unknown placement declaration %s", v.Placement.Name)
		}
		change, err := placementFieldSpans(place, timeline.walker, &PlacementSettings{Content: names[i]}, 0, timeline.file)
		if err != nil {
			return nil, err
		}
		timeline.changes = append(timeline.changes, change...)
	}
	for _, owner := range owners {
		if len(owner.changes) == 0 {
			continue
		}
		after, err := PatchSpans(owner.source, owner.file, owner.changes)
		if err != nil {
			return nil, err
		}
		if owner == timeline {
			after = appendPatternCopy(after, strings.Join(clones, "\n\n"))
		}
		ctx.Source = stageProjectSource(ctx, owner.file, owner.source, after)
	}
	return names, nil
}

// Keep the spelling and comments of every other field. Insert adjacent
// new fields together so they share a single source offset.
func (f *warpOwner) warpFields(node *gts.Node, warpMap, guide string) []Span {
	var spans []Span
	w := f.walker
	for i := 0; i < node.NamedChildCount(); i++ {
		p := node.NamedChild(i)
		if w.Type(p) != "param_decl" {
			continue
		}
		var value *string
		switch w.Text(w.Field(p, "name")) {
		case "warp":
			value = &warpMap
		case "warp_guide":
			value = &guide
		default:
			continue
		}
		if *value == "" {
			spans = append(spans, Span{int(p.StartByte()), int(p.EndByte()), "", f.file})
			continue
		}
		v := w.Field(p, "value")
		if quoted := strconv.Quote(*value); w.Text(v) != quoted {
			spans = append(spans, Span{int(v.StartByte()), int(v.EndByte()), quoted, f.file})
		}
		*value = ""
	}
	extra := ""
	if warpMap != "" {
		extra += " warp = " + strconv.Quote(warpMap)
	}
	if guide != "" {
		extra += " warp_guide = " + strconv.Quote(guide)
	}
	if extra != "" {
		at := int(node.StartByte()) + bytes.IndexByte(f.source[node.StartByte():node.EndByte()], '{') + 1
		for i, span := range spans {
			if span.Start == at && span.Text == "" {
				spans[i].Text = extra + " "
				return spans
			}
		}
		spans = append(spans, Span{at, at, extra + " ", f.file})
	}
	return spans
}
