package main

import (
	"strings"
	"testing"
)

func TestScoreIssueOffsets(t *testing.T) {
	for _, tc := range []struct{ line, column, offset int }{
		{1, 1, 0}, {1, 2, 2}, {1, 3, 3}, {1, 99, 3},
		{2, 1, 4}, {3, 1, 5}, {3, 3, 7}, {4, 1, 9},
		{1, 0, -1}, {0, 1, -1}, {5, 1, -1},
	} {
		pos, ok := indexScorePositions("🎧é\n\n音e\u0301\n").offset(tc.line, tc.column)
		if ok != (tc.offset >= 0) || ok && pos != tc.offset {
			t.Errorf("%d:%d gave %d, %t", tc.line, tc.column, pos, ok)
		}
	}
}

func TestScoreIssueJumpsAcrossLongLines(t *testing.T) {
	const repeats = 3200
	const lineUnits = 4*repeats + 1
	line := strings.Repeat("🎧é音", repeats) + "\n"
	positions := indexScorePositions(strings.Repeat(line, 8))
	for i := 8; i >= 1; i-- {
		for column := 1; column < 3*repeats+4; column += 7 {
			k := min(column-1, 3*repeats)
			want := (i-1)*lineUnits + k + (k+2)/3
			if got, ok := positions.offset(i, column); !ok || got != want {
				t.Fatalf("%d:%d got %d,%t want %d", i, column, got, ok, want)
			}
		}
	}
	if _, ok := positions.offset(10, 1); ok {
		t.Fatal("jump to a missing line")
	}
}
