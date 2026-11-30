package cmd_test

import (
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/expression"
)

func TestMaxNoteArticulationMatchesExpression(t *testing.T) {
	if cmd.MaxNoteArticulation != uint32(expression.Staccato) {
		t.Fatalf("MaxNoteArticulation = %d, want expression.Staccato (%d)", cmd.MaxNoteArticulation, expression.Staccato)
	}
}
