package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"html"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	"m31labs.dev/cicada/project"
)

func vocoderTakeFixture(frames int) []byte {
	pcm := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		v := float32(math.Sin(float64(i)*.03)) * .2
		pcm[2*i], pcm[2*i+1] = v+.01, v-.01
	}
	b := recording.EncodeWAV(pcm, 48000)
	binary.LittleEndian.PutUint16(b[22:], 2)
	binary.LittleEndian.PutUint32(b[28:], 48000*8)
	binary.LittleEndian.PutUint16(b[32:], 8)
	return b
}

func TestVocoderTakeFromSelectedLaneToPrivateDownload(t *testing.T) {
	t.Setenv("CICADA_BACKEND_TOKEN", "private-key")
	wav := vocoderTakeFixture(4800)
	var auditions atomic.Int32
	var kept []byte
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-key" {
			t.Error("missing backend credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Revision: "current", SourceRevision: "sources", Generation: "5", Project: &project.Project{Edition: 2, TempoMilli: 120000, Tracks: []project.Track{{ID: "vox", Kind: "audio"}}, Song: []project.SongEntry{{Scene: "main", Bars: 8}}}})
		case "/api/arrange/place-audio":
			header, err := base64.RawStdEncoding.DecodeString(r.Header.Get("X-Cicada-Placement"))
			var placement map[string]string
			if err != nil || json.Unmarshal(header, &placement) != nil || placement["request_id"] == "" || placement["track"] != "processed" {
				t.Error("invalid placement metadata")
			}
			kept, err = io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"request_id": placement["request_id"], "outcome": "committed"})
		case "/api/takes":
			if r.Method == "GET" {
				take := takejournal.Take{ID: "voice-a", Track: "vox", Rate: 48000, Frames: 4800, Timeline: &takejournal.Timeline{StartTick: 0, EndTick: 30720, TempoMilli: 120000}, Asset: project.Asset{Path: "audio/private.wav"}}
				next := take
				next.ID = "voice-b"
				_ = json.NewEncoder(w).Encode(map[string]any{"takes": []takejournal.Take{take, next}})
				return
			}
			var cmd struct {
				Action, TakeID, Revision string
				Sample                   struct {
					Root, Note int
					Loop       bool
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil || cmd.Action != "audition" || cmd.TakeID != "voice-a" || cmd.Sample.Note != 60 || cmd.Sample.Root != 60 || cmd.Sample.Loop {
				t.Errorf("unexpected edit or selection %+v", cmd)
			}
			auditions.Add(1)
			if cmd.Revision != "current" {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":"score changed"}`)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			_, _ = io.WriteString(w, "{}")
		}
	}))
	defer audio.Close()
	b, _ := newBackend(audio.URL)
	h, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(h)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	lanes := getPage(t, client, app.URL+"/studio?dock=takes&region=detail&vocalTrack=vox&vocalTake=voice-a")
	form := regexp.MustCompile(`<form [^>]*action="/studio/vocoder"[^>]*>.*?</form>`).FindString(lanes)
	if !strings.Contains(form, "Vocode whole take") || !strings.Contains(form, `name="takeId" value="voice-a"`) || !strings.Contains(form, `name="revision" value="current"`) || strings.Contains(form, "csrf_token") {
		t.Fatalf("missing or unsafe take link %q", form)
	}
	page := getPage(t, client, app.URL+vocoderPath+"?takeId=voice-a&revision=current&vcRoot=65&back=%2Fstudio")
	for _, want := range []string{"CicadaVocoder", `name="vcRoot"`, `name="vcClarity"`, "Update preview", "Save processed WAV", `formaction="/media/vocoder/v1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("vocoder page missing %s", want)
		}
	}
	getForm := regexp.MustCompile(`<form [^>]*action="/(studio/vocoder|media/vocoder/v1/keep)"[^>]*>.*?</form>`).FindAllString(page, -1)
	if len(getForm) != 2 {
		t.Fatalf("want separate preview and keep forms, got %d", len(getForm))
	}
	var previewForm, keepForm string
	for _, form := range getForm {
		if strings.Contains(form, `method="get"`) {
			previewForm = form
		} else if strings.Contains(form, `method="post"`) {
			keepForm = form
		}
	}
	if previewForm == "" || keepForm == "" || strings.Contains(previewForm, "csrf_token") {
		t.Fatalf("preview must remain a CSRF-free GET, keep must be a separate POST: %q", getForm)
	}
	for _, want := range []string{`name="csrf_token"`, `name="takeId" value="voice-a"`, `name="revision" value="current"`, `name="source_revision"`, `name="generation"`, `name="keep_name"`, `name="keep_track"`, `name="keep_at"`, "Keep in song", "last updated preview"} {
		if !strings.Contains(keepForm, want) {
			t.Errorf("keep form missing %s", want)
		}
	}
	for _, key := range []string{"vcRoot", "vcChord", "vcWave", "vcMix", "vcAttack", "vcRelease", "vcBrightness", "vcClarity"} {
		if !strings.Contains(keepForm, `name="`+key+`"`) {
			t.Errorf("keep form does not submit preview setting %s", key)
		}
	}
	links := regexp.MustCompile(`src="(/media/vocoder/v1[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(links) != 2 || !strings.Contains(links[0][1], "vcMix=0") || !strings.Contains(links[1][1], "vcRoot=65") || strings.Contains(page, "audio/private.wav") || strings.Contains(page, "private-key") || auditions.Load() != 0 {
		t.Fatalf("invalid preview or private information leak %v", links)
	}
	media := app.URL + html.UnescapeString(links[1][1])
	preview := getPage(t, client, media)
	if len(preview) != len(wav) || preview == string(wav) || preview[:44] != string(wav[:44]) {
		t.Fatal("vocoder did not preserve native duration or change the signal")
	}
	response, err := client.Get(media + "&download=1")
	if err != nil {
		t.Fatal(err)
	}
	download, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || response.Header.Get("Content-Type") != "audio/wav" || response.Header.Get("Cache-Control") != "no-store" || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") || string(download) != preview {
		t.Fatal("WAV download did not match preview")
	}
	if dry := getPage(t, client, app.URL+html.UnescapeString(links[0][1])); dry != string(wav) {
		t.Fatal("dry bypass changed the stereo recording")
	}
	for address, status := range map[string]int{media + "&vcMix=101": 400, strings.Replace(media, "current", "stale", 1): 409, app.URL + vocoderMediaPath: 400} {
		response, err := client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != status {
			t.Errorf("GET %s returned %d, want %d", address, response.StatusCode, status)
		}
	}
	if auditions.Load() != 4 {
		t.Fatal("invalid controls or missing identity reached the private backend")
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	values := url.Values{"csrf_token": {tokenFromPage(t, page)}, "takeId": {"voice-a"}, "revision": {"current"}, "source_revision": {"sources"}, "generation": {"4"}, "keep_name": {"take-part"}, "keep_track": {"processed"}, "keep_at": {"@1.1.1"}, "vcRoot": {"65"}}
	check := func(want int) {
		t.Helper()
		response := post(t, client, app.URL+vocoderKeepPath, values, false, app.URL)
		defer response.Body.Close()
		if response.StatusCode != want {
			data, _ := io.ReadAll(response.Body)
			t.Fatalf("keep: %d %s", response.StatusCode, data)
		}
	}
	check(http.StatusConflict)
	if auditions.Load() != 4 || len(kept) != 0 {
		t.Fatal("stale generation reached audition or placement")
	}
	values.Set("generation", "5")
	check(http.StatusSeeOther)
	kind, settings, err := audioasset.ReadRecipe(bytes.NewReader(kept))
	if err != nil || kind != "vocoder" || !bytes.Contains(settings, []byte("voice-a")) || len(kept) <= len(preview) || !bytes.Equal(kept[44:len(preview)], []byte(preview[44:])) {
		t.Fatalf("kept audio or settings differ from the preview: %s %s %v", kind, settings, err)
	}
}

func TestVocoderTakePreservesDryStereoAndRejectsBadAudio(t *testing.T) {
	settings := vocoder.Default()
	settings.Mix = 50
	wav := vocoderTakeFixture(4800)
	got, err := vocodeTake(t.Context(), bytes.NewReader(wav), settings)
	if err != nil {
		t.Fatal(err)
	}
	for i := 44; i < len(got); i += 8 {
		l := math.Float32frombits(binary.LittleEndian.Uint32(got[i:]))
		r := math.Float32frombits(binary.LittleEndian.Uint32(got[i+4:]))
		if !(math.Abs(float64(l-r)-.01) < 1e-6) {
			t.Fatalf("unexpected dry stereo width at %d", i)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := vocodeTake(ctx, bytes.NewReader(wav), settings); !errors.Is(err, context.Canceled) {
		t.Fatal("render ignored cancellation")
	}
	invalid := bytes.Clone(wav)
	binary.LittleEndian.PutUint32(invalid[44:], math.Float32bits(float32(math.NaN())))
	oversize := bytes.Clone(wav[:12])
	binary.LittleEndian.PutUint32(oversize[4:], maxTakeWAV)
	for _, data := range [][]byte{nil, oversize, invalid, wav[:len(wav)-1], append(bytes.Clone(wav), 0), recording.EncodeWAV([]float32{0, 0}, 48000)} {
		if _, err := vocodeTake(t.Context(), bytes.NewReader(data), settings); err == nil {
			t.Fatal("invalid native WAV accepted")
		}
	}
}

func TestVocoderTakeProcessesPastOneMinute(t *testing.T) {
	if testing.Short() {
		t.Skip("full-length take")
	}
	const minute = 48000 * 60
	wav := vocoderTakeFixture(minute + 4096)
	got, err := vocodeTake(t.Context(), bytes.NewReader(wav), vocoder.Default())
	if err != nil {
		t.Fatal(err)
	}
	tail := 44 + minute*8
	if len(got) != len(wav) || bytes.Equal(got[tail:], wav[tail:]) || bytes.Equal(got[tail:], make([]byte, 4096*8)) {
		t.Fatal("tail was trimmed, bypassed or silent after the first minute")
	}
}
