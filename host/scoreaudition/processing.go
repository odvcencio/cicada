package scoreaudition

import (
	"sort"
	"strings"

	"m31labs.dev/cicada/project"
)

// mixProcessing lists the dynamics processors a score inserts. The notes that
// compare a mix with a target name an action only when the score has the thing
// to act on, so they read this and never guess at a compressor or a limiter.
type mixProcessing struct {
	// Compressors are the compressors inserted on a track, a bus or the master.
	Compressors []string
	// Limiters are the limiters inserted on the master. The built-in safety
	// limiter is not listed: a score cannot edit it.
	Limiters []string
}

// processingOf reads the inserted effects of a semantic project.
func processingOf(p *project.Project) mixProcessing {
	var proc mixProcessing
	if p == nil {
		return proc
	}
	kinds := make(map[string]string, len(p.Effects))
	for _, effect := range p.Effects {
		kind := effect.Kind
		if kind == "" {
			kind = effect.ID
		}
		kinds[effect.ID] = kind
	}
	seenCompressor, seenLimiter := map[string]bool{}, map[string]bool{}
	visit := func(mixer project.Mixer, master bool) {
		inserted := append([]string(nil), mixer.Inserts...)
		if mixer.Insert != "" && mixer.Insert != "none" {
			inserted = append(inserted, mixer.Insert)
		}
		for _, name := range inserted {
			switch kinds[name] {
			case "comp":
				if !seenCompressor[name] {
					seenCompressor[name] = true
					proc.Compressors = append(proc.Compressors, name)
				}
			case "limiter":
				if master && !seenLimiter[name] {
					seenLimiter[name] = true
					proc.Limiters = append(proc.Limiters, name)
				}
			}
		}
	}
	for _, track := range p.Tracks {
		visit(track.Mixer, false)
	}
	for _, bus := range p.Buses {
		visit(bus.Mixer, false)
	}
	if p.Master != nil {
		visit(p.Master.Mixer, true)
	}
	sort.Strings(proc.Compressors)
	sort.Strings(proc.Limiters)
	return proc
}

// describe names the processors in a phrase such as "compressor glue and
// master limiter lim", or "" when there are none.
func (m mixProcessing) describe() string {
	var parts []string
	if len(m.Compressors) > 0 {
		label := "compressor "
		if len(m.Compressors) > 1 {
			label = "compressors "
		}
		parts = append(parts, label+strings.Join(m.Compressors, ", "))
	}
	if len(m.Limiters) > 0 {
		label := "master limiter "
		if len(m.Limiters) > 1 {
			label = "master limiters "
		}
		parts = append(parts, label+strings.Join(m.Limiters, ", "))
	}
	return strings.Join(parts, " and ")
}
