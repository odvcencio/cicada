package main

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/smf"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const midiImportPath = "/studio/import-midi"

func (s *studioApp) importMIDIPage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	// Parse the upload under the same 64 MiB MIDI limit as the CLI. The app
	// bounds the multipart envelope and removes temporary files on return.
	if r.Method == http.MethodPost && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			ctx.SetStatus(http.StatusBadRequest)
			return studioToolPage("Import MIDI", "/studio", toolStatus("Choose a MIDI file up to 64 MiB."))
		}
	}
	back, csrf := studioToolBack(r), session.Token(r)
	revision, sources := r.PostFormValue("revision"), r.PostFormValue("source_revision")
	if r.Method == http.MethodGet {
		revision, sources = v.Revision, v.SourceRevision
	}
	grid := r.PostFormValue("grid")
	if grid == "" {
		if r.Method == http.MethodGet {
			grid = "Played timing (keep gestures)"
		} else {
			grid = "Exact onsets"
		}
	}
	snapTempo := r.PostFormValue("snap_tempo") != ""
	dropControllers := r.PostFormValue("drop_controllers") != ""
	upload := gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", midiImportPath), gosx.Attr("enctype", "multipart/form-data")),
		hidden("csrf_token", csrf), hidden("back", back), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		field("MIDI file", gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("name", "midi"), gosx.Attr("accept", ".mid,.midi,audio/midi"), gosx.BoolAttr("required")))),
		field("Onset grid", selectInput("grid", grid, []string{"Played timing (keep gestures)", "Exact onsets", "1/64", "1/32t", "1/32", "1/16t", "1/16", "1/8t", "1/8", "1/4"}, "Onset grid")),
		field("Snap mid-bar tempo changes to bar lines", checkInput("snap_tempo", snapTempo)),
		field("Drop unsupported controllers and program changes", checkInput("drop_controllers", dropControllers)),
		submit("", "", "Preview import"))
	if r.Method == http.MethodGet {
		return studioToolPage("Import MIDI", back, gosx.El("p", gosx.Text("Choose a type 0 or 1 MIDI file to preview it as an editable score. Played timing preserves MPE, bends, pressure, sustain and microtiming.")), upload)
	}
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		ctx.SetStatus(http.StatusForbidden)
		return studioToolPage("Import MIDI", back, toolStatus("Editing access is required to import a MIDI file."))
	}
	if r.PostFormValue("intent") == "replace" {
		source := importFormSource(r)
		var err error
		switch {
		case revision == "" || sources == "" || revision != v.Revision || sources != v.SourceRevision:
			err = &backendError{Status: http.StatusConflict, Message: "The song changed since this preview. Preview the MIDI file against the current song before replacing it."}
		case source == "":
			err = fmt.Errorf("choose and preview a MIDI file first")
		default:
			var pending bool
			pending, err = s.hasRetainedNoteWork(&action.Context{Request: r})
			if err == nil && pending {
				err = fmt.Errorf("commit or discard retained note takes before replacing the song")
			}
			if err == nil {
				err = s.backend.call(r.Context(), http.MethodPost, "/api/source", map[string]string{"revision": revision, "source_revision": sources, "source": source, "label": "Song imported from MIDI", "generation": r.PostFormValue("generation")}, nil)
			}
		}
		if err != nil {
			var unknown *writeUnknownError
			var refusal *backendError
			if errors.As(err, &unknown) {
				ctx.SetStatus(http.StatusBadGateway)
			} else if errors.As(err, &refusal) {
				ctx.SetStatus(refusal.Status)
			} else {
				ctx.SetStatus(http.StatusUnprocessableEntity)
			}
			return studioToolPage("Import MIDI", back, toolStatus(err.Error()), upload)
		}
		// Track, pattern and placement identifiers belong to the previous song.
		target, _ := url.Parse(back)
		q := url.Values{}
		for _, key := range []string{"tab", "dock", "library", "region", "panel"} {
			if value := target.Query().Get(key); value != "" {
				q.Set(key, value)
			}
		}
		target.RawQuery, target.Fragment = q.Encode(), ""
		return studioToolRedirect(ctx, target.String(), "Imported MIDI into "+v.Filename+". Undo restores the previous song.")
	}
	f, header, err := r.FormFile("midi")
	if err != nil {
		ctx.SetStatus(http.StatusUnprocessableEntity)
		return studioToolPage("Import MIDI", back, toolStatus("Choose a MIDI file to preview."), upload)
	}
	defer f.Close()
	var options smf.ImportOptions
	options.SnapTempo = r.PostFormValue("snap_tempo") != ""
	options.DropControllers = r.PostFormValue("drop_controllers") != ""
	if grid == "Played timing (keep gestures)" {
		options.Timing = "played"
	} else if grid != "Exact onsets" {
		options.GridTicks, err = notation.GridTicks(grid)
	}
	var source []byte
	var report smf.ImportReport
	if err == nil {
		var file smf.File
		var repairs smf.DecodeRepairs
		file, repairs, err = smf.DecodeCounted(f)
		if err == nil {
			source, report, err = smf.ImportSource(file, options)
			report.Repairs = repairs
		}
	}
	if err != nil {
		ctx.SetStatus(http.StatusUnprocessableEntity)
		message := strings.NewReplacer(
			"pass --drop-controllers", "check the Drop unsupported controllers and program changes checkbox",
			"pass --snap-tempo", "check the Snap mid-bar tempo changes to bar lines checkbox",
			"use --timing played", "choose Played timing (keep gestures) in Onset grid",
			"--timing played", "Played timing (keep gestures) in Onset grid",
			"--drop-controllers", "the Drop unsupported controllers and program changes checkbox",
			"--snap-tempo", "the Snap mid-bar tempo changes to bar lines checkbox",
			"select --quantize 1/16 or 1/8t", "choose 1/16 or 1/8t in Onset grid",
			"select --quantize explicitly", "choose a division in Onset grid explicitly",
			"--quantize", "Onset grid division",
		).Replace(err.Error())
		return studioToolPage("Import MIDI", back, toolStatus(message), upload)
	}
	type importStat struct {
		label string
		value string
	}
	stats := []importStat{
		{"Notes", fmt.Sprint(report.Notes)}, {"Tracks", fmt.Sprint(report.Tracks)}, {"Bars", fmt.Sprint(report.Bars)}, {"Ticks per step", fmt.Sprint(report.GridTicks)},
		{"Onsets moved", fmt.Sprint(report.QuantizedOnsets)}, {"Durations rounded", fmt.Sprint(report.QuantizedDurations)}, {"Velocities changed", fmt.Sprint(report.QuantizedVelocities)},
		{"Cross-bar retriggers", fmt.Sprint(report.SplitNotes)}, {"Drum hits merged", fmt.Sprint(report.MergedHits)},
	}
	if report.Meter != "" && report.Meter != "4/4" {
		stats = append(stats, importStat{"Meter", report.Meter})
	}
	if report.KeySignature != "" {
		stats = append(stats, importStat{"Key signature", report.KeySignature})
	}
	if report.TempoChanges > 0 {
		stats = append(stats, importStat{"Tempo changes", fmt.Sprint(report.TempoChanges)})
	}
	if report.SnappedTempoChanges > 0 {
		stats = append(stats, importStat{"Snapped tempos", fmt.Sprint(report.SnappedTempoChanges)})
	}
	if report.PreservedGestures > 0 || report.Timing == "played" {
		stats = append(stats, importStat{"Gestures preserved", fmt.Sprint(report.PreservedGestures)})
	}
	if report.PreservedGroups > 0 {
		stats = append(stats, importStat{"Shared lanes", fmt.Sprint(report.PreservedGroups)})
	}
	if report.SustainedNotes > 0 {
		stats = append(stats, importStat{"Sustained notes", fmt.Sprint(report.SustainedNotes)})
	}
	if report.Markers > 0 {
		stats = append(stats, importStat{"Markers", fmt.Sprint(report.Markers)})
	}
	if report.Dropped != (smf.DroppedEvents{}) {
		var parts []string
		if report.Dropped.Controller > 0 {
			parts = append(parts, fmt.Sprintf("%d controller", report.Dropped.Controller))
		}
		if report.Dropped.Program > 0 {
			parts = append(parts, fmt.Sprintf("%d program", report.Dropped.Program))
		}
		if report.Dropped.PitchBend > 0 {
			parts = append(parts, fmt.Sprintf("%d pitch-bend", report.Dropped.PitchBend))
		}
		if report.Dropped.Pressure > 0 {
			parts = append(parts, fmt.Sprintf("%d pressure", report.Dropped.Pressure))
		}
		stats = append(stats, importStat{"Dropped events", strings.Join(parts, ", ")})
	}
	if report.Repairs.Any() {
		var parts []string
		if report.Repairs.StrayNoteOffs > 0 {
			parts = append(parts, fmt.Sprintf("%d stray note-off", report.Repairs.StrayNoteOffs))
		}
		if report.Repairs.ZeroLengthNotes > 0 {
			parts = append(parts, fmt.Sprintf("%d zero-length note", report.Repairs.ZeroLengthNotes))
		}
		if report.Repairs.UnclosedNotes > 0 {
			parts = append(parts, fmt.Sprintf("%d unclosed note", report.Repairs.UnclosedNotes))
		}
		if report.Repairs.MissingEndOfTrack > 0 {
			parts = append(parts, fmt.Sprintf("%d missing end-of-track", report.Repairs.MissingEndOfTrack))
		}
		stats = append(stats, importStat{"Decoder repairs", strings.Join(parts, ", ")})
	}
	var counts []gosx.Node
	for _, stat := range stats {
		counts = append(counts, gosx.El("div", gosx.El("dt", gosx.Text(stat.label)), gosx.El("dd", gosx.Text(stat.value))))
	}
	previewNote := "Melodic parts use piano. Channel 10 uses the built-in drums."
	if report.Timing == "played" {
		previewNote = "Played timing preserves MPE, bends, pressure, sustain and microtiming. Melodic parts use piano. Channel 10 uses the built-in drums."
	}
	return studioToolPage("MIDI import preview", back,
		gosx.El("p", gosx.Text(header.Filename)), gosx.El("dl", gosx.Attrs(gosx.Attr("class", "import-counts")), gosx.Fragment(counts...)),
		gosx.El("p", gosx.Text(previewNote)),
		gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", midiImportPath)),
			hidden("csrf_token", csrf), hidden("back", back), hidden("revision", revision), hidden("source_revision", sources), hidden("filename", header.Filename), hidden("generation", r.PostFormValue("generation")),
			gosx.El("details", gosx.El("summary", gosx.Text("Generated score")), gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "source"), gosx.Attr("aria-label", "Generated score"), gosx.BoolAttr("readonly"), gosx.Attr("rows", 12)), gosx.Text(string(source)))),
			gosx.El("p", gosx.Text("Download a separate score, or replace "+v.Filename+" in one Undo step.")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("formaction", midiImportPath+"/download")), gosx.Text("Download .cicada")),
				submit("intent", "replace", "Replace open score"))))
}

// Native form submissions convert textarea line endings to CRLF. Keep the
// imported score identical to the CLI output on every host.
func importFormSource(r *http.Request) string {
	return strings.ReplaceAll(r.PostFormValue("source"), "\r\n", "\n")
}

func (s *studioApp) downloadMIDIImport(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required to import a MIDI file.", http.StatusForbidden)
		return
	}
	source := importFormSource(r)
	if source == "" {
		http.Error(w, "Preview a MIDI file first.", http.StatusUnprocessableEntity)
		return
	}
	name := filepath.Base(r.PostFormValue("filename"))
	name = strings.TrimSuffix(name, filepath.Ext(name)) + ".cicada"
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(source))
}
