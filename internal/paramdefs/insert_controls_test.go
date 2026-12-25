package paramdefs

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The 48 track slot rows (254 to 301) and the 48 group bus slot rows (302 to
// 349) follow the by-kind rows in stage and control order. They are
// append-only and their order is a published interface: R1-7's rows come after
// them and nothing is renumbered.
func TestInsertSlotRowsAreInOrderAfterTheByKindRows(t *testing.T) {
	const trackFirst, busFirst = 254, 302
	if Registry[trackFirst-1].ID != "track.comp.gain" {
		t.Fatalf("the track slots follow %s", Registry[trackFirst-1].ID)
	}
	for _, group := range []struct {
		first      int
		prefix     string
		scope      string
		id         func(stage, control int) string
		descriptor func(string, int, int) (Descriptor, bool)
	}{{trackFirst, "track", "track", InsertSlotID, InsertSlotDescriptor}, {busFirst, "bus", "bus", InsertBusSlotID, InsertBusSlotDescriptor}} {
		for stage := 0; stage < InsertSlotStages; stage++ {
			for control := 0; control < InsertSlotControls; control++ {
				i := group.first + stage*InsertSlotControls + control
				d := Registry[i]
				path := fmt.Sprintf("insert_s%d_c%d", stage, control)
				if d.ID != group.id(stage, control) || !IsInsertSlot(d) || d.Scope != group.scope || len(d.Voices) != 0 || !d.Live || !d.Automatable ||
					d.Min != -100000 || d.Max != 100000 || d.Default != 0 || d.Curve != "linear" || d.SmoothingMS != 5 || d.Path != path || d.Persist != "source" || d.Type != "number" {
					t.Errorf("%s row %d: %+v", group.prefix, i, d)
				}
				if IsInsertBusSlot(d) != (group.scope == "bus") {
					t.Errorf("row %d: IsInsertBusSlot is wrong", i)
				}
			}
		}
	}
	for i, d := range Registry[:trackFirst] {
		if IsInsertSlot(d) {
			t.Errorf("row %d is a slot before the slots", i)
		}
	}
	// Whatever follows the bus rows (R1-7's rows) is not a slot row of either scope.
	for i, d := range Registry[busFirst+InsertSlotStages*InsertSlotControls:] {
		if IsInsertSlot(d) {
			t.Errorf("row %d after the slots is a slot", busFirst+InsertSlotStages*InsertSlotControls+i)
		}
	}
	// The bus descriptor of a kind carries the kind's unit and range on the bus row.
	d, ok := InsertBusSlotDescriptor("eq", 2, 0)
	if !ok || d.ID != "insert.bus.s2.c0" || d.Scope != "bus" || d.Unit != "Hz" || d.Min != 10 || d.Max != 19845 {
		t.Errorf("bus descriptor %+v", d)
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
	if bytes.Contains(core, []byte("insert.")) || bytes.Count(core, []byte("\n\t{")) != keysSplit() {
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
		if len(body) != nativeStudioSplit() {
			t.Fatalf("%s: %d rows, want %d", name, len(body), nativeStudioSplit())
		}
		for i := 254; i < 254+2*InsertSlotStages*InsertSlotControls; i++ {
			if body[i] != "{}," {
				t.Errorf("%s: slot row %d is %s, want an empty row", name, i, body[i])
			}
		}
	}
	native, err := GenerateKernelNative()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(native, []byte(`"insert.track.`)) != InsertSlotStages*InsertSlotControls || bytes.Count(native, []byte(`"insert.bus.`)) != InsertSlotStages*InsertSlotControls {
		t.Error("the native table does not hold all 96 slot rows")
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
