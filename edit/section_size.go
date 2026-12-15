package edit

import (
	"fmt"
	"strconv"
)

// SetSectionSize sets the number of players that sound each note of a
// recorded instrument on the desktop. All tracks using the sampler change.
// Reserve enough voices for chords and overlapping releases.
//
// Example: {"kind":"setsectionsize","name":"grand","players":4,"voices":12}
type SetSectionSize struct {
	Name    string `json:"name" cicada:"required"`    // a sample-pack sampler owned by the project
	Players int    `json:"players" cicada:"required"` // players per note, 1–16
	Voices  int    `json:"voices" cicada:"required"`  // total voices reserved on each track, players to 32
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
		if max(1, sampler.Players) == in.Players && sampler.Voices == in.Voices {
			return nil
		}
		st := newStaged(ctx)
		src := st.source(owner)
		node, w, err := declaration(src, []string{"sampler_decl"}, in.Name)
		if err != nil {
			return err
		}
		var spans []Span
		for i := 0; i < node.NamedChildCount(); i++ {
			child := node.NamedChild(i)
			var value string
			switch w.Text(w.Field(child, "name")) {
			case "voices":
				value = strconv.Itoa(in.Voices)
				if sampler.Players == 0 && in.Players > 1 {
					value += " players = " + strconv.Itoa(in.Players)
				}
			case "players":
				value = strconv.Itoa(in.Players)
			default:
				continue
			}
			target := w.Field(child, "value")
			spans = append(spans, Span{int(target.StartByte()), int(target.EndByte()), value, owner})
		}
		if len(spans) == 0 {
			return fmt.Errorf("sampler %q has no voice setting", in.Name)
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
