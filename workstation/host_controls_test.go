package main

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	gosxserver "m31labs.dev/gosx/server"
)

// TestHostControls carries the UI assertions that used to live as page-markup
// and script-presence checks in cmd/cicada's studio_*_test.go files. Each
// subtest renders the GoSX control and asserts the values it posts, the state
// it shows, or the refusal it displays, never merely that a page answered.
func TestHostControls(t *testing.T) {
	t.Run("grid chord pitches and step modifiers", func(t *testing.T) {
		source := "cicada 2\ntempo 120\nkey d minor\n" +
			"instrument piano { voice poly { out = sine(pitch) * env(gate, 300ms) * 0.1 } }\n" +
			"track keys piano {}\n" +
			"pattern harmony notes gate=75 { [d4 f4 a4]^?70 - . c4 }\n" +
			"pattern pulse { 1^~*3?50 . 5 . }\n" +
			"track bass acid {}\n" +
			"scene verse { keys=harmony bass=pulse }\nsong { verse }\n"
		p := hostControlsProject(t, source)
		s := &studioApp{}
		v := workspace{Project: p, Source: source, Revision: "r1", SourceRevision: "s1", Valid: true}

		chord := gosx.RenderHTML(s.patterns(hostControlsContext("/?panel=patterns&pattern=harmony&step=1"), v, "token"))
		for _, pitch := range []string{"62", "65", "69"} {
			if !strings.Contains(chord, `name="pitch" value="`+pitch+`"`) {
				t.Errorf("chord grid missing pitch action %s", pitch)
			}
		}
		for _, cell := range []string{
			`aria-label="harmony step 1 D4" aria-pressed="true"`,
			`aria-label="harmony step 1 F4" aria-pressed="true"`,
			`aria-label="harmony step 1 A4" aria-pressed="true"`,
		} {
			if !strings.Contains(chord, cell) {
				t.Errorf("chord grid cell not active: %s", cell)
			}
		}
		// The step inspector shows the authored first pitch and dynamics as
		// the values its form would post: D4, chance 70, accent on, slide off.
		for _, want := range []string{
			`name="pitch" value="62"`,
			`name="ratchet" value="1"`,
			`name="chance" value="70"`,
		} {
			if !strings.Contains(chord, want) {
				t.Errorf("step inspector missing %s", want)
			}
		}
		if !hostControlsChecked(chord, "accent") || hostControlsChecked(chord, "slide") {
			t.Error("chord step should show accent checked and slide unchecked")
		}
		if !strings.Contains(chord, `name="gate" value="75"`) {
			t.Error("pattern timing does not show the authored gate 75")
		}

		pulse := gosx.RenderHTML(s.patterns(hostControlsContext("/?panel=patterns&pattern=pulse&step=1"), v, "token"))
		for _, want := range []string{
			`name="ratchet" value="3"`,
			`name="chance" value="50"`,
		} {
			if !strings.Contains(pulse, want) {
				t.Errorf("modifier step missing %s", want)
			}
		}
		if !hostControlsChecked(pulse, "accent") || !hostControlsChecked(pulse, "slide") {
			t.Error("accent+slide step should show both boxes checked")
		}
	})

	t.Run("song navigation play-from and block controls", func(t *testing.T) {
		source := "cicada 2\ntitle \"Song lane\"\ntrack bass acid {}\npattern pulse { 1 . 5 . }\n" +
			"scene dusk { bass=pulse }\nscene chorus { bass=pulse }\n" +
			"song {\n  dusk*2\n  chorus\n  dusk*3\n}\n"
		p := hostControlsProject(t, source)
		s := &studioApp{}
		v := workspace{Project: p, Source: source, Revision: "r1", SourceRevision: "s1", Valid: true}
		page := gosx.RenderHTML(s.arrangement(hostControlsContext("/?panel=session"), v, "token", ""))
		for _, want := range []string{
			"dusk · bars 1–2", "chorus · bars 3–3", "dusk · bars 4–6",
			`aria-label="Edit dusk · bars 1–2"`, `data-song-index="0"`,
			`data-song-index="1"`, `data-song-index="2"`,
			`name="bars" value="2"`, `name="bars" value="1"`, `name="bars" value="3"`,
			`name="index" value="0"`, `name="index" value="1"`, `name="index" value="2"`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("song lane missing %s", want)
			}
		}
		if got := strings.Count(page, `value="playFrom"`); got != 3 {
			t.Errorf("expected one play-from control per block, got %d", got)
		}
		for _, entry := range []string{`name="entry" value="0"`, `name="entry" value="1"`, `name="entry" value="2"`} {
			if !strings.Contains(page, entry) {
				t.Errorf("play-from control missing %s", entry)
			}
		}
	})

	t.Run("take grid step duration", func(t *testing.T) {
		source := "cicada 2\ntrack bass acid {}\ntrack drums drums {}\n" +
			"pattern pulse acid steps=4 { step = 1/8t 1 . 5 . }\n" +
			"pattern beat drums steps=4 { bd: x... sd: .... }\n" +
			"scene main { bass=pulse drums=beat }\nsong { main }\n"
		p := hostControlsProject(t, source)
		bysID := map[string]project.Pattern{}
		for _, pattern := range p.Patterns {
			bysID[pattern.ID] = pattern
		}
		triplet := gosx.RenderHTML(patternGridTiming(p.MeterMap(), bysID["pulse"]))
		if !strings.Contains(triplet, `data-pattern-grid="pulse"`) || !strings.Contains(triplet, `data-pattern-step-ticks="320"`) {
			t.Errorf("triplet step duration not shown as 320 ticks: %s", triplet)
		}
		drums := gosx.RenderHTML(patternGridTiming(p.MeterMap(), bysID["beat"]))
		if !strings.Contains(drums, `data-pattern-step-ticks="240"`) {
			t.Errorf("default drum step duration not shown as 240 ticks: %s", drums)
		}
	})

	t.Run("history edits events and revert", func(t *testing.T) {
		app := hostControlsApp(t, map[string]any{
			"/api/history": map[string]any{
				"edits": []map[string]any{
					{"id": 1, "label": "Source saved", "diff": "-title \"Studio\"\n+title \"Night Studio\""},
					{"id": 2, "label": "Grid · pulse step 1 toggled", "diff": "-{ 1 . 5 . }\n+{ . . 5 . }"},
				},
				"events": []map[string]any{
					{"bar": 9, "step": 1, "detail": "Song advanced to outro at bar 9"},
				},
			},
		})
		v := workspace{Revision: "r1", SourceRevision: "s1"}
		page := gosx.RenderHTML(app.history(hostControlsContext("/?panel=history"), v, "token"))
		for _, want := range []string{
			"Grid · pulse step 1 toggled", "{ . . 5 . }", "Source saved",
			"Restore this revision", "Song advanced to outro at bar 9",
		} {
			if !strings.Contains(page, want) {
				t.Errorf("history panel missing %s", want)
			}
		}
		if got := strings.Count(page, "Restore this revision"); got != 2 {
			t.Errorf("expected one revert control per edit, got %d", got)
		}
		// Newest edit first, each reverting its own id; the transport event
		// is listed as an event, never as an edit with a revert control.
		if strings.Index(page, `name="id" value="2"`) > strings.Index(page, `name="id" value="1"`) {
			t.Error("history edits are not newest first by id")
		}
		eventAt := strings.Index(page, "Song advanced to outro at bar 9")
		if revertAt := strings.LastIndex(page, "Restore this revision"); revertAt > eventAt {
			t.Error("transport event gained a revert control")
		}
	})

	t.Run("mixer master and refusal", func(t *testing.T) {
		page := mixerPageHTML(t, 2)
		master := mixerStripHTML(t, page, "master:master")
		for _, want := range []string{
			`data-meter="master"`,
			`name="path" value="master.level"`,
			`data-loudness="integrated"`, `data-loudness="momentary"`,
		} {
			if !strings.Contains(master, want) {
				t.Errorf("master strip missing %s", want)
			}
		}
		if got := strings.Count(master, `data-meter="master"`); got != 1 {
			t.Errorf("master meter should appear once, got %d", got)
		}
		// A field the service does not support is a named refusal, not a
		// dead control carrying a value it would refuse.
		s := &studioApp{}
		refusal := gosx.RenderHTML(s.mixerField(workspace{Edition: 2}, "token", "Pan", mixerField{
			Path: "music.pan", Supported: false,
			Reason: "CICADA-UNSUPPORTED: bus music pan is not implemented",
		}))
		for _, want := range []string{"Not available", "Bus music pan is not implemented", `data-reason="CICADA-UNSUPPORTED: bus music pan is not implemented"`} {
			if !strings.Contains(refusal, want) {
				t.Errorf("unsupported field missing refusal %s: %s", want, refusal)
			}
		}
		if strings.Contains(refusal, `name="value"`) {
			t.Errorf("unsupported field still posts a value: %s", refusal)
		}
	})

	t.Run("transcription and recorded instrument forms", func(t *testing.T) {
		app := hostControlsApp(t, map[string]any{
			"/api/takes":            map[string]any{},
			"/api/instrument-state": map[string]any{},
		})
		v := workspace{Revision: "r1", SourceRevision: "s1"}
		form := gosx.RenderHTML(app.transcription(hostControlsContext("/?panel=takes"), v, "token"))
		for _, want := range []string{
			`action="/__actions/transcribe"`,
			`name="takeId"`, `name="wav"`, `name="tempo"`, `name="key"`, `name="meter"`,
			`name="grid"`, `<option value="16" selected>1/16</option>`,
			`<option value="auto" selected>Auto</option>`,
		} {
			if !strings.Contains(form, want) {
				t.Errorf("transcription form missing %s", want)
			}
		}
		recorded := gosx.RenderHTML(app.recorded(hostControlsContext("/?panel=instruments"), v, "token"))
		for _, want := range []string{
			`action="/__actions/instrument-capture"`,
			`name="action" value="start"`, "Record microphone",
			`name="newName" value="recorded"`,
			`action="/__instrument/import"`, `name="wav"`,
		} {
			if !strings.Contains(recorded, want) {
				t.Errorf("recorded instrument form missing %s", want)
			}
		}
		// While recording, the same control offers to stop and review.
		recording := hostControlsApp(t, map[string]any{
			"/api/instrument-state": recordedState{Recording: true},
		})
		stopped := gosx.RenderHTML(recording.recorded(hostControlsContext("/?panel=instruments"), v, "token"))
		for _, want := range []string{`name="action" value="stop"`, "Stop and review hits"} {
			if !strings.Contains(stopped, want) {
				t.Errorf("recording state missing %s", want)
			}
		}
	})

	t.Run("launches scenes slots and stops", func(t *testing.T) {
		source := "cicada 2\ntrack bass acid {}\ntrack drums drums {}\n" +
			"pattern pulse { 1 . 5 . }\npattern beat drums { bd: x... }\n" +
			"scene verse { bass=pulse drums=beat }\nscene chorus { bass=keep drums=off }\n" +
			"song { verse }\n"
		p := hostControlsProject(t, source)
		s := &studioApp{}
		v := workspace{Project: p, Revision: "r1", SourceRevision: "s1"}
		page := html.UnescapeString(gosx.RenderHTML(s.liveLaunch(v, "token", false)))
		for _, want := range []string{
			`aria-label="Live launch matrix"`,
			`data-live-scene="1"`, `data-live-scene="2"`,
			`{"action":"launch","scene":"verse"}`,
			`{"action":"launch","scene":"chorus"}`,
			`{"action":"slot","track":"bass","pattern":"pulse"}`,
			`{"action":"trackStop","track":"drums"}`,
			"Stop bass", "Stop drums",
			`name="quantize"`, `<option value="-1">Score default</option>`,
			`<option value="2">Next bar</option>`, `<option value="8">4 bars</option>`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("launch matrix missing %s", want)
			}
		}
		// chorus keeps bass playing: no slot command launches bass there.
		if strings.Contains(page, `{"action":"slot","track":"bass","pattern":"keep"}`) {
			t.Error("keep binding became a launch command")
		}
	})
}

func hostControlsProject(t *testing.T, source string) *project.Project {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(source))
	if score == nil || hostControlsHasErrors(diagnostics) {
		t.Fatalf("fixture parse: %v\n%s", diagnostics, source)
	}
	p, more := project.FromScore(score)
	if p == nil || hostControlsHasErrors(more) {
		t.Fatalf("fixture compile: %v\n%s", more, source)
	}
	return p
}

func hostControlsHasErrors(diagnostics []notation.Diagnostic) bool {
	for _, d := range diagnostics {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// hostControlsChecked reports whether the named checkbox input renders
// checked. GoSX renders a true boolean attribute bare and omits a false one.
func hostControlsChecked(rendered, name string) bool {
	i := strings.Index(rendered, `name="`+name+`"`)
	if i < 0 {
		return false
	}
	end := strings.Index(rendered[i:], ">")
	return end >= 0 && strings.Contains(rendered[i:i+end], "checked")
}

func hostControlsContext(target string) *gosxserver.Context {
	return &gosxserver.Context{Request: httptest.NewRequest(http.MethodGet, target, nil)}
}

// hostControlsApp is a studioApp whose backend answers each path with the
// given JSON value, for panels that read their state from the core.
func hostControlsApp(t *testing.T, payloads map[string]any) *studioApp {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, ok := payloads[r.URL.Path]
		if !ok {
			http.Error(w, "unexpected backend path "+r.URL.Path, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	backend, err := newBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &studioApp{backend: backend}
}
