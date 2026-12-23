package main

import (
	"fmt"
	"net/http"
	"strconv"

	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

type macroRack struct {
	Presets []string `json:"presets"`
	Stages  []struct {
		Track      string `json:"track"`
		Name       string `json:"name"`
		Generation uint64 `json:"slot_generation"`
		Insert     uint64 `json:"insert_id"`
		Parameters []struct {
			ID       uint32
			Min, Max float64
			Name     string
		} `json:"parameters"`
		Bindings []struct {
			Macro    string
			ParamID  uint32 `json:"param_id"`
			From, To float64
			Curve    string
		} `json:"bindings"`
	} `json:"stages"`
}

func hostedMacroPayload(f map[string]string) (any, error) {
	m := map[string]any{"revision": f["revision"], "macro": f["macro"], "track": f["track"], "action": f["command"]}
	for _, k := range []string{"slot_generation", "insert_id", "param_id"} {
		if f["command"] == "bind_presets" && k == "param_id" {
			continue
		}
		n, err := strconv.ParseUint(f[k], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("refresh the live plugin and choose a control")
		}
		m[k] = n
	}
	switch f["command"] {
	case "bind":
		m["curve"] = f["curve"]
		for _, k := range []string{"from", "to"} {
			x, err := strconv.ParseFloat(f[k], 64)
			if err != nil {
				return nil, fmt.Errorf("enter the %s value in the control's range", k)
			}
			m[k] = x
		}
	case "bind_presets":
		m["preset_a"], m["preset_b"] = f["preset_a"], f["preset_b"]
	case "print", "unbind":
	default:
		return nil, fmt.Errorf("choose a plugin mapping action")
	}
	return m, nil
}

func (s *studioApp) hostedMacroControls(ctx *server.Context, v workspace, csrf string) gosx.Node {
	if v.Project == nil || v.Project.Edition != 2 {
		return gosx.Fragment()
	}
	var rack macroRack
	if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/sound", map[string]string{"action": "rack"}, &rack); err != nil || len(rack.Stages) == 0 {
		return gosx.Fragment()
	}
	return s.macroRackControls(v, csrf, rack)
}

func (s *studioApp) macroRackControls(v workspace, csrf string, rack macroRack) gosx.Node {
	var names []string
	if v.Project.Live != nil {
		for _, m := range v.Project.Live.Macros {
			names = append(names, m.Name)
		}
	}
	lines := []gosx.Node{gosx.El("summary", gosx.Text("Hosted plugin macros")), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Bindings last while the plugin is open. Print a saved score curve to plugin automation before freezing. Unbind restores the manual value."))}
	if len(names) == 0 {
		lines = append(lines, gosx.El("p", gosx.Text("Add a macro above to control a plugin.")))
	}
	for _, st := range rack.Stages {
		form := func(children ...gosx.Node) gosx.Node {
			common := []gosx.Node{hidden("track", st.Track), hidden("slot_generation", fmt.Sprint(st.Generation)), hidden("insert_id", fmt.Sprint(st.Insert))}
			return s.form(v, csrf, "live", "hosted-macro", append(common, children...)...)
		}
		label := st.Track + " · " + st.Name
		if st.Insert != 0 {
			label += fmt.Sprintf(" · insert %d", st.Insert)
		}
		lines = append(lines, gosx.El("h4", gosx.Text(label)))
		owned := map[uint32]bool{}
		paramNames := map[uint32]string{}
		for _, p := range st.Parameters {
			paramNames[p.ID] = p.Name
		}
		for _, b := range st.Bindings {
			owned[b.ParamID] = true
			lines = append(lines, form(hidden("macro", b.Macro), hidden("param_id", fmt.Sprint(b.ParamID)),
				gosx.El("strong", gosx.Text(fmt.Sprintf("%s → %s · %g to %g · %s", b.Macro, paramNames[b.ParamID], b.From, b.To, b.Curve))),
				submit("command", "print", "Print saved curve"), submit("command", "unbind", "Unbind")))
		}
		if len(names) == 0 {
			continue
		}
		var options []gosx.Node
		for _, p := range st.Parameters {
			if owned[p.ID] {
				continue
			}
			options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", fmt.Sprint(p.ID))), gosx.Text(fmt.Sprintf("%s · %g to %g", p.Name, p.Min, p.Max))))
		}
		if len(options) == 0 {
			lines = append(lines, gosx.El("p", gosx.Text("No unassigned continuous controls.")))
			continue
		}
		macro := func() gosx.Node { return field("Macro", selectInput("macro", names[0], names)) }
		lines = append(lines, form(macro(), field("Plugin control", gosx.El("select", gosx.Attrs(gosx.Attr("name", "param_id")), gosx.Fragment(options...))),
			field("From", textInput("from", "")), field("To", textInput("to", "")), field("Curve", selectInput("curve", "linear", []string{"linear", "exp"})), submit("command", "bind", "Bind control")))
		if len(rack.Presets) >= 2 {
			lines = append(lines, form(macro(),
				field("Rack preset A", selectInput("preset_a", rack.Presets[0], rack.Presets)),
				field("Rack preset B", selectInput("preset_b", rack.Presets[1], rack.Presets)),
				submit("command", "bind_presets", "Bind preset pair")))
		}
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "editor-fields")), gosx.Fragment(lines...))
}
