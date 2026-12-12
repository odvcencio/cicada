package scoretheory

import (
	"m31labs.dev/cicada/internal/musicmath"
)

// The key read from the notes.
//
// Method, in whole numbers. Each pitched event adds its length in ticks
// (End - Tick) to each pitch class it holds, once per event (octave doubling
// inside one event counts once). Events of drum, audio and fx tracks are not
// counted; notes made by arp, chord, strum or performance patterns are, since
// they sound. musicmath.KeyCorrelationRank correlates those 12 numbers with the
// 24 Krumhansl-Kessler profiles (times 100) and ranks the keys without real
// numbers. The best key is the reading. Ties keep major before minor, then the
// lower root (the rank's own rule). When the ticks are all zero or all equal
// the correlation is undefined and the report has no reading.
//
// Relation to the written key is the rule of host/scoreaudition/keyreading.go
// (copied, not imported): "same" when tonic and parent major are the same,
// "relative" when only the parent major (the seven notes) is the same, else
// "different". A loop that avoids the tonic chord reads as its relative: that
// is information, not an error.
//
// in_key_permille is 1000 * (ticks on pitch classes of the written key) /
// (all ticks), rounded down; a scene named by --scene-key is held to its own key.

// maxDurationForRank keeps the rank's 64-bit sums from overflowing (it says
// 2^28 ticks per pitch class); larger inputs are shifted down together.
const maxDurationForRank = int64(1) << 26

func (c *readCtx) keyReading(events []Event) *KeyReading {
	var ticks [12]int64
	var inKey, all int64
	for _, e := range events {
		if e.Drum || len(e.Pitches) == 0 {
			continue
		}
		switch c.roles[e.Track] {
		case TrackDrums, TrackAudio, TrackFX:
			continue
		}
		length := e.End - e.Tick
		if length <= 0 {
			continue
		}
		set := musicmath.PCSetOf(e.Pitches...)
		_, keySet := c.sceneTonicSet(e.Scene)
		for _, pc := range set.Members() {
			ticks[pc] += length
			all += length
			if keySet&musicmath.PCSetOf(pc) != 0 {
				inKey += length
			}
		}
	}
	if all == 0 {
		return nil
	}
	rankTicks := ticks
	for shift := 0; ; shift++ {
		var biggest int64
		for _, t := range rankTicks {
			biggest = max(biggest, t)
		}
		if biggest <= maxDurationForRank {
			break
		}
		for i := range rankTicks {
			rankTicks[i] >>= 1
		}
	}
	rank := musicmath.KeyCorrelationRank(rankTicks)
	if len(rank) == 0 {
		return nil
	}
	best := rank[0]
	scale := "major"
	parent := best.Root
	if best.Minor {
		scale, parent = "minor", (best.Root+3)%12
	}
	writtenParent := (c.key.Root + parentMajorOffset[c.key.Scale]) % 12
	relation := "different"
	switch {
	case parent == writtenParent && best.Root == c.key.Root:
		relation = "same"
	case parent == writtenParent:
		relation = "relative"
	}
	return &KeyReading{
		Key: RootName(best.Root) + " " + scale, Relation: relation,
		InKeyPermille: int(1000 * inKey / all), RMilli: best.RMilli,
	}
}
