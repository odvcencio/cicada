package main

import (
	"strings"
	"testing"
)

func TestStudioTakeGridPreviewUsesDestinationStepDuration(t *testing.T) {
	// The step-tick durations the preview commits against (320 for the
	// triplet step, 240 for the default step) render in the GoSX pattern
	// editor; see workstation TestHostControls "take grid step duration".
	source := strings.Replace(studioScore, "pattern pulse acid steps=4 {", "pattern pulse acid steps=4 { step = 1/8t", 1)
	for _, tc := range []struct {
		tick int64
		want string
	}{{140, "step = 1/8t c4 . 5 ."}, {160, "step = 1/8t 1 c4 5 ."}} {
		result, err := recordedTakeSource([]byte(source), "bass", "pulse", []studioTakeNote{{Tick: tc.tick, EndTick: 240, Note: 60, Velocity: 90}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(result), tc.want) {
			t.Fatalf("tick %d did not commit to the expected triplet step: %s", tc.tick, result)
		}
	}
}
