package schedule

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"weak"

	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/kernel/voice/sample"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func reverseProject(t *testing.T, clips string) (*project.Project, string) {
	t.Helper()
	dir := t.TempDir()
	data := testwav.Bytes(48000, 2, 16, 4800, 1)
	for i := 0; i < 4800; i++ {
		v := uint16(int16(i*5 - 12000))
		binary.LittleEndian.PutUint16(data[44+i*4:], v)
		binary.LittleEndian.PutUint16(data[44+i*4+2:], v)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.wav"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`cicada 2
tempo 120
asset a "a.wav" { sha256 = "%x" format = wav frames = 4800 rate = 48000Hz channels = 2 }
%s
track vox audio {}
arrange {
 place one vox r1 { at = 0ticks length = 480ticks }
 place two vox r2 { at = 480ticks length = 480ticks }
 marker end { at = 960ticks }
}
`, sha256.Sum256(data), clips)
	score, ds := notation.Parse([]byte(source))
	p, more := project.FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	return p, dir
}

func TestReverseClipsDecodeEachAssetOnce(t *testing.T) {
	reads := 0
	loadRegion = func(dir string, a project.Asset, start, end int64, key int, loop bool) (r sample.Region, err error) {
		reads++
		return sampleasset.LoadRegion(dir, a, start, end, key, loop)
	}
	defer func() { loadRegion = sampleasset.LoadRegion }()
	p, dir := reverseProject(t, "clip r1 a { start = 0frames end = 1000frames reverse = on }\nclip r2 a { start = 2000frames end = 3000frames reverse = on }")
	cfg, err := Compile(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 { // the asset's own load does not use the hook
		t.Fatalf("%d reversal decodes, want 1 for both regions", reads)
	}
	if len(cfg.Assets) != 3 {
		t.Fatalf("%d assets, want the original and two reversed regions", len(cfg.Assets))
	}
	for i, c := range []struct{ asset, start int }{{1, 0}, {2, 2000}} {
		got := cfg.Assets[c.asset].Left
		if len(got) != 1000 {
			t.Fatalf("reversed region %d has %d frames", i, len(got))
		}
		for j, v := range got {
			want := float32(int16((c.start+999-j)*5-12000)) / 32768
			if v != want {
				t.Fatalf("region %d frame %d: %g, want %g", i, j, v, want)
			}
		}
	}
}

func TestReverseClipsRefuseATableMismatch(t *testing.T) {
	p, dir := reverseProject(t, "clip r1 a { start = 0frames end = 1000frames reverse = on }\nclip r2 a { start = 2000frames end = 3000frames }")
	cfg, err := Compile(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Clips = cfg.Clips[:1]
	if err := reverseClips(&cfg, p, dir, 0); err == nil {
		t.Fatal("a clip table shorter than the plan was accepted")
	}
}

// Reversal holds one asset's decode at a time: when the second asset is read,
// the first asset's decode is unreachable.
func TestReverseClipsDoNotHoldEveryDecode(t *testing.T) {
	dir := t.TempDir()
	declarations := ""
	for _, name := range []string{"a", "b"} {
		data := testwav.Bytes(48000, 2, 16, 4800, 1)
		binary.LittleEndian.PutUint16(data[44:], uint16(len(name)))
		if err := os.WriteFile(filepath.Join(dir, name+".wav"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		declarations += fmt.Sprintf("asset %s \"%s.wav\" { sha256 = \"%x\" format = wav frames = 4800 rate = 48000Hz channels = 2 }\n", name, name, sha256.Sum256(data))
	}
	source := `cicada 2
tempo 120
` + declarations + `clip r1 a { start = 0frames end = 1000frames reverse = on }
clip r2 b { start = 0frames end = 1000frames reverse = on }
clip r3 a { start = 2000frames end = 3000frames reverse = on }
track vox audio {}
arrange {
 place one vox r1 { at = 0ticks length = 480ticks }
 place two vox r2 { at = 480ticks length = 480ticks }
 place three vox r3 { at = 960ticks length = 480ticks }
 marker end { at = 1440ticks }
}
`
	score, ds := notation.Parse([]byte(source))
	p, more := project.FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	var first weak.Pointer[float32]
	reads := 0
	loadRegion = func(dir string, a project.Asset, start, end int64, key int, loop bool) (sample.Region, error) {
		r, err := sampleasset.LoadRegion(dir, a, start, end, key, loop)
		reads++
		switch reads {
		case 1:
			first = weak.Make(&r.Left[0])
		case 2:
			for i := 0; i < 3; i++ {
				runtime.GC()
			}
			if first.Value() != nil {
				t.Error("the first asset's decode is still held when the second is read")
			}
		}
		return r, err
	}
	defer func() { loadRegion = sampleasset.LoadRegion }()
	cfg, err := Compile(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	// Asset a decodes once for both of its regions, then asset b.
	if reads != 2 || len(cfg.Assets) != 5 {
		t.Fatalf("%d decodes and %d assets, want 2 and 5", reads, len(cfg.Assets))
	}
}
