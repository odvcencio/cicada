package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// A score that fades the master out, over a master chain that ends in a
// limiter, so a loudness target puts its export gain in ahead of the limiter.
const masterFadeScore = `cicada 2
tempo 138
key a minor
seed 4242
track bass acid { cutoff = 620Hz reso = 0.62 envmod = 0.7 decay = 380ms accent = 0.8 drive = 0.25 filter = diode }
track drums drums { bd_tune = 55Hz bd_decay = 400ms ch_decay = 60ms }
pattern bass-a { 1^ . 1~ 5 . 1 7, . | 1^ . 1'~ 1 5^ 3 1 . }
pattern beat-a drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
}
scene main { bass = bass-a drums = beat-a }
fx tone eq { type = highpass frequency = 25Hz q = 0.707 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 3ms release = 100ms }
master { level = 6dB insert = tone -> ceiling }
LANE
song { main*4 }
`

const masterFadeLane = "automate master.level {\n  @1.1.1 6dB\n  @3.1.1 6dB\n  @5.1.1 -30dB\n}\n"

func writeMasterFade(t *testing.T, lane string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fade.cicada")
	if err := os.WriteFile(path, []byte(strings.Replace(masterFadeScore, "LANE\n", lane, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A loudness export of a score with a master fade keeps both the fade and the
// target: the export gain goes in ahead of the limiter, the lane moves the
// master level under it, and the search renders every pass in full.
func TestMasterFadeKeepsTheFadeAndTheLoudnessTarget(t *testing.T) {
	path := writeMasterFade(t, masterFadeLane)
	out := filepath.Join(t.TempDir(), "fade.wav")
	result, code, stderr := deliveryRender(t, "render", path, "-o", out, "--tail", "0.5s", "--bits", "24", "--loudness", "-18", "--true-peak-max", "-1")
	if code != 0 || !result.OK {
		t.Fatalf("code %d ok %v error %+v\n%s", code, result.OK, result.Error, stderr)
	}
	report := measured(t, out)
	if report.IntegratedLUFS == nil || *report.IntegratedLUFS < -18.6 || *report.IntegratedLUFS > -17.4 {
		t.Fatalf("integrated loudness %v LUFS, want -18 within 0.6", report.IntegratedLUFS)
	}
	// Four bars of the song at 138 BPM are 6.96 s; the fade starts at bar 3 and
	// ends at bar 5, so the last bar sits far under the first.
	levels := wavBarLevels(t, out, 48000*60*4/138)
	if levels[0]-levels[3] < 20 {
		t.Fatalf("bar levels %v: the fade left the last bar under 20 dB below the first", levels)
	}
}

// wavBarLevels reads a 24-bit stereo WAV and returns the RMS in dB of each of
// four bars of barFrames frames.
func wavBarLevels(t *testing.T, path string, barFrames int) []float64 {
	t.Helper()
	wav, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(wav, []byte("data"))
	if at < 0 {
		t.Fatal("no data chunk")
	}
	pcm := wav[at+8:]
	out := make([]float64, 4)
	for bar := range out {
		var sum float64
		n := 0
		for f := bar * barFrames; f < (bar+1)*barFrames && (f+1)*6 <= len(pcm); f++ {
			o := f * 6
			v := int32(pcm[o]) | int32(pcm[o+1])<<8 | int32(int8(pcm[o+2]))<<16
			x := float64(v) / 8388608
			sum += x * x
			n++
		}
		out[bar] = 10 * math.Log10(sum/float64(n)+1e-30)
	}
	return out
}

// The stems of a score with a master fade still add up to the mix: the master
// level lives after the stems' taps, so verify-stems passes.
func TestMasterFadeStemsVerify(t *testing.T) {
	path := writeMasterFade(t, masterFadeLane)
	dir := filepath.Join(t.TempDir(), "stems")
	result, code, stderr := deliveryRender(t, "stems", path, "-o", dir, "--tail", "0s")
	if code != 0 || !result.OK {
		t.Fatalf("stems: code %d ok %v error %+v\n%s", code, result.OK, result.Error, stderr)
	}
	report, err := render.VerifyStems(nil, dir, render.VerifyStemsOptions{ResidualMaxDB: -80})
	if err != nil {
		t.Fatalf("verify-stems: %v", err)
	}
	if report.Files == 0 || report.Frames == 0 {
		t.Fatalf("verify-stems checked %d files, %d frames", report.Files, report.Frames)
	}
	// verify-stems never reads master.wav, so read its fade here: the stems
	// command writes float32 by default.
	levels := wavBarLevelsFloat32(t, filepath.Join(dir, "master.wav"), 48000*60*4/138)
	if levels[0]-levels[3] < 20 {
		t.Fatalf("master.wav bar levels %v: the fade left the last bar under 20 dB below the first", levels)
	}
}

// wavBarLevelsFloat32 is wavBarLevels for a 32-bit float stereo WAV.
func wavBarLevelsFloat32(t *testing.T, path string, barFrames int) []float64 {
	t.Helper()
	wav, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if at := bytes.Index(wav, []byte("fmt ")); at < 0 || len(wav) < at+24 || wav[at+8] != 3 || wav[at+10] != 2 || wav[at+22] != 32 {
		t.Fatalf("%s is not a stereo 32-bit float WAV", path)
	}
	at := bytes.Index(wav, []byte("data"))
	if at < 0 {
		t.Fatal("no data chunk")
	}
	pcm := wav[at+8:]
	out := make([]float64, 4)
	for bar := range out {
		var sum float64
		n := 0
		for f := bar * barFrames; f < (bar+1)*barFrames && (f+1)*8 <= len(pcm); f++ {
			for ch := 0; ch < 2; ch++ {
				x := float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[f*8+ch*4:])))
				sum += x * x
			}
			n += 2
		}
		out[bar] = 10 * math.Log10(sum/float64(n)+1e-30)
	}
	return out
}

// The browser profile refuses a master level lane or scene setting by name, in
// both layers: check lists it, and the image encoder refuses the same score.
func TestBrowserProfileRefusesAMasterLevelMove(t *testing.T) {
	const head = "cicada 2\ntempo 120\ntrack lead acid {}\npattern p { c3 . }\nmaster { level = 0dB }\n"
	for _, tc := range []struct{ name, source, want string }{
		{"lane", head + "scene main { lead = p }\nautomate master.level {\n  @1.1.1 0dB\n  @2.1.1 -12dB\n}\nsong { main*2 }\n", "an automate lane moves master.level, which portable images do not have"},
		{"scene", head + "scene main { lead = p master.level = -6dB }\nsong { main }\n", "scene main sets master.level, which portable images do not have"},
		{"macro", head + "scene main { lead = p }\nsong { main }\nlive { macro fade -> master.level -60dB..0dB }\n", "macro fade moves master.level, which portable images do not have"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.cicada")
			if err := os.WriteFile(path, []byte(tc.source), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check refused the score: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("--profile browser accepted a master level move")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"CICADA-UNSUPPORTED", "browser profile: " + tc.want} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
			score, _ := notation.Parse([]byte(tc.source))
			p, diagnostics := project.FromScore(score)
			if p == nil {
				t.Fatal(diagnostics)
			}
			cfg, err := project.CompilePortableEngine(p, 48000, 128)
			if err != nil {
				t.Fatal(err)
			}
			_, err = kernelimage.Encode(cfg)
			if err == nil || !strings.Contains(err.Error(), "portable images do not support master level automation; play and render the score natively") || imageFeatureKind(err.Error()) != featureMasterLevel {
				t.Fatalf("encoder error %v", err)
			}
		})
	}
	// A static master level stays in the browser.
	path := filepath.Join(t.TempDir(), "static.cicada")
	if err := os.WriteFile(path, []byte(head+"scene main { lead = p }\nsong { main }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("a static master level was refused: %v\n%s", err, stderr.String())
	}
}

// Studio previews the master level while a fader moves: the param message for
// master.level reaches the player on the global route (track 255), where it
// used to be refused as a track parameter index out of range.
func TestStudioAudioSocketPreviewsTheMasterLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	audioScore := strings.Replace(studioScore, "track bass acid {}", "master { level = 0dB }\ntrack bass acid {}", 1)
	if err := os.WriteFile(path, []byte(audioScore), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	initial, err := compileLiveScore(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := liveplay.New(initial, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	s.transport.stream, s.transport.playing = stream, true
	server := httptest.NewServer(s.routes())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/audio/ws", &websocket.DialOptions{HTTPHeader: map[string][]string{"Origin": {server.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.CloseNow()
	// Messages are handled in order and a good one gets no reply, so the next
	// error to arrive must belong to the bad message sent after it.
	for _, message := range []map[string]any{
		{"type": "param", "address": "master.level", "value": -12},
		{"type": "param", "address": "master.level", "value": 99},
	} {
		if err := wsjson.Write(ctx, connection, message); err != nil {
			t.Fatal(err)
		}
	}
	var result audioErrorMessage
	if err := wsjson.Read(ctx, connection, &result); err != nil {
		t.Fatal(err)
	}
	if result.Address != "master.level" || !strings.Contains(result.Message, "out of range") || strings.Contains(result.Message, "track parameter") {
		t.Fatalf("first reply %+v, want the range error for the second message", result)
	}
	if value, ok := stream.OverrideValue(0xff, kernel.ParamMixMasterLevel); !ok || value != -12 {
		t.Fatalf("master level preview = %g, %v; want -12, true", value, ok)
	}
}
