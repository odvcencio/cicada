package smf

import (
	"fmt"
	"math/bits"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type heldNote struct {
	index int
	count int
	end   int64
	slide bool
	valid bool
}

type probabilityIdentity struct {
	track uint8
	slot  uint8
}

// FromProject compiles an arrangement into type 1 MIDI. Chance (?N) and
// humanize use the draws playback makes, from the pattern seed, track, slot,
// pass and step, so the file holds the notes and velocities playback plays.
// Both renderers make the same draws: a drum hit's humanize offset comes from
// its lane number on both (#354).
func FromProject(p *project.Project, bars int) (File, error) {
	return fromProject(p, bars, nil)
}

func fromProject(p *project.Project, bars int, identity *probabilityIdentity) (File, error) {
	file, err := noteTimeline(p, bars, identity, true)
	if err != nil {
		return file, err
	}
	return prepareGestureMIDI(file)
}

// NoteTimeline exposes the played notes before MIDI channel allocation for
// gestures. It covers the complete song, including scores over 256 bars.
func NoteTimeline(p *project.Project) ([]TrackChunk, error) {
	file, err := noteTimeline(p, 0, nil, false)
	if err != nil {
		return nil, err
	}
	return file.Tracks[1:], nil
}

func noteTimeline(p *project.Project, bars int, identity *probabilityIdentity, midiExport bool) (File, error) {
	var file File
	meterMap := p.MeterMap()
	cfg, err := project.CompileNoteSchedule(p)
	if err != nil {
		return file, err
	}
	totalBars := 0
	for _, entry := range cfg.Song {
		totalBars += int(entry.Bars)
	}
	if p.Arrange != nil {
		var end int64
		for _, event := range cfg.Schedule {
			end = max(end, event.EndTick)
		}
		totalBars = int(meterMap.BarsUntil(end))
	}
	if bars == 0 {
		bars = totalBars
	}
	if bars < 1 || bars > totalBars || (midiExport && bars > 256) {
		return file, fmt.Errorf("MIDI export requires 1 to 256 song bars")
	}
	endTick := meterMap.BarStart(int64(bars))
	// The time signature of the first bar; a meter of N/D writes N, log2 D,
	// 96/D MIDI clocks per click times the first beat group (one beat with no
	// groups) and 8: 04 02 18 08 for 4/4, 07 03 18 08 for 7/8 2+2+3.
	beats, unit := meterMap.BeatsInBar(0), seq.TicksPerWhole/meterMap.BeatTicks(0)
	// MIDI has one click length, so only the first group reaches the file; a
	// group whose clicks do not fit the byte (12/4 with one group of 12) clicks
	// every beat instead.
	click := 96 / unit
	if p.Meter != nil && len(p.Meter.Groups) > 0 && click*int64(p.Meter.Groups[0]) <= 255 {
		click *= int64(p.Meter.Groups[0])
	}
	file.Format, file.PPQ = 1, uint16(seq.PPQ)
	file.TempoMicros = uint32((60_000_000_000 + int64(p.TempoMilli)/2) / int64(p.TempoMilli))
	keySharps, keyMinor := keySignature(p.Key)
	file.Tracks = make([]TrackChunk, len(p.Tracks)+1)
	file.Tracks[0] = TrackChunk{
		Name: p.Title, EndTick: endTick,
		Meta: []MetaEvent{
			{Type: 0x51, Data: []byte{byte(file.TempoMicros >> 16), byte(file.TempoMicros >> 8), byte(file.TempoMicros)}},
			{Type: 0x58, Data: []byte{byte(beats), byte(bits.TrailingZeros64(uint64(unit))), byte(click), 8}},
			{Type: 0x59, Data: []byte{byte(keySharps), keyMinor}},
		},
	}
	// A scene that sets a tempo adds one tempo event at its first bar.
	for _, change := range project.SongTempoChanges(p) {
		if change.Bar >= bars {
			break
		}
		micros := uint32((60_000_000_000 + int64(change.BPMMilli)/2) / int64(change.BPMMilli))
		file.Tracks[0].Meta = append(file.Tracks[0].Meta, MetaEvent{Tick: meterMap.BarStart(int64(change.Bar)), Type: 0x51, Data: []byte{byte(micros >> 16), byte(micros >> 8), byte(micros)}})
	}
	channels := make([]uint8, len(p.Tracks))
	// Past fifteen melodic tracks, later tracks share channels in turn. Each
	// keeps its own named track chunk. A track with note expression is moved to
	// its own MIDI port and member channels by prepareGestureMIDI, so its bend
	// and pressure never reach a track that shares its first channel.
	nextChannel := uint8(0)
	for i, track := range p.Tracks {
		if cfg.TrackKinds[i] == engine.VoiceAudio {
			// Retain a named, empty chunk and its duration without consuming a
			// melodic channel. MIDI cannot carry the recorded waveform.
		} else if cfg.TrackKinds[i] == engine.VoiceDrums {
			channels[i] = 9
		} else {
			if nextChannel == 9 {
				nextChannel++
			}
			if nextChannel >= 16 {
				nextChannel = 0
			}
			channels[i] = nextChannel
			nextChannel++
		}
		file.Tracks[i+1] = TrackChunk{Name: track.ID, EndTick: endTick}
	}
	if p.Arrange != nil {
		appendPlacements(&file, p, &cfg, channels, endTick)
		return file, nil
	}
	var slots [engine.MaxTracks]int
	for i := range slots {
		slots[i] = -1
	}
	var origins [engine.MaxTracks]int64
	var chained [engine.MaxTracks]bool
	for ti := range p.Tracks {
		chained[ti] = len(cfg.Patterns[ti].Chain) > 0
	}
	var held [engine.MaxTracks][drum.LaneCount]heldNote
	bar := 0
	for _, entry := range cfg.Song {
		scene := cfg.Scenes[entry.Scene]
		for repeat := 0; repeat < int(entry.Bars) && bar < bars; repeat++ {
			boundary, barEnd := meterMap.BarStart(int64(bar)), meterMap.BarStart(int64(bar+1))
			for ti := range p.Tracks {
				if cfg.TrackKinds[ti] == engine.VoiceAudio {
					continue
				}
				binding := scene.Track[ti]
				switch binding.Mode {
				case engine.SceneOff:
					old := slots[ti]
					if chained[ti] {
						old, _ = chainPosition(&cfg.Patterns[ti], max(int64(0), boundary-1))
					}
					if old >= 0 && cfg.Patterns[ti].Slots[old].Performance != nil {
						closePerformedAt(&file.Tracks[ti+1], boundary)
					}
					chained[ti] = false
					for lane := range held[ti] {
						closeAt(&file.Tracks[ti+1], &held[ti][lane], boundary)
					}
					slots[ti] = -1
				case engine.SceneSlot:
					old, origin := slots[ti], origins[ti]
					if chained[ti] {
						old, origin = chainPosition(&cfg.Patterns[ti], max(int64(0), boundary-1))
					}
					target := &cfg.Patterns[ti].Slots[binding.Slot]
					if old != int(binding.Slot) {
						if old >= 0 && cfg.Patterns[ti].Slots[old].Performance != nil {
							closePerformedAt(&file.Tracks[ti+1], boundary)
						}
						origin = 0
						if target.Performance != nil {
							for lane := range held[ti] {
								closeAt(&file.Tracks[ti+1], &held[ti][lane], boundary)
							}
							appendPerformedChase(&file.Tracks[ti+1], target, origin, boundary, endTick, uint8(ti), channels[ti])
						}
					}
					chained[ti], slots[ti], origins[ti] = false, int(binding.Slot), origin
				}
			}
			for ti := range p.Tracks {
				if cfg.TrackKinds[ti] == engine.VoiceAudio {
					continue
				}
				if chained[ti] {
					appendChainBar(&file.Tracks[ti+1], &cfg.Patterns[ti], boundary, barEnd, uint8(ti), channels[ti], cfg.TrackKinds[ti] == engine.VoiceDrums, &held[ti])
					continue
				}
				slot := slots[ti]
				if slot < 0 {
					continue
				}
				probabilityTrack, probabilitySlot := uint8(ti), uint8(slot)
				if identity != nil {
					probabilityTrack, probabilitySlot = identity.track, identity.slot
				}
				appendPattern := func(pattern *seq.Pattern, lane uint8, isDrum bool) {
					if pattern.Len == 0 {
						return
					}
					if pattern.Performance != nil {
						appendPerformedRange(&file.Tracks[ti+1], pattern, origins[ti], boundary, barEnd, endTick, uint8(ti), channels[ti])
						return
					}
					grid := pattern.GridTicks()
					first := (boundary + grid - 1) / grid
					for absoluteStep := first; absoluteStep*grid < barEnd; absoluteStep++ {
						appendStep(&file.Tracks[ti+1], pattern, absoluteStep, uint8(ti), probabilityTrack, probabilitySlot, lane, isDrum, channels[ti], &held[ti][0])
					}
				}
				if cfg.TrackKinds[ti] == engine.VoiceDrums {
					for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
						pattern := &cfg.Patterns[ti].Drums[slot][lane]
						if pattern.Len == 0 {
							continue
						}
						grid := pattern.GridTicks()
						for absoluteStep := (boundary + grid - 1) / grid; absoluteStep*grid < barEnd; absoluteStep++ {
							appendStep(&file.Tracks[ti+1], pattern, absoluteStep, uint8(ti), probabilityTrack, probabilitySlot, drum.MIDINotes[lane], true, channels[ti], &held[ti][lane])
						}
					}
				} else {
					appendPattern(&cfg.Patterns[ti].Slots[slot], 0, false)
				}
			}
			bar++
		}
		if bar >= bars {
			break
		}
	}
	return file, nil
}

// FromPattern exports a selected pattern with its first compatible track.
// A short pattern loops to fill one bar; longer patterns retain their length.
// It uses playback's draws, as FromProject does.
func FromPattern(p *project.Project, patternID string) (File, error) {
	if err := project.ValidateProject(p); err != nil {
		return File{}, err
	}
	var pattern *project.Pattern
	for i := range p.Patterns {
		if p.Patterns[i].ID == patternID {
			pattern = &p.Patterns[i]
			break
		}
	}
	if pattern == nil {
		return File{}, fmt.Errorf("unknown pattern %s", patternID)
	}
	selected := -1
	selectedSlot := 0
	for i, track := range p.Tracks {
		for slotIndex, slot := range track.Slots {
			if slot != nil && *slot == patternID {
				selected = i
				selectedSlot = slotIndex
				break
			}
		}
		if selected >= 0 {
			break
		}
	}
	if selected < 0 {
		for i, track := range p.Tracks {
			if project.PatternTrackCompatible(p, *pattern, track) {
				selected = i
				break
			}
		}
	}
	if selected < 0 {
		return File{}, fmt.Errorf("pattern %s has no compatible track", patternID)
	}
	clone := *p
	// A selected pattern is an independent loop. Its source arrangement and
	// song-time lanes do not belong to that loop or its reduced track list.
	clone.Arrange = nil
	clone.Automation = nil
	track := p.Tracks[selected]
	dropMix(&clone, &track)
	track.Chain = nil
	track.Slots = [16]*string{}
	track.Slots[0] = &patternID
	clone.Tracks = []project.Track{track}
	clone.Scenes = []project.Scene{{ID: "midi-pattern", Bindings: map[string]string{track.ID: patternID}}}
	bars := int(p.MeterMap().BarsUntil(pattern.DurationTicks()))
	if bars > 256 {
		return File{}, fmt.Errorf("MIDI export requires 1 to 256 pattern bars")
	}
	clone.Song = []project.SongEntry{{Scene: "midi-pattern", Bars: uint16(bars)}}
	clone.Title = patternID
	return fromProject(&clone, bars, &probabilityIdentity{track: uint8(selected), slot: uint8(selectedSlot)})
}

// dropMix takes out of a loop what only shapes sound: MIDI holds notes. An
// insert, sidechain, macro, route or MIDI map can name a track that the loop's
// track list no longer has, and validation then refuses the whole export.
// Modulators stay, because an instrument can read one by name; only an
// envelope that follows a dropped track goes.
func dropMix(loop *project.Project, track *project.Track) {
	track.Mixer = project.Mixer{Insert: "none", Bus: "music"}
	loop.Effects = []project.Effect{}
	loop.Buses, loop.Master, loop.Exports = nil, nil, nil
	loop.Live, loop.MIDI, loop.Routes = nil, nil, nil
	var modulators []project.Modulator
	for _, m := range loop.Modulators {
		if m.Kind != notation.ModEnvelope || m.Source == track.ID {
			modulators = append(modulators, m)
		}
	}
	loop.Modulators = modulators
}

func expressionHasContent(e seq.Expression) bool {
	return e.Set && (e.PitchCents != 0 || e.Pressure != 0 || e.Timbre != 0.5 || (e.VibratoDepthCents != 0 && e.VibratoRateHz != 0))
}

func appendStep(track *TrackChunk, pattern *seq.Pattern, absoluteStep int64, trackIndex, probabilityTrack, probabilitySlot, drumPitch uint8, isDrum bool, channel uint8, held *heldNote) {
	appendStepOffset(track, pattern, absoluteStep, 0, trackIndex, probabilityTrack, probabilitySlot, drumPitch, isDrum, channel, held)
}

// appendStepOffset writes one step's notes. A drum hit is written at its
// General MIDI note (drumPitch) and draws its humanize offset from the note its
// step carries, the lane number, as both renderers do.
func appendStepOffset(track *TrackChunk, pattern *seq.Pattern, absoluteStep, tickOffset int64, trackIndex, probabilityTrack, probabilitySlot, drumPitch uint8, isDrum bool, channel uint8, held *heldNote) {
	index := uint8(absoluteStep % int64(pattern.Len))
	// absoluteStep counts from the pattern's start, as the sequencer's local
	// step does, so the pass is the sequencer's loop iteration.
	pass := absoluteStep / int64(pattern.Len)
	step, err := seq.UnpackStep(pattern.Steps[index])
	if err != nil || !step.Gate || !seq.ProbabilityHit(step.Probability, pattern.Seed, probabilityTrack, probabilitySlot, pass, index) {
		return
	}
	start := tickOffset + absoluteStep*pattern.GridTicks()
	end := tickOffset + (absoluteStep+1)*pattern.GridTicks()
	// The pattern's own timing: swing on odd steps, plus any nudge or lane
	// swing. With no feel this is the swing delay alone.
	parity := absoluteStep + tickOffset/pattern.GridTicks()
	start += seq.FeelDelay(pattern, parity)
	end += seq.FeelDelay(pattern, parity+1)
	var expr seq.Expression
	if !isDrum {
		expr = pattern.ExpressionAt(int(index))
	}
	if step.Tie {
		if held.valid && held.end == start {
			for i := 0; i < max(1, held.count); i++ {
				note := &track.Notes[held.index+i]
				note.Dur = max(note.Dur, end-note.Tick)
			}
			if !isDrum && expr.Set {
				for i := 0; i < max(1, held.count); i++ {
					note := &track.Notes[held.index+i]
					if note.Gesture == nil && !expressionHasContent(expr) {
						continue
					}
					relTick := start - note.Tick
					if relTick > 0 && relTick < note.Dur {
						if note.Gesture == nil {
							note.Gesture = &NoteGesture{Points: []seq.PerformedExpression{{Tick: 0, Params: seq.Expression{Set: true, Timbre: 0.5}}}}
						}
						if len(note.Gesture.Points) == 0 || relTick > note.Gesture.Points[len(note.Gesture.Points)-1].Tick {
							note.Gesture.Points = append(note.Gesture.Points, seq.PerformedExpression{Tick: relTick, Params: expr})
						}
					}
				}
			}
			held.end, held.slide = end, false
		}
		return
	}
	chord := pattern.Chords[index]
	for ratchet := uint8(0); ratchet < step.Ratchet; ratchet++ {
		onset := seq.RatchetTick(start, end, step.Ratchet, ratchet)
		segmentEnd := end
		if ratchet+1 < step.Ratchet {
			segmentEnd = seq.RatchetTick(start, end, step.Ratchet, ratchet+1)
		}
		if ratchet == 0 && held.valid && held.end == start && held.slide && !isDrum && chord.Count == 0 {
			previous := &track.Notes[held.index]
			previous.Dur = max(int64(1), onset+1-previous.Tick)
		}
		gate := max(int64(30), (segmentEnd-onset)*int64(pattern.GatePercent)/100)
		pitch := uint8(int(step.Note) + int(pattern.Transpose))
		// The same humanize draw as playback.
		drawNote := step.Note
		// Playback's order: humanize, then an accent plays at 127, then the
		// velocity stays in 1 to 127.
		velocity := seq.HumanizeVelocity(step.Velocity, pattern.Humanize, pattern.Seed, probabilityTrack, probabilitySlot, pass, index, ratchet, drawNote)
		if velocity == 0 && !isDrum {
			velocity = 100
		}
		if step.Accent {
			velocity = 127
		}
		velocity = min(velocity, 127)
		if isDrum {
			pitch = drumPitch
		}
		held.index, held.count = len(track.Notes), 1
		if !isDrum && chord.Count > 0 {
			held.count = int(chord.Count)
		}
		for n := 0; n < held.count; n++ {
			if chord.Count > 0 {
				pitch = uint8(int(chord.Notes[n]) + int(pattern.Transpose))
			}
			var gesture *NoteGesture
			if !isDrum && expressionHasContent(expr) {
				gesture = &NoteGesture{Points: []seq.PerformedExpression{{Tick: 0, Params: expr}}}
			}
			track.Notes = append(track.Notes, Note{Tick: onset, Dur: gate, Note: pitch, Vel: velocity, Chan: channel, Track: trackIndex + 1, Gesture: gesture})
		}
		held.end, held.slide, held.valid = end, step.Slide && !isDrum && ratchet+1 == step.Ratchet, true
	}
}

func closeAt(track *TrackChunk, held *heldNote, tick int64) {
	if held.valid {
		for i := 0; i < max(1, held.count); i++ {
			note := &track.Notes[held.index+i]
			if note.Tick+note.Dur > tick {
				note.Dur = max(int64(1), tick-note.Tick)
				if note.Gesture != nil {
					end := len(note.Gesture.Points)
					for end > 0 {
						tickAt := note.Gesture.Points[end-1].Tick
						if tickAt > note.Dur || (tickAt == note.Dur && note.Gesture.Group == 0) {
							end--
							continue
						}
						break
					}
					note.Gesture.Points = note.Gesture.Points[:end]
				}
			}
		}
	}
	held.valid = false
}

func appendChainBar(track *TrackChunk, bank *engine.PatternBank, boundary, barEnd int64, trackIndex, channel uint8, isDrum bool, held *[drum.LaneCount]heldNote) {
	var period int64
	for _, slot := range bank.Chain {
		p := &bank.Slots[slot]
		period += p.DurationTicks()
	}
	for cycle := boundary / period * period; cycle < barEnd; cycle += period {
		start := cycle
		for _, slot := range bank.Chain {
			p := &bank.Slots[slot]
			length := p.DurationTicks()
			if p.Performance != nil {
				if start >= boundary {
					closeAt(track, &held[0], start)
				}
				appendPerformedRange(track, p, start, boundary, barEnd, min(start+length, track.EndTick), trackIndex, channel)
				start += length
				continue
			}
			for index := int64(0); index < int64(p.Len); index++ {
				tick := start + index*p.GridTicks()
				if tick < boundary || tick >= barEnd {
					continue
				}
				if isDrum {
					for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
						appendStepOffset(track, &bank.Drums[slot][lane], index, start, trackIndex, trackIndex, slot, drum.MIDINotes[lane], true, channel, &held[lane])
					}
				} else {
					appendStepOffset(track, p, index, start, trackIndex, trackIndex, slot, 0, false, channel, &held[0])
				}
			}
			start += length
		}
	}
}

func keySignature(key project.Key) (int8, uint8) {
	root := int(key.Root)
	minor := uint8(0)
	switch key.Scale {
	case "minor", "harmonic", "pent", "blues", "melodic":
		root = (root + 3) % 12
		minor = 1
	case "dorian":
		root = (root + 10) % 12
	case "phrygian":
		root = (root + 8) % 12
	case "mixo":
		root = (root + 5) % 12
	case "lydian":
		root = (root + 7) % 12
	case "locrian":
		root = (root + 1) % 12
	}
	return [12]int8{0, -5, 2, -3, 4, -1, 6, 1, -4, 3, -2, 5}[root], minor
}
