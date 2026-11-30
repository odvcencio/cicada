package recording

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"m31labs.dev/cicada/host/instrumentpack"
)

func TestSFZPreservesTimingAndSampleRegions(t *testing.T) {
	wav := EncodeWAV(make([]float32, 960), 48000)
	files := fstest.MapFS{
		"piano/map.sfz": {Data: []byte(`<control> default_path=Samples/
<group> lokey=a3 hikey=e4 pitch_keycenter=c4 loop_mode=no_loop
<region> sample=soft take.wav hivel=63 offset=4 end=899
<region> sample=loud.wav lovel=64
`)},
		"piano/Samples/soft take.wav": {Data: wav},
		"piano/Samples/loud.wav":      {Data: wav},
	}
	p, err := BuildSFZ(files, "piano/map.sfz", "grand")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Manifest.Zones[0]; got.Root != 60 || got.KeyLow != 57 || got.KeyHigh != 64 ||
		got.VelocityHigh != 63 || got.Start != 4 || got.End != 900 {
		t.Fatalf("wrong soft sample map: %+v", got)
	}
	dir := filepath.Join(t.TempDir(), "samples")
	if err := p.Write(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := instrumentpack.Load(dir, "manifest.json", p.Pin); err != nil {
		t.Fatal(err)
	}
	again, err := BuildSFZ(files, "piano/map.sfz", "grand")
	if err != nil || p.Pin != again.Pin {
		t.Fatalf("same inputs must make the same pinned pack: %v", err)
	}
}

func TestSFZReportsUnsupportedMappings(t *testing.T) {
	for _, c := range []struct{ source, want string }{
		{"#include \"other.sfz\"\n<region> sample=take.wav", "#include"},
		{"<group> cutoff=1200 <region> sample=take.wav", "cutoff"},
		{"<region> sample=../outside.wav", "relative WAV"},
		{"<region> sample=take.wav loop_mode=loop_sustain", "loop_sustain"},
	} {
		files := fstest.MapFS{"map.sfz": &fstest.MapFile{Data: []byte(c.source), Mode: fs.FileMode(0644)}}
		if _, err := BuildSFZ(files, "map.sfz", "grand"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: got %v, want %q", c.source, err, c.want)
		}
	}
}
