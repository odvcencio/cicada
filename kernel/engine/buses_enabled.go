//go:build !tinygo

package engine

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/mix"
)

const (
	groupBusesEnabled      = true
	trackSidechainEnabled  = true
	serialChainLiveEnabled = true
)

type groupBusTapFrame struct {
	GroupBuses [MaxGroupBuses]Stereo
}

func (t *TapFrame) setGroupBusTap(index int, left, right float32) {
	if index >= 0 && index < MaxGroupBuses {
		t.GroupBuses[index] = Stereo{left, right}
	}
}

type groupBusSend struct {
	gain float32
	ret  uint8
	pre  bool
}

// groupBusBusSend is a send to another user group bus; bus is its 0-based index.
type groupBusBusSend struct {
	gain float32
	bus  uint8
	pre  bool
	// delay holds the send back by the latency of its source's out path, so
	// the send reaches the target with the dry signal and not before it. It is
	// nil when that latency is zero.
	delay *mix.Delay
}

type groupBusState struct {
	mix          mix.Track
	targetMix    mix.Track
	gainDB, pan  float32
	mixSmooth    float32
	off          bool
	mute         bool
	busSends     []groupBusBusSend
	outMaster    bool
	outGroupBus  uint8
	chain        *trackEffectChain
	latency      int
	totalLatency int
	sendA, sendB float32
	sendAPre     bool
	sendBPre     bool
	extraSends   []groupBusSend
	sumL, sumR   float32
}

type groupBusSceneDefaults struct {
	groupBuses [MaxGroupBuses]sceneGroupBusParameters
}

type sceneGroupBusParameters struct {
	mix         mix.Track
	gainDB, pan float32
	off         bool
	slots       *insertStageSet // the authored settings of the bus's live insert stages
}

type groupBusEngineState struct {
	groupBuses        []groupBusState
	groupBusOrder     []int
	trackBusSends     [][]groupBusBusSend
	hasGroupBuses     bool
	hasTrackSidechain bool
	hasBusSidechain   bool
	sidechainTap      []Stereo
	keyTap            []Stereo // the track before its alignment delay; only keyed gates read it
	sidechainSource   []bool
	sidechainOrder    []int
	renderedCache     []Stereo
	renderedDone      []bool
}

//go:noinline
func (e *Engine) initGroupBuses(cfg *Config) error {
	prepareKeyedGates(cfg)
	if len(cfg.GroupBuses) > MaxGroupBuses {
		return engineError("group buses exceed eight")
	}
	for i := 0; i < cfg.Tracks; i++ {
		if int(cfg.Track[i].GroupBus) > len(cfg.GroupBuses) {
			return engineError("track group bus is out of range")
		}
		if cfg.Track[i].GroupBus > 0 && cfg.Track[i].BusSFX {
			return engineError("track cannot target both sfx and a group bus")
		}
	}
	if len(cfg.GroupBuses) == 0 {
		if r := cfg.Routing; r != nil && (len(r.TrackBusSends) > 0 || len(r.BusBusSends) > 0) {
			return engineError("bus sends need group buses")
		}
		return nil
	}
	var bySlot [MaxReturns]int
	for i := range bySlot {
		bySlot[i] = -1
	}
	if e.routing != nil {
		for i, r := range e.routing.returns {
			bySlot[r.slot] = i
		}
	}
	buses := make([]groupBusState, len(cfg.GroupBuses))
	for i, b := range cfg.GroupBuses {
		gain := b.GainDB
		if !b.GainSet {
			gain = 0
		}
		if math.IsNaN(gain) || math.IsInf(gain, 0) || gain < -60 || gain > 6 ||
			math.IsNaN(b.Pan) || math.IsInf(b.Pan, 0) || b.Pan < -1 || b.Pan > 1 {
			return engineError("group bus mixer parameter is out of range")
		}
		if math.IsNaN(b.SendA) || math.IsInf(b.SendA, 0) || b.SendA < 0 || b.SendA > 1 ||
			b.SendA > 0 && e.delayA == nil && (!tapeEnabled || e.tapeA == nil) {
			return engineError("group bus send A is invalid or has no delay return")
		}
		if math.IsNaN(b.SendB) || math.IsInf(b.SendB, 0) || b.SendB < 0 || b.SendB > 1 ||
			b.SendB > 0 && e.reverbB == nil {
			return engineError("group bus send B is invalid or has no reverb return")
		}
		initialMix := mix.NewTrack(gain, b.Pan, b.Off)
		if int(b.OutGroupBus) > len(cfg.GroupBuses) || int(b.OutGroupBus) == i+1 {
			return engineError("group bus output bus is invalid")
		}
		state := groupBusState{
			mix:         initialMix,
			targetMix:   initialMix,
			gainDB:      float32(gain),
			pan:         float32(b.Pan),
			mixSmooth:   e.paramAlpha[kernel.ParamMixBusLevel],
			off:         b.Off,
			mute:        b.Mute,
			outMaster:   b.OutMaster,
			outGroupBus: b.OutGroupBus,
			sendA:       float32(b.SendA),
			sendB:       float32(b.SendB),
			sendAPre:    b.SendAPre,
			sendBPre:    b.SendBPre,
		}
		seen := uint8(0)
		for _, s := range b.ExtraSends {
			if s.Slot >= MaxReturns || bySlot[s.Slot] < 0 || seen&(1<<s.Slot) != 0 ||
				math.IsNaN(s.Gain) || math.IsInf(s.Gain, 0) || s.Gain < 0 || s.Gain > 1 {
				return engineError("group bus extra send is invalid")
			}
			seen |= 1 << s.Slot
			if s.Gain > 0 {
				state.extraSends = append(state.extraSends, groupBusSend{
					gain: float32(s.Gain),
					ret:  uint8(bySlot[s.Slot]),
					pre:  s.Pre,
				})
			}
		}
		if len(b.InsertChain) > 0 {
			for _, stage := range b.InsertChain {
				if stage.canTakeSidechain() && stage.SidechainTrack > 0 {
					if stage.SidechainTrack > cfg.Tracks {
						return engineError("invalid group bus compressor sidechain track")
					}
					e.hasBusSidechain = true
				}
			}
			chain, err := newTrackEffectChainAtTempo(cfg.SampleRate, e.bpmMilli, b.InsertChain)
			if err != nil {
				return err
			}
			state.chain = chain
			state.latency = chain.latency
		}
		buses[i] = state
	}
	if r := cfg.Routing; r != nil && (len(r.TrackBusSends) > 0 || len(r.BusBusSends) > 0) {
		if len(r.TrackBusSends) > cfg.Tracks || len(r.BusBusSends) > len(buses) {
			return engineError("bus send lists exceed the tracks or group buses")
		}
		e.trackBusSends = make([][]groupBusBusSend, cfg.Tracks)
		for track, sends := range r.TrackBusSends {
			list, err := newGroupBusSends(sends, len(buses), -1)
			if err != nil {
				return err
			}
			e.trackBusSends[track] = list
		}
		for bus, sends := range r.BusBusSends {
			list, err := newGroupBusSends(sends, len(buses), bus)
			if err != nil {
				return err
			}
			buses[bus].busSends = list
		}
	}
	order, err := sortGroupBusesDAG(buses)
	if err != nil {
		return err
	}
	// Propagate root output (master vs music) and cumulative latency from parents to children.
	for idx := len(order) - 1; idx >= 0; idx-- {
		bi := order[idx]
		b := &buses[bi]
		if b.outGroupBus > 0 {
			parent := &buses[b.outGroupBus-1]
			b.outMaster = parent.outMaster
			b.totalLatency = b.latency + parent.totalLatency
		} else {
			b.totalLatency = b.latency
		}
	}
	// A send leaves its source before the source's out buses add their chain
	// latency, so it is delayed by that latency to arrive with the dry path.
	for track, sends := range e.trackBusSends {
		if err := delayGroupBusSends(sends, buses, cfg.GroupBuses, int(cfg.Track[track].GroupBus), fmt.Sprintf("track %d", track+1)); err != nil {
			return err
		}
	}
	for i := range buses {
		if err := delayGroupBusSends(buses[i].busSends, buses, cfg.GroupBuses, int(buses[i].outGroupBus), "bus "+groupBusLabel(cfg.GroupBuses, i)); err != nil {
			return err
		}
	}
	e.groupBuses = buses
	e.groupBusOrder = order
	e.hasGroupBuses = true
	return nil
}

// delayGroupBusSends gives each send a delay line of the latency of the out
// bus (1-based, 0 for none) and every bus above it.
func delayGroupBusSends(sends []groupBusBusSend, buses []groupBusState, configs []GroupBusConfig, out int, from string) error {
	if out == 0 || out > len(buses) || buses[out-1].totalLatency == 0 {
		return nil
	}
	for i := range sends {
		d, err := mix.NewDelay(buses[out-1].totalLatency)
		if err != nil {
			return engineError(fmt.Sprintf("send from %s to bus %s needs a delay of %d frames to arrive with the dry path: %v",
				from, groupBusLabel(configs, int(sends[i].bus)), buses[out-1].totalLatency, err))
		}
		sends[i].delay = d
	}
	return nil
}

func sortGroupBusesDAG(buses []groupBusState) ([]int, error) {
	var state [MaxGroupBuses]uint8
	order := make([]int, 0, len(buses))
	var visit func(int) error
	visit = func(i int) error {
		state[i] = 1
		if out := buses[i].outGroupBus; out > 0 {
			parent := int(out - 1)
			if state[parent] == 1 {
				return engineError("group bus output routing forms a cycle")
			}
			if state[parent] == 0 {
				if err := visit(parent); err != nil {
					return err
				}
			}
		}
		for _, s := range buses[i].busSends {
			target := int(s.bus)
			if state[target] == 1 {
				return engineError("group bus output routing forms a cycle")
			}
			if state[target] == 0 {
				if err := visit(target); err != nil {
					return err
				}
			}
		}
		state[i] = 2
		return nil
	}
	for i := range buses {
		if state[i] == 0 {
			if err := visit(i); err != nil {
				return nil, err
			}
		}
	}
	// Emit children before parents (Kahn's algorithm preserves declaration order among ready buses).
	var inDegree [MaxGroupBuses]int
	for i := range buses {
		if out := buses[i].outGroupBus; out > 0 {
			inDegree[out-1]++
		}
		for _, s := range buses[i].busSends {
			inDegree[s.bus]++
		}
	}
	var queued [MaxGroupBuses]bool
	for len(order) < len(buses) {
		picked := -1
		for i := range buses {
			if !queued[i] && inDegree[i] == 0 {
				picked = i
				break
			}
		}
		if picked < 0 {
			return nil, engineError("group bus output routing forms a cycle")
		}
		queued[picked] = true
		order = append(order, picked)
		if out := buses[picked].outGroupBus; out > 0 {
			inDegree[out-1]--
		}
		for _, s := range buses[picked].busSends {
			inDegree[s.bus]--
		}
	}
	return order, nil
}

// newGroupBusSends checks one source's sends to group buses. self is the
// 0-based index of the sending bus, or -1 for a track.
func newGroupBusSends(sends []BusSendConfig, buses, self int) ([]groupBusBusSend, error) {
	if len(sends) > MaxGroupBuses {
		return nil, engineError("a source sends to at most eight group buses")
	}
	var list []groupBusBusSend
	seen := uint16(0)
	for _, s := range sends {
		if s.Bus == 0 || int(s.Bus) > buses || int(s.Bus)-1 == self || seen&(1<<s.Bus) != 0 ||
			math.IsNaN(s.Gain) || math.IsInf(s.Gain, 0) || s.Gain < 0 || s.Gain > 1 {
			return nil, engineError("a group bus send needs another group bus, at most once, and a gain from 0 to 1")
		}
		seen |= 1 << s.Bus
		if s.Gain > 0 {
			list = append(list, groupBusBusSend{gain: float32(s.Gain), bus: s.Bus - 1, pre: s.Pre})
		}
	}
	return list, nil
}

// addTrackBusSends adds a track's sends to group buses with the expressions
// the sends to extra returns use, so a send to a bus carries the samples a
// send of the same level to a return carries.
func (e *Engine) addTrackBusSends(track int, left, right float32, v *voiceSlot) {
	if e.trackBusSends == nil {
		return
	}
	if v.muteGain <= 0 || v.sourceOff {
		e.drainTrackBusSends(track)
		return
	}
	for i := range e.trackBusSends[track] {
		send := &e.trackBusSends[track][i]
		b := &e.groupBuses[send.bus]
		var l, r float32
		if send.pre {
			l, r = float32(left*send.gain*v.muteGain), float32(right*send.gain*v.muteGain)
		} else {
			l, r = float32(left*v.mix.Left*v.muteGain*send.gain), float32(right*v.mix.Right*v.muteGain*send.gain)
		}
		if send.delay != nil {
			l, r = send.delay.Process(l, r)
		}
		b.sumL += l
		b.sumR += r
	}
}

//go:noinline
func (e *Engine) initSidechain(cfg *Config) error {
	for i := 0; i < cfg.Tracks; i++ {
		for _, stage := range cfg.Track[i].InsertChain {
			if stage.SidechainTrack > 0 {
				if !stage.canTakeSidechain() || stage.SidechainTrack > cfg.Tracks || stage.SidechainTrack == i+1 {
					return engineError("invalid track compressor sidechain")
				}
				e.hasTrackSidechain = true
			}
		}
	}
	if cfgHasKeyedBusGate(cfg) {
		// A keyed bus gate reads the key track before its alignment delay,
		// which the parallel renderer cannot supply frame by frame.
		e.hasTrackSidechain = true
	}
	if e.hasTrackSidechain {
		e.sidechainSource = make([]bool, cfg.Tracks)
		e.renderedCache = make([]Stereo, cfg.Tracks)
		e.renderedDone = make([]bool, cfg.Tracks)
		for i := 0; i < cfg.Tracks; i++ {
			for _, stage := range cfg.Track[i].InsertChain {
				if stage.SidechainTrack > 0 {
					e.sidechainSource[stage.SidechainTrack-1] = true
				}
			}
		}
		// Topologically sort sidechain sources so A -> B -> C evaluates C before B.
		var state [MaxTracks]uint8
		var visit func(t int) error
		visit = func(t int) error {
			state[t] = 1
			for _, stage := range cfg.Track[t].InsertChain {
				if stage.SidechainTrack > 0 {
					dep := stage.SidechainTrack - 1
					if state[dep] == 1 {
						return engineError("track compressor sidechain cycle")
					}
					if state[dep] == 0 {
						if err := visit(dep); err != nil {
							return err
						}
					}
				}
			}
			state[t] = 2
			if e.sidechainSource[t] {
				e.sidechainOrder = append(e.sidechainOrder, t)
			}
			return nil
		}
		for i := 0; i < cfg.Tracks; i++ {
			if state[i] == 0 {
				if err := visit(i); err != nil {
					return err
				}
			}
		}
	}
	if e.hasTrackSidechain || e.hasBusSidechain {
		e.sidechainTap = make([]Stereo, cfg.Tracks)
	}
	e.wireKeyedGates(cfg)
	return nil
}

func (e *Engine) groupBusLatency(groupBus uint8) int {
	if groupBus == 0 || int(groupBus) > len(e.groupBuses) {
		return 0
	}
	return e.groupBuses[groupBus-1].totalLatency
}

func (e *Engine) maxGroupBusLatency() int {
	n := 0
	for i := range e.groupBuses {
		if e.groupBuses[i].totalLatency > n {
			n = e.groupBuses[i].totalLatency
		}
	}
	return n
}

func (e *Engine) resetGroupBuses() {
	for i := range e.groupBuses {
		b := &e.groupBuses[i]
		b.sumL, b.sumR = 0, 0
		if b.chain != nil {
			b.chain.Reset()
		}
		for j := range b.busSends {
			if d := b.busSends[j].delay; d != nil {
				d.Reset()
			}
		}
	}
	for _, sends := range e.trackBusSends {
		for j := range sends {
			if d := sends[j].delay; d != nil {
				d.Reset()
			}
		}
	}
	if len(e.sidechainTap) > 0 {
		clear(e.sidechainTap)
	}
}

func (e *Engine) addGroupBusFrame(groupBus uint8, left, right float32) {
	if groupBus > 0 && int(groupBus) <= len(e.groupBuses) {
		b := &e.groupBuses[groupBus-1]
		b.sumL += left
		b.sumR += right
	}
}

func (e *Engine) trackSidechainActive() bool { return e.hasTrackSidechain }
func (e *Engine) groupBusesActive() bool     { return e.hasGroupBuses }

func (e *Engine) cachedTrackFrame(track int) (float32, float32, bool) {
	if !e.renderedDone[track] {
		return 0, 0, false
	}
	s := e.renderedCache[track]
	return s.Left, s.Right, true
}

func (e *Engine) setSidechainTap(track int, left, right float32) {
	if e.sidechainTap != nil {
		e.sidechainTap[track] = Stereo{left, right}
	}
}

func (e *Engine) setKeyTap(track int, left, right float32) {
	if e.keyTap != nil {
		e.keyTap[track] = Stereo{left, right}
	}
}

func (e *Engine) keyTapAt(track int) (float32, float32) {
	if track < 0 || track >= len(e.keyTap) {
		return 0, 0
	}
	s := e.keyTap[track]
	return s.Left, s.Right
}

func (e *Engine) sidechainTapAt(track int) (float32, float32) {
	if track < 0 || track >= len(e.sidechainTap) {
		return 0, 0
	}
	s := e.sidechainTap[track]
	return s.Left, s.Right
}

func (e *Engine) renderTrackSidechainPass(frame int, outL, outR []float32) bool {
	clear(e.renderedDone)
	for _, track := range e.sidechainOrder {
		v := &e.voices[track]
		positioned := &e.spatial.tracks[track]
		e.stepTrackMixAndSends(v, positioned)
		left, right, fault := e.nextRawTrackWithSidechain(track)
		if fault != 0 {
			e.fault(fault)
			clear(outL[frame:])
			clear(outR[frame:])
			return false
		}
		e.renderedCache[track] = Stereo{left, right}
		e.renderedDone[track] = true
		dL, dR := left*e.director[track].gain, right*e.director[track].gain
		var postL, postR float32
		if e.layerMask&(1<<track) != 0 && v.kind != VoiceOff {
			if positioned.enabled {
				mono := float32((float32(dL)+float32(dR))*.5) * float32(positioned.gain*v.muteGain)
				if v.sourceOff {
					mono = 0
				}
				postL, postR = mono, mono
			} else {
				postL, postR = dL*(v.mix.Left*v.muteGain), dR*(v.mix.Right*v.muteGain)
			}
		}
		e.sidechainTap[track] = Stereo{postL, postR}
	}
	return true
}

func (e *Engine) processGroupBuses(frame int, dry *mix.Dry, sendAL, sendAR, sendBL, sendBR *float32) (masterBypassL, masterBypassR float32, fault uint16) {
	for _, bi := range e.groupBusOrder {
		b := &e.groupBuses[bi]
		bL, bR := b.sumL, b.sumR
		b.sumL, b.sumR = 0, 0
		if b.chain != nil {
			bL, bR = b.chain.ProcessWithSidechain(bL, bR, e.sidechainTapAt)
			if b.chain.fault {
				return 0, 0, FaultTrackInsert
			}
		}
		if b.mix.Left != b.targetMix.Left || b.mix.Right != b.targetMix.Right {
			b.mix.Left += float32((b.targetMix.Left - b.mix.Left) * b.mixSmooth)
			b.mix.Right += float32((b.targetMix.Right - b.mix.Right) * b.mixSmooth)
		}
		outL, outR := float32(bL*b.mix.Left), float32(bR*b.mix.Right)
		if b.mute {
			// A muted bus is silent and sends nothing; automation cannot lift it.
			outL, outR = 0, 0
		}
		if !b.off && !b.mute {
			if b.sendA > 0 {
				if b.sendAPre {
					*sendAL += float32(bL * b.sendA)
					*sendAR += float32(bR * b.sendA)
				} else {
					*sendAL += float32(outL * b.sendA)
					*sendAR += float32(outR * b.sendA)
				}
			}
			if b.sendB > 0 {
				if b.sendBPre {
					*sendBL += float32(bL * b.sendB)
					*sendBR += float32(bR * b.sendB)
				} else {
					*sendBL += float32(outL * b.sendB)
					*sendBR += float32(outR * b.sendB)
				}
			}
			for i := range b.busSends {
				s := &b.busSends[i]
				target := &e.groupBuses[s.bus]
				var l, r float32
				if s.pre {
					l, r = float32(bL*s.gain), float32(bR*s.gain)
				} else {
					l, r = float32(outL*s.gain), float32(outR*s.gain)
				}
				if s.delay != nil {
					l, r = s.delay.Process(l, r)
				}
				target.sumL += l
				target.sumR += r
			}
			if returnsEnabled && e.routing != nil {
				for _, s := range b.extraSends {
					r := &e.routing.returns[s.ret]
					if s.pre {
						r.sendL += float32(bL * s.gain)
						r.sendR += float32(bR * s.gain)
					} else {
						r.sendL += float32(outL * s.gain)
						r.sendR += float32(outR * s.gain)
					}
				}
			}
		} else {
			// An off or muted bus sends silence, which keeps its delay lines moving.
			for i := range b.busSends {
				if d := b.busSends[i].delay; d != nil {
					l, r := d.Process(0, 0)
					target := &e.groupBuses[b.busSends[i].bus]
					target.sumL += l
					target.sumR += r
				}
			}
		}
		if e.taps != nil {
			if b.outMaster {
				e.taps[frame].setGroupBusTap(bi, outL, outR)
			} else {
				e.taps[frame].setGroupBusTap(bi, outL*mix.MusicGain, outR*mix.MusicGain)
			}
		}
		if b.outGroupBus > 0 {
			parent := &e.groupBuses[b.outGroupBus-1]
			parent.sumL += outL
			parent.sumR += outR
		} else if b.outMaster {
			masterBypassL += outL
			masterBypassR += outR
		} else {
			dry.AddReturn(outL, outR)
		}
	}
	return masterBypassL, masterBypassR, 0
}

func (e *Engine) validBusAutomation(cfg *Config, c cmd.Command) bool {
	return int(c.Index) < len(kernel.Params) && kernel.Params[c.Index].Scope == "bus" && int(c.Track) < len(cfg.GroupBuses)
}

func (e *Engine) setGroupBusParam(c cmd.Command, id kernel.ParamID, value float32, off, immediate bool) {
	if int(c.Track) >= len(e.groupBuses) {
		e.fault(FaultParam)
		return
	}
	b := &e.groupBuses[c.Track]
	if stage, control, _, isSlot := decodeAnyInsertSlot(id); isSlot {
		// A setting of an insert on this bus, by the effect's position in the
		// bus's chain: the same decoder and setters as a track's slot.
		if b.chain.setSlot(stage, control, value, immediate) != nil {
			e.fault(FaultParam)
		}
		return
	}
	switch id {
	case kernel.ParamMixBusLevel:
		b.gainDB = value
		b.off = off
	case kernel.ParamMixBusPan:
		b.pan = value
	default:
		e.fault(FaultParam)
		return
	}
	if b.off {
		b.targetMix = mix.Track{}
	} else {
		b.targetMix = mix.NewTrack(float64(b.gainDB), float64(b.pan), false)
	}
	if immediate {
		b.mix = b.targetMix
	}
}

func (e *Engine) captureGroupBusDefaults(base *sceneParameterState) {
	for i := range e.groupBuses {
		b := &e.groupBuses[i]
		base.groupBuses[i] = sceneGroupBusParameters{
			mix:    b.mix,
			gainDB: b.gainDB,
			pan:    b.pan,
			off:    b.off,
			slots:  b.chain.captureInsertStages(false),
		}
	}
}

func (e *Engine) restoreGroupBusDefaults(base *sceneParameterState) {
	for i := range e.groupBuses {
		b := &e.groupBuses[i]
		p := &base.groupBuses[i]
		b.mix, b.targetMix = p.mix, p.mix
		b.gainDB, b.pan, b.off = p.gainDB, p.pan, p.off
		if p.slots != nil {
			for stage := 0; stage < p.slots.n; stage++ {
				if p.slots.stages[stage].live && b.chain.applyInsertStage(stage, &p.slots.stages[stage], true) != nil {
					e.fault(FaultParam)
				}
			}
		}
	}
}

func (e *Engine) authoredGroupBusValue(lane automationLane, base *sceneParameterState) (float32, bool) {
	if int(lane.track) >= len(e.groupBuses) {
		return 0, false
	}
	p := &base.groupBuses[lane.track]
	if stage, control, _, isSlot := decodeAnyInsertSlot(lane.id); isSlot {
		if p.slots == nil || stage >= p.slots.n || !p.slots.stages[stage].live || control >= p.slots.stages[stage].controls() {
			return 0, false
		}
		value, number := p.slots.stages[stage].get(control)
		return float32(value), number
	}
	switch lane.id {
	case kernel.ParamMixBusLevel:
		if p.off {
			return float32(math.Inf(-1)), true
		}
		return p.gainDB, true
	case kernel.ParamMixBusPan:
		return p.pan, true
	default:
		return 0, false
	}
}

// drainTrackBusSends feeds a track's send delay lines one frame of silence and
// adds what leaves them to the target buses. A muted track, and a track off
// the layer mask, call it each frame, so a tail in flight drains as the dry
// path's own latency does and nothing old comes out later. It allocates
// nothing and does nothing for a track with no delayed send.
func (e *Engine) drainTrackBusSends(track int) {
	if e.trackBusSends == nil {
		return
	}
	for i := range e.trackBusSends[track] {
		send := &e.trackBusSends[track][i]
		if send.delay == nil {
			continue
		}
		l, r := send.delay.Process(0, 0)
		b := &e.groupBuses[send.bus]
		b.sumL += l
		b.sumR += r
	}
}

// groupBusLabel names group bus i (0-based) for a message.
func groupBusLabel(configs []GroupBusConfig, i int) string {
	if i < len(configs) && configs[i].Name != "" {
		return configs[i].Name
	}
	return fmt.Sprintf("%d", i+1)
}
