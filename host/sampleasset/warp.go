package sampleasset

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/project"
)

// RegionReader exposes the clip in playback order, before its warp and fades.
func (s *WAVSource) RegionReader(c project.Clip) elastic.StereoReader {
	frames := c.EndFrame - c.StartFrame
	read := func(ctx context.Context, at int64, l, r []float32) error {
		if !c.Reverse {
			return s.readWarpPage(ctx, c.StartFrame+at, l, r)
		}
		if err := s.readWarpPage(ctx, c.EndFrame-at-int64(len(l)), l, r); err != nil {
			return err
		}
		slices.Reverse(l)
		slices.Reverse(r)
		return nil
	}
	return cacheRegion(s.header.RateHz, frames, read)
}

// A group reads one microphone at a time. Borrow a larger decode
// buffer only for a page miss, leaving the smaller fixed buffer of each
// playback worker alone. One read covers a full page even for stereo floats.
const maxWarpPage = 4096

var warpScratch = sync.Pool{New: func() any { return new([maxWarpPage * 8]byte) }}

func (s *WAVSource) readWarpPage(ctx context.Context, first int64, l, r []float32) error {
	if len(l)*s.header.Channels*(s.header.BitDepth/8) <= len(s.buffer) {
		return s.ReadFrames(ctx, first, l, r)
	}
	raw := warpScratch.Get().(*[maxWarpPage * 8]byte)
	err := s.readFrames(ctx, first, l, r, raw[:])
	warpScratch.Put(raw)
	return err
}

// Analysis runs ahead of the grain search, which revisits most of the
// previous window. Retain a quarter second of decoded PCM per track.
// A page tag is published only after a successful decode. Readers are
// owned by one render, so no lock is needed on hits or eviction.
func cacheRegion(rate int, frames int64, read elastic.StereoReader) elastic.StereoReader {
	// Match the detector's 32 two-millisecond windows so its read-ahead
	// and a backward search usually share four pages. Bound each read at
	// high rates and allocate only the trim for a clip shorter than a page.
	size := min(int64(maxWarpPage), max(1, int64(rate/500)*32), max(1, frames))
	count := max(1, min((int64(rate/4)+size-1)/size, 1+(frames-1)/size))
	c := &regionCache{frames: frames, count: count, size: size, read: read}
	return c.readFrames
}

type regionCache struct {
	frames, count, size int64
	read                elastic.StereoReader
	tags                []int64
	pcm                 []float32
}

func (c *regionCache) readFrames(ctx context.Context, at int64, l, r []float32) error {
	frames, count, size := c.frames, c.count, c.size
	if len(l) != len(r) || at < 0 || at > frames || int64(len(l)) > frames-at {
		return fmt.Errorf("read outside clip region")
	}
	// A solo preview can leave most microphones idle.
	if c.pcm == nil && len(l) > 0 {
		c.tags = make([]int64, count)
		c.pcm = make([]float32, count*2*size)
	}
	for len(l) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, off := at/size, at%size
		index := page % count
		n := min(size, frames-page*size)
		block := c.pcm[index*2*size:]
		left, right := block[:n], block[size:size+n]
		if c.tags[index] != page+1 {
			c.tags[index] = 0
			if err := c.read(ctx, page*size, left, right); err != nil {
				return err
			}
			c.tags[index] = page + 1
		}
		take := copy(l, left[off:])
		copy(r, right[off:])
		l, r = l[take:], r[take:]
		at += int64(take)
	}
	return ctx.Err()
}

// WarpInput identifies an immutable recording and its playback region.
type WarpInput struct {
	Asset project.Asset
	Clip  project.Clip
}

// WarpGroup owns the verified file handles and the region caches used by
// analysis, preview and rendering. Assign each track a writer before rendering.
type WarpGroup struct {
	Tracks []elastic.Track
	opened []*WAVSource
}

func (g *WarpGroup) Close() error {
	var err error
	for _, s := range g.opened {
		err = errors.Join(err, s.Close())
	}
	g.opened = nil
	return err
}

func OpenWarpGroup(ctx context.Context, root string, inputs []WarpInput) (*WarpGroup, error) {
	return openWarpGroup(ctx, root, inputs, nil)
}

// OpenPreviewGroup shares a session's pin checks with score inspection.
// Each open owns independent decoders and verified page readers.
func OpenPreviewGroup(ctx context.Context, root string, inputs []WarpInput, pins *audioasset.PreviewPins) (*WarpGroup, error) {
	return openGroup(ctx, root, inputs, nil, pins)
}

func openWarpGroup(ctx context.Context, root string, inputs []WarpInput, pinned map[project.Asset]*WAVSource) (*WarpGroup, error) {
	return openGroup(ctx, root, inputs, pinned, nil)
}

func openGroup(ctx context.Context, root string, inputs []WarpInput, pinned map[project.Asset]*WAVSource, pins *audioasset.PreviewPins) (*WarpGroup, error) {
	if len(inputs) == 0 || len(inputs) > limits.NativeMaxTracks {
		return nil, fmt.Errorf("choose 1 to %d aligned recordings", limits.NativeMaxTracks)
	}
	guide := inputs[0]
	length := guide.Clip.EndFrame - guide.Clip.StartFrame
	for _, v := range inputs {
		if v.Asset.RateHz != guide.Asset.RateHz || v.Clip.Reverse != guide.Clip.Reverse || v.Clip.EndFrame-v.Clip.StartFrame != length || length < 1 || v.Clip.StartFrame < 0 || v.Clip.EndFrame > v.Asset.Frames {
			return nil, fmt.Errorf("warp clip %s needs the same sample rate, trimmed length and direction as %s", v.Clip.Name, guide.Clip.Name)
		}
	}
	g := &WarpGroup{Tracks: make([]elastic.Track, len(inputs))}
	local := make(map[project.Asset]*WAVSource)
	for i, v := range inputs {
		if err := ctx.Err(); err != nil {
			g.Close()
			return nil, err
		}
		source := pinned[v.Asset]
		if source == nil {
			source = local[v.Asset]
		}
		if source == nil {
			var err error
			source, err = openWAV(ctx, root, v.Asset, pins)
			if err != nil {
				g.Close()
				return nil, fmt.Errorf("warp clip %s: %w", v.Clip.Name, err)
			}
			local[v.Asset] = source
			g.opened = append(g.opened, source)
		}
		g.Tracks[i].Read = source.RegionReader(v.Clip)
	}
	return g, nil
}

// RenderWarp reads only the selected source region, in bounded blocks.
func RenderWarp(root string, a project.Asset, c project.Clip, write elastic.StereoWriter) error {
	return RenderWarpGroup(root, []WarpInput{{a, c}}, []elastic.StereoWriter{write})
}

// RenderWarpGroup prepares all aligned recordings in one pass.
func RenderWarpGroup(root string, in []WarpInput, writers []elastic.StereoWriter) error {
	return renderWarpGroup(root, in, writers, nil)
}

func renderWarpGroup(root string, in []WarpInput, writers []elastic.StereoWriter, pinned map[project.Asset]*WAVSource) error {
	if len(in) == 0 || len(in) != len(writers) {
		return fmt.Errorf("each warp track needs one writer")
	}
	guide := in[0].Clip
	points, err := warp.Parse(guide.Warp, guide.EndFrame-guide.StartFrame)
	if err != nil {
		return err
	}
	for _, v := range in[1:] {
		if v.Clip.Warp != guide.Warp {
			return fmt.Errorf("warp clip %s disagrees with the guide map", v.Clip.Name)
		}
	}
	ctx := context.Background()
	group, err := openWarpGroup(ctx, root, in, pinned)
	if err != nil {
		return err
	}
	defer group.Close()
	for i, write := range writers {
		group.Tracks[i].Write = write
	}
	return elastic.WarpGroupWindow(ctx, in[0].Asset.RateHz, points, 0, points.Duration(), group.Tracks)
}

type streamedWarp struct {
	ids    []uint32
	inputs []WarpInput
}

func (p *StreamPlan) AddWarp(id uint32, a project.Asset, c project.Clip) {
	p.AddWarpGroup([]uint32{id}, []WarpInput{{a, c}})
}

// AddWarpGroup records only the recipe. Each engine owns its PCM files.
func (p *StreamPlan) AddWarpGroup(ids []uint32, inputs []WarpInput) {
	p.warps = append(p.warps, streamedWarp{slices.Clone(ids), slices.Clone(inputs)})
}

// Large warped regions page from private float files. Reuse already pinned
// sources during preparation, before the streaming worker starts reading.
func (w streamedWarp) open(root string, pinned map[project.Asset]*WAVSource) ([]*WAVSource, error) {
	if len(w.ids) != len(w.inputs) || len(w.ids) == 0 || len(w.ids) > limits.NativeMaxTracks {
		return nil, fmt.Errorf("invalid warp stream plan")
	}
	var sources []*WAVSource
	fail := func(err error) ([]*WAVSource, error) {
		for _, source := range sources {
			source.Close()
		}
		return nil, fmt.Errorf("warp group %s: %w", w.inputs[0].Clip.Name, err)
	}
	buffers := make([]*audioasset.FloatWriter, len(w.inputs))
	writers := make([]elastic.StereoWriter, len(w.inputs))
	frames := w.inputs[0].Clip.PlaybackFrames()
	for i, v := range w.inputs {
		f, err := os.CreateTemp("", "cicada-warp-*")
		if err != nil {
			return fail(err)
		}
		channels := v.Asset.Channels
		// Unlink early where possible so an interrupted render leaves no PCM.
		s := &WAVSource{file: f, temporary: os.Remove(f.Name()) != nil, header: audioasset.WAVHeader{RateHz: v.Asset.RateHz, Channels: channels, BitDepth: 32, Frames: frames, Encoding: "float"}}
		sources = append(sources, s)
		buffers[i] = audioasset.NewFloatWriter(f)
		writers[i] = func(_ context.Context, _ int64, l, r []float32) error {
			if channels == 1 {
				r = nil
			}
			return buffers[i].WriteFrames(l, r)
		}
	}
	if err := renderWarpGroup(root, w.inputs, writers, pinned); err != nil {
		return fail(err)
	}
	for _, out := range buffers {
		if err := out.Flush(); err != nil {
			return fail(err)
		}
	}
	return sources, nil
}
