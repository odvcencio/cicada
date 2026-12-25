package main

import (
	"net/http"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

func (s *studioApp) addRhythmFX(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Error(http.StatusConflict, "Refresh Studio before adding a rhythmic effect.")
	}
	in := &edit.RhythmFX{Name: strings.TrimSpace(f["name"]), Track: f["track"], Effect: f["effect"], Rate: f["rate"], Depth: strings.TrimSpace(f["depth"]), Sidechain: f["sidechain"]}
	if in.Name == "" {
		in.Name = in.Effect + "_" + in.Track
	}
	return s.submitEffect(ctx, in)
}

func (s *studioApp) rhythmControls(v workspace, csrf string, channel mixerChannel, mixer mixerState) gosx.Node {
	note := func(text string) gosx.Node {
		return gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(text))
	}
	if v.Edition == 1 {
		return note("Rhythmic effects need a Cicada 2 score.")
	}
	form := func(children ...gosx.Node) gosx.Node {
		fields := []gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("track", channel.ID)}
		return s.form(v, csrf, "mixer", "rhythm-fx", append(fields, children...)...)
	}
	var triggers []string
	for _, other := range mixer.Tracks {
		if other.ID != "" && other.ID != channel.ID {
			triggers = append(triggers, other.ID)
		}
	}
	duck := note("Add another track to trigger ducking.")
	if len(channel.Strip.Inserts) >= 8 {
		duck = note("Free an insert slot to add ducking.")
	} else if len(triggers) > 0 {
		duck = form(hidden("effect", "duck"), field("Duck when this track plays", selectInput("sidechain", triggers[0], triggers, "Sidechain track")), field("Compressor name", textInput("name", "duck_"+channel.ID)), submit("", "", "Add ducking"))
	}
	sync := form(
		field("Movement", selectInput("effect", "tremolo", []string{"gate", "tremolo", "autopan"}, "Movement")),
		field("Cycle", selectInput("rate", "1/4", []string{"1/16", "1/8T", "1/8", "1/8.", "1/4", "1/2", "1bar", "2bars", "4bars"}, "Cycle")),
		field("Depth (optional)", textInput("depth", "")),
		note("Gate and tremolo cut 36dB and 9dB by default. Auto-pan moves 0.75 each way. Set a cut in dB or a pan distance up to 1."),
		field("Source name (optional)", textInput("name", "")), submit("", "", "Add synced movement"))
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "mixer-rhythm-fx")), gosx.El("summary", gosx.Text("Rhythmic effects")), duck, sync)
}
