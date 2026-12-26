package main

import (
	"fmt"
	"math"
	"strconv"

	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
)

const clipUnityYPercent = 32.0

type clipHandleEnvelope struct {
	ClipName          string
	StartFrame        int64
	EndFrame          int64
	RegionFrames      int64
	PlacementFrames   int64
	RateHz            int
	GainDB            float64
	FadeInFrames      int64
	FadeOutFrames     int64
	AudibleEndRatio   float64
	FadeInRatio       float64
	FadeOutStartRatio float64
	FadeOutEndRatio   float64
	GainYRatio        float64
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return max(0.0, min(1.0, v))
}

func clampRange(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	return max(lo, min(hi, v))
}

// clipGainYRatio maps a clip gain in [-60, +24] dB to a normalized Y coordinate
// in [0.08, 0.92] where 0 dB sits at 0.32 (32% from the top of the block).
func clipGainYRatio(db float64) float64 {
	clamped := clampRange(db, -60, 24)
	return 0.08 + 0.84*(24.0-clamped)/84.0
}

// clipGainDBFromYRatio maps a normalized Y ratio in [0.08, 0.92] back to dB,
// snapping gently near 0.0 dB so unity gain is easy to recover.
func clipGainDBFromYRatio(y float64) float64 {
	clamped := clampRange(y, 0.08, 0.92)
	db := 24.0 - ((clamped-0.08)/0.84)*84.0
	if math.Abs(db) <= 0.4 {
		return 0
	}
	return clampRange(math.Round(db*10)/10, -60, 24)
}

func clipFadeMS(frames int64, rateHz int) float64 {
	if frames <= 0 || rateHz <= 0 {
		return 0
	}
	return float64(frames) * 1000.0 / float64(rateHz)
}

func findProjectClip(p *project.Project, name string) (project.Clip, int, bool) {
	if p == nil {
		return project.Clip{}, 0, false
	}
	for _, clip := range p.Clips {
		if clip.Name != name {
			continue
		}
		rateHz := 48000
		for _, asset := range p.Assets {
			if asset.Name == clip.Asset && asset.RateHz > 0 {
				rateHz = asset.RateHz
				break
			}
		}
		return clip, rateHz, true
	}
	return project.Clip{}, 0, false
}

// A timeline is a single snapshot. A linked cut may add thousands of
// placements, but it rarely adds a new sample rate. Resolve the clips
// once and share a tempo map per rate only within this projection.
type timelineAudio struct {
	project *project.Project
	clips   map[string]*project.Clip
	rates   map[string]int
	clocks  map[int]*project.TempoMap
}

func newTimelineAudio(p *project.Project) *timelineAudio {
	a := &timelineAudio{project: p, clips: make(map[string]*project.Clip, len(p.Clips)), rates: make(map[string]int, len(p.Assets)), clocks: make(map[int]*project.TempoMap)}
	for i := range p.Clips {
		c := &p.Clips[i]
		if a.clips[c.Name] == nil {
			a.clips[c.Name] = c
		}
	}
	for _, asset := range p.Assets {
		if asset.RateHz > 0 && a.rates[asset.Name] == 0 {
			a.rates[asset.Name] = asset.RateHz
		}
	}
	return a
}

func (a *timelineAudio) envelope(placement project.Placement) (clipHandleEnvelope, bool) {
	clip := a.clips[placement.Content]
	if clip == nil {
		return clipHandleEnvelope{}, false
	}
	rateHz := a.rates[clip.Asset]
	regionFrames := clip.PlaybackFrames()
	if regionFrames <= 0 {
		return clipHandleEnvelope{}, false
	}
	if rateHz <= 0 {
		rateHz = 48000
	}
	placementFrames := regionFrames
	clock, loaded := a.clocks[rateHz]
	if !loaded {
		p := a.project
		clock, _ = project.NewTempoMap(p.MeterMap(), rateHz, int64(p.TempoMilli), project.SongTempoChanges(p))
		a.clocks[rateHz] = clock
	}
	if clock != nil && placement.LengthTicks > 0 {
		startSample := clock.SampleAtTick(placement.AtTick)
		endSample := clock.SampleAtTick(placement.AtTick + placement.LengthTicks)
		if endSample > startSample {
			placementFrames = endSample - startSample
		}
	}
	fadeIn := max(int64(0), min(regionFrames, clip.FadeInFrames))
	fadeOut := max(int64(0), min(regionFrames, clip.FadeOutFrames))
	gainDB := clampRange(clip.GainDB, -60, 24)
	audibleEnd := clampUnit(float64(regionFrames) / float64(placementFrames))
	fadeInRatio := clampUnit(float64(fadeIn) / float64(placementFrames))
	fadeOutSpan := clampUnit(float64(fadeOut) / float64(placementFrames))
	fadeOutEnd := audibleEnd
	fadeOutStart := max(0.0, fadeOutEnd-fadeOutSpan)
	return clipHandleEnvelope{
		ClipName:          clip.Name,
		StartFrame:        clip.StartFrame,
		EndFrame:          clip.EndFrame,
		RegionFrames:      regionFrames,
		PlacementFrames:   placementFrames,
		RateHz:            rateHz,
		GainDB:            gainDB,
		FadeInFrames:      fadeIn,
		FadeOutFrames:     fadeOut,
		AudibleEndRatio:   audibleEnd,
		FadeInRatio:       fadeInRatio,
		FadeOutStartRatio: fadeOutStart,
		FadeOutEndRatio:   fadeOutEnd,
		GainYRatio:        clipGainYRatio(gainDB),
	}, true
}

// clipFadePaths builds the SVG envelope curve and corner fade shade paths
// inside a 1000x100 viewBox.
func clipFadePaths(fadeInRatio, fadeOutStartRatio, fadeOutEndRatio, gainYRatio float64) (curve, inShade, outShade string) {
	inX := clampRange(fadeInRatio*1000, 0, 1000)
	outStartX := clampRange(fadeOutStartRatio*1000, 0, 1000)
	outEndX := clampRange(fadeOutEndRatio*1000, outStartX, 1000)
	gainY := clampRange(gainYRatio*100, 8, 92)

	if inX > 0.25 {
		ctrlInX := inX * 0.45
		ctrlInY := gainY + (100-gainY)*0.55
		inShade = fmt.Sprintf("M0 0 L%.2f 0 L%.2f %.2f Q%.2f %.2f 0 100 Z", inX, inX, gainY, ctrlInX, ctrlInY)
	}
	if outEndX-outStartX > 0.25 {
		ctrlOutX := outStartX + (outEndX-outStartX)*0.55
		ctrlOutY := gainY + (100-gainY)*0.55
		outShade = fmt.Sprintf("M%.2f 0 L%.2f 0 L%.2f 100 Q%.2f %.2f %.2f %.2f Z", outStartX, outEndX, outEndX, ctrlOutX, ctrlOutY, outStartX, gainY)
	}

	if inX <= outStartX {
		if inX > 0.25 {
			ctrlInX := inX * 0.45
			ctrlInY := gainY + (100-gainY)*0.55
			curve = fmt.Sprintf("M0 100 Q%.2f %.2f %.2f %.2f", ctrlInX, ctrlInY, inX, gainY)
		} else {
			curve = fmt.Sprintf("M0 %.2f", gainY)
		}
		curve += fmt.Sprintf(" L%.2f %.2f", outStartX, gainY)
		if outEndX-outStartX > 0.25 {
			ctrlOutX := outStartX + (outEndX-outStartX)*0.55
			ctrlOutY := gainY + (100-gainY)*0.55
			curve += fmt.Sprintf(" Q%.2f %.2f %.2f 100", ctrlOutX, ctrlOutY, outEndX)
		} else if outEndX < 999.75 {
			curve += fmt.Sprintf(" L%.2f %.2f L%.2f 100", outEndX, gainY, outEndX)
		}
		if outEndX < 999.75 {
			curve += " L1000 100"
		}
		return curve, inShade, outShade
	}

	// Overlapping fades: draw both slopes cleanly without folding backwards.
	ctrlInX := inX * 0.45
	ctrlInY := gainY + (100-gainY)*0.55
	ctrlOutX := outStartX + (outEndX-outStartX)*0.55
	ctrlOutY := gainY + (100-gainY)*0.55
	curve = fmt.Sprintf("M0 100 Q%.2f %.2f %.2f %.2f M%.2f %.2f Q%.2f %.2f %.2f 100",
		ctrlInX, ctrlInY, inX, gainY, outStartX, gainY, ctrlOutX, ctrlOutY, outEndX)
	if outEndX < 999.75 {
		curve += " L1000 100"
	}
	return curve, inShade, outShade
}

func clipGainLabel(db float64) string {
	if math.Abs(db) < 0.05 {
		return "0.0 dB"
	}
	return fmt.Sprintf("%+.1f dB", db)
}

func (a *timelineAudio) overlay(placement project.Placement) (gosx.Node, gosx.AttrList) {
	env, ok := a.envelope(placement)
	if !ok {
		return gosx.Fragment(), nil
	}
	curvePath, inShade, outShade := clipFadePaths(env.FadeInRatio, env.FadeOutStartRatio, env.FadeOutEndRatio, env.GainYRatio)
	attrs := gosx.Attrs(
		gosx.Attr("data-clip-name", env.ClipName),
		gosx.Attr("data-clip-start", strconv.FormatInt(env.StartFrame, 10)),
		gosx.Attr("data-clip-end", strconv.FormatInt(env.EndFrame, 10)),
		gosx.Attr("data-clip-region-frames", strconv.FormatInt(env.RegionFrames, 10)),
		gosx.Attr("data-clip-placement-frames", strconv.FormatInt(env.PlacementFrames, 10)),
		gosx.Attr("data-clip-rate-hz", strconv.Itoa(env.RateHz)),
		gosx.Attr("data-clip-fade-in", strconv.FormatInt(env.FadeInFrames, 10)),
		gosx.Attr("data-clip-fade-out", strconv.FormatInt(env.FadeOutFrames, 10)),
		gosx.Attr("data-clip-gain-db", strconv.FormatFloat(env.GainDB, 'f', -1, 64)),
		gosx.Attr("data-clip-audible-end", strconv.FormatFloat(env.AudibleEndRatio, 'f', 6, 64)),
	)
	svg := gosx.El("svg", gosx.Attrs(
		gosx.Attr("class", "clip-fade-svg"),
		gosx.Attr("data-clip-fade-svg", ""),
		gosx.Attr("viewBox", "0 0 1000 100"),
		gosx.Attr("preserveAspectRatio", "none"),
		gosx.Attr("aria-hidden", "true"),
		gosx.Attr("focusable", "false"),
	),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "clip-fade-shade"), gosx.Attr("data-clip-fade-in-shade", ""), gosx.Attr("d", inShade))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "clip-fade-shade"), gosx.Attr("data-clip-fade-out-shade", ""), gosx.Attr("d", outShade))),
		gosx.El("line", gosx.Attrs(gosx.Attr("class", "clip-gain-unity"), gosx.Attr("x1", "0"), gosx.Attr("y1", fmt.Sprintf("%.1f", clipUnityYPercent)), gosx.Attr("x2", "1000"), gosx.Attr("y2", fmt.Sprintf("%.1f", clipUnityYPercent)))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "clip-fade-curve"), gosx.Attr("data-clip-fade-curve", ""), gosx.Attr("d", curvePath))),
	)
	fadeInLeft := clampRange(env.FadeInRatio*100, 0, 92)
	fadeOutLeft := clampRange(env.FadeOutStartRatio*100, 4, 94)
	gainTop := clampRange(env.GainYRatio*100, 8, 92)
	fadeInText := fmt.Sprintf("%.0f ms", clipFadeMS(env.FadeInFrames, env.RateHz))
	fadeOutText := fmt.Sprintf("%.0f ms", clipFadeMS(env.FadeOutFrames, env.RateHz))
	gainText := clipGainLabel(env.GainDB)
	handles := gosx.El("div", gosx.Attrs(gosx.Attr("class", "clip-handles")),
		gosx.El("button", gosx.Attrs(
			gosx.Attr("type", "button"),
			gosx.Attr("class", "clip-handle clip-fade-handle start"),
			gosx.Attr("data-clip-handle", "fadeIn"),
			gosx.Attr("role", "slider"),
			gosx.Attr("aria-label", "Fade in for "+env.ClipName),
			gosx.Attr("aria-valuemin", "0"),
			gosx.Attr("aria-valuemax", strconv.FormatInt(env.RegionFrames, 10)),
			gosx.Attr("aria-valuenow", strconv.FormatInt(env.FadeInFrames, 10)),
			gosx.Attr("aria-valuetext", fadeInText),
			gosx.Attr("title", "Drag fade-in handle ("+fadeInText+")"),
			gosx.Attr("style", fmt.Sprintf("left:%.3f%%", fadeInLeft)),
		)),
		gosx.El("button", gosx.Attrs(
			gosx.Attr("type", "button"),
			gosx.Attr("class", "clip-handle clip-fade-handle end"),
			gosx.Attr("data-clip-handle", "fadeOut"),
			gosx.Attr("role", "slider"),
			gosx.Attr("aria-label", "Fade out for "+env.ClipName),
			gosx.Attr("aria-valuemin", "0"),
			gosx.Attr("aria-valuemax", strconv.FormatInt(env.RegionFrames, 10)),
			gosx.Attr("aria-valuenow", strconv.FormatInt(env.FadeOutFrames, 10)),
			gosx.Attr("aria-valuetext", fadeOutText),
			gosx.Attr("title", "Drag fade-out handle ("+fadeOutText+")"),
			gosx.Attr("style", fmt.Sprintf("left:%.3f%%", fadeOutLeft)),
		)),
		gosx.El("button", gosx.Attrs(
			gosx.Attr("type", "button"),
			gosx.Attr("class", "clip-handle clip-gain-handle"),
			gosx.Attr("data-clip-handle", "gainDB"),
			gosx.Attr("role", "slider"),
			gosx.Attr("aria-orientation", "vertical"),
			gosx.Attr("aria-label", "Clip gain for "+env.ClipName),
			gosx.Attr("aria-valuemin", "-60"),
			gosx.Attr("aria-valuemax", "24"),
			gosx.Attr("aria-valuenow", strconv.FormatFloat(env.GainDB, 'f', 1, 64)),
			gosx.Attr("aria-valuetext", gainText),
			gosx.Attr("title", "Drag vertically to adjust clip gain ("+gainText+")"),
			gosx.Attr("style", fmt.Sprintf("top:%.3f%%", gainTop)),
		)),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "clip-handle-tooltip"), gosx.Attr("data-clip-tooltip", ""), gosx.BoolAttr("hidden"), gosx.Attr("aria-hidden", "true"))),
	)
	return gosx.Fragment(svg, handles), attrs
}

func placementClipSettingsEditor(p *project.Project, v workspace, csrf string, placement project.Placement) gosx.Node {
	clip, _, ok := findProjectClip(p, placement.Content)
	if !ok {
		return gosx.Fragment()
	}
	frames := clip.EndFrame
	for _, asset := range p.Assets {
		if asset.Name == clip.Asset && asset.Frames > frames {
			frames = asset.Frames
		}
	}
	form := ui.Form(ui.FormProps{
		Action:   "/__actions/clip",
		CSRF:     csrf,
		Revision: v.Revision,
		ReturnTo: placementURL(placement.ID),
		Class:    "action-form",
	},
		hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		hidden("pattern", clip.Name),
		hidden("action", "clip-settings"),
		field("Start (source frame)", wholeInput("start", int(clip.StartFrame), 0, int(max(int64(0), frames-1)))),
		field("End (exclusive source frame)", wholeInput("end", int(clip.EndFrame), 1, int(max(int64(1), frames)))),
		field("Clip gain (dB)", numberInput("gainDB", strconv.FormatFloat(clip.GainDB, 'f', -1, 64), "-60", "24")),
		field("Fade in (source frames)", wholeInput("fadeIn", int(clip.FadeInFrames), 0, int(max(int64(0), frames)))),
		field("Fade out (source frames)", wholeInput("fadeOut", int(clip.FadeOutFrames), 0, int(max(int64(0), frames)))),
		submit("", "", "Save clip fades & gain"),
	)
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-clip-settings"), gosx.Attr("data-clip-settings-box", clip.Name)),
		gosx.El("summary", gosx.Text(fmt.Sprintf("Clip fades & gain · %s", clipGainLabel(clip.GainDB)))),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Drag the corner fade handles or horizontal gain bar on the timeline block, or edit exact values below for "+clip.Name+".")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), form),
	)
}
