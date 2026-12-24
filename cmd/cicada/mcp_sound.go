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
	fields := map[string]any{"action": map[string]any{"enum": []string{"calibration", "wingbeat", "status", "record", "keep", "discard", "presets", "plan_morph", "morph", "new_macro", "rack", "plugins", "inspect_plugin", "load_plugin", "load_preset", "save_preset", "add_insert", "move_insert", "remove_insert", "set_param", "bypass", "restart", "load_rack", "save_rack", "close_rack", "forget_rack", "rack_files", "export_rack", "plan_import", "import_rack", "restore_binding", "forget", "bind", "plan_bind", "bind_presets", "print", "unbind"}}, "replace": map[string]any{"type": "boolean"}}
	fields["bypass"] = map[string]any{"type": "boolean"}
	fields["resolve"] = map[string]any{"type": "object"}
	fields["library"] = map[string]any{"type": "boolean"}
	fields["resume"] = map[string]any{"type": "boolean"}
	fields["revision"], fields["source_revision"] = mcpRevisionProperty, mcpSourceRevisionProperty
	fields["request_id"], fields["generation"] = mcpRequestIDProperty, mcpGenerationProperty
	for _, name := range []string{"profile_id", "score", "studio_url", "plan_id", "macro", "rack_id", "binding_id", "plugin_key", "plugin_id", "mode", "query", "preset", "take_id", "track", "preset_a", "preset_b"} {
		fields[name] = map[string]any{"type": "string"}
	}
	fields["part_seconds"] = map[string]any{"type": "number", "minimum": 0, "multipleOf": 0.5}
	fields["input"] = map[string]any{"type": "string"}
	fields["input_gain"] = map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 2}
	fields["position"] = map[string]any{"type": "number", "minimum": 0, "maximum": 1}
	fields["smooth_ms"] = map[string]any{"type": "number", "minimum": 0, "maximum": 10000}
	fields["curve"] = map[string]any{"enum": []string{"linear", "exp"}}
	for _, name := range []string{"slot_generation", "insert_id", "param_id", "step"} {
		fields[name] = map[string]any{"type": "integer"}
	}
	for _, name := range []string{"from", "to", "value"} {
		fields[name] = map[string]any{"type": "number"}
	}
	return mcpTool{mcpwire.Tool{Name: "studio_sound", Title: "Perform in Studio", Description: "Macros, racks, calibration and Wingbeat." + mcpCapNote, InputSchema: inputSchema(fields), OutputSchema: mcpOutputSchema(nil, studioSoundDocument{Schema: studioSoundSchema}), Annotations: readWrite()}, mcpStudioSound, studioSoundSchema, "inspect one macro or track"}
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
