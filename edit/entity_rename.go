package edit

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/notation"
)

// RenameEntity renames a track, pattern, scene, or user group bus and updates
// every reference across the editable project in one revision-checked Undo
// step. Reserved mixer buses (music, sfx, master) cannot be renamed.
//
// Example: {"kind":"renameentity","entity":"track:bass","name":"sub"}
// Example: {"kind":"renameentity","entity":"pattern:riff","name":"groove"}
// Example: {"kind":"renameentity","entity":"scene:main","name":"verse"}
type RenameEntity struct {
	Entity EntityID `json:"entity" cicada:"required"` // track:<name>, pattern:<name>, scene:<name>, or bus:<name>
	Name   string   `json:"name" cicada:"required"`   // the new name
}

func (RenameEntity) Kind() string { return "renameentity" }

func init() {
	Register("renameentity", func() Intent { return &RenameEntity{} })
	Handle("renameentity", handleRenameEntity)
}

func handleRenameEntity(ctx *Context, intent Intent) error {
	in := intent.(*RenameEntity)
	kind, old := in.Entity.Kind(), in.Entity.Name()
	switch kind {
	case KindTrack, KindPattern, KindScene:
		return renameEntity(ctx, &Rename{Entity: in.Entity, Name: in.Name})
	case KindBus:
		return renameBus(ctx, old, in.Name)
	default:
		return refuse("unknown_entity", "entity", "renameentity takes a track, pattern, scene, or bus, not %q", in.Entity)
	}
}

func renameBus(ctx *Context, old, next string) error {
	if old == "" {
		return refuse("unknown_bus", "entity", "choose a bus to rename")
	}
	if old == "music" || old == "sfx" || old == "master" {
		return refuse("reserved_name", "entity", "built-in bus %s cannot be renamed", old)
	}
	score, err := validScore(ctx, "renaming a bus")
	if err != nil {
		return err
	}
	var found *notation.Bus
	for i := range score.Buses {
		if score.Buses[i].Name == old {
			found = &score.Buses[i]
			break
		}
	}
	if found == nil {
		return refuse("unknown_bus", "entity", "unknown bus %q", old)
	}
	if next == old {
		return refuse("name_unchanged", "name", "bus %s already has that name", old)
	}
	if !ValidMixerIdentifier(next) {
		return refuse("invalid_name", "name", "invalid bus name %q: use lowercase letters, digits, _ and -, at most 64 bytes", next)
	}
	if next == "music" || next == "sfx" || next == "master" {
		return refuse("reserved_name", "name", "%s is a reserved mixer bus name", next)
	}
	if namespace, ok := score.LibraryAliases[next]; ok {
		return refuse("name_taken", "name", "%s is the name of the imported library %s", next, namespace)
	}
	if mixerNameTaken(score, next) {
		return refuse("name_taken", "name", "%s already names an effect, a track or a bus", next)
	}

	st := newStaged(ctx)
	prefix := old + "."
	references := 0
	for _, file := range projectFiles(ctx) {
		if file.library {
			continue
		}
		src := st.source(file.path)
		root, walker, err := notation.ParseTree(src)
		if err != nil {
			return err
		}
		var spans []Span
		addPrefix := func(node interface{ StartByte() uint32; EndByte() uint32 }, text string) {
			if strings.HasPrefix(text, prefix) {
				start := int(node.StartByte())
				spans = append(spans, Span{Start: start, End: start + len(old), Text: next, File: file.path})
				references++
			}
		}
		for i := 0; i < root.NamedChildCount(); i++ {
			decl := root.NamedChild(i)
			switch walker.Type(decl) {
			case "bus_decl":
				nameNode := walker.Field(decl, "name")
				if walker.Text(nameNode) == old {
					spans = append(spans, Span{Start: int(nameNode.StartByte()), End: int(nameNode.EndByte()), Text: next, File: file.path})
				}
			case "track_decl":
				for j := 0; j < decl.NamedChildCount(); j++ {
					child := decl.NamedChild(j)
					param := child
					if walker.Type(child) == "mix_setting" && child.NamedChildCount() > 0 {
						param = child.NamedChild(0)
					}
					if walker.Type(param) != "param_decl" {
						continue
					}
					fieldName := walker.Text(walker.Field(param, "name"))
					if fieldName == "out" || fieldName == "bus" {
						val := walker.Field(param, "value")
						if walker.Text(val) == old {
							spans = append(spans, Span{Start: int(val.StartByte()), End: int(val.EndByte()), Text: next, File: file.path})
							references++
						}
					}
				}
			case "scene_decl":
				for j := 0; j < decl.NamedChildCount(); j++ {
					child := decl.NamedChild(j)
					if walker.Type(child) == "scene_setting" {
						pathNode := walker.Field(child, "path")
						addPrefix(pathNode, walker.Text(pathNode))
					}
				}
			case "automate_decl":
				pathNode := walker.Field(decl, "path")
				addPrefix(pathNode, walker.Text(pathNode))
			case "mod_decl":
				targetNode := walker.Field(decl, "target")
				addPrefix(targetNode, walker.Text(targetNode))
			case "midi_decl":
				for j := 0; j < decl.NamedChildCount(); j++ {
					child := decl.NamedChild(j)
					if walker.Type(child) == "midi_mapping" {
						targetNode := walker.Field(child, "target")
						addPrefix(targetNode, walker.Text(targetNode))
					}
				}
			case "live_decl":
				for j := 0; j < decl.NamedChildCount(); j++ {
					child := decl.NamedChild(j)
					if walker.Type(child) == "live_macro" {
						targetNode := walker.Field(child, "target")
						addPrefix(targetNode, walker.Text(targetNode))
					}
				}
			case "fx_decl":
				for j := 0; j < decl.NamedChildCount(); j++ {
					child := decl.NamedChild(j)
					if walker.Type(child) == "param_decl" && walker.Text(walker.Field(child, "name")) == "sidechain" {
						val := walker.Field(child, "value")
						text := walker.Text(val)
						unquoted := strings.Trim(text, `"`)
						if unquoted == old {
							start := int(val.StartByte())
							if text != unquoted {
								start++
							}
							spans = append(spans, Span{Start: start, End: start + len(old), Text: next, File: file.path})
							references++
						}
					}
				}
			}
		}
		if len(spans) > 0 {
			updated, err := PatchSpans(src, file.path, spans)
			if err != nil {
				return err
			}
			st.set(file.path, updated)
		}
	}
	ds, err := stagedDiagnostics(st)
	if err != nil {
		return err
	}
	if errs := errorsOf(ds); len(errs) > 0 {
		uses := make([]string, 0, len(errs))
		for _, d := range errs {
			uses = append(uses, diagnosticText(ctx, d))
		}
		return &ReasonError{Reason: "rename_incomplete", Field: "entity", Uses: uses, Message: fmt.Sprintf("renaming bus %s to %s leaves the score invalid: %s", old, next, strings.Join(uses, "; "))}
	}
	st.commit()
	ctx.SetLabel(fmt.Sprintf("Bus %s renamed to %s (%d reference%s)", old, next, references, plural(references)))
	return nil
}
