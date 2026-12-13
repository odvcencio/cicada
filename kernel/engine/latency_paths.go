//go:build !tinygo

package engine

import "strconv"

// InsertPathLatencies reports the delay, in frames, of every track's path and
// every group bus's path, as New counts them: a track's own inserts plus the
// longest downstream chain across its group bus and parallel bus sends. Keyed
// gates get the extra audio delay New gives them. SampleRate, Tracks, each
// track's InsertChain, InsertDrive and GroupBus, each group bus's InsertChain
// and OutGroupBus, and Routing (TrackBusSends / BusBusSends) are read. longest
// is the largest path of all; New aligns every track to longest, and refuses
// an alignment delay over MaxAlignFrames.
func InsertPathLatencies(cfg Config) (tracks, buses []int, longest int) {
	prepareKeyedGates(&cfg)
	own := make([]int, len(cfg.GroupBuses))
	for i := range cfg.GroupBuses {
		own[i] = trackInsertLatency(&TrackConfig{InsertChain: cfg.GroupBuses[i].InsertChain}, cfg.SampleRate)
	}
	buses = make([]int, len(cfg.GroupBuses))
	var busSends [][]BusSendConfig
	if cfg.Routing != nil {
		busSends = cfg.Routing.BusBusSends
	}
	// Walk the bus DAG with a depth bound so unvalidated configs with cycles
	// cannot loop infinitely or panic.
	state := make([]uint8, len(own))
	var visitBus func(i int) int
	visitBus = func(i int) int {
		if i < 0 || i >= len(own) {
			return 0
		}
		if state[i] == 2 {
			return buses[i]
		}
		if state[i] == 1 {
			return own[i]
		}
		state[i] = 1
		down := 0
		if out := int(cfg.GroupBuses[i].OutGroupBus); out >= 1 && out <= len(own) {
			down = visitBus(out - 1)
		}
		if i < len(busSends) {
			for _, s := range busSends[i] {
				if s.Gain > 0 && s.Bus >= 1 && int(s.Bus) <= len(own) {
					if d := visitBus(int(s.Bus) - 1); d > down {
						down = d
					}
				}
			}
		}
		buses[i] = own[i] + down
		state[i] = 2
		return buses[i]
	}
	for i := range buses {
		longest = max(longest, visitBus(i))
	}
	n := max(0, min(cfg.Tracks, MaxTracks))
	tracks = make([]int, n)
	var trackSends [][]BusSendConfig
	if cfg.Routing != nil {
		trackSends = cfg.Routing.TrackBusSends
	}
	for i := 0; i < n; i++ {
		tracks[i] = trackInsertLatency(&cfg.Track[i], cfg.SampleRate)
		down := 0
		if g := int(cfg.Track[i].GroupBus); g >= 1 && g <= len(buses) {
			down = buses[g-1]
		}
		if i < len(trackSends) {
			for _, s := range trackSends[i] {
				if s.Gain > 0 && s.Bus >= 1 && int(s.Bus) <= len(buses) && buses[int(s.Bus)-1] > down {
					down = buses[int(s.Bus)-1]
				}
			}
		}
		tracks[i] += down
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
