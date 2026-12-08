package scoretheory

import (
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/internal/styles"
)

// a style card's theory block. --style <id> reads with the card's
// profile (unless --profile was given), declares the card's timelines on
// every drum track that has the lane, and lets the card's rows name a lane's
// cell (class card).

// applyCard declares the card's timelines and keeps its rows. A timeline is
// declared for each drum track that plays a pattern with that lane written; a
// flag that already declares the lane of the track wins. A card timeline for a
// lane no track has is dropped without a word: a card speaks for any score.
func (c *readCtx) applyCard(card *styles.CardTheory) {
	if card == nil {
		return
	}
	c.cardRows = card.Rows
	spans := c.playedSpans()
	players := playersOf(spans)
	for _, tl := range card.Timelines {
		for ti := range c.p.Tracks {
			if !c.isDrumTrack(ti) || c.hasDeclaration(c.p.Tracks[ti].ID, tl.Lane) {
				continue
			}
			has := false
			for pi, tracks := range players {
				src := c.sourcePattern(c.p.Patterns[pi].ID)
				if src == nil || !containsInt(tracks, ti) {
					continue
				}
				for _, l := range src.Lanes {
					has = has || l.Name == tl.Lane
				}
			}
			if has {
				c.opts.Timelines = append(c.opts.Timelines, TimelineDecl{Track: c.p.Tracks[ti].ID, Lane: tl.Lane, Timeline: tl.Timeline, From: FromStyle})
			}
		}
	}
}

func (c *readCtx) hasDeclaration(track, lane string) bool {
	for _, d := range c.opts.Timelines {
		if d.Lane == lane && (d.Track == track || d.Track == "") {
			return true
		}
	}
	return false
}

// cardHas reports whether the style card states the cell as the row of this
// pattern and lane.
func (c *readCtx) cardHas(in rhythmInput, cell musicmath.Rhythm) bool {
	row := musicmath.Rhythm{N: in.steps, Bits: in.bits}
	for _, r := range c.cardRows {
		if r.Pattern == in.pattern && r.Lane == in.lane && rowIs(row, cell, r.Is) {
			return true
		}
	}
	return false
}

// CardRowHolds reports whether a lane's reading is what a card row's "is"
// says it is.
func CardRowHolds(x Rhythm, is string) bool {
	row := musicmath.Rhythm{N: x.Steps}
	for _, o := range x.Onsets {
		row.Bits |= uint64(1) << uint(o)
	}
	return rowIs(row, row.Cell(), is)
}

// rowIs tests the text of a card row against a row and its cell.
//
//	E(k,n)           the whole row (n is its length) or its cell (n is its period) is Euclid(k,n)
//	E(k,n)+r         the same, delayed r steps
//	timeline:<id>[+r] the cell is the timeline's row, delayed r steps
//	pulse:<p>[+o]    the cell is one hit every p steps, from step o
func rowIs(row, cell musicmath.Rhythm, is string) bool {
	body, delay := is, 0
	if i := strings.LastIndex(is, "+"); i >= 0 {
		n, err := strconv.Atoi(is[i+1:])
		if err != nil {
			return false
		}
		body, delay = is[:i], n
	}
	switch {
	case strings.HasPrefix(body, "E(") && strings.HasSuffix(body, ")"):
		kn := strings.Split(body[2:len(body)-1], ",")
		if len(kn) != 2 {
			return false
		}
		k, err1 := strconv.Atoi(kn[0])
		n, err2 := strconv.Atoi(kn[1])
		if err1 != nil || err2 != nil || k < 1 || n < 1 || k > n || n > musicmath.MaxSteps {
			return false
		}
		want := musicmath.Euclid(k, n).Rotate(delay)
		return n == row.N && row.Bits == want.Bits || n == cell.N && cell.Bits == want.Bits
	case strings.HasPrefix(body, "timeline:"):
		t, ok := musicmath.TimelineByID(strings.TrimPrefix(body, "timeline:"))
		if !ok {
			return false
		}
		want := t.Rhythm().Rotate(delay)
		return want.N == cell.N && want.Bits == cell.Bits
	case strings.HasPrefix(body, "pulse:"):
		p, err := strconv.Atoi(strings.TrimPrefix(body, "pulse:"))
		if err != nil || p < 1 || p > musicmath.MaxSteps || delay >= p {
			return false
		}
		return cell.N == p && cell.Bits == uint64(1)<<uint(delay)
	}
	return false
}
