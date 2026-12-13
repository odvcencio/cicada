package liveplay

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/cmd"
)

type liveControlGroup struct {
	Owner, Track string
	Controls     cmd.Command
	Dirty        bool
}

// BindNoteGroupOwner joins a held, owned note to a separate shared layer.
// The binding never changes the note's own controls or its gate.
func (p *Player) BindNoteGroupOwner(track string, noteID uint16, owner, group string) error {
	return p.At(0).BindNoteGroupOwner(track, noteID, owner, group)
}

func (l LiveInput) BindNoteGroupOwner(track string, noteID uint16, owner, group string) error {
	p := l.player
	if noteID == 0 || noteID == 65535 || owner == "" || len(owner) > 1024 {
		return fmt.Errorf("invalid live group note owner")
	}
	if err := p.validateLiveGroup(track, group); err != nil {
		return err
	}
	return p.queueOwnedNoteAt(noteInput{ID: owner, Track: track, NoteID: noteID, Group: group, BindGroup: true}, p.noteEpoch.Load(), l.ts)
}

// GroupExpressionOwner keeps shared controls addressable while voices release.
// Only an existing binding can admit controls; a snapshot cannot create one.
func (p *Player) GroupExpressionOwner(track, owner string, pitch, pressure, timbre float32) error {
	return p.At(0).GroupExpressionOwner(track, owner, pitch, pressure, timbre)
}

func (l LiveInput) GroupExpressionOwner(track, owner string, pitch, pressure, timbre float32) error {
	p := l.player
	if err := p.validateLiveGroup(track, owner); err != nil {
		return err
	}
	if _, kind, ok := findTrack(p.trackNames.Load(), track); ok && kind == "sampler" && timbre != .5 {
		return fmt.Errorf("CICADA-UNSUPPORTED: sampler timbre expression is not supported")
	}
	c := cmd.Command{Op: cmd.OpSetLiveGroup, Index: 1, Arg0: math.Float32bits(pitch), Arg1: math.Float32bits(pressure), Pad: math.Float32bits(timbre)}
	if err := c.Validate(1); err != nil {
		return err
	}
	return p.queueOwnedNoteAt(noteInput{Track: track, Group: owner, PitchCents: pitch, Pressure: pressure, Timbre: timbre}, p.noteEpoch.Load(), l.ts)
}

func (p *Player) validateLiveGroup(track, owner string) error {
	if owner == "" || len(owner) > 1024 {
		return fmt.Errorf("invalid live group owner")
	}
	_, kind, found := findTrack(p.trackNames.Load(), track)
	if !found || kind != "acid" && kind != "graph" && kind != "poly" && kind != "sampler" {
		return fmt.Errorf("track %q does not support shared expression", track)
	}
	return nil
}

func (p *Player) pruneLiveGroups() {
	for i := range p.liveGroups[:p.liveGroupLimit] {
		group := &p.liveGroups[i]
		if group.Controls.Op != 0 && !p.current.Engine.LiveGroupActive(group.Controls.Track, uint16(i+1)) {
			*group = liveControlGroup{}
		}
	}
	for p.liveGroupLimit > 0 && p.liveGroups[p.liveGroupLimit-1].Controls.Op == 0 {
		p.liveGroupLimit--
	}
}

func (p *Player) queueLiveGroup(track uint8, input noteInput, frame int) {
	var held *noteInput
	if input.BindGroup {
		for i := range p.heldNotes {
			note := &p.heldNotes[i]
			if p.heldOrder[i] != 0 && note.ID == input.ID && note.Track == input.Track && note.NoteID == input.NoteID {
				held = note
				break
			}
		}
		if held == nil {
			return
		}
	}
	index, free := -1, -1
	for i := range p.liveGroups[:p.liveGroupLimit] {
		group := &p.liveGroups[i]
		if group.Owner == input.Group && group.Track == input.Track {
			index = i
			break
		}
		if free < 0 && group.Controls.Op == 0 {
			free = i
		}
	}
	if index < 0 {
		if free < 0 && p.liveGroupLimit < len(p.liveGroups) {
			free = p.liveGroupLimit
		}
		if held == nil || free < 0 {
			return
		}
		index = free
		p.liveGroupLimit = max(p.liveGroupLimit, index+1)
		p.liveGroups[index] = liveControlGroup{Owner: input.Group, Track: input.Track, Controls: cmd.Command{Op: cmd.OpSetLiveGroup, Track: track, Index: uint16(index + 1), Pad: math.Float32bits(.5)}}
	}
	group := &p.liveGroups[index]
	if held != nil {
		p.pushLiveAt(cmd.Command{Op: cmd.OpBindNoteGroup, Track: track, Index: held.KernelID, Arg0: uint32(index + 1)}, frame, input.Track)
	} else {
		group.Controls.Arg0, group.Controls.Arg1, group.Controls.Pad = math.Float32bits(input.PitchCents), math.Float32bits(input.Pressure), math.Float32bits(input.Timbre)
		p.pushLiveAt(group.Controls, frame, input.Track)
	}
}
