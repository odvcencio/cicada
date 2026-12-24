//go:build !tinygo && !js

package wingbeat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/takejournal"
)

// One private file per live set. Each packet covers up to 15 pictures and
// precisely their audio, across all channels. An interrupted final packet
// is invisible. Complete packets are checked before any output is published.
const (
	RecoverySchema = "cicada.wingbeat.recovery.v1"
	packetFrames   = 15
	packetHeader   = 24
	maxMetadata    = 128 << 10
)

var journalID = regexp.MustCompile(`^[A-Za-z0-9]{26}$`)
var errDamage = errors.New("damaged Wingbeat recording, original retained")

type Recovery struct {
	Schema     string    `json:"schema"`
	ID         string    `json:"id"`
	Created    time.Time `json:"created"`
	Revision   string    `json:"source_revision"`
	Mix        Mix       `json:"mix"`
	Input      *InputMix `json:"input,omitempty"`
	Multitrack bool      `json:"multitrack,omitempty"`
	Samples    int64     `json:"samples,omitempty"`
	Rate       int64     `json:"sample_rate,omitempty"`
	Torn       bool      `json:"torn_tail,omitempty"`
	Error      string    `json:"error,omitempty"`
}
type savedPicture struct {
	State liveplay.Performance
	Mix   Mix
}
type journal struct {
	Recovery
	file       *os.File
	unlock     func()
	start, end int64
	buffer     bytes.Buffer
}

func (j *journal) stride() int {
	if j.Multitrack {
		return 16
	}
	return 8
}
func (j *journal) close(remove bool) error {
	j.unlock()
	err := j.file.Close()
	if remove && err == nil {
		err = os.Remove(j.file.Name())
		if err == nil {
			err = takejournal.SyncDirectory(filepath.Dir(j.file.Name()))
		}
	}
	return err
}

// Remember which ancestors were absent before MkdirAll. Flushing the new
// journal's directory alone cannot persist its name in a newly created parent.
func makeRecordingDir(dir string) error {
	var parents []string
	for path := filepath.Clean(dir); ; {
		if _, err := os.Stat(path); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(path)
		if path == parent {
			return os.ErrNotExist
		}
		parents = append(parents, parent)
		path = parent
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, parent := range parents {
		if err := takejournal.SyncDirectory(parent); err != nil {
			return err
		}
	}
	return nil
}

func startJournal(dir, revision string, m Mix, in *InputMix, tracks bool) (*journal, error) {
	if in != nil {
		// The caller can reuse its input settings after arming. Keep this
		// recording's mix identical for live and recovered exports.
		selected := *in
		in = &selected
	}
	if tracks && in == nil {
		return nil, fmt.Errorf("select one or both inputs for multitrack recording")
	}
	if err := makeRecordingDir(dir); err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	id := rand.Text()
	f, err := os.OpenFile(filepath.Join(dir, id+".wbr"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	unlock, err := takejournal.LockRecording(f)
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	j := &journal{Recovery: Recovery{Schema: RecoverySchema, ID: id, Created: time.Now().UTC(), Revision: revision, Mix: m, Input: in, Multitrack: tracks}, file: f, unlock: unlock}
	meta, err := json.Marshal(j.Recovery)
	if err == nil {
		err = j.packet(meta, nil, 0)
	}
	if err == nil {
		err = takejournal.SyncRecordingDirectory(d)
	}
	if err != nil {
		j.close(true)
		return nil, err
	}
	j.start = j.end
	return j, nil
}

// Lengths and running sample position are covered by the same checksum as
// the payload. The fixed header also allows cheap discovery without loading PCM.
func (j *journal) packet(meta, data []byte, rate int64) error {
	if len(meta) > maxMetadata {
		return errDamage
	}
	var h [packetHeader]byte
	binary.LittleEndian.PutUint32(h[:], uint32(len(meta)))
	binary.LittleEndian.PutUint32(h[4:], uint32(len(data)))
	binary.LittleEndian.PutUint32(h[8:], uint32(rate))
	binary.LittleEndian.PutUint64(h[12:], uint64(j.Samples))
	sum := crc32.Update(crc32.ChecksumIEEE(h[:20]), crc32.IEEETable, meta)
	binary.LittleEndian.PutUint32(h[20:], crc32.Update(sum, crc32.IEEETable, data))
	for _, p := range [][]byte{h[:], meta, data} {
		if _, err := j.file.Write(p); err != nil {
			return err
		}
	}
	if err := j.file.Sync(); err != nil {
		return err
	}
	j.end += int64(len(h) + len(meta) + len(data))
	return nil
}

// Only the disk worker calls checkpoint. The visual queue can run ahead
// of the PCM by the recording offset. Keep that lookahead for the next packet.
func (t *Take) checkpoint(final bool) error {
	j := t.journal
	if j == nil {
		return nil
	}
	rate := t.rate.Load()
	if rate == 0 {
		return nil
	}
	if rate > 384000 || rate < 8000 {
		return fmt.Errorf("unsupported live sample rate %d", rate)
	}
	step := int(rate / FPS)
	size := step * packetFrames * j.stride()
	for j.buffer.Len() >= size || final && j.buffer.Len() > 0 {
		n := min(size, j.buffer.Len())
		frames := n / j.stride()
		count := (frames + step - 1) / step
		if len(t.pictures) < count {
			return errDamage
		}
		pics := make([]savedPicture, count)
		for i, p := range t.pictures[:count] {
			pics[i] = savedPicture{p.state, p.mix}
		}
		meta, err := json.Marshal(pics)
		if err != nil {
			return err
		}
		if err = j.packet(meta, j.buffer.Next(n), rate); err != nil {
			return err
		}
		t.pictures = t.pictures[count:]
		j.Rate = rate
		j.Samples += int64(frames)
		t.saved.Store(j.Samples)
	}
	if final && j.Samples != t.samples.Load() {
		return errDamage
	}
	return nil
}

// SavedSamples counts only frames successfully flushed to the journal.
func (t *Take) SavedSamples() int64 { return t.saved.Load() }
func (t *Take) RecordingID() string {
	if t.journal == nil {
		return ""
	}
	return t.journal.ID
}

// readPacket bounds every allocation before reading potentially torn data.
func (j *journal) readPacket(off, limit, at int64, full bool) (next, rate, frames int64, meta, data []byte, err error) {
	var h [packetHeader]byte
	if limit-off < packetHeader {
		err = io.ErrUnexpectedEOF
		return
	}
	if _, err = j.file.ReadAt(h[:], off); err != nil {
		return
	}
	m, n := int64(binary.LittleEndian.Uint32(h[:])), int64(binary.LittleEndian.Uint32(h[4:]))
	rate = int64(binary.LittleEndian.Uint32(h[8:]))
	frames = n / int64(j.stride())
	badHeader := m == 0 || m > maxMetadata || int64(binary.LittleEndian.Uint64(h[12:])) != at
	badRate := rate < 8000 || rate > 384000 || rate%FPS != 0 || j.Rate != 0 && rate != j.Rate
	badAudio := n%int64(j.stride()) != 0 || frames < 1 || frames > packetFrames*rate/FPS
	if badHeader || off == 0 && (rate != 0 || n != 0) || off != 0 && (badRate || badAudio) {
		err = errDamage
		return
	}
	next = off + packetHeader + m + n
	if next > limit {
		err = io.ErrUnexpectedEOF
		return
	}
	if !full {
		return
	}
	buf := make([]byte, m+n)
	if _, err = j.file.ReadAt(buf, off+packetHeader); err != nil {
		return
	}
	if crc32.Update(crc32.ChecksumIEEE(h[:20]), crc32.IEEETable, buf) != binary.LittleEndian.Uint32(h[20:]) {
		err = errDamage
		return
	}
	meta, data = buf[:m], buf[m:]
	return
}

var errBusy = errors.New("Wingbeat recording is still open")

func lockRecording(dir, id string) (*journal, error) {
	if !journalID.MatchString(id) {
		return nil, fmt.Errorf("invalid Wingbeat recovery id")
	}
	path := filepath.Join(dir, id+".wbr")
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errDamage
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	unlock, err := takejournal.LockRecording(f)
	if err != nil {
		f.Close()
		return nil, errBusy
	}
	j := &journal{file: f, unlock: unlock}
	st, err := f.Stat()
	if err != nil || !os.SameFile(info, st) {
		j.close(false)
		return nil, errDamage
	}
	return j, nil
}

func openJournal(dir, id string) (*journal, error) {
	j, err := lockRecording(dir, id)
	if err != nil {
		return nil, err
	}
	valid := false
	defer func() {
		if !valid {
			j.close(false)
		}
	}()
	st, err := j.file.Stat()
	if err != nil {
		return nil, err
	}
	next, _, _, meta, _, err := j.readPacket(0, st.Size(), 0, true)
	if err != nil || json.Unmarshal(meta, &j.Recovery) != nil || j.Schema != RecoverySchema || j.ID != id ||
		j.Samples != 0 || j.Rate != 0 || j.Mix.Validate() != nil || j.Input != nil && j.Input.Validate() != nil ||
		j.Multitrack && j.Input == nil {
		return nil, errDamage
	}
	j.start, j.end = next, next
	for j.end < st.Size() {
		next, rate, n, _, _, err := j.readPacket(j.end, st.Size(), j.Samples, false)
		if err == io.ErrUnexpectedEOF {
			j.Torn = true
			break
		}
		if err != nil || j.Samples+n > math.MaxUint32 || j.Samples%(packetFrames*rate/FPS) != 0 {
			return nil, errDamage
		}
		j.end, j.Rate, j.Samples = next, rate, j.Samples+n
	}
	valid = true
	return j, nil
}

// Recoveries reads private recording headers. Opening an active file never
// waits for its writer and never grants a second recovery owner.
func Recoveries(dir string) ([]Recovery, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Recovery{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Recovery{}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".wbr")
		if !ok || !journalID.MatchString(id) {
			continue
		}
		j, err := openJournal(dir, id)
		if errors.Is(err, errBusy) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			out = append(out, Recovery{ID: id, Error: errDamage.Error()})
			continue
		}
		info := j.Recovery
		j.close(false)
		if info.Samples == 0 {
			info.Error = "no complete audio checkpoint"
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b Recovery) int { return b.Created.Compare(a.Created) })
	return out, nil
}

func Recover(dir, id string) (*Take, Recovery, error) {
	j, err := openJournal(dir, id)
	if err != nil {
		return nil, Recovery{}, err
	}
	if j.Samples == 0 {
		j.close(false)
		return nil, Recovery{}, fmt.Errorf("no complete audio checkpoint")
	}
	t := &Take{audio: j.file, journal: j, done: make(chan struct{})}
	t.samples.Store(j.Samples)
	t.saved.Store(j.Samples)
	t.rate.Store(j.Rate)
	if j.Input != nil {
		t.input = &inputWriter{mix: *j.Input}
	}
	close(t.done)
	return t, j.Recovery, nil
}
func Forget(dir, id string) error {
	j, err := lockRecording(dir, id)
	if err != nil {
		return err
	}
	return j.close(true)
}

// Playback reads a single validated packet at a time. An export can be
// retried after cancellation or a failed disk write without touching the log.
type replay struct {
	j        *journal
	off, pos int64
	pics     []savedPicture
	pcm      []byte
}

func (j *journal) reader() *replay { return &replay{j: j, off: j.start} }
func (r *replay) next() error {
	if r.off >= r.j.end {
		return io.EOF
	}
	next, rate, n, meta, pcm, err := r.j.readPacket(r.off, r.j.end, r.pos, true)
	if err != nil {
		return err
	}
	var pics []savedPicture
	step := rate / FPS
	if json.Unmarshal(meta, &pics) != nil || int64(len(pics)) != (n+step-1)/step {
		return errDamage
	}
	for _, p := range pics {
		if p.Mix.Validate() != nil || p.State.Rate != int(rate) || p.State.Count < 0 || p.State.Count > len(p.State.Notes) {
			return errDamage
		}
	}
	r.off, r.pos, r.pics, r.pcm = next, r.pos+n, pics, pcm
	return nil
}

func (r *replay) Read(p []byte) (int, error) {
	if len(r.pcm) == 0 {
		if err := r.next(); err != nil {
			return 0, err
		}
	}
	n := min(len(p)/8, len(r.pcm)/r.j.stride())
	if n == 0 {
		return 0, io.ErrShortBuffer
	}
	if !r.j.Multitrack {
		copy(p, r.pcm[:n*8])
	} else {
		gain := r.j.Input.Gain
		for i := range n {
			x := r.pcm[i*16:]
			value := func(off int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(x[off:])) }
			if err := writeSample(p[8*i:], stereo{value(0) + value(8)*gain, value(4) + value(12)*gain}); err != nil {
				return 0, err
			}
		}
	}
	r.pcm = r.pcm[n*r.j.stride():]
	return n * 8, nil
}

func (r *replay) picture(start int64) (Frame, Mix) {
	p := r.pics[(start/(r.j.Rate/FPS))%packetFrames]
	f := Played(p.State)
	f.input = r.j.Input != nil
	return f, p.Mix
}

func (t *Take) Verify(ctx context.Context) error {
	select {
	case <-t.done:
		if t.err != nil {
			return t.err
		}
	default:
		return errBusy
	}
	if t.journal == nil {
		return fmt.Errorf("take has no recovery journal")
	}
	r := t.journal.reader()
	for r.off < r.j.end {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.next(); err != nil {
			return err
		}
	}
	return nil
}
