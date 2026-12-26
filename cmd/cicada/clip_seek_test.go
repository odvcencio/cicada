package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/internal/warp"
)

func seekProject(t testing.TB, seconds int, percussive bool) *studio {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "audio"), 0700); err != nil {
		t.Fatal(err)
	}
	score := filepath.Join(dir, "main.cicada")
	frames := seconds * 48000
	var song bytes.Buffer
	song.WriteString("cicada 2\ntempo 120\n")
	for i, name := range []string{"close", "room"} {
		data := testwav.Bytes(48000, 1, 16, frames, 1)
		for j := range frames {
			x := int16(1800 * math.Sin(2*math.Pi*64*float64(j-i*37)/48000))
			if percussive && j%12000 == i*37+19 {
				x = 30000
			}
			binary.LittleEndian.PutUint16(data[44+2*j:], uint16(x))
		}
		if err := os.WriteFile(filepath.Join(dir, "audio", name+".wav"), data, 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&song, `asset %s-mic "audio/%s.wav" { sha256 = "%x" format = wav frames = %d rate = 48000Hz channels = 1 }
`, name, name, sha256.Sum256(data), frames)
	}
	fmt.Fprintf(&song, `clip close close-mic { start = 0frames end = %dframes warp_guide = "close" warp = "%d:%d" }
clip room room-mic { start = 0frames end = %dframes warp_guide = "close" }
track direct audio {}
track far audio {}
arrange {
 place take direct close { at = 0ticks length = 32bars }
 place ambient far room { at = 0ticks length = 32bars }
}
`, frames, frames, frames*3/2, frames)
	if err := os.WriteFile(score, song.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return &studio{path: score}
}

func readClipOverview(t testing.TB, s *studio) warp.Overview {
	t.Helper()
	w := httptest.NewRecorder()
	s.clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=room&overview=1", nil))
	var d warp.Overview
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Schema != warp.OverviewSchema {
		t.Fatalf("overview status %d: %.200s", w.Code, w.Body.String())
	}
	return d
}

func renderSeek(t testing.TB, s *studio, in clipPreviewInput) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	s.clipPreview(w, httptest.NewRequest("POST", "/api/clip/preview", bytes.NewReader(mustMarshal(in))))
	if w.Code != 200 || w.Body.Len() < 44 {
		t.Fatalf("preview status %d: %.200s", w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func TestClipSeekIndex(t *testing.T) {
	s := seekProject(t, 3, false)
	d := readClipOverview(t, s)
	initial := s.clipTiming.recent[0]
	if initial == nil || initial.plan != nil || len(d.Attacks) != 1 {
		t.Fatalf("unexpected initial index: %d attacks", len(d.Attacks))
	}
	full := clipPreviewInput{Clip: "room", Mix: true, Revision: d.Revision, SourceRevision: d.SourceRevision}
	want := renderSeek(t, &studio{path: s.path}, full)
	if actual := renderSeek(t, s, full); !bytes.Equal(actual, want) {
		t.Fatal("analysis altered playback")
	}
	plan := initial.plan
	if plan == nil {
		t.Fatal("missing preview plan")
	}
	at, n := int64(197241), int64(3983)
	crop := full
	crop.FromPlaybackFrame, crop.Frames = &at, &n
	if b := renderSeek(t, s, crop); !bytes.Equal(b[44:], want[44+8*at:44+8*(at+n)]) {
		t.Fatal("late preview diverged")
	}
	// The same grain plan must survive switching from a mix to either
	// microphone, even when the request starts in the middle of a grain.
	for _, name := range []string{"room", "close"} {
		solo := crop
		solo.Mix, solo.Solo = false, name
		reference := renderSeek(t, &studio{path: s.path}, solo)
		if b := renderSeek(t, s, solo); initial.plan != plan || !bytes.Equal(b, reference) {
			t.Fatalf("solo %s diverged from the playback slice", name)
		}
	}
	full.Map = "off"
	renderSeek(t, s, full)
	if initial.plan != plan {
		t.Fatal("A/B lost checkpoints")
	}
	if again := readClipOverview(t, s); s.clipTiming.recent[0] != initial || again.Envelope != d.Envelope || !slices.Equal(again.Attacks, d.Attacks) {
		t.Fatal("failed to reuse analysis")
	}
	crop.Map = "144000:240000"
	draft := renderSeek(t, s, crop)
	if initial.plan == plan || !bytes.Equal(draft, renderSeek(t, &studio{path: s.path}, crop)) {
		t.Fatal("reused obsolete map")
	}
	src, err := inspectClip(t.Context(), s.path, "room", &s.clipTiming)
	if err != nil {
		t.Fatal(err)
	}
	sel, problem := src.selectGroup("", false, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	if !initial.matches(sel.inputs) {
		t.Fatal("group not recognized")
	}
	for _, mutate := range []func([]sampleasset.WarpInput){
		func(w []sampleasset.WarpInput) { w[0], w[1] = w[1], w[0] },
		func(w []sampleasset.WarpInput) { w[0].Clip.StartFrame++ },
		func(w []sampleasset.WarpInput) { w[1].Clip.EndFrame-- },
		func(w []sampleasset.WarpInput) { w[1].Clip.Reverse = true },
		func(w []sampleasset.WarpInput) { w[0].Asset.SHA256 = "changed" },
	} {
		other := slices.Clone(sel.inputs)
		mutate(other)
		if initial.matches(other) {
			t.Fatal("reused index after changing source")
		}
	}
	// Neither a cached index nor a prepared waveform admits a changed WAV.
	name := filepath.Join(filepath.Dir(s.path), "audio", "close.wav")
	data, problem := os.ReadFile(name)
	if problem != nil {
		t.Fatal(problem)
	}
	data[len(data)-1] ^= 1
	if problem := os.WriteFile(name, data, 0600); problem != nil {
		t.Fatal(problem)
	}
	w := httptest.NewRecorder()
	s.clipPreview(w, httptest.NewRequest("POST", "/api/clip/preview", bytes.NewReader(mustMarshal(crop))))
	if w.Code != 422 || !bytes.Contains(w.Body.Bytes(), []byte("CICADA-ASSET-HASH")) {
		t.Fatalf("changed preview %d %.140s", w.Code, w.Body.Bytes())
	}
	crop.Mix, crop.Solo = false, "room"
	w = httptest.NewRecorder()
	s.clipPreview(w, httptest.NewRequest("POST", "/api/clip/preview", bytes.NewReader(mustMarshal(crop))))
	if w.Code != 422 || !bytes.Contains(w.Body.Bytes(), []byte("CICADA-ASSET-HASH")) {
		t.Fatalf("ignored changed guide during solo %d %.140s", w.Code, w.Body.Bytes())
	}
	w = httptest.NewRecorder()
	s.clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=room&overview=1", nil))
	if w.Code != 422 || !bytes.Contains(w.Body.Bytes(), []byte("CICADA-ASSET-HASH")) {
		t.Fatalf("changed overview %d %.140s", w.Code, w.Body.Bytes())
	}
}

func TestClipSeekConcurrent(t *testing.T) {
	s := seekProject(t, 1, true)
	d := readClipOverview(t, s)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			at := int64(30000 + i*151)
			in := clipPreviewInput{Clip: "close", Mix: i < 2, Revision: d.Revision, SourceRevision: d.SourceRevision, FromPlaybackFrame: &at}
			if i%2 == 0 {
				in.Map = "48000:82000"
			}
			w := httptest.NewRecorder()
			s.clipPreview(w, httptest.NewRequest("POST", "/api/clip/preview", bytes.NewReader(mustMarshal(in))))
			if w.Code != 200 {
				t.Errorf("preview %d: %d", i, w.Code)
			}
		})
		wg.Go(func() {
			w := httptest.NewRecorder()
			s.clipTransients(w, httptest.NewRequest("GET", fmt.Sprintf("/api/clip/transients?clip=close&overview=%d", i%2), nil))
			if w.Code != 200 {
				t.Errorf("analysis %d: %d", i, w.Code)
			}
		})
	}
	wg.Wait()
}

func TestClipSeekPeakBins(t *testing.T) {
	for _, frames := range []int{1, 71, 48001, 131273} {
		for _, n := range []int{1, min(512, frames), min(3007, frames), frames} {
			want, got := make([]float32, n), make([]float32, n)
			for track := range 2 {
				for at := 0; at < frames; {
					l := make([]float32, min(frames-at, 187+track*51))
					r := make([]float32, len(l))
					for i := range l {
						l[i], r[i] = float32((i+track+at)%37), -float32((i*7+at)%53)
						k := (i + at) * n / frames
						want[k] = max(want[k], l[i], -r[i])
					}
					clipPeaks(got, int64(frames), int64(at), l, r)
					at += len(l)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("wrong peak in %d frames / %d bins", frames, n)
			}
		}
	}
	got := make([]float32, 1<<17)
	clipPeaks(got, 1<<52, 1<<52-1, []float32{-.75}, []float32{.2})
	if got[len(got)-1] != .75 {
		t.Fatal("long source overflow")
	}
}

// Exercise both HTTP handlers including project reads, asset verification,
// two WAV files and JSON or WAV encoding. Bypass the browser and network.
func BenchmarkStudioWarp(b *testing.B) {
	for _, percussive := range []bool{false, true} {
		s := seekProject(b, 30, percussive)
		d := readClipOverview(b, s)
		from, n := int64(45*48000-4096), int64(4096)
		in := clipPreviewInput{Clip: "room", Mix: true, SourceRevision: d.SourceRevision, Revision: d.Revision, FromPlaybackFrame: &from, Frames: &n}
		want := renderSeek(b, s, in)
		if len(want) != 44+4096*8 {
			b.Fatal("short preview", len(want))
		}
		b.Run(fmt.Sprintf("hits=%d/seek", len(d.Attacks)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if !bytes.Equal(renderSeek(b, s, in), want) {
					b.Fatal("unstable PCM")
				}
			}
		})
		b.Run(fmt.Sprintf("hits=%d/overview", len(d.Attacks)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				readClipOverview(b, s)
			}
		})
	}
}
