package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/audioencoding"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
)

// busSweepScore has one track, "t", routed through the group bus "premaster",
// whose only insert is a high-pass "cut". %s is the track line, %s the high-pass
// frequency and %s the lanes.
const busSweepScore = `cicada 2
tempo 120
seed 5
fx cut eq { type = highpass frequency = %s q = 0.7 }
bus premaster { insert = cut }
%s
pattern low notes { 1 . . . 1 . . . }
pattern kick drums { bd: x . . . x . . . x . . . x . . . }
scene main { t = %s }
%s
song { main*2 }
`

// bandEnergy is the energy of the samples between lo and hi Hz, summed over
// 4096-sample Hann frames.
func bandEnergy(samples []float32, rate, lo, hi float64) float64 {
	const n = 4096
	window := make([]float64, n)
	for i := range window {
		window[i] = .5 - .5*math.Cos(2*math.Pi*float64(i)/n)
	}
	var total float64
	for start := 0; start+n <= len(samples); start += n / 2 {
		re, im := make([]float64, n), make([]float64, n)
		for i := 0; i < n; i++ {
			re[i] = float64(samples[start+i]) * window[i]
		}
		fftInPlace(re, im)
		for k := 1; k < n/2; k++ {
			if f := float64(k) * rate / n; f >= lo && f < hi {
				total += re[k]*re[k] + im[k]*im[k]
			}
		}
	}
	return total
}

// A high-pass at 400 Hz on the bus that every track plays through, set by a
// lane on the bus effect, takes the energy of each track under 100 Hz down by at
// least 20 dB (a second-order high-pass gives 24 dB at a quarter of its
// cutoff), and the lane renders the same as the same high-pass written in the
// effect.
func TestBusSweepReachesEveryTrack(t *testing.T) {
	for _, tc := range []struct{ name, track, pattern string }{
		{"bass", "track t fm_bass { out = premaster }", "low"},
		{"chords", "track t poly_keys { octave = 2 out = premaster }", "low"},
		{"kit", "track t drums { out = premaster }", "kick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			render := func(frequency, lane string) []float32 {
				return renderSweep(t, fmt.Sprintf(busSweepScore, frequency, tc.track, tc.pattern, lane))
			}
			open := render("30Hz", "")
			lane := render("30Hz", "automate cut.frequency { @1.1.1 400Hz }")
			static := render("400Hz", "")
			if bandEnergy(open, 48_000, 20, 100) == 0 {
				t.Fatal("the track has no energy under 100 Hz, so the test proves nothing")
			}
			drop := 10 * math.Log10(bandEnergy(lane, 48_000, 20, 100)/bandEnergy(open, 48_000, 20, 100))
			t.Logf("%s: energy under 100 Hz falls %.1f dB through the bus lane", tc.name, -drop)
			if drop > -20 {
				t.Errorf("the lane on the bus takes the low band down only %.1f dB, want at least 20", -drop)
			}
			var diff, ref float64
			for i := range lane {
				d := float64(lane[i] - static[i])
				diff += d * d
				ref += float64(static[i]) * float64(static[i])
			}
			if got := math.Sqrt(diff / ref); got > .003 {
				t.Errorf("the lane differs from the written high-pass by %.5f of its RMS, want at most .003", got)
			}
		})
	}
}

// A preview of any live control of the second effect of a kind on a group bus,
// ended by preview-end without a commit or by closing the socket, leaves the
// output equal to a player that never previewed: one case for every control of
// every kind and both ways out.
func TestPreviewBusInsertSlotLifecycle(t *testing.T) {
	cases := 0
	for _, kind := range paramdefs.InsertKinds() {
		for index, control := range kind.Controls {
			for _, exit := range []string{"cancel", "socket-teardown"} {
				kind, index, control, exit := kind, index, control, exit
				t.Run(fmt.Sprintf("%s.%s/%s", kind.Kind, control.Name, exit), func(t *testing.T) {
					t.Parallel()
					authored := control.Min + .3*(control.Max-control.Min)
					gesture := control.Min + .8*(control.Max-control.Min)
					descriptor := paramdefs.Descriptor{Unit: control.Unit}
					source := fmt.Sprintf("cicada 2\ntempo 120\nseed 17\nfx first %[1]s {}\nfx second %[1]s { %[2]s=%[3]s }\nbus mix { insert = first -> second }\ntrack bass acid { out = mix }\npattern beat notes { step=1/64 gate=25%% c4 . }\nscene main { bass=beat }\nsong { main }\n",
						kind.Kind, control.Name, authoredPreviewRestoreValue(descriptor, authored))
					score := compiledPreviewRestoreScore(t, source)
					baseline := compiledPreviewRestoreScore(t, source)
					p, err := liveplay.New(score, 48_000)
					if err != nil {
						t.Fatal(err)
					}
					defer p.Close()
					row := paramdefs.InsertBusSlotID(1, index)
					id, ok := kernel.FindParam(row)
					if !ok {
						t.Fatalf("no kernel row %s", row)
					}
					committed, ok := p.CommittedValue(0, id)
					if !ok {
						t.Fatalf("the compiled score has no committed value for %s", row)
					}
					s := &studio{transport: &studioTransport{stream: p}}
					session := make(livePreviewSession)
					message := fmt.Sprintf(`{"type":"preview-set","entity":"bus:mix","param":%q,"effect":"second","value":%g}`, row, gesture)
					if err := s.handleLiveMessage([]byte(message), session); err != nil {
						t.Fatal(err)
					}
					renderStudioPreview(t, p, 256)
					if value, active := p.OverrideValue(0, id); !active || value != float32(gesture) {
						t.Fatalf("the preview is not active: %g %v", value, active)
					}
					if exit == "cancel" {
						message = fmt.Sprintf(`{"type":"preview-end","entity":"bus:mix","param":%q,"commit":false}`, row)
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

const busHead = `cicada 2
tempo 120
fx cut eq { type = highpass frequency = 30Hz q = 0.7 }
bus premaster { insert = cut }
track bass fm_bass { out = premaster }
pattern line { c3 . }
`

// The browser profile refuses a live bus insert control by name, besides the
// group bus itself: check lists the lane, the scene setting and the macro as a
// live insert control, and the bus refusal fires on the same score.
func TestBrowserProfileRefusesBusInsertSlots(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"lane", busHead + "scene main { bass = line }\nautomate cut.frequency {\n  @1.1.1 30Hz\n  @2.1.1 400Hz\n}\nsong { main*2 }\n", "an automate lane moves cut.frequency, a live insert control, which portable images do not have"},
		{"scene", busHead + "scene main { bass = line }\nscene dark { bass = line cut.q = 3 }\nsong { main dark }\n", "scene dark sets cut.q, a live insert control, which portable images do not have"},
		{"macro", busHead + "scene main { bass = line }\nsong { main }\nlive { macro low -> cut.frequency 30Hz..800Hz }\n", "macro low moves cut.frequency, a live insert control, which portable images do not have"},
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
				t.Fatal("--profile browser accepted a live bus insert control")
			}
			got := stderr.String() + out.String()
			for _, want := range []string{"browser profile: " + tc.want, "bus premaster is a custom group bus, which portable images do not support"} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

// Studio's strip for an effect on a group bus shows each live setting at the
// effect's name with the setting's own unit and range, live, and the filter
// type without a live address; the knob's reset writes the played default.
func TestStudioMixerShowsTheLiveSettingsOfABusEffect(t *testing.T) {
	source := busHead + "scene main { bass = line }\nsong { main }\n"
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := buildStudioMixerView(path, []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range view.Effects {
		if effect.Name != "cut" {
			continue
		}
		live := map[string]mixerField{}
		for _, field := range effect.Fields {
			live[strings.TrimPrefix(field.Path, "cut.")] = field
		}
		for _, name := range []string{"frequency", "q", "gain"} {
			f, ok := live[name]
			if !ok || f.Address != "cut."+name || !f.Descriptor.Live || f.Descriptor.Scope != "bus" {
				t.Errorf("cut.%s: %+v", name, f)
			}
		}
		if f := live["frequency"]; f.Descriptor.Unit != "Hz" || f.Descriptor.Min != 10 || f.Descriptor.Max != 19845 || f.Value != 30.0 {
			t.Errorf("cut.frequency shows %+v value %v", f.Descriptor, f.Value)
		}
		if f, ok := live["type"]; !ok || f.Address != "" {
			t.Errorf("cut.type: %+v", f)
		}
		return
	}
	t.Fatal("no strip for the effect cut")
}

// A preview of a bus insert setting through Studio's audio socket is checked
// against the setting's real range before any stream is asked.
func TestStudioAudioSocketChecksABusSlotRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	source := strings.Replace(studioScore, "track bass acid {}", "fx cut eq { type = highpass frequency = 30Hz }\nbus mix { insert = cut }\ntrack bass acid { out = mix }", 1)
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	s.transport.stream = nil
	err = s.applyAudioMessage(audioClientMessage{Type: "param", Address: "cut.frequency", Value: json.RawMessage("30000")})
	if want := "cut.frequency = 30000Hz is outside 10Hz to 19845Hz"; err == nil || err.Error() != want {
		t.Fatalf("%v, want %q", err, want)
	}
	err = s.applyAudioMessage(audioClientMessage{Type: "param", Address: "cut.frequency", Value: json.RawMessage("300")})
	if err == nil || !strings.Contains(err.Error(), "audio transport is not running") {
		t.Fatalf("a value inside the range with no stream: %v", err)
	}
}

// A lane, a scene setting and a macro on a setting of an effect inserted on the
// master get one sentence, with one code and at the setting's position, for an
// EQ, a compressor and a clipper. It names the way out that is true (a group
// bus that carries the mix); under the browser profile, which refuses a group
// bus, it says the profile has no live master effects.
func TestMasterEffectSettingsGetOneRefusal(t *testing.T) {
	head := "cicada 2\ntempo 120\nfx fx1 %s {}\ntrack bass fm_bass {}\npattern line { c3 . }\nmaster { insert = fx1 }\n"
	for _, tc := range []struct{ kind, setting, value string }{
		{"eq", "frequency", "300Hz"}, {"comp", "threshold", "-12dB"}, {"clipper", "ceiling", "-3dB"},
	} {
		path := "fx1." + tc.setting
		for _, route := range []struct{ name, tail string }{
			{"lane", "scene main { bass = line }\nautomate " + path + " {\n  @1.1.1 " + tc.value + "\n  @2.1.1 " + tc.value + "\n}\nsong { main*2 }\n"},
			{"scene setting", "scene main { bass = line }\nscene b { bass = line " + path + " = " + tc.value + " }\nsong { main b }\n"},
			{"macro", "scene main { bass = line }\nsong { main }\nlive { macro m -> " + path + " " + tc.value + ".." + tc.value + " }\n"},
		} {
			t.Run(tc.kind+"/"+route.name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "main.cicada")
				if err := os.WriteFile(file, []byte(fmt.Sprintf(head, tc.kind)+route.tail), 0o600); err != nil {
					t.Fatal(err)
				}
				const base = "effect fx1 is inserted on the master, whose effects have no live controls; "
				for _, profile := range []struct {
					args []string
					want string
				}{
					{[]string{file}, base + "to move it while the song plays, put the effect on a group bus that carries the mix (the manual's \"Move an effect over the whole mix\")"},
					{[]string{"--profile", "browser", file}, base + "the browser profile has no live master effects"},
				} {
					var out, stderr bytes.Buffer
					if err := checkCommand(profile.args, &out, &stderr); err == nil {
						t.Fatalf("%v accepted a live control on a master effect", profile.args)
					}
					got := stderr.String()
					if lines := strings.Count(got, "CICADA-"); lines != 1 || !strings.Contains(got, "error CICADA-UNSUPPORTED: "+profile.want+"\n") {
						t.Fatalf("%v:\n%s\nwant one CICADA-UNSUPPORTED error with %q", profile.args, got, profile.want)
					}
					if profile.args[0] == "--profile" && strings.Contains(got, "group bus") {
						t.Fatalf("the browser profile sends the user to a group bus:\n%s", got)
					}
					if !strings.Contains(got, path) {
						t.Fatalf("the diagnostic is not at the setting %s:\n%s", path, got)
					}
				}
			})
		}
	}
}

// An effect on a group bus reaches what plays through the bus and nothing
// else: a track's send to a reverb return does not pass through the bus, so
// the return's stem is unchanged by a lane on the bus's EQ (the manual says
// so). A send to an aux bus that itself feeds the same bus is swept with it.
func TestBusSweepLeavesSendReturnsAlone(t *testing.T) {
	const head = `cicada 2
tempo 124
seed 21
fx room reverb { decay = 2s mix = 1 }
fx cut eq { type = highpass frequency = 30Hz q = 0.7 }
%s
bus premaster { insert = cut }
track bass fm_bass { out = premaster %s }
pattern low { c2 - - - c2 - - - c2 - - - c2 - - - }
scene main { bass = low }
%s
song { main*2 }
`
	stem := func(t *testing.T, source, name string) []float32 {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "main.cicada")
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := renderJSONMain("stems", []string{path, "-o", filepath.Join(dir, "st"), "--json"}, &stdout, &stderr); code != 0 {
			t.Fatalf("stems exited %d: %s%s", code, stdout.String(), stderr.String())
		}
		data, err := os.ReadFile(filepath.Join(dir, "st", name+".wav"))
		if err != nil {
			t.Fatal(err)
		}
		channels, _, err := audioencoding.DecodeWAV(data)
		if err != nil {
			t.Fatal(err)
		}
		return channels[0]
	}
	lane := "automate cut.frequency { @1.1.1 400Hz }"
	for _, tc := range []struct {
		name, aux, send, stem string
		falls                 bool
	}{
		{"the bus stem", "", "send room = -6dB", "bus-premaster", true},
		{"the reverb return", "", "send room = -6dB", "return-b", false},
		{"the master with an aux bus feeding the bus", "bus aux { insert = room out = premaster }", "send aux = -6dB", "master", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			with := bandEnergy(stem(t, fmt.Sprintf(head, tc.aux, tc.send, lane), tc.stem), 48_000, 20, 100)
			without := bandEnergy(stem(t, fmt.Sprintf(head, tc.aux, tc.send, ""), tc.stem), 48_000, 20, 100)
			if without == 0 {
				t.Fatal("the stem has no energy under 100 Hz, so the test proves nothing")
			}
			change := 10 * math.Log10(with/without)
			t.Logf("%s: energy under 100 Hz changes %.1f dB with the lane", tc.name, change)
			if tc.falls && change > -20 || !tc.falls && math.Abs(change) > .1 {
				t.Errorf("energy under 100 Hz changes %.1f dB (falls %v)", change, tc.falls)
			}
		})
	}
}
