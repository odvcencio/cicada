package smf

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type ImportOptions struct {
	// Timing selects the onset model: "" or "grid" quantizes to a step grid;
	// "played" preserves played ticks, per-note and shared gestures (MPE,
	// pitch bend, pressure, CC 64/CC 74) as performed patterns.
	Timing string
	// Zero infers an exact onset grid. An explicit grid permits quantization.
	GridTicks uint16
	// DropControllers drops controller, program, pitch-bend and pressure
	// events and counts them in ImportReport.Dropped. Without it, a file with
	// any of them is refused.
	DropControllers bool
	// SnapTempo moves a tempo change that falls inside a bar to the nearest bar
	// line and counts it in ImportReport.SnappedTempoChanges. Without it, such a
	// change is refused.
	SnapTempo bool
}

type ImportReport struct {
	Notes               int    `json:"notes"`
	Tracks              int    `json:"tracks"`
	Bars                int    `json:"bars"`
	GridTicks           uint16 `json:"grid_ticks"`
	QuantizedOnsets     int    `json:"quantized_onsets"`
	QuantizedDurations  int    `json:"quantized_durations"`
	QuantizedVelocities int    `json:"quantized_velocities"`
	SplitNotes          int    `json:"split_notes"`
	// MergedHits counts drum hits that landed in a step another hit of the same
	// drum already had; the louder one plays.
	MergedHits int `json:"merged_hits"`
	// Meter is the time signature the score declares, such as "4/4" or "6/8".
	Meter string `json:"meter"`
	// TempoChanges counts scene tempo settings written for tempo steps after bar 1.
	TempoChanges int `json:"tempo_changes"`
	// SnappedTempoChanges counts tempo events moved to a bar line by SnapTempo.
	SnappedTempoChanges int `json:"snapped_tempo_changes"`
	// Dropped counts the events dropped by DropControllers, by kind.
	Dropped DroppedEvents `json:"dropped"`
	// Repairs counts what the decoder tolerated; the caller fills it from
	// DecodeCounted.
	Repairs DecodeRepairs `json:"decoder_repairs"`
	// Timing records the import timing model actually used:
	// ""/"grid" for step-grid import, "played" for performed import.
	Timing string `json:"timing,omitempty"`
	// PreservedGestures counts played notes that kept per-note expressions
	// or a shared gesture binding (played mode only).
	PreservedGestures int `json:"preserved_gestures,omitempty"`
	// PreservedGroups counts distinct shared gesture lanes kept (played mode).
	PreservedGroups int `json:"preserved_groups,omitempty"`
	// SustainedNotes counts notes whose gate was extended by CC 64 (played).
	SustainedNotes int `json:"sustained_notes,omitempty"`
	// KeySignature is the SMF key signature (0x59) as "<root> <major|minor>".
	KeySignature string `json:"key_signature,omitempty"`
	// Markers counts SMF markers (0x06) written into the score (played).
	Markers int `json:"markers,omitempty"`
}

// DroppedEvents counts channel events the import dropped, by kind. Pressure
// covers channel pressure and polyphonic key pressure.
type DroppedEvents struct {
	Controller int `json:"controller"`
	Program    int `json:"program"`
	PitchBend  int `json:"pitch_bend"`
	Pressure   int `json:"pressure"`
}

// importPlan is what the importer reads from a file's meta events: the song
// meter and the tempo of each bar that starts a scene with a new tempo.
type importPlan struct {
	meterMap  seq.MeterMap
	meterText string
	tempoAt   map[int]int64 // bar (0-based) -> milli-BPM, only where the tempo changes
}

// importLane is one score track: a melodic voice or the drums of one channel
// of one MIDI track. Notes that overlap get more than one melodic lane.
type importLane struct {
	source  int    // index of the MIDI track the notes came from
	channel uint8  // MIDI channel of the notes
	drums   bool   // channel-10 notes, a row per drum lane
	drum    string // in split mode, the one drum lane this track plays
	events  []importEvent
}

// importEvent is one step a lane plays: a note, a chord of two to four
// pitches that share an onset and a length, or a drum hit. vels holds each
// pitch's own velocity; the step plays the loudest.
type importEvent struct {
	tick, dur int64
	srcDur    int64 // length in file ticks, for the duration count in writeImport
	pitches   []uint8
	vels      []uint8
	vel       uint8
	drum      string
}

// errTooManyPatterns marks a lane that needs more than 16 bar patterns.
var errTooManyPatterns = errors.New("MIDI import: track needs more than 16 distinct bar patterns")

// patternLimitError is errTooManyPatterns for the lanes of one MIDI track.
type patternLimitError struct{ source int }

func (e patternLimitError) Error() string        { return errTooManyPatterns.Error() }
func (e patternLimitError) Is(target error) bool { return target == errTooManyPatterns }

type sourcedNote struct {
	Note
	source  int
	srcTick int64 // onset in file ticks, kept exact until the destination grid is chosen
	srcDur  int64 // length in file ticks, kept exact for the duration count
}

// roundQuotient returns numerator/denominator rounded half up. Both
// operands are non-negative in every use here, and carrying the file ticks
// as an exact ratio into this single rounding is what keeps a second,
// intermediate rounding from moving a note by a whole extra grid step.
func roundQuotient(numerator, denominator int64) int64 {
	return (numerator + denominator/2) / denominator
}

// ImportSource imports SMF notes to a validated edition-2 score. The file's
// one time signature becomes the song meter, and a tempo event at a bar line
// becomes a scene tempo. A second time signature, a tempo event inside a bar
// (unless ImportOptions.SnapTempo) and controller-class events (unless
// ImportOptions.DropControllers) are refused. Each MIDI track keeps its own score tracks, named after it: notes that
// start together with one length become a chord, other overlapping notes get
// another piano track, and drum notes share one drums track. Notes that cross
// a pattern boundary are split and retriggered; the report counts timing edits.
func ImportSource(file File, options ImportOptions) ([]byte, ImportReport, error) {
	var report ImportReport
	if options.Timing != "" && options.Timing != "grid" && options.Timing != "played" {
		return nil, report, fmt.Errorf("MIDI import: unknown timing %q (want grid or played)", options.Timing)
	}
	if options.Timing == "played" && options.GridTicks != 0 {
		return nil, report, fmt.Errorf("MIDI import: --timing played cannot be combined with --quantize")
	}
	if options.Timing == "played" {
		return importPlayedSource(file, options)
	}
	meterMap, meterText, err := importMeter(file)
	if err != nil {
		return nil, report, err
	}
	report.Meter = meterText
	fail := func(message string) ([]byte, ImportReport, error) {
		return nil, report, fmt.Errorf("MIDI import: %s", message)
	}
	if file.PPQ == 0 || file.PPQ > 32767 || file.Format > 1 {
		return fail("requires type 0 or 1 with PPQ timing")
	}
	events, err := importTempoEvents(file)
	if err != nil {
		return nil, report, err
	}
	// A file without a tempo event at tick 0 starts at 120 BPM; a later first
	// tempo event is a tempo change at its bar.
	tempo := uint32(500000)
	for _, e := range events {
		if e.tick == 0 {
			tempo = e.micros
		}
	}
	bpm, err := importMilliBPM(tempo, 0)
	if err != nil {
		return nil, report, err
	}
	var notes []sourcedNote
	end := int64(0)
	grid := int64(960)
	for a, b := grid, meterMap.BarTicks(0); ; {
		if b == 0 {
			grid = a
			break
		}
		a, b = b, a%b
	}
	var dropped [4]int
	for ti, track := range file.Tracks {
		for _, event := range track.Events {
			switch event.Status & 0xf0 {
			case 0xb0:
				dropped[0]++
			case 0xc0:
				dropped[1]++
			case 0xe0:
				dropped[2]++
			default:
				dropped[3]++
			}
		}
		if track.EndTick < 0 || track.EndTick > int64(file.PPQ)*meterMap.BarTicks(0)*256/seq.PPQ {
			return fail("song exceeds 256 bars")
		}
		end = max(end, (track.EndTick*seq.PPQ+int64(file.PPQ)-1)/int64(file.PPQ))
		for _, original := range track.Notes {
			if original.Gesture != nil {
				return fail("note-owned gestures cannot yet be imported without loss; keep the source MIDI or render audio")
			}
			if original.Note > 127 || original.Chan > 15 || original.Vel < 1 || original.Vel > 127 || original.Tick < 0 || original.Dur < 1 || original.Tick > 1<<40 || original.Dur > 1<<40 {
				return fail("note pitch, velocity or interval is outside score limits")
			}
			note := original
			ppq := int64(file.PPQ)
			startNumerator := note.Tick * seq.PPQ
			if options.GridTicks == 0 {
				if startNumerator%ppq != 0 {
					return fail("onsets do not fit 960 PPQ; select --quantize explicitly")
				}
				// The onset is exact at 960 PPQ, so it can infer the grid.
				note.Tick = startNumerator / ppq
				a, b := grid, note.Tick
				for b != 0 {
					a, b = b, a%b
				}
				grid = a
			}
			// The length is rounded once, from the exact file ratio. The
			// onset itself stays in file ticks (srcTick) until the chosen
			// grid is validated below, so no intermediate 960-PPQ rounding
			// can move it again. Durations are counted in writeImport,
			// against the final scheduled interval.
			note.Dur = max(int64(1), roundQuotient(original.Dur*seq.PPQ, ppq))
			notes = append(notes, sourcedNote{Note: note, source: ti, srcTick: original.Tick, srcDur: original.Dur})
		}
	}
	if total := dropped[0] + dropped[1] + dropped[2] + dropped[3]; total > 0 {
		kinds := [4]string{"controller", "program", "pitch-bend", "pressure"}
		var parts []string
		for i, n := range dropped {
			if n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, kinds[i]))
			}
		}
		if !options.DropControllers {
			return fail(fmt.Sprintf("the file has %s events that the score cannot hold without loss; pass --drop-controllers to import the notes without them, use --timing played to preserve the played performance, or keep the source MIDI", strings.Join(parts, ", ")))
		}
		report.Dropped = DroppedEvents{dropped[0], dropped[1], dropped[2], dropped[3]}
	}
	if len(notes) == 0 {
		return fail("file contains no notes")
	}
	if options.GridTicks != 0 {
		grid = int64(options.GridTicks)
	}
	if grid < 30 || grid > 960 || meterMap.BarTicks(0)%grid != 0 || meterMap.BarTicks(0)/grid > 64 {
		return fail("import needs an exact 30..960 tick grid dividing a bar in at most 64 steps; select --quantize 1/16 or 1/8t")
	}
	report.GridTicks = uint16(grid)
	report.Notes = len(notes)
	for i := range notes {
		// One rounding, from the exact file ratio straight to the grid:
		// at 2,000 PPQ tick 249 is 119.52 ticks at 960 PPQ and lands at 0
		// on a 240-tick grid, not at 240 via the intermediate 120. The
		// onset is counted once, here, when the destination moves it.
		dest := roundQuotient(notes[i].srcTick*seq.PPQ, int64(file.PPQ)*grid) * grid
		if notes[i].srcTick*seq.PPQ != dest*int64(file.PPQ) {
			report.QuantizedOnsets++
		}
		notes[i].Tick = dest
		end = max(end, notes[i].Tick+notes[i].Dur)
	}
	report.Bars = int(meterMap.BarsUntil(end))
	if report.Bars > 256 {
		return fail("song exceeds 256 bars")
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].Tick != notes[j].Tick {
			return notes[i].Tick < notes[j].Tick
		}
		return notes[i].Note.Note < notes[j].Note.Note
	})
	plan := importPlan{meterMap: meterMap, meterText: meterText, tempoAt: map[int]int64{}}
	if err := importPlanTempo(file, events, &bpm, options, &plan, &report); err != nil {
		return nil, report, err
	}
	source, converted, err := importPhrases(file, notes, bpm, grid, 1, plan, report)
	// Keep the existing one-bar layout whenever it fits. A longer song can
	// use several bars per pattern, up to the score's 64-step grid limit. A
	// scene is one phrase, so a tempo change must fall on a phrase start: try the
	// longest phrase length that divides every tempo bar.
	var full patternLimitError
	maxPhrase := min(report.Bars, int(64*grid/meterMap.BarTicks(0)))
	if errors.As(err, &full) && maxPhrase > 1 {
		tried := false
		for phrase := maxPhrase; phrase > 1; phrase-- {
			aligned := true
			for bar := range plan.tempoAt {
				if bar%phrase != 0 {
					aligned = false
				}
			}
			if !aligned {
				continue
			}
			tried = true
			source, converted, err = importPhrases(file, notes, bpm, grid, phrase, plan, report)
			if !errors.As(err, &full) {
				return source, converted, err
			}
		}
		if !tried {
			first := -1
			for bar := range plan.tempoAt {
				if first < 0 || bar < first {
					first = bar
				}
			}
			return nil, report, fmt.Errorf("MIDI import: the song needs patterns of up to %d bars, and the tempo change at bar %d cannot start a scene inside them", maxPhrase, first+1)
		}
	}
	return source, converted, err
}

func importPhrases(file File, notes []sourcedNote, bpm, grid int64, barsPerPattern int, plan importPlan, report ImportReport) ([]byte, ImportReport, error) {
	// A drum kit on one track and chords read best, but they can need more
	// than 16 distinct bar patterns where single drums and single notes do
	// not; then the import splits them, as earlier imports did.
	split := map[int]bool{} // MIDI tracks whose kit and chords are split
	for {
		lanes, err := allocateLanes(notes, split)
		if err != nil {
			return nil, report, err
		}
		// Tracks follow the MIDI file's track order and then channel order; a
		// track's lanes keep the order they were opened in.
		sort.SliceStable(lanes, func(i, j int) bool {
			if lanes[i].source != lanes[j].source {
				return lanes[i].source < lanes[j].source
			}
			return lanes[i].channel < lanes[j].channel
		})
		attempt := report
		attempt.Tracks = len(lanes)
		for _, lane := range lanes {
			for _, e := range lane.events {
				for _, v := range e.vels {
					if v != e.vel {
						attempt.QuantizedVelocities++
					}
				}
			}
		}
		source, err := writeImport(file, lanes, importTrackNames(file, lanes), bpm, grid, barsPerPattern, plan, &attempt)
		if err == nil {
			return source, attempt, nil
		}
		var limit patternLimitError
		if !errors.As(err, &limit) || split[limit.source] {
			return nil, report, err
		}
		split[limit.source] = true
	}
}

// allocateLanes puts notes on score tracks. Each lane holds notes of one MIDI
// track and channel. Normally the drums of a channel share one lane with a row
// per drum, and notes that start together with one length form a chord; a
// MIDI track in split gives every drum its own lane and makes no chords.
func allocateLanes(notes []sourcedNote, splitSources map[int]bool) ([]importLane, error) {
	fail := func(message string) ([]importLane, error) {
		return nil, fmt.Errorf("MIDI import: %s", message)
	}
	var lanes []importLane
	open := func(lane importLane) (int, error) {
		if len(lanes) == limits.MaxTracks {
			return -1, fmt.Errorf("MIDI import: polyphony needs more than %d score tracks", limits.MaxTracks)
		}
		lanes = append(lanes, lane)
		return len(lanes) - 1, nil
	}
	for _, note := range notes {
		split := splitSources[note.source]
		if note.Chan == 9 {
			name, ok := importGMDrumLane(note.Note.Note)
			if !ok {
				name = ""
			}
			if name == "" {
				return fail("drum note has no built-in lane")
			}
			selected := -1
			for i := range lanes {
				if lanes[i].source == note.source && lanes[i].drums && (!split || lanes[i].drum == name) {
					selected = i
					break
				}
			}
			if selected < 0 {
				lane := importLane{source: note.source, channel: note.Chan, drums: true}
				if split {
					lane.drum = name
				}
				var err error
				if selected, err = open(lane); err != nil {
					return nil, err
				}
			}
			lanes[selected].events = append(lanes[selected].events, importEvent{tick: note.Tick, dur: note.Dur, srcDur: note.srcDur, vel: note.Vel, vels: []uint8{note.Vel}, drum: name})
			continue
		}
		// A note that starts with the last chord of a lane and lasts as long
		// joins it; otherwise it takes the first free lane of its track and
		// channel.
		chord, free := -1, -1
		for i := range lanes {
			lane := &lanes[i]
			if lane.source != note.source || lane.channel != note.Chan || lane.drums {
				continue
			}
			last := &lane.events[len(lane.events)-1]
			if !split && last.tick == note.Tick && last.dur == note.Dur && len(last.pitches) < 4 && !slices.Contains(last.pitches, note.Note.Note) {
				chord = i
				break
			}
			if free < 0 && last.tick+last.dur <= note.Tick {
				free = i
			}
		}
		if chord >= 0 {
			last := &lanes[chord].events[len(lanes[chord].events)-1]
			last.pitches = append(last.pitches, note.Note.Note)
			last.vels = append(last.vels, note.Vel)
			last.vel = max(last.vel, note.Vel)
			continue
		}
		if free < 0 {
			var err error
			if free, err = open(importLane{source: note.source, channel: note.Chan}); err != nil {
				return nil, err
			}
		}
		lanes[free].events = append(lanes[free].events, importEvent{tick: note.Tick, dur: note.Dur, srcDur: note.srcDur, pitches: []uint8{note.Note.Note}, vels: []uint8{note.Vel}, vel: note.Vel})
	}
	return lanes, nil
}

// writeImport spells the lanes as a formatted, validated score. names holds
// one track ID per lane; report gathers the timing edits it makes.
func writeImport(file File, lanes []importLane, names []string, bpm, grid int64, barsPerPattern int, plan importPlan, report *ImportReport) ([]byte, error) {
	fail := func(message string) ([]byte, error) {
		return nil, fmt.Errorf("MIDI import: %s", message)
	}
	var output strings.Builder
	fmt.Fprintf(&output, "cicada 2\ntitle %q\ntempo %d.%03d\n", importTitle(file), bpm/1000, bpm%1000)
	if plan.meterText != "4/4" {
		fmt.Fprintf(&output, "meter %s\n", plan.meterText)
	}
	// A melodic lane outside the piano's 21..108 range plays on one shared
	// authored poly synth instead of piano.
	needsSynth := make([]bool, len(lanes))
	anySynth := false
	for i, lane := range lanes {
		if lane.drums {
			continue
		}
		for _, e := range lane.events {
			for _, p := range e.pitches {
				if p < 21 || p > 108 {
					needsSynth[i] = true
					anySynth = true
				}
			}
		}
	}
	synthID := "imported-synth"
	if anySynth {
		for n := 2; slices.Contains(names, synthID); n++ {
			synthID = fmt.Sprintf("imported-synth-%d", n)
		}
		fmt.Fprintf(&output, "instrument %s { voice poly { out = sine(pitch) * env(gate, 300ms) * velocity * (0.2 + pressure * 0.1 + timbre * 0.1) } }\n", synthID)
	}
	bindings := make([][]string, (report.Bars+barsPerPattern-1)/barsPerPattern)
	for ti, lane := range lanes {
		trackID := names[ti]
		kind := "piano"
		if lane.drums {
			kind = "drums"
		} else if needsSynth[ti] {
			kind = synthID
		}
		fmt.Fprintf(&output, "track %s %s {}\n", trackID, kind)
		gate := int64(100)
		for _, e := range lane.events {
			if e.dur < grid {
				gate = max(int64(10), min(int64(100), (e.dur*100+grid/2)/grid))
				break
			}
		}
		pool := map[string]string{}
		// The final scheduled length of each event, summed over the bar
		// segments a split note is retriggered in. It is counted once per
		// source note (each pitch of a chord counts) after the phrases,
		// against the note's exact length in file ticks.
		scheduled := map[int]int64{}
		meterMap := plan.meterMap
		for phrase := range bindings {
			bar := phrase * barsPerPattern
			start := meterMap.BarStart(int64(bar))
			// Scene grids follow the song clock. Pad the last grid to the
			// same period so it starts at step one even on a partial phrase.
			// The song entry below still ends at the imported bar count.
			barEnd := meterMap.BarStart(int64(bar + barsPerPattern))
			cells := make([]string, int((barEnd-start)/grid))
			velocities := make([]string, len(cells))
			for i := range cells {
				cells[i] = "."
				velocities[i] = "100"
			}
			rows := map[string][]string{}
			// Two hits of one drum in one step keep the louder. Choose those
			// first, so the report counts edits only for hits that play.
			winner := map[string]int{} // drum and cell -> event index
			if lane.drums {
				for i, e := range lane.events {
					if e.tick >= barEnd || e.tick+e.dur <= start {
						continue
					}
					key := e.drum + ":" + strconv.Itoa(int((max(start, e.tick)-start)/grid))
					if previous, ok := winner[key]; ok {
						report.MergedHits++
						if e.vel <= lane.events[previous].vel {
							continue
						}
					}
					winner[key] = i
				}
			}
			for i, e := range lane.events {
				eventEnd := e.tick + e.dur
				if e.tick >= barEnd || eventEnd <= start {
					continue
				}
				from := max(start, e.tick)
				to := min(barEnd, eventEnd)
				index := int((from - start) / grid)
				if lane.drums && winner[e.drum+":"+strconv.Itoa(index)] != i {
					continue
				}
				if from != e.tick {
					report.SplitNotes++
				}
				if lane.drums {
					velocity := int((int(e.vel) + 7) / 14)
					velocity = max(1, min(9, velocity))
					hit := "x" + strconv.Itoa(velocity)
					if e.vel == 127 {
						hit = "X"
					} else if e.vel == 100 {
						hit = "x"
					} else if int(e.vel) != velocity*14 {
						report.QuantizedVelocities++
					}
					if rows[e.drum] == nil {
						rows[e.drum] = make([]string, len(cells))
						for c := range rows[e.drum] {
							rows[e.drum][c] = "."
						}
					}
					rows[e.drum][index] = hit
					// The scheduled gate has a 30-tick minimum (kernel/seq and
					// the MIDI export apply the same floor).
					scheduled[i] += max(int64(30), grid*gate/100)
					continue
				}
				cells[index] = importStep(e.pitches)
				velocities[index] = strconv.Itoa(int(e.vel))
				width := max(int64(1), (to-from+grid/2)/grid)
				for offset := int64(1); offset < width && index+int(offset) < len(cells); offset++ {
					cells[index+int(offset)] = "-"
					velocities[index+int(offset)] = strconv.Itoa(int(e.vel))
				}
				duration := max(int64(30), grid*gate/100)
				if width > 1 {
					duration = width * grid
				}
				scheduled[i] += duration
			}
			var body string
			if lane.drums {
				var lines []string
				for _, name := range drum.Names {
					if rows[name] != nil {
						lines = append(lines, name+": "+strings.Join(rows[name], " "))
					}
				}
				if len(lines) == 0 {
					// A bar with no hits still needs one row.
					lines = append(lines, lane.events[0].drum+": "+strings.Join(cells, " "))
				}
				body = strings.Join(lines, "\n ")
			} else {
				body = strings.Join(cells, " ") + "\n velocity: " + strings.Join(velocities, " ")
			}
			id, ok := pool[body]
			if !ok {
				if len(pool) == 16 {
					return nil, patternLimitError{source: lane.source}
				}
				id = fmt.Sprintf("%s-bar-%d", trackID, len(pool)+1)
				pool[body] = id
				fmt.Fprintf(&output, "pattern %s", id)
				if lane.drums {
					output.WriteString(" drums")
				}
				fmt.Fprintf(&output, " {\n step = %d/3840\n gate = %d%%\n %s\n}\n", grid, gate, body)
			}
			bindings[phrase] = append(bindings[phrase], trackID+" = "+id)
		}
		for i, e := range lane.events {
			total, played := scheduled[i]
			if !played {
				continue // a drum hit merged into a louder one; MergedHits counted it
			}
			if total*int64(file.PPQ) == e.srcDur*seq.PPQ {
				continue
			}
			n := len(e.pitches)
			if n == 0 {
				n = 1 // a drum hit, which carries no pitches
			}
			report.QuantizedDurations += n
		}
	}
	for phrase, assignments := range bindings {
		tempo := ""
		if milli, ok := plan.tempoAt[phrase*barsPerPattern]; ok {
			tempo = fmt.Sprintf(" tempo = %d.%03d", milli/1000, milli%1000)
		}
		fmt.Fprintf(&output, "scene midi-bar-%d { %s%s }\n", phrase*barsPerPattern+1, strings.Join(assignments, " "), tempo)
	}
	output.WriteString("song { ")
	for phrase := range bindings {
		bar := phrase * barsPerPattern
		fmt.Fprintf(&output, "midi-bar-%d", bar+1)
		if length := min(barsPerPattern, report.Bars-bar); length > 1 {
			fmt.Fprintf(&output, "*%d", length)
		}
		output.WriteByte(' ')
	}
	output.WriteString("}\n")
	source := []byte(output.String())
	score, ds := notation.Parse(source)
	if importErrors(ds) {
		return fail(fmt.Sprint(ds))
	}
	if p, ds := project.FromScore(score); p == nil {
		return fail(fmt.Sprint(ds))
	}
	document, err := notation.ParseDocument(source)
	if err != nil {
		return nil, err
	}
	return notation.Format(document)
}

// importTrackNames names each lane after its MIDI track: the track name as a
// score identifier, with -2, -3 for the track's further lanes. A track whose
// name the score cannot use, such as a keyword, keeps the midi-N name of its
// lane; the other tracks keep their names.
func importTrackNames(file File, lanes []importLane) []string {
	names := make([]string, len(lanes))
	used := map[string]bool{}
	for i, lane := range lanes {
		base := importIdentifier(file.Tracks[lane.source].Name)
		if base != "" && !importNameParses(base) {
			base = ""
		}
		if base == "" {
			base = fmt.Sprintf("midi-%d", i+1)
		}
		name := base
		for n := 2; used[name]; n++ {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		used[name] = true
		names[i] = name
	}
	return names
}

// importNameParses reports whether a track ID works where the import writes
// it: as a track, in its pattern IDs and in a scene binding.
func importNameParses(name string) bool {
	source := "cicada 2\ntrack " + name + " piano {}\npattern " + name + "-bar-16 { c4 }\nscene s { " + name + " = " + name + "-bar-16 }\nsong { s }\n"
	score, ds := notation.Parse([]byte(source))
	if score == nil || importErrors(ds) {
		return false
	}
	p, _ := project.FromScore(score)
	return p != nil
}

// importIdentifier turns a MIDI track name into a score identifier
// ([a-z_][a-z0-9_-]*), or returns "" when nothing usable is left.
func importIdentifier(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	// Leave room under the 64-byte identifier limit for "-bar-16" and a
	// "-N" suffix on the track's further lanes.
	id := b.String()
	if len(id) > 54 {
		id = id[:54]
	}
	id = strings.TrimRight(id, "-")
	if id == "" || id[0] >= '0' && id[0] <= '9' {
		return ""
	}
	return id
}

// importTitle is the name of a type-1 file's conductor track when it is plain
// printable ASCII, else "MIDI import".
func importTitle(file File) string {
	if file.Format != 1 || len(file.Tracks) == 0 || len(file.Tracks[0].Notes) != 0 {
		return "MIDI import"
	}
	name := strings.TrimSpace(file.Tracks[0].Name)
	if name == "" {
		return "MIDI import"
	}
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return "MIDI import"
		}
	}
	return name
}

// importStep spells a step's pitches: one note, or a chord such as [c4 e4 g4].
func importStep(pitches []uint8) string {
	if len(pitches) == 1 {
		return importPitch(pitches[0])
	}
	parts := make([]string, len(pitches))
	for i, pitch := range pitches {
		parts[i] = importPitch(pitch)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func importPitch(note uint8) string {
	names := [12]string{"c", "c#", "d", "d#", "e", "f", "f#", "g", "g#", "a", "a#", "b"}
	octave := int(note)/12 - 1
	base := min(6, max(0, octave))
	spelling := names[note%12] + strconv.Itoa(base)
	if octave < 0 {
		return spelling + strings.Repeat(",", -octave)
	}
	return spelling + strings.Repeat("'", octave-base)
}

// importGMDrumLane maps a General MIDI percussion pitch to its Cicada drum
// lane name, grouping GM aliases onto the lane that plays them.
func importGMDrumLane(pitch uint8) (string, bool) {
	switch pitch {
	case 35, 36:
		return "bd", true
	case 37:
		return "rs", true
	case 38, 40:
		return "sd", true
	case 39:
		return "cp", true
	case 41, 43:
		return "lt", true
	case 42, 44:
		return "ch", true
	case 45, 47:
		return "mt", true
	case 46:
		return "oh", true
	case 48, 50:
		return "ht", true
	case 49, 51, 52, 53, 55, 57, 59:
		return "cy", true
	case 56:
		return "cb", true
	}
	return "", false
}

func importErrors(ds []notation.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// importMeter reads the file's one time signature. Every signature must agree:
// the language has one meter per song, so a later, different signature is
// refused with its tick. The default is 4/4.
func importMeter(file File) (seq.MeterMap, string, error) {
	type signature struct {
		tick  int64
		meter seq.Meter
	}
	var found []signature
	for _, track := range file.Tracks {
		for _, meta := range track.Meta {
			if meta.Type != 0x58 {
				continue
			}
			if len(meta.Data) != 4 || meta.Data[1] > 4 {
				return seq.MeterMap{}, "", fmt.Errorf("MIDI import: the time signature at tick %d is not a supported N/D with D of 2, 4, 8 or 16", meta.Tick)
			}
			found = append(found, signature{meta.Tick, seq.Meter{Beats: int64(meta.Data[0]), Unit: int64(1) << meta.Data[1]}})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].tick < found[j].tick })
	start := seq.Meter{Beats: 4, Unit: 4}
	for _, s := range found {
		if s.tick == 0 {
			start = s.meter
		}
	}
	for _, s := range found {
		if s.meter != start {
			return seq.MeterMap{}, "", fmt.Errorf("MIDI import: the time signature changes from %d/%d to %d/%d at tick %d; a Cicada song has one meter, so split the file at the change or keep the source MIDI", start.Beats, start.Unit, s.meter.Beats, s.meter.Unit, s.tick)
		}
	}
	meterMap, err := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: start}})
	if err != nil {
		return seq.MeterMap{}, "", fmt.Errorf("MIDI import: time signature %d/%d: %v", start.Beats, start.Unit, err)
	}
	return meterMap, fmt.Sprintf("%d/%d", start.Beats, start.Unit), nil
}

type importTempoEvent struct {
	tick   int64 // file ticks
	micros uint32
}

// importTempoEvents lists the file's tempo events in tick order.
func importTempoEvents(file File) ([]importTempoEvent, error) {
	var events []importTempoEvent
	for _, track := range file.Tracks {
		for _, meta := range track.Meta {
			if meta.Type != 0x51 {
				continue
			}
			if len(meta.Data) != 3 {
				return nil, fmt.Errorf("MIDI import: the tempo event at tick %d is malformed", meta.Tick)
			}
			micros := uint32(meta.Data[0])<<16 | uint32(meta.Data[1])<<8 | uint32(meta.Data[2])
			events = append(events, importTempoEvent{meta.Tick, micros})
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].tick < events[j].tick })
	return events, nil
}

// importMilliBPM converts microseconds per quarter note to thousandths of a
// BPM, rounded, and checks the score's 20..300 range.
func importMilliBPM(micros uint32, tick int64) (int64, error) {
	if micros == 0 {
		return 0, fmt.Errorf("MIDI import: the tempo at tick %d is zero", tick)
	}
	milli := (int64(60000000000) + int64(micros)/2) / int64(micros)
	if milli < 20000 || milli > 300000 {
		return 0, fmt.Errorf("MIDI import: the tempo at tick %d is outside 20..300 BPM", tick)
	}
	return milli, nil
}

// importPlanTempo turns tempo events after the first bar into plan.tempoAt. An
// event inside a bar is refused with its bar and tick, or moved to the nearest
// bar line when options.SnapTempo is set. Events at or after the song end
// change nothing and are ignored.
func importPlanTempo(file File, events []importTempoEvent, start *int64, options ImportOptions, plan *importPlan, report *ImportReport) error {
	current := *start
	// Bar alignment is decided in file ticks, before any rounding to the
	// score's 960 PPQ: tick 7,999 of a two-bar 2,000-PPQ file is inside the
	// first bar, one tick short of its end, even though it rounds to the
	// bar line at 960 PPQ. importMeter gives the song one meter, so every
	// bar has the same length; scaling a file tick by seq.PPQ keeps the
	// comparison exact without dividing.
	barScaled := int64(file.PPQ) * plan.meterMap.BarTicks(0)
	endScaled := int64(report.Bars) * barScaled
	type step struct {
		bar   int
		milli int64
	}
	var steps []step
	for _, e := range events {
		scaled := e.tick * seq.PPQ
		if scaled >= endScaled {
			continue
		}
		bar := scaled / barScaled
		offset := scaled % barScaled
		if offset != 0 {
			if !options.SnapTempo {
				return fmt.Errorf("MIDI import: the tempo changes inside bar %d at tick %d; a scene changes tempo only at a bar line, so pass --snap-tempo to move it to the nearest bar line", bar+1, e.tick)
			}
			if offset*2 >= barScaled {
				bar++
			}
			report.SnappedTempoChanges++
			if bar >= int64(report.Bars) {
				continue
			}
		}
		milli, err := importMilliBPM(e.micros, e.tick)
		if err != nil {
			return err
		}
		steps = append(steps, step{int(bar), milli})
	}
	// Later events at one bar replace earlier ones. The tempo at bar 1 is the
	// score tempo; the others are scene settings where the tempo differs from
	// the bar before.
	atBar := map[int]int64{}
	var bars []int
	for _, s := range steps {
		if _, ok := atBar[s.bar]; !ok {
			bars = append(bars, s.bar)
		}
		atBar[s.bar] = s.milli
	}
	sort.Ints(bars)
	for _, bar := range bars {
		milli := atBar[bar]
		if bar == 0 {
			*start = milli
		} else if milli != current {
			plan.tempoAt[bar] = milli
		}
		current = milli
	}
	report.TempoChanges = len(plan.tempoAt)
	return nil
}
