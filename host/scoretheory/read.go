package scoretheory

import (
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/internal/styles"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/smf"
)

// MaxBars is the most bars one reading covers; the MIDI export refuses more.
const MaxBars = 256

// Options are what the reader asks for. The flags whose effect lands with
// other readers (Style, Timelines, Roles, SceneKeys, FixPlan, FailOn) are
// checked and carried in the document; the reading itself uses Profile, Bass,
// From and Bars.
type Options struct {
	Profile   string
	Style     string
	Timelines []TimelineDecl
	Roles     map[string]string
	SceneKeys map[string]KeySpec
	Bass      string
	From      int // one-based first bar; 0 means 1
	Bars      int // bars to read; 0 means through the song's end
	FixPlan   bool
	FailOn    string // "", "warn" or "info"
}

// OptionError is a refusal of an option, with the code the command reports.
type OptionError struct {
	Code    string
	Message string
}

func (e *OptionError) Error() string { return e.Message }

func optionError(code, format string, args ...any) *OptionError {
	return &OptionError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// drumLaneList is the lanes a timeline can be declared on.
func drumLaneList() string { return strings.Join(drum.Names[:], " ") }

// ValidateOptions checks every option that needs no score: the profile, the
// timeline ids, the role names, the scene keys, the bar numbers and the
// fail-on level. It returns an *OptionError.
func ValidateOptions(o Options) error {
	switch o.Profile {
	case "", ProfileLoop, ProfileVoices, ProfileModal, ProfileNone:
	default:
		return optionError("unknown_profile", "profile %s is not one of loop, voices, modal, none", o.Profile)
	}
	if o.From < 0 {
		return optionError("usage", "--from is a bar number from 1")
	}
	if o.Bars < 0 {
		return optionError("usage", "--bars must not be negative")
	}
	switch o.FailOn {
	case "", SeverityWarn, SeverityInfo:
	default:
		return optionError("usage", "--fail-on must be warn or info")
	}
	seen := map[[2]string]bool{}
	for _, d := range o.Timelines {
		if _, ok := musicmath.TimelineByID(d.Timeline); !ok {
			return optionError("unknown_timeline", "no timeline is named %s; cicada theory --timelines lists them", d.Timeline)
		}
		if laneIndex(d.Lane) < 0 {
			return optionError("usage", "lane %s is not a drum lane; the lanes are %s", d.Lane, drumLaneList())
		}
		key := [2]string{d.Track, d.Lane}
		if seen[key] {
			return optionError("usage", "--timeline is given twice for %s/%s", d.Track, d.Lane)
		}
		seen[key] = true
	}
	for _, pattern := range sortedKeys(o.Roles) {
		if !contains(PatternRoles, o.Roles[pattern]) {
			return optionError("usage", "role %s is not one of %s", o.Roles[pattern], strings.Join(PatternRoles, ", "))
		}
	}
	for _, scene := range sortedKeys(o.SceneKeys) {
		if _, ok := o.SceneKeys[scene].PCs(); !ok {
			return optionError("bad_key", "--scene-key needs <scene>=<root>-<scale>, such as bridge=c-major")
		}
	}
	return nil
}

func laneIndex(name string) int {
	for i := range drum.Names {
		if drum.Names[i] == name {
			return i
		}
	}
	return -1
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// readCtx is the reading's own state, shared by the functions that fill the
// document.
type readCtx struct {
	score *notation.Score
	p     *project.Project
	cfg   project.NoteSchedule
	opts  Options
	mm    seq.MeterMap
	grid  musicmath.Grid
	// beats and unit are the meter's numerator and denominator (4 and 4 for a
	// score that writes no meter).
	beats, unit int

	// first and last are the zero-based bars read: [first, last).
	first, last int
	totalBars   int
	cut         bool // the song had more than MaxBars bars, and the reading stopped there

	spans        [][]span
	patternIndex map[string]int // project pattern id to index
	sourceIndex  map[string]int // notation pattern name to index
	trackIndex   map[string]int
	roles        []string // per track
	barScene     []string // per bar, to last

	key      KeySpec
	keySet   musicmath.PCSet
	sceneKey map[string]musicmath.PCSet

	drums *drumReading // the reason of every written drum hit

	cardRows []styles.CardRow // the rows of the style card's theory block

	// reasonLines counts the reasons of the pitched events of each pattern on
	// each track, for the text report.
	reasonLines []*reasonLine
}

// keyAt is the note set of the key in force at a tick: the scene's own key
// when --scene-key names one for the scene that plays then, else the song's.
func (c *readCtx) keyAt(tick int64) musicmath.PCSet {
	bar, _ := c.mm.BarAt(tick)
	if bar >= 0 && int(bar) < len(c.barScene) {
		if set, ok := c.sceneKey[c.barScene[bar]]; ok {
			return set
		}
	}
	return c.keySet
}

// Read reads a score. It compiles the score to a project and reads that.
func Read(score *notation.Score, o Options) (*Report, error) {
	if err := ValidateOptions(o); err != nil {
		return nil, err
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		for _, d := range diagnostics {
			if d.Severity == "error" {
				return nil, fmt.Errorf("%s", d.Message)
			}
		}
		return nil, fmt.Errorf("the score does not compile")
	}
	return ReadProject(score, p, o)
}

// ReadProject reads a score that is already compiled to p.
func ReadProject(score *notation.Score, p *project.Project, o Options) (*Report, error) {
	if err := ValidateOptions(o); err != nil {
		return nil, err
	}
	if score == nil || p == nil {
		return nil, fmt.Errorf("there is no score to read")
	}
	var card *styles.CardTheory
	if o.Style != "" {
		style, ok := styles.Style(o.Style)
		if !ok {
			return nil, optionError("unknown_style", "no style card is named %s", o.Style)
		}
		if card = style.Theory; card != nil && o.Profile == "" {
			o.Profile = card.Profile
		}
	}
	if o.Profile == "" {
		o.Profile = ProfileLoop
	}
	if o.From == 0 {
		o.From = 1
	}
	c := &readCtx{score: score, p: p, opts: o, mm: p.MeterMap(), patternIndex: map[string]int{}, sourceIndex: map[string]int{}, trackIndex: map[string]int{}}
	for i := range p.Patterns {
		c.patternIndex[p.Patterns[i].ID] = i
	}
	for i := range score.Patterns {
		c.sourceIndex[score.Patterns[i].Name] = i
	}
	for i := range p.Tracks {
		c.trackIndex[p.Tracks[i].ID] = i
	}
	cfg, err := project.CompileNoteSchedule(p)
	if err != nil {
		return nil, err
	}
	c.cfg = cfg
	if err := c.checkNames(); err != nil {
		return nil, err
	}
	c.totalBars = totalBars(p, &cfg)
	if c.totalBars < 1 {
		return nil, fmt.Errorf("the song has no bars to read")
	}
	c.first = o.From - 1
	if c.first >= c.totalBars {
		return nil, optionError("usage", "--from %d is past the song's %d bars", o.From, c.totalBars)
	}
	c.last = c.totalBars
	if o.Bars > 0 {
		c.last = min(c.totalBars, c.first+o.Bars)
	}
	if c.last > MaxBars {
		c.last, c.cut = MaxBars, true
	}
	if c.first >= c.last {
		return nil, optionError("usage", "--from %d is past the %d bars a reading covers", o.From, MaxBars)
	}
	if err := c.setupMeter(); err != nil {
		return nil, err
	}
	if err := c.setupKey(); err != nil {
		return nil, err
	}
	file, err := smf.FromProject(p, c.last)
	if err != nil {
		return nil, err
	}
	c.spans = buildSpans(p, &cfg, c.last)
	c.barScene = c.barScenes()
	c.applyCard(card)

	events, unnamed := c.unroll(exportedNotes(p, file))
	kept := events[:0]
	for _, e := range events {
		if e.Bar-1 >= c.first {
			kept = append(kept, e)
		}
	}
	events = kept
	// The unnamed count covers the bars read only.
	unnamed = map[int]int{}
	for _, e := range events {
		if !e.Explained() {
			unnamed[e.Track] += e.Notes
		}
	}

	r := &Report{Schema: Schema, OK: true, Profile: o.Profile, Events: events, ctx: c}
	r.Options = c.optionsEcho()
	r.Declared = c.declared()
	r.Score = c.scoreInfo()
	r.Meter = c.meterInfo()
	r.Key = c.keyInfo()
	r.Tracks = c.trackInfos(events)
	c.roles = make([]string, len(r.Tracks))
	for i := range r.Tracks {
		c.roles[i] = r.Tracks[i].Role
	}
	r.initLists()
	r.Limits = append(r.Limits, c.unrollLimits(events, unnamed)...)
	r.build()
	return r, nil
}

// checkNames refuses the options that name something the score lacks.
func (c *readCtx) checkNames() error {
	o := c.opts
	for _, d := range o.Timelines {
		i, ok := c.trackIndex[d.Track]
		if !ok {
			return optionError("unknown_track", "%s names no track in this score", d.Track)
		}
		if !c.isDrumTrack(i) {
			return optionError("usage", "track %s is not a drum track", d.Track)
		}
	}
	if o.Bass != "" {
		i, ok := c.trackIndex[o.Bass]
		if !ok {
			return optionError("unknown_track", "%s names no track in this score", o.Bass)
		}
		if c.isDrumTrack(i) {
			return optionError("usage", "track %s is a drum track and cannot be the bass", o.Bass)
		}
	}
	for _, pattern := range sortedKeys(o.Roles) {
		if _, ok := c.patternIndex[pattern]; !ok {
			return optionError("unknown_pattern", "%s names no pattern in this score", pattern)
		}
	}
	sceneIDs := map[string]bool{}
	for _, s := range c.p.Scenes {
		sceneIDs[s.ID] = true
	}
	for _, scene := range sortedKeys(o.SceneKeys) {
		if !sceneIDs[scene] {
			return optionError("unknown_scene", "%s names no scene in this score", scene)
		}
	}
	return nil
}

// isDrumTrack reports whether track i plays drums, by the kind of voice its
// instrument makes (kits that bind lanes to pitched instruments still count).
func (c *readCtx) isDrumTrack(i int) bool {
	return c.cfg.TrackKinds[i] == engine.VoiceDrums
}

func (c *readCtx) setupMeter() error {
	// A score with no meter is 4/4. The bar and beat lengths come from the
	// project's meter map, never from a number here.
	c.beats, c.unit = 4, 4
	var groups []int
	if m := c.p.Meter; m != nil {
		c.beats, c.unit = m.Numerator, m.Denominator
		groups = append(groups, m.Groups...)
	}
	if len(groups) == 0 {
		groups = musicmath.DefaultGroups(c.beats, c.unit)
	}
	c.grid = musicmath.Grid{BarTicks: c.mm.BarTicks(0), BeatTicks: c.mm.BeatTicks(0), Groups: groups}
	return nil
}

func (c *readCtx) setupKey() error {
	c.key = KeySpec{Root: int(c.p.Key.Root), Scale: c.p.Key.Scale}
	set, ok := c.key.PCs()
	if !ok {
		return fmt.Errorf("the key scale %q is not one the reading knows", c.p.Key.Scale)
	}
	c.keySet = set
	c.sceneKey = map[string]musicmath.PCSet{}
	for _, scene := range sortedKeys(c.opts.SceneKeys) {
		c.sceneKey[scene], _ = c.opts.SceneKeys[scene].PCs()
	}
	return nil
}

// barScenes names the scene that plays in each bar read, from the song.
func (c *readCtx) barScenes() []string {
	out := make([]string, 0, c.last)
	if c.p.Arrange != nil {
		return append(out, make([]string, c.last)...)
	}
	for entryIndex, entry := range c.cfg.Song {
		name := sceneNameOf(c.p, entryIndex, int(entry.Scene))
		for i := 0; i < int(entry.Bars) && len(out) < c.last; i++ {
			out = append(out, name)
		}
	}
	return out
}

func (c *readCtx) optionsEcho() OptionsEcho {
	o := c.opts
	e := OptionsEcho{Profile: o.Profile, Style: o.Style, Timelines: []string{}, Roles: []string{}, SceneKeys: []string{}, Bass: o.Bass, From: o.From, Bars: o.Bars, FixPlan: o.FixPlan, FailOn: o.FailOn}
	for _, d := range o.Timelines {
		if d.From == FromStyle {
			continue // the card's, not a flag that was given
		}
		e.Timelines = append(e.Timelines, d.Track+"/"+d.Lane+"="+d.Timeline)
	}
	for _, pattern := range sortedKeys(o.Roles) {
		e.Roles = append(e.Roles, pattern+"="+o.Roles[pattern])
	}
	for _, scene := range sortedKeys(o.SceneKeys) {
		e.SceneKeys = append(e.SceneKeys, scene+"="+o.SceneKeys[scene].String())
	}
	return e
}

func (c *readCtx) declared() Declared {
	o := c.opts
	d := Declared{Style: o.Style, Timelines: []TimelineDecl{}, Roles: []RoleDecl{}, SceneKeys: []SceneKeyDecl{}, Bass: o.Bass}
	for _, t := range o.Timelines {
		if t.From == "" {
			t.From = FromFlag
		}
		d.Timelines = append(d.Timelines, t)
	}
	for _, pattern := range sortedKeys(o.Roles) {
		d.Roles = append(d.Roles, RoleDecl{Pattern: pattern, Role: o.Roles[pattern], From: FromFlag})
	}
	for _, scene := range sortedKeys(o.SceneKeys) {
		k := o.SceneKeys[scene]
		d.SceneKeys = append(d.SceneKeys, SceneKeyDecl{Scene: scene, Root: RootName(k.Root), Scale: k.Scale, From: FromFlag})
	}
	return d
}

func (c *readCtx) scoreInfo() ScoreInfo {
	meter := fmt.Sprintf("%d/%d", c.beats, c.unit)
	return ScoreInfo{
		FromBar: c.first + 1, BarsRead: c.last - c.first, TempoMilli: c.p.TempoMilli,
		Meter: meter, Key: strings.ToLower(c.score.KeyRoot) + " " + c.p.Key.Scale,
	}
}

func (c *readCtx) meterInfo() MeterInfo {
	levels := c.grid.Levels(seq.TicksPerStep)
	if levels == nil {
		levels = [][]int64{}
	}
	groups := append([]int{}, c.grid.Groups...)
	return MeterInfo{
		Beats: c.beats, Unit: c.unit, Groups: groups,
		BarTicks: c.grid.BarTicks, BeatTicks: c.grid.BeatTicks, TactusTicks: c.grid.TactusTicks(c.unit), Levels: levels,
	}
}

func (c *readCtx) keyInfo() KeyInfo {
	pcs := c.keySet.Members()
	return KeyInfo{Root: RootName(c.key.Root), Scale: c.key.Scale, PCs: pcs}
}

// trackInfos counts each track's events, finds its register, and gives it a
// role.
func (c *readCtx) trackInfos(events []Event) []TrackInfo {
	infos := make([]TrackInfo, len(c.p.Tracks))
	pitches := make([][]int, len(c.p.Tracks))
	chords := make([]int, len(c.p.Tracks))
	for _, e := range events {
		infos[e.Track].Events++
		if e.Chord {
			chords[e.Track]++
		}
		if !e.Drum {
			pitches[e.Track] = append(pitches[e.Track], e.Pitches...)
		}
	}
	medians := make([]int, len(infos))
	for i := range infos {
		track := c.p.Tracks[i]
		infos[i].ID, infos[i].Voice = track.ID, track.Kind
		switch {
		case c.cfg.TrackKinds[i] == engine.VoiceAudio:
			infos[i].Role = TrackAudio
		case c.cfg.TrackKinds[i] == engine.VoiceDrums:
			infos[i].Role = TrackDrums
		case strings.Contains(track.Kind, "transitions."):
			infos[i].Role = TrackFX
		}
		if list := pitches[i]; len(list) > 0 {
			sort.Ints(list)
			infos[i].Lowest, infos[i].Median, infos[i].Highest = list[0], list[(len(list)-1)/2], list[len(list)-1]
			infos[i].LowestName, infos[i].MedianName, infos[i].HighestName = NoteName(infos[i].Lowest), NoteName(infos[i].Median), NoteName(infos[i].Highest)
			medians[i] = infos[i].Median
		}
		if infos[i].Role == "" && infos[i].Events > 0 && 2*chords[i] >= infos[i].Events {
			infos[i].Role = TrackChords
		}
	}
	bass := -1
	if c.opts.Bass != "" {
		bass = c.trackIndex[c.opts.Bass]
	} else {
		for i := range infos {
			if infos[i].Role != "" || infos[i].Events == 0 {
				continue
			}
			if bass < 0 || medians[i] < medians[bass] {
				bass = i
			}
		}
		if bass >= 0 && medians[bass] >= bassMedianMax {
			bass = -1
		}
	}
	if bass >= 0 {
		infos[bass].Role = TrackBass
	}
	for i := range infos {
		if infos[i].Role == "" {
			infos[i].Role = TrackLine
		}
	}
	return infos
}
