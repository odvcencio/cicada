package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/render"
)

// timingCommands are the commands that accept --timing: the ones that record
// stage spans.
var timingCommands = map[string]bool{"render": true, "stems": true, "apply": true, "check": true, "audition": true, "theory": true, "prove": true}

// timingRecorder is the state of --timing. While it is on, it sits between
// the stage spans and the run: it passes each span on to the run (so the run
// line is the same as without the flag) and keeps its own copy, so --timing
// works when telemetry is off and the run keeps no spans.
var timingRecorder struct {
	mu      sync.Mutex
	on      bool
	stages  []runlog.Stage
	dropped int
	printed sync.Once
	remove  func()
}

// timingOn reports whether the command was given --timing.
func timingOn() bool {
	timingRecorder.mu.Lock()
	defer timingRecorder.mu.Unlock()
	return timingRecorder.on
}

// takeTimingFlag removes --timing from the arguments of a command that accepts
// it, the way startCPUProfileFlag removes --cpuprofile. It returns the
// arguments without the flag and whether timing was asked for. It does not
// turn the recording on: main does that once it knows the command is not a
// request for help, so that "render --help --timing" prints the help and
// nothing else. --timing=true is the bare flag and --timing=false is its
// absence. Any other value is left in the arguments, so that the command's
// own parser refuses it as an unknown flag with its usual document and the
// code usage.
func takeTimingFlag(args []string) ([]string, bool) {
	if len(args) < 3 || !timingCommands[args[1]] {
		return args, false
	}
	rest := make([]string, 0, len(args))
	found, wanted := false, false
	for i, arg := range args {
		if i >= 2 {
			name, value, hasValue := strings.Cut(arg, "=")
			if name == "--timing" || name == "-timing" {
				found = true
				switch {
				case !hasValue || value == "true":
					wanted = true
				case value == "false":
					wanted = false
				default:
					return args, false
				}
				continue
			}
		}
		rest = append(rest, arg)
	}
	if !found {
		return args, false
	}
	return rest, wanted
}

// startTiming turns --timing on and installs the recorder that keeps the spans.
func startTiming() {
	timingRecorder.mu.Lock()
	timingRecorder.on = true
	timingRecorder.stages = nil
	timingRecorder.dropped = 0
	timingRecorder.printed = sync.Once{}
	timingRecorder.mu.Unlock()
	remove := stagetime.Install(timingTee{run: runlog.Current()})
	timingRecorder.mu.Lock()
	timingRecorder.remove = remove
	timingRecorder.mu.Unlock()
}

// stopTiming turns --timing off. Tests use it; a process ends instead.
func stopTiming() {
	timingRecorder.mu.Lock()
	timingRecorder.on = false
	remove := timingRecorder.remove
	timingRecorder.remove = nil
	timingRecorder.mu.Unlock()
	if remove != nil {
		remove()
	}
}

type timingTee struct{ run *runlog.Run }

func (t timingTee) Span(name string, start, end time.Time, a stagetime.Attrs) {
	t.run.Span(name, start, end, a)
	startMS := milliseconds(start.Sub(runStart))
	if startMS < 0 {
		startMS = 0
	}
	stage := runlog.Stage{Name: name, StartMS: runlog.Num(round3(startMS)), MS: runlog.Num(round3(milliseconds(end.Sub(start))))}
	if a != (stagetime.Attrs{}) {
		stage.Attrs = map[string]int64{}
		if a.Frames != 0 {
			stage.Attrs["frames"] = a.Frames
		}
		if a.Tracks != 0 {
			stage.Attrs["tracks"] = a.Tracks
		}
		if a.Notes != 0 {
			stage.Attrs["notes"] = a.Notes
		}
	}
	timingRecorder.mu.Lock()
	defer timingRecorder.mu.Unlock()
	if !timingRecorder.on {
		return
	}
	if len(timingRecorder.stages) >= runlog.MaxStages {
		timingRecorder.dropped++
		return
	}
	timingRecorder.stages = append(timingRecorder.stages, stage)
}

// timingDocument is the value of the "timing" key that --timing adds to a
// document.
type timingDocument struct {
	RunID        string         `json:"run_id"`
	WallMS       runlog.Num     `json:"wall_ms"`
	PeakRSSBytes *int64         `json:"peak_rss_bytes"`
	Stages       []runlog.Stage `json:"stages"`
	// StagesDropped counts the spans left out after the limit of the run line.
	StagesDropped int `json:"stages_dropped,omitempty"`
}

// currentTiming reads the numbers of the run so far. run_id is empty when
// telemetry is off, because no line is written then.
func currentTiming() timingDocument {
	timingRecorder.mu.Lock()
	stages := append([]runlog.Stage{}, timingRecorder.stages...)
	dropped := timingRecorder.dropped
	timingRecorder.mu.Unlock()
	// By start; a span that starts at the same time as its child comes first.
	sort.SliceStable(stages, func(i, j int) bool {
		if stages[i].StartMS != stages[j].StartMS {
			return stages[i].StartMS < stages[j].StartMS
		}
		return stages[i].MS > stages[j].MS
	})
	doc := timingDocument{
		WallMS:        runlog.Num(round3(milliseconds(time.Since(runStart)))),
		PeakRSSBytes:  peakRSSBytes(),
		Stages:        stages,
		StagesDropped: dropped,
	}
	if !runlog.EnvOff(runLogOptions) {
		doc.RunID = runlog.Current().ID()
	}
	return doc
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// appendTiming adds the "timing" key, last, to the --json document in data
// (indented, with no newline at the end) when the command was given --timing.
// Without the flag it returns data as it is. The other keys are not changed.
func appendTiming(data []byte) []byte {
	if !timingOn() {
		return data
	}
	end := bytes.LastIndexByte(data, '}')
	if end < 0 {
		return data
	}
	var value bytes.Buffer
	encoder := json.NewEncoder(&value)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("  ", "  ")
	if err := encoder.Encode(currentTiming()); err != nil {
		return data
	}
	body := bytes.TrimRight(data[:end], " \t\r\n")
	out := make([]byte, 0, len(data)+value.Len()+16)
	out = append(out, body...)
	if len(body) > 0 && body[len(body)-1] != '{' {
		out = append(out, ',')
	}
	out = append(out, "\n  \"timing\": "...)
	out = append(out, bytes.TrimRight(value.Bytes(), "\n")...)
	out = append(out, '\n')
	out = append(out, data[end:]...)
	return out
}

// printTimingTable prints the stage table to standard error for a command
// that was given --timing and no --json, once, after the command's own output.
func printTimingTable() {
	if !timingOn() || (len(os.Args) > 2 && hasJSONFlag(os.Args[2:])) {
		return
	}
	timingRecorder.printed.Do(func() { writeTimingTable(os.Stderr, currentTiming()) })
}

func writeTimingTable(w io.Writer, doc timingDocument) {
	fmt.Fprintf(w, "timing: %.1f ms wall\n", float64(doc.WallMS))
	width := len("stage")
	for _, s := range doc.Stages {
		width = max(width, len(s.Name))
	}
	fmt.Fprintf(w, "  %-*s  %10s  %10s\n", width, "stage", "start ms", "ms")
	for _, s := range doc.Stages {
		fmt.Fprintf(w, "  %-*s  %10.1f  %10.1f\n", width, s.Name, float64(s.StartMS), float64(s.MS))
	}
}

// startPassSpan starts the span render.pass.N.<what> of a loudness or
// true-peak pass. The name is built only when spans are recorded, so a
// process that records none does not allocate for it.
func startPassSpan(pass int, what string) func() {
	if !stagetime.Enabled() {
		return func() {}
	}
	return stagetime.Start(passSpanName(pass, what))
}

func passSpanName(pass int, what string) string {
	return "render.pass." + strconv.Itoa(pass) + "." + what
}

// recordPassSpan records the span of a pass whose name is known only once the
// pass is done: render.pass.N.replay when the master cache replayed it, else
// render.pass.N.synthesize. start is when the pass began.
func recordPassSpan(pass int, replayed bool, start time.Time) {
	if !stagetime.Enabled() {
		return
	}
	what := "synthesize"
	if replayed {
		what = "replay"
	}
	recordSpanAt(passSpanName(pass, what), start, time.Now())
}

// recordSpanAt records a span that has already ended. It goes where
// stagetime.Start would have sent it: to the run, and to --timing when that is
// on.
func recordSpanAt(name string, start, end time.Time) {
	run := runlog.Current()
	if timingOn() {
		timingTee{run: run}.Span(name, start, end, stagetime.Attrs{})
		return
	}
	run.Span(name, start, end, stagetime.Attrs{})
}

// maxLaneTracks is how many tracks a run line keeps in its lane timings: the
// slowest ones.
const maxLaneTracks = 8

// recordLanes gives the run the lane timings of a render. A render with one
// lane has no pool and no per-track times, so nothing is recorded for it, and
// cicada log slow says that in words.
func recordLanes(report render.LaneReport, t render.LaneTimings) {
	run := runlog.Current()
	if run == nil {
		return
	}
	// The lane count is recorded for every render, so the slow view can say
	// why a render has no per-track times.
	run.SetLaneUse(runlog.LaneUse{Jobs: report.Jobs, Lanes: report.Lanes, SerialReason: report.SerialReason})
	if report.Lanes < 2 || t.Empty() {
		return
	}
	tracks := make([]runlog.LaneTrack, 0, len(t.Tracks))
	for _, track := range t.Tracks {
		tracks = append(tracks, runlog.LaneTrack{Track: track.Track, MS: runlog.Num(round3(nanosToMS(track.Nanos)))})
	}
	sort.SliceStable(tracks, func(i, j int) bool { return tracks[i].MS > tracks[j].MS })
	if len(tracks) > maxLaneTracks {
		tracks = tracks[:maxLaneTracks]
	}
	run.SetLanes(runlog.Lanes{
		Jobs: report.Jobs, Lanes: report.Lanes, LanesPeak: report.LanesPeak,
		SegmentMS: runlog.Num(round3(nanosToMS(t.SegmentNanos))), WaitMS: runlog.Num(round3(nanosToMS(t.WaitNanos))),
		CriticalMS: runlog.Num(round3(nanosToMS(t.CriticalNanos))), WorkMS: runlog.Num(round3(nanosToMS(t.WorkNanos))),
		MixMS: runlog.Num(round3(nanosToMS(t.MixNanos))), Tracks: tracks,
	})
}

func nanosToMS(nanos int64) float64 { return float64(nanos) / 1e6 }
