//go:build !tinygo

package clap

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/internal/plugintest"
)

func TestVST3Bundle(t *testing.T) {
	// A cross-compiled Windows test binary can run without a Windows compiler.
	prebuilt := os.Getenv("CICADA_TEST_PLUGIN_FIXTURES")
	cc, err := exec.LookPath("cc")
	if prebuilt == "" && err != nil {
		t.Skip("no C compiler")
	}
	dir := t.TempDir()
	root := ""
	if prebuilt == "" {
		root = repoRoot(t)
	}
	worker := filepath.Join(dir, plugintest.WorkerName())
	source := filepath.Join(root, "tools", "clap-freeze")
	compile := func(name, out string, args ...string) {
		t.Helper()
		if prebuilt != "" {
			data, err := os.ReadFile(filepath.Join(prebuilt, name))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(out, data, 0755); err != nil {
				t.Fatal(err)
			}
			return
		}
		flags := []string{"-std=c11", "-O2", "-Wall", "-Wextra", "-I" + clapIncludeDir(t, root), "-o", out}
		if output, err := exec.Command(cc, append(flags, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", out, err, output)
		}
	}
	compile(plugintest.WorkerName(), worker, plugintest.WorkerArgs(root)...)
	search := filepath.Join(dir, ".vst3")
	bundle := filepath.Join(search, "Cicada Proof.vst3")
	var binary string
	switch runtime.GOOS {
	case "darwin":
		binary = filepath.Join(bundle, "Contents", "MacOS", "Proof Processor")
	case "windows":
		arch := map[string]string{"amd64": "x86_64", "arm64": "arm64", "386": "x86"}[runtime.GOARCH]
		binary = filepath.Join(bundle, "Contents", arch+"-win", "Cicada Proof.vst3")
	case "linux":
		machine, err := exec.Command("uname", "-m").Output()
		if err != nil {
			t.Fatal(err)
		}
		binary = filepath.Join(bundle, "Contents", strings.TrimSpace(string(machine))+"-linux", "Cicada Proof.so")
	default:
		t.Skip("no native worker")
	}
	if err := os.MkdirAll(filepath.Dir(binary), 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		info := []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Proof Processor</string>
<key>CFBundleIdentifier</key><string>dev.cicada.proof</string>
<key>CFBundlePackageType</key><string>BNDL</string></dict></plist>`)
		if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), info, 0644); err != nil {
			t.Fatal(err)
		}
	}
	compile("Proof.vst3", binary, "-fPIC", "-shared", filepath.Join(source, "testdata", "vst3.c"))
	t.Setenv("VST3_PATH", search)
	if err := os.WriteFile(filepath.Join(filepath.Dir(binary), "helper.so"), []byte("ignored"), 0644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(search, "Wrong.vst3")
	if err := os.MkdirAll(filepath.Join(bad, "Contents", "x86_64-win"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := claphost.ResolvePluginPath(bad); err == nil {
		t.Fatal("accepted an incompatible bundle")
	}
	found, err := claphost.DiscoverInDirs(search, dir)
	if err != nil || len(found) != 1 || found[0].Path != binary || found[0].Format != "vst3" || found[0].Bundle != bundle {
		t.Fatalf("catalog: %+v, %v", found, err)
	}
	if !strings.Contains(strings.Join(claphost.DefaultSearchDirs(), "\n"), search) {
		t.Fatal("default search missed VST3_PATH")
	}
	inspect, err := claphost.Inspect(worker, bundle, "")
	if err != nil || inspect.Format != "vst3" || inspect.PluginSHA256 != found[0].SHA256 || len(inspect.Plugins) != 2 {
		t.Fatalf("inspect: %+v, %v", inspect, err)
	}
	if len(inspect.Plugins[0].Parameters) != 0 || len(inspect.Plugins[1].Parameters) != 0 {
		t.Fatal("multi-class discovery eagerly loaded parameters")
	}
	inspect, err = claphost.Inspect(worker, binary, inspect.Plugins[1].ID)
	if err != nil || len(inspect.Parameters) != 1 {
		t.Fatalf("inspect effect: %+v, %v", inspect, err)
	}
	synth, fx := inspect.Plugins[0], inspect.Plugins[1]
	if synth.ID != strings.Repeat("01", 16) || fx.ID != strings.Repeat("02", 16) ||
		synth.Features[0] != "instrument" || fx.Features[0] != "audio-effect" ||
		len(fx.Parameters) != 1 || fx.Parameters[0].ID != 17 || fx.Parameters[0].Display != "−6" ||
		fx.Parameters[0].Value != .5 || !fx.Parameters[0].Automatable {
		t.Fatalf("descriptors: %+v", inspect.Plugins)
	}
	if _, err := claphost.Inspect(worker, bundle, "unknown"); err == nil {
		t.Fatal("accepted unknown class ID")
	}
	open := func(t *testing.T, id string) *Slot {
		t.Helper()
		slot, err := OpenSlot(context.Background(), SlotConfig{WorkerPath: worker, PluginPath: bundle, PluginID: id})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { slot.Close() })
		return slot
	}
	t.Run("live sample offsets and state", func(t *testing.T) {
		slot := open(t, synth.ID)
		info := slot.Info()
		if !info.HasNoteIn || info.HasAudioIn || !info.HasState || info.PluginSHA256 != found[0].SHA256 {
			t.Fatalf("live capabilities: %+v", info)
		}
		left, right := make([]float32, 16), make([]float32, 16)
		if err := slot.SetParam(17, 2); err == nil || slot.State() != StateReady {
			t.Fatal("a bad parameter must fail without losing the slot")
		}
		events := []Event{
			{Kind: EventMIDI, FrameOffset: 2, ID: 73, MIDI: [3]byte{0x90, 60, 127}},
			{Kind: EventParam, FrameOffset: 4, ID: 17, Value: .25},
			{Kind: EventParam, FrameOffset: 8, ID: 17, Value: .75},
			{Kind: EventMIDI, FrameOffset: 12, ID: 73, MIDI: [3]byte{0x80, 60, 0}},
		}
		if err := slot.Render(events, nil, nil, left, right); err != nil {
			t.Fatal(err)
		}
		for i, want := range []float32{0, 0, .5, .5, .25, .25, .25, .25, .75, .75, .75, .75, 0, 0, 0, 0} {
			if left[i] != want || right[i] != want {
				t.Fatalf("sample %d: L=%g R=%g want %g", i, left[i], right[i], want)
			}
		}
		state, err := slot.SaveState()
		if err != nil || len(state) == 0 {
			t.Fatalf("save state: %v", err)
		}
		other := open(t, fx.ID)
		if err := other.LoadState(state); err == nil {
			t.Fatal("accepted state from a different class")
		}
		if err := other.SetParam(17, .25); err != nil {
			t.Fatal(err)
		}
		if err := other.Render(nil, []float32{1, .5}, []float32{-.5, -1}, left[:2], right[:2]); err != nil {
			t.Fatal(err)
		}
		if left[0] != .25 || right[0] != -.125 || left[1] != .125 || right[1] != -.25 {
			t.Fatalf("stereo effect: %v / %v", left[:2], right[:2])
		}
		again := open(t, synth.ID)
		if err := again.LoadState(state[:len(state)-1]); err == nil {
			t.Fatal("accepted truncated state")
		}
		if err := again.LoadState(state); err != nil {
			t.Fatal(err)
		}
		params, err := again.GetParams()
		if err != nil || len(params) != 1 || params[0].Value != .75 {
			t.Fatalf("state recall: %+v %v", params, err)
		}
	})

	t.Run("transport across a tempo step and a live loop", func(t *testing.T) {
		trace := filepath.Join(dir, "clock.txt")
		t.Setenv("CICADA_TEST_CLOCK_TRACE", trace)
		check := filepath.Join(dir, "check.clap")
		compile("check.clap", check, "-shared", "-fPIC", filepath.Join(source, "testdata", "effect.c"), "-lm")
		score := filepath.Join(dir, "clock.cicada")
		if err := os.WriteFile(score, []byte(`cicada 2
tempo 120
meter 3/4
track bass fm_bass {}
pattern riff { step = 1/4 c2 e2 g2 }
scene a { bass = riff }
scene b { bass = riff tempo = 90 }
song { a b }
`), 0600); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_, err := claphost.FreezeInstrument(ctx, claphost.FreezeOptions{ScorePath: score, Track: "bass", WorkerPath: worker, PluginPath: bundle, PluginID: synth.ID, Inserts: []claphost.Insert{{PluginPath: check}}})
		if err != nil {
			t.Fatal(err)
		}
		slot, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: bundle, PluginID: synth.ID, Async: true})
		if err != nil {
			t.Fatal(err)
		}
		defer slot.Close()
		if _, err := slot.AddInsert(ctx, check, claphost.PluginDescriptor{}, nil); err != nil {
			t.Fatal(err)
		}
		pos := Transport{Tempo: 90, Beat: 3.5, Bar: 1, BarStart: 3, Numerator: 3, Denominator: 4, Frame: 88000, Playing: true, LoopStart: 3.5, LoopEnd: 5, LoopStartFrame: 88000, LoopEndFrame: 136000}
		if err := slot.RenderAt(pos, nil, nil, nil, make([]float32, 64), make([]float32, 64)); err != nil {
			t.Fatal(err)
		}
		if !slot.Pipeline().WaitIdle(2 * time.Second) {
			t.Fatal("no live response")
		}
		buf, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"vst3", "clap"} {
			for _, marker := range []string{
				"0 0.00000 0.00000 120.000 3/4 0.000 0.000 0",
				"72000 3.00000 3.00000 90.000 3/4 0.000 0.000 0",
				"72512 3.01600 3.00000 90.000 3/4 0.000 0.000 0",
				"88000 3.50000 3.00000 90.000 3/4 3.500 5.000 1",
			} {
				if !strings.Contains(strings.ReplaceAll(string(buf), "\r\n", "\n"), format+" "+marker+"\n") {
					t.Errorf("missing %s %s", format, marker)
				} else {
					t.Log(format, marker)
				}
			}
		}
	})

	t.Run("VST3 parameter queues follow automation at exact offsets", func(t *testing.T) {
		s := open(t, synth.ID)
		lane, err := claphost.ParseAutomation("17=hold@0:0.2,0.001:0.8,1:0.1")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetAutomation(lane); err != nil {
			t.Fatal(err)
		}
		left, right := make([]float32, 80), make([]float32, 80)
		pos := Transport{Tempo: 120, Numerator: 4, Denominator: 4, Playing: true}
		events := []Event{{Kind: EventMIDI, ID: 7, FrameOffset: 3, MIDI: [3]byte{0x90, 60, 127}},
			{Kind: EventMIDI, ID: 7, FrameOffset: 70, MIDI: [3]byte{0x80, 60, 0}}}
		if err := s.RenderAt(pos, events, nil, nil, left, right); err != nil {
			t.Fatal(err)
		}
		for frame, v := range left {
			var want float32
			switch {
			case frame >= 3 && frame < 24:
				want = .2
			case frame >= 24 && frame < 70:
				want = .8
			}
			if v != want || right[frame] != want {
				t.Fatalf("frame %d = %g, want %g", frame, v, want)
			}
		}
		t.Log("VST3 note starts at sample 3, gain changes at sample 24, and note ends at sample 70")
	})

	t.Run("freeze and restore", func(t *testing.T) {
		score := filepath.Join(dir, "main.cicada")
		original := []byte("cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n")
		if err := os.WriteFile(score, original, 0644); err != nil {
			t.Fatal(err)
		}
		opts := claphost.FreezeOptions{
			ScorePath: score, Track: "bass", WorkerPath: worker, PluginPath: bundle,
			Tail: 50 * time.Millisecond, Write: true, Params: []claphost.ParamOverride{{ID: "Gain", Value: .25}},
		}
		res, err := claphost.FreezeInstrument(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if res.Format != "vst3" || res.PluginID != synth.ID || res.NoteDialect != "vst3" ||
			!strings.HasSuffix(res.State, ".vst3-state") || !strings.HasSuffix(res.MetadataFile, ".vst3-freeze.json") ||
			res.PluginSHA256 != found[0].SHA256 || !res.ScoreWritten {
			t.Fatalf("freeze provenance: %+v", res)
		}
		if _, err := claphost.Unfreeze(claphost.UnfreezeOptions{ScorePath: score, Track: "bass", Write: true}); err != nil {
			t.Fatal(err)
		}
		restored, err := os.ReadFile(score)
		if err != nil || !bytes.Equal(restored, original) {
			t.Fatalf("unfreeze: %s %v", restored, err)
		}
		opts.Write, opts.StatePath, opts.Params = false, res.State, nil
		recalled, err := claphost.FreezeInstrument(context.Background(), opts)
		if err != nil || recalled.WAVSHA256 != res.WAVSHA256 {
			t.Fatalf("instrument state recall: %+v %v", recalled, err)
		}
		t.Logf("recalled %d frames, SHA-256 %s", recalled.Frames, recalled.WAVSHA256)
		if _, err := claphost.FreezeEffect(context.Background(), opts); err == nil {
			t.Fatal("effect accepted instrument state")
		}
		opts.StatePath = ""
		effect, err := claphost.FreezeEffect(context.Background(), opts)
		if err != nil || effect.PluginID != fx.ID || effect.WAVSHA256 == res.WAVSHA256 || effect.ScoreWritten {
			t.Fatalf("effect preview: %+v %v", effect, err)
		}
	})
}
