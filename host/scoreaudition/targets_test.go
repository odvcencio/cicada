package scoreaudition

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestValidTargetGenresAndProfiles(t *testing.T) {
	got := ValidTargetGenres()
	want := []string{"acoustic", "ambient", "house", "jungle", "lofi", "neosoul", "synthpop", "techno", "trap", "ukg"}
	if !slices.Equal(got, want) {
		t.Fatalf("ValidTargetGenres() = %v, want %v", got, want)
	}
	for _, name := range want {
		target, ok := LookupTarget(" " + strings.ToUpper(name) + " ")
		if !ok {
			t.Fatalf("LookupTarget(%q) returned false", name)
		}
		if target.Name != name || target.Summary == "" {
			t.Errorf("target %q metadata: %+v", name, target)
		}
		var powerSum float64
		for _, relDB := range target.BandsRelativeDB {
			powerSum += math.Pow(10, relDB/10)
		}
		if powerSum < 0.90 || powerSum > 1.05 {
			t.Errorf("%s 7-band power sum = %.3f, want within [0.90, 1.05]", name, powerSum)
		}
		expectedMonoDelta := 10 * math.Log10((1+target.StereoCorrelation)/2)
		if math.Abs(target.MonoVsStereoDB-expectedMonoDelta) > 0.2 {
			t.Errorf("%s MonoVsStereoDB = %.2f, expected ~%.2f from correlation %.2f", name, target.MonoVsStereoDB, expectedMonoDelta, target.StereoCorrelation)
		}
	}
}

func TestAnalyzeTargetValidation(t *testing.T) {
	score, diags := notation.Parse([]byte("cicada 2\ntitle \"T\"\ntempo 120\nkey c minor\ntrack bass acid {}\npattern p { 1 . }\nscene m { bass = p }\nsong { m }\n"))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}

	_, err := Analyze(score, Options{Against: "ref.wav", Target: "ukg", NoBands: true})
	var targetErr *TargetError
	if !errors.As(err, &targetErr) || targetErr.Code != "usage" {
		t.Fatalf("expected TargetError(usage) when both Against and Target set, got %v", err)
	}

	_, err = Analyze(score, Options{Target: "dubstep", NoBands: true})
	if !errors.As(err, &targetErr) || targetErr.Code != "unknown_target" {
		t.Fatalf("expected TargetError(unknown_target), got %v", err)
	}
	wantList := "acoustic, ambient, house, jungle, lofi, neosoul, synthpop, techno, trap, ukg"
	if !strings.Contains(err.Error(), wantList) {
		t.Fatalf("unknown target error %q does not list sorted valid genres %q", err.Error(), wantList)
	}
}

func TestAnalyzeAgainstBuiltinTargets(t *testing.T) {
	score, diags := notation.Parse([]byte(`cicada 2
title "Target Test"
tempo 132
key g minor
track drums drums { level = -4dB }
track bass acid { octave = 2 cutoff = 800Hz level = -4dB }
track keys piano { octave = 4 level = -8dB }
pattern beat drums {
  bd: X... ..X. .... .X..
  sd: .... X... .... X...
  ch: ..x. ..x. ..x. ..x.
}
pattern bassline { 1 . . 1 5, . 1 . 1 . . 1 6, . 5, . }
pattern chords { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene main { drums = beat bass = bassline keys = chords }
song { main*2 }
`))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}

	for _, genre := range ValidTargetGenres() {
		a, err := Analyze(score, Options{Target: genre, Peaks: 2, NoBands: true, TempDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Analyze(Target=%q) failed: %v", genre, err)
		}
		ref := a.Report.Reference
		if ref == nil {
			t.Fatalf("Target=%q: Report.Reference is nil", genre)
		}
		if ref.Path != "builtin:"+genre {
			t.Errorf("Target=%q: Path = %q, want %q", genre, ref.Path, "builtin:"+genre)
		}
		if len(ref.Bands) != numBands {
			t.Fatalf("Target=%q: got %d bands, want %d", genre, len(ref.Bands), numBands)
		}
		for i, b := range ref.Bands {
			if b.Band != bandNames[i] {
				t.Errorf("Target=%q: band[%d] = %q, want %q", genre, i, b.Band, bandNames[i])
			}
			wantTilt := round(b.SongRelativeDB-b.ReferenceRelativeDB, 1)
			if math.Abs(b.TiltDeltaDB-wantTilt) > 0.15 {
				t.Errorf("Target=%q band %s: TiltDeltaDB %.1f vs SongRelative %.1f - RefRelative %.1f", genre, b.Band, b.TiltDeltaDB, b.SongRelativeDB, b.ReferenceRelativeDB)
			}
		}
		if len(ref.Notes) == 0 {
			t.Errorf("Target=%q: expected non-empty Notes", genre)
		}
	}

	a, err := Analyze(score, Options{Target: "UKG", Peaks: 2, NoBands: true, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Analyze(Target=UKG) failed: %v", err)
	}
	var txt strings.Builder
	a.Report.WriteText(&txt)
	if !strings.Contains(txt.String(), "target comparison (ukg — UK Garage / 2-step):") {
		t.Fatalf("text report missing target header:\n%s", txt.String())
	}
}

func TestBuildTargetNotesDiagnostics(t *testing.T) {
	target, ok := LookupTarget("ukg")
	if !ok {
		t.Fatal("missing ukg target")
	}

	// Well-matched comparison produces the close match summary.
	matched := &ReferenceComparison{
		IntegratedLUFS:    ReferenceMetric{Song: ptr(-10.2), Reference: ptr(-10.0), Delta: ptr(-0.2)},
		LoudnessRangeLU:   ReferenceMetric{Song: ptr(5.2), Reference: ptr(5.0), Delta: ptr(0.2)},
		TruePeakDBTP:      ReferenceMetric{Song: ptr(-1.0), Reference: ptr(-1.0), Delta: ptr(0.0)},
		CentroidHz:        ReferenceMetric{Song: ptr(1380), Reference: ptr(1350), Delta: ptr(30)},
		StereoCorrelation: ReferenceMetric{Song: ptr(0.60), Reference: ptr(0.62), Delta: ptr(-0.02)},
		Bands: []ReferenceBandDelta{
			{Band: "sub", LowHz: 20, HighHz: 40, TiltDeltaDB: -0.5},
			{Band: "low", LowHz: 40, HighHz: 80, TiltDeltaDB: 0.4},
			{Band: "bass", LowHz: 80, HighHz: 160, TiltDeltaDB: 0.1},
			{Band: "low_mid", LowHz: 160, HighHz: 400, TiltDeltaDB: -0.3},
			{Band: "mid", LowHz: 400, HighHz: 1600, TiltDeltaDB: 0.2},
			{Band: "presence", LowHz: 1600, HighHz: 5000, TiltDeltaDB: -0.4},
			{Band: "air", LowHz: 5000, HighHz: 20000, TiltDeltaDB: 0.3},
		},
	}
	notes := buildTargetNotes(matched, target, mixProcessing{})
	if len(notes) != 1 || !strings.Contains(notes[0], "Close overall match") {
		t.Fatalf("expected close match note, got %v", notes)
	}

	// Mismatched mix triggers loudness, peak, LRA, low-vs-mid tilt, brightness, and width notes.
	skewed := &ReferenceComparison{
		IntegratedLUFS:    ReferenceMetric{Song: ptr(-14.5), Reference: ptr(-10.0), Delta: ptr(-4.5)},
		LoudnessRangeLU:   ReferenceMetric{Song: ptr(2.0), Reference: ptr(5.0), Delta: ptr(-3.0)},
		TruePeakDBTP:      ReferenceMetric{Song: ptr(0.2), Reference: ptr(-1.0), Delta: ptr(1.2)},
		CentroidHz:        ReferenceMetric{Song: ptr(2900), Reference: ptr(1350), Delta: ptr(1550)},
		StereoCorrelation: ReferenceMetric{Song: ptr(0.95), Reference: ptr(0.62), Delta: ptr(0.33)},
		Bands: []ReferenceBandDelta{
			{Band: "sub", LowHz: 20, HighHz: 40, TiltDeltaDB: -6.0},
			{Band: "low", LowHz: 40, HighHz: 80, TiltDeltaDB: -5.0},
			{Band: "bass", LowHz: 80, HighHz: 160, TiltDeltaDB: -1.0},
			{Band: "low_mid", LowHz: 160, HighHz: 400, TiltDeltaDB: 0.5},
			{Band: "mid", LowHz: 400, HighHz: 1600, TiltDeltaDB: 3.5},
			{Band: "presence", LowHz: 1600, HighHz: 5000, TiltDeltaDB: 4.5},
			{Band: "air", LowHz: 5000, HighHz: 20000, TiltDeltaDB: 5.5},
		},
	}
	skewNotes := strings.Join(buildTargetNotes(skewed, target, mixProcessing{}), "\n")
	for _, want := range []string{"quieter", "True peak", "Loudness range is 3.0 LU narrower", "Sub and low weigh", "Spectral centroid", "Stereo image is narrower"} {
		if !strings.Contains(skewNotes, want) {
			t.Errorf("expected note containing %q, got:\n%s", want, skewNotes)
		}
	}
}

func ptr(v float64) *float64 { return &v }
