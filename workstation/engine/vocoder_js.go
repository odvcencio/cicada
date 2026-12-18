//go:build js && wasm

package main

import (
	"strconv"
	"syscall/js"

	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func mountVocoder(host enginewasm.Context) (enginewasm.Handle, error) {
	root := host.Mount()
	get := func(name string) js.Value { return root.Call("querySelector", "[name=vc"+name+"]") }
	var events eventBinder
	events.on(root, "change", func(e js.Value) { applyVocoderPreset(get, e.Get("target")) })
	return enginewasm.HandleFunc(events.releaseAll), nil
}

func applyVocoderPreset(get func(string) js.Value, target js.Value) {
	preset := get("Preset")
	if !target.Equal(preset) {
		preset.Set("value", "0")
		return
	}
	idx := preset.Get("selectedIndex").Int() - 1
	if idx >= 0 && idx < len(format.VocoderPresets) {
		setVocoderFields(get, format.VocoderPresets[idx].Settings)
	}
}

func setVocoderFields(get func(string) js.Value, v vocoder.Settings) {
	index := 0
	for i, p := range format.VocoderPresets {
		if p.Settings == v {
			index = i + 1
			break
		}
	}
	get("Preset").Set("selectedIndex", index)
	for name, p := range vocoderValues(&v) {
		get(name).Set("value", strconv.Itoa(*p))
	}
}

func vocoderValues(v *vocoder.Settings) map[string]*int {
	return map[string]*int{"Root": &v.Root, "Chord": &v.Chord, "Wave": &v.Wave, "Mix": &v.Mix, "Attack": &v.Attack, "Release": &v.Release, "Brightness": &v.Brightness, "Clarity": &v.Clarity}
}
