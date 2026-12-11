package runlog

import (
	"math"
	"sort"
	"time"
)

// Trend marks: a row is marked when its failure share rises by 10 points or
// its median by 20 % against the row before, with at least 20 runs in each.
const (
	TrendMinRuns       = 20
	trendPointsNumer   = 10 // points, out of 100
	trendMedianPercent = 20
)

// Values of TrendQuery.By.
const (
	ByBinary = "binary"
	ByDay    = "day"
)

// TrendQuery asks for failure and duration by binary revision or by day.
type TrendQuery struct {
	Command string
	By      string // ByBinary (the default) or ByDay
	Since   time.Duration
	Now     time.Time
	// UTC groups days by UTC date; otherwise by local date.
	UTC bool
}

// TrendMark says a row got worse than the row before it.
type TrendMark struct {
	FailedUp      bool    `json:"failed_up"`
	MedianUp      bool    `json:"median_up"`
	FailedPoints  float64 `json:"failed_points"`  // change of the failure share, in points
	MedianPercent float64 `json:"median_percent"` // change of the median, in percent
}

// TrendRow is one binary revision or one day.
type TrendRow struct {
	Key           string  `json:"key"`
	Binary        string  `json:"binary,omitempty"`
	SoundRevision int     `json:"sound_revision"`
	Runs          int     `json:"runs"`
	Failed        int     `json:"failed"`
	FailedShare   float64 `json:"failed_share"`
	TopError      string  `json:"top_error"`
	MedianMS      float64 `json:"median_ms"`
	P90MS         float64 `json:"p90_ms"`
	// MSPerAudioS is the median of wall_ms / result.audio_seconds over the
	// runs that carry audio_seconds; null when none does.
	MSPerAudioS *float64   `json:"ms_per_audio_s"`
	Mark        *TrendMark `json:"mark"`
}

// TrendCrash points at a run that ended in internal_error.
type TrendCrash struct {
	Key   string `json:"key"`
	RunID string `json:"run_id"`
}

// TrendDoc is cicada.log.trend.v1.
type TrendDoc struct {
	Schema  string       `json:"schema"`
	OK      bool         `json:"ok"`
	Skipped int          `json:"skipped"`
	Command string       `json:"command"`
	By      string       `json:"by"`
	UTC     bool         `json:"utc"` // the zone of the day keys and of the text dates
	Runs    int          `json:"runs"`
	FirstAt string       `json:"first_at"`
	LastAt  string       `json:"last_at"`
	Rows    []TrendRow   `json:"rows"`
	Crashes []TrendCrash `json:"crashes"`
}

// Trend groups runs by binary revision in order of first use, or by UTC
// day. A run failed when its exit status is not 0.
func Trend(log *Log, q TrendQuery) (TrendDoc, error) {
	by := q.By
	if by == "" {
		by = ByBinary
	}
	if by != ByBinary && by != ByDay {
		return TrendDoc{}, &Error{Code: CodeUsage, Message: `--by must be "binary" or "day"`}
	}
	doc := TrendDoc{Schema: TrendSchema, OK: true, Skipped: log.Skipped, Command: q.Command, By: by, UTC: q.UTC, Rows: []TrendRow{}, Crashes: []TrendCrash{}}
	cutoff := nowOr(q.Now).Add(-q.Since)

	type group struct {
		row    TrendRow
		walls  []float64
		perSec []float64
		errors map[string]int
	}
	var order []*group
	byKey := map[string]*group{}
	for _, e := range log.Entries {
		l := e.Line
		if q.Command != "" && l.Command != q.Command {
			continue
		}
		if q.Since > 0 && e.At.Before(cutoff) {
			continue
		}
		at := e.At.Local()
		if q.UTC {
			at = e.At.UTC()
		}
		key := at.Format("2006-01-02")
		if by == ByBinary {
			key = binaryLabel(l.Binary, true)
		}
		g := byKey[key]
		if g == nil {
			g = &group{row: TrendRow{Key: key, SoundRevision: l.Binary.SoundRevision}, errors: map[string]int{}}
			if by == ByBinary {
				g.row.Binary = key
			}
			byKey[key] = g
			order = append(order, g)
		}
		g.row.Runs++
		g.walls = append(g.walls, l.WallMS)
		if secs, _ := l.Result["audio_seconds"].(float64); secs > 0 {
			g.perSec = append(g.perSec, l.WallMS/secs)
		}
		if l.Exit != 0 {
			g.row.Failed++
		}
		if l.ErrorCode != "" {
			g.errors[l.ErrorCode]++
		}
		if l.ErrorCode == "internal_error" {
			doc.Crashes = append(doc.Crashes, TrendCrash{Key: key, RunID: l.ID})
		}
		doc.Runs++
		if doc.FirstAt == "" {
			doc.FirstAt = l.At
		}
		doc.LastAt = l.At
	}
	for i, g := range order {
		r := g.row
		r.FailedShare = float64(r.Failed) / float64(r.Runs)
		sort.Float64s(g.walls)
		r.MedianMS = median(g.walls)
		r.P90MS = nearestRank(g.walls, 0.9)
		if len(g.perSec) > 0 {
			sort.Float64s(g.perSec)
			m := median(g.perSec)
			r.MSPerAudioS = &m
		}
		best := 0
		for code, n := range g.errors {
			if n > best || (n == best && code < r.TopError) {
				best, r.TopError = n, code
			}
		}
		if i > 0 {
			r.Mark = trendMark(order[i-1].row, g.row, order[i-1].walls, g.walls)
		}
		doc.Rows = append(doc.Rows, r)
	}
	return doc, nil
}

// trendMark compares a row with the one before it. Both walls slices are
// sorted. The share test uses integers so 10 points exactly counts.
func trendMark(prev, cur TrendRow, prevWalls, curWalls []float64) *TrendMark {
	if prev.Runs < TrendMinRuns || cur.Runs < TrendMinRuns {
		return nil
	}
	// share up by >= 10 points: cur.Failed/cur.Runs - prev.Failed/prev.Runs >= 10/100
	failedUp := (cur.Failed*prev.Runs-prev.Failed*cur.Runs)*100 >= trendPointsNumer*cur.Runs*prev.Runs
	prevMedian, curMedian := median(prevWalls), median(curWalls)
	// float64(...) rounds the product: the compiler may not fuse it with the
	// subtraction (scripts/check-fma.sh), so the verdict is the same everywhere.
	medianUp := prevMedian > 0 && curMedian*100 >= float64(prevMedian*(100+trendMedianPercent))-1e-9
	if !failedUp && !medianUp {
		return nil
	}
	m := &TrendMark{FailedUp: failedUp, MedianUp: medianUp}
	m.FailedPoints = math.Round((float64(cur.Failed)/float64(cur.Runs) - float64(prev.Failed)/float64(prev.Runs)) * 100)
	if prevMedian > 0 {
		m.MedianPercent = math.Round((curMedian/prevMedian - 1) * 100)
	}
	return m
}

// median of a sorted slice; the mean of the two middle values when even.
func median(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// nearestRank is the p-th percentile of a sorted slice by nearest rank.
func nearestRank(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	rank := int(math.Ceil(p*float64(n))) - 1
	if rank < 0 {
		rank = 0
	}
	return sorted[rank]
}
