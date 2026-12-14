package render

import (
	"fmt"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/kernel/voice/sample"
	"m31labs.dev/cicada/notation"
)

type packVoice struct {
	baseline   []baselinePool
	activePool int
	instrument *sample.Instrument
	handle     sample.Handle
	fault      error
	pack       string
	heldNotes  [16]heldNote
	held       int
}

type heldNote struct {
	pool   int
	handle sample.Handle
}

func (v *packVoice) NoteOn(note, velocity uint8, _ bool, slide bool) {
	v.releaseHeld()
	v.start(note, velocity, slide)
}

// NoteChord starts every note of a chord on one gate. The earlier chord notes
// stay held so the step's note-off releases all of them.
func (v *packVoice) NoteChord(notes []uint8, velocity uint8, slide bool) {
	v.releaseHeld()
	for _, note := range notes {
		v.start(note, velocity, slide)
		if v.held < len(v.heldNotes) {
			v.heldNotes[v.held] = heldNote{pool: v.activePool, handle: v.handle}
			v.held++
		}
	}
}

// releaseHeld releases the extra chord notes a previous NoteChord left held.
func (v *packVoice) releaseHeld() {
	for i := 0; i < v.held; i++ {
		h := v.heldNotes[i]
		if len(v.baseline) > 0 {
			v.baseline[h.pool].pool.NoteOff(h.handle)
		} else if v.instrument != nil {
			v.instrument.NoteOff(h.handle)
		}
	}
	v.held = 0
}

func (v *packVoice) start(note, velocity uint8, slide bool) {
	if len(v.baseline) > 0 {
		for i, b := range v.baseline {
			if note >= b.lo && note <= b.hi {
				if v.held == 0 {
					v.baseline[v.activePool].pool.NoteOff(v.handle)
				}
				v.activePool = i
				v.handle, v.fault = b.pool.NoteOn(note, velocity)
				return
			}
		}
		v.fault = fmt.Errorf("sample note %d has no baseline zone in pack %s", note, v.pack)
		return
	}
	if v.fault != nil {
		return
	}
	if slide && v.instrument != nil && v.instrument.Legato(v.handle, note, 0) == nil {
		return
	}
	if v.held == 0 {
		v.instrument.NoteOff(v.handle)
	}
	v.handle, v.fault = v.instrument.NoteOn(note, velocity)
}
func (v *packVoice) NoteOff() {
	v.releaseHeld()
	if len(v.baseline) > 0 {
		v.baseline[v.activePool].pool.NoteOff(v.handle)
		return
	}
	v.instrument.NoteOff(v.handle)
}
func (v *packVoice) Next() float32 { l, r := v.NextStereo(); return (l + r) * .5 }
func (v *packVoice) NextStereo() (float32, float32) {
	if len(v.baseline) > 0 {
		var sumL, sumR float64
		var l, r [1]float32
		for _, b := range v.baseline {
			b.pool.Render(l[:], r[:])
			sumL += float64(l[0])
			sumR += float64(r[0])
		}
		return float32(sumL), float32(sumR)
	}
	return v.instrument.NextStereo()
}

func preparePackVoices(score *notation.Score, opts Options) (map[string]*instrumentpack.Prepared, error) {
	banks := map[string]*instrumentpack.Prepared{}
	packCap, err := instrumentpack.NewResidentCap(opts.MaxResidentPCM)
	if err != nil {
		return nil, err
	}
	_, dir, _ := ResolveRoots(opts)
	// Open every pack and count it against the cap, from its manifest, before
	// any audio is decoded: a score over the cap is refused without allocating
	// any of its packs.
	type openedPack struct {
		sampler notation.Sampler
		pack    *instrumentpack.Pack
	}
	var opened []openedPack
	for _, s := range score.Samplers {
		if s.Pack == "" {
			continue
		}
		pack, err := packCap.Open(dir, s.Pack, s.SHA256)
		if err != nil {
			return nil, fmt.Errorf("sampler %s: %w", s.Name, err)
		}
		opened = append(opened, openedPack{s, pack})
	}
	for _, o := range opened {
		// The PCM is the copy that every native compile in the process shares; the
		// Prepared is this sampler's own, so its voice count and seed stay here.
		p, err := o.pack.LoadShared(opts.SampleRate, packCap.Limit())
		if err != nil {
			return nil, fmt.Errorf("sampler %s: %w", o.sampler.Name, err)
		}
		p.Manifest.Config.Voices = o.sampler.Voices
		if o.sampler.AttackMS != nil {
			p.Manifest.Config.Amp.Attack = *o.sampler.AttackMS
		}
		if o.sampler.DecayMS != nil {
			p.Manifest.Config.Amp.Decay = *o.sampler.DecayMS
		}
		if o.sampler.Sustain != nil {
			p.Manifest.Config.Amp.Sustain = *o.sampler.Sustain
		}
		if o.sampler.ReleaseMS != nil {
			p.Manifest.Config.Amp.Release = *o.sampler.ReleaseMS
		}
		p.Manifest.Config.Humanize.Seed = score.Seed
		banks[o.sampler.Name] = p
	}
	return banks, nil
}

// The baseline uses the existing single-region Pool DSP, with the same key
// map and one fixed recorded layer/take. It retains the original 2 ms release.
type baselinePool struct {
	lo, hi uint8
	pool   *sample.Pool
}

func legacyBaseline(p *instrumentpack.Prepared, rate int) (*packVoice, error) {
	var zones []sample.Zone
	for _, z := range p.Zones {
		if z.Release || z.Position != 0 {
			continue
		}
		found := -1
		for i, o := range zones {
			if o.Group == z.Group {
				found = i
				break
			}
		}
		if found < 0 {
			zones = append(zones, z)
		} else if abs(int(z.Layer)-88) < abs(int(zones[found].Layer)-88) {
			zones[found] = z
		}
	}
	v := &packVoice{pack: p.Manifest.ID}
	for _, z := range zones {
		z.Region.Crossfade = 0
		pool, err := sample.NewPool(rate, p.Manifest.Config.Voices, z.Region)
		if err != nil {
			return nil, err
		}
		if err = pool.SetParams(sample.Params{Gain: p.Manifest.Config.Gain * z.Gain, FineTuneCents: p.Manifest.Config.TuneCents + z.TuneCents}); err != nil {
			return nil, err
		}
		v.baseline = append(v.baseline, baselinePool{lo: z.KeyLow, hi: z.KeyHigh, pool: pool})
	}
	return v, nil
}
func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
