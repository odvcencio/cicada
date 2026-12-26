package edit

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

type Result struct {
	Source []byte
	Files  []File
	Label  string
	// Labels holds, for each intent in order, the history label it set, or
	// "" when it set none.
	Labels []string
	// Warnings holds, for each intent in order, the changes it made that the
	// agent accepted with a flag, such as random choices that change.
	Warnings [][]string
	Response map[string]any
	Plan     *Plan // compiled candidate
	// State is the compiled state of Source and Files when the compiler keeps
	// states (StateCompiler, or Options.Base); nil otherwise. Plan is its
	// plan. A host that commits the result keeps it as the next edit's
	// Options.Base.
	State State
	// Invalid is the compile error of a candidate that Options.KeepInvalid
	// kept; Plan is nil then.
	Invalid   error
	Unchanged bool
	// RenderChecked reports that an intent consulted the render check, so the
	// result depends on rendered audio and not only on source text.
	RenderChecked bool
	// RenderIdentity is the identity of exactly the inputs the renders used
	// (the working source at that point in the batch, the files staged so far
	// and what they reference), taken before the first render and confirmed
	// after the last; empty when the check does not identify inputs.
	// RenderRecheck recomputes it from the same sources and staged files so a
	// host can compare it again right before committing.
	RenderIdentity string
	RenderRecheck  func() (identity string, ok bool)
}

// File is an auxiliary source the commit writes atomically with the score.
type File struct {
	Path          string
	Before, After []byte
}

type Handler func(ctx *Context, intent Intent) error

var handlers = map[string]Handler{}

// Handle binds a handler to a registered kind.
func Handle(kind string, handler Handler) {
	if _, ok := registry[kind]; !ok {
		panic("edit: handler for unregistered kind " + kind)
	}
	handlers[kind] = handler
}

type Context struct {
	Source       []byte // working source; handlers replace it
	Options      Options
	Envelope     Envelope
	planCache    *workingPlanCache
	parseCache   *workingParseCache
	bufferCache  *workingParseCache
	parseProject func([]byte, map[string][]byte) (*notation.Score, []notation.Diagnostic, error)
	files        []File
	fileIndex    map[string]int
	label        string
	labelSet     bool
	rendered     bool
	identities   []string                // verified identity of each render comparison
	rechecks     []func() (string, bool) // recompute each identity from the same inputs
	response     map[string]any
	running      int          // the index of the intent that runs
	final        []finalCheck // checks that run after the last intent
	warnings     []string     // what the running intent changed that its label does not say
	meters       meterCache
	// A handler can finish adjacent intents of the same kind together.
	// Keep the labels of earlier steps. The last uses SetLabel as usual.
	priorLabels []string
	// states is the compiled state of the bytes last read, shared by every
	// copy of this context; nil when the compiler keeps no states.
	states *stateChain
}

// state returns the compiled state of the context's current bytes when the
// context edits the entry score and the compiler keeps states. A context that
// edits another file (ownedSourceContext) reads through the entry's context.
func (c *Context) state() (State, bool) {
	if c.states == nil || c.Options.Path != c.states.path {
		return nil, false
	}
	state, err := c.states.at(c.Source, c.files)
	if err != nil {
		return nil, false
	}
	return state, true
}

// These caches live for one Apply. They compare the entry and all staged
// files, since handlers can replace Source directly or stage another file.
type workingRevision struct {
	source  []byte
	files   map[string][]byte
	sources []notation.SourceFile
	path    string
	edition int
}

func workingRevisionOf(c *Context) workingRevision {
	sources := append([]notation.SourceFile(nil), c.Options.Sources...)
	for i := range sources {
		sources[i].Source = bytes.Clone(sources[i].Source)
		sources[i].Bindings = maps.Clone(sources[i].Bindings)
		sources[i].Declarations = maps.Clone(sources[i].Declarations)
	}
	return workingRevision{source: bytes.Clone(c.Source), files: c.fileOverrides(), sources: sources, path: c.Options.Path, edition: c.Options.Edition}
}

func (r workingRevision) matches(c *Context) bool {
	if r.path != c.Options.Path || r.edition != c.Options.Edition || !bytes.Equal(r.source, c.Source) || len(r.files) != len(c.files) || len(r.sources) != len(c.Options.Sources) {
		return false
	}
	for i, file := range c.Options.Sources {
		old := r.sources[i]
		if old.Path != file.Path || old.Library != file.Library || old.Root != file.Root || old.Edition != file.Edition || !bytes.Equal(old.Source, file.Source) || !maps.Equal(old.Bindings, file.Bindings) || !maps.Equal(old.Declarations, file.Declarations) {
			return false
		}
	}
	for _, file := range c.files {
		data, ok := r.files[file.Path]
		if !ok || !bytes.Equal(data, file.After) {
			return false
		}
	}
	return true
}

type workingPlanCache struct {
	revision workingRevision
	plan     *Plan
}

type workingParseCache struct {
	revision    workingRevision
	score       *notation.Score
	diagnostics []notation.Diagnostic
}

// warn records, for the running intent, a change the result reports beside
// the label: something the edit changes that the agent asked to accept.
func (c *Context) warn(format string, args ...any) {
	c.warnings = append(c.warnings, fmt.Sprintf(format, args...))
}

// finalCheck is a check an intent leaves for the end of the envelope, when
// later intents have had their turn; a failure names that intent.
type finalCheck struct {
	index int
	kind  string
	check func(*Context) error
}

// afterIntents runs check after the envelope's last intent and before the
// compile, and reports its error as the running intent's.
func (c *Context) afterIntents(check func(*Context) error) {
	kind := ""
	if c.running < len(c.Envelope.Intents) {
		kind = c.Envelope.Intents[c.running].Kind()
	}
	c.final = append(c.final, finalCheck{index: c.running, kind: kind, check: check})
}

// meterCache keeps the meter map of one working source.
type meterCache struct {
	source []byte
	valid  bool
	m      seq.MeterMap
}

// MeterMap places the edited song's bar and beat lines: the map of the whole
// project as the working source stands, or 4/4 when no project file declares
// a meter or the project does not parse. It is read again only when the
// working source changes.
func (c *Context) MeterMap() seq.MeterMap {
	if c.meters.valid && bytes.Equal(c.meters.source, c.Source) {
		return c.meters.m
	}
	var m seq.MeterMap
	if c.declaresMeter() {
		if score, _, err := c.ParseProject(); err == nil && score != nil {
			m = score.MeterMap()
		}
	}
	c.meters = meterCache{source: append(c.meters.source[:0], c.Source...), valid: true, m: m}
	return m
}

// declaresMeter reports whether any project file could declare a meter, so
// a song without one never pays for a parse.
func (c *Context) declaresMeter() bool {
	word := []byte("meter")
	if bytes.Contains(c.Source, word) {
		return true
	}
	for _, file := range c.Options.Sources {
		if file.Path != c.Options.Path && bytes.Contains(file.Source, word) {
			return true
		}
	}
	return false
}

// Parse parses the working buffer. Recording token writers can retain the
// complete project context when the buffer owns only part of the score.
func (c *Context) Parse() (*notation.Score, []notation.Diagnostic) {
	if c.parseProject != nil {
		score, ds, err := c.ParseProject()
		if err != nil {
			return nil, []notation.Diagnostic{{Severity: "error", Message: err.Error()}}
		}
		return score, ds
	}
	if cached := c.bufferCache; cached != nil && cached.revision.matches(c) {
		return cached.score, cached.diagnostics
	}
	var score *notation.Score
	var diagnostics []notation.Diagnostic
	if c.Options.Edition == 0 {
		score, diagnostics = notation.Parse(c.Source)
	} else {
		score, diagnostics = notation.ParseEdition(c.Source, c.Options.Edition)
	}
	c.bufferCache = &workingParseCache{revision: workingRevisionOf(c), score: score, diagnostics: diagnostics}
	return score, diagnostics
}

// ParseProject parses with the other project sources, through
// Options.ParseProject when the host provides it.
func (c *Context) ParseProject() (*notation.Score, []notation.Diagnostic, error) {
	if cached := c.parseCache; cached != nil && cached.revision.matches(c) {
		return cached.score, cached.diagnostics, nil
	}
	score, diagnostics, err := c.parseProjectUncached()
	if err == nil {
		c.parseCache = &workingParseCache{revision: workingRevisionOf(c), score: score, diagnostics: diagnostics}
	}
	return score, diagnostics, err
}

func (c *Context) parseProjectUncached() (*notation.Score, []notation.Diagnostic, error) {
	if c.parseProject != nil {
		return c.parseProject(c.Source, c.fileOverrides())
	}
	if c.Options.ParseProject != nil {
		// A StateCompiler's state parses as the host's ParseProject does.
		if state, ok := c.state(); ok {
			return state.Score()
		}
		return c.Options.ParseProject(c.Source, c.fileOverrides())
	}
	if len(c.Options.Sources) == 0 {
		score, ds := c.Parse()
		return score, ds, nil
	}
	files := append([]notation.SourceFile(nil), c.Options.Sources...)
	entryFound := false
	for i := range files {
		files[i].Source, _ = c.FileSource(files[i].Path)
		entryFound = entryFound || files[i].Path == c.Options.Path
	}
	if !entryFound {
		files = append([]notation.SourceFile{{Path: c.Options.Path, Source: c.Source}}, files...)
	}
	score, ds := notation.ParseFiles(files, c.Options.Edition)
	return score, ds, nil
}

// CurrentPlan compiles the working source once for entity resolution.
func (c *Context) CurrentPlan() (*Plan, error) {
	if cached := c.planCache; cached != nil && cached.revision.matches(c) {
		return cached.plan, nil
	}
	var plan *Plan
	var err error
	if state, ok := c.state(); ok {
		plan, err = state.Plan()
	} else {
		plan, err = c.Options.Compiler.Compile(c.Source, c.fileOverrides())
	}
	if err != nil {
		return nil, err
	}
	c.planCache = &workingPlanCache{revision: workingRevisionOf(c), plan: plan}
	return plan, nil
}

func (c *Context) SetLabel(label string) { c.label, c.labelSet = label, true }
func (c *Context) Respond(key string, value any) {
	if c.response == nil {
		c.response = map[string]any{}
	}
	c.response[key] = value
}

// FileSource returns the latest working bytes for a supplied source or
// manifest. It never reads disk, and the returned copy is safe to edit.
func (c *Context) FileSource(path string) ([]byte, bool) {
	if path == c.Options.Path {
		return bytes.Clone(c.Source), true
	}
	if index, ok := c.fileIndex[path]; ok {
		return bytes.Clone(c.files[index].After), true
	}
	if path != "" && path == c.Options.ManifestPath {
		return bytes.Clone(c.Options.Manifest), true
	}
	for _, file := range c.Options.Sources {
		if file.Path == path {
			return bytes.Clone(file.Source), true
		}
	}
	return nil, false
}

// AddFile stages one cumulative change per path, retaining the first Before
// for the commit's revision check. Callers patch FileSource's working bytes.
func (c *Context) AddFile(file File) {
	if c.fileIndex == nil {
		c.fileIndex = make(map[string]int)
	}
	if index, ok := c.fileIndex[file.Path]; ok {
		c.files[index].After = bytes.Clone(file.After)
	} else {
		c.fileIndex[file.Path] = len(c.files)
		c.files = append(c.files, File{Path: file.Path, Before: bytes.Clone(file.Before), After: bytes.Clone(file.After)})
	}
}

func (c *Context) fileOverrides() map[string][]byte {
	files := make(map[string][]byte, len(c.files))
	for _, file := range c.files {
		files[file.Path] = bytes.Clone(file.After)
	}
	return files
}

func hasErrors(ds []notation.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// Apply runs the intents in order on a copy of source, then validates and
// compiles the candidate. It never touches disk.
func Apply(source []byte, env Envelope, opts Options) (result *Result, err error) {
	states := newStateChain(opts)
	defer func() {
		// A refused or invalid candidate leaves Options.Base as it was.
		if err != nil || result != nil && result.State == nil {
			states.rollback()
		}
	}()
	if opts.Compiler == nil {
		return nil, errors.New("edit: Options.Compiler is required")
	}
	if env.Version != EnvelopeVersion {
		return nil, fmt.Errorf("unsupported envelope version %d", env.Version)
	}
	if env.Revision != "" && env.Revision != Revision(source) {
		return nil, &ConflictError{Expected: env.Revision, Actual: Revision(source)}
	}
	ctx := &Context{Source: bytes.Clone(source), Options: opts, Envelope: env, states: states}
	labels := make([]string, 0, len(env.Intents))
	warnings := make([][]string, 0, len(env.Intents))
	for index := 0; index < len(env.Intents); index++ {
		intent := env.Intents[index]
		handler := handlers[intent.Kind()]
		if handler == nil {
			return nil, intentError(index, intent.Kind(), fmt.Errorf("no handler for intent kind %q", intent.Kind()))
		}
		ctx.labelSet, ctx.running, ctx.warnings = false, index, nil
		ctx.priorLabels = nil
		err := runHandler(handler, ctx, intent)
		index += len(ctx.priorLabels)
		if err != nil {
			return nil, intentError(index, intent.Kind(), err)
		}
		for _, label := range ctx.priorLabels {
			labels = append(labels, label)
			warnings = append(warnings, nil)
		}
		if ctx.labelSet {
			labels = append(labels, ctx.label)
		} else {
			labels = append(labels, "")
		}
		warnings = append(warnings, ctx.warnings)
	}
	for _, final := range ctx.final {
		if err := final.check(ctx); err != nil {
			return nil, intentError(final.index, final.kind, err)
		}
	}
	var plan *Plan
	state, stateful := ctx.state()
	if stateful {
		plan, err = state.Plan()
	} else {
		plan, err = opts.Compiler.Compile(ctx.Source, ctx.fileOverrides())
	}
	if err != nil && opts.KeepInvalid {
		return &Result{Source: ctx.Source, Files: ctx.files, Label: ctx.label, Labels: labels, Invalid: err, Unchanged: bytes.Equal(ctx.Source, source) && len(ctx.files) == 0}, nil
	}
	if err != nil {
		return nil, err
	}
	result = &Result{Source: ctx.Source, Files: ctx.files, Label: ctx.label, Labels: labels, Warnings: warnings, Response: ctx.response, Plan: plan, RenderChecked: ctx.rendered}
	if stateful {
		result.State = state
	}
	if len(ctx.rechecks) > 0 {
		result.RenderIdentity = strings.Join(ctx.identities, "\n")
		rechecks := ctx.rechecks
		result.RenderRecheck = func() (string, bool) {
			parts := make([]string, 0, len(rechecks))
			for _, recheck := range rechecks {
				identity, ok := recheck()
				if !ok {
					return "", false
				}
				parts = append(parts, identity)
			}
			return strings.Join(parts, "\n"), true
		}
	}
	result.Unchanged = bytes.Equal(ctx.Source, source) && len(ctx.files) == 0
	return result, nil
}

// runHandler calls a handler and turns a panic into an error, so a bad input
// gives a refusal the caller can print instead of a crash.
func runHandler(handler Handler, ctx *Context, intent Intent) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error in %s handler: %v", intent.Kind(), r)
		}
	}()
	return handler(ctx, intent)
}
