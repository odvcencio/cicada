package delivery

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"time"
)

// BWFMeta is the metadata InsertBWF writes and ReadBWF returns. It follows
// EBU Tech 3285 (BWF) version 2 for bext and Tech 3285 supplement 5 for iXML.
// The loudness fields hold LUFS, LU or dBTP; they are stored as integers times
// 100, and a nil pointer writes the "not used" value 0x7FFF.
//
// Dates and times are written only when the caller supplies them: this package
// never reads a clock.
type BWFMeta struct {
	Description         string // bext, at most 256 ASCII characters
	Originator          string // bext, at most 32 ASCII characters
	OriginatorReference string // bext, at most 32 ASCII characters
	OriginationDate     string // bext, "YYYY-MM-DD" or empty
	OriginationTime     string // bext, "HH:MM:SS" or empty
	TimeReference       uint64 // bext, first sample since midnight
	LoudnessValue       *float64
	LoudnessRange       *float64
	MaxTruePeakLevel    *float64
	MaxMomentaryLUFS    *float64
	MaxShortTermLUFS    *float64
	CodingHistory       string // bext, ASCII text after the fixed fields

	// DeriveOriginationTime asks InsertBWF to fill an empty OriginationTime
	// with the time of day that TimeReference names at the file's sample rate
	// (BWF defines TimeReference as the first sample since midnight). It stays
	// empty when TimeReference reaches 24 hours or more.
	DeriveOriginationTime bool

	IXML string // iXML chunk body, written when not empty

	// LIST/INFO strings, written when not empty.
	Title   string // INAM
	Artist  string // IART
	Date    string // ICRD
	ISRC    string // ISRC
	Album   string // IPRD
	Track   string // ITRK
	Comment string // ICMT
}

// BWFFromTags maps the shared keys onto a BWFMeta: title, artist, date, isrc,
// album, track and comment go to LIST/INFO; the rest go to bext.
func BWFFromTags(t Tags) (BWFMeta, error) {
	var m BWFMeta
	if err := t.Validate(); err != nil {
		return m, err
	}
	m.Title, m.Artist, m.Date, m.ISRC = t[KeyTitle], t[KeyArtist], t[KeyDate], t[KeyISRC]
	m.Album, m.Track, m.Comment = t[KeyAlbum], t[KeyTrack], t[KeyComment]
	m.Description, m.Originator, m.OriginatorReference = t[KeyDescription], t[KeyOriginator], t[KeyOriginatorReference]
	if v, ok := t[KeyTimeReference]; ok {
		m.TimeReference, _ = strconv.ParseUint(v, 10, 64)
		m.DeriveOriginationTime = true
	}
	// A date of the form YYYY-MM-DD fills bext OriginationDate; the form
	// YYYY-MM-DDTHH:MM:SS (or a space for the T) also fills OriginationTime.
	// Any other text stays in the LIST/INFO ICRD field only.
	if d, clock, ok := splitDate(t[KeyDate]); ok {
		m.OriginationDate = d
		if clock != "" {
			m.OriginationTime = clock
		}
	}
	return m, nil
}

// splitDate recognizes a calendar date, with an optional time of day.
func splitDate(v string) (date, clock string, ok bool) {
	date = v
	if len(v) == len("2006-01-02T15:04:05") && (v[10] == 'T' || v[10] == ' ') {
		date, clock = v[:10], v[11:]
		if _, err := time.Parse("15:04:05", clock); err != nil {
			return "", "", false
		}
	}
	if !dateRE.MatchString(date) {
		return "", "", false
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return "", "", false
	}
	return date, clock, true
}

// timeOfDay formats a sample count at a rate as HH:MM:SS, and reports false
// when it is 24 hours or more.
func timeOfDay(samples uint64, rate uint32) (string, bool) {
	if rate == 0 {
		return "", false
	}
	secs := samples / uint64(rate)
	if secs >= 86400 {
		return "", false
	}
	return fmt.Sprintf("%02d:%02d:%02d", secs/3600, secs/60%60, secs%60), true
}

// ErrNoBEXT is returned by ReadBWF for a WAV without a bext chunk.
var ErrNoBEXT = errors.New("the WAV has no bext chunk")

const (
	bextFixed    = 602
	loudUnused   = 0x7FFF
	maxRIFFBytes = 1<<32 - 1
)

var (
	dateRE = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	timeRE = regexp.MustCompile(`^[0-9]{2}:[0-9]{2}:[0-9]{2}$`)
)

type riffChunk struct {
	id   string
	off  int64 // offset of the chunk header
	size int64 // payload bytes, without padding
}

// scanRIFF lists the chunks of a RIFF WAVE file. A missing pad byte after the
// last chunk is tolerated.
func scanRIFF(f *os.File) ([]riffChunk, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var h [12]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return nil, errors.New("truncated RIFF header")
	}
	if string(h[:4]) != "RIFF" || string(h[8:]) != "WAVE" {
		return nil, errors.New("not a RIFF WAVE file")
	}
	limit := int64(binary.LittleEndian.Uint32(h[4:])) + 8
	if limit > fi.Size() {
		return nil, fmt.Errorf("RIFF size says %d bytes, the file has %d", limit, fi.Size())
	}
	var out []riffChunk
	for off := int64(12); off < limit; {
		if limit-off < 8 {
			return nil, errors.New("truncated chunk header")
		}
		var ch [8]byte
		if _, err := f.ReadAt(ch[:], off); err != nil {
			return nil, err
		}
		size := int64(binary.LittleEndian.Uint32(ch[4:]))
		if off+8+size > limit {
			return nil, fmt.Errorf("chunk %q at %d runs past the end of the RIFF", string(ch[:4]), off)
		}
		out = append(out, riffChunk{string(ch[:4]), off, size})
		off += 8 + size + size&1
	}
	return out, nil
}

type segment struct {
	id     string
	data   []byte // used when src is false
	srcOff int64  // payload offset in the source, when src is true
	n      int64
	src    bool
}

func (s segment) padded() int64 { return 8 + s.n + s.n&1 }

func ascii(name string, s string, max int) error {
	if len(s) > max {
		return fmt.Errorf("%s is %d characters; the limit is %d", name, len(s), max)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return fmt.Errorf("%s has a character outside printable ASCII at byte %d", name, i)
		}
	}
	return nil
}

func loud(name string, v *float64) (int16, error) {
	if v == nil {
		return loudUnused, nil
	}
	x := math.Round(*v * 100)
	if math.IsNaN(x) || x >= loudUnused || x < math.MinInt16 {
		return 0, fmt.Errorf("%s %v is outside the range bext can store (-327.68 to 327.66)", name, *v)
	}
	return int16(x), nil
}

func (m BWFMeta) bext() ([]byte, error) {
	if err := ascii("description", m.Description, 256); err != nil {
		return nil, err
	}
	if err := ascii("originator", m.Originator, 32); err != nil {
		return nil, err
	}
	if err := ascii("originator_reference", m.OriginatorReference, 32); err != nil {
		return nil, err
	}
	if m.OriginationDate != "" && !dateRE.MatchString(m.OriginationDate) {
		return nil, fmt.Errorf("origination date %q: expected YYYY-MM-DD", m.OriginationDate)
	}
	if m.OriginationTime != "" && !timeRE.MatchString(m.OriginationTime) {
		return nil, fmt.Errorf("origination time %q: expected HH:MM:SS", m.OriginationTime)
	}
	for i := 0; i < len(m.CodingHistory); i++ {
		c := m.CodingHistory[i]
		if (c < 0x20 && c != '\r' && c != '\n') || c > 0x7e {
			return nil, fmt.Errorf("coding history has a character outside ASCII at byte %d", i)
		}
	}
	b := make([]byte, bextFixed, bextFixed+len(m.CodingHistory))
	copy(b[0:], m.Description)
	copy(b[256:], m.Originator)
	copy(b[288:], m.OriginatorReference)
	copy(b[320:], m.OriginationDate)
	copy(b[330:], m.OriginationTime)
	binary.LittleEndian.PutUint64(b[338:], m.TimeReference)
	binary.LittleEndian.PutUint16(b[346:], 2) // version
	// b[348:412] is the UMID, left zero.
	fields := []struct {
		name string
		v    *float64
	}{
		{"loudness value", m.LoudnessValue}, {"loudness range", m.LoudnessRange},
		{"max true peak level", m.MaxTruePeakLevel}, {"max momentary loudness", m.MaxMomentaryLUFS},
		{"max short-term loudness", m.MaxShortTermLUFS},
	}
	for i, f := range fields {
		x, err := loud(f.name, f.v)
		if err != nil {
			return nil, err
		}
		binary.LittleEndian.PutUint16(b[412+2*i:], uint16(x))
	}
	// b[422:602] is reserved, left zero.
	return append(b, m.CodingHistory...), nil
}

func (m BWFMeta) info() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("INFO")
	for _, e := range []struct{ id, v string }{
		{"INAM", m.Title}, {"IART", m.Artist}, {"ICRD", m.Date}, {"ISRC", m.ISRC},
		{"IPRD", m.Album}, {"ITRK", m.Track}, {"ICMT", m.Comment},
	} {
		if e.v == "" {
			continue
		}
		if bytes.IndexByte([]byte(e.v), 0) >= 0 {
			return nil, fmt.Errorf("%s text holds a NUL byte", e.id)
		}
		n := len(e.v) + 1 // the NUL terminator counts
		b.WriteString(e.id)
		binary.Write(&b, binary.LittleEndian, uint32(n))
		b.WriteString(e.v)
		b.WriteByte(0)
		if n&1 == 1 {
			b.WriteByte(0)
		}
	}
	if b.Len() == 4 {
		return nil, nil
	}
	return b.Bytes(), nil
}

// InsertBWF copies srcWAV to dstWAV with RIFF, fmt, bext (version 2), an
// optional iXML chunk, an optional LIST/INFO chunk, any other chunk that sat
// before data, then data and every trailing chunk of the source (including
// Cicada's cica chunk) byte for byte. Source bext, iXML and LIST/INFO chunks
// are replaced. Every chunk is padded to an even length.
func InsertBWF(srcWAV, dstWAV string, m BWFMeta) (err error) {
	if srcWAV == dstWAV {
		return errors.New("source and destination are the same file")
	}
	if m.ISRC != "" {
		if err := ValidateISRC(m.ISRC); err != nil {
			return err
		}
	}
	bext, err := m.bext()
	if err != nil {
		return err
	}
	info, err := m.info()
	if err != nil {
		return err
	}
	in, err := os.Open(srcWAV)
	if err != nil {
		return err
	}
	defer in.Close()
	srcInfo, err := in.Stat()
	if err != nil {
		return err
	}
	if err := refuseSameFile(srcInfo, srcWAV, dstWAV); err != nil {
		return err
	}
	chunks, err := scanRIFF(in)
	if err != nil {
		return fmt.Errorf("%s: %w", srcWAV, err)
	}

	var fmtSeg *segment
	var pre, post []segment
	dataSeen := false
	for _, c := range chunks {
		s := segment{id: c.id, srcOff: c.off + 8, n: c.size, src: true}
		switch c.id {
		case "bext", "iXML":
			continue
		case "LIST":
			var typ [4]byte
			if c.size >= 4 {
				in.ReadAt(typ[:], c.off+8)
			}
			if string(typ[:]) == "INFO" {
				continue
			}
		case "fmt ":
			if fmtSeg != nil {
				return fmt.Errorf("%s: duplicate fmt chunk", srcWAV)
			}
			fmtSeg = &s
			continue
		case "data":
			if dataSeen {
				return fmt.Errorf("%s: duplicate data chunk", srcWAV)
			}
			dataSeen = true
		}
		switch {
		case c.id == "data":
			post = append(post, s) // data first in post
		case dataSeen:
			post = append(post, s)
		default:
			pre = append(pre, s)
		}
	}
	if fmtSeg == nil || !dataSeen {
		return fmt.Errorf("%s: missing fmt or data chunk", srcWAV)
	}

	if m.DeriveOriginationTime && m.OriginationTime == "" {
		var f [8]byte
		if _, err := in.ReadAt(f[:], fmtSeg.srcOff+4); err == nil {
			if clock, ok := timeOfDay(m.TimeReference, binary.LittleEndian.Uint32(f[:4])); ok {
				m.OriginationTime = clock
				if bext, err = m.bext(); err != nil {
					return err
				}
			}
		}
	}

	segs := []segment{*fmtSeg, {id: "bext", data: bext, n: int64(len(bext))}}
	if m.IXML != "" {
		segs = append(segs, segment{id: "iXML", data: []byte(m.IXML), n: int64(len(m.IXML))})
	}
	if info != nil {
		segs = append(segs, segment{id: "LIST", data: info, n: int64(len(info))})
	}
	segs = append(segs, pre...)
	segs = append(segs, post...)

	total := int64(4)
	for _, s := range segs {
		total += s.padded()
	}
	if total > maxRIFFBytes {
		return fmt.Errorf("the result is %d bytes; RIFF holds at most 4 GiB (RF64 is not supported)", total)
	}

	// Write beside the destination and rename on success, so a failure leaves
	// an existing destination as it was.
	out, release, err := createBeside(dstWAV)
	if err != nil {
		return err
	}
	defer release()
	tmp := out.Name()
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp, dstWAV)
		}
		if err != nil {
			os.Remove(tmp)
		}
	}()
	var hdr [12]byte
	copy(hdr[:], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:], uint32(total))
	copy(hdr[8:], "WAVE")
	if _, err = out.Write(hdr[:]); err != nil {
		return err
	}
	for _, s := range segs {
		var ch [8]byte
		copy(ch[:], s.id)
		binary.LittleEndian.PutUint32(ch[4:], uint32(s.n))
		if _, err = out.Write(ch[:]); err != nil {
			return err
		}
		if s.src {
			var copied int64
			copied, err = io.CopyN(out, io.NewSectionReader(in, s.srcOff, s.n), s.n)
			if err != nil {
				return fmt.Errorf("copying the %q chunk of %s: %w", s.id, srcWAV, err)
			}
			if copied != s.n {
				return fmt.Errorf("copying the %q chunk of %s: copied %d of %d bytes", s.id, srcWAV, copied, s.n)
			}
		} else if _, err = out.Write(s.data); err != nil {
			return err
		}
		if s.n&1 == 1 {
			if _, err = out.Write([]byte{0}); err != nil {
				return err
			}
		}
	}
	return nil
}

func cstr(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func unloud(b []byte) *float64 {
	v := int16(binary.LittleEndian.Uint16(b))
	if v == loudUnused {
		return nil
	}
	x := float64(v) / 100
	return &x
}

// ReadBWF reads the bext, iXML and LIST/INFO metadata of a WAV file. It returns
// ErrNoBEXT when the file has no bext chunk.
func ReadBWF(path string) (BWFMeta, error) {
	var m BWFMeta
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer f.Close()
	chunks, err := scanRIFF(f)
	if err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}
	haveBext := false
	for _, c := range chunks {
		switch c.id {
		case "bext":
			if c.size < bextFixed {
				return m, fmt.Errorf("%s: bext chunk is %d bytes; the fixed part is %d", path, c.size, bextFixed)
			}
			b := make([]byte, c.size)
			if _, err := f.ReadAt(b, c.off+8); err != nil {
				return m, err
			}
			haveBext = true
			m.Description = cstr(b[0:256])
			m.Originator = cstr(b[256:288])
			m.OriginatorReference = cstr(b[288:320])
			m.OriginationDate = cstr(b[320:330])
			m.OriginationTime = cstr(b[330:338])
			m.TimeReference = binary.LittleEndian.Uint64(b[338:])
			if binary.LittleEndian.Uint16(b[346:]) >= 2 {
				m.LoudnessValue = unloud(b[412:])
				m.LoudnessRange = unloud(b[414:])
				m.MaxTruePeakLevel = unloud(b[416:])
				m.MaxMomentaryLUFS = unloud(b[418:])
				m.MaxShortTermLUFS = unloud(b[420:])
			}
			m.CodingHistory = string(bytes.TrimRight(b[bextFixed:], "\x00"))
		case "iXML":
			b := make([]byte, c.size)
			if _, err := f.ReadAt(b, c.off+8); err != nil {
				return m, err
			}
			m.IXML = string(bytes.TrimRight(b, "\x00"))
		case "LIST":
			if c.size < 4 {
				continue
			}
			b := make([]byte, c.size)
			if _, err := f.ReadAt(b, c.off+8); err != nil {
				return m, err
			}
			if string(b[:4]) != "INFO" {
				continue
			}
			for o := 4; o+8 <= len(b); {
				n64 := uint64(binary.LittleEndian.Uint32(b[o+4:]))
				if uint64(o)+8+n64 > uint64(len(b)) {
					return m, fmt.Errorf("%s: LIST/INFO entry %q runs past its chunk", path, string(b[o:o+4]))
				}
				n := int(n64) // at most len(b), so it fits
				v := cstr(b[o+8 : o+8+n])
				switch string(b[o : o+4]) {
				case "INAM":
					m.Title = v
				case "IART":
					m.Artist = v
				case "ICRD":
					m.Date = v
				case "ISRC":
					m.ISRC = v
				case "IPRD":
					m.Album = v
				case "ITRK":
					m.Track = v
				case "ICMT":
					m.Comment = v
				}
				o += 8 + n + n&1
			}
		}
	}
	if !haveBext {
		return m, ErrNoBEXT
	}
	return m, nil
}
