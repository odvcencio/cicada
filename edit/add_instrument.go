package edit

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/notation"
)

// AddInstrument publishes one checked instrument graph and a pitched track
// that plays it. The submitted graph stays editable in the score.
//
// Example: {"kind":"addinstrument","track":"handmade","declaration":"instrument hand_voice { voice poly { out = sine(pitch) * adsr(gate, 5ms, 200ms, 0.6, 180ms) * velocity * 0.08 } }"}
type AddInstrument struct {
	Track       string `json:"track" cicada:"required"`       // name of the new pitched track
	Declaration string `json:"declaration" cicada:"required"` // one self-contained instrument declaration
}

func (AddInstrument) Kind() string { return "addinstrument" }

func init() {
	Register("addinstrument", func() Intent { return &AddInstrument{} })
	Handle("addinstrument", addInstrument)
}

func addInstrument(ctx *Context, intent Intent) error {
	in := intent.(*AddInstrument)
	definition, err := instrument.ParseDeclaration(in.Declaration)
	if err != nil {
		return err
	}
	score, err := validScore(ctx, "adding an instrument")
	if err != nil {
		return err
	}
	if score.Version < 2 {
		return fmt.Errorf("adding an instrument graph requires an edition-2 score")
	}
	name := definition.Name
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	if plan.Names[name] || notation.BuiltinVoice(score.Version, name) {
		return fmt.Errorf("%s already names a sound or declaration. Choose another instrument name", name)
	}
	source := strings.TrimSpace(in.Declaration)
	newline := Newline(ctx.Source)
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\n", newline)
	ctx.Source, err = insertAfterLast(ctx.Source, []string{"instrument_decl"}, []string{"track_decl"}, source)
	if err != nil {
		return err
	}
	ctx.plan = nil
	if err := addTrack(ctx, &AddTrack{Name: in.Track, Voice: name}); err != nil {
		return err
	}
	ctx.SetLabel("Instrument added · " + name)
	return nil
}
