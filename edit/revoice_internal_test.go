package edit

import "testing"

func TestShiftPitchText(t *testing.T) {
	for _, c := range []struct {
		text    string
		octaves int
		want    string
	}{
		{"1", 1, "1'"}, {"1,", 1, "1"}, {"1'", -2, "1,"}, {"3b", 1, "3b'"}, {"3b,", 2, "3b'"},
		{"c4", 1, "c5"}, {"c6", 1, "c6'"}, {"c0", -1, "c0,"}, {"bb3", 2, "bb5"}, {"f#4'", -1, "f#3'"},
		{"c6'", -2, "c4'"}, {"e", 1, "e'"}, {"e'", -1, "e"}, {"a3", -3, "a0"}, {"a3", -4, "a0,"}, {"7b,", 0, "7b,"},
	} {
		if got := shiftPitchText(c.text, c.octaves); got != c.want {
			t.Errorf("shiftPitchText(%q, %d) = %q, want %q", c.text, c.octaves, got, c.want)
		}
	}
}

func TestRevoiceAssignKeepsClasses(t *testing.T) {
	moves, ok := revoiceAssign([]int{65, 57, 60}, []int{57, 60, 65})
	if !ok || moves[0] != 0 || moves[1] != 0 || moves[2] != 0 {
		t.Fatalf("moves = %v, %v", moves, ok)
	}
	moves, ok = revoiceAssign([]int{53, 57, 60}, []int{57, 60, 65})
	if !ok || moves[0] != 1 || moves[1] != 0 || moves[2] != 0 {
		t.Fatalf("moves = %v, %v", moves, ok)
	}
	// A doubled class: the lower written voice takes the lower new pitch.
	moves, ok = revoiceAssign([]int{48, 60, 64}, []int{60, 64, 72})
	if !ok || moves[0] != 1 || moves[1] != 1 || moves[2] != 0 {
		t.Fatalf("doubled: moves = %v, %v", moves, ok)
	}
	if _, ok := revoiceAssign([]int{48, 52}, []int{48, 50}); ok {
		t.Fatal("a voicing with another pitch class was accepted")
	}
}
