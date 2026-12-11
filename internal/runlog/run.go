package runlog

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"m31labs.dev/cicada/internal/stagetime"
)

// Run records one command. Begin it first, set what you learn on the way,
// and Finish it once. Every method is safe on a nil *Run and does nothing
// there, so code can call Current() without a check.
type Run struct {
	o     Options
	start time.Time

	mu        sync.Mutex
	line      Line
	finished  bool
	crashFile string // set by WriteCrash

	// CPU time at Begin: Finish reports the difference, so a long-lived
	// process (an MCP server) reports each call's own time.
	baseUser, baseSys float64
	baseOK            bool

	removeStages func() // set by RecordStages
	unknown      []string
	unknownCount int
	envOff       bool // CICADA_TELEMETRY was off at Begin
}

var current atomic.Pointer[Run]

// SetCurrent installs the run the process-wide helpers use.
func SetCurrent(r *Run) { current.Store(r) }

// Current is the installed run, or nil.
func Current() *Run { return current.Load() }

// Begin starts a run. args is os.Args: its first element, the program name,
// is dropped. via is "cli" or "mcp". Begin reads CICADA_SESSION,
// CICADA_ACTOR and CICADA_TELEMETRY, the clock and the binary identity, and
// does no file work.
func Begin(args []string, via string) *Run { return BeginWith(Options{}, args, via) }

// BeginWith is Begin with replaceable inputs.
func BeginWith(o Options, args []string, via string) *Run {
	o = o.fill()
	if len(args) > 0 {
		args = args[1:]
	}
	// The command is the first word that is not a flag. Args holds what
	// follows it, as the design's examples show.
	command := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	capped, cut := capArgs(args)
	r := &Run{o: o, start: o.Now()}
	r.baseUser, r.baseSys, _, r.baseOK = o.Usage()
	r.envOff = EnvOff(o)
	build := o.Build()
	revision := build.Revision
	if len(revision) > 12 {
		revision = revision[:12]
	}
	actor := cutUTF8(o.Getenv("CICADA_ACTOR"), MaxNameBytes)
	if actor == "" {
		actor = via
	}
	if len(command) > MaxNameBytes {
		command, cut = cutUTF8(command, MaxNameBytes), true
	}
	session := o.Getenv("CICADA_SESSION")
	if len(session) > MaxNameBytes {
		session, cut = cutUTF8(session, MaxNameBytes), true
	}
	r.line = Line{
		Schema:  RunSchema,
		ID:      newID(o),
		At:      r.start.UTC().Format(timeFormat),
		Session: session,
		Actor:   actor,
		Via:     via,
		Binary: Binary{
			Version:       build.Version,
			Revision:      revision,
			Modified:      build.Modified,
			SoundRevision: build.SoundRevision,
		},
		Host:      Host{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()},
		Args:      capped,
		Stages:    []Stage{},
		Truncated: cut,
	}
	r.line.Command = command
	return r
}

func newID(o Options) string {
	var raw [8]byte
	if _, err := o.Rand.Read(raw[:]); err != nil {
		// Fall back to the clock so the line still has a distinct id.
		n := uint64(o.Now().UnixNano())
		for i := range raw {
			raw[i] = byte(n >> (8 * i))
		}
	}
	var out [16]byte
	hex.Encode(out[:], raw[:])
	return string(out[:])
}

// ID is the run's id, for naming a crash file before Finish.
func (r *Run) ID() string {
	if r == nil {
		return ""
	}
	return r.line.ID
}

func (r *Run) edit(f func(*Line)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.finished {
		f(&r.line)
	}
}

// SetCommand names the command, for example "render" or "asset add". Begin
// took the first word of the arguments as the command; when name has more
// words and the arguments start with them, they move into the command.
func (r *Run) SetCommand(name string) {
	r.edit(func(l *Line) {
		words := strings.Fields(name)
		l.Command = cutUTF8(name, MaxNameBytes)
		if len(words) > 1 {
			for _, word := range words[1:] {
				if len(l.Args) > 0 && l.Args[0] == word {
					l.Args = l.Args[1:]
				}
			}
		}
	})
}

// SetActor overrides the actor, for example from --author. CICADA_ACTOR
// still wins when it is set.
func (r *Run) SetActor(actor string) {
	r.edit(func(l *Line) {
		if actor != "" && r.o.Getenv("CICADA_ACTOR") == "" {
			l.Actor = cutUTF8(actor, MaxNameBytes)
		}
	})
}

// SetSession sets the session when CICADA_SESSION did not.
func (r *Run) SetSession(id string) {
	r.edit(func(l *Line) {
		if l.Session == "" {
			l.Session = cutUTF8(id, MaxNameBytes)
		}
	})
}

// SetScore records the score path (as the command was given it) and the
// revision of its entry file.
func (r *Run) SetScore(path, revision string) {
	r.edit(func(l *Line) {
		if l.Score == nil {
			l.Score = &Score{}
		}
		l.Score.Path, l.Score.Revision = path, revision
	})
}

// SetRevisionAfter records the revision a written apply produced.
func (r *Run) SetRevisionAfter(revision string) {
	r.edit(func(l *Line) {
		if l.Score == nil {
			l.Score = &Score{}
		}
		l.Score.RevisionAfter = revision
	})
}

// SetErrorCode records the document's error.code, or "internal_error".
func (r *Run) SetErrorCode(code string) { r.edit(func(l *Line) { l.ErrorCode = code }) }

// SetResult records the command's result: the gate it names, whether the
// gate held (nil when the command has no gate) and its fields. fields is a
// map[string]any, a struct with json tags, or nil. Values must not hold
// score text or intents.
func (r *Run) SetResult(gate string, passed *bool, fields any) {
	if r == nil {
		return
	}
	result := map[string]any{}
	if fields != nil {
		// Turn the fields into plain JSON values once, so typed lists and
		// maps behave like plain ones and a NaN or infinity becomes null.
		if raw, err := json.Marshal(generic(reflect.ValueOf(fields))); err == nil {
			_ = json.Unmarshal(raw, &result)
		}
		if result == nil {
			result = map[string]any{}
		}
	}
	if text, ok := result["summary"].(string); ok && len(text) > MaxSummaryBytes {
		result["summary"] = cutUTF8(text, MaxSummaryBytes)
	}
	if gate != "" {
		result["gate"] = gate
	}
	if passed != nil {
		result["passed"] = *passed
	}
	if len(result) == 0 {
		result = nil
	}
	r.edit(func(l *Line) { l.Result = result })
}

// AddStage records one stage span. After MaxStages, further spans are
// counted in stages_dropped.
func (r *Run) AddStage(name string, startMS, ms float64, attrs map[string]int64) {
	r.edit(func(l *Line) {
		if len(l.Stages) >= MaxStages {
			l.StagesDropped++
			return
		}
		var copied map[string]int64
		if len(attrs) > 0 {
			copied = make(map[string]int64, len(attrs))
			for k, v := range attrs {
				copied[k] = v
			}
		}
		l.Stages = append(l.Stages, Stage{Name: name, StartMS: Num(round3(startMS)), MS: Num(round3(ms)), Attrs: copied})
	})
}

// SetLanes records the lane timings of a render command.
func (r *Run) SetLanes(l Lanes) {
	l.Tracks = append([]LaneTrack(nil), l.Tracks...)
	r.edit(func(line *Line) { line.Lanes = &l })
}

// SetLaneUse records the lane count a render used and its serial reason.
func (r *Run) SetLaneUse(u LaneUse) { r.edit(func(l *Line) { l.LaneUse = &u }) }

// SetFidelityID records the id of the fidelity record this run wrote.
func (r *Run) SetFidelityID(id string) { r.edit(func(l *Line) { l.FidelityID = id }) }

// SetPanic records a recovered panic: its text, up to MaxFrames function
// names and the crash file, when one was written.
func (r *Run) SetPanic(value string, frames []string, crashFile string) {
	r.edit(func(l *Line) {
		if len(frames) > MaxFrames {
			frames = frames[:MaxFrames]
		}
		if crashFile == "" {
			crashFile = r.crashFile
		}
		l.Panic = &Panic{
			Value:     cutUTF8(value, maxValueText),
			Frames:    append([]string{}, frames...),
			CrashFile: crashFile,
		}
	})
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// Finish ends the run with the process exit status and appends its line. It
// runs the append on its own goroutine and waits at most 50 ms. Every error
// is dropped; with CICADA_TELEMETRY=debug one line goes to standard error.
// A second call does nothing.
func (r *Run) Finish(exit int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return
	}
	r.finished = true
	sort.SliceStable(r.line.Stages, func(i, j int) bool { return r.line.Stages[i].StartMS < r.line.Stages[j].StartMS })
	line := r.line
	remove, unknown, unknownCount := r.removeStages, r.unknown, r.unknownCount
	r.mu.Unlock()
	if remove != nil {
		remove()
	}

	o := r.o
	if r.envOff || EnvOff(o) {
		return
	}
	if unknownCount > 0 {
		debugf(o, fmt.Errorf("%d stage spans have names that are not in the catalog, such as %s", unknownCount, strings.Join(unknown, ", ")))
	}
	if user, sys, rss, ok := o.Usage(); ok && r.baseOK {
		u, s := round3(math.Max(user-r.baseUser, 0)), round3(math.Max(sys-r.baseSys, 0))
		line.CPUUserMS, line.CPUSysMS = &u, &s
		// The peak belongs to the process, not to one call of a server.
		if line.Via != "mcp" {
			p := rss
			line.PeakRSSBytes = &p
		}
	}
	line.Exit = exit
	line.WallMS = round3(float64(o.Now().Sub(r.start)) / float64(time.Millisecond))
	if line.WallMS < 0 {
		line.WallMS = 0
	}

	result := make(chan error, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				result <- fmt.Errorf("panic: %v", v)
			}
		}()
		result <- write(o, &line)
	}()
	timer := time.NewTimer(o.Wait)
	defer timer.Stop()
	select {
	case err := <-result:
		if err != nil {
			debugf(o, err)
		}
	case <-timer.C:
		debugf(o, fmt.Errorf("append still running after %v", o.Wait))
	}
}

func debugf(o Options, err error) {
	if debugOn(o) {
		fmt.Fprintf(o.Stderr, "cicada: telemetry: %v\n", err)
	}
}

// write picks the store, fixes paths for it and appends the line.
func write(o Options, line *Line) error {
	scorePath := ""
	if line.Score != nil {
		scorePath = line.Score.Path
	}
	store, err := ResolveStore(o, scorePath)
	if err != nil {
		return err
	}
	if on, _ := store.Status(o); !on {
		return nil
	}
	cwd, _ := o.Getwd()
	home, _ := o.Home()
	if cwd != "" {
		line.Cwd = storePath(store, cwd, cwd, home)
	}
	if line.Score != nil {
		sc := *line.Score
		sc.Path = storePath(store, cwd, sc.Path, home)
		line.Score = &sc
	}
	data, err := line.encode()
	if err != nil {
		return err
	}
	return store.Append(o, RunsFile, data)
}

// storePath makes p fit the store. In a project store it is relative to the
// project root with forward slashes. In the user store it is absolute, except
// that a path under the home folder is written "~/..." so the line holds no
// user name. When the working folder is unknown a relative path is kept as
// given, and when the home folder is unknown an absolute path is kept as is.
func storePath(s Store, cwd, p, home string) string {
	if p == "" {
		return p
	}
	if !filepath.IsAbs(p) {
		if cwd == "" {
			return filepath.ToSlash(p)
		}
		p = filepath.Join(cwd, p)
	}
	if !s.User && s.Root != "" {
		rel, err := filepath.Rel(s.Root, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
		// Outside the project: treat it like a user-store path.
	}
	if home != "" && filepath.IsAbs(home) {
		if rel, err := filepath.Rel(home, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if rel == "." {
				return "~"
			}
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

// ExpandHome turns a stored "~" or "~/..." path back into a real one using
// home. Other paths are returned unchanged.
func ExpandHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, filepath.FromSlash(p[2:]))
	}
	return p
}

// RecordStages installs the run as the recorder of package stagetime, so
// every stagetime.Start in the process becomes a stage span of this run. It
// returns the function that removes the recorder; Finish also removes it.
// Begin does not call it, so a run that wants no spans pays nothing.
func (r *Run) RecordStages() func() {
	if r == nil {
		return func() {}
	}
	remove := stagetime.Install(stageRecorder{r})
	r.mu.Lock()
	r.removeStages = remove
	r.mu.Unlock()
	return remove
}

type stageRecorder struct{ r *Run }

func (s stageRecorder) Span(name string, start, end time.Time, a stagetime.Attrs) {
	s.r.Span(name, start, end, a)
}

// Span records one finished stage span: start and end come from time.Now,
// and the offset from the run's start uses the monotonic clock. Spans past
// MaxStages are counted in stages_dropped. A name that is not in the catalog
// is recorded all the same and counted for the debug line.
func (r *Run) Span(name string, start, end time.Time, a stagetime.Attrs) {
	if r == nil {
		return
	}
	startMS := float64(start.Sub(r.start)) / float64(time.Millisecond)
	if startMS < 0 {
		startMS = 0
	}
	ms := float64(end.Sub(start)) / float64(time.Millisecond)
	var attrs map[string]int64
	if a != (stagetime.Attrs{}) {
		attrs = make(map[string]int64, 3)
		if a.Frames != 0 {
			attrs["frames"] = a.Frames
		}
		if a.Tracks != 0 {
			attrs["tracks"] = a.Tracks
		}
		if a.Notes != 0 {
			attrs["notes"] = a.Notes
		}
	}
	known := KnownStage(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return
	}
	if !known {
		r.unknownCount++
		if len(r.unknown) < 5 {
			r.unknown = append(r.unknown, name)
		}
	}
	if len(r.line.Stages) >= MaxStages {
		r.line.StagesDropped++
		return
	}
	r.line.Stages = append(r.line.Stages, Stage{Name: name, StartMS: Num(round3(startMS)), MS: Num(round3(ms)), Attrs: attrs})
}
