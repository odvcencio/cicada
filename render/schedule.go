package render

import (
	"context"
	"fmt"
	"io"
	"math"
	"time"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/mix"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func renderScheduleWAV(score *notation.Score, opts Options, w io.Writer, stemsDir string, outputGain float32) (Report, error) {
	var report Report
	if opts.SampleRate == 0 {
		opts.SampleRate = 48000
	}
	if opts.Bits == 0 {
		opts.Bits = 24
	}
	if opts.Block == 0 {
		opts.Block = 4096
	}
	if err := checkTail(opts.TailSec); err != nil {
		return report, err
	}
	if opts.Block < 1 || opts.Block > 4096 {
		return report, fmt.Errorf("render block must be 1 to 4096 frames")
	}
	if math.IsNaN(opts.MasterGainDB) || math.IsInf(opts.MasterGainDB, 0) || opts.MasterGainDB < -120 || opts.MasterGainDB > 24 {
		return report, fmt.Errorf("invalid scheduled render options")
	}
	p, ds := project.FromScore(score)
	if p == nil {
		return report, fmt.Errorf("invalid scheduled score: %+v", ds)
	}
	liveCmds, err := ResolveLiveProject(p, opts.Macros, opts.State)
	if err != nil {
		return report, err
	}
	assetRoot, packRoot, _ := ResolveRoots(opts)
	// Resolve every pinned pack through the confined root resolver (asset
	// root first, pack root on a miss) so a pin mismatch or a symlink escape
	// is refused here, named, before the compile loads audio.
	if score != nil {
		for _, sampler := range score.Samplers {
			if sampler.Pack == "" {
				continue
			}
			if _, _, _, err := instrumentpack.ResolvePackPath(assetRoot, packRoot, sampler.Pack, sampler.SHA256); err != nil {
				return report, fmt.Errorf("sampler %s: %w", sampler.Name, err)
			}
		}
	}
	cfg, err := schedule.CompileWithOptions(p, assetRoot, opts.SampleRate, opts.Block, schedule.Options{MaxResidentPCM: opts.MaxResidentPCM, PackRoot: packRoot})
	if err != nil {
		return report, err
	}
	// Explicit --macro values pin only the requested knobs for this render.
	if len(opts.Macros) > 0 && p.Live != nil {
		kept := cfg.Automation[:0]
		for _, c := range cfg.Automation {
			if c.Op == cmd.OpSetMacro {
				if _, pin := opts.Macros[p.Live.Macros[c.Index].Name]; pin {
					continue
				}
			}
			kept = append(kept, c)
		}
		cfg.Automation = kept
	}
	authoredGainDB := cfg.MasterGainDB
	if chainGain := scheduledChainGain(p, cfg.MasterProcessor, opts); chainGain != 1 {
		if !project.SetMasterExportGain(cfg.MasterProcessor, chainGain) {
			return report, fmt.Errorf("cannot set master export gain")
		}
	} else if !scheduledGainInChain(p, cfg.MasterProcessor) {
		cfg.MasterGainDB = scheduledMasterGainDB(authoredGainDB, opts)
	}
	cfg.MasterBiasL, cfg.MasterBiasR = opts.MasterBiasL, opts.MasterBiasR
	player, err := engine.New(cfg)
	if err != nil {
		return report, err
	}
	defer player.Close()
	if opts.NoteTap != nil {
		player.SetNoteTap(func(track uint8, event seq.Event) { opts.NoteTap(int(track), event) })
	}
	events, err := project.CompileSchedule(p)
	if err != nil {
		return report, err
	}
	var duration int64
	for _, v := range events {
		duration = max(duration, v.Tick, v.EndTick)
	}
	meterMap := p.MeterMap()
	songBars := int(meterMap.BarsUntil(duration))
	if opts.From < 0 || opts.From >= songBars || opts.Bars < 0 || opts.Bars > songBars-opts.From {
		return report, fmt.Errorf("requested range must fit the arrangement")
	}
	endTick := meterMap.BarStart(int64(songBars))
	if opts.Bars > 0 {
		endTick = meterMap.BarStart(int64(opts.From + opts.Bars))
	}
	songChanges := project.SongTempoChanges(p)
	tempoMap, err := project.NewTempoMap(meterMap, opts.SampleRate, int64(p.TempoMilli), songChanges)
	if err != nil {
		return report, err
	}
	fromFrame := tempoMap.SampleAtTick(meterMap.BarStart(int64(opts.From)))
	endFrame := tempoMap.SampleAtTick(endTick)
	report = Report{SampleRate: opts.SampleRate, Bars: int(meterMap.BarsUntil(endTick)) - opts.From, From: opts.From, MasterGainDB: scheduledMasterGainDB(authoredGainDB, opts), TailFrames: int64(math.Ceil(opts.TailSec * float64(opts.SampleRate)))}
	jobs := resolveJobs(opts.Jobs)
	report.tempoChanges = project.ExcerptTempoChanges(p.TempoMilli, songChanges, report.From, report.Bars)
	report.meter = score.SongMeter()
	if len(report.tempoChanges) > maxWAVTempoChanges {
		return report, fmt.Errorf("bars %d to %d hold %d tempo changes; the WAV timing chunk records at most %d, so render a shorter range", report.From+1, report.From+report.Bars, len(report.tempoChanges), maxWAVTempoChanges)
	}
	dither := opts.Dither == nil || *opts.Dither
	encoder, err := newWAVEncoder(opts.Bits, dither, score.Seed, outputGain)
	if err != nil {
		return report, err
	}
	maxFrames := (int64(^uint32(0)) - int64(36+metadataBytes(len(report.tempoChanges), report.meter))) / int64(encoder.frameBytes())
	spanFrames := endFrame - fromFrame
	if spanFrames < 0 || report.TailFrames > maxFrames || spanFrames > maxFrames-report.TailFrames {
		return report, fmt.Errorf("WAV exceeds RIFF size limit")
	}
	report.Frames = spanFrames + report.TailFrames
	dataBytes := report.Frames * int64(encoder.frameBytes())
	if err = writeWAVHeaderTempo(w, opts.SampleRate, opts.Bits, uint32(dataBytes), metadataBytes(len(report.tempoChanges), report.meter)); err != nil {
		return report, err
	}
	var stems *stemOutput
	if stemsDir != "" {
		var extraReturns []engine.ReturnConfig
		if cfg.Routing != nil && !opts.TrackStemsOnly {
			extraReturns = cfg.Routing.Returns
		}
		stems, err = newStemOutputWithReturns(stemsDir, p, report, opts, score.Seed, extraReturns)
		if err != nil {
			return report, err
		}
		defer stems.abort()
		stems.skipFrames = fromFrame
	}
	latency := int64(player.LatencyFrames())
	insertLatency := int64(player.TrackLatencyFrames())
	metricStart := fromFrame + insertLatency
	if opts.From == 0 {
		metricStart = 0
	}
	metricEnd := endFrame + report.TailFrames + insertLatency
	report.chainStart, report.chainEnd = masterChainWindow(opts.From, fromFrame, endFrame+report.TailFrames, int(insertLatency), player.MasterProcessorLatencyFrames())
	ceiling := detmath.Pow(10, mix.CeilingDB/20)
	taps := make([]engine.TapFrame, opts.Block)
	left, right := make([]float32, opts.Block), make([]float32, opts.Block)
	buffer := make([]byte, opts.Block*encoder.frameBytes())
	totalFrames := endFrame + report.TailFrames + latency
	// The master cache stores the signal at the export gain point: the master
	// chain stores it when the gain enters inside the chain (MasterCache.atPoint),
	// and otherwise the render stores TapFrame.MasterInput, which enters the
	// master stage ahead of the master gain that then carries the export gain.
	// A replay runs everything after the stored signal again.
	var cache *MasterCache
	replay := false
	var inL, inR []float32
	if opts.MasterCache != nil && stemsDir == "" && opts.NoteTap == nil && !configMovesMasterLevel(&cfg, liveCmds) {
		key := masterCacheKey{score: score, sampleRate: opts.SampleRate, block: opts.Block, from: opts.From, bars: opts.Bars, tailSec: opts.TailSec, assetRoot: assetRoot, assetDir: opts.AssetDir + "\x00pack=" + packRoot, baseline: opts.SamplerBaseline, macrosKey: canonicalMacrosKey(opts.Macros), state: opts.State}
		use, replaying, err := opts.MasterCache.begin(key, totalFrames, cfg.MasterProcessor)
		if err != nil {
			return report, err
		}
		if use {
			cache, replay = opts.MasterCache, replaying
		}
		if replay {
			// With the signal at the gain point, the chain reads it and ignores
			// this input, which stays silent.
			inL, inR = make([]float32, opts.Block), make([]float32, opts.Block)
		}
	}
	if !replay {
		// Lanes synthesize each segment's tracks; the engine still mixes them
		// in track order on this goroutine, so every job count writes the same
		// bytes. A replay synthesizes nothing and starts no lanes.
		if err := player.EnableOfflineParallel(jobs); err != nil {
			return report, err
		}
		for _, c := range liveCmds {
			if !player.Push(c) {
				return report, fmt.Errorf("apply live render setup command %v", c.Op)
			}
		}
		player.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	}
	var message cmd.Message
	for position := int64(0); position < totalFrames; {
		frames := int(min(int64(opts.Block), totalFrames-position))
		if position < endFrame {
			frames = int(min(int64(frames), endFrame-position))
		}
		if replay {
			if err := cache.beginBlock(frames, true); err != nil {
				return report, err
			}
			if !cache.atPoint {
				for i := range frames {
					inL[i], inR[i] = cache.block[2*i], cache.block[2*i+1]
				}
			}
			player.RenderMasterWithTaps(inL[:frames], inR[:frames], left[:frames], right[:frames], taps[:frames])
		} else {
			if position == endFrame {
				player.Push(cmd.Command{Op: cmd.OpStop, Track: 0xff})
			}
			readyCtx, readyCancel := context.WithTimeout(context.Background(), 10*time.Second)
			frames, err = player.PrepareRender(readyCtx, frames)
			readyCancel()
			if err != nil {
				return report, fmt.Errorf("prepare streamed export: %w", err)
			}
			if cache != nil {
				// Before the block renders: a chain that stores its gain-point
				// signal appends to the block as it runs.
				if err := cache.beginBlock(frames, false); err != nil {
					return report, err
				}
			}
			player.RenderWithTaps(left[:frames], right[:frames], taps[:frames])
			if stats := player.StreamStats(); stats.MissingFrames > 0 {
				return report, fmt.Errorf("streamed export missed %d source output frames", stats.MissingFrames)
			}
			// A capture whose file failed has turned itself off; the render goes
			// on without it.
			if cache != nil && !cache.disabled {
				if !cache.atPoint {
					for i := range frames {
						cache.block = append(cache.block, taps[i].MasterInput.Left, taps[i].MasterInput.Right)
					}
				}
				cache.endBlock()
			}
		}
		for player.Poll(&message) {
			if message.Kind == cmd.Fault {
				return report, fmt.Errorf("scheduled render engine fault %d", message.A)
			}
		}
		written := 0
		for i := 0; i < frames; i++ {
			tap := &taps[i]
			if at := position + int64(i); at >= metricStart && at < metricEnd {
				for _, value := range [...]float32{tap.PreMaster.Left, tap.PreMaster.Right} {
					peak := math.Abs(float64(value))
					report.Peak = max(report.Peak, float32(peak))
					if peak > ceiling {
						report.PreLimiterOvers++
					}
				}
			}
			report.noteMasterChainReduction(position+int64(i), tap.MasterLimiterReductionDB)
			report.noteExportLimiterReduction(position+int64(i), tap.ExportLimiterReductionDB)
			report.MaxLimiterGainReductionDB = max(report.MaxLimiterGainReductionDB, tap.LimiterReductionDB)
			if stems != nil {
				for t := range p.Tracks {
					track := tap.Tracks[t]
					gain := float32(mix.MusicGain)
					if cfg.Track[t].BusSFX || (cfg.Track[t].GroupBus > 0 && cfg.GroupBuses[cfg.Track[t].GroupBus-1].OutMaster) {
						gain = 1
					}
					stems.frame[t] = stemPair{track.Left * gain, track.Right * gain}
				}
				stems.returnA(tap.ReturnA.Left, tap.ReturnA.Right)
				stems.returnB(tap.ReturnB.Left, tap.ReturnB.Right)
				for i, slot := range stems.extraSlots {
					if slot >= 2 && slot < engine.MaxReturns {
						extra := tap.ExtraReturns[slot-2]
						stems.extraReturn(i, extra.Left, extra.Right)
					}
				}
				for bi := range cfg.GroupBuses {
					gb := tap.GroupBuses[bi]
					stems.groupBus(bi, gb.Left, gb.Right)
				}
				stems.buses(tap.Music.Left, tap.Music.Right, tap.SFX.Left, tap.SFX.Right)
				stems.appendMixFrame(position + int64(i) - insertLatency)
			}
			if position+int64(i) < latency {
				continue
			}
			if position+int64(i) < fromFrame+latency {
				encoder.advanceDither()
				continue
			}
			l, r := left[i], right[i]
			if stems != nil {
				stems.appendMaster(l*encoder.gain, r*encoder.gain)
			}
			encoder.writeFrame(buffer[written:written+encoder.frameBytes()], l, r, ceiling, &report)
			written += encoder.frameBytes()
		}
		if n, writeErr := w.Write(buffer[:written]); writeErr != nil {
			return report, writeErr
		} else if n != written {
			return report, io.ErrShortWrite
		}
		if stems != nil {
			if err = stems.flush(); err != nil {
				return report, err
			}
		}
		position += int64(frames)
	}
	if cache != nil && !replay {
		if err = cache.finishCapture(); err != nil {
			return report, err
		}
	}
	if err = writeMetadata(w, report.meter, uint32(score.TempoMilli), uint32(report.Bars), uint32(report.TailFrames), report.tempoChanges); err != nil {
		return report, err
	}
	if stems != nil {
		if err = stems.finish(uint32(score.TempoMilli)); err != nil {
			return report, err
		}
	}
	stats := player.OfflineLaneStats()
	why := ""
	switch {
	case replay:
		why = SerialReplay
	case player.ParallelWorkers() == 1 && jobs > 1 && cfg.Tracks > 1:
		// EnableOfflineParallel stays serial for a song with graph LFOs.
		why = SerialGraphLFO
	}
	var timings LaneTimings
	if !replay && player.ParallelWorkers() > 1 {
		names := make([]string, len(p.Tracks))
		for i, track := range p.Tracks {
			names[i] = track.ID
		}
		timings = engineLaneTimings(player, names)
	}
	report.noteLanes(opts.Jobs, jobs, player.ParallelWorkers(), cfg.Tracks, laneCounts{segments: stats.Segments, parallel: stats.ParallelSegments, starved: stats.StarvedSegments, peak: stats.Peak, timings: timings}, why)
	return report, nil
}

// scheduledMasterGainDB is the master gain the scheduled engine applies ahead
// of the master chain when the export gain enters at the master input: the
// authored master level and the export gain.
func scheduledMasterGainDB(authoredGainDB float64, opts Options) float64 {
	return authoredGainDB + opts.MasterGainDB
}

// scheduledGainInChain reports whether the export gain enters the scheduled
// engine's master chain (ahead of its last limiter, or after a chain without
// one) rather than its master gain.
func scheduledGainInChain(p *project.Project, processor engine.StereoProcessor) bool {
	return processor != nil && project.MasterExportGainPoint(p) != project.GainAtMasterInput
}

// scheduledChainGain is the export gain factor the master chain applies at its
// gain point, or 1 when the gain enters at the master input.
func scheduledChainGain(p *project.Project, processor engine.StereoProcessor, opts Options) float32 {
	if !scheduledGainInChain(p, processor) {
		return 1
	}
	return exportGainFactor(opts.MasterGainDB)
}

// exportGainFactor is the factor of an export gain applied inside the master
// chain, on both renderers.
func exportGainFactor(db float64) float32 {
	if db == 0 {
		return 1
	}
	return float32(detmath.Pow(10, db/20))
}
