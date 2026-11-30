package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
)

const soundpackMixRate = 48000
const soundpackMixSeconds = 8

type soundpackMixPassage struct {
	bar, tick, frames int64
	withoutPart       []string
}

func auditionSoundpackInMix(w http.ResponseWriter, r *http.Request, path string, before, candidate *project.Project, root string, selected map[string]bool, input soundpackUpgradeRequest) {
	passage, err := chooseSoundpackMixPassage(before, selected, input.FromBar)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	audio, err := renderSoundpackMix(r.Context(), candidate, root, passage)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	if checkStudioSourceRevision(path, input.SourceRevision) != nil {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "The saved song changed during audition. Refresh usage."})
		return
	}
	w.Header().Set("X-Cicada-Audition", fmt.Sprintf("Full mix, bar %d", passage.bar))
	w.Header().Set("X-Cicada-Audition-No-Part", strings.Join(passage.withoutPart, ","))
	// Keep the saved mix gain and the exact difference the update makes.
	if err := writeStudioAudioWAV(w, audio); err != nil {
		visualSamplerError(w, err)
	}
}

type soundpackPart struct {
	track      string
	start, end int64
}

func chooseSoundpackMixPassage(p *project.Project, selected map[string]bool, bar int64) (soundpackMixPassage, error) {
	end := studioArrangementEnd(p)
	if end == 0 {
		return soundpackMixPassage{}, fmt.Errorf("Arrange or sequence a song passage to hear the full mix.")
	}
	parts := soundpackMixParts(p, selected)
	if bar == 0 {
		bar = mostSoundpackParts(p, parts)
	}
	meter := p.MeterMap()
	start := meter.BarStart(bar - 1)
	if start >= end {
		return soundpackMixPassage{}, fmt.Errorf("Choose a start bar within the saved song.")
	}
	clock, err := project.NewTempoMap(meter, soundpackMixRate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return soundpackMixPassage{}, err
	}
	from := clock.SampleAtTick(start)
	to := min(clock.SampleAtTick(end), from+soundpackMixSeconds*soundpackMixRate)
	endTick := clock.TickAtSample(to)
	active := map[string]bool{}
	for _, part := range parts {
		if part.start < endTick && part.end > start {
			active[part.track] = true
		}
	}
	passage := soundpackMixPassage{bar: bar, tick: start, frames: max(1, to-from)}
	for _, track := range p.Tracks {
		if selected[track.ID] && !active[track.ID] {
			passage.withoutPart = append(passage.withoutPart, track.ID)
		}
	}
	return passage, nil
}

func soundpackMixParts(p *project.Project, selected map[string]bool) []soundpackPart {
	onsets := make(map[string]int64, len(p.Patterns))
	for i := range p.Patterns {
		if at := soundpackPatternOnset(&p.Patterns[i]); at >= 0 {
			onsets[p.Patterns[i].ID] = at
		}
	}
	var parts []soundpackPart
	if p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			if at, ok := onsets[place.Content]; ok && selected[place.Track] {
				if place.SongPhase {
					at = 0 // The first attack depends on the song phase at this placement.
				}
				if at < place.LengthTicks {
					parts = append(parts, soundpackPart{place.Track, place.AtTick + at, place.AtTick + place.LengthTicks})
				}
			}
		}
		return parts
	}
	scenes := make(map[string]project.Scene, len(p.Scenes))
	for _, scene := range p.Scenes {
		scenes[scene.ID] = scene
	}
	meter := p.MeterMap()
	current := map[string]string{}
	var start int64
	for _, entry := range p.Song {
		end := start + meter.BarsTicks(start, int64(entry.Bars))
		for id, pattern := range scenes[entry.Scene].Bindings {
			current[id] = pattern
		}
		for id := range selected {
			if at, ok := onsets[current[id]]; ok && start+at < end {
				parts = append(parts, soundpackPart{id, start + at, end})
			}
		}
		start = end
	}
	return parts
}

// Find the first bar with the most distinct affected tracks playing a part.
// Sweep part boundaries so long arrangements don't need a scan of every bar.
func mostSoundpackParts(p *project.Project, parts []soundpackPart) int64 {
	type boundary struct {
		bar   int64
		track string
		delta int
	}
	audible := map[string]bool{}
	solo := slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.Mixer.Solo })
	for _, track := range p.Tracks {
		audible[track.ID] = !track.Mixer.Mute && (!solo || track.Mixer.Solo)
	}
	meter := p.MeterMap()
	bounds := make([]boundary, 0, len(parts)*2)
	for _, part := range parts {
		if !audible[part.track] {
			continue
		}
		start, _, _, _ := meter.Position(part.start)
		end, _, _, _ := meter.Position(part.end - 1)
		bounds = append(bounds, boundary{start, part.track, 1}, boundary{end + 1, part.track, -1})
	}
	slices.SortFunc(bounds, func(a, b boundary) int { return cmp.Compare(a.bar, b.bar) })
	best, active := 0, 0
	bar := int64(1)
	counts := map[string]int{}
	for i, j := 0, 0; i < len(bounds); i = j {
		for j = i; j < len(bounds) && bounds[j].bar == bounds[i].bar; j++ {
			b := bounds[j]
			if counts[b.track] > 0 {
				active--
			}
			counts[b.track] += b.delta
			if counts[b.track] > 0 {
				active++
			}
		}
		if active > best {
			bar, best = bounds[i].bar, active
		}
	}
	return bar
}

func renderSoundpackMix(ctx context.Context, p *project.Project, root string, passage soundpackMixPassage) (audition.Audio, error) {
	const block = 256
	cfg, err := schedule.Compile(p, root, soundpackMixRate, block)
	if err != nil {
		return audition.Audio{}, err
	}
	e, err := engine.New(cfg)
	if err != nil {
		return audition.Audio{}, err
	}
	defer e.Close()
	if passage.tick > 0 && !e.Push(cmd.Command{Op: cmd.OpSeek, Track: 0xff, Arg0: uint32(passage.tick / cmd.SeekUnit), Arg1: uint32(passage.tick % cmd.SeekUnit)}) ||
		!e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		return audition.Audio{}, fmt.Errorf("could not start the mix audition")
	}
	out := audition.Audio{Rate: soundpackMixRate, Left: make([]float32, passage.frames), Right: make([]float32, passage.frames)}
	for at := 0; at < len(out.Left); {
		if err := ctx.Err(); err != nil {
			return audition.Audio{}, err
		}
		frames, err := e.PrepareRender(ctx, min(block, len(out.Left)-at))
		if err != nil {
			return audition.Audio{}, err
		}
		end := at + frames
		e.Render(out.Left[at:end], out.Right[at:end])
		at = end
	}
	if stats := e.StreamStats(); stats.MissingFrames > 0 {
		return audition.Audio{}, fmt.Errorf("could not read all recorded audio for this passage")
	}
	return out, nil
}
