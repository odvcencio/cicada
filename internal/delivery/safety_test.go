package delivery

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWritersRefuseSameFileAndKeepSource(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(5000, 2, 16)
	src := writeWAV(t, dir, "mix.wav", 1, 48000, 2, 16, pcm)
	orig := mustRead(t, src)
	if err := os.Symlink(src, filepath.Join(dir, "link.wav")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, filepath.Join(dir, "hard.wav")); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []string{
		filepath.Join(dir, ".", "mix.wav"),
		filepath.Join(dir, "sub", "..", "mix.wav"),
		filepath.Join(dir, "link.wav"),
		filepath.Join(dir, "hard.wav"),
	} {
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := InsertBWF(src, dst, BWFMeta{}); err == nil || !strings.Contains(err.Error(), "same file") {
			t.Errorf("InsertBWF to %s: %v", dst, err)
		}
		if err := TranscodeWAVToFLAC(src, dst, nil); err == nil || !strings.Contains(err.Error(), "same file") {
			t.Errorf("TranscodeWAVToFLAC to %s: %v", dst, err)
		}
		if !bytes.Equal(mustRead(t, src), orig) {
			t.Fatalf("source changed after %s", dst)
		}
	}
}

func TestFailedWriteKeepsExistingOutput(t *testing.T) {
	dir := t.TempDir()
	// 3 frames: FLAC refuses it (fewer than 16), after the destination is chosen.
	pcm, _ := synthPCM(3, 2, 16)
	src := writeWAV(t, dir, "short.wav", 1, 48000, 2, 16, pcm)
	dst := filepath.Join(dir, "out.flac")
	if err := os.WriteFile(dst, []byte("previous deliverable"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := TranscodeWAVToFLAC(src, dst, nil); err == nil {
		t.Fatal("want refusal")
	}
	if got := mustRead(t, dst); string(got) != "previous deliverable" {
		t.Fatalf("existing output changed: %q", got)
	}
	// A bad tag fails after the checks that precede creation of the file.
	good, _ := synthPCM(5000, 2, 16)
	src = writeWAV(t, dir, "ok.wav", 1, 48000, 2, 16, good)
	if err := TranscodeWAVToFLAC(src, dst, Tags{KeyTitle: "bad \xff"}); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("want UTF-8 refusal: %v", err)
	}
	if got := mustRead(t, dst); string(got) != "previous deliverable" {
		t.Fatalf("existing output changed: %q", got)
	}
	// A truncated source chunk fails while copying, after the temp file exists.
	whole := mustRead(t, src)
	cut := filepath.Join(dir, "cut.wav")
	if err := os.WriteFile(cut, whole[:len(whole)-100], 0o644); err != nil {
		t.Fatal(err)
	}
	bwf := filepath.Join(dir, "out.wav")
	if err := os.WriteFile(bwf, []byte("previous wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InsertBWF(cut, bwf, BWFMeta{}); err == nil {
		t.Fatal("want refusal for a truncated chunk")
	}
	if got := mustRead(t, bwf); string(got) != "previous wav" {
		t.Fatalf("existing output changed: %q", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*tmp-*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestFLACRefusesPartialFramesAndUncodableRates(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(5000, 2, 16)
	odd := writeWAV(t, dir, "odd.wav", 1, 48000, 2, 16, append(append([]byte{}, pcm...), 1, 2))
	if err := TranscodeWAVToFLAC(odd, filepath.Join(dir, "odd.flac"), nil); err == nil || !strings.Contains(err.Error(), "whole number") {
		t.Fatalf("partial frame: %v", err)
	}
	rate := writeWAV(t, dir, "rate.wav", 1, 100001, 2, 16, pcm)
	if err := TranscodeWAVToFLAC(rate, filepath.Join(dir, "rate.flac"), nil); err == nil || !strings.Contains(err.Error(), "100001") {
		t.Fatalf("rate: %v", err)
	}
	big := strings.Repeat("x", 1<<24)
	ok := writeWAV(t, dir, "ok.wav", 1, 48000, 2, 16, pcm)
	if err := TranscodeWAVToFLAC(ok, filepath.Join(dir, "big.flac"), Tags{KeyComment: big}); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("big tag: %v", err)
	}
}
