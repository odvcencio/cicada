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

func TestRenameEntityBusAndReferences(t *testing.T) {
	src := `cicada 2
tempo 120
bus drums-grp { level = -2dB }
track kick acid { out = drums-grp }
track bass acid { out = music }
pattern p1 { c3 . g3 . }
scene main { kick = p1 bass = p1 }
song { main }
`
	res, err := applyProjectIntents(t, src, &edits.RenameEntity{
		Entity: edits.EntityID("bus:drums-grp"),
		Name:   "perc-grp",
	})
	if err != nil {
		t.Fatalf("RenameEntity bus: %v", err)
	}
	got := string(res.Source)
	if !strings.Contains(got, "bus perc-grp {") ||
		!strings.Contains(got, "out = perc-grp") ||
		strings.Contains(got, "drums-grp") {
		t.Fatalf("expected all drums-grp references updated:\n%s", got)
	}
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	if err := editlog.RecordApply(scorePath, []byte(src), res.Source, res.Label, "studio", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, undone, err := editlog.PeekUndo(scorePath, res.Source)
	if err != nil || !bytes.Equal(undone, []byte(src)) {
		t.Fatalf("expected undo to restore exact original source: err=%v\n%s", err, undone)
	}
}

func TestRenameEntityTrackPatternScene(t *testing.T) {
	src := `cicada 2
tempo 120
track kick acid {}
pattern p1 { c3 . g3 . }
scene main { kick = p1 }
song { main }
`
	r1, err := applyProjectIntents(t, src, &edits.RenameEntity{Entity: edits.EntityID("track:kick"), Name: "sub"})
	if err != nil {
		t.Fatalf("rename track: %v", err)
	}
	if !strings.Contains(string(r1.Source), "track sub acid") || !strings.Contains(string(r1.Source), "sub = p1") {
		t.Fatalf("unexpected track rename output:\n%s", r1.Source)
	}

	r2, err := applyProjectIntents(t, string(r1.Source), &edits.RenameEntity{Entity: edits.EntityID("pattern:p1"), Name: "groove"})
	if err != nil {
		t.Fatalf("rename pattern: %v", err)
	}
	if !strings.Contains(string(r2.Source), "pattern groove {") || !strings.Contains(string(r2.Source), "sub = groove") {
		t.Fatalf("unexpected pattern rename output:\n%s", r2.Source)
	}

	r3, err := applyProjectIntents(t, string(r2.Source), &edits.RenameEntity{Entity: edits.EntityID("scene:main"), Name: "verse"})
	if err != nil {
		t.Fatalf("rename scene: %v", err)
	}
	if !strings.Contains(string(r3.Source), "scene verse {") || !strings.Contains(string(r3.Source), "song { verse }") {
		t.Fatalf("unexpected scene rename output:\n%s", r3.Source)
	}
}

func TestRenameEntityBusRefusals(t *testing.T) {
	src := `cicada 2
tempo 120
bus drums-grp {}
track kick acid { out = drums-grp }
pattern p1 acid { c3 . }
scene main { kick = p1 }
song { main }
`
	cases := []struct {
		name   string
		entity edits.EntityID
		next   string
		want   string
	}{
		{"reserved_source", edits.EntityID("bus:music"), "sub", "cannot be renamed"},
		{"reserved_target", edits.EntityID("bus:drums-grp"), "master", "reserved mixer bus"},
		{"unknown_bus", edits.EntityID("bus:missing"), "sub", "unknown bus"},
		{"taken_by_track", edits.EntityID("bus:drums-grp"), "kick", "already names"},
		{"bad_kind", edits.EntityID("placement:x"), "y", "renameentity takes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := applyProjectIntents(t, src, &edits.RenameEntity{Entity: tc.entity, Name: tc.next})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
