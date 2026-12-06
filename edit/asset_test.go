package edit

import (
	"errors"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

// assetCompiler builds the plan fields addasset reads from the parsed score.
type assetCompiler struct{}

func (assetCompiler) Compile(source []byte, _ map[string][]byte) (*Plan, error) {
	score, ds := notation.Parse(source)
	if score == nil || hasErrors(ds) {
		return nil, errors.New("score does not parse")
	}
	plan := &Plan{Revision: Revision(source), Edition: score.Version, HasArrange: score.Arrange != nil, TempoMilli: int(score.TempoMilli), Names: map[string]bool{}}
	if plan.TempoMilli == 0 {
		plan.TempoMilli = 120000
	}
	for _, t := range score.Tracks {
		plan.Tracks = append(plan.Tracks, Track{ID: t.Name, Kind: t.Kind})
		plan.Names[t.Name] = true
	}
	for _, c := range score.Clips {
		plan.Names[c.Name] = true
	}
	for _, p := range score.Patterns {
		plan.Names[p.Name] = true
	}
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			plan.Names[p.Name] = true
		}
	}
	return plan, nil
}

const assetFixture = "cicada 2\ntrack bass acid {}\npattern pulse { 1 . 5 . }\narrange {\n  place one bass pulse { at = @1.1.1 length = 4bars }\n}\n"

func assetIntent() *AddAsset {
	return &AddAsset{Name: "gtr", Asset: AssetFile{Path: "audio/gtr.wav", SHA256: strings.Repeat("ab", 32), Frames: 96000, RateHz: 48000, Channels: 2}}
}

func applyAsset(t *testing.T, source string, intent *AddAsset) (*Result, error) {
	t.Helper()
	return Apply([]byte(source), Envelope{Version: EnvelopeVersion, Intents: []Intent{intent}}, Options{Compiler: assetCompiler{}})
}

func mustParse(t *testing.T, source []byte) *notation.Score {
	t.Helper()
	score, ds := notation.Parse(source)
	if score == nil || hasErrors(ds) {
		t.Fatalf("result does not parse: %+v\n%s", ds, source)
	}
	return score
}

func TestAddAssetDeclaresMonoAndStereoAssets(t *testing.T) {
	for _, channels := range []int{1, 2} {
		in := assetIntent()
		in.Asset.Channels = channels
		result, err := applyAsset(t, assetFixture, in)
		if err != nil {
			t.Fatal(err)
		}
		score := mustParse(t, result.Source)
		if len(score.Assets) != 1 || score.Assets[0].Name != "gtr" || score.Assets[0].Frames != 96000 || len(score.Clips) != 0 {
			t.Fatalf("asset not declared alone: %+v", score.Assets)
		}
		want := "channels = " + string(rune('0'+channels)) + " }"
		if !strings.Contains(string(result.Source), want) || result.Label != "Add audio · gtr" {
			t.Fatalf("channels %d: label %q\n%s", channels, result.Label, result.Source)
		}
	}
}

func TestAddAssetDeclaresAFullLengthClip(t *testing.T) {
	in := assetIntent()
	in.Clip = "gtr-a"
	result, err := applyAsset(t, assetFixture, in)
	if err != nil {
		t.Fatal(err)
	}
	score := mustParse(t, result.Source)
	if len(score.Clips) != 1 || score.Clips[0].Asset != "gtr" || score.Clips[0].StartFrame != 0 || score.Clips[0].EndFrame != 96000 || score.Clips[0].FadeInFrames != 0 || score.Clips[0].FadeOutFrames != 0 {
		t.Fatalf("clip wrong: %+v", score.Clips)
	}
	if strings.Count(string(result.Source), "place ") != 1 {
		t.Fatalf("clip alone added a placement:\n%s", result.Source)
	}
}

func TestAddAssetPlacesTheClipOnANewAndAnExistingTrack(t *testing.T) {
	in := assetIntent()
	in.Clip, in.Track, in.At = "gtr-a", "gtr", "@5.1.1"
	result, err := applyAsset(t, assetFixture, in)
	if err != nil {
		t.Fatal(err)
	}
	text := string(result.Source)
	// 96000 frames at 48000 Hz is 2 s; at the default 130 BPM that is 4160 ticks of 960 per beat.
	for _, want := range []string{"track gtr audio {}", "place gtr-a gtr gtr-a { at = @5.1.1 length = 4160ticks }"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	score := mustParse(t, result.Source)
	if len(score.Tracks) != 2 || score.Arrange == nil || len(score.Arrange.Placements) != 2 {
		t.Fatalf("track or placement missing:\n%s", text)
	}
	// A second file onto the track that now exists adds no second track.
	second := assetIntent()
	second.Name, second.Clip, second.Track, second.At = "gtr2", "gtr-b", "gtr", "@9.1.1"
	again, err := applyAsset(t, text, second)
	if err != nil || strings.Count(string(again.Source), "track gtr audio {}") != 1 {
		t.Fatalf("second placement: %v\n%s", err, again.Source)
	}
}

func TestAddAssetRefusals(t *testing.T) {
	withAsset := assetFixture + "asset gtr \"audio/old.wav\" { sha256 = \"" + strings.Repeat("cd", 32) + "\" format = wav frames = 480 rate = 48000Hz channels = 1 }\n"
	for _, c := range []struct {
		name, source, field, text string
		change                    func(*AddAsset)
	}{
		{"duplicate asset name", withAsset, "name", "already used", nil},
		{"name taken by a track", assetFixture, "name", "already used", func(a *AddAsset) { a.Name = "bass" }},
		{"clip name taken by a pattern", assetFixture, "clip", "already used", func(a *AddAsset) { a.Clip = "pulse" }},
		{"three channels", assetFixture, "asset.channels", "1 or 2", func(a *AddAsset) { a.Asset.Channels = 3 }},
		{"zero channels", assetFixture, "asset.channels", "1 or 2", func(a *AddAsset) { a.Asset.Channels = 0 }},
		{"bad hash", assetFixture, "asset.sha256", "64 lowercase", func(a *AddAsset) { a.Asset.SHA256 = "xyz" }},
		{"parent path", assetFixture, "asset.path", "relative", func(a *AddAsset) { a.Asset.Path = "../gtr.wav" }},
		{"absolute path", assetFixture, "asset.path", "relative", func(a *AddAsset) { a.Asset.Path = "/tmp/gtr.wav" }},
		{"no frames", assetFixture, "asset.frames", "above 0", func(a *AddAsset) { a.Asset.Frames = 0 }},
		{"track without clip", assetFixture, "clip", "clip name", func(a *AddAsset) { a.Track, a.At = "gtr", "@1.1.1" }},
		{"track without at", assetFixture, "track", "both track and at", func(a *AddAsset) { a.Clip, a.Track = "c", "gtr" }},
		{"place on instrument track", assetFixture, "track", "not an audio track", func(a *AddAsset) { a.Clip, a.Track, a.At = "c", "bass", "@5.1.1" }},
		{"place in an edition-1 score", "cicada 1\ntrack bass acid {}\npattern p acid { 1 . 5 . }\nscene main { bass=p }\nsong { main }\n", "track", "edition-2 score with an arrange block", func(a *AddAsset) { a.Clip, a.Track, a.At = "c", "gtr", "@1.1.1" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := assetIntent()
			if c.change != nil {
				c.change(in)
			}
			_, err := applyAsset(t, c.source, in)
			var located *IntentError
			if err == nil || !errors.As(err, &located) || located.Field != c.field || !strings.Contains(err.Error(), c.text) {
				t.Fatalf("want field %q with %q, got %#v", c.field, c.text, err)
			}
		})
	}
}
