package edit_test

import (
	"errors"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

func TestConsolidateRefusesFeel(t *testing.T) {
	cases := []struct {
		name, src string
		ids       []string
		pattern   string
	}{
		{"pattern nudge", `cicada 2
tempo 120

track bass acid {}
pattern p1 { nudge = 6ms
  c3 . e3 . }
pattern p2 { g3 . c4 . }

arrange {
  place intro bass p1 { at = @1.1.1 length = 1bar }
  place verse bass p2 { at = @2.1.1 length = 1bar }
}
`, []string{"intro", "verse"}, "p1"},
		{"lane swing in the second pattern", `cicada 2
tempo 120

track drums drums {}
pattern d1 drums {
  bd: x.x.
}
pattern d2 drums {
  swing_sd = 60%
  bd: x..x
  sd: .x.x
}

arrange {
  place b1 drums d1 { at = @1.1.1 length = 1bar }
  place b2 drums d2 { at = @2.1.1 length = 1bar }
}
`, []string{"b1", "b2"}, "d2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := applyProjectIntents(t, tc.src, &edits.ConsolidatePlacements{Placements: tc.ids, Name: "both"})
			var reason *edits.ReasonError
			if !errors.As(err, &reason) {
				t.Fatalf("want a reason error, got %v", err)
			}
			if reason.Reason != "feel_unsupported" || !strings.Contains(reason.Message, "pattern "+tc.pattern+" uses nudge or lane swing, which consolidate does not carry") {
				t.Fatalf("got reason %q, message %q", reason.Reason, reason.Message)
			}
		})
	}
}
