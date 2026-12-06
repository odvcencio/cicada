package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"m31labs.dev/cicada/internal/buildinfo"
)

func TestVersionCommandText(t *testing.T) {
	info := buildinfo.Info{Version: "v1.2.3", Revision: "0123456789abcdef", Modified: true, Go: "go1.25", SoundRevision: 2}
	var out, errb bytes.Buffer
	if code := writeVersion(nil, info, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if want := "cicada v1.2.3 (0123456789ab+modified) sound revision 2\n"; out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}
	out.Reset()
	writeVersion(nil, buildinfo.Info{Version: "dev", SoundRevision: 2}, &out, &errb)
	if want := "cicada dev (unknown) sound revision 2\n"; out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}
}

func TestVersionCommandJSON(t *testing.T) {
	var out, errb bytes.Buffer
	if code := versionCommand([]string{"--json"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema", "version", "revision", "modified", "go", "sound_revision"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("missing %q in %s", key, out.String())
		}
	}
	if doc["schema"] != "cicada.version.v1" || doc["sound_revision"] != float64(buildinfo.SoundRevision) || doc["version"] == "" {
		t.Fatalf("bad document %s", out.String())
	}
}

func TestVersionCommandUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := versionCommand([]string{"extra"}, &out, &errb); code != 2 || errb.Len() == 0 {
		t.Fatalf("code %d stderr %q", code, errb.String())
	}
}
