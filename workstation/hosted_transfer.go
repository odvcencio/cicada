package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/session"
)

type rackProduct struct{ Name, Vendor, Format, Version string }
type rackReview struct {
	Track, RackID, File string
	ID                  string `json:"plan_id"`
	Ready               bool
	Replace             bool     `json:"replace_required"`
	Replaced            int      `json:"replaced_bindings"`
	Missing             []string `json:"missing_macros"`
	Stages              []struct {
		Source                  rackProduct
		Installed               *rackProduct
		PluginKey               string `json:"plugin_key"`
		Status, Policy, Message string
	}
}

func rackTransferPayload(f map[string]string) (any, error) {
	cmd := f["command"]
	track, rack := f["track"], f["rack_id"]
	if dest := f["destination"]; dest != "" {
		rack, track, _ = strings.Cut(dest, "/")
	}
	if f["revision"] == "" || track == "" {
		return nil, fmt.Errorf("refresh the track before continuing")
	}
	out := map[string]any{"track": track, "rack_id": rack, "revision": f["revision"], "action": cmd}
	if cmd == "export_rack" {
		gen, err := strconv.ParseUint(f["slot_generation"], 10, 64)
		if err != nil || rack == "" || f["preset"] == "" {
			return nil, fmt.Errorf("choose a saved rack and enter a new name")
		}
		out["preset"], out["library"], out["slot_generation"] = f["preset"], f["folder"] == "Library", gen
		return out, nil
	}
	if file := f["rack_file"]; file != "" {
		scope, name, ok := strings.Cut(file, "/")
		if !ok || name == "" || scope != "Project" && scope != "Library" {
			return nil, fmt.Errorf("choose a rack file")
		}
		out["preset"], out["library"] = name, scope == "Library"
	} else if rack == "" {
		return nil, fmt.Errorf("choose a rack to check")
	}
	choices := map[string]map[string]string{}
	for name, policy := range f {
		n, ok := strings.CutPrefix(name, "policy_")
		if !ok || policy == "" {
			continue
		}
		choices[n] = map[string]string{"policy": policy}
		if policy != "skip" {
			choices[n]["plugin_key"] = f["key_"+n]
		}
	}
	if len(choices) > 0 {
		out["resolve"] = choices
	}
	if cmd == "import_rack" || cmd == "replace_rack" {
		if f["plan_id"] == "" {
			return nil, fmt.Errorf("review the plugins before importing")
		}
		out["action"], out["plan_id"], out["replace"] = "import_rack", f["plan_id"], cmd == "replace_rack"
	}
	return out, nil
}

// Keep only a draft key in the browser. No rack file, device state or
// executable paths pass through the form or the session cookie.
func (s *studioApp) rackTransferResponse(ctx *action.Context, reply json.RawMessage) (bool, error) {
	f := ctx.FormData
	message := ""
	switch f["command"] {
	case "plan_import":
		var review rackReview
		if json.Unmarshal(reply, &review) != nil || len(review.Stages) == 0 {
			return true, action.Error(502, "The rack preview is unavailable.")
		}
		review.File = f["rack_file"]
		review.Track, review.RackID = f["track"], f["rack_id"]
		if f["destination"] != "" {
			review.RackID, review.Track, _ = strings.Cut(f["destination"], "/")
		}
		data, _ := json.Marshal(review)
		key, err := s.storeDraft(string(data), f["revision"], workspaceOwner(ctx.Request), "rack-import")
		if err != nil {
			return true, err
		}
		session.Current(ctx.Request).Set("rack-import", key)
		message = "Review the devices under Plugin racks."
	case "import_rack", "replace_rack":
		session.Current(ctx.Request).Delete("rack-import")
		message = "Rack saved. Choose Open rack to hear it."
	case "load_rack", "forget_rack":
		session.Current(ctx.Request).Delete("rack-import")
		return false, nil
	case "export_rack":
		message = "Saved " + f["preset"] + ".cicadarack in " + f["folder"] + "."
	default:
		return false, nil
	}
	ctx.FormData = nil
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=live"), message)
	return true, nil
}

func (s *studioApp) loadRackFiles(r *http.Request, v workspace, rack *macroRack) {
	for _, scope := range []string{"Project", "Library"} {
		var files struct{ Presets []string }
		if err := s.backend.call(r.Context(), http.MethodPost, "/api/sound", map[string]any{"action": "rack_files", "library": scope == "Library"}, &files); err != nil {
			rack.FileWarning = "Could not list rack files in " + scope + "."
			continue
		}
		for _, name := range files.Presets {
			rack.Files = append(rack.Files, scope+"/"+name)
		}
	}
	if store := session.Current(r); store != nil {
		if key := store.String("rack-import"); key != "" {
			if d, ok := s.draft(key, workspaceOwner(r)); ok && d.Kind == "rack-import" && d.Revision == v.Revision {
				var preview rackReview
				if json.Unmarshal([]byte(d.Source), &preview) == nil {
					rack.Review = &preview
				}
			}
		}
	}
}

func (s *studioApp) chooseRackFile(v workspace, csrf string, rack macroRack) gosx.Node {
	var targets []gosx.Node
	saved := map[string]savedRack{}
	for _, r := range rack.Racks {
		saved[r.Track] = r
	}
	for _, track := range v.Project.Tracks {
		r := saved[track.ID]
		if r.Generation != 0 {
			continue
		}
		name := track.ID
		if r.ID != "" {
			name += " · saved rack"
		}
		targets = append(targets, gosx.El("option", gosx.Attrs(gosx.Attr("value", r.ID+"/"+track.ID)), gosx.Text(name)))
	}
	if len(targets) == 0 {
		return gosx.El("p", gosx.Text("Close a live rack to import a file."))
	}
	return s.form(v, csrf, "live", "hosted-macro",
		field("Rack file", selectInput("rack_file", rack.Files[0], rack.Files)),
		field("Destination", gosx.El("select", gosx.Attrs(gosx.Attr("name", "destination")), gosx.Fragment(targets...))),
		submit("command", "plan_import", "Review import"))
}

func (s *studioApp) rackReviewControls(v workspace, csrf string, r *rackReview) gosx.Node {
	source := r.File
	if source == "" {
		source = "Saved rack"
	}
	title := gosx.El("h4", gosx.Text(source+" → "+r.Track))
	fields := []gosx.Node{hidden("rack_file", r.File), hidden("track", r.Track), hidden("rack_id", r.RackID)}
	for i, m := range r.Stages {
		n := strconv.Itoa(i)
		name := fmt.Sprintf("%d. %s · %s", i+1, m.Source.Name, strings.ToUpper(m.Source.Format))
		text := strings.ReplaceAll(m.Status, "_", " ")
		if m.Installed != nil {
			version := func(v string) string {
				if v == "" {
					return "unknown"
				}
				return v
			}
			text += " · " + version(m.Source.Version) + " → " + m.Installed.Vendor + " " + m.Installed.Name + " " + version(m.Installed.Version)
		}
		line := []gosx.Node{gosx.El("strong", gosx.Text(name)), gosx.El("div", gosx.Text(text))}
		if m.Message != "" {
			line = append(line, gosx.El("p", gosx.Text(m.Message)))
		}
		options := []gosx.Node{}
		add := func(value, label string) {
			attrs := gosx.Attrs(gosx.Attr("value", value))
			if value == m.Policy {
				attrs = append(attrs, gosx.BoolAttr("selected"))
			}
			options = append(options, gosx.El("option", attrs, gosx.Text(label)))
		}
		add("", "Auto match")
		if m.Installed != nil && m.Status != "wrong_mode" {
			if m.Status != "different_plugin" && m.Status != "controls_changed" {
				add("accept", "Try saved state")
				add("controls_only", "Controls only")
			}
			add("reset", "Reset device")
		}
		if i > 0 {
			add("skip", "Drop insert")
		}
		if len(options) > 1 {
			line = append(line, hidden("key_"+n, m.PluginKey), field("Action", gosx.El("select", gosx.Attrs(gosx.Attr("name", "policy_"+n)), gosx.Fragment(options...))))
		}
		fields = append(fields, gosx.El("section", gosx.Fragment(line...)))
	}
	fields = append(fields, submit("command", "plan_import", "Check choices"))
	if len(r.Missing) > 0 {
		fields = append(fields, gosx.El("p", gosx.Text("Inactive until these macros exist · "+strings.Join(r.Missing, ", "))))
	}
	if r.Ready {
		cmd, label := "import_rack", "Import reviewed rack"
		if r.Replace {
			var replaced []string
			if r.RackID != "" {
				replaced = append(replaced, "the saved rack")
			}
			if r.Replaced == 1 {
				replaced = append(replaced, "1 matching binding")
			} else if r.Replaced > 1 {
				replaced = append(replaced, fmt.Sprintf("%d matching bindings", r.Replaced))
			}
			fields = append(fields, gosx.El("p", gosx.Text("This replaces "+strings.Join(replaced, " and ")+".")))
			cmd, label = "replace_rack", "Replace with reviewed rack"
		}
		fields = append(fields, hidden("plan_id", r.ID), submit("command", cmd, label))
	}
	return gosx.El("section", gosx.Attrs(gosx.BoolAttr("data-rack-review")), title, s.form(v, csrf, "live", "hosted-macro", fields...))
}
