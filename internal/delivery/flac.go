package delivery

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"
)

// ErrFLACNeedsIntegerPCM is returned for a floating-point WAV: FLAC stores
// integers, and converting float samples here would be an undeclared change of
// the music.
var ErrFLACNeedsIntegerPCM = errors.New("flac needs integer PCM: the WAV holds floating-point samples; render with --bits 16 or --bits 24")

// flacBlockSize is the fixed block size in samples per channel.
const flacBlockSize = 4096

// flacVendor is the Vorbis comment vendor string.
const flacVendor = "cicada"

var flacVorbisNames = map[string]string{
	KeyTitle:               "TITLE",
	KeyArtist:              "ARTIST",
	KeyAlbum:               "ALBUM",
	KeyDate:                "DATE",
	KeyISRC:                "ISRC",
	KeyTrack:               "TRACKNUMBER",
	KeyComment:             "COMMENT",
	KeyOriginator:          "ENCODED-BY",
	KeyOriginatorReference: "ORIGINATORREFERENCE",
	KeyDescription:         "DESCRIPTION",
	KeyTimeReference:       "TIMEREFERENCE",
}

type wavPCM struct {
	rate, channels, bits int
	dataOff, dataLen     int64
}

// TranscodeWAVToFLAC writes a FLAC file with the same samples as an integer PCM
// WAV (16 or 24 bits, mono or stereo). It uses a fixed block size of 4,096,
// independent channels, predictors chosen by the library's integer analysis,
// STREAMINFO with the sample count and the MD5 of the PCM, and a Vorbis comment
// block from tags. The output bytes do not depend on the architecture.
func TranscodeWAVToFLAC(wavPath, flacPath string, tags Tags) (err error) {
	if err := tags.Validate(); err != nil {
		return err
	}
	in, err := os.Open(wavPath)
	if err != nil {
		return err
	}
	defer in.Close()
	srcInfo, err := in.Stat()
	if err != nil {
		return err
	}
	if err := refuseSameFile(srcInfo, wavPath, flacPath); err != nil {
		return err
	}
	w, err := readWAVPCM(in)
	if err != nil {
		return fmt.Errorf("%s: %w", wavPath, err)
	}
	frameBytes := int64(w.channels * w.bits / 8)
	if w.dataLen%frameBytes != 0 {
		return fmt.Errorf("%s: the data chunk is %d bytes, which is not a whole number of %d-byte sample frames (%d trailing bytes)", wavPath, w.dataLen, frameBytes, w.dataLen%frameBytes)
	}
	total := w.dataLen / frameBytes
	if total < 16 {
		return fmt.Errorf("%s: the data chunk holds %d sample frames; FLAC needs at least 16", wavPath, total)
	}

	info := &meta.StreamInfo{
		BlockSizeMin:  flacBlockSize,
		BlockSizeMax:  flacBlockSize,
		SampleRate:    uint32(w.rate),
		NChannels:     uint8(w.channels),
		BitsPerSample: uint8(w.bits),
		NSamples:      uint64(total),
	}
	var blocks []*meta.Block
	vc, err := vorbisBlock(tags)
	if err != nil {
		return err
	}
	blocks = append(blocks, vc)

	// Write beside the destination and rename on success, so a failure leaves
	// an existing destination as it was.
	out, release, err := createBeside(flacPath)
	if err != nil {
		return err
	}
	defer release()
	tmp := out.Name()
	closed := false
	defer func() {
		if !closed {
			out.Close()
		}
		if err == nil {
			err = os.Rename(tmp, flacPath)
		}
		if err != nil {
			os.Remove(tmp)
		}
	}()
	enc, err := flac.NewEncoder(out, info, blocks...)
	if err != nil {
		return err
	}
	// The library's analysis is off: its cost sums use the platform int, which
	// overflows on 32-bit targets and then picks a different (and enormous)
	// Rice parameter. choosePredictor below uses int64 only.
	enc.EnablePredictionAnalysis(false)

	chans := frame.ChannelsMono
	if w.channels == 2 {
		chans = frame.ChannelsLR
	}
	bytesPer := w.bits / 8
	buf := make([]byte, flacBlockSize*int(frameBytes))
	for done := int64(0); done < total; {
		n := int64(flacBlockSize)
		if total-done < n {
			n = total - done
		}
		raw := buf[:n*frameBytes]
		if _, err = in.ReadAt(raw, w.dataOff+done*frameBytes); err != nil {
			return fmt.Errorf("%s: reading samples: %w", wavPath, err)
		}
		fr := &frame.Frame{
			Header: frame.Header{
				HasFixedBlockSize: true,
				BlockSize:         uint16(n),
				SampleRate:        uint32(w.rate),
				Channels:          chans,
				BitsPerSample:     uint8(w.bits),
			},
			Subframes: make([]*frame.Subframe, w.channels),
		}
		for c := range fr.Subframes {
			fr.Subframes[c] = &frame.Subframe{
				SubHeader: frame.SubHeader{Pred: frame.PredVerbatim},
				Samples:   make([]int32, n),
				NSamples:  int(n),
			}
		}
		for s := 0; s < int(n); s++ {
			for c := 0; c < w.channels; c++ {
				o := (s*w.channels + c) * bytesPer
				var v int32
				if bytesPer == 2 {
					v = int32(int16(binary.LittleEndian.Uint16(raw[o:])))
				} else {
					v = int32(raw[o]) | int32(raw[o+1])<<8 | int32(int8(raw[o+2]))<<16
				}
				fr.Subframes[c].Samples[s] = v
			}
		}
		for _, sf := range fr.Subframes {
			choosePredictor(sf, uint(w.bits))
		}
		if err = enc.WriteFrame(fr); err != nil {
			return err
		}
		done += n
	}
	if err = enc.Close(); err != nil { // seeks back, writes the MD5 and counts, closes the file
		return err // closed stays false: the deferred Close frees the handle
	}
	closed = true
	if total > flacBlockSize {
		// The encoder records the last (short) block as the minimum block size.
		// The format excludes the last block from the minimum, and a minimum
		// under 16 is invalid, so write 4,096 back.
		fh, oerr := os.OpenFile(tmp, os.O_WRONLY, 0)
		if oerr != nil {
			return oerr
		}
		_, err = fh.WriteAt([]byte{flacBlockSize >> 8, flacBlockSize & 0xff}, 8)
		if cerr := fh.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// maxMetaBlock is the largest metadata block body: its length field has 24 bits.
const maxMetaBlock = 1<<24 - 1

func vorbisBlock(tags Tags) (*meta.Block, error) {
	vc := &meta.VorbisComment{Vendor: flacVendor}
	size := 4 + len(flacVendor) + 4
	for _, k := range tags.sortedKeys() {
		if tags[k] == "" {
			continue
		}
		if !utf8.ValidString(tags[k]) {
			return nil, fmt.Errorf("metadata %q is not valid UTF-8; Vorbis comments hold UTF-8 text", k)
		}
		size += 4 + len(flacVorbisNames[k]) + 1 + len(tags[k])
		if size > maxMetaBlock {
			return nil, fmt.Errorf("metadata is %d bytes at %q; a FLAC metadata block holds at most %d", size, k, maxMetaBlock)
		}
		vc.Tags = append(vc.Tags, [2]string{flacVorbisNames[k], tags[k]})
	}
	// Vorbis comment is always written so the vendor string is present; the
	// encoder recomputes the length, but it must be nonzero.
	return &meta.Block{
		Header: meta.Header{Type: meta.TypeVorbisComment, Length: 1},
		Body:   vc,
	}, nil
}

// readWAVPCM finds the fmt and data chunks of a RIFF WAVE file and checks that
// the samples are integer PCM of 16 or 24 bits.
func readWAVPCM(r *os.File) (wavPCM, error) {
	var w wavPCM
	chunks, err := scanRIFF(r)
	if err != nil {
		return w, err
	}
	var haveFmt, haveData bool
	for _, c := range chunks {
		switch c.id {
		case "fmt ":
			if haveFmt {
				return w, errors.New("duplicate fmt chunk")
			}
			if c.size < 16 {
				return w, errors.New("short fmt chunk")
			}
			haveFmt = true
			var b [40]byte
			n := c.size
			if n > 40 {
				n = 40
			}
			if _, err := r.ReadAt(b[:n], c.off+8); err != nil {
				return w, err
			}
			code := binary.LittleEndian.Uint16(b[0:])
			w.channels = int(binary.LittleEndian.Uint16(b[2:]))
			w.rate = int(binary.LittleEndian.Uint32(b[4:]))
			w.bits = int(binary.LittleEndian.Uint16(b[14:]))
			if code == 0xfffe && n >= 26 {
				code = binary.LittleEndian.Uint16(b[24:]) // first two GUID bytes
			}
			switch code {
			case 3:
				return w, ErrFLACNeedsIntegerPCM
			case 1:
			default:
				return w, fmt.Errorf("WAV format code %d is not integer PCM", code)
			}
		case "data":
			if haveData {
				return w, errors.New("duplicate data chunk")
			}
			haveData = true
			w.dataOff, w.dataLen = c.off+8, c.size
		}
	}
	if !haveFmt || !haveData {
		return w, errors.New("missing fmt or data chunk")
	}
	if w.bits != 16 && w.bits != 24 {
		return w, fmt.Errorf("flac output supports 16 or 24 bits; the WAV has %d", w.bits)
	}
	if w.channels < 1 || w.channels > 2 {
		return w, fmt.Errorf("flac output supports 1 or 2 channels; the WAV has %d", w.channels)
	}
	if w.rate < 1 || w.rate > 655350 {
		return w, fmt.Errorf("sample rate %d Hz is outside the FLAC range", w.rate)
	}
	// A frame header codes the rate in Hz up to 65535, or in tens of Hz.
	if w.rate > 65535 && w.rate%10 != 0 {
		return w, fmt.Errorf("sample rate %d Hz cannot be coded in a FLAC frame header; above 65535 Hz it must be a multiple of 10", w.rate)
	}
	return w, nil
}

// choosePredictor sets the prediction method of a subframe with integer
// arithmetic only: constant if every sample is equal, else the cheapest of
// verbatim and fixed orders 0 to 4, each with one Rice partition and the best
// Rice parameter. Cost is the exact number of coded bits (int64). Ties go to
// constant, then fixed with the lower order, then verbatim.
func choosePredictor(sf *frame.Subframe, bps uint) {
	x := sf.Samples
	n := len(x)
	sf.Order, sf.RiceSubframe = 0, nil
	same := true
	for _, v := range x {
		if v != x[0] {
			same = false
			break
		}
	}
	if same {
		sf.Pred = frame.PredConstant
		return
	}
	best := int64(n) * int64(bps) // verbatim
	sf.Pred = frame.PredVerbatim
	for order := 0; order <= 4 && order < n; order++ {
		bits, k, method := fixedCost(x, order, bps)
		if bits < best {
			best = bits
			sf.Pred = frame.PredFixed
			sf.Order = order
			sf.ResidualCodingMethod = method
			sf.RiceSubframe = &frame.RiceSubframe{
				PartOrder:  0,
				Partitions: []frame.RicePartition{{Param: k}},
			}
		}
	}
}

// fixedCost returns the bits of a fixed predictor of the given order with a
// single Rice partition, the best Rice parameter and the residual coding
// method that parameter needs (4-bit parameter up to 14, else 5-bit up to 30).
func fixedCost(x []int32, order int, bps uint) (int64, uint, frame.ResidualCodingMethod) {
	var sums [31]int64 // sums[k]: sum of (folded >> k) over the residuals
	count := int64(len(x) - order)
	for i := order; i < len(x); i++ {
		var p int64
		switch order {
		case 1:
			p = int64(x[i-1])
		case 2:
			p = 2*int64(x[i-1]) - int64(x[i-2])
		case 3:
			p = 3*int64(x[i-1]) - 3*int64(x[i-2]) + int64(x[i-3])
		case 4:
			p = 4*int64(x[i-1]) - 6*int64(x[i-2]) + 4*int64(x[i-3]) - int64(x[i-4])
		}
		r := int64(x[i]) - p
		folded := uint64(r<<1) ^ uint64(r>>63) // zigzag
		for k := uint(0); k <= 30; k++ {
			sums[k] += int64(folded >> k)
		}
	}
	bestK, bestBits := uint(0), int64(-1)
	for k := uint(0); k <= 30; k++ {
		b := sums[k] + count*int64(1+k)
		if bestBits < 0 || b < bestBits {
			bestBits, bestK = b, k
		}
	}
	method, paramBits := frame.ResidualCodingMethodRice1, int64(4)
	if bestK > 14 {
		method, paramBits = frame.ResidualCodingMethodRice2, 5
	}
	return int64(order)*int64(bps) + 2 + 4 + paramBits + bestBits, bestK, method
}
