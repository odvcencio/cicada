package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	webhost "m31labs.dev/cicada/host/web"
	"m31labs.dev/cicada/internal/audiobackend"
)

func TestStudioNativeCaptureCapabilityCannotBeBypassedBySavedSettings(t *testing.T) {
	inventory := studioAudioInventory{Supported: true, CaptureSupported: false, Host: "coreaudio", Devices: []studioAudioDeviceInfo{{ID: "headphones", Outputs: 2}, {ID: "mic", Inputs: 1}}}
	options := studioAudioOptions{OutputDevice: "headphones", InputDevice: "mic"}
	if err := validateStudioAudioDevices(inventory, options); err != nil {
		t.Fatalf("selected native playback was rejected: %v", err)
	}
	options.InputEnabled = true
	if err := validateStudioAudioDevices(inventory, options); err == nil || !strings.Contains(err.Error(), "recording input") {
		t.Fatalf("unsupported capture reached the driver: %v", err)
	}
	options.InputEnabled, options.OutputDevice = false, "disconnected"
	if err := validateStudioAudioDevices(inventory, options); err == nil || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("saved output silently changed to the default: %v", err)
	}
}

func TestStudioKernelImageCarriesSourceRevision(t *testing.T) {
	handler, path := studioTestHandler(t)
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, handler, "/api/kernel-image?rate=48000", nil)
	if response.Code != 200 || response.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("kernel image response: %d %s", response.Code, response.Body.String())
	}
	revision := studioRevision(source)
	if response.Header().Get("X-Cicada-Revision") != revision || response.Header().Get("ETag") != `"`+revision+`"` {
		t.Fatalf("kernel image revision headers: %v", response.Header())
	}
	if response.Header().Get("X-Cicada-Count-In-Bars") != "1" {
		t.Fatal("missing one-bar default")
	}
	if !strings.HasPrefix(response.Body.String(), "CIC1") {
		t.Fatal("kernel image does not have the CIC1 header")
	}
	badRate := studioCall(t, handler, "/api/kernel-image?rate=22050", nil)
	if badRate.Code != 400 {
		t.Fatalf("unsupported sample rate accepted: %d", badRate.Code)
	}
}

func TestStudioKernelImageCarriesScoreCountIn(t *testing.T) {
	path := studioTestPath(t, "cicada 2\n"+studioScore+"live { count_in = 0bars }\n")
	handler, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "&capture=1"} {
		response := studioCall(t, handler, "/api/kernel-image?rate=48000"+query, nil)
		if response.Code != 200 || response.Header().Get("X-Cicada-Count-In-Bars") != "0" {
			t.Fatalf("count-in header: %d %v", response.Code, response.Header())
		}
	}
}

func TestStudioServesEmbeddedWorkletAssets(t *testing.T) {
	handler, _ := studioTestHandler(t)
	processor := studioCall(t, handler, "/audio/cicada-processor.js", nil)
	if processor.Code != 200 || !strings.Contains(processor.Body.String(), "registerProcessor") {
		t.Fatalf("processor asset response: %d", processor.Code)
	}
	if len(webhost.Processor()) > 5120 {
		t.Fatalf("AudioWorklet processor is %d bytes, exceeds 5120", len(webhost.Processor()))
	}
	client := studioCall(t, handler, "/audio/cicada-client.js", nil)
	if client.Code != 200 || !strings.Contains(client.Body.String(), "cicadaBrowserAudio") {
		t.Fatalf("client asset response: %d", client.Code)
	}
}

func TestSelectStudioAudioSupportsBrowserMode(t *testing.T) {
	t.Setenv("CICADA_AUDIO", "")
	args, name, browser, err := selectStudioAudio([]string{"--audio", "browser", "song.cicada"})
	if err != nil || !browser || name != audiobackend.Null || len(args) != 1 || args[0] != "song.cicada" {
		t.Fatalf("flag browser = (%v, %q, %v, %v)", args, name, browser, err)
	}

	t.Setenv("CICADA_AUDIO", "browser")
	args, name, browser, err = selectStudioAudio([]string{"song.cicada"})
	if err != nil || !browser || name != audiobackend.Null || len(args) != 1 || args[0] != "song.cicada" {
		t.Fatalf("env browser = (%v, %q, %v, %v)", args, name, browser, err)
	}

	args, name, browser, err = selectStudioAudio([]string{"--audio=oto", "song.cicada"})
	if err != nil || browser || name != audiobackend.Oto || len(args) != 1 || args[0] != "song.cicada" {
		t.Fatalf("flag override = (%v, %q, %v, %v)", args, name, browser, err)
	}
}

func TestStudioBrowserAudioRoutesServeImageWASMAndStatus(t *testing.T) {
	path := studioTestPath(t, "cicada 2\n"+studioScore)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	s.browserAudio = true
	if err := s.transport.initializeAudio(audiobackend.Null); err != nil {
		t.Fatal(err)
	}
	handler := s.domainRoutes()

	// Unavailable WASM returns structured JSON 503 cleanly.
	t.Setenv("CICADA_KERNEL_WASM", filepath.Join(t.TempDir(), "missing-kernel.wasm"))
	missingWASM := studioCall(t, handler, "/_gosx/audio/cicada-kernel.wasm", nil)
	if missingWASM.Code != http.StatusServiceUnavailable || !strings.Contains(missingWASM.Body.String(), "wasm_unavailable") {
		t.Fatalf("missing wasm = %d %s", missingWASM.Code, missingWASM.Body.String())
	}

	// Present WASM serves both GET and HEAD with application/wasm.
	fakeWASM := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	wasmFile := filepath.Join(t.TempDir(), "cicada-kernel.wasm")
	if err := os.WriteFile(wasmFile, fakeWASM, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_KERNEL_WASM", wasmFile)
	gotWASM := studioCall(t, handler, "/_gosx/audio/cicada-kernel.wasm", nil)
	if gotWASM.Code != http.StatusOK || gotWASM.Header().Get("Content-Type") != "application/wasm" || !bytes.Equal(gotWASM.Body.Bytes(), fakeWASM) {
		t.Fatalf("GET wasm = %d %q %x", gotWASM.Code, gotWASM.Header().Get("Content-Type"), gotWASM.Body.Bytes())
	}
	headReq := httptest.NewRequest(http.MethodHead, "/_gosx/audio/cicada-kernel.wasm", nil)
	headReq.Host = "127.0.0.1"
	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("HEAD wasm = %d len=%d", headRec.Code, headRec.Body.Len())
	}

	// /api/audio/image serves portable CIC1 image with capability/tempo headers.
	imgResp := studioCall(t, handler, "/api/audio/image?rate=48000", nil)
	if imgResp.Code != http.StatusOK || !strings.HasPrefix(imgResp.Body.String(), "CIC1") {
		t.Fatalf("browser image = %d %s", imgResp.Code, imgResp.Body.String())
	}
	if imgResp.Header().Get("X-Cicada-Tempo-Milli") == "" || imgResp.Header().Get("X-Cicada-Kernel-Flavor") != "cicada-kernel.wasm" {
		t.Fatalf("browser image headers = %v", imgResp.Header())
	}
	imageSum := sha256.Sum256(imgResp.Body.Bytes())
	if imgResp.Header().Get("X-Cicada-Image-ID") != hex.EncodeToString(imageSum[:]) || imgResp.Header().Get("X-Cicada-Source-Revision") == "" {
		t.Fatalf("browser image identity headers = %v", imgResp.Header())
	}
	if badRate := studioCall(t, handler, "/api/audio/image?rate=22050", nil); badRate.Code != http.StatusBadRequest {
		t.Fatalf("invalid rate = %d, want 400", badRate.Code)
	}

	// /api/audio/config reflects browser AudioWorklet backend and rejects desktop-only input.
	cfgResp := studioCall(t, handler, "/api/audio/config", nil)
	if cfgResp.Code != http.StatusOK {
		t.Fatalf("audio config = %d %s", cfgResp.Code, cfgResp.Body.String())
	}
	var cfg struct {
		Inventory struct {
			BackendName      string `json:"backendName"`
			CaptureSupported bool   `json:"captureSupported"`
		} `json:"inventory"`
		Runtime struct {
			BackendName string `json:"backendName"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(cfgResp.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Inventory.BackendName != "browser" || cfg.Runtime.BackendName != "browser" || cfg.Inventory.CaptureSupported {
		t.Fatalf("unexpected browser audio config: %+v", cfg)
	}
	badCfg := studioCall(t, handler, "/api/audio/config", studioAudioOptions{InputEnabled: true, MonitorMode: "stereo"})
	if badCfg.Code != http.StatusBadRequest {
		t.Fatalf("browser input config = %d, want 400", badCfg.Code)
	}

	// Browser audio status updates /api/transport projection and stops cleanly.
	statusResp := studioCall(t, handler, "/api/transport/browser-audio", map[string]any{"playing": true, "sampleRate": 48000})
	if statusResp.Code != http.StatusOK {
		t.Fatalf("browser-audio status = %d %s", statusResp.Code, statusResp.Body.String())
	}
	txResp := studioCall(t, handler, "/api/transport", nil)
	var snap struct {
		Playing        bool   `json:"playing"`
		BrowserPlaying bool   `json:"browserPlaying"`
		ActiveBackend  string `json:"activeBackend"`
	}
	if err := json.Unmarshal(txResp.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Playing || !snap.BrowserPlaying || !strings.Contains(snap.ActiveBackend, "browser · AudioWorklet") {
		t.Fatalf("browser transport snapshot = %+v", snap)
	}

	source, _ := os.ReadFile(path)
	stopResp := studioCall(t, handler, "/api/transport", map[string]any{"action": "stop", "revision": studioRevision(source)})
	if stopResp.Code != http.StatusOK {
		t.Fatalf("browser transport stop = %d %s", stopResp.Code, stopResp.Body.String())
	}
	txAfterStop := studioCall(t, handler, "/api/transport", nil)
	var snapAfterStop struct {
		Playing        bool   `json:"playing"`
		BrowserPlaying bool   `json:"browserPlaying"`
		ActiveBackend  string `json:"activeBackend"`
	}
	if err := json.Unmarshal(txAfterStop.Body.Bytes(), &snapAfterStop); err != nil {
		t.Fatal(err)
	}
	if snapAfterStop.BrowserPlaying || snapAfterStop.Playing {
		t.Fatalf("browser transport did not stop: %+v", snapAfterStop)
	}

	// Native mode refuses /api/audio/image without --audio browser.
	s.browserAudio = false
	if nonBrowser := studioCall(t, handler, "/api/audio/image?rate=48000", nil); nonBrowser.Code != http.StatusConflict {
		t.Fatalf("non-browser /api/audio/image = %d, want 409", nonBrowser.Code)
	}
}

func TestStudioBrowserAudioImageRefusesDesktopOnlyFeatures(t *testing.T) {
	score := "cicada 2\ntitle \"DesktopOnly\"\ntrack lead wavetable {}\npattern p notes steps=2 { c4 . }\nscene main { lead=p }\nsong { main }\n"
	path := studioTestPath(t, score)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	s.browserAudio = true
	resp := studioCall(t, s.domainRoutes(), "/api/audio/image?rate=48000", nil)
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "wavetable") {
		t.Fatalf("desktop-only wavetable response = %d %s", resp.Code, resp.Body.String())
	}
}
