package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

func postCreateJSON(t *testing.T, handler http.Handler, method, path string, payload any, sourceRevision string) (int, map[string]any) {
	t.Helper()
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, bytes.NewReader(bodyBytes))
	req.Header.Set("Origin", "http://127.0.0.1")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sourceRevision != "" {
		req.Header.Set("X-Cicada-Source-Revision", sourceRevision)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s status=%d non-JSON response: %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

func TestStudioCreateStartersValidateAndRenderLoudness(t *testing.T) {
	dir := t.TempDir()
	for _, starter := range createStarters {
		starter := starter
		t.Run(starter.ID, func(t *testing.T) {
			scorePath := filepath.Join(dir, starter.ID+".cicada")
			if err := os.WriteFile(scorePath, []byte(starter.Source), 0o644); err != nil {
				t.Fatal(err)
			}
			inspection, err := inspectScore(scorePath)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range inspection.diagnostics {
				if d.Severity == "error" {
					t.Fatalf("starter %s diagnostic error: %+v", starter.ID, d)
				}
			}
			outWAV := filepath.Join(dir, starter.ID+".wav")
			opts := render.Options{SampleRate: 48000, Bits: 24, Bars: 2, TailSec: 1}
			target := renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -1, Tolerance: 0.5, Loudness: true}
			report, err := renderLoudnessFileReport(inspection.score, outWAV, opts, target, nil)
			if err != nil {
				t.Fatalf("starter %s render error: %v", starter.ID, err)
			}
			if report.Passes == 0 || math.Abs(report.AchievedLUFS-(-14)) > 0.6 || report.TruePeakDBTP > -0.9 {
				t.Fatalf("starter %s unexpected loudness report: %+v", starter.ID, report)
			}
		})
	}
}

func TestStudioCreateEndpointsAndUndo(t *testing.T) {
	dir := t.TempDir()
	initial := `cicada 2

title "Draft"
tempo 120
key a minor

track drums drums { level = -4dB }
track bass acid { octave = 2 cutoff = 700Hz level = -3dB }
track keys piano { octave = 4 level = -20dB }

pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern riff { 1 . . . 5, . . . }
pattern chords_a { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }

scene main { drums = beat bass = riff keys = chords_a }
song { main*2 }
`
	scorePath := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	if s.takes != nil {
		t.Cleanup(func() { _ = s.takes.Close() })
	}
	handler := s.routes()

	code, listResp := postCreateJSON(t, handler, http.MethodGet, "/api/create/starters", nil, "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/create/starters status=%d resp=%v", code, listResp)
	}
	startersList, _ := listResp["starters"].([]any)
	if len(startersList) != 6 {
		t.Fatalf("expected 6 starters, got %d", len(startersList))
	}

	readRev := func() (string, string) {
		c, st := postCreateJSON(t, handler, http.MethodGet, "/api/workspace", nil, "")
		if c != http.StatusOK {
			t.Fatalf("GET /api/workspace failed: %d", c)
		}
		rev, _ := st["revision"].(string)
		srcRev, _ := st["source_revision"].(string)
		return rev, srcRev
	}

	// 1. Test Fix My Mix on unbalanced score without master limiter.
	rev, _ := readRev()
	code, polishDry := postCreateJSON(t, handler, http.MethodPost, "/api/create/polish", map[string]any{
		"revision": rev,
		"dryRun":   true,
	}, "")
	if code != http.StatusOK || polishDry["dryRun"] != true {
		t.Fatalf("polish dryRun failed: status=%d resp=%v", code, polishDry)
	}
	code, polishResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/polish", map[string]any{
		"revision": rev,
	}, "")
	if code != http.StatusOK || polishResp["valid"] != true {
		t.Fatalf("polish apply failed: status=%d resp=%v", code, polishResp)
	}
	afterPolish, err := os.ReadFile(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	parsedPolish, _ := notation.Parse(afterPolish)
	if !hasMasterLimiter(parsedPolish) {
		t.Fatalf("expected Fix My Mix to add master limiter, got source:\n%s", string(afterPolish))
	}

	// Undo restores score without limiter.
	rev, _ = readRev()
	code, _ = postCreateJSON(t, handler, http.MethodPost, "/api/undo", map[string]any{"revision": rev}, "")
	if code != http.StatusOK {
		t.Fatalf("undo after polish failed: %d", code)
	}
	reverted, _ := os.ReadFile(scorePath)
	if string(reverted) != initial {
		t.Fatalf("undo did not restore initial score")
	}

	// 2. Test Shape Track Sound.
	rev, _ = readRev()
	code, shapeErr := postCreateJSON(t, handler, http.MethodPost, "/api/create/shape", map[string]any{
		"revision":  rev,
		"track":     "bass",
		"direction": "spicier",
	}, "")
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for unknown direction, got %d (%v)", code, shapeErr)
	}
	code, shapeDry := postCreateJSON(t, handler, http.MethodPost, "/api/create/shape", map[string]any{
		"revision":  rev,
		"track":     "bass",
		"direction": "brighter",
		"dryRun":    true,
	}, "")
	if code != http.StatusOK || shapeDry["dryRun"] != true {
		t.Fatalf("shape dryRun failed: %d %v", code, shapeDry)
	}
	code, shapeResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/shape", map[string]any{
		"revision":  rev,
		"track":     "bass",
		"direction": "brighter",
	}, "")
	if code != http.StatusOK || shapeResp["valid"] != true {
		t.Fatalf("shape brighter failed: %d %v", code, shapeResp)
	}

	// 3. Test Progression Builder.
	rev, srcRev := readRev()
	code, progResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/progression", map[string]any{
		"revision":        rev,
		"source_revision": srcRev,
		"pattern":         "chords_a",
		"preset":          "lift",
	}, srcRev)
	if code != http.StatusOK || progResp["valid"] != true {
		t.Fatalf("progression apply failed: %d %v", code, progResp)
	}

	// 4. Test Starter Vibe replacement + Undo.
	rev, _ = readRev()
	code, starterResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/starter", map[string]any{
		"revision": rev,
		"id":       "acid-warehouse",
	}, "")
	if code != http.StatusOK || starterResp["valid"] != true {
		t.Fatalf("starter apply failed: %d %v", code, starterResp)
	}
	afterStarter, _ := os.ReadFile(scorePath)
	if !strings.Contains(string(afterStarter), `title "Acid Warehouse"`) {
		t.Fatalf("expected Acid Warehouse starter source")
	}
	rev, _ = readRev()
	code, _ = postCreateJSON(t, handler, http.MethodPost, "/api/undo", map[string]any{"revision": rev}, "")
	if code != http.StatusOK {
		t.Fatalf("undo after starter failed: %d", code)
	}
}

func TestStudioCreatePromptEndpoint(t *testing.T) {
	dir := t.TempDir()
	initial := `cicada 2

title "Draft"
tempo 120
key a minor

track drums drums { level = -4dB }
track bass acid { octave = 2 cutoff = 700Hz level = -3dB }
track keys piano { octave = 4 level = -20dB }

pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern riff { 1 . . . 5, . . . }
pattern chords_a { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }

scene main { drums = beat bass = riff keys = chords_a }
song { main*2 }
`
	scorePath := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	if s.takes != nil {
		t.Cleanup(func() { _ = s.takes.Close() })
	}
	handler := s.routes()

	readRev := func() (string, string) {
		c, st := postCreateJSON(t, handler, http.MethodGet, "/api/workspace", nil, "")
		if c != http.StatusOK {
			t.Fatalf("GET /api/workspace failed: %d", c)
		}
		rev, _ := st["revision"].(string)
		srcRev, _ := st["source_revision"].(string)
		return rev, srcRev
	}

	// Empty & unrecognized prompts fail cleanly with HTTP 422 guidance.
	rev, srcRev := readRev()
	for _, badPrompt := range []string{"   ", "add kazoo solo in 7/8"} {
		code, resp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
			"revision": rev,
			"prompt":   badPrompt,
		}, srcRev)
		if code != http.StatusUnprocessableEntity {
			t.Fatalf("prompt %q status=%d, want 422 (%v)", badPrompt, code, resp)
		}
		errMsg, _ := resp["error"].(string)
		if !strings.Contains(errMsg, "make bass brighter") {
			t.Fatalf("expected helpful example hint for %q, got %q", badPrompt, errMsg)
		}
	}

	// 1. Mix polish prompt + single-step Undo restores initial score.
	code, polishResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
		"revision": rev,
		"prompt":   "fix my mix",
	}, srcRev)
	if code != http.StatusOK || polishResp["valid"] != true || polishResp["action"] != "polish" {
		t.Fatalf("polish prompt failed: status=%d resp=%v", code, polishResp)
	}
	afterPolish, _ := os.ReadFile(scorePath)
	if parsed, _ := notation.Parse(afterPolish); !hasMasterLimiter(parsed) {
		t.Fatalf("expected polish prompt to add master limiter")
	}
	rev, _ = readRev()
	code, _ = postCreateJSON(t, handler, http.MethodPost, "/api/undo", map[string]any{"revision": rev}, "")
	if code != http.StatusOK {
		t.Fatalf("undo after prompt polish failed: %d", code)
	}
	if reverted, _ := os.ReadFile(scorePath); string(reverted) != initial {
		t.Fatalf("undo did not restore initial score after prompt edit")
	}

	// 2. Track shaping prompts resolve track + direction synonyms.
	rev, _ = readRev()
	code, warmResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
		"revision": rev,
		"prompt":   "make bass warmer",
	}, "")
	if code != http.StatusOK || warmResp["valid"] != true || warmResp["action"] != "shape" || warmResp["track"] != "bass" || warmResp["direction"] != "darker" {
		t.Fatalf("warm bass prompt failed: status=%d resp=%v", code, warmResp)
	}

	rev, _ = readRev()
	code, loudResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
		"revision": rev,
		"prompt":   "make keys louder",
	}, "")
	if code != http.StatusOK || loudResp["valid"] != true || loudResp["action"] != "shape" || loudResp["track"] != "keys" || loudResp["direction"] != "louder" {
		t.Fatalf("loud keys prompt failed: status=%d resp=%v", code, loudResp)
	}

	// 3. Chord progression prompt.
	rev, srcRev = readRev()
	code, chordResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
		"revision":        rev,
		"source_revision": srcRev,
		"pattern":         "chords_a",
		"prompt":          "dreamy chords",
	}, srcRev)
	if code != http.StatusOK || chordResp["valid"] != true || chordResp["action"] != "progression" || chordResp["preset"] != "dreamy" {
		t.Fatalf("dreamy chords prompt failed: status=%d resp=%v", code, chordResp)
	}

	// 4. Starter vibe prompt.
	rev, _ = readRev()
	code, starterResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
		"revision": rev,
		"prompt":   "load lo-fi vibe",
	}, "")
	if code != http.StatusOK || starterResp["valid"] != true || starterResp["action"] != "starter" {
		t.Fatalf("lo-fi vibe prompt failed: status=%d resp=%v", code, starterResp)
	}
	if afterStarter, _ := os.ReadFile(scorePath); !strings.Contains(string(afterStarter), `title "Midnight Lo-Fi"`) {
		t.Fatalf("expected Midnight Lo-Fi starter source")
	}
}
