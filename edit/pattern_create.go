package edit

import (
	"bytes"
	"fmt"
	"strings"

	"m31labs.dev/cicada/patternmachine"
)

// CreatePattern creates a grid for a track's instrument. An optional
// scene assignment is part of the same edit, validation, and Undo entry.
//
// Example: {"kind":"createpattern","name":"riff-2","track":"bass","steps":16,"scene":"break","starter":"arpeggio"}
// Example: {"kind":"createpattern","name":"riff-2","track":"bass","steps":16,"starter":"empty"}
// Example: {"kind":"createpattern","name":"riff-2","track":"bass","steps":16,"starter":"pulse"}
// Example: {"kind":"createpattern","name":"pad-2","track":"keys","steps":16,"starter":"chords"}
// Example: {"kind":"createpattern","name":"beat-2","track":"drums","steps":16,"starter":"backbeat"}
// Example: {"kind":"createpattern","name":"riff-2","track":"bass","steps":16,"starter":"machine","machine":{"version":1,"seed":7,"bars":1,"root":9,"scale":"minor","density":60,"motion":40}}
type CreatePattern struct {
	Name    string                 `json:"name" cicada:"required"`                                             // the new pattern's name
	Track   string                 `json:"track" cicada:"required"`                                            // the track whose instrument the grid is for
	Steps   int                    `json:"steps" cicada:"required"`                                            // 1–64 steps. For machine v1 use bars × 16. For v2 use bars × beats × 16 / unit.
	Scene   string                 `json:"scene,omitempty"`                                                    // a scene that plays the new pattern on the track
	Starter string                 `json:"starter,omitempty" values:"starter" cicada:"selects" when:"machine"` // what the grid starts with; chords needs a notes pattern and backbeat a drum track
	Machine *patternmachine.Recipe `json:"machine,omitempty" when:"starter=machine"`                           // for starter machine. Version 2 needs variation with the song meter and mode new, rhythm or fill. For rhythm or fill, supply source velocities (0–127) or drum lanes (0–9).
}

func (CreatePattern) Kind() string { return "createpattern" }

func init() {
	Register("createpattern", func() Intent { return &CreatePattern{} })
	Handle("createpattern", createPattern)
}

func createPattern(ctx *Context, intent Intent) error {
	in := intent.(*CreatePattern)
	if !patternName.MatchString(in.Name) || in.Name == "off" || in.Name == "keep" || in.Name == "stop" {
		return fmt.Errorf("choose a lowercase pattern name of at most 64 letters, digits, underscores, or hyphens; off, keep, and stop are scene controls")
	}
	if in.Steps < 1 || in.Steps > 64 {
		return fmt.Errorf("pattern length must be 1–64 steps")
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return fmt.Errorf("score must validate before creating a pattern")
	}
	for _, p := range score.Patterns {
		if p.Name == in.Name {
			return fmt.Errorf("pattern %q already exists", in.Name)
		}
	}
	for _, clip := range score.Clips {
		if clip.Name == in.Name {
			return fmt.Errorf("clip %q already exists; choose another pattern name", in.Name)
		}
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	kind := ""
	instrumentKind := ""
	var lanes []string
	for _, track := range plan.Tracks {
		if track.ID != in.Track {
			continue
		}
		instrumentKind = track.Kind
		switch track.Kind {
		case "audio":
			return fmt.Errorf("audio tracks use clips; choose an instrument or drum track")
		case "acid":
			kind = "acid"
		case "drums":
			kind, lanes = "drums", []string{"bd", "sd", "ch"}
			if in.Machine != nil {
				lanes = append(lanes, "oh", "rs")
			}
		default:
			kind = "notes"
			for _, kit := range score.Kits {
				if kit.Name == track.Kind {
					kind = "drums"
					for _, binding := range kit.Bindings {
						lanes = append(lanes, binding.Lane)
					}
				}
			}
		}
		break
	}
	if kind == "" {
		return fmt.Errorf("choose an instrument or drum track")
	}
	if in.Starter == "chords" {
		for _, instrument := range score.Instruments {
			if instrument.Name == instrumentKind && instrument.Mode == "mono" {
				return fmt.Errorf("held chords need a polyphonic instrument; choose a pulse or arpeggio for this sound")
			}
		}
	}
	var rows map[string]string
	var velocities string
	if in.Machine != nil {
		if in.Starter != "machine" || in.Steps != in.Machine.Steps() {
			return fmt.Errorf("generated pattern length must match its recipe")
		}
		if in.Machine.Version == 2 {
			if err := in.Machine.Validate(); err != nil {
				return err
			}
			beats, unit := 4, 4
			if meter := score.SongMeter(); meter != nil {
				beats, unit = int(meter.Beats), int(meter.Unit)
			}
			if in.Machine.Variation.Beats != beats || in.Machine.Variation.Unit != unit {
				return fmt.Errorf("pattern machine meter must match the song's %d/%d meter", beats, unit)
			}
		}
		generated, err := patternmachine.Generate(*in.Machine, kind, lanes)
		if err != nil {
			return err
		}
		rows, velocities = generated.SourceRows(kind, lanes)
	} else {
		rows, err = patternStarter(in.Starter, kind, score.Scale, lanes, in.Steps)
	}
	if err != nil {
		return err
	}
	newline := "\n"
	if bytes.Contains(ctx.Source, []byte("\r\n")) {
		newline = "\r\n"
	}
	var body strings.Builder
	fmt.Fprintf(&body, "pattern %s %s steps=%d {%s", in.Name, kind, in.Steps, newline)
	if in.Machine != nil {
		fmt.Fprintf(&body, "  step = 1/16%s  gate = 70%%%s", newline, newline)
	}
	if kind == "drums" {
		for _, lane := range lanes {
			fmt.Fprintf(&body, "  %s: %s%s", lane, rows[lane], newline)
		}
	} else {
		fmt.Fprintf(&body, "  %s%s", rows[""], newline)
		if velocities != "" {
			fmt.Fprintf(&body, "  velocity: %s%s", velocities, newline)
		}
	}
	body.WriteString("}" + newline)
	// Appending leaves all existing declarations and their comments byte-for-
	// byte intact. Cicada declarations may appear after the song or arrangement.
	updated := append(bytes.Clone(ctx.Source), []byte(newline+newline+body.String())...)
	if in.Scene != "" {
		ctx.Source = updated
		updated, err = bindPatternSource(ctx, in.Scene, in.Track, in.Name)
		if err != nil {
			return err
		}
	}
	ctx.Source = updated
	ctx.SetLabel(fmt.Sprintf("Pattern · %s created for %s", in.Name, in.Track))
	return nil
}
