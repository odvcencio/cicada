package scoreaudition

import "testing"

// BenchmarkMeasureBandsMemory exercises the per-bar and per-section band
// accumulators at a representative report size. In particular, it exposes
// allocations proportional to bars*bands*tracks.
func BenchmarkMeasureBandsMemory(b *testing.B) {
	const bars, tracks, framesPerBar = 64, 16, 4
	frameCount := bars * framesPerBar
	in := mixInput{
		bars:       bars,
		ids:        make([]string, tracks),
		selected:   make([]bool, tracks),
		bandFrames: make([][][numBands]float64, tracks),
		layout: bandLayout{
			bar:    make([]int, frameCount),
			centre: make([]int, frameCount),
			weight: make([]float64, bars),
		},
	}
	a := Analysis{}
	a.Report.Bars = make([]BarReport, bars)
	a.Report.Tracks = make([]TrackReport, tracks)
	for ti := 0; ti < tracks; ti++ {
		in.ids[ti] = string(rune('a' + ti))
		in.selected[ti] = true
		in.bandFrames[ti] = make([][numBands]float64, frameCount)
		for f := 0; f < frameCount; f++ {
			in.bandFrames[ti][f][ti%numBands] = float64(ti+1) * float64(f+1)
		}
	}
	for bar := 0; bar < bars; bar++ {
		in.layout.weight[bar] = framesPerBar
		for frame := bar * framesPerBar; frame < (bar+1)*framesPerBar; frame++ {
			in.layout.bar[frame] = bar
			in.layout.centre[frame] = frame
		}
		a.Report.Bars[bar].Bar = bar + 1
	}
	in.mix = stereo{}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.measureBands(in, in.selected)
	}
}
