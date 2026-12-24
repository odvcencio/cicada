package audioasset

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const (
	recipeChunkID = "cicr"
	recipeSchema  = "cicada.recipe.v1"
	maxRecipeSize = 1 << 20
)

type recipeDocument struct {
	Schema   string          `json:"schema"`
	Kind     string          `json:"kind"`
	Settings json.RawMessage `json:"settings"`
}

// WithRecipe appends editable generation settings to a stereo WAV as a private
// RIFF chunk. The input bytes and audio payload are never modified.
func WithRecipe(wav []byte, kind string, settings any) ([]byte, error) {
	if !validRecipeKind(kind) {
		return nil, fmt.Errorf("unsupported recipe kind %q (want foley, vocoder, or vocal)", kind)
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("encode recipe settings: %w", err)
	}
	if !isJSONObject(settingsJSON) {
		return nil, fmt.Errorf("recipe settings must be a JSON object")
	}
	encoded, err := json.Marshal(recipeDocument{Schema: recipeSchema, Kind: kind, Settings: settingsJSON})
	if err != nil {
		return nil, fmt.Errorf("encode recipe: %w", err)
	}
	if len(encoded) > maxRecipeSize {
		return nil, fmt.Errorf("recipe JSON exceeds %d-byte limit", maxRecipeSize)
	}

	layout, err := ReadWAVLayout(bytes.NewReader(wav))
	if err != nil {
		return nil, fmt.Errorf("inspect WAV for recipe: %w", err)
	}
	if layout.Header.Channels != 2 {
		return nil, fmt.Errorf("recipe metadata requires stereo WAV (got %d channels)", layout.Header.Channels)
	}
	for _, chunk := range layout.Chunks {
		if chunk.ID == recipeChunkID {
			return nil, fmt.Errorf("WAV already contains a %q recipe chunk", recipeChunkID)
		}
	}

	pad := len(encoded) & 1
	added := uint64(8 + len(encoded) + pad)
	maxRIFFSize := uint64(^uint32(0))
	if uint64(len(wav))+added-8 > maxRIFFSize {
		return nil, fmt.Errorf("WAV with recipe exceeds RIFF size limit")
	}
	maxInt := uint64(^uint(0) >> 1)
	if uint64(len(wav))+added > maxInt {
		return nil, fmt.Errorf("WAV with recipe exceeds platform allocation limit")
	}
	out := make([]byte, len(wav), len(wav)+int(added))
	copy(out, wav)
	out = append(out, recipeChunkID...)
	var chunkSize [4]byte
	binary.LittleEndian.PutUint32(chunkSize[:], uint32(len(encoded)))
	out = append(out, chunkSize[:]...)
	out = append(out, encoded...)
	if pad != 0 {
		out = append(out, 0)
	}
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out, nil
}

// ReadRecipe finds and validates the private recipe chunk in a stereo WAV.
func ReadRecipe(r io.ReadSeeker) (kind string, settings json.RawMessage, err error) {
	layout, err := ReadWAVLayout(r)
	if err != nil {
		return "", nil, fmt.Errorf("inspect WAV recipe: %w", err)
	}
	if layout.Header.Channels != 2 {
		return "", nil, fmt.Errorf("recipe metadata requires stereo WAV (got %d channels)", layout.Header.Channels)
	}
	var recipeChunk *Chunk
	for i := range layout.Chunks {
		if layout.Chunks[i].ID != recipeChunkID {
			continue
		}
		if recipeChunk != nil {
			return "", nil, fmt.Errorf("WAV contains multiple %q recipe chunks", recipeChunkID)
		}
		recipeChunk = &layout.Chunks[i]
	}
	if recipeChunk == nil {
		return "", nil, fmt.Errorf("WAV has no %q recipe chunk", recipeChunkID)
	}
	if recipeChunk.Size > maxRecipeSize {
		return "", nil, fmt.Errorf("recipe chunk exceeds %d-byte limit", maxRecipeSize)
	}
	if _, err := r.Seek(recipeChunk.Offset+8, io.SeekStart); err != nil {
		return "", nil, fmt.Errorf("seek to WAV recipe: %w", err)
	}
	payload := make([]byte, int(recipeChunk.Size))
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", nil, fmt.Errorf("read WAV recipe: %w", err)
	}
	var document recipeDocument
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return "", nil, fmt.Errorf("decode WAV recipe JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return "", nil, fmt.Errorf("decode WAV recipe JSON: trailing value")
		}
		return "", nil, fmt.Errorf("decode WAV recipe JSON trailing data: %w", err)
	}
	if document.Schema != recipeSchema {
		return "", nil, fmt.Errorf("unsupported recipe schema %q", document.Schema)
	}
	if !validRecipeKind(document.Kind) {
		return "", nil, fmt.Errorf("unsupported recipe kind %q", document.Kind)
	}
	if !isJSONObject(document.Settings) {
		return "", nil, fmt.Errorf("recipe settings must be a JSON object")
	}
	return document.Kind, append(json.RawMessage(nil), document.Settings...), nil
}

func validRecipeKind(kind string) bool {
	return kind == "foley" || kind == "vocoder" || kind == "vocal"
}

func isJSONObject(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return false
	}
	var object map[string]json.RawMessage
	return json.Unmarshal(trimmed, &object) == nil && object != nil
}
