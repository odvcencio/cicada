package audioasset

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func cic11Chunk(id string, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(payload)))
	b.Write(payload)
	if len(payload)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func cic11WAV(chunks ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4))
	b.WriteString("WAVE")
	for _, c := range chunks {
		b.Write(c)
	}
	data := b.Bytes()
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	return data
}

func cic11StereoFmt() []byte {
	payload := make([]byte, 16)
	binary.LittleEndian.PutUint16(payload[0:], 1)
	binary.LittleEndian.PutUint16(payload[2:], 2)
	binary.LittleEndian.PutUint32(payload[4:], 48_000)
	binary.LittleEndian.PutUint32(payload[8:], 48_000*6)
	binary.LittleEndian.PutUint16(payload[12:], 6)
	binary.LittleEndian.PutUint16(payload[14:], 24)
	return cic11Chunk("fmt ", payload)
}

func TestCIC11LayoutReportsValidatedChunkOffsets(t *testing.T) {
	pcm := make([]byte, 24*6) // 24 stereo 24-bit frames
	cica := cic11Chunk("cica", make([]byte, 16))
	data := cic11WAV(
		cic11Chunk("JUNK", []byte("abc")), // odd, before fmt
		cic11StereoFmt(),
		cic11Chunk("bext", []byte("Desc!")), // odd, before data
		cic11Chunk("data", pcm),
		cic11Chunk("LIST", []byte("INFOx")), // odd, between data and cica
		cica,
	)
	layout, err := ReadWAVLayout(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	h := layout.Header
	if h.DataOffset != 12+12+24+14+8 || h.DataBytes != int64(len(pcm)) || h.Frames != 24 {
		t.Fatalf("header offsets: %+v", h)
	}
	wantIDs := []string{"JUNK", "fmt ", "bext", "data", "LIST", "cica"}
	if len(layout.Chunks) != len(wantIDs) {
		t.Fatalf("chunks %+v", layout.Chunks)
	}
	at := int64(12)
	for i, id := range wantIDs {
		c := layout.Chunks[i]
		if c.ID != id || c.Offset != at {
			t.Fatalf("chunk %d: %+v, want %s at %d", i, c, id, at)
		}
		at += 8 + c.Size + c.Size%2
	}
	if layout.FileSize != int64(len(data)) {
		t.Fatalf("file size %d, want %d", layout.FileSize, len(data))
	}
	// ReadWAVHeader stays the same scan without the chunk list.
	h2, err := ReadWAVHeader(bytes.NewReader(data))
	if err != nil || h2 != h {
		t.Fatalf("header mismatch: %+v vs %+v, %v", h2, h, err)
	}
}

func TestCIC11LayoutRejectsMalformedChunks(t *testing.T) {
	pcm := make([]byte, 6*2)
	valid := cic11WAV(cic11StereoFmt(), cic11Chunk("data", pcm))
	cases := map[string][]byte{
		"duplicate fmt":  cic11WAV(cic11StereoFmt(), cic11StereoFmt(), cic11Chunk("data", pcm)),
		"duplicate data": cic11WAV(cic11StereoFmt(), cic11Chunk("data", pcm), cic11Chunk("data", pcm)),
		"empty data":     cic11WAV(cic11StereoFmt(), cic11Chunk("data", nil)),
		"truncated":      valid[:len(valid)-1],
		"overflow chunk": func() []byte {
			bad := cic11Chunk("JUNK", []byte("abcd"))
			binary.LittleEndian.PutUint32(bad[4:], 0xffffffff)
			return cic11WAV(cic11StereoFmt(), bad, cic11Chunk("data", pcm))
		}(),
		"missing pad": func() []byte {
			// An odd JUNK payload with no pad byte before fmt.
			var b bytes.Buffer
			b.WriteString("JUNK")
			_ = binary.Write(&b, binary.LittleEndian, uint32(3))
			b.WriteString("abc")
			return cic11WAV(cic11StereoFmt(), b.Bytes(), cic11Chunk("data", pcm))
		}(),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadWAVLayout(bytes.NewReader(data)); err == nil {
				t.Fatal("accepted a malformed WAV")
			}
			if _, err := ReadWAVHeader(bytes.NewReader(data)); err == nil {
				t.Fatal("header scan accepted a malformed WAV")
			}
		})
	}
}
