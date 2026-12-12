package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

func drawbar19(value float32) cmd.Command {
	return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamKeysOrganDrawbar1), Arg0: math.Float32bits(value)}
}

func TestCIC19FractionalDrawbarNeverQueued(t *testing.T) {
	e, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if e.Push(drawbar19(3.5)) {
		t.Fatal("single push accepted fractional drawbar")
	}
	if e.commandWrite != e.commandRead {
		t.Fatalf("rejected single push queued %d commands", e.commandWrite-e.commandRead)
	}
	note := cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8}
	if e.PushBatch([]cmd.Command{note, drawbar19(3.5)}) {
		t.Fatal("mixed batch accepted fractional drawbar")
	}
	if e.commandWrite != e.commandRead {
		t.Fatalf("rejected batch queued %d commands", e.commandWrite-e.commandRead)
	}
	// Rejected pushes left playback intact: a valid note still renders.
	if !e.Push(note) {
		t.Fatal("valid note rejected after refused drawbars")
	}
	var left, right [128]float32
	e.Render(left[:], right[:])
	if e.faulted {
		t.Fatal("engine faulted after rejected drawbar pushes")
	}
	if !e.PushBatch([]cmd.Command{note, drawbar19(3)}) {
		t.Fatal("batch with integral drawbar rejected")
	}
	if e.commandWrite-e.commandRead != 2 {
		t.Fatalf("valid batch queued %d commands, want 2", e.commandWrite-e.commandRead)
	}
	// Execution still refuses the value if a caller bypasses the queue.
	e.setParamMode(drawbar19(3.5), false)
	if !e.faulted {
		t.Fatal("setParamMode accepted fractional drawbar at execution")
	}
}

func TestCIC19PreviewValidatorRejectsFractionalDrawbar(t *testing.T) {
	validators, err := PrepareParamValidators(&Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 1, BPMMilli: 120000})
	if err != nil {
		t.Fatal(err)
	}
	v := validators[0]
	if err := v.Validate(kernel.ParamKeysOrganDrawbar1, 3.5); err == nil {
		t.Fatal("preview validation accepted fractional drawbar")
	}
	if err := v.Validate(kernel.ParamKeysOrganDrawbar1, 3); err != nil {
		t.Fatalf("preview validation rejected integral drawbar: %v", err)
	}
	if err := v.Validate(kernel.ParamMixMute, 0.5); err == nil {
		t.Fatal("preview validation accepted fractional toggle")
	}
	if err := v.Validate(kernel.ParamMixGain, float32(math.Inf(-1))); err != nil {
		t.Fatalf("preview validation rejected switchable -infinity: %v", err)
	}
}
