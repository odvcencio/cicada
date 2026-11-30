package edit

import (
	"fmt"
	"maps"
	"strings"

	"m31labs.dev/cicada/notation"
)

// UpdateSoundpack moves selected tracks from an exact pinned version to
// another admitted map in their project. Sampler settings stay with each
// track. The edit gives selected tracks their own sampler when the original
// also serves other tracks, kits, or presets.
//
// Example: {"kind":"updatesoundpack","tracks":["keys","pad"],"from_sha256":"5a855ea43df8db4ca9f60f24d973bcb1707dff3a69b8cf4048a2f993f72085f2","manifest":"packs/felt/manifest.json","sha256":"6a855ea43df8db4ca9f60f24d973bcb1707dff3a69b8cf4048a2f993f72085f2"}
type UpdateSoundpack struct {
	Tracks     []string `json:"tracks" cicada:"required"`      // IDs of the selected tracks
	FromSHA256 string   `json:"from_sha256" cicada:"required"` // exact pin every selected track currently uses
	Manifest   string   `json:"manifest" cicada:"required"`
	SHA256     string   `json:"sha256" cicada:"required"`
}

func (UpdateSoundpack) Kind() string { return "updatesoundpack" }

func init() {
	Register("updatesoundpack", func() Intent { return &UpdateSoundpack{} })
	Handle("updatesoundpack", updateSoundpack)
}

func updateSoundpack(ctx *Context, intent Intent) error {
	score, err := validScore(ctx, "updating a soundpack")
	if err != nil {
		return err
	}
	return updateSoundpackTracks(ctx, score, intent.(*UpdateSoundpack))
}

func updateSoundpackTracks(ctx *Context, score *notation.Score, in *UpdateSoundpack) error {
	if ctx.Envelope.Revision == "" {
		return refuse("revision_required", "revision", "updating a soundpack needs the reviewed score revision")
	}
	if score.Version < 2 || len(in.Tracks) == 0 || in.FromSHA256 == "" || in.FromSHA256 == in.SHA256 {
		return fmt.Errorf("choose tracks and a different version in an edition-2 score")
	}
	if err := validatePackPin(in.Manifest, in.SHA256); err != nil {
		return err
	}
	selected := make(map[string]bool, len(in.Tracks))
	for _, id := range in.Tracks {
		if selected[id] {
			return fmt.Errorf("track %s was selected twice", id)
		}
		selected[id] = true
	}
	pinned := make(map[string]bool)
	for _, sampler := range score.Samplers {
		if sampler.Pack != "" && sampler.SHA256 == in.FromSHA256 && patternName.MatchString(sampler.Name) {
			pinned[sampler.Name] = true
		}
	}
	groups := make(map[string][]string)
	matched := make(map[string]bool, len(selected))
	for _, track := range score.Tracks {
		if selected[track.Name] && pinned[track.Kind] {
			groups[track.Kind] = append(groups[track.Kind], track.Name)
			matched[track.Name] = true
		}
	}
	for _, id := range in.Tracks {
		if !matched[id] {
			return refuse("soundpack_pin_changed", "from_sha256", "track %s no longer uses the selected sampler version", id)
		}
	}

	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	names := make(map[string]bool, len(plan.Names))
	maps.Copy(names, plan.Names)
	st := newStaged(ctx)
	for _, sampler := range score.Samplers {
		tracks := groups[sampler.Name]
		if len(tracks) == 0 {
			continue
		}
		owner := sampler.Position.File
		if owner == "" {
			owner = ctx.Options.Path
		}
		for _, file := range projectFiles(ctx) {
			if file.path == owner && file.library {
				return fmt.Errorf("choose a sampler owned by this project")
			}
		}
		if !samplerUsedOutsideSelection(score, selected, sampler.Name) {
			if err := stageSamplerPack(st, owner, sampler.Name, in.Manifest, in.SHA256); err != nil {
				return err
			}
			continue
		}
		name := newTrackSamplerName(names, score.Version, tracks[0])
		names[name] = true
		if err := splitTrackSampler(st, owner, sampler.Name, name, tracks, in); err != nil {
			return err
		}
	}
	if err := commitPackMapping(st); err != nil {
		return err
	}
	target := in.Tracks[0]
	if len(in.Tracks) > 1 {
		target = fmt.Sprintf("%d tracks", len(in.Tracks))
	}
	ctx.SetLabel("Soundpack updated · " + target)
	return nil
}

func samplerUsedOutsideSelection(score *notation.Score, selected map[string]bool, name string) bool {
	for _, track := range score.Tracks {
		if track.Kind == name && !selected[track.Name] {
			return true
		}
	}
	for _, preset := range score.Presets {
		if preset.Target == name {
			return true
		}
	}
	for _, kit := range score.Kits {
		for _, binding := range kit.Bindings {
			if index := strings.LastIndex(binding.Target, "."); index >= 0 && binding.Target[:index] == name {
				return true
			}
		}
	}
	return false
}

func newTrackSamplerName(names map[string]bool, edition int, track string) string {
	for i := 1; ; i++ {
		suffix := "_sampler"
		if i > 1 {
			suffix += fmt.Sprint(i)
		}
		name := track[:min(len(track), 64-len(suffix))] + suffix
		if !names[name] && !notation.BuiltinVoice(edition, name) {
			return name
		}
	}
}

func splitTrackSampler(st *staged, owner, oldName, name string, tracks []string, in *UpdateSoundpack) error {
	span, err := samplerPackSpan(st.source(owner), owner, oldName, name, in.Manifest, in.SHA256)
	if err != nil {
		return err
	}
	entry, err := insertAfterLast(st.entry(), []string{"sampler_decl"}, []string{"track_decl"}, span.Text)
	if err != nil {
		return err
	}
	st.set(st.ctx.Options.Path, entry)
	for _, track := range tracks {
		_, path, err := findEntity(st, KindTrack, track, unknownTrack(track, "track"))
		if err != nil {
			return err
		}
		source := st.source(path)
		node, walker, err := declaration(source, []string{"track_decl"}, track)
		if err != nil {
			return err
		}
		kind := walker.Field(node, "kind")
		st.set(path, replaceMixerSpan(source, int(kind.StartByte()), int(kind.EndByte()), []byte(name)))
	}
	return nil
}
