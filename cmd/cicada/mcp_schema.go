package main

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/project"
)

// mcpOutputSchema is a tool's output schema, built from the Go types of the
// documents it returns, so it names every field the result can hold and
// cannot fall behind them: each field's JSON name and type, nested objects
// and arrays, and the descriptions in notes, keyed by the field's dotted path
// in the document (scores.diagnostics.start.line), which give units and
// meanings the names do not. Each document's schema field is a constant, and
// a refusal (error, with code and message) fits every one. With several
// documents the result is any of them.
func mcpOutputSchema(notes map[string]string, documents ...any) json.RawMessage {
	var branches []map[string]any
	for _, document := range documents {
		value := reflect.ValueOf(document)
		root := schemaOfType(value.Type(), "", notes, map[reflect.Type]bool{})
		properties := root["properties"].(map[string]any)
		properties["schema"] = map[string]any{"const": value.FieldByName("Schema").String()}
		if _, ok := properties["error"]; !ok {
			properties["error"] = schemaOfType(reflect.TypeOf(jsonError{}), "error", notes, map[reflect.Type]bool{})
		}
		root["required"] = []string{"schema"}
		branches = append(branches, root)
	}
	schema := branches[0]
	if len(branches) > 1 {
		schema = map[string]any{"type": "object", "anyOf": branches}
	}
	shareSchemaObjects(schema)
	data, _ := json.Marshal(schema)
	return data
}

// shareSchemaObjects keeps the tool list small without dropping fields.
// Compare entire objects (including descriptions and nullability) before
// walking children. On the second use, move the first to a local definition.
// Sorted traversal keeps the reference names stable across processes.
func shareSchemaObjects(root map[string]any) {
	first := map[string]map[string]any{}
	defs := map[string]any{}
	var visit func(map[string]any)
	visit = func(s map[string]any) {
		if items, ok := s["items"].(map[string]any); ok {
			visit(items)
		}
		if branches, ok := s["anyOf"].([]map[string]any); ok {
			for _, branch := range branches {
				visit(branch)
			}
		}
		fields, ok := s["properties"].(map[string]any)
		if !ok {
			return
		}
		raw, _ := json.Marshal(s)
		key := string(raw)
		if prior := first[key]; prior != nil {
			if prior["$ref"] == nil {
				id := strconv.Itoa(len(defs))
				defs[id] = maps.Clone(prior)
				clear(prior)
				prior["$ref"] = "#/$defs/" + id
			}
			clear(s)
			s["$ref"] = prior["$ref"]
			return
		}
		first[key] = s
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			visit(fields[name].(map[string]any))
		}
	}
	visit(root)
	if len(defs) > 0 {
		root["$defs"] = defs
	}
}

var rawMessageType = reflect.TypeOf(json.RawMessage{})

// schemaOfType is the schema of one Go type at path. A field without
// omitempty whose Go value can be nil (a pointer, slice or map) may be null.
// A type that contains itself is an object below its first level.
func schemaOfType(t reflect.Type, path string, notes map[string]string, open map[reflect.Type]bool) map[string]any {
	schema := map[string]any{}
	switch {
	case t == rawMessageType || t.Kind() == reflect.Interface:
		// Any JSON value: the compiled meaning of a score, an example intent.
	case t.Kind() == reflect.Pointer:
		return schemaOfType(t.Elem(), path, notes, open)
	case t.Kind() == reflect.String:
		schema["type"] = "string"
	case t.Kind() == reflect.Bool:
		schema["type"] = "boolean"
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		schema["type"] = "integer"
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		schema["type"] = "number"
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		schema["type"] = "array"
		elem := schemaOfType(t.Elem(), path, notes, open)
		if t.Elem().Kind() == reflect.Pointer {
			if kind, ok := elem["type"].(string); ok {
				elem["type"] = []string{kind, "null"}
			}
		}
		schema["items"] = elem
	case t.Kind() == reflect.Map:
		schema["type"] = "object"
	case t.Kind() == reflect.Struct && open[t]:
		schema["type"] = "object"
	case t.Kind() == reflect.Struct:
		open[t] = true
		properties := map[string]any{}
		addFields(t, path, notes, open, properties)
		delete(open, t)
		schema["type"], schema["properties"], schema["additionalProperties"] = "object", properties, false
	}
	if note := notes[path]; note != "" {
		schema["description"] = note
	}
	return schema
}

// addFields adds the JSON fields of struct type t, and of the structs it
// embeds, to properties.
func addFields(t reflect.Type, path string, notes map[string]string, open map[reflect.Type]bool, properties map[string]any) {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		name, options, _ := strings.Cut(tag, ",")
		if tag == "-" || !field.IsExported() && !field.Anonymous {
			continue
		}
		if field.Anonymous && name == "" {
			embedded := field.Type
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				addFields(embedded, path, notes, open, properties)
				continue
			}
		}
		if name == "" {
			name = field.Name
		}
		at := name
		if path != "" {
			at = path + "." + name
		}
		schema := schemaOfType(field.Type, at, notes, open)
		kind := field.Type.Kind()
		if !strings.Contains(options, "omitempty") && (kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Map) && field.Type != rawMessageType {
			if kind, ok := schema["type"].(string); ok {
				schema["type"] = []string{kind, "null"}
			}
		}
		properties[name] = schema
	}
}

// The notes of each tool's documents: units, ranges and meanings that the
// field names do not carry.
var (
	mcpPositionNotes = map[string]string{
		"line": "from 1", "column": "from 1, in Unicode characters", "offset": "bytes from the start of the file, from 0",
	}
	mcpCheckNotes = withPositions(map[string]string{
		"errors":                                 "error diagnostics across the scores",
		"scores.revision":                        "SHA-256 of the score's bytes in hex; the revision cicada apply checks",
		"scores.source_revision":                 "project revision over the score files, manifest and imported library definitions (sample payloads excluded); send it as source_revision to apply to refuse a changed project",
		"scores.file_revisions.path":             "project source file (or the manifest), relative to the project folder",
		"scores.file_revisions.revision":         "SHA-256 of that file's bytes in hex; send file_revisions back as revisions to apply",
		"scores.diagnostics.severity":            "error or warning",
		"scores.diagnostics.hint":                "advice in words",
		"scores.diagnostics.fix":                 "a repair proven on the score at fix.revision",
		"scores.wam2_profile.midi_track":         "ID of the track selected for live MIDI notes",
		"scores.wam2_profile.images":             "encoded bytes per image, keyed by sample rate in Hz",
		"scores.browser_profile.image_bytes":     "bytes",
		"scores.browser_profile.max_image_bytes": "bytes",
		"scores.packs.velocity_law":              "recorded or velocity/127",
	}, "scores.diagnostics.start", "scores.diagnostics.end", "scores.diagnostics.related")
	mcpSongNotes = map[string]string{
		"revision":        "SHA-256 of the score's bytes in hex",
		"scores.revision": "SHA-256 of the score's bytes in hex",
		"symbols.line":    "from 1",
		"symbols.column":  "from 1",
		"structure":       "the compiled meaning as semantic JSON",
	}
	mcpIntentsNotes = map[string]string{
		"envelope_version":      "the version field of an apply envelope",
		"intents.fields.unit":   "the unit of a number, such as dB or Hz",
		"intents.fields.values": "the values the field takes",
		"intents.reasons":       "reason codes of this intent's refusals",
	}
	mcpExplainNotes = map[string]string{
		"diagnostics.severities": "error, warning or both",
		"diagnostics.scopes":     "where the code is reported: score, command, studio or edit",
		"unit":                   "the unit of the field's value",
		"fields.unit":            "the unit of the field's value",
	}
	mcpLibraryNotes = map[string]string{
		"library.root":   "where the library resolves, relative to the root; empty for the user library",
		"library.sha256": "SHA-256 of the library's content",
	}
)

// withPositions adds the position notes under each prefix.
func withPositions(notes map[string]string, prefixes ...string) map[string]string {
	for _, prefix := range prefixes {
		for field, note := range mcpPositionNotes {
			notes[prefix+"."+field] = note
		}
	}
	return notes
}

// The documents each tool returns, for their output schemas.
type (
	mcpExplainOperation struct {
		Schema string `json:"schema"`
		instrument.OperationInfo
	}
	mcpExplainField struct {
		Schema string `json:"schema"`
		project.Field
	}
	mcpExplainConstruct struct {
		Schema    string                  `json:"schema"`
		Construct project.ConstructRecord `json:"construct"`
		Fields    []project.Field         `json:"fields"`
	}
)

// mcpParamsSchema describes both catalog responses and their refusals.
func mcpParamsSchema() json.RawMessage {
	return mcpOutputSchema(nil, paramsIndexDocument{Schema: paramsIndexSchema}, paramsDocument{Schema: paramsSchema})
}

// The output schemas of the song, check, intents, explain and library tools.

func mcpSongSchema() json.RawMessage {
	return mcpOutputSchema(mcpSongNotes, songDocument{Schema: songSchema})
}

func mcpCheckSchema() json.RawMessage {
	return mcpOutputSchema(mcpCheckNotes, checkDocument{Schema: checkSchema})
}

func mcpIntentsSchema() json.RawMessage {
	return mcpOutputSchema(mcpIntentsNotes, intentsIndexDocument{Schema: intentsIndexSchema}, intentsDocument{Schema: intentsSchema})
}

func mcpExplainSchema() json.RawMessage {
	return mcpOutputSchema(mcpExplainNotes, diagnosticsDocument{Schema: diagnosticsSchema}, mcpExplainOperation{Schema: explainSchema}, mcpExplainField{Schema: explainSchema}, mcpExplainConstruct{Schema: explainSchema})
}

func mcpLibrarySchema() json.RawMessage {
	return mcpOutputSchema(mcpLibraryNotes, libraryDocument{Schema: librarySchema})
}

func mcpNewSongSchema() json.RawMessage {
	return mcpOutputSchema(nil, newSongDocument{Schema: newSongSchema})
}

func mcpApplySchema() json.RawMessage {
	return mcpOutputSchema(nil, applyDocument{Schema: applySchema})
}

func mcpRenderSchema() json.RawMessage {
	return mcpOutputSchema(nil, renderDocument{Schema: renderSchema})
}

func mcpAuditionSchema() json.RawMessage {
	return mcpOutputSchema(nil, scoreaudition.Report{Schema: scoreaudition.Schema})
}

func mcpStudioStatusSchema() json.RawMessage {
	return mcpOutputSchema(nil, studioStatusDocument{Schema: studioStatusSchema})
}

func mcpStudioHealthSchema() json.RawMessage {
	return mcpOutputSchema(nil, studioHealthDocument{Schema: studioHealthSchema})
}

func mcpStudioProposeSchema() json.RawMessage {
	return mcpOutputSchema(nil, studioProposeDocument{Schema: studioProposeSchema})
}

func mcpStudioApplySchema() json.RawMessage {
	return mcpOutputSchema(nil, studioApplyDocument{Schema: studioApplySchema})
}
