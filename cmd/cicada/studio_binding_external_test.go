package main

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

// TestStudioBindingExternal is opt-in. Select a trusted effect and a continuous
// parameter that audibly changes a short tone, e.g. MVerb's Mix. Multi-class
// bundles can select a class with CICADA_TEST_BINDING_ID. To check a real
// class-ID collision, set CICADA_TEST_BINDING_SAME_ID to a second effect.
func TestStudioBindingExternal(t *testing.T) {
	plugin := os.Getenv("CICADA_TEST_BINDING_PLUGIN")
	if plugin == "" {
		t.Skip("set CICADA_TEST_BINDING_PLUGIN and CICADA_TEST_BINDING_PARAM to test an external effect")
	}
	name := os.Getenv("CICADA_TEST_BINDING_PARAM")
	if !filepath.IsAbs(plugin) || name == "" {
		t.Fatal("provide an absolute plugin path and parameter name")
	}
	makeBindingSong(t)
	var param claphost.ParameterInfo
	var key string
	if !t.Run("save", func(t *testing.T) {
		b := openBindingSession(t)
		b.preview("enable", map[string]any{"mode": "effect", "plugin": plugin, "id": os.Getenv("CICADA_TEST_BINDING_ID")})
		stage := soundStages(studioPluginsFor(b.s), "bass")[0]
		i := slices.IndexFunc(stage.Parameters, func(p claphost.ParameterInfo) bool { return strings.EqualFold(name, p.Name) })
		if i < 0 {
			t.Fatalf("no continuous control named %q on %s", name, stage.Name)
		}
		param = stage.Parameters[i]
		t.Logf("%s/%s %s (%s) %s #%d range %g..%g", runtime.GOOS, runtime.GOARCH, filepath.Base(plugin), stage.Name, name, param.ID, param.Min, param.Max)
		b.preview("save_preset", map[string]any{"preset": "External"})
		req := b.control("bind", 0, int(param.ID))
		req["from"], req["to"] = param.Min, param.Max
		b.call("studio_sound", req)
		key = b.saved("active", 1)[0].(map[string]any)["binding_id"].(string)
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		b := openBindingSession(t)
		saved := b.saved("offline", 1)[0].(map[string]any)
		if other := os.Getenv("CICADA_TEST_BINDING_SAME_ID"); other != "" {
			if !filepath.IsAbs(other) {
				t.Fatal("CICADA_TEST_BINDING_SAME_ID needs an absolute path")
			}
			b.preview("enable", map[string]any{"mode": "effect", "plugin": other})
			wrong := soundStages(studioPluginsFor(b.s), "bass")[0]
			if wrong.Name != saved["plugin_id"] || len(wrong.Bindings) != 0 {
				t.Fatal("expected another plugin with the same ID and no active bindings")
			}
			b.saved("device_changed", 1)
			restore := b.control("restore_binding", 0, int(param.ID))
			restore["binding_id"] = key
			if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(restore))); !failed || hasSoundBindings(wrong.slot) {
				t.Fatal("agent could restore to a different plugin with the same ID")
			}
			t.Logf("refused automatic and explicit recall on %s with matching ID %q", filepath.Base(other), wrong.Name)
			b.preview("disable", nil)
		}
		b.preview("load_preset", map[string]any{"preset": "External"})
		if b.saved("active", 1)[0].(map[string]any)["binding_id"] != key {
			t.Fatal("mapping identity changed")
		}
		stage := soundStages(studioPluginsFor(b.s), "bass")[0]
		b.call("studio_transport", map[string]any{"action": "play"})
		waitForBindingValue(t, stage.slot, param, .25)
		b.call("studio_transport", map[string]any{"action": "macro", "macro": "sway", "value": .75, "revision": b.call("studio_status", map[string]any{})["revision"]})
		waitForBindingValue(t, stage.slot, param, .75)
		b.call("studio_transport", map[string]any{"action": "stop"})
		b.call("studio_sound", b.control("unbind", 0, int(param.ID)))
		b.saved("", 0)
		b.preview("disable", nil)

		// Compare identical inputs in fresh workers so the live pipeline's dry
		// fallback and the first pass's delay history cannot affect the result.
		a := renderBindingTone(t, plugin, stage, .25)
		z := renderBindingTone(t, plugin, stage, .75)
		var energyA, energyZ, delta float64
		for i, v := range a {
			x, y := float64(v), float64(z[i])
			energyA += x * x
			energyZ += y * y
			delta += (x - y) * (x - y)
		}
		rms := func(sum float64) float64 { return math.Sqrt(sum / float64(len(a))) }
		t.Logf("%d stereo frames, RMS %.6f / %.6f, difference RMS %.6f", len(a)/2, rms(energyA), rms(energyZ), rms(delta))
		if !(energyA > 0 && energyZ > 0 && rms(delta) > 1e-6) || math.IsInf(energyA+energyZ, 0) {
			t.Fatal("silent, non-finite or unchanged plugin output")
		}
	})
}

func renderBindingTone(t *testing.T, plugin string, stage soundStage, x float32) []float32 {
	t.Helper()
	const frames = 512
	slot, err := clap.OpenSlot(t.Context(), clap.SlotConfig{PluginPath: plugin, PluginID: stage.Name, SampleRate: 48000, MaxFrames: frames, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	defer slot.Close()
	info := slot.Info()
	if deviceKey(info, info) != stage.device {
		t.Fatal("different effect opened for rendering")
	}
	if err := slot.BindMacros(stage.Bindings, stage.Parameters); err != nil {
		t.Fatal(err)
	}
	pos := clap.Transport{MacroNames: &[16]string{"sway"}, MacroValues: [16]float32{x}, Tempo: 120, Numerator: 4, Denominator: 4, Playing: true}
	var in, left, right [frames]float32
	const blocks = 64
	out := make([]float32, 0, blocks*frames*2)
	for block := 0; block < blocks; block++ {
		for i := range in {
			in[i] = 0
			if block < 24 {
				in[i] = float32(.1 * math.Sin(2*math.Pi*220*float64(block*frames+i)/48000))
			}
		}
		if err := slot.RenderAt(pos, nil, in[:], in[:], left[:], right[:]); err != nil {
			t.Fatal(err)
		}
		out = append(out, left[:]...)
		out = append(out, right[:]...)
		pos.Frame += frames
		pos.Beat = float64(pos.Frame) / 24000
	}
	return out
}

func waitForBindingValue(t *testing.T, slot *clap.Slot, param claphost.ParameterInfo, x float64) {
	t.Helper()
	want := param.Min + (param.Max-param.Min)*x
	for end := time.Now().Add(4 * time.Second); ; {
		values, err := slot.GetParams()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(values, func(p clap.ParamValue) bool { return p.ID == param.ID })
		if i < 0 {
			t.Fatal("parameter disappeared after recall")
		}
		got := values[i].Value
		if math.Abs(got-want) < (param.Max-param.Min)*1e-4 {
			t.Logf("macro %.2f -> %s %.6g", x, param.Name, got)
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s after recall = %g, want %g (worker error %v)", param.Name, got, want, slot.LastError())
		}
		time.Sleep(25 * time.Millisecond)
	}
}
