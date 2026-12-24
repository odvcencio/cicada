package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/project"
)

// A print is private until all regions and overlapping joins are complete.
// Truncating a fresh file supplies silence in gaps. A join can then replace
// frames on either side of a cut without keeping the whole song in memory.
type vocalPrint struct {
	file     *os.File
	offset   int64
	channels int
	frames   int64
	block    [4096 * 8]byte
}

func (p *vocalPrint) write(at int64, left, right []float32) error {
	if at < 0 || at > p.frames-int64(len(left)) || (p.channels == 2 && len(left) != len(right)) {
		return fmt.Errorf("comp block outside print")
	}
	stride := 4 * p.channels
	for len(left) > 0 {
		n := min(len(left), len(p.block)/stride)
		for i, v := range left[:n] {
			binary.LittleEndian.PutUint32(p.block[i*stride:], math.Float32bits(v))
			if p.channels == 2 {
				binary.LittleEndian.PutUint32(p.block[i*stride+4:], math.Float32bits(right[i]))
			}
		}
		if _, err := p.file.WriteAt(p.block[:n*stride], p.offset+at*int64(stride)); err != nil {
			return err
		}
		at += int64(n)
		left = left[n:]
		if p.channels == 2 {
			right = right[n:]
		}
	}
	return nil
}

func (s *studio) printPCM(directory string, rate, channels int, frames int64, render func(*vocalPrint) error) (project.Asset, error) {
	var result project.Asset
	header, err := audioasset.FloatWAVHeader(rate, channels, frames)
	if err != nil {
		return result, err
	}
	base := takeRoot(s.path)
	root, err := os.OpenRoot(base)
	if err != nil {
		return result, err
	}
	defer root.Close()
	dir := "audio/" + directory
	if err = root.MkdirAll(dir, 0700); err != nil {
		return result, err
	}
	temporary := dir + "/.print-" + rand.Text() + ".tmp"
	file, err := root.OpenFile(temporary, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	defer root.Remove(temporary)
	defer file.Close()
	p := &vocalPrint{file: file, offset: int64(len(header)), channels: channels, frames: frames}
	if _, err = file.Write(header); err != nil {
		return result, err
	}
	if err = file.Truncate(p.offset + frames*int64(channels*4)); err != nil {
		return result, err
	}
	if err = render(p); err != nil {
		return result, err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return result, err
	}
	hash, err := audioasset.SHA256(file)
	if err != nil {
		return result, err
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		return result, err
	}
	result = project.Asset{Name: "vocal-" + hash[:16], Path: dir + "/" + hash + ".wav", SHA256: hash, Format: "wav", Frames: frames, RateHz: rate, Channels: channels, Source: "recorded"}
	if err = root.Link(temporary, result.Path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return result, takejournal.Verify(root, result.Path, result)
		}
		return result, err
	}
	for _, path := range []string{dir, "audio", "."} {
		if err = takejournal.SyncDirectory(filepath.Join(base, path)); err != nil {
			return result, err
		}
	}
	return result, nil
}
