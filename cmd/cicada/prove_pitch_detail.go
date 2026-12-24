package main

import (
	"fmt"
	"io"
	"math"

	"m31labs.dev/cicada/host/scoreaudition"
)

// Keep skipped notes even when there is no voice summary for the track.
type provePitchDetail struct {
	Track string              `json:"track"`
	Notes []provePitchReading `json:"notes"`
}

type provePitchReading struct {
	Bar              int      `json:"bar"`
	Tick             int64    `json:"tick"`
	Note             string   `json:"note"`
	WrittenHz        float64  `json:"written_hz"`
	Method           string   `json:"method"`
	LoudestHz        float64  `json:"loudest_hz,omitempty"`
	OffsetName       string   `json:"offset_name,omitempty"`
	OffsetCents      *float64 `json:"offset_cents,omitempty"`
	PianoResidualDB  *float64 `json:"piano_residual_db,omitempty"`
	FundamentalHz    float64  `json:"fundamental_hz,omitempty"`
	PeriodHz         float64  `json:"period_hz,omitempty"`
	Correlation      float64  `json:"correlation,omitempty"`
	Harmonics        int      `json:"harmonics,omitempty"`
	SpreadCents      *float64 `json:"spread_cents,omitempty"`
	SoundsWritten    string   `json:"sounds_written"`
	LoudestIsWritten string   `json:"loudest_is_written"`
	HarmonicPartials string   `json:"harmonic_partials"`
}

func pitchVerdict(skip string, pass bool) string {
	if skip != "" {
		return skip
	}
	if pass {
		return "pass"
	}
	return "fail"
}

func pitchDetailFor(track string, notes []scoreaudition.PitchNote) *provePitchDetail {
	detail := &provePitchDetail{Track: track, Notes: []provePitchReading{}}
	for i := range notes {
		n := &notes[i]
		if n.Track != track {
			continue
		}
		r := provePitchReading{
			Bar: n.Bar, Tick: n.Tick, Note: n.Name, WrittenHz: n.WrittenHz, PianoResidualDB: n.PianoResidualDB,
			SoundsWritten:    pitchVerdict(n.Skip, n.SoundsWritten),
			LoudestIsWritten: pitchVerdict(n.SkipLoudest, n.LoudestIsWritten),
			HarmonicPartials: pitchVerdict(n.SkipHarmonic, n.HarmonicPartials),
		}
		switch {
		case n.Skip != "":
			r.Method = "skipped"
		case n.NoSound:
			r.Method = "silent"
		case n.Chord != nil:
			r.Method = "chord"
			r.FundamentalHz = math.Round(n.Chord.Hz*100) / 100
			r.SpreadCents = &n.Chord.SpreadCents
		case n.Period != nil:
			r.Method = "period"
			r.PeriodHz = math.Round(n.Period.Hz*1000) / 1000
			r.Correlation = math.Round(n.Period.Correlation*1e6) / 1e6
			r.Harmonics = n.Period.Harmonics
			r.SpreadCents = &n.Period.SpreadCents
		case n.ShortWindow:
			r.Method = "overlap"
		default:
			r.Method = "spectrum"
		}
		if n.Skip == "" && !n.NoSound {
			r.LoudestHz = n.Loudest.Hz
			if n.HasWritten {
				r.OffsetName = n.OffsetName
				r.OffsetCents = &n.OffsetCents
			}
		}
		detail.Notes = append(detail.Notes, r)
	}
	return detail
}

func (d *provePitchDetail) writeText(w io.Writer) {
	fmt.Fprintf(w, "Pitch for %s (written / loudest / partials)\n", d.Track)
	for _, r := range d.Notes {
		fmt.Fprintf(w, "  bar %d tick %d  %s %.2f Hz  %s  %s / %s / %s", r.Bar, r.Tick, r.Note, r.WrittenHz, r.Method, r.SoundsWritten, r.LoudestIsWritten, r.HarmonicPartials)
		if r.LoudestHz > 0 {
			fmt.Fprintf(w, "  loudest %.2f Hz", r.LoudestHz)
		}
		if r.OffsetCents != nil {
			fmt.Fprintf(w, "  %+.1f cents from %s", *r.OffsetCents, r.OffsetName)
		}
		if r.FundamentalHz > 0 {
			fmt.Fprintf(w, "  fundamental %.2f Hz, spread %.1f cents", r.FundamentalHz, *r.SpreadCents)
		}
		if r.PianoResidualDB != nil {
			fmt.Fprintf(w, "  separated piano keys, residual %.1f dB", *r.PianoResidualDB)
		}
		if r.PeriodHz > 0 {
			fmt.Fprintf(w, "  period %.3f Hz, correlation %.6f, %d harmonics, spread %.1f cents", r.PeriodHz, r.Correlation, r.Harmonics, *r.SpreadCents)
		}
		fmt.Fprintln(w)
	}
}
