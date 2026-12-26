package audioasset

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
)

func TestPreviewPins(t *testing.T) {
	data := testwav.Bytes(48000, 2, 24, 71000, 1)
	path := filepath.Join(t.TempDir(), "take.wav")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	var pins PreviewPins
	open := func(c *PreviewPins, want string) CheckedWAV {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.Inspect(t.Context(), f, st, want)
		if err != nil || v.SHA256 != hash || v.Header.Frames != 71000 {
			t.Fatal(v, err)
		}
		return v
	}
	open(&pins, "wrong")
	if len(pins.recent) != 0 {
		t.Fatal("cached mismatched pin")
	}
	plain := open(nil, hash)
	first := open(&pins, hash)
	next := open(&pins, hash)
	for _, v := range []CheckedWAV{plain, first, next} {
		if v.Header != first.Header {
			t.Fatal(v.Header)
		}
		for _, off := range []int{10, previewPage - 3, previewPage + 33, len(data) - 9, 0} {
			buf := make([]byte, 31)
			n, err := v.Reader.ReadAt(buf, int64(off))
			want := min(len(buf), len(data)-off)
			if n != want || !bytes.Equal(buf[:n], data[off:off+n]) || (err != nil && err != io.EOF) || (err == io.EOF) != (n < len(buf)) {
				t.Fatalf("at %d read %d: %v", off, n, err)
			}
		}
	}
	if len(pins.recent) == 0 {
		t.Skip("no reliable change time, complete hash checks only")
	}
	a, b := first.Reader.(*pageReader), next.Reader.(*pageReader)
	if a.pin != b.pin || a == b || len(pins.recent) != 1 || pins.pages != 4 {
		t.Fatal("expected one pin and private read buffers")
	}
	if _, err := a.ReadAt(make([]byte, 1), -1); err == nil {
		t.Fatal("negative offset")
	}
	t.Logf("verified %d bytes in %d pages", len(data), pins.pages)
}

func TestPreviewRejectsChangedAudio(t *testing.T) {
	data := testwav.Bytes(48000, 2, 16, 96000, 1)
	path := filepath.Join(t.TempDir(), "source.wav")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	var c PreviewPins
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Inspect(t.Context(), f, st, hash)
	if err != nil || v.SHA256 != hash {
		t.Fatal(v, err)
	}
	if _, ok := v.Reader.(*pageReader); !ok {
		t.Skip("no file change time")
	}
	// Change bytes after opening. A cached page lookup on a different
	// page must still verify exactly the bytes that would be decoded.
	before := make([]byte, 16)
	if _, err := v.Reader.ReadAt(before, 100); err != nil {
		t.Fatal(err)
	}
	data[previewPage+100] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, 16)
	if n, err := v.Reader.ReadAt(dst, previewPage+100); n != 0 || err == nil || !strings.Contains(err.Error(), "verified hash") || !bytes.Equal(dst, make([]byte, 16)) {
		t.Fatalf("changed bytes escaped: %d, %v", n, err)
	}
	if _, err := v.Reader.ReadAt(dst, 100); err != nil || !bytes.Equal(dst, before) {
		t.Fatal("corrupt page hit after verification failed", err)
	}
	g, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	st2, err := g.Stat()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Inspect(t.Context(), g, st2, hash)
	if err != nil || got.SHA256 == hash || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || len(c.recent) != 1 {
		t.Fatal("restoring write time hid new content", got, err)
	}
}

func TestPreviewPinsConcurrency(t *testing.T) {
	data := testwav.Bytes(48000, 1, 16, 48000, 1)
	path := filepath.Join(t.TempDir(), "source.wav")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	var pins PreviewPins
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			f, err := os.Open(path)
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				t.Error(err)
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := pins.Inspect(ctx, f, st, hash); !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
			v, err := pins.Inspect(t.Context(), f, st, hash)
			if err != nil || v.SHA256 != hash {
				t.Error(v, err)
				return
			}
			dst := make([]byte, len(data))
			if _, err := v.Reader.ReadAt(dst, 0); err != nil || !bytes.Equal(dst, data) {
				t.Error("invalid concurrent read", err)
			}
		})
	}
	wg.Wait()
	if len(pins.recent) > 1 {
		t.Error("duplicated pin")
	}
}

func TestPreviewPinsBounded(t *testing.T) {
	var pins PreviewPins
	for i := range maxPinnedFiles + 11 {
		pins.keep(&previewPin{hash: fmt.Sprint(i), pages: make([][sha256.Size]byte, 1)})
	}
	if len(pins.recent) != maxPinnedFiles || pins.pages != maxPinnedFiles || pins.recent[0].hash != fmt.Sprint(maxPinnedFiles+10) {
		t.Fatal("file budget", len(pins.recent), pins.pages)
	}
	// Check the digest budget independently of the file count.
	pins.pages = maxPinPages
	pins.keep(&previewPin{hash: "one", pages: make([][sha256.Size]byte, 3)})
	if pins.pages != maxPinPages || len(pins.recent) != maxPinnedFiles-2 {
		t.Fatal("page budget", len(pins.recent), pins.pages)
	}
}
