package project

import (
	"fmt"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
)

// insertSlotRate is the sample rate at which an effect is built to find out
// what it holds. Every rate gives the same settings.
const insertSlotRate = 48_000

// insertSlot is the answer of resolveInsertSlot.
type insertSlot struct {
	descriptor paramdefs.Descriptor
	track      int // index of the track that inserts the effect
	stage      int // position of the effect in that track's insert chain
}

// resolveInsertSlot finds the slot row that moves a setting of an effect
// inserted on a track, by the effect's position in the track's insert chain.
// It returns a refusal, naming what failed and what to write, when the effect
// has no slot: it sits on more than one track or on the music bus, twice on
// one track, its kind has no live controls, or the setting is not one of them.
// The by-kind rows (resolved before this) keep answering what they always did.
func resolveInsertSlot(p *Project, effect Effect, setting string) (insertSlot, string) {
	kind := semanticEffectKind(effect)
	if paramdefs.InsertKindControls(kind) == nil {
		return insertSlot{}, paramdefs.InsertKindRefusal(effect.ID, kind)
	}
	var owners []string
	trackIndex := -1
	for i, track := range p.Tracks {
		for _, name := range mixerInsertIDs(track.Mixer) {
			if name == effect.ID {
				owners = append(owners, track.ID)
				trackIndex = i
				break
			}
		}
	}
	if kind == "comp" && (musicHasInsert(p, effect.ID) || len(owners) > 1) {
		// The compressor's refusals keep the text they have had since the
		// by-kind rows arrived.
		return insertSlot{}, "track insert controls are saved and recompiled; live automation is unavailable" + compInsertRefusalDetail(p, effect.ID, kind, setting)
	}
	switch {
	case musicHasInsert(p, effect.ID):
		return insertSlot{}, paramdefs.InsertMusicBusRefusal(effect.ID)
	case len(owners) != 1:
		return insertSlot{}, paramdefs.InsertOwnerRefusal(effect.ID, owners) + trackSpellingHint(kind, owners)
	}
	chain := mixerInsertIDs(p.Tracks[trackIndex].Mixer)
	stage := -1
	for i, name := range chain {
		if name != effect.ID {
			continue
		}
		if stage >= 0 {
			return insertSlot{}, paramdefs.InsertTwiceRefusal(effect.ID, owners[0])
		}
		stage = i
	}
	config, _, err := compileTrackEffectWithSidechain(effect, insertSlotRate)
	if err != nil {
		return insertSlot{}, fmt.Sprintf("effect %s does not compile, so it has no live controls: %v", effect.ID, err)
	}
	count, why := engine.InsertSlotControls(config)
	if count == 0 {
		return insertSlot{}, fmt.Sprintf("effect %s has no live controls: %s", effect.ID, why)
	}
	control, ok := paramdefs.InsertControlIndex(kind, setting)
	if !ok || control >= count {
		return insertSlot{}, paramdefs.InsertSettingRefusal(effect.ID, kind, setting)
	}
	if stage >= paramdefs.InsertSlotStages {
		return insertSlot{}, fmt.Sprintf("effect %s is stage %d of the insert chain of track %s, and only the first %d stages have live controls", effect.ID, stage+1, owners[0], paramdefs.InsertSlotStages)
	}
	descriptor, ok := paramdefs.InsertSlotDescriptor(kind, stage, control)
	if !ok {
		return insertSlot{}, paramdefs.InsertSettingRefusal(effect.ID, kind, setting)
	}
	return insertSlot{descriptor: descriptor, track: trackIndex, stage: stage}, ""
}

// trackSpellingHint says how to move one track's copy of a shared effect, when
// the kind has by-kind rows that the track's name addresses.
func trackSpellingHint(kind string, owners []string) string {
	example := map[string]string{"eq": "eq_frequency", "drive": "drive_gain", "comp": "comp_threshold", "ampcab": "amp_drive", "chorus": "chorus_rate"}[kind]
	if example == "" || len(owners) == 0 {
		return ""
	}
	return fmt.Sprintf("; or address one track's copy by the track's name, such as %s.%s", owners[0], example)
}

// insertLiveAddresses lists the live settings of an effect inserted on a track
// under the effect's own name (glue.threshold), as the track's row, with the
// value the score writes. A setting whose control is a by-kind row (track.comp.*)
// lists that row, a slot setting lists the slot row; both carry the owning
// track, so a host can restore them after a preview. A compressor's automatic
// makeup lists no number.
func insertLiveAddresses(p *Project, effect Effect, kind string) []ParamAddress {
	config, _, err := compileTrackEffectWithSidechain(effect, insertSlotRate)
	if err != nil {
		return nil
	}
	values, numbers := engine.InsertSlotValues(config)
	var out []ParamAddress
	for control, setting := range paramdefs.InsertKindControls(kind) {
		address := effect.ID + "." + setting.Name
		resolved, err := ResolveParameterPath(p, address)
		if err != nil || resolved.OwnerKind != "track" {
			continue
		}
		var value any
		if numbers[control] {
			value = values[control]
		}
		out = append(out, ParamAddress{Address: address, Param: resolved.Descriptor.ID, Track: p.Tracks[resolved.Track].ID, Value: value})
	}
	return out
}

// IsInsertSlotID reports whether a kernel row is one of the track insert slots.
func IsInsertSlotID(id kernel.ParamID) bool { return engine.IsInsertSlotParam(id) }

// TrackInsertNames lists the effects of a track's insert chain, in order, as the
// engine builds the chain: stage i of the track's insert slots is entry i.
func TrackInsertNames(p *Project, track int) []string {
	if p == nil || track < 0 || track >= len(p.Tracks) {
		return nil
	}
	return append([]string(nil), mixerInsertIDs(p.Tracks[track].Mixer)...)
}

// InsertSlotDefault is the value an effect's setting has when the score does not
// write it: the kind's default, or the value the track insert plays instead (an
// inserted delay or reverb with no mix plays 0.25). A knob's reset writes it.
func InsertSlotDefault(p *Project, effectID, setting string) (float64, bool) {
	if p == nil {
		return 0, false
	}
	for _, effect := range p.Effects {
		if effect.ID != effectID {
			continue
		}
		control, ok := paramdefs.InsertControlIndex(semanticEffectKind(effect), setting)
		if !ok {
			return 0, false
		}
		bare := effect
		bare.Params = map[string]Value{}
		for name, value := range effect.Params {
			if name != setting {
				bare.Params[name] = value
			}
		}
		config, _, err := compileTrackEffectWithSidechain(bare, insertSlotRate)
		if err != nil {
			return 0, false
		}
		values, numbers := engine.InsertSlotValues(config)
		return values[control], numbers[control]
	}
	return 0, false
}

// insertBusSlot is the answer of resolveBusInsertSlot.
type insertBusSlot struct {
	descriptor paramdefs.Descriptor
	bus        int    // index among the group buses (the music and sfx buses are not counted)
	busID      string // the bus's name
	stage      int    // position of the effect in the bus's insert chain
}

// groupBusIndex counts the group buses of the project in declaration order,
// as the engine's bus list is built, and finds the bus named id.
func groupBusIndex(p *Project, id string) (int, bool) {
	index := 0
	for _, bus := range p.Buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		if bus.ID == id {
			return index, true
		}
		index++
	}
	return 0, false
}

// resolveBusInsertSlot finds the slot row that moves a setting of an effect
// inserted on exactly one group bus, by the effect's position in the bus's
// insert chain. A bus has no older by-kind rows for insert settings, so every
// live setting is a slot. It returns a refusal, naming the effect and what to
// write, when there is none.
func resolveBusInsertSlot(p *Project, effect Effect, setting string) (insertBusSlot, string) {
	kind := semanticEffectKind(effect)
	if paramdefs.InsertKindControls(kind) == nil {
		return insertBusSlot{}, paramdefs.InsertKindRefusal(effect.ID, kind)
	}
	var buses, tracks []string
	var owner *Bus
	for i := range p.Buses {
		bus := &p.Buses[i]
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		for _, name := range mixerInsertIDs(bus.Mixer) {
			if name == effect.ID {
				buses = append(buses, bus.ID)
				owner = bus
				break
			}
		}
	}
	for _, track := range p.Tracks {
		for _, name := range mixerInsertIDs(track.Mixer) {
			if name == effect.ID {
				tracks = append(tracks, track.ID)
				break
			}
		}
	}
	if musicHasInsert(p, effect.ID) || len(buses) != 1 || len(tracks) > 0 {
		places := paramdefs.InsertBusOwnerRefusal(effect.ID, buses, tracks)
		if musicHasInsert(p, effect.ID) {
			places = paramdefs.InsertMusicBusRefusal(effect.ID)
		}
		return insertBusSlot{}, places
	}
	chain := mixerInsertIDs(owner.Mixer)
	stage := -1
	for i, name := range chain {
		if name == effect.ID {
			if stage >= 0 {
				return insertBusSlot{}, paramdefs.InsertTwiceRefusal(effect.ID, owner.ID)
			}
			stage = i
		}
	}
	config, _, err := compileTrackEffectWithSidechain(effect, insertSlotRate)
	if err != nil {
		return insertBusSlot{}, fmt.Sprintf("effect %s does not compile, so it has no live controls: %v", effect.ID, err)
	}
	count, why := engine.InsertSlotControls(config)
	if count == 0 {
		return insertBusSlot{}, fmt.Sprintf("effect %s has no live controls: %s", effect.ID, why)
	}
	control, ok := paramdefs.InsertControlIndex(kind, setting)
	if !ok || control >= count {
		return insertBusSlot{}, paramdefs.InsertSettingRefusal(effect.ID, kind, setting)
	}
	if stage >= paramdefs.InsertSlotStages {
		return insertBusSlot{}, fmt.Sprintf("effect %s is stage %d of the insert chain of bus %s, and only the first %d stages have live controls", effect.ID, stage+1, owner.ID, paramdefs.InsertSlotStages)
	}
	index, _ := groupBusIndex(p, owner.ID)
	descriptor, ok := paramdefs.InsertBusSlotDescriptor(kind, stage, control)
	if !ok {
		return insertBusSlot{}, paramdefs.InsertSettingRefusal(effect.ID, kind, setting)
	}
	return insertBusSlot{descriptor: descriptor, bus: index, busID: owner.ID, stage: stage}, ""
}

// insertBusLiveAddresses lists the live settings of an effect inserted on a
// group bus under the effect's name, as the bus's slot rows with the values
// the score writes. Bus addresses carry no track, as the bus level's do.
func insertBusLiveAddresses(p *Project, effect Effect, kind string) []ParamAddress {
	config, _, err := compileTrackEffectWithSidechain(effect, insertSlotRate)
	if err != nil {
		return nil
	}
	values, numbers := engine.InsertSlotValues(config)
	var out []ParamAddress
	for control, setting := range paramdefs.InsertKindControls(kind) {
		address := effect.ID + "." + setting.Name
		resolved, err := ResolveParameterPath(p, address)
		if err != nil || resolved.OwnerKind != "bus" || !paramdefs.IsInsertBusSlot(resolved.Descriptor) {
			continue
		}
		var value any
		if numbers[control] {
			value = values[control]
		}
		out = append(out, ParamAddress{Address: address, Param: resolved.Descriptor.ID, Value: value})
	}
	return out
}

// BusInsertNames lists the effects of a group bus's insert chain, in order, as
// the engine builds it: stage i of the bus's slots is entry i.
func BusInsertNames(p *Project, bus int) []string {
	index := 0
	for i := range p.Buses {
		if p.Buses[i].ID == "music" || p.Buses[i].ID == "sfx" {
			continue
		}
		if index == bus {
			return append([]string(nil), mixerInsertIDs(p.Buses[i].Mixer)...)
		}
		index++
	}
	return nil
}

// GroupBusNames lists the group buses' names in the engine's order.
func GroupBusNames(p *Project) []string {
	var names []string
	for _, bus := range p.Buses {
		if bus.ID != "music" && bus.ID != "sfx" {
			names = append(names, bus.ID)
		}
	}
	return names
}
