package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/transcription"
	"m31labs.dev/cicada/workstation/internal/takespool"
)

var spoolCaller = takespool.Caller{Project: "demo", Owner: "alice"}

type spoolBlockSpec struct {
	engine int64
	frames int
	gap    uint64
	fill   float32
}

func spoolPCM(frames, channels int, fill float32) []byte {
	b := make([]byte, frames*channels*4)
	for i := 0; i < frames*channels; i++ {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(fill))
	}
	return b
}

func makeSpool(t *testing.T, purpose string, channels int, blocks []spoolBlockSpec, seal *takespool.SealOptions) (string, *takespool.Store) {
	t.Helper()
	store, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, store)
	layout := capture.LayoutMono
	if channels == 2 {
		layout = capture.LayoutStereo
	}
	m, err := store.Create(takespool.Spec{
		Project: spoolCaller.Project, Owner: spoolCaller.Owner, Purpose: purpose,
		Revision: "rev-1", SourceRevision: "src-1", Track: "lead",
		Rate: 48000, Channels: channels, Layout: layout,
	})
	if err != nil {
		t.Fatal(err)
	}
	for seq, blk := range blocks {
		timing := capture.Block{
			EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: blk.engine,
			SampleRate: 48000, Period: blk.frames, Frames: blk.frames,
			Layout: layout, GapFrames: blk.gap,
		}
		if _, err := store.Append(spoolCaller, m.ID, uint64(seq), timing, spoolPCM(blk.frames, channels, blk.fill)); err != nil {
			t.Fatal(err)
		}
	}
	if seal != nil {
		if _, err := store.Seal(spoolCaller, m.ID, *seal); err != nil {
			t.Fatal(err)
		}
	}
	return m.ID, store
}

func sealedMonoSpool(t *testing.T) (string, *takespool.Store) {
	t.Helper()
	// Count-in (preroll) at negative engine frames, one block straddling
	// the onset, then the performance.
	return makeSpool(t, string(analysisPurposeTranscription), 1, []spoolBlockSpec{
		{engine: -4, frames: 4, fill: .9},
		{engine: -2, frames: 4, fill: .5},
		{engine: 2, frames: 2, fill: -.25},
	}, &takespool.SealOptions{})
}

func TestAnalyzeSpoolRemovesPreroll(t *testing.T) {
	id, store := sealedMonoSpool(t)
	wav, err := analyzeSpool(store, spoolCaller, id, analysisPurposeTranscription, "rev-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if wav.Rate != 48000 || wav.Channels != 1 || wav.Frames != 4 || wav.WAVBytes != 44+16 {
		t.Fatalf("spool WAV shape: rate=%d channels=%d frames=%d bytes=%d", wav.Rate, wav.Channels, wav.Frames, wav.WAVBytes)
	}
	data, err := io.ReadAll(wav)
	if err != nil {
		t.Fatal(err)
	}
	audio, err := recording.DecodeWAV(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []float32{.5, .5, -.25, -.25}
	if len(audio.PCM) != len(want) {
		t.Fatalf("pcm %v, want %v", audio.PCM, want)
	}
	for i, w := range want {
		if audio.PCM[i] != w {
			t.Fatalf("frame %d = %v, want %v (preroll not removed)", i, audio.PCM[i], w)
		}
	}
}

func TestAnalyzeSpoolRefusals(t *testing.T) {
	id, store := sealedMonoSpool(t)
	cases := []struct {
		name    string
		caller  takespool.Caller
		purpose analysisPurpose
		rev     string
		want    string
	}{
		{"swapped purpose", spoolCaller, analysisPurposeInstrument, "rev-1", "purpose"},
		{"wrong owner", takespool.Caller{Project: "demo", Owner: "mallory"}, analysisPurposeTranscription, "rev-1", "another"},
		{"wrong project", takespool.Caller{Project: "other", Owner: "alice"}, analysisPurposeTranscription, "rev-1", "another"},
		{"stale revision", spoolCaller, analysisPurposeTranscription, "rev-9", "revision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := analyzeSpool(store, tc.caller, id, tc.purpose, tc.rev, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want mention of %q", err, tc.want)
			}
		})
	}
	t.Run("unsealed", func(t *testing.T) {
		openID, openStore := makeSpool(t, string(analysisPurposeTranscription), 1,
			[]spoolBlockSpec{{engine: 0, frames: 2, fill: .5}}, nil)
		if _, err := analyzeSpool(openStore, spoolCaller, openID, analysisPurposeTranscription, "rev-1", 0); err == nil || !strings.Contains(err.Error(), "not sealed") {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("incomplete", func(t *testing.T) {
		incID, incStore := makeSpool(t, string(analysisPurposeTranscription), 1,
			[]spoolBlockSpec{{engine: 0, frames: 2, fill: .5}}, &takespool.SealOptions{Incomplete: true})
		if _, err := analyzeSpool(incStore, spoolCaller, incID, analysisPurposeTranscription, "rev-1", 0); err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("unknown purpose", func(t *testing.T) {
		if _, err := analyzeSpool(store, spoolCaller, id, analysisPurpose("voice-take"), "rev-1", 0); err == nil || !strings.Contains(err.Error(), "purpose") {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestAnalyzeSpoolHeaderCountsTowardLimit(t *testing.T) {
	id, store := sealedMonoSpool(t)
	// 4 mono frames: WAV is 44 header bytes + 16 PCM bytes = 60.
	if _, err := analyzeSpool(store, spoolCaller, id, analysisPurposeTranscription, "rev-1", 59); err == nil || !strings.Contains(err.Error(), "44-byte header") {
		t.Fatalf("59-byte limit err=%v", err)
	}
	if _, err := analyzeSpool(store, spoolCaller, id, analysisPurposeTranscription, "rev-1", 60); err != nil {
		t.Fatalf("60-byte limit err=%v", err)
	}
}

// gapSpool builds a spool whose kept frames are mostly a silent gap after
// onset, so the 32/64 MiB WAV boundaries can be exercised with tiny PCM.
func gapSpool(t *testing.T, purpose analysisPurpose, channels, frames int) (string, *takespool.Store) {
	t.Helper()
	return makeSpool(t, string(purpose), channels, []spoolBlockSpec{
		{engine: 0, frames: 1, fill: .1},
		{engine: int64(frames - 1), frames: 1, gap: uint64(frames - 2), fill: .1},
	}, &takespool.SealOptions{})
}

func TestAnalyzeSpoolWAVByteLimits(t *testing.T) {
	// Transcription: largest whole number of mono frames whose WAV
	// (44 + 4*frames) fits in exactly 32 MiB, and one frame more.
	const fitFrames = ((32 << 20) - 44) / 4
	id, store := gapSpool(t, analysisPurposeTranscription, 1, fitFrames)
	wav, err := analyzeSpool(store, spoolCaller, id, analysisPurposeTranscription, "rev-1", 0)
	if err != nil {
		t.Fatalf("at-limit transcription spool refused: %v", err)
	}
	if wav.WAVBytes != 32<<20 || wav.Frames != fitFrames {
		t.Fatalf("at-limit bytes=%d frames=%d", wav.WAVBytes, wav.Frames)
	}
	overID, overStore := gapSpool(t, analysisPurposeTranscription, 1, fitFrames+1)
	if _, err := analyzeSpool(overStore, spoolCaller, overID, analysisPurposeTranscription, "rev-1", 0); err == nil || !strings.Contains(err.Error(), "32 MiB") {
		t.Fatalf("over-limit err=%v, want legible 32 MiB refusal", err)
	}
	// Instrument: stereo frames, 44 + 8*frames against 64 MiB.
	const fitStereo = ((64 << 20) - 44) / 8
	iid, istore := gapSpool(t, analysisPurposeInstrument, 2, fitStereo)
	iwav, err := analyzeSpool(istore, spoolCaller, iid, analysisPurposeInstrument, "rev-1", 0)
	if err != nil {
		t.Fatalf("at-limit instrument spool refused: %v", err)
	}
	if iwav.WAVBytes > 64<<20 {
		t.Fatalf("at-limit instrument bytes=%d", iwav.WAVBytes)
	}
	overIID, overIStore := gapSpool(t, analysisPurposeInstrument, 2, fitStereo+1)
	if _, err := analyzeSpool(overIStore, spoolCaller, overIID, analysisPurposeInstrument, "rev-1", 0); err == nil || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatalf("over-limit err=%v, want legible 64 MiB refusal", err)
	}
}

func TestAnalyzeSpoolTranscriptionStreamsBoundedWAV(t *testing.T) {
	id, store := sealedMonoSpool(t)
	var paths []string
	var fields map[string]string
	var samples []float32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/api/transcribe" {
			t.Errorf("unexpected backend path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		defer r.MultipartForm.RemoveAll()
		fields = map[string]string{}
		for _, k := range []string{"tempo", "grid", "key", "meter"} {
			fields[k] = r.FormValue(k)
		}
		files := r.MultipartForm.File["wav"]
		if len(files) != 1 {
			t.Errorf("wav parts=%d", len(files))
			return
		}
		f, _ := files[0].Open()
		data, _ := io.ReadAll(f)
		f.Close()
		audio, err := recording.DecodeWAV(data)
		if err != nil {
			t.Error(err)
			return
		}
		samples = audio.PCM
		_ = json.NewEncoder(w).Encode(transcription.Result{Source: "cicada 2\n"})
	}))
	defer server.Close()
	b, err := newBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &studioApp{backend: b}
	result, err := s.transcribeSpool(context.Background(), store, spoolCaller, id, "rev-1",
		transcription.Options{Tempo: 120, Grid: 8, Key: "G major", Meter: "3/4"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Source == "" {
		t.Fatal("empty transcription result")
	}
	want := map[string]string{"tempo": "120", "grid": "8", "key": "G major", "meter": "3/4"}
	for k, v := range want {
		if fields[k] != v {
			t.Fatalf("field %s=%q, want %q (all %v)", k, fields[k], v, fields)
		}
	}
	if fmt.Sprint(samples) != "[0.5 0.5 -0.25 -0.25]" {
		t.Fatalf("streamed samples=%v, want preroll removed", samples)
	}
	if len(paths) != 1 || paths[0] != "/api/transcribe" {
		t.Fatalf("backend paths=%v, want only the analysis read (no score write)", paths)
	}
}

func TestAnalyzeSpoolInstrumentAnalyzesWithoutPublishing(t *testing.T) {
	id, store := makeSpool(t, string(analysisPurposeInstrument), 2, []spoolBlockSpec{
		{engine: -2, frames: 2, fill: .9},
		{engine: 0, frames: 2, fill: .25},
	}, &takespool.SealOptions{})
	var paths []string
	var fields map[string]string
	var channels int
	var frames int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/api/instrument-record" {
			t.Errorf("unexpected backend path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		defer r.MultipartForm.RemoveAll()
		fields = map[string]string{}
		for _, k := range []string{"action", "name", "root", "layers", "autoPitch", "revision"} {
			fields[k] = r.FormValue(k)
		}
		files := r.MultipartForm.File["wav"]
		if len(files) != 1 {
			t.Errorf("wav parts=%d", len(files))
			return
		}
		f, _ := files[0].Open()
		data, _ := io.ReadAll(f)
		f.Close()
		if len(data) < 44 {
			t.Errorf("wav too short")
			return
		}
		channels = int(binary.LittleEndian.Uint16(data[22:24]))
		if audio, err := recording.DecodeWAV(data); err == nil {
			frames = len(audio.PCM)
		} else {
			t.Error(err)
		}
		_, _ = io.WriteString(w, `{"sha256":"abc","hits":[],"kept":0}`)
	}))
	defer server.Close()
	b, err := newBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &studioApp{backend: b}
	out, err := s.analyzeSpoolInstrument(context.Background(), store, spoolCaller, id, "rev-1", "keys",
		recording.Options{Root: 41, Layers: 3, AutoPitch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte(`"abc"`)) {
		t.Fatalf("analyze result=%s", out)
	}
	want := map[string]string{"action": "analyze", "name": "keys", "root": "41", "layers": "3", "autoPitch": "true", "revision": "rev-1"}
	for k, v := range want {
		if fields[k] != v {
			t.Fatalf("field %s=%q, want %q (all %v)", k, fields[k], v, fields)
		}
	}
	if channels != 2 || frames != 2 {
		t.Fatalf("streamed wav channels=%d frames=%d, want stereo 2 frames after preroll", channels, frames)
	}
	if len(paths) != 1 {
		t.Fatalf("backend paths=%v, want only the analyze read (no publication)", paths)
	}
}
