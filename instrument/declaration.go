package instrument

import (
	"fmt"

	"m31labs.dev/cicada/notation"
)

// ParseDeclaration checks one self-contained instrument graph. Comments are
// allowed so that draft audition and publication can use the same source.
func ParseDeclaration(source string) (notation.Instrument, error) {
	var empty notation.Instrument
	if len(source) == 0 || len(source) > 32<<10 {
		return empty, fmt.Errorf("write one instrument declaration of up to 32 KiB")
	}
	text := []byte(source)
	root, walker, err := notation.ParseTree(text)
	if err != nil {
		return empty, err
	}
	var name string
	for i := range root.ChildCount() {
		node := root.Child(i)
		switch walker.Type(node) {
		case "instrument_decl":
			if name != "" {
				return empty, fmt.Errorf("write exactly one instrument declaration")
			}
			name = walker.Text(walker.Field(node, "name"))
		case "comment":
		default:
			return empty, fmt.Errorf("the draft can contain one instrument declaration and its comments")
		}
	}
	if name == "" {
		return empty, fmt.Errorf("give the instrument a name")
	}
	// The notation validator requires a playable score. Add a scratch track
	// only after checking that the draft contains no other declarations.
	probe := source + "\ntrack instrument_probe " + name + " {}\npattern graph_probe notes { c4 . . . }\nscene draft_audition { instrument_probe = graph_probe }\nsong { draft_audition }\n"
	score, diagnostics := notation.ParseEdition([]byte(probe), 2)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			return empty, fmt.Errorf("line %d, column %d. %s", d.Position.Line, d.Position.Column, d.Message)
		}
	}
	if score == nil || len(score.Instruments) != 1 {
		return empty, fmt.Errorf("write exactly one instrument declaration")
	}
	definition := score.Instruments[0]
	program, diagnostics := Compile(definition)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			return empty, fmt.Errorf("line %d, column %d. %s", d.Position.Line, d.Position.Column, d.Message)
		}
	}
	if program == nil {
		return empty, fmt.Errorf("the instrument must compile to a playable graph")
	}
	return definition, nil
}
