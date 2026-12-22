//go:build !tinygo

package clap

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/plugintest"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for cur := wd; ; {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatal("could not find go.mod")
		}
		cur = parent
	}
}

func clapIncludeDir(t *testing.T, root string) string {
	t.Helper()
	if env := strings.TrimSpace(os.Getenv("CLAP_INCLUDE")); env != "" {
		if _, err := os.Stat(filepath.Join(env, "clap", "clap.h")); err == nil {
			return env
		}
	}
	vendored := filepath.Join(root, "tools", "clap-freeze", "include")
	if _, err := os.Stat(filepath.Join(vendored, "clap", "clap.h")); err == nil {
		return vendored
	}
	t.Skip("CLAP headers not found; set CLAP_INCLUDE")
	return ""
}

func compileStreamTestBinaries(t *testing.T) (workerPath, instrumentCLAP, clapNotesCLAP, effectCLAP, crashCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	root := repoRoot(t)
	inc := clapIncludeDir(t, root)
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
	clapNotesCLAP = compile(filepath.Join(binDir, "instrument-notes.clap"),
		"-shared", "-fPIC", "-DTEST_CLAP_NOTES", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")

	crashSrc := filepath.Join(binDir, "crash.c")
	crashCode := `#include <clap/clap.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    clap_plugin_t plugin;
    int blocks;
} crash_fx;

static const char *features[] = {CLAP_PLUGIN_FEATURE_AUDIO_EFFECT, CLAP_PLUGIN_FEATURE_STEREO, NULL};
static const clap_plugin_descriptor_t descriptor = {
    .clap_version = CLAP_VERSION_INIT,
    .id = "dev.cicada.crash-proof",
    .name = "Cicada CLAP crash proof",
    .vendor = "Cicada",
    .version = "1",
    .features = features,
};

static bool CLAP_ABI yes(const clap_plugin_t *p) { (void)p; return true; }
static void CLAP_ABI noop(const clap_plugin_t *p) { (void)p; }
static void CLAP_ABI destroy(const clap_plugin_t *p) { free(p->plugin_data); }
static bool CLAP_ABI activate(const clap_plugin_t *p, double r, uint32_t min, uint32_t max) {
    (void)p; (void)r; (void)min; (void)max; return true;
}
static clap_process_status CLAP_ABI process(const clap_plugin_t *p, const clap_process_t *b) {
    crash_fx *fx = p->plugin_data;
    fx->blocks++;
    if (fx->blocks >= 2) {
        abort();
    }
    for (uint32_t i = 0; i < b->frames_count; ++i) {
        b->audio_outputs[0].data32[0][i] = b->audio_inputs[0].data32[0][i] * 0.5f;
        b->audio_outputs[0].data32[1][i] = b->audio_inputs[0].data32[1][i] * 0.5f;
    }
    return CLAP_PROCESS_CONTINUE;
}
static uint32_t CLAP_ABI audio_count(const clap_plugin_t *p, bool in) { (void)p; (void)in; return 1; }
static bool CLAP_ABI audio_get(const clap_plugin_t *p, uint32_t i, bool in, clap_audio_port_info_t *info) {
    (void)p; (void)in;
    if (i) return false;
    info->channel_count = 2;
    info->flags = CLAP_AUDIO_PORT_IS_MAIN;
    return true;
}
static const void *CLAP_ABI extension(const clap_plugin_t *p, const char *id) {
    (void)p;
    static const clap_plugin_audio_ports_t audio = {.count = audio_count, .get = audio_get};
    return strcmp(id, CLAP_EXT_AUDIO_PORTS) == 0 ? &audio : NULL;
}
static uint32_t CLAP_ABI count(const clap_plugin_factory_t *f) { (void)f; return 1; }
static const clap_plugin_descriptor_t *CLAP_ABI describe(const clap_plugin_factory_t *f, uint32_t i) {
    (void)f; return i == 0 ? &descriptor : NULL;
}
static const clap_plugin_t *CLAP_ABI create(const clap_plugin_factory_t *f, const clap_host_t *h, const char *id) {
    (void)f; (void)h;
    if (strcmp(id, descriptor.id) != 0) return NULL;
    crash_fx *fx = calloc(1, sizeof(*fx));
    fx->plugin = (clap_plugin_t){
        .desc = &descriptor, .plugin_data = fx, .init = yes, .destroy = destroy,
        .activate = activate, .deactivate = noop, .start_processing = yes,
        .stop_processing = noop, .reset = noop, .process = process,
        .get_extension = extension, .on_main_thread = noop,
    };
    return &fx->plugin;
}
static bool CLAP_ABI init(const char *path) { (void)path; return true; }
static void CLAP_ABI deinit(void) {}
static const void *CLAP_ABI factory(const char *id) {
    static const clap_plugin_factory_t f = {.get_plugin_count = count, .get_plugin_descriptor = describe, .create_plugin = create};
    return strcmp(id, CLAP_PLUGIN_FACTORY_ID) == 0 ? &f : NULL;
}
CLAP_EXPORT const clap_plugin_entry_t clap_entry = {.clap_version = CLAP_VERSION_INIT, .init = init, .deinit = deinit, .get_factory = factory};
`
	if err := os.WriteFile(crashSrc, []byte(crashCode), 0644); err != nil {
		t.Fatal(err)
	}
	crashCLAP = compile(filepath.Join(binDir, "crash.clap"), "-shared", "-fPIC", crashSrc)
	return workerPath, instrumentCLAP, clapNotesCLAP, effectCLAP, crashCLAP
}

func TestStreamInstrumentMIDI1AndCLAPNotes(t *testing.T) {
	workerPath, instrumentCLAP, clapNotesCLAP, _, _ := compileStreamTestBinaries(t)

	for _, tc := range []struct {
		name      string
		plugin    string
		clapNotes bool
	}{
		{name: "midi1", plugin: instrumentCLAP, clapNotes: false},
		{name: "clap-notes", plugin: clapNotesCLAP, clapNotes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slot, err := OpenSlot(context.Background(), SlotConfig{
				WorkerPath: workerPath,
				PluginPath: tc.plugin,
				SampleRate: 48000,
				MaxFrames:  512,
			})
			if err != nil {
				t.Fatalf("OpenSlot: %v", err)
			}
			defer slot.Close()

			info := slot.Info()
			if !info.HasNoteIn || info.CLAPNotes != tc.clapNotes || info.LatencyFrames != 64 {
				t.Fatalf("unexpected slot info: %+v", info)
			}

			// Render block with note-on at frame 0; instrument has 64-sample delay.
			outL := make([]float32, 256)
			outR := make([]float32, 256)
			events := []Event{{
				Kind:        EventMIDI,
				FrameOffset: 0,
				ID:          42,
				MIDI:        [3]byte{0x90, 60, 127},
			}}
			if err := slot.Render(events, nil, nil, outL, outR); err != nil {
				t.Fatalf("Render block 1: %v", err)
			}
			// First 64 samples are silent due to 64-sample delay; after 64 samples, non-zero (~0.2).
			for i := 0; i < 64; i++ {
				if outL[i] != 0 {
					t.Fatalf("expected silence before latency at sample %d, got %v", i, outL[i])
				}
			}
			if math.Abs(float64(outL[100])-0.2) > 0.01 || outL[100] != outR[100] {
				t.Fatalf("expected ~0.2 stereo duplicated output at sample 100, got L=%v R=%v", outL[100], outR[100])
			}

			// Release note and verify output drops back to 0 after delay.
			offEvents := []Event{{
				Kind:        EventMIDI,
				FrameOffset: 0,
				ID:          42,
				MIDI:        [3]byte{0x80, 60, 0},
			}}
			if err := slot.Render(offEvents, nil, nil, outL, outR); err != nil {
				t.Fatalf("Render block 2: %v", err)
			}
			if outL[200] != 0 || outR[200] != 0 {
				t.Fatalf("expected silence after note-off delay, got L=%v R=%v", outL[200], outR[200])
			}
		})
	}
}

func TestStreamEffectParamsAndStateRoundTrip(t *testing.T) {
	workerPath, _, _, effectCLAP, _ := compileStreamTestBinaries(t)

	slot1, err := OpenSlot(context.Background(), SlotConfig{
		WorkerPath: workerPath,
		PluginPath: effectCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatalf("OpenSlot 1: %v", err)
	}
	defer slot1.Close()

	info := slot1.Info()
	if !info.HasAudioIn || !info.HasParams || !info.HasState || info.LatencyFrames != 32 {
		t.Fatalf("unexpected effect slot info: %+v", info)
	}

	if err := slot1.SetParam(0, 2.5); err != nil {
		t.Fatalf("SetParam Gain: %v", err)
	}
	if err := slot1.SetParam(1, 0.5); err != nil {
		t.Fatalf("SetParam Drive: %v", err)
	}
	// Invalid param range must fail cleanly without crashing the worker.
	if err := slot1.SetParam(0, 99.0); err == nil {
		t.Fatal("expected error for out-of-range param")
	}
	if slot1.State() != StateReady {
		t.Fatalf("expected slot to stay ready after rejected param, got %v", slot1.State())
	}

	inL := make([]float32, 256)
	inR := make([]float32, 256)
	for i := range inL {
		inL[i] = 0.25
		inR[i] = -0.25
	}
	out1L := make([]float32, 256)
	out1R := make([]float32, 256)
	if err := slot1.Render(nil, inL, inR, out1L, out1R); err != nil {
		t.Fatalf("Render slot1: %v", err)
	}
	// Effect applies drive=0.5, gain=2.5, 32-sample delay: 0.25/(1+0.5*0.25)*2.5 = 0.5555...
	wantSample := float32((0.25 / (1.0 + 0.5*0.25)) * 2.5)
	if math.Abs(float64(out1L[100]-wantSample)) > 1e-4 {
		t.Fatalf("unexpected effect sample: got %v want %v", out1L[100], wantSample)
	}

	stateBlob, err := slot1.SaveState()
	if err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if len(stateBlob) == 0 {
		t.Fatal("expected non-empty state blob")
	}

	// Load state into a second persistent slot and verify identical params & audio.
	slot2, err := OpenSlot(context.Background(), SlotConfig{
		WorkerPath: workerPath,
		PluginPath: effectCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatalf("OpenSlot 2: %v", err)
	}
	defer slot2.Close()

	if err := slot2.LoadState(stateBlob); err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	params, err := slot2.GetParams()
	if err != nil || len(params) != 2 {
		t.Fatalf("GetParams: err=%v params=%+v", err, params)
	}
	if math.Abs(params[0].Value-2.5) > 1e-5 || math.Abs(params[1].Value-0.5) > 1e-5 {
		t.Fatalf("loaded param mismatch: %+v", params)
	}

	out2L := make([]float32, 256)
	out2R := make([]float32, 256)
	if err := slot2.Render(nil, inL, inR, out2L, out2R); err != nil {
		t.Fatalf("Render slot2: %v", err)
	}
	for i := range out1L {
		if out1L[i] != out2L[i] || out1R[i] != out2R[i] {
			t.Fatalf("sample %d mismatch after state load: (%v,%v) vs (%v,%v)", i, out1L[i], out1R[i], out2L[i], out2R[i])
		}
	}
}

func TestStreamWorkerCrashIsolationAndRestart(t *testing.T) {
	workerPath, _, _, effectCLAP, crashCLAP := compileStreamTestBinaries(t)

	// Open a healthy sibling slot to prove crash isolation across slots.
	healthy, err := OpenSlot(context.Background(), SlotConfig{
		WorkerPath: workerPath,
		PluginPath: effectCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatalf("OpenSlot healthy: %v", err)
	}
	defer healthy.Close()

	crasher, err := OpenSlot(context.Background(), SlotConfig{
		WorkerPath: workerPath,
		PluginPath: crashCLAP,
		SampleRate: 48000,
		MaxFrames:  512,
	})
	if err != nil {
		t.Fatalf("OpenSlot crasher: %v", err)
	}
	defer crasher.Close()

	oldPID := crasher.PID()
	if oldPID == 0 || oldPID == healthy.PID() {
		t.Fatalf("expected distinct worker PIDs: crasher=%d healthy=%d", oldPID, healthy.PID())
	}

	inL := make([]float32, 128)
	inR := make([]float32, 128)
	for i := range inL {
		inL[i] = 0.5
		inR[i] = 0.5
	}
	outL := make([]float32, 128)
	outR := make([]float32, 128)

	// Block 1 succeeds.
	if err := crasher.Render(nil, inL, inR, outL, outR); err != nil {
		t.Fatalf("block 1 failed unexpectedly: %v", err)
	}
	if outL[0] != 0.25 {
		t.Fatalf("unexpected block 1 output: %v", outL[0])
	}

	// Block 2 triggers abort() inside the plugin. Go must catch ErrWorkerCrashed cleanly.
	err = crasher.Render(nil, inL, inR, outL, outR)
	if !errors.Is(err, ErrWorkerCrashed) {
		t.Fatalf("expected ErrWorkerCrashed, got %v", err)
	}
	if crasher.State() != StateCrashed || crasher.CrashCount() != 1 {
		t.Fatalf("expected StateCrashed with count=1, got state=%v count=%d", crasher.State(), crasher.CrashCount())
	}

	// Healthy sibling slot is completely unaffected.
	if err := healthy.Render(nil, inL, inR, outL, outR); err != nil {
		t.Fatalf("healthy sibling failed after peer crash: %v", err)
	}

	// Restart crasher cleanly and verify it renders block 1 again on a new PID.
	if err := crasher.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if crasher.State() != StateReady || crasher.PID() == 0 || crasher.PID() == oldPID {
		t.Fatalf("expected fresh ready worker PID after restart (old=%d new=%d state=%v)", oldPID, crasher.PID(), crasher.State())
	}
	if err := crasher.Render(nil, inL, inR, outL, outR); err != nil {
		t.Fatalf("Render after restart failed: %v", err)
	}
	if outL[0] != 0.25 {
		t.Fatalf("unexpected output after restart: %v", outL[0])
	}
}
