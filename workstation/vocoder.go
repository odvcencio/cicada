package main

import (
	"fmt"
	"strconv"

	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

const (
	vocoderPath      = "/studio/vocoder"
	vocoderMediaPath = "/media/vocoder/v1"
)

func liveVocoder(ctx *server.Context, state audioState) gosx.Node {
	if !audioCaptureSupported(state) {
		return gosx.Fragment()
	}
	return gosx.El("details", gosx.El("summary", gosx.Text("Live vocoder")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Use headphones. Enable input, unmute monitoring and start with low gain. Apply, then arm a take or start playback. The vocoder feeds the monitor amp and leaves your recording dry.")),
		checkbox("vocoderEnabled", "Enable vocoder for monitoring", state.Options.VocoderEnabled),
		vocoderFields(ctx, state.Options.Vocoder))
}

// Use the same field names and units for monitor setup and take audition.
func vocoderFields(ctx *server.Context, s vocoder.Settings) gosx.Node {
	return meterEngine(ctx, engine.Config{Name: "CicadaVocoder", Kind: engine.KindSurface, MountID: "vocoder-controls", Runtime: engine.RuntimeGoWASM, RequiredCapabilities: []engine.Capability{engine.CapWASM}}, vocoderControls(s))
}

func vocoderControls(s vocoder.Settings) gosx.Node {
	if !s.Valid() {
		s = vocoder.Default()
	}
	choice := func(label, name string, values []string, base, value int) gosx.Node {
		var items []gosx.Node
		for i, v := range values {
			items = append(items, gosx.El("option", gosx.Attrs(gosx.Attr("value", base+i), gosx.Attr("selected", base+i == value)), gosx.Text(v)))
		}
		return field(label, gosx.El("select", gosx.Attrs(gosx.Attr("name", name)), gosx.Fragment(items...)))
	}
	num := func(label, name string, value, lo, hi int) gosx.Node {
		return field(label, gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", name), gosx.Attr("min", lo), gosx.Attr("max", hi), gosx.Attr("value", value), gosx.BoolAttr("required"))))
	}
	presets := []string{"Custom"}
	selected := 0
	for i, p := range format.VocoderPresets {
		presets = append(presets, p.Name)
		if p.Settings == s {
			selected = i + 1
		}
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-grid"), gosx.Attr("data-vocoder-fields", "")),
		choice("Preset", "vcPreset", presets, 0, selected),
		choice("Root", "vcRoot", format.VocoderRoots(), 24, s.Root),
		choice("Chord", "vcChord", format.VocoderChords, 0, s.Chord),
		choice("Carrier", "vcWave", format.VocoderWaves, 0, s.Wave),
		num("Mix · %", "vcMix", s.Mix, 0, 100),
		num("Attack · ms", "vcAttack", s.Attack, 1, 80),
		num("Release · ms", "vcRelease", s.Release, 10, 600),
		num("Brightness · %", "vcBrightness", s.Brightness, 0, 100),
		num("Consonants · %", "vcClarity", s.Clarity, 0, 100))

}

func parseVocoderSettings(get func(string) string) (vocoder.Settings, error) {
	s := vocoder.Default()
	for _, f := range []struct {
		name  string
		value *int
	}{
		{"Root", &s.Root}, {"Chord", &s.Chord}, {"Wave", &s.Wave}, {"Mix", &s.Mix}, {"Attack", &s.Attack}, {"Release", &s.Release}, {"Brightness", &s.Brightness}, {"Clarity", &s.Clarity},
	} {
		if raw := get("vc" + f.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return s, fmt.Errorf("vocoder %s must be a whole number", f.name)
			}
			*f.value = n
		}
	}
	if !s.Valid() {
		return s, fmt.Errorf("vocoder setting outside its range")
	}
	return s, nil
}

func checkbox(name, label string, checked bool) gosx.Node {
	return field(label, gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", name), gosx.Attr("checked", checked))))
}
