package main

import (
	"bytes"
	"context"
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
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const trackCompHead = `cicada 2
tempo 120
fx glue comp { threshold = -14dB ratio = 3 }
track bass fm_bass { insert = glue }
pattern line { c3 . }
`

// The browser profile refuses a track compressor control by name, in both
// layers: check lists the lane, the scene setting and the macro, and the image
// encoder refuses the same score for the same reason.
func TestBrowserProfileRefusesATrackCompressorControl(t *testing.T) {
	const encoderText = "portable images do not support live track compressor controls; play and render the score natively"
	for _, tc := range []struct{ name, source, want string }{
		{"lane", trackCompHead + "scene main { bass = line }\nautomate glue.threshold {\n  @1.1.1 -14dB\n  @2.1.1 -30dB\n}\nsong { main*2 }\n", "an automate lane moves glue.threshold, a live track compressor control, which portable images do not have"},
		{"lane by track", trackCompHead + "scene main { bass = line }\nautomate bass.comp_ratio {\n  @1.1.1 2\n  @2.1.1 8\n}\nsong { main*2 }\n", "an automate lane moves bass.comp_ratio, a live track compressor control, which portable images do not have"},
		{"scene", trackCompHead + "scene main { bass = line }\nscene hard { bass = line glue.ratio = 8 }\nsong { main hard }\n", "scene hard sets glue.ratio, a live track compressor control, which portable images do not have"},
		{"macro", trackCompHead + "scene main { bass = line }\nsong { main }\nlive { macro squeeze -> glue.threshold -30dB..-6dB }\n", "macro squeeze moves glue.threshold, a live track compressor control, which portable images do not have"},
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
				t.Fatal("--profile browser accepted a track compressor control")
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
			if err == nil || !strings.Contains(err.Error(), encoderText) || imageFeatureKind(err.Error()) != featureTrackComp {
				t.Fatalf("encoder error %v", err)
			}
		})
	}
	// A static compressor on a track stays in the browser.
	path := filepath.Join(t.TempDir(), "static.cicada")
	if err := os.WriteFile(path, []byte(trackCompHead+"scene main { bass = line }\nsong { main }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("a static track compressor was refused: %v\n%s", err, stderr.String())
	}
}

// Each of the encoder's routes into an image refuses a track compressor
// control: the prepared controls, the macro mappings and the routes. The score
// is a static one that portable images accept; the test adds one control.
func TestImageEncoderRefusesATrackCompressorControlOnEveryRoute(t *testing.T) {
	score, _ := notation.Parse([]byte(trackCompHead + "scene main { bass = line }\nsong { main }\n"))
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatal(diagnostics)
	}
	base, err := project.CompilePortableEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kernelimage.Encode(base); err != nil {
		t.Fatalf("the static fixture is refused: %v", err)
	}
	const want = "portable images do not support live track compressor controls"
	for _, id := range []kernel.ParamID{kernel.ParamTrackCompThreshold, kernel.ParamTrackCompRatio, kernel.ParamTrackCompAttack, kernel.ParamTrackCompRelease, kernel.ParamTrackCompGain} {
		controls := base
		controls.Automation = append(append([]cmd.Command(nil), base.Automation...), cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Tick: 0})
		macros := base
		macros.MacroMappings = []engine.MacroMapping{{Macro: 0, Track: 0, Param: uint16(id), Min: kernel.Params[id].Min, Max: kernel.Params[id].Max}}
		routes := base
		routes.Routes = []engine.RouteSpec{{Param: uint16(id), Track: 0}}
		for name, cfg := range map[string]engine.Config{"control": controls, "macro mapping": macros, "route": routes} {
			if _, err := kernelimage.Encode(cfg); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s for %s: %v", name, kernel.Params[id].Name, err)
			}
		}
	}
}

// Studio previews a track compressor's control while a fader moves: the param
// message for glue.threshold reaches the player on the compressor's track, a
// value out of range is refused by name, and a track without the compressor
// has no such address.
func TestStudioAudioSocketPreviewsATrackCompressorControl(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	audioScore := strings.Replace(studioScore, "track bass acid {}", "fx glue comp { threshold = -14dB }\ntrack bass acid { insert = glue }", 1)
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
	// A good message gets no reply, so the next error to arrive belongs to the
	// bad message sent after it.
	for _, message := range []map[string]any{
		{"type": "param", "address": "glue.threshold", "value": -24},
		{"type": "param", "address": "glue.threshold", "value": 4},
	} {
		if err := wsjson.Write(ctx, connection, message); err != nil {
			t.Fatal(err)
		}
	}
	var result audioErrorMessage
	if err := wsjson.Read(ctx, connection, &result); err != nil {
		t.Fatal(err)
	}
	if result.Address != "glue.threshold" || !strings.Contains(result.Message, "out of range") {
		t.Fatalf("first reply %+v, want the range error for the second message", result)
	}
	// The override sits on the bass track (index 0), not on the drums.
	if value, ok := stream.OverrideValue(0, kernel.ParamTrackCompThreshold); !ok || value != -24 {
		t.Fatalf("track 0 threshold preview = %g, %v; want -24, true", value, ok)
	}
	if _, ok := stream.OverrideValue(1, kernel.ParamTrackCompThreshold); ok {
		t.Fatal("the preview reached the drums track")
	}
	if err := wsjson.Write(ctx, connection, map[string]any{"type": "param", "address": "drums.comp_threshold", "value": -24}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, connection, &result); err != nil {
		t.Fatal(err)
	}
	if result.Address != "drums.comp_threshold" || !strings.Contains(result.Message, "unknown parameter address") {
		t.Fatalf("reply %+v, want \"unknown parameter address\" for the drums track, which has no compressor", result)
	}
}
