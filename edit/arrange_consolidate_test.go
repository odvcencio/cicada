package edit_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

func applyProjectIntents(t *testing.T, source string, intents ...edits.Intent) (*edits.Result, error) {
	t.Helper()
	rev := edits.Revision([]byte(source))
	env := edits.Envelope{Version: 1, Revision: rev, Intents: intents}
	return edits.Apply([]byte(source), env, edits.Options{Compiler: busProjectCompiler{}})
}

func TestConsolidatePlacementsStepAndUndo(t *testing.T) {
	src := `cicada 2
tempo 120
key c major

track bass acid {}
pattern p1 { c3 . e3 . }
pattern p2 { g3 . c4 . }

arrange {
  place intro bass p1 { at = @1.1.1 length = 1bar }
  place verse bass p2 { at = @2.1.1 length = 1bar }
}
`
	res, err := applyProjectIntents(t, src, &edits.ConsolidatePlacements{
		Placements: []string{"verse", "intro"}, // out of order input should sort by AtTick
		Name:       "intro-verse",
	})
	if err != nil {
		t.Fatalf("ConsolidatePlacements: %v", err)
	}
	got := string(res.Source)
	if !strings.Contains(got, "pattern intro-verse") {
		t.Fatalf("expected pattern intro-verse in:\n%s", got)
	}
	if !strings.Contains(got, "place intro bass intro-verse") || strings.Contains(got, "place verse ") {
		t.Fatalf("expected consolidated placement intro and removed verse in:\n%s", got)
	}
	if !strings.Contains(got, "length = 2bars") {
		t.Fatalf("expected length = 2bars in:\n%s", got)
	}
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	if err := editlog.RecordApply(scorePath, []byte(src), res.Source, res.Label, "studio", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, undone, err := editlog.PeekUndo(scorePath, res.Source)
	if err != nil {
		t.Fatalf("PeekUndo: %v", err)
	}
	if !bytes.Equal(undone, []byte(src)) {
		t.Fatalf("expected undo to restore exact original source:\n%s", undone)
	}
}

func TestConsolidatePlacementsDrums(t *testing.T) {
	src := `cicada 2
tempo 120

track drums drums {}
pattern d1 drums {
  bd: x.x.
}
pattern d2 drums {
  bd: x..x
  sd: .x.x
}

arrange {
  place b1 drums d1 { at = @1.1.1 length = 1bar }
  place b2 drums d2 { at = @2.1.1 length = 1bar }
}
`
	res, err := applyProjectIntents(t, src, &edits.ConsolidatePlacements{
		Placements: []string{"b1", "b2"},
		Name:       "bars-1-2",
	})
	if err != nil {
		t.Fatalf("ConsolidatePlacements drums: %v", err)
	}
	got := string(res.Source)
	if !strings.Contains(got, "pattern bars-1-2 drums") || !strings.Contains(got, "sd:") || !strings.Contains(got, "bd:") {
		t.Fatalf("expected merged drum lanes in:\n%s", got)
	}
	if strings.Contains(got, "place b2 ") {
		t.Fatalf("expected b2 removed:\n%s", got)
	}
}

func TestConsolidatePlacementsPerformanceLongSpan(t *testing.T) {
	src := `cicada 2
tempo 120

track lead piano {}
pattern a16 { c4 e4 g4 c5 . . . . c4 e4 g4 c5 . . . . }
pattern b16 { d4 f4 a4 d5 . . . . d4 f4 a4 d5 . . . . }

arrange {
  place p1 lead a16 { at = @1.1.1 length = 3bars }
  place p2 lead b16 { at = @4.1.1 length = 3bars }
}
`
	res, err := applyProjectIntents(t, src, &edits.ConsolidatePlacements{
		Placements: []string{"p1", "p2"},
		Name:       "long-phrase",
	})
	if err != nil {
		t.Fatalf("ConsolidatePlacements performance: %v", err)
	}
	got := string(res.Source)
	if !strings.Contains(got, "pattern long-phrase performance") || !strings.Contains(got, "length = 6bars") {
		t.Fatalf("expected 6-bar performance pattern:\n%s", got)
	}
}

func TestConsolidatePlacementsRefusals(t *testing.T) {
	src := `cicada 2
tempo 120

track bass acid {}
track lead piano {}
pattern p1 { c3 . e3 . }
pattern p2 { g3 . c4 . }

arrange {
  place a1 bass p1 { at = @1.1.1 length = 1bar }
  place a2 bass p2 { at = @3.1.1 length = 1bar }
  place l1 lead p1 { at = @2.1.1 length = 1bar }
}
`
	cases := []struct {
		name string
		ids  []string
		want string
	}{
		{"single", []string{"a1"}, "at least two"},
		{"duplicate", []string{"a1", "a1"}, "more than once"},
		{"different_tracks", []string{"a1", "l1"}, "same track"},
		{"gap", []string{"a1", "a2"}, "contiguous"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := applyProjectIntents(t, src, &edits.ConsolidatePlacements{Placements: tc.ids})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
