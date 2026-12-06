package controls_test

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/controls"
)

// The catalog says a convolution works as a master, track or bus insert and
// lists mix and partition. These tests check the track and bus placement at
// the edge of each range, and the refusals the catalog's note promises.
func convolutionInsertScore(setting, place string) string {
	drums := "pattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
	switch place {
	case "bus":
		return "cicada 2\ntempo 120\nfx e convolution { " + setting + " }\nbus room { out = master insert = e }\ntrack t drums { out = room }\n" + drums
	}
	return "cicada 2\ntempo 120\nfx e convolution { " + setting + " }\ntrack t drums { insert = e }\n" + drums
}

func TestCatalogDescribesConvolutionAsAnInsert(t *testing.T) {
	owner, ok := controls.All().Owner("convolution")
	if !ok {
		t.Fatal("convolution is not in the catalog")
	}
	for _, want := range []string{"track", "bus", "master"} {
		if !strings.Contains(owner.Meaning, want) {
			t.Errorf("owner meaning %q does not say %q", owner.Meaning, want)
		}
	}
	for _, want := range []string{"only a preset works", "at most 4", "latency"} {
		if !strings.Contains(owner.Note, want) {
			t.Errorf("owner note does not say %q: %s", want, owner.Note)
		}
	}
}

func TestConvolutionInsertRangesAtTheEdges(t *testing.T) {
	for _, place := range []string{"track", "bus"} {
		for _, tc := range []struct {
			setting string
			want    string // empty means accepted
		}{
			{"preset = hall", ""},
			{"preset = spring mix = 0 partition = 64frames", ""},
			{"preset = plate mix = 1 partition = 2048frames", ""},
			{"preset = room mix = 1.01", "convolution mix must be 0 to 1"},
			{"preset = room partition = 32frames", "convolution partition"},
			{"preset = room partition = 4096frames", "convolution partition"},
			{"preset = room partition = 96frames", "convolution partition"},
			{"preset = cathedral", "preset must be one of hall, plate, room, chamber, spring"},
			{"asset = ir", "takes a preset"},
		} {
			errs := build(convolutionInsertScore(tc.setting, place))
			joined := strings.Join(errs, "\n")
			if tc.want == "" && len(errs) > 0 {
				t.Errorf("%s insert %q refused: %s", place, tc.setting, joined)
			}
			if tc.want != "" && !strings.Contains(joined, tc.want) {
				t.Errorf("%s insert %q: got %q, want it to contain %q", place, tc.setting, joined, tc.want)
			}
		}
	}
}
