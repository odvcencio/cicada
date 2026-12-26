package schedule

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestWarpPlacement(t *testing.T) {
	p, dir := reverseProject(t, `clip r1 a { start = 200frames end = 4200frames warp = "2000:3000,4000:5000" fade_out = 100frames }
clip r2 a { start = 200frames end = 4200frames warp = "4000:4000" reverse = on }`)
	if p.Clips[0].PlaybackFrames() != 5000 {
		t.Fatal(p.Clips)
	}
	p.Arrange.Placements[0].OffsetFrames = 4500
	for _, compile := range []func(*project.Project, string, int, int) (engine.Config, error){Compile, CompileResident} {
		cfg, err := compile(p, dir, 48000, 128)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Clips) != 3 || len(cfg.Assets) != 3 || cfg.Clips[2].Asset != cfg.Clips[0].Asset || cfg.Clips[2].StartFrame != 4500 || cfg.Clips[2].EndFrame != 5000 {
			t.Fatal(cfg.Clips)
		}
		if got := cfg.Assets[cfg.Clips[1].Asset].Left[0]; got != float32(4199*5-12000)/32768 {
			t.Fatal("reverse before warp", got)
		}
		e, err := engine.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.Close()
	}
}

func TestWarpStreamMatchesResident(t *testing.T) {
	const frames = 144000
	dir := t.TempDir()
	data := testwav.Bytes(48000, 2, 16, frames, 1)
	for i := range frames {
		v := int16(math.Sin(float64(i)*.05) * 12000)
		binary.LittleEndian.PutUint16(data[44+i*4:], uint16(v))
		binary.LittleEndian.PutUint16(data[46+i*4:], uint16(-v))
	}
	if err := os.WriteFile(filepath.Join(dir, "a.wav"), data, 0600); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`cicada 2
tempo 120
asset raw "a.wav" { sha256 = "%x" format = wav frames = 144000 rate = 48000Hz channels = 2 }
clip phrase raw { warp = "72000:62000,144000:180000" }
track vox audio {}
arrange { place one vox phrase { at = 0ticks length = 7680ticks } }
`, sha256.Sum256(data))
	score, ds := notation.Parse([]byte(src))
	p, more := project.FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	native, err := Compile(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	portable, err := CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if native.Streaming == nil || len(native.Assets[1].Left) != 0 || native.Assets[1].Frames != 180000 {
		t.Fatal("long warp stayed resident")
	}
	render := func(cfg engine.Config) []float32 {
		e, err := engine.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		}()
		e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
		l, r := make([]float32, 184000), make([]float32, 184000)
		for at := 0; at < len(l); {
			n, err := e.PrepareRender(context.Background(), min(128, len(l)-at))
			if err != nil {
				t.Fatal(err)
			}
			e.Render(l[at:at+n], r[at:at+n])
			at += n
		}
		if e.StreamStats().MissingFrames != 0 || slices.Max(l) < .01 {
			t.Fatal("missing playback", e.StreamStats())
		}
		return append(l, r...)
	}
	if !slices.Equal(render(native), render(portable)) {
		t.Fatal("streamed warp differs from resident warp")
	}
}
