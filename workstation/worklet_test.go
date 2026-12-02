package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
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
