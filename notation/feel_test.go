package notation

import (
	"strings"
	"testing"
)

func TestNudgeMessages(t *testing.T) {
	for value, want := range map[string]string{
		"121ms":     "nudge must be -120ms to 120ms or -240ticks to 240ticks",
		"-241ticks": "nudge must be -120ms to 120ms or -240ticks to 240ticks",
		"abc":       "nudge must be milliseconds or ticks, like -8ms or 12ticks",
		"5":         "nudge must be milliseconds or ticks, like -8ms or 12ticks",
	} {
		score, _ := Parse([]byte("cicada 2\ntempo 90\ntrack bass acid {}\npattern line {\n nudge = " + value + "\n 1 . . 1\n}\nscene main { bass = line }\nsong { main }\n"))
		found := false
		for _, d := range Validate(score) {
			found = found || strings.Contains(d.Message, want)
		}
		if !found {
			t.Errorf("nudge = %s: no diagnostic %q", value, want)
		}
	}
}
