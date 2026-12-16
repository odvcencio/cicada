package edit

import (
	"fmt"
	"strconv"
)

// SetSectionSize sets the number of players that sound each note of a
// recorded instrument on the desktop. All tracks using the sampler change.
// Reserve enough voices for chords and overlapping releases. Optional
// phrasing controls range from 0 to 1. Omit one to keep its value.
//
// Example: {"kind":"setsectionsize","name":"grand","players":4,"voices":12,"pressure_depth":0.8,"independence":0.5}
type SetSectionSize struct {
	Name          string   `json:"name" cicada:"required"`    // a sample-pack sampler owned by the project
	Players       int      `json:"players" cicada:"required"` // players per note, 1–16
	Voices        int      `json:"voices" cicada:"required"`  // total voices reserved on each track, players to 32
	PressureDepth *float64 `json:"pressure_depth,omitempty"`  // gain and brightness response to pressure
	Independence  *float64 `json:"independence,omitempty"`    // independent phrasing for two or more players
	Breath        *float64 `json:"breath,omitempty"`          // soften detached entrances and releases
}

func (SetSectionSize) Kind() string { return "setsectionsize" }
func init() {
	Register("setsectionsize", func() Intent { return &SetSectionSize{} })
	Handle("setsectionsize", setSectionSize)
}
func setSectionSize(ctx *Context, intent Intent) error {
	in := intent.(*SetSectionSize)
	if in.Players < 1 || in.Players > 16 || in.Voices < in.Players || in.Voices > 32 {
		return fmt.Errorf("choose 1–16 players and reserve at least one voice per player, up to 32")
	}
	score, err := validScore(ctx, "sizing a recorded section")
	if err != nil {
		return err
	}
	for _, sampler := range score.Samplers {
		if sampler.Name != in.Name || sampler.Pack == "" {
			continue
		}
		owner := sampler.Position.File
		if owner == "" {
			owner = ctx.Options.Path
		}
		for _, file := range projectFiles(ctx) {
			if file.path == owner && file.library {
				return fmt.Errorf("choose a sampler owned by this project")
			}
		}
		changes := make(map[string]string)
		var order []string
		for _, control := range []struct {
			key  string
			old  float64
			next *float64
		}{
			{"pressure_depth", sampler.PressureDepth, in.PressureDepth},
			{"independence", sampler.Independence, in.Independence},
			{"breath", sampler.Breath, in.Breath},
		} {
			n := control.old
			if control.next != nil {
				n = *control.next
			}
			if !(n >= 0 && n <= 1) {
				return fmt.Errorf("choose a value between 0 and 1 for %s", control.key)
			}
			if control.key == "independence" && n > 0 && in.Players < 2 {
				return fmt.Errorf("set independence to 0 for a solo player")
			}
			if n != control.old {
				changes[control.key] = strconv.FormatFloat(n, 'f', -1, 64)
				order = append(order, control.key)
			}
		}
		if max(1, sampler.Players) == in.Players && sampler.Voices == in.Voices && len(changes) == 0 {
			return nil
		}
		st := newStaged(ctx)
		src := st.source(owner)
		node, w, err := declaration(src, []string{"sampler_decl"}, in.Name)
		if err != nil {
			return err
		}
		var spans []Span
		voices := -1
		for i := 0; i < node.NamedChildCount(); i++ {
			child := node.NamedChild(i)
			var value string
			name := w.Text(w.Field(child, "name"))
			switch name {
			case "voices":
				voices = len(spans)
				value = strconv.Itoa(in.Voices)
				if sampler.Players == 0 && in.Players > 1 {
					value += " players = " + strconv.Itoa(in.Players)
				}
			case "players":
				value = strconv.Itoa(in.Players)
			default:
				value = changes[name]
				if value == "" {
					continue
				}
				delete(changes, name)
			}
			target := w.Field(child, "value")
			spans = append(spans, Span{int(target.StartByte()), int(target.EndByte()), value, owner})
		}
		if voices < 0 {
			return fmt.Errorf("sampler %q has no voice setting", in.Name)
		}
		for _, key := range order {
			if value, add := changes[key]; add {
				spans[voices].Text += " " + key + " = " + value
			}
		}
		updated, err := PatchSpans(src, owner, spans)
		if err != nil {
			return err
		}
		st.set(owner, updated)
		if err := commitPackMapping(st); err != nil {
			return err
		}
		ctx.SetLabel(fmt.Sprintf("%s · %d players per note", in.Name, in.Players))
		return nil
	}
	return fmt.Errorf("choose a sampler with a recorded pack")
}
