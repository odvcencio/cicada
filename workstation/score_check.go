package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"m31labs.dev/cicada/internal/studiohttp"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

// A check can retain a private draft but must never enter a save route,
// even when a malformed or obsolete form has no project file.
func (s *studioApp) checkSource(ctx *action.Context) error {
	file := ctx.FormData["file"]
	source, ok := ctx.FormData["content"]
	if file == "" || !ok {
		return action.Validation("Choose a project file and supply its text to check.", nil, ctx.FormData)
	}
	source = strings.ReplaceAll(source, "\r\n", "\n")
	// Native form posts use CRLF. Match the text that the browser can still be editing.
	ctx.FormData["content"] = source
	req := studiohttp.FileCheck{Version: 1, File: file, Source: &source}
	var checked studiohttp.FileCheckResult
	err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/files/check", req, &checked)
	values := s.preserveDraft(ctx)
	if err != nil || checked.File != file || checked.Schema != studiohttp.FileCheckSchema || checked.Issues == nil {
		result := action.Error(http.StatusServiceUnavailable, "Studio could not check this draft. The saved file is unchanged.")
		var cause *backendError
		if errors.As(err, &cause) && cause.Status >= 400 && cause.Status < 500 {
			result = action.Error(cause.Status, cause.Message)
		}
		result.Result.Values = values
		return result
	}
	data, err := json.Marshal(checked)
	if err != nil {
		return err
	}
	if checked.Valid {
		ctx.SetResult(action.Result{OK: true, Message: "File check passed. Draft is not saved.", Data: data, Values: values})
		return nil
	}
	// The notification shares space with the transport and the editor.
	// Send the detailed list separately so even a long report stays usable.
	message := "File check failed."
	for _, issue := range checked.Issues {
		if issue.Severity == "error" {
			message = issue.Code + ": " + issue.Message
			if issue.Line > 0 {
				message = fmt.Sprintf("%s:%d:%d %s", issue.File, issue.Line, max(1, issue.Column), message)
			}
			break
		}
	}
	if n := len(checked.Issues); n > 1 {
		message = fmt.Sprintf("File check found %d issues. %s", n, message)
	}
	result := action.Validation(message, nil, values)
	result.Result.Data = data
	return result
}

// Keep every action outside the editor form. Navigating a report must never
// submit a save, change the buffer or take over its native undo history.
func scoreIssueBar() gosx.Node {
	step := func(action, title, shortcut, glyph string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-issue-step", action),
			gosx.Attr("title", title), gosx.Attr("aria-label", title), gosx.Attr("aria-keyshortcuts", shortcut)), gosx.Text(glyph))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "score-issues"), gosx.Attr("role", "region"),
		gosx.Attr("aria-label", "File check"), gosx.BoolAttr("hidden")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "score-issue-controls")),
			step("previous", "Previous issue (Shift+F8)", "Shift+F8", "‹"),
			gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-issue-count"))),
			step("next", "Next issue (F8)", "F8", "›")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-issue-jump"), gosx.Attr("aria-live", "polite")),
			gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-issue-position"))),
			gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-issue-message")), gosx.Text("Go to issue"))),
		gosx.El("details", gosx.El("summary", gosx.Text("Issues")),
			gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-issue-list")))))
}
