package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/notation"
)

// Asset is immutable source data. Rate and frames refer to the source file.
type Asset struct {
	Name     string `json:"name" cicada:"Asset name"`
	Path     string `json:"path" cicada:"Project-relative audio path"`
	SHA256   string `json:"sha256" cicada:"SHA-256 of exact file bytes"`
	Format   string `json:"format" cicada:"Audio container format"`
	Frames   int64  `json:"frames" cicada:"Source frame count" unit:"frames" range:"1..9007199254740991"`
	RateHz   int    `json:"rate_hz" cicada:"Source sample rate" unit:"Hz" range:"8000..384000"`
	Channels int    `json:"channels" cicada:"Source channels" range:"1..2"`
	Source   string `json:"source,omitempty" cicada:"Asset provenance" introduced:"cicada.project/2"`
	root     string
}
type Clip struct {
	Name          string  `json:"name" cicada:"Clip name"`
	Asset         string  `json:"asset" cicada:"Referenced asset name"`
	StartFrame    int64   `json:"start_frame" cicada:"Inclusive region start" unit:"frames"`
	EndFrame      int64   `json:"end_frame" cicada:"Exclusive region end" unit:"frames"`
	GainDB        float64 `json:"gain_db" cicada:"Clip gain" unit:"dB" range:"-60..24"`
	FadeInFrames  int64   `json:"fade_in_frames" cicada:"Fade-in length" unit:"frames"`
	FadeOutFrames int64   `json:"fade_out_frames" cicada:"Fade-out length" unit:"frames"`
	// Shapes are linear when empty. Reverse plays the region backwards.
	FadeInShape  string `json:"fade_in_shape,omitempty" cicada:"Fade-in shape: power or smooth; linear when absent" introduced:"cicada.project/2"`
	FadeOutShape string `json:"fade_out_shape,omitempty" cicada:"Fade-out shape: power or smooth; linear when absent" introduced:"cicada.project/2"`
	Reverse      bool   `json:"reverse,omitempty" cicada:"Play the region backwards" introduced:"cicada.project/2"`
	Warp         string `json:"warp,omitempty" cicada:"Clip-relative source:target frame pairs including the exclusive end" introduced:"cicada.project/2"`
	WarpGuide    string `json:"warp_guide,omitempty" cicada:"Guide clip for phase-locked warping, including on the guide itself" introduced:"cicada.project/2"`
}

// ClipWarpGroup returns the guide first, then the other aligned recordings
// in score order. A standalone clip forms a single-track render group.
func ClipWarpGroup(p *Project, c Clip) []Clip {
	if c.WarpGuide == "" {
		return []Clip{c}
	}
	var out []Clip
	for _, candidate := range p.Clips {
		if candidate.Name == c.WarpGuide {
			out = append(out, candidate)
			break
		}
	}
	for _, candidate := range p.Clips {
		if candidate.WarpGuide == c.WarpGuide && candidate.Name != c.WarpGuide {
			out = append(out, candidate)
		}
	}
	return out
}

// PlaybackFrames returns the clip duration at the asset rate, after warping.
func (c Clip) PlaybackFrames() int64 {
	return (notation.Clip{StartFrame: c.StartFrame, EndFrame: c.EndFrame, Warp: c.Warp}).PlaybackFrames()
}

type Sampler struct {
	Pack          string  `json:"pack,omitempty" cicada:"Project-relative instrument pack manifest" introduced:"cicada.project/2"`
	SHA256        string  `json:"sha256,omitempty" cicada:"SHA-256 of instrument pack manifest" introduced:"cicada.project/2"`
	Name          string  `json:"name" cicada:"Sampler instrument name"`
	Asset         string  `json:"asset" cicada:"Single full-asset region"`
	RootMIDI      int     `json:"root_midi" cicada:"Root MIDI note" range:"12..95"`
	Mode          string  `json:"mode" cicada:"oneshot or full-region loop"`
	PressureDepth float64 `json:"pressure_depth,omitempty" cicada:"Pressure response of gain and brightness" range:"0..1" default:"0" introduced:"cicada.project/2"`
	Independence  float64 `json:"independence,omitempty" cicada:"Independent phrasing of recorded players" range:"0..1" default:"0" introduced:"cicada.project/2"`
	Breath        float64 `json:"breath,omitempty" cicada:"Breath onset and release shaping" range:"0..1" default:"0" introduced:"cicada.project/2"`
	Players       int     `json:"players,omitempty" cicada:"Native section players per note for a recorded pack" range:"1..16" default:"1" introduced:"cicada.project/2"`
	Voices        int     `json:"voices" cicada:"Maximum simultaneous voices" range:"1..32"`
	// Optional pack envelope overrides; absent keeps the manifest value.
	AttackMS  *float64 `json:"attack_ms,omitempty" cicada:"Pack amplitude attack override" unit:"ms" range:"0..5000" introduced:"cicada.project/2"`
	DecayMS   *float64 `json:"decay_ms,omitempty" cicada:"Pack amplitude decay override" unit:"ms" range:"0..10000" introduced:"cicada.project/2"`
	Sustain   *float64 `json:"sustain,omitempty" cicada:"Pack amplitude sustain level override" range:"0..1" introduced:"cicada.project/2"`
	ReleaseMS *float64 `json:"release_ms,omitempty" cicada:"Pack amplitude release override" unit:"ms" range:"1..10000" introduced:"cicada.project/2"`
}

func (p *Project) HasAudio() bool {
	return len(p.Assets) > 0 || len(p.Clips) > 0 || len(p.Samplers) > 0 || projectHasAudioTrack(p)
}
func projectHasAudioTrack(p *Project) bool {
	for _, t := range p.Tracks {
		if p.Edition == 2 && t.Kind == "audio" {
			return true
		}
	}
	return false
}
func sourceHasAudio(score *notation.Score) bool {
	if len(score.Assets) > 0 || len(score.Clips) > 0 || len(score.Samplers) > 0 {
		return true
	}
	for _, t := range score.Tracks {
		if score.Version == 2 && t.Kind == "audio" {
			return true
		}
	}
	return false
}

// VerifyAssets performs filesystem work only in the host/compiler. OpenRoot
// confines both relative paths and symlink traversal to the project directory.
// The same open file is hashed and inspected; no decoder or engine is involved.
func VerifyAssets(score *notation.Score, projectDir string) []notation.Diagnostic {
	return verifyAssets(context.Background(), score, projectDir, nil)
}

func verifyAssets(ctx context.Context, score *notation.Score, projectDir string, pins *audioasset.PreviewPins) []notation.Diagnostic {
	if score == nil || len(score.Assets) == 0 {
		return nil
	}
	var ds []notation.Diagnostic
	add := func(a notation.Asset, field, code, expected, actual string) {
		position := a.Position
		for _, p := range a.Params {
			if p.Name == field {
				position = p.ValuePosition
			}
		}
		ds = append(ds, notation.Diagnostic{Code: code, Severity: "error", Message: fmt.Sprintf("asset %s: expected %s; actual %s", a.Name, expected, actual), Position: position})
	}
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		for _, a := range score.Assets {
			add(a, "", "CICADA-ASSET-MISSING", "readable project directory", err.Error())
		}
		return ds
	}
	defer root.Close()
	for _, a := range score.Assets {
		if err := ctx.Err(); err != nil {
			add(a, "", "CICADA-ASSET-MISSING", "readable bytes", err.Error())
			break
		}
		if !notation.ValidAssetPath(a.Path) {
			add(a, "", "CICADA-ASSET-PATH", "path inside project", strconv.Quote(a.Path))
			continue
		}
		assetRoot := root
		if a.Root != "" {
			var err error
			assetRoot, err = os.OpenRoot(a.Root)
			if err != nil {
				add(a, "", "CICADA-ASSET-MISSING", "readable library root", err.Error())
				continue
			}
		}
		file, err := assetRoot.Open(a.Path)
		if assetRoot != root {
			assetRoot.Close()
		}
		if err != nil {
			code := "CICADA-ASSET-MISSING"
			if strings.Contains(err.Error(), "escapes") {
				code = "CICADA-ASSET-PATH"
				if a.Root == "" {
					err = assetOutsideProject(projectDir, a.Path, err)
				}
			}
			add(a, "", code, "readable regular file inside project", err.Error())
			continue
		}
		func() {
			defer file.Close()
			stat, err := file.Stat()
			if err != nil || !stat.Mode().IsRegular() {
				add(a, "", "CICADA-ASSET-FORMAT", "regular WAV file", a.Path)
				return
			}
			wav, err := pins.Inspect(ctx, file, stat, a.SHA256)
			if err != nil && wav.SHA256 == "" {
				add(a, "", "CICADA-ASSET-MISSING", "readable bytes", err.Error())
				return
			}
			if wav.SHA256 != a.SHA256 {
				add(a, "sha256", "CICADA-ASSET-HASH", a.SHA256, wav.SHA256)
			}
			if a.Format != "wav" {
				add(a, "format", "CICADA-ASSET-FORMAT", "wav", a.Format)
				return
			}
			h := wav.Header
			if err != nil {
				add(a, "format", "CICADA-ASSET-FORMAT", "PCM 16/24/32 or float32 mono/stereo WAV", err.Error())
				return
			}
			for _, v := range []struct {
				field        string
				want, actual int64
			}{{"frames", a.Frames, h.Frames}, {"rate", int64(a.RateHz), int64(h.RateHz)}, {"channels", int64(a.Channels), int64(h.Channels)}} {
				if v.want != v.actual {
					add(a, v.field, "CICADA-ASSET-FORMAT", fmt.Sprintf("%s=%d", v.field, v.want), fmt.Sprintf("%s=%d", v.field, v.actual))
				}
			}
		}()
	}
	return ds
}

func lowerAudio(p *Project, s *notation.Score) {
	for _, a := range s.Assets {
		p.Assets = append(p.Assets, Asset{root: a.Root, Name: a.Name, Path: a.Path, SHA256: a.SHA256, Format: a.Format, Frames: a.Frames, RateHz: a.RateHz, Channels: a.Channels, Source: a.Source})
	}
	for _, c := range s.Clips {
		p.Clips = append(p.Clips, Clip{Name: c.Name, Asset: c.Asset, StartFrame: c.StartFrame, EndFrame: c.EndFrame, GainDB: c.GainDB, FadeInFrames: c.FadeInFrames, FadeOutFrames: c.FadeOutFrames, FadeInShape: c.FadeInShape, FadeOutShape: c.FadeOutShape, Reverse: c.Reverse, Warp: c.Warp, WarpGuide: c.WarpGuide})
	}
	for _, v := range s.Samplers {
		p.Samplers = append(p.Samplers, Sampler{Name: v.Name, Asset: v.Asset, RootMIDI: v.RootMIDI, Mode: v.Mode, Voices: v.Voices, Players: v.Players, PressureDepth: v.PressureDepth, Independence: v.Independence, Breath: v.Breath, Pack: v.Pack, SHA256: v.SHA256, AttackMS: v.AttackMS, DecayMS: v.DecayMS, Sustain: v.Sustain, ReleaseMS: v.ReleaseMS})
	}
}
func validateAudioProject(p *Project) error {
	if p.HasAudio() && (p.Edition != 2 || !p.formatAtLeast2()) {
		return fmt.Errorf("CICADA-VERSION: audio requires edition 2 and cicada.project/2")
	}
	s := &notation.Score{Version: p.Edition}
	for _, a := range p.Assets {
		if !validID(a.Name) {
			return fmt.Errorf("invalid asset name %q", a.Name)
		}
		s.Assets = append(s.Assets, notation.Asset{Name: a.Name, Path: a.Path, SHA256: a.SHA256, Format: a.Format, Source: a.Source, Frames: a.Frames, RateHz: a.RateHz, Channels: a.Channels})
	}
	for _, c := range p.Clips {
		if !validID(c.Name) {
			return fmt.Errorf("invalid clip name %q", c.Name)
		}
		s.Clips = append(s.Clips, notation.Clip{Name: c.Name, Asset: c.Asset, StartFrame: c.StartFrame, EndFrame: c.EndFrame, GainDB: c.GainDB, FadeInFrames: c.FadeInFrames, FadeOutFrames: c.FadeOutFrames, FadeInShape: c.FadeInShape, FadeOutShape: c.FadeOutShape, Reverse: c.Reverse, Warp: c.Warp, WarpGuide: c.WarpGuide})
	}
	for _, v := range p.Samplers {
		if !validID(v.Name) {
			return fmt.Errorf("invalid sampler name %q", v.Name)
		}
		s.Samplers = append(s.Samplers, notation.Sampler{Pack: v.Pack, SHA256: v.SHA256, Name: v.Name, Asset: v.Asset, RootMIDI: v.RootMIDI, Mode: v.Mode, Voices: v.Voices, Players: v.Players, PressureDepth: v.PressureDepth, Independence: v.Independence, Breath: v.Breath, AttackMS: v.AttackMS, DecayMS: v.DecayMS, Sustain: v.Sustain, ReleaseMS: v.ReleaseMS})
	}
	if ds := notation.ValidateAudio(s); len(ds) > 0 {
		return fmt.Errorf("%s: %s", ds[0].Code, ds[0].Message)
	}
	for _, sampler := range p.Samplers {
		for _, inst := range p.Instruments {
			if inst.ID == sampler.Name {
				return fmt.Errorf("duplicate instrument %s", sampler.Name)
			}
		}
		for _, kit := range p.Kits {
			if kit.ID == sampler.Name {
				return fmt.Errorf("duplicate instrument %s", sampler.Name)
			}
		}
	}
	for _, clip := range p.Clips {
		if clip.Name == "off" || clip.Name == "keep" || clip.Name == "stop" {
			return fmt.Errorf("reserved clip name %s", clip.Name)
		}
		for _, pattern := range p.Patterns {
			if pattern.ID == clip.Name {
				return fmt.Errorf("duplicate clip/pattern %s", clip.Name)
			}
		}
	}
	return nil
}
func audioSource(p *Project) []string {
	var sections []string
	for _, a := range p.Assets {
		source := ""
		if a.Source != "" {
			source = "\n  source = " + a.Source
		}
		sections = append(sections, fmt.Sprintf("asset %s %s {\n  sha256 = %s\n  format = %s\n  frames = %d\n  rate = %dHz\n  channels = %d%s\n}", a.Name, strconv.Quote(a.Path), strconv.Quote(a.SHA256), a.Format, a.Frames, a.RateHz, a.Channels, source))
	}
	for _, c := range p.Clips {
		extra := ""
		if c.FadeInShape != "" {
			extra += "\n  fade_in_shape = " + c.FadeInShape
		}
		if c.FadeOutShape != "" {
			extra += "\n  fade_out_shape = " + c.FadeOutShape
		}
		if c.WarpGuide != "" {
			extra += "\n  warp_guide = " + strconv.Quote(c.WarpGuide)
		}
		if c.Warp != "" && (c.WarpGuide == "" || c.WarpGuide == c.Name) {
			extra += "\n  warp = " + strconv.Quote(c.Warp)
		}
		if c.Reverse {
			extra += "\n  reverse = on"
		}
		sections = append(sections, fmt.Sprintf("clip %s %s {\n  start = %dframes\n  end = %dframes\n  gain = %sdB\n  fade_in = %dframes\n  fade_out = %dframes%s\n}", c.Name, c.Asset, c.StartFrame, c.EndFrame, decimal(c.GainDB), c.FadeInFrames, c.FadeOutFrames, extra))
	}
	// Flat spellings remain identifier tokens in sampler parameter values.
	samplerPitchNames := pitchNames
	samplerPitchNames[1], samplerPitchNames[3], samplerPitchNames[6], samplerPitchNames[8], samplerPitchNames[10] = "db", "eb", "gb", "ab", "bb"
	for _, v := range p.Samplers {
		root := samplerPitchNames[v.RootMIDI%12] + strconv.Itoa(v.RootMIDI/12-1)
		if v.Pack != "" {
			envelope := ""
			if v.Players > 0 {
				envelope = fmt.Sprintf("\n  players = %d", v.Players)
			}
			for _, c := range []struct {
				name  string
				value float64
			}{{"pressure_depth", v.PressureDepth}, {"independence", v.Independence}, {"breath", v.Breath}} {
				if c.value != 0 {
					envelope += fmt.Sprintf("\n  %s = %s", c.name, decimal(c.value))
				}
			}
			for _, e := range []struct {
				name, unit string
				v          *float64
			}{{"attack", "ms", v.AttackMS}, {"decay", "ms", v.DecayMS}, {"sustain", "", v.Sustain}, {"release", "ms", v.ReleaseMS}} {
				if e.v != nil {
					envelope += fmt.Sprintf("\n  %s = %s%s", e.name, decimal(*e.v), e.unit)
				}
			}
			sections = append(sections, fmt.Sprintf("sampler %s {\n  pack = %s\n  sha256 = %s\n  root = %s\n  voices = %d%s\n}", v.Name, strconv.Quote(v.Pack), strconv.Quote(v.SHA256), root, v.Voices, envelope))
			continue
		}
		sections = append(sections, fmt.Sprintf("sampler %s {\n  asset = %s\n  root = %s\n  mode = %s\n  voices = %d\n}", v.Name, v.Asset, root, v.Mode, v.Voices))
	}
	return sections
}

// Directory returns the host-only root of a library asset, or the project root.
func (a Asset) Directory(fallback string) string {
	if a.root != "" {
		return a.root
	}
	return fallback
}

// NeedsSampleEngine excludes assets used only as master impulse responses.
func (p *Project) NeedsSampleEngine() bool {
	if len(p.Clips) > 0 || len(p.Samplers) > 0 || projectHasAudioTrack(p) {
		return true
	}
	for _, asset := range p.Assets {
		used := false
		for _, effect := range p.Effects {
			if semanticEffectKind(effect) == "convolution" && MasterHasInsert(p, effect.ID) {
				name, _, _, _, _ := convolutionSpec(effect)
				used = used || name != "" && name == asset.Name
			}
		}
		if !used {
			return true
		}
	}
	return false
}

// assetOutsideProject explains a refused open whose path goes through a
// symlink, as a scratch copy of a project with its folders linked in does.
// Assets are read only inside the project, so the remedy is a copy or a hard
// link. Any other error is returned unchanged.
func assetOutsideProject(dir, rel string, err error) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		link := strings.Join(parts[:i+1], "/")
		info, statErr := os.Lstat(filepath.Join(dir, filepath.FromSlash(link)))
		if statErr != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, resolveErr := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(link)))
			if resolveErr != nil {
				return err
			}
			root, rootErr := filepath.EvalSymlinks(dir)
			if rootErr != nil {
				return err
			}
			relative, relErr := filepath.Rel(root, resolved)
			if relErr != nil {
				return err
			}
			if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			return fmt.Errorf("%s goes through the symlink %s, which leads outside the project folder; assets are read only inside the project, so copy the file into the project or hard-link it (cp -al <folder> <copy> makes hard links on the same file system); see docs/sampler/packs.md", rel, link)
		}
	}
	return err
}
