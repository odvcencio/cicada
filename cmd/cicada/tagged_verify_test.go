package main

import (
	"path/filepath"
	"strconv"
	"testing"

	"m31labs.dev/cicada/render"
)

// CIC-11: a WAV delivered with --meta (bext/iXML/LIST inserted before data,
// cicada's cica chunk still trailing) must verify exactly like the identical
// plain delivery, at every supported depth.
func TestTaggedWAVVerifiesLikePlainAtEveryDepth(t *testing.T) {
	for _, bits := range []int{16, 24, 32} {
		t.Run(strconv.Itoa(bits), func(t *testing.T) {
			dir := t.TempDir()
			plain := filepath.Join(dir, "plain.wav")
			tagged := filepath.Join(dir, "tagged.wav")
			args := []string{"--bars", "1", "--tail", "0.5s", "--bits", strconv.Itoa(bits)}
			if _, code, stderr := deliveryRender(t, "render", deliveryScore, append([]string{"-o", plain}, args...)...); code != 0 {
				t.Fatalf("plain render code %d: %s", code, stderr)
			}
			if _, code, stderr := deliveryRender(t, "render", deliveryScore, append(append([]string{"-o", tagged}, args...), "--meta", "title=Demo", "--meta", "artist=Cicada")...); code != 0 {
				t.Fatalf("tagged render code %d: %s", code, stderr)
			}
			opts := render.VerifyOptions{SampleRate: 48_000, Bits: bits, Bars: 1, TailSec: 0.5, PeakMaxDB: 100, DCMaxDB: 100}
			want, err := render.VerifyWAV(plain, opts)
			if err != nil {
				t.Fatalf("plain verify: %v", err)
			}
			got, err := render.VerifyWAV(tagged, opts)
			if err != nil {
				t.Fatalf("tagged verify: %v", err)
			}
			if got.Frames != want.Frames || got.Peak != want.Peak || got.PeakDB != want.PeakDB ||
				got.TruePeakDBTP != want.TruePeakDBTP || got.RMSDBFS != want.RMSDBFS ||
				got.IntegratedLUFS != want.IntegratedLUFS || got.DC != want.DC || got.DCDB != want.DCDB ||
				got.ClippedSamples != want.ClippedSamples || got.CeilingSamples != want.CeilingSamples {
				t.Fatalf("tagged verification differs:\nplain  %+v\ntagged %+v", want, got)
			}
			wantMeasured, err := render.MeasureRenderedWAV(plain, 48_000, bits)
			if err != nil {
				t.Fatalf("plain measure: %v", err)
			}
			gotMeasured, err := render.MeasureRenderedWAV(tagged, 48_000, bits)
			if err != nil {
				t.Fatalf("tagged measure: %v", err)
			}
			if gotMeasured.Peak != wantMeasured.Peak || gotMeasured.IntegratedLUFS != wantMeasured.IntegratedLUFS ||
				gotMeasured.DC != wantMeasured.DC || gotMeasured.Frames != wantMeasured.Frames {
				t.Fatalf("tagged measurement differs:\nplain  %+v\ntagged %+v", wantMeasured, gotMeasured)
			}
		})
	}
}
