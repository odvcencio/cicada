package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"m31labs.dev/cicada/internal/mcpwire"
)

const studioSoundSchema = "cicada.studio_sound.v1"

type studioSoundDocument struct {
	Schema string          `json:"schema"`
	Action string          `json:"action"`
	Result json.RawMessage `json:"result"`
}

func soundTool() mcpTool {
	fields := map[string]any{"action": map[string]any{"enum": []string{"status", "record", "keep", "discard", "presets", "plan_morph", "morph", "new_macro"}}, "replace": map[string]any{"type": "boolean"}}
	for _, name := range []string{"score", "studio_url", "revision", "source_revision", "request_id", "generation", "macro", "take_id", "track", "preset_a", "preset_b"} {
		fields[name] = map[string]any{"type": "string"}
	}
	fields["position"] = map[string]any{"type": "number", "minimum": 0, "maximum": 1}
	fields["smooth_ms"] = map[string]any{"type": "number", "minimum": 0, "maximum": 10000}
	return mcpTool{mcpwire.Tool{Name: "studio_sound", Title: "Perform in Studio", Description: "Record macros. Preview preset pairs with plan_morph. Saves need four preconditions." + mcpCapNote, InputSchema: inputSchema(fields), OutputSchema: mcpOutputSchema(nil, studioSoundDocument{Schema: studioSoundSchema}), Annotations: readWrite()}, mcpStudioSound, studioSoundSchema, "inspect one macro or track"}
}

func mcpStudioSound(arguments json.RawMessage) (any, bool) {
	var in struct {
		studioTarget
		soundRequest
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(studioSoundSchema, "usage", err)
	}
	if in.Action == "" {
		return mcpRefusal(studioSoundSchema, "usage", fmt.Errorf("choose a sound action"))
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(studioSoundSchema, code, err)
	}
	status, _, data, err := studioBridgeDo(http.MethodPost, base, "/api/sound", in.SourceRevision, in.soundRequest)
	if err != nil {
		return mcpRefusal(studioSoundSchema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(studioSoundSchema, status, data)
	}
	if !json.Valid(data) {
		return mcpRefusal(studioSoundSchema, "invalid_response", fmt.Errorf("expected a Studio sound reply"))
	}
	return studioSoundDocument{Schema: studioSoundSchema, Action: in.Action, Result: data}, false
}
