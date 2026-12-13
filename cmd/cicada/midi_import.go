package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/smf"
)

func importMIDICommand(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: cicada import-midi <file.mid> -o <score.cicada> [--timing grid|played] [--quantize 1/8t] [--drop-controllers] [--snap-tempo] [--report]")
	}
	flags := flag.NewFlagSet("import-midi", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	output := flags.String("o", "", "new score path")
	quantize := flags.String("quantize", "", "explicit onset grid")
	timing := flags.String("timing", "grid", "onset timing model: grid or played")
	reportJSON := flags.Bool("report", false, "JSON report")
	dropControllers := flags.Bool("drop-controllers", false, "drop controller, program, pitch-bend and pressure events")
	snapTempo := flags.Bool("snap-tempo", false, "move a tempo change inside a bar to the nearest bar line")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if len(flags.Args()) != 0 || *output == "" || filepath.Ext(*output) != ".cicada" {
		return fmt.Errorf("usage: cicada import-midi <file.mid> -o <score.cicada> [--timing grid|played] [--quantize 1/8t] [--drop-controllers] [--snap-tempo] [--report]")
	}
	options := smf.ImportOptions{Timing: *timing, DropControllers: *dropControllers, SnapTempo: *snapTempo}
	if *quantize != "" {
		grid, err := notation.GridTicks(*quantize)
		if err != nil {
			return err
		}
		options.GridTicks = grid
	}
	input, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer input.Close()
	file, repairs, err := smf.DecodeCounted(input)
	if err != nil {
		return err
	}
	source, report, err := smf.ImportSource(file, options)
	if err != nil {
		return err
	}
	report.Repairs = repairs
	if err := writeImportedScore(*output, source); err != nil {
		return err
	}

	if *reportJSON {
		return json.NewEncoder(os.Stderr).Encode(report)
	}
	merged := ""
	if report.MergedHits > 0 {
		merged = fmt.Sprintf(", %d drum hits merged into a louder hit in the same step", report.MergedHits)
	}
	extra := ""
	if report.Meter != "4/4" {
		extra += ", meter " + report.Meter
	}
	if report.TempoChanges > 0 {
		extra += fmt.Sprintf(", %d tempo changes", report.TempoChanges)
	}
	if report.SnappedTempoChanges > 0 {
		extra += fmt.Sprintf(" (%d moved to a bar line)", report.SnappedTempoChanges)
	}
	if d := report.Dropped; d != (smf.DroppedEvents{}) {
		extra += fmt.Sprintf(", dropped %d controller, %d program, %d pitch-bend and %d pressure events", d.Controller, d.Program, d.PitchBend, d.Pressure)
	}
	if r := report.Repairs; r.Any() {
		extra += fmt.Sprintf(", repaired %d stray note-offs, %d zero-length notes, %d missing end-of-track events, %d unclosed notes", r.StrayNoteOffs, r.ZeroLengthNotes, r.MissingEndOfTrack, r.UnclosedNotes)
	}
	if report.Timing == "played" {
		fmt.Printf("%s: imported %d notes, %d tracks, %d bars with played timing; %d preserved gestures, %d shared lanes, %d sustained notes, key signature %q, %d markers%s%s\n", *output, report.Notes, report.Tracks, report.Bars, report.PreservedGestures, report.PreservedGroups, report.SustainedNotes, report.KeySignature, report.Markers, merged, extra)
		return nil
	}
	fmt.Printf("%s: imported %d notes, %d tracks, %d bars on a %d-tick grid; %d onset edits, %d duration edits, %d cross-bar retriggers, %d velocity edits%s%s\n", *output, report.Notes, report.Tracks, report.Bars, report.GridTicks, report.QuantizedOnsets, report.QuantizedDurations, report.SplitNotes, report.QuantizedVelocities, merged, extra)
	return nil
}

// Link the complete temporary file atomically, without replacing a destination.
func writeImportedScore(path string, source []byte) error {
	target, err := filetarget.Create(path)
	if err != nil {
		return err
	}
	path = target.Physical
	if err := ensureOutputFolder(path); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".cicada-midi-import-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(0644); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(source); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Link(temporary.Name(), path)
}
