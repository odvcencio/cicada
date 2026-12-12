//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

const masterTestRate = 48000

// masterFadeConfig plays 1.5 s of a constant signal on one audio track. At 120
// BPM, 960 ticks are one beat, so 1920 ticks are one second. The signal is
// constant so that every change in the output is a change in the master gain.
func masterFadeConfig(automation ...cmd.Command) Config {
	n := masterTestRate * 3 / 2
	l, r := make([]float32, n), make([]float32, n)
	for i := range l {
		l[i], r[i] = 0.25, 0.25
	}
	cfg := Config{SampleRate: masterTestRate, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120000}
	cfg.Track[0] = TrackConfig{Kind: VoiceAudio}
	cfg.Assets = []AudioAsset{{Left: l, Right: r, SampleRate: masterTestRate}}
	cfg.Clips = []ClipConfig{{EndFrame: int64(n)}}
	cfg.Schedule = []ScheduleEvent{
		{Tick: 0, EndTick: 2880, Kind: ScheduleClip, Track: 0, Index: 0, ID: 1},
		{Tick: 2880, EndTick: 2880, Kind: ScheduleClipEnd, Track: 0, ID: 1},
	}
	cfg.Automation = automation
	return cfg
}

func masterLevelPoint(tick int64, db float32) cmd.Command {
	return cmd.Command{Op: cmd.OpSetParam, Track: 0xff, Index: uint16(kernel.ParamMixMasterLevel), Tick: tick, Arg0: math.Float32bits(db)}
}

// masterLevelRamp is a ramp in dB from from to to over ticks [0, length], one
// point every step ticks, as the compiler writes a lane.
func masterLevelRamp(from, to float32, length, step int64) []cmd.Command {
	var out []cmd.Command
	for tick := int64(0); tick <= length; tick += step {
		out = append(out, masterLevelPoint(tick, from+(to-from)*float32(tick)/float32(length)))
	}
	return out
}

func masterRender(t *testing.T, cfg Config, frames int) (outL, outR []float32) {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	frames -= frames % 128
	outL, outR = make([]float32, frames), make([]float32, frames)
	for off := 0; off < frames; off += 128 {
		e.Render(outL[off:off+128], outR[off:off+128])
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
	return outL, outR
}

// A master level lane is accepted by the engine and by cmd.Validate with
// track 255, the track every master-scope control carries.
func TestMasterLevelCommandValidates(t *testing.T) {
	if err := masterLevelPoint(0, -6).Validate(1); err != nil {
		t.Fatalf("track 255 master level command refused: %v", err)
	}
	if _, err := New(masterFadeConfig(masterLevelPoint(0, -6))); err != nil {
		t.Fatalf("New with a master level lane: %v", err)
	}
	// Another track number names no master control.
	bad := masterLevelPoint(0, -6)
	bad.Track = 0
	if _, err := New(masterFadeConfig(bad)); err != nil {
		return // refused at load: fine
	}
	e, _ := New(masterFadeConfig())
	e.Push(bad)
	var l, r [128]float32
	e.Render(l[:], r[:])
	if !e.faulted {
		t.Fatal("a master level command on track 0 did not fault")
	}
}

// A fade from 0 dB to -60 dB over one second falls through every 50 ms window
// and ends 60 dB under where it began, at the written time.
func TestMasterLevelFadeOutReachesSilenceAtWrittenTime(t *testing.T) {
	frames := masterTestRate * 3 / 2
	outL, _ := masterRender(t, masterFadeConfig(masterLevelRamp(0, -60, 1920, 96)...), frames)
	frames -= frames % 128
	window := masterTestRate / 20
	mean := func(start int) float64 {
		var sum float64
		for _, v := range outL[start : start+window] {
			sum += math.Abs(float64(v))
		}
		return sum / float64(window)
	}
	prev := math.Inf(1)
	for start := 0; start+window <= frames; start += window {
		m := mean(start)
		if m > prev*1.0001 {
			t.Fatalf("level rose at %d ms: %g after %g", start*1000/masterTestRate, m, prev)
		}
		prev = m
	}
	first, last := mean(0), mean(masterTestRate*11/10)
	if db := 20 * math.Log10(last/first); db > -55 || db < -65 {
		t.Fatalf("fade ended %.1f dB under its start, want about -60", db)
	}
	// At the written time, 1 s, the gain is within 5 ms smoothing of -60 dB.
	at := math.Abs(float64(outL[masterTestRate+masterTestRate/50]))
	if want := first * 0.001; at > want*1.5 {
		t.Fatalf("level 20 ms after the written end = %g, want about %g", at, want)
	}
}

// A 12 dB step moves through the smoothing: no sample jumps by more than the
// 5 ms one-pole smoothing allows, and the gain does arrive.
func TestMasterLevelStepIsSmoothed(t *testing.T) {
	outL, _ := masterRender(t, masterFadeConfig(masterLevelPoint(0, 0), masterLevelPoint(960, -12)), masterTestRate)
	alpha := 1 - math.Exp(-1/(0.005*masterTestRate))
	base, _ := masterRender(t, masterFadeConfig(), 4096)
	level := float64(base[4000]) // what the track plays at the master's 0 dB
	limit := level * (1 - math.Pow(10, -12.0/20)) * alpha * 1.05
	worst := 0.0
	// The clip's own onset is not the step: look past its first 50 ms.
	for i := masterTestRate / 20; i < len(outL); i++ {
		worst = math.Max(worst, math.Abs(float64(outL[i])-float64(outL[i-1])))
	}
	if worst > limit {
		t.Fatalf("largest sample step %g exceeds the smoothing limit %g", worst, limit)
	}
	if worst == 0 {
		t.Fatal("the step changed nothing")
	}
	if got, want := float64(outL[masterTestRate-1]), level*math.Pow(10, -12.0/20); math.Abs(got-want) > want*0.01 {
		t.Fatalf("settled level = %g, want %g", got, want)
	}
}

// The export gain stays out of the lane: a lane value of the authored level
// plays as the static gain does, and a lane move is relative to the export.
func TestMasterLevelKeepsExportGainSeparate(t *testing.T) {
	static := masterFadeConfig()
	static.MasterGainDB = -2 // authored -6 dB plus a +4 dB export gain
	wantL, _ := masterRender(t, static, 24000)
	lane := masterFadeConfig(masterLevelPoint(0, -6))
	lane.MasterGainDB, lane.MasterLevelDB = -2, -6
	gotL, _ := masterRender(t, lane, 24000)
	for i := range wantL {
		if math.Abs(float64(gotL[i]-wantL[i])) > 1e-6 {
			t.Fatalf("lane at the authored level differs from the static gain at frame %d: %g vs %g", i, gotL[i], wantL[i])
		}
	}
	moved := masterFadeConfig(masterLevelPoint(0, -16))
	moved.MasterGainDB, moved.MasterLevelDB = -2, -6
	movedL, _ := masterRender(t, moved, 24000)
	// -16 dB lane plus the +4 dB export is -12 dB: 10 dB under the static -2 dB.
	i := len(wantL) - 1
	if got, want := float64(movedL[i]), float64(wantL[i])*math.Pow(10, -10.0/20); math.Abs(got-want) > math.Abs(want)*0.01 {
		t.Fatalf("lane move with an export gain = %g, want %g", got, want)
	}
}

// A scene start, a loop and a seek restore the authored master level.
func TestMasterLevelRestoresAuthoredLevel(t *testing.T) {
	cfg := masterFadeConfig(masterLevelPoint(0, -30))
	cfg.MasterGainDB, cfg.MasterLevelDB = -6, -6
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	authored := MasterGain(-6)
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	e.Render(l[:], r[:])
	if e.masterTarget == authored {
		t.Fatal("the lane did not move the target")
	}
	if !e.restoreSceneDefaults() {
		t.Fatal("restoreSceneDefaults failed")
	}
	if e.masterGain != authored || e.masterTarget != authored {
		t.Fatalf("restoreSceneDefaults left gain %g, target %g; want %g", e.masterGain, e.masterTarget, authored)
	}
	// A loop wrap restarts each lane at its authored value, at once.
	e.Push(masterLevelPoint(0, -40))
	e.Render(l[:], r[:])
	if !e.restartAutomationLanes() {
		t.Fatal("restartAutomationLanes failed")
	}
	if want := MasterGain(-6); math.Abs(float64(e.masterGain-want)) > 1e-6 {
		t.Fatalf("a loop restart left the gain at %g, want %g", e.masterGain, want)
	}
}

// A score without a master level lane keeps the constant gain: the state
// never goes live and the output is the same as before the feature.
func TestMasterLevelStaticGainStaysConstant(t *testing.T) {
	cfg := masterFadeConfig()
	cfg.MasterGainDB = -6
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l, r [128]float32
	for range 20 {
		e.Render(l[:], r[:])
	}
	if e.masterLive || e.masterGain != MasterGain(-6) {
		t.Fatalf("a static master gain moved: live=%v gain=%g", e.masterLive, e.masterGain)
	}
}

// Pinned output of a master fade. A change here changes the sound of every
// score that automates the master level.
func TestMasterLevelFadeDigest(t *testing.T) {
	cfg := masterFadeConfig(masterLevelRamp(0, -24, 1920, 96)...)
	cfg.MasterGainDB, cfg.MasterLevelDB = -3, 0
	outL, outR := masterRender(t, cfg, masterTestRate*3/2)
	h := sha256.New()
	var word [4]byte
	for i := range outL {
		for _, v := range []float32{outL[i], outR[i]} {
			binary.LittleEndian.PutUint32(word[:], math.Float32bits(v))
			h.Write(word[:])
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	const want = "ec0d5b1eb1951260b09d79e99ef321ccbe06e5a83f081a48d8cd5df181c219ea"
	if got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}
