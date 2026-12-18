package production

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const MaxPatchBytes = 1 << 20

// ReadPatch accepts one strict JSON object, paste code or Sound desk project archive.
// Read only a single root patch.json in memory. Never unpack a file or use
// score text from an archive as an edit.
func ReadPatch(r io.Reader) (Patch, error) {
	data, err := readLimited(r)
	if err != nil {
		return Patch{}, err
	}
	if code := bytes.TrimSpace(data); bytes.HasPrefix(code, []byte("cicada:")) {
		data, err = readCode(code)
		if err != nil {
			return Patch{}, err
		}
	} else if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return Patch{}, fmt.Errorf("invalid patch archive: %w", err)
		}
		var patch *zip.File
		for _, file := range z.File {
			if file.Name != "patch.json" {
				continue
			}
			if patch != nil || !file.Mode().IsRegular() {
				return Patch{}, fmt.Errorf("archive must contain one regular patch.json")
			}
			patch = file
		}
		if patch == nil {
			return Patch{}, fmt.Errorf("archive is missing patch.json")
		}
		if patch.UncompressedSize64 > MaxPatchBytes {
			return Patch{}, fmt.Errorf("patch exceeds %d bytes", MaxPatchBytes)
		}
		stream, err := patch.Open()
		if err != nil {
			return Patch{}, err
		}
		defer stream.Close()
		data, err = readLimited(stream)
		if err != nil {
			return Patch{}, err
		}
	}
	if !utf8.Valid(data) {
		return Patch{}, fmt.Errorf("patch must contain UTF-8 text")
	}
	var p Patch
	tokens := json.NewDecoder(bytes.NewReader(data))
	first, err := tokens.Token()
	if err != nil || first != json.Delim('{') {
		return p, fmt.Errorf("patch must be a JSON object")
	}
	if err := readObject(tokens, 0); err != nil {
		return p, fmt.Errorf("invalid patch: %w", err)
	}
	if _, err := tokens.Token(); err != io.EOF {
		return p, fmt.Errorf("patch contains trailing data")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return p, fmt.Errorf("invalid patch: %w", err)
	}
	if err := Validate(p); err != nil {
		return Patch{}, err
	}
	return p, nil
}

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxPatchBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPatchBytes {
		return nil, fmt.Errorf("patch exceeds %d bytes", MaxPatchBytes)
	}
	return data, nil
}

// readObject consumes the rest of an object after its opening delimiter.
func readObject(d *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("JSON nesting exceeds 64 levels")
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("expected an object key")
		}
		folded := strings.ToLower(key)
		if seen[folded] {
			return fmt.Errorf("duplicate field %q", key)
		}
		seen[folded] = true
		if err := readValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err := d.Token()
	return err
}

func readValue(d *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("JSON nesting exceeds 64 levels")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		return readObject(d, depth)
	case json.Delim('['):
		for d.More() {
			if err := readValue(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	default:
		return nil
	}
}
