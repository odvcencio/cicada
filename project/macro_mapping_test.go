package project

import (
	"bytes"
	"reflect"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/notation"
)

func TestMacroFanOutSourceJSONAndImage(t *testing.T) {
	src := []byte(`cicada 2
track bass acid {}
track lead acid {}
live {
  macro bloom = 0.25 smooth 150ms
  macro bloom -> bass.cutoff 200Hz..4kHz curve exp
  macro space -> lead.pan -0.5..0.5
  macro bloom -> bass.level -8dB..-14dB
  macro bloom -> lead.cutoff 3200Hz..400Hz curve exp
}
pattern p { 1 . }
scene main { bass = p lead = p }
song { main }
`)
	read := func(data []byte) *Project {
		t.Helper()
		score, ds := notation.Parse(data)
		if len(ds) != 0 {
			t.Fatal(ds)
		}
		p, ds := FromScore(score)
		if len(ds) != 0 {
			t.Fatal(ds)
		}
		return p
	}
	p := read(src)
	if len(p.Live.Macros) != 2 || len(p.Live.Macros[0].Mappings()) != 3 || len(LiveCommands(p)) != 2 {
		t.Fatal(p.Live)
	}
	encoded, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeJSON(encoded)
	if err != nil || !reflect.DeepEqual(restored.Live, p.Live) {
		t.Fatalf("macro JSON round trip: %v", err)
	}
	text, err := ToSource(restored)
	if err != nil || !reflect.DeepEqual(read(text).Live, p.Live) {
		t.Fatalf("source round trip: %v\n%s", err, text)
	}
	surface := LiveSurfaceOf(p)
	m := surface.Macros[0]
	if m.Name != "bloom" || m.Default != .25 || m.SmoothMS != 150 || surface.Macros[1].Name != "space" {
		t.Fatal(surface)
	}
	*m.AdditionalMappings[0].Max.Number = 99
	m.AdditionalMappings[1].Target = "changed"
	if !reflect.DeepEqual(restored.Live, p.Live) {
		t.Fatal("host mutation changed the project")
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	maps := cfg.MacroMappings
	if len(maps) != 4 || maps[0].Macro != 0 || maps[1].Macro != 0 || maps[2].Macro != 0 || maps[3].Macro != 1 || maps[2].Track != 1 || maps[2].Min != 3200 || maps[2].Max != 400 || !maps[2].Exponential {
		t.Fatalf("wrong IDs or endpoints: %+v", maps)
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := kernelimage.Decode(image, 48000, 128)
	if err != nil || !reflect.DeepEqual(maps, decoded.MacroMappings) {
		t.Fatalf("image round trip: %v", err)
	}
	restored.Live.Macros[0].AdditionalMappings[1] = *restored.Live.Macros[0].Mapping
	if err := validateMappedMacrosProject(restored); err == nil {
		t.Fatal("duplicate extra target accepted")
	}
}

func TestMappedMacroSourceJSONAndImage(t *testing.T) {
	source := []byte(`cicada 2
track bass acid {}
live { macro filter -> bass.cutoff 200Hz..4kHz curve exp smooth 150ms }
pattern p { 1 . }
scene main { bass = p }
song { main }
`)
	score, ds := notation.Parse(source)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := FromScore(score)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	if len(p.Live.Macros) != 1 || p.Live.Macros[0].Mapping == nil {
		t.Fatalf("mapping lost: %+v", p.Live)
	}
	encoded, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	surface := LiveSurfaceOf(restored)
	*surface.Macros[0].Mapping.Min.Number = 999
	if *restored.Live.Macros[0].Mapping.Min.Number != 200 {
		t.Fatal("host surface shares mutable mapping values")
	}
	text, err := ToSource(restored)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(text, []byte("macro filter -> bass.cutoff 200Hz..4000Hz curve exp smooth 150ms")) {
		t.Fatalf("mapping lost in source: %s", text)
	}
	cfg, err := CompileEngine(restored, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := kernelimage.Decode(image, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.MacroMappings) != 1 || !decoded.MacroMappings[0].Exponential || decoded.MacroMappings[0].Min != 200 || decoded.MacroMappings[0].Max != 4000 {
		t.Fatalf("mapping lost in image: %+v", decoded.MacroMappings)
	}
}
