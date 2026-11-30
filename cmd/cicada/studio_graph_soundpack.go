package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/kernel/seq"
)

func (s *studio) generateGraphSoundpack(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Version int                        `json:"version"`
		Name    string                     `json:"name"`
		Recipe  instrumentpack.GraphRecipe `json:"recipe"`
	}
	if !readGraphSoundpackRequest(w, r, &input, 2<<20) || input.Version != 1 {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Send a version 1 soundpack render request with a name and recipe."})
		return
	}
	input.Recipe.Declaration = strings.ReplaceAll(input.Recipe.Declaration, "\r\n", "\n")
	s.renderGraphSoundpack(w, r, input.Recipe, func(ctx context.Context, dir string, render recording.GraphSampleRenderer) ([]byte, int, error) {
		return recording.RenderVisualGraphPack(ctx, dir, input.Name, input.Recipe, render)
	})
}

func (s *studio) rerenderGraphSoundpack(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Version     int             `json:"version"`
		Source      string          `json:"source"`
		Declaration string          `json:"declaration"`
		AssetIDs    json.RawMessage `json:"asset_ids"`
	}
	if !readGraphSoundpackRequest(w, r, &input, recording.VisualMapRequestLimit+(2<<20)) || input.Version != 1 {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Send a version 1 soundpack rerender request with the current sample map and edited graph."})
		return
	}
	var ids []string
	if len(input.AssetIDs) != 0 && (json.Unmarshal(input.AssetIDs, &ids) != nil || len(ids) == 0) {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Select at least one generated recording by asset ID."})
		return
	}
	manifest, err := instrumentpack.DecodeManifest([]byte(input.Source))
	if err == nil && manifest.Recipe == nil {
		err = fmt.Errorf("this soundpack has no graph recipe")
	}
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	recipe := *manifest.Recipe
	recipe.Declaration = strings.ReplaceAll(input.Declaration, "\r\n", "\n")
	recipe.PreviousDeclarations = nil
	s.renderGraphSoundpack(w, r, recipe, func(ctx context.Context, dir string, render recording.GraphSampleRenderer) ([]byte, int, error) {
		return recording.RerenderVisualGraphRecordings(ctx, dir, []byte(input.Source), recipe.Declaration, ids, render)
	})
}

func (s *studio) expandGraphSoundpack(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Version   int                      `json:"version"`
		Action    string                   `json:"action"`
		Source    string                   `json:"source"`
		Expansion recording.GraphExpansion `json:"expansion"`
	}
	if !readGraphSoundpackRequest(w, r, &input, recording.VisualMapRequestLimit) || input.Version != 1 || input.Action != "plan" && input.Action != "render" {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Send a version 1 graph expansion with a current map and plan or render action."})
		return
	}
	dir, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	source := []byte(input.Source)
	var result struct {
		Source string                       `json:"source,omitempty"`
		Plan   recording.GraphExpansionPlan `json:"plan"`
	}
	if input.Action == "plan" {
		result.Plan, err = recording.PlanVisualGraphExpansion(dir, source, input.Expansion)
	} else {
		manifest, err := instrumentpack.DecodeManifest(source)
		if err == nil && manifest.Recipe == nil {
			err = fmt.Errorf("this soundpack has no graph recipe")
		}
		if err != nil {
			visualSamplerError(w, err)
			return
		}
		render, err := graphSampleRenderer(*manifest.Recipe)
		if err != nil {
			visualSamplerError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		next, plan, err := recording.ExpandVisualGraphPack(ctx, dir, source, input.Expansion, render)
		if err != nil {
			visualSamplerError(w, err)
			return
		}
		result.Source, result.Plan = string(next), plan
	}
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, result)
}

func readGraphSoundpackRequest(w http.ResponseWriter, r *http.Request, input any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	return d.Decode(input) == nil && d.Decode(new(any)) == io.EOF
}

func (s *studio) renderGraphSoundpack(w http.ResponseWriter, r *http.Request, recipe instrumentpack.GraphRecipe,
	build func(context.Context, string, recording.GraphSampleRenderer) ([]byte, int, error)) {
	render, err := graphSampleRenderer(recipe)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	dir, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	source, count, err := build(ctx, dir, render)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, struct {
		Source     string `json:"source"`
		Recordings int    `json:"recordings"`
	}{string(source), count})
}

func graphSampleRenderer(recipe instrumentpack.GraphRecipe) (recording.GraphSampleRenderer, error) {
	if err := recipe.Validate(); err != nil {
		return nil, err
	}
	definition, err := instrument.ParseDeclaration(recipe.Declaration)
	if err != nil {
		return nil, err
	}
	frames := recipe.Frames()
	bars := (recipe.HoldMS + recipe.ReleaseMS + 1999) / 2000 // 120 BPM, four beats per bar
	ticks := (int64(recipe.HoldMS)*2*seq.PPQ + 500) / 1000
	return func(note, velocity int) ([]byte, error) {
		notes := fmt.Sprintf("note %d at=0ticks length=%dticks velocity=%d;", note, ticks, velocity)
		source := instrumentDraftScore(recipe.Declaration, definition.Name, notes, bars)
		audio, err := audition.Render(source, instrumentpack.GraphSampleRate, bars, 0)
		if err != nil {
			return nil, err
		}
		if len(audio.Left) < frames || len(audio.Right) < frames {
			return nil, fmt.Errorf("the graph render ended before its expected %d frames", frames)
		}
		audio.Left, audio.Right = audio.Left[:frames], audio.Right[:frames]
		return padsampler.WAV(audio)
	}, nil
}
