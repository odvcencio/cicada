package production

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

const codePrefix = "cicada:patch:1:"

// ShareCode packages only the portable patch. No project paths or owner
// credentials travel with a sound.
func ShareCode(p Patch) (string, error) {
	if err := Validate(p); err != nil {
		return "", fmt.Errorf("this patch can't be shared until its issues are fixed: %w", err)
	}

	data, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("couldn't prepare this patch for sharing: %w", err)
	}
	if len(data) > MaxPatchBytes {
		return "", fmt.Errorf("this patch is too large to share (the limit is %d bytes). Try trimming its notes or description", MaxPatchBytes)
	}

	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(data); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("couldn't finish compressing this patch for sharing: %w", err)
	}

	encodedLen := base64.RawURLEncoding.EncodedLen(compressed.Len())
	if len(codePrefix)+encodedLen > MaxPatchBytes {
		return "", fmt.Errorf("the share code would exceed the %d-byte limit. Try shortening the patch's title or description", MaxPatchBytes)
	}

	return codePrefix + base64.RawURLEncoding.EncodeToString(compressed.Bytes()), nil
}

func readCode(b []byte) ([]byte, error) {
	if len(b) > MaxPatchBytes {
		return nil, fmt.Errorf("the share code is larger than the %d-byte limit", MaxPatchBytes)
	}
	if !bytes.HasPrefix(b, []byte(codePrefix)) {
		return nil, fmt.Errorf("this isn't a Cicada patch code. Start with %q", codePrefix)
	}

	text := string(b[len(codePrefix):])
	if text == "" {
		return nil, fmt.Errorf("the Cicada share code is incomplete")
	}

	compressed, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("the share code's text is damaged or incomplete: %w", err)
	}
	if len(compressed) == 0 {
		return nil, fmt.Errorf("the share code has no compressed patch data")
	}

	// bytes.Reader implements io.ByteReader, so zlib won't buffer away bytes
	// that need to be checked for trailing data.
	source := bytes.NewReader(compressed)
	zr, err := zlib.NewReader(source)
	if err != nil {
		return nil, fmt.Errorf("the share code doesn't contain a valid compressed patch: %w", err)
	}

	data, err := readLimited(zr)
	if err != nil {
		_ = zr.Close()
		return nil, fmt.Errorf("could not unpack this patch code: %w", err)
	}
	if err := zr.Close(); err != nil {
		return nil, fmt.Errorf("couldn't finish reading the shared patch: %w", err)
	}
	if source.Len() != 0 {
		return nil, fmt.Errorf("the share code has extra data after the compressed patch")
	}

	return data, nil
}

// Remix replaces one component while retaining the receiving performance and mix.
func Remix(base, donor Patch, part string) (Patch, error) {
	if err := Validate(base); err != nil {
		return Patch{}, fmt.Errorf("base patch: %w", err)
	}
	if err := Validate(donor); err != nil {
		return Patch{}, fmt.Errorf("donor patch: %w", err)
	}
	if part != "voice" && part != "rack" {
		return Patch{}, fmt.Errorf("unknown remix part %q (want voice or rack)", part)
	}

	out, src := base, donor
	switch part {
	case "voice":
		out.Instrument, out.Synth = src.Instrument, src.Synth
		out.Colour, out.Motion = src.Colour, src.Motion
		out.AttackMS, out.ReleaseMS = src.AttackMS, src.ReleaseMS
	case "rack":
		out.Chain, out.Inserts, out.Rack = src.Chain, src.Inserts, src.Rack
		out.DelayDB, out.PlateDB = src.DelayDB, src.PlateDB
	}
	if err := Validate(out); err != nil {
		return Patch{}, fmt.Errorf("remixed %s patch: %w", part, err)
	}
	out.Notes = slices.Clone(out.Notes)
	out.Inserts = slices.Clone(out.Inserts)
	if out.Synth != nil {
		v := *out.Synth
		v.Sources = slices.Clone(v.Sources)
		out.Synth = &v
	}
	out.Rack = slices.Clone(out.Rack)
	for i := range out.Rack {
		out.Rack[i].Values = maps.Clone(out.Rack[i].Values)
	}
	return out, nil
}
