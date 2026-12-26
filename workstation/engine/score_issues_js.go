//go:build js && wasm

package main

import (
	"strconv"
	"strings"
	"syscall/js"
)

// Keep the report in the browser. Only the selected issue and an explicitly
// opened page of the list cross the bridge. Never rebuild the editor.
type scoreIssues struct {
	bar, input, text, rows js.Value
	file                   string
	positions              *scorePositions
	index                  int
	jumped                 bool
}

func (u *workspaceUI) bindScoreIssues(document js.Value) {
	var report scoreIssues
	u.listen(document, "gosx:form:result", func(event js.Value) {
		detail := event.Get("detail")
		if !workspacePresent(detail) || !strings.HasSuffix(workspaceString(detail, "action"), "/__actions/source") {
			return
		}
		result := detail.Get("result")
		if !workspacePresent(result) {
			return
		}
		data, values := result.Get("data"), result.Get("values")
		if !workspacePresent(values) || !workspacePresent(data) || workspaceString(data, "schema") != "cicada.studio_check_file.v1" {
			return
		}
		input := u.root.Call("querySelector", "#score textarea")
		bar := u.root.Call("querySelector", "#score .score-issues")
		if !workspacePresent(input) || !workspacePresent(bar) {
			return
		}
		file := workspaceString(data, "file")
		if file != workspaceFieldValue(input.Get("form"), "file") || !input.Get("value").Equal(values.Get("content")) {
			// The result belongs to a replaced file or an older edit.
			return
		}
		report.clear()
		rows := data.Get("issues")
		if !workspacePresent(rows) || rows.Length() == 0 {
			return
		}
		report = scoreIssues{bar: bar, input: input, text: input.Get("value"), rows: rows, file: file}
		bar.Set("hidden", false)
		report.show(0, false)
	})
	invalidate := func(event js.Value) {
		if event.Get("target").Equal(report.input) && !report.current() {
			report.clear()
		}
	}
	u.listen(document, "input", invalidate)
	u.listen(document, "gosx:remote-input", invalidate)
	u.listen(document, "toggle", func(event js.Value) {
		target := event.Get("target")
		if report.contains(target) && target.Get("open").Truthy() && report.current() {
			report.list(report.index / issuePageSize * issuePageSize)
		}
	})
	u.listen(document, "click", func(event js.Value) {
		target := event.Get("target")
		if !report.contains(target) || target.Get("closest").Type() != js.TypeFunction {
			return
		}
		button := target.Call("closest", "button")
		if !workspacePresent(button) {
			return
		}
		workspaceStop(event)
		if !report.current() {
			report.clear()
			return
		}
		if page, err := strconv.Atoi(workspaceAttr(button, "data-issue-page")); err == nil {
			report.list(page)
			report.find("[data-issue-index]").Call("focus")
			return
		}
		index := report.index
		switch workspaceAttr(button, "data-issue-step") {
		case "previous":
			index--
		case "next":
			index++
		default:
			if row, err := strconv.Atoi(workspaceAttr(button, "data-issue-index")); err == nil {
				index = row
			}
		}
		report.show(index, true)
	})
	u.listen(document, "keydown", func(event js.Value) {
		if !workspacePresent(report.bar) || event.Get("isComposing").Truthy() || event.Get("ctrlKey").Bool() || event.Get("altKey").Bool() || event.Get("metaKey").Bool() {
			return
		}
		target := event.Get("target")
		if !target.Equal(report.input) && !report.contains(target) {
			return
		}
		switch workspaceString(event, "key") {
		case "Escape":
			if details := report.find("details"); details.Get("open").Bool() {
				workspaceStop(event)
				details.Set("open", false)
				report.input.Call("focus")
			}
		case "F8":
			if !report.current() {
				report.clear()
				return
			}
			workspaceStop(event)
			index := report.index
			if event.Get("shiftKey").Bool() {
				index--
			} else if report.jumped {
				index++
			}
			report.show(index, true)
		}
	})
}

func (r *scoreIssues) find(selector string) js.Value {
	return r.bar.Call("querySelector", selector)
}

func (r *scoreIssues) contains(node js.Value) bool {
	return workspacePresent(r.bar) && r.bar.Call("contains", node).Bool()
}

func (r *scoreIssues) current() bool {
	return workspacePresent(r.input) && r.input.Get("isConnected").Bool() && r.bar.Get("isConnected").Bool() &&
		r.input.Get("value").Equal(r.text) && workspaceFieldValue(r.input.Get("form"), "file") == r.file
}

func (r *scoreIssues) clear() {
	if workspacePresent(r.bar) && r.bar.Get("isConnected").Bool() {
		r.bar.Set("hidden", true)
		r.find("details").Set("open", false)
		r.find("[data-issue-list]").Call("replaceChildren")
	}
	*r = scoreIssues{}
}

func issueColumn(issue js.Value) int {
	if col := issue.Get("column"); col.Type() == js.TypeNumber && col.Int() > 0 {
		return col.Int()
	}
	return 1
}

func issueLabel(issue js.Value) (string, string) {
	location := workspaceString(issue, "file")
	if issue.Get("line").Truthy() {
		location += ":" + strconv.Itoa(issue.Get("line").Int()) + ":" + strconv.Itoa(issueColumn(issue))
	}
	return location, workspaceString(issue, "code") + " · " + workspaceString(issue, "message")
}

func (r *scoreIssues) show(index int, jump bool) {
	count := r.rows.Length()
	r.index = (index%count + count) % count
	issue := r.rows.Index(r.index)
	file := workspaceString(issue, "file")
	position, message := issueLabel(issue)
	r.find("details").Set("open", false)
	r.find("[data-issue-count]").Set("textContent", strconv.Itoa(r.index+1)+" / "+strconv.Itoa(count))
	r.find("[data-issue-position]").Set("textContent", position)
	r.find("[data-issue-message]").Set("textContent", message)
	domSet(r.bar, "data-severity", workspaceString(issue, "severity"))
	link := r.find("[data-issue-jump]")
	canJump := file == r.file && issue.Get("line").Truthy()
	link.Set("disabled", !canJump)
	domSet(link, "title", position+" "+message)
	if !jump {
		return
	}
	r.jumped = true
	if !canJump {
		// A different tab may have its own unsaved text. Never move
		// that caret to a location computed on the saved version.
		r.find("summary").Call("focus")
		return
	}
	if r.positions == nil {
		r.positions = indexScorePositions(r.text.String())
	}
	offset, ok := r.positions.offset(issue.Get("line").Int(), issueColumn(issue))
	if !ok {
		return
	}
	r.input.Call("focus", map[string]any{"preventScroll": true})
	r.input.Call("setSelectionRange", offset, offset)
	revealScorePosition(r.input.Call("closest", "#score"), r.input, offset)
	r.input.Call("dispatchEvent", js.Global().Get("Event").New("select", map[string]any{"bubbles": true}))
}

const issuePageSize = 40

func (r *scoreIssues) list(start int) {
	if start < 0 || start >= r.rows.Length() {
		return
	}
	doc := r.bar.Get("ownerDocument")
	page := doc.Call("createDocumentFragment")
	add := func(attr string, index int, text string) {
		b := doc.Call("createElement", "button")
		b.Set("type", "button")
		domSet(b, attr, strconv.Itoa(index))
		b.Set("textContent", text)
		if attr == "data-issue-index" && index == r.index {
			domSet(b, "aria-current", "true")
		}
		page.Call("appendChild", b)
	}
	if start > 0 {
		add("data-issue-page", start-issuePageSize, "Previous issues")
	}
	end := min(start+issuePageSize, r.rows.Length())
	for i := start; i < end; i++ {
		at, message := issueLabel(r.rows.Index(i))
		add("data-issue-index", i, strconv.Itoa(i+1)+"  "+at+"  "+message)
	}
	if end < r.rows.Length() {
		add("data-issue-page", end, "More issues")
	}
	list := r.find("[data-issue-list]")
	list.Call("replaceChildren", page)
	list.Set("scrollTop", 0)
}
