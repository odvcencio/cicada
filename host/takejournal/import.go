package takejournal

import (
	"fmt"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/project"
)

// ImportLane retains a completed, aligned Wingbeat WAV as an ordinary Session
// take. Copy before linking so edits to exports cannot change the take or its
// blob. The source and the staged copy must match the same content pin.
// A crash before Finalized leaves no acknowledged frames, after it Recover
// can finish publication using the private WAV without raw callback blocks.
func (s *Store) ImportLane(track, revision string, timeline Timeline, src project.Asset) (Take, error) {
	if timeline.Wingbeat == "" || !notationAsset(src) || src.Frames > 1<<30 {
		return Take{}, fmt.Errorf("invalid Wingbeat lane")
	}
	if err := Verify(s.root, src.Path, src); err != nil {
		return Take{}, err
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
	if err = s.copyImmutable(src.Path, s.wavPath(id), a); err != nil {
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
