package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"m31labs.dev/cicada/host/audioencoding"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const insertSlotHead = `cicada 2
tempo 120
fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }
fx sweep eq { type = lowpass frequency = 18kHz q = 0.7 }
track bass fm_bass { insert = tone -> sweep }
pattern line { c3 . }
`

// The browser profile refuses a live insert control by name, in both layers:
// check lists the lane, the scene setting and the macro, and the image encoder
// refuses the same score for the same reason.
func TestBrowserProfileRefusesInsertSlots(t *testing.T) {
	const encoderText = "portable images do not support live insert controls; play and render the score natively"
	for _, tc := range []struct{ name, source, want string }{
		{"lane", insertSlotHead + "scene main { bass = line }\nautomate sweep.frequency {\n  @1.1.1 400Hz\n  @2.1.1 9kHz\n}\nsong { main*2 }\n", "an automate lane moves sweep.frequency, a live insert control, which portable images do not have"},
		{"scene", insertSlotHead + "scene main { bass = line }\nscene dark { bass = line sweep.q = 3 }\nsong { main dark }\n", "scene dark sets sweep.q, a live insert control, which portable images do not have"},
		{"macro", insertSlotHead + "scene main { bass = line }\nsong { main }\nlive { macro air -> sweep.gain -12dB..6dB }\n", "macro air moves sweep.gain, a live insert control, which portable images do not have"},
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
				t.Fatal("--profile browser accepted a live insert control")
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
			if err == nil || !strings.Contains(err.Error(), encoderText) || imageFeatureKind(err.Error()) != featureInsertSlots {
				t.Fatalf("encoder error %v", err)
			}
		})
	}
	// A static chain of two EQs stays in the browser.
	path := filepath.Join(t.TempDir(), "static.cicada")
	if err := os.WriteFile(path, []byte(insertSlotHead+"scene main { bass = line }\nsong { main }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("a static chain was refused: %v\n%s", err, stderr.String())
	}
}

// A preview of any live control of the second effect of a kind, cancelled or
// ended by closing the socket, leaves the output equal to a player that never
// previewed. The effect sits at stage 1 of a chain of two of its kind, so only
// a slot row can reach it. One case for every control of every kind.
func TestPreviewInsertSlotLifecycle(t *testing.T) {
	var cases int
	for _, kind := range paramdefs.InsertKinds() {
		for index, control := range kind.Controls {
			for _, exit := range []string{"cancel", "socket-teardown"} {
				kind, index, control, exit := kind, index, control, exit
				t.Run(fmt.Sprintf("%s.%s/%s", kind.Kind, control.Name, exit), func(t *testing.T) {
					t.Parallel()
					authored := control.Min + .3*(control.Max-control.Min)
					gesture := control.Min + .8*(control.Max-control.Min)
					descriptor := paramdefs.Descriptor{Unit: control.Unit}
					source := fmt.Sprintf("cicada 2\ntempo 120\nseed 17\nfx first %[1]s {}\nfx second %[1]s { %[2]s=%[3]s }\ntrack bass acid { insert = first -> second }\npattern beat notes { step=1/64 gate=25%% c4 . }\nscene main { bass=beat }\nsong { main }\n",
						kind.Kind, control.Name, authoredPreviewRestoreValue(descriptor, authored))
					score := compiledPreviewRestoreScore(t, source)
					baseline := compiledPreviewRestoreScore(t, source)
					p, err := liveplay.New(score, 48_000)
					if err != nil {
						t.Fatal(err)
					}
					defer p.Close()
					row := paramdefs.InsertSlotID(1, index)
					id, ok := kernel.FindParam(row)
					if !ok {
						t.Fatalf("no kernel row %s", row)
					}
					committed, ok := p.CommittedValue(0, id)
					if !ok {
						t.Fatalf("the compiled score has no committed value for %s (%s)", row, source)
					}
					if kind.Kind == "comp" && control.Name == "makeup" && committed != float32(authored) {
						t.Fatalf("makeup committed %g, want %g", committed, authored)
					}
					s := &studio{transport: &studioTransport{stream: p}}
					session := make(livePreviewSession)
					message := fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"second","value":%g}`, row, gesture)
					if err := s.handleLiveMessage([]byte(message), session); err != nil {
						t.Fatal(err)
					}
					renderStudioPreview(t, p, 256)
					if value, active := p.OverrideValue(0, id); !active || value != float32(gesture) {
						t.Fatalf("the preview is not active: %g %v", value, active)
					}
					if exit == "cancel" {
						message = fmt.Sprintf(`{"type":"preview-end","entity":"track:bass","param":%q,"commit":false}`, row)
						if err := s.handleLiveMessage([]byte(message), session); err != nil {
							t.Fatal(err)
						}
					} else {
						session.close()
					}
					renderStudioPreview(t, p, 256)
					if _, active := p.OverrideValue(0, id); active || !score.Engine.Playing() {
						t.Fatal("restore left an override active or stopped playback")
					}
					for len(p.Events()) > 0 {
						if event := <-p.Events(); event.Kind == "preview-error" {
							t.Fatalf("restoration unavailable: %+v", event)
						}
					}
					p.Close()
					assertPreviewRestoreAudio(t, score.Engine, baseline.Engine, id, committed)
				})
				cases++
			}
		}
	}
	if cases != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("%d cases", cases)
	}
}

// A preview of a compressor's makeup while it is automatic is refused, by name:
// nothing could put the automatic value back when the preview ends. The score
// writes makeup = auto here.
func TestPreviewInsertSlotRefusesAutomaticMakeup(t *testing.T) {
	source := "cicada 2\ntempo 120\nseed 17\nfx first comp {}\nfx second comp { makeup = auto }\ntrack bass acid { insert = first -> second }\npattern beat notes { step=1/64 gate=25% c4 . }\nscene main { bass=beat }\nsong { main }\n"
	score := compiledPreviewRestoreScore(t, source)
	p, err := liveplay.New(score, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s := &studio{transport: &studioTransport{stream: p}}
	session := make(livePreviewSession)
	row := paramdefs.InsertSlotID(1, 4)
	err = s.handleLiveMessage([]byte(fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"second","value":3}`, row)), session)
	if err == nil || !strings.Contains(err.Error(), "makeup is automatic") {
		t.Fatalf("a preview of automatic makeup: %v", err)
	}
	// Another control of the same stage previews.
	row = paramdefs.InsertSlotID(1, 0)
	if err := s.handleLiveMessage([]byte(fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"second","value":-30}`, row)), session); err != nil {
		t.Fatal(err)
	}
	// A stage the track lacks is refused.
	if err := s.handleLiveMessage([]byte(fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"third","value":1}`, paramdefs.InsertSlotID(2, 0))), session); err == nil {
		t.Error("a preview of a stage the track lacks was accepted")
	}
	session.close()
}

// Studio rebuilds the engine when an insert chain is edited: a different order,
// a different written value of an effect and an added effect each make the live
// plan structural, so a slot's stage number is never reused for another
// effect inside a playing engine. The same source patches nothing.
func TestPlanDiffRebuildsOnAnInsertChainEdit(t *testing.T) {
	plan := func(source string) *livePlan {
		t.Helper()
		path := filepath.Join(t.TempDir(), "main.cicada")
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := buildLivePlan(path, []byte(source), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := insertSlotHead + "scene main { bass = line }\nsong { main }\n"
	before := plan(base)
	if delta := planDiff(before, plan(base)); delta.structural {
		t.Fatalf("the same source is structural: %s", delta.reason)
	}
	for name, edited := range map[string]string{
		"order":   strings.Replace(base, "insert = tone -> sweep", "insert = sweep -> tone", 1),
		"value":   strings.Replace(base, "frequency = 18kHz", "frequency = 9kHz", 1),
		"added":   strings.Replace(strings.Replace(base, "insert = tone -> sweep", "insert = tone -> sweep -> third", 1), "track bass", "fx third eq {}\ntrack bass", 1),
		"removed": strings.Replace(base, "insert = tone -> sweep", "insert = tone", 1),
	} {
		if delta := planDiff(before, plan(edited)); !delta.structural {
			t.Errorf("%s edit of the chain was patched into the playing engine", name)
		}
	}
	// The addresses of the second EQ are in the plan, on its own track.
	found := false
	row, _ := kernel.FindParam(paramdefs.InsertSlotID(1, 0))
	for key := range before.params {
		found = found || key.entity == "track:bass" && key.id == row
	}
	if !found {
		t.Error("the plan holds no entry for sweep.frequency")
	}
}

// cicada params lists each live insert setting under its effect kind with the
// places it can be set from, and claims modulation for none of them: a route
// reaches only the by-kind rows of a track's one EQ or drive, never an
// effect-name setting in general.
func TestParamsListsInsertSettingsWithTheirTrueSetIn(t *testing.T) {
	var stdout bytes.Buffer
	if err := paramsCommand([]string{"--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Controls []struct {
			ID, Owner, Name, RegistryID string
			Live                        bool
			SetIn                       []string `json:"set_in"`
			Note                        string
		} `json:"controls"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	byID := map[string]int{}
	for i, c := range doc.Controls {
		byID[c.ID] = i
		if strings.HasPrefix(c.RegistryID, "insert.track.") {
			t.Errorf("%s lists a slot row %s", c.ID, c.RegistryID)
		}
	}
	has := func(places []string, want string) bool {
		for _, p := range places {
			if p == want {
				return true
			}
		}
		return false
	}
	checked := 0
	for _, kind := range paramdefs.InsertKinds() {
		for _, control := range kind.Controls {
			id := kind.Kind + "." + control.Name
			i, ok := byID[id]
			if !ok {
				t.Errorf("params has no %s", id)
				continue
			}
			c := doc.Controls[i]
			if !c.Live || !has(c.SetIn, "scene") || !has(c.SetIn, "automation") || !has(c.SetIn, "effect") {
				t.Errorf("%s: live %v set_in %v", id, c.Live, c.SetIn)
			}
			if has(c.SetIn, "modulation") {
				t.Errorf("%s claims modulation", id)
			}
			if !strings.Contains(c.Note, "by the effect's name") {
				t.Errorf("%s note %q", id, c.Note)
			}
			checked++
		}
	}
	if checked != 3+3+6+3+4+4+6 {
		t.Fatalf("checked %d", checked)
	}
	// What stays fixed does not claim a scene or a lane.
	for _, id := range []string{"gate.threshold", "bitcrush.bits", "phaser.rate", "multiband.ratio", "deesser.threshold"} {
		if i, ok := byID[id]; ok && (has(doc.Controls[i].SetIn, "scene") || has(doc.Controls[i].SetIn, "automation")) {
			t.Errorf("%s claims %v", id, doc.Controls[i].SetIn)
		}
	}
}

// cicada explain on a track shows the effect-name spelling of each insert.
func TestExplainTrackShowsTheInsertSpellings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(insertSlotHead+"scene main { bass = line }\nsong { main }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := explainCommand([]string{"track:bass", path}, &stdout); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"insert tone (eq) is live by name when it sits on one track: tone.frequency, tone.q, tone.gain", "insert sweep (eq) is live by name when it sits on one track: sweep.frequency, sweep.q, sweep.gain"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("explain lacks %q in:\n%s", want, stdout.String()[max(0, len(stdout.String())-400):])
		}
	}
	stdout.Reset()
	if err := explainCommand([]string{"track:bass", path, "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), `"live": [`) || !strings.Contains(stdout.String(), `"sweep.frequency"`) {
		t.Errorf("the JSON explanation lacks the live settings: %s", stdout.String()[:200])
	}
}

// Scores that use no insert slot render to the bytes they rendered to before
// the slots existed (rule G1). The digests are the SHA-256 of the 24-bit WAV
// files that the tree before this item wrote for these three examples: a track
// compressor ridden by name, a drive insert, and a delay send.
func TestInsertSlotsLeaveExistingRendersUnchanged(t *testing.T) {
	for example, want := range map[string]string{
		"comp-ride":    "69238fdc0f5e40f76a1d381e8ea0bbbb8ddba079050fe878eaeafb8c58f8b7c0",
		"drive-insert": "3e6fcada34827199dc75dc4e91eda9eab320815aa7fd61daa5924bb65d734e73",
		"delay-send":   "8221428164ffcbf02b49a24cb992db984cf2092f8b18cef731ac3acb730e0352",
	} {
		t.Run(example, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), example+".wav")
			var stdout, stderr bytes.Buffer
			if code := renderJSONMain("render", []string{filepath.Join("..", "..", "examples", "fx", example+".cicada"), "-o", out, "--json"}, &stdout, &stderr); code != 0 {
				t.Fatalf("render exited %d: %s%s", code, stdout.String(), stderr.String())
			}
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
				t.Errorf("%s renders to %s, want %s", example, got, want)
			}
		})
	}
}

const sweepScore = `cicada 2
tempo 120
seed 3
fx tone eq { type = high_shelf frequency = 6kHz gain = 0dB }
fx sweep eq { type = lowpass frequency = %s q = 0.7 }
track hats drums { insert = tone -> sweep }
pattern tick drums {
  bd: x . . . x . . . x . . . x . . .
  sd: . . . . x . . . . . . . x . . .
  ch: x x x x x x x x x x x x x x x x
  cy: x . . . . . . . . . . . . . . .
}
scene main { hats = tick }
%s
song { main*%d }
`

func mustResolve(t *testing.T, source, path string) project.ResolvedParam {
	t.Helper()
	score, _ := notation.Parse([]byte(source))
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	resolved, err := project.ResolveParameterPath(p, path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func renderSweep(t *testing.T, body string) []float32 {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.wav")
	var stdout, stderr bytes.Buffer
	if code := renderJSONMain("render", []string{path, "-o", out, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("render exited %d: %s%s", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	channels, rate, err := audioencoding.DecodeWAV(data)
	if err != nil || rate != 48_000 || len(channels) == 0 {
		t.Fatalf("decode: %v rate %d", err, rate)
	}
	return channels[0]
}

// spectralCentroid is the mean frequency of the average magnitude spectrum of
// the frames of a stretch of samples (4096-sample Hann windows, half overlapped).
func spectralCentroid(samples []float32, rate float64) float64 {
	const n = 4096
	window := make([]float64, n)
	for i := range window {
		window[i] = .5 - .5*math.Cos(2*math.Pi*float64(i)/n)
	}
	spectrum := make([]float64, n/2)
	for start := 0; start+n <= len(samples); start += n / 2 {
		re, im := make([]float64, n), make([]float64, n)
		for i := 0; i < n; i++ {
			re[i] = float64(samples[start+i]) * window[i]
		}
		fftInPlace(re, im)
		for k := range spectrum {
			spectrum[k] += math.Hypot(re[k], im[k])
		}
	}
	var weighted, total float64
	for k, magnitude := range spectrum {
		weighted += float64(k) * rate / n * magnitude
		total += magnitude
	}
	return weighted / total
}

func fftInPlace(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		angle := -2 * math.Pi / float64(size)
		for start := 0; start < n; start += size {
			for k := 0; k < size/2; k++ {
				wr, wi := math.Cos(angle*float64(k)), math.Sin(angle*float64(k))
				a, b := start+k, start+k+size/2
				tr, ti := re[b]*wr-im[b]*wi, re[b]*wi+im[b]*wr
				re[b], im[b] = re[a]-tr, im[a]-ti
				re[a], im[a] = re[a]+tr, im[a]+ti
			}
		}
	}
}

// The proof of the item: a lane on the frequency of the low-pass EQ that is the
// second EQ of a track's chain (stage 1, so a slot row moves it: the first EQ,
// a shelf at 0 dB, is an exact bypass) raises the spectral centroid of the
// track bar by bar through an eight-bar sweep, and the first bar's centroid is
// far under the last's.
func TestInsertLaneSweepRaisesTheSpectralCentroidBarByBar(t *testing.T) {
	const barFrames = 96_000
	lane := "automate sweep.frequency {\n  @1.1.1 400Hz\n  @9.1.1 18kHz smooth\n}"
	if p := mustResolve(t, fmt.Sprintf(sweepScore, "18kHz", lane, 8), "sweep.frequency"); !engine.IsInsertSlotParam(p.ID) {
		t.Fatalf("sweep.frequency resolved to %s, not a slot", kernel.Params[p.ID].Name)
	}
	samples := renderSweep(t, fmt.Sprintf(sweepScore, "18kHz", lane, 8))
	if len(samples) < 8*barFrames {
		t.Fatalf("%d frames rendered", len(samples))
	}
	prev := 0.0
	var centroids []float64
	for bar := 0; bar < 8; bar++ {
		c := spectralCentroid(samples[bar*barFrames:(bar+1)*barFrames], 48_000)
		centroids = append(centroids, c)
		if c <= prev {
			t.Errorf("bar %d: centroid %.0f Hz did not rise above bar %d at %.0f Hz", bar+1, c, bar, prev)
		}
		prev = c
	}
	t.Logf("centroid by bar (Hz): %.0f", centroids)
	if centroids[7] < 3*centroids[0] {
		t.Errorf("the last bar's centroid %.0f Hz is not at least three times the first's %.0f Hz", centroids[7], centroids[0])
	}
}

// The lane's render (on the second EQ, by its slot) equals static renders at each bar's value, once the filter
// has settled after the step: no step lands under an attack here, because each
// step is a bar line and the hats there start a new hit after a gap.
func TestInsertLaneRenderEqualsStaticRendersAtTheBarValues(t *testing.T) {
	const barFrames = 96_000
	values := []string{"400Hz", "1200Hz", "3600Hz", "10800Hz"}
	var points strings.Builder
	points.WriteString("automate sweep.frequency {\n")
	for i, v := range values {
		shape := ""
		if i > 0 {
			shape = " step" // the segment arriving at a point holds the old value until it
		}
		fmt.Fprintf(&points, "  @%d.1.1 %s%s\n", i+1, v, shape)
	}
	points.WriteString("}")
	lane := renderSweep(t, fmt.Sprintf(sweepScore, "400Hz", points.String(), len(values)))
	for i, v := range values {
		static := renderSweep(t, fmt.Sprintf(sweepScore, v, "", len(values)))
		from, to := i*barFrames+barFrames/10, (i+1)*barFrames // skip the first 0.1 s of the bar: the filter settles
		var diff, ref float64
		for n := from; n < to; n++ {
			d := float64(lane[n] - static[n])
			diff += d * d
			ref += float64(static[n]) * float64(static[n])
		}
		if ref == 0 {
			t.Fatalf("bar %d: the static render is silent", i+1)
		}
		got := math.Sqrt(diff / ref)
		t.Logf("bar %d at %s: lane against static, relative RMS difference %.6f", i+1, v, got)
		if got > .003 {
			t.Errorf("bar %d at %s: the lane differs from the static render by %.4f of its RMS, want at most .003", i+1, v, got)
		}
	}
}

// A recorded take on a second EQ's frequency is heard while it records, and a
// discarded take puts the written value back: the take's preview ends and no
// override stays on the slot.
func TestDiscardedTakeOnAnInsertSlotRestoresTheWrittenValue(t *testing.T) {
	isolateState(t)
	source := "cicada 2\ntempo 120\nfx tone eq { type = high_shelf frequency = 6kHz gain = 0dB }\nfx sweep eq { type = lowpass frequency = 9kHz q = 0.7 }\ntrack bass acid { insert = tone -> sweep }\npattern riff acid steps=4 { 1 . 5 . }\nscene main { bass=riff }\nsong { main*4 }\n"
	path := studioTestPath(t, source)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScore(path)
	if err != nil {
		t.Fatal(err)
	}
	player, err := liveplay.New(score, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	s.transport.stream, s.transport.playing, s.transport.audioNull, s.transport.sampleRate = player, true, true, liveSampleRate
	t.Cleanup(func() { s.shutdown() })
	row, _ := kernel.FindParam(paramdefs.InsertSlotID(1, 0))
	committed, ok := player.CommittedValue(0, row)
	if !ok || committed != 9000 {
		t.Fatalf("committed value %g, %v; want 9000", committed, ok)
	}
	id := beginAutomation(t, s, "sweep.frequency", false)
	if _, err := io.CopyN(io.Discard, player, int64(liveSampleRate/8*8)); err != nil {
		t.Fatal(err)
	}
	value, _ := json.Marshal(map[string]any{"number": 1200.0})
	revision := studioRevision([]byte(source))
	if r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "value", Revision: revision, Name: id, Value: value}); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if got, ok := player.OverrideValue(0, row); !ok || got != 1200 {
		t.Fatalf("the movement was not heard: %g %v", got, ok)
	}
	if r := studioCall(t, s.routes(), "/api/automation/recording", studioEdit{Action: "discard", Revision: revision, Name: id}); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	for i := 0; i < 50; i++ {
		if _, err := io.CopyN(io.Discard, player, int64(liveSampleRate/8*8)); err != nil {
			t.Fatal(err)
		}
		if _, active := player.OverrideValue(0, row); !active {
			break
		}
	}
	if got, active := player.OverrideValue(0, row); active {
		t.Fatalf("the discarded take left an override of %g", got)
	}
	if after, _ := player.CommittedValue(0, row); after != committed {
		t.Fatalf("the committed value moved from %g to %g", committed, after)
	}
}

// Studio's strip for the second EQ of a chain shows each live setting with the
// EQ's own unit and range at the effect's name, live, and keeps the setting
// that cannot move (the filter type) in its place without a live address.
func TestStudioMixerShowsTheLiveSettingsOfASlotEffect(t *testing.T) {
	source := insertSlotHead + "scene main { bass = line }\nsong { main }\n"
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := buildStudioMixerView(path, []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range view.Effects {
		if effect.Name != "sweep" {
			continue
		}
		live := map[string]mixerField{}
		for _, field := range effect.Fields {
			live[strings.TrimPrefix(field.Path, "sweep.")] = field
		}
		for _, name := range []string{"frequency", "q", "gain"} {
			f, ok := live[name]
			if !ok || f.Address != "sweep."+name || !f.Descriptor.Live {
				t.Errorf("sweep.%s: %+v", name, f)
			}
		}
		if f := live["frequency"]; f.Descriptor.Unit != "Hz" || f.Descriptor.Min != 10 || f.Descriptor.Max != 19845 || f.Value != 18000.0 {
			t.Errorf("sweep.frequency shows %+v value %v", f.Descriptor, f.Value)
		}
		if f, ok := live["type"]; !ok || f.Address != "" {
			t.Errorf("sweep.type: %+v", f)
		}
		return
	}
	t.Fatal("no strip for the effect sweep")
}

// Studio's audio socket checks a slot value against the setting's real range,
// not the slot row's placeholder, and refuses 30 kHz on an EQ frequency before
// it reaches the engine, with the sentence that names setting, value and range.
func TestStudioAudioSocketRefusesASlotValueOutsideItsRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	audioScore := strings.Replace(studioScore, "track bass acid {}", "fx tone eq {}\nfx sweep eq { type = lowpass frequency = 9kHz }\ntrack bass acid { insert = tone -> sweep }", 1)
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
	if err := wsjson.Write(ctx, connection, map[string]any{"type": "param", "address": "sweep.frequency", "value": 30000}); err != nil {
		t.Fatal(err)
	}
	var result audioErrorMessage
	if err := wsjson.Read(ctx, connection, &result); err != nil {
		t.Fatal(err)
	}
	if want := "sweep.frequency = 30000Hz is outside 10Hz to 19845Hz"; result.Message != want {
		t.Fatalf("reply %q, want %q", result.Message, want)
	}
	row, _ := kernel.FindParam(paramdefs.InsertSlotID(1, 0))
	if _, ok := stream.OverrideValue(0, row); ok {
		t.Fatal("the refused value reached the player")
	}
	// A value inside the range is heard.
	if err := wsjson.Write(ctx, connection, map[string]any{"type": "param", "address": "sweep.frequency", "value": 3000}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if v, ok := stream.OverrideValue(0, row); ok && v == 3000 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a value inside the range was not heard")
}

// A knob's reset writes the value the effect plays when the setting is not
// written: 0.25 for the mix of an inserted delay or reverb, not the kind's 1.
func TestStudioMixerResetDefaultIsWhatTheEffectPlays(t *testing.T) {
	source := "cicada 2\ntempo 120\nfx echo delay {}\nfx hall reverb { mix = 0.6 }\nfx other delay {}\ntrack bass fm_bass { insert = echo -> other -> hall }\npattern line { c3 . }\nscene main { bass = line }\nsong { main }\n"
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := buildStudioMixerView(path, []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"echo": .25, "hall": .25}
	for _, effect := range view.Effects {
		expected, ok := want[effect.Name]
		if !ok {
			continue
		}
		for _, field := range effect.Fields {
			if field.Path == effect.Name+".mix" {
				if field.Descriptor.Default != expected || !field.Descriptor.Live {
					t.Errorf("%s.mix resets to %v (live %v), want %v", effect.Name, field.Descriptor.Default, field.Descriptor.Live, expected)
				}
				delete(want, effect.Name)
			}
		}
	}
	if len(want) != 0 {
		t.Errorf("no mix field for %v", want)
	}
}

// A preview-set for an insert setting sent between an edit and its activation
// names the effect the client addressed, or, without a name, the effect the
// score on disk holds at that stage. The playing score holds another, so the
// player refuses both with the same sentence; naming the playing effect works.
func TestStudioLivePreviewBetweenEditAndActivationIsRefused(t *testing.T) {
	isolateState(t)
	playing := "cicada 2\ntempo 120\nfx tone eq {}\nfx sweep eq { type = lowpass frequency = 9kHz }\ntrack bass acid { insert = tone -> sweep }\npattern riff acid steps=4 { 1 . 5 . }\nscene main { bass=riff }\nsong { main*4 }\n"
	edited := strings.Replace(strings.Replace(playing, "fx tone eq {}", "fx lo eq {}\nfx tone eq {}", 1), "insert = tone -> sweep", "insert = lo -> tone -> sweep", 1)
	path := studioTestPath(t, playing)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScore(path)
	if err != nil {
		t.Fatal(err)
	}
	player, err := liveplay.New(score, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	s.transport.stream = player
	t.Cleanup(func() { s.shutdown() })
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	row := paramdefs.InsertSlotID(1, 0) // stage 1 is sweep in the playing score and tone in the edit
	const want = "tone is not at that position in the playing score yet; the edit lands at the next bar"
	for name, message := range map[string]string{
		"with the effect named":                 fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"tone","value":300}`, row),
		"without it (read from the disk score)": fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"value":300}`, row),
	} {
		session := make(livePreviewSession)
		if err := s.handleLiveMessage([]byte(message), session); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	id, _ := kernel.FindParam(row)
	if _, active := player.OverrideValue(0, id); active {
		t.Fatal("a refused preview is active")
	}
	session := make(livePreviewSession)
	if err := s.handleLiveMessage([]byte(fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"sweep","value":300}`, row)), session); err != nil {
		t.Fatalf("naming the playing effect: %v", err)
	}
	session.close()
}

// Studio's own range check answers before any stream is asked: with no stream
// running, 30 kHz on an EQ frequency gets the range sentence, not the
// transport's.
func TestStudioAudioSocketRangeCheckPrecedesTheStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	audioScore := strings.Replace(studioScore, "track bass acid {}", "fx tone eq {}\nfx sweep eq { type = lowpass frequency = 9kHz }\ntrack bass acid { insert = tone -> sweep }", 1)
	if err := os.WriteFile(path, []byte(audioScore), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	s.transport.stream = nil
	err = s.applyAudioMessage(audioClientMessage{Type: "param", Address: "sweep.frequency", Value: json.RawMessage("30000")})
	if want := "sweep.frequency = 30000Hz is outside 10Hz to 19845Hz"; err == nil || err.Error() != want {
		t.Fatalf("%v, want %q", err, want)
	}
	err = s.applyAudioMessage(audioClientMessage{Type: "param", Address: "sweep.frequency", Value: json.RawMessage("3000")})
	if err == nil || !strings.Contains(err.Error(), "audio transport is not running") {
		t.Fatalf("a value inside the range with no stream: %v", err)
	}
}

// A preview-ended event is neither a failed restore nor a landed edit: Studio
// keeps the transport's pending state and landed bar, shows no error, and
// records one history line that names the score address and the reason; the
// text is the same one `cicada play` prints.
func TestStudioTransportReportsAnEndedPreviewWithoutLandingAnEdit(t *testing.T) {
	transport := &studioTransport{history: newStudioHistory([]byte("cicada 2\n")), pending: true, landed: 3}
	event := liveplay.Event{Kind: "preview-ended", Name: "sweep.frequency", Track: "pad", Detail: "moved"}
	transport.markLanded(event)
	if !transport.pending || transport.landed != 3 || transport.errText != "" {
		t.Fatalf("the event changed the transport: pending %v landed %d error %q", transport.pending, transport.landed, transport.errText)
	}
	history := transport.history.snapshot()
	if len(history) != 1 || history[0].Kind != "preview-ended" || history[0].Detail != "Preview of sweep.frequency on track pad ended: the edit moved sweep; its saved value is back" {
		t.Fatalf("history %+v", history)
	}
	for detail, want := range map[string]string{
		"replaced":  "the edit replaced sweep",
		"removed":   "the edit removed sweep",
		"older-row": "the edit made sweep the only one of its kind, so its older row answers for it",
		"changed":   "the edit changed what sweep accepts",
	} {
		event.Detail = detail
		if got := livePreviewEndedText(event); !strings.Contains(got, want) || strings.Contains(got, "insert.track") {
			t.Errorf("%s: %q", detail, got)
		}
	}
	// A failed restore stays an error.
	transport.markLanded(liveplay.Event{Kind: "preview-error", Name: "insert.track.s1.c0", Track: "pad"})
	if transport.errText == "" {
		t.Fatal("a failed restore is no longer an error")
	}
}

const compLaneBase = `cicada 2
tempo 120
seed 3
fx tone eq { type = peak frequency = 1kHz q = 1 gain = 6dB }
fx glue comp { threshold = -20dB ratio = 3 makeup = 2dB }
fx grit drive { gain = 6dB tone = 8kHz }
fx sweep eq { type = peak frequency = 3kHz gain = 0dB }
fx glue2 comp { threshold = -20dB ratio = 3 mix = 0 }
fx grit2 drive { gain = 6dB mix = 0 }
track pad poly_keys { octave = 4 insert = tone -> glue -> grit }
track other poly_keys { octave = 3 insert = sweep -> glue2 -> grit2 }
pattern hold { [1 3 5] - - - - - - - [6, 1 3] - - - - - - - }
scene main { pad = hold other = stop }
automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }
song { main*4 }
`

const compLaneSecondCompressor = `cicada 2
tempo 120
seed 3
fx tone eq { type = peak frequency = 1kHz q = 1 gain = 6dB }
fx glue comp { threshold = -20dB ratio = 3 makeup = 2dB }
fx grit drive { gain = 6dB tone = 8kHz }
fx sweep eq { type = peak frequency = 3kHz gain = 0dB }
fx glue2 comp { threshold = -20dB ratio = 3 mix = 0 }
fx grit2 drive { gain = 6dB mix = 0 }
track pad poly_keys { octave = 4 insert = tone -> glue -> glue2 -> grit }
track other poly_keys { octave = 3 insert = sweep -> glue2 -> grit2 }
pattern hold { [1 3 5] - - - - - - - [6, 1 3] - - - - - - - }
scene main { pad = hold other = stop }
automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }
song { main*4 }
`

// A compressor lane renders the same bytes when a second compressor (with mix
// 0, so it passes the signal) joins the track and the lane's control moves
// from the by-kind row to a slot: the same controls reach the same stage.
func TestCompressorLaneRendersAlikeThroughASlot(t *testing.T) {
	digest := func(source string) string {
		dir := t.TempDir()
		path := filepath.Join(dir, "main.cicada")
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := renderJSONMain("render", []string{path, "-o", filepath.Join(dir, "out.wav"), "--json"}, &stdout, &stderr); code != 0 {
			t.Fatalf("render exited %d: %s%s", code, stdout.String(), stderr.String())
		}
		data, err := os.ReadFile(filepath.Join(dir, "out.wav"))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(data))
	}
	for _, lane := range []string{"", "automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }"} {
		withLane := func(source string) string {
			return strings.Replace(source, "automate glue.threshold { @1.1.1 -10dB @3.1.1 -30dB smooth }", lane, 1)
		}
		if a, b := digest(withLane(compLaneBase)), digest(withLane(compLaneSecondCompressor)); a != b {
			t.Errorf("lane %q: one compressor renders %s, two render %s", lane, a[:12], b[:12])
		}
	}
}
