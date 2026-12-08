package render

import (
	"math"
	"strings"
	"testing"
)

// trackCompSource is four bars at 120 BPM of a sustained chord through one
// compressor with a fixed makeup, so each bar's level shows the compressor's
// gain reduction. Each bar opens and ends with a rest, and the lane steps on
// the downbeat, between the last chord's tail and the next chord's start. A
// step under a sounding chord leaves its first milliseconds, the loudest, under
// the old threshold while the 5 ms smoothing and the attack catch up, which
// moves a bar by up to 0.03 dB against a static render (measured on bars 3 and
// 4 with the chord on the downbeat: 0.019 and 0.028 dB).
const trackCompSource = `cicada 2
tempo 120
fx glue comp { threshold = THRESHOLD ratio = 4 attack = 1ms release = 10ms makeup = 0dB }
track keys poly_keys { octave = 3 insert = glue }
pattern chord { . [1 3 5] - - - - - . . [1 3 5] - - - - - . . [1 3 5] - - - - - . . [1 3 5] - - - - - . }
scene main { keys = chord }
LANE
song { main*4 }
`

func trackCompScore(t *testing.T, threshold, lane string) string {
	t.Helper()
	return strings.NewReplacer("THRESHOLD", threshold, "LANE\n", lane).Replace(trackCompSource)
}

// A lane on glue.threshold from 0 dB to -30 dB, one step a bar, renders each
// bar as the compressor with that threshold held for the whole song, to within
// 0.01 dB RMS, and the bars fall by the compression each threshold adds.
func TestTrackCompThresholdLaneEqualsFourStaticRenders(t *testing.T) {
	values := []string{"0dB", "-10dB", "-20dB", "-30dB"}
	var lane strings.Builder
	lane.WriteString("automate glue.threshold {\n  @1.1.1 0dB\n")
	for bar, v := range values[1:] {
		lane.WriteString("  @" + string(rune('2'+bar)) + ".1.1 " + v + " step\n")
	}
	lane.WriteString("}\n")
	laned := parseCacheScore(t, trackCompScore(t, "0dB", lane.String()), 2)
	if reason := scheduledEngineReason(laned, Options{}); reason != "serial track effects" {
		t.Fatalf("a track compressor lane routes to the engine for %q", reason)
	}
	got := barLevelsDB(t, masterFadeRender(t, laned, Options{}), 4)
	for bar := 1; bar < 4; bar++ {
		if got[bar] >= got[bar-1]-0.3 {
			t.Errorf("bar %d is %.3f dB, not under bar %d at %.3f dB: the gain reduction did not rise", bar+1, got[bar], bar, got[bar-1])
		}
	}
	for bar, v := range values {
		static := parseCacheScore(t, trackCompScore(t, v, ""), 2)
		want := barLevelsDB(t, masterFadeRender(t, static, Options{}), 4)[bar]
		t.Logf("bar %d at %s: lane %.4f dB, static %.4f dB, difference %.5f dB", bar+1, v, got[bar], want, got[bar]-want)
		if math.Abs(got[bar]-want) > 0.01 {
			t.Errorf("bar %d: the lane renders %.4f dB, the static %s render %.4f dB; they differ by more than 0.01 dB", bar+1, got[bar], v, want)
		}
	}
}

// A lane that holds the authored threshold renders the same bytes as the score
// with no lane: moving a control to the value it already has changes nothing.
func TestTrackCompHeldLaneEqualsTheStaticRender(t *testing.T) {
	held := parseCacheScore(t, trackCompScore(t, "-20dB", "automate glue.threshold {\n  @1.1.1 -20dB\n}\n"), 2)
	static := parseCacheScore(t, trackCompScore(t, "-20dB", ""), 2)
	a, b := masterFadeRender(t, held, Options{}), masterFadeRender(t, static, Options{})
	if len(a) != len(b) {
		t.Fatalf("lengths %d and %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("the held lane differs from the static render at byte %d", i)
		}
	}
}
