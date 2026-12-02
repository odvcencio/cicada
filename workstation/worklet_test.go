package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/sdk/gosxhost"
	"m31labs.dev/gosx/game/audio/worklet"
)

func TestStudioAudioBackendMatchesCicadaABI(t *testing.T) {
	b := StudioAudioBackend()
	if err := b.Validate(); err != nil {
		t.Fatalf("StudioAudioBackend().Validate(): %v", err)
	}
	if _, err := b.Options(); err != nil {
		t.Fatalf("StudioAudioBackend().Options(): %v", err)
	}
	if b.ExportPrefix != "gosx_audio_" {
		t.Fatalf("ExportPrefix = %q, want %q", b.ExportPrefix, "gosx_audio_")
	}
	if b.MaxFrames != gosxhost.MaxFrames || b.Channels != 2 || !b.SharedBank {
		t.Fatalf("unexpected stream/bank config: %+v", b)
	}
	if b.CommandBytes != cmd.CommandSize || b.MessageBytes != cmd.MessageSize || b.MessageCapacity != engine.MessageCapacity {
		t.Fatalf("record sizes (%d, %d, %d) != (%d, %d, %d)",
			b.CommandBytes, b.MessageBytes, b.MessageCapacity,
			cmd.CommandSize, cmd.MessageSize, engine.MessageCapacity)
	}
	if b.FaultOpcode != uint8(cmd.Fault) || b.FaultArgumentOffset != 2 {
		t.Fatalf("fault layout = (%d, %d), want (%d, 2)", b.FaultOpcode, b.FaultArgumentOffset, cmd.Fault)
	}
	wantCaps := gosxhost.SupportedCapabilities | kernelimage.CapabilityMeters
	if b.SupportedCapabilities != wantCaps {
		t.Fatalf("SupportedCapabilities = %#x, want %#x", b.SupportedCapabilities, wantCaps)
	}
	if b.Transport == nil {
		t.Fatal("Transport is nil")
	}
	tr := b.Transport
	if tr.Play != uint8(cmd.OpPlay) || tr.Stop != uint8(cmd.OpStop) || tr.Seek != uint8(cmd.OpSeek) || tr.Target != 0xff {
		t.Fatalf("transport opcodes/target = %+v", tr)
	}
	if tr.TicksPerBeat != int(seq.PPQ) || tr.TicksPerBar != gosxhost.TicksPerBar {
		t.Fatalf("transport ticks = (%d, %d), want (%d, %d)", tr.TicksPerBeat, tr.TicksPerBar, seq.PPQ, gosxhost.TicksPerBar)
	}
	if tr.SeekBarOffset != 4 || tr.SeekTickOffset != 8 || tr.BoundaryTickOffset != 16 {
		t.Fatalf("transport offsets = (%d, %d, %d), want (4, 8, 16)", tr.SeekBarOffset, tr.SeekTickOffset, tr.BoundaryTickOffset)
	}
	wantQuantized := []uint8{uint8(cmd.OpSelectPattern), uint8(cmd.OpLaunchScene)}
	if !bytes.Equal(tr.QuantizedOpcodes, wantQuantized) {
		t.Fatalf("QuantizedOpcodes = %v, want %v", tr.QuantizedOpcodes, wantQuantized)
	}
	wantOpCaps := map[uint8]uint32{
		uint8(cmd.OpSetChordStep):        kernelimage.CapabilityChords,
		uint8(cmd.OpSetTrackPosition):    kernelimage.CapabilitySpatial,
		uint8(cmd.OpSetListenerPosition): kernelimage.CapabilitySpatial,
		uint8(cmd.OpSetListenerRotation): kernelimage.CapabilitySpatial,
		uint8(cmd.OpBindNoteGroup):       kernelimage.CapabilityLiveGroups,
		uint8(cmd.OpSetLiveGroup):        kernelimage.CapabilityLiveGroups,
	}
	if len(b.OpcodeCapabilities) != len(wantOpCaps) {
		t.Fatalf("OpcodeCapabilities len = %d, want %d", len(b.OpcodeCapabilities), len(wantOpCaps))
	}
	for _, oc := range b.OpcodeCapabilities {
		if want, ok := wantOpCaps[oc.Opcode]; !ok || oc.Mask != want {
			t.Fatalf("OpcodeCapability %+v, want mask %#x", oc, want)
		}
	}

	// Encoded cmd.Command matches CommandBytes and CheckCommands, and SeekArgs
	// lands at SeekBarOffset/SeekTickOffset with Target at byte 1.
	arg0, arg1 := cmd.SeekArgs(int64(gosxhost.TicksPerBar) + 123)
	rec, err := cmd.EncodeCommand(cmd.Command{Op: cmd.OpSeek, Track: 0xff, Arg0: arg0, Arg1: arg1}, 1)
	if err != nil {
		t.Fatalf("EncodeCommand: %v", err)
	}
	if err := b.CheckCommands(rec[:]); err != nil {
		t.Fatalf("CheckCommands: %v", err)
	}
	if rec[0] != tr.Seek || rec[1] != tr.Target {
		t.Fatalf("encoded seek header = (%d, %d), want (%d, %d)", rec[0], rec[1], tr.Seek, tr.Target)
	}
}

func TestStudioWorkletAssetRouteServesProcessorForGETAndHEAD(t *testing.T) {
	url, client, _ := testApp(t)
	moduleURL := StudioWorkletModuleURL()
	if want := "/_gosx/audio/" + worklet.Path(); moduleURL != want {
		t.Fatalf("StudioWorkletModuleURL() = %q, want %q", moduleURL, want)
	}

	wantSource := worklet.Source()
	wantETag := fmt.Sprintf(`"%x"`, sha256.Sum256(wantSource))

	getResp, err := client.Get(url + moduleURL)
	if err != nil {
		t.Fatalf("GET %s: %v", moduleURL, err)
	}
	defer getResp.Body.Close()
	body, err := io.ReadAll(getResp.Body)
	if err != nil {
		t.Fatalf("read GET body: %v", err)
	}
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getResp.StatusCode)
	}
	if !bytes.Equal(body, wantSource) {
		t.Fatalf("GET body mismatch (%d bytes vs %d bytes)", len(body), len(wantSource))
	}
	if ct := getResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/javascript") {
		t.Fatalf("Content-Type = %q, want text/javascript", ct)
	}
	if cc := getResp.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want immutable", cc)
	}
	if etag := getResp.Header.Get("ETag"); strings.TrimPrefix(etag, "W/") != wantETag {
		t.Fatalf("ETag = %q, want %q (or weak variant)", etag, wantETag)
	}
	gotETag := getResp.Header.Get("ETag")
	if nosniff := getResp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}

	headResp, err := client.Head(url + moduleURL)
	if err != nil {
		t.Fatalf("HEAD %s: %v", moduleURL, err)
	}
	defer headResp.Body.Close()
	headBody, err := io.ReadAll(headResp.Body)
	if err != nil {
		t.Fatalf("read HEAD body: %v", err)
	}
	if headResp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("HEAD status=%d body=%d bytes", headResp.StatusCode, len(headBody))
	}
	if strings.TrimPrefix(headResp.Header.Get("ETag"), "W/") != wantETag || headResp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("HEAD headers mismatch: %v", headResp.Header)
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, err := http.NewRequest(method, url+moduleURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("If-None-Match", gotETag)
		condResp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s conditional: %v", method, err)
		}
		condBody, _ := io.ReadAll(condResp.Body)
		condResp.Body.Close()
		if condResp.StatusCode != http.StatusNotModified || len(condBody) != 0 {
			t.Fatalf("%s conditional status=%d body=%d", method, condResp.StatusCode, len(condBody))
		}
	}

	missingResp, err := client.Get(url + StudioWorkletPrefix + "processor.js")
	if err != nil {
		t.Fatal(err)
	}
	missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown asset status = %d, want 404", missingResp.StatusCode)
	}
}

func TestStudioWorkletKernelImageAndStatusRoutesProxyBackend(t *testing.T) {
	fakeWASM := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	fakeImage := append([]byte("CIC1"), make([]byte, 40)...)
	var gotStatus struct {
		Playing    bool `json:"playing"`
		SampleRate int  `json:"sampleRate"`
	}

	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspace":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"revision":"rev-1","source_revision":"src-1","filename":"main.cicada"}`)
		case "/_gosx/audio/cicada-kernel.wasm":
			w.Header().Set("Content-Type", "application/wasm")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if r.Method != http.MethodHead {
				_, _ = w.Write(fakeWASM)
			}
		case "/api/audio/image":
			if r.URL.RawQuery != "rate=48000" {
				http.Error(w, "unexpected query "+r.URL.RawQuery, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Cicada-Revision", "rev-1")
			w.Header().Set("X-Cicada-Tempo-Milli", "120000")
			w.Header().Set("X-Cicada-Required-Capabilities", "65536")
			w.Header().Set("X-Cicada-Kernel-Flavor", "cicada-kernel.wasm")
			_, _ = w.Write(fakeImage)
		case "/api/transport/browser-audio":
			_ = json.NewDecoder(r.Body).Decode(&gotStatus)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"playing":true,"browserPlaying":true}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backendSrv.Close()

	b, err := newBackend(backendSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(h)
	defer appSrv.Close()

	wasmResp, err := http.Get(appSrv.URL + StudioKernelWASMURL)
	if err != nil {
		t.Fatal(err)
	}
	wasmBody, _ := io.ReadAll(wasmResp.Body)
	wasmResp.Body.Close()
	if wasmResp.StatusCode != http.StatusOK || wasmResp.Header.Get("Content-Type") != "application/wasm" || !bytes.Equal(wasmBody, fakeWASM) {
		t.Fatalf("proxied kernel wasm = %d %q %x", wasmResp.StatusCode, wasmResp.Header.Get("Content-Type"), wasmBody)
	}

	imgResp, err := http.Get(appSrv.URL + "/api/audio/image?rate=48000")
	if err != nil {
		t.Fatal(err)
	}
	imgBody, _ := io.ReadAll(imgResp.Body)
	imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK || !bytes.Equal(imgBody, fakeImage) ||
		imgResp.Header.Get("X-Cicada-Revision") != "rev-1" ||
		imgResp.Header.Get("X-Cicada-Tempo-Milli") != "120000" ||
		imgResp.Header.Get("X-Cicada-Kernel-Flavor") != "cicada-kernel.wasm" {
		t.Fatalf("proxied audio image = %d headers=%v", imgResp.StatusCode, imgResp.Header)
	}

	// Obtain a valid session cookie + CSRF token via GET /, then post browser audio status.
	jarClient := &http.Client{}
	pageResp, err := jarClient.Get(appSrv.URL + "/?panel=audio")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	cookies := pageResp.Cookies()
	csrf := tokenFromPage(t, string(pageBytes))

	req, err := http.NewRequest(http.MethodPost, appSrv.URL+"/api/transport/browser-audio", strings.NewReader(`{"playing":true,"sampleRate":48000}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	postResp, err := jarClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || !gotStatus.Playing || gotStatus.SampleRate != 48000 {
		t.Fatalf("proxied browser-audio POST = %d status=%+v", postResp.StatusCode, gotStatus)
	}
}
