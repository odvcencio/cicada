package production

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/project"
)

func TestPresetsLoadRenderAndExport(t *testing.T) {
	if len(Presets) == 0 {
		t.Fatal("no presets")
	}
	seen := map[string]bool{}
	for _, p := range Presets {
		t.Run(p.ID, func(t *testing.T) {
			if seen[p.ID] {
				t.Fatal("duplicate preset ID")
			}
			seen[p.ID] = true
			score, err := Score(p)
			if err != nil || !strings.Contains(score, "pattern phrase performance length = 7680ticks") {
				t.Fatalf("score: %v", err)
			}
			archive, err := ZIP(p)
			if err != nil {
				t.Fatal(err)
			}
			z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
			if err != nil {
				t.Fatal(err)
			}
			if len(z.File) != 4 {
				t.Fatalf("archive contains %d files", len(z.File))
			}
			root := filepath.Join(os.TempDir(), "cicada-production-test")
			files := project.MemoryFiles{Files: map[string][]byte{}}
			for _, f := range z.File {
				switch f.Name {
				case "main.cicada", "cicada.mod", "cicada.sum", "patch.json":
				default:
					t.Fatalf("unexpected archive file %q", f.Name)
				}
				r, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(r)
				closeErr := r.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("read %s: %v, %v", f.Name, err, closeErr)
				}
				files.Files[filepath.Join(root, f.Name)] = data
			}
			var restored Patch
			if err := json.Unmarshal(files.Files[filepath.Join(root, "patch.json")], &restored); err != nil || !reflect.DeepEqual(p, restored) {
				t.Fatalf("patch round trip: %v, %+v", err, restored)
			}
			loaded, ds, _, err := project.LoadScoreIn(files, filepath.Join(root, "main.cicada"), nil)
			if err != nil || loaded == nil || len(ds) != 0 {
				t.Fatalf("load pinned project: %v %+v", err, ds)
			}
			compiled, ds := project.FromScore(loaded)
			if compiled == nil || len(ds) != 0 || len(compiled.Song) != 1 || compiled.Song[0].Bars != 2 {
				t.Fatalf("expected a two-bar song: %+v %+v", compiled, ds)
			}
			if string(files.Files[filepath.Join(root, "main.cicada")]) != score {
				t.Fatal("archive score differs from editable score")
			}
			wav, err := WAV(p)
			if err != nil {
				t.Fatal(err)
			}
			header, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
			if err != nil || header.RateHz != 48000 || header.Channels != 2 || header.BitDepth != 24 || header.Frames != 2*90000+int64(math.Ceil((2+float64(p.ReleaseMS)/1000)*48000)) {
				t.Fatalf("WAV header: %+v, %v", header, err)
			}
			pcm := wav[header.DataOffset : header.DataOffset+header.DataBytes]
			audible := false
			for i := 0; i+2 < len(pcm); i += 3 {
				sample := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
				if sample&0x800000 != 0 {
					sample -= 1 << 24
				}
				if sample > 4096 || sample < -4096 {
					audible = true
					break
				}
			}
			if !audible {
				t.Fatal("render contains no audible signal")
			}
		})
	}
}

func TestDrySecondBarPlays(t *testing.T) {
	p := Presets[0]
	p.Chain, p.DelayDB, p.PlateDB = "dry", -60, -60
	p.Notes = []Note{{Step: 16, Length: 4, MIDI: 60, Velocity: 100}}
	score, err := Score(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(score, "insert =") || strings.Contains(score, "send racks.") {
		t.Fatal("dry score contains an insert or send")
	}
	wav, err := WAV(p)
	if err != nil {
		t.Fatal(err)
	}
	header, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
	if err != nil {
		t.Fatal(err)
	}
	pcm := wav[header.DataOffset : header.DataOffset+header.DataBytes]
	// At 128 BPM the second bar starts at 1.875 seconds.
	start := int(1.9*48000) * 6
	end := int(2.2*48000) * 6
	if end > len(pcm) {
		t.Fatal("WAV ends before the second bar")
	}
	for i := start; i+2 < end; i += 3 {
		sample := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
		if sample&0x800000 != 0 {
			sample -= 1 << 24
		}
		if sample > 4096 || sample < -4096 {
			return
		}
	}
	t.Fatal("second-bar note did not play")
}

func TestValidateRejectsInvalidPatches(t *testing.T) {
	if len(Presets) == 0 {
		t.Fatal("no presets")
	}
	for _, tc := range []struct {
		name string
		edit func(*Patch)
	}{
		{"id", func(p *Patch) { p.ID = "../escape" }},
		{"title", func(p *Patch) { p.Title = "bad\nscore" }},
		{"instrument", func(p *Patch) { p.Instrument = "unknown" }},
		{"chain", func(p *Patch) { p.Chain = "unknown" }},
		{"nan", func(p *Patch) { p.Colour = math.NaN() }},
		{"infinite", func(p *Patch) { p.Pan = math.Inf(1) }},
		{"level", func(p *Patch) { p.LevelDB = 1 }},
		{"send", func(p *Patch) { p.DelayDB = -61 }},
		{"attack", func(p *Patch) { p.AttackMS = 0 }},
		{"release", func(p *Patch) { p.ReleaseMS = 5001 }},
		{"empty notes", func(p *Patch) { p.Notes = nil }},
		{"gate beyond bar", func(p *Patch) { p.Notes = []Note{{31, 2, 60, 90}} }},
		{"pitch", func(p *Patch) { p.Notes = []Note{{0, 1, 128, 90}} }},
		{"velocity", func(p *Patch) { p.Notes = []Note{{0, 1, 60, 0}} }},
		{"overlapping pitch", func(p *Patch) { p.Notes = []Note{{0, 3, 60, 90}, {2, 1, 60, 90}} }},
		{"monophonic chord", func(p *Patch) { p.Instrument = "current"; p.Notes = []Note{{0, 2, 60, 90}, {0, 2, 64, 90}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Presets[0]
			tc.edit(&p)
			if err := Validate(p); err == nil {
				t.Fatal("invalid patch accepted")
			}
			if _, err := Score(p); err == nil {
				t.Fatal("invalid score generated")
			}
		})
	}
}
