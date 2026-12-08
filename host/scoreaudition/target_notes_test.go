package scoreaudition

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

// A target note names an action only when the score holds the thing to act
// on, and two notes never advise opposite things for one band. These tests
// cover every template of buildTargetNotes. The deep-house starter of the
// skill audit had no compressor and printed "ease bus compression".

func targetFor(t *testing.T, name string) GenreTarget {
	t.Helper()
	target, ok := LookupTarget(name)
	if !ok {
		t.Fatalf("no %s target", name)
	}
	return target
}

// flatBands is a comparison whose bands all match the target.
func flatBands() []ReferenceBandDelta {
	names := []string{"sub", "low", "bass", "low_mid", "mid", "presence", "air"}
	bands := make([]ReferenceBandDelta, len(names))
	for i, name := range names {
		bands[i] = ReferenceBandDelta{Band: name, LowHz: bandEdgesHz[i], HighHz: bandEdgesHz[i+1]}
	}
	return bands
}

func closeComparison() *ReferenceComparison {
	return &ReferenceComparison{
		IntegratedLUFS:    ReferenceMetric{Song: ptr(-10), Reference: ptr(-10), Delta: ptr(0)},
		LoudnessRangeLU:   ReferenceMetric{Song: ptr(5), Reference: ptr(5), Delta: ptr(0)},
		TruePeakDBTP:      ReferenceMetric{Song: ptr(-1), Reference: ptr(-1), Delta: ptr(0)},
		CentroidHz:        ReferenceMetric{Song: ptr(1350), Reference: ptr(1350), Delta: ptr(0)},
		StereoCorrelation: ReferenceMetric{Song: ptr(0.6), Reference: ptr(0.6), Delta: ptr(0)},
		Bands:             flatBands(),
	}
}

func noteText(notes []string) string { return strings.Join(notes, "\n") }

func TestTargetNotesLoudnessNameActionsOnlyWithTheThing(t *testing.T) {
	target := targetFor(t, "house")
	limiter := mixProcessing{Limiters: []string{"ceil"}}

	quiet := closeComparison()
	quiet.IntegratedLUFS = ReferenceMetric{Song: ptr(-19.5), Reference: ptr(-9.5), Delta: ptr(-10)}
	got := noteText(buildTargetNotes(quiet, target, mixProcessing{}))
	if !strings.Contains(got, "10.0 LU quieter") || !strings.Contains(got, "--loudness") || strings.Contains(got, "master drive") {
		t.Errorf("quieter note: %s", got)
	}

	loud := closeComparison()
	loud.IntegratedLUFS = ReferenceMetric{Song: ptr(-6), Reference: ptr(-9.5), Delta: ptr(3.5)}
	without := noteText(buildTargetNotes(loud, target, mixProcessing{}))
	if !strings.Contains(without, "3.5 LU louder") || strings.Contains(without, "limiter") {
		t.Errorf("louder note without a limiter must not name one: %s", without)
	}
	with := noteText(buildTargetNotes(loud, target, limiter))
	if !strings.Contains(with, "ease the input of master limiter ceil") {
		t.Errorf("louder note with a limiter must name it: %s", with)
	}

	peak := closeComparison()
	peak.TruePeakDBTP = ReferenceMetric{Song: ptr(0.2), Reference: ptr(-1), Delta: ptr(1.2)}
	without = noteText(buildTargetNotes(peak, target, mixProcessing{}))
	if !strings.Contains(without, "exceeds the house ceiling") || !strings.Contains(without, "the score has no master limiter") || strings.Contains(without, "lower the ceiling") {
		t.Errorf("true peak note without a limiter: %s", without)
	}
	with = noteText(buildTargetNotes(peak, target, limiter))
	if !strings.Contains(with, "lower the ceiling of master limiter ceil") || strings.Contains(with, "no master limiter") {
		t.Errorf("true peak note with a limiter: %s", with)
	}
}

func TestTargetNotesRangeNameProcessorsOnlyWhenScoreHasThem(t *testing.T) {
	target := targetFor(t, "house")
	narrow := closeComparison()
	narrow.LoudnessRangeLU = ReferenceMetric{Song: ptr(0.3), Reference: ptr(4.5), Delta: ptr(-4.2)}
	wide := closeComparison()
	wide.LoudnessRangeLU = ReferenceMetric{Song: ptr(8), Reference: ptr(4.5), Delta: ptr(3.5)}

	for _, forbidden := range []string{"compress", "limiter", "glue", "bus", "ease", "tighten"} {
		for name, c := range map[string]*ReferenceComparison{"narrow": narrow, "wide": wide} {
			got := strings.ToLower(noteText(buildTargetNotes(c, target, mixProcessing{})))
			if strings.Contains(got, forbidden) {
				t.Errorf("%s range note with no compressor or limiter says %q: %s", name, forbidden, got)
			}
		}
	}
	got := noteText(buildTargetNotes(narrow, target, mixProcessing{}))
	if !strings.Contains(got, "Loudness range is 4.2 LU narrower than the house target (0.3 vs 4.5 LU).") {
		t.Errorf("narrow range note must state the difference and stop: %s", got)
	}

	both := mixProcessing{Compressors: []string{"glue"}, Limiters: []string{"ceil"}}
	got = noteText(buildTargetNotes(narrow, target, both))
	if !strings.Contains(got, "compressor glue and master limiter ceil") {
		t.Errorf("narrow range note must name the compressor and limiter the score has: %s", got)
	}
	got = noteText(buildTargetNotes(narrow, target, mixProcessing{Limiters: []string{"ceil"}}))
	if !strings.Contains(got, "master limiter ceil") || strings.Contains(got, "compressor") {
		t.Errorf("narrow range note with only a limiter: %s", got)
	}
	got = noteText(buildTargetNotes(wide, target, mixProcessing{Limiters: []string{"ceil"}}))
	if strings.Contains(got, "limiter") || strings.Contains(got, "narrow it") {
		t.Errorf("a limiter does not narrow a wide range; the note must not name it: %s", got)
	}
	got = noteText(buildTargetNotes(wide, target, mixProcessing{Compressors: []string{"glue", "pump"}}))
	if !strings.Contains(got, "the score's compressors glue, pump can narrow it") {
		t.Errorf("wide range note must name the compressors: %s", got)
	}
}

// TestTargetNotesNeverAdviseOppositeThingsForTheSub is the contradiction of
// the skill audit: the sub band 10 dB leaner than the target, and a note that
// told the writer to trim sub and low buildup because they outweigh the upper
// bands.
func TestTargetNotesNeverAdviseOppositeThingsForTheSub(t *testing.T) {
	target := targetFor(t, "house")
	c := closeComparison()
	set := func(tilts ...float64) {
		for i, tilt := range tilts {
			c.Bands[i].TiltDeltaDB = tilt
		}
	}
	// sub -10 and low +3.3 against presence and air 9.5 dB under.
	set(-10, 3.3, -2.1, -1.3, -3.8, -9.5, -9.5)
	got := noteText(buildTargetNotes(c, target, mixProcessing{}))
	if !strings.Contains(got, "Tonal balance: sub (20-40 Hz) is 10.0 dB leaner") {
		t.Fatalf("the sub band note is missing: %s", got)
	}
	for _, forbidden := range []string{"trim", "buildup", "bolster", "outweighs", "weigh"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("a note advises or states the opposite of the sub band note (%q): %s", forbidden, got)
		}
	}

	// The weight note still prints when no band note disagrees with it.
	set(-0.5, -0.5, 0, 0, 5, 5, 0)
	got = noteText(buildTargetNotes(c, target, mixProcessing{}))
	if !strings.Contains(got, "Sub and low weigh 5.5 dB less against mid and presence than in the house target.") {
		t.Errorf("the weight note is missing: %s", got)
	}
	set(5, 5, 0, 0, -0.5, -0.5, 0)
	got = noteText(buildTargetNotes(c, target, mixProcessing{}))
	if !strings.Contains(got, "Sub and low weigh 5.5 dB more against mid and presence than in the house target.") || strings.Contains(got, "trim") {
		t.Errorf("the heavier weight note: %s", got)
	}
	// A sub band note that points the other way hides the weight note.
	set(-9, 6, 0, 0, -0.5, -0.5, 0)
	got = noteText(buildTargetNotes(c, target, mixProcessing{}))
	if strings.Contains(got, "weigh") {
		t.Errorf("a weight note contradicts the sub band note: %s", got)
	}
}

func TestTargetNotesCentroidAndStereoStateTheDifferenceOnly(t *testing.T) {
	target := targetFor(t, "house")
	c := closeComparison()
	c.CentroidHz = ReferenceMetric{Song: ptr(3644), Reference: ptr(1450), Delta: ptr(2194)}
	c.StereoCorrelation = ReferenceMetric{Song: ptr(1.0), Reference: ptr(0.65), Delta: ptr(0.35)}
	got := noteText(buildTargetNotes(c, target, mixProcessing{}))
	for _, want := range []string{"Spectral centroid is 3644 Hz, above the 1450 Hz of the house target.", "Stereo image is narrower than the house target (correlation 1.00 vs 0.65)."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"soften", "shelving", "widen", "pads", "keys", "returns", "anchor"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("note names %q, which the measures cannot know the score has: %s", forbidden, got)
		}
	}

	c.CentroidHz = ReferenceMetric{Song: ptr(800), Reference: ptr(1450), Delta: ptr(-650)}
	c.StereoCorrelation = ReferenceMetric{Song: ptr(0.2), Reference: ptr(0.65), Delta: ptr(-0.45)}
	got = noteText(buildTargetNotes(c, target, mixProcessing{}))
	for _, want := range []string{"Spectral centroid is 800 Hz, below the 1450 Hz of the house target.", "Stereo image is wider than the house target (correlation 0.20 vs 0.65)."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"open filter", "presence/air", "anchor", "kick"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("note names %q: %s", forbidden, got)
		}
	}
}

// TestAnalyzeTargetNotesNameOnlyWhatTheScoreHolds renders a score with no
// compressor and no limiter and one with both, and reads the notes the report
// carries for each.
func TestAnalyzeTargetNotesNameOnlyWhatTheScoreHolds(t *testing.T) {
	const base = `cicada 2
tempo 124
key a minor
%s
track bass acid { octave = 2 level = -6dB }
track keys piano { octave = 4 level = -10dB }
pattern line { 1 . . 1 5, . 1 . 1 . . 1 6, . 5, . }
pattern chords { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene main { bass = line keys = chords }
song { main*2 }
`
	notesOf := func(declarations string) string {
		score, diagnostics := notation.Parse([]byte(strings.Replace(base, "%s", declarations, 1)))
		for _, d := range diagnostics {
			if d.Severity == "error" {
				t.Fatalf("parse: %s", d.Error())
			}
		}
		a, err := Analyze(score, Options{Target: "house", Peaks: 2, NoBands: true, TempDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		return strings.ToLower(strings.Join(a.Report.Reference.Notes, "\n"))
	}
	plain := notesOf("")
	for _, forbidden := range []string{"compress", "limiter", "glue", "ease bus"} {
		if strings.Contains(plain, forbidden) {
			t.Errorf("a score with no compressor or limiter got a note naming %q:\n%s", forbidden, plain)
		}
	}
	// With a master limiter and a music-bus compressor the score may be named.
	declared := notesOf("fx glue comp { threshold = -20dB ratio = 3 }\nfx ceil limiter { ceiling = -1dBTP lookahead = 3ms release = 100ms }\nbus music { insert = glue }\nmaster { insert = ceil }")
	if strings.Contains(declared, "ease bus compression") {
		t.Errorf("the old generic wording came back:\n%s", declared)
	}
}
