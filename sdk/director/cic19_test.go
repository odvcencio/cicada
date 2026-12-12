package director

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

func cic19Surface(setup []cmd.Command, capabilities uint32) Surface {
	s := testSurface()
	s.Setup = setup
	s.Capabilities = capabilities
	return s
}

func TestCIC19SurfaceSetupMatchesCommandValidation(t *testing.T) {
	drawbar := func(value float32) cmd.Command {
		return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamKeysOrganDrawbar1), Arg0: math.Float32bits(value)}
	}
	spatial := cmd.Command{Op: cmd.OpSetTrackPosition, Track: 0, Index: 1}
	cases := []struct {
		name string
		s    Surface
		ok   bool
	}{
		{"integral drawbar", cic19Surface([]cmd.Command{drawbar(3)}, 0), true},
		{"fractional drawbar", cic19Surface([]cmd.Command{drawbar(3.5)}, 0), false},
		{"reserved cue", cic19Surface([]cmd.Command{{Op: cmd.OpCue, Track: 255}}, 0), false},
		{"reserved retire", cic19Surface([]cmd.Command{{Op: cmd.OpRetire, Track: 255}}, 0), false},
		{"reserved setloop", cic19Surface([]cmd.Command{{Op: cmd.OpSetLoop, Track: 255}}, 0), false},
		{"scene binding", cic19Surface([]cmd.Command{{Op: cmd.OpSetSceneBinding, Track: 255, Arg0: 1 | 2<<8 | 3<<16}}, 0), true},
		{"spatial without capability", cic19Surface([]cmd.Command{spatial}, 0), false},
		{"spatial with capability", cic19Surface([]cmd.Command{spatial}, cmd.CapabilitySpatial), true},
		{"live group without capability", cic19Surface([]cmd.Command{{Op: cmd.OpBindNoteGroup, Track: 0, Index: 7, Arg0: 9}}, 0), false},
		{"live group with capability", cic19Surface([]cmd.Command{{Op: cmd.OpBindNoteGroup, Track: 0, Index: 7, Arg0: 9}}, cmd.CapabilityLiveGroups), true},
		{"track out of range", cic19Surface([]cmd.Command{{Op: cmd.OpNoteOn, Track: 3, Arg0: 45}}, 0), false},
		{"global on track", cic19Surface([]cmd.Command{{Op: cmd.OpPlay, Track: 0}}, 0), false},
		{"negative tick", cic19Surface([]cmd.Command{{Op: cmd.OpPlay, Track: 255, Tick: -1}}, 0), false},
	}
	for _, tc := range cases {
		if err := tc.s.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: Validate err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}
