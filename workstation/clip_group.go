package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/gosx"
)

// The initial server render and subsequent draft selections share one
// analysis endpoint. Forward compact waveforms without decoding them twice.
func (s *studioApp) clipOverview(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		writeJSONError(w, http.StatusForbidden, "Editing access is required.")
		return
	}
	args := url.Values{"overview": {"1"}}
	for _, name := range []string{"clip", "placement", "independent", "link"} {
		if values := r.URL.Query()[name]; len(values) > 0 {
			args[name] = values
		}
	}
	res, err := s.backend.request(r.Context(), http.MethodGet, "/api/clip/transients?"+args.Encode(), nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

func warpGroupPicker(data warp.Overview, clip, placement string, local bool) gosx.Node {
	if len(data.Members) > 1 {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-group"), gosx.BoolAttr("data-warp-saved")),
			gosx.El("strong", gosx.Text("Phase locked")),
			gosx.El("span", gosx.Text("Guide · "+data.Members[0])),
			gosx.El("span", gosx.Text(strings.Join(data.Members[1:], " · "))))
	}
	if len(data.Linkable)+len(data.Aligned) == 0 {
		return gosx.Fragment()
	}
	peers := func(kind, guide string, names []string, visible bool) gosx.Node {
		attrs := gosx.Attrs(gosx.Attr("data-warp-peers", kind))
		if !visible {
			attrs = gosx.Attrs(gosx.Attr("data-warp-peers", kind), gosx.BoolAttr("hidden"))
		}
		if len(names) == 0 {
			text := "No matching clips."
			if kind == "placement" {
				text = "No aligned placements. Choose all uses to link clips."
			}
			return gosx.El("p", attrs, gosx.Text(text))
		}
		options := make([]gosx.Node, 0, len(names))
		for _, name := range names {
			options = append(options, gosx.El("label",
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("value", name), gosx.BoolAttr("data-warp-peer"))),
				gosx.Text(name)))
		}
		label := "Phase lock · " + guide + " guides"
		list := gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-choices")), gosx.Fragment(options...))
		if len(names) > 5 {
			return gosx.El("details", attrs, gosx.El("summary", gosx.Text(label)), list)
		}
		return gosx.El("div", attrs, gosx.El("strong", gosx.Text(label)), list)
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-group")),
		peers("placement", placement, data.Aligned, local), peers("clip", clip, data.Linkable, !local))
}

func warpMonitor(members []string) gosx.Node {
	attrs := gosx.Attrs(gosx.BoolAttr("data-warp-monitor"), gosx.Attr("aria-label", "Preview recording"))
	if len(members) < 2 {
		attrs = gosx.Attrs(gosx.BoolAttr("data-warp-monitor"), gosx.Attr("aria-label", "Preview recording"), gosx.BoolAttr("hidden"))
	}
	options := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Linked mix"))}
	for _, name := range members {
		options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", name)), gosx.Text("Solo · "+name)))
	}
	return gosx.El("select", attrs, gosx.Fragment(options...))
}
