package scoreaudition

import (
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/project"
)

// keyOnlyTracks reports, for each track of p, whether the track is a key
// only: it plays into a compressor's sidechain (or nowhere) and no part of its
// signal reaches the mix. Such a track is a "ghost trigger": the engine reads
// a compressor's key from the track's own signal after its fader and before
// its routing, so a track routed only to a muted group bus still keys and is
// never heard.
//
// A track is key only when every output path of it ends at a muted bus. The
// output paths come from the project model:
//
//  1. its out (Mixer.Bus): "music" and "sfx" are heard; a group bus is heard
//     when it is audible (rule 4); an out that names no known bus is heard;
//  2. each send of the track to a group bus (Mixer.Sends with a positive
//     numeric level), by the same test as its out;
//  3. each send of the track to a delay or reverb return (a send whose target
//     is not a group bus, with a positive level, and the legacy SendA and
//     SendB gains): the return is heard, so the track is not key only;
//  4. a group bus is audible when it is not muted and its out is heard (rule
//     1 applied to the bus), or any of its sends to a group bus is audible, or
//     it sends to a return (Mixer.Sends to a non-bus with a positive level,
//     SendA, SendB). A muted bus outputs nothing and sends nothing, so
//     nothing reached through it counts. `mute = on` cannot be lifted: a lane
//     and a scene setting on it are refused.
//  5. A level that is written as silent can still be raised while the song
//     plays. A send written at 0 (or not written), and a bus at `level = off`
//     (the project stores it as Mute with Level text "off"), count as heard
//     only when something can move that very level. The language lets these
//     reach a track's send to a return and a bus's level:
//     - an `automate` lane (Project.Automation[].Path), with dB points for a
//     bus level;
//     - a scene setting (Project.Scenes[].Settings[].Path);
//     - a live macro mapping (Project.Live.Macros[].Mappings());
//     - a MIDI mapping (Project.MIDI.Maps[].Target);
//     - a modulation route (Project.Routes[].Target), for a track's send only:
//     a route to a bus level is refused ("routes reach track mixer and voice
//     parameters").
//     A bus's own send to a return is not live and no lane, setting, macro or
//     route reaches it (the registry marks it not live). Live layers and
//     states switch tracks and scenes, not levels, and are not read. Each path
//     is resolved with project.ResolveParameterPath, so an alias such as
//     `trig.send.verb` is matched by what it controls (mix.send_a, mix.send_b,
//     mix.bus.level) and not by its spelling. A path that does not resolve is
//     ignored: the project refused it.
//
// A track that has no routing to a muted bus (a track on "music") is not key
// only. A track muted at its own fader is not key only either: this reports
// routing, and a muted track does not key a compressor.
func keyOnlyTracks(p *project.Project) []bool {
	out := make([]bool, len(p.Tracks))
	buses := map[string]project.Bus{}
	for _, b := range p.Buses {
		if b.ID != "music" && b.ID != "sfx" {
			buses[b.ID] = b
		}
	}
	if len(buses) == 0 {
		return out
	}
	// audible[id]: 0 unknown, 1 in progress (a cycle counts as silent), 2 heard,
	// 3 not heard.
	state := map[string]int{}
	raisedSend, raisedBus := raisedLevels(p)
	var busHeard func(id string) bool
	// destHeard reports whether a signal sent to or routed out to dest is heard.
	destHeard := func(dest string) bool {
		if _, ok := buses[dest]; ok {
			return busHeard(dest)
		}
		return true // music, sfx, master, or a name that no group bus holds
	}
	busHeard = func(id string) bool {
		switch state[id] {
		case 2:
			return true
		case 3, 1:
			return false
		}
		state[id] = 1
		b := buses[id]
		heard := false
		switch {
		case b.Mixer.Mute && !(b.Mixer.Level != nil && b.Mixer.Level.Text == "off" && raisedBus[id]):
			// muted, or off with nothing that can raise it: silent, and it sends nothing
		default:
			heard = destHeard(busOutOf(b))
			heard = heard || sendsHeard(b.Mixer, false, destHeard)
		}
		if heard {
			state[id] = 2
		} else {
			state[id] = 3
		}
		return heard
	}
	for ti, track := range p.Tracks {
		m := track.Mixer
		dest := m.Bus
		if dest == "" {
			dest = "music"
		}
		if _, routed := buses[dest]; !routed {
			continue // out is music or sfx: heard
		}
		if destHeard(dest) || sendsHeard(m, raisedSend[track.ID], destHeard) {
			continue
		}
		out[ti] = true
	}
	return out
}

// busOutOf returns the destination of a group bus: its out, or "music".
func busOutOf(b project.Bus) string {
	if b.Mixer.Out != nil && *b.Mixer.Out != "" {
		return *b.Mixer.Out
	}
	return "music"
}

// sendsHeard reports whether any send of m reaches a heard destination: a
// send to a return is heard when its level is above zero, and a send to a
// group bus is heard when that bus is (destHeard). A send with no numeric
// level is left out, as the compiler leaves it out.
func sendsHeard(m project.Mixer, raised bool, destHeard func(string) bool) bool {
	if raised || m.SendA > 0 || m.SendB > 0 {
		return true
	}
	for _, send := range m.Sends {
		if send.Level.Number == nil {
			continue
		}
		g := *send.Level.Number
		if send.Level.Unit == "db" {
			g = paramdefs.SendGainFromDB(g)
		}
		if g <= 0 {
			continue
		}
		if destHeard(send.To) {
			return true
		}
	}
	return false
}

// raisedLevels returns the tracks whose send to a return can be moved while
// the song plays, and the group buses whose level can be (rule 5 above).
func raisedLevels(p *project.Project) (sends, buses map[string]bool) {
	sends, buses = map[string]bool{}, map[string]bool{}
	note := func(path string) {
		r, err := project.ResolveParameterPath(p, path)
		if err != nil {
			return
		}
		switch {
		case r.OwnerKind == "track" && (r.Descriptor.ID == "mix.send_a" || r.Descriptor.ID == "mix.send_b"):
			sends[r.Owner] = true
		case r.OwnerKind == "bus" && r.Descriptor.ID == "mix.bus.level":
			buses[r.Owner] = true
		}
	}
	for _, lane := range p.Automation {
		note(lane.Path)
	}
	for _, scene := range p.Scenes {
		for _, setting := range scene.Settings {
			note(setting.Path)
		}
	}
	if p.Live != nil {
		for _, macro := range p.Live.Macros {
			for _, mapping := range macro.Mappings() {
				note(mapping.Target)
			}
		}
	}
	if p.MIDI != nil {
		for _, m := range p.MIDI.Maps {
			note(m.Target)
		}
	}
	for _, route := range p.Routes {
		note(route.Target)
	}
	return sends, buses
}
