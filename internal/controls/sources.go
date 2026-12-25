package controls

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/instrument/keyboardpresets"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/fx/tape"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/notation"
)

// mixer adds the track, bus and master strips and the song-wide settings.
func (b *builder) mixer() {
	b.owner(Owner{Name: "mix", Kind: KindMix, Meaning: "the mixer strip of every track: level, pan, sends, output bus and inserts, written in the track block",
		ValidatedBy: "notation validateTrackMixer (notation/validate.go); project.CompileMixerParams (project/mixer.go)", ReadBy: "kernel/mix through the engine's track strips",
		Note: "amp_* and chorus_* paths set the controls of the track's single amp or chorus insert from scenes and automation; chorus_* also takes modulation routes"})
	b.owner(Owner{Name: "bus", Kind: KindBus, Meaning: "the music and sfx bus strips, written in a bus block",
		ValidatedBy: "notation Validate, bus blocks (notation/validate.go)", ReadBy: "kernel/mix",
		Note: "only bus music takes settings: an insert of one compressor, level -3dB or off, mute and solo; a bus you name yourself is a group bus (owner group_bus)"})
	b.owner(Owner{Name: "group_bus", Kind: KindBus, Meaning: "a group bus you declare and name, written in its own bus block: tracks and other group buses route into it with out",
		ValidatedBy: "notation validateGroupBus (notation/validate.go); project.CompileMixerParams (project/mixer.go)", ReadBy: "kernel/engine group buses and kernel/mix",
		Note: "up to eight inserts, level -60dB to +6dB (off silences the bus), pan, an output and sends to a delay or reverb return; mute and solo are refused today"})
	b.owner(Owner{Name: "master", Kind: KindMaster, Meaning: "the master strip, written in the master block",
		ValidatedBy: "notation Validate, master block (notation/validate.go); project master chain (project/master.go)", ReadBy: "kernel/mix and the master chain"})
	b.owner(Owner{Name: "global", Kind: KindGlobal, Meaning: "song-wide settings written at the top of the score",
		ValidatedBy: "notation parse and project.Validate", ReadBy: "kernel/seq"})
	for _, d := range paramdefs.Registry {
		var owner, name string
		var places []string
		switch {
		case strings.HasPrefix(d.ID, "mix.bus."):
			owner, name, places = "bus", d.Source, setIn(d, InBus)
		case strings.HasPrefix(d.ID, "mix.master."):
			owner, name, places = "master", d.Source, setIn(d, InMaster)
		case strings.HasPrefix(d.ID, "mix."):
			owner, name, places = "mix", d.Source, setIn(d, InTrack)
		case strings.HasPrefix(d.ID, "amp."), strings.HasPrefix(d.ID, "chorus."), strings.HasPrefix(d.ID, "track.eq."), strings.HasPrefix(d.ID, "track.drive."), strings.HasPrefix(d.ID, "track.comp."):
			owner, name, places = "mix", d.Source, setIn(d)
		case d.ID == "global.tempo":
			owner, name, places = "global", d.Source, []string{InScore, InScene}
		case d.ID == "global.transpose":
			owner, name, places = "global", d.Source, []string{InPattern}
		default:
			continue
		}
		if name == "send" {
			name = d.Path
		}
		c := fromDescriptor(owner, name, d)
		c.RegistryID, c.Live, c.SetIn, c.Meaning = d.ID, d.Live, places, paramdefs.Meaning(d.ID)
		switch d.ID {
		case "mix.gain":
			c.Values = nil
			c.Note = "edition 1 also takes off; edition 2 writes mute = on"
		case "mix.send_a":
			c.Aliases, c.Note = []string{"send_a"}, "written send <delay effect> = <level> in the track block, with pre after the level for a pre-fader send; send_a is the edition 1 spelling"
		case "mix.send_b":
			c.Aliases, c.Note = []string{"send_b"}, "written send <reverb effect> = <level> in the track block, with pre after the level for a pre-fader send; send_b is the edition 1 spelling"
		case "mix.send_pre":
			c.Edition, c.Note = 1, "edition 1 only; edition 2 writes pre after a send's level: send room = 0.25 pre"
		case "mix.bus":
			c.Name, c.Path, c.Aliases, c.Note = "out", "bus", []string{"bus"}, "bus is the edition 1 spelling"
		case "mix.insert", "mix.bus.insert", "mix.master.insert":
			c.Type, c.Default, c.Values, c.Min, c.Max = "name", "none", nil, nil, nil
			c.Note = "effect names in signal order, joined with ->, or none"
			if d.ID == "mix.bus.insert" {
				c.Note += "; bus music accepts one compressor and bus sfx none"
			}
		case "global.tempo":
			c.Note = "written tempo 120 at the top of the score; a scene's tempo setting changes it from the scene's start"
		case "global.transpose":
			c.Note = "a pattern attribute, written transpose=12 in the pattern header or transpose = 12 in its body; drum patterns refuse it"
		case "mix.bus.send.delay", "mix.bus.send.reverb", "mix.bus.out", "mix.bus.pan", "mix.master.send.delay", "mix.master.send.reverb", "mix.master.out", "mix.master.pan":
			c.Note, c.Refused = "the language refuses this setting on bus music, bus sfx and the master; the registry keeps the row", true
			if strings.HasPrefix(d.ID, "mix.bus.") {
				c.Note = "bus music and bus sfx refuse this setting; a group bus takes it (owner group_bus)"
			}
		case "mix.master.level":
			// A scene setting or an automate lane moves it, with 5 ms of smoothing, so a
			// lane can fade the song out. A route cannot reach it: routes name track rows.
			c.SetIn = []string{InMaster, InScene, InAutomation}
			c.Note = "a scene setting or an automate lane moves it while the song plays (master.level), so a lane can fade the song out; the move has 5 ms of smoothing; a loudness export gain stays apart from it; a modulation route cannot reach it, and the browser profile refuses a score that moves it"
		case "mix.bus.level":
			c.Min, c.Max, c.Default = number(-3), number(-3), -3.0
			c.Live, c.SetIn = false, []string{InBus}
			c.Note = "bus music accepts only -3dB or off; a scene or automate cannot move it. A group bus takes -60dB to 6dB (owner group_bus)"
		}
		b.add(c)
	}
	b.groupBus()
}

// groupBus adds the controls of a user group bus. Its ranges come from the
// registry rows of the bus strip; the music bus fixes some of them, a group
// bus does not (notation validateGroupBus).
func (b *builder) groupBus() {
	const owner = "group_bus"
	places := func(d paramdefs.Descriptor, live bool) []string {
		if live {
			places := []string{InBus, InScene, InAutomation}
			if routable(d.ID) {
				places = append(places, InModulation)
			}
			return places
		}
		return []string{InBus}
	}
	level, _ := registryRow("mix.bus.level")
	c := fromDescriptor(owner, "level", level)
	c.Default, c.RegistryID, c.Live, c.SetIn, c.Meaning = 0.0, level.ID, true, places(level, true), paramdefs.Meaning(level.ID)
	c.Values = []string{"off"}
	c.Note = "off silences the bus; an unwritten level is 0dB"
	b.add(c)
	pan, _ := registryRow("mix.bus.pan")
	c = fromDescriptor(owner, "pan", pan)
	c.RegistryID, c.Live, c.SetIn, c.Meaning = pan.ID, true, places(pan, true), paramdefs.Meaning(pan.ID)
	b.add(c)
	out, _ := registryRow("mix.bus.out")
	c = fromDescriptor(owner, "out", out)
	c.Type, c.Default, c.Values, c.Min, c.Max = "name", "master", nil, nil, nil
	c.RegistryID, c.SetIn, c.Meaning = out.ID, []string{InBus}, "where the bus plays: master, music or the name of another group bus"
	c.Note = "routes may not form a loop"
	b.add(c)
	insert, _ := registryRow("mix.bus.insert")
	c = fromDescriptor(owner, "insert", insert)
	c.Type, c.Default, c.Values, c.Min, c.Max = "name", "none", nil, nil, nil
	c.RegistryID, c.SetIn, c.Meaning = insert.ID, []string{InBus}, paramdefs.Meaning(insert.ID)
	c.Note = "effect names in signal order, joined with ->, or none; one to eight stages, each effect at most once"
	b.add(c)
	for _, id := range []string{"mix.bus.send.delay", "mix.bus.send.reverb"} {
		d, _ := registryRow(id)
		c = fromDescriptor(owner, d.Path, d)
		c.Path = ""
		c.RegistryID, c.SetIn, c.Meaning = d.ID, []string{InBus}, paramdefs.Meaning(d.ID)
		c.Note = "written send <effect> = <level> in the bus block, with an effect of that kind declared; send_a and send_b are the edition 1 spellings. A send to another group bus is written the same way (send <bus> = <level>, optional pre); it is saved and recompiled, so automation cannot reach it"
		b.add(c)
	}
	for _, id := range []string{"mix.bus.mute", "mix.bus.solo"} {
		d, _ := registryRow(id)
		c = fromDescriptor(owner, d.Source, d)
		c.RegistryID, c.SetIn, c.Meaning = d.ID, []string{InBus}, paramdefs.Meaning(d.ID)
		if id == "mix.bus.mute" {
			c.Note = "silences the bus and its sends; written on or off, and no level automation lifts it"
		} else {
			c.Note, c.Refused = "a group bus refuses this setting today (not implemented)", true
		}
		b.add(c)
	}
}

// voices adds the built-in voices: acid, the drum machine, the piano, the
// guitar and the modeled percussion profiles.
func (b *builder) voices() {
	b.owner(Owner{Name: "acid", Kind: KindVoice, Meaning: "the built-in acid bass voice: one oscillator, a resonant diode or ladder filter with an envelope, accent and slide",
		ValidatedBy: "notation validTrackParam (acidParams, notation/validate.go); project.CompileAcidParams (project/acid.go)", ReadBy: "kernel/voice/acid (voice.go)"})
	b.owner(Owner{Name: "drums", Kind: KindVoice, Meaning: "the built-in drum machine: eleven synthesized lanes (bd, sd, ch, oh, cp, rs, lt, mt, ht, cb, cy), each set as <lane>_<control>",
		ValidatedBy: "notation validTrackParam (drumParams, notation/validate.go); project.CompileDrumParams (project/drum.go)", ReadBy: "kernel/voice/drum (kit.go)"})
	b.owner(Owner{Name: "piano", Kind: KindVoice, Meaning: "the modeled grand piano",
		ValidatedBy: "notation validTrackParam; project.PianoSustainFromValues (project/piano.go)", ReadBy: "kernel/voice/piano"})
	b.owner(Owner{Name: "bowed", Kind: KindVoice, Meaning: "the native bowed string ensemble (violin, viola, cello, contrabass) with per-desk physical modeling and stereo seating",
		ValidatedBy: "notation validTrackParam; project.BowedConfigFromValues (project/ensemble.go)", ReadBy: "kernel/voice/bowed"})
	b.owner(Owner{Name: "brass", Kind: KindVoice, Meaning: "the native brass ensemble (trumpet, mellophone, trombone, sousaphone, french_horn, tuba) with per-desk physical modeling and stereo seating",
		ValidatedBy: "notation validTrackParam; project.BrassConfigFromValues (project/ensemble.go)", ReadBy: "kernel/voice/brass"})
	b.owner(Owner{Name: "bass", Kind: KindVoice, Meaning: "the native studio plucked bass engine (pbass, jbass, upright, fretless, pick_bass) with phase-compensated waveguide synthesis and mono-coherent low end",
		ValidatedBy: "notation validTrackParam; project.BassParamsFromValues (project/plucked.go)", ReadBy: "kernel/voice/plucked"})
	b.owner(Owner{Name: "pluck", Kind: KindVoice, Meaning: "the native studio plucked guitar engine (steel, nylon, clean, jazz, muted) with resonant wood-body and pickup modeling",
		ValidatedBy: "notation validTrackParam; project.PluckParamsFromValues (project/plucked.go)", ReadBy: "kernel/voice/plucked"})
	b.owner(Owner{Name: "choir", Kind: KindVoice, Meaning: "the native studio choir and vocal pad engine (mixed, soprano, alto, tenor, bass, air) with bandlimited LF glottal synthesis and 5-formant vowel shaping",
		ValidatedBy: "notation validTrackParam; project.ChoirParamsFromValues (project/vocalwind.go)", ReadBy: "kernel/voice/vocalwind"})
	b.owner(Owner{Name: "wind", Kind: KindVoice, Meaning: "the native studio solo woodwind engine (flute, clarinet, oboe, alto_sax, tenor_sax) with bore harmonics, formant shaping, chiff and expressive breath pressure",
		ValidatedBy: "notation validTrackParam; project.WindParamsFromValues (project/vocalwind.go)", ReadBy: "kernel/voice/vocalwind"})
	b.owner(Owner{Name: "orch", Kind: KindVoice, Meaning: "the native orchestral tuned percussion and harp engine (harp, celesta, timpani, kalimba, glockenspiel) with modal/waveguide body modeling",
		ValidatedBy: "notation validTrackParam; project.OrchParamsFromValues (project/perc.go)", ReadBy: "kernel/voice/perc"})
	b.owner(Owner{Name: "handperc", Kind: KindVoice, Meaning: "the native studio acoustic hand percussion engine (studio, latin, acoustic, cinematic) played via 11-lane drum patterns (cajon, shaker, tambourine, clave, congas, bongos, chimes)",
		ValidatedBy: "notation validTrackParam; project.HandPercParamsFromValues (project/perc.go)", ReadBy: "kernel/voice/perc"})
	b.owner(Owner{Name: "analog", Kind: KindVoice, Meaning: "the native studio analog polysynth and classic electric keys engine (prophet, juno, moog, rhodes, wurli, b3) with ladder/SVF filters, BBD chorus, and Leslie rotary modeling",
		ValidatedBy: "notation validTrackParam; project.AnalogParamsFromValues (project/analog.go)", ReadBy: "kernel/voice/analog"})
	b.owner(Owner{Name: "solo", Kind: KindVoice, Meaning: "the native expressive solo strings and world plucked/bowed engine (violin, cello, erhu, mandolin, koto, oud, sitar) with Helmholtz bowing, cavity resonators, portamento/meend slides, and pressure/bend expression",
		ValidatedBy: "notation validTrackParam; project.SoloParamsFromValues (project/solo.go)", ReadBy: "kernel/voice/solo"})
	b.owner(Owner{Name: "guitar", Kind: KindVoice, Meaning: "the experimental plucked-string guitar; needs edition 2 and experimental = on",
		ValidatedBy: "project.CompileGuitarParams (project/guitar.go)", ReadBy: "kernel/voice/guitar"})
	b.owner(Owner{Name: "wavetable", Kind: KindVoice, Meaning: "the built-in wavetable voice: a morphing wavetable bank with unison, a resonant low-pass filter and an amplitude and filter envelope",
		ValidatedBy: "notation validTrackParam over the wavetable.* registry rows (notation/validate.go); project.CompileWavetableParams (project/pro_voices.go)", ReadBy: "kernel/dsp/wavetable"})
	b.owner(Owner{Name: "granular", Kind: KindVoice, Meaning: "the built-in granular voice: grains cut from a built-in texture source, with density, grain length, scan position, spray, pitch and spread",
		ValidatedBy: "notation validTrackParam over the granular.* registry rows (notation/validate.go); project.CompileGranularParams (project/pro_voices.go)", ReadBy: "kernel/dsp/granular"})
	for _, d := range paramdefs.Registry {
		var owner string
		switch {
		case strings.HasPrefix(d.ID, "wavetable."):
			owner = "wavetable"
		case strings.HasPrefix(d.ID, "granular."):
			owner = "granular"
		case strings.HasPrefix(d.ID, "bass."):
			owner = "bass"
		case strings.HasPrefix(d.ID, "pluck."):
			owner = "pluck"
		case strings.HasPrefix(d.ID, "choir."):
			owner = "choir"
		case strings.HasPrefix(d.ID, "wind."):
			owner = "wind"
		case strings.HasPrefix(d.ID, "orch."):
			owner = "orch"
		case strings.HasPrefix(d.ID, "analog."):
			owner = "analog"
		case strings.HasPrefix(d.ID, "solo."):
			owner = "solo"
		case strings.HasPrefix(d.ID, "acid."):
			owner = "acid"
		case strings.HasPrefix(d.ID, "drum."):
			owner = "drums"
		case strings.HasPrefix(d.ID, "guitar."):
			owner = "guitar"
		case d.ID == "piano.sustain":
			owner = "piano"
		default:
			continue
		}
		c := fromDescriptor(owner, d.Source, d)
		c.RegistryID, c.Live, c.SetIn, c.Meaning = d.ID, d.Live, setIn(d, InTrack), paramdefs.Meaning(d.ID)
		if d.ID == "guitar.experimental" {
			c.Values, c.Default = []string{"on"}, "on"
		}
		b.add(c)
	}
	for _, setting := range vibratoSettings() {
		c := setting
		c.Owner = "acid"
		b.add(c)
	}
	b.add(octaveControl("piano", 2))
	for _, d := range paramdefs.HostOnly {
		if !strings.HasPrefix(d.ID, "piano.") {
			continue
		}
		c := fromDescriptor("piano", d.Source, d)
		c.Live, c.SetIn, c.Meaning = false, []string{InTrack}, paramdefs.Meaning(d.ID)
		c.Note = "native only; fixed when the score is compiled"
		b.add(c)
	}
	for _, d := range paramdefs.HostOnly {
		var owner string
		switch {
		case strings.HasPrefix(d.ID, "drum."):
			owner = "drums"
		case strings.HasPrefix(d.ID, "bowed."):
			owner = "bowed"
		case strings.HasPrefix(d.ID, "brass."):
			owner = "brass"
		case strings.HasPrefix(d.ID, "bass."):
			owner = "bass"
		case strings.HasPrefix(d.ID, "pluck."):
			owner = "pluck"
		case strings.HasPrefix(d.ID, "choir."):
			owner = "choir"
		case strings.HasPrefix(d.ID, "wind."):
			owner = "wind"
		case strings.HasPrefix(d.ID, "orch."):
			owner = "orch"
		case strings.HasPrefix(d.ID, "handperc."):
			owner = "handperc"
		case strings.HasPrefix(d.ID, "analog."):
			owner = "analog"
		case strings.HasPrefix(d.ID, "solo."):
			owner = "solo"
		default:
			continue
		}
		c := fromDescriptor(owner, d.Source, d)
		c.Live, c.SetIn, c.Meaning = false, []string{InTrack}, paramdefs.Meaning(d.ID)
		c.Note = "native only; fixed when the score is compiled"
		b.add(c)
	}
	b.add(octaveControl("bowed", 4))
	b.add(octaveControl("brass", 4))
	b.add(octaveControl("bass", 2))
	b.add(octaveControl("pluck", 4))
	b.add(octaveControl("choir", 4))
	b.add(octaveControl("wind", 4))
	b.add(octaveControl("orch", 4))
	b.add(octaveControl("analog", 4))
	b.add(octaveControl("solo", 4))
	for _, name := range modal.Names {
		kind := "model_" + name
		b.owner(Owner{Name: kind, Kind: KindVoice, Family: "modal", Meaning: "modeled " + name + ": struck modes of a " + name + " body",
			ValidatedBy: "notation validTrackParam and validModalSustain; project modal compile (project/modal.go)", ReadBy: "kernel/voice/modal"})
		sustain, _ := registryRow("piano.sustain")
		c := fromDescriptor(kind, "sustain", sustain)
		c.RegistryID, c.Live, c.SetIn = sustain.ID, sustain.Live, setIn(sustain, InTrack)
		c.Values = []string{"off", "on"}
		c.Meaning = "damper pedal, a switch at 0.5: from 0.5 up (or on) released strikes keep ringing; below 0.5 (or off) they are damped at release"
		b.add(c)
		b.add(octaveControl(kind, 4))
	}
}

// octaveControl is the octave a pitched track's unnumbered notes play in.
func octaveControl(owner string, def float64) Control {
	d := paramdefs.Descriptor{ID: owner + ".octave", Path: "octave", Source: "octave", Scope: "track", Unit: "", Min: 0, Max: 6, Default: def, Curve: "integer", Type: "integer"}
	c := fromDescriptor(owner, "octave", d)
	c.SetIn = []string{InTrack}
	c.Meaning = "octave that notes written without an octave number play in"
	return c
}

// vibratoSettings are the baseline vibrato of the acid voice and of every
// authored instrument (notation.VibratoSetting).
func vibratoSettings() []Control {
	rows := []struct {
		name, unit, meaning string
		max, def            float64
	}{
		{"vibrato", "ct", "depth of the baseline vibrato every note gets; 0 is off", 9600, 0},
		{"vibrato_rate", "hz", "speed of the baseline vibrato", 100, 5},
		{"vibrato_delay", "ms", "time after each note starts before the vibrato begins", 10000, 0},
	}
	var out []Control
	for _, row := range rows {
		d := paramdefs.Descriptor{ID: "vibrato." + row.name, Path: row.name, Source: row.name, Scope: "track", Unit: row.unit, Min: 0, Max: row.max, Default: row.def, Curve: "linear"}
		c := fromDescriptor("", row.name, d)
		c.SetIn, c.Meaning = []string{InTrack}, row.meaning
		out = append(out, c)
	}
	return out
}

// keyboardPatches adds the 21 modeled keyboard patches. Each patch's controls,
// ranges and units come from keyboard.Parameters, its defaults from the
// patch's own spec, and its validation descriptor from the preset table that
// notation checks presets with.
func (b *builder) keyboardPatches() {
	for _, patch := range keyboard.Names {
		family := keyboard.FamilyOf(keyboard.ID(patch)).String()
		b.owner(Owner{Name: patch, Kind: KindPatch, Family: family, Meaning: patchMeaning(patch, family),
			ValidatedBy: "project.KeysSpecFromValues (project/keys.go) and host/keyboard.Validate over keyboard.Parameters (kernel/voice/keyboard/catalog.go)",
			ReadBy:      "host/keyboard.New, which builds kernel/voice/" + familyPackage(family) + " from the control table"})
		descriptors := map[string]paramdefs.Descriptor{}
		for _, d := range notation.PresetDescriptors(&notation.Score{}, "builtin."+patch) {
			if strings.HasPrefix(d.ID, "keys."+patch+".") {
				descriptors[d.Source] = d
			}
		}
		spec, _ := keyboardpresets.DefaultSpec(patch)
		roles := fmRoles(patch, spec.Controls)
		for _, p := range keyboard.Parameters(patch) {
			d := descriptors[p.Name]
			c := fromDescriptor(patch, p.Name, d)
			c.Unit = keyboardUnit(p.Unit)
			c.secondsPlain = p.Unit == "s"
			if c.secondsPlain {
				c.Note = "in score text a plain number is seconds (0.3); setparam plain numbers are milliseconds (300); either accepts units (300ms)"
			}
			c.SetIn, c.Meaning = []string{InTrack}, keyboard.Meaning(patch, p.Name)
			if words := d.Values; len(words) > 0 && p.Integer && int(p.Max-p.Min)+1 == len(words) && p.Min == 0 {
				c.Type, c.Values, c.Default, c.Min, c.Max = "enum", words, wordAt(words, d.Default), nil, nil
			}
			if row, ok := trackRowFor(family, p.Name); ok {
				c.RegistryID, c.Live, c.SetIn = row.ID, row.Live, setIn(row, InTrack)
			}
			if role, ok := roles[p.Name]; ok {
				c.Meaning += "; in " + patch + ", " + role
			}
			if p.Name == "oversample" {
				c.Excluded = []float64{3}
			}
			b.add(c)
		}
		b.add(octaveControl(patch, 2))
	}
}

func patchMeaning(patch, family string) string {
	words := map[string]string{
		"ep": "modeled electric piano", "clav": "modeled clavinet", "organ": "modeled tonewheel organ with a rotary speaker",
		"fm": "six-operator FM synthesizer", "analog": "polyphonic analog synthesizer", "strings": "string machine",
	}
	return words[family] + " patch " + patch
}

func familyPackage(family string) string {
	if family == "analog" {
		return "polykeys"
	}
	return family
}

// keyboardUnit is the catalog unit of a keyboard control. Times are seconds in
// the patch table and milliseconds in scores and in the catalog.
func keyboardUnit(unit string) string {
	switch unit {
	case "s":
		return "ms"
	case "cents":
		return "cent"
	}
	return displayUnit(unit)
}

// fmRoles describes each operator of an FM patch from the routing and output
// controls the engine reads: whether it is heard, and which operators it
// modulates.
func fmRoles(patch string, controls [128]float32) map[string]string {
	if keyboard.FamilyOf(keyboard.ID(patch)).String() != "fm" {
		return nil
	}
	const operators = 6
	modulates := make([][]int, operators)
	index := 75
	for dst := 0; dst < operators-1; dst++ {
		for src := dst + 1; src < operators; src++ {
			if controls[index] != 0 {
				modulates[src] = append(modulates[src], dst+1)
			}
			index++
		}
	}
	roles := map[string]string{}
	for op := 0; op < operators; op++ {
		output := controls[3+op*12+11]
		var parts []string
		if output > 0 {
			parts = append(parts, fmt.Sprintf("operator %d is a carrier (heard at output %g), so its level sets its loudness", op+1, output))
		}
		if len(modulates[op]) > 0 {
			var targets []string
			for _, dst := range modulates[op] {
				targets = append(targets, fmt.Sprintf("%d", dst))
			}
			parts = append(parts, fmt.Sprintf("operator %d modulates operator %s, so its level sets how many upper harmonics it adds there", op+1, strings.Join(targets, " and ")))
		}
		if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("operator %d is neither heard nor routed to another operator, so it is silent until its output or a route is raised", op+1))
		}
		roles[fmt.Sprintf("op%d_level", op+1)] = strings.Join(parts, "; ")
	}
	return roles
}

// libraryPatches adds the built-in instrument graphs. Their parameters are
// read from each patch's own source, as addpreset writes it into a score.
func (b *builder) libraryPatches() {
	for _, patch := range instrument.Patches() {
		b.owner(Owner{Name: patch.ID, Kind: KindLibraryPatch, Family: "graph", Meaning: patch.Description,
			ValidatedBy: "instrument.Compile and instrument.ParameterLiteral (instrument/patches.go)", ReadBy: "the patch's instrument graph (kernel/graph)",
			Note: "addpreset copies the patch into the score as an instrument declaration; it then also takes the authored settings (octave, glide, vibrato)"})
		for slot, param := range PatchParams(patch) {
			b.add(authoredParam(patch.ID, slot, param, instrument.ParameterMeaning(param.Name)))
		}
	}
}

// Both layers of the designer and the catalog use the same immutable
// declarations. Limit the cache to the factory set, keyed by the entire
// patch so a caller editing an ID cannot poison another lookup.
var factoryParams = sync.OnceValue(func() map[instrument.Patch][]notation.InstrumentParam {
	bank := instrument.Patches()
	out := make(map[instrument.Patch][]notation.InstrumentParam, len(bank))
	for _, patch := range bank {
		out[patch] = parsePatchParams(patch)
	}
	return out
})

// PatchParams returns the parameters a patch declares. The caller owns the slice.
func PatchParams(patch instrument.Patch) []notation.InstrumentParam {
	if params, ok := factoryParams()[patch]; ok {
		return slices.Clone(params)
	}
	return parsePatchParams(patch)
}

func parsePatchParams(patch instrument.Patch) []notation.InstrumentParam {
	source, err := patch.Source("patch")
	if err != nil {
		return nil
	}
	score, _ := notation.Parse([]byte("cicada 1\n" + source))
	if score == nil || len(score.Instruments) != 1 {
		return nil
	}
	return score.Instruments[0].Params
}

// AuthoredParam describes a parameter an instrument graph declares: it takes
// any finite number in its unit, and the first eight can change while playing.
func AuthoredParam(owner string, slot int, param notation.InstrumentParam, meaning string) Control {
	return authoredParam(owner, slot, param, meaning)
}

func authoredParam(owner string, slot int, param notation.InstrumentParam, meaning string) Control {
	value, unit, _ := paramdefs.ParseBase(param.Default)
	if param.Unit != "" {
		unit = strings.ToLower(param.Unit)
	}
	d := paramdefs.Authored(param.Name, unit, param.Default)
	c := Control{Owner: owner, Name: param.Name, Type: "number", Unit: displayUnit(unit), Default: value, descriptor: d,
		SetIn: []string{InInstrument, InTrack}, Meaning: meaning,
		Note: "an instrument graph declares no range: any finite number in its unit is accepted, and the graph's own functions limit it"}
	if slot < paramdefs.InstrumentParamSlots {
		live := paramdefs.InstrumentParamDescriptor(slot, param.Name, unit, value)
		c.Live, c.RegistryID = true, live.ID
		c.SetIn = append(c.SetIn, InScene, InAutomation)
		if routable(live.ID) {
			c.SetIn = append(c.SetIn, InModulation)
		}
		c.Note += fmt.Sprintf("; scenes, automation and modulation take %s to %s", paramdefs.FormatBound(live, live.Min, false), paramdefs.FormatBound(live, live.Max, true))
	} else {
		c.Note += fmt.Sprintf("; only an instrument's first %d parameters can change while it plays", paramdefs.InstrumentParamSlots)
	}
	return c
}

// authored adds the settings every authored instrument graph takes.
func (b *builder) authored() {
	b.owner(Owner{Name: "authored", Kind: KindAuthored, Family: "graph", Meaning: "settings every instrument graph takes, in its declaration or its track block, besides the parameters it declares itself",
		ValidatedBy: "notation validTrackParam and VibratoSetting; project.Validate (project/validate.go)", ReadBy: "kernel/graph and the sequencer's pitch and glide"})
	b.add(octaveControl("authored", 2))
	glide := paramdefs.Descriptor{ID: "authored.glide", Path: "glide", Source: "glide", Scope: "track", Unit: "ms", Min: 0, Max: 10000, Default: 60, Curve: "linear"}
	c := fromDescriptor("authored", "glide", glide)
	c.SetIn, c.Meaning = []string{InInstrument, InTrack}, "pitch glide time between legato notes of a mono instrument"
	b.add(c)
	for _, setting := range vibratoSettings() {
		c := setting
		c.Owner = "authored"
		c.SetIn = []string{InInstrument, InTrack}
		b.add(c)
	}
}

// sampler adds the sampler voice's settings.
func (b *builder) sampler() {
	b.owner(Owner{Name: "sampler", Kind: KindSampler, Meaning: "a sampler voice that plays a recorded asset or sample pack, written in a sampler declaration",
		ValidatedBy: "notation sampler validation (notation/audio.go)", ReadBy: "kernel/voice/sample",
		Bindings: []string{"asset", "pack", "sha256"},
		Note:     "asset, pack and sha256 bind the recording and are not sound controls; a sampler track takes only mixer settings"})
	for _, d := range paramdefs.SamplerSettings {
		c := fromDescriptor("sampler", d.Source, d)
		c.SetIn, c.Meaning = []string{InSampler}, paramdefs.Meaning(d.ID)
		if d.Source == "root" {
			c.Type, c.Default, c.Values = "name", nil, nil
			c.Note = "an absolute pitch from c0 to b6, such as c3 or f#2"
		}
		if d.Source == "mode" {
			c.Default = "oneshot"
			c.Note = "a sample pack plays oneshot only"
		}
		b.add(c)
	}
	for _, env := range []struct {
		name, unit, meaning string
		min, max            float64
	}{
		{"attack", "ms", "time each note of a sample pack takes to reach full level", 0, 5000},
		{"decay", "ms", "time each note of a sample pack takes to fall to the sustain level", 0, 10000},
		{"sustain", "", "level a sample pack's note holds while it is down, as a fraction of full level", 0, 1},
		{"release", "ms", "time a sample pack's note takes to fade after it ends", 1, 10000},
	} {
		d := paramdefs.Descriptor{ID: "sampler." + env.name, Path: env.name, Source: env.name, Scope: "sampler", Unit: env.unit, Min: env.min, Max: env.max, Curve: "linear"}
		c := fromDescriptor("sampler", env.name, d)
		c.Default = nil
		c.SetIn, c.Meaning, c.Note = []string{InSampler}, env.meaning, "only with a pack; unset keeps the pack's own envelope"
		b.add(c)
	}
}

// kitLanes adds the controls of a declared kit's lanes (project.CompileKitTrackWithSamplers).
func (b *builder) kitLanes() {
	b.owner(Owner{Name: "kit_lane", Kind: KindKitLane, Meaning: "one lane of a declared kit, set in the track block as <lane>_<control>, such as bd_tune",
		ValidatedBy: "notation validTrackParam; project.CompileKitTrackWithSamplers (project/kit.go); modeledkit.Params.Validate", ReadBy: "kernel/voice/modeledkit for model.* lanes, kernel/voice/sample for pack lanes, kernel/voice/drum and kernel/graph for instrument lanes",
		Note: "a modeled lane (model.*) takes every control; a sample pack lane takes only level and pan; an instrument lane takes level, pan, and <lane>_<param> for each parameter the instrument declares"})
	for _, row := range []struct {
		name, unit, meaning string
		min, max, def       float64
		modeledOnly         bool
	}{
		{"tune", "", "pitch of the lane's modeled body as a ratio; 1 is unchanged", .5, 2, 1, true},
		{"decay", "", "ring time of the lane's modeled body as a ratio; 1 is unchanged", .20, 2, 1, true},
		{"position", "", "strike position from the center (0) to the edge (1)", 0, 1, .35, true},
		{"humanize", "", "random variation of each strike's position, level and pitch", 0, .1, .015, true},
		{"level", "dB", "level of the lane in the kit", -60, 6, 0, false},
		{"pan", "", "stereo position of the lane, from -1 (left) to 1 (right)", -1, 1, 0, false},
	} {
		d := paramdefs.Descriptor{ID: "kit_lane." + row.name, Path: "<lane>_" + row.name, Source: "<lane>_" + row.name, Scope: "track", Unit: row.unit, Min: row.min, Max: row.max, Default: row.def, Curve: "linear"}
		c := fromDescriptor("kit_lane", row.name, d)
		c.Path = ""
		c.SetIn, c.Meaning = []string{InTrack}, row.meaning
		c.Note = "written <lane>_" + row.name + ", such as bd_" + row.name
		if row.modeledOnly {
			c.Note += "; modeled lanes only"
		}
		b.add(c)
	}
}

// effects adds every effect kind. Registry rows and host-only rows give the
// ranges; ampcab and convolution, which have neither, are described here and
// checked against their compilers by this package's tests.
func (b *builder) effects() {
	routes := map[string]string{
		"drive": "a track or master insert", "eq": "a track or master insert", "comp": "a track, bus music or master insert",
		"deesser": "a track or master insert", "ampcab": "a track insert", "chorus": "a track insert",
		"transient": "a track or master insert", "width": "a track or master insert", "limiter": "a master insert", "convolution": "a master, track or bus insert",
		"multiband": "a track, bus or master insert", "phaser": "a track or bus insert", "gate": "a track or bus insert", "bitcrush": "a track or bus insert", "clipper": "a track, bus or master insert",
		"delay": "the delay send return", "reverb": "the reverb send return", "tape": "the delay send return (a tape echo replaces the delay)",
	}
	meanings := map[string]string{
		"drive": "saturator with a tone filter", "eq": "one filter band: peak, shelf or pass", "comp": "compressor",
		"deesser": "de-esser that reduces sibilance", "ampcab": "guitar amp and cabinet model", "chorus": "chorus",
		"transient": "transient shaper", "width": "stereo width and bass mono", "limiter": "true-peak limiter",
		"convolution": "convolution reverb from an impulse-response asset or a built-in preset", "delay": "stereo delay", "reverb": "algorithmic reverb",
		"tape":      "tape echo with wow, flutter and saturation",
		"multiband": "three-band compressor with an upward boost below each band's threshold", "phaser": "stereo phaser",
		"gate":     "gate and downward expander, optionally keyed by another track",
		"bitcrush": "bit-depth and sample-rate reducer with no anti-alias filter; native only",
		"clipper":  "hard or soft peak clipper with a ceiling in dB, oversampled unless turned off; native only",
	}
	readBy := map[string]string{
		"drive": "kernel/fx/drive.go", "eq": "kernel/fx/pro/eq.go (channel: kernel/fx/pro/mseq.go; dyn_attack, dyn_release, key_highpass: kernel/fx/pro/dynamic_eq.go)", "comp": "kernel/fx/comp.go", "deesser": "kernel/fx/deesser.go",
		"ampcab": "kernel/fx/ampcab", "chorus": "kernel/fx/chorus", "transient": "kernel/fx/pro/transient.go", "width": "kernel/fx/pro/width.go",
		"limiter": "kernel/fx/pro/limiter.go", "convolution": "kernel/fx/convolution", "delay": "kernel/fx/delay.go", "reverb": "kernel/fx/reverb.go", "tape": "kernel/fx/tape",
		"multiband": "kernel/fx/pro/multiband.go", "phaser": "kernel/fx/pro/phaser.go", "gate": "kernel/fx/pro/gate.go", "bitcrush": "kernel/fx/pro/bitcrush.go", "clipper": "kernel/fx/pro/clipper.go",
	}
	validatedBy := map[string]string{
		"drive": "project.DriveParamsFromValues (project/drive.go)", "eq": "project compileTrackEffect and masterEffectParams (channel: project.EQChannelOf; dyn_attack, dyn_release, key_highpass: project.EQDynOptionsOf and EQDynOptionsError)", "comp": "project.CompSpecFromValues (project/comp.go)",
		"deesser": "project.DeesserParamsFromValues (project/track_effects.go)", "ampcab": "project.AmpCabParamsFromValues (project/track_effects.go)",
		"chorus": "project.ChorusParamsFromValues (project/track_effects.go)", "transient": "project masterEffectParams and compileTrackEffect",
		"width": "project masterEffectParams and compileTrackEffect", "limiter": "project masterEffectParams (project/master.go)",
		"convolution": "project convolutionSpec (project/master.go) and convolutionInsertParams (project/convolution_insert.go)", "delay": "project.DelayParamsFromValues (project/delay.go)",
		"reverb": "project.ReverbParamsFromValues (project/reverb.go)", "tape": "project.TapeParamsFromValues (project/tape.go)",
		"multiband": "project.MultibandParamsFromValues (project/master.go)", "phaser": "project.PhaserParamsFromValues (project/master.go)", "gate": "project.GateParamsFromValues (project/gate.go)", "bitcrush": "project.BitcrushParamsFromValues (project/bitcrush.go)",
		"clipper": "project.ClipperParamsFromValues (project/clipper.go)",
	}
	kinds := []string{"drive", "delay", "reverb", "comp", "eq", "deesser", "chorus", "tape", "ampcab", "transient", "width", "limiter", "convolution", "multiband", "phaser", "gate", "bitcrush", "clipper"}
	liveNote := "scenes and automation reach these controls on a send return and on the bus music compressor (a modulation route does not); an effect inserted on a track takes only the settings its kind lists as live insert settings, and the other settings of an inserted effect are fixed until the score is recompiled"
	for _, kind := range kinds {
		owner := Owner{Name: kind, Kind: KindEffect, Meaning: meanings[kind] + ", used as " + routes[kind], ValidatedBy: validatedBy[kind], ReadBy: readBy[kind]}
		if kind == "convolution" {
			owner.Bindings = []string{"asset", "preset"}
			owner.Note = "asset names the impulse-response recording, or preset picks a built-in procedural acoustic IR (hall, plate, room, chamber, spring); neither is a live control; as a track or bus insert only a preset works, an asset works on the master alone, a project holds at most 4 such inserts, and the insert adds partition frames of latency that the other tracks make up"
		}
		b.owner(owner)
		rows := 0
		for _, d := range append(append([]paramdefs.Descriptor(nil), paramdefs.Registry...), paramdefs.HostOnly...) {
			if !strings.HasPrefix(d.ID, "fx."+kind+".") {
				continue
			}
			if def, ok := hostOnlyDefaults()[d.ID]; ok {
				d.Default = def
			}
			c := fromDescriptor(kind, d.Source, d)
			c.Path = ""
			c.Live, c.SetIn, c.Meaning = d.Live, setIn(d, InEffect), paramdefs.Meaning(d.ID)
			if _, inRegistry := registryRow(d.ID); inRegistry {
				c.RegistryID = d.ID
			}
			if d.Live {
				c.Note = liveNote
			}
			if d.ID == "fx.eq.frequency" {
				master, _ := paramdefs.DeviceParam("eq", "frequency", true)
				c.RouteMax = map[string]float64{"master": master.Max}
				c.Note = "a master EQ reaches " + paramdefs.FormatBound(master, master.Max, true)
			}
			switch d.ID {
			case "fx.delay.time":
				c.Default = divisionWord(d.Values, fx.DefaultDelayParams().Division)
				c.Note = "the default is a note division, so the time follows the tempo; " + liveNote
			case "fx.tape.time":
				c.Default = divisionWord(d.Values, tape.DefaultParams().Division)
				c.Note = "the default is a note division, so the time follows the tempo; " + liveNote
			case "fx.phaser.stages":
				c.Excluded = []float64{5, 7}
				c.Note = "4, 6 or 8 all-pass stages; 5 and 7 are refused"
			case "fx.comp.makeup":
				if fx.DefaultCompParams().MakeupAuto {
					c.Default = "auto"
				}
			}
			switch d.ID {
			case "fx.comp.sidechain":
				c.Type, c.Default, c.Values = "name", nil, nil
				c.Note = "music, sfx or the name of a track"
			case "fx.eq.channel":
				c.Note = "mid and side take no dynamic band, run native only (the browser profile refuses them), and cannot change while the score plays; every band works on the one channel, so a side high-pass is two bands at one corner with q 0.5412 and 1.3066 for 24 dB per octave"
			case "fx.eq.dyn_attack", "fx.eq.dyn_release":
				writes := "writing the default, 5 ms, is always accepted"
				if d.ID == "fx.eq.dyn_release" {
					writes = "writing the default, 80 ms, is always accepted"
				}
				c.Note = "one value for the whole effect, not one per band; written only on an eq that has a band with dyn_range other than 0 (" + writes + "); not live, so a scene setting, an automate lane or a macro that names it is refused; native only, like the dynamic EQ; validated by project.EQDynOptionsError (project/eq_dyn_options.go), run by NewDynamicEQWith in kernel/fx/pro/dynamic_eq.go"
			case "fx.eq.key_highpass":
				c.Default = "off"
				c.Note = "off by default; 20 to 2000 Hz when set; needs sidechain = <track> on an eq with a dynamic band on a track or a group bus (a master eq has no sidechain); a second-order filter built by pro.KeyFilterParams that filters the key only; not live; native only; validated by project.EQDynOptionsError (project/eq_dyn_options.go)"
			case "fx.eq.sidechain":
				c.Type, c.Default, c.Values = "name", nil, nil
				c.Note = "name of a track whose level drives dynamic EQ modulation; requires non-zero dyn_range"
			}
			if kind == "comp" {
				compRange(&c, d.ID)
			}
			if _, live := paramdefs.InsertControlIndex(kind, d.Source); live {
				// The effect's name addresses this setting when the effect is
				// inserted on one track (an insert slot or a by-kind row).
				c.Live = true
				c.SetIn = withInsertPlaces(c.SetIn)
				c.Note = joinNotes(c.Note, insertLiveNote)
			}
			b.add(c)
			rows++
		}
		switch kind {
		case "comp":
			b.compKeyControls(kind)
		case "eq":
			b.eqBands(kind)
		case "ampcab":
			amp := ampcab.DefaultParams()
			for _, row := range []struct {
				name, unit, meaning string
				min, max, def       float64
				typ                 string
			}{
				{"drive", "", "preamp drive; higher values add distortion", 0, 1, amp.Drive, "number"},
				{"tone", "", "tone stack, from dark (0) to bright (1)", 0, 1, amp.Tone, "number"},
				{"output", "dB", "output level after the cabinet", -24, 12, amp.Output, "number"},
				{"cabinet", "", "cabinet model: 0, 1 or 2", 0, 2, float64(amp.Cabinet), "integer"},
			} {
				d := paramdefs.Descriptor{ID: "fx.ampcab." + row.name, Path: "ampcab." + row.name, Source: row.name, Scope: "global", Unit: row.unit, Min: row.min, Max: row.max, Default: row.def, Curve: "linear", Type: row.typ}
				c := fromDescriptor(kind, row.name, d)
				c.Path, c.SetIn, c.Meaning = "", []string{InEffect}, row.meaning
				if row.name != "cabinet" {
					c.Note = "the track paths amp_" + row.name + " set it from scenes and automation"
					if _, live := paramdefs.InsertControlIndex(kind, row.name); live {
						c.Live, c.SetIn = true, withInsertPlaces(c.SetIn)
						c.Note = joinNotes(c.Note, insertLiveNote)
					}
				}
				b.add(c)
			}
			bypass := paramdefs.Descriptor{ID: "fx.ampcab.bypass", Source: "bypass", Scope: "global", Curve: "toggle", Values: []string{"off", "on"}}
			c := fromDescriptor(kind, "bypass", bypass)
			c.SetIn, c.Meaning = []string{InEffect}, "on passes the signal through unprocessed"
			b.add(c)
		case "gate":
			b.gateControls(kind)
		case "bitcrush":
			b.bitcrushControls(kind)
		case "clipper":
			b.clipperControls(kind)
		case "convolution":
			mix := paramdefs.Descriptor{ID: "fx.convolution.mix", Source: "mix", Scope: "global", Min: 0, Max: 1, Default: .15, Curve: "linear"}
			c := fromDescriptor(kind, "mix", mix)
			c.SetIn, c.Meaning = []string{InEffect}, "balance between the convolved (1) and dry (0) signal"
			b.add(c)
			partition := paramdefs.Descriptor{ID: "fx.convolution.partition", Source: "partition", Scope: "global", Unit: "frames", Min: 64, Max: 2048, Default: 128, Curve: "integer", Type: "integer"}
			c = fromDescriptor(kind, "partition", partition)
			c.SetIn, c.Meaning = []string{InEffect}, "block size of the partitioned convolution, a power of two; larger blocks cost less CPU and add latency"
			c.Values = nil
			c.Note = "a power of two from 64 to 2048 frames"
			b.add(c)
		}
	}
}

// eqBandFields are the settings of one EQ band. Band 1 is written without a
// prefix; bands 2 to 4 are written band2_, band3_ and band4_ before each
// name (project eqBandParam), take the same ranges as band 1, and are off
// until a score writes one of their settings.
var eqBandFields = []string{"type", "frequency", "q", "gain", "dyn_thresh", "dyn_range"}

var eqBandMeanings = map[string]string{
	"type":       "filter shape of EQ band %d: peak, low_shelf, high_shelf, highpass or lowpass",
	"frequency":  "center or corner frequency of EQ band %d",
	"q":          "width of EQ band %d; higher values are narrower",
	"gain":       "boost or cut of EQ band %d",
	"dyn_thresh": "level above which EQ band %d starts to move its gain with the signal",
	"dyn_range":  "how far the signal moves the gain of EQ band %d, as a dynamic EQ; 0 keeps the band static",
}

// eqBands adds EQ bands 2 to 4, which copy the descriptors of band 1.
func (b *builder) eqBands(kind string) {
	for band := 2; band <= 4; band++ {
		for _, field := range eqBandFields {
			base, ok := paramdefs.DeviceParam("eq", field, false)
			if !ok {
				continue
			}
			name := fmt.Sprintf("band%d_%s", band, field)
			d := base
			d.ID, d.Path, d.Source = "fx.eq."+name, "eq."+name, name
			if def, ok := hostOnlyDefaults()[base.ID]; ok {
				d.Default = def
			}
			c := fromDescriptor(kind, name, d)
			c.Path = ""
			c.SetIn, c.Meaning = []string{InEffect}, fmt.Sprintf(eqBandMeanings[field], band)
			c.Note = fmt.Sprintf("band %d is off until a score writes one of its settings; it takes the same range as band 1", band)
			if field == "frequency" {
				master, _ := paramdefs.DeviceParam("eq", "frequency", true)
				c.RouteMax = map[string]float64{"master": master.Max}
				c.Note += "; a master EQ reaches " + paramdefs.FormatBound(master, master.Max, true)
			}
			if field == "dyn_range" || field == "dyn_thresh" {
				c.Note += "; dynamic EQ needs a peak or shelf band"
			}
			b.add(c)
		}
	}
}

// hostOnlyDefaults reads the master processors' defaults from kernel/fx/pro,
// which the host-only rows leave out.
func hostOnlyDefaults() map[string]float64 {
	p := pro.DefaultParams()
	mb, ph := pro.DefaultMultibandParams(), pro.DefaultPhaserParams()
	rs := fx.DefaultReverbStudioParams()
	cs := fx.DefaultCompStudioParams()
	ds := fx.DefaultDriveStudioParams()
	dls := fx.DefaultDelayStudioParams()
	chs := chorus.DefaultStudioParams()
	amps := ampcab.DefaultStudioParams()
	eqs := pro.DefaultEQStudioParams()
	lims := pro.DefaultLimiterStudioParams()
	phs := pro.DefaultPhaserStudioParams()
	pp := piano.DefaultParams()
	return map[string]float64{
		"piano.brightness": pp.Brightness, "piano.felt": pp.Felt, "piano.body": pp.Body,
		"piano.width": pp.Width, "piano.voices": float64(pp.Voices),
		"fx.reverb.early": rs.Early, "fx.reverb.diffusion": rs.Diffusion, "fx.reverb.mod": rs.Mod,
		"fx.reverb.bass_decay": rs.BassDecay, "fx.reverb.width": rs.Width, "fx.reverb.shimmer": rs.Shimmer,
		"fx.comp.sc_highpass": cs.SCHighpassHz, "fx.comp.warmth": cs.Warmth,
		"fx.drive.head_bump": ds.HeadBump, "fx.drive.bias": ds.Bias, "fx.drive.air": ds.Air,
		"fx.delay.mod": dls.Mod, "fx.delay.duck": dls.Duck, "fx.delay.drive": dls.Drive,
		"fx.chorus.warmth": chs.Warmth, "fx.chorus.feedback": chs.Feedback,
		"fx.ampcab.presence": amps.Presence, "fx.ampcab.spring": amps.Spring, "fx.ampcab.mic": amps.Mic,
		"fx.eq.air": eqs.Air, "fx.eq.punch": eqs.Punch, "fx.eq.warmth": eqs.Warmth,
		"fx.limiter.clip": lims.Clip, "fx.limiter.link": lims.Link,
		"fx.phaser.warmth":       phs.Warmth,
		"fx.multiband.low_xover": mb.LowXover, "fx.multiband.high_xover": mb.HighXover,
		"fx.multiband.low_thresh": mb.LowThresh, "fx.multiband.mid_thresh": mb.MidThresh, "fx.multiband.high_thresh": mb.HighThresh,
		"fx.multiband.ratio": mb.Ratio, "fx.multiband.upward": mb.Upward,
		"fx.multiband.low_gain": mb.LowGain, "fx.multiband.mid_gain": mb.MidGain, "fx.multiband.high_gain": mb.HighGain,
		"fx.multiband.attack": mb.AttackMs, "fx.multiband.release": mb.ReleaseMs, "fx.multiband.mix": mb.Mix,
		"fx.phaser.rate": ph.RateHz, "fx.phaser.depth": ph.Depth, "fx.phaser.center": ph.CenterHz, "fx.phaser.feedback": ph.Feedback,
		"fx.phaser.stages": float64(ph.Stages), "fx.phaser.stereo": ph.Stereo, "fx.phaser.mix": ph.Mix,
		"fx.transient.attack": p.Transient.AttackDB, "fx.transient.sustain": p.Transient.SustainDB,
		"fx.transient.fast": p.Transient.FastMs, "fx.transient.slow": p.Transient.SlowMs, "fx.transient.release": p.Transient.ReleaseMs,
		"fx.width.amount": p.Width.Amount, "fx.width.bass_mono": p.Width.BassMonoHz,
		"fx.width.mono_guard": p.Width.MonoGuardDB,
		"fx.limiter.ceiling":  p.Limiter.CeilingDBTP, "fx.limiter.lookahead": p.Limiter.LookaheadMs, "fx.limiter.release": p.Limiter.ReleaseMs,
	}
}

// divisionWord names a delay division with the word a score writes for it.
func divisionWord(words []string, division fx.DelayDivision) any {
	for _, word := range words {
		if parsed, err := fx.ParseDelayDivision(word); err == nil && parsed == division {
			return word
		}
	}
	return nil
}

// gateControls adds the settings of a gate. They have no registry or host-only
// row, so they are described here, like ampcab's, and checked against
// project.GateParamsFromValues by this package's tests.
func (b *builder) gateControls(kind string) {
	g := pro.DefaultGateParams()
	for _, row := range []struct {
		name, unit, meaning, note string
		min, max, def             float64
		curve                     string
	}{
		{"threshold", "dB", "level at which the gate opens", "", -80, 0, g.ThresholdDB, "linear"},
		{"range", "dB", "greatest cut when the gate is closed", "", 0, 90, g.RangeDB, "linear"},
		{"ratio", "", "how steeply the gain falls below the threshold: 100 is a gate, 2 a gentle expander", "", 1, 100, g.Ratio, "linear"},
		{"hysteresis", "dB", "how far the level must fall below the threshold before an open gate closes", "", 0, 12, g.HysteresisDB, "linear"},
		{"attack", "ms", "time constant of the gain rise when the gate opens; after a lookahead L the cut left on the first sample of a burst is range x e^(-L / attack), so 0.4 dB at a 60 dB range when L is five times the attack", "", .05, 250, g.AttackMS, "log"},
		{"hold", "ms", "time the gate stays open after the level falls below the threshold less the hysteresis", "", 0, 2000, g.HoldMS, "linear"},
		{"release", "ms", "time constant of the gain fall when the gate closes", "", 5, 4000, g.ReleaseMS, "log"},
		{"lookahead", "ms", "delay of the audio behind the level detector, so the gate opens before the sound arrives", "the track and the chain report the delay, so the mix stays aligned; a keyed gate reads the key track before its fader and delay", 0, 10, g.LookaheadMS, "linear"},
		{"key_highpass", "Hz", "high-pass filter on the signal the detector hears, or off", "off by default; 20 to 2000 Hz when set", 20, 2000, 0, "log"},
		{"key_lowpass", "Hz", "low-pass filter on the signal the detector hears, or off", "off by default; 200 to 20000 Hz when set", 200, 20000, 0, "log"},
	} {
		d := paramdefs.Descriptor{ID: "fx.gate." + row.name, Path: "gate." + row.name, Source: row.name, Scope: "global", Unit: row.unit, Min: row.min, Max: row.max, Default: row.def, Curve: row.curve}
		c := fromDescriptor(kind, row.name, d)
		c.Path, c.SetIn, c.Meaning, c.Note = "", []string{InEffect}, row.meaning, row.note
		if row.name == "key_highpass" || row.name == "key_lowpass" {
			c.Default = "off"
		}
		b.add(c)
	}
	side := paramdefs.Descriptor{ID: "fx.gate.sidechain", Source: "sidechain", Scope: "global", Curve: "enum", Values: []string{"none"}}
	c := fromDescriptor(kind, "sidechain", side)
	c.Type, c.Default, c.Values = "name", nil, nil
	c.SetIn, c.Meaning = []string{InEffect}, "the track whose signal opens the gate, instead of the gate's own input"
	c.Note = "name of a track; music and sfx are refused, and a track cannot key its own gate"
	b.add(c)
}

// bitcrushControls adds the settings of a bitcrush. They have no registry or
// host-only row, so they are described here, like the gate's, and checked
// against project.BitcrushParamsFromValues by this package's tests.
func (b *builder) bitcrushControls(kind string) {
	g := pro.DefaultBitcrushParams()
	for _, row := range []struct {
		name, unit, typ, meaning, note string
		min, max, def                  float64
		curve                          string
	}{
		{"bits", "", "integer", "bits kept in each held sample", "whole numbers only", 4, 16, float64(g.Bits), "linear"},
		{"rate", "Hz", "", "how often a sample is held; the sound aliases because nothing filters it first", "", 2000, 48000, g.RateHz, "log"},
		{"mix", "", "", "0 is the dry signal, 1 the crushed signal", "", 0, 1, g.Mix, "linear"},
	} {
		d := paramdefs.Descriptor{Type: row.typ, ID: "fx.bitcrush." + row.name, Path: "bitcrush." + row.name, Source: row.name, Scope: "global", Unit: row.unit, Min: row.min, Max: row.max, Default: row.def, Curve: row.curve}
		c := fromDescriptor(kind, row.name, d)
		c.Path, c.SetIn, c.Meaning, c.Note = "", []string{InEffect}, row.meaning, row.note
		b.add(c)
	}
}

// clipperControls adds the settings of a clipper. They have no registry or
// host-only row, so they are described here, like the bitcrush's, and checked
// against project.ClipperParamsFromValues by this package's tests.
func (b *builder) clipperControls(kind string) {
	g := pro.DefaultClipperParams()
	for _, row := range []struct {
		name, unit, meaning, note string
		min, max, def             float64
		curve                     string
		values                    []string
	}{
		{"ceiling", "dB", "the level the clip holds, in dB relative to full scale at the clipper's input; the input is ahead of the track's level, and on a master clipper directly before the last limiter it is behind the export gain", fmt.Sprintf("at mix 1: with oversample on the output can pass the ceiling by up to %g dB on fast peaks, never more (a soft clip too); with oversample off it never passes the ceiling; below mix 1 the dry part passes uncut; a limiter after the clipper holds the final peak", pro.ClipperOvershootDB), pro.ClipperMinCeilingDB, pro.ClipperMaxCeilingDB, g.CeilingDB, "linear", nil},
		{"shape", "", "hard cuts flat at the ceiling; soft leaves the line at the knee and approaches the ceiling along a tanh", "", 0, 1, 0, "enum", []string{"hard", "soft"}},
		{"knee", "dB", "how far below the ceiling a soft clip leaves the line", "soft only; with 0 a soft clip is a hard one", 0, 12, g.KneeDB, "linear", nil},
		{"oversample", "", fmt.Sprintf("on shapes the signal at twice the sample rate, which aliases less, and delays the clipper's signal by %d frames; off clips at once, aliases and adds no delay", pro.ClipperLatencyFrames), "the engine lines a clipped track up with the other tracks, with group buses fed by out and with the master chain; an aux bus fed by sends and a compressor keyed from the track are not lined up, so use off for parallel clipping on an aux bus", 0, 1, 1, "toggle", nil},
		{"mix", "", "0 is the dry signal, 1 the clipped signal", "", 0, 1, g.Mix, "linear", nil},
	} {
		d := paramdefs.Descriptor{ID: "fx.clipper." + row.name, Path: "clipper." + row.name, Source: row.name, Scope: "global", Unit: row.unit, Min: row.min, Max: row.max, Default: row.def, Curve: row.curve, Values: row.values}
		c := fromDescriptor(kind, row.name, d)
		c.Path, c.SetIn, c.Meaning, c.Note = "", []string{InEffect}, row.meaning, row.note
		b.add(c)
	}
}

// compRange states the range the compressor accepts for the three settings
// that widened: native builds take a threshold down to -60 dB, a ratio up to
// 100 and an attack as short as 0.01 ms. The registry row fx.comp.* is the
// live control of bus music in the core kernel and keeps its old range, so a
// lane on it stops at -40 dB, 20 and 0.1 ms; the track.comp.* rows take the
// new range.
func compRange(c *Control, id string) {
	lo, hi, attack := fx.CompLimits()
	const portable = "portable browser images take -40 dB, 20 and 0.1 ms"
	note := ""
	switch id {
	case "fx.comp.threshold":
		c.Min, note = number(lo), "a compressor on a track or a group bus takes down to -60 dB; the music bus's compressor takes -40 dB to 0 dB (route_min); "+portable
		c.RouteMin = map[string]float64{"bus_music": paramdefs.CompMusicBusMin("threshold")}
	case "fx.comp.ratio":
		c.Max, note = number(hi), "a compressor on a track or a group bus takes up to 100, a slope of 0.99 (nearly a limiter); the music bus's compressor takes 1 to 20 (route_max); "+portable
		c.RouteMax = map[string]float64{"bus_music": paramdefs.CompMusicBusMax("ratio")}
	case "fx.comp.attack":
		c.Min, note = number(attack), "a compressor on a track or a group bus takes down to 0.01 ms; the music bus's compressor takes 0.1 ms to 100 ms (route_min); "+portable
		c.RouteMin = map[string]float64{"bus_music": paramdefs.CompMusicBusMin("attack")}
	default:
		return
	}
	if c.Note != "" {
		c.Note += "; "
	}
	c.Note += note
}

// compKeyControls adds the key filter of a compressor on a track or a group
// bus. The settings have no registry row: they are not live, and a portable
// image refuses them. The language checks them in project.CompKeyFromValues.
func (b *builder) compKeyControls(kind string) {
	for _, row := range []struct {
		name, meaning string
		min, max      float64
	}{
		{"key_highpass", "high-pass filter on the signal that keys the compressor, or off; a second-order filter, 12 dB per octave, ahead of the compressor's own 80 Hz one-pole high-pass, so a setting under about 100 Hz adds little", 20, 2000},
		{"key_lowpass", "low-pass filter on the signal that keys the compressor, or off; a second-order filter, 12 dB per octave", 200, 20000},
	} {
		d := paramdefs.Descriptor{ID: "fx.comp." + row.name, Path: "comp." + row.name, Source: row.name, Scope: "global", Unit: "Hz", Min: row.min, Max: row.max, Curve: "log"}
		c := fromDescriptor(kind, row.name, d)
		c.Path, c.SetIn, c.Meaning, c.Default = "", []string{InEffect}, row.meaning, "off"
		c.Values = []string{"off"}
		c.Note = "off by default, which keeps the detector as it was; needs sidechain = <track>, and only a compressor on a track or a group bus takes it; not live, and portable browser images refuse it; validated by project.CompKeyFromValues and CompKeyPlacementError (project/comp.go), run by kernel/fx/pro/keyfilter.go (the owner line above names the rest of the compressor)"
		b.add(c)
	}
}
