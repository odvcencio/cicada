package takejournal

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/audioasset"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/project"
)

// ImportLane retains a completed, aligned Wingbeat WAV as an ordinary Session
// take. Copy before linking so edits to exports cannot change the take or its
// blob. The source and the staged copy must match the same content pin.
// A crash before Finalized leaves no acknowledged frames, after it Recover
// can finish publication using the private WAV without raw callback blocks.
func (s *Store) ImportLane(track, revision string, timeline Timeline, src project.Asset) (Take, error) {
	return s.ImportLaneParts(track, revision, timeline, []project.Asset{src})
}

// LanePin identifies the ordered export bytes even after the files have been
// joined. A single file already has the pin of the resulting take.
func LanePin(parts []project.Asset) string {
	if len(parts) == 1 {
		return parts[0].SHA256
	}
	hash := sha256.New()
	for _, a := range parts {
		io.WriteString(hash, a.SHA256)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// ImportLaneParts turns one lane of a split export into one seekable take.
// The journal acknowledges the whole take only after the private file syncs.
func (s *Store) ImportLaneParts(track, revision string, timeline Timeline, parts []project.Asset) (Take, error) {
	if timeline.Wingbeat == "" || len(parts) == 0 {
		return Take{}, fmt.Errorf("invalid Wingbeat lane")
	}
	src := parts[0]
	var frames int64
	for _, part := range parts {
		if !notationAsset(part) || part.Channels != src.Channels || part.RateHz != src.RateHz || part.Frames > math.MaxUint32-frames {
			return Take{}, fmt.Errorf("invalid Wingbeat part %s", part.Path)
		}
		frames += part.Frames
	}
	if len(parts) == 1 {
		if err := Verify(s.root, src.Path, src); err != nil {
			return Take{}, err
		}
	} else {
		timeline.WingbeatParts = len(parts)
		timeline.WingbeatSource = LanePin(parts)
	}
	id, err := s.BeginTimeline(track, "session", revision, src.RateHz, src.Channels, &timeline)
	if err != nil {
		return Take{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.takes[id]
	a := src
	a.Name = id
	a.Path = fmt.Sprintf("audio/takes/%s-%s-%s.wav", track, t.Created.Format("20060102T150405Z"), id)
	a.Source = "recorded"
	if len(parts) == 1 {
		err = s.copyImmutable(src.Path, s.wavPath(id), a)
	} else {
		a.Frames = frames
		a.SHA256, err = s.joinLane(s.wavPath(id), a, parts)
	}
	if err != nil {
		return Take{}, err
	}
	b := capture.RecordedBlock{Timing: capture.Block{Frames: int(a.Frames), SampleRate: a.RateHz}}
	if err = s.append(t, event{Stage: Finalized, Block: &b, Frames: uint64(a.Frames), Asset: &a}); err != nil {
		return Take{}, err
	}
	if err = s.publish(t); err != nil {
		return Take{}, err
	}
	return clone(t), nil
}
func (s *Store) joinLane(path string, a project.Asset, parts []project.Asset) (string, error) {
	header, err := audioasset.FloatWAVHeader(a.RateHz, a.Channels, a.Frames)
	if err != nil {
		return "", err
	}
	f, err := s.root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			f.Close()
			s.root.Remove(path)
		}
	}()
	hash := sha256.New()
	out := io.MultiWriter(f, hash)
	if _, err = out.Write(header); err != nil {
		return "", err
	}
	for _, part := range parts {
		if err = s.appendLanePCM(out, part); err != nil {
			return "", fmt.Errorf("Wingbeat part %s: %w", part.Path, err)
		}
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err = s.syncDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	complete = true
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// Hash all source bytes, including metadata, while copying only the PCM.
// A replacement between planning and importing cannot change an accepted take.
func (s *Store) appendLanePCM(dst io.Writer, a project.Asset) error {
	f, err := s.root.Open(a.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	h, err := audioasset.ReadWAVHeader(f)
	if err != nil {
		return err
	}
	if h.Encoding != "float" || h.BitDepth != 32 || h.Frames != a.Frames || h.RateHz != a.RateHz || h.Channels != a.Channels {
		return errors.New("format or length changed")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	hash := sha256.New()
	if _, err = io.CopyN(hash, f, h.DataOffset); err != nil {
		return err
	}
	if _, err = io.CopyN(io.MultiWriter(hash, dst), f, h.DataBytes); err != nil {
		return err
	}
	if _, err = io.Copy(hash, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != a.SHA256 {
		return errors.New("content changed")
	}
	return nil
}
