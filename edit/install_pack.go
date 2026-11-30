package edit

import (
	"encoding/hex"
	"fmt"
	"strings"

	"m31labs.dev/cicada/notation"
)

// InstallSamplePack adds an admitted pack whose manifest is inside the
// project. With a track it changes that track's sound in the same edit.
// Without a track it creates a new track with the sampler's name. Set
// update_existing to replace only the pack path and pin of a local sampler.
// Set from_sha256 to upgrade one track from that exact pin and retain
// the sampler settings. Name then identifies the track's current sampler.
//
// Example: {"kind":"installsamplepack","name":"grand","track":"keys","manifest":"packs/grand/manifest.json","sha256":"1b70f0fa6c7d79636cf4efd9540ada3923a3d689303d49a631715d917de2d25a"}
type InstallSamplePack struct {
	Name           string `json:"name" cicada:"required"`
	Track          string `json:"track,omitempty"`
	Manifest       string `json:"manifest" cicada:"required"`
	SHA256         string `json:"sha256" cicada:"required"`
	MetalManifest  string `json:"metal_manifest,omitempty"` // full acoustic kit's second bank
	MetalSHA256    string `json:"metal_sha256,omitempty"`
	AcceptChanges  bool   `json:"acceptchanges,omitempty"`   // allow a reviewed change to tracks sharing the previous voice
	UpdateExisting bool   `json:"update_existing,omitempty"` // update the named sampler for every track that uses it
	FromSHA256     string `json:"from_sha256,omitempty"`     // replace this track's current pin, splitting a shared sampler
}

func (InstallSamplePack) Kind() string { return "installsamplepack" }

func init() {
	Register("installsamplepack", func() Intent { return &InstallSamplePack{} })
	Handle("installsamplepack", installSamplePack)
}

func installSamplePack(ctx *Context, intent Intent) error {
	in := intent.(*InstallSamplePack)
	score, err := validScore(ctx, "installing a sample pack")
	if err != nil {
		return err
	}
	if score.Version < 2 {
		return fmt.Errorf("sample packs require an edition-2 score")
	}
	if in.FromSHA256 != "" {
		return upgradeTrackPack(ctx, score, in)
	}
	if in.UpdateExisting {
		return updateSamplePack(ctx, score, in)
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	if in.MetalManifest != "" || in.MetalSHA256 != "" {
		if !patternName.MatchString(in.Name) || plan.Names[in.Name] || notation.BuiltinVoice(score.Version, in.Name) {
			return fmt.Errorf("choose a new lowercase name for the acoustic kit")
		}
		shells, metals := in.Name+"-shells", in.Name+"-metals"
		if err := declareSamplePack(ctx, score, plan, shells, in.Manifest, in.SHA256); err != nil {
			return err
		}
		if err := declareSamplePack(ctx, score, plan, metals, in.MetalManifest, in.MetalSHA256); err != nil {
			return err
		}
		kit := fmt.Sprintf("kit %s { bd=%s.c2 sd=%s.d2 rs=%s.db2 lt=%s.f2 mt=%s.a2 ht=%s.c3 ch=%s.gb2 oh=%s.bb2 cy=%s.db3 cp=builtin.cp cb=builtin.cb }",
			in.Name, shells, shells, shells, shells, shells, shells, metals, metals, metals)
		ctx.Source, err = insertAfterLast(ctx.Source, []string{"kit_decl", "sampler_decl"}, []string{"track_decl"}, kit)
		if err != nil {
			return err
		}
		ctx.plan = nil
	} else if err := declareSamplePack(ctx, score, plan, in.Name, in.Manifest, in.SHA256); err != nil {
		return err
	}
	if in.Track == "" {
		err = addTrack(ctx, &AddTrack{Name: in.Name, Voice: in.Name})
	} else {
		err = setTrackVoice(ctx, &SetTrackVoice{Track: in.Track, Voice: in.Name, AcceptChanges: in.AcceptChanges})
	}
	if err == nil {
		ctx.SetLabel("Sample pack installed · " + in.Name)
	}
	return err
}

func declareSamplePack(ctx *Context, score *notation.Score, plan *Plan, name, manifest, pin string) error {
	if !patternName.MatchString(name) {
		return fmt.Errorf("choose a lowercase sampler name")
	}
	if err := validatePackPin(manifest, pin); err != nil {
		return err
	}
	for _, sampler := range score.Samplers {
		if sampler.Name != name {
			continue
		}
		if sampler.Pack != manifest || sampler.SHA256 != pin {
			return fmt.Errorf("sampler %s already uses a different sound; choose another name", name)
		}
		return nil
	}
	if plan.Names[name] || notation.BuiltinVoice(score.Version, name) {
		return fmt.Errorf("%s already names a sound or declaration; choose another sampler name", name)
	}
	text := fmt.Sprintf("sampler %s { pack = %q sha256 = %q root = c4 voices = 16 }", name, manifest, pin)
	updated, err := insertAfterLast(ctx.Source, []string{"sampler_decl"}, []string{"track_decl"}, text)
	ctx.Source, ctx.plan = updated, nil
	return err
}

func validatePackPin(manifest, pin string) error {
	hash, err := hex.DecodeString(pin)
	if err != nil || len(hash) != 32 || pin != strings.ToLower(pin) || manifest == "" {
		return fmt.Errorf("a pack needs a project-relative manifest and a lowercase SHA-256 pin")
	}
	return nil
}

func upgradeTrackPack(ctx *Context, score *notation.Score, in *InstallSamplePack) error {
	if ctx.Envelope.Revision == "" {
		return refuse("revision_required", "revision", "upgrading a track pack needs the reviewed score revision")
	}
	if in.Track == "" || in.UpdateExisting || in.MetalManifest != "" || in.MetalSHA256 != "" {
		return fmt.Errorf("upgrading a track pack needs one track and its current sampler")
	}
	if err := validatePackPin(in.Manifest, in.SHA256); err != nil {
		return err
	}
	for _, track := range score.Tracks {
		if track.Name == in.Track && track.Kind == in.Name {
			return updateSoundpackTracks(ctx, score, &UpdateSoundpack{
				Tracks: []string{in.Track}, FromSHA256: in.FromSHA256, Manifest: in.Manifest, SHA256: in.SHA256,
			})
		}
	}
	return refuse("soundpack_pin_changed", "from_sha256", "track %s no longer uses the selected sampler version", in.Track)
}

func updateSamplePack(ctx *Context, score *notation.Score, in *InstallSamplePack) error {
	if in.Track != "" || in.MetalManifest != "" || in.MetalSHA256 != "" || !patternName.MatchString(in.Name) {
		return fmt.Errorf("updating a pack needs a local sampler name without a track or kit")
	}
	if err := validatePackPin(in.Manifest, in.SHA256); err != nil {
		return err
	}
	owner := ""
	found := false
	for _, sampler := range score.Samplers {
		if sampler.Name != in.Name || sampler.Pack == "" {
			continue
		}
		if sampler.Pack == in.Manifest && sampler.SHA256 == in.SHA256 {
			return nil
		}
		owner = sampler.Position.File
		found = true
		if owner == "" {
			owner = ctx.Options.Path
		}
		break
	}
	if !found {
		return fmt.Errorf("choose an existing sampler with a sample pack")
	}
	for _, file := range projectFiles(ctx) {
		if file.path == owner && file.library {
			return fmt.Errorf("choose a sampler owned by this project")
		}
	}
	st := newStaged(ctx)
	if err := stageSamplerPack(st, owner, in.Name, in.Manifest, in.SHA256); err != nil {
		return err
	}
	if err := commitPackMapping(st); err != nil {
		return err
	}
	ctx.SetLabel("Sample map saved · " + in.Name)
	return nil
}

func stageSamplerPack(st *staged, owner, name, manifest, pin string) error {
	source := st.source(owner)
	span, err := samplerPackSpan(source, owner, name, name, manifest, pin)
	if err != nil {
		return err
	}
	updated, err := ReplaceSpan(source, owner, span)
	if err != nil {
		return err
	}
	st.set(owner, updated)
	return nil
}

func commitPackMapping(st *staged) error {
	ctx := st.ctx
	if ctx.Options.CheckAll != nil {
		before, err := checkAllDiagnostics(newStaged(ctx))
		if err != nil {
			return err
		}
		after, err := checkAllDiagnostics(st)
		if err != nil {
			return err
		}
		seen := map[string]int{}
		for _, d := range errorsOf(before) {
			seen[d.Code+"|"+d.Text()]++
		}
		var problems []string
		for _, d := range errorsOf(after) {
			key := d.Code + "|" + d.Text()
			if seen[key] > 0 {
				seen[key]--
			} else {
				problems = append(problems, diagnosticText(ctx, d))
			}
		}
		if len(problems) > 0 {
			return &ReasonError{Reason: "result_invalid", Field: "manifest", Uses: problems, Message: strings.Join(problems, ". ")}
		}
	}
	st.commit()
	return nil
}

func samplerPackSpan(source []byte, owner, oldName, name, manifest, pin string) (Span, error) {
	node, walker, err := declaration(source, []string{"sampler_decl"}, oldName)
	if err != nil {
		return Span{}, err
	}
	start, end := int(node.StartByte()), int(node.EndByte())
	var spans []Span
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		var text string
		switch walker.Text(walker.Field(child, "name")) {
		case "pack":
			text = fmt.Sprintf("%q", manifest)
		case "sha256":
			text = fmt.Sprintf("%q", pin)
		default:
			continue
		}
		value := walker.Field(child, "value")
		spans = append(spans, Span{int(value.StartByte()) - start, int(value.EndByte()) - start, text, owner})
	}
	if len(spans) != 2 {
		return Span{}, fmt.Errorf("the sampler needs existing pack and sha256 settings")
	}
	if oldName != name {
		n := walker.Field(node, "name")
		spans = append(spans, Span{int(n.StartByte()) - start, int(n.EndByte()) - start, name, owner})
	}
	updated, err := PatchSpans(source[start:end], owner, spans)
	return Span{start, end, string(updated), owner}, err
}
