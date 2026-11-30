package edit

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// PrintAsset is the audio file the host wrote for a sampler print. The file's
// bytes are the host's; the intent only declares the asset and its clip.
type PrintAsset struct {
	Path   string `json:"path" cicada:"required"`                 // the stereo WAV file, relative to the project folder
	SHA256 string `json:"sha256" cicada:"required"`               // the file's SHA-256, 64 lowercase hex digits
	Frames int64  `json:"frames" unit:"frames" cicada:"required"` // the file's length
	RateHz int    `json:"ratehz" unit:"Hz" cicada:"required"`     // the file's sample rate
}

// PlaceSamplerPrint declares a printed sampler performance as an asset and a
// clip, and places it on an audio track in the arrange block. The clip is
// named Name+"-clip", the asset Name+"-audio", and the placement Name. A track
// that does not exist yet is created as an audio track. The placement is as
// long as the print, rounded up to a tick, at the project tempo.
//
// Example: {"kind":"placesamplerprint","name":"print","track":"vox","at":"@1.1.1","asset":{"path":"audio/print.wav","sha256":"1eec39f9a101d87239cf2a787086c9000256ee2594d9f3051c3c99cf65d543f1","frames":4800,"ratehz":48000}}
type PlaceSamplerPrint struct {
	Name          string     `json:"name" cicada:"required"`              // the placement's name; the clip and asset names derive from it
	Track         string     `json:"track" cicada:"required"`             // the audio track, created when missing
	At            string     `json:"at" cicada:"required"`                // the placement's start, such as "@1.1.1"
	Asset         PrintAsset `json:"asset" cicada:"required"`             // the printed file
	LengthTicks   int64      `json:"length_ticks,omitempty" unit:"ticks"` // an exact duration calculated against song tempo changes
	PreserveEdges bool       `json:"preserve_edges,omitempty"`            // keep the file's first and last samples without a pad-print fade
}

func (PlaceSamplerPrint) Kind() string { return "placesamplerprint" }

func init() {
	Register("placesamplerprint", func() Intent { return &PlaceSamplerPrint{} })
	Handle("placesamplerprint", func(ctx *Context, intent Intent) error {
		in := intent.(*PlaceSamplerPrint)
		updated, err := samplerPrintSource(ctx, *in)
		if err != nil {
			return err
		}
		ctx.Source, ctx.plan = updated, nil
		if in.PreserveEdges {
			ctx.SetLabel("Place audio · " + in.Name)
		} else {
			ctx.SetLabel("Resample pads into Session")
		}
		return nil
	})
}

func samplerPrintSource(ctx *Context, in PlaceSamplerPrint) ([]byte, error) {
	if in.Asset.RateHz <= 0 || in.Asset.Frames <= 0 || in.Asset.Path == "" || len(in.Asset.SHA256) != 64 {
		return nil, fmt.Errorf("sampler print needs a path, a SHA-256 digest, a frame count and a sample rate")
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return nil, err
	}
	if plan.Edition != 2 || !plan.HasArrange {
		return nil, fmt.Errorf("placing resamples requires an edition-2 score with a Session arrangement")
	}
	if !patternName.MatchString(in.Track) {
		return nil, fmt.Errorf("choose a lowercase audio track name")
	}
	found := false
	for _, t := range plan.Tracks {
		if t.ID == in.Track {
			if t.Kind != "audio" {
				return nil, fmt.Errorf("choose an audio track for the resample")
			}
			found = true
		}
	}
	arrangement, owner, err := arrangementFile(ctx)
	if err != nil {
		return nil, err
	}
	source, file := ctx.Source, ctx.Options.Path
	if !found {
		if source, err = audioTrackSyntax(source, file, in.Track); err != nil {
			return nil, err
		}
	}
	assetName, clipName := in.Name+"-audio", in.Name+"-clip"
	a := in.Asset
	fade := 240
	if in.PreserveEdges {
		fade = 0
	}
	declarations := fmt.Sprintf("\nasset %s %s { sha256 = %s format = wav frames = %d rate = %dHz channels = 2 }\nclip %s %s { start = 0frames end = %dframes fade_in = %dframes fade_out = %dframes }\n", assetName, strconv.Quote(a.Path), strconv.Quote(a.SHA256), a.Frames, a.RateHz, clipName, assetName, a.Frames, fade, fade)
	// Add declarations without rewriting the musician's existing score.
	if owner != file {
		declarations = strings.ReplaceAll(declarations, "\n", Newline(source))
	}
	source = append(append([]byte(nil), source...), []byte(declarations)...)
	length := in.LengthTicks
	if length == 0 {
		length = int64(math.Ceil(float64(a.Frames) * float64(plan.TempoMilli) * float64(seq.PPQ) / (float64(a.RateHz) * 60000)))
	}
	if owner == file {
		arrangement = source
	}
	updated, err := arrangementSource(ctx.MeterMap(), arrangement, owner, arrangementOp{action: "append", newName: in.Name, settings: &PlacementSettings{At: in.At, Length: fmt.Sprintf("%dticks", length), Track: in.Track, Content: clipName}})
	if err != nil {
		return nil, err
	}
	if owner == file {
		return updated, nil
	}
	stageProjectSource(ctx, owner, arrangement, updated)
	return source, nil
}

// audioTrackSyntax adds an empty audio track before the first scene. Unlike
// AddAudioTrack it reads declarations from syntax alone: imported instruments
// are resolved by the enclosing project compile, so a score with unresolved
// imports can still gain a track. It ports newAudioTrackSource.
func audioTrackSyntax(source []byte, file, name string) ([]byte, error) {
	if !patternName.MatchString(name) {
		return nil, fmt.Errorf("choose a lowercase audio track name in an edition-2 score")
	}
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, err
	}
	if root.HasError() {
		return nil, fmt.Errorf("fix score syntax before adding a track")
	}
	tracks := 0
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if walker.Type(node) != "track_decl" {
			continue
		}
		tracks++
		if walker.Text(walker.Field(node, "name")) == name {
			return nil, fmt.Errorf("track %s already exists", name)
		}
	}
	if tracks >= limits.MaxTracks {
		return nil, fmt.Errorf("a project supports at most %d tracks", limits.MaxTracks)
	}
	at := len(source)
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if walker.Type(node) == "scene_decl" {
			at = int(node.StartByte())
			break
		}
	}
	newline := Newline(source)
	text := "track " + name + " audio {}" + newline + newline
	if at > 0 && source[at-1] != '\n' {
		text = newline + text
	}
	return ReplaceSpan(source, file, Span{at, at, text, file})
}
