//go:build !tinygo && !js

package wingbeat

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"math"
	"os"
	"testing"

	"m31labs.dev/cicada/host/liveplay"
)

func TestLiveMovieSampleClock(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		var s Stage
		take, err := s.Record(DefaultMix())
		if err != nil {
			t.Fatal(err)
		}
		defer take.Close()
		var pcm []byte
		step := rate / FPS
		for i := 0; i < 3; i++ {
			// The player jumps backwards. The movie clock must keep advancing.
			state := liveplay.Performance{Rate: rate, Tick: int64(300 - i*100), Plugins: 1, Changes: uint64(i + 1), Movement: float32(i) * .5, Count: 1}
			state.Notes[0] = liveplay.PlayedNote{Pitch: uint8(60 + i), Velocity: 81}
			mix := DefaultMix()
			mix.Position = float64(i) * .5
			s.SetMix(mix)
			size := step
			if i == 2 {
				size = 17
			}
			for j := 0; j < size; j += 256 {
				var l, r [256]float32
				n := min(size-j, len(l))
				for k := 0; k < n; k++ {
					l[k], r[k] = float32(j+k)/1024, -float32(j+k)/2048
					pcm = binary.LittleEndian.AppendUint32(pcm, math.Float32bits(l[k]))
					pcm = binary.LittleEndian.AppendUint32(pcm, math.Float32bits(r[k]))
				}
				s.Observe(state, l[:n], r[:n])
				clear(l[:])
				clear(r[:])
			}
		}
		take.Stop()
		s.Observe(liveplay.Performance{Rate: rate}, []float32{1}, []float32{1})
		dst, err := os.CreateTemp(t.TempDir(), "live-*.mov")
		if err != nil {
			t.Fatal(err)
		}
		var p Progress
		err = take.Movie(t.Context(), dst, func(v Progress) { p = v })
		if closeErr := dst.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		if p.Frames != 3 || p.Total != 3 || p.Samples != int64(2*step+17) {
			t.Fatal(p)
		}
		b, err := os.ReadFile(dst.Name())
		if err != nil {
			t.Fatal(err)
		}
		offsets := bytes.Split(b, []byte("co64"))
		if len(offsets) != 3 || !bytes.Contains(b, []byte("lpcm")) || !bytes.Contains(b, words(uint32(rate), uint32(p.Samples))) || !bytes.Contains(b, words(1, 17)) {
			t.Fatal("bad live timing")
		}
		c := NewCanvas(Width)
		for i := 0; i < 3; i++ {
			v := binary.BigEndian.Uint64(offsets[1][8+8*i:])
			a := binary.BigEndian.Uint64(offsets[2][8+8*i:])
			n := min(step*8, len(pcm))
			if !bytes.Equal(b[a:a+uint64(n)], pcm[:n]) {
				t.Fatal("changed stereo samples", i)
			}
			pcm = pcm[n:]
			pic := take.pictures[i]
			if pic.state.Tick != int64(300-i*100) || pic.mix.Position != float64(i)*.5 || pic.state.Changes != uint64(i+1) {
				t.Fatal(pic)
			}
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, c.Draw(Played(pic.state), pic.mix), &jpeg.Options{Quality: 90}); err != nil || !bytes.Equal(buf.Bytes(), b[v:a]) {
				t.Fatal("wrong live frame", i, err)
			}
		}
	}
}

func TestLiveCaptureRefusals(t *testing.T) {
	for _, tc := range []string{"empty", "overrun", "changed rate", "invalid sample"} {
		t.Run(tc, func(t *testing.T) {
			var s Stage
			take, err := s.Record(DefaultMix())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Record(DefaultMix()); err == nil {
				t.Fatal("replaced ongoing set")
			}
			switch tc {
			case "overrun":
				s.Observe(liveplay.Performance{Rate: Rate}, make([]float32, 257), make([]float32, 257))
			case "changed rate":
				for _, rate := range []int{Rate, 44100} {
					s.Observe(liveplay.Performance{Rate: rate}, []float32{1}, []float32{1})
				}
			case "invalid sample":
				s.Observe(liveplay.Performance{Rate: Rate}, []float32{0}, []float32{float32(math.NaN())})
			}
			if err := take.Movie(t.Context(), nil, nil); err == nil {
				t.Fatal("accepted incomplete set")
			}
			take.Close()
			if _, err = os.Stat(take.audio.Name()); !os.IsNotExist(err) {
				t.Fatal("left raw audio behind")
			}
		})
	}
}

func TestLiveCaptureHandoff(t *testing.T) {
	var s Stage
	take, err := s.Record(DefaultMix())
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	var block [256]float32
	send := func() { s.Observe(liveplay.Performance{Rate: Rate}, block[:], block[:]) }
	if allocs := testing.AllocsPerRun(100, send); allocs != 0 {
		t.Fatal("recording allocations", allocs)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			send()
		}
	}()
	take.Stop()
	<-done
	<-take.Done()
	if p, rate := take.Progress(); p.Samples < 101*256 || rate != Rate || take.err != nil {
		t.Fatal(p, rate, take.err)
	}
}
