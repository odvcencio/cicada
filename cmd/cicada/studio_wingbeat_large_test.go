package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
)

// This exercises the real RIFF boundary, including the journal, Studio write
// gate and agent deadline. Allow 26 GiB of temporary disk space for copies.
func TestWingbeatLargeSession(t *testing.T) {
	if os.Getenv("CICADA_TEST_RF64") != "1" {
		t.Skip("set CICADA_TEST_RF64=1 for a full-size split import and comp")
	}
	agentProject(t)
	score := strings.NewReplacer("tempo 120", "tempo 30", "main*8", "main*800").Replace(agentSong)
	if err := os.WriteFile("mix.cicada", []byte(score), 0600); err != nil {
		t.Fatal(err)
	}
	b := openBindingSession(t)
	const rate = 96000
	const first = 536832000 // last complete half second that fits stereo RIFF
	const frames = 537600000
	id := rand.Text()
	folder := filepath.Join("exports", "wingbeat-"+id)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for i, n := range []int64{first, frames - first} {
		header, err := audioasset.FloatWAVHeader(rate, 2, n)
		if err != nil || len(header) != 44 {
			t.Fatal(err)
		}
		for _, track := range []string{"program", "track-01-Room"} {
			f, err := os.Create(filepath.Join(folder, fmt.Sprintf("%s-%03d.wav", track, i+1)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(header); err != nil {
				t.Fatal(err)
			}
			if err = f.Truncate(44 + n*8); err != nil {
				t.Fatal(err)
			}
			if track != "program" {
				marker := float32(i+1) / 4
				at := int64(0)
				if i == 0 {
					at = n - 1
				}
				var sample [8]byte
				binary.LittleEndian.PutUint32(sample[:], math.Float32bits(marker))
				binary.LittleEndian.PutUint32(sample[4:], math.Float32bits(-marker))
				if _, err = f.WriteAt(sample[:], 44+at*8); err != nil {
					t.Fatal(err)
				}
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	g := b.lanes().Groups[0]
	if g.Error != "" || g.End*200 != frames || g.Parts != 2 {
		t.Fatalf("large recording: %+v", g)
	}
	t.Logf("placing %d frames from two RIFF parts", g.Frames)
	b.call("studio_sound", b.laneEdit("place", id))
	files, err := filepath.Glob(filepath.Join(takeRoot(b.s.path), "audio", "comps", "*.wav"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, err := audioasset.ReadWAVHeader(f)
	if err != nil || h.DataOffset != 80 || h.Frames != frames || h.Channels != 2 {
		t.Fatal(h, err)
	}
	var boundary [16]byte
	if _, err = f.ReadAt(boundary[:], h.DataOffset+(first-1)*8); err != nil {
		t.Fatal(err)
	}
	for i, want := range []float32{.25, -.25, .5, -.5} {
		if got := math.Float32frombits(binary.LittleEndian.Uint32(boundary[i*4:])); got != want {
			t.Fatalf("at split sample %d: %f, want %f", i, got, want)
		}
	}
	t.Logf("verified %d-byte RF64 stereo comp with exact frames on both sides of the split", h.DataOffset+h.DataBytes)
}
