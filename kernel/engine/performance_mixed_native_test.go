//go:build !tinygo && !js

package engine

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"testing"
	"time"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// mixedNativePerformanceEngine exercises the native callback with distinct
// mono, drum, sample, and chord voices, plus sends, master effects, and a
// parameter lane. Every generated sample and command is deterministic.
func mixedNativePerformanceEngine(t testing.TB, frames, lanes int) *Engine {
	t.Helper()
	const tracks = 8
	cfg := Config{
		SampleRate:        48_000,
		MaxBlock:          frames,
		Tracks:            tracks,
		MaxVoices:         32,
		BPMMilli:          120_000,
		Seed:              0x51c1,
		ParallelWaitFloor: 30 * time.Second,
	}
	poly := polyConfig()
	cfg.Patterns = make([]PatternBank, tracks)
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, SendA: .24, SendB: .12}
	cfg.Track[1] = TrackConfig{Kind: VoiceDrums, SendA: .08}
	cfg.Patterns[1].Drums = new([16][drum.LaneCount]seq.Pattern)
	cfg.Track[2] = poly.Track[0]
	cfg.Patterns[2] = poly.Patterns[0]
	cfg.Track[3] = TrackConfig{Kind: VoiceSample, Sample: &SamplerConfig{RootKey: 60, Voices: 3, Loop: true}, SendB: .2}
	for track := 4; track < tracks; track++ {
		cfg.Track[track] = TrackConfig{Kind: VoiceAcid, SendA: .05}
	}
	for track := range cfg.Track[:tracks] {
		if track%2 == 0 {
			drive := fx.DefaultDriveParams()
			drive.GainDB = 6 + float64(track%3)*3
			cfg.Track[track].InsertDrive = &drive
		}
	}
	pcm := make([]float32, 4096)
	for i := range pcm {
		// Repeatable deterministic sample material, with no RNG state.
		pcm[i] = float32(int((i*7919)%2001)-1000) / 10000
	}
	cfg.Assets = []AudioAsset{{SampleRate: 48_000, Left: pcm}}
	delay, reverb := fx.DefaultDelayParams(), fx.DefaultReverbParams()
	cfg.DelayA, cfg.ReverbB = &delay, &reverb
	cfg.Automation = []cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Tick: 0, Arg0: math.Float32bits(-.18)}}

	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.meterRate = 0
	if err := e.EnableParallel(lanes); err != nil {
		t.Fatal(err)
	}
	commands := []cmd.Command{
		{Op: cmd.OpSelectPattern, Track: 2, Index: 0},
		{Op: cmd.OpPlay, Track: 255},
		{Op: cmd.OpNoteOn, Track: 0, Arg0: 43 | 112<<8},
		{Op: cmd.OpNoteOn, Track: 1, Index: 0, Arg0: 36 | 118<<8 | 1<<16},
		{Op: cmd.OpNoteOn, Track: 3, Arg0: 60 | 104<<8},
	}
	for track := 4; track < tracks; track++ {
		commands = append(commands, cmd.Command{Op: cmd.OpNoteOn, Track: uint8(track), Arg0: uint32(48+track) | 92<<8})
	}
	if !e.PushBatch(commands) {
		e.Close()
		t.Fatal("mixed native callback setup commands rejected")
	}
	return e
}

func mixedNativeDrainFault(t testing.TB, e *Engine) {
	t.Helper()
	var message cmd.Message
	for e.Poll(&message) {
		if message.Kind == cmd.Fault {
			t.Fatalf("mixed native callback fault: %+v", message)
		}
	}
}

func TestNativeMixedCallbackParallelExactPCMAndAllocationFree(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("parallel callback requires multiple scheduler lanes")
	}
	for _, frames := range []int{64, 128} {
		t.Run(fmt.Sprintf("frames%d", frames), func(t *testing.T) {
			serial := mixedNativePerformanceEngine(t, frames, 1)
			parallel := mixedNativePerformanceEngine(t, frames, 4)
			defer serial.Close()
			defer parallel.Close()
			if !parallel.parallelAvailable() {
				t.Fatal("mixed native fixture did not enable parallel callback")
			}
			leftA, rightA := make([]float32, frames), make([]float32, frames)
			leftB, rightB := make([]float32, frames), make([]float32, frames)
			for block := 0; block < 24; block++ {
				serial.Render(leftA, rightA)
				parallel.Render(leftB, rightB)
				mixedNativeDrainFault(t, serial)
				mixedNativeDrainFault(t, parallel)
				if block == 0 && (serial.voices[2].poly == nil || serial.voices[2].poly.ActiveVoices() != 3 || parallel.voices[2].poly == nil || parallel.voices[2].poly.ActiveVoices() != 3) {
					t.Fatal("mixed callback fixture did not start its three-note chord")
				}
				for frame := range leftA {
					if math.Float32bits(leftA[frame]) != math.Float32bits(leftB[frame]) || math.Float32bits(rightA[frame]) != math.Float32bits(rightB[frame]) {
						t.Fatalf("frames%d block%d frame%d serial/parallel PCM differs", frames, block, frame)
					}
				}
			}
			for _, fixture := range []struct {
				name   string
				engine *Engine
			}{{"serial", serial}, {"parallel", parallel}} {
				allocs := testing.AllocsPerRun(200, func() {
					fixture.engine.Render(leftA, rightA)
					var message cmd.Message
					for fixture.engine.Poll(&message) {
						if message.Kind == cmd.Fault {
							panic("mixed native callback fault")
						}
					}
				})
				if allocs != 0 {
					t.Errorf("%s frames%d callback allocated %g times per render", fixture.name, frames, allocs)
				}
			}
		})
	}
}

// This opt-in report samples realistic mixed-voice callback tails. Deadline
// misses are render durations longer than the nominal buffer period, not
// measured audio-device underruns. There is intentionally no speed threshold.
func TestNativeMixedCallbackTimingSample(t *testing.T) {
	if os.Getenv("CICADA_PARALLEL_TIMING") != "1" {
		t.Skip("set CICADA_PARALLEL_TIMING=1 to collect callback timing")
	}
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("timing comparison requires multiple scheduler lanes")
	}
	for _, frames := range []int{64, 128} {
		for _, lanes := range []int{1, 4} {
			t.Run(fmt.Sprintf("frames%d/lanes%d", frames, lanes), func(t *testing.T) {
				e := mixedNativePerformanceEngine(t, frames, lanes)
				defer e.Close()
				left, right := make([]float32, frames), make([]float32, frames)
				for range 50 {
					e.Render(left, right)
					mixedNativeDrainFault(t, e)
				}
				const samples = 600
				elapsed := make([]time.Duration, samples)
				budget := time.Duration(frames) * time.Second / 48_000
				var sum time.Duration
				misses := 0
				for i := range elapsed {
					start := time.Now()
					e.Render(left, right)
					elapsed[i] = time.Since(start)
					if e.faulted {
						t.Fatalf("mixed timing callback fault at sample %d", i)
					}
					sum += elapsed[i]
					if elapsed[i] > budget {
						misses++
					}
				}
				sort.Slice(elapsed, func(i, j int) bool { return elapsed[i] < elapsed[j] })
				allocs := testing.AllocsPerRun(50, func() {
					e.Render(left, right)
					var message cmd.Message
					for e.Poll(&message) {
						if message.Kind == cmd.Fault {
							panic("mixed timing callback fault")
						}
					}
				})
				t.Logf("frames=%d lanes=%d samples=%d mean_us=%.3f p50_us=%.3f p99_us=%.3f max_us=%.3f deadline_us=%.3f deadline_misses=%d steady_allocs=%g", frames, lanes, samples, float64(sum.Nanoseconds())/float64(samples)/1e3, float64(elapsed[samples/2].Nanoseconds())/1e3, float64(elapsed[samples*99/100].Nanoseconds())/1e3, float64(elapsed[samples-1].Nanoseconds())/1e3, float64(budget.Nanoseconds())/1e3, misses, allocs)
			})
		}
	}
}
