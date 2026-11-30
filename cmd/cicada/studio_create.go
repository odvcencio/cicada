package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/notation"
)

type createStarterMeta struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Genre       string   `json:"genre"`
	BPM         int      `json:"bpm"`
	Key         string   `json:"key"`
	Description string   `json:"description"`
	Tracks      []string `json:"tracks"`
}

type createStarter struct {
	createStarterMeta
	Source string `json:"-"`
}

var createStarters = []createStarter{
	{
		createStarterMeta: createStarterMeta{
			ID:          "midnight-lofi",
			Title:       "Midnight Lo-Fi",
			Genre:       "Lo-Fi Beats",
			BPM:         82,
			Key:         "A minor",
			Description: "Dusty Rhodes chords, warm sub-bass, and laid-back boom-bap groove.",
			Tracks:      []string{"drums", "bass", "keys"},
		},
		Source: `cicada 2

title "Midnight Lo-Fi"
tempo 82
key a minor

track drums drums { level = -4dB }
track bass fm_bass { octave = 2 level = -3dB }
track keys tine_ep { octave = 4 level = -5dB }

pattern beat drums {
  bd: X... ..x. .... .x..
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.x.
}

pattern bass_a {
  1 - . . 1 . 5, . 6, - . . 5, - . .
}

pattern chords_a {
  [1 3 5 7] - - - - - - . [6, 1 3 5] - - - - - - .
}

pattern chords_b {
  [4, 6, 1 3] - - - - - - . [5, 7, 2 4] - - - - - - .
}

scene chill { drums = beat bass = bass_a keys = chords_a }
scene glow { drums = beat bass = bass_a keys = chords_b }

song { chill*4 glow*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "acid-warehouse",
			Title:       "Acid Warehouse",
			Genre:       "Acid Techno",
			BPM:         128,
			Key:         "C minor",
			Description: "Squelchy 303 bassline anchored by four-on-the-floor kick and dark stabs.",
			Tracks:      []string{"drums", "bass", "keys"},
		},
		Source: `cicada 2

title "Acid Warehouse"
tempo 128
key c minor

track drums drums { level = -3dB }
track bass acid { octave = 2 cutoff = 850Hz reso = 0.62 level = -4dB }
track keys poly_keys { octave = 3 level = -8dB }

pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
  ch: ..x. ..x. ..x. ..x.
  oh: .... .... ..x. ....
}

pattern acid_riff {
  1^ . 1~ 3 . 5^ . 1 . 6,~ . 5 . 4 .
}

pattern stab {
  [1 3 5] - . . . . . . [6, 1 3] - . . . . . .
}

scene drive { drums = beat bass = acid_riff keys = stab }
scene strip { drums = beat bass = acid_riff keys = stop }

song { strip*4 drive*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "dreamy-synthpop",
			Title:       "Dreamy Synthpop",
			Genre:       "Synthpop",
			BPM:         112,
			Key:         "D major",
			Description: "Lush polysynth chords, crisp gated pulse bass, and bright pop drums.",
			Tracks:      []string{"drums", "bass", "keys"},
		},
		Source: `cicada 2

title "Dreamy Synthpop"
tempo 112
key d major

track drums drums { level = -4dB }
track bass fm_bass { octave = 2 level = -4dB }
track keys poly_keys { octave = 4 level = -5dB }

pattern beat drums {
  bd: X... .... X... ....
  sd: .... X... .... X...
  ch: x.x. x.x. x.x. x.xx
}

pattern pulse {
  1 . 1 . 5, . 5, . 6, . 6, . 4, . 4, .
}

pattern hook_chords {
  [1 3 5] - - - [5, 7, 2] - - - [6, 1 3] - - - [4, 6, 1] - - -
}

scene verse { drums = beat bass = pulse keys = hook_chords }
scene lift { drums = beat bass = pulse keys = hook_chords }

song { verse*4 lift*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "warm-acoustic",
			Title:       "Warm Acoustic",
			Genre:       "Acoustic Chill",
			BPM:         96,
			Key:         "G major",
			Description: "Intimate plucked guitar arpeggios layered with felt piano and upright bass.",
			Tracks:      []string{"drums", "bass", "guitar", "keys"},
		},
		Source: `cicada 2

title "Warm Acoustic"
tempo 96
key g major

track drums drums { level = -6dB }
track bass fm_bass { octave = 2 level = -4dB }
track guitar tine_bell { octave = 4 level = -5dB }
track keys piano { octave = 4 level = -6dB }

pattern brush drums {
  bd: X... .... x... ....
  sd: .... x... .... x...
  ch: x.x. x.x. x.x. x.x.
}

pattern root_line {
  1 - . . 5, - . . 6, - . . 4, - . .
}

pattern pluck {
  1 . 3 . 5 . 3 . 6, . 1 . 4 . 1 .
}

pattern piano_pad {
  [1 3 5] - - - - - - . [4, 6, 1] - - - - - - .
}

scene morning { drums = brush bass = root_line guitar = pluck keys = piano_pad }

song { morning*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "funk-groove",
			Title:       "Funk Groove",
			Genre:       "Nu-Funk",
			BPM:         108,
			Key:         "E minor",
			Description: "Syncopated slap-ready bass pocket, tight snare crack, and choppy clav chords.",
			Tracks:      []string{"drums", "bass", "keys"},
		},
		Source: `cicada 2

title "Funk Groove"
tempo 108
key e minor

track drums drums { level = -3dB }
track bass fm_bass { octave = 2 level = -3dB }
track keys clav { octave = 3 level = -6dB }

pattern pocket drums {
  bd: X..x .... x... .x..
  sd: .... X..x .... X...
  ch: xxxx xxxx xxxx xxxx
}

pattern bounce {
  1 . . 1 5, . 7, . 1 . . 3 4 . 5 .
}

pattern stabs {
  [1 3 5] . . . [1 3 5] . . [7, 2 4] - . . . [6, 1 3] . . .
}

scene groove { drums = pocket bass = bounce keys = stabs }

song { groove*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "cinematic-ambient",
			Title:       "Cinematic Ambient",
			Genre:       "Ambient Score",
			BPM:         72,
			Key:         "D minor",
			Description: "Slow blooming pads, deep resonant bass anchors, and delicate piano motifs.",
			Tracks:      []string{"bass", "pad", "keys"},
		},
		Source: `cicada 2

title "Cinematic Ambient"
tempo 72
key d minor

track bass fm_bass { octave = 2 level = -1dB }
track pad soft_pad { octave = 3 level = -1dB }
track keys piano { octave = 4 level = 0dB }

pattern pedal {
  1 - - - - - - - 6, - - - - - - -
}

pattern horizon {
  [1 3 5] - - - - - - - [6, 1 3] - - - - - - -
}

pattern motif {
  5 . 3 . 1 . 2 . 3 - . . 5 . 1' .
}

scene drift { bass = pedal pad = horizon keys = motif }

song { drift*4 }

fx ceiling limiter { ceiling = -1dBTP }
master { insert = ceiling }
`,
	},
}

func findCreateStarter(id string) (createStarter, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	for _, s := range createStarters {
		if s.ID == target {
			return s, true
		}
	}
	return createStarter{}, false
}

func decodeCreateJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return false
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one JSON request"})
		return false
	}
	return true
}

func (s *studio) listCreateStarters(w http.ResponseWriter, r *http.Request) {
	metas := make([]createStarterMeta, len(createStarters))
	for i, starter := range createStarters {
		metas[i] = starter.createStarterMeta
	}
	w.Header().Set("Cache-Control", "no-store")
	studioJSON(w, http.StatusOK, map[string]any{
		"schema":   "cicada.create.starters.v1",
		"starters": metas,
	})
}

func (s *studio) applyCreateStarter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision string `json:"revision"`
		ID       string `json:"id"`
		DryRun   bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreateStarter(w, req.Revision, req.ID, req.DryRun, nil)
}

func mergeCreateResponse(res *edits.Result, fields, extra map[string]any) {
	resp := make(map[string]any, len(res.Response)+len(fields)+len(extra))
	for k, v := range res.Response {
		resp[k] = v
	}
	for k, v := range fields {
		resp[k] = v
	}
	for k, v := range extra {
		resp[k] = v
	}
	res.Response = resp
}

func (s *studio) execCreateStarter(w http.ResponseWriter, revision, id string, dryRun bool, extra map[string]any) {
	starter, ok := findCreateStarter(id)
	if !ok {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": fmt.Sprintf("unknown starter %q", id)})
		return
	}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  []edits.Intent{&edits.ReplaceText{Source: starter.Source}},
	}
	edit := studioEdit{Revision: revision, Label: "Load vibe: " + starter.Title}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, nil, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"starter": starter.createStarterMeta,
			"summary": "Loaded starter: " + starter.Title,
		}, extra)
		return nil
	}, nil)
}

func (s *studio) shapeTrackSound(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision  string `json:"revision"`
		Track     string `json:"track"`
		Direction string `json:"direction"`
		Strength  string `json:"strength"`
		DryRun    bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreateShape(w, req.Revision, req.Track, req.Direction, req.Strength, req.DryRun, nil)
}

func (s *studio) execCreateShape(w http.ResponseWriter, revision, track, direction, strength string, dryRun bool, extra map[string]any) {
	if strings.TrimSpace(track) == "" {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "choose a track to shape"})
		return
	}

	var plan controls.ShapePlan
	prepare := func(current []byte, opts *edits.Options) (edits.Envelope, error) {
		score, ds, err := opts.ParseProject(current, nil)
		if err != nil {
			return edits.Envelope{}, err
		}
		if score == nil || hasDiagnosticErrors(ds) {
			return edits.Envelope{}, fmt.Errorf("score must validate before shaping a track")
		}
		planned, err := controls.PlanTrackShape(score, track, direction, strength)
		if err != nil {
			return edits.Envelope{}, err
		}
		plan = planned
		intents := make([]edits.Intent, 0, len(plan.Changes))
		for _, ch := range plan.Changes {
			raw, err := json.Marshal(ch.After)
			if err != nil {
				return edits.Envelope{}, err
			}
			intents = append(intents, &edits.SetParam{
				Entity: edits.EntityID("param:" + ch.Path),
				Value:  json.RawMessage(raw),
			})
		}
		return edits.Envelope{
			Version:  edits.EnvelopeVersion,
			Revision: revision,
			DryRun:   dryRun,
			Intents:  intents,
		}, nil
	}

	edit := studioEdit{
		Revision: revision,
		Label:    fmt.Sprintf("Shape %s (%s)", track, strings.TrimSpace(direction)),
	}
	env := edits.Envelope{Version: edits.EnvelopeVersion, Revision: revision, DryRun: dryRun}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, prepare, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"shape":   plan,
			"summary": plan.Summary,
		}, extra)
		return nil
	}, nil)
}

func (s *studio) buildCreateProgression(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Pattern        string `json:"pattern"`
		Key            string `json:"key"`
		Preset         string `json:"preset"`
		Octave         int    `json:"octave"`
		DryRun         bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	sourceRev := strings.TrimSpace(req.SourceRevision)
	if sourceRev == "" {
		sourceRev = strings.TrimSpace(r.Header.Get("X-Cicada-Source-Revision"))
	}
	s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, req.Key, req.Preset, req.Octave, req.DryRun, nil)
}

func (s *studio) execCreateProgression(w http.ResponseWriter, revision, sourceRev, pattern, key, preset string, octaveReq int, dryRun bool, extra map[string]any) {
	presetName := strings.ToLower(strings.TrimSpace(preset))
	if presetName == "" {
		presetName = "dreamy"
	}

	var summary string
	prepare := func(current []byte, opts *edits.Options) (edits.Envelope, error) {
		score, ds, err := opts.ParseProject(current, nil)
		if err != nil {
			return edits.Envelope{}, err
		}
		if score == nil || hasDiagnosticErrors(ds) {
			return edits.Envelope{}, fmt.Errorf("score must validate before building a progression")
		}
		target := findNotesPattern(score, pattern)
		if target == nil {
			return edits.Envelope{}, fmt.Errorf("choose a notes pattern for the progression")
		}
		if len(target.Steps) < 4 {
			return edits.Envelope{}, fmt.Errorf("pattern %q needs at least 4 steps", target.Name)
		}

		rootName, scaleName, err := resolveProgressionKey(score, key)
		if err != nil {
			return edits.Envelope{}, err
		}
		octave := octaveReq
		if octave == 0 {
			octave = inferPatternOctave(score, target.Name)
		}
		if octave < 2 {
			octave = 2
		}
		if octave > 5 {
			octave = 5
		}

		voicings, label, err := diatonicProgression(rootName, scaleName, presetName, octave)
		if err != nil {
			return edits.Envelope{}, err
		}

		slots, hold := progressionSlots(len(target.Steps))
		if len(slots) == 0 {
			return edits.Envelope{}, fmt.Errorf("pattern %q length %d cannot hold a progression", target.Name, len(target.Steps))
		}
		intents := make([]edits.Intent, 0, len(slots))
		for i, stepIdx := range slots {
			notes := voicings[i%len(voicings)]
			intents = append(intents, &edits.SetChord{
				Entity: edits.EntityID(fmt.Sprintf("step:%s/%d", target.Name, stepIdx)),
				Notes:  notes,
				Hold:   hold,
			})
		}
		summary = fmt.Sprintf("Set %s on %s (%s %s: %s)", target.Name, rootName, scaleName, presetName, label)
		return edits.Envelope{
			Version:  edits.EnvelopeVersion,
			Revision: revision,
			DryRun:   dryRun,
			Intents:  intents,
		}, nil
	}

	edit := studioEdit{
		Revision:       revision,
		SourceRevision: sourceRev,
		Label:          "Build chord progression (" + presetName + ")",
	}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  []edits.Intent{&edits.SetChord{}},
	}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, prepare, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{"summary": summary}, extra)
		return nil
	}, nil)
}

func (s *studio) polishMix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		DryRun         bool   `json:"dryRun"`
		ConfirmUpgrade bool   `json:"confirmUpgrade"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreatePolish(w, req.Revision, req.DryRun, req.ConfirmUpgrade, nil)
}

func (s *studio) execCreatePolish(w http.ResponseWriter, revision string, dryRun, confirmUpgrade bool, extra map[string]any) {
	if studioRecoveryConflictErr := studioRecoveryConflict(s.path); studioRecoveryConflictErr != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": studioRecoveryConflictErr.Error()})
		return
	}

	s.mu.Lock()
	if s.captureID != "" {
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{"error": errMixerDuringCapture.Error()})
		return
	}
	current, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if studioRevision(current) != revision {
		playingRev := studioRevision(s.lastGoodSource)
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":           "score changed on disk; reload before saving",
			"revision":        studioRevision(current),
			"source":          string(current),
			"playingRevision": playingRev,
		})
		return
	}
	opts, err := s.editOptions(current, nil)
	s.mu.Unlock()
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}

	score, ds, err := opts.ParseProject(current, nil)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if score == nil || hasDiagnosticErrors(ds) {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "score must validate before polishing the mix"})
		return
	}

	intents, findings, summary, err := planMixPolish(s.path, score, confirmUpgrade)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if len(intents) == 0 {
		resp := map[string]any{
			"ok":              true,
			"written":         false,
			"alreadyBalanced": true,
			"revision":        revision,
			"findings":        findings,
			"summary":         summary,
		}
		for k, v := range extra {
			resp[k] = v
		}
		studioJSON(w, http.StatusOK, resp)
		return
	}

	edit := studioEdit{Revision: revision, Label: "Fix my mix"}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  intents,
	}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterMixer, nil, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"findings": findings,
			"summary":  summary,
		}, extra)
		return nil
	}, nil)
}

const createPromptHelp = `Try: "make bass brighter", "dreamy chords", "load lo-fi vibe", or "fix my mix".`

func (s *studio) runCreatePrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Prompt         string `json:"prompt"`
		Track          string `json:"track"`
		Pattern        string `json:"pattern"`
		DryRun         bool   `json:"dryRun"`
		ConfirmUpgrade bool   `json:"confirmUpgrade"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	trimmed := strings.TrimSpace(req.Prompt)
	if trimmed == "" {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "Enter a prompt. " + createPromptHelp})
		return
	}
	sourceRev := strings.TrimSpace(req.SourceRevision)
	if sourceRev == "" {
		sourceRev = strings.TrimSpace(r.Header.Get("X-Cicada-Source-Revision"))
	}
	lower := strings.ToLower(trimmed)

	// 1. Mix polish keywords.
	for _, kw := range []string{"fix my mix", "fix mix", "polish", "master", "balance", "limiter", "clean up", "headroom"} {
		if strings.Contains(lower, kw) {
			s.execCreatePolish(w, req.Revision, req.DryRun, req.ConfirmUpgrade, map[string]any{"action": "polish"})
			return
		}
	}

	// 2. Explicit chord / progression request.
	if hasAnyPromptKeyword(lower, "chord", "progression", "voicing") {
		preset := promptProgressionPreset(lower)
		if preset == "" {
			preset = "dreamy"
		}
		s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, "", preset, 0, req.DryRun, map[string]any{"action": "progression", "preset": preset})
		return
	}

	// 3. Starter / vibe request.
	if starterID := matchPromptStarter(lower); starterID != "" {
		s.execCreateStarter(w, req.Revision, starterID, req.DryRun, map[string]any{"action": "starter"})
		return
	}

	// 4. Bare progression preset keyword.
	if preset := promptProgressionPreset(lower); preset != "" {
		s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, "", preset, 0, req.DryRun, map[string]any{"action": "progression", "preset": preset})
		return
	}

	// 5. Sound shaping request.
	if dir, ok := promptShapeDirection(lower); ok {
		strength := promptShapeStrength(lower)
		targetTrack, err := s.resolvePromptTrack(lower, req.Track)
		if err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		s.execCreateShape(w, req.Revision, targetTrack, dir, strength, req.DryRun, map[string]any{
			"action":    "shape",
			"track":     targetTrack,
			"direction": dir,
		})
		return
	}

	studioJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error": "Could not match that request. " + createPromptHelp,
	})
}

func hasAnyPromptKeyword(lower string, keywords ...string) bool {
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func promptProgressionPreset(lower string) string {
	switch {
	case strings.Contains(lower, "driving"):
		return "driving"
	case strings.Contains(lower, "uplift") || strings.Contains(lower, "lift"):
		return "lift"
	case strings.Contains(lower, "tension") || strings.Contains(lower, "tense"):
		return "tension"
	case strings.Contains(lower, "dreamy"):
		return "dreamy"
	default:
		return ""
	}
}

func matchPromptStarter(lower string) string {
	aliases := []struct {
		keyword string
		id      string
	}{
		{"lo-fi", "midnight-lofi"},
		{"lofi", "midnight-lofi"},
		{"midnight", "midnight-lofi"},
		{"acid", "acid-warehouse"},
		{"techno", "acid-warehouse"},
		{"warehouse", "acid-warehouse"},
		{"synthpop", "dreamy-synthpop"},
		{"synth pop", "dreamy-synthpop"},
		{"acoustic", "warm-acoustic"},
		{"funk", "funk-groove"},
		{"ambient", "cinematic-ambient"},
		{"cinematic", "cinematic-ambient"},
	}
	for _, entry := range aliases {
		if strings.Contains(lower, entry.keyword) {
			return entry.id
		}
	}
	for _, starter := range createStarters {
		if strings.Contains(lower, strings.ToLower(starter.ID)) || strings.Contains(lower, strings.ToLower(starter.Title)) {
			return starter.ID
		}
	}
	return ""
}

func promptShapeDirection(lower string) (string, bool) {
	rules := []struct {
		direction string
		keywords  []string
	}{
		{"brighter", []string{"brighter", "bright", "crisp", "airy"}},
		{"darker", []string{"darker", "dark", "warmer", "warm", "mellow"}},
		{"punchier", []string{"punchier", "punchy", "snappy"}},
		{"softer", []string{"softer", "soft", "gentle", "smooth"}},
		{"longer", []string{"longer", "sustain", "bigger"}},
		{"tighter", []string{"tighter", "tight", "short", "dry"}},
		{"louder", []string{"louder", "boost"}},
		{"quieter", []string{"quieter", "tuck"}},
	}
	for _, r := range rules {
		if hasAnyPromptKeyword(lower, r.keywords...) {
			return r.direction, true
		}
	}
	return "", false
}

func promptShapeStrength(lower string) string {
	switch {
	case hasAnyPromptKeyword(lower, "subtle", "slightly", "little"):
		return "subtle"
	case hasAnyPromptKeyword(lower, "strong", "much", "very"):
		return "strong"
	default:
		return "medium"
	}
}

func (s *studio) resolvePromptTrack(lower, fallback string) (string, error) {
	s.mu.Lock()
	current, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	opts, err := s.editOptions(current, nil)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	score, ds, err := opts.ParseProject(current, nil)
	if err != nil {
		return "", err
	}
	if score == nil || hasDiagnosticErrors(ds) {
		return "", fmt.Errorf("score must validate before shaping a track")
	}

	bestBoundary, bestSubstring := "", ""
	for _, tr := range score.Tracks {
		name := strings.ToLower(tr.Name)
		if name == "" {
			continue
		}
		if hasWordToken(lower, name) && len(tr.Name) > len(bestBoundary) {
			bestBoundary = tr.Name
		} else if strings.Contains(lower, name) && len(tr.Name) > len(bestSubstring) {
			bestSubstring = tr.Name
		}
	}
	if bestBoundary != "" {
		return bestBoundary, nil
	}
	if bestSubstring != "" {
		return bestSubstring, nil
	}
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback), nil
	}
	if len(score.Tracks) > 0 {
		return score.Tracks[0].Name, nil
	}
	return "", fmt.Errorf("load a vibe or add a track before shaping sound")
}

func hasWordToken(text, word string) bool {
	for i := 0; i <= len(text)-len(word); i++ {
		if text[i:i+len(word)] != word {
			continue
		}
		beforeOK := i == 0 || !isIdentChar(text[i-1])
		afterEnd := i + len(word)
		afterOK := afterEnd == len(text) || !isIdentChar(text[afterEnd])
		if beforeOK && afterOK {
			return true
		}
	}
	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func planMixPolish(path string, score *notation.Score, confirmUpgrade bool) ([]edits.Intent, []string, string, error) {
	totalBars := 0
	for _, entry := range score.Song {
		if entry.Bars > 0 {
			totalBars += entry.Bars
		} else {
			totalBars++
		}
	}
	bars := 0
	if totalBars > 8 {
		bars = 8
	}
	analysis, err := scoreaudition.Analyze(score, scoreaudition.Options{
		Bars:     bars,
		AssetDir: filepath.Dir(path),
		TempDir:  os.TempDir(),
		Peaks:    4,
		NoBands:  true,
	})
	if err != nil {
		return nil, nil, "", err
	}

	report := analysis.Report
	var intents []edits.Intent
	var findings []string
	adjustedTrack := map[string]bool{}

	if !hasMasterLimiter(score) {
		name := uniqueEffectName(score, "ceiling")
		intents = append(intents, &edits.AddEffect{
			Name:           name,
			EffectKind:     "limiter",
			InsertOn:       "master",
			Settings:       map[string]json.RawMessage{"ceiling": json.RawMessage(`"-1dBTP"`)},
			ConfirmUpgrade: confirmUpgrade,
		})
		findings = append(findings, fmt.Sprintf("Added master limiter %q at -1 dBTP to protect headroom.", name))
	}

	if len(report.Peaks) > 0 && report.Peaks[0].TruePeakDBTP > -0.8 {
		if delta, before, after, ok := masterLevelTrim(score, -2.0); ok {
			raw, _ := json.Marshal(after)
			intents = append(intents, &edits.SetParam{
				Entity:         "param:master.level",
				Value:          json.RawMessage(raw),
				ConfirmUpgrade: confirmUpgrade,
			})
			findings = append(findings, fmt.Sprintf("Trimmed master level (%s -> %s, %.1f dB) for cleaner peak headroom.", before, after, delta))
		}
	}

	hasMasked := false
	for _, tr := range report.Tracks {
		if tr.Silent {
			continue
		}
		if tr.Masked {
			hasMasked = true
		}
		var delta float64
		var reason string
		switch {
		case tr.Masked && tr.LevelVsLoudestDB < -18:
			delta = 3.0
			reason = "strongly masked in midrange"
		case tr.Masked:
			delta = 2.5
			reason = "masked by louder instruments"
		case tr.LevelVsLoudestDB < -16:
			delta = 2.5
			reason = fmt.Sprintf("sitting %.1f dB below the lead element", -tr.LevelVsLoudestDB)
		}
		if delta > 0 {
			before, after, ok := shiftTrackMixLevel(score, tr.ID, delta)
			if ok {
				raw, _ := json.Marshal(after)
				intents = append(intents, &edits.SetParam{
					Entity:         edits.EntityID("param:" + tr.ID + ".level"),
					Value:          json.RawMessage(raw),
					ConfirmUpgrade: confirmUpgrade,
				})
				adjustedTrack[tr.ID] = true
				findings = append(findings, fmt.Sprintf("Lifted %s (%s -> %s) because it was %s.", tr.ID, before, after, reason))
			}
		}
	}

	if hasMasked && len(report.Tracks) > 1 {
		for _, tr := range report.Tracks {
			if tr.Silent || adjustedTrack[tr.ID] {
				continue
			}
			if tr.EnergySharePct > 72 && tr.LevelVsLoudestDB >= -0.5 {
				before, after, ok := shiftTrackMixLevel(score, tr.ID, -2.0)
				if ok {
					raw, _ := json.Marshal(after)
					intents = append(intents, &edits.SetParam{
						Entity:         edits.EntityID("param:" + tr.ID + ".level"),
						Value:          json.RawMessage(raw),
						ConfirmUpgrade: confirmUpgrade,
					})
					findings = append(findings, fmt.Sprintf("Tucked %s (%s -> %s) to leave space for masked tracks.", tr.ID, before, after))
					break
				}
			}
		}
	}

	if len(intents) == 0 {
		findings = append(findings, "Master limiter is active and all sounding tracks sit within a healthy dynamic window.")
		return nil, findings, "Mix is already balanced — no edits needed.", nil
	}
	return intents, findings, strings.Join(findings, " "), nil
}

func hasMasterLimiter(score *notation.Score) bool {
	limiterNames := map[string]bool{}
	for _, fx := range score.Effects {
		if fx.Kind == "limiter" {
			limiterNames[fx.Name] = true
		}
	}
	if len(limiterNames) == 0 {
		return false
	}
	for _, p := range score.Master {
		if p.Name == "insert" {
			for _, field := range strings.Fields(p.Value) {
				if limiterNames[field] {
					return true
				}
			}
		}
	}
	return false
}

func uniqueEffectName(score *notation.Score, base string) string {
	used := map[string]bool{}
	for _, fx := range score.Effects {
		used[fx.Name] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; i < 100; i++ {
		candidate := fmt.Sprintf("%s_%d", base, i)
		if !used[candidate] {
			return candidate
		}
	}
	return base + "_lim"
}

func shiftTrackMixLevel(score *notation.Score, trackID string, deltaDB float64) (string, string, bool) {
	view, err := controls.ForTrack(score, trackID)
	if err != nil {
		return "", "", false
	}
	for _, tc := range view.Controls {
		if tc.Owner == "mix" && tc.Name == "level" {
			return shiftDBControl(tc, deltaDB)
		}
	}
	return "", "", false
}

func masterLevelTrim(score *notation.Score, deltaDB float64) (float64, string, string, bool) {
	var cur float64
	for _, p := range score.Master {
		if p.Name == "level" {
			s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(p.Value), "dB"))
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				cur = v
			}
		}
	}
	for _, c := range controls.All().Of("master") {
		if c.Name != "level" || c.Min == nil || c.Max == nil {
			continue
		}
		if cur <= *c.Min+0.1 {
			return 0, "", "", false
		}
		next := math.Max(*c.Min, math.Min(*c.Max, cur+deltaDB))
		if math.Abs(next-cur) < 0.1 {
			return 0, "", "", false
		}
		return next - cur, formatCreateDB(cur), formatCreateDB(next), true
	}
	return 0, "", "", false
}

func shiftDBControl(tc controls.TrackControl, deltaDB float64) (string, string, bool) {
	if tc.Min == nil || tc.Max == nil {
		return "", "", false
	}
	cur := -6.0
	switch x := tc.Value.(type) {
	case float64:
		cur = x
	case int:
		cur = float64(x)
	}
	next := math.Max(*tc.Min, math.Min(*tc.Max, cur+deltaDB))
	before, after := formatCreateDB(cur), formatCreateDB(next)
	if before == after || math.Abs(next-cur) < 0.1 {
		return "", "", false
	}
	return before, after, true
}

func formatCreateDB(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s + "dB"
}

func findNotesPattern(score *notation.Score, name string) *notation.Pattern {
	want := strings.TrimSpace(name)
	for i := range score.Patterns {
		p := &score.Patterns[i]
		if p.Kind == "notes" && p.Performance == nil {
			if want == "" || p.Name == want {
				return p
			}
		}
	}
	return nil
}

func inferPatternOctave(score *notation.Score, pattern string) int {
	for _, scene := range score.Scenes {
		for _, b := range scene.Bindings {
			if b.Pattern != pattern {
				continue
			}
			for _, tr := range score.Tracks {
				if tr.Name == b.Track {
					for _, p := range tr.Params {
						if p.Name == "octave" {
							if n, err := strconv.Atoi(strings.TrimSpace(p.Value)); err == nil {
								return n
							}
						}
					}
				}
			}
		}
	}
	return 4
}

func resolveProgressionKey(score *notation.Score, requested string) (string, string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(requested))
	if trimmed == "" {
		root := strings.ToLower(strings.TrimSpace(score.KeyRoot))
		scale := strings.ToLower(strings.TrimSpace(score.Scale))
		if root == "" {
			root = "a"
		}
		if scale == "" {
			scale = "minor"
		}
		return root, scale, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 2 {
		return "", "", fmt.Errorf("key must name a root and scale, like \"a minor\"")
	}
	return fields[0], fields[1], nil
}

var createScaleIntervals = map[string][7]int{
	"major":    {0, 2, 4, 5, 7, 9, 11},
	"minor":    {0, 2, 3, 5, 7, 8, 10},
	"dorian":   {0, 2, 3, 5, 7, 9, 10},
	"phrygian": {0, 1, 3, 5, 7, 8, 10},
	"harmonic": {0, 2, 3, 5, 7, 8, 11},
	"mixo":     {0, 2, 4, 5, 7, 9, 10},
}

func diatonicProgression(rootName, scaleName, preset string, octave int) ([][]int, string, error) {
	semi, ok := parseCreateRoot(rootName)
	if !ok {
		return nil, "", fmt.Errorf("unknown key root %q", rootName)
	}
	effectiveScale := scaleName
	if effectiveScale == "pent" || effectiveScale == "blues" {
		effectiveScale = "minor"
	}
	intervals, ok := createScaleIntervals[effectiveScale]
	if !ok {
		return nil, "", fmt.Errorf("unknown scale %q", scaleName)
	}

	isMajorFeel := effectiveScale == "major" || effectiveScale == "mixo"
	var degrees [4]int
	var roman string
	switch preset {
	case "dreamy":
		if isMajorFeel {
			degrees = [4]int{0, 5, 3, 4}
			roman = "I - vi - IV - V"
		} else {
			degrees = [4]int{0, 5, 2, 6}
			roman = "i - VI - III - VII"
		}
	case "driving":
		if isMajorFeel {
			degrees = [4]int{0, 4, 5, 3}
			roman = "I - V - vi - IV"
		} else {
			degrees = [4]int{0, 6, 5, 6}
			roman = "i - VII - VI - VII"
		}
	case "lift":
		if isMajorFeel {
			degrees = [4]int{3, 4, 0, 5}
			roman = "IV - V - I - vi"
		} else {
			degrees = [4]int{3, 5, 0, 4}
			roman = "iv - VI - i - v"
		}
	case "tension":
		if isMajorFeel {
			degrees = [4]int{1, 4, 2, 5}
			roman = "ii - V - iii - vi"
		} else {
			degrees = [4]int{0, 3, 4, 1}
			roman = "i - iv - v - ii"
		}
	default:
		return nil, "", fmt.Errorf("unknown progression preset %q", preset)
	}

	baseMIDI := 12*(octave+1) + semi
	chords := make([][]int, 4)
	for i, d := range degrees {
		n0 := scalePitchMIDI(baseMIDI, intervals, d)
		n1 := scalePitchMIDI(baseMIDI, intervals, d+2)
		n2 := scalePitchMIDI(baseMIDI, intervals, d+4)
		chords[i] = []int{clampMIDI(n0), clampMIDI(n1), clampMIDI(n2)}
	}
	return chords, roman, nil
}

func parseCreateRoot(root string) (int, bool) {
	base := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}
	if len(root) == 0 || len(root) > 2 {
		return 0, false
	}
	n, ok := base[root[0]]
	if !ok {
		return 0, false
	}
	if len(root) == 2 {
		switch root[1] {
		case '#':
			n = (n + 1) % 12
		case 'b':
			n = (n + 11) % 12
		default:
			return 0, false
		}
	}
	return n, true
}

func scalePitchMIDI(base int, intervals [7]int, degree int) int {
	oct := degree / 7
	idx := degree % 7
	return base + oct*12 + intervals[idx]
}

func clampMIDI(note int) int {
	for note < 36 {
		note += 12
	}
	for note > 84 {
		note -= 12
	}
	return note
}

func progressionSlots(steps int) ([]int, int) {
	if steps >= 16 {
		hold := steps / 4
		return []int{0, hold, 2 * hold, 3 * hold}, hold
	}
	if steps >= 8 {
		return []int{0, 2, 4, 6}, 2
	}
	if steps >= 4 {
		return []int{0, 2}, 2
	}
	return nil, 0
}
