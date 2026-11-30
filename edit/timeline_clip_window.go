package edit

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// A cut creates a source window only when the existing declaration cannot
// express the retained part by shortening the placement alone.
func timelineClipWindow(score *notation.Score, plan *Plan, meter seq.MeterMap, p notation.Placement, start, end int64, name func(string) string) (string, string, error) {
	if start == p.AtTick {
		return "", "", nil
	}
	for _, clip := range score.Clips {
		if clip.Name == p.Content {
			return sliceTimelineAudio(score, plan, meter, p, clip, start, name)
		}
	}
	for _, pattern := range plan.Patterns {
		if pattern.ID != p.Content {
			continue
		}
		unit := pattern.LengthTicks()
		if unit > 0 && ((start-p.AtTick)%unit == 0 || p.SongPhase()) {
			return "", "", nil
		}
		if pattern.Performance != nil {
			return sliceTimelinePerformance(meter, p, pattern, start, end, name)
		}
		return "", "", refuse("clip_boundary", "", "%s crosses %s inside a %s repeat. Choose a cut on a pattern boundary", p.Name, FormatPosition(meter, start), p.Content)
	}
	return "", "", fmt.Errorf("cannot resolve the source for placement %s", p.Name)
}

func sliceTimelineAudio(score *notation.Score, plan *Plan, meter seq.MeterMap, p notation.Placement, clip notation.Clip, start int64, name func(string) string) (string, string, error) {
	rate := 0
	for _, a := range score.Assets {
		if a.Name == clip.Asset {
			rate = a.RateHz
			break
		}
	}
	if rate == 0 {
		return "", "", fmt.Errorf("cannot find the sample rate of %s for cutting %s", clip.Asset, p.Name)
	}
	oldAt, err := timelineSample(plan, meter, rate, p.AtTick)
	if err != nil {
		return "", "", err
	}
	left, err := timelineSample(plan, meter, rate, start)
	if err != nil {
		return "", "", err
	}
	first, last := clip.StartFrame+(left-oldAt), clip.EndFrame
	if first >= last {
		return "", "", refuse("clip_boundary", "", "%s crosses %s after its audio ends. Trim its placement to the recording before cutting", p.Name, FormatPosition(meter, start))
	}
	fadeIn, fadeOut := clip.FadeInFrames, clip.FadeOutFrames
	if first >= clip.StartFrame+fadeIn {
		fadeIn = 0
	} else if first != clip.StartFrame || fadeIn > last-first {
		return "", "", refuse("clip_boundary", "", "the cut at %s lands inside %s's fade-in", FormatPosition(meter, start), p.Name)
	}
	if fadeOut > last-first {
		return "", "", refuse("clip_boundary", "", "the cut at %s lands inside %s's fade-out", FormatPosition(meter, start), p.Name)
	}
	id := name(clip.Name)
	source := fmt.Sprintf("clip %s %s { start = %dframes end = %dframes gain = %sdB fade_in = %dframes fade_out = %dframes }",
		id, clip.Asset, first, last, strconv.FormatFloat(clip.GainDB, 'f', -1, 64), fadeIn, fadeOut)
	return id, source, nil
}

func timelineSample(plan *Plan, meter seq.MeterMap, rate int, tick int64) (int64, error) {
	// Clip positions refer to the recording's rate. The score can render
	// that recording at a different rate using the same clock arithmetic.
	clock := seq.Clock{SampleRate: int64(rate), BPMMilli: int64(plan.TempoMilli)}
	for _, tempo := range plan.TempoChanges {
		at := meter.BarStart(int64(tempo.Bar))
		if at > tick {
			break
		}
		next, err := clock.Reanchor(at, int64(tempo.BPMMilli))
		if err != nil {
			return 0, err
		}
		clock = next
	}
	return clock.SampleAtTick(tick), nil
}

func sliceTimelinePerformance(meter seq.MeterMap, p notation.Placement, pattern Pattern, start, end int64, name func(string) string) (string, string, error) {
	original := pattern.Performance
	if len(original.Groups) != 0 {
		return "", "", refuse("clip_boundary", "", "%s uses shared gestures. Choose a repeat boundary for the cut at %s", p.Name, FormatPosition(meter, start))
	}
	length := original.LengthTicks
	window := seq.Performance{LengthTicks: end - start}
	for base := p.AtTick + (start-p.AtTick)/length*length; base < end; base += length {
		for _, note := range original.Notes {
			at, off := base+note.Tick, base+note.EndTick
			if off <= start || at >= end {
				continue
			}
			if at < start {
				return "", "", refuse("clip_boundary", "", "the cut at %s crosses a held note in %s", FormatPosition(meter, start), p.Name)
			}
			note.Tick, note.EndTick = at-start, min(off, end)-start
			note.Note = uint8(int(note.Note) + int(pattern.Transpose))
			for i, point := range note.Expressions {
				if point.Tick > note.EndTick-note.Tick {
					note.Expressions = note.Expressions[:i]
					break
				}
			}
			window.Notes = append(window.Notes, note)
			if len(window.Notes) > seq.MaxPerformanceNotes {
				return "", "", refuse("clip_boundary", "", "the retained part of %s exceeds %d performed notes. Choose a repeat boundary", p.Name, seq.MaxPerformanceNotes)
			}
		}
	}
	if err := window.Validate(); err != nil {
		return "", "", refuse("clip_boundary", "", "the retained performance from %s cannot be represented at %s: %s", p.Name, FormatPosition(meter, start), err)
	}
	id := name(pattern.ID)
	var text strings.Builder
	fmt.Fprintf(&text, "pattern %s performance length=%dticks {\n", id, window.LengthTicks)
	for _, note := range window.Notes {
		text.WriteString(notation.PerformedNoteSource(note))
	}
	text.WriteByte('}')
	return id, text.String(), nil
}
