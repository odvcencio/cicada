//go:build !tinygo

package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
)

// A portable image has no insert slots: the encoder refuses a lane, a scene
// setting and a macro mapping on any of the 48 rows, and the host's own
// function for the same question (PortableControlRefusal) agrees, so
// browsercontrol cannot register one.
func TestEncodeRefusesInsertSlots(t *testing.T) {
	const want = "portable images do not support live insert controls; play and render the score natively"
	base := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 1, BPMMilli: 120000}
	base.Track[0].Kind = engine.VoiceAcid
	if _, err := Encode(base); err != nil {
		t.Fatalf("the fixture without a slot is refused: %v", err)
	}
	for stage := 0; stage < 8; stage++ {
		for control := 0; control < 6; control++ {
			trackID, ok := engine.InsertSlotParam(stage, control)
			if !ok {
				t.Fatalf("no slot %d %d", stage, control)
			}
			busID, _ := engine.InsertBusSlotParam(stage, control)
			for _, id := range []kernel.ParamID{trackID, busID} {
				if got := PortableControlRefusal(id); got != want {
					t.Errorf("PortableControlRefusal(s%d.c%d) = %q", stage, control, got)
				}
				lane := base
				lane.Automation = []cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: uint16(id)}}
				macro := base
				macro.MacroMappings = []engine.MacroMapping{{Macro: 0, Track: 0, Param: uint16(id), Min: 0, Max: 1}}
				route := base
				route.Routes = []engine.RouteSpec{{Param: uint16(id), Track: 0}}
				scene := base
				scene.Scenes = []engine.Scene{{Settings: []engine.SceneSetting{{Track: 0, ID: id, Value: 1}}}}
				scene.Song = []engine.SongEntry{{Scene: 0, Bars: 1}}
				for name, cfg := range map[string]engine.Config{"lane": lane, "macro": macro, "route": route, "scene setting": scene} {
					if _, err := Encode(cfg); err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("%s on s%d.c%d: %v", name, stage, control, err)
					}
				}
			}
		}
	}
	// The row just before the first slot, and the one after the last, are not slots.
	if got := PortableControlRefusal(kernel.ParamTrackCompGain); strings.Contains(got, "insert controls") {
		t.Errorf("the by-kind compressor row says %q", got)
	}
}

// A track scene that sets a live track EQ row and a compressor row keeps the
// refusal it had before bus slots: the first setting's, the EQ's. The early
// native-only check is for bus-scoped rows only.
func TestEncodeTrackSceneKeepsItsFirstRefusal(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 1, BPMMilli: 120000}
	cfg.Track[0].Kind = engine.VoiceAcid
	cfg.Scenes = []engine.Scene{{Settings: []engine.SceneSetting{
		{Track: 0, ID: kernel.ParamTrackEqFrequency, Value: 300},
		{Track: 0, ID: kernel.ParamTrackCompThreshold, Value: -12},
	}}}
	cfg.Song = []engine.SongEntry{{Scene: 0, Bars: 1}}
	_, err := Encode(cfg)
	if err == nil || !strings.Contains(err.Error(), "live track EQ or drive controls") {
		t.Fatalf("%v", err)
	}
}
