package production

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPatchCodes(t *testing.T) {
	if codePrefix != "cicada:patch:1:" {
		t.Fatalf("unexpected code prefix: %q", codePrefix)
	}
	if len(Presets) == 0 {
		t.Fatal("no presets to round-trip")
	}

	encodeRaw := func(raw []byte) string {
		return codePrefix + base64.RawURLEncoding.EncodeToString(raw)
	}
	encodePayload := func(payload []byte) string {
		t.Helper()
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		if _, err := w.Write(payload); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return encodeRaw(b.Bytes())
	}

	var firstCode string
	var firstCompressed []byte
	for i, p := range Presets {
		code, err := ShareCode(p)
		if err != nil {
			t.Fatalf("preset %d: ShareCode: %v", i, err)
		}
		if !strings.HasPrefix(code, codePrefix) {
			t.Fatalf("preset %d: missing prefix: %q", i, code)
		}
		encoded := strings.TrimPrefix(code, codePrefix)
		if strings.ContainsAny(encoded, "+/=") {
			t.Fatalf("preset %d: payload is not unpadded URL-safe base64", i)
		}
		compressed, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil || base64.RawURLEncoding.EncodeToString(compressed) != encoded {
			t.Fatalf("preset %d: invalid RawURLEncoding payload: %v", i, err)
		}

		again, err := ShareCode(p)
		if err != nil {
			t.Fatalf("preset %d: second ShareCode: %v", i, err)
		}
		if again != code {
			t.Fatalf("preset %d: code is not deterministic", i)
		}

		got, err := ReadPatch(strings.NewReader(" \n\t" + code + "\r\n "))
		if err != nil {
			t.Fatalf("preset %d: ReadPatch: %v", i, err)
		}
		if !reflect.DeepEqual(got, p) {
			t.Fatalf("preset %d: round-trip mismatch", i)
		}

		if i == 0 {
			firstCode, firstCompressed = code, compressed
		}
	}

	validJSON, err := json.Marshal(Presets[0])
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(validJSON, &obj); err != nil {
		t.Fatal(err)
	}
	obj["unknownField"] = json.RawMessage("true")
	unknownJSON, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}

	corrupt := append([]byte(nil), firstCompressed...)
	corrupt[len(corrupt)-1] ^= 1
	trailing := append(append([]byte(nil), firstCompressed...), []byte("junk")...)
	tooLarge := append(bytes.Repeat([]byte(" "), int(MaxPatchBytes)+1), validJSON...)
	secondObject := append(append([]byte(nil), validJSON...), []byte("\n{}")...)

	for _, tc := range []struct {
		name string
		code string
	}{
		{"unsupported version", "cicada:patch:2:" + strings.TrimPrefix(firstCode, codePrefix)},
		{"truncated", encodeRaw(firstCompressed[:len(firstCompressed)-1])},
		{"corrupted checksum", encodeRaw(corrupt)},
		{"compressed trailing junk", encodeRaw(trailing)},
		{"decompressed size limit", encodePayload(tooLarge)},
		{"second JSON object", encodePayload(secondObject)},
		{"unknown field", encodePayload(unknownJSON)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadPatch(strings.NewReader(tc.code)); err == nil {
				t.Fatal("ReadPatch accepted invalid code")
			}
		})
	}

	invalid := Presets[0]
	invalid.Instrument = "synth"
	invalid.Synth = nil
	if _, err := ShareCode(invalid); err == nil {
		t.Fatal("ShareCode accepted an invalid patch")
	}
}
func TestRemix(t *testing.T) {
	base, donor := Blank(), Blank()
	base.Notes = Presets[0].Notes
	base.Title = "Local"
	base.LevelDB = -15
	donor.Synth.Sources[0].Wave = "saw"
	donor.Rack = []Stage{NewStage("drive")}
	donor.Colour, donor.DelayDB = 0.32, -23
	v, err := Remix(base, donor, "voice")
	if err != nil || v.Synth.Sources[0].Wave != "saw" || v.Colour != 0.32 || v.DelayDB != -60 || len(v.Rack) != 0 {
		t.Fatalf("voice: %+v %v", v, err)
	}
	v.Synth.Sources[0].Wave = "square"
	v.Notes[0] = Note{}
	r, err := Remix(base, donor, "rack")
	if err != nil || !reflect.DeepEqual(r.Rack, donor.Rack) || r.DelayDB != -23 || r.Synth.Sources[0].Wave != "sine" || r.Colour != base.Colour {
		t.Fatalf("rack: %+v %v", r, err)
	}
	r.Rack[0].Values["gain"] = 19
	if donor.Rack[0].Values["gain"] == 19 || donor.Synth.Sources[0].Wave != "saw" || base.Notes[0] == (Note{}) || r.Title != base.Title || v.LevelDB != base.LevelDB {
		t.Fatal("input alias or changed mix")
	}
	donor.Synth.Mode = "mono"
	if _, err := Remix(base, donor, "voice"); err == nil {
		t.Fatal("accepted mono synth over incompatible chord performance")
	}
}
