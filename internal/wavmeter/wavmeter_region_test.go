package wavmeter

import (
	"errors"
	"math"
	"testing"
)

// regionTone is a stereo tone whose level changes halfway, so a region that
// reads the wrong frames shows at once.
func regionTone(rate, seconds int) [][]float64 {
	quiet := sine(rate, float64(seconds), 1000, 0.05, 0, 0)
	loud := sine(rate, float64(seconds), 440, 0.5, 0, 0)
	n := len(quiet)
	left, right := make([]float64, n), make([]float64, n)
	for i := 0; i < n; i++ {
		if i < n/2 {
			left[i], right[i] = quiet[i], quiet[i]
		} else {
			left[i], right[i] = loud[i], loud[i]
		}
	}
	return [][]float64{left, right}
}

func sameReport(t *testing.T, got, want Report) {
	t.Helper()
	if *got.Frames != *want.Frames {
		t.Fatalf("frames %d, want %d", *got.Frames, *want.Frames)
	}
	near(t, "integrated_lufs", got.IntegratedLUFS, *want.IntegratedLUFS, 1e-9)
	near(t, "true_peak_dbtp", got.TruePeakDBTP, *want.TruePeakDBTP, 1e-9)
	near(t, "sample_peak_dbfs", got.SamplePeakDBFS, *want.SamplePeakDBFS, 1e-9)
	near(t, "rms_dbfs", got.RMSDBFS, *want.RMSDBFS, 1e-9)
}

func TestMeasureRegionAgreesWithMeasureFileOnACutFile(t *testing.T) {
	const rate = 48000
	chans := regionTone(rate, 4)
	n := len(chans[0])
	start, end := int64(n/2-3000), int64(n/2+rate+777)
	cut := [][]float64{chans[0][start:end], chans[1][start:end]}
	for _, format := range []string{"wav24", "wav16", "flac"} {
		t.Run(format, func(t *testing.T) {
			var whole, part []byte
			name := "a.wav"
			switch format {
			case "wav24":
				whole, part = wavBytes(wavSpec{rate: rate, bits: 24, channels: chans}), wavBytes(wavSpec{rate: rate, bits: 24, channels: cut})
			case "wav16":
				whole, part = wavBytes(wavSpec{rate: rate, bits: 16, channels: chans}), wavBytes(wavSpec{rate: rate, bits: 16, channels: cut})
			default:
				name = "a.flac"
				whole, part = flacBytes(t, rate, 16, chans), flacBytes(t, rate, 16, cut)
			}
			want, err := MeasureFile(writeTemp(t, "cut"+name, part))
			if err != nil {
				t.Fatal(err)
			}
			got, err := MeasureRegion(writeTemp(t, "whole"+name, whole), start, end)
			if err != nil {
				t.Fatal(err)
			}
			sameReport(t, got, want)
			if math.Abs(*got.DurationSeconds-float64(end-start)/rate) > 1e-12 {
				t.Fatalf("duration %v", *got.DurationSeconds)
			}
		})
	}
}

func TestMeasureRegionOfTheWholeFileIsMeasureFile(t *testing.T) {
	path := writeTemp(t, "w.wav", wavBytes(wavSpec{rate: 44100, bits: 24, channels: regionTone(44100, 2)}))
	want, err := MeasureFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := MeasureRegion(path, 0, *want.Frames)
	if err != nil {
		t.Fatal(err)
	}
	sameReport(t, got, want)
}

func TestMeasureRegionRefusesABadRange(t *testing.T) {
	chans := regionTone(48000, 1)
	for _, name := range []string{"w.wav", "f.flac"} {
		data := wavBytes(wavSpec{rate: 48000, bits: 16, channels: chans})
		if name == "f.flac" {
			data = flacBytes(t, 48000, 16, chans)
		}
		path := writeTemp(t, name, data)
		n := int64(len(chans[0]))
		for _, r := range [][2]int64{{-1, 10}, {10, 10}, {20, 10}, {0, n + 1}, {n, n + 5}} {
			_, err := MeasureRegion(path, r[0], r[1])
			var me *Error
			if !errors.As(err, &me) || me.Code != CodeInvalidRegion {
				t.Errorf("%s %v: err = %v", name, r, err)
			}
		}
	}
}
