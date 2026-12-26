package project

import (
	"fmt"
	"m31labs.dev/cicada/musictime"
	"m31labs.dev/cicada/notation"
	"sort"
	"strconv"
	"strings"
)

type Arrangement struct {
	Placements []Placement   `json:"placements" cicada:"Named regions in source order"`
	Markers    []Marker      `json:"markers" cicada:"Named musical positions"`
	Tempos     []TempoChange `json:"tempos,omitempty" cicada:"Ordered bar-boundary tempo steps" introduced:"cicada.project/2"`
}
type Placement struct {
	ID          string `json:"id" cicada:"Stable placement identity"`
	Track       string `json:"track" cicada:"Track identifier"`
	Content     string `json:"content" cicada:"Pattern or audio clip identifier"`
	AtTick      int64  `json:"at_tick" cicada:"Absolute start tick" unit:"tick"`
	LengthTicks int64  `json:"length_ticks" cicada:"Exclusive duration" unit:"tick"`
	SongPhase   bool   `json:"song_phase,omitempty" cicada:"Use the song's pattern origin for this placement" introduced:"cicada.project/2"`
	// GainDB and OffsetFrames apply to an audio placement only. The gain adds to the clip's.
	GainDB       *float64 `json:"gain_db,omitempty" cicada:"Placement gain added to the clip gain" unit:"dB" range:"-60..24" introduced:"cicada.project/2"`
	OffsetFrames int64    `json:"offset_frames,omitempty" cicada:"Source frames skipped at the start of the clip region" unit:"frames" introduced:"cicada.project/2"`
}
type Marker struct {
	ID     string `json:"id" cicada:"Stable marker identity"`
	AtTick int64  `json:"at_tick" cicada:"Absolute marker tick" unit:"tick"`
}

// Section is the listening range starting at a marker, with an exclusive end.
type Section struct {
	Marker
	EndTick int64
}

// Sections returns markers in timeline order. Coincident markers name the
// same range. A marker at or past the music's end has no playable range.
func (a *Arrangement) Sections(songEnd int64) []Section {
	sections := make([]Section, len(a.Markers))
	for i, marker := range a.Markers {
		sections[i].Marker = marker
	}
	sort.SliceStable(sections, func(i, j int) bool { return sections[i].AtTick < sections[j].AtTick })
	end := songEnd
	for i := len(sections) - 1; i >= 0; i-- {
		sections[i].EndTick = max(sections[i].AtTick, end)
		if i == 0 || sections[i-1].AtTick < sections[i].AtTick {
			end = min(end, sections[i].AtTick)
		}
	}
	return sections
}

func arrangementPlacements(p *Project) []Placement {
	if p.Arrange == nil {
		return nil
	}
	return p.Arrange.Placements
}
func lowerArrangement(p *Project, s *notation.Score) {
	if s.Arrange == nil {
		return
	}
	p.useFormat2()
	p.p2Syntax = true
	p.Arrange = &Arrangement{Placements: []Placement{}, Markers: []Marker{}}
	for _, v := range s.Arrange.Placements {
		p.Arrange.Placements = append(p.Arrange.Placements, Placement{ID: v.Name, Track: v.Track, Content: v.Content, AtTick: v.AtTick, LengthTicks: v.LengthTicks, SongPhase: v.SongPhase(), GainDB: v.GainDB, OffsetFrames: v.OffsetFrames})
	}
	for _, v := range s.Arrange.Markers {
		p.Arrange.Markers = append(p.Arrange.Markers, Marker{ID: v.Name, AtTick: v.AtTick})
	}
	meterMap := p.MeterMap()
	for _, v := range s.Arrange.Tempos {
		at, _ := notation.MusicalTicks(meterMap, v.At, true)
		bpm, _ := strconv.ParseFloat(v.Value, 64)
		bar, _ := meterMap.BarAt(at)
		p.Arrange.Tempos = append(p.Arrange.Tempos, TempoChange{Bar: int(bar), BPMMilli: int(float64(CanonicalTempo(bpm)*1000) + 0.5)})
	}
}
func arrangementSource(a *Arrangement) string {
	var out strings.Builder
	out.WriteString("arrange {")
	for _, t := range a.Tempos {
		fmt.Fprintf(&out, "\n  tempo @%d.1.1 %s", t.Bar+1, strconv.FormatFloat(float64(t.BPMMilli)/1000, 'f', -1, 64))
	}
	for _, p := range a.Placements {
		fmt.Fprintf(&out, "\n  place %s %s %s {\n    at = %dticks\n    length = %dticks", p.ID, p.Track, p.Content, p.AtTick, p.LengthTicks)
		if p.SongPhase {
			out.WriteString("\n    phase = song")
		}
		if p.GainDB != nil {
			fmt.Fprintf(&out, "\n    gain = %sdB", decimal(*p.GainDB))
		}
		if p.OffsetFrames != 0 {
			fmt.Fprintf(&out, "\n    offset = %dframes", p.OffsetFrames)
		}
		out.WriteString("\n  }")
	}
	for _, m := range a.Markers {
		fmt.Fprintf(&out, "\n  marker %s {\n    at = %dticks\n  }", m.ID, m.AtTick)
	}
	out.WriteString("\n}")
	return out.String()
}
func validateArrangementProject(p *Project) error {
	if p.Arrange == nil {
		return nil
	}
	if !p.formatAtLeast2() || p.Edition != 2 || len(p.Song) != 0 {
		return fmt.Errorf("CICADA-ARRANGEMENT: arrange requires edition 2 and exclusive arrangement authority")
	}
	if err := musictime.ValidateTempoChanges(p.Arrange.Tempos); err != nil {
		return err
	}
	for _, placement := range p.Arrange.Placements {
		if !validID(placement.ID) {
			return fmt.Errorf("CICADA-ARRANGEMENT: invalid placement ID %q", placement.ID)
		}
		for _, track := range p.Tracks {
			if track.ID == placement.Track && track.Kind != "audio" && !hasSlot(track, placement.Content) {
				return fmt.Errorf("CICADA-ARRANGEMENT: placement %s content has no track slot", placement.ID)
			}
		}
	}
	if p.Arrange.Placements == nil || p.Arrange.Markers == nil {
		return fmt.Errorf("CICADA-ARRANGEMENT: placement and marker arrays must be explicit")
	}
	for _, marker := range p.Arrange.Markers {
		if !validID(marker.ID) {
			return fmt.Errorf("CICADA-ARRANGEMENT: invalid marker ID %q", marker.ID)
		}
	}
	s := &notation.Score{Version: p.Edition, Arrange: &notation.Arrangement{}}
	// The rebuilt score reads tempo positions on the project's meter.
	if m := p.Meter; m != nil {
		s.SetMeter(&notation.Meter{Beats: int64(m.Numerator), Unit: int64(m.Denominator)})
	}
	for _, t := range p.Tracks {
		s.Tracks = append(s.Tracks, notation.Track{Name: t.ID, Kind: t.Kind})
	}
	for _, v := range p.Patterns {
		s.Patterns = append(s.Patterns, notation.Pattern{Name: v.ID, Kind: v.Kind})
	}
	for _, v := range p.Assets {
		s.Assets = append(s.Assets, notation.Asset{Name: v.Name, Path: v.Path, SHA256: v.SHA256, Format: v.Format, Source: v.Source, Frames: v.Frames, RateHz: v.RateHz, Channels: v.Channels})
	}
	for _, v := range p.Clips {
		s.Clips = append(s.Clips, notation.Clip{Name: v.Name, Asset: v.Asset, StartFrame: v.StartFrame, EndFrame: v.EndFrame, GainDB: v.GainDB, FadeInFrames: v.FadeInFrames, FadeOutFrames: v.FadeOutFrames, FadeInShape: v.FadeInShape, FadeOutShape: v.FadeOutShape, Reverse: v.Reverse, Warp: v.Warp})
	}
	for _, v := range p.Kits {
		s.Kits = append(s.Kits, notation.Kit{Name: v.ID})
	}
	for _, v := range p.Arrange.Placements {
		params := []notation.Param{{Name: "at", Value: strconv.FormatInt(v.AtTick, 10) + "ticks"}, {Name: "length", Value: strconv.FormatInt(v.LengthTicks, 10) + "ticks"}}
		if v.SongPhase {
			params = append(params, notation.Param{Name: "phase", Value: "song"})
		}
		if v.GainDB != nil {
			params = append(params, notation.Param{Name: "gain", Value: strconv.FormatFloat(*v.GainDB, 'f', -1, 64) + "dB"})
		}
		if v.OffsetFrames != 0 {
			params = append(params, notation.Param{Name: "offset", Value: strconv.FormatInt(v.OffsetFrames, 10) + "frames"})
		}
		s.Arrange.Placements = append(s.Arrange.Placements, notation.Placement{Name: v.ID, Track: v.Track, Content: v.Content, AtTick: v.AtTick, LengthTicks: v.LengthTicks, Params: params, GainDB: v.GainDB, OffsetFrames: v.OffsetFrames})
	}
	for _, v := range p.Arrange.Markers {
		s.Arrange.Markers = append(s.Arrange.Markers, notation.Marker{Name: v.ID, AtTick: v.AtTick, Params: []notation.Param{{Name: "at", Value: strconv.FormatInt(v.AtTick, 10) + "ticks"}}})
	}
	for _, t := range p.Arrange.Tempos {
		s.Arrange.Tempos = append(s.Arrange.Tempos, notation.ArrangementTempo{At: fmt.Sprintf("@%d.1.1", t.Bar+1), Value: strconv.FormatFloat(float64(t.BPMMilli)/1000, 'f', -1, 64)})
	}
	if ds := notation.ValidateArrangement(s); len(ds) > 0 {
		return fmt.Errorf("%s: %s", ds[0].Code, ds[0].Message)
	}
	return nil
}
