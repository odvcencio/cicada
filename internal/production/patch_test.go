package production

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestReadPatch(t *testing.T) {
	src := Presets[0]
	src.Title = "My own keys"
	src.ID = "my-keys"
	src.Notes = []Note{{2, 4, 41, 86}, {8, 9, 56, 77}}
	data, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := ZIP(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range [][]byte{data, zipped} {
		dst, err := ReadPatch(bytes.NewReader(file))
		if err != nil || !reflect.DeepEqual(src, dst) {
			t.Fatalf("patch round trip: %+v, %v", dst, err)
		}
	}
	for _, names := range [][]string{{"../patch.json"}, {"patch.json", "patch.json"}, {"main.cicada"}, {"patch.json"}} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, name := range names {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if len(names) == 1 && name == "patch.json" {
				if _, err := w.Write(bytes.Repeat([]byte(" "), MaxPatchBytes+1)); err != nil {
					t.Fatal(err)
				}
			} else if _, err := w.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPatch(&buf); err == nil {
			t.Fatal("accepted missing, duplicate or oversized patch")
		}
	}
}
