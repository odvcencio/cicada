package engine

import (
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/mix"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"math"
)

func (e *Engine) prepareRenderFrame(frame int, scheduledTempo *int64, outL, outR []float32) bool {
	e.renderFrame = frame
	if !e.syncTempo(scheduledTempo) {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	e.processPatternEvents(seq.NoteOff)
	e.rescheduled = false
	e.advanceSong()
	if e.faulted {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	e.applyPending()
	if e.faulted {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	// A scene launched in this frame may have stepped the tempo.
	if !e.syncTempo(scheduledTempo) {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	e.advanceAutomation()
	if automationOverrideEnabled && e.hasAutomationGlides() {
		e.stepAutomationOverrideGlides()
	}
	if modulationEnabled {
		e.advanceModulation()
	}
	e.advanceDirector()
	e.processBarBoundary()
	if e.faulted {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	// A scene, pattern or chain switch above can rebuild a track's events at
	// this sample, after the release pass. The new events can hold a release
	// here, such as the end of a tie from the pattern's previous pass, and the
	// note pass stops at an unprocessed release, so the note that starts at
	// the switch was skipped as already past on the next frame. Process those
	// releases first; a frame without a switch keeps its single release pass.
	if e.rescheduled {
		e.processPatternEvents(seq.NoteOff)
	}
	e.processPatternEvents(seq.NoteOn)
	e.processPatternEvents(seq.NoteExpression)
	if e.faulted {
		clear(outL[frame:])
		clear(outR[frame:])
		return false
	}
	if modulationEnabled && e.graphLFO != nil {
		e.syncGraphLFOClock()
	}
	// Offline render lanes read rawPlaying (nextClipStereo) while this
	// goroutine runs the control of later frames of the same segment. The
	// transport starts and stops only at segment boundaries, so inside a
	// segment the value never changes; native builds store it only when it
	// does. Browser builds have no lanes and keep the plain store, so their
	// WebAssembly is unchanged.
	if playing := e.transport.Playing(); !offlineLanes || playing != e.rawPlaying {
		e.rawPlaying = playing
	}
	return true
}

func (e *Engine) nextRawTrack(track int) (left, right float32, fault uint16) {
	return e.nextRawTrackWithTap(track, nil)
}

func (e *Engine) nextRawTrackWithSidechain(track int) (left, right float32, fault uint16) {
	return e.nextRawTrackWithTap(track, e.sidechainTapAt)
}

func (e *Engine) nextRawTrackWithTap(track int, tap func(int) (float32, float32)) (left, right float32, fault uint16) {
	v := &e.voices[track]
	switch v.kind {
	case VoiceAcid:
		sample := v.acid.Next()
		if v.acid.Fault() {
			return 0, 0, FaultAcidVoice
		}
		left, right = sample, sample
	case VoiceDrums:
		left, right = v.drums.NextStereo()
		if v.drums.Fault() {
			return 0, 0, FaultDrumVoice
		}
	case VoiceGuitar:
		sample := v.guitar.Next()
		left, right = sample, sample
	case VoiceModal:
		sample := v.modal.Next()
		left, right = sample, sample
	case VoiceSample:
		left, right = v.sampler.NextStereo()
	case VoiceAudio:
		left, right = e.nextClipStereo(track)
	case VoiceGraph:
		if modulationEnabled && v.liveMoving {
			e.stepLiveParams(v)
		}
		var sample float32
		if v.poly != nil {
			sample = v.poly.Next()
		} else {
			sample = v.graph.Next()
		}
		left, right = sample, sample
	case VoicePiano:
		left, right = v.piano.NextStereo()
		left, right = left*keyboard.PianoLevelTrim, right*keyboard.PianoLevelTrim
	case VoiceKeys:
		if keysEnabled {
			left, right = v.keys.NextStereo()
		}
	case VoiceWavetable, VoiceGranular:
		if proVoicesEnabled {
			var proFault uint16
			left, right, proFault = e.renderProVoice(v)
			if proFault != 0 {
				return 0, 0, proFault
			}
		}
	case VoiceBrassSection, VoiceBandChimes:
		if bandVoicesEnabled {
			var bandFault uint16
			left, right, bandFault = e.renderBandVoice(v)
			if bandFault != 0 {
				return 0, 0, bandFault
			}
		}
	case VoiceGraphPoly:
		if modulationEnabled && v.liveMoving {
			e.stepLiveParams(v)
		}
		left, right = v.legacyPoly.NextStereo()
	case VoicePrepared:
		left, right = v.prepared.NextStereo()
	default:
		if proVoicesEnabled && isProVoiceKind(v.kind) {
			var proFault uint16
			left, right, proFault = e.renderProVoice(v)
			if proFault != 0 {
				return 0, 0, proFault
			}
		}
	}
	if stripEnabled && v.stripInOn() {
		left, right = v.stripIn(left, right)
	}
	if v.chain != nil {
		if trackSidechainEnabled && tap != nil {
			left, right = v.chain.ProcessWithSidechain(left, right, tap)
		} else {
			left, right = v.chain.Process(left, right)
		}
		if v.chain.fault {
			return 0, 0, FaultTrackInsert
		}
	}
	if v.insert != nil {
		left, right = v.insert.Process(left, right)
		if v.insert.Fault() {
			return 0, 0, FaultDriveInsert
		}
	}
	if stripEnabled && v.stripOutOn() {
		left, right = v.stripOut(left, right)
	}
	if groupBusesEnabled {
		e.setKeyTap(track, left, right)
	}
	if v.align != nil {
		left, right = v.align.Process(left, right)
	}
	return left, right, 0
}

func (e *Engine) stepTrackMixAndSends(v *voiceSlot, positioned *spatialTrack) {
	if positioned.enabled {
		positioned.gain += float32((positioned.target - positioned.gain) * v.mixSmooth)
	}
	v.mix.Left += float32((v.targetMix.Left - v.mix.Left) * v.mixSmooth)
	v.mix.Right += float32((v.targetMix.Right - v.mix.Right) * v.mixSmooth)
	v.sendA += float32((v.targetSendA - v.sendA) * v.sendSmooth)
	v.sendB += float32((v.targetSendB - v.sendB) * v.sendSmooth)
	if v.muteGain < v.muteTarget {
		v.muteGain = min(v.muteTarget, v.muteGain+v.muteStep)
	} else if v.muteGain > v.muteTarget {
		v.muteGain = max(v.muteTarget, v.muteGain-v.muteStep)
	}
}

func (e *Engine) renderMixedFrame(frame int, outL, outR []float32) (float32, bool) {
	if trackSidechainEnabled && e.trackSidechainActive() {
		if !e.renderTrackSidechainPass(frame, outL, outR) {
			return 0, false
		}
	}
	var dry mix.Dry
	var rankInputs [4][2]float32
	bandStageOn := bandVoicesEnabled && e.bandStageActive()
	var buses spatial.Frame
	var sendAL, sendAR, sendBL, sendBR, sideL, sideR float32
	for track := 0; track < e.tracks; track++ {
		v := &e.voices[track]
		positioned := &e.spatial.tracks[track]
		var left, right float32
		var fault uint16
		var cached bool
		if trackSidechainEnabled && e.trackSidechainActive() {
			left, right, cached = e.cachedTrackFrame(track)
		}
		if !cached {
			e.stepTrackMixAndSends(v, positioned)
			if trackSidechainEnabled && e.trackSidechainActive() {
				left, right, fault = e.nextRawTrackWithSidechain(track)
			} else {
				left, right, fault = e.renderedTrack(track, frame)
			}
			if fault != 0 {
				e.fault(fault)
				clear(outL[frame:])
				clear(outR[frame:])
				return 0, false
			}
		}
		left *= e.director[track].gain
		right *= e.director[track].gain
		var trackL, trackR float32
		if e.layerMask&(1<<track) != 0 && v.kind != VoiceOff {
			trackL, trackR = float32(left*(v.mix.Left*v.muteGain)), float32(right*(v.mix.Right*v.muteGain))
			retPreL, retPreR := left, right
			retPostL, retPostR := float32(left*v.mix.Left*v.muteGain), float32(right*v.mix.Right*v.muteGain)
			if groupBusesEnabled {
				retPreL, retPreR, retPostL, retPostR = e.delayedTrackReturn(track, left, right, retPostL, retPostR, v.muteGain > 0 && !v.sourceOff)
			}
			if v.sendA > 0 && v.muteGain > 0 && !v.sourceOff {
				if v.sendAPre {
					sendAL += float32(retPreL * v.sendA * v.muteGain)
					sendAR += float32(retPreR * v.sendA * v.muteGain)
				} else {
					sendAL += float32(retPostL * v.sendA)
					sendAR += float32(retPostR * v.sendA)
				}
			}
			if v.sendB > 0 && v.muteGain > 0 && !v.sourceOff {
				if v.sendBPre {
					sendBL += float32(retPreL * v.sendB * v.muteGain)
					sendBR += float32(retPreR * v.sendB * v.muteGain)
				} else {
					sendBL += float32(retPostL * v.sendB)
					sendBR += float32(retPostR * v.sendB)
				}
			}
			// Sends to slots C to H use the same expressions as slot B, so the
			// same reverb fed the same sends gives the same bytes in any slot.
			if returnsEnabled && e.routing != nil && v.muteGain > 0 && !v.sourceOff {
				for _, send := range e.routing.sends[track] {
					r := &e.routing.returns[send.ret]
					if send.pre {
						r.sendL += float32(retPreL * send.gain * v.muteGain)
						r.sendR += float32(retPreR * send.gain * v.muteGain)
					} else {
						r.sendL += float32(retPostL * send.gain)
						r.sendR += float32(retPostR * send.gain)
					}
				}
			}
			if groupBusesEnabled {
				preL, preR := e.preAlignTrack(track, v, left, right)
				e.addTrackBusSends(track, preL, preR, v)
			}
			tap := mix.Track{Left: float32(v.mix.Left * v.muteGain), Right: float32(v.mix.Right * v.muteGain)}
			if positioned.enabled {
				mono := float32(float32((float32(left)+float32(right))*.5) * float32(positioned.gain*v.muteGain))
				if v.sourceOff {
					mono = 0
				}
				trackL, trackR = mono, mono
				if groupBusesEnabled && v.groupBus > 0 {
					e.addGroupBusFrame(v.groupBus, mono, mono)
				} else if v.busSFX {
					buses.SFX.Add(mono, positioned.coefficients)
				} else {
					buses.Music.Add(mono, positioned.coefficients)
				}
			} else if groupBusesEnabled && v.groupBus > 0 {
				e.addGroupBusFrame(v.groupBus, float32(left*tap.Left), float32(right*tap.Right))
			} else if v.busSFX {
				dry.AddSFX(left, right, tap)
			} else if bandStageOn {
				rank := e.trackBandRank(track)
				rankInputs[rank][0] += trackL
				rankInputs[rank][1] += trackR
			} else {
				dry.Add(left, right, tap)
			}
			if e.compSidechainTrack == track+1 {
				sideL, sideR = trackL, trackR
			}
		} else if groupBusesEnabled {
			// Off the layer mask, the track's sends to buses keep draining.
			e.drainTrackBusSends(track)
			e.drainTrackReturnDelays(track)
		}
		if trackSidechainEnabled || groupBusesEnabled {
			e.setSidechainTap(track, trackL, trackR)
		}
		if modulationEnabled && e.mod.watch&(uint64(1)<<track) != 0 {
			e.modPeak(track, trackL, trackR)
		}
		tapTrackL, tapTrackR := trackL, trackR
		if groupBusesEnabled {
			tapTrackL, tapTrackR = e.delayedTrackTap(track, trackL, trackR)
		}
		if e.taps != nil {
			e.taps[frame].Tracks[track] = Stereo{tapTrackL, tapTrackR}
		}
		accumulateMeter(&e.trackMeter[track], trackL, trackR)
	}
	var masterBypassL, masterBypassR float32
	if groupBusesEnabled && e.groupBusesActive() {
		var busFault uint16
		masterBypassL, masterBypassR, busFault = e.processGroupBuses(frame, &dry, &sendAL, &sendAR, &sendBL, &sendBR)
		if busFault != 0 {
			e.fault(busFault)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
	}
	if e.delayA != nil {
		returnL, returnR := e.delayA.Process(sendAL, sendAR)
		if e.delayA.Fault() {
			e.fault(FaultDelay)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
		if e.taps != nil {
			e.taps[frame].ReturnA = Stereo{returnL, returnR}
		}
		accumulateMeter(&e.returnAMeter, returnL, returnR)
		dry.AddReturn(returnL, returnR)
	}
	if tapeEnabled && e.tapeA != nil {
		returnL, returnR := e.tapeA.Process(sendAL, sendAR)
		if e.tapeA.Fault() {
			e.fault(FaultDelay)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
		if e.taps != nil {
			e.taps[frame].ReturnA = Stereo{returnL, returnR}
		}
		accumulateMeter(&e.returnAMeter, returnL, returnR)
		dry.AddReturn(returnL, returnR)
	}
	if e.reverbB != nil {
		returnL, returnR := e.reverbB.Process(sendBL, sendBR)
		if e.reverbB.Fault() {
			e.fault(FaultReverb)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
		if e.taps != nil {
			e.taps[frame].ReturnB = Stereo{returnL, returnR}
		}
		accumulateMeter(&e.returnBMeter, returnL, returnR)
		dry.AddReturn(returnL, returnR)
	}
	// Slots C to H follow slot B, in slot order: the sum order is part of
	// the output.
	if returnsEnabled && e.routing != nil {
		for i := range e.routing.returns {
			r := &e.routing.returns[i]
			returnL, returnR := r.reverb.Process(r.sendL, r.sendR)
			r.sendL, r.sendR = 0, 0
			if r.reverb.Fault() {
				e.fault(FaultReverb)
				clear(outL[frame:])
				clear(outR[frame:])
				return 0, false
			}
			if e.taps != nil {
				e.taps[frame].recordExtraReturn(r.slot, returnL, returnR)
			}
			dry.AddReturn(returnL, returnR)
		}
	}
	if e.spatial.active {
		buses.Music = e.spatial.rotation.Apply(buses.Music)
		buses.SFX = e.spatial.rotation.Apply(buses.SFX)
		spatialL, spatialR := e.spatial.music.Process(buses.Music)
		dry.AddReturn(spatialL, spatialR)
		spatialL, spatialR = e.spatial.sfx.Process(buses.SFX)
		dry.SFXLeft += spatialL
		dry.SFXRight += spatialR
	}
	if e.spatial.taps != nil {
		e.spatial.taps[frame] = buses
	}
	if bandStageOn {
		stageL, stageR := e.processBandStageFrame(&rankInputs)
		dry.AddReturn(stageL, stageR)
	}
	left, right := dry.Music()
	sfxL, sfxR := dry.SFX()
	if e.taps != nil {
		e.taps[frame].Music = Stereo{left, right}
		e.taps[frame].SFX = Stereo{sfxL, sfxR}
	}
	accumulateMeter(&e.sfxMeter, sfxL, sfxR)
	if e.sfxBusMute || e.musicBusSolo && !e.sfxBusSolo {
		sfxL, sfxR = 0, 0
	}
	if e.compMusic != nil {
		if e.compSidechainTrack == 0 {
			left, right = e.compMusic.Process(left, right)
		} else if e.compSidechainTrack == SFXSidechain {
			left, right = e.compMusic.ProcessSidechain(left, right, sfxL, sfxR)
		} else {
			scL, scR := sideL, sideR
			if groupBusesEnabled {
				scL, scR = e.delayedCompSidechain(sideL, sideR)
			}
			left, right = e.compMusic.ProcessSidechain(left, right, scL, scR)
		}
		if e.compMusic.Fault() {
			e.fault(FaultCompressor)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
		e.compGR = max(e.compGR, float32(e.compMusic.GainReductionDB()))
	}
	accumulateMeter(&e.musicMeter, left, right)
	if e.musicBusMute || e.sfxBusSolo && !e.musicBusSolo {
		left, right = 0, 0
	}
	left, right = left+sfxL+masterBypassL, right+sfxR+masterBypassR
	if e.masterMute {
		left, right = 0, 0
	}
	if masterInputTapEnabled && e.taps != nil {
		e.taps[frame].MasterInput = Stereo{left, right}
	}
	return e.renderMasterFrame(frame, left, right, outL, outR)
}

// renderMasterFrame runs the master stage on one frame of the summed buses:
// the master gain, the master processor, the export DC correction and the
// safety limiter. A full render and a replay of a stored master input
// (RenderMasterWithTaps) both run it, so they compute the same bytes. It is too
// large for the native compiler to inline, so both callers run the same
// machine code.
func (e *Engine) renderMasterFrame(frame int, left, right float32, outL, outR []float32) (float32, bool) {
	// A live master level moves the gain one smoothed step per frame, before
	// the gain applies. With no level command the gain is the constant it was.
	if masterLevelEnabled {
		e.stepMasterGain()
	}
	if e.masterGain != 1 {
		left *= e.masterGain
		right *= e.masterGain
	}
	if e.masterProcessor != nil {
		left, right = e.masterProcessor.Process(left, right)
		if e.masterProcessor.Fault() {
			e.fault(FaultMasterProcessor)
			clear(outL[frame:])
			clear(outR[frame:])
			return 0, false
		}
		if e.taps != nil {
			if limiter, ok := e.masterProcessor.(interface{ LimiterGainReductionDB() float64 }); ok {
				e.taps[frame].MasterLimiterReductionDB = limiter.LimiterGainReductionDB()
			}
			if limiter, ok := e.masterProcessor.(interface{ ExportLimiterGainReductionDB() float64 }); ok {
				e.taps[frame].ExportLimiterReductionDB = limiter.ExportLimiterGainReductionDB()
			}
		}
	}
	// The export DC correction goes in after the master chain and every gain
	// stage, so no filter or gain sits between it and the output.
	if e.masterBiasL != 0 || e.masterBiasR != 0 {
		left += e.masterBiasL
		right += e.masterBiasR
	}
	// PreMaster is the sample entering the final limiter: after the master
	// chain, master gain and the export DC correction. The direct renderer's
	// pre-limiter peak and overs measure the same point.
	if e.taps != nil {
		e.taps[frame].PreMaster = Stereo{left, right}
	}
	accumulateMeter(&e.preMasterMeter, left, right)
	outL[frame], outR[frame], _ = e.limiter.Process(left, right)
	if e.limiter.Fault() {
		e.fault(FaultLimiter)
		clear(outL[frame:])
		clear(outR[frame:])
		return 0, false
	}
	if e.taps != nil {
		e.taps[frame].LimiterReductionDB = e.limiter.GainReductionDB()
	}
	e.limiterGR = max(e.limiterGR, float32(e.limiter.GainReductionDB()))
	accumulateMeter(&e.masterMeter, outL[frame], outR[frame])
	return float32(math.Max(math.Abs(float64(outL[frame])), math.Abs(float64(outR[frame])))), true
}

func (e *Engine) advanceRenderFrame() {
	e.advanceMacroRamps()
	if modulationEnabled && e.graphLFO != nil && e.transport.Playing() {
		e.graphLFO.absolute++
	}
	e.transport.Advance(1)
	if e.transport.Playing() {
		e.playheadFrames--
		if e.playheadFrames <= 0 {
			e.emit(cmd.Message{Kind: cmd.Playhead, Track: 0xff, Tick: e.transport.Tick()})
			e.playheadFrames = e.sampleRate / 60
		}
	} else {
		e.playheadFrames = e.sampleRate / 60
	}
}

func (e *Engine) finishRender(frames int, blockPeak float32) {
	e.renderFrames = 0
	e.meterFrames += uint32(frames)
	e.meterBlock++
	if e.meterRate != 0 && e.meterBlock%e.meterRate == 0 {
		e.emitMeters(blockPeak)
	}
}
