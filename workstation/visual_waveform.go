package main

import (
	_ "embed"

	"m31labs.dev/gosx"
)

//go:embed assets/visual-waveform.js
var visualWaveformScript string

func visualWaveformEditor(view string) gosx.Node {
	button := func(key, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-wave-action", key)), gosx.Text(label))
	}
	number := func(key, label string) gosx.Node {
		return field(label, gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("inputmode", "numeric"), gosx.Attr("step", "1"), gosx.Attr("min", "0"), gosx.Attr("data-wave-field", key))))
	}
	marker := func(key, label, glyph string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-wave-marker", key), gosx.Attr("aria-label", label), gosx.Attr("title", label)), gosx.Text(glyph))
	}
	row := func(class string, nodes ...gosx.Node) gosx.Node {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", class)), gosx.Fragment(nodes...))
	}
	group := func(title string, nodes ...gosx.Node) gosx.Node {
		return gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-card")), gosx.El("h2", gosx.Text(title)), gosx.Fragment(nodes...))
	}
	picture := gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-wave-picture")),
		gosx.El("canvas", gosx.Attrs(gosx.Attr("aria-label", "Source waveform"), gosx.Attr("role", "img"))),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "visual-wave-mask start"), gosx.BoolAttr("aria-hidden"))),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "visual-wave-mask end"), gosx.BoolAttr("aria-hidden"))),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "visual-wave-loop"), gosx.BoolAttr("aria-hidden"))),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "visual-wave-fade"), gosx.BoolAttr("aria-hidden"))),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "visual-wave-cut"), gosx.BoolAttr("aria-hidden"))),
		marker("Start", "Drag trim start", "‹"), marker("End", "Drag trim end", "›"),
		marker("LoopStart", "Drag loop start", "‹"), marker("LoopEnd", "Drag loop end", "›"))
	controls := gosx.El("fieldset", gosx.Attrs(gosx.Attr("class", "visual-wave-editor"), gosx.BoolAttr("data-wave-controls"), gosx.BoolAttr("disabled"), gosx.BoolAttr("hidden")),
		picture, row("visual-wave-axis", gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-wave-from"))), gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-wave-to")))),
		row("visual-wave-transport", button("play", "Audition zone"),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-wave-action", "play-prior"), gosx.BoolAttr("hidden")), gosx.Text("Audition prior zone")),
			button("zoom", "Zoom to trim"),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-preview-slot"), gosx.BoolAttr("data-wave-preview")))),
		row("visual-wave-settings",
			group("Trim", row("visual-wave-fields", number("Start", "Trim start frame"), number("End", "Trim end frame")), button("reset", "Reset trim")),
			group("Sustain loop", field("Loop while held", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("data-wave-field", "Loop")))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-wave-fields loop"), gosx.BoolAttr("hidden"), gosx.BoolAttr("data-wave-loop-fields")),
					number("LoopStart", "Loop start frame"), number("LoopEnd", "Loop end frame"), number("Crossfade", "Crossfade frames"))),
			group("Slice", row("visual-wave-fields", number("Cut", "Slice marker frame"), number("Key", "First slice MIDI key")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-wave-slice-keys"))), button("slice", "Create two slices"))))
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-wave-panel"), gosx.BoolAttr("data-visual-waveform"), gosx.Attr("hidden", view != "waveform")),
		row("visual-wave-heading", field("Waveform zone", gosx.El("select", gosx.Attrs(gosx.Attr("data-wave-field", "zone"), gosx.Attr("aria-label", "Waveform zone")))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-wave-source")))),
		controls, gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "muted"), gosx.BoolAttr("data-wave-status")), gosx.Text("Map a recording to edit its waveform.")))
}
