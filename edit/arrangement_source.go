package edit

import (
	"bytes"
	"fmt"
	"strings"

	"m31labs.dev/cicada/notation"
)

// arrangementFile returns only a supplied project buffer. Source positions
// come from the complete project, while patch offsets stay local to its owner.
// Semantic diagnostics are left to final compilation so an edit can repair an
// invalid position or overlap.
func arrangementFile(ctx *Context) ([]byte, string, error) {
	score, diagnostics, err := ctx.ParseProject()
	if err != nil {
		return nil, "", err
	}
	for _, d := range diagnostics {
		if d.Code == "CICADA-SYNTAX" && d.Severity == "error" {
			if source, ok := ctx.FileSource(d.Position.File); ok {
				if _, _, syntax := notation.ParseTree(source); syntax != nil {
					return nil, "", syntax
				}
			}
			return nil, "", fmt.Errorf("%d:%d: %s", d.Position.Line, d.Position.Column, d.Message)
		}
	}
	if score == nil || score.Arrange == nil {
		return nil, "", fmt.Errorf("this score uses scenes; named placements require an arrange block")
	}
	path := score.Arrange.Position.File
	if path == "" {
		path = ctx.Options.Path
	}
	if source, ok := ctx.FileSource(path); ok {
		return source, path, nil
	}
	return nil, "", fmt.Errorf("arrangement is outside the editable project sources")
}

// MoveClip and ResizeClip only supply times produced by FormatPosition
// and FormatLength. arrangementFile has checked syntax and parsed this
// exact revision. Reuse the value position, then let the normal project
// compile validate the change. A host without matching source positions
// still gets the standalone syntax-tree edit.
func setClipTime(ctx *Context, source []byte, file, name, field, text string) ([]byte, error) {
	m := ctx.MeterMap()
	if _, err := notation.MusicalTicks(m, text, field == "at"); err != nil {
		return nil, err
	}
	score, _, err := ctx.ParseProject()
	if err != nil {
		return nil, err
	}
	if score != nil && score.Arrange != nil {
		for i := range score.Arrange.Placements {
			p := &score.Arrange.Placements[i]
			if p.Name != name {
				continue
			}
			for _, param := range p.Params {
				if param.Name != field {
					continue
				}
				if span, ok := clipTimeSpan(source, file, param); ok {
					span.Text = text
					return ReplaceSpan(source, file, span)
				}
				break
			}
			break
		}
	}
	return notation.SetPlacementField(m, source, name, field, text)
}

func clipTimeSpan(source []byte, file string, p notation.Param) (Span, bool) {
	at := p.ValuePosition
	if at.Line < 1 || at.Column < 1 || p.Value == "" || strings.ContainsAny(p.Value, " \t\r\n") {
		return Span{}, false
	}
	start, err := Offset(source, file, at)
	if err != nil || start == 0 || !strings.ContainsRune(" \t\r\n=", rune(source[start-1])) ||
		!bytes.HasPrefix(source[start:], []byte(p.Value)) {
		return Span{}, false
	}
	end := start + len(p.Value)
	// Avoid replacing a prefix of a longer literal if a host supplies a
	// normalized value. The tree handles less common spellings and trivia.
	if end < len(source) && !strings.ContainsRune(" \t\r\n}", rune(source[end])) {
		return Span{}, false
	}
	return Span{File: file, Start: start, End: end}, true
}
