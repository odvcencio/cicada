package audioasset

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"sync"
)

// PreviewPins belongs to one interactive session. Only fully verified WAVs
// enter the cache. It keeps no audio, paths to reopen or open descriptors.
// Its zero value is ready for use. A nil cache always hashes the whole file.
type PreviewPins struct {
	mu     sync.Mutex
	recent []*previewPin
	pages  int
}

const (
	previewPage    = 128 << 10
	maxPinPages    = (16 << 20) / sha256.Size
	maxPinnedFiles = 128
)

type previewPin struct {
	info   os.FileInfo
	change int64
	hash   string
	header WAVHeader
	pages  [][sha256.Size]byte
}

func (p *previewPin) matches(info os.FileInfo, change int64) bool {
	return change != 0 && p.change == change && p.info.Size() == info.Size() &&
		p.info.ModTime().Equal(info.ModTime()) && os.SameFile(p.info, info)
}

func (c *PreviewPins) lookup(info os.FileInfo, change int64, expected string) *previewPin {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, p := range c.recent {
		if p.hash == expected && p.matches(info, change) {
			copy(c.recent[1:i+1], c.recent[:i])
			c.recent[0] = p
			return p
		}
	}
	return nil
}

func (c *PreviewPins) keep(p *previewPin) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Simultaneous preview requests may have verified the same file.
	for _, old := range c.recent {
		if old.hash == p.hash && old.matches(p.info, p.change) {
			return
		}
	}
	for len(c.recent) >= maxPinnedFiles || c.pages+len(p.pages) > maxPinPages {
		i := len(c.recent) - 1
		c.pages -= len(c.recent[i].pages)
		c.recent[i] = nil
		c.recent = c.recent[:i]
	}
	c.recent = append(c.recent, nil)
	copy(c.recent[1:], c.recent)
	c.recent[0] = p
	c.pages += len(p.pages)
}

// CheckedWAV describes the exact bytes checked by Inspect. The owner of
// the file also owns Reader, which is for one worker. SHA256 remains
// available on a WAV format error so the caller can report both problems.
type CheckedWAV struct {
	SHA256 string
	Header WAVHeader
	Reader io.ReaderAt
}

// Inspect checks a freshly opened regular file. The caller must compare
// SHA256 with the expected pin and validate the declared audio dimensions.
// A change to file identity, size, write time or change time triggers a full
// check. On a cache hit, Reader also checks each page before releasing PCM.
func (c *PreviewPins) Inspect(ctx context.Context, f *os.File, info os.FileInfo, expected string) (CheckedWAV, error) {
	if err := ctx.Err(); err != nil {
		return CheckedWAV{}, err
	}
	var change int64
	if c != nil && info.Size() > 0 && info.Size() <= int64(maxPinPages)*previewPage {
		change = previewChange(f, info)
	}
	if change == 0 {
		hash, err := SHA256(cancelableReader{ctx, f})
		if err != nil {
			return CheckedWAV{}, err
		}
		h, err := ReadWAVHeader(f)
		return CheckedWAV{hash, h, f}, err
	}
	p := c.lookup(info, change, expected)
	if p == nil {
		p = &previewPin{info: info, change: change}
		if err := p.scan(ctx, f); err != nil {
			return CheckedWAV{}, err
		}
		h, err := ReadWAVHeader(f)
		if err != nil {
			return CheckedWAV{SHA256: p.hash}, err
		}
		after, err := f.Stat()
		if err != nil {
			return CheckedWAV{}, err
		}
		if !p.matches(after, previewChange(f, after)) {
			return CheckedWAV{}, fmt.Errorf("audio file changed during verification")
		}
		p.header = h
		if p.hash == expected {
			c.keep(p)
		}
	}
	return CheckedWAV{p.hash, p.header, &pageReader{file: f, pin: p, page: -1}}, nil
}

type cancelableReader struct {
	ctx  context.Context
	file *os.File
}

func (r cancelableReader) Read(dst []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(dst)
}

func (p *previewPin) scan(ctx context.Context, f *os.File) error {
	size := p.info.Size()
	p.pages = make([][sha256.Size]byte, (size-1)/previewPage+1)
	buf := make([]byte, min(size, previewPage))
	whole := sha256.New()
	for i := range p.pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		offset := int64(i) * previewPage
		b := buf[:min(size-offset, previewPage)]
		if _, err := f.ReadAt(b, offset); err != nil {
			return err
		}
		p.pages[i] = sha256.Sum256(b)
		if len(p.pages) == 1 {
			p.hash = fmt.Sprintf("%x", p.pages[i])
			return nil
		}
		whole.Write(b)
	}
	p.hash = fmt.Sprintf("%x", whole.Sum(nil))
	return nil
}

// One raw page per reader. Invalidate before filling so a failed read or
// verification never leaves a hit pointing at unverified data.
type pageReader struct {
	file *os.File
	pin  *previewPin
	page int64
	buf  []byte
}

func (r *pageReader) ReadAt(dst []byte, at int64) (int, error) {
	if at < 0 {
		return 0, fmt.Errorf("negative audio offset")
	}
	size := r.pin.info.Size()
	written := 0
	for len(dst) > 0 {
		if at >= size {
			return written, io.EOF
		}
		i := at / previewPage
		offset := i * previewPage
		n := min(size-offset, previewPage)
		if r.page != i {
			r.page = -1
			if r.buf == nil {
				r.buf = make([]byte, min(size, previewPage))
			}
			if _, err := r.file.ReadAt(r.buf[:n], offset); err != nil {
				return written, err
			}
			if sha256.Sum256(r.buf[:n]) != r.pin.pages[i] {
				return written, fmt.Errorf("audio page %d differs from the verified hash", i)
			}
			r.page = i
		}
		take := copy(dst, r.buf[at-offset:n])
		written += take
		at += int64(take)
		dst = dst[take:]
	}
	return written, nil
}
