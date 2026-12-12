package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/sdk/gosxhost"
	"m31labs.dev/gosx/game/audio/worklet"
)

func TestStudioWorkletModuleURL(t *testing.T) {
	got := studioWorkletModuleURL()
	want := "/_gosx/audio/" + worklet.Path()
	if got != want {
		t.Fatalf("studioWorkletModuleURL() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, "/_gosx/audio/worklet/wasm-processor.") || !strings.HasSuffix(got, ".js") {
		t.Fatalf("unexpected module URL shape %q", got)
	}
}

func TestApplyStudioWorkletEventLifecycle(t *testing.T) {
	var state worklet.State

	status, returnBuf := applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgReady})
	if returnBuf || !status.Loaded || !status.State.Ready {
		t.Fatalf("ready status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgState, Playing: true})
	if returnBuf || !status.State.Playing {
		t.Fatalf("playing status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgMessage, Frames: 1024})
	if !returnBuf || status.State.Frames != 1024 {
		t.Fatalf("message status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgFault, Fault: 20})
	if returnBuf || status.State.Playing || status.State.Fault == nil || *status.State.Fault != 20 {
		t.Fatalf("fault status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgError, Err: "reactor closed"})
	if returnBuf || !status.State.Closed || status.Error != "reactor closed" {
		t.Fatalf("error status=%+v returnBuf=%v", status, returnBuf)
	}
}

func TestStudioWorkletBackendMatchesCicadaABI(t *testing.T) {
	b := studioWorkletBackend()
	if err := b.Validate(); err != nil {
		t.Fatalf("studioWorkletBackend().Validate(): %v", err)
	}
	if _, err := b.Options(); err != nil {
		t.Fatalf("studioWorkletBackend().Options(): %v", err)
	}
	if b.ExportPrefix != "gosx_audio_" {
		t.Fatalf("ExportPrefix = %q, want gosx_audio_", b.ExportPrefix)
	}
	if b.CommandBytes != cmd.CommandSize || b.MessageBytes != cmd.MessageSize || b.MessageCapacity != gosxhost.MessageCapacity {
		t.Fatalf("record sizes = (%d, %d, %d)", b.CommandBytes, b.MessageBytes, b.MessageCapacity)
	}
	if b.SupportedCapabilities != gosxhost.SupportedCapabilities|studioCapMeters {
		t.Fatalf("SupportedCapabilities = %#x", b.SupportedCapabilities)
	}
	if b.Transport == nil || b.Transport.Play != uint8(cmd.OpPlay) || b.Transport.Stop != uint8(cmd.OpStop) || b.Transport.Seek != uint8(cmd.OpSeek) || b.Transport.TicksPerBeat != int(seq.PPQ) {
		t.Fatalf("unexpected Transport: %+v", b.Transport)
	}
	wantQuantized := []uint8{uint8(cmd.OpSelectPattern), uint8(cmd.OpLaunchScene)}
	if !bytes.Equal(b.Transport.QuantizedOpcodes, wantQuantized) {
		t.Fatalf("QuantizedOpcodes = %v, want %v", b.Transport.QuantizedOpcodes, wantQuantized)
	}
}

func TestParseCIC1ImageInfoAndTransportCommands(t *testing.T) {
	img := make([]byte, 32)
	copy(img[:4], "CIC1")
	binary.LittleEndian.PutUint16(img[4:6], 18)
	binary.LittleEndian.PutUint32(img[12:16], 128000)
	binary.LittleEndian.PutUint16(img[30:32], 0x0003)

	info, err := parseCIC1ImageInfo(img)
	if err != nil {
		t.Fatalf("parseCIC1ImageInfo: %v", err)
	}
	wantCaps := uint32(0x0003) | (1 << 16) | (1 << 18) | (1 << 19) | (1 << 21)
	if info.TempoMilli != 128000 || info.RequiredCapabilities != wantCaps {
		t.Fatalf("ImageInfo = %+v, want tempo=128000 caps=%#x", info, wantCaps)
	}
	if _, err := parseCIC1ImageInfo([]byte("BAD1")); err == nil {
		t.Fatal("expected error for invalid header")
	}

	playBatch, err := encodeWorkletTransportCommand("play")
	if err != nil || len(playBatch) != cmd.CommandSize || playBatch[0] != uint8(cmd.OpPlay) || playBatch[1] != 0xff {
		t.Fatalf("playBatch = %x, %v", playBatch, err)
	}
	pauseBatch, err := encodeWorkletTransportCommand("pause")
	if err != nil || len(pauseBatch) != cmd.CommandSize || pauseBatch[0] != uint8(cmd.OpStop) {
		t.Fatalf("pauseBatch = %x, %v", pauseBatch, err)
	}
	stopBatch, err := encodeWorkletTransportCommand("stop")
	if err != nil || len(stopBatch) != 2*cmd.CommandSize || stopBatch[0] != uint8(cmd.OpStop) || stopBatch[cmd.CommandSize] != uint8(cmd.OpSeek) {
		t.Fatalf("stopBatch = %x, %v", stopBatch, err)
	}
	homeBatch, err := encodeWorkletTransportCommand("home")
	if err != nil || len(homeBatch) != cmd.CommandSize || homeBatch[0] != uint8(cmd.OpSeek) {
		t.Fatalf("homeBatch = %x, %v", homeBatch, err)
	}
	if _, err := encodeWorkletTransportCommand("bogus"); err == nil {
		t.Fatal("expected error for unsupported transport action")
	}
}

func TestKernelWASMURLForFlavorAndStatusFormatting(t *testing.T) {
	cases := map[string]string{
		"":                         studioKernelWASMURL,
		"cicada-kernel.wasm":       studioKernelWASMURL,
		"cicada-vocals.wasm":       studioKernelWASMURL + "?flavor=vocals",
		"cicada-keys.wasm":         studioKernelWASMURL + "?flavor=keys",
		"cicada-modular.wasm":      studioKernelWASMURL + "?flavor=modular",
		"cicada-keys-modular.wasm": studioKernelWASMURL + "?flavor=keys-modular",
	}
	for flavor, want := range cases {
		if got := kernelWASMURLForFlavor(flavor); got != want {
			t.Fatalf("kernelWASMURLForFlavor(%q) = %q, want %q", flavor, got, want)
		}
	}
	if !strings.Contains(formatStudioWorkletStatus(workletHostStatus{Error: "boom"}), "boom") {
		t.Fatal("error status did not include error text")
	}
	if !strings.Contains(formatStudioWorkletStatus(workletHostStatus{State: worklet.State{Playing: true}}), "playing") {
		t.Fatal("playing status did not mention playing")
	}
	if !strings.Contains(formatStudioWorkletStatus(workletHostStatus{State: worklet.State{Ready: true}}), "ready") {
		t.Fatal("ready status did not mention ready")
	}
}

func TestParseCIC1AdmitsMeteredImage(t *testing.T) {
	img := make([]byte, 32)
	copy(img[:4], "CIC1")
	binary.LittleEndian.PutUint16(img[4:6], 18)
	binary.LittleEndian.PutUint32(img[12:16], 120000)
	binary.LittleEndian.PutUint32(img[8:12], 1<<7) // CIC1 flags bit 7: meter table present

	// A non-4/4 image requires the meters bit, which the Studio reactor
	// advertises, so Studio admits it and plays it as before.
	metered, err := parseCIC1ImageInfo(img)
	if err != nil {
		t.Fatalf("parseCIC1ImageInfo(metered): %v", err)
	}
	if metered.RequiredCapabilities&gosxhost.CapabilityMeters == 0 {
		t.Fatalf("metered image lost the meters bit: %#x", metered.RequiredCapabilities)
	}
	if err := studioWorkletBackend().ValidateImage(metered); err != nil {
		t.Fatalf("Studio backend refused a metered image: %v", err)
	}
	// Short and bad-magic headers fail at the same boundary.
	if _, err := parseCIC1ImageInfo(img[:16]); err == nil {
		t.Fatal("parseCIC1ImageInfo accepted a short header")
	}
	bad := append([]byte(nil), img...)
	copy(bad, "BAD1")
	if _, err := parseCIC1ImageInfo(bad); err == nil {
		t.Fatal("parseCIC1ImageInfo accepted a bad-magic header")
	}
	// A plain 4/4 image keeps the existing behaviour.
	binary.LittleEndian.PutUint32(img[8:12], 0)
	info, err := parseCIC1ImageInfo(img)
	if err != nil {
		t.Fatalf("parseCIC1ImageInfo(plain): %v", err)
	}
	if info.RequiredCapabilities&gosxhost.CapabilityMeters != 0 {
		t.Fatalf("plain image gained meters bit: %#x", info.RequiredCapabilities)
	}
}
