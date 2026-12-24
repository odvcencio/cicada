//go:build !tinygo || band

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/bowed"
	"m31labs.dev/cicada/kernel/voice/brass"
	"m31labs.dev/cicada/kernel/voice/hybrid"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/sample"
)

const bandVoicesEnabled = true

// bowedProfileOffset separates bowed string profiles (16..19) from brass
// profiles (0..5) inside BrassSectionConfig.Profile so the tinygo build
// struct layout and kernelimage wire format stay completely unchanged.
const bowedProfileOffset = 16

// BrassSectionConfig configures a VoiceBrassSection track. Zero fields take
// the brass section defaults (Desks 4, Spread 0.7, CorrelationRho 0.35 via
// brass.normalizeSectionConfig). Profile is a brass.Profile value, Dynamic a
// brass.DynamicLevel value, and RankGroup a spatial.RankGroup value, kept as
// plain integers here so the field layout matches the tinygo build 1:1.
// AttackPack, when set, supplies recorded attacks crossfaded into the modeled
// section by a hybrid.AttackLayer; it never affects the tinygo build because
// the whole voice is compiled out there.
type BrassSectionConfig struct {
	Profile        uint8        `json:",omitempty"`
	Desks          uint8        `json:",omitempty"`
	Spread         float32      `json:",omitempty"`
	CorrelationRho float32      `json:",omitempty"`
	RankGroup      uint8        `json:",omitempty"`
	Dynamic        uint8        `json:",omitempty"`
	AttackPack     *PackFactory `json:"-"`
}

// BandStageConfig configures the shared spatial.SectionStage that every
// active track feeds, one rank per RankGroup. A nil Config.BandStage, or
// Enabled false, leaves the existing mix path bit-identical.
type BandStageConfig struct {
	Enabled            bool                  `json:",omitempty"`
	Seats              [4]spatial.SeatConfig `json:",omitempty"`
	Field              spatial.FieldConfig   `json:",omitempty"`
	DriveLatencyFrames int                   `json:",omitempty"`
}

type voiceSlotBandVoices struct {
	brass        *brass.Section
	bowed        *bowed.Section
	brassAttack  *hybrid.AttackLayer
	// One-frame scratch for brass/bowed ProcessStereo, which overwrites its
	// buffers. Fixed arrays keep the render path allocation-free.
	brassBufL, brassBufR [1]float32
	brassNotes           [16]int // chord scratch, stored here so no slice escapes to the heap
	brassDynamic         brass.DynamicLevel
	bowedDynamic         bowed.DynamicLevel
	brassLastVel         float32
	brassLastDyn         brass.DynamicLevel
	bowedLastDyn         bowed.DynamicLevel
	chimes               *modal.ChimeVoice
	chimeTake            uint32
	bandRankGroup        uint8
}

type engineBandStage struct {
	bandStage *spatial.SectionStage
}

func isBandVoiceKind(kind VoiceKind) bool {
	return kind == VoiceBrassSection || kind == VoiceBandChimes
}

func (e *Engine) initBandStage(cfg *Config) error {
	if cfg.BandStage == nil || !cfg.BandStage.Enabled {
		return nil
	}
	stage, err := spatial.NewSectionStage(cfg.SampleRate, cfg.BandStage.Seats, cfg.BandStage.Field, cfg.BandStage.DriveLatencyFrames)
	if err != nil {
		return engineError(err.Error())
	}
	e.bandStage = stage
	return nil
}

func (e *Engine) bandStageActive() bool {
	return e.bandStage != nil
}

func (e *Engine) resetBandStage() {
	if e.bandStage != nil {
		e.bandStage.Reset()
	}
}

func (e *Engine) processBandStageFrame(in *[4][2]float32) (float32, float32) {
	if e.bandStage == nil {
		var l, r float32
		for g := range in {
			l += in[g][0]
			r += in[g][1]
		}
		return l, r
	}
	return e.bandStage.ProcessRanks(*in)
}

func (e *Engine) trackBandRank(track int) uint8 {
	if track < 0 || track >= len(e.voices) {
		return 0
	}
	rank := e.voices[track].bandRankGroup
	if rank > 3 {
		rank = 3
	}
	return rank
}

func (e *Engine) setDrumBandRank(track int) {
	if track < 0 || track >= len(e.voices) {
		return
	}
	e.voices[track].bandRankGroup = uint8(spatial.RankBattery)
}

// bandDriveStaticEligible reports whether no route or macro targets the
// legacy drive insert's shape or mix on this track, so its static-shape
// fast path (which assumes a fixed shape at mix 1) may be engaged.
func bandDriveStaticEligible(cfg *Config, track int) bool {
	for _, route := range cfg.Routes {
		if int(route.Track) == track && (route.Param == uint16(kernel.ParamFxDriveShape) || route.Param == uint16(kernel.ParamFxDriveMix)) {
			return false
		}
	}
	for _, mapping := range cfg.MacroMappings {
		if int(mapping.Track) == track && (mapping.Param == uint16(kernel.ParamFxDriveShape) || mapping.Param == uint16(kernel.ParamFxDriveMix)) {
			return false
		}
	}
	return true
}

func (e *Engine) initBandVoice(track int, spec *TrackConfig, cfg *Config) (int, error) {
	v := &e.voices[track]
	var bc *BrassSectionConfig
	if spec.Brass != nil {
		bc = spec.Brass
		if bc.RankGroup > 3 {
			return 0, engineError("band rank group is out of range")
		}
	}
	switch spec.Kind {
	case VoiceBrassSection:
		profile := uint8(brass.ProfileTrumpet)
		desks := 0
		var spread float32
		var rho float32
		dyn := uint8(brass.DynamicMF)
		v.bandRankGroup = 0 // RankLead
		if bc != nil {
			profile = bc.Profile
			desks = int(bc.Desks)
			spread = bc.Spread
			rho = bc.CorrelationRho
			dyn = bc.Dynamic
			v.bandRankGroup = bc.RankGroup
		}
		seed := uint64(cfg.Seed) ^ uint64(track+1)*0x9e3779b97f4a7c15 ^ uint64(profile)<<32
		if profile >= bowedProfileOffset {
			sectionCfg := bowed.SectionConfig{Desks: desks, Spread: spread, CorrelationRho: rho}
			section, err := bowed.NewSection(cfg.SampleRate, bowed.Profile(profile-bowedProfileOffset), sectionCfg, seed)
			if err != nil {
				return 0, engineError(err.Error())
			}
			v.bowed = section
			v.bowedDynamic = bowed.DynamicLevel(dyn)
			v.bowedLastDyn = v.bowedDynamic
			v.brassLastVel = 0.75
			if desks <= 0 {
				desks = 4
			}
			if desks > bowed.MaxSectionDesks {
				desks = bowed.MaxSectionDesks
			}
			return desks, nil
		}
		sectionCfg := brass.SectionConfig{Desks: desks, Spread: spread, CorrelationRho: rho}
		v.brassDynamic = brass.DynamicLevel(dyn)
		section, err := brass.NewSection(cfg.SampleRate, brass.Profile(profile), sectionCfg, seed)
		if err != nil {
			return 0, engineError(err.Error())
		}
		v.brass = section
		v.brassLastDyn = v.brassDynamic
		v.brassLastVel = 0.75
		if bc != nil && bc.AttackPack != nil {
			inst, err := sample.NewInstrument(cfg.SampleRate, bc.AttackPack.Zones, bc.AttackPack.Config)
			if err != nil {
				return 0, err
			}
			layer, err := hybrid.NewAttackLayer(cfg.SampleRate, inst, hybrid.Config{})
			if err != nil {
				return 0, engineError(err.Error())
			}
			v.brassAttack = layer
		}
		if desks <= 0 {
			desks = 4
		}
		if desks > brass.MaxSectionDesks {
			desks = brass.MaxSectionDesks
		}
		return desks, nil
	case VoiceBandChimes:
		v.bandRankGroup = 3 // RankBattery
		if bc != nil {
			v.bandRankGroup = bc.RankGroup
		}
		v.chimes = modal.NewChimeVoice(cfg.SampleRate)
		v.chimeTake = 0
		return 8, nil
	default:
		return 0, engineError("unknown band voice kind")
	}
}

func (e *Engine) renderBandVoice(v *voiceSlot) (float32, float32, uint16) {
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			v.brassBufL[0], v.brassBufR[0] = 0, 0
			v.bowed.ProcessStereo(v.brassBufL[:], v.brassBufR[:])
			return v.brassBufL[0], v.brassBufR[0], 0
		}
		if v.brass == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		v.brassBufL[0], v.brassBufR[0] = 0, 0
		v.brass.ProcessStereo(v.brassBufL[:], v.brassBufR[:])
		left, right := v.brassBufL[0], v.brassBufR[0]
		if v.brassAttack != nil {
			left, right = v.brassAttack.MixFrame(left, right)
		}
		return left, right, 0
	case VoiceBandChimes:
		if v.chimes == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		s := v.chimes.Next()
		return s, s, 0
	default:
		return 0, 0, FaultVoiceUnsupported
	}
}

func bandVoiceVel(vel float32) float32 {
	if vel < 0 {
		vel = 0
	} else if vel > 1 {
		vel = 1
	}
	return 0.50 + float32(0.50*vel)
}

func bandNoteEdge(pressure, vel float32) float32 {
	e := pressure * (0.50 + float32(0.50*vel))
	if e < 0 {
		return 0
	}
	if e > 1 {
		return 1
	}
	return e
}

func bandNotePressure(dyn brass.DynamicLevel, vel float32, accent bool) float32 {
	if vel < 0 {
		vel = 0
	} else if vel > 1 {
		vel = 1
	}
	p := float32(dyn.Pressure() * (0.82 + float32(0.18*vel)))
	if accent {
		p += 0.06
	}
	if p < 0.20 {
		p = 0.20
	}
	if p > 1 {
		p = 1
	}
	return p
}

// bandNoteDynamic modulates around base using note velocity and accent
// while honoring p and mf baselines when unaccented.
func bandNoteDynamic(base brass.DynamicLevel, vel float32, accent bool) brass.DynamicLevel {
	level := int(base)
	if accent {
		level++
		if vel >= 0.80 || base >= brass.DynamicF {
			level = int(brass.DynamicFF)
		}
	} else if vel < 0.35 {
		level--
	} else if vel >= 0.95 {
		level += 2
	} else if vel >= 0.85 {
		level++
	}
	if level < int(brass.DynamicP) {
		level = int(brass.DynamicP)
	}
	if level > int(brass.DynamicFF) {
		level = int(brass.DynamicFF)
	}
	return brass.DynamicLevel(level)
}

func bowedNoteDynamic(base bowed.DynamicLevel, vel float32, accent bool) bowed.DynamicLevel {
	return bowed.DynamicLevel(bandNoteDynamic(brass.DynamicLevel(base), vel, accent))
}

func (e *Engine) applyBandVoiceExpression(track int, params seq.Expression) {
	v := &e.voices[track]
	if v.kind != VoiceBrassSection || (v.brass == nil && v.bowed == nil) {
		return
	}
	if v.bowed != nil {
		dyn := v.bowedLastDyn
		pressure := dyn.Pressure()
		baseP := dyn.Pressure()
		var bendCents float32
		timbreOverride := false
		var edge float32
		if params.Set {
			if params.Pressure > 0 {
				p := params.Pressure
				if p > 1 {
					p = 1
				}
				pressure = float32(0.55*baseP) + float32(0.45*p)
				if p > baseP+0.25 {
					switch {
					case p >= 0.85:
						dyn = bowed.DynamicFF
					case p >= 0.65 && dyn < bowed.DynamicF:
						dyn = bowed.DynamicF
					case p >= 0.40 && dyn < bowed.DynamicMF:
						dyn = bowed.DynamicMF
					}
				} else if p < 0.18 && dyn > bowed.DynamicP {
					dyn--
				}
			}
			if params.Timbre != 0.5 {
				timbreOverride = true
				edge = params.Timbre
				if edge < 0 {
					edge = 0
				} else if edge > 1 {
					edge = 1
				}
			}
			bendCents = params.PitchCents
		}
		if !timbreOverride {
			if params.Timbre == 0.5 {
				edge = float32(0.60*bandNoteEdge(baseP, v.brassLastVel)) + float32(0.40*bandNoteEdge(pressure, v.brassLastVel))
			} else {
				edge = bandNoteEdge(pressure, v.brassLastVel)
			}
		}
		v.bowed.SetExpression(dyn, pressure, edge, bendCents)
		return
	}
	dyn := v.brassLastDyn
	pressure := dyn.Pressure()
	baseP := dyn.Pressure()
	var bendCents float32
	timbreOverride := false
	var edge float32
	if params.Set {
		if params.Pressure > 0 {
			p := params.Pressure
			if p > 1 {
				p = 1
			}
			pressure = float32(0.55*baseP) + float32(0.45*p)
			if p > baseP+0.25 {
				switch {
				case p >= 0.85:
					dyn = brass.DynamicFF
				case p >= 0.65 && dyn < brass.DynamicF:
					dyn = brass.DynamicF
				case p >= 0.40 && dyn < brass.DynamicMF:
					dyn = brass.DynamicMF
				}
			} else if p < 0.18 && dyn > brass.DynamicP {
				dyn--
			}
		}
		if params.Timbre != 0.5 {
			timbreOverride = true
			edge = params.Timbre
			if edge < 0 {
				edge = 0
			} else if edge > 1 {
				edge = 1
			}
		}
		bendCents = params.PitchCents
	}
	if !timbreOverride {
		if params.Timbre == 0.5 {
			edge = float32(0.60*bandNoteEdge(baseP, v.brassLastVel)) + float32(0.40*bandNoteEdge(pressure, v.brassLastVel))
		} else {
			edge = bandNoteEdge(pressure, v.brassLastVel)
		}
	}
	v.brass.SetExpression(dyn, pressure, edge, bendCents)
}

func (e *Engine) noteOnBandVoice(v *voiceSlot, note, velocity uint8, slide, accent bool) error {
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			vel := float32(velocity) / 127
			dyn := bowedNoteDynamic(v.bowedDynamic, vel, accent)
			v.brassLastVel = vel
			v.bowedLastDyn = dyn
			v.bowed.SetExpression(dyn, dyn.Pressure(), bandNoteEdge(dyn.Pressure(), vel), 0)
			effVel := bandVoiceVel(vel)
			v.brassNotes[0] = int(note)
			if slide {
				v.bowed.JoinChord(v.brassNotes[:1])
			} else {
				v.bowed.BeginChord(v.brassNotes[:1], effVel)
			}
			return nil
		}
		if v.brass == nil {
			return engineError("brass section is not initialized")
		}
		vel := float32(velocity) / 127
		dyn := bandNoteDynamic(v.brassDynamic, vel, accent)
		v.brassLastVel = vel
		v.brassLastDyn = dyn
		p := bandNotePressure(dyn, vel, accent)
		v.brass.SetExpression(dyn, p, bandNoteEdge(p, vel), 0)
		effVel := bandVoiceVel(vel)
		if slide {
			v.brassNotes[0] = int(note)
			v.brass.JoinChord(v.brassNotes[:1])
		} else {
			v.brassNotes[0] = int(note)
			v.brass.BeginChord(v.brassNotes[:1], effVel)
			if v.brassAttack != nil {
				v.brassAttack.Trigger(note, velocity, false, v.pan)
			}
		}
		return nil
	case VoiceBandChimes:
		if v.chimes == nil {
			return engineError("chime voice is not initialized")
		}
		take := v.chimeTake
		v.chimeTake++
		v.chimes.TriggerTake(int(note), float32(velocity)/127, 4, take)
		return nil
	default:
		return engineError("unsupported band voice")
	}
}

func (e *Engine) noteOnBandVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	v := &e.voices[track]
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
			if p.playingPitchCount == 0 {
				p.playingPitches[0], p.playingPitchCount = event.Note, 1
			}
			for n := uint8(0); n < p.playingPitchCount; n++ {
				v.brassNotes[n] = int(p.playingPitches[n])
			}
			count := int(p.playingPitchCount)
			vel := float32(event.Velocity) / 127
			dyn := bowedNoteDynamic(v.bowedDynamic, vel, event.Accent)
			v.brassLastVel = vel
			v.bowedLastDyn = dyn
			v.bowed.SetExpression(dyn, dyn.Pressure(), bandNoteEdge(dyn.Pressure(), vel), 0)
			effVel := bandVoiceVel(vel)
			if event.Slide {
				v.bowed.JoinChord(v.brassNotes[:count])
			} else {
				v.bowed.BeginChord(v.brassNotes[:count], effVel)
			}
			return true
		}
		if v.brass == nil {
			e.fault(FaultScheduledNote)
			return false
		}
		p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
		if p.playingPitchCount == 0 {
			p.playingPitches[0], p.playingPitchCount = event.Note, 1
		}
		for n := uint8(0); n < p.playingPitchCount; n++ {
			v.brassNotes[n] = int(p.playingPitches[n])
		}
		count := int(p.playingPitchCount)
		vel := float32(event.Velocity) / 127
		dyn := bandNoteDynamic(v.brassDynamic, vel, event.Accent)
		v.brassLastVel = vel
		v.brassLastDyn = dyn
		p := bandNotePressure(dyn, vel, event.Accent)
		v.brass.SetExpression(dyn, p, bandNoteEdge(p, vel), 0)
		effVel := bandVoiceVel(vel)
		if event.Slide {
			v.brass.JoinChord(v.brassNotes[:count])
		} else {
			v.brass.BeginChord(v.brassNotes[:count], effVel)
			if v.brassAttack != nil {
				v.brassAttack.Trigger(event.Note, event.Velocity, false, v.pan)
			}
		}
		return true
	case VoiceBandChimes:
		if v.chimes == nil {
			e.fault(FaultScheduledNote)
			return false
		}
		p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
		if p.playingPitchCount == 0 {
			p.playingPitches[0], p.playingPitchCount = event.Note, 1
		}
		notes := p.playingPitches
		vel := float32(event.Velocity) / 127
		// Non-destructive across notes: every pitch strikes its own slot
		// and keeps ringing through the others.
		for n := uint8(0); n < p.playingPitchCount; n++ {
			take := v.chimeTake
			v.chimeTake++
			v.chimes.TriggerTake(int(notes[n]), vel, 4, take)
		}
		return true
	default:
		e.fault(FaultScheduledNote)
		return false
	}
}

func (e *Engine) releaseBandVoicePattern(track int) {
	v, p := &e.voices[track], &e.patterns[track]
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			v.bowed.Release(false)
		}
		if v.brass != nil {
			v.brass.Release(false)
		}
		if v.brassAttack != nil {
			v.brassAttack.NoteOff()
		}
	case VoiceBandChimes:
		if v.chimes != nil {
			v.chimes.ConductorCutoff(100)
		}
	}
	p.playingPitchCount = 0
}

func (e *Engine) noteOffBandVoice(v *voiceSlot, lane uint16) {
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			v.bowed.Release(false)
		}
		if v.brass != nil {
			v.brass.Release(false)
		}
		if v.brassAttack != nil {
			v.brassAttack.NoteOff()
		}
	case VoiceBandChimes:
		// The chime voice has no per-note release; a pitch-specific
		// note-off leaves other ringing strikes untouched, and only an
		// all-notes-off conducts the cutoff.
		if lane == 0xffff && v.chimes != nil {
			v.chimes.ConductorCutoff(100)
		}
	}
}

func (e *Engine) resetBandVoice(v *voiceSlot) {
	switch v.kind {
	case VoiceBrassSection:
		if v.bowed != nil {
			v.bowed.Reset()
			v.bowedLastDyn = v.bowedDynamic
		}
		if v.brass != nil {
			v.brass.Reset()
		}
		if v.brassAttack != nil {
			v.brassAttack.Reset()
		}
		v.brassLastDyn = v.brassDynamic
		v.brassLastVel = 0
	case VoiceBandChimes:
		if v.chimes != nil {
			v.chimes.Reset()
		}
		v.chimeTake = 0
	}
}
