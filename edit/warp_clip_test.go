package edit_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestWarpClip(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 6bars")
	req := func(text string) string {
		return fmt.Sprintf(`{"kind":"warpclip","entity":"clip:voice","map":%q}`, text)
	}
	first, err := applyMeterIntent(t, src, req("10000:12000,475200:530000"))
	if err != nil {
		t.Fatal(err)
	}
	assertOneUndo(t, src, first)
	timelineSourceHas(t, first.Source, `warp = "10000:12000,475200:530000"`, "start=4800frames", "gain=-2dB")
	next, err := applyMeterIntent(t, string(first.Source), req("475200:360000"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(next.Source), "warp") != 1 {
		t.Fatal(string(next.Source))
	}
	off, err := applyMeterIntent(t, string(next.Source), req("off"))
	if err != nil || strings.Contains(string(off.Source), "warp") {
		t.Fatal(err)
	}
	for _, bad := range []string{"off", "480000:400000", "12:60,475200:475200", "300:300,100:100,475200:475200", "475200:90000"} {
		if _, err := applyMeterIntent(t, src, req(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// A split in the stretched tail shares the original warp and skips output frames.
	split, err := applyMeterIntent(t, string(first.Source), `{"kind":"splitclip","entity":"placement:take","attick":19200}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, split.Source, "offset = 480000frames")
}
