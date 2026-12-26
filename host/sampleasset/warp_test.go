package sampleasset

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
)

func makeWarpFixture(t testing.TB, dir string, rate, frames int) project.Asset {
	t.Helper()
	data := testwav.Bytes(rate, 2, 24, frames, 1)
	for i := range frames {
		for ch := range 2 {
			v := int32(3800000 * math.Sin(float64(i)*float64(ch+1)*.0175))
			b := data[44+(i*2+ch)*3:]
			b[0], b[1], b[2] = byte(v), byte(v>>8), byte(v>>16)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "take.wav"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return project.Asset{Path: "take.wav", RateHz: rate, Channels: 2, Frames: int64(frames), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Format: "wav"}
}

// Include file access, region reversal, 24-bit decoding, transient
// detection and WSOLA. Each recording has an independent file reader.
func BenchmarkWarpFiles(b *testing.B) {
	const rate = 48000
	dir := b.TempDir()
	asset := makeWarpFixture(b, dir, rate, rate+2000)
	for _, count := range []int{1, 8, 32} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			tracks := make([]elastic.Track, count)
			sources := make([]*WAVSource, count)
			for i := range sources {
				s, err := OpenStream(dir, asset)
				if err != nil {
					b.Fatal(err)
				}
				defer s.Close()
				sources[i] = s
				tracks[i].Write = func(context.Context, int64, []float32, []float32) error { return nil }
			}
			m := warp.Map{{}, {Source: rate, Target: rate * 3 / 2}}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for i, s := range sources {
					c := project.Clip{StartFrame: 413, EndFrame: 413 + rate, Reverse: i%2 == 1}
					tracks[i].Read = s.RegionReader(c)
				}
				if err := elastic.WarpGroupWindow(b.Context(), rate, m, 0, m.Duration(), tracks); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.N)*1.5/b.Elapsed().Seconds(), "x-realtime")
		})
	}
}

// Benchmark a group after Studio has analyzed it. Keep the verified handles,
// but start each request with empty PCM caches. The guide is a continuous
// tone, and the last microphone is selected for solo playback.
func BenchmarkWarpAudition(b *testing.B) {
	const rate = 48000
	dir := b.TempDir()
	asset := makeWarpFixture(b, dir, rate, rate+2000)
	m := warp.Map{{}, {Source: rate, Target: rate * 3 / 2}}
	for _, count := range []int{2, 8, 32, 64} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			tracks := make([]elastic.Track, count)
			sources := make([]*WAVSource, count)
			for i := range sources {
				s, err := OpenStream(dir, asset)
				if err != nil {
					b.Fatal(err)
				}
				defer s.Close()
				sources[i] = s
				tracks[i].Write = func(context.Context, int64, []float32, []float32) error { return nil }
			}
			reset := func() {
				for i, s := range sources {
					tracks[i].Read = s.RegionReader(project.Clip{StartFrame: 413, EndFrame: 413 + rate})
				}
			}
			reset()
			index, err := elastic.IndexGroup(b.Context(), rate, rate, tracks, 1000)
			if err != nil {
				b.Fatal(err)
			}
			p, err := index.Prepare(m)
			if err != nil {
				b.Fatal(err)
			}
			if err := p.Render(b.Context(), 0, m.Duration(), tracks); err != nil {
				b.Fatal(err)
			}
			for _, mode := range []string{"fresh-solo", "repeat-solo", "seek-solo", "fresh-all", "repeat-all"} {
				b.Run(mode, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						reset()
						plan, from := p, int64(0)
						if mode == "fresh-solo" || mode == "fresh-all" {
							plan, err = index.Prepare(m)
							if err != nil {
								b.Fatal(err)
							}
						} else if mode == "seek-solo" {
							from = m.Duration() - 4096
						}
						if mode == "repeat-all" || mode == "fresh-all" {
							err = plan.Render(b.Context(), from, m.Duration(), tracks)
						} else {
							err = plan.RenderSolo(b.Context(), from, m.Duration(), tracks, count-1)
						}
						if err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func TestWarpRegionDecodeCache(t *testing.T) {
	const rate = 48000
	const frames = rate*3 + 37
	calls, decoded := 0, 0
	read := func(_ context.Context, at int64, l, r []float32) error {
		if at < 0 || at+int64(len(l)) > frames {
			t.Fatal("read past the trim", at, len(l))
		}
		for i := range l {
			l[i] = float32(at + int64(i))
			r[i] = -l[i]
		}
		calls++
		decoded += len(l)
		return nil
	}
	cached := cacheRegion(rate, frames, read)
	// Simulate a detector up to 160 ms ahead with overlapping, backwards
	// grain reads. Each source frame should need exactly one decode.
	var l, r [4800]float32
	check := func(i, n int) {
		n = min(n, frames-i)
		if err := cached(t.Context(), int64(i), l[:n], r[:n]); err != nil {
			t.Fatal(err)
		}
		for j, v := range l[:n] {
			if v != float32(i+j) || r[j] != -v {
				t.Fatalf("point %d differs at %d", i, j)
			}
		}
	}
	for i := 0; i < frames; i += 480 {
		if i+4800 < frames {
			check(i+4800, 3072)
		}
		check(max(0, i-1440), 4800)
	}
	if calls > (frames+3071)/3072 {
		t.Fatalf("48 kHz needs at most one read per 3,072 frames, got %d reads for %d frames", calls, frames)
	}
	if decoded != frames {
		t.Fatalf("%d decode calls read %d frames, want %d", calls, decoded, frames)
	}
	check(2, 4800)
	check(frames-2, 2)
	if err := cached(t.Context(), frames, l[:1], r[:1]); err == nil {
		t.Fatal("read after clip")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := cached(ctx, frames-1, l[:1], r[:1]); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWarpPageLookahead(t *testing.T) {
	for _, rate := range []int{8000, 16000, 22050, 32000, 44100, 48000, 88200, 96000, 192000} {
		frames := int64(rate + 17)
		hop, page := int64(rate/100), int64(rate/500*32)
		decoded := int64(0)
		read := cacheRegion(rate, frames, func(_ context.Context, at int64, l, r []float32) error {
			if len(l) != len(r) || at != decoded || len(l) > maxWarpPage || at+int64(len(l)) > frames {
				t.Fatalf("%d Hz: unexpected decode at %d of %d frames, next unread frame %d", rate, at, len(l), decoded)
			}
			decoded += int64(len(l))
			return nil
		})
		l, r := make([]float32, 10*hop), make([]float32, 10*hop)
		check := func(start, n int64) {
			n = min(n, frames-start)
			if err := read(t.Context(), start, l[:n], r[:n]); err != nil {
				t.Fatal(rate, err)
			}
		}
		var through int64
		for pos := int64(0); pos < frames; pos += hop {
			for through < min(frames, pos+int64(rate/10+rate/500+2)) {
				check(through, page)
				through += page
			}
			check(max(0, pos-3*hop), 10*hop)
		}
		if decoded != frames {
			t.Fatalf("%d Hz: decoded %d frames, want %d", rate, decoded, frames)
		}
	}
}

type countedWarpReads struct {
	io.ReaderAt
	calls int
}

func (r *countedWarpReads) ReadAt(dst []byte, at int64) (int, error) {
	r.calls++
	return r.ReaderAt.ReadAt(dst, at)
}

func TestWarpPageReads(t *testing.T) {
	const frames = 48000
	for _, format := range [][2]int{{16, 1}, {24, 1}, {32, 1}, {32, 3}} {
		s := decodeFixture(t, 2, format[0], format[1], frames)
		want := make([]float32, frames*2)
		if err := s.ReadFrames(t.Context(), 0, want[:frames], want[frames:]); err != nil {
			t.Fatal(err)
		}
		reader := &countedWarpReads{ReaderAt: s.reader}
		s.reader = reader
		dst := make([]float32, frames*2)
		for _, reverse := range []bool{false, true} {
			reader.calls = 0
			read := s.RegionReader(project.Clip{EndFrame: frames, Reverse: reverse})
			if err := read(t.Context(), 0, dst[:frames], dst[frames:]); err != nil {
				t.Fatal(err)
			}
			if reverse {
				slices.Reverse(want[:frames])
				slices.Reverse(want[frames:])
			}
			if !slices.Equal(dst, want) {
				t.Fatalf("%v reverse %v: page output differs from direct decode", format, reverse)
			}
			if reader.calls != 16 {
				t.Fatalf("%v reverse %v: %d reads for a second, want 16", format, reverse, reader.calls)
			}
		}
	}
}

func TestWarpRegionCacheEvictionError(t *testing.T) {
	fail := errors.New("bad page")
	cached := cacheRegion(8000, 5000, func(_ context.Context, at int64, l, r []float32) error {
		l[0] = float32(at)
		if at == 2048 {
			return fail
		}
		return nil
	})
	var l, r [2]float32
	for _, i := range []int64{0, 2048, 0} {
		err := cached(t.Context(), i, l[:], r[:])
		if i == 2048 {
			if !errors.Is(err, fail) {
				t.Fatal(err)
			}
		} else if err != nil || l[0] != 0 {
			t.Fatal("poisoned cache", err, l[0])
		}
	}
}

func TestWarpRegionReadAlignment(t *testing.T) {
	dir := t.TempDir()
	a := makeWarpFixture(t, dir, 44100, 21345)
	s, err := OpenStream(dir, a)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := project.Clip{StartFrame: 1023, EndFrame: 21135}
	l, r := make([]float32, c.EndFrame-c.StartFrame), make([]float32, c.EndFrame-c.StartFrame)
	if err := s.ReadFrames(t.Context(), c.StartFrame, l, r); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []bool{false, true} {
		c.Reverse = rev
		if rev {
			slices.Reverse(l)
			slices.Reverse(r)
		}
		read := s.RegionReader(c)
		for _, at := range []int{0, 1025, 19401, 10365, 62, 20111} {
			n := min(2799, len(l)-at)
			a, b := make([]float32, n), make([]float32, n)
			if err := read(t.Context(), int64(at), a, b); err != nil || !slices.Equal(a, l[at:at+n]) || !slices.Equal(b, r[at:at+n]) {
				t.Fatal(rev, at, err)
			}
		}
	}
}

func TestWarpGroupFileOwnership(t *testing.T) {
	dir := t.TempDir()
	a := makeWarpFixture(t, dir, 48000, 48000)
	input := WarpInput{a, project.Clip{Name: "close", EndFrame: a.Frames, Warp: "48000:90000"}}
	other := input
	other.Clip.Name = "room"
	inputs := []WarpInput{input, other}
	g, err := OpenWarpGroup(t.Context(), dir, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Tracks) != 2 || len(g.opened) != 1 {
		t.Fatal("verified the same source more than once")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	pinned, err := OpenStream(dir, a)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	// A borrowed handle comes from the streaming plan before the worker starts.
	borrowed, err := openWarpGroup(t.Context(), dir, inputs, map[project.Asset]*WAVSource{a: pinned})
	if err != nil {
		t.Fatal(err)
	}
	if len(borrowed.opened) != 0 {
		t.Fatal("reopened a pinned asset")
	}
	if err := borrowed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := pinned.ReadFrames(t.Context(), 0, make([]float32, 1), make([]float32, 1)); err != nil {
		t.Fatal("borrower closed the engine source", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := OpenWarpGroup(ctx, dir, inputs); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := openStream(ctx, dir, a); !errors.Is(err, context.Canceled) {
		t.Fatal("verification missed cancellation", err)
	}
	inputs[1].Clip.Reverse = true
	if _, err := OpenWarpGroup(t.Context(), dir, inputs); err == nil {
		t.Fatal("unaligned group")
	}
}

func TestWarpGroupRejectsBadFileWithoutLeaking(t *testing.T) {
	dir := t.TempDir()
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	a := makeWarpFixture(t, dir, 48000, 48000)
	input := WarpInput{a, project.Clip{Name: "one", EndFrame: a.Frames, Warp: "48000:72000"}}
	bad := input
	bad.Clip.Name = "missing"
	bad.Asset.Path = "missing.wav"
	plan := NewStreamPlan(dir)
	plan.AddWarpGroup([]uint32{1, 2}, []WarpInput{input, bad})
	if runtime, err := plan.New(2, 48000, 128); err == nil {
		runtime.Close()
		t.Fatal("invalid recording accepted")
	}
	if matches, err := filepath.Glob(filepath.Join(temp, "cicada-warp-*")); err != nil || len(matches) != 0 {
		t.Fatal("left partial audio", matches, err)
	}
	if err := os.Rename(filepath.Join(dir, a.Path), filepath.Join(dir, "moved.wav")); err != nil {
		t.Fatal("input handle left open", err)
	}
}
