package edit

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// RecordOverdub places one performed pass on a new track with the source
// track's sound and mix settings. Note and shared gesture ticks are absolute
// song ticks, measured from the same clock as StartTick.
//
// Example: {"kind":"recordoverdub","track":"bass","name":"bass-take-1","start_tick":0,"length_ticks":3840,"notes":[{"tick":0,"endtick":460,"note":64,"velocity":87}]}
type RecordOverdub struct {
	Track       string      `json:"track" cicada:"required"` // track whose sound is used
	Name        string      `json:"name" cicada:"required"`  // new track, pattern and placement name
	StartTick   int64       `json:"start_tick" unit:"ticks"`
	LengthTicks int64       `json:"length_ticks" unit:"ticks" cicada:"required"`
	Notes       []TakeNote  `json:"notes" cicada:"required"`
	Groups      []TakeGroup `json:"groups,omitempty"`
}

func (RecordOverdub) Kind() string { return "recordoverdub" }

func init() {
	Register("recordoverdub", func() Intent { return &RecordOverdub{} })
	Handle("recordoverdub", recordOverdub)
}

func recordOverdub(ctx *Context, intent Intent) error {
	in := intent.(*RecordOverdub)
	if in.StartTick < 0 || in.StartTick > 1<<40 || in.StartTick%seq.TicksPerStep != 0 || in.LengthTicks < 30 || in.LengthTicks > 1<<40 {
		return fmt.Errorf("an overdub needs a sixteenth-aligned start and a valid loop length")
	}
	recording := Recording{Track: in.Track, Pattern: in.Name, Notes: in.Notes, Groups: in.Groups}
	start, end, _, err := recordingSpan([]Recording{recording})
	if err != nil {
		return err
	}
	if start < in.StartTick || end > in.StartTick+in.LengthTicks {
		return fmt.Errorf("the take extends outside the recorded loop")
	}
	performance, err := recordingPerformance(recording, in.StartTick, in.LengthTicks)
	if err != nil {
		return err
	}
	score, err := validScore(ctx, "adding an overdub")
	if err != nil {
		return err
	}
	if err := validNewName(KindPattern, in.Name); err != nil {
		return err
	}
	for _, kind := range []string{KindTrack, KindPattern} {
		if err := nameFree(score, kind, in.Name, "name"); err != nil {
			return err
		}
	}
	track := ""
	for _, t := range score.Tracks {
		if t.Name != in.Track {
			continue
		}
		path := t.Position.File
		if path == "" {
			path = ctx.Options.Path
		}
		source, ok := ctx.FileSource(path)
		if !ok {
			return fmt.Errorf("source for track %s is unavailable", in.Track)
		}
		decl, walker, err := declaration(source, []string{"track_decl"}, in.Track)
		if err != nil {
			return err
		}
		name := walker.Field(decl, "name")
		var clone strings.Builder
		clone.Write(source[decl.StartByte():name.StartByte()])
		clone.WriteString(in.Name)
		at := name.EndByte()
		for i := 0; i < decl.NamedChildCount(); i++ {
			if child := decl.NamedChild(i); walker.Type(child) == "chain_decl" {
				clone.Write(source[at:child.StartByte()])
				at = child.EndByte()
			}
		}
		clone.Write(source[at:decl.EndByte()])
		track = clone.String()
		break
	}
	if track == "" {
		return fmt.Errorf("unknown overdub track %q", in.Track)
	}
	if score.Arrange == nil {
		if err := convertSongToArrange(ctx, &ConvertSongToArrange{}); err != nil {
			return fmt.Errorf("prepare the arrangement for an overdub: %w", err)
		}
	}

	// Append after the last project track so positional seed assignments for
	// existing tracks keep their order, including in multi-file projects.
	trackFile := score.Tracks[len(score.Tracks)-1].Position.File
	if trackFile == "" {
		trackFile = ctx.Options.Path
	}
	source, ok := ctx.FileSource(trackFile)
	if !ok {
		return fmt.Errorf("source for adding a companion track is unavailable")
	}
	track = strings.ReplaceAll(strings.ReplaceAll(track, "\r\n", "\n"), "\n", Newline(source))
	updated, err := insertAfterLast(source, []string{"track_decl"}, nil, track)
	if err != nil {
		return err
	}
	ctx.Source = stageProjectSource(ctx, trackFile, source, updated)

	var pattern strings.Builder
	fmt.Fprintf(&pattern, "pattern %s performance length=%dticks {\n", in.Name, in.LengthTicks)
	for _, group := range performance.Groups {
		pattern.WriteString(notation.PerformedGroupSource(group))
	}
	for _, note := range performance.Notes {
		pattern.WriteString(notation.PerformedNoteSource(note, performance.Groups...))
	}
	pattern.WriteByte('}')
	ctx.Source, err = insertAfterLast(ctx.Source, []string{"acid_pattern", "note_pattern", "drum_pattern", "performance_pattern"}, []string{"scene_decl", "arrange_decl"}, strings.ReplaceAll(pattern.String(), "\n", Newline(ctx.Source)))
	if err != nil {
		return err
	}
	ctx.plan = nil
	err = editArrangement(ctx, &AddPlacement{Name: in.Name, Settings: &PlacementSettings{
		At: strconv.FormatInt(in.StartTick, 10) + "ticks", Length: strconv.FormatInt(in.LengthTicks, 10) + "ticks",
		Track: in.Name, Content: in.Name,
	}})
	if err == nil {
		ctx.SetLabel("Overdub kept · " + in.Name)
	}
	return err
}
