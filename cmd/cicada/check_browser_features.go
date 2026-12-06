package main

import (
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Feature kinds that portableFeatureRefusals lists and the image encoder
// refuses.
const (
	featureTape              = "tape echo"
	featureHumanize          = "humanize"
	featureSamplerChords     = "sampler chords"
	featureKitLanes          = "sampler kit lanes"
	featureEchoHighpass      = "echo highpass"
	featureReverbReturns     = "reverb returns"
	featureMultiband         = "multiband"
	featurePhaser            = "phaser"
	featureGate              = "gate"
	featureConvolutionInsert = "convolution insert"
	featureWavetable         = "wavetable"
	featureGranular          = "granular"
	featureGroupBuses        = "group buses"
	featureNestedBuses       = "nested group buses"
	featureProceduralIR      = "procedural convolution IR"
	featureDynamicEQ         = "dynamic EQ"
	featureClipFadeShape     = "clip fade shape"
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
		if effect.Kind == "gate" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID)) {
			kinds[featureGate] = true
			messages = append(messages, fmt.Sprintf("effect %s is a gate, which portable images do not have", effect.ID))
		}
		if effect.Kind == "convolution" && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID)) {
			kinds[featureConvolutionInsert] = true
			messages = append(messages, fmt.Sprintf("effect %s is a convolution insert, which portable images do not have", effect.ID))
		}
		if effect.Kind == "eq" && project.EffectHasDynamicEQ(effect) && (project.TrackHasInsert(p, effect.ID) || project.GroupBusHasInsert(p, effect.ID) || project.MasterHasInsert(p, effect.ID)) {
			kinds[featureDynamicEQ] = true
			messages = append(messages, fmt.Sprintf("effect %s uses dynamic EQ, which portable images do not have", effect.ID))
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
	case strings.Contains(message, "convolution inserts are not supported"):
		return featureConvolutionInsert
	case strings.Contains(message, "portable images do not support wavetable voices"):
		return featureWavetable
	case strings.Contains(message, "portable images do not support granular voices"):
		return featureGranular
	case strings.Contains(message, "dynamic EQ is not supported"):
		return featureDynamicEQ
	case strings.Contains(message, "portable images do not support nested bus-to-bus submix routing"):
		return featureNestedBuses
	case strings.Contains(message, "portable images do not support custom group buses"):
		return featureGroupBuses
	case strings.Contains(message, "portable images play linear clip fades only"):
		return featureClipFadeShape
	}
	return ""
}
