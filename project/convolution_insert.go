package project

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/kernel/engine"
)

// MaxConvolutionInserts is the most convolution inserts a project may hold on
// tracks and group buses together. Each is an FFT convolution per block of
// frames. The master convolution is not counted.
const MaxConvolutionInserts = 4

// convolutionInsertParams reads a convolution effect for use as a track or bus
// insert. It takes the master's settings (convolutionSpec) but refuses an
// impulse response from an asset: only a preset works as an insert.
func convolutionInsertParams(effect Effect) (engine.ConvolutionInsertParams, error) {
	asset, preset, amount, partition, err := convolutionSpec(effect)
	if err != nil {
		return engine.ConvolutionInsertParams{}, err
	}
	if asset != "" {
		return engine.ConvolutionInsertParams{}, fmt.Errorf("CICADA-UNSUPPORTED: a convolution insert on a track or bus takes a preset; an impulse response from an asset works on the master")
	}
	return engine.ConvolutionInsertParams{Preset: preset, Mix: amount, Partition: partition}, nil
}

// validateConvolutionInsert checks one convolution effect that sits on a track
// or bus.
func validateConvolutionInsert(p *Project, effect Effect) error {
	if MasterHasInsert(p, effect.ID) && (trackHasInsert(p, effect.ID) || groupBusHasInsert(p, effect.ID)) {
		return fmt.Errorf("CICADA-UNSUPPORTED: convolution %s cannot sit on the master and on a track or bus at once", effect.ID)
	}
	if musicHasInsert(p, effect.ID) {
		return fmt.Errorf("CICADA-UNSUPPORTED: a convolution insert works on a track, a group bus or the master, not the music bus")
	}
	_, err := convolutionInsertParams(effect)
	return err
}

// countConvolutionInserts counts convolution inserts outside the master: one
// for each place an effect is inserted, because each place runs its own
// convolution.
func countConvolutionInserts(p *Project) int {
	convolutions := map[string]bool{}
	for _, effect := range p.Effects {
		if semanticEffectKind(effect) == "convolution" {
			convolutions[effect.ID] = true
		}
	}
	count := 0
	for _, t := range p.Tracks {
		for _, name := range mixerInsertIDs(t.Mixer) {
			if convolutions[name] {
				count++
			}
		}
	}
	for _, bus := range p.Buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		for _, name := range mixerInsertIDs(bus.Mixer) {
			if convolutions[name] {
				count++
			}
		}
	}
	return count
}

func validateConvolutionInsertLimit(p *Project) error {
	if n := countConvolutionInserts(p); n > MaxConvolutionInserts {
		return fmt.Errorf("CICADA-LIMIT: a project holds at most %d convolution inserts on tracks and buses, found %d", MaxConvolutionInserts, n)
	}
	return validateInsertAlignment(p)
}

// alignRates are the sample rates the engine supports. A partition is the same
// number of frames at every rate; a gate lookahead or a transient's delay is
// not, so the check runs at each rate.
var alignRates = []int{44100, 48000, 96000}

// validateInsertAlignment refuses a project whose insert latencies the engine
// cannot align. The engine delays every track by the longest path less its own
// (track inserts plus the chain of its out bus and the buses after it), and
// refuses a delay over engine.MaxAlignFrames with a message that names no
// track. This check names the track, the longest path and its inserts. It runs
// only when a convolution insert is present, so no other score is affected.
func validateInsertAlignment(p *Project) error {
	if (countConvolutionInserts(p) == 0 && !hasBusSend(p)) || len(p.Tracks) > engine.MaxTracks {
		return nil
	}
	for _, rate := range alignRates {
		if err := validateInsertAlignmentAt(p, rate); err != nil {
			return err
		}
	}
	return nil
}

func validateInsertAlignmentAt(p *Project, alignRateHz int) error {
	effects := map[string]Effect{}
	for _, e := range p.Effects {
		effects[e.ID] = e
	}
	trackIndex := map[string]int{}
	for i, t := range p.Tracks {
		trackIndex[t.ID] = i
	}
	busIndex := map[string]uint8{}
	for _, b := range p.Buses {
		if b.ID != "music" && b.ID != "sfx" {
			busIndex[b.ID] = uint8(len(busIndex) + 1)
		}
	}
	// chain compiles one insert list; parts names each insert and its frames.
	chain := func(ids []string) (stages []engine.TrackEffectConfig, names []string) {
		for _, id := range ids {
			stage, sc, err := compileTrackEffectWithSidechain(effects[id], alignRateHz)
			if err != nil {
				return nil, nil // the compile step reports this setting
			}
			if sc != "" {
				ti, ok := trackIndex[sc]
				if !ok {
					return nil, nil
				}
				stage.SidechainTrack = ti + 1
			}
			stages = append(stages, stage)
			names = append(names, id)
		}
		return stages, names
	}
	cfg := engine.Config{SampleRate: alignRateHz, Tracks: len(p.Tracks)}
	type path struct {
		label string
		ids   []string
		stage []engine.TrackEffectConfig
		out   string
	}
	var trackPaths, busPaths []path
	var busSends [][]MixerSend
	for i, t := range p.Tracks {
		stages, ids := chain(mixerInsertIDs(t.Mixer))
		cfg.Track[i].InsertChain = stages
		cfg.Track[i].GroupBus = busIndex[t.Mixer.Bus]
		out := ""
		if cfg.Track[i].GroupBus != 0 {
			out = t.Mixer.Bus
		}
		trackPaths = append(trackPaths, path{"track " + t.ID, ids, stages, out})
	}
	for _, b := range p.Buses {
		if b.ID == "music" || b.ID == "sfx" {
			continue
		}
		stages, ids := chain(mixerInsertIDs(b.Mixer))
		gb := engine.GroupBusConfig{InsertChain: stages}
		out := ""
		if b.Mixer.Out != nil {
			gb.OutGroupBus = busIndex[*b.Mixer.Out]
			out = *b.Mixer.Out
		}
		cfg.GroupBuses = append(cfg.GroupBuses, gb)
		busSends = append(busSends, b.Mixer.Sends)
		busPaths = append(busPaths, path{"bus " + b.ID, ids, stages, out})
	}
	tracks, buses, longest := engine.InsertPathLatencies(cfg)
	convolutions := countConvolutionInserts(p) > 0
	// describe lists the inserts of a path: its own, then each bus after it.
	byBus := map[string]path{}
	for _, bp := range busPaths {
		byBus[strings.TrimPrefix(bp.label, "bus ")] = bp
	}
	describe := func(pp path) string {
		var parts []string
		for hops := 0; hops <= len(busPaths)+1; hops++ {
			for i, id := range pp.ids {
				if f := engine.InsertLatencyFrames(pp.stage[i], alignRateHz); f > 0 {
					parts = append(parts, fmt.Sprintf("%s %d frames in %s", id, f, pp.label))
				}
			}
			next, ok := byBus[pp.out]
			if pp.out == "" || !ok {
				break
			}
			pp = next
		}
		if len(parts) == 0 {
			return "no latent insert"
		}
		return strings.Join(parts, ", ")
	}
	if longest == 0 {
		return nil
	}
	// A send to a group bus leaves its source before the source's out buses
	// add their latency, so the engine delays it by that latency on a delay
	// line of at most engine.MaxAlignFrames (buses_enabled.go,
	// delayGroupBusSends). It counts the out bus and every bus above it.
	checkSends := func(label string, sends []MixerSend, out string) error {
		g := busIndex[out]
		if g == 0 || buses[g-1] <= engine.MaxAlignFrames {
			return nil
		}
		for _, send := range sends {
			if busIndex[send.To] > 0 && send.Level.Number != nil && sendGainLinear(send) > 0 {
				return fmt.Errorf("CICADA-LIMIT: at %d Hz the send from %s to bus %s is delayed %d frames to arrive with the dry path through bus %s (limit %d): %s",
					alignRateHz, label, send.To, buses[g-1], out, engine.MaxAlignFrames, describe(busPaths[g-1]))
			}
		}
		return nil
	}
	for i, t := range p.Tracks {
		if err := checkSends("track "+t.ID, t.Mixer.Sends, trackPaths[i].out); err != nil {
			return err
		}
	}
	for i, b := range busPaths {
		if err := checkSends(b.label, busSends[i], b.out); err != nil {
			return err
		}
	}
	if !convolutions {
		return nil
	}
	var longestPath path
	found := false
	for i, n := range tracks {
		if n == longest {
			longestPath, found = trackPaths[i], true
			break
		}
	}
	for i, n := range buses {
		if !found && n == longest {
			longestPath, found = busPaths[i], true
		}
	}
	for i, n := range tracks {
		if longest-n > engine.MaxAlignFrames {
			return fmt.Errorf("CICADA-LIMIT: at %d Hz %s needs %d frames of delay to line up with the longest path (limit %d): %s is %d frames long (%s); %s is %d frames",
				alignRateHz, trackPaths[i].label, longest-n, engine.MaxAlignFrames, longestPath.label, longest, describe(longestPath), trackPaths[i].label, n)
		}
	}
	return nil
}

// hasBusSend reports whether any track or group bus sends to a group bus.
func hasBusSend(p *Project) bool {
	buses := map[string]bool{}
	for _, b := range p.Buses {
		if b.ID != "music" && b.ID != "sfx" {
			buses[b.ID] = true
		}
	}
	has := func(sends []MixerSend) bool {
		for _, s := range sends {
			if buses[s.To] {
				return true
			}
		}
		return false
	}
	for _, t := range p.Tracks {
		if has(t.Mixer.Sends) {
			return true
		}
	}
	for _, b := range p.Buses {
		if has(b.Mixer.Sends) {
			return true
		}
	}
	return false
}
