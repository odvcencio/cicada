package paramdefs

import (
	"bytes"
	"strings"
	"testing"
)

// The 48 slot rows are the last 48 rows of the registry, in stage and control
// order: they are append-only and their order is a published interface.
func TestInsertSlotRowsAreTheLastRowsInOrder(t *testing.T) {
	first := len(Registry) - InsertSlotStages*InsertSlotControls
	for stage := 0; stage < InsertSlotStages; stage++ {
		for control := 0; control < InsertSlotControls; control++ {
			i := first + stage*InsertSlotControls + control
			d := Registry[i]
			if d.ID != InsertSlotID(stage, control) || !IsInsertSlot(d) || d.Scope != "track" || len(d.Voices) != 0 || !d.Live || !d.Automatable ||
				d.Min != -100000 || d.Max != 100000 || d.Default != 0 || d.Curve != "linear" || d.SmoothingMS != 5 || d.Path != "insert_s"+string(rune('0'+stage))+"_c"+string(rune('0'+control)) {
				t.Errorf("row %d: %+v", i, d)
			}
		}
	}
	// The row before the slots is the last by-kind compressor row, unchanged in place.
	if Registry[first-1].ID != "track.comp.gain" || first != 254 {
		t.Errorf("the slots start at row %d after %s", first, Registry[first-1].ID)
	}
	for i, d := range Registry[:first] {
		if IsInsertSlot(d) {
			t.Errorf("row %d is a slot before the slots", i)
		}
	}
}

// Each build holds the slots as the tables say: the core table stops before the
// keyboard rows (so no slot id is in range there), and the keyboard and
// track-effects tables hold an empty row for each slot, so an id from an image
// or a command is unknown there.
func TestGeneratedTablesHoleTheInsertSlots(t *testing.T) {
	core, err := GenerateKernelCore()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(core, []byte("insert.track")) || bytes.Count(core, []byte("\n\t{")) != keysSplit() {
		t.Errorf("the core table has %d rows, want %d and no slot", bytes.Count(core, []byte("\n\t{")), keysSplit())
	}
	for name, generate := range map[string]func() ([]byte, error){"keys": GenerateKernelKeys, "trackfx": GenerateKernelTrackFX} {
		table, err := generate()
		if err != nil {
			t.Fatal(err)
		}
		rows := strings.Split(string(table), "\n")
		var body []string
		for _, line := range rows {
			if t := strings.TrimSpace(line); strings.HasPrefix(t, "{") && strings.HasSuffix(t, "},") {
				body = append(body, t)
			}
		}
		if len(body) != len(Registry) {
			t.Fatalf("%s: %d rows, want %d", name, len(body), len(Registry))
		}
		for i := len(Registry) - InsertSlotStages*InsertSlotControls; i < len(Registry); i++ {
			if body[i] != "{}," {
				t.Errorf("%s: slot row %d is %s, want an empty row", name, i, body[i])
			}
		}
	}
	native, err := GenerateKernelNative()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(native, []byte(`"insert.track.`)) != InsertSlotStages*InsertSlotControls {
		t.Error("the native table does not hold all 48 slot rows")
	}
}

// Every refusal text names the effect and the setting, and the live-kinds list
// matches the table.
func TestInsertRefusalTexts(t *testing.T) {
	if got := InsertLiveKinds(); got != "eq, drive, comp, ampcab, chorus, delay and reverb" {
		t.Errorf("live kinds: %s", got)
	}
	for _, text := range []string{
		InsertKindRefusal("chop", "gate"), InsertSettingRefusal("sweep", "eq", "type"), InsertOwnerRefusal("glue", []string{"chords", "bass"}),
		InsertTwiceRefusal("sweep", "pad"), InsertMusicBusRefusal("glue"),
	} {
		if text == "" || strings.Contains(text, "%!") {
			t.Errorf("bad text %q", text)
		}
	}
	if got := InsertOwnerRefusal("glue", []string{"chords", "bass"}); got != "effect glue is inserted on tracks chords and bass; a live control needs one owner. Declare one effect for each track" {
		t.Errorf("owner text %q", got)
	}
	if got := InsertSettingRefusal("sweep", "eq", "type"); !strings.HasPrefix(got, "sweep.type cannot change while the score plays") || !strings.HasSuffix(got, "the live eq settings are frequency, q and gain of band 1") {
		t.Errorf("setting text %q", got)
	}
	// Each kind that is not live says why, with a reason that names the setting
	// that cannot move.
	for kind, reason := range fixedKindReasons {
		if !strings.Contains(InsertKindRefusal("x", kind), reason) {
			t.Errorf("%s: the refusal lacks its reason", kind)
		}
	}
}
