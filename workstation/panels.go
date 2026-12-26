package main

import (
	"crypto/sha256"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"m31labs.dev/cicada/language"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/cicada/workstation/view"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/editor"
	"m31labs.dev/gosx/server"
)

func (s *studioApp) panel(ctx *server.Context, v workspace, csrf, panel string) gosx.Node {
	switch panel {
	case "live":
		return s.live(ctx, v, csrf)
	case "code":
		return s.code(ctx, v, csrf)
	case "collaboration":
		return s.collaborationPanel(ctx)
	case "session":
		registerArrangementTempos(ctx)
		return gosx.Fragment(s.vocals(ctx, v, csrf), s.session(ctx, v, csrf, ctx.Request.URL.Query().Get("placement")), s.continuousAutomation(ctx, v, csrf), s.automation(ctx, v, csrf))
	case "patterns":
		return s.patterns(ctx, v, csrf)
	case "generator":
		return s.generator(ctx, v, csrf)
	case "voices", "instruments":
		return s.instruments(ctx, v, csrf)
	case "mixer":
		return s.mixer(ctx, v, csrf)
	case "audio":
		return s.audio(ctx, v, csrf)
	case "takes":
		return s.takes(ctx, v, csrf)
	case "sampler":
		return gosx.Fragment(s.sampler(ctx, v, csrf), s.samplePacks(ctx, v, csrf))
	case "history":
		return s.history(ctx, v, csrf)
	case "export":
		return s.export(ctx, v, csrf)
	default:
		ctx.SetStatus(http.StatusNotFound)
		return failure(fmt.Errorf("unknown workspace panel"))
	}
}

func (s *studioApp) code(ctx *server.Context, v workspace, csrf string) gosx.Node {
	// Textareas normalize CRLF to LF. Decorate the exact browser text while
	// retaining the original disk revision for the eventual write.
	v.Source = strings.ReplaceAll(v.Source, "\r\n", "\n")
	buttons := []editor.FormButton{{Label: "Save file", Class: "primary"}, {Name: "intent", Value: "check", Label: "Check file"}}
	fileRevision := v.FileRevision
	if fileRevision == "" {
		fileRevision = v.Revision
	}
	returnQuery := url.Values{"panel": {"code"}, "file": {v.File}}
	if ctx.Request.URL.Path == "/studio" {
		for _, key := range []string{"pattern", "placement", "track", "scene", "step", "note"} {
			if value := ctx.Request.URL.Query().Get(key); value != "" {
				returnQuery.Set(key, value)
			}
		}
	}
	if v.SourceDraft.ID != "" {
		returnQuery.Set("codeDraft", v.SourceDraft.ID)
	}
	returnTo := "/?" + returnQuery.Encode()
	var fileLinks []gosx.Node
	var diagnostics []gosx.Node
	for _, file := range v.Files {
		fileLinks = append(fileLinks, gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=code&file="+url.QueryEscape(file.Name)), gosx.Attr("aria-current", map[bool]string{true: "page", false: "false"}[file.Name == v.File])), gosx.Text(file.Name)))
		for _, d := range file.Diagnostics {
			diagnostics = append(diagnostics, gosx.El("li", gosx.Text(fmt.Sprintf("%s:%d:%d %s: %s", file.Name, d.Position.Line, d.Position.Column, d.Code, d.Message))))
		}
	}
	issues := gosx.El("ul", gosx.Fragment(diagnostics...))
	studio := ctx.Request.URL.Path == "/studio"
	if studio {
		issues = gosx.Fragment()
		if len(diagnostics) > 0 {
			issues = gosx.El("details", gosx.Attrs(gosx.Attr("class", "score-saved-issues")),
				gosx.El("summary", gosx.Text(fmt.Sprintf("Saved score issues (%d)", len(diagnostics)))),
				gosx.El("ul", gosx.Fragment(diagnostics...)))
		}
	}
	var conflict gosx.Node = gosx.Fragment()
	var recovery gosx.Node = gosx.Fragment()
	changedOnDisk := v.HasDraft && fileRevision != v.DiskRevision
	if changedOnDisk {
		buttons = []editor.FormButton{{Name: "intent", Value: "merge", Label: "Save combined draft", Class: "primary"}}
		conflict = gosx.El("details", gosx.Attrs(gosx.BoolAttr("open")),
			gosx.El("summary", gosx.Text("Current file: review saved changes")),
			gosx.El("pre", gosx.Attrs(gosx.Attr("class", "history-diff"), gosx.Attr("role", "region"),
				gosx.Attr("aria-label", "Current file on disk"), gosx.Attr("tabindex", "0")), gosx.Text(v.DiskSource)))
	}
	if v.HasDraft {
		buttons = append(buttons, editor.FormButton{Name: "intent", Value: "discard", Label: "Discard draft"})
		message := "Recovered draft. The score file is unchanged."
		if studio && changedOnDisk {
			message = "File changed on disk. Combine the changes in your draft before saving."
		}
		recovery = gosx.El("p", gosx.Attrs(gosx.Attr("class", "source-draft-note"), gosx.Attr("role", "status")), gosx.Text(message))
	}
	var copies gosx.Node = gosx.Fragment()
	if len(v.SourceCopies) > 1 || len(v.SourceCopies) == 1 && v.SourceCopies[0].ID != v.SourceDraft.ID {
		var links []gosx.Node
		for _, copy := range v.SourceCopies {
			if copy.ID != v.SourceDraft.ID {
				link := "/?panel=code&file=" + url.QueryEscape(v.File) + "&codeDraft=" + url.QueryEscape(copy.ID)
				links = append(links, gosx.El("li", gosx.El("a", gosx.Attrs(gosx.Attr("href", link)), gosx.Text(copy.Updated.Local().Format("Jan 2, 15:04:05")))))
			}
		}
		copies = gosx.El("details", gosx.El("summary", gosx.Text("Other recovery copies")), gosx.El("p", gosx.Text("Another window or an earlier draft may contain different changes. Open a copy to review it before saving.")), gosx.El("ul", gosx.Fragment(links...)))
	}
	var highlights []editor.HighlightSpan
	// Parsing a long score and shipping markup for thousands of offscreen
	// tokens on every Arrange edit delays both surfaces. GoSX displays the
	// plain buffer until the live provider has the visible ranges.
	if len(v.Source) <= initialHighlightBytes {
		if spans, err := language.Highlight([]byte(v.Source)); err == nil {
			highlights = make([]editor.HighlightSpan, 0, len(spans))
			offsets := utf16Offsets(v.Source)
			for _, span := range spans {
				span.Start, span.End = scoreSpanBounds(v.Source, span)
				highlights = append(highlights, editor.HighlightSpan{StartByte: span.Start, EndByte: span.End, StartUTF16: offsets[span.Start], EndUTF16: offsets[span.End], Capture: span.Capture})
			}
		}
	}
	id := "source-editor"
	if len(v.Files) > 1 {
		hash := sha256.Sum256([]byte(v.File))
		id += fmt.Sprintf("-%x", hash[:4])
	}
	e := editor.New(id, editor.Options{
		Surface: editor.SurfaceCode, Content: v.Source, Title: v.Filename, Label: "Cicada score", Language: editor.Lang("cicada"), Theme: editor.ThemeDark,
		FormAction: "/__actions/source", CSRFToken: csrf,
		ExtraFields:      map[string]string{"revision": v.Revision, "source_revision": v.SourceRevision, "generation": v.Generation, "fileRevision": fileRevision, "file": v.File, "diskRevision": v.DiskRevision, action.ReturnTargetField: returnTo, "recoveryId": v.SourceDraft.ID, "recoverySequence": strconv.FormatUint(v.SourceDraft.Sequence, 10), "recoveryParentId": v.SourceDraft.ParentID, "recoveryParentHash": v.SourceDraft.ParentHash, "recoveryHash": sourceFingerprint(v.SourceDraft.Source)},
		Code:             &editor.CodeOptions{Language: "cicada", TabWidth: 2, InsertSpaces: true, Gutter: true, Highlights: highlights, Unsaved: v.HasDraft},
		CodeIntelligence: &editor.CodeIntelligence{Language: "cicada", ServerURL: "/__code/analysis"},
		Buttons:          buttons,
		Panels:           []editor.Panel{},
	})
	status := gosx.Fragment()
	if s.notes != nil {
		status = gosx.El("p", gosx.Attrs(gosx.BoolAttr("data-source-recovery-status"), gosx.Attr("role", "status"), gosx.Attr("class", "muted")), gosx.Text("Code edits can be kept as private recovery copies. Use Save file to apply them to the song."))
	}
	surface := e.Render()
	colorStatus := gosx.El("p", gosx.Attrs(gosx.Attr("id", "score-color-status"), gosx.Attr("class", "source-draft-note"), gosx.Attr("role", "status"), gosx.BoolAttr("hidden")),
		gosx.Text("Syntax colors are unavailable. "),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button")), gosx.Text("Retry colors")))
	if studio {
		status = gosx.El("div", gosx.Attrs(gosx.Attr("class", "score-footer")), status, codeClipLink(v, ctx.Request.URL.Query()))
		if changedOnDisk {
			surface = gosx.El("div", gosx.Attrs(gosx.Attr("class", "score-comparison")), conflict, surface)
			conflict = gosx.Fragment()
		}
		issues = gosx.Fragment(issues, scoreIssueBar())
	}
	return ui.Panel(ui.PanelProps{ID: "score", Title: "Score", Description: "Check or save your score."},
		gosx.El("nav", gosx.Attrs(gosx.Attr("class", "toolbar"), gosx.Attr("aria-label", "Project files")), gosx.Fragment(fileLinks...)),
		issues, conflict, recovery, copies,
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "error")), gosx.Text(v.RecoveryError)),
		colorStatus, status, surface)
}

// Map parser byte positions to the editor's UTF-16 positions in one pass.
func utf16Offsets(text string) []int {
	positions := make([]int, len(text)+1)
	units := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		for b := 0; b < size; b++ {
			positions[i+b] = units
		}
		units++
		if r > 0xffff {
			units++
		}
		i += size
		positions[i] = units
	}
	return positions
}

func (s *studioApp) session(ctx *server.Context, v workspace, csrf, selected string) gosx.Node {
	if v.Project == nil {
		return failure(fmt.Errorf("save a valid score to open the session"))
	}
	return s.sessionView(ctx, v, csrf, selected, false)
}

func (s *studioApp) sessionView(ctx *server.Context, v workspace, csrf, selected string, shell bool) gosx.Node {
	p := v.Project
	if shell || len(p.Scenes) == 0 {
		return s.arrangementView(ctx, v, csrf, selected, shell)
	}
	return gosx.Fragment(s.arrangement(ctx, v, csrf, selected), view.SceneLaunchMatrix(p, v.Revision, csrf))
}

var drumOrder = []string{"bd", "sd", "ch", "oh", "cp", "rs", "lt", "mt", "ht", "cb", "cy"}

func field(label string, input gosx.Node) gosx.Node {
	return gosx.El("label", gosx.Attrs(gosx.Attr("class", "field")), gosx.El("span", gosx.Text(label)), input)
}
func textInput(name, value string) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("name", name), gosx.Attr("value", value)))
}
func numberInput(name, value, min, max string) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", name), gosx.Attr("value", value), gosx.Attr("min", min), gosx.Attr("max", max), gosx.Attr("step", "any")))
}
func selectInput(name, value string, choices []string, label ...string) gosx.Node {
	var options []gosx.Node
	for _, choice := range choices {
		attrs := gosx.Attrs(gosx.Attr("value", choice))
		if choice == value {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, gosx.El("option", attrs, gosx.Text(choice)))
	}
	attrs := gosx.Attrs(gosx.Attr("name", name))
	if len(label) > 0 {
		attrs = append(attrs, gosx.Attr("aria-label", label[0]))
	}
	return gosx.El("select", attrs, gosx.Fragment(options...))
}

// loadMixer returns the saved mixer state. A workspace built by loadWorkspace
// carries a loader that reads /api/mixer once per request; without one, each
// call reads it.
func (s *studioApp) loadMixer(ctx *server.Context, v workspace) (mixerState, error) {
	if v.mixer != nil {
		return v.mixer()
	}
	var mixer mixerState
	err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/mixer", nil, &mixer)
	return mixer, err
}

// mergeMixerReturns lists each named return or effect once. The server puts
// delay and reverb in both lists, so a name seen twice keeps one meter and the
// fields of both entries, without a repeated Path.
func mergeMixerReturns(lists ...[]mixerReturn) []mixerReturn {
	var merged []mixerReturn
	index := map[string]int{}
	for _, list := range lists {
		for _, ret := range list {
			at, seen := index[ret.Name]
			if !seen {
				index[ret.Name] = len(merged)
				merged = append(merged, mixerReturn{Name: ret.Name, Kind: ret.Kind, Meter: ret.Meter})
				at = len(merged) - 1
			}
			entry := &merged[at]
			if entry.Meter == "" {
				entry.Meter = ret.Meter
			}
			if entry.Kind == "" {
				entry.Kind = ret.Kind
			}
			for _, f := range ret.Fields {
				if !slices.ContainsFunc(entry.Fields, func(have mixerField) bool { return have.Path == f.Path }) {
					entry.Fields = append(entry.Fields, f)
				}
			}
		}
	}
	return merged
}

// mixerToggleShows reports whether mixerToggle renders a button for f.
func mixerToggleShows(v workspace, f mixerField) bool {
	return f.Supported && v.Edition != 1
}

// mixerFaderShows reports whether mixerFader renders a fader for f.
func mixerFaderShows(v workspace, f mixerField) bool {
	return f.Supported && v.Edition != 1 && f.Descriptor.Max > f.Descriptor.Min
}

// mixerFader shows a strip's level as a vertical fader. The engine saves it once
// per gesture (strip_commit_js.go). Its readout opens exact entry and a
// unity reset, using the same mixer action as Device.
func (s *studioApp) mixerFader(v workspace, csrf, name string, f mixerField, inlineEntry bool) gosx.Node {
	d := f.Descriptor
	if !mixerFaderShows(v, f) {
		return gosx.Fragment()
	}
	value, numeric := f.Value.(float64)
	readout := "off"
	if numeric {
		readout = strconv.FormatFloat(value, 'f', 1, 64)
	} else {
		value = d.Min
	}
	step := "any"
	if d.DisplayStep > 0 {
		step = strconv.FormatFloat(d.DisplayStep, 'f', -1, 64)
	}
	attrs := gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", "value"),
		gosx.Attr("min", strconv.FormatFloat(d.Min, 'f', -1, 64)), gosx.Attr("max", strconv.FormatFloat(d.Max, 'f', -1, 64)), gosx.Attr("step", step),
		gosx.Attr("value", strconv.FormatFloat(value, 'f', -1, 64)))
	level := gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-readout")), gosx.Text(readout), gosx.El("small", gosx.Text(d.Unit)))
	if len(f.Choices) > 0 {
		// The service takes only the listed values for this level (a bus takes
		// "-3dB" or "off") and refuses any other, so the fader shows the level
		// and cannot move. Device sets it.
		hint := name + " level is set in Device: " + strings.Join(f.Choices, " or ")
		attrs = append(attrs, gosx.Attr("aria-label", hint), gosx.Attr("title", hint), gosx.BoolAttr("disabled"))
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-fader")), gosx.El("input", attrs), level)
	}
	attrs = append(attrs, gosx.Attr("aria-label", name+" level fader"), gosx.Attr("data-commit", "settle"))
	levelForm := func(controls ...gosx.Node) gosx.Node {
		fields := []gosx.Node{hidden("path", f.Path), hidden("valueType", "number")}
		return s.form(v, csrf, "mixer", "mixer", append(fields, controls...)...)
	}
	faderAttrs := gosx.Attrs(gosx.Attr("class", "strip-fader"), gosx.Attr("data-mixer-fader", f.Path))
	slider := levelForm(gosx.El("input", attrs))
	if !inlineEntry {
		// The panel page already displays the exact level field below the fader.
		return gosx.El("div", faderAttrs, slider, level)
	}
	exact := ""
	if numeric {
		exact = strconv.FormatFloat(value, 'f', -1, 64)
	}
	input := gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", "value"), gosx.Attr("value", exact), gosx.Attr("placeholder", "off"), gosx.Attr("step", "any"), gosx.Attr("min", strconv.FormatFloat(d.Min, 'f', -1, 64)), gosx.Attr("max", strconv.FormatFloat(d.Max, 'f', -1, 64)), gosx.BoolAttr("required"), gosx.Attr("aria-label", name+" level in dB")))
	var unity gosx.Node = gosx.Fragment()
	if d.Min <= 0 && d.Max >= 0 {
		unity = levelForm(hidden("value", "0"), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("aria-label", "Reset "+name+" level to 0 dB")), gosx.Text("0 dB")))
	}
	precise := gosx.El("details", gosx.Attrs(gosx.Attr("class", "strip-precision"), gosx.Attr("name", "mixer-precision"), gosx.Attr("data-gosx-key", f.Path+"-precision")),
		gosx.El("summary", gosx.Attrs(gosx.Attr("aria-label", fmt.Sprintf("Edit %s level, %s %s", name, readout, d.Unit)), gosx.Attr("title", "Edit "+name+" level")), level),
		levelForm(input, submit("", "", "Set")), unity)
	return gosx.El("div", faderAttrs, slider, precise)
}

// mixerToggle is a one-click mute or solo button. It posts the opposite of the
// saved value through the mixer action, so the change reaches the score and
// Undo restores it. Edition 1 scores confirm an upgrade with each mixer
// change, so they keep only the Set form in Device.
func (s *studioApp) mixerToggle(v workspace, csrf, panel, name, kind string, f mixerField) gosx.Node {
	if !mixerToggleShows(v, f) {
		return gosx.Fragment()
	}
	on := f.Value == true || f.Value == float64(1)
	label := strings.ToUpper(kind[:1])
	button := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "strip-toggle"), gosx.Attr("data-toggle", kind),
		gosx.Attr("aria-pressed", strconv.FormatBool(on)), gosx.Attr("aria-label", strings.ToUpper(kind[:1])+kind[1:]+" "+name),
		gosx.Attr("title", strings.ToUpper(kind[:1])+kind[1:]+" "+name)), gosx.Text(label))
	return s.form(v, csrf, panel, "mixer", hidden("path", f.Path), hidden("valueType", "bool"), hidden("value", strconv.FormatBool(!on)), button)
}

// trackRail returns a function that renders the mute and solo buttons for a
// track in the Arrange rail. It reads the saved mixer state once. When the
// mixer is unavailable, or the score is edition 1, every track gets nothing.
func (s *studioApp) trackRail(ctx *server.Context, v workspace, csrf string) func(string) gosx.Node {
	strips := map[string]mixerStrip{}
	if ctx != nil && s.backend != nil {
		if mixer, err := s.loadMixer(ctx, v); err == nil && mixer.Edition != 1 {
			v.Revision, v.Edition = mixer.Revision, mixer.Edition
			for _, strip := range mixer.Tracks {
				strips[strip.ID] = strip
			}
		}
	}
	return func(track string) gosx.Node {
		var toggles []gosx.Node
		if strip, ok := strips[track]; ok {
			toggles = append(toggles, s.mixerToggle(v, csrf, "session", track, "mute", strip.Fields["mute"]), s.mixerToggle(v, csrf, "session", track, "solo", strip.Fields["solo"]))
		}
		input := gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("value", track), gosx.Attr("aria-label", "New name for "+track), gosx.BoolAttr("required")))
		form := ui.Form(ui.FormProps{Action: "/__actions/track-rename", CSRF: csrf, Revision: v.Revision, ReturnTo: "/?panel=session", Class: "action-form"}, hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("track", track), input, gosx.El("p", gosx.Attrs(gosx.Attr("class", "rail-rename-hint")), gosx.Text("Stop playback before renaming.")), submit("", "", "Rename track"))
		label := "Rename"
		if ctx != nil && ctx.Request.URL.Path == "/studio" {
			label = "✎"
		}
		rename := gosx.El("details", gosx.Attrs(gosx.Attr("class", "rail-rename"), gosx.BoolAttr("data-discard-on-close")), gosx.El("summary", gosx.Attrs(gosx.Attr("aria-label", "Rename "+track), gosx.Attr("title", "Rename "+track)), gosx.Text(label)), form, s.form(v, csrf, "session", "track-delete", hidden("track", track), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("aria-label", "Delete track "+track)), gosx.Text("Delete track"))))
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "rail-toggles")), gosx.Fragment(toggles...), rename)
	}
}

// mixerPanShows reports whether mixerPan renders a slider for f.
func mixerPanShows(v workspace, f mixerField) bool {
	_, numeric := f.Value.(float64)
	return f.Supported && v.Edition != 1 && numeric && f.Descriptor.Max > f.Descriptor.Min
}

// mixerPan shows a track's pan as a horizontal range that saves once per
// gesture, like the level fader. The reset button returns it to centre. The
// numeric Set field in Device stays for exact values.
func (s *studioApp) mixerPan(v workspace, csrf, name string, f mixerField) gosx.Node {
	d := f.Descriptor
	value, _ := f.Value.(float64)
	if !mixerPanShows(v, f) {
		return gosx.Fragment()
	}
	step := "0.01"
	if d.DisplayStep > 0 {
		step = strconv.FormatFloat(d.DisplayStep, 'f', -1, 64)
	}
	text := panText(value)
	input := gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", "value"),
		gosx.Attr("min", strconv.FormatFloat(d.Min, 'f', -1, 64)), gosx.Attr("max", strconv.FormatFloat(d.Max, 'f', -1, 64)), gosx.Attr("step", step),
		gosx.Attr("value", strconv.FormatFloat(value, 'f', -1, 64)), gosx.Attr("aria-label", name+" pan"), gosx.Attr("aria-valuetext", panSpoken(value)), gosx.Attr("data-commit", "settle")))
	reset := s.form(v, csrf, "mixer", "mixer", hidden("path", f.Path), hidden("valueType", "number"), hidden("value", "0"),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "strip-pan-reset"), gosx.Attr("aria-label", "Centre "+name+" pan"), gosx.Attr("title", "Centre pan"), gosx.Attr("disabled", value == 0)), gosx.Text("C")))
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-pan"), gosx.Attr("data-mixer-pan", f.Path)),
		s.form(v, csrf, "mixer", "mixer", hidden("path", f.Path), hidden("valueType", "number"), input),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-pan-readout")), gosx.Text(text)), reset)
}

// panText names a pan position: C for centre, otherwise the side and the
// distance from centre in percent.
func panText(value float64) string {
	percent := int(math.Round(math.Abs(value) * 100))
	switch {
	case percent == 0:
		return "C"
	case value < 0:
		return "L" + strconv.Itoa(percent)
	}
	return "R" + strconv.Itoa(percent)
}

// panSpoken is the aria-valuetext for a pan position. The engine writes the
// same words while the thumb moves (strip_commit_js.go).
func panSpoken(value float64) string {
	percent := int(math.Round(math.Abs(value) * 100))
	switch {
	case percent == 0:
		return "centre"
	case value < 0:
		return strconv.Itoa(percent) + "% left"
	}
	return strconv.Itoa(percent) + "% right"
}

// stripMeter is the markup for one live level meter. The UI engine finds it by
// data-meter ("track:id", "bus:id", "return:a" or "master") and writes
// --rms, --peak and --hold (0 to 1 over -60 to +6 dBFS), data-clip and the
// aria-label at most twice a second. The label is not a live region.
func stripMeter(id, name string) gosx.Node {
	span := func(class string) gosx.Node {
		return gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-meter__"+class), gosx.Attr("aria-hidden", "true")))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-meter"), gosx.Attr("data-meter", id), gosx.Attr("data-meter-name", name), gosx.Attr("data-clip", "false"),
		gosx.Attr("role", "img"), gosx.Attr("aria-live", "off"), gosx.Attr("aria-label", name+" meter, no signal")),
		span("peak"), span("rms"), span("hold"), span("clip"))
}

// masterLoudness holds the master strip's loudness, gain-reduction, and
// phase correlation readouts. The engine fills them from /api/meters.
func masterLoudness() gosx.Node {
	var rows []gosx.Node
	for _, item := range []struct{ key, label string }{{"momentary", "Momentary LUFS"}, {"short_term", "Short-term LUFS"}, {"integrated", "Integrated LUFS"}, {"true_peak", "True peak dBTP"}} {
		rows = append(rows, gosx.El("div", gosx.El("dt", gosx.Text(item.label)), gosx.El("dd", gosx.Attrs(gosx.Attr("data-loudness", item.key)), gosx.Text("—"))))
	}
	grRow := func(kind, label string, over bool) gosx.Node {
		var extra []gosx.Node
		if over {
			extra = append(extra, gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-over-lamp"), gosx.Attr("data-master-over", "false")), gosx.Text("OVER")))
		}
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-pro-row")),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-pro-label")), gosx.Text(label)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-gr-bar"), gosx.Attr("data-master-gr", kind), gosx.Attr("role", "img"), gosx.Attr("aria-label", label)),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-gr-bar__fill"))),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-gr-bar__hold"))),
			),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-pro-val"), gosx.Attr("data-master-gr-text", kind)), gosx.Text("0.0")),
			gosx.Fragment(extra...),
		)
	}
	corrRow := gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-pro-row")),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-pro-label")), gosx.Text("Phase")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-corr-bar"), gosx.Attr("data-master-corr", ""), gosx.Attr("data-corr-warn", "false"), gosx.Attr("role", "img"), gosx.Attr("aria-label", "Stereo phase correlation -1 to +1")),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-corr-bar__zero"))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-corr-bar__thumb"))),
		),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "strip-pro-val"), gosx.Attr("data-master-corr-text", "")), gosx.Text("—")),
	)
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-master-telemetry")),
		gosx.El("dl", gosx.Attrs(gosx.Attr("class", "strip-loudness"), gosx.Attr("aria-label", "Master loudness")), gosx.Fragment(rows...)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "strip-master-pro"), gosx.Attr("aria-label", "Master dynamics and correlation")),
			grRow("comp", "Comp", false),
			grRow("lim", "Lim", true),
			corrRow,
		),
	)
}

// mixerField is the exact-value form of one mixer field: a labelled input and
// Set. Device shows it for the selected channel. A field the service does not
// support shows as not available, with the reason.
func (s *studioApp) mixerField(v workspace, csrf, label string, f mixerField) gosx.Node {
	if !f.Supported {
		return mixerUnavailable(label, f.Reason)
	}
	value := fmt.Sprint(f.Value)
	if f.Value == nil {
		// A control whose off has no number, such as an unset echo highpass.
		value = "off"
	}
	valueType := "text"
	input := textInput("value", value)
	descriptor := f.Descriptor
	if descriptor.Unit != "" {
		label += " (" + descriptor.Unit + ")"
	}
	switch f.Value.(type) {
	case float64:
		valueType = "number"
		step := "any"
		if descriptor.DisplayStep > 0 {
			step = strconv.FormatFloat(descriptor.DisplayStep, 'f', -1, 64)
		}
		input = gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("step", step), gosx.Attr("min", descriptor.Min), gosx.Attr("max", descriptor.Max), gosx.Attr("name", "value"), gosx.Attr("value", value)))
	case bool:
		valueType = "bool"
		input = selectInput("value", value, []string{"false", "true"})
	}
	if descriptor.Curve == "toggle" {
		// Default registry values are numeric, while explicit source values are
		// booleans. Both use the same domain boolean action.
		valueType = "bool"
		value = strconv.FormatBool(f.Value == true || f.Value == float64(1))
		input = gosx.El("select", gosx.Attrs(gosx.Attr("name", "value")),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "false"), gosx.Attr("selected", value == "false")), gosx.Text("Off")),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "true"), gosx.Attr("selected", value == "true")), gosx.Text("On")))
	}
	if descriptor.Off {
		valueType = "text"
		input = textInput("value", value)
		label += " · off or " + fmt.Sprintf("%g to %g", descriptor.Min, descriptor.Max)
	}
	if descriptor.Curve == "enum" && len(descriptor.Values) > 0 {
		valueType = "text"
		input = selectInput("value", value, descriptor.Values)
	}
	if len(f.Choices) > 0 {
		// The service takes these values as the score writes them ("-3dB",
		// "off"), so they post as text.
		valueType = "text"
		current := f.SourceValue
		if current == "" {
			current = value + descriptor.Unit
		}
		input = choiceInput(current, f.Choices)
	}
	fields := []gosx.Node{hidden("path", f.Path), hidden("valueType", valueType), field(label, input), submit("", "", "Set")}
	if v.Edition == 1 {
		fields = append(fields, upgradeConfirm())
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "mixer-control")), s.form(v, csrf, "mixer", "mixer", fields...))
}

// choiceInput is a select over the only values a field takes. When the saved
// value is not one of them it leads with that value, which cannot be chosen,
// so the control never shows a choice that is not saved.
func choiceInput(current string, choices []string) gosx.Node {
	saved := slices.ContainsFunc(choices, func(choice string) bool { return strings.EqualFold(choice, current) })
	attrs := gosx.Attrs(gosx.Attr("name", "value"))
	var options []gosx.Node
	if !saved {
		attrs = append(attrs, gosx.BoolAttr("required"))
		options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", ""), gosx.BoolAttr("selected"), gosx.BoolAttr("disabled")), gosx.Text(current)))
	}
	for _, choice := range choices {
		option := gosx.Attrs(gosx.Attr("value", choice))
		if strings.EqualFold(choice, current) {
			option = append(option, gosx.BoolAttr("selected"))
		}
		options = append(options, gosx.El("option", option, gosx.Text(choice)))
	}
	return gosx.El("select", attrs, gosx.Fragment(options...))
}

func (s *studioApp) history(ctx *server.Context, v workspace, csrf string) gosx.Node {
	var history struct {
		Edits []struct {
			ID    uint64 `json:"id"`
			Label string `json:"label"`
			Diff  string `json:"diff"`
		} `json:"edits"`
		Events []struct {
			Bar    int64  `json:"bar"`
			Step   int64  `json:"step"`
			Detail string `json:"detail"`
		} `json:"events"`
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/history", nil, &history); err != nil {
		return failure(err)
	}
	var rows []gosx.Node
	for index := len(history.Edits) - 1; index >= 0; index-- {
		edit := history.Edits[index]
		rows = append(rows, gosx.El("details", gosx.El("summary", gosx.Text(edit.Label)), gosx.El("pre", gosx.Attrs(gosx.Attr("class", "history-diff")), gosx.Text(edit.Diff)), s.form(v, csrf, "history", "revert", hidden("id", strconv.FormatUint(edit.ID, 10)), submit("", "", "Restore this revision"))))
	}
	for _, event := range history.Events {
		rows = append(rows, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(fmt.Sprintf("Bar %d / step %d · %s", event.Bar, event.Step, event.Detail))))
	}
	return ui.Panel(ui.PanelProps{ID: "history", Title: "History", Description: "Source changes and transport events."}, gosx.Fragment(rows...))
}

func (s *studioApp) voices(v workspace) gosx.Node {
	if v.Project == nil {
		return failure(fmt.Errorf("save a valid score to inspect instruments"))
	}
	var cards []gosx.Node
	for _, track := range v.Project.Tracks {
		var fields []gosx.Node
		keys := make([]string, 0, len(track.Params))
		for key := range track.Params {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := track.Params[key]
			text := value.Text
			if value.Number != nil {
				text = strconv.FormatFloat(*value.Number, 'f', -1, 64) + value.Unit
			}
			fields = append(fields, gosx.El("dt", gosx.Text(key)), gosx.El("dd", gosx.Text(text)))
		}
		cards = append(cards, gosx.El("section", gosx.Attrs(gosx.Attr("class", "strip")), gosx.El("h3", gosx.Text(track.ID+" · "+track.Kind)), gosx.El("dl", gosx.Fragment(fields...))))
	}
	for _, instrument := range v.Project.Instruments {
		var params []gosx.Node
		for _, p := range instrument.Params {
			params = append(params, gosx.El("li", gosx.Text(fmt.Sprintf("%s = %g%s", p.ID, p.Default, p.Unit))))
		}
		cards = append(cards, gosx.El("section", gosx.Attrs(gosx.Attr("class", "strip")), gosx.El("h3", gosx.Text(instrument.ID+" · "+instrument.Mode)), gosx.El("ul", gosx.Fragment(params...))))
	}
	return ui.Panel(ui.PanelProps{ID: "voices", Title: "Instruments", Description: "Declared voices and track overrides. Edit their definitions in Score."}, gosx.El("div", gosx.Attrs(gosx.Attr("class", "strips")), gosx.Fragment(cards...)))
}

func (s *studioApp) export(ctx *server.Context, v workspace, csrf string) gosx.Node {
	var status exportView
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/export", nil, &status); err != nil {
		return failure(err)
	}
	status.project()
	button := gosx.El("button", gosx.Attrs(gosx.Attr("id", "export-render-button"), gosx.Attr("type", "submit"), gosx.Attr("disabled", status.Busy)), gosx.Text("Render WAV"))
	message := ""
	if state, ok := action.States(ctx.Request)["export"]; ok {
		message = state.Message()
	}
	feedback := gosx.El("p", gosx.Attrs(gosx.Attr("class", "form-status"), gosx.Attr("role", "status")), gosx.Text(message))
	form := s.form(v, csrf, "export", "export", hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), field("Target LUFS", numberInput("target_lufs", "-16", "-70", "0")), field("True peak ceiling (dBTP)", numberInput("true_peak_max", "-1", "-24", "0")), field("Tolerance (LU)", numberInput("tolerance", "1", "0", "10")), field("Sample rate", selectInput("rate", "48000", []string{"44100", "48000", "96000"})), field("PCM bits", selectInput("bits", "24", []string{"16", "24", "32"})), button, feedback)
	progress := gosx.El("section", gosx.Attrs(gosx.Attr("id", "export-result"), gosx.Attr("class", "export-result"), gosx.Attr("data-gosx-live-src", "/api/export"), gosx.Attr("data-gosx-live-interval", "1s"), gosx.Attr("data-gosx-live-focus", "allow"), gosx.Attr("aria-busy", strconv.FormatBool(status.Busy)), gosx.Attr("data-gosx-live-bind-attr", "aria-busy:busy")),
		gosx.El("h3", gosx.Text("Render delivery")),
		gosx.El("p", gosx.Attrs(gosx.Attr("data-gosx-live-bind", "progress"), gosx.Attr("role", "status")), gosx.Text(status.Progress)),
		gosx.El("p", gosx.Attrs(gosx.Attr("data-gosx-live-bind", "version"), gosx.Attr("role", "status")), gosx.Text(status.Version)),
		gosx.El("p", gosx.Attrs(gosx.Attr("data-gosx-live-bind", "quality")), gosx.Text(status.Quality)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("data-gosx-live-bind", "fileName")), gosx.Text(status.FileName)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "error"), gosx.Attr("data-gosx-live-bind", "error")), gosx.Text(status.Error)),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", status.DownloadURL), gosx.BoolAttr("download"), gosx.Attr("hidden", status.DownloadHidden), gosx.Attr("data-gosx-live-bind-attr", "href:downloadURL,hidden:downloadHidden"), gosx.Attr("data-gosx-live-bind", "downloadLabel")), gosx.Text(status.DownloadLabel)))
	return ui.Panel(ui.PanelProps{ID: "export", Title: "Render & export", Description: "Deliver your finished mix, individual tracks, or instrument notes."}, gosx.El("div", gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Exports use saved music. Save Code changes and keep takes before rendering.")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), form), progress), s.stemsExportPanel(ctx, v, csrf), s.midiExportPanel(ctx, v, csrf))
}
