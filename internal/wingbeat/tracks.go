//go:build !tinygo && !js

package wingbeat

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"

	"m31labs.dev/cicada/host/takejournal"
)

// Split before RIFF's 32-bit byte count overflows, always on the same
// half-second boundary for the whole group, including mono tracks.
func wavePartSamples(rate int64) int64 {
	block := rate * packetFrames / FPS
	return (math.MaxUint32 - 36) / 8 / block * block
}

type audioLane struct {
	name             string
	offset, channels int
	f                *os.File
}

func (t *Take) Multitrack() bool { return t.journal != nil && t.journal.Multitrack }

// FirstTick reads the same durable first picture on live and recovered
// exports. Later transport jumps never move one input relative to another.
func (t *Take) FirstTick() (int64, error) {
	if !t.Multitrack() {
		return 0, errors.New("choose a multitrack recording")
	}
	<-t.done
	r := t.journal.reader()
	if err := r.next(); err != nil {
		return 0, err
	}
	return r.pics[0].State.Tick, nil
}

// WriteTracks writes only to a caller-owned staging directory. Multitrack
// files contain the stereo program and separate, aligned unity-gain inputs.
// A playback-only or mixed set yields just its recorded stereo mix.
func (t *Take) WriteTracks(ctx context.Context, dir *os.Root, update func(Progress)) ([]string, error) {
	t.Stop()
	<-t.done
	if t.err != nil {
		return nil, t.err
	}
	if t.journal == nil || t.journal.Samples == 0 {
		return nil, errors.New("no recorded audio")
	}
	return t.journal.writeTracks(ctx, dir, wavePartSamples(t.journal.Rate), update)
}

func (j *journal) writeTracks(ctx context.Context, dir *os.Root, part int64, update func(Progress)) ([]string, error) {
	lanes := []audioLane{{name: "mix", channels: 2}}
	if j.Multitrack {
		lanes[0].name = "program"
		if len(j.Input.Routes) > 0 {
			offset := 8
			for i, r := range j.Input.Routes {
				lanes = append(lanes, audioLane{name: fmt.Sprintf("track-%02d-%s", i+1, r.Track), channels: r.Width(), offset: offset})
				offset += 4 * r.Width()
			}
		} else if channel := j.Input.MonoChannel(); channel > 0 {
			lanes = append(lanes, audioLane{name: fmt.Sprintf("input-%d", channel), channels: 1, offset: 8})
		} else {
			lanes = append(lanes, audioLane{name: "input-1", channels: 1, offset: 8}, audioLane{name: "input-2", channels: 1, offset: 12})
		}
	}
	closeAll := func(sync bool) error {
		var err error
		for i := range lanes {
			l := &lanes[i]
			if l.f != nil {
				if sync {
					err = errors.Join(err, l.f.Sync())
				}
				err = errors.Join(err, l.f.Close())
				l.f = nil
			}
		}
		return err
	}
	defer closeAll(false)
	var files []string
	r := j.reader()
	scratch := make([]byte, j.Rate*8*packetFrames/FPS)
	for r.pos < j.Samples {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.pos%part == 0 {
			if err := closeAll(true); err != nil {
				return nil, err
			}
			for i := range lanes {
				l := &lanes[i]
				name := l.name
				if j.Samples > part {
					name += fmt.Sprintf("-%03d", 1+r.pos/part)
				}
				name += ".wav"
				f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
				if err != nil {
					return nil, err
				}
				l.f = f
				files = append(files, name)
				if _, err = f.Write(waveHeader(j.Rate, min(part, j.Samples-r.pos), l.channels)); err != nil {
					return nil, err
				}
			}
		}
		prev := r.pos
		if err := r.next(); err != nil {
			return nil, err
		}
		for _, l := range lanes {
			size := 4 * l.channels
			data := scratch[:int(r.pos-prev)*size]
			for i := 0; i < len(data)/size; i++ {
				at := i*j.stride() + l.offset
				copy(data[i*size:(i+1)*size], r.pcm[at:at+size])
			}
			if _, err := l.f.Write(data); err != nil {
				return nil, err
			}
		}
		if update != nil {
			step := j.Rate / FPS
			update(Progress{Samples: r.pos, Frames: int((r.pos + step - 1) / step), Total: int((j.Samples + step - 1) / step)})
		}
	}
	if err := closeAll(true); err != nil {
		return nil, err
	}
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return files, takejournal.SyncRecordingDirectory(f)
}

func waveHeader(rate, n int64, channels int) []byte {
	var h [44]byte
	copy(h[:], "RIFF")
	bytes := uint32(n * int64(channels) * 4)
	binary.LittleEndian.PutUint32(h[4:], bytes+36)
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 3)
	binary.LittleEndian.PutUint16(h[22:], uint16(channels))
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(rate)*uint32(channels)*4)
	binary.LittleEndian.PutUint16(h[32:], uint16(channels*4))
	binary.LittleEndian.PutUint16(h[34:], 32)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], bytes)
	return h[:]
}
