//go:build !tinygo

package engine

import "strconv"

// InsertPathLatencies reports the delay, in frames, of every track's path and
// every group bus's path, as New counts them: a track's own inserts plus the
// chain of its group bus and of each bus after it. Keyed gates get the extra
// audio delay New gives them. Only SampleRate, Tracks, each track's
// InsertChain, InsertDrive and GroupBus, and each group bus's InsertChain and
// OutGroupBus are read. longest is the largest path of all; New delays every
// track with a shorter path by the difference, and refuses a difference over
// MaxAlignFrames.
func InsertPathLatencies(cfg Config) (tracks, buses []int, longest int) {
	prepareKeyedGates(&cfg)
	own := make([]int, len(cfg.GroupBuses))
	for i := range cfg.GroupBuses {
		own[i] = trackInsertLatency(&TrackConfig{InsertChain: cfg.GroupBuses[i].InsertChain}, cfg.SampleRate)
	}
	buses = make([]int, len(cfg.GroupBuses))
	for i := range buses {
		// A bus chain is at most len(buses) long; the cap guards a cycle.
		for at, hops := i+1, 0; at >= 1 && at <= len(own) && hops <= len(own); hops++ {
			buses[i] += own[at-1]
			at = int(cfg.GroupBuses[at-1].OutGroupBus)
		}
		longest = max(longest, buses[i])
	}
	n := max(0, min(cfg.Tracks, MaxTracks))
	tracks = make([]int, n)
	for i := 0; i < n; i++ {
		tracks[i] = trackInsertLatency(&cfg.Track[i], cfg.SampleRate)
		if g := int(cfg.Track[i].GroupBus); g >= 1 && g <= len(buses) {
			tracks[i] += buses[g-1]
		}
		longest = max(longest, tracks[i])
	}
	return tracks, buses, longest
}

// MaxAlignFrames is the longest delay that aligns one track to the longest
// path (kernel/mix NewDelay).
const MaxAlignFrames = 4096

// InsertLatencyFrames is the delay of one insert stage in frames.
func InsertLatencyFrames(stage TrackEffectConfig, rate int) int {
	return trackInsertLatency(&TrackConfig{InsertChain: []TrackEffectConfig{stage}}, rate)
}

// alignError names the track and the delay when a track cannot be lined up
// with the longest path. track is the zero-based index; the text counts from 1.
func alignError(err error, track, frames int) error {
	return Error("track " + strconv.Itoa(track+1) + " needs " + strconv.Itoa(frames) + " frames of delay to line up with the longest insert path, and the limit is " + strconv.Itoa(MaxAlignFrames) + " (" + err.Error() + ")")
}
