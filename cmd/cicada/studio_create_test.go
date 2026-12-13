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

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/controls"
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
	if method == http.MethodPost && payload != nil {
		bodyBytes = []byte(studioFillRawBody(t, handler, path, string(bodyBytes)))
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
	if len(createStarters) != 10 {
		t.Fatalf("expected 10 curated starters, got %d", len(createStarters))
	}
	ukg, ok := findCreateStarter("ukg")
	if !ok || ukg.Title != "Classic UK Garage" || ukg.BPM != 132 || ukg.Key != "G minor" {
		t.Fatalf("unexpected ukg starter metadata: ok=%v meta=%+v", ok, ukg.createStarterMeta)
	}
	starterTargets := map[string]string{
		"midnight-lofi":     "lofi",
		"acid-warehouse":    "techno",
		"dreamy-synthpop":   "synthpop",
		"warm-acoustic":     "acoustic",
		"funk-groove":       "house",
		"cinematic-ambient": "ambient",
		"ukg":               "ukg",
		"liquid-jungle":     "jungle",
		"velvet-neosoul":    "neosoul",
		"midnight-trap":     "trap",
	}

	dir := t.TempDir()
	t.Chdir(dir)
	for _, starter := range createStarters {
		starter := starter
		t.Run(starter.ID, func(t *testing.T) {
			targetGenre, ok := starterTargets[starter.ID]
			if !ok {
				t.Fatalf("starter %s missing genre target mapping", starter.ID)
			}

			// Verify Studio starter source directly and via `cicada new --template`.
			scorePath := filepath.Join(dir, starter.ID+".cicada")
			if err := os.WriteFile(scorePath, []byte(starter.Source), 0o644); err != nil {
				t.Fatal(err)
			}
			projName := "proj-" + starter.ID
			if _, err := newProjectFilesWithTemplate(projName, starter.ID, os.WriteFile); err != nil {
				t.Fatalf("newProjectFilesWithTemplate(%s) failed: %v", starter.ID, err)
			}
			tmplPath := filepath.Join(dir, projName, "main.cicada")

			for _, p := range []string{scorePath, tmplPath} {
				var checkOut, checkErr bytes.Buffer
				if err := checkPathsProfile([]string{p}, profileDesktop, &checkOut, &checkErr); err != nil {
					t.Fatalf("starter %s (%s) desktop check failed: %v\nout:\n%s\nerr:\n%s", starter.ID, p, err, checkOut.String(), checkErr.String())
				}
				inspection, err := inspectScore(p)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range inspection.diagnostics {
					t.Fatalf("starter %s (%s) unexpected diagnostic (%s): %+v", starter.ID, p, d.Severity, d)
				}
				doc1, err := notation.ParseDocument(inspection.source)
				if err != nil {
					t.Fatalf("starter %s (%s) ParseDocument failed: %v", starter.ID, p, err)
				}
				fmt1, err := notation.Format(doc1)
				if err != nil {
					t.Fatalf("starter %s (%s) Format 1 failed: %v", starter.ID, p, err)
				}
				doc2, err := notation.ParseDocument(fmt1)
				if err != nil {
					t.Fatalf("starter %s (%s) ParseDocument(fmt1) failed: %v", starter.ID, p, err)
				}
				fmt2, err := notation.Format(doc2)
				if err != nil {
					t.Fatalf("starter %s (%s) Format 2 failed: %v", starter.ID, p, err)
				}
				if !bytes.Equal(fmt1, fmt2) {
					t.Fatalf("starter %s (%s) notation.Format is not idempotent", starter.ID, p)
				}
			}

			inspection, err := inspectScore(scorePath)
			if err != nil {
				t.Fatal(err)
			}
			if !hasMasterLimiter(inspection.score) || !hasMasterEffectKind(inspection.score, "drive") || !hasMasterEffectKind(inspection.score, "comp") {
				t.Fatalf("starter %s missing full master chain (drive -> comp -> limiter)", starter.ID)
			}
			if _, err := controls.PlanTrackShape(inspection.score, "bass", "brighter", "medium"); err != nil {
				t.Fatalf("starter %s bass shape failed: %v", starter.ID, err)
			}
			if _, err := controls.PlanTrackShape(inspection.score, "keys", "louder", "medium"); err != nil {
				t.Fatalf("starter %s keys shape failed: %v", starter.ID, err)
			}

			analysis, err := scoreaudition.Analyze(inspection.score, scoreaudition.Options{
				Bars:    4,
				TempDir: dir,
				NoBands: false,
				Target:  targetGenre,
			})
			if err != nil {
				t.Fatalf("starter %s audition error: %v", starter.ID, err)
			}
			if analysis.Report.Reference == nil || analysis.Report.Reference.Path != "builtin:"+targetGenre {
				t.Fatalf("starter %s missing builtin:%s target comparison: %+v", starter.ID, targetGenre, analysis.Report.Reference)
			}
			if analysis.Report.Mismatches != 0 {
				t.Fatalf("starter %s harmony_mismatches=%d, want 0 (bars=%+v)", starter.ID, analysis.Report.Mismatches, analysis.Report.Bars)
			}
			if analysis.Report.MaskedBars != 0 {
				t.Fatalf("starter %s masked_bars=%d, want 0", starter.ID, analysis.Report.MaskedBars)
			}
			for _, tr := range analysis.Report.Tracks {
				if !tr.Silent && tr.Masked {
					t.Fatalf("starter %s track %s is masked (band_vs_mix_db=%.1f, bands=%v)", starter.ID, tr.ID, tr.BandVsMixDB, tr.MaskingBands)
				}
			}

			intents, _, summary, err := planMixPolish(scorePath, inspection.score, false)
			if err != nil {
				t.Fatalf("starter %s Fix My Mix failed: %v", starter.ID, err)
			}
			if len(intents) != 0 {
				t.Fatalf("starter %s should already be balanced out of the box, got intents=%d (%s)", starter.ID, len(intents), summary)
			}

			outWAV := filepath.Join(dir, starter.ID+".wav")
			opts := render.Options{SampleRate: 48000, Bits: 24, Bars: 4, TailSec: 1}
			target := renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -1, Tolerance: 0.5, Loudness: true}
			report, err := renderLoudnessFileReport(inspection.score, outWAV, opts, target, nil)
			if err != nil {
				t.Fatalf("starter %s render error: %v", starter.ID, err)
			}
			if report.Passes == 0 || math.IsNaN(report.AchievedLUFS) || math.IsInf(report.AchievedLUFS, 0) || math.Abs(report.AchievedLUFS-(-14)) > 0.5 || report.TruePeakDBTP > -0.99 {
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
	if len(startersList) != 10 {
		t.Fatalf("expected 10 starters, got %d", len(startersList))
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

	// 5. Test Classic UK Garage starter + Co-Producer flow + Undo.
	rev, _ = readRev()
	code, ukgResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/starter", map[string]any{
		"revision": rev,
		"id":       "ukg",
	}, "")
	if code != http.StatusOK || ukgResp["valid"] != true {
		t.Fatalf("ukg starter apply failed: %d %v", code, ukgResp)
	}
	afterUKG, _ := os.ReadFile(scorePath)
	if !strings.Contains(string(afterUKG), `title "Classic UK Garage"`) || !strings.Contains(string(afterUKG), `swing = 61%`) {
		t.Fatalf("expected Classic UK Garage starter source with 61%% swing, got:\n%s", string(afterUKG))
	}
	rev, srcRev = readRev()
	code, progUKG := postCreateJSON(t, handler, http.MethodPost, "/api/create/progression", map[string]any{
		"revision":        rev,
		"source_revision": srcRev,
		"pattern":         "garage_chords",
		"preset":          "dreamy",
	}, srcRev)
	if code != http.StatusOK || progUKG["valid"] != true {
		t.Fatalf("ukg progression apply failed: %d %v", code, progUKG)
	}
	rev, _ = readRev()
	code, _ = postCreateJSON(t, handler, http.MethodPost, "/api/undo", map[string]any{"revision": rev}, "")
	if code != http.StatusOK {
		t.Fatalf("undo after ukg progression failed: %d", code)
	}
}

func TestMixPolishMasterChainAndSubMudHPF(t *testing.T) {
	dir := t.TempDir()
	// Non-bass pad track plays low notes (< 160 Hz) masked by heavy bass + drums,
	// with no master drive/comp/limiter yet.
	src := `cicada 2

title "Muddy Pad"
tempo 120
key c minor

track drums drums {
  level = -4dB
}
track bass fm_bass {
  octave = 1
  level = 0dB
}
track pad soft_pad {
  octave = 2
  level = -14dB
  cutoff = 600Hz
}

pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern sub { 1 - - - 1 - - - 1 - - - 1 - - - }
pattern low_pad { [1 3 5] - - - - - - - [1 3 5] - - - - - - - }

scene main { drums = beat bass = sub pad = low_pad }
song { main*2 }
`
	scorePath := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(src), 0o644); err != nil {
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

	c, st := postCreateJSON(t, handler, http.MethodGet, "/api/workspace", nil, "")
	if c != http.StatusOK {
		t.Fatalf("GET /api/workspace failed: %d", c)
	}
	rev, _ := st["revision"].(string)

	code, polishResp := postCreateJSON(t, handler, http.MethodPost, "/api/create/polish", map[string]any{
		"revision": rev,
	}, "")
	if code != http.StatusOK || polishResp["valid"] != true {
		t.Fatalf("polish apply failed: status=%d resp=%v", code, polishResp)
	}
	after, err := os.ReadFile(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := notation.Parse(after)
	if !hasMasterLimiter(parsed) || !hasMasterEffectKind(parsed, "drive") || !hasMasterEffectKind(parsed, "comp") {
		t.Fatalf("expected Fix My Mix to add master drive, comp, and limiter, got:\n%s", string(after))
	}
	summary, _ := polishResp["summary"].(string)
	if !strings.Contains(summary, "180 Hz") || !strings.Contains(summary, "pad_hp") {
		t.Fatalf("expected sub-mud 180 Hz HPF on pad instead of level lift, got summary=%q\nsource:\n%s", summary, string(after))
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

	// 5. Starter vibe prompt aliases route to expected starters.
	for _, tc := range []struct {
		prompt string
		wantID string
		title  string
	}{
		{"ukg", "ukg", "Classic UK Garage"},
		{"load uk garage", "ukg", "Classic UK Garage"},
		{"2-step beat", "ukg", "Classic UK Garage"},
		{"liquid jungle", "liquid-jungle", "Liquid Jungle"},
		{"dnb breakbeat", "liquid-jungle", "Liquid Jungle"},
		{"velvet neo-soul", "velvet-neosoul", "Velvet Neo-Soul"},
		{"jazz-hop r&b", "velvet-neosoul", "Velvet Neo-Soul"},
		{"midnight trap", "midnight-trap", "Midnight Trap"},
		{"808 drill", "midnight-trap", "Midnight Trap"},
	} {
		rev, _ = readRev()
		code, resp := postCreateJSON(t, handler, http.MethodPost, "/api/create/prompt", map[string]any{
			"revision": rev,
			"prompt":   tc.prompt,
		}, "")
		if code != http.StatusOK || resp["valid"] != true || resp["action"] != "starter" {
			t.Fatalf("prompt %q failed: status=%d resp=%v", tc.prompt, code, resp)
		}
		starterMeta, _ := resp["starter"].(map[string]any)
		if starterMeta["id"] != tc.wantID {
			t.Fatalf("prompt %q routed to %v, want %s", tc.prompt, starterMeta["id"], tc.wantID)
		}
		if afterSrc, _ := os.ReadFile(scorePath); !strings.Contains(string(afterSrc), `title "`+tc.title+`"`) {
			t.Fatalf("expected %s starter source for prompt %q", tc.title, tc.prompt)
		}
	}
}
