package main

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/gosx"
)

type savedRack struct {
	ID         string `json:"rack_id"`
	Track      string `json:"track"`
	Mode       string `json:"mode"`
	Resume     bool   `json:"resume"`
	Generation uint64 `json:"slot_generation"`
	Stages     []struct {
		Name   string `json:"name"`
		ID     string `json:"plugin_id"`
		Bypass bool   `json:"bypass"`
		Lanes  int    `json:"automation_lanes"`
	} `json:"stages"`
}

func savedRackPayload(f map[string]string) (any, error) {
	generation, err := strconv.ParseUint(f["slot_generation"], 10, 64)
	if err != nil || f["rack_id"] == "" || f["track"] == "" || f["revision"] == "" {
		return nil, fmt.Errorf("refresh the saved rack before continuing")
	}
	action := f["command"]
	payload := map[string]any{"revision": f["revision"], "track": f["track"], "rack_id": f["rack_id"], "slot_generation": generation}
	switch action {
	case "resume_on", "resume_off":
		payload["resume"] = action == "resume_on"
		action = "save_rack"
	case "load_rack", "forget_rack", "save_rack", "close_rack":
	default:
		return nil, fmt.Errorf("choose a rack action")
	}
	if (action == "load_rack" || action == "forget_rack") != (generation == 0) {
		return nil, fmt.Errorf("refresh the rack to see whether it is open")
	}
	payload["action"] = action
	return payload, nil
}

func (s *studioApp) savedRackControls(v workspace, csrf string, rack macroRack) gosx.Node {
	if len(rack.Racks) == 0 && rack.RackError == "" && len(rack.Files) == 0 && rack.Review == nil && rack.FileWarning == "" {
		return gosx.Fragment()
	}
	lines := []gosx.Node{gosx.El("summary", gosx.Text("Plugin racks"))}
	if rack.RackError != "" {
		lines = append(lines, gosx.El("p", gosx.Attrs(gosx.Attr("role", "alert")), gosx.Text(rack.RackError)))
	}
	lines = append(lines, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Studio saves one rack per track on this computer. Only enable automatic loading for plugins you trust.")))
	if rack.FileWarning != "" {
		lines = append(lines, gosx.El("p", gosx.Text(rack.FileWarning)))
	}
	if rack.Review != nil {
		lines = append(lines, s.rackReviewControls(v, csrf, rack.Review))
	}
	if len(rack.Files) > 0 {
		lines = append(lines, s.chooseRackFile(v, csrf, rack))
	}
	for _, r := range rack.Racks {
		var parts []string
		lanes := 0
		for _, stage := range r.Stages {
			name := stage.Name
			if name == "" {
				name = stage.ID
			}
			if stage.Bypass {
				name += " (bypassed)"
			}
			parts = append(parts, name)
			lanes += stage.Lanes
		}
		title := r.Track + " · " + r.Mode
		if r.Generation == 0 {
			title += " · Closed"
		} else {
			title += " · Live"
		}
		if r.Resume {
			title += " · Reopens on launch"
		}
		if lanes == 1 {
			title += " · 1 automation lane"
		} else if lanes > 1 {
			title += fmt.Sprintf(" · %d automation lanes", lanes)
		}
		form := func(buttons ...gosx.Node) gosx.Node {
			fields := []gosx.Node{hidden("track", r.Track), hidden("rack_id", r.ID), hidden("slot_generation", fmt.Sprint(r.Generation))}
			return s.form(v, csrf, "live", "hosted-macro", append(fields, buttons...)...)
		}
		fields := []gosx.Node{
			gosx.El("h4", gosx.Text(title)),
			gosx.El("p", gosx.Text(strings.Join(parts, " → "))),
		}
		if r.Generation == 0 {
			fields = append(fields, form(submit("command", "load_rack", "Open rack"), submit("command", "plan_import", "Check plugins")),
				gosx.El("details", gosx.El("summary", gosx.Text("Remove saved rack")),
					gosx.El("p", gosx.Text("This deletes the saved chain and its state. Named presets and macro bindings stay available.")),
					form(submit("command", "forget_rack", "Forget rack"))))
		} else {
			toggle := submit("command", "resume_on", "Reopen on launch")
			if r.Resume {
				toggle = submit("command", "resume_off", "Open manually")
			}
			fields = append(fields, form(submit("command", "save_rack", "Save now"), toggle, submit("command", "close_rack", "Save and close")))
		}
		fields = append(fields, gosx.El("details", gosx.El("summary", gosx.Text("Share rack")),
			form(field("Rack name", textInput("preset", "")), field("Save to", selectInput("folder", "Project", []string{"Project", "Library"})), submit("command", "export_rack", "Export rack")),
			gosx.El("p", gosx.Text("Project saves a .cicadarack file in racks/ beside the score. Library shares it with other projects on this computer."))))
		lines = append(lines, gosx.El("section", gosx.Attrs(gosx.Attr("data-rack-track", r.Track)), gosx.Fragment(fields...)))
	}
	attrs := gosx.Attrs(gosx.Attr("class", "editor-fields"), gosx.BoolAttr("data-plugin-racks"))
	if rack.Review != nil {
		attrs = append(attrs, gosx.BoolAttr("open"))
	}
	return gosx.El("details", attrs, gosx.Fragment(lines...))
}
