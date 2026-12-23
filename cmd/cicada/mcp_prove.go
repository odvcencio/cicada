package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/mcpwire"
)

func mcpProveTool() mcpTool {
	tracks := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	tool := mcpwire.Tool{
		Name: "prove", Title: "Prove a score", Description: "Verify rhythm, melody and pitch." + mcpCapNote,
		InputSchema: inputSchema(map[string]any{
			"score": mcpScoreProperty, "from": map[string]any{"type": "integer"}, "bars": map[string]any{"type": "integer"},
			"pitch_detail": map[string]any{"type": "string", "description": "track name"},
			"unpitched":    tracks, "unmeasured": tracks, "require_measured": tracks, "strict": map[string]any{"type": "boolean"}, "cents": map[string]any{"type": "number"},
		}),
		OutputSchema: mcpOutputSchema(nil, proveDocument{Schema: proveSchema}),
		Annotations:  readOnly(),
	}
	return mcpTool{tool, mcpProve, proveSchema, "reduce bars or omit pitch_detail"}
}

func mcpProve(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score           string   `json:"score"`
		From            *int     `json:"from"`
		Bars            *int     `json:"bars"`
		PitchDetail     *string  `json:"pitch_detail"`
		Unpitched       []string `json:"unpitched"`
		Unmeasured      []string `json:"unmeasured"`
		RequireMeasured []string `json:"require_measured"`
		Strict          bool     `json:"strict"`
		Cents           *float64 `json:"cents"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(proveSchema, "usage", err)
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpRefusal(proveSchema, "path_outside_root", err)
	}
	args := []string{in.Score, "--json"}
	if in.From != nil {
		args = append(args, "--from", strconv.Itoa(*in.From))
	}
	if in.Bars != nil {
		args = append(args, "--bars", strconv.Itoa(*in.Bars))
	}
	if in.PitchDetail != nil {
		args = append(args, "--pitch-detail="+*in.PitchDetail)
	}
	if in.Cents != nil {
		args = append(args, "--cents="+trimFloat(*in.Cents))
	}
	if in.Strict {
		args = append(args, "--strict")
	}
	for _, list := range []struct {
		flag   string
		tracks []string
	}{{"--unpitched", in.Unpitched}, {"--unmeasured", in.Unmeasured}, {"--require-measured", in.RequireMeasured}} {
		for _, name := range list.tracks {
			if strings.TrimSpace(name) == "" || strings.Contains(name, ",") {
				return mcpRefusal(proveSchema, "usage", fmt.Errorf("%s needs one track name per entry", list.flag))
			}
		}
		if len(list.tracks) > 0 {
			args = append(args, list.flag+"="+strings.Join(list.tracks, ","))
		}
	}
	var stdout bytes.Buffer
	code := proveCommand(args, &stdout, io.Discard)
	// A witness is a successful measurement even when the music fails a check.
	return jsonDocument(stdout.Bytes()), code != 0 && code != proveExitNotProved
}
