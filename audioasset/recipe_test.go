package audioasset

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
)

func TestWithRecipeStereoRoundTripPreservesAudio(t *testing.T) {
	wav := testwav.Bytes(48000, 2, 24, 24, 1)
	original := bytes.Clone(wav)
	settings := map[string]any{"seed": 17, "duration": 1.25, "nested": map[string]any{"enabled": true}}
	got, err := WithRecipe(wav, "foley", settings)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wav, original) {
		t.Fatal("WithRecipe modified its input")
	}
	layout, err := ReadWAVLayout(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if layout.Header.Channels != 2 || !bytes.Equal(got[layout.Header.DataOffset:layout.Header.DataOffset+layout.Header.DataBytes], original[layout.Header.DataOffset:layout.Header.DataOffset+layout.Header.DataBytes]) {
		t.Fatal("recipe changed stereo sample bytes")
	}
	kind, raw, err := ReadRecipe(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if kind != "foley" || decoded["seed"] != float64(17) || decoded["duration"] != 1.25 {
		t.Fatalf("recipe round trip: kind=%q settings=%s", kind, raw)
	}
	if _, err := WithRecipe(got, "vocal", settings); err == nil {
		t.Fatal("WithRecipe replaced an existing recipe chunk")
	}
}

func TestWithRecipeOddChunkPayloadIsPadded(t *testing.T) {
	wav := testwav.Bytes(48000, 2, 16, 24, 1)
	var tagged []byte
	var chunk Chunk
	for n := 0; n < 32; n++ {
		var err error
		tagged, err = WithRecipe(wav, "vocoder", map[string]any{"padding": strings.Repeat("x", n)})
		if err != nil {
			t.Fatal(err)
		}
		layout, err := ReadWAVLayout(bytes.NewReader(tagged))
		if err != nil {
			t.Fatal(err)
		}
		for _, candidate := range layout.Chunks {
			if candidate.ID == recipeChunkID {
				chunk = candidate
			}
		}
		if chunk.Size%2 == 1 {
			break
		}
	}
	if chunk.ID != recipeChunkID || chunk.Size%2 != 1 {
		t.Fatal("could not construct odd-sized recipe JSON test payload")
	}
	if tagged[chunk.Offset+8+chunk.Size] != 0 {
		t.Fatal("odd recipe chunk is missing its zero pad byte")
	}
	if _, _, err := ReadRecipe(bytes.NewReader(tagged)); err != nil {
		t.Fatalf("read padded recipe: %v", err)
	}
}

func TestReadRecipeRejectsMalformedChunks(t *testing.T) {
	base := testwav.Bytes(48000, 2, 16, 24, 1)
	appendRecipe := func(payload string) []byte {
		out := bytes.Clone(base)
		out = append(out, recipeChunkID...)
		var size [4]byte
		binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
		out = append(out, size[:]...)
		out = append(out, payload...)
		if len(payload)%2 != 0 {
			out = append(out, 0)
		}
		binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
		return out
	}
	cases := map[string][]byte{
		"invalid JSON":        appendRecipe("{"),
		"wrong schema":        appendRecipe(`{"schema":"other","kind":"foley","settings":{}}`),
		"unsupported kind":    appendRecipe(`{"schema":"cicada.recipe.v1","kind":"other","settings":{}}`),
		"settings not object": appendRecipe(`{"schema":"cicada.recipe.v1","kind":"foley","settings":[]}`),
		"unknown field":       appendRecipe(`{"schema":"cicada.recipe.v1","kind":"foley","settings":{},"extra":1}`),
	}
	for name, wav := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ReadRecipe(bytes.NewReader(wav)); err == nil {
				t.Fatal("accepted malformed recipe")
			}
		})
	}

	valid, err := WithRecipe(base, "vocal", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	layout, err := ReadWAVLayout(bytes.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	for _, chunk := range layout.Chunks {
		if chunk.ID == recipeChunkID {
			payload = bytes.Clone(valid[chunk.Offset+8 : chunk.Offset+8+chunk.Size])
		}
	}
	duplicate := appendRecipe(string(payload))
	duplicate = append(duplicate, recipeChunkID...)
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	duplicate = append(duplicate, size[:]...)
	duplicate = append(duplicate, payload...)
	if len(payload)%2 != 0 {
		duplicate = append(duplicate, 0)
	}
	binary.LittleEndian.PutUint32(duplicate[4:8], uint32(len(duplicate)-8))
	if _, _, err := ReadRecipe(bytes.NewReader(duplicate)); err == nil {
		t.Fatal("accepted duplicate recipe chunks")
	}
}

func TestWithRecipeRejectsInvalidInputs(t *testing.T) {
	stereo := testwav.Bytes(48000, 2, 16, 24, 1)
	mono := testwav.Bytes(48000, 1, 16, 24, 1)
	for _, test := range []struct {
		name     string
		wav      []byte
		kind     string
		settings any
	}{
		{"mono", mono, "foley", map[string]any{}},
		{"unsupported kind", stereo, "other", map[string]any{}},
		{"non-object settings", stereo, "foley", []int{1}},
		{"oversized settings", stereo, "foley", map[string]any{"data": strings.Repeat("x", maxRecipeSize)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := WithRecipe(test.wav, test.kind, test.settings); err == nil {
				t.Fatal("accepted invalid recipe input")
			}
		})
	}
}

func TestReadRecipeRejectsOversizedChunk(t *testing.T) {
	wav := testwav.Bytes(48000, 2, 16, 24, 1)
	payload := make([]byte, maxRecipeSize+1)
	wav = append(wav, recipeChunkID...)
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	wav = append(wav, size[:]...)
	wav = append(wav, payload...)
	if len(payload)%2 != 0 {
		wav = append(wav, 0)
	}
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	if _, _, err := ReadRecipe(bytes.NewReader(wav)); err == nil {
		t.Fatal("accepted oversized recipe chunk")
	}
}
