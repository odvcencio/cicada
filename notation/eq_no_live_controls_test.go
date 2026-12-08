package notation

import (
	"strings"
	"testing"
)

const eqNoLiveSentence = "effect duck has no live controls: a dynamic EQ, or an EQ on the mid or side channel, has no live controls"

func eqNoLiveSource(fx, extraScene, live string) string {
	src := "cicada 2\nfx duck eq { " + fx + " }\ntrack kick drums {}\ntrack t acid { insert = duck }\npattern d drums { bd: x... }\npattern p acid { 1 . }\nscene m { kick = d t = p " + extraScene + " }\nsong { m }\n"
	if live != "" {
		src += "live {\n  " + live + "\n}\n"
	}
	return src
}

func messages(source string) string {
	_, ds := Parse([]byte(source))
	var out []string
	for _, d := range ds {
		out = append(out, d.Message)
	}
	return strings.Join(out, "\n")
}

// A scene setting or a macro on a setting of a dynamic EQ, or of an EQ on the
// mid or side channel, that has no row of its own is refused with the sentence
// whose way out is true: the effect has no live controls, so no setting of it
// is a way out. The old sentence named frequency, q and gain of band 1 as live,
// and those are refused on such an EQ too. (frequency, q and gain have rows of
// their own and get the same sentence from the project's resolver:
// project.TestSceneAndMacroOnAnEQWithNoLiveControlsAllSettings.)
func TestSceneAndMacroOnAnEQWithNoLiveControls(t *testing.T) {
	literal := map[string]string{"dyn_attack": "3ms", "dyn_release": "100ms", "dyn_thresh": "-20dB", "type": "peak", "band2_dyn_range": "-3dB"}
	for name, tc := range map[string]struct {
		fx       string
		settings []string
	}{
		"dynamic":   {"type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick dyn_attack = 2ms", []string{"dyn_attack", "dyn_release", "dyn_thresh", "type", "band2_dyn_range"}},
		"threshold": {"type = peak frequency = 300Hz dyn_thresh = -26dB", []string{"dyn_attack", "dyn_thresh"}},
		"side":      {"channel = side type = highpass frequency = 150Hz", []string{"type"}},
		"mid":       {"channel = mid type = peak frequency = 300Hz gain = -2dB", []string{"type"}},
	} {
		for _, setting := range tc.settings {
			value := literal[setting]
			t.Run(name+"/scene/"+setting, func(t *testing.T) {
				got := messages(eqNoLiveSource(tc.fx, "duck."+setting+" = "+value, ""))
				if !strings.Contains(got, eqNoLiveSentence) || strings.Contains(got, "the live eq settings are") {
					t.Fatalf("scene setting duck.%s on a %s EQ:\n%s", setting, name, got)
				}
			})
			if setting == "type" {
				continue // a word has no range for a macro
			}
			t.Run(name+"/macro/"+setting, func(t *testing.T) {
				got := messages(eqNoLiveSource(tc.fx, "", "macro m -> duck."+setting+" "+value+".."+value))
				if !strings.Contains(got, eqNoLiveSentence) || strings.Contains(got, "the live eq settings are") {
					t.Fatalf("macro on duck.%s on a %s EQ:\n%s", setting, name, got)
				}
			})
		}
	}
}

// A static EQ keeps its live settings, so the same scene setting is accepted,
// even when it writes the default dynamic timing.
func TestSceneOnAStaticEQStillWorks(t *testing.T) {
	for _, fx := range []string{"type = peak frequency = 300Hz gain = -2dB", "type = peak frequency = 300Hz gain = -2dB dyn_attack = 5ms"} {
		if got := messages(eqNoLiveSource(fx, "duck.gain = -3dB", "")); strings.Contains(got, "no live controls") {
			t.Errorf("a static EQ (%s) was refused: %s", fx, got)
		}
	}
}
