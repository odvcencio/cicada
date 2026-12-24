package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"m31labs.dev/gosx"
)

func TestAudioPermissionWaitSurvivesOrdinaryTimeoutAndStillCancels(t *testing.T) {
	for _, outcome := range []string{"granted", "canceled"} {
		t.Run(outcome, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				select {
				case <-release:
					io.WriteString(w, `{}`)
				case <-r.Context().Done():
				}
			}))
			defer server.Close()
			defer close(release)
			b, err := newBackend(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			b.client.Timeout = 20 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- b.call(ctx, http.MethodPost, "/api/audio/config", audioOptions{InputEnabled: true}, nil)
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("configuration did not reach the service")
			}
			select {
			case err := <-done:
				t.Fatalf("permission wait ended before a human response: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			if outcome == "canceled" {
				cancel()
			} else {
				release <- struct{}{}
			}
			select {
			case err := <-done:
				if outcome == "canceled" && !errors.Is(err, context.Canceled) || outcome == "granted" && err != nil {
					t.Fatalf("permission result lost: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("configuration did not finish")
			}
			if b.client.Timeout != 20*time.Millisecond {
				t.Fatal("permission wait changed ordinary request timeout")
			}
		})
	}
}

func TestAudioSetupRetainsDisconnectedDeviceAndReturnsToVocalTrack(t *testing.T) {
	var applied audioOptions
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/workspace" {
			io.WriteString(w, `{ "revision":"current" }`)
			return
		}
		if r.URL.Path == "/api/audio/config" {
			if r.Method == "POST" {
				json.NewDecoder(r.Body).Decode(&applied)
				io.WriteString(w, `{}`)
			} else {
				io.WriteString(w, `{"settingsWarning":"Saved audio setup is unreadable. Defaults are in use.","inventory":{"supported":true,"backend":"Tymbal CoreAudio","backendName":"tymbal","host":"coreaudio","devices":[{"id":"mic-live","name":"Webcam microphone","inputs":1,"defaultInput":true},{"id":"speakers-live","name":"Headphones","outputs":2}]},"options":{"inputDevice":"mic-unplugged","outputDevice":"","inputEnabled":true,"monitorMuted":true,"monitorMode":"mono1","monitorGain":0.5,"ampEnabled":true,"ampDrive":0.4,"ampTone":0.6,"ampOutput":-3,"ampCabinet":2,"recordingOffsetMS":17.5,"periodFrames":128},"runtime":{"requestedPeriodFrames":128,"periodFrames":240,"sampleRate":48000,"inputLatencyMs":3,"inputLatencyKnown":true,"outputLatencyMs":4,"outputLatencyKnown":true,"reportedRoundTripMs":7,"reportedRoundTripKnown":true,"audioPriority":"mmcss","deadlineKnown":true,"callbacks":42,"callbackMaxUs":2000,"callbackBudgetPercent":40,"warning":"Device negotiated 240 frames for the requested 128-frame buffer."}}`)
			}
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer backend.Close()
	b, _ := newBackend(backend.URL)
	h, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(h)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page := getPage(t, client, app.URL+"/?panel=audio&returnTo=session&vocalTrack=danilo")
	for _, want := range []string{"Saved audio setup is unreadable. Defaults are in use.", "New sessions start stopped", "Choose a playback output", "Headphones", "Webcam microphone", "Saved device (disconnected)", "Apply and return to recording", "Guitar amp and cabinet", "Enable guitar amp for monitoring", "Live vocoder", "Enable vocoder for monitoring", "Midnight choir", "Amp output (dB)", "Bright", "Back to recording", "Refresh devices", "Audio details", "Buffer size", "Requested buffer", "Granted buffer", "240 frames", "Reported round trip", "7.00 ms", "mmcss", "40.0%", "hardware loopback measurement", "Device negotiated 240 frames", "macOS will ask for microphone access", "Privacy &amp; Security", "allow Cicada Studio"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing audio setup guidance %q", want)
		}
	}
	if !strings.Contains(page, `value="mic-unplugged" selected`) && !strings.Contains(page, `selected value="mic-unplugged"`) {
		t.Fatal("unplugged microphone silently became the default")
	}
	form := url.Values{"csrf_token": {tokenFromPage(t, page)}, "revision": {"current"}, "inputDevice": {"mic-live"}, "outputDevice": {"speakers-live"}, "inputEnabled": {"on"}, "monitorMuted": {"on"}, "monitorGain": {"0.5"}, "monitorMode": {"mono1"}, "recordingOffsetMS": {"17.5"}, "ampEnabled": {"on"}, "ampDrive": {"0.4"}, "ampTone": {"0.6"}, "ampOutput": {"-3"}, "ampCabinet": {"2"}, "periodFrames": {"64"}, "__gosx_return_to": {"/?panel=session&vocalTrack=danilo"}}
	form.Set("vocoderEnabled", "on")
	form.Set("vcRoot", "59")
	form.Set("vcChord", "5")
	form.Set("vcMix", "72")
	response, err := client.PostForm(app.URL+"/__actions/audio", form)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 303 || !strings.Contains(response.Header.Get("Location"), "vocalTrack=danilo") || applied.InputDevice != "mic-live" || applied.OutputDevice != "speakers-live" || !applied.InputEnabled || !applied.MonitorMuted || applied.PeriodFrames != 64 || applied.RecordingOffsetMS != 17.5 || !applied.AmpEnabled || applied.AmpDrive != .4 || applied.AmpTone != .6 || applied.AmpOutput != -3 || applied.AmpCabinet != 2 {
		t.Fatalf("audio return/settings lost: %d %s %+v", response.StatusCode, response.Header.Get("Location"), applied)
	}
	if !applied.VocoderEnabled || applied.Vocoder.Root != 59 || applied.Vocoder.Chord != 5 || applied.Vocoder.Mix != 72 {
		t.Fatalf("lost live patch: %+v", applied)
	}
	// Enhanced forms must honor the same explicit destination, instead of
	// rebuilding the Audio panel at the submitted current location.
	response, result := reactivePost(t, client, app.URL, "audio", map[string]string{
		"csrf_token": tokenFromPage(t, page), "revision": "current", "inputDevice": "mic-live", "outputDevice": "speakers-live", "inputEnabled": "on", "monitorMuted": "on", "monitorGain": "0.5", "monitorMode": "mono1",
		"recordingOffsetMS": "17.5", "periodFrames": "64",
		"__cicada_location": "/?panel=audio&returnTo=session&vocalTrack=danilo", "__gosx_return_to": "/?panel=session&vocalTrack=danilo",
	})
	var projection workspaceProjection
	json.Unmarshal(result.Data, &projection)
	if response.StatusCode != 200 || !result.OK || projection.Location != "/?panel=session&vocalTrack=danilo" {
		t.Fatalf("enhanced Audio lost Session return: %d %+v %+v", response.StatusCode, result, projection)
	}
	if applied.PeriodFrames != 64 || applied.RecordingOffsetMS != 17.5 {
		t.Fatalf("enhanced Audio lost buffer/timing: %+v", applied)
	}
	// Opening Audio in Studio does not navigate, so its existing form must
	// retain the vocal track without relying on the legacy returnTo query.
	studioLocation := "/studio?tab=arrange&dock=automation&vocalTrack=harmony"
	studioPage := getPage(t, client, app.URL+studioLocation)
	audioForm := regexp.MustCompile(`(?s)<form[^>]*action="/__actions/audio"[^>]*>.*?</form>`).FindString(studioPage)
	if !strings.Contains(audioForm, `name="__gosx_return_to" value="/?panel=session&amp;vocalTrack=harmony"`) {
		t.Fatal("Studio Audio form lost the selected vocal track")
	}
	form.Set("csrf_token", tokenFromPage(t, studioPage))
	form.Set("__gosx_return_to", "/?panel=session&vocalTrack=harmony")
	response = shellPost(t, client, app.URL, "/__actions/audio", form, app.URL+studioLocation)
	if want := "/studio?dock=automation&tab=arrange&vocalTrack=harmony"; response.StatusCode != 303 || response.Header.Get("Location") != want {
		t.Fatalf("Studio Audio lost recording context: %d %s", response.StatusCode, response.Header.Get("Location"))
	}
	for _, period := range []string{"0", "63", "480", "8192", "64.5", "bad"} {
		previous := applied
		_, result := reactivePost(t, client, app.URL, "audio", map[string]string{"csrf_token": tokenFromPage(t, page), "revision": "current", "periodFrames": period, "monitorGain": "0.5", "monitorMode": "stereo"})
		if result.OK || applied != previous {
			t.Fatalf("invalid buffer %q reached native backend: %+v %+v", period, result, applied)
		}
	}
}

func TestRecordingReadinessDistinguishesMicOffMissingOutputAndSilentBackend(t *testing.T) {
	var s audioState
	json.Unmarshal([]byte(`{"inventory":{"supported":true,"backend":"Tymbal WASAPI shared mode","backendName":"tymbal","devices":[{"id":"mic","name":"Webcam","inputs":1,"defaultInput":true},{"id":"out","name":"Headphones","outputs":2,"defaultOutput":true}]},"options":{"inputEnabled":false}}`), &s)
	if r := recordingReadiness(s); r.Title != "Microphone off" || r.Ready {
		t.Fatal(r)
	}
	if !strings.Contains(gosx.RenderHTML(audioConnections(s)), `data-input-ready="false"`) {
		t.Fatal("disabled input was shown as a configured recording path")
	}
	s.Options.InputEnabled = true
	if r := recordingReadiness(s); !r.Ready || r.Input != "Webcam" || r.Output != "Headphones" {
		t.Fatal(r)
	}
	if !strings.Contains(gosx.RenderHTML(audioConnections(s)), `data-input-ready="true"`) {
		t.Fatal("configured native input was not connected in the audio view")
	}
	s.Options.OutputDevice = "disconnected"
	if r := recordingReadiness(s); r.Title != "Choose a playback output" || r.Ready || r.PlaybackReady {
		t.Fatal(r)
	}
	s.Inventory.BackendName = "null"
	if r := recordingReadiness(s); r.Title != "Silent playback" || r.Ready || r.PlaybackReady {
		t.Fatal(r)
	}
}

func TestOutputOnlyNativeDriverKeepsPlaybackSelectableWithoutPromisingRecording(t *testing.T) {
	var state audioState
	err := json.Unmarshal([]byte(`{"inventory":{"supported":true,"captureSupported":false,"backend":"Tymbal Core Audio","backendName":"tymbal","devices":[{"id":"mic","name":"Built-in microphone","inputs":1,"defaultInput":true},{"id":"out","name":"Studio headphones","outputs":2,"defaultOutput":true}]},"options":{"inputEnabled":false}}`), &state)
	if err != nil {
		t.Fatal(err)
	}
	r := recordingReadiness(state)
	if r.Ready || !r.PlaybackReady || r.Title != "Playback configured" || r.Output != "Studio headphones" || r.Input != "Recording unavailable" {
		t.Fatalf("misleading readiness: %+v", r)
	}
	page := gosx.RenderHTML(audioConnections(state))
	if !strings.Contains(page, `data-input-ready="false"`) || !strings.Contains(page, `data-output-ready="true"`) || !strings.Contains(page, "Studio headphones") || !strings.Contains(page, "Recording input is not available") {
		t.Fatalf("connection graph misrepresents output-only driver: %s", page)
	}
	state.Options.InputEnabled = true
	if recordingReadiness(state).Ready {
		t.Fatal("saved input setting bypassed native capture capability")
	}
}

func TestMicrophonePermissionNeverClaimsRecordingOrDisconnectsPlayback(t *testing.T) {
	var state audioState
	if err := json.Unmarshal([]byte(`{"inventory":{"supported":true,"captureSupported":true,"backendName":"tymbal","devices":[{"id":"mic","name":"Built-in microphone","inputs":1,"defaultInput":true},{"id":"out","name":"Studio headphones","outputs":2,"defaultOutput":true}]},"options":{"inputEnabled":true}}`), &state); err != nil {
		t.Fatal(err)
	}
	for _, access := range []string{"prompt", "denied", "restricted", "unavailable"} {
		state.Inventory.InputAccess = access
		r := recordingReadiness(state)
		page := gosx.RenderHTML(audioConnections(state))
		if r.Ready || !r.PlaybackReady || !strings.Contains(page, `data-input-ready="false"`) || !strings.Contains(page, `data-output-ready="true"`) || strings.Contains(page, "Configured for recording") {
			t.Fatalf("%s permission misrepresented: %+v %s", access, r, page)
		}
	}
	state.Inventory.InputAccess = "granted"
	if r := recordingReadiness(state); !r.Ready || !r.PlaybackReady {
		t.Fatal(r)
	}
}

func TestBrowserAudioWorkletOptionAndReadiness(t *testing.T) {
	var state audioState
	if err := json.Unmarshal([]byte(`{"inventory":{"supported":false,"captureSupported":false,"backend":"Browser · AudioWorklet","backendName":"browser","host":"webaudio"},"runtime":{"backend":"Browser · AudioWorklet","backendName":"browser","host":"webaudio","sampleRate":48000,"periodFrames":128}}`), &state); err != nil {
		t.Fatal(err)
	}
	r := recordingReadiness(state)
	if r.Ready || !r.PlaybackReady || r.Title != "Browser AudioWorklet" || r.Output != "Browser AudioWorklet" || r.Input != "Recording unavailable" {
		t.Fatalf("browser readiness = %+v", r)
	}
	conns := gosx.RenderHTML(audioConnections(state))
	if !strings.Contains(conns, `data-audio-backend="browser"`) || !strings.Contains(conns, `data-output-ready="true"`) {
		t.Fatalf("browser audio connections = %s", conns)
	}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_, _ = io.WriteString(w, `{"revision":"current"}`)
		case "/api/audio/config":
			_, _ = io.WriteString(w, `{"inventory":{"supported":false,"captureSupported":false,"backend":"Browser · AudioWorklet","backendName":"browser","host":"webaudio","bufferChoices":[128]},"options":{"periodFrames":128,"monitorMuted":true,"monitorGain":0.5,"monitorMode":"stereo"},"runtime":{"backend":"Browser · AudioWorklet","backendName":"browser","host":"webaudio","sampleRate":48000,"periodFrames":128},"status":"Audio: browser · AudioWorklet · 48k"}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backend.Close()
	b, _ := newBackend(backend.URL)
	h, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(h)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	page := getPage(t, client, app.URL+"/?panel=audio")
	for _, want := range []string{"Browser AudioWorklet", "Browser WASM (AudioWorklet)", "data-browser-audio-mode", "data-browser-worklet-status", `data-audio-backend="browser"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("audio settings page missing %q", want)
		}
	}
}

func TestAudioLoopbackCalibrationAndJitterTelemetryDisplay(t *testing.T) {
	var applied bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_, _ = io.WriteString(w, `{"revision":"current"}`)
		case "/api/audio/config":
			_, _ = io.WriteString(w, `{"inventory":{"supported":true,"backendName":"tymbal","devices":[{"id":"mic","name":"Webcam","inputs":1,"defaultInput":true},{"id":"out","name":"Headphones","outputs":2,"defaultOutput":true}]},"options":{"inputEnabled":true}}`)
		case "/api/audio/calibrate":
			if r.Method == http.MethodPost {
				var body struct {
					Apply bool `json:"apply"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				applied = body.Apply
				_, _ = io.WriteString(w, `{"ok":true,"applied":true,"recording_offset_ms":4.321,"result":{"sampleRate":48000,"totalFrames":1126,"totalMS":23.456,"subSampleFrames":0.25,"reportedRTLFrames":919,"remainingFrames":207,"remainingMS":4.321,"snrDB":48.5,"peakDBFS":-6,"inverted":true,"acousticWarning":true}}`)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"measured":true,"result":{"sampleRate":48000,"totalFrames":1126,"totalMS":23.456,"subSampleFrames":0.25,"reportedRTLFrames":919,"remainingFrames":207,"remainingMS":4.321,"snrDB":48.5,"peakDBFS":-6,"inverted":true,"acousticWarning":true}}`)
			}
		case "/api/health":
			_, _ = io.WriteString(w, `{"ok":true,"audio_timing":{"callback_time":{"samples":100,"p50_us":12,"p95_us":34,"p99_us":56,"max_us":78},"wake_late":{"samples":100,"p50_us":5,"p95_us":9,"p99_us":11,"max_us":91},"wake_interval":{"samples":100,"p50_us":250,"p95_us":300,"p99_us":310,"max_us":320},"callback_loop_allocs":3,"engine_latency_frames":512,"engine_latency_ms":10.667},"plugins":[{"track":"vocals","mode":"insert","plugin_name":"AcmeEQ","plugin_id":"acme.eq","latency_frames":64,"pipeline_latency_frames":128,"jitter":{"blocks":10,"p50_us":20,"p95_us":45,"p99_us":60,"max_us":80,"pipeline_underruns":2,"pipeline_stale_replies":1,"pipeline_dropped_blocks":0,"pipeline_worker_errors":0}}],"loopback":{"sampleRate":48000,"totalFrames":1126,"totalMS":23.456,"remainingFrames":207,"remainingMS":4.321,"snrDB":48.5,"inverted":true,"acousticWarning":true}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backend.Close()
	b, _ := newBackend(backend.URL)
	h, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(h)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page := getPage(t, client, app.URL+"/?panel=audio")
	for _, want := range []string{
		"Loopback latency calibration", "data-audio-calibration", "/__actions/audio-calibrate", "Measure loopback latency",
		"Measured RTL", "23.456 ms", "1126 frames", "Residual offset", "4.321 ms", "207 frames",
		"SNR", "48.5 dB", "Polarity", "Inverted", "Acoustic bleed warning",
		"Callback &amp; plugin jitter", "data-audio-jitter", "12 / 34 / 56 / 78", "91 µs", "10.667 ms",
		"vocals", "AcmeEQ", "acme.eq", "64 frames", "128 frames", "45 / 80", "Pipeline underruns",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("audio panel missing %q", want)
		}
	}
	// The calibration / jitter components are pure GoSX: no embedded script.
	for _, html := range []string{
		gosx.RenderHTML(audioCalibrationSection(audioCalibrateResponse{Measured: true, Result: &loopbackResult{TotalMS: 23.456, TotalFrames: 1126, RemainingMS: 4.321, RemainingFrames: 207, SNRDB: 48.5, Inverted: true, AcousticWarning: true}}, "csrf", "current", "/?panel=audio", false)),
		gosx.RenderHTML(audioJitterSection(audioHealthResponse{AudioTiming: &audioTiming{CallbackTime: &audioTimingSummary{P50US: 12, P95US: 34, P99US: 56, MaxUS: 78}, WakeLate: &audioTimingSummary{MaxUS: 91}, EngineLatencyMS: 10.667, EngineLatencyFrames: 512}, Plugins: []pluginTiming{{Track: "vocals", PluginName: "AcmeEQ", PluginID: "acme.eq", LatencyFrames: 64, PipelineLatencyFrames: 128, Jitter: &pluginJitter{P95US: 45, MaxUS: 80, PipelineUnderruns: 2}}}})),
	} {
		if strings.Contains(html, "<scr"+"ipt") {
			t.Fatalf("embedded script string in audio component: %s", html)
		}
	}
	if i := strings.Index(page, "data-audio-calibration"); i >= 0 {
		end := i + 4000
		if end > len(page) {
			end = len(page)
		}
		if strings.Contains(page[i:end], "<scr"+"ipt") {
			t.Fatal("embedded script string in rendered audio panel calibration/jitter segment")
		}
	} else {
		t.Fatal("audio calibration section missing from rendered page")
	}
	csrf := tokenFromPage(t, page)
	response, result := reactivePost(t, client, app.URL, "audio-calibrate", map[string]string{
		"csrf_token": csrf, "revision": "current", "__cicada_location": "/?panel=audio", "__gosx_return_to": "/?panel=audio",
	})
	if response.StatusCode != 200 || !result.OK {
		t.Fatalf("audio-calibrate action failed: %d %+v", response.StatusCode, result)
	}
	if !applied {
		t.Fatal("audio-calibrate action did not POST apply=true")
	}
	for _, want := range []string{"Loopback latency measured", "23.456 ms", "1126 frames", "48.5 dB", "4.321 ms"} {
		if !strings.Contains(result.Message, want) {
			t.Fatalf("audio-calibrate status %q missing %q", result.Message, want)
		}
	}
}

func TestAudioProfileControls(t *testing.T) {
	route := `{"profile_id":"pairA","input":"Interface","output":"Speakers","input_rate":48000,"rate":44100,"buffer":256,"period":441,"offset_ms":4.32,"spread_ms":0.15}`
	status := `{"calibration":{"schema":"cicada.calibration.v1","persistent":true,"route":` + route + `,"active":` + route + `,"profiles":[` + route + `],"check":{"change_ms":3.5,"drift":true},"clock_drift":{"state":"stable","change_ms":0.05,"window_ms":8000}},"applied":true,"recording_offset_ms":4.32}`
	commands := make(chan map[string]any, 3)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_, _ = io.WriteString(w, `{"revision":"current"}`)
		case "/api/audio/config":
			_, _ = io.WriteString(w, `{"inventory":{"supported":true,"backendName":"tymbal","devices":[{"id":"a","name":"Interface","inputs":1,"defaultInput":true},{"id":"b","name":"Speakers","outputs":2,"defaultOutput":true}]},"options":{"inputEnabled":true}}`)
		case "/api/audio/calibrate":
			if r.Method == "POST" {
				var args map[string]any
				if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
					t.Error(err)
				}
				commands <- args
			}
			_, _ = io.WriteString(w, status)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backend.Close()
	b, _ := newBackend(backend.URL)
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	page := getPage(t, client, app.URL+"/?panel=audio")
	for _, want := range []string{"Calibrate this pair", "Check timing", "Forget profile", "pairA", "4.32 ms", "48 → 44.1 kHz", "Clock timing stable", "Timing or buffer changed"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for mode, want := range map[string]string{"auto": "Three passes agreed", "check": "Saved offset unchanged", "forget": "Calibration profile removed"} {
		resp, result := reactivePost(t, client, app.URL, "audio-calibrate", map[string]string{"csrf_token": tokenFromPage(t, page), "revision": "current", "__cicada_location": "/?panel=audio", "__gosx_return_to": "/?panel=audio", "mode": mode, "profile_id": "pairA"})
		if resp.StatusCode != 200 || !result.OK || !strings.Contains(result.Message, want) {
			t.Fatal(mode, result)
		}
		select {
		case c := <-commands:
			if c["mode"] != mode || c["profile_id"] != "pairA" || c["apply"] != nil {
				t.Fatal(c)
			}
		default:
			t.Fatal("missing calibration command")
		}
	}
}
