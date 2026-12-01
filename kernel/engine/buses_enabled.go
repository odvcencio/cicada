//go:build !tinygo

package engine

import (
	"math"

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

type groupBusState struct {
	mix          mix.Track
	off          bool
	outMaster    bool
	chain        *trackEffectChain
	latency      int
	sendA, sendB float32
	sendAPre     bool
	sendBPre     bool
	extraSends   []groupBusSend
	sumL, sumR   float32
}

type groupBusEngineState struct {
	groupBuses        []groupBusState
	hasGroupBuses     bool
	hasTrackSidechain bool
	hasBusSidechain   bool
	sidechainTap      []Stereo
	sidechainSource   []bool
	sidechainOrder    []int
	renderedCache     []Stereo
	renderedDone      []bool
}

//go:noinline
func (e *Engine) initGroupBuses(cfg *Config) error {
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
		state := groupBusState{
			mix:       mix.NewTrack(gain, b.Pan, b.Off),
			off:       b.Off,
			outMaster: b.OutMaster,
			sendA:     float32(b.SendA),
			sendB:     float32(b.SendB),
			sendAPre:  b.SendAPre,
			sendBPre:  b.SendBPre,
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
				if stage.Kind == TrackEffectComp && stage.SidechainTrack > 0 {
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
	e.groupBuses = buses
	e.hasGroupBuses = true
	return nil
}

//go:noinline
func (e *Engine) initSidechain(cfg *Config) error {
	for i := 0; i < cfg.Tracks; i++ {
		for _, stage := range cfg.Track[i].InsertChain {
			if stage.SidechainTrack > 0 {
				if stage.Kind != TrackEffectComp || stage.SidechainTrack > cfg.Tracks || stage.SidechainTrack == i+1 {
					return engineError("invalid track compressor sidechain")
				}
				e.hasTrackSidechain = true
			}
		}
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
	return nil
}

func (e *Engine) groupBusLatency(groupBus uint8) int {
	if groupBus == 0 || int(groupBus) > len(e.groupBuses) {
		return 0
	}
	return e.groupBuses[groupBus-1].latency
}

func (e *Engine) maxGroupBusLatency() int {
	n := 0
	for i := range e.groupBuses {
		if e.groupBuses[i].latency > n {
			n = e.groupBuses[i].latency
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
	for bi := range e.groupBuses {
		b := &e.groupBuses[bi]
		bL, bR := b.sumL, b.sumR
		b.sumL, b.sumR = 0, 0
		if b.chain != nil {
			bL, bR = b.chain.ProcessWithSidechain(bL, bR, e.sidechainTapAt)
			if b.chain.fault {
				return 0, 0, FaultTrackInsert
			}
		}
		outL, outR := float32(bL*b.mix.Left), float32(bR*b.mix.Right)
		if !b.off {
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
		}
		if b.outMaster {
			if e.taps != nil {
				e.taps[frame].setGroupBusTap(bi, outL, outR)
			}
			masterBypassL += outL
			masterBypassR += outR
		} else {
			if e.taps != nil {
				e.taps[frame].setGroupBusTap(bi, outL*mix.MusicGain, outR*mix.MusicGain)
			}
			dry.AddReturn(outL, outR)
		}
	}
	return masterBypassL, masterBypassR, 0
}
