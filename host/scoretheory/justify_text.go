package scoretheory

import (
	"fmt"
	"strings"
)

// writePitchReasons prints, for each pattern of each pitched track, how many
// of its written steps have each reason (a step with a reason in one bar and
// another in the next counts once for each).
func writePitchReasons(t *textWriter, r *Report) {
	if r.ctx == nil || len(r.ctx.reasonLines) == 0 {
		return
	}
	width := 0
	for _, rl := range r.ctx.reasonLines {
		width = max(width, len(rl.track)+1+len(rl.pattern))
	}
	t.heading("reasons")
	for _, rl := range r.ctx.reasonLines {
		var parts []string
		for _, reason := range reasonOrder {
			if n := rl.counts[reason]; n > 0 {
				words := reasonWords[reason]
				parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, words[0], words[1])))
			}
		}
		name := rl.track + "/" + rl.pattern
		if rl.pattern == "" {
			name = rl.track
		}
		t.printf("  %-*s  %s\n", width, name, strings.Join(parts, ", "))
	}
}
