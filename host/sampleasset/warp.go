package sampleasset

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"slices"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
)

// RegionReader exposes the clip in playback order, before its warp and fades.
func (s *WAVSource) RegionReader(c project.Clip) elastic.StereoReader {
	frames := c.EndFrame - c.StartFrame
	read := func(ctx context.Context, at int64, l, r []float32) error {
		if !c.Reverse {
			return s.ReadFrames(ctx, c.StartFrame+at, l, r)
		}
		if err := s.ReadFrames(ctx, c.EndFrame-at-int64(len(l)), l, r); err != nil {
			return err
		}
		slices.Reverse(l)
		slices.Reverse(r)
		return nil
	}
	return cacheRegion(s.header.RateHz, frames, read)
}

// Analysis runs ahead of the grain search, which revisits most of the
// previous window. Retain a quarter second of decoded PCM per track.
// A page tag is published only after a successful decode. Readers are
// owned by one render, so no lock is needed on hits or eviction.
func cacheRegion(rate int, frames int64, read elastic.StereoReader) elastic.StereoReader {
	const size = 1024
	count := max(1, min(int64((rate/4+size-1)/size), 1+(frames-1)/size))
	tags := make([]int64, count)
	pcm := make([]float32, count*2*size)
	return func(ctx context.Context, at int64, l, r []float32) error {
		if len(l) != len(r) || at < 0 || at > frames || int64(len(l)) > frames-at {
			return fmt.Errorf("read outside clip region")
		}
		for len(l) > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			page, off := at/size, at%size
			index := page % count
			n := min(size, frames-page*size)
			block := pcm[index*2*size:]
			left, right := block[:n], block[size:size+n]
			if tags[index] != page+1 {
				tags[index] = 0
				if err := read(ctx, page*size, left, right); err != nil {
					return err
				}
				tags[index] = page + 1
			}
			take := copy(l, left[off:])
			copy(r, right[off:])
			l, r = l[take:], r[take:]
			at += int64(take)
		}
		return ctx.Err()
	}
}

// RenderWarp reads only the selected source region, in bounded blocks.
func RenderWarp(root string, a project.Asset, c project.Clip, write elastic.StereoWriter) error {
	points, err := warp.Parse(c.Warp, c.EndFrame-c.StartFrame)
	if err != nil {
		return err
	}
	source, err := OpenStream(root, a)
	if err != nil {
		return err
	}
	defer source.Close()
	return elastic.Warp(context.Background(), a.RateHz, points, source.RegionReader(c), write)
}

type streamedWarp struct {
	id    uint32
	asset project.Asset
	clip  project.Clip
}

// AddWarp records the recipe only. Each engine owns its own decoded stream.
func (p *StreamPlan) AddWarp(id uint32, a project.Asset, c project.Clip) {
	p.warps = append(p.warps, streamedWarp{id, a, c})
}

// Large warped regions page from a private float file. It has no header and
// uses the same bounded decoder as a float WAV. The engine owns its lifetime.
func (w streamedWarp) open(root string) (*WAVSource, error) {
	f, err := os.CreateTemp("", "cicada-warp-*")
	if err != nil {
		return nil, err
	}
	channels := w.asset.Channels
	s := &WAVSource{file: f, temporary: true, header: audioasset.WAVHeader{RateHz: w.asset.RateHz, Channels: channels, BitDepth: 32, Frames: w.clip.PlaybackFrames(), Encoding: "float"}}
	// Unlink early where possible so even an interrupted render leaves no PCM.
	if os.Remove(f.Name()) == nil {
		s.temporary = false
	}
	data := make([]byte, 4096*channels*4)
	err = RenderWarp(root, w.asset, w.clip, func(_ context.Context, at int64, l, r []float32) error {
		for len(l) > 0 {
			n := min(len(l), 4096)
			for i, v := range l[:n] {
				binary.LittleEndian.PutUint32(data[i*channels*4:], math.Float32bits(v))
				if channels == 2 {
					binary.LittleEndian.PutUint32(data[i*8+4:], math.Float32bits(r[i]))
				}
			}
			if _, err := f.Write(data[:n*channels*4]); err != nil {
				return err
			}
			l, r = l[n:], r[n:]
		}
		return nil
	})
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("warp clip %s: %w", w.clip.Name, err)
	}
	return s, nil
}
