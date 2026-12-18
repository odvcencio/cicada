// Package vocalstudio directs recorded phrases and multisampled chants offline.
package vocalstudio

import (
	"context"
	"fmt"
	"io"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/render"
)

const rate = 48000

type Cue = format.Cue
type Take = format.Take
type VocoderChange = format.VocoderChange
type Session format.Session

func Parse(r io.Reader) (Session, error) {
	s, err := format.Parse(r)
	return Session(s), err
}

func abs(x int) int { return max(x, -x) }

// First pick the nearest root, then the closest recorded intensity. Ties
// within that zone rotate in declaration order on successive triggers.
func zone(takes []Take, c Cue) []Take {
	var out []Take
	best := 1 << 30
	for _, t := range takes {
		dist := 0
		if c.Note != 0 {
			dist = 128 * abs(c.Note-t.Root)
		}
		if c.Velocity != 0 {
			dist += abs(c.Velocity - t.Velocity)
		}
		if dist < best {
			out = nil
			best = dist
		}
		if dist == best {
			out = append(out, t)
		}
	}
	return out
}

type Load func(string) ([]byte, error)

func (s Session) Render(ctx context.Context, load Load, w io.Writer) error {
	if err := format.Session(s).Validate(); err != nil {
		return err
	}
	samples := map[string]recording.Audio{}
	var frames int
	for _, c := range s.Cues {
		for _, t := range zone(s.Bank[c.Voice], c) {
			if _, ok := samples[t.File]; ok {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			data, err := load(t.File)
			if err != nil {
				return fmt.Errorf("%s: %w", t.File, err)
			}
			a, err := recording.DecodeWAV(data)
			if err != nil {
				return fmt.Errorf("%s: %w", t.File, err)
			}
			frames += len(a.PCM)
			if frames > 12<<20 || a.Rate < 8000 || len(a.PCM) > 60*a.Rate {
				return fmt.Errorf("vocal bank exceeds frame or rate limits")
			}
			samples[t.File] = a
		}
	}
	m := mixer{pcm: make([][2]float32, s.Duration*48), seed: s.Seed}
	rotations := map[string]int{}
	var stretchFrames int64
	for i, c := range s.Cues {
		if err := ctx.Err(); err != nil {
			return err
		}
		takes := zone(s.Bank[c.Voice], c)
		key := c.Voice + "\x00" + takes[0].File
		prepared := map[string][]float32{}
		for j := 0; j < max(1, c.People); j++ {
			t := takes[rotations[key]%len(takes)]
			rotations[key]++
			a := samples[t.File]
			pitch := c.Pitch
			if c.Note != 0 && t.Root != 0 {
				pitch += (c.Note - t.Root) * 100
			}
			if abs(pitch) > 1200 {
				return fmt.Errorf("cue %d exceeds one octave from sample", i+1)
			}
			k := fmt.Sprintf("%s:%d", t.File, pitch)
			pcm := prepared[k]
			sr, playbackPitch := a.Rate, pitch
			vocode := c.Vocoder != nil && (c.Vocoder.Mix != 0 || len(c.VocoderChanges) > 0)
			if vocode {
				// The carrier runs at the output rate after nominal transposition.
				sr, playbackPitch = rate, 0
			}
			if pcm == nil {
				if pitch != 0 || c.Length != 0 && c.Length != 100 {
					stretchFrames += int64(len(a.PCM))
					if stretchFrames > 24<<20 {
						return fmt.Errorf("session exceeds 24 Mi frames of elastic processing")
					}
				}
				var err error
				pcm, err = prepare(ctx, a, c, pitch)
				if err == nil && vocode {
					pcm, err = m.vocode(ctx, pcm, a.Rate, c, pitch)
				}
				if err != nil {
					return fmt.Errorf("cue %d: %w", i+1, err)
				}
				prepared[k] = pcm
			}
			if err := m.add(ctx, pcm, sr, c, playbackPitch); err != nil {
				return err
			}
		}
	}
	m.finish(s.Room)
	return render.WriteStereo24(w, rate, m.pcm, uint64(s.Seed))
}
