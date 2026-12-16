package foley

import (
	"bytes"
	"fmt"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

func (d Design) WAV(take int) ([]byte, error) {
	src, err := d.Source(take)
	if err != nil {
		return nil, err
	}
	return renderSource(src)
}

func renderSource(src string) ([]byte, error) {
	score, ds := notation.Parse([]byte(src))
	if len(ds) > 0 {
		return nil, fmt.Errorf("parse: %v", ds)
	}
	var b bytes.Buffer
	_, err := render.WAV(score, render.Options{SampleRate: 48000, Bits: 24}, &b)
	return b.Bytes(), err
}
