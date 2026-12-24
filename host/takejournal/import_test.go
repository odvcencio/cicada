package takejournal

import (
	"bytes"
	"os"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/project"
)

func TestJoinLaneChecksEachSourcePin(t *testing.T) {
	s, _ := testStore(t)
	if err := s.root.Mkdir("exports", 0700); err != nil {
		t.Fatal(err)
	}
	header, err := audioasset.FloatWAVHeader(48000, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	data := append(header, make([]byte, 8)...)
	var parts []project.Asset
	for _, name := range []string{"exports/input-1-001.wav", "exports/input-1-002.wav"} {
		if err = s.root.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
		hash, err := audioasset.SHA256(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, project.Asset{Path: name, Format: "wav", SHA256: hash, Channels: 1, RateHz: 48000, Frames: 2})
	}
	// Same dimensions, different PCM after the caller pinned the export.
	data[len(data)-1] ^= 1
	if err = s.root.WriteFile(parts[1].Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	out := parts[0]
	out.Frames = 4
	dest := s.wavPath("broken")
	if _, err = s.joinLane(dest, out, parts); err == nil {
		t.Fatal("accepted a replaced part")
	}
	if _, err = s.root.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("left a partial join", err)
	}
}
