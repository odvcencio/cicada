package recording

import (
	"fmt"
	"io"
	"os"

	"m31labs.dev/cicada/host/instrumentpack"
)

const visualWaveformBins = 768

// VisualWaveform returns the min and max across the recording's channels in
// evenly spaced source-frame bins. The optional window gives a closer view
// without using the browser's resampled playback frames for edits.
func VisualWaveform(dir string, a Asset, start, end int) ([][2]float32, error) {
	if !visualHash(a.SHA256) || a.Path != "samples/"+a.SHA256+".wav.gz" || a.License != "user recording" ||
		a.Bytes < 1 || a.Bytes > maxVisualSampleBytes || a.WAVBytes < 44 || a.WAVBytes > MaxInputBytes || a.Frames < 1 || a.Frames > MaxFrames {
		return nil, fmt.Errorf("choose a recording from this project's Visual Sampler")
	}
	if end == 0 {
		end = a.Frames
	}
	if start < 0 || end <= start || end > a.Frames {
		return nil, fmt.Errorf("the waveform window needs to fit inside the source frames")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(visualDir + "/" + a.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, a.Bytes+1))
	if err != nil {
		return nil, err
	}
	r, err := instrumentpack.DecodeAsset(a, data)
	if err != nil {
		return nil, err
	}
	span := end - start
	peaks := make([][2]float32, min(visualWaveformBins, span))
	for i := range peaks {
		at, until := start+i*span/len(peaks), start+(i+1)*span/len(peaks)
		lo, hi := r.Left[at], r.Left[at]
		for _, x := range r.Left[at:until] {
			lo, hi = min(lo, x), max(hi, x)
		}
		if len(r.Right) != 0 {
			for _, x := range r.Right[at:until] {
				lo, hi = min(lo, x), max(hi, x)
			}
		}
		peaks[i] = [2]float32{lo, hi}
	}
	return peaks, nil
}
