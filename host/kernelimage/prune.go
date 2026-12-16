package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// A band image leaves out the audio of every zone that no note of the score
// can start. Every score declares the whole pack of each instrument, and a
// fight song plays about a dozen pitches of each, so the rest of the
// recordings would only load.
//
// The rule is conservative in the one direction that matters: a zone that
// sounds is never emptied, so the pruned image renders the same bits as the
// whole pack (TestBandImageKeepsNoPCMAndRendersTheSameAsTheWholePack). For
// each pitch the score plays, at velocities lo to hi (the steps' own, widened
// by the pack's velocity humanize), the instrument blends the recorded layer at
// or below lo with the one at or above hi, and anything between. That window of
// layers is kept for the attack and for the release recordings, in every
// round-robin position. A pack whose zones carry their own velocity ranges
// keeps the zones whose range meets lo to hi.

type packUse struct {
	// whole is set when a track's notes are not known: its pattern bank is
	// missing or the performance uses a legacy pack.
	whole bool
	// Bitset of performed attack maps per pitch. A pressure gesture may
	// reach every layer within the map, even at a soft starting velocity.
	performed [128]uint16
	notes     [128]struct {
		used   bool
		lo, hi uint8
	}
}

func (u *packUse) note(note int, lo, hi uint8) {
	if note < 0 || note > 127 {
		return
	}
	n := &u.notes[note]
	if !n.used {
		n.used, n.lo, n.hi = true, lo, hi
		return
	}
	n.lo, n.hi = min(n.lo, lo), max(n.hi, hi)
}

// prunePacks replaces every pack of cfg by the pack its notes use. It copies
// what it changes, so the caller's Config keeps its whole packs.
func prunePacks(cfg *engine.Config) {
	uses := map[*engine.PackFactory]*packUse{}
	use := func(p *engine.PackFactory) *packUse {
		if uses[p] == nil {
			uses[p] = &packUse{}
		}
		return uses[p]
	}
	for track := 0; track < cfg.Tracks; track++ {
		spec := &cfg.Track[track]
		switch spec.Kind {
		case engine.VoicePrepared:
			pack, ok := spec.Prepared.(*engine.PackFactory)
			if !ok {
				continue
			}
			u := use(pack)
			if len(cfg.Patterns) != cfg.Tracks {
				u.whole = true
				continue
			}
			slack := uint8(min(127, int(pack.Config.Humanize.Velocity+.999)))
			for slot := range cfg.Patterns[track].Slots {
				p := &cfg.Patterns[track].Slots[slot]
				if p.Len == 0 {
					continue
				}
				if p.Performance != nil {
					if !hasRecordedTechniques(pack) {
						u.whole = true
						continue
					}
					for _, event := range p.Performance.Notes {
						note := int(event.Note) + int(p.Transpose)
						if note >= 0 && note <= 127 {
							u.performed[note] |= 1 << event.Articulation.Attack()
						}
					}
					continue
				}
				for i := uint8(0); i < p.Len; i++ {
					step, err := seq.UnpackStep(p.Steps[i])
					if err != nil || !step.Gate {
						continue
					}
					velocity := int(step.Velocity)
					lo, hi := uint8(max(1, velocity-int(slack))), uint8(min(127, velocity+int(slack)))
					if chord := p.Chords[i]; chord.Count > 0 {
						for n := uint8(0); n < chord.Count && n < 4; n++ {
							u.note(int(chord.Notes[n])+int(p.Transpose), lo, hi)
						}
					} else {
						u.note(int(step.Note)+int(p.Transpose), lo, hi)
					}
				}
			}
		case engine.VoiceDrums:
			if spec.Kit == nil {
				continue
			}
			for lane := range spec.Kit {
				if b := &spec.Kit[lane]; b.Kind == engine.KitLaneSampler && b.Pack != nil {
					use(b.Pack).note(int(b.SampleNote), 1, 127)
				}
			}
		}
	}
	pruned := map[*engine.PackFactory]*engine.PackFactory{}
	prune := func(p *engine.PackFactory) *engine.PackFactory {
		if q, ok := pruned[p]; ok {
			return q
		}
		q := p
		if u := uses[p]; u != nil && !u.whole {
			q = prunePack(p, u)
		}
		pruned[p] = q
		return q
	}
	for track := 0; track < cfg.Tracks; track++ {
		spec := &cfg.Track[track]
		if pack, ok := spec.Prepared.(*engine.PackFactory); ok && spec.Kind == engine.VoicePrepared {
			spec.Prepared = prune(pack)
		}
		if spec.Kind == engine.VoiceDrums && spec.Kit != nil {
			kit := *spec.Kit
			for lane := range kit {
				if kit[lane].Kind == engine.KitLaneSampler && kit[lane].Pack != nil {
					kit[lane].Pack = prune(kit[lane].Pack)
				}
			}
			spec.Kit = &kit
		}
	}
}

func prunePack(p *engine.PackFactory, u *packUse) *engine.PackFactory {
	recorded := sample.RecordedDynamics(p.Zones)
	keep := make([]bool, len(p.Zones))
	for note := range u.notes {
		if maps := u.performed[note]; maps != 0 {
			for i, z := range p.Zones {
				if maps&(1<<z.Articulation) != 0 && note >= int(z.KeyLow) && note <= int(z.KeyHigh) {
					keep[i] = true
				}
			}
		}
		n := u.notes[note]
		if !n.used {
			continue
		}
		for _, release := range []bool{false, true} {
			// The layers around lo and hi among the zones that cover the note.
			below, above := -1, 256
			minLayer, maxLayer := 256, -1
			for _, z := range p.Zones {
				if z.Articulation.Recorded() || z.Release != release || note < int(z.KeyLow) || note > int(z.KeyHigh) {
					continue
				}
				layer := int(z.Layer)
				minLayer, maxLayer = min(minLayer, layer), max(maxLayer, layer)
				if layer <= int(n.lo) {
					below = max(below, layer)
				}
				if layer >= int(n.hi) {
					above = min(above, layer)
				}
			}
			if maxLayer < 0 {
				continue
			}
			if below < 0 {
				below = minLayer
			}
			if above > 255 {
				above = maxLayer
			}
			for i, z := range p.Zones {
				if z.Articulation.Recorded() || z.Release != release || note < int(z.KeyLow) || note > int(z.KeyHigh) {
					continue
				}
				layer := int(z.Layer)
				inWindow := layer >= below && layer <= above
				inRange := !recorded && int(z.VelocityHigh) >= int(n.lo) && int(z.VelocityLow) <= int(n.hi)
				if inWindow || inRange {
					keep[i] = true
				}
			}
		}
	}
	// A zone that no note reaches stays in the pack with a silent stub for its
	// audio. The instrument reads the layers of a note, not only the ones that
	// sound, to set its level (layered and softest in velocityScale), so
	// dropping a zone could change the notes that remain.
	q := &engine.PackFactory{Players: p.Players, Phrasing: p.Phrasing, Config: p.Config, Zones: make([]sample.Zone, len(p.Zones))}
	for i, z := range p.Zones {
		if !keep[i] {
			z.Region = sample.Region{Left: stubPCM[:], SampleRate: z.Region.SampleRate, RootKey: z.Region.RootKey, End: 1}
		}
		q.Zones[i] = z
	}
	return q
}

// stubPCM is the one silent frame that stands in for the audio of a zone that
// no note reaches. The image writes it inline (see inlineFrames).
var stubPCM [1]float32
