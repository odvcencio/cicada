package edit

import (
	"bytes"
	"fmt"
	"strconv"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/notation"
)

// WarpClip replaces a clip's timing map in one edit. Give a source:target pair
// for each marker and the exclusive end, relative to the trimmed, optionally
// reversed region. Frame zero is implicit. Keep each coordinate increasing
// up to 1073741824 playback frames. A clip target changes all uses. A placement
// target copies the clip settings and changes only that placement. Both clips
// read the same audio file. Use off to reset.
//
// Example: {"kind":"warpclip","entity":"clip:loop","map":"4800:6000"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"1180:1200,4800:4800"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"off"}
// Example: {"kind":"warpclip","entity":"placement:take","map":"4800:6000"}
type WarpClip struct {
	Entity EntityID `json:"entity" cicada:"required"` // clip:<name> for all uses or placement:<id> for an independent copy
	Map    string   `json:"map" cicada:"required"`    // comma-separated source:target frame pairs ending with region length:output length, or off
}

func (WarpClip) Kind() string { return "warpclip" }
func init() {
	Register("warpclip", func() Intent { return &WarpClip{} })
	Handle("warpclip", func(ctx *Context, in Intent) error { return editWarpClip(ctx, in.(*WarpClip)) })
}

func editWarpClip(ctx *Context, in *WarpClip) error {
	if _, err := ParseEntityID(string(in.Entity)); err != nil {
		return entityError(err)
	}
	if in.Entity.Kind() != KindClip && in.Entity.Kind() != KindPlacement {
		return refuse("invalid_value", "entity", "warpclip needs a clip or audio placement entity")
	}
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
	name := in.Entity.Name()
	local := in.Entity.Kind() == KindPlacement
	if local {
		place, err := resolvePlacement(ctx, in.Entity)
		if err != nil {
			return refuse("invalid_value", "entity", "%s", err)
		}
		name = place.Content
	}
	var clip *notation.Clip
	for i := range score.Clips {
		if score.Clips[i].Name == name {
			clip = &score.Clips[i]
			break
		}
	}
	if clip == nil {
		if local {
			return refuse("invalid_value", "entity", "placement %s does not play an audio clip", in.Entity.Name())
		}
		return refuse("invalid_value", "entity", "unknown clip %q", name)
	}
	if in.Map == "" {
		return refuse("invalid_value", "map", "give source:target frames or off")
	}
	text := in.Map
	if text == "off" {
		text = ""
	}
	m, err := warp.Parse(text, clip.EndFrame-clip.StartFrame)
	if err != nil {
		return refuse("invalid_value", "map", "%s", err)
	}
	if max(clip.FadeInFrames, clip.FadeOutFrames) > m.Duration() {
		return refuse("invalid_value", "map", "shorten the clip fades before reducing its duration")
	}
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			if p.Content == clip.Name && (!local || p.Name == in.Entity.Name()) && p.OffsetFrames >= m.Duration() {
				return refuse("invalid_value", "map", "the offset of placement %s reaches past the new end", p.Name)
			}
		}
	}
	file := clip.Position.File
	if file == "" {
		file = ctx.Options.Path
	}
	source, ok := ctx.FileSource(file)
	if !ok {
		return refuse("invalid_value", "entity", "clip %s is outside the editable project", clip.Name)
	}
	node, w, err := declaration(source, []string{"clip_decl"}, clip.Name)
	if err != nil {
		return err
	}
	at := int(node.StartByte()) + bytes.IndexByte(source[node.StartByte():node.EndByte()], '{') + 1
	change := Span{at, at, " warp = " + strconv.Quote(m.String()) + " ", file}
	found := false
	for i := 0; i < node.NamedChildCount(); i++ {
		p := node.NamedChild(i)
		if w.Type(p) != "param_decl" || w.Text(w.Field(p, "name")) != "warp" {
			continue
		}
		found = true
		if text == "" {
			change = Span{int(p.StartByte()), int(p.EndByte()), "", file}
		} else {
			v := w.Field(p, "value")
			change = Span{int(v.StartByte()), int(v.EndByte()), strconv.Quote(m.String()), file}
		}
		break
	}
	if !found && text == "" {
		return refuse("invalid_value", "map", "clip %s has no warp to reset", clip.Name)
	}
	if local {
		plan, err := ctx.CurrentPlan()
		if err != nil {
			return err
		}
		before, owner, err := arrangementFile(ctx)
		if err != nil {
			return err
		}
		// Copy declaration text so fades, reverse, gain and user comments
		// survive, even when clip and placement have different owners.
		fresh := freePlacementName(plan, before, clip.Name)
		id := w.Field(node, "name")
		start := int(node.StartByte())
		change.Start -= start
		change.End -= start
		rename := Span{int(id.StartByte()) - start, int(id.EndByte()) - start, fresh, file}
		clone, err := PatchSpans(source[start:node.EndByte()], file, []Span{rename, change})
		if err != nil {
			return err
		}
		op := arrangementOp{action: "update", name: in.Entity.Name(), settings: &PlacementSettings{Content: fresh}}
		updated, err := arrangementSource(ctx.MeterMap(), before, owner, op)
		if err != nil {
			return err
		}
		ctx.Source = stageProjectSource(ctx, owner, before, appendPatternCopy(updated, string(clone)))
		ctx.Respond("clip", fresh)
		ctx.SetLabel(fmt.Sprintf("Warp %s only · %s · %d frames", in.Entity.Name(), fresh, m.Duration()))
		return nil
	}
	next, err := ReplaceSpan(source, file, change)
	if err != nil {
		return err
	}
	ctx.Source = stageProjectSource(ctx, file, source, next)
	ctx.SetLabel(fmt.Sprintf("Warp %s · %d frames", clip.Name, m.Duration()))
	return nil
}
