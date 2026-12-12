package notation

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
)

// Document keeps the exact source alongside its concrete syntax tree. Editors
// can inspect the tree and still print the original text byte for byte.
type Document struct {
	Root   *gts.Node
	Walker *walk.Walker
	source []byte
}

func ParseDocument(source []byte) (*Document, error) {
	owned := bytes.Clone(source)
	root, walker, err := ParseTree(owned)
	if err != nil {
		return nil, err
	}
	return &Document{Root: root, Walker: walker, source: owned}, nil
}

func Print(document *Document) []byte {
	if document == nil {
		return nil
	}
	return bytes.Clone(document.source)
}

// Format normalizes whitespace while retaining comments, string contents,
// pitch spelling, and note modifiers. It only accepts grammar-valid source.
func Format(document *Document) ([]byte, error) {
	if document == nil || document.Root == nil || document.Walker == nil {
		return nil, fmt.Errorf("nil Cicada document")
	}
	var sections []string
	var comments []string
	commentEnd := 0 // last source row of the pending comment block
	for i := 0; i < document.Root.NamedChildCount(); i++ {
		node := document.Root.NamedChild(i)
		kind := document.Walker.Type(node)
		if kind == "comment" {
			// A blank line before this comment ends the pending block, which
			// then stays a section of its own, as the author spaced it.
			if len(comments) > 0 && int(node.StartPoint().Row) > commentEnd+1 {
				sections = append(sections, strings.Join(comments, "\n"))
				comments = nil
			}
			comments = append(comments, strings.TrimSpace(document.Walker.Text(node)))
			commentEnd = lastRow(node)
			continue
		}
		var section string
		if kind == "integer" {
			section = "cicada " + document.Walker.Text(node)
		} else {
			start, end := node.StartByte(), node.EndByte()
			if int(end) > len(document.source) || start > end {
				return nil, fmt.Errorf("invalid syntax span")
			}
			if kind == "live_decl" || kind == "midi_decl" {
				section = formatLiveDeclaration(node, document.Walker)
			} else if kind == "lfo_decl" || kind == "envelope_decl" || kind == "sway_decl" || kind == "contour_decl" || kind == "mod_decl" {
				section = formatModulatorDeclaration(node, document.Walker)
			} else {
				section = formatDeclaration(document.source[start:end])
			}
			if kind == "track_decl" || kind == "bus_decl" || kind == "master_decl" || kind == "export_decl" {
				section = formatMixerDeclaration(section, kind)
			}
			if kind == "scene_decl" {
				section = formatSceneDeclaration(section, document.source[start:end], node, document.Walker, pos(document.Walker, node).Line)
			}
			if kind == "drum_pattern" {
				section = formatDrumRows(section, node, document.Walker)
			}
		}
		if len(comments) > 0 {
			if int(node.StartPoint().Row) > commentEnd+1 {
				// A blank line after the comments: a section heading, not the
				// declaration's own comment.
				sections = append(sections, strings.Join(comments, "\n"))
			} else {
				section = strings.Join(comments, "\n") + "\n" + section
			}
			comments = nil
		}
		sections = append(sections, section)
	}
	if len(comments) > 0 {
		sections = append(sections, strings.Join(comments, "\n"))
	}
	formatted := []byte(strings.Join(sections, "\n\n") + "\n")
	// A formatter must never publish source the grammar rejects (for example
	// by turning an identifier into a number-shaped token), so reparse the
	// candidate before returning it to any caller that writes it out.
	if _, err := ParseDocument(formatted); err != nil {
		return nil, fmt.Errorf("formatter produced a score that does not parse: %w", err)
	}
	return formatted, nil
}

// lastRow is the last source row a node covers. A node that ends at the start
// of a row, after its newline, ends on the row before.
func lastRow(node *gts.Node) int {
	end := node.EndPoint()
	if end.Column == 0 && end.Row > node.StartPoint().Row {
		return int(end.Row) - 1
	}
	return int(end.Row)
}

func formatMixerDeclaration(section, kind string) string {
	lines := strings.Split(section, "\n")
	if len(lines) < 3 {
		return section
	}
	type lineGroup struct {
		order int
		key   string
		lines []string
		seq   int
	}
	order := map[string]int{"level": 0, "pan": 1, "mute": 2, "solo": 3, "insert": 4, "out": 6}
	if kind == "export_decl" {
		order = map[string]int{"rate": 0, "bits": 1, "tail": 2, "loudness": 3, "true_peak": 4, "normalize": 5}
	}
	var groups []lineGroup
	var pending []string
	sequence := 0
	for _, line := range lines[1 : len(lines)-1] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || trimmed == "" {
			pending = append(pending, line)
			continue
		}
		key := ""
		if equal := strings.Index(trimmed, " = "); equal >= 0 {
			key = trimmed[:equal]
		}
		rank, found := order[key]
		if strings.HasPrefix(key, "send ") {
			rank, found = 5, true
		}
		if !found {
			rank = 100
		}
		item := append([]string(nil), pending...)
		pending = nil
		item = append(item, line)
		groups = append(groups, lineGroup{order: rank, key: key, lines: item, seq: sequence})
		sequence++
	}
	if len(pending) > 0 {
		if len(groups) > 0 {
			groups[len(groups)-1].lines = append(groups[len(groups)-1].lines, pending...)
		} else {
			groups = append(groups, lineGroup{order: 100, lines: pending, seq: sequence})
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].order != groups[j].order {
			return groups[i].order < groups[j].order
		}
		if groups[i].order == 5 && groups[i].key != groups[j].key {
			return groups[i].key < groups[j].key
		}
		return groups[i].seq < groups[j].seq
	})
	out := []string{lines[0]}
	for _, group := range groups {
		out = append(out, group.lines...)
	}
	out = append(out, lines[len(lines)-1])
	return strings.Join(out, "\n")
}

type sceneFormatAssignment struct {
	path    bool
	line    int
	content []string
}

func formatSceneDeclaration(formatted string, source []byte, node *gts.Node, walker *walk.Walker, firstLine int) string {
	lines := strings.Split(formatted, "\n")
	if len(lines) < 3 {
		return formatted
	}
	type assignmentPosition struct {
		line int
		path bool
	}
	var positions []assignmentPosition
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if walker.Type(child) != "scene_assignment" {
			continue
		}
		positions = append(positions, assignmentPosition{line: pos(walker, child).Line, path: SceneAssignmentIsSetting(walker.Text(walker.Field(child, "target")), walker.Text(walker.Field(child, "value")))})
	}
	// The CST traversal already follows source order. Keep a sorted copy as a
	// guard for parser implementations that expose extra nodes between fields.
	sort.SliceStable(positions, func(i, j int) bool { return positions[i].line < positions[j].line })
	commentLines := sceneCommentLines(source, firstLine)
	commentIndex, assignmentIndex := 0, 0
	var bindings, settings []*sceneFormatAssignment
	var pending []string
	var current *sceneFormatAssignment
	for _, line := range lines[1 : len(lines)-1] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			commentLine := firstLine
			if commentIndex < len(commentLines) {
				commentLine = commentLines[commentIndex]
			}
			commentIndex++
			if current != nil && commentLine == current.line {
				current.content = append(current.content, line)
			} else {
				pending = append(pending, line)
			}
			continue
		}
		if equal := strings.Index(trimmed, " = "); equal >= 0 && assignmentIndex < len(positions) {
			position := positions[assignmentIndex]
			assignmentIndex++
			item := &sceneFormatAssignment{path: position.path, line: position.line, content: append(pending, line)}
			pending = nil
			if item.path {
				settings = append(settings, item)
			} else {
				bindings = append(bindings, item)
			}
			current = item
			continue
		}
		pending = append(pending, line)
	}
	if len(pending) > 0 {
		if current != nil {
			current.content = append(current.content, pending...)
		} else {
			bindings = append(bindings, &sceneFormatAssignment{content: pending})
		}
	}
	out := []string{lines[0]}
	for _, group := range bindings {
		out = append(out, group.content...)
	}
	for _, group := range settings {
		out = append(out, group.content...)
	}
	out = append(out, lines[len(lines)-1])
	return strings.Join(out, "\n")
}

func sceneCommentLines(source []byte, firstLine int) []int {
	var lines []int
	line := firstLine
	inString, escaped := false, false
	for i := 0; i < len(source); i++ {
		c := source[i]
		if c == '\n' {
			line++
			inString, escaped = false, false
			continue
		}
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '/' {
			lines = append(lines, line)
			for i < len(source) && source[i] != '\n' {
				i++
			}
			if i < len(source) {
				line++
			}
		}
	}
	return lines
}

type formatToken struct {
	text    string
	comment bool
}

func lexFormat(source []byte) []formatToken {
	var tokens []formatToken
	for i := 0; i < len(source); {
		c := source[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		start := i
		if c == '/' && i+1 < len(source) && source[i+1] == '/' {
			i += 2
			for i < len(source) && source[i] != '\n' {
				i++
			}
			tokens = append(tokens, formatToken{text: string(source[start:i]), comment: true})
			continue
		}
		if c == '"' {
			i++
			for i < len(source) {
				if source[i] == '\\' && i+1 < len(source) {
					i += 2
				} else if source[i] == '"' {
					i++
					break
				} else {
					i++
				}
			}
			tokens = append(tokens, formatToken{text: string(source[start:i])})
			continue
		}
		if c == '-' && i+1 < len(source) && source[i+1] == '>' {
			i += 2
			tokens = append(tokens, formatToken{text: "->"})
			continue
		}
		if c == '>' && i+1 < len(source) && source[i+1] == '=' {
			i += 2
			tokens = append(tokens, formatToken{text: ">="})
			continue
		}
		if strings.ContainsRune("{}:;=(),|", rune(c)) {
			i++
			tokens = append(tokens, formatToken{text: string(c)})
			continue
		}
		for i < len(source) {
			if source[i] == ' ' || source[i] == '\t' || source[i] == '\r' || source[i] == '\n' || (strings.ContainsRune("{}:;=(),|", rune(source[i])) || source[i] == '>' && i+1 < len(source) && source[i+1] == '=' || source[i] == '-' && i+1 < len(source) && source[i+1] == '>') || (source[i] == '/' && i+1 < len(source) && source[i+1] == '/') {
				break
			}
			i++
		}
		tokens = append(tokens, formatToken{text: string(source[start:i])})
	}
	return tokens
}

type formatFrame struct {
	kind       string
	assignment int
	entryCount int
}

func formatDeclaration(source []byte) string {
	tokens := lexFormat(source)
	var lines []string
	var line string
	var frames []formatFrame
	indent := 0
	flush := func() {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, strings.Repeat("  ", indent)+trimmed)
		}
		line = ""
	}
	glue := false // the next word continues the current step, as in 7,~
	word := func(value string) {
		if line != "" && !glue && !strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "(") {
			line += " "
		}
		line += value
		glue = false
	}
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token.comment {
			flush()
			line = token.text
			flush()
			continue
		}
		value := canonicalNumericUnit(token.text)
		if len(frames) > 0 {
			frame := &frames[len(frames)-1]
			next := i + 1
			for next < len(tokens) && tokens[next].comment {
				next++
			}
			if (frame.kind == "instrument" && (value == "octave" || value == "param" || value == "voice") ||
				frame.kind == "voice" && (value == "let" || value == "out") ||
				frame.kind == "pattern" && next < len(tokens) && tokens[next].text == ":") && strings.TrimSpace(line) != "" {
				flush()
			}
			if frame.kind == "pattern" && frame.assignment == 3 && value != "}" {
				flush()
				frame.assignment = 0
			}
			if frame.kind == "pattern" && i+1 < len(tokens) && tokens[i+1].text == "=" && strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "use ") {
				flush()
			}
			if (frame.kind == "track" || frame.kind == "fx" || frame.kind == "scene" || frame.kind == "kit" || frame.kind == "bus" || frame.kind == "master" || frame.kind == "export" || frame.kind == "asset" || frame.kind == "clip" || frame.kind == "sampler") && frame.assignment == 3 && value != "}" && value != "->" && !(strings.HasPrefix(strings.TrimSpace(line), "send ") && value == "pre") {
				flush()
				frame.assignment = 0
			}
			if frame.kind == "song" && frame.entryCount > 0 && value != "}" {
				flush()
				frame.entryCount = 0
			}
			if frame.kind == "pattern" && value == "use" && strings.TrimSpace(line) != "" {
				flush()
			}
			// One timeline entry per line in an arrangement. A placement or
			// marker line already ends at its closing brace, so only a tempo step
			// needs a break; a name such as a pattern called marker never does.
			if frame.kind == "arrange" && (value == "tempo" || value == "place" || value == "marker") && strings.HasPrefix(strings.TrimSpace(line), "tempo ") {
				flush()
			}
			// One point per line in an automation lane. recall takes the position
			// that follows it, so the line breaks before recall, not after it.
			if frame.kind == "automate" && (value == "recall" || strings.HasPrefix(value, "@") && strings.TrimSpace(line) != "recall") && strings.TrimSpace(line) != "" {
				flush()
			}
		}
		switch value {
		case "{":
			kind := ""
			if parts := strings.Fields(line); len(parts) > 0 {
				kind = parts[0]
				if kind == "pattern" && len(parts) > 2 && parts[2] == "performance" {
					kind = "performance"
				}
			}
			if i+1 < len(tokens) && tokens[i+1].text == "}" {
				line = strings.TrimRight(line, " ") + " {}"
				i++
				continue
			}
			if (kind == "place" || kind == "marker") && len(frames) > 0 && frames[len(frames)-1].kind == "arrange" {
				// A placement's fields stay on its line: place a t p { at = @1.1.1 length = 2bars }.
				line = strings.TrimRight(line, " ") + " { "
				frames = append(frames, formatFrame{kind: "inline"})
				continue
			}
			line = strings.TrimRight(line, " ") + " {"
			flush()
			indent++
			frames = append(frames, formatFrame{kind: kind})
		case "}":
			if len(frames) > 0 && frames[len(frames)-1].kind == "inline" {
				line = strings.TrimRight(line, " ") + " }"
				frames = frames[:len(frames)-1]
				flush()
				continue
			}
			flush()
			if indent > 0 {
				indent--
			}
			if len(frames) > 0 {
				frames = frames[:len(frames)-1]
			}
			line = "}"
			flush()
		case ";":
			if len(frames) > 0 {
				kind := frames[len(frames)-1].kind
				if kind == "performance" || kind == "note" || kind == "gesture-group" {
					line = strings.TrimRight(line, " ") + ";"
				}
			}
			flush()
		case "->":
			line = strings.TrimRight(line, " ") + " -> "
			if len(frames) > 0 {
				frames[len(frames)-1].assignment = 2
			}
		case ">=":
			line = strings.TrimRight(line, " ") + " >= "
		case "=":
			line = strings.TrimRight(line, " ") + " = "
			if len(frames) > 0 {
				frame := &frames[len(frames)-1]
				if frame.kind == "track" || frame.kind == "fx" || frame.kind == "scene" || frame.kind == "pattern" || frame.kind == "kit" || frame.kind == "bus" || frame.kind == "master" || frame.kind == "export" || frame.kind == "asset" || frame.kind == "clip" || frame.kind == "sampler" {
					frame.assignment = 2
				}
			}
		case ":":
			line = strings.TrimRight(line, " ") + ": "
		case "(":
			// A call's parenthesis follows its function name; a grouping
			// parenthesis keeps its space after an operator: a * (b + c).
			trimmed := strings.TrimRight(line, " ")
			if trimmed == "" || strings.HasSuffix(trimmed, "(") || endsWithName(trimmed) {
				line = trimmed + "("
			} else {
				line = trimmed + " ("
			}
		case ")":
			line = strings.TrimRight(line, " ") + ")"
		case ",":
			if len(frames) > 0 && (frames[len(frames)-1].kind == "pattern" || frames[len(frames)-1].kind == "phrase") {
				// In steps a comma lowers the octave of the note before it, and
				// any further octave marks or modifiers belong to the same step.
				line = strings.TrimRight(line, " ") + ","
				glue = i+1 < len(tokens) && strings.ContainsAny(tokens[i+1].text[:1], "'^~*%?")
			} else {
				line = strings.TrimRight(line, " ") + ", "
			}
		case "|":
			line = strings.TrimRight(line, " ") + " | "
		default:
			word(value)
			if len(frames) > 0 {
				frame := &frames[len(frames)-1]
				if (frame.kind == "track" || frame.kind == "fx" || frame.kind == "scene" || frame.kind == "pattern" || frame.kind == "kit" || frame.kind == "bus" || frame.kind == "master" || frame.kind == "export" || frame.kind == "asset" || frame.kind == "clip" || frame.kind == "sampler") && frame.assignment == 2 {
					frame.assignment = 3
				}
				if frame.kind == "song" {
					frame.entryCount++
				}
			}
		}
	}
	flush()
	return strings.Join(lines, "\n")
}

// FormatDrumHits prints four cells per beat. Each string is one parsed hit,
// so ratchets and chance suffixes stay attached to their cell.
func FormatDrumHits(hits []string) string {
	formatted, _ := formatDrumSegment(hits, 0)
	return formatted
}

func formatDrumSegment(items []string, firstCell int) (string, int) {
	var out strings.Builder
	cell := firstCell
	needSpace := false
	for _, item := range items {
		if item == "|" {
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteByte('|')
			needSpace = true
			continue
		}
		if needSpace || (cell > firstCell && cell%4 == 0) {
			out.WriteByte(' ')
		}
		out.WriteString(item)
		cell++
		needSpace = false
	}
	return out.String(), cell
}

func formatDrumRows(section string, pattern *gts.Node, walker *walk.Walker) string {
	lines := strings.Split(section, "\n")
	lineIndex := 0
	for i := 0; i < pattern.NamedChildCount(); i++ {
		lane := pattern.NamedChild(i)
		if walker.Type(lane) != "drum_lane" {
			continue
		}
		label := strings.TrimSuffix(walker.Text(walker.Field(lane, "name")), ":") + ":"
		for lineIndex < len(lines) {
			line := lines[lineIndex]
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, label+" ") || trimmed == label {
				indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
				replacement := formatDrumLaneLines(lane, walker, label, indent)
				end := lineIndex + len(replacement)
				if end > len(lines) {
					return section
				}
				updated := make([]string, 0, len(lines)-end+lineIndex+len(replacement))
				updated = append(updated, lines[:lineIndex]...)
				updated = append(updated, replacement...)
				lines = append(updated, lines[end:]...)
				lineIndex += len(replacement)
				break
			}
			lineIndex++
		}
	}
	return strings.Join(lines, "\n")
}

func formatDrumLaneLines(lane *gts.Node, walker *walk.Walker, label, indent string) []string {
	segments := [][]string{{}}
	var comments []string
	for i := 0; i < lane.ChildCount(); i++ {
		child := lane.Child(i)
		switch walker.Type(child) {
		case "drum_hit":
			last := len(segments) - 1
			segments[last] = append(segments[last], strings.Join(strings.Fields(walker.Text(child)), ""))
		case "|":
			last := len(segments) - 1
			segments[last] = append(segments[last], "|")
		case "comment":
			comments = append(comments, walker.Text(child))
			segments = append(segments, nil)
		}
	}
	firstLine, cell := formatDrumSegment(segments[0], 0)
	lines := []string{indent + label + " " + firstLine}
	for i, comment := range comments {
		lines = append(lines, indent+comment)
		items := segments[i+1]
		if len(items) > 0 {
			restLine, nextCell := formatDrumSegment(items, cell)
			lines = append(lines, indent+strings.Repeat(" ", len(label)+1)+restLine)
			cell = nextCell
		}
	}
	return lines
}

// canonicalNumericUnit rewrites only grammar-valid decimal literals
// (-?[0-9]+(\.[0-9]+)?, as in the number token) with a unit. It must not use
// strconv.ParseFloat: that accepts case-insensitive inf and nan, so a legal
// identifier such as infdb would become infdB, which the grammar rejects.
func canonicalNumericUnit(value string) string {
	lower := strings.ToLower(value)
	for _, unit := range []struct{ source, printed string }{
		{"khz", "kHz"}, {"hz", "Hz"}, {"db", "dB"},
	} {
		if !strings.HasSuffix(lower, unit.source) {
			continue
		}
		number := value[:len(value)-len(unit.source)]
		if isGrammarDecimal(number) {
			return number + unit.printed
		}
	}
	return value
}

// isGrammarDecimal reports whether value matches the decimal part of the
// grammar's number token: -?[0-9]+(\.[0-9]+)?
func isGrammarDecimal(value string) bool {
	i := 0
	if i < len(value) && value[i] == '-' {
		i++
	}
	digits := 0
	for i < len(value) && value[i] >= '0' && value[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return false
	}
	if i < len(value) && value[i] == '.' {
		i++
		fraction := 0
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
			fraction++
		}
		if fraction == 0 {
			return false
		}
	}
	return i == len(value)
}

func endsWithName(line string) bool {
	c := line[len(line)-1]
	return c == '_' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// Use CST statement boundaries rather than line breaks: live statements may
// share a source line, and smooth belongs to its macro declaration.
func formatLiveDeclaration(node *gts.Node, w *walk.Walker) string {
	var ends []uint32
	var visit func(*gts.Node)
	visit = func(n *gts.Node) {
		switch w.Type(n) {
		case "live_land", "live_phrase", "live_count_in", "live_record", "live_macro", "live_macro_map", "live_layer", "live_attack", "live_release", "live_state", "live_stinger", "live_transition", "midi_port", "midi_track", "midi_cc", "midi_note":
			ends = append(ends, n.EndByte())
			return
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i))
		}
	}
	visit(node)
	var source bytes.Buffer
	start := node.StartByte()
	for _, end := range ends {
		source.Write(w.Src[start:end])
		source.WriteByte(';')
		start = end
	}
	source.Write(w.Src[start:node.EndByte()])
	return formatDeclaration(source.Bytes())
}
