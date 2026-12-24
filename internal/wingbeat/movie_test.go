package wingbeat

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestMovieSweep(t *testing.T) {
	end := .8
	look := Look{Mix: Mix{A: "Ember", B: "Halo", Position: .2}, To: &end}
	const duration = 2*frameSamples + 1
	if look.at(0, duration).Position != .2 || look.at(frameSamples, duration).Position != .5 || look.at(2*frameSamples, duration).Position != end {
		t.Fatal("sweep misses its endpoints")
	}
}

func TestMovieSampleClock(t *testing.T) {
	s, _ := sideStreet(t)
	for _, samples := range []int64{137, 3200, 3637} {
		out, err := os.Create(filepath.Join(t.TempDir(), "test.mov"))
		if err != nil {
			t.Fatal(err)
		}
		data := make([]byte, samples*4)
		for i := range data {
			data[i] = byte(i)
		}
		var p Progress
		err = s.mux(t.Context(), out, bytes.NewReader(data), samples, Look{Mix: DefaultMix()}, func(v Progress) { p = v })
		if closeErr := out.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		if p.Samples != samples || int64(p.Frames) != (samples+frameSamples-1)/frameSamples || p.Total != p.Frames {
			t.Fatal(p)
		}
		b, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(b, []byte("mdhd")) != 2 || !bytes.Contains(b, words(Rate, uint32(samples))) {
			t.Fatal("missing media duration")
		}
		// Independently follow the sample tables, decode all video and recover
		// the audio, including the partial last packet.
		offsets := bytes.Split(b, []byte("co64"))
		if len(offsets) != 3 {
			t.Fatal("missing offsets")
		}
		var recovered []byte
		for i := 0; i < p.Frames; i++ {
			v := binary.BigEndian.Uint64(offsets[1][8+8*i:])
			a := binary.BigEndian.Uint64(offsets[2][8+8*i:])
			img, err := jpeg.Decode(bytes.NewReader(b[v:a]))
			if err != nil || img.Bounds().Dx() != Width {
				t.Fatal(err)
			}
			end := min(frameSamples*4, len(data)-len(recovered))
			recovered = append(recovered, b[a:a+uint64(end)]...)
		}
		if !bytes.Equal(recovered, data) {
			t.Fatal("PCM moved or truncated")
		}
		last := uint32((samples-1)%frameSamples + 1)
		if last != frameSamples && !bytes.Contains(b, words(1, last)) {
			t.Fatal("last frame not trimmed")
		}
	}
}

func TestMovieRefusesShortAudioAndCancellation(t *testing.T) {
	s, _ := sideStreet(t)
	dst, err := os.CreateTemp(t.TempDir(), "movie")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err = s.mux(t.Context(), dst, bytes.NewReader(nil), 3200, Look{Mix: DefaultMix()}, nil); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = s.mux(ctx, dst, bytes.NewReader(nil), 3200, Look{Mix: DefaultMix()}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
