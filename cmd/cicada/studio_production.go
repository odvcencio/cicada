package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// Stage against the saved score, render off the transport, then recheck the
// source before returning either file. No proposal, history or audio device
// is involved. Keep expensive rendering outside the session lock.
var productionPreviewSlot = make(chan struct{}, 1)

var errProductionChanged = errors.New("the session changed. Review the patch again before comparing")
var errProductionRecording = errors.New("finish recording before comparing session audio")

func (s *studio) productionPreview(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, err error) {
		if errors.Is(err, errProductionChanged) || errors.Is(err, errProductionRecording) {
			status = http.StatusConflict
		}
		studioJSON(w, status, map[string]string{"error": err.Error()})
	}
	if !studioSameOrigin(r) {
		fail(http.StatusForbidden, errors.New("cross-origin previews are not allowed"))
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fail(http.StatusUnsupportedMediaType, errors.New("expected JSON"))
		return
	}
	var input production.Preview
	if !decodeBrowserJSON(w, r, 64<<10, &input, "CICADA-PREVIEW") {
		return
	}
	groove := input.Target.Mode == "groove"
	if (!groove && input.Target.Mode != "voice" && input.Target.Mode != "rack") || groove != (len(input.Grooves) > 0) || input.Bar < 1 || input.Bar > 512 || input.Bars < 1 || input.Bars > 4 {
		fail(http.StatusBadRequest, errors.New("compare a groove, voice or rack on 1 to 4 bars starting at bar 1 to 512"))
		return
	}
	select {
	case productionPreviewSlot <- struct{}{}:
		defer func() { <-productionPreviewSlot }()
	default:
		fail(http.StatusTooManyRequests, errors.New("another session comparison is rendering. Try again shortly"))
		return
	}
	before, after, err := s.prepareProductionPreview(input)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	opt := render.Options{AssetRoot: before.root(s.path), AssetDir: before.root(s.path), SampleRate: 48000, Bits: 24, From: input.Bar - 1, Bars: input.Bars}
	ctx := r.Context()
	a, err := previewBars(ctx, before, opt)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	b, err := previewBars(ctx, after, opt)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	pair, err := production.MonitorPair(ctx, a, b)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	s.mu.Lock()
	err = s.checkPreviewRevision(input)
	s.mu.Unlock()
	if err != nil {
		fail(http.StatusConflict, err)
		return
	}
	production.ServePair(w, pair, a, b)
}

func (s *studio) checkPreviewRevision(input production.Preview) error {
	if s.captureID != "" {
		return errProductionRecording
	}
	if input.Generation == "" || input.Generation != readGenerationBestEffort(s.path) || input.SourceRevision == "" || checkStudioSourceRevision(s.path, input.SourceRevision) != nil {
		return errProductionChanged
	}
	return nil
}

func (s *studio) prepareProductionPreview(input production.Preview) (scoreInspection, scoreInspection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var none scoreInspection
	if err := s.checkPreviewRevision(input); err != nil {
		return none, none, err
	}
	before, err := inspectScore(s.path)
	if err != nil {
		return none, none, err
	}
	if studioRevision(before.source) != input.Revision || before.sources.ScoreRevision() != input.SourceRevision {
		return none, none, errProductionChanged
	}
	if hasDiagnosticErrors(before.diagnostics) {
		return none, none, diagnosticError(before.diagnostics)
	}
	if before.semantic == nil {
		return none, none, fmt.Errorf("the session score must compile before previewing a patch")
	}
	input.Target.SetSessionProject(before.semantic)
	isTrack := false
	for _, t := range before.score.Tracks {
		if t.Name == input.Target.Track {
			isTrack = true
			break
		}
	}
	var env edit.Envelope
	if input.Target.Mode == "groove" {
		env, err = input.GrooveEnvelope()
	} else {
		if !isTrack {
			return none, none, fmt.Errorf("unknown track %q", input.Target.Track)
		}
		env, err = production.SessionEdit(input.Patch, input.Target)
	}
	if err != nil {
		return none, none, err
	}
	env.Revision, env.SourceRevision, env.Generation, env.DryRun = input.Revision, input.SourceRevision, input.Generation, true
	options, err := s.editOptions(before.source, nil)
	if err != nil {
		return none, none, err
	}
	result, err := edit.Apply(before.source, env, options)
	if err != nil {
		return none, none, err
	}
	overrides := map[string][]byte{s.path: result.Source}
	for _, file := range result.Files {
		overrides[file.Path] = file.After
	}
	after, err := inspectScoreWith(s.path, overrides)
	if err != nil {
		return none, none, err
	}
	if hasDiagnosticErrors(after.diagnostics) {
		return none, none, diagnosticError(after.diagnostics)
	}
	return before, after, nil
}

type previewBuffer struct {
	ctx context.Context
	buf bytes.Buffer
}

func (w *previewBuffer) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.buf.Write(p)
}

func previewBars(ctx context.Context, in scoreInspection, options render.Options) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Rendering a later bar simulates earlier bars to reproduce effect tails.
	// Bound that work as well as the bytes sent back to the browser.
	meter := in.semantic.MeterMap()
	tempo, err := project.NewTempoMap(meter, options.SampleRate, in.score.TempoMilli, project.SongTempoChanges(in.semantic))
	if err != nil {
		return nil, err
	}
	start := tempo.SampleAtTick(meter.BarStart(int64(options.From)))
	end := tempo.SampleAtTick(meter.BarStart(int64(options.From + options.Bars)))
	if end > int64(options.SampleRate)*600 {
		return nil, fmt.Errorf("choose a passage within the first ten minutes")
	}
	if end-start > int64(options.SampleRate)*24 {
		return nil, fmt.Errorf("choose fewer bars to keep the comparison under 24 seconds")
	}
	out := previewBuffer{ctx: ctx}
	if _, err := render.WAV(in.score, options, &out); err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}
