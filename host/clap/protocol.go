//go:build !tinygo

// Package clap manages persistent out-of-process CLAP plugin workers over a
// binary length/opcode-framed pipe protocol.
package clap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"m31labs.dev/cicada/host/claphost"
)

// Transport follows the project playhead for a single processing block.
type Transport = claphost.Transport

const (
	opOpen       uint32 = 1
	opConfigure  uint32 = 2
	opSetParam   uint32 = 3
	opPushEvents uint32 = 4
	opRender     uint32 = 5
	opSaveState  uint32 = 6
	opLoadState  uint32 = 7
	opGetParams  uint32 = 8
	opReset      uint32 = 9
	opShutdown   uint32 = 10
	opAutomation uint32 = 11

	maxStreamFrames  = 4096
	maxStreamPayload = 16 * 1024 * 1024
	maxStreamEvents  = 4096
	wireEventBytes   = 24
)

// ErrWorkerCrashed indicates that the isolated CLAP worker process exited
// unexpectedly or broke its IPC pipe.
var ErrWorkerCrashed = errors.New("worker crashed")

// ErrSlotClosed indicates the CLAP slot has already been closed.
var ErrSlotClosed = errors.New("clap slot closed")

// EventKind identifies a real-time event sent to a CLAP stream worker.
type EventKind uint32

const (
	EventMIDI  EventKind = 1
	EventParam EventKind = 2
)

// Event represents a sample-accurate MIDI or parameter value event for a block.
type Event struct {
	Kind        EventKind
	FrameOffset uint32
	ID          uint32
	MIDI        [3]byte
	Value       float64
}

// ParamValue holds a numeric CLAP parameter ID and its current scalar value.
type ParamValue struct {
	ID    uint32  `json:"id"`
	Value float64 `json:"value"`
}

// SlotConfig configures a persistent out-of-process CLAP plugin worker.
type SlotConfig struct {
	// ExpectedSHA256 pins the selected catalog entry before worker startup.
	ExpectedSHA256 string
	WorkerPath     string
	PluginPath     string
	PluginID       string
	SampleRate     int
	MaxFrames      int
	Offline        bool

	// Async puts Render on the bounded pipeline in pipeline.go: the
	// callback-side Render only enqueues a block and returns the due
	// block's reply (or fallback), while all worker RPC runs on the
	// pipeline goroutine. The delay is PipelineLatencyBlocks blocks
	// (default 1) on top of the plugin latency. Async is opt-in so the
	// synchronous Render used by offline freeze is unchanged.
	Async                 bool
	PipelineBlocks        int
	PipelineLatencyBlocks int
	// AsyncVoices bounds admitted attacks tracked by the shared carry in
	// async mode (release records reserved at commit). 0 means the
	// default of 128; an attack beyond the limit is declined before
	// publication and counted.
	AsyncVoices int
}

// SlotInfo describes the opened and configured CLAP plugin capabilities.
type SlotInfo struct {
	PluginPath     string `json:"plugin_path"`
	PluginID       string `json:"plugin_id"`
	PluginSHA256   string `json:"plugin_sha256"`
	HasNoteIn      bool   `json:"has_note_in"`
	HasAudioIn     bool   `json:"has_audio_in"`
	HasState       bool   `json:"has_state"`
	HasParams      bool   `json:"has_params"`
	CLAPNotes      bool   `json:"clap_notes"`
	InputChannels  int    `json:"input_channels"`
	OutputChannels int    `json:"output_channels"`
	ParamCount     int    `json:"param_count"`
	LatencyFrames  uint32 `json:"latency_frames"`
	SampleRate     int    `json:"sample_rate"`
	MaxFrames      int    `json:"max_frames"`
}

func encodeWireEvent(dst []byte, ev Event) {
	binary.LittleEndian.PutUint32(dst[0:4], uint32(ev.Kind))
	binary.LittleEndian.PutUint32(dst[4:8], ev.FrameOffset)
	binary.LittleEndian.PutUint32(dst[8:12], ev.ID)
	dst[12] = ev.MIDI[0]
	dst[13] = ev.MIDI[1]
	dst[14] = ev.MIDI[2]
	dst[15] = 0
	binary.LittleEndian.PutUint64(dst[16:24], math.Float64bits(ev.Value))
}

func writeRequestFrame(w io.Writer, scratch *[]byte, opcode uint32, payload []byte) error {
	if len(payload) > maxStreamPayload {
		return fmt.Errorf("clap request payload %d exceeds limit", len(payload))
	}
	need := 8 + len(payload)
	if cap(*scratch) < need {
		*scratch = make([]byte, need)
	}
	buf := (*scratch)[:need]
	binary.LittleEndian.PutUint32(buf[0:4], opcode)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(payload)))
	copy(buf[8:], payload)
	_, err := w.Write(buf)
	return err
}

func readReplyFrame(r io.Reader, scratch *[]byte) (opcode uint32, status int32, payload []byte, err error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	opcode = binary.LittleEndian.Uint32(hdr[0:4])
	status = int32(binary.LittleEndian.Uint32(hdr[4:8]))
	length := binary.LittleEndian.Uint32(hdr[8:12])
	if length > maxStreamPayload {
		return opcode, status, nil, fmt.Errorf("clap reply payload %d exceeds limit", length)
	}
	if length == 0 {
		return opcode, status, nil, nil
	}
	if cap(*scratch) < int(length) {
		*scratch = make([]byte, length)
	}
	buf := (*scratch)[:length]
	if _, err := io.ReadFull(r, buf); err != nil {
		return opcode, status, nil, err
	}
	return opcode, status, buf, nil
}
