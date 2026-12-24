//go:build !tinygo

package liveplay

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/internal/plugintest"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
)

func compileLiveplayCLAPFixtures(t *testing.T) (workerPath, instrumentCLAP, effectCLAP, crashCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	inc := strings.TrimSpace(os.Getenv("CLAP_INCLUDE"))
	if inc == "" {
		inc = filepath.Join(root, "tools", "clap-freeze", "include")
	}
	if _, err := os.Stat(filepath.Join(inc, "clap", "clap.h")); err != nil {
		t.Skip("CLAP headers not found")
	}
	binDir := t.TempDir()
	compile := func(out string, args ...string) string {
		t.Helper()
		full := append([]string{"-std=c11", "-O2", "-Wall", "-Wextra", "-I" + inc}, args...)
		full = append(full, "-o", out)
		cmd := exec.Command(cc, full...)
		if outBytes, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", out, err, outBytes)
		}
		return out
	}
	workerPath = compile(filepath.Join(binDir, plugintest.WorkerName()), plugintest.WorkerArgs(root)...)
	instrumentCLAP = compile(filepath.Join(binDir, "instrument.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")

	crashSrc := filepath.Join(binDir, "crash.c")
	crashCode := `#include <clap/clap.h>
#include <stdlib.h>
#include <string.h>
typedef struct { clap_plugin_t plugin; int blocks; } crash_fx;
static const char *features[] = {CLAP_PLUGIN_FEATURE_AUDIO_EFFECT, CLAP_PLUGIN_FEATURE_STEREO, NULL};
static const clap_plugin_descriptor_t descriptor = {
    .clap_version = CLAP_VERSION_INIT, .id = "dev.cicada.crash-liveplay", .name = "Crash", .vendor = "Cicada", .version = "1", .features = features,
};
static bool CLAP_ABI yes(const clap_plugin_t *p) { (void)p; return true; }
static void CLAP_ABI noop(const clap_plugin_t *p) { (void)p; }
static void CLAP_ABI destroy(const clap_plugin_t *p) { free(p->plugin_data); }
static bool CLAP_ABI activate(const clap_plugin_t *p, double r, uint32_t min, uint32_t max) { (void)p; (void)r; (void)min; (void)max; return true; }
static clap_process_status CLAP_ABI process(const clap_plugin_t *p, const clap_process_t *b) {
    crash_fx *fx = p->plugin_data;
    if (++fx->blocks >= 2) abort();
    for (uint32_t i = 0; i < b->frames_count; ++i) {
        b->audio_outputs[0].data32[0][i] = b->audio_inputs[0].data32[0][i];
        b->audio_outputs[0].data32[1][i] = b->audio_inputs[0].data32[1][i];
    }
    return CLAP_PROCESS_CONTINUE;
}
static uint32_t CLAP_ABI audio_count(const clap_plugin_t *p, bool in) { (void)p; (void)in; return 1; }
static bool CLAP_ABI audio_get(const clap_plugin_t *p, uint32_t i, bool in, clap_audio_port_info_t *info) {
    (void)p; (void)in; if (i) return false; info->channel_count = 2; info->flags = CLAP_AUDIO_PORT_IS_MAIN; return true;
}
static const void *CLAP_ABI extension(const clap_plugin_t *p, const char *id) {
    (void)p; static const clap_plugin_audio_ports_t audio = {.count = audio_count, .get = audio_get};
    return strcmp(id, CLAP_EXT_AUDIO_PORTS) == 0 ? &audio : NULL;
}
static uint32_t CLAP_ABI count(const clap_plugin_factory_t *f) { (void)f; return 1; }
static const clap_plugin_descriptor_t *CLAP_ABI describe(const clap_plugin_factory_t *f, uint32_t i) { (void)f; return i == 0 ? &descriptor : NULL; }
static const clap_plugin_t *CLAP_ABI create(const clap_plugin_factory_t *f, const clap_host_t *h, const char *id) {
    (void)f; (void)h; if (strcmp(id, descriptor.id) != 0) return NULL;
    crash_fx *fx = calloc(1, sizeof(*fx));
    fx->plugin = (clap_plugin_t){ .desc = &descriptor, .plugin_data = fx, .init = yes, .destroy = destroy, .activate = activate,
        .deactivate = noop, .start_processing = yes, .stop_processing = noop, .reset = noop, .process = process, .get_extension = extension, .on_main_thread = noop };
    return &fx->plugin;
}
static bool CLAP_ABI init(const char *path) { (void)path; return true; }
static void CLAP_ABI deinit(void) {}
static const void *CLAP_ABI factory(const char *id) { static const clap_plugin_factory_t f = {.get_plugin_count = count, .get_plugin_descriptor = describe, .create_plugin = create}; return strcmp(id, CLAP_PLUGIN_FACTORY_ID) == 0 ? &f : NULL; }
CLAP_EXPORT const clap_plugin_entry_t clap_entry = {.clap_version = CLAP_VERSION_INIT, .init = init, .deinit = deinit, .get_factory = factory};
`
	if err := os.WriteFile(crashSrc, []byte(crashCode), 0644); err != nil {
		t.Fatal(err)
	}
	crashCLAP = compile(filepath.Join(binDir, "crash.clap"), "-shared", "-fPIC", crashSrc)
	return workerPath, instrumentCLAP, effectCLAP, crashCLAP
}

func readPeakPCM(t *testing.T, p *Player, frames int) float64 {
	t.Helper()
	buf := make([]byte, frames*8)
	n, err := p.Read(buf)
	if err != nil || n != len(buf) {
		t.Fatalf("Player.Read: n=%d/%d err=%v", n, len(buf), err)
	}
	peak := 0.0
	for i := 0; i < frames; i++ {
		l := math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[i*8:]))))
		r := math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[i*8+4:]))))
		if l > peak {
			peak = l
		}
		if r > peak {
			peak = r
		}
	}
	return peak
}

func newLiveClapTestEntry() *clapSlotEntry {
	e := &clapSlotEntry{track: "keys", mode: CLAPModeInstrument}
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
	e.active = make(map[clapNoteKey]*clapActiveNote, 128)
	e.activeSlab = make([]clapActiveNote, 128)
	e.activeFree = make([]*clapActiveNote, 0, 128)
	e.pendingScratch = make([]clapPendingNote, 0, 64)
	return e
}

func TestCLAPBridgeFrameOffsetPreservedEnqueueToDrain(t *testing.T) {
	e := newLiveClapTestEntry()
	if !e.queueNoteAt(60, 100, true, 61, 17) {
		t.Fatal("note-on rejected")
	}
	if !e.queueMIDIAt(23, 61, [3]byte{0xB0, 7, 100}) {
		t.Fatal("expression event rejected")
	}
	got := e.drainNotes(nil)
	if len(got) != 2 {
		t.Fatalf("drained %v, want attack+expression", got)
	}
	if got[0].MIDI[0] != 0x90 || got[0].FrameOffset != 17 {
		t.Fatalf("attack = %+v, want 0x90 at offset 17", got[0])
	}
	if got[1].MIDI[0] != 0xB0 || got[1].FrameOffset != 23 {
		t.Fatalf("expression = %+v, want CC at offset 23", got[1])
	}
	if !e.queueNoteAt(60, 0, false, 61, 42) {
		t.Fatal("note-off rejected")
	}
	got = e.drainNotes(nil)
	if len(got) != 1 || got[0].MIDI[0] != 0x80 || got[0].FrameOffset != 42 {
		t.Fatalf("release = %v, want single 0x80 at offset 42", got)
	}
}

func TestCLAPBridgeRapidSameBlockShortHitDeliversBoth(t *testing.T) {
	e := newLiveClapTestEntry()
	// NoteOn -> NoteOff before any drain, at the same offset.
	if !e.queueNoteAt(60, 100, true, 61, 10) || !e.queueNoteAt(60, 0, false, 61, 10) {
		t.Fatal("short hit rejected")
	}
	// A release offset preceding its attack is bumped past it.
	if !e.queueNoteAt(62, 100, true, 63, 20) || !e.queueNoteAt(62, 0, false, 63, 5) {
		t.Fatal("short hit rejected")
	}
	got := e.drainNotes(nil)
	if len(got) != 4 {
		t.Fatalf("drained %v, want attack+release for both short hits (no erasure)", got)
	}
	if got[0].MIDI[0] != 0x90 || got[0].FrameOffset != 10 || got[1].MIDI[0] != 0x80 || got[1].FrameOffset != 11 {
		t.Fatalf("short hit = %+v then %+v, want 0x90@10 then 0x80@11", got[0], got[1])
	}
	if got[2].MIDI[0] != 0x90 || got[2].FrameOffset != 20 || got[3].MIDI[0] != 0x80 || got[3].FrameOffset != 21 {
		t.Fatalf("short hit = %+v then %+v, want 0x90@20 then 0x80@21", got[2], got[3])
	}
}

func TestCLAPBridgeContendedEnqueueUsesRingHandoff(t *testing.T) {
	e := newLiveClapTestEntry()
	e.noteMu.Lock()
	res := make(chan bool, 1)
	go func() { res <- e.queueNoteAt(64, 100, true, 65, 9) }()
	if !<-res {
		e.noteMu.Unlock()
		t.Fatal("contended note-on rejected instead of ring handoff")
	}
	e.noteMu.Unlock()
	got := e.drainNotes(nil)
	if len(got) != 1 || got[0].MIDI[0] != 0x90 || got[0].FrameOffset != 9 {
		t.Fatalf("ringMerged drain = %v, want 0x90@9", got)
	}
}

func TestCLAPBridgeSteadyStateZeroAlloc(t *testing.T) {
	e := newLiveClapTestEntry()
	dst := make([]clap.Event, 0, 8)
	cycle := func() {
		e.queueNoteAt(60, 100, true, 61, 3)
		e.queueMIDIAt(5, 61, [3]byte{0xB0, 7, 100})
		dst = e.drainNotes(dst[:0])
		e.queueNoteAt(60, 0, false, 61, 9)
		dst = e.drainNotes(dst[:0])
	}
	for i := 0; i < 4; i++ { // prime slab, free list, map buckets, scratch
		cycle()
	}
	if allocs := testing.AllocsPerRun(50, cycle); allocs != 0 {
		t.Fatalf("steady-state queue/drain allocated %v per run, want 0", allocs)
	}
}

func TestCLAPBridgeLiveEffectAndCrashIsolation(t *testing.T) {
	workerPath, _, effectCLAP, crashCLAP := compileLiveplayCLAPFixtures(t)

	p, err := New(meterScore(t, "clap-fx", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()

	// Dry peak before CLAP effect (~0.5 at -6 dB).
	dryPeak := readPeakPCM(t, p, blockFrames)
	if dryPeak < 0.4 || dryPeak > 0.6 {
		t.Fatalf("unexpected dry peak %g", dryPeak)
	}

	bridge := NewCLAPBridge()
	defer bridge.Close()

	fxSlot, err := clap.OpenSlot(context.Background(), clap.SlotConfig{
		WorkerPath: workerPath,
		PluginPath: effectCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fxSlot.SetParam(0, 2.0); err != nil {
		t.Fatal(err)
	}
	if err := bridge.Attach(CLAPSlotSpec{
		Track:      "bass",
		Mode:       CLAPModeEffect,
		Slot:       fxSlot,
		PluginPath: effectCLAP,
		PluginID:   fxSlot.Info().PluginID,
		PluginName: "Effect",
	}); err != nil {
		t.Fatal(err)
	}
	p.SetCLAPBridge(bridge)

	// Read two blocks (effect has 32-sample delay): peak doubles to ~1.0.
	_ = readPeakPCM(t, p, blockFrames)
	wetPeak := readPeakPCM(t, p, blockFrames)
	if wetPeak < 0.85 {
		t.Fatalf("expected boosted CLAP effect peak >= 0.85, got %g", wetPeak)
	}

	// Bypass restores dry peak cleanly.
	bridge.SetBypass("bass", true)
	bypassPeak := readPeakPCM(t, p, blockFrames)
	if math.Abs(bypassPeak-dryPeak) > 0.05 {
		t.Fatalf("expected bypassed peak ~%g, got %g", dryPeak, bypassPeak)
	}

	// Attach crashing effect and verify Player.Read survives the worker crash!
	crashSlot, err := clap.OpenSlot(context.Background(), clap.SlotConfig{
		WorkerPath: workerPath,
		PluginPath: crashCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := bridge.Attach(CLAPSlotSpec{
		Track:      "bass",
		Mode:       CLAPModeEffect,
		Slot:       crashSlot,
		PluginPath: crashCLAP,
		PluginID:   crashSlot.Info().PluginID,
		PluginName: "Crash",
	}); err != nil {
		t.Fatal(err)
	}
	_ = readPeakPCM(t, p, blockFrames)               // block 1 ok
	afterCrashPeak := readPeakPCM(t, p, blockFrames) // block 2 aborts worker; dry audio continues!
	if afterCrashPeak < 0.4 {
		t.Fatalf("expected dry audio to survive CLAP worker crash, got peak=%g", afterCrashPeak)
	}
	status := bridge.Status()["bass"]
	if status.State != "crashed" || status.CrashCount != 1 {
		t.Fatalf("expected crashed slot status, got %+v", status)
	}
}

func TestCLAPBridgeLiveInstrumentNotes(t *testing.T) {
	workerPath, instrumentCLAP, _, _ := compileLiveplayCLAPFixtures(t)

	// Silent graph track that hosts a live CLAP instrument.
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 4, BPMMilli: 120_000}
	program := graph.Program{}
	program.Nodes[0] = graph.Node{Op: graph.Constant, Value: 0}
	program.Len, program.Output = 1, 0
	cfg.Track[0].Kind, cfg.Track[0].Graph = engine.VoiceGraph, program
	eng, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{
		Engine:     eng,
		SampleRate: 48_000,
		BPMMilli:   120_000,
		Name:       "clap-inst",
		Tracks:     []TrackSlots{{ID: "keys"}},
	}, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()

	bridge := NewCLAPBridge()
	defer bridge.Close()
	instSlot, err := clap.OpenSlot(context.Background(), clap.SlotConfig{
		WorkerPath: workerPath,
		PluginPath: instrumentCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := bridge.Attach(CLAPSlotSpec{
		Track:      "keys",
		Mode:       CLAPModeInstrument,
		Slot:       instSlot,
		PluginPath: instrumentCLAP,
		PluginID:   instSlot.Info().PluginID,
		PluginName: "Instrument",
	}); err != nil {
		t.Fatal(err)
	}
	p.SetCLAPBridge(bridge)
	var visual Performance
	p.ObservePerformance(func(state Performance, _, _ []float32) { visual = state })

	if err := p.Note("keys", 60, 127, true); err != nil {
		t.Fatalf("Player.Note on CLAP instrument track: %v", err)
	}
	peak := readPeakPCM(t, p, blockFrames)
	if visual.Count != 1 || visual.Notes[0].Pitch != 60 || visual.Plugins != 1 {
		t.Fatal("missing hosted key", visual)
	}
	if math.Abs(peak-0.2) > 0.02 {
		t.Fatalf("expected CLAP instrument live note peak ~0.2, got %g", peak)
	}
	if err := p.Note("keys", 60, 0, false); err != nil {
		t.Fatalf("Player.Note off: %v", err)
	}
	_ = readPeakPCM(t, p, blockFrames)
	offPeak := readPeakPCM(t, p, blockFrames)
	if visual.Count != 0 {
		t.Fatal("stuck hosted key", visual)
	}
	if offPeak != 0 {
		t.Fatalf("expected silence after note off, got %g", offPeak)
	}
}
