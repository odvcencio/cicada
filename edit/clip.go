package edit

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/limits"

	"m31labs.dev/cicada/notation"
)

// AddAudioTrack declares a new, empty audio track in an edition-2 score.
//
// Example: {"kind":"addaudiotrack","name":"vocals"}
type AddAudioTrack struct {
	Name string `json:"name" cicada:"required"` // the track's name: lowercase letters, digits, _ and -
}

func (AddAudioTrack) Kind() string { return "addaudiotrack" }

// SetClipSettings sets an audio clip's source region, gain and fades
// together. The region is half-open, [start, end), in source frames. The
// fade shapes and reverse are optional: an omitted one keeps the score's
// value, and a shape is linear, power or smooth.
//
// Example: {"kind":"setclipsettings","entity":"clip:vocal-a","start":480,"end":4800,"gaindb":-2,"fadein":48,"fadeout":96}
type SetClipSettings struct {
	Entity  EntityID `json:"entity" cicada:"required"`            // the clip, as clip:<name>
	Start   int64    `json:"start" unit:"frames"`                 // first source frame
	End     int64    `json:"end" unit:"frames" cicada:"required"` // the frame after the last, at most the asset's frame count
	GainDB  float64  `json:"gaindb" unit:"dB"`                    // −60 to +24
	FadeIn  int64    `json:"fadein" unit:"frames"`                // at most the clip playback length after warping
	FadeOut int64    `json:"fadeout" unit:"frames"`               // at most the clip playback length after warping

	FadeInShape  *string `json:"fadeinshape,omitempty"`  // linear, power or smooth; omitted keeps the score's shape
	FadeOutShape *string `json:"fadeoutshape,omitempty"` // linear, power or smooth; omitted keeps the score's shape
	Reverse      *bool   `json:"reverse,omitempty"`      // play the region backwards; omitted keeps the score's setting
}

func (SetClipSettings) Kind() string { return "setclipsettings" }

// NormalizeClip sets a clip's gain so its region reaches a target level. The
// caller measures: `cicada clip normalize` reads the file and sends the level
// of the clip's region at unity gain, as `cicada asset add` sends a file's
// header. The intent writes gain = target - measured, rounded to 0.01 dB, and
// refuses a gain outside -60 to +24 dB. Fades and reverse do not enter the
// level, and a placement gain adds to the clip's gain afterwards.
//
// Example: {"kind":"normalizeclip","entity":"clip:vocal-a","mode":"truepeak","target":-1,"measured":-7.42}
type NormalizeClip struct {
	Entity   EntityID `json:"entity" cicada:"required"`             // the clip, as clip:<name>
	Mode     string   `json:"mode" cicada:"required"`               // truepeak (a level in dBTP) or lufs (integrated loudness)
	Target   *float64 `json:"target" unit:"dB" cicada:"required"`   // the level to reach, in dBTP or LUFS
	Measured *float64 `json:"measured" unit:"dB" cicada:"required"` // the clip region's level at unity gain, in the mode's unit
}

func (NormalizeClip) Kind() string { return "normalizeclip" }

func init() {
	Register("addaudiotrack", func() Intent { return &AddAudioTrack{} })
	Register("setclipsettings", func() Intent { return &SetClipSettings{} })
	Register("normalizeclip", func() Intent { return &NormalizeClip{} })
	Handle("addaudiotrack", editClip)
	Handle("setclipsettings", func(ctx *Context, intent Intent) error { return editClipSettings(ctx, intent.(*SetClipSettings)) })
	Handle("normalizeclip", func(ctx *Context, intent Intent) error { return editNormalizeClip(ctx, intent.(*NormalizeClip)) })
}

func editClip(ctx *Context, intent Intent) error {
	var updated []byte
	var label string
	var err error
	switch in := intent.(type) {
	case *AddAudioTrack:
		updated, err = newAudioTrackSource(ctx, in.Name)
		label = "Audio track added · " + in.Name
	}
	if err != nil {
		return err
	}
	ctx.Source = updated
	ctx.SetLabel(label)
	return nil
}

func editClipSettings(ctx *Context, in *SetClipSettings) error {
	if in.Entity.Kind() != KindClip {
		return entityError(fmt.Errorf("clip settings need a clip entity, got %q", in.Entity))
	}
	// Keep the writer's validation order for an empty Studio target:
	// invalid settings first, then an unknown clip after parsing the score.
	if in.Entity.Name() != "" {
		if _, e := ParseEntityID(string(in.Entity)); e != nil {
			return entityError(e)
		}
	}
	updated, err := clipSettingsSource(ctx, in.Entity.Name(), in)
	if err != nil {
		return err
	}
	ctx.Source = updated
	ctx.SetLabel("Audio region edited · " + in.Entity.Name())
	return nil
}

func editNormalizeClip(ctx *Context, in *NormalizeClip) error {
	updated, label, err := normalizeClipSource(ctx, in)
	if err != nil {
		return err
	}
	ctx.Source = updated
	ctx.SetLabel(label)
	return nil
}

func newAudioTrackSource(ctx *Context, name string) ([]byte, error) {
	source := ctx.Source
	score, ds := ctx.Parse()
	edition := ctx.Options.Edition
	if edition == 0 && score != nil {
		edition = score.Version
	}
	if edition != 2 || !patternName.MatchString(name) {
		return nil, fmt.Errorf("choose a lowercase audio track name in an edition-2 score")
	}
	if score == nil || hasErrors(ds) {
		return nil, fmt.Errorf("score must validate before adding a track")
	}
	for _, track := range score.Tracks {
		if track.Name == name {
			return nil, fmt.Errorf("track %s already exists", name)
		}
	}
	if len(score.Tracks) >= limits.MaxTracks {
		return nil, fmt.Errorf("a project supports at most %d tracks", limits.MaxTracks)
	}
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, err
	}
	at := len(source)
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if walker.Type(node) == "scene_decl" {
			at = int(node.StartByte())
			break
		}
	}
	newline := "\n"
	if bytes.Contains(source, []byte("\r\n")) {
		newline = "\r\n"
	}
	text := "track " + name + " audio {}" + newline + newline
	if at > 0 && source[at-1] != '\n' {
		text = newline + text
	}
	return ReplaceSpan(source, ctx.Options.Path, Span{at, at, text, ctx.Options.Path})
}

func clipSettingsSource(ctx *Context, id string, settings *SetClipSettings) ([]byte, error) {
	const invalidSettings = "choose a valid source region, fades no longer than the region, and gain −60 to +24 dB"
	source := ctx.Source
	if settings == nil || settings.Start < 0 || settings.End <= settings.Start || settings.FadeIn < 0 || settings.FadeOut < 0 || math.IsNaN(settings.GainDB) || math.IsInf(settings.GainDB, 0) || settings.GainDB < -60 || settings.GainDB > 24 {
		return nil, fmt.Errorf(invalidSettings)
	}
	for _, shape := range []struct {
		field string
		value *string
	}{{"fadeinshape", settings.FadeInShape}, {"fadeoutshape", settings.FadeOutShape}} {
		if shape.value != nil && *shape.value != "linear" && *shape.value != "power" && *shape.value != "smooth" {
			return nil, refuse("invalid_value", shape.field, "%s %q is not linear, power or smooth", shape.field, *shape.value)
		}
	}
	score, ds := ctx.Parse()
	if score == nil || hasErrors(ds) {
		return nil, fmt.Errorf("score must validate before editing audio")
	}
	var original *notation.Clip
	for i := range score.Clips {
		if score.Clips[i].Name == id {
			original = &score.Clips[i]
			break
		}
	}
	if original == nil {
		return nil, fmt.Errorf("unknown clip %s", id)
	}
	if original.Warp != "" && (original.StartFrame != settings.Start || original.EndFrame != settings.End) {
		return nil, refuse("invalid_value", "start", "reset the clip warp before changing its source region")
	}
	duration := settings.End - settings.Start
	if original.Warp != "" {
		duration = original.PlaybackFrames()
	}
	if settings.FadeIn > duration || settings.FadeOut > duration {
		if original.Warp == "" {
			return nil, fmt.Errorf(invalidSettings)
		}
		return nil, fmt.Errorf("choose fades no longer than the playback region")
	}
	for _, asset := range score.Assets {
		if asset.Name == original.Asset && settings.End > asset.Frames {
			return nil, fmt.Errorf("clip end exceeds the source asset")
		}
	}
	node, walker, err := declaration(source, []string{"clip_decl"}, id)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	for _, value := range []struct {
		name      string
		old, next int64
	}{{"start", original.StartFrame, settings.Start}, {"end", original.EndFrame, settings.End}, {"fade_in", original.FadeInFrames, settings.FadeIn}, {"fade_out", original.FadeOutFrames, settings.FadeOut}} {
		if value.old != value.next {
			values[value.name] = strconv.FormatInt(value.next, 10) + "frames"
		}
	}
	if original.GainDB != settings.GainDB {
		values["gain"] = strconv.FormatFloat(settings.GainDB, 'f', -1, 64) + "dB"
	}
	// The score stores a linear shape as the empty string.
	for _, shape := range []struct {
		name      string
		old       string
		requested *string
	}{{"fade_in_shape", original.FadeInShape, settings.FadeInShape}, {"fade_out_shape", original.FadeOutShape, settings.FadeOutShape}} {
		if shape.requested == nil {
			continue
		}
		next := *shape.requested
		if next == "linear" {
			next = ""
		}
		if next != shape.old {
			values[shape.name] = *shape.requested
		}
	}
	if settings.Reverse != nil && *settings.Reverse != original.Reverse {
		values["reverse"] = map[bool]string{true: "on", false: "off"}[*settings.Reverse]
	}
	var edits []Span
	for i := 0; i < node.NamedChildCount(); i++ {
		param := node.NamedChild(i)
		if walker.Type(param) != "param_decl" {
			continue
		}
		name := walker.Text(walker.Field(param, "name"))
		if text, ok := values[name]; ok {
			value := walker.Field(param, "value")
			edits = append(edits, Span{int(value.StartByte()), int(value.EndByte()), text, ctx.Options.Path})
			delete(values, name)
		}
	}
	var fields []string
	for _, name := range []string{"start", "end", "gain", "fade_in", "fade_out", "fade_in_shape", "fade_out_shape", "reverse"} {
		if text, ok := values[name]; ok {
			fields = append(fields, name+" = "+text)
		}
	}
	if len(fields) > 0 {
		at := int(node.StartByte()) + bytes.IndexByte(source[node.StartByte():node.EndByte()], '{') + 1
		// Two spaces before the old first field are pinned by TestRouteParity_Clip.
		edits = append(edits, Span{at, at, " " + strings.Join(fields, " ") + " ", ctx.Options.Path})
	}
	return PatchSpans(source, ctx.Options.Path, edits)
}

// normalizeClipSource writes the clip gain that brings the measured level to
// the target. It keeps every other clip setting as the score has it.
func normalizeClipSource(ctx *Context, in *NormalizeClip) ([]byte, string, error) {
	if in.Entity.Kind() != KindClip {
		return nil, "", entityError(fmt.Errorf("normalize needs a clip entity, got %q", in.Entity))
	}
	if _, e := ParseEntityID(string(in.Entity)); e != nil {
		return nil, "", entityError(e)
	}
	unit := ""
	switch in.Mode {
	case "truepeak":
		unit = "dBTP"
	case "lufs":
		unit = "LUFS"
	default:
		return nil, "", refuse("invalid_value", "mode", "mode %q is not truepeak or lufs", in.Mode)
	}
	if in.Target == nil || math.IsNaN(*in.Target) || math.IsInf(*in.Target, 0) {
		return nil, "", refuse("invalid_value", "target", "give the target as a finite level")
	}
	if in.Measured == nil || math.IsNaN(*in.Measured) || math.IsInf(*in.Measured, 0) {
		return nil, "", refuse("invalid_value", "measured", "give the measured level as a finite number; a silent region has none")
	}
	target, measured := *in.Target, *in.Measured
	gain := math.Round(float64(target-measured)*100) / 100
	if gain == 0 {
		gain = 0 // not -0
	}
	if gain < -60 || gain > 24 {
		return nil, "", refuse("gain_out_of_range", "measured", "normalizing %s to %g %s from a measured %g %s needs a gain of %g dB; a clip gain is -60 to +24 dB", in.Entity, target, unit, measured, unit, gain)
	}
	score, ds := ctx.Parse()
	if score == nil || hasErrors(ds) {
		return nil, "", fmt.Errorf("score must validate before editing audio")
	}
	var clip *notation.Clip
	for i := range score.Clips {
		if score.Clips[i].Name == in.Entity.Name() {
			clip = &score.Clips[i]
		}
	}
	if clip == nil {
		return nil, "", entityError(fmt.Errorf("unknown clip %s", in.Entity.Name()))
	}
	settings := &SetClipSettings{Entity: in.Entity, Start: clip.StartFrame, End: clip.EndFrame, GainDB: gain, FadeIn: clip.FadeInFrames, FadeOut: clip.FadeOutFrames}
	updated, err := clipSettingsSource(ctx, in.Entity.Name(), settings)
	label := fmt.Sprintf("Clip normalized · %s to %g %s (gain %g dB)", in.Entity.Name(), target, unit, gain)
	return updated, label, err
}
