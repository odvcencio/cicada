package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/project"
)

func synthPercussionSamples(rate int, durationSec float64, hits []struct {
	sec float64
	amp float32
}) []float32 {
	total := int(float64(rate) * durationSec)
	out := make([]float32, total)
	for _, hit := range hits {
		start := int(hit.sec * float64(rate))
		lenFrames := int(0.06 * float64(rate))
		for i := 0; i < lenFrames && start+i < total; i++ {
			t := float64(i) / float64(rate)
			env := math.Exp(-t * 45.0)
			// Mix low body + high transient click so spectral flux and energy both fire.
			sig := math.Sin(2*math.Pi*180*t) + 0.8*math.Sin(2*math.Pi*3400*t)*math.Exp(-t*180.0)
			out[start+i] += hit.amp * float32(0.5*env*sig)
		}
	}
	return out
}

func encodePCM16WAV(rate, channels int, mono []float32) []byte {
	dataBytes := len(mono) * channels * 2
	wav := make([]byte, 44+dataBytes)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+dataBytes))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(wav[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(wav[28:32], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(wav[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(dataBytes))
	off := 44
	for _, v := range mono {
		clamped := max(-1.0, min(1.0, float64(v)))
		q := int16(math.Round(clamped * 32767.0))
		for c := 0; c < channels; c++ {
			binary.LittleEndian.PutUint16(wav[off:off+2], uint16(q))
			off += 2
		}
	}
	return wav
}

func TestDetectTransientSlicesDeterministicAndAccurate(t *testing.T) {
	const rate = 48000
	samples := synthPercussionSamples(rate, 1.0, []struct {
		sec float64
		amp float32
	}{
		{0.0, 0.95},
		{0.25, 0.90},
		{0.50, 0.85},
		{0.75, 0.92},
	})

	slicesA, onsetsA := detectTransientSlices(samples, rate, 0, len(samples), 50, 80, 64)
	slicesB, onsetsB := detectTransientSlices(samples, rate, 0, len(samples), 50, 80, 64)
	if len(onsetsA) != 4 || len(slicesA) != 4 {
		t.Fatalf("expected 4 detected hits, got onsets=%v slices=%v", onsetsA, slicesA)
	}
	for i := range onsetsA {
		if onsetsA[i] != onsetsB[i] || slicesA[i] != slicesB[i] {
			t.Fatalf("non-deterministic result at %d: %v vs %v", i, slicesA[i], slicesB[i])
		}
	}
	wantStarts := []int{0, 12000, 24000, 36000}
	for i, want := range wantStarts {
		if diff := onsetsA[i] - want; diff < -300 || diff > 300 {
			t.Fatalf("onset %d = %d, want near %d", i, onsetsA[i], want)
		}
		if slicesA[i].Start != onsetsA[i] {
			t.Fatalf("slice %d start mismatch: %d != %d", i, slicesA[i].Start, onsetsA[i])
		}
		if i+1 < len(slicesA) && slicesA[i].End != slicesA[i+1].Start {
			t.Fatalf("slice %d end %d != next start %d", i, slicesA[i].End, slicesA[i+1].Start)
		}
	}
	if slicesA[3].End != len(samples) {
		t.Fatalf("last slice end = %d, want %d", slicesA[3].End, len(samples))
	}

	// Large minSliceMS (350ms) suppresses alternating 250ms hits.
	wideSlices, _ := detectTransientSlices(samples, rate, 0, len(samples), 50, 350, 64)
	if len(wideSlices) >= len(slicesA) {
		t.Fatalf("expected minSliceMS=350 to reduce slices below %d, got %d", len(slicesA), len(wideSlices))
	}

	// Silence yields no slices.
	silence := make([]float32, rate/2)
	if s, o := detectTransientSlices(silence, rate, 0, len(silence), 50, 80, 64); len(s) != 0 || len(o) != 0 {
		t.Fatalf("expected 0 slices for silence, got %v %v", s, o)
	}
}

func TestDetectTransientSlicesSensitivity(t *testing.T) {
	const rate = 48000
	samples := synthPercussionSamples(rate, 0.8, []struct {
		sec float64
		amp float32
	}{
		{0.0, 1.0},
		{0.35, 0.14}, // softer ghost hit
	})
	lowSens, _ := detectTransientSlices(samples, rate, 0, len(samples), 15, 80, 64)
	highSens, _ := detectTransientSlices(samples, rate, 0, len(samples), 92, 80, 64)
	if len(lowSens) != 1 {
		t.Fatalf("expected low sensitivity to detect 1 hit, got %d (%v)", len(lowSens), lowSens)
	}
	if len(highSens) < 2 {
		t.Fatalf("expected high sensitivity to detect ghost hit (>=2 slices), got %d (%v)", len(highSens), highSens)
	}
}

func TestVisualAutoSliceHTTPAndUI(t *testing.T) {
	const rate = 48000
	samples := synthPercussionSamples(rate, 0.8, []struct {
		sec float64
		amp float32
	}{
		{0.0, 0.9},
		{0.25, 0.85},
		{0.50, 0.88},
	})
	wav := encodePCM16WAV(rate, 2, samples)

	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{
				Revision: "current", SourceRevision: "src-1", Filename: "test.cicada", Source: "cicada 2\n", Valid: true,
				Project: &project.Project{Edition: 2, Title: "Slicer", TempoMilli: 120000, Key: project.Key{Scale: "minor"}},
			})
		case "/api/visual-sampler/waveform":
			var req struct {
				Start int `json:"start"`
				End   int `json:"end"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			wSpan := req.End - req.Start
			bins := make([][2]float32, min(768, max(1, wSpan)))
			for i := range bins {
				at := req.Start + i*wSpan/len(bins)
				until := req.Start + (i+1)*wSpan/len(bins)
				lo, hi := samples[at], samples[at]
				for _, v := range samples[at:until] {
					lo, hi = min(lo, v), max(hi, v)
				}
				bins[i] = [2]float32{lo, hi}
			}
			_ = json.NewEncoder(w).Encode(bins)
		default:
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	defer audio.Close()

	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	resp, err := client.Get(app.URL + visualSamplerPath)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	html := string(htmlBytes)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", visualSamplerPath, resp.StatusCode)
	}
	for _, want := range []string{
		`data-visual-field="slice_sensitivity"`,
		`data-visual-field="slice_min_ms"`,
		`data-visual-field="slice_start_key"`,
		`data-visual-action="auto-slice"`,
		`Start key (C1=24)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("visual sampler page missing %q", want)
		}
	}
	m := regexp.MustCompile(`name="csrf_token"[^>]*value="([^"]+)"`).FindStringSubmatch(html)
	if len(m) != 2 {
		t.Fatalf("missing csrf_token in visual sampler HTML")
	}
	csrf := m[1]

	postSlice := func(body any, token string) *http.Response {
		data, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, app.URL+visualAutoSlicePath, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// Missing CSRF is refused.
	if res := postSlice(map[string]any{"wav_base64": base64.StdEncoding.EncodeToString(wav)}, ""); res.StatusCode != http.StatusForbidden {
		res.Body.Close()
		t.Fatalf("missing CSRF status = %d, want 403", res.StatusCode)
	}

	// Direct stereo WAV auto-slice returns 3 chromatic slices.
	res := postSlice(map[string]any{
		"wav_base64":   base64.StdEncoding.EncodeToString(wav),
		"sensitivity":  50,
		"min_slice_ms": 80,
		"start_key":    24,
	}, csrf)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(res.Body)
		t.Fatalf("auto-slice WAV status = %d: %s", res.StatusCode, msg)
	}
	var out visualAutoSliceResponse
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.SampleRate != rate || len(out.Slices) != 3 {
		t.Fatalf("unexpected auto-slice response: %+v", out)
	}

	// Fallback via /api/visual-sampler/waveform bins also works deterministically.
	res2 := postSlice(map[string]any{
		"asset":        recording.Asset{ID: "loop__abc", Frames: len(samples), Rate: rate, Channels: 1, Bytes: 1000, WAVBytes: 1000, SHA256: strings.Repeat("a", 64), Path: "samples/" + strings.Repeat("a", 64) + ".wav.gz", License: "user recording"},
		"sensitivity":  60,
		"min_slice_ms": 80,
		"start_key":    24,
	}, csrf)
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(res2.Body)
		t.Fatalf("auto-slice waveform fallback status = %d: %s", res2.StatusCode, msg)
	}
	var out2 visualAutoSliceResponse
	if err := json.NewDecoder(res2.Body).Decode(&out2); err != nil {
		t.Fatal(err)
	}
	if len(out2.Slices) != 3 {
		t.Fatalf("expected 3 slices from waveform fallback, got %+v", out2)
	}

	// Invalid sensitivity returns 422.
	res3 := postSlice(map[string]any{"wav_base64": base64.StdEncoding.EncodeToString(wav), "sensitivity": 0}, csrf)
	res3.Body.Close()
	if res3.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad sensitivity status = %d, want 422", res3.StatusCode)
	}
}
