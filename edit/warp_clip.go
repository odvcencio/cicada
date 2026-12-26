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
// reversed region. Frame zero is implicit. Each interval can last 0.5 to 2
// times its original duration. All placements share the change. Use off to reset.
//
// Example: {"kind":"warpclip","entity":"clip:loop","map":"4800:6000"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"1180:1200,4800:4800"}
// Example: {"kind":"warpclip","entity":"clip:loop","map":"off"}
type WarpClip struct {
	Entity EntityID `json:"entity" cicada:"required"` // clip:<name>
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
	if in.Entity.Kind() != KindClip {
		return refuse("invalid_value", "entity", "warpclip needs a clip entity")
	}
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	score, ds := ctx.Parse()
	if score == nil || hasErrors(ds) {
		return fmt.Errorf("score must validate before warping audio")
	}
	var clip *notation.Clip
	for i := range score.Clips {
		if score.Clips[i].Name == in.Entity.Name() {
			clip = &score.Clips[i]
			break
		}
	}
	if clip == nil {
		return refuse("invalid_value", "entity", "unknown clip %q", in.Entity.Name())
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
			if p.Content == clip.Name && p.OffsetFrames >= m.Duration() {
				return refuse("invalid_value", "map", "the offset of placement %s reaches past the new end", p.Name)
			}
		}
	}
	node, w, err := declaration(ctx.Source, []string{"clip_decl"}, clip.Name)
	if err != nil {
		return err
	}
	at := int(node.StartByte()) + bytes.IndexByte(ctx.Source[node.StartByte():node.EndByte()], '{') + 1
	change := Span{at, at, " warp = " + strconv.Quote(m.String()) + " ", ctx.Options.Path}
	found := false
	for i := 0; i < node.NamedChildCount(); i++ {
		p := node.NamedChild(i)
		if w.Type(p) != "param_decl" || w.Text(w.Field(p, "name")) != "warp" {
			continue
		}
		found = true
		if text == "" {
			change = Span{int(p.StartByte()), int(p.EndByte()), "", ctx.Options.Path}
		} else {
			v := w.Field(p, "value")
			change = Span{int(v.StartByte()), int(v.EndByte()), strconv.Quote(m.String()), ctx.Options.Path}
		}
		break
	}
	if !found && text == "" {
		return refuse("invalid_value", "map", "clip %s has no warp to reset", clip.Name)
	}
	next, err := ReplaceSpan(ctx.Source, ctx.Options.Path, change)
	if err != nil {
		return err
	}
	ctx.Source = next
	ctx.SetLabel(fmt.Sprintf("Warp %s · %d frames", clip.Name, m.Duration()))
	return nil
}
