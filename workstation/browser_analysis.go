package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/transcription"
	"m31labs.dev/cicada/workstation/internal/takespool"
)

// Sealed microphone recordings are analyzed without ever becoming a score
// take: analyzeSpool streams them to the same backend analysis endpoints a
// manual WAV upload uses (transcription preview, or instrument
// action=analyze), which stage a reviewable preview and publish nothing.
// The spool entry's purpose is the binding: a recording sealed for
// transcription cannot be analyzed as an instrument, or the reverse, and
// the caller must be the project and owner the entry was sealed for.
type analysisPurpose string

const (
	analysisPurposeTranscription analysisPurpose = "transcription"
	analysisPurposeInstrument    analysisPurpose = "instrument"
)

// The backend WAV limits, headers included: transcription rejects a WAV
// over 32 MiB and instrument analysis rejects WAV inputs over 64 MiB in
// total. analyzeSpool applies the same bound before streaming, counting
// the 44-byte WAV header it emits.
const (
	maxTranscriptionWAVBytes = 32 << 20
	maxInstrumentWAVBytes    = recording.MaxInputBytes // 64 MiB
)

func (p analysisPurpose) wavLimit() int64 {
	if p == analysisPurposeInstrument {
		return maxInstrumentWAVBytes
	}
	return maxTranscriptionWAVBytes
}

type spoolSegment struct {
	silence   bool
	frames    int64
	pcmOffset int64 // byte offset into the sealed PCM (block segments only)
}

// spoolWAV streams one sealed spool entry as a bounded float32 WAV: the
// count-in preroll (frames placed before engine frame zero) is removed,
// silent gaps after the onset are written as silence, and the entry's
// channels and rate are preserved. Frames and WAVBytes are known up front,
// before anything is streamed.
type spoolWAV struct {
	Rate     int
	Channels int
	Frames   int64
	WAVBytes int64
	Manifest takespool.Manifest

	reader     *takespool.SealedReader
	header     []byte
	headerPos  int
	segments   []spoolSegment
	segIndex   int
	segBytes   int64 // bytes left in the current segment
	segOffset  int64 // PCM byte offset within the current block segment
	curSilence bool
	frameSize  int64
}

// analyzeSpool opens a sealed entry for analysis only. It refuses, by
// name: an unknown or mismatched purpose, another project or owner
// (via the store), a stale revision, an unsealed or incomplete entry, a
// recording that is all count-in, and a WAV (44-byte header included)
// over the purpose limit. maxWAVBytes below the purpose limit lowers it;
// zero uses the purpose limit.
func analyzeSpool(store *takespool.Store, caller takespool.Caller, id string, purpose analysisPurpose, revision string, maxWAVBytes int64) (*spoolWAV, error) {
	if store == nil {
		return nil, fmt.Errorf("sealed recording analysis is unavailable in this session; upload a WAV instead")
	}
	if purpose != analysisPurposeTranscription && purpose != analysisPurposeInstrument {
		return nil, fmt.Errorf("unknown analysis purpose %q; expected %q or %q", purpose, analysisPurposeTranscription, analysisPurposeInstrument)
	}
	r, err := store.OpenSealed(caller, id)
	if err != nil {
		return nil, fmt.Errorf("open sealed recording %s: %w", id, err)
	}
	manifest := r.Manifest()
	if manifest.Purpose != string(purpose) {
		return nil, fmt.Errorf("sealed recording %s was sealed for purpose %q, not %q analysis; record it again for this purpose", id, manifest.Purpose, purpose)
	}
	if revision != "" && manifest.Revision != revision {
		return nil, fmt.Errorf("sealed recording %s was made against revision %q, not the current revision %q; record again against the current score", id, manifest.Revision, revision)
	}
	meta := r.Metadata()
	if meta.Incomplete {
		return nil, fmt.Errorf("sealed recording %s is incomplete; review or discard it before analysis", id)
	}
	if manifest.Rate <= 0 || manifest.Channels < 1 || manifest.Channels > 2 {
		return nil, fmt.Errorf("sealed recording %s has an unsupported format (%d Hz, %d channels)", id, manifest.Rate, manifest.Channels)
	}
	limit := purpose.wavLimit()
	if maxWAVBytes > 0 && maxWAVBytes < limit {
		limit = maxWAVBytes
	}
	frameSize := int64(manifest.Channels * 4)
	w := &spoolWAV{
		Rate: manifest.Rate, Channels: manifest.Channels, Manifest: manifest,
		reader: r, frameSize: frameSize,
	}
	// Rebuild the kept timeline segment by segment. A block's placement
	// puts its first frame in engine time; its gap sits immediately
	// before it. Anything placed before engine frame zero is count-in
	// preroll and is dropped, including the head of a straddling block.
	add := func(engineStart, frames int64, seg spoolSegment) {
		keep := frames
		if engineStart < 0 {
			if -engineStart >= frames {
				return
			}
			keep = frames + engineStart
			if !seg.silence {
				seg.pcmOffset += -engineStart * frameSize
			}
		}
		seg.frames = keep
		w.segments = append(w.segments, seg)
		w.Frames += keep
	}
	for _, block := range r.Blocks() {
		placed := capture.Place(block.Timing).EngineFrame
		if gap := int64(block.Timing.GapFrames); gap > 0 {
			add(placed-gap, gap, spoolSegment{silence: true})
		}
		add(placed, int64(block.Timing.Frames), spoolSegment{pcmOffset: int64(block.Offset)})
	}
	if w.Frames == 0 {
		return nil, fmt.Errorf("sealed recording %s contains no audio after the count-in; record again and play after the count-in", id)
	}
	w.WAVBytes = 44 + w.Frames*frameSize
	if w.WAVBytes > limit {
		return nil, fmt.Errorf("sealed recording %s is %d bytes as WAV (44-byte header plus %d frames x %d channels x 4 bytes), over the %d MiB limit for %s analysis; trim it or record a shorter take", id, w.WAVBytes, w.Frames, manifest.Channels, limit>>20, purpose)
	}
	w.header = wavFloat32Header(uint32(w.Frames*frameSize), manifest.Rate, manifest.Channels)
	return w, nil
}

func wavFloat32Header(dataBytes uint32, rate, channels int) []byte {
	b := make([]byte, 44)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 36+dataBytes)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 3) // IEEE float
	binary.LittleEndian.PutUint16(b[22:], uint16(channels))
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*channels*4))
	binary.LittleEndian.PutUint16(b[32:], uint16(channels*4))
	binary.LittleEndian.PutUint16(b[34:], 32)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], dataBytes)
	return b
}

func (w *spoolWAV) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.headerPos < len(w.header) {
		n := copy(p, w.header[w.headerPos:])
		w.headerPos += n
		return n, nil
	}
	for w.segBytes == 0 {
		if w.segIndex >= len(w.segments) {
			return 0, io.EOF
		}
		seg := w.segments[w.segIndex]
		w.segIndex++
		w.segBytes = seg.frames * w.frameSize
		w.segOffset = seg.pcmOffset
		w.curSilence = seg.silence
	}
	n := int(min(int64(len(p)), w.segBytes))
	if w.curSilence {
		for i := range p[:n] {
			p[i] = 0
		}
		w.segBytes -= int64(n)
		return n, nil
	}
	read, err := w.reader.ReadAt(p[:n], w.segOffset)
	w.segOffset += int64(read)
	w.segBytes -= int64(read)
	if read > 0 {
		return read, nil
	}
	return 0, fmt.Errorf("read sealed recording PCM: %w", err)
}

type spoolField struct{ key, value string }

// postSpoolMultipart streams fields plus the spool WAV (as the "wav" file
// part) to a backend analysis endpoint and returns its bounded response.
// The WAV was bounds-checked by analyzeSpool; the producer goroutine runs
// only until the response is drained or the request is cancelled.
func (s *studioApp) postSpoolMultipart(ctx context.Context, path string, fields []spoolField, wav *spoolWAV) ([]byte, int, error) {
	if s.backend == nil {
		return nil, 0, fmt.Errorf("audio service unavailable")
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	done := make(chan error, 1)
	go func() {
		sorted := append([]spoolField(nil), fields...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].key < sorted[j].key })
		for _, f := range sorted {
			if err := mw.WriteField(f.key, f.value); err != nil {
				done <- err
				_ = pw.CloseWithError(err)
				return
			}
		}
		part, err := mw.CreateFormFile("wav", "recording.wav")
		if err == nil {
			_, err = io.Copy(part, wav)
		}
		if err == nil {
			err = mw.Close()
		}
		done <- err
		_ = pw.CloseWithError(err)
	}()
	u := *s.backend.url
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), pr)
	if err != nil {
		_ = pr.CloseWithError(err)
		<-done
		return nil, 0, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if s.backend.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.backend.token)
	}
	response, err := s.backend.client.Do(req)
	if err != nil {
		_ = pr.CloseWithError(err)
		if prodErr := <-done; prodErr != nil {
			return nil, 0, prodErr
		}
		return nil, 0, err
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	_ = pr.Close()
	if prodErr := <-done; prodErr != nil {
		return nil, response.StatusCode, prodErr
	}
	if readErr != nil {
		return nil, response.StatusCode, readErr
	}
	return data, response.StatusCode, nil
}

func spoolBackendError(status int, data []byte) error {
	var failure struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
		return fmt.Errorf("%s", failure.Error)
	}
	return fmt.Errorf("audio service refused the analysis (status %d)", status)
}

// transcribeSpool analyzes a sealed transcription spool entry through the
// backend transcription endpoint and returns the unstaged result. The
// caller stages it for review with stageTranscription; nothing here
// writes the score. Tempo blank in the options streams as automatic on
// the backend, matching the manual upload form.
func (s *studioApp) transcribeSpool(ctx context.Context, store *takespool.Store, caller takespool.Caller, id, revision string, options transcription.Options) (transcription.Result, error) {
	wav, err := analyzeSpool(store, caller, id, analysisPurposeTranscription, revision, 0)
	if err != nil {
		return transcription.Result{}, err
	}
	tempo := ""
	if options.Tempo != 0 && !math.IsNaN(options.Tempo) && !math.IsInf(options.Tempo, 0) {
		tempo = strconv.FormatFloat(options.Tempo, 'f', -1, 64)
	}
	data, status, err := s.postSpoolMultipart(ctx, "/api/transcribe", []spoolField{
		{"tempo", tempo}, {"grid", strconv.Itoa(options.Grid)},
		{"key", options.Key}, {"meter", options.Meter},
	}, wav)
	if err != nil {
		return transcription.Result{}, err
	}
	if status != http.StatusOK {
		return transcription.Result{}, spoolBackendError(status, data)
	}
	var result transcription.Result
	if err := json.Unmarshal(data, &result); err != nil {
		return transcription.Result{}, fmt.Errorf("decode transcription result: %w", err)
	}
	return result, nil
}

// analyzeSpoolInstrument analyzes a sealed instrument spool entry through
// the backend with action=analyze, which stages the pack for review and
// publishes nothing. It returns the backend's analysis document for the
// review surface; building or publishing stays with the existing
// instrument actions.
func (s *studioApp) analyzeSpoolInstrument(ctx context.Context, store *takespool.Store, caller takespool.Caller, id, revision, name string, options recording.Options) ([]byte, error) {
	wav, err := analyzeSpool(store, caller, id, analysisPurposeInstrument, revision, 0)
	if err != nil {
		return nil, err
	}
	data, status, err := s.postSpoolMultipart(ctx, "/api/instrument-record", []spoolField{
		{"action", "analyze"}, {"name", name},
		{"root", strconv.Itoa(options.Root)}, {"layers", strconv.Itoa(options.Layers)},
		{"autoPitch", strconv.FormatBool(options.AutoPitch)}, {"revision", revision},
	}, wav)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, spoolBackendError(status, data)
	}
	return data, nil
}
