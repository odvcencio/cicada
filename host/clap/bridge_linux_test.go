//go:build !tinygo

package clap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/claphost"
)

// Set CICADA_TEST_WINDOWS_VST3 to a Windows build of testdata/vst3.c and
// CICADA_WINDOWS_WORKER to the matching worker to exercise WSL interop.
func TestWindowsMixedChain(t *testing.T) {
	proof := os.Getenv("CICADA_TEST_WINDOWS_VST3")
	if proof == "" {
		t.Skip("requires WSL and the Windows VST3 test module")
	}
	worker, _, _, effect, _ := compileStreamTestBinaries(t)
	dir := filepath.Join(t.TempDir(), "Keys 音")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "Windows synth.vst3")
	if err = os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("01", 16)
	info, err := claphost.Inspect(worker, path, id)
	if err != nil || len(info.Parameters) != 1 {
		t.Fatalf("inspect %+v: %v", info, err)
	}
	lane, err := claphost.ParseAutomation("17=hold@0:0.25,0.001:0.75")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	slot, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: path, PluginID: id})
	if err != nil {
		t.Fatal(err)
	}
	defer slot.Close()
	if _, err = slot.AddInsert(ctx, effect, claphost.PluginDescriptor{}, nil); err != nil {
		t.Fatal(err)
	}
	if err = slot.SetAutomation(lane); err != nil {
		t.Fatal(err)
	}
	out := make([]float32, 96)
	pos := Transport{Tempo: 120, Numerator: 4, Denominator: 4, Playing: true}
	notes := []Event{{Kind: EventMIDI, ID: 7, FrameOffset: 3, MIDI: [3]byte{0x90, 60, 127}}}
	if err = slot.RenderAt(pos, notes, nil, nil, out, make([]float32, len(out))); err != nil {
		t.Fatal(err)
	}
	// The Linux effect delays the Windows instrument by 32 samples.
	if out[34] != 0 || out[35] != .25 || out[55] != .25 || out[56] != .75 {
		t.Fatalf("mixed output %v", out)
	}
	t.Logf("Windows VST3 through native CLAP: note at frame 35 and gain at frame 56 after 32 frames of latency")
	score := filepath.Join(dir, "main.cicada")
	if err = os.WriteFile(score, []byte("cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	fx := claphost.Insert{PluginPath: effect}
	opts := claphost.FreezeOptions{ScorePath: score, Track: "bass", PluginPath: path, WorkerPath: worker, Inserts: []claphost.Insert{fx}, Automation: []claphost.AutomationLane{lane}}
	frozen, err := claphost.FreezeInstrument(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.StatePath = frozen.State
	again, err := claphost.FreezeInstrument(ctx, opts)
	if err != nil || again.WAVSHA256 != frozen.WAVSHA256 || frozen.State == "" || frozen.Plugin != path {
		t.Fatalf("mixed recall %+v %v", again, err)
	}
	t.Logf("mixed freeze retained the Linux path and recalled %d frames, SHA-256 %s", again.Frames, again.WAVSHA256)
	opts = claphost.FreezeOptions{ScorePath: score, Track: "bass", WorkerPath: worker, PluginPath: effect, Inserts: []claphost.Insert{{PluginPath: path, PluginID: strings.Repeat("02", 16), Automation: opts.Automation}}}
	if _, err = claphost.FreezeEffect(ctx, opts); err != nil {
		t.Fatalf("Windows insert: %v", err)
	}
}
