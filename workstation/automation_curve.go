package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

type automationCurvePoint struct {
	Tick  int64   `json:"tick"`
	Value float64 `json:"value"`
	Shape string  `json:"shape"`
	Curve float64 `json:"curve"`
}
type automationCurveProps struct {
	Path, Unit, Scale string
	Meter             string `json:"meter,omitempty"`
	Min, Max          float64
	End               int64
	Points            []automationCurvePoint
}

func (s *studioApp) continuousAutomation(ctx *server.Context, v workspace, csrf string) gosx.Node {
	if v.Project == nil || v.Project.Edition < 2 {
		return gosx.Fragment()
	}
	p := v.Project
	var paths []string
	for _, a := range project.ParamAddresses(p) {
		r, err := project.ResolveParameterPath(p, a.Address)
		if err == nil && r.Descriptor.Live && r.Descriptor.Automatable && r.Descriptor.Unit != "enum" && r.Descriptor.Curve != "toggle" {
			paths = append(paths, a.Address)
		}
	}
	if p.Live != nil {
		for _, m := range p.Live.Macros {
			path := project.MacroPath(m.Name)
			if r, err := project.ResolveAutomationPath(p, path); err == nil && r.OwnerKind == "macro" {
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		return gosx.Fragment()
	}
	selected := ctx.Request.URL.Query().Get("curvePath")
	found := false
	for _, path := range paths {
		if path == selected {
			found = true
		}
	}
	if !found {
		selected = paths[0]
		for _, path := range paths {
			if path == "danilo.level" || path == "vox.level" {
				selected = path
				break
			}
		}
	}
	r, _ := project.ResolveAutomationPath(p, selected)
	d := r.Descriptor
	var end int64
	if p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			end = max(end, place.AtTick+place.LengthTicks)
		}
	} else {
		end = p.SongEndTick()
	}
	if end <= 0 {
		return gosx.Fragment()
	}
	props := automationCurveProps{Path: selected, Unit: automationUnit(d.Unit), Scale: d.Curve, Meter: meterName(p.Meter), Min: d.Min, Max: d.Max, End: end, Points: []automationCurvePoint{}}
	var recallPositions []string
	for _, lane := range p.Automation {
		if project.SameParameterPath(p, lane.Path, selected) {
			recallTicks := append([]int64(nil), lane.Recalls...)
			sort.Slice(recallTicks, func(i, j int) bool { return recallTicks[i] < recallTicks[j] })
			for _, tick := range recallTicks {
				recallPositions = append(recallPositions, vocalPosition(v.Project.MeterMap(), tick))
			}
			for _, point := range lane.Points {
				if point.Value.Number != nil || point.Value.Unit == "enum" {
					// A dB send point shows as its linear gain, the control's unit.
					props.Points = append(props.Points, automationCurvePoint{point.Tick, project.AutomationPointValue(d, point), point.Shape, point.Curve})
				}
			}
		}
	}
	value := d.Min
	if r.OwnerKind == "macro" {
		value = d.Default
	}
	for _, a := range project.ParamAddresses(p) {
		if a.Address == selected {
			if n, ok := a.Value.(float64); ok {
				value = math.Max(d.Min, math.Min(d.Max, n))
			}
		}
	}
	at := int64(0)
	shape := "linear"
	tension := 0.0
	if len(props.Points) > 0 {
		first := props.Points[0]
		value, at, shape, tension = first.Value, first.Tick, first.Shape, first.Curve
	}
	var ampNote gosx.Node = gosx.Fragment()
	var monitorWrite gosx.Node = gosx.Fragment()
	if strings.HasPrefix(d.ID, "amp.") {
		ampNote = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("This curve changes the track's playback amp. Input monitoring uses separate settings unless you link it while recording an audio take. The link monitors the amp and cabinet; other track effects remain playback only. For linked input, choose one recording pass."))
		monitorWrite = field("Link Perform to the live input amp", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "monitor"), gosx.Attr("data-studio-view-control", ""))))
	}
	returnTo := "/?panel=session&curvePath=" + url.QueryEscape(selected)
	chooser := gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", "/"), gosx.Attr("class", "action-form automation-parameter-picker")), hidden("panel", "session"), field("Automation parameter", selectInput("curvePath", selected, paths, "Automation parameter")), submit("", "", "Show curve"))
	pointForm := ui.Form(ui.FormProps{Action: "/__actions/automation", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form automation-point-form"},
		hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("path", selected), hidden("oldAt", map[bool]string{true: vocalPosition(v.Project.MeterMap(), at), false: ""}[len(props.Points) > 0]),
		field("Point position", textInput("at", vocalPosition(v.Project.MeterMap(), at))), field("Point value", textInput("value", strconv.FormatFloat(value, 'f', -1, 64)+props.Unit)),
		field("Transition", selectInput("shape", shape, []string{"linear", "smooth", "step", "exponential", "curve"}, "Transition")),
		field("Curve tension", gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", "curve"), gosx.Attr("aria-label", "Curve tension"), gosx.Attr("min", -8), gosx.Attr("max", 8), gosx.Attr("step", "0.25"), gosx.Attr("value", tension)))),
		submit("action", "automation-point-set", "Save point"), submit("action", "automation-point-remove", "Remove selected point"))
	graph := gosx.El("div", gosx.Attrs(gosx.Attr("class", "automation-curve-scroll")), gosx.El("svg", gosx.Attrs(gosx.Attr("class", "automation-curve"), gosx.Attr("data-automation-curve", ""), gosx.Attr("viewBox", "0 0 1000 240"), gosx.Attr("preserveAspectRatio", "none"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Automation curve for "+selected), gosx.Attr("tabindex", "0")),
		gosx.El("path", gosx.Attrs(gosx.Attr("data-automation-line", ""))), gosx.El("g", gosx.Attrs(gosx.Attr("data-automation-points", "")))))
	curveTools := gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions automation-curve-tools"), gosx.Attr("role", "toolbar"), gosx.Attr("aria-label", "Curve editing tools")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-tool", "select"), gosx.Attr("aria-pressed", "true")), gosx.Text("Select")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-tool", "draw"), gosx.Attr("aria-pressed", "false")), gosx.Text("Draw")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-tool", "ramp"), gosx.Attr("aria-pressed", "false")), gosx.Text("Ramp")))
	spliceForm := ui.Form(ui.FormProps{Action: "/__actions/automation", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form automation-splice-form"},
		hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("path", selected), hidden("action", "automation-splice"), hidden("startAt", ""), hidden("endAt", ""), hidden("replace", "false"), hidden("points", "[]"))
	var recalls gosx.Node
	if len(recallPositions) > 0 {
		recalls = gosx.El("details", gosx.Attrs(gosx.Attr("class", "automation-recalls"), gosx.Attr("data-automation-recalls", selected)),
			gosx.El("summary", gosx.Text(fmt.Sprintf("Curve recalls · %d", len(recallPositions)))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Returns to the curve after a live adjustment, without changing its shape.")),
			gosx.El("p", gosx.Text(strings.Join(recallPositions, " · "))))
	}
	modes := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", "write"), gosx.BoolAttr("selected")), gosx.Text("Write"))}
	if r.OwnerKind != "macro" {
		for _, mode := range []string{"Touch", "Latch", "Trim"} {
			modes = append(modes, gosx.El("option", gosx.Attrs(gosx.Attr("value", strings.ToLower(mode))), gosx.Text(mode)))
		}
	}
	recorder := ui.Form(ui.FormProps{Action: "/__actions/automation-record", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form automation-recording"},
		hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("path", selected),
		field("Perform "+selected, gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", "number"), gosx.Attr("min", d.Min), gosx.Attr("max", d.Max), gosx.Attr("step", "any"), gosx.Attr("value", value), gosx.Attr("data-automation-record-value", ""), gosx.Attr("data-studio-view-control", ""), gosx.Attr("aria-label", "Perform "+selected), gosx.Attr("disabled", true)))),
		gosx.El("output", gosx.Attrs(gosx.Attr("data-automation-record-readout", "")), gosx.Text(fmt.Sprintf("%g%s", value, props.Unit))),
		field("Recording mode", gosx.El("select", gosx.Attrs(gosx.Attr("name", "mode"), gosx.Attr("data-automation-record-mode", ""), gosx.Attr("aria-label", "Automation recording mode")),
			gosx.Fragment(modes...))),
		field("Replace saved curve", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "replace"), gosx.Attr("data-studio-view-control", "")))),
		monitorWrite,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-record-command", "start"), gosx.Attr("disabled", true)), gosx.Text("Record movements")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-record-command", "keep"), gosx.Attr("disabled", true)), gosx.Text("Keep recorded curve")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-record-command", "discard"), gosx.Attr("disabled", true)), gosx.Text("Discard pass")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-record-command", "archive-recovery"), gosx.Attr("disabled", true)), gosx.Text("Archive damaged draft"))),
		gosx.El("p", gosx.Attrs(gosx.Attr("data-automation-record-status", ""), gosx.Attr("role", "status")), gosx.Text("Ready. Start playback to record a movement.")),
		gosx.El("details", gosx.Attrs(gosx.Attr("class", "automation-record-help")), gosx.El("summary", gosx.Text("How to record movements")), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("For playback movement, play the song or start an audio take, then record a pass and move Perform. To hear amp movements on the input, select the destination track's amp parameter, link Perform and prepare before arming or recording. Then start the audio take and move Perform. Finish the take before keeping the curve; keeping the curve is one Undo step. Movements use the song's sixteenth-note grid. A new pass starts at the saved value at its grid position; the control shows that starting value and your movements, not a continuous playback meter. If a recovery draft is damaged, Studio leaves its bytes untouched, starts no new pass over it, and offers Archive damaged draft (keeps the bytes beside the draft) or Discard damaged draft."))))
	content := gosx.Fragment(chooser, ampNote, recorder, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(fmt.Sprintf("%s · %g to %g %s. Double-click the curve to add a point; drag a point to move it. Arrow keys adjust it; Escape cancels a drag.", selected, d.Min, d.Max, props.Unit))), curveTools, graph, gosx.El("div", gosx.Attrs(gosx.BoolAttr("hidden")), spliceForm), recalls,
		gosx.El("p", gosx.Attrs(gosx.Attr("data-automation-curve-status", ""), gosx.Attr("role", "status")), gosx.Text("Select a point, or add one with the controls below.")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-automation-new", "")), gosx.Text("New point")), pointForm,
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Transitions describe the segment arriving at each point. Save records one Undo step. Curves override scene settings after their first point.")))
	encoded, _ := json.Marshal(props)
	surface := meterEngine(ctx, engine.Config{Name: "CicadaAutomationCurve", Kind: engine.KindSurface, MountID: "cicada-automation-curve", Runtime: engine.RuntimeGoWASM, Props: encoded, Capabilities: []engine.Capability{engine.CapPointer, engine.CapKeyboard, engine.CapFetch}, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, gosx.El("div", gosx.Attrs(gosx.Attr("data-automation-curve-props", string(encoded))), content))
	return ui.Panel(ui.PanelProps{ID: "automation-editor", Title: "Automation curves", Description: "Draw vocal rides, filter sweeps and effect movement across the full song."}, surface,
		gosx.El("details", gosx.Attrs(gosx.Attr("class", "automation-overview")), gosx.El("summary", gosx.Text("All saved curves")), continuousAutomation(p)))
}
