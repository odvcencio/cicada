package delivery

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/meta"

	"m31labs.dev/cicada/audioasset"
)

// synthPCM returns interleaved little-endian PCM and the per-channel samples.
// The signal is an integer triangle wave plus an integer pseudo-random dither,
// so the bytes (and the pinned hash below) do not depend on the architecture.
func synthPCM(frames, channels, bits int) ([]byte, [][]int32) {
	amp := int64(1) << (bits - 2)
	per := make([][]int32, channels)
	var out []byte
	seed := uint32(12345)
	for c := range per {
		per[c] = make([]int32, frames)
	}
	for i := 0; i < frames; i++ {
		for c := 0; c < channels; c++ {
			seed = seed*1664525 + 1013904223
			noise := int64(seed>>24) - 128
			period := int64(200 + 37*c)
			p := int64(i) % period
			if p > period/2 {
				p = period - p
			}
			tri := (p*2*amp)/period*2 - amp // -amp .. amp
			v := int32(tri + noise)
			per[c][i] = v
			if bits == 16 {
				out = binary.LittleEndian.AppendUint16(out, uint16(int16(v)))
			} else {
				out = append(out, byte(v), byte(v>>8), byte(v>>16))
			}
		}
	}
	return out, per
}

func chunk(id string, payload []byte) []byte {
	b := append([]byte(id), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(payload)))
	b = append(b, payload...)
	if len(payload)&1 == 1 {
		b = append(b, 0)
	}
	return b
}

func fmtChunk(code uint16, rate, channels, bits int) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:], code)
	binary.LittleEndian.PutUint16(p[2:], uint16(channels))
	binary.LittleEndian.PutUint32(p[4:], uint32(rate))
	binary.LittleEndian.PutUint32(p[8:], uint32(rate*channels*bits/8))
	binary.LittleEndian.PutUint16(p[12:], uint16(channels*bits/8))
	binary.LittleEndian.PutUint16(p[14:], uint16(bits))
	return chunk("fmt ", p)
}

func riff(chunks ...[]byte) []byte {
	body := []byte("WAVE")
	for _, c := range chunks {
		body = append(body, c...)
	}
	b := append([]byte("RIFF"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(body)))
	return append(b, body...)
}

func writeWAV(t *testing.T, dir, name string, code uint16, rate, channels, bits int, pcm []byte, trailing ...[]byte) string {
	t.Helper()
	cs := [][]byte{fmtChunk(code, rate, channels, bits), chunk("data", pcm)}
	cs = append(cs, trailing...)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, riff(cs...), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func decodeFLAC(t *testing.T, path string) (*flac.Stream, [][]int32) {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	s, err := flac.Parse(fh)
	if err != nil {
		t.Fatal(err)
	}
	var per [][]int32
	for {
		fr, err := s.ParseNext()
		if err != nil {
			break
		}
		if per == nil {
			per = make([][]int32, len(fr.Subframes))
		}
		for c, sf := range fr.Subframes {
			per[c] = append(per[c], sf.Samples...)
		}
	}
	return s, per
}

func TestFLACRoundTrip(t *testing.T) {
	for _, bits := range []int{16, 24} {
		dir := t.TempDir()
		const rate = 44100
		frames := 2 * rate // 2 seconds; the last block is partial
		pcm, want := synthPCM(frames, 2, bits)
		wav := writeWAV(t, dir, "in.wav", 1, rate, 2, bits, pcm)
		out := filepath.Join(dir, "out.flac")
		tags := Tags{KeyTitle: "Song", KeyArtist: "Me", KeyISRC: "USABC2400001"}
		if err := TranscodeWAVToFLAC(wav, out, tags); err != nil {
			t.Fatalf("%d bit: %v", bits, err)
		}
		s, got := decodeFLAC(t, out)
		if s.Info.NSamples != uint64(frames) || int(s.Info.BitsPerSample) != bits || int(s.Info.SampleRate) != rate {
			t.Fatalf("%d bit: streaminfo %+v", bits, s.Info)
		}
		for c := range want {
			if len(got) != len(want) || len(got[c]) != frames {
				t.Fatalf("%d bit: channel %d has %d samples, want %d", bits, c, len(got[c]), frames)
			}
			for i := range want[c] {
				if got[c][i] != want[c][i] {
					t.Fatalf("%d bit: channel %d sample %d = %d, want %d", bits, c, i, got[c][i], want[c][i])
				}
			}
		}
		if s.Info.MD5sum != md5.Sum(pcm) {
			t.Fatalf("%d bit: STREAMINFO MD5 %x, want %x", bits, s.Info.MD5sum, md5.Sum(pcm))
		}
		got1 := vorbis(s)
		if got1["TITLE"] != "Song" || got1["ARTIST"] != "Me" || got1["ISRC"] != "USABC2400001" || len(got1) != 3 {
			t.Fatalf("%d bit: vorbis comments %v", bits, got1)
		}
	}
}

func vorbis(s *flac.Stream) map[string]string {
	m := map[string]string{}
	for _, b := range s.Blocks {
		if vc, ok := b.Body.(*meta.VorbisComment); ok {
			for _, kv := range vc.Tags {
				m[kv[0]] = kv[1]
			}
		}
	}
	return m
}

func TestFLACMonoAndFloatRefusal(t *testing.T) {
	dir := t.TempDir()
	pcm, want := synthPCM(5000, 1, 16)
	wav := writeWAV(t, dir, "m.wav", 1, 48000, 1, 16, pcm)
	out := filepath.Join(dir, "m.flac")
	if err := TranscodeWAVToFLAC(wav, out, nil); err != nil {
		t.Fatal(err)
	}
	_, got := decodeFLAC(t, out)
	if !bytes.Equal(int32Bytes(got[0]), int32Bytes(want[0])) {
		t.Fatal("mono samples differ")
	}
	fl := writeWAV(t, dir, "f.wav", 3, 48000, 2, 32, make([]byte, 8*100))
	err := TranscodeWAVToFLAC(fl, filepath.Join(dir, "f.flac"), nil)
	if !errors.Is(err, ErrFLACNeedsIntegerPCM) {
		t.Fatalf("float WAV: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "f.flac")); serr == nil {
		t.Fatal("a refused transcode left a file")
	}
	i32 := writeWAV(t, dir, "i.wav", 1, 48000, 2, 32, make([]byte, 8*100))
	if err := TranscodeWAVToFLAC(i32, filepath.Join(dir, "i.flac"), nil); err == nil {
		t.Fatal("32-bit PCM must be refused")
	}
	short := writeWAV(t, dir, "s.wav", 1, 48000, 1, 16, pcm[:2*15])
	if err := TranscodeWAVToFLAC(short, filepath.Join(dir, "s.flac"), nil); err == nil {
		t.Fatal("a 15-frame file must be refused")
	}
	if err := TranscodeWAVToFLAC(wav, out, Tags{"isrc": "bad"}); err == nil {
		t.Fatal("bad ISRC must be refused")
	}
}

func int32Bytes(v []int32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, uint32(x))
	}
	return b
}

// TestFLACPinnedHash pins the encoded bytes. It must pass unchanged on amd64,
// arm64 and WebAssembly. Change it only with a stated reason.
func TestFLACPinnedHash(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(20000, 2, 24)
	wav := writeWAV(t, dir, "in.wav", 1, 48000, 2, 24, pcm)
	out := filepath.Join(dir, "out.flac")
	if err := TranscodeWAVToFLAC(wav, out, Tags{KeyTitle: "Pinned", KeyTrack: "1"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	const want = "96ed19066e7175ad3e6df9a92c4e960e6702c91e87cecca3f99192e07c6a45e1"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("sha256 %s, want %s", got, want)
	}
}

func f(v float64) *float64 { return &v }

func TestBWFInsertReadBack(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(1000, 2, 24)
	cica := []byte("cica-payload-odd")   // even length
	cica2 := []byte("odd-length-chunk!") // odd length: 17
	wav := writeWAV(t, dir, "src.wav", 1, 48000, 2, 24, pcm, chunk("cica", cica), chunk("zzzz", cica2))
	dst := filepath.Join(dir, "dst.wav")
	m := BWFMeta{
		Description: "odd", Originator: "cicada", OriginatorReference: "REF123",
		OriginationDate: "2026-12-05", OriginationTime: "12:34:56", TimeReference: 1<<33 + 7,
		LoudnessValue: f(-14.04), LoudnessRange: f(6.5), MaxTruePeakLevel: f(-1.2),
		MaxMomentaryLUFS: f(-9.87), MaxShortTermLUFS: nil,
		CodingHistory: "A=PCM,F=48000,W=24,M=stereo\r\n",
		IXML:          "<BWFXML><PROJECT>x</PROJECT></BWFXML>",
		Title:         "Title!", Artist: "Art", Date: "2026", ISRC: "USABC2400001",
		Album: "Alb", Track: "3", Comment: "c",
	}
	if err := InsertBWF(wav, dst, m); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBWF(dst)
	if err != nil {
		t.Fatal(err)
	}
	if got.LoudnessValue == nil || *got.LoudnessValue != -14.04 || *got.LoudnessRange != 6.5 ||
		*got.MaxTruePeakLevel != -1.2 || *got.MaxMomentaryLUFS != -9.87 || got.MaxShortTermLUFS != nil {
		t.Fatalf("loudness fields: %+v", got)
	}
	got.LoudnessValue, got.LoudnessRange, got.MaxTruePeakLevel, got.MaxMomentaryLUFS = nil, nil, nil, nil
	m.LoudnessValue, m.LoudnessRange, m.MaxTruePeakLevel, m.MaxMomentaryLUFS = nil, nil, nil, nil
	if got != m {
		t.Fatalf("read back %+v\nwant %+v", got, m)
	}
	// data and trailing chunks are byte-identical.
	chunks := func(p string) map[string][]byte {
		f, _ := os.Open(p)
		defer f.Close()
		cs, err := scanRIFF(f)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]byte{}
		for _, c := range cs {
			b := make([]byte, c.size)
			f.ReadAt(b, c.off+8)
			out[c.id] = b
		}
		return out
	}
	a, b := chunks(wav), chunks(dst)
	for _, id := range []string{"fmt ", "data", "cica", "zzzz"} {
		if !bytes.Equal(a[id], b[id]) || len(b[id]) == 0 {
			t.Fatalf("chunk %q changed", id)
		}
	}
	raw, _ := os.ReadFile(dst)
	if len(raw)&1 != 0 || !bytes.HasSuffix(raw, append(cica2, 0)) {
		t.Fatal("the odd trailing chunk is not padded")
	}
	// Order: fmt, bext, iXML, LIST, data, cica, zzzz.
	f, _ := os.Open(dst)
	cs, _ := scanRIFF(f)
	f.Close()
	var order []string
	for _, c := range cs {
		order = append(order, c.id)
	}
	if want := "fmt  bext iXML LIST data cica zzzz"; join(order) != want {
		t.Fatalf("order %q, want %q", join(order), want)
	}
	// audioasset accepts the result.
	af, _ := os.Open(dst)
	defer af.Close()
	h, err := audioasset.ReadWAVHeader(af)
	if err != nil || h.Frames != 1000 || h.BitDepth != 24 || h.RateHz != 48000 {
		t.Fatalf("ReadWAVHeader: %+v %v", h, err)
	}
}

func join(s []string) string {
	o := ""
	for i, x := range s {
		if i > 0 {
			o += " "
		}
		o += x
	}
	return o
}

func TestBWFOddTextPadsAndReplaces(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(10, 1, 16)
	wav := writeWAV(t, dir, "src.wav", 1, 44100, 1, 16, pcm)
	one := filepath.Join(dir, "one.wav")
	// Odd text lengths everywhere: INAM "ab" + NUL = 3 bytes, iXML 3 bytes, history 3 bytes.
	m := BWFMeta{Description: "x", Title: "ab", IXML: "<a>"[:3], CodingHistory: "abc"}
	if err := InsertBWF(wav, one, m); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(one)
	if len(raw)&1 != 0 || binary.LittleEndian.Uint32(raw[4:]) != uint32(len(raw)-8) {
		t.Fatal("RIFF size or length parity wrong")
	}
	f, _ := os.Open(one)
	if _, err := audioasset.ReadWAVHeader(f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	// A second insert replaces the first one's chunks instead of stacking them.
	two := filepath.Join(dir, "two.wav")
	if err := InsertBWF(one, two, BWFMeta{Description: "second"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBWF(two)
	if err != nil || got.Description != "second" || got.Title != "" || got.IXML != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if bytes.Count(mustRead(t, two), []byte("bext")) != 1 {
		t.Fatal("bext chunk duplicated")
	}
	if _, err := ReadBWF(wav); !errors.Is(err, ErrNoBEXT) {
		t.Fatalf("plain WAV: %v", err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBWFRefusals(t *testing.T) {
	dir := t.TempDir()
	pcm, _ := synthPCM(10, 1, 16)
	wav := writeWAV(t, dir, "src.wav", 1, 44100, 1, 16, pcm)
	dst := filepath.Join(dir, "d.wav")
	long := string(bytes.Repeat([]byte("a"), 257))
	for name, m := range map[string]BWFMeta{
		"long description": {Description: long},
		"non-ascii":        {Originator: "caf\u00e9"},
		"bad date":         {OriginationDate: "5 Dec"},
		"bad time":         {OriginationTime: "noon"},
		"bad isrc":         {ISRC: "us-abc-24-00001"},
		"loudness range":   {LoudnessValue: f(400)},
	} {
		if err := InsertBWF(wav, dst, m); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Errorf("%s: a refused insert left a file", name)
		}
	}
	// No wall clock: with no date supplied the date field stays empty.
	if err := InsertBWF(wav, dst, BWFMeta{Description: "d"}); err != nil {
		t.Fatal(err)
	}
	if g, _ := ReadBWF(dst); g.OriginationDate != "" || g.OriginationTime != "" {
		t.Fatalf("date or time written without being supplied: %+v", g)
	}
}

func TestBWFFromTags(t *testing.T) {
	m, err := BWFFromTags(Tags{KeyTitle: "T", KeyTimeReference: "96000", KeyDescription: "D", KeyAlbum: "A"})
	if err != nil || m.Title != "T" || m.TimeReference != 96000 || m.Description != "D" || m.Album != "A" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := BWFFromTags(Tags{"bogus": "1"}); err == nil {
		t.Fatal("unknown key accepted")
	}
	if _, err := BWFFromTags(Tags{KeyTimeReference: "-1"}); err == nil {
		t.Fatal("negative time_reference accepted")
	}
}

func TestValidateISRC(t *testing.T) {
	for _, s := range []string{"USABC2400001", "GBXYZ9900123", "FR1A32500009", "QZ9H81234567"} {
		if err := ValidateISRC(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "usabc2400001", "US-ABC-24-00001", "USABC240000", "USABC24000012", "1SABC2400001", "USABC240000A", "USABC2400001\n"} {
		if err := ValidateISRC(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestPresets(t *testing.T) {
	type row struct {
		lufs      *float64
		dbtp      float64
		rate, bit int
	}
	want := map[string]row{
		"streaming": {f(-14), -1, 0, 0},
		"apple":     {f(-16), -1, 0, 0},
		"ebu-r128":  {f(-23), -1, 0, 0},
		"atsc-a85":  {f(-24), -2, 0, 0},
		"cd":        {nil, -1, 44100, 16},
	}
	if len(Presets) != len(want) {
		t.Fatalf("%d presets, want %d", len(Presets), len(want))
	}
	for name, w := range want {
		p, ok := Presets[name]
		if !ok || p.Name != name || p.TruePeakDBTP != w.dbtp {
			t.Fatalf("%s: %+v", name, p)
		}
		if (p.LoudnessLUFS == nil) != (w.lufs == nil) || (w.lufs != nil && *p.LoudnessLUFS != *w.lufs) {
			t.Errorf("%s: loudness %v", name, p.LoudnessLUFS)
		}
		if (p.Rate == nil) != (w.rate == 0) || (w.rate != 0 && *p.Rate != w.rate) {
			t.Errorf("%s: rate %v", name, p.Rate)
		}
		if (p.Bits == nil) != (w.bit == 0) || (w.bit != 0 && *p.Bits != w.bit) {
			t.Errorf("%s: bits %v", name, p.Bits)
		}
	}
	if got := join(PresetNames()); got != "apple atsc-a85 cd ebu-r128 streaming" {
		t.Fatalf("names %q", got)
	}
}

// TestFLACExtremeSignals covers the constant, verbatim and wide-Rice paths:
// silence, full-scale noise, a full-scale square wave and a sixteen-sample file and a short last block.
func TestFLACExtremeSignals(t *testing.T) {
	for _, bits := range []int{16, 24} {
		maxv := int32(1)<<(bits-1) - 1
		minv := -maxv - 1
		seed := uint32(7)
		var want []int32
		for i := 0; i < 4096+500; i++ {
			switch {
			case i < 1000: // silence in block one: constant subframes
				want = append(want, 0)
			case i < 2500: // full-scale noise
				seed = seed*1664525 + 1013904223
				want = append(want, int32(int64(seed)*int64(maxv-minv)>>32)+minv)
			default: // full-scale square wave
				if (i/3)%2 == 0 {
					want = append(want, maxv)
				} else {
					want = append(want, minv)
				}
			}
		}
		for _, n := range []int{len(want), 4096 + 5, 16} {
			var pcm []byte
			for _, v := range want[:n] {
				if bits == 16 {
					pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v)))
				} else {
					pcm = append(pcm, byte(v), byte(v>>8), byte(v>>16))
				}
			}
			dir := t.TempDir()
			wav := writeWAV(t, dir, "in.wav", 1, 96000, 1, bits, pcm)
			out := filepath.Join(dir, "o.flac")
			if err := TranscodeWAVToFLAC(wav, out, nil); err != nil {
				t.Fatal(err)
			}
			s, got := decodeFLAC(t, out)
			if !bytes.Equal(int32Bytes(got[0]), int32Bytes(want[:n])) {
				t.Fatalf("%d bit, %d samples: decoded samples differ", bits, n)
			}
			if s.Info.MD5sum != md5.Sum(pcm) {
				t.Fatalf("%d bit, %d samples: MD5 mismatch", bits, n)
			}
		}
	}
}
