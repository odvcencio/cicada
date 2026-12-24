//go:build !tinygo && !js

package wingbeat

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
)

func feedSet(t *testing.T, s *Stage, take *Take, rate, n int) {
	t.Helper()
	left, right := make([]float32, 256), make([]float32, 256)
	in := [][]float32{make([]float32, 256), make([]float32, 256)}
	for i := range left {
		left[i] = .125
		right[i] = -.25
		in[0][i] = .5
		in[1][i] = -.125
	}
	for i := 0; i < n; i += 256 {
		if i == 256*10 {
			m := DefaultMix()
			m.Position = .7
			s.SetMix(m)
		}
		size := min(n-i, 256)
		s.ObserveInput(liveplay.Performance{Rate: rate, Tick: int64(i), Changes: 42}, left[:size], right[:size], capture.Block{SampleRate: rate, DeviceEpoch: 1}, 1, in, 0)
		if i%(256*300) == 0 {
			deadline := time.Now().Add(5 * time.Second)
			for take.samples.Load() < int64(i) && time.Now().Before(deadline) {
				select {
				case <-take.Done():
					t.Fatal(take.err)
				default:
					time.Sleep(time.Millisecond)
				}
			}
		}
	}
}

func TestJournalProcessExit(t *testing.T) {
	if dir := os.Getenv("CICADA_TEST_CRASH_DIR"); dir != "" {
		var s Stage
		take, err := s.RecordSession(DefaultMix(), &InputMix{Source: "stereo", Gain: .5}, dir, "original", true)
		if err != nil {
			t.Fatal(err)
		}
		feedSet(t, &s, take, 48000, 48000+2048)
		for take.SavedSamples() < 48000 {
			time.Sleep(time.Millisecond)
		}
		// Leave an incomplete next packet and exit without Stop, Close or defers.
		if _, err := take.audio.Write([]byte{1, 2, 3}); err != nil {
			t.Fatal(err)
		}
		os.Exit(53)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestJournalProcessExit$")
	cmd.Env = append(os.Environ(), "CICADA_TEST_CRASH_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err == nil || cmd.ProcessState.ExitCode() != 53 {
		t.Fatal(err, string(out))
	}
	found, err := Recoveries(dir)
	if err != nil || len(found) != 1 || !found[0].Torn || found[0].Samples != 48000 || found[0].Revision != "original" {
		t.Fatal(found, err)
	}
	take, info, err := Recover(dir, found[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	if !take.Multitrack() || info.Rate != 48000 {
		t.Fatal(info)
	}
	if err := Forget(dir, info.ID); !errors.Is(err, errBusy) {
		t.Fatal("deleted active recovery", err)
	}
	r := take.journal.reader()
	pcm, err := io.ReadAll(r)
	if err != nil || len(pcm) != 48000*8 {
		t.Fatal(len(pcm), err)
	}
	if sample(pcm, 0) != .375 || sample(pcm, 1) != -.3125 || r.pics[0].Mix.Position != .7 || r.pics[0].State.Changes != 42 {
		t.Fatal("different mix or visuals")
	}
	dest, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	files, err := take.WriteTracks(t.Context(), dest, nil)
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	for i, f := range files {
		b, err := dest.ReadFile(f)
		channels := 1
		if i == 0 {
			channels = 2
		}
		if err != nil || len(b) != 44+48000*channels*4 || sample(b[44:], 0) != []float32{.125, .5, -.125}[i] {
			t.Fatal(f, len(b), err)
		}
	}
}

func sample(b []byte, i int) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
}

func TestJournalMovieAndDamage(t *testing.T) {
	var s Stage
	dir := t.TempDir()
	take, err := s.RecordSession(DefaultMix(), nil, dir, "original", false)
	if err != nil {
		t.Fatal(err)
	}
	id := take.RecordingID()
	feedSet(t, &s, take, 44100, 22107)
	if found, err := Recoveries(dir); err != nil || len(found) != 0 {
		t.Fatal(found, err)
	}
	if err = take.Release(true); err != nil {
		t.Fatal(err)
	}
	if len(take.pictures) != 0 || take.SavedSamples() != 22107 {
		t.Fatal("unflushed tail")
	}
	recovered, info, err := Recover(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	movie, err := os.CreateTemp(t.TempDir(), "*.mov")
	if err != nil {
		t.Fatal(err)
	}
	defer movie.Close()
	if err = recovered.Movie(t.Context(), movie, nil); err != nil {
		t.Fatal(err)
	}
	bytesOnDisk, err := os.ReadFile(movie.Name())
	if err != nil || !bytes.Contains(bytesOnDisk, words(1, 57)) || info.Samples != 22107 {
		t.Fatal("wrong final duration", info, err)
	}
	if err = recovered.Release(true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".wbr")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-11] ^= 0x1
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	damaged, _, err := Recover(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(damaged.Verify(t.Context()), errDamage) {
		t.Fatal("accepted corrupt packet")
	}
	if err = damaged.Release(true); err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(path, 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err = Recover(dir, id); !errors.Is(err, errDamage) {
		t.Fatal("accepted broken header", err)
	}
	if err = Forget(dir, id); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("journal remains")
	}
	if err = Forget(dir, "../bad"); err == nil {
		t.Fatal("unsafe id")
	}
}

func TestJournalBoundedAndAligned(t *testing.T) {
	var stage Stage
	dir := t.TempDir()
	selection := InputMix{Source: "mono2", Gain: .5, OffsetMS: 100}
	take, err := stage.RecordSession(DefaultMix(), &selection, filepath.Join(dir, "new", "workspace", "wingbeat"), "rev", true)
	selection.Gain = 1
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	const n = 48000*15 + 77
	feedSet(t, &stage, take, 48000, n)
	take.Stop()
	<-take.Done()
	if take.err != nil || take.SavedSamples() != n || len(take.pictures) != 0 || cap(take.pictures) > 128 {
		t.Fatal(take.err, take.SavedSamples(), cap(take.pictures))
	}
	r := take.journal.reader()
	pcm, err := io.ReadAll(r)
	if err != nil || len(pcm) != n*8 || sample(pcm, 2*(n-4801)) != .0625 || sample(pcm, 2*(n-4800)) != .125 {
		t.Fatal(len(pcm), err)
	}
	if err := take.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestJournalLongWAVBoundaries(t *testing.T) {
	for _, rate := range []int64{44100, 48000, 96000, 192000, 384000} {
		part, block := wavePartSamples(rate), rate*packetFrames/FPS
		if part%block != 0 || 36+part*8 > math.MaxUint32 || 36+(part+block)*8 <= math.MaxUint32 {
			t.Fatalf("bad split at %d Hz: %d", rate, part)
		}
		if h := waveHeader(rate, part, 2); int64(binary.LittleEndian.Uint32(h[4:])) != 36+part*8 {
			t.Fatalf("oversize WAV at %d Hz", rate)
		}
	}
	// Use the same writer with a short part size to check the crossing
	// without allocating a 4 GiB fixture or writing gigabytes during CI.
	var s Stage
	take, err := s.RecordSession(DefaultMix(), &InputMix{Source: "stereo", Gain: 1}, t.TempDir(), "long", true)
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	feedSet(t, &s, take, 48000, 48000+77)
	take.Stop()
	<-take.Done()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := take.WriteTrackParts(t.Context(), root, .25, nil); err == nil {
		t.Fatal("accepted a cut inside a packet")
	}
	files, err := take.WriteTrackParts(t.Context(), root, .5, nil)
	if err != nil || len(files) != 9 || files[0] != "program-001.wav" || files[8] != "input-2-003.wav" {
		t.Fatal(files, err)
	}
	for i, name := range files {
		data, err := root.ReadFile(name)
		frames, channels := 24000, 1
		if i >= 6 {
			frames = 77
		}
		if i%3 == 0 {
			channels = 2
		}
		if err != nil || len(data) != 44+frames*channels*4 || int(binary.LittleEndian.Uint32(data[40:])) != len(data)-44 || sample(data[44:], (frames-1)*channels) != []float32{.125, .5, -.125}[i%3] {
			t.Fatal(name, len(data), err)
		}
	}
}
