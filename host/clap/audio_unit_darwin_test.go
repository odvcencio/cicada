//go:build !tinygo

package clap

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

func TestAppleAudioUnit(t *testing.T) {
	const bundle = "/System/Library/Components/CoreAudio.component"
	const delay = "aufx.dely.appl"
	const piano = "aumu.dls .appl"
	if _, err := os.Stat(bundle); os.IsNotExist(err) {
		t.Skip("macOS CoreAudio bundle is unavailable")
	}
	worker, _, _, _, _ := compileStreamTestBinaries(t)
	found, err := claphost.DiscoverInDirs(bundle)
	if err != nil || len(found) != 1 || found[0].Format != "au" || found[0].Bundle != bundle {
		t.Fatalf("catalog: %+v %v", found, err)
	}
	list, err := claphost.Inspect(worker, bundle, "")
	if err != nil || list.Format != "au" || list.PluginSHA256 != found[0].SHA256 || len(list.Plugins) < 2 || len(list.Parameters) != 0 {
		t.Fatalf("inspect: %+v %v", list, err)
	}
	t.Logf("CoreAudio.component: %d audio classes, binary SHA-256 %s", len(list.Plugins), list.PluginSHA256)
	desc, err := claphost.Inspect(worker, list.Plugin, delay)
	if err != nil || len(desc.Parameters) < 3 || !desc.Parameters[0].Automatable {
		t.Fatalf("AUDelay controls: %+v %v", desc, err)
	}
	t.Logf("AUDelay: %d controls, %s range %g to %g", len(desc.Parameters), desc.Parameters[0].Name, desc.Parameters[0].Min, desc.Parameters[0].Max)
	ctx := context.Background()
	t.Run("live stereo and state", func(t *testing.T) {
		open := func() *Slot {
			s, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: bundle, PluginID: delay})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			return s
		}
		s := open()
		if !s.Info().HasAudioIn || s.Info().HasNoteIn || !s.Info().HasState {
			t.Fatalf("capabilities: %+v", s.Info())
		}
		for id, v := range []float64{100, .01, 0} {
			if err := s.SetParam(uint32(id), v); err != nil {
				t.Fatal(err)
			}
		}
		state, err := s.SaveState()
		if err != nil || len(state) < 27 {
			t.Fatalf("save %d bytes: %v", len(state), err)
		}
		again := open()
		if err := again.LoadState(state[:len(state)-1]); err == nil {
			t.Fatal("accepted truncated state")
		}
		if err := again.LoadState(state); err != nil {
			t.Fatal(err)
		}
		values, err := again.GetParams()
		if err != nil || len(values) < 3 || math.Abs(values[1].Value-.01) > 1e-5 {
			t.Fatalf("recall %+v %v", values, err)
		}
		left, right := make([]float32, 512), make([]float32, 512)
		inL, inR := make([]float32, 512), make([]float32, 512)
		pos := Transport{Tempo: 120, Numerator: 4, Denominator: 4, Playing: true}
		render := func() {
			if err := again.RenderAt(pos, nil, inL, inR, left, right); err != nil {
				t.Fatal(err)
			}
			pos.Frame += 512
			pos.Beat = float64(pos.Frame) / 24000
		}
		// Let the delay's own interpolation settle before the impulse.
		for i := 0; i < 110; i++ {
			render()
		}
		inL[0], inR[0] = .5, -.25
		render()
		peak := 0
		for i, x := range left {
			if math.Abs(float64(x)) > math.Abs(float64(left[peak])) {
				peak = i
			}
		}
		t.Logf("restored %d state bytes, 10 ms wet delay peak at sample %d, L/R %.5f %.5f", len(state), peak, left[peak], right[peak])
		if peak < 478 || peak > 484 || left[peak] < .01 || right[peak] >= 0 {
			t.Fatal("expected a stereo return about 480 samples later")
		}
	})
	t.Run("offline automation", func(t *testing.T) {
		score := filepath.Join(t.TempDir(), "main.cicada")
		if err := os.WriteFile(score, []byte("cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"), 0644); err != nil {
			t.Fatal(err)
		}
		opts := claphost.FreezeOptions{ScorePath: score, Track: "bass", WorkerPath: worker, PluginPath: bundle, PluginID: delay, Tail: 100 * time.Millisecond,
			Params: []claphost.ParamOverride{{ID: "0", Value: 0}, {ID: "1", Value: .08}, {ID: "2", Value: 0}}}
		dry, err := claphost.FreezeEffect(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		lane, err := claphost.ParseAutomation("0=hold@0:0,1:100")
		if err != nil {
			t.Fatal(err)
		}
		opts.Automation = []claphost.AutomationLane{lane}
		wet, err := claphost.FreezeEffect(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		if wet.Format != "au" || !strings.HasSuffix(wet.State, ".au-state") || wet.WAVSHA256 == dry.WAVSHA256 || wet.Frames != dry.Frames {
			t.Fatalf("unexpected AU freeze: %+v", wet)
		}
		t.Logf("dry %s automated %s (%d frames)", dry.WAVSHA256, wet.WAVSHA256, wet.Frames)
		opts.StatePath = wet.State
		opts.PluginID = "aufx.lpas.appl"
		opts.Automation, opts.Params = nil, nil
		if _, err = claphost.FreezeEffect(ctx, opts); err == nil {
			t.Fatal("accepted delay state in filter")
		}
	})
	t.Run("instrument and insert", func(t *testing.T) {
		score := filepath.Join(t.TempDir(), "main.cicada")
		if err := os.WriteFile(score, []byte("cicada 2\ntempo 120\ntrack keys fm_bass {}\npattern riff { c4 e4 g4 . }\nscene main { keys = riff }\nsong { main }\n"), 0644); err != nil {
			t.Fatal(err)
		}
		res, err := claphost.FreezeInstrument(ctx, claphost.FreezeOptions{ScorePath: score, Track: "keys", WorkerPath: worker, PluginPath: bundle, PluginID: piano, Tail: 200 * time.Millisecond,
			Inserts: []claphost.Insert{{PluginPath: bundle, PluginID: delay, Params: []claphost.ParamOverride{{ID: "1", Value: .125}}}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Inserts) != 1 || res.Inserts[0].Format != "au" || res.NoteDialect != "au" {
			t.Fatalf("instrument metadata: %+v", res)
		}
		data, err := os.ReadFile(res.WAV)
		if err != nil {
			t.Fatal(err)
		}
		var peak float64
		for i := 44; i+4 <= len(data); i += 4 {
			peak = max(peak, math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))))
		}
		if !(peak > 1e-5 && peak < 2) {
			t.Fatalf("invalid piano peak %g", peak)
		}
		t.Logf("Apple DLS synth through AUDelay: %d frames, peak %.5f, SHA-256 %s", res.Frames, peak, res.WAVSHA256)
	})
}
