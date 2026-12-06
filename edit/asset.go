package edit

import (
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
)

// AssetFile describes an audio file the score refers to. The caller measures
// it: `cicada asset add` reads the header and hashes the file.
type AssetFile struct {
	Path     string `json:"path" cicada:"required"`                 // the WAV file, relative to the project folder
	SHA256   string `json:"sha256" cicada:"required"`               // the file's SHA-256, 64 lowercase hex digits
	Frames   int64  `json:"frames" unit:"frames" cicada:"required"` // the file's length
	RateHz   int    `json:"ratehz" unit:"Hz" cicada:"required"`     // the file's sample rate
	Channels int    `json:"channels" cicada:"required"`             // 1 for mono, 2 for stereo
}

// AddAsset declares an audio file as an asset. With clip it also declares a
// full-length clip with no fades. With clip, track and at it also appends a
// placement of that clip to the arrange block, and creates the audio track
// when it is missing. Placing needs an edition-2 score with an arrange block.
// A name that the score already uses is refused. The placement takes the
// clip's name.
//
// Example: {"kind":"addasset","name":"gtr","asset":{"path":"audio/print.wav","sha256":"1eec39f9a101d87239cf2a787086c9000256ee2594d9f3051c3c99cf65d543f1","frames":4800,"ratehz":48000,"channels":2},"clip":"gtr-a"}
type AddAsset struct {
	Name  string    `json:"name" cicada:"required"`  // the asset's name
	Asset AssetFile `json:"asset" cicada:"required"` // the audio file
	Clip  string    `json:"clip,omitempty"`          // a full-length clip of the asset to declare
	Track string    `json:"track,omitempty"`         // the audio track that plays the clip, created when missing; needs clip and at
	At    string    `json:"at,omitempty"`            // the placement's start, such as "@1.1.1"; needs clip and track
}

func (AddAsset) Kind() string { return "addasset" }

func init() {
	Register("addasset", func() Intent { return &AddAsset{} })
	Handle("addasset", func(ctx *Context, intent Intent) error {
		in := intent.(*AddAsset)
		updated, err := addAssetSource(ctx, *in)
		if err != nil {
			return err
		}
		ctx.Source, ctx.plan = updated, nil
		ctx.SetLabel("Add audio · " + in.Name)
		return nil
	})
}

func assetField(field, format string, args ...any) error {
	return &FieldError{Field: field, Err: fmt.Errorf(format, args...)}
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func addAssetSource(ctx *Context, in AddAsset) ([]byte, error) {
	a := in.Asset
	if !patternName.MatchString(in.Name) {
		return nil, assetField("name", "choose a lowercase asset name of letters, digits, _ and -")
	}
	if a.Path == "" || strings.ContainsAny(a.Path, "\\\x00\r\n") || path.IsAbs(a.Path) || path.Clean(a.Path) != a.Path || a.Path == ".." || strings.HasPrefix(a.Path, "../") {
		return nil, assetField("asset.path", "the asset path must be relative to the project folder, with no .. and no backslashes")
	}
	if !isLowerHex64(a.SHA256) {
		return nil, assetField("asset.sha256", "the SHA-256 must be 64 lowercase hex digits")
	}
	if a.Frames <= 0 {
		return nil, assetField("asset.frames", "the frame count must be above 0")
	}
	if a.RateHz <= 0 {
		return nil, assetField("asset.ratehz", "the sample rate must be above 0")
	}
	if a.Channels != 1 && a.Channels != 2 {
		return nil, assetField("asset.channels", "channels must be 1 or 2, not %d", a.Channels)
	}
	placing := in.Track != "" || in.At != ""
	if in.Clip == "" && placing {
		return nil, assetField("clip", "placing the audio needs a clip name")
	}
	if placing && (in.Track == "" || in.At == "") {
		return nil, assetField("track", "placing the audio needs both track and at")
	}
	if in.Clip != "" {
		if !patternName.MatchString(in.Clip) {
			return nil, assetField("clip", "choose a lowercase clip name of letters, digits, _ and -")
		}
		if in.Clip == in.Name {
			return nil, assetField("clip", "the clip needs a name other than the asset's")
		}
	}
	if placing && !patternName.MatchString(in.Track) {
		return nil, assetField("track", "choose a lowercase audio track name")
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return nil, err
	}
	taken := func(name string) bool { return plan.Names[name] }
	if score, _, perr := ctx.ParseProject(); perr == nil && score != nil {
		assets := map[string]bool{}
		for _, asset := range score.Assets {
			assets[asset.Name] = true
		}
		taken = func(name string) bool { return plan.Names[name] || assets[name] }
	}
	if taken(in.Name) {
		return nil, assetField("name", "the name %s is already used in the score", in.Name)
	}
	if in.Clip != "" && taken(in.Clip) {
		return nil, assetField("clip", "the name %s is already used in the score", in.Clip)
	}
	declarations := fmt.Sprintf("\nasset %s %s { sha256 = %s format = wav frames = %d rate = %dHz channels = %d }\n", in.Name, strconv.Quote(a.Path), strconv.Quote(a.SHA256), a.Frames, a.RateHz, a.Channels)
	if in.Clip != "" {
		declarations += fmt.Sprintf("clip %s %s { start = 0frames end = %dframes }\n", in.Clip, in.Name, a.Frames)
	}
	source, file := ctx.Source, ctx.Options.Path
	if !placing {
		declarations = strings.ReplaceAll(declarations, "\n", Newline(source))
		return append(append([]byte(nil), source...), []byte(declarations)...), nil
	}
	if plan.Edition != 2 || !plan.HasArrange {
		return nil, assetField("track", "placing audio requires an edition-2 score with an arrange block; add the asset and clip alone, or convert the score first")
	}
	found := false
	for _, t := range plan.Tracks {
		if t.ID == in.Track {
			if t.Kind != "audio" {
				return nil, assetField("track", "track %s is not an audio track", in.Track)
			}
			found = true
		}
	}
	arrangement, owner, err := arrangementFile(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		if source, err = audioTrackSyntax(source, file, in.Track); err != nil {
			return nil, &FieldError{Field: "track", Err: err}
		}
	}
	declarations = strings.ReplaceAll(declarations, "\n", Newline(source))
	source = append(append([]byte(nil), source...), []byte(declarations)...)
	length := int64(math.Ceil(float64(a.Frames) * float64(plan.TempoMilli) * float64(seq.PPQ) / (float64(a.RateHz) * 60000)))
	if owner == file {
		arrangement = source
	}
	updated, err := arrangementSource(ctx.MeterMap(), arrangement, owner, arrangementOp{action: "append", newName: in.Clip, settings: &PlacementSettings{At: in.At, Length: fmt.Sprintf("%dticks", length), Track: in.Track, Content: in.Clip}})
	if err != nil {
		return nil, &FieldError{Field: "at", Err: err}
	}
	if owner == file {
		return updated, nil
	}
	stageProjectSource(ctx, owner, arrangement, updated)
	return source, nil
}
