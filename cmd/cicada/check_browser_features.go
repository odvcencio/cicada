package main

import (
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Feature kinds that portableFeatureRefusals lists and the image encoder
// refuses.
const (
	featureTape              = "tape echo"
	featureHumanize          = "humanize"
	featurePatternFeel       = "pattern feel"
	featureSamplerChords     = "sampler chords"
	featureKitLanes          = "sampler kit lanes"
	featureEchoHighpass      = "echo highpass"
	featureReverbReturns     = "reverb returns"
	featureMultiband         = "multiband"
	featurePhaser            = "phaser"
	featureBitcrush          = "bitcrush"
	featureClipper           = "clipper"
	featureGate              = "gate"
	featureConvolutionInsert = "convolution insert"
	featureWavetable         = "wavetable"
	featureGranular          = "granular"
	featureGroupBuses        = "group buses"
	featureNestedBuses       = "nested group buses"
	featureProceduralIR      = "procedural convolution IR"
	featureDynamicEQ         = "dynamic EQ"
	featureMidSideEQ         = "mid/side EQ"
	featureClipFadeShape     = "clip fade shape"
	featureChannelStrip      = "channel strip"
	featureMasterLevel       = "master level automation"
	featureTrackComp         = "track compressor controls"
	featureInsertSlots       = "live insert controls"
	featureCompRange         = "compressor range"
	featureCompKey           = "compressor key filter"
)

// portableFeatureRefusals lists every use of a feature that portable (browser
// and WAM2) images refuse: tape echo, echo highpass, extra reverb returns,
// pattern humanize, sampler kit lanes and sampler chords. The encoder stops at
// the first, so check reports them all at once. kinds holds the features found.
func portableFeatureRefusals(p *project.Project) (diagnostics []notation.Diagnostic, kinds map[string]bool) {
	kinds = map[string]bool{}
	var messages []string
	var reverbs []string // reverb returns, in slot order
	for _, effect := range p.Effects {
		if effect.Kind == "multiband" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featureMultiband] = true
			messages = append(messages, fmt.Sprintf("effect %s is a multiband compressor, which portable images do not have", effect.ID))
		}
		if effect.Kind == "phaser" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featurePhaser] = true
			messages = append(messages, fmt.Sprintf("effect %s is a phaser, which portable images do not have", effect.ID))
		}
		for _, message := range project.PortableCompRefusals(p, effect) {
			if strings.Contains(message, "filters its key") {
				kinds[featureCompKey] = true
			} else {
				kinds[featureCompRange] = true
			}
			messages = append(messages, message)
		}
		if effect.Kind == "gate" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID)) {
			kinds[featureGate] = true
			messages = append(messages, fmt.Sprintf("effect %s is a gate, which portable images do not have", effect.ID))
		}
		if effect.Kind == "bitcrush" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID)) {
			kinds[featureBitcrush] = true
			messages = append(messages, fmt.Sprintf("effect %s is a bitcrusher, which portable images do not have", effect.ID))
		}
		if effect.Kind == "clipper" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featureClipper] = true
			messages = append(messages, fmt.Sprintf("effect %s is a clipper, which portable images do not have", effect.ID))
		}
		if effect.Kind == "convolution" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID)) {
			kinds[featureConvolutionInsert] = true
			messages = append(messages, fmt.Sprintf("effect %s is a convolution insert, which portable images do not have", effect.ID))
		}
		if effect.Kind == "eq" && project.EffectHasDynamicEQ(effect) && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featureDynamicEQ] = true
			messages = append(messages, fmt.Sprintf("effect %s uses dynamic EQ, which portable images do not have", effect.ID))
		}
		if effect.Kind == "eq" && project.EffectHasMidSideEQ(effect) && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featureMidSideEQ] = true
			messages = append(messages, fmt.Sprintf("effect %s processes the %s channel only, which portable images do not have", effect.ID, effect.Params["channel"].Text))
		}
		if effect.Kind == "convolution" && project.MasterHasInsert(p, effect.ID) {
			if preset, ok := effect.Params["preset"]; ok {
				kinds[featureProceduralIR] = true
				messages = append(messages, fmt.Sprintf("effect %s uses procedural convolution IR %q, which portable images do not have", effect.ID, preset.Text))
			}
		}
		if effect.Kind == "tape" {
			kinds[featureTape] = true
			messages = append(messages, fmt.Sprintf("effect %s is a tape echo, which portable images do not have; use a delay", effect.ID))
		}
		if (effect.Kind == "reverb" || effect.Kind == "" && effect.ID == "reverb") && !project.MasterHasInsert(p, effect.ID) {
			reverbs = append(reverbs, effect.ID)
		}
		if effect.Kind != "delay" && effect.Kind != "tape" && !(effect.Kind == "" && effect.ID == "delay") {
			continue
		}
		path := effect.ID + ".highpass"
		if value, ok := effect.Params["highpass"]; ok && !(value.Unit == "enum" && value.Text == "off") {
			kinds[featureEchoHighpass] = true
			messages = append(messages, fmt.Sprintf("effect %s sets highpass, which portable images do not have", effect.ID))
		}
		for _, scene := range p.Scenes {
			for _, setting := range scene.Settings {
				if setting.Path == path {
					kinds[featureEchoHighpass] = true
					messages = append(messages, fmt.Sprintf("scene %s sets %s, which portable images do not have", scene.ID, path))
				}
			}
		}
		for _, lane := range p.Automation {
			if lane.Path == path {
				kinds[featureEchoHighpass] = true
				messages = append(messages, fmt.Sprintf("an automate lane moves %s, which portable images do not have", path))
			}
		}
	}
	for i := 1; i < len(reverbs); i++ {
		kinds[featureReverbReturns] = true
		messages = append(messages, fmt.Sprintf("effect %s is reverb return %d of %d; portable images hold one reverb return until image version 19 (native playback and render play them all)", reverbs[i], i+1, len(reverbs)))
	}
	used := map[string][]string{} // pattern ID -> tracks that play it
	for _, track := range p.Tracks {
		for _, slot := range track.Slots {
			if slot != nil {
				used[*slot] = append(used[*slot], track.ID)
			}
		}
	}
	if p.Arrange != nil {
		for _, placement := range p.Arrange.Placements {
			used[placement.Content] = append(used[placement.Content], placement.Track)
		}
	}
	samplers := map[string]bool{}
	for _, sampler := range p.Samplers {
		samplers[sampler.Name] = true
	}
	trackKinds := map[string]string{}
	played := map[string]bool{} // kinds that some track plays, such as a kit
	for _, track := range p.Tracks {
		trackKinds[track.ID] = track.Kind
		played[track.Kind] = true
		if track.Kind == "wavetable" {
			kinds[featureWavetable] = true
			messages = append(messages, fmt.Sprintf("track %s uses wavetable synthesis, which portable images do not have", track.ID))
		}
		for _, setting := range stripSettingNames(track.Mixer) {
			kinds[featureChannelStrip] = true
			messages = append(messages, fmt.Sprintf("track %s sets %s, which portable images do not have", track.ID, setting))
		}
		if track.Kind == "granular" {
			kinds[featureGranular] = true
			messages = append(messages, fmt.Sprintf("track %s uses granular synthesis, which portable images do not have", track.ID))
		}
	}
	for _, pattern := range p.Patterns {
		tracks, ok := used[pattern.ID]
		if !ok {
			continue
		}
		if pattern.Humanize != 0 {
			kinds[featureHumanize] = true
			messages = append(messages, fmt.Sprintf("pattern %s uses humanize = %d, which portable images do not have", pattern.ID, pattern.Humanize))
		}
		if pattern.NudgeTicks != 0 || len(pattern.LaneFeel) != 0 {
			kinds[featurePatternFeel] = true
			messages = append(messages, fmt.Sprintf("pattern %s uses nudge or lane swing, which portable images do not have", pattern.ID))
		}
		chord := false
		for _, step := range pattern.Data {
			chord = chord || step != nil && len(step.Notes) > 1
		}
		if !chord {
			continue
		}
		seen := map[string]bool{}
		for _, track := range tracks {
			if samplers[trackKinds[track]] && !seen[track] {
				seen[track] = true
				kinds[featureSamplerChords] = true
				messages = append(messages, fmt.Sprintf("track %s plays chords from pattern %s on sampler %s, which portable images do not support", track, pattern.ID, trackKinds[track]))
			}
		}
	}
	for _, kit := range p.Kits {
		if !played[kit.ID] {
			continue // the image holds only the kits that tracks play
		}
		lanes, err := project.KitSamplerLanes(kit, nil, p.SamplerPackSet())
		if err != nil || len(lanes) == 0 {
			continue
		}
		kinds[featureKitLanes] = true
		messages = append(messages, fmt.Sprintf("kit %s binds %d lane(s) to a sample pack, which portable images do not support", kit.ID, len(lanes)))
	}
	for _, bus := range p.Buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		if bus.Mixer.Out != nil && *bus.Mixer.Out != "music" && *bus.Mixer.Out != "master" {
			kinds[featureNestedBuses] = true
			messages = append(messages, fmt.Sprintf("bus %s routes to %s (nested bus-to-bus submix routing), which portable images do not support", bus.ID, *bus.Mixer.Out))
		} else {
			kinds[featureGroupBuses] = true
			messages = append(messages, fmt.Sprintf("bus %s is a custom group bus, which portable images do not support", bus.ID))
		}
	}
	for _, clip := range p.Clips {
		for _, fade := range []struct{ side, shape string }{{"fade-in", clip.FadeInShape}, {"fade-out", clip.FadeOutShape}} {
			if fade.shape != "" {
				kinds[featureClipFadeShape] = true
				messages = append(messages, fmt.Sprintf("clip %s uses a %s %s, which portable images do not have", clip.Name, fade.shape, fade.side))
			}
		}
	}
	for _, lane := range p.Automation {
		if lane.Path == "master.level" {
			kinds[featureMasterLevel] = true
			messages = append(messages, "an automate lane moves master.level, which portable images do not have")
		}
	}
	if p.Live != nil {
		for _, macro := range p.Live.Macros {
			if macro.Mapping != nil && macro.Mapping.Target == "master.level" {
				kinds[featureMasterLevel] = true
				messages = append(messages, fmt.Sprintf("macro %s moves master.level, which portable images do not have", macro.Name))
			}
		}
	}
	for _, scene := range p.Scenes {
		for _, setting := range scene.Settings {
			if setting.Path == "master.level" {
				kinds[featureMasterLevel] = true
				messages = append(messages, fmt.Sprintf("scene %s sets master.level, which portable images do not have", scene.ID))
			}
		}
	}
	for _, lane := range p.Automation {
		if isTrackCompControl(p, lane.Path) {
			kinds[featureTrackComp] = true
			messages = append(messages, fmt.Sprintf("an automate lane moves %s, a live track compressor control, which portable images do not have", lane.Path))
		}
	}
	if p.Live != nil {
		for _, macro := range p.Live.Macros {
			if macro.Mapping != nil && isTrackCompControl(p, macro.Mapping.Target) {
				kinds[featureTrackComp] = true
				messages = append(messages, fmt.Sprintf("macro %s moves %s, a live track compressor control, which portable images do not have", macro.Name, macro.Mapping.Target))
			}
		}
	}
	for _, route := range p.Routes {
		if isTrackCompControl(p, route.Target) {
			kinds[featureTrackComp] = true
			messages = append(messages, fmt.Sprintf("a modulator route moves %s, a live track compressor control, which portable images do not have", route.Target))
		}
	}
	for _, scene := range p.Scenes {
		for _, setting := range scene.Settings {
			if isTrackCompControl(p, setting.Path) {
				kinds[featureTrackComp] = true
				messages = append(messages, fmt.Sprintf("scene %s sets %s, a live track compressor control, which portable images do not have", scene.ID, setting.Path))
			}
		}
	}
	for _, lane := range p.Automation {
		if isInsertSlotControl(p, lane.Path) {
			kinds[featureInsertSlots] = true
			messages = append(messages, fmt.Sprintf("an automate lane moves %s, a live insert control, which portable images do not have", lane.Path))
		}
	}
	if p.Live != nil {
		for _, macro := range p.Live.Macros {
			if macro.Mapping != nil && isInsertSlotControl(p, macro.Mapping.Target) {
				kinds[featureInsertSlots] = true
				messages = append(messages, fmt.Sprintf("macro %s moves %s, a live insert control, which portable images do not have", macro.Name, macro.Mapping.Target))
			}
		}
	}
	for _, route := range p.Routes {
		if isInsertSlotControl(p, route.Target) {
			kinds[featureInsertSlots] = true
			messages = append(messages, fmt.Sprintf("a modulator route moves %s, a live insert control, which portable images do not have", route.Target))
		}
	}
	for _, scene := range p.Scenes {
		for _, setting := range scene.Settings {
			if isInsertSlotControl(p, setting.Path) {
				kinds[featureInsertSlots] = true
				messages = append(messages, fmt.Sprintf("scene %s sets %s, a live insert control, which portable images do not have", scene.ID, setting.Path))
			}
		}
	}
	sort.Strings(messages)
	diagnostics = make([]notation.Diagnostic, len(messages))
	for i, message := range messages {
		diagnostics[i] = notation.Diagnostic{Code: "CICADA-UNSUPPORTED", Severity: "error", Message: "browser profile: " + message, Position: notation.Position{Line: 1, Column: 1}}
	}
	return diagnostics, kinds
}

// imageFeatureKind names the feature behind an image encoder refusal, or ""
// when the refusal is about something else, such as the image size.
func imageFeatureKind(message string) string {
	switch {
	case strings.Contains(message, "portable images have no tape echo"):
		return featureTape
	case strings.Contains(message, "portable images have no echo highpass"):
		return featureEchoHighpass
	case strings.Contains(message, "portable images hold one reverb return"):
		return featureReverbReturns
	case strings.Contains(message, "portable images have no pattern humanize"):
		return featureHumanize
	case strings.Contains(message, "portable images have no pattern nudge or lane swing"):
		return featurePatternFeel
	case strings.Contains(message, "portable images have no sampler kit lanes"):
		return featureKitLanes
	case strings.Contains(message, "chord payload requires an active polyphonic step"):
		return featureSamplerChords
	case strings.Contains(message, "multiband and phaser inserts are not supported"):
		if strings.Contains(message, "phaser") {
			return featurePhaser
		}
		return featureMultiband
	case strings.Contains(message, "gate inserts are not supported"):
		return featureGate
	case strings.Contains(message, "bitcrush inserts are not supported"):
		return featureBitcrush
	case strings.Contains(message, "clipper inserts are not supported"):
		return featureClipper
	case strings.Contains(message, "convolution inserts are not supported"):
		return featureConvolutionInsert
	case strings.Contains(message, "portable images do not support wavetable voices"):
		return featureWavetable
	case strings.Contains(message, "portable images do not support granular voices"):
		return featureGranular
	case strings.Contains(message, "dynamic EQ is not supported"):
		return featureDynamicEQ
	case strings.Contains(message, "mid/side EQ is not supported"):
		return featureMidSideEQ
	case strings.Contains(message, "portable images do not support nested bus-to-bus submix routing"):
		return featureNestedBuses
	case strings.Contains(message, "portable images do not support custom group buses"):
		return featureGroupBuses
	case strings.Contains(message, "portable images play linear clip fades only"):
		return featureClipFadeShape
	case strings.Contains(message, "portable images do not support trim, polarity or stereo mode"):
		return featureChannelStrip
	case strings.Contains(message, "portable images do not support master level automation"):
		return featureMasterLevel
	case strings.Contains(message, "portable images do not support live track compressor controls"):
		return featureTrackComp
	case strings.Contains(message, "portable images do not support live insert controls"):
		return featureInsertSlots
	case strings.Contains(message, "compressor settings outside the portable range"):
		return featureCompRange
	case strings.Contains(message, "compressor key filter is not supported in portable"):
		return featureCompKey
	}
	return ""
}

// isTrackCompControl reports whether path names a live control of a compressor
// inserted on a track, such as glue.threshold or bass.comp_ratio.
func isTrackCompControl(p *project.Project, path string) bool {
	resolved, err := project.ResolveParameterPath(p, path)
	return err == nil && resolved.ID >= kernel.ParamTrackCompThreshold && resolved.ID <= kernel.ParamTrackCompGain
}

// isInsertSlotControl reports whether path names a live setting of an effect
// inserted on a track that has no by-kind row, such as sweep.frequency of a
// second EQ. The slot rows are native only.
func isInsertSlotControl(p *project.Project, path string) bool {
	resolved, err := project.ResolveParameterPath(p, path)
	return err == nil && project.IsInsertSlotID(resolved.ID)
}

// stripSettingNames names the channel strip settings a track's mixer writes,
// in the order the score gives them.
func stripSettingNames(m project.Mixer) []string {
	var names []string
	// A default written out (0 dB, normal, balance) changes nothing, and the
	// image encoder accepts it, so the list skips it too.
	if m.Trim != nil && m.Trim.Number != nil && *m.Trim.Number != 0 {
		names = append(names, "trim")
	}
	if m.Polarity != "" && m.Polarity != "normal" {
		names = append(names, "polarity")
	}
	if m.Stereo != "" && m.Stereo != "balance" {
		names = append(names, "stereo")
	}
	if m.PanLeft != nil {
		names = append(names, "pan_left")
	}
	if m.PanRight != nil {
		names = append(names, "pan_right")
	}
	return names
}
