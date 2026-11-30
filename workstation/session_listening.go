package main

import (
	"net/url"

	"m31labs.dev/cicada/project"

	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
)

func (s *studioApp) listeningForm(v workspace, csrf, selected string, children ...gosx.Node) gosx.Node {
	return ui.Form(ui.FormProps{Action: "/__actions/transport", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(selected), Class: "action-form"}, children...)
}

func (s *studioApp) sessionListening(v workspace, csrf, selected string, end int64, sections []project.Section) gosx.Node {
	start, finish := int64(0), min(end, v.Project.MeterMap().BarStart(4))
	if v.Project.Arrange != nil {
		for _, place := range v.Project.Arrange.Placements {
			if place.ID == selected {
				start, finish = place.AtTick, place.AtTick+place.LengthTicks
				break
			}
		}
	}
	var section gosx.Node = gosx.Fragment()
	if len(sections) > 0 {
		var names []string
		chosen := ""
		for _, marker := range sections {
			if marker.AtTick == marker.EndTick {
				continue
			}
			names = append(names, marker.ID)
			if marker.AtTick <= start && start < marker.EndTick {
				chosen = marker.ID
			}
		}
		if len(names) > 0 {
			record := gosx.El("a", gosx.Attrs(gosx.Attr("href", "/studio?tab=arrange&dock=takes&region=detail&recordSection="+url.QueryEscape(chosen)),
				gosx.Attr("class", "section-record-link"), gosx.BoolAttr("data-reveal-vocals"), gosx.BoolAttr("data-record-section"), gosx.Attr("data-gosx-native", "true")), gosx.Text("Record section"))
			section = s.listeningForm(v, csrf, selected, hidden("action", "loopSection"), field("Section", selectInput("section", chosen, names, "Section")), submit("", "", "Loop section"), record)
		}
	}
	exact := s.listeningForm(v, csrf, selected, hidden("action", "loop"), field("Loop start", textInput("start", placementLiteral(v.Project.MeterMap(), start, true))), field("Loop end", textInput("end", placementLiteral(v.Project.MeterMap(), finish, true))), submit("", "", "Loop range"))
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "session-listening"), gosx.Attr("aria-label", "Session listening")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), section,
			s.listeningForm(v, csrf, selected, submit("action", "fullSong", "Play full song")),
			s.listeningForm(v, csrf, selected, submit("action", "stop", "Stop listening"))),
		gosx.El("details", gosx.El("summary", gosx.Text("Loop an exact range")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), exact)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("A section runs from its marker to the next marker, or the song end. Loop end is exclusive. Playback controls keep your arrangement unchanged.")))
}

func (s *studioApp) placementListening(v workspace, csrf, id string) gosx.Node {
	button := func(mode, loop, label string) gosx.Node {
		return s.listeningForm(v, csrf, id, hidden("action", "audition"), hidden("placement", id), hidden("mode", mode), hidden("loop", loop), submit("", "", label))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions placement-listening"), gosx.Attr("aria-label", "Listen to "+id)),
		button("solo", "false", "Audition solo"), button("context", "false", "Audition in song"), button("solo", "true", "Loop solo"), button("context", "true", "Loop in song"))
}
