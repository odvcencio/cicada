package edit

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// MoveClip moves a placement to a new start tick. Only the authored `at`
// literal changes. A beat is 960 ticks and a 4/4 bar 3840.
//
// Example: {"kind":"moveclip","entity":"placement:verse","attick":15360}
type MoveClip struct {
	Entity EntityID `json:"entity" cicada:"required"`              // the placement, as placement:<name>
	AtTick int64    `json:"attick" unit:"ticks" cicada:"required"` // the new start, from the start of the arrangement
}

func (MoveClip) Kind() string { return "moveclip" }

// ResizeClip sets a placement length. The right edge moves; `at` is untouched.
//
// Example: {"kind":"resizeclip","entity":"placement:verse","lengthticks":11520}
type ResizeClip struct {
	Entity      EntityID `json:"entity" cicada:"required"`                   // the placement, as placement:<name>
	LengthTicks int64    `json:"lengthticks" unit:"ticks" cicada:"required"` // the new length
}

func (ResizeClip) Kind() string { return "resizeclip" }

// SplitClip cuts a placement in two. A pattern placement is cut at a
// pattern-length boundary, and the cut is refused when it changes the render.
// On an audio placement, the right half keeps the gain and starts where the
// left half ends. At equal asset and render rates the cut is exact. At other
// rates it is continuous to within one source frame. Choose a tick at or after the
// fade-in ends and at or before the fade-out starts. Cuts inside either fade
// or at or past the audio end are refused. Set linked to cut one aligned
// placement of every clip in the saved warp group. Each needs the same
// start and offset. An ambiguous or missing match refuses the whole edit.
//
// Example: {"kind":"splitclip","entity":"placement:take","attick":1920,"linked":true}
// Example: {"kind":"splitclip","entity":"placement:intro","attick":3840}
type SplitClip struct {
	Entity EntityID `json:"entity" cicada:"required"`              // the placement, as placement:<name>
	AtTick int64    `json:"attick" unit:"ticks" cicada:"required"` // where to cut, from the start of the arrangement
	Linked bool     `json:"linked,omitempty"`                      // also cut aligned placements in this saved warp group
}

func (SplitClip) Kind() string { return "splitclip" }

// DuplicateClip places a copy of a placement directly after the original.
//
// Example: {"kind":"duplicateclip","entity":"placement:verse"}
type DuplicateClip struct {
	Entity EntityID `json:"entity" cicada:"required"` // the placement, as placement:<name>
}

func (DuplicateClip) Kind() string { return "duplicateclip" }

// DeleteClip removes a placement and the comment lines attached above it.
//
// Example: {"kind":"deleteclip","entity":"placement:intro"}
type DeleteClip struct {
	Entity EntityID `json:"entity" cicada:"required"` // the placement, as placement:<name>
}

func (DeleteClip) Kind() string { return "deleteclip" }

func init() {
	Register("moveclip", func() Intent { return &MoveClip{} })
	Register("resizeclip", func() Intent { return &ResizeClip{} })
	Register("splitclip", func() Intent { return &SplitClip{} })
	Register("duplicateclip", func() Intent { return &DuplicateClip{} })
	Register("deleteclip", func() Intent { return &DeleteClip{} })
	for _, kind := range []string{"moveclip", "resizeclip", "splitclip", "duplicateclip", "deleteclip"} {
		Handle(kind, editClipPlacement)
	}
}

// resolvePlacement resolves a placement entity against the working source.
func resolvePlacement(ctx *Context, id EntityID) (Placement, error) {
	if _, err := ParseEntityID(string(id)); err != nil {
		return Placement{}, entityError(err)
	}
	if id.Kind() != KindPlacement {
		return Placement{}, entityError(fmt.Errorf("clip edits need a placement entity, got %q", id))
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		// A score that does not compile can still name its placements. Editors
		// repair such scores (an off-grid start), so read them from the syntax.
		if score, _, parseErr := ctx.ParseProject(); parseErr == nil && score != nil && score.Arrange != nil {
			for _, p := range score.Arrange.Placements {
				if p.Name == id.Name() {
					return Placement{ID: p.Name, Track: p.Track, Content: p.Content, AtTick: p.AtTick, LengthTicks: p.LengthTicks}, nil
				}
			}
		}
		return Placement{}, err
	}
	entity, err := Resolve(plan, id)
	if err != nil {
		return Placement{}, err
	}
	return plan.Placements[entity.Index], nil
}

func editClipPlacement(ctx *Context, intent Intent) error {
	source, file, err := arrangementFile(ctx)
	if err != nil {
		return err
	}
	var updated []byte
	var label string
	switch in := intent.(type) {
	case *MoveClip:
		var placement Placement
		if placement, err = resolvePlacement(ctx, in.Entity); err != nil {
			return err
		}
		position := FormatPosition(ctx.MeterMap(), in.AtTick)
		if updated, err = notation.SetPlacementField(ctx.MeterMap(), source, placement.ID, "at", position); err != nil {
			return err
		}
		label = fmt.Sprintf("Clip %s moved to %s", placement.ID, position)
	case *ResizeClip:
		var placement Placement
		if placement, err = resolvePlacement(ctx, in.Entity); err != nil {
			return err
		}
		length := FormatLength(ctx.MeterMap(), placement.AtTick, in.LengthTicks)
		if updated, err = notation.SetPlacementField(ctx.MeterMap(), source, placement.ID, "length", length); err != nil {
			return err
		}
		label = fmt.Sprintf("Clip %s resized to %s", placement.ID, length)
	case *SplitClip:
		updated, label, err = splitClip(ctx, in, source, file)
	case *DuplicateClip:
		updated, label, err = duplicateClip(ctx, in, source, file)
	case *DeleteClip:
		updated, label, err = deleteClip(ctx, in, source, file)
	}
	if err != nil {
		return err
	}
	ctx.Source = stageProjectSource(ctx, file, source, updated)
	ctx.SetLabel(label)
	return nil
}

// placementDecl finds the place_decl node for name in the arrange block.
func placementDecl(source []byte, name string) (decl, arrange *gts.Node, walker *walk.Walker, err error) {
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, nil, nil, err
	}
	for i := 0; i < root.NamedChildCount(); i++ {
		a := root.NamedChild(i)
		if walker.Type(a) != "arrange_decl" {
			continue
		}
		for j := 0; j < a.NamedChildCount(); j++ {
			p := a.NamedChild(j)
			if walker.Type(p) == "place_decl" && walker.Text(walker.Field(p, "name")) == name {
				return p, a, walker, nil
			}
		}
	}
	return nil, nil, nil, fmt.Errorf("placement %q is not in the arrange block", name)
}

// placementCopy returns the declaration text of decl with a new name and time
// literals, keeping the original layout.
func placementCopy(source []byte, decl *gts.Node, walker *walk.Walker, name, at, length string) (string, error) {
	start := int(decl.StartByte())
	var spans []Span
	spans = append(spans, Span{int(walker.Field(decl, "name").StartByte()) - start, int(walker.Field(decl, "name").EndByte()) - start, name, ""})
	found := map[string]bool{}
	for k := 0; k < decl.NamedChildCount(); k++ {
		param := decl.NamedChild(k)
		if walker.Type(param) != "param_decl" {
			continue
		}
		field := walker.Text(walker.Field(param, "name"))
		value := walker.Field(param, "value")
		switch field {
		case "at":
			spans = append(spans, Span{int(value.StartByte()) - start, int(value.EndByte()) - start, at, ""})
			found[field] = true
		case "length":
			spans = append(spans, Span{int(value.StartByte()) - start, int(value.EndByte()) - start, length, ""})
			found[field] = true
		}
	}
	if !found["at"] || !found["length"] {
		return "", fmt.Errorf("placement needs at and length fields")
	}
	text, err := PatchSpans(source[start:decl.EndByte()], "", spans)
	return string(text), err
}

// maxPlacementName is the longest arrangement identifier validation accepts.
const maxPlacementName = 64

// boundedName returns base-2, base-3, ... that taken rejects nothing of and
// that fits maxPlacementName: it reserves room for the suffix and truncates the
// base (on a rune boundary), so the result stays readable and deterministic.
func boundedName(base string, taken func(string) bool) string {
	name, _ := boundedNameFrom(base, 2, taken)
	return name
}

// Repeated splits of the same placement only add names. Resume after the
// previous choice instead of checking every lower suffix for each cut.
func boundedNameFrom(base string, first int, taken func(string) bool) (string, int) {
	for n := max(2, first); ; n++ {
		suffix := "-" + strconv.Itoa(n)
		room := maxPlacementName - len(suffix)
		trimmed := base
		for len(trimmed) > room {
			_, size := utf8.DecodeLastRuneInString(trimmed)
			trimmed = trimmed[:len(trimmed)-size]
		}
		if name := trimmed + suffix; !taken(name) {
			return name, n + 1
		}
	}
}

// freePlacementName returns a bounded name derived from base that no declaration uses.
func freePlacementName(plan *Plan, source []byte, base string) string {
	return boundedName(base, func(name string) bool {
		return plan.Names[name] || bytes.Contains(source, []byte(name))
	})
}

func lineIndent(source []byte, at int) string {
	start := bytes.LastIndexByte(source[:at], '\n') + 1
	end := start
	for end < at && (source[end] == ' ' || source[end] == '\t') {
		end++
	}
	return string(source[start:end])
}

// insertAfterPlacement inserts text as a new declaration after decl.
func insertAfterPlacement(source []byte, file string, decl *gts.Node, text string) ([]byte, error) {
	nl := Newline(source)
	indent := lineIndent(source, int(decl.StartByte()))
	at := int(decl.EndByte())
	return ReplaceSpan(source, file, Span{at, at, nl + indent + text, file})
}

func splitClip(ctx *Context, in *SplitClip, source []byte, file string) ([]byte, string, error) {
	placement, err := resolvePlacement(ctx, in.Entity)
	if err != nil {
		return nil, "", err
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return nil, "", err
	}
	var pattern *Pattern
	for i := range plan.Patterns {
		if plan.Patterns[i].ID == placement.Content {
			pattern = &plan.Patterns[i]
		}
	}
	if pattern == nil {
		if score, _, err := ctx.ParseProject(); err == nil && score != nil {
			for _, clip := range score.Clips {
				if clip.Name == placement.Content {
					return splitAudioPlacement(ctx, plan, placement, in, source, file)
				}
			}
		}
		return nil, "", &RefusalError{Intent: "SplitClip", Cause: "only step pattern and audio clip placements can be split"}
	}
	if in.Linked {
		return nil, "", refuse("invalid_value", "linked", "a linked split needs a placement of a phase-locked audio group")
	}
	if in.AtTick <= placement.AtTick || in.AtTick >= placement.AtTick+placement.LengthTicks {
		return nil, "", &RefusalError{Intent: "SplitClip", Cause: "split point is outside the placement"}
	}
	unit := pattern.LengthTicks()
	if unit <= 0 || (in.AtTick-placement.AtTick)%unit != 0 {
		return nil, "", &RefusalError{Intent: "SplitClip", Cause: fmt.Sprintf("split point is not on a pattern-length boundary (%s is %d ticks)", pattern.ID, unit)}
	}
	bar, _ := ctx.MeterMap().BarAt(in.AtTick)
	bar++
	// Whether a cut is audible depends on engine state that restarts at a
	// placement boundary (slides, chance passes, and whatever else the engine adds), so no feature list can decide it. Always ask the
	// render; the checks below only word the refusal.
	check, err := renderCheckFor(ctx)
	if err != nil {
		return nil, "", err
	}
	cut, err := splitSource(ctx.MeterMap(), source, file, plan, placement, in.AtTick)
	if err != nil {
		return nil, "", err
	}
	same, err := ctx.compareSourceRenders("SplitClip", check, file, source, cut)
	if err != nil {
		return nil, "", err
	}
	if !same {
		return nil, "", &RefusalError{Intent: "SplitClip", Cause: splitCause(plan, placement, pattern, bar)}
	}
	return cut, fmt.Sprintf("Clip %s split at %s", placement.ID, FormatPosition(ctx.MeterMap(), in.AtTick)), nil
}

// splitCause names why a split rendered differently when the pattern shows a
// known reason, and otherwise falls back to the general wording.
func splitCause(plan *Plan, placement Placement, pattern *Pattern, bar int64) string {
	steps := pattern.Data
	for _, lane := range pattern.Lanes {
		steps = append(append([]*Step(nil), steps...), lane...)
	}
	chance := false
	for _, step := range steps {
		chance = chance || step != nil && step.Probability > 0 && step.Probability < 100
	}
	slides := len(pattern.Data) > 0 && pattern.Data[len(pattern.Data)-1] != nil && pattern.Data[len(pattern.Data)-1].Slide
	switch {
	case slides:
		return fmt.Sprintf("splitting %s at bar %d cuts a slide", pattern.ID, bar)
	case chance:
		return fmt.Sprintf("splitting %s at bar %d restarts its chance steps", pattern.ID, bar)
	}
	return fmt.Sprintf("splitting %s at bar %d changes the render", pattern.ID, bar)
}

// batchCheck renders candidate sources against the batch's staged state.
type batchCheck struct {
	check RenderCheck
	files map[string][]byte
}

func (b batchCheck) Hash(source []byte) (string, error) {
	if staged, ok := b.check.(StagedRenderCheck); ok {
		return staged.HashWith(source, b.files)
	}
	return b.check.Hash(source)
}

// compareRenders reports whether before and after render the same. A check
// that snapshots the project renders both from one snapshot and returns its
// identity; other checks just hash both candidates.
func (c *Context) compareRenders(intent string, check RenderCheck, before, after []byte) (bool, error) {
	return c.compareWithRenderCheck(intent, c.Options.RenderCheck, check, before, after, c.fileOverrides())
}

func (c *Context) compareSourceRenders(intent string, check RenderCheck, file string, before, after []byte) (bool, error) {
	base := c.Options.RenderCheck
	if intent == "SplitClip" {
		scoped, ok := base.(SplitRenderCheck)
		if !ok {
			return false, &RefusalError{Intent: intent, Cause: ErrSplitRenderCheck.Error()}
		}
		base = scoped.ForSplit()
		if base == nil {
			return false, &RefusalError{Intent: intent, Cause: ErrSplitRenderCheck.Error()}
		}
		check = batchCheck{check: base, files: c.fileOverrides()}
	}
	if file == c.Options.Path {
		return c.compareWithRenderCheck(intent, base, check, before, after, c.fileOverrides())
	}
	provider, ok := base.(SourceRenderCheck)
	if !ok {
		return false, ErrNoRenderCheck
	}
	files := c.fileOverrides()
	files[c.Options.Path] = bytes.Clone(c.Source)
	scoped, err := provider.ForSource(file, files)
	if err != nil {
		return false, err
	}
	return c.compareWithRenderCheck(intent, scoped, scoped, before, after, nil)
}

func (c *Context) compareWithRenderCheck(intent string, base, check RenderCheck, before, after []byte, files map[string][]byte) (bool, error) {
	if snap, ok := base.(SnapshotRenderCheck); ok {
		same, identity, err := snap.Compare(before, after, files)
		if errors.Is(err, ErrProjectChanged) {
			return false, &RefusalError{Intent: intent, Cause: ErrProjectChanged.Error()}
		}
		if err != nil {
			return false, err
		}
		// The identity names the snapshot the renders used (the working source
		// at this point in the batch, the files staged so far, and what they
		// reference). Hosts compare the project against it before writing.
		c.identities = append(c.identities, identity)
		c.rechecks = append(c.rechecks, func() (string, bool) { return snap.PairIdentity(before, after, files) })
		return same, nil
	}
	a, err := check.Hash(before)
	if err != nil {
		return false, err
	}
	b, err := check.Hash(after)
	if err != nil {
		return false, err
	}
	return a == b, nil
}

// renderCheckFor returns the configured check bound to every file this batch
// has staged so far, so both renders see exactly what the batch would commit.
func renderCheckFor(ctx *Context) (RenderCheck, error) {
	if ctx.Options.RenderCheck == nil {
		return nil, ErrNoRenderCheck
	}
	ctx.rendered = true
	return batchCheck{check: ctx.Options.RenderCheck, files: ctx.fileOverrides()}, nil
}

func splitSource(meterMap seq.MeterMap, source []byte, file string, plan *Plan, placement Placement, atTick int64) ([]byte, error) {
	decl, _, walker, err := placementDecl(source, placement.ID)
	if err != nil {
		return nil, err
	}
	name := freePlacementName(plan, source, placement.ID)
	copyText, err := placementCopy(source, decl, walker, name, FormatPosition(meterMap, atTick), FormatLength(meterMap, atTick, placement.AtTick+placement.LengthTicks-atTick))
	if err != nil {
		return nil, err
	}
	// Shorten the original and add the second half in one pass over the
	// original offsets.
	var lengthSpan *Span
	for k := 0; k < decl.NamedChildCount(); k++ {
		param := decl.NamedChild(k)
		if walker.Type(param) == "param_decl" && walker.Text(walker.Field(param, "name")) == "length" {
			value := walker.Field(param, "value")
			lengthSpan = &Span{int(value.StartByte()), int(value.EndByte()), FormatLength(meterMap, placement.AtTick, atTick-placement.AtTick), file}
		}
	}
	if lengthSpan == nil {
		return nil, fmt.Errorf("placement %q has no length field", placement.ID)
	}
	nl := Newline(source)
	indent := lineIndent(source, int(decl.StartByte()))
	at := int(decl.EndByte())
	return PatchSpans(source, file, []Span{*lengthSpan, {at, at, nl + indent + copyText, file}})
}

// duplicateClip adds sound by design (a second copy plays after the first), so
// it needs no render check: the music is meant to change.
func duplicateClip(ctx *Context, in *DuplicateClip, source []byte, file string) ([]byte, string, error) {
	placement, err := resolvePlacement(ctx, in.Entity)
	if err != nil {
		return nil, "", err
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return nil, "", err
	}
	decl, _, walker, err := placementDecl(source, placement.ID)
	if err != nil {
		return nil, "", err
	}
	name := freePlacementName(plan, source, placement.ID)
	text, err := placementCopy(source, decl, walker, name, FormatPosition(ctx.MeterMap(), placement.AtTick+placement.LengthTicks), FormatLength(ctx.MeterMap(), placement.AtTick+placement.LengthTicks, placement.LengthTicks))
	if err != nil {
		return nil, "", err
	}
	updated, err := insertAfterPlacement(source, file, decl, text)
	return updated, fmt.Sprintf("Clip %s duplicated as %s", placement.ID, name), err
}

// deleteClip removes sound by design, so it needs no render check: the music is
// meant to change.
func deleteClip(ctx *Context, in *DeleteClip, source []byte, file string) ([]byte, string, error) {
	placement, err := resolvePlacement(ctx, in.Entity)
	if err != nil {
		return nil, "", err
	}
	decl, arrange, _, err := placementDecl(source, placement.ID)
	if err != nil {
		return nil, "", err
	}
	start, end := int(decl.StartByte()), int(decl.EndByte())
	lineStart := bytes.LastIndexByte(source[:start], '\n') + 1
	alone := len(bytes.TrimSpace(source[lineStart:start])) == 0
	lineEnd := end
	for lineEnd < len(source) && source[lineEnd] != '\n' {
		lineEnd++
	}
	if alone && len(bytes.TrimSpace(source[end:lineEnd])) == 0 {
		start = attachedCommentStart(source, start, int(arrange.StartByte()))
		end = lineEnd
		if end < len(source) {
			end++ // the newline that ended the declaration's line
		}
	}
	updated, err := ReplaceSpan(source, file, Span{start, end, "", file})
	return updated, fmt.Sprintf("Clip %s deleted", placement.ID), err
}
