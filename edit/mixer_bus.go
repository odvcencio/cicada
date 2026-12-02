package edit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

var busOutTargets = valueList("bus-out", "master", "music")

// AddBus declares a user group bus (`bus <name> { ... }`) in the entry score.
// A score holds at most 8 user group buses. Reserved names (`music`, `sfx`,
// `master`) are refused with `reserved_name`, existing buses with
// `already_exists`, and names taken by tracks, effects, or library aliases
// with `name_taken`. `Out` defaults to `"master"` and accepts `"master"` or
// `"music"`. An edition-1 score needs `ConfirmUpgrade`, since adding a group
// bus upgrades it to edition 2.
//
// Example: {"kind":"addbus","name":"submix"}
// Example: {"kind":"addbus","name":"submix","out":"music","level":"-3dB"}
type AddBus struct {
	Name           string          `json:"name" cicada:"required"`         // the new group bus's name
	Out            string          `json:"out,omitempty" values:"bus-out"` // where the bus routes: master or music (default: master)
	Level          json.RawMessage `json:"level,omitempty"`                // optional initial bus level (-60 to +6 dB, or off)
	ConfirmUpgrade bool            `json:"confirmupgrade,omitempty"`       // edition-1 scores need confirmation for mixer writes, which upgrade them to edition 2
}

func (AddBus) Kind() string { return "addbus" }

// RemoveBus removes a user-declared group bus (`bus <name> { ... }`). Give
// either `bus` or `entity` (`bus:<name>`). Reserved built-in buses (`music`,
// `sfx`, `master`) are refused with `reserved_name`. Refused with `still_used`
// and `uses` while any track's `out`, scene setting, automation lane,
// modulation route, MIDI mapping, live macro, or effect reference still points
// to the bus. A bus declared in another source file is refused with
// `declared_in_other_file`.
//
// Example: {"kind":"removebus","bus":"submix"}
// Example: {"kind":"removebus","entity":"bus:submix"}
type RemoveBus struct {
	Bus    string   `json:"bus,omitempty"`    // the group bus's name
	Entity EntityID `json:"entity,omitempty"` // or the bus as bus:<name>
}

func (RemoveBus) Kind() string { return "removebus" }

func init() {
	Register("addbus", func() Intent { return &AddBus{} })
	Handle("addbus", addBus)
	Register("removebus", func() Intent { return &RemoveBus{} })
	Handle("removebus", removeBus)
	ruleKind("removebus", fieldRules{oneOf: []FieldGroup{{Fields: []string{"bus", "entity"}}}})
}

func addBus(ctx *Context, intent Intent) error {
	in := intent.(*AddBus)
	if ctx.Options.MixerGuard != nil {
		if err := ctx.Options.MixerGuard(); err != nil {
			return err
		}
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return refuse("score_invalid", "", "score must validate before adding a bus")
	}
	if !ValidMixerIdentifier(in.Name) {
		return refuse("invalid_name", "name", "invalid bus name %q: use lowercase letters, digits, _ and -, at most 64 bytes", in.Name)
	}
	if in.Name == "music" || in.Name == "sfx" || in.Name == "master" {
		return refuse("reserved_name", "name", "%s is a reserved mixer bus name", in.Name)
	}
	for _, bus := range score.Buses {
		if bus.Name == in.Name {
			return refuse("already_exists", "name", "bus %s already exists", in.Name)
		}
	}
	if namespace, ok := score.LibraryAliases[in.Name]; ok {
		return refuse("name_taken", "name", "%s is the name of the imported library %s", in.Name, namespace)
	}
	if mixerNameTaken(score, in.Name) {
		return refuse("name_taken", "name", "%s already names an effect, a track or a bus", in.Name)
	}
	groupBuses := 0
	for _, bus := range score.Buses {
		if bus.Name != "music" && bus.Name != "sfx" {
			groupBuses++
		}
	}
	if groupBuses >= engine.MaxGroupBuses {
		return refuse("bus_limit", "name", "a project has at most %d group buses", engine.MaxGroupBuses)
	}
	out := in.Out
	if out == "" {
		out = "master"
	}
	validOut := containsMixerString(busOutTargets, out)
	if !validOut && out != in.Name {
		for _, bus := range score.Buses {
			if bus.Name != "music" && bus.Name != "sfx" && bus.Name == out {
				validOut = true
				break
			}
		}
	}
	if !validOut {
		return refuse("invalid_value", "out", "bus out must be master, music, or another group bus, not %q", in.Out)
	}
	levelLiteral := ""
	if len(in.Level) > 0 && !bytes.Equal(bytes.TrimSpace(in.Level), []byte("null")) {
		literal, isOff, levelErr := mixerLevelLiteral(in.Level, mixerDisplayStep("bus_decl", "level", .01))
		if levelErr != nil {
			var reason *ReasonError
			if errors.As(levelErr, &reason) {
				copyErr := *reason
				copyErr.Field = "level"
				return &copyErr
			}
			return refuse("invalid_value", "level", "%s", levelErr.Error())
		}
		if isOff {
			levelLiteral = "off"
		} else {
			levelLiteral = literal
		}
	}
	working, err := upgradeMixerEdition(ctx, score, in.ConfirmUpgrade)
	if err != nil {
		return err
	}
	newline := Newline(working)
	var body []string
	if levelLiteral != "" {
		body = append(body, "level = "+levelLiteral)
	}
	body = append(body, "out = "+out)
	declaration := "bus " + in.Name + " {" + newline + "  " + strings.Join(body, newline+"  ") + newline + "}"
	updated, err := insertAfterLast(working, []string{"bus_decl"}, []string{"master_decl", "track_decl", "phrase_decl", "acid_pattern", "note_pattern", "drum_pattern", "performance_pattern", "scene_decl", "song_decl", "arrange_decl"}, declaration)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(fmt.Sprintf("Mix: bus %s added (out = %s)", in.Name, out))
	return nil
}

func removeBus(ctx *Context, intent Intent) error {
	in := intent.(*RemoveBus)
	if ctx.Options.MixerGuard != nil {
		if err := ctx.Options.MixerGuard(); err != nil {
			return err
		}
	}
	target, field, err := resolveBusTarget(in)
	if err != nil {
		return err
	}
	if target == "music" || target == "sfx" || target == "master" {
		return refuse("reserved_name", field, "built-in bus %s cannot be removed", target)
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return refuse("score_invalid", "", "score must validate before removing a bus")
	}
	var found *notation.Bus
	for i := range score.Buses {
		if score.Buses[i].Name == target {
			found = &score.Buses[i]
			break
		}
	}
	if found == nil {
		return refuse("unknown_bus", field, "unknown bus %q", target)
	}
	if file := found.Position.File; file != "" && file != ctx.Options.Path {
		return &ReasonError{Reason: "declared_in_other_file", Field: field, File: file, Message: fmt.Sprintf("bus %s is declared in %s, another file of the project; this edit changes only %s", target, file, entryName(ctx.Options.Path))}
	}
	if uses := busUses(score, found); len(uses) > 0 {
		return &ReasonError{Reason: "still_used", Field: field, Uses: uses, Message: fmt.Sprintf("bus %s is still used by %s; remove those first", target, strings.Join(uses, ", "))}
	}
	updated, err := withoutDeclaration(ctx.Source, []string{"bus_decl"}, target)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel("Mix: bus " + target + " removed")
	return nil
}

func resolveBusTarget(in *RemoveBus) (target, field string, err error) {
	if in.Entity != "" {
		if _, parseErr := ParseEntityID(string(in.Entity)); parseErr != nil || in.Entity.Kind() != KindBus {
			return "", "", refuse("unknown_bus", "entity", "bus entity must be bus:<name>, not %q", in.Entity)
		}
		target = in.Entity.Name()
		if in.Bus != "" && in.Bus != target {
			return "", "", refuse("invalid_value", "bus", "bus %q does not match entity %q", in.Bus, in.Entity)
		}
		return target, "entity", nil
	}
	if in.Bus == "" {
		return "", "", refuse("unknown_bus", "bus", "bus or entity is required")
	}
	return in.Bus, "bus", nil
}

func busUses(score *notation.Score, bus *notation.Bus) []string {
	target := bus.Name
	prefix := target + "."
	var uses []string
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if (param.Name == "out" || param.Name == "bus") && param.Value == target {
				uses = append(uses, fmt.Sprintf("track %s %s (line %d)", track.Name, param.Name, param.Position.Line))
			}
		}
	}
	for _, otherBus := range score.Buses {
		if otherBus.Name == target || otherBus.Name == "music" || otherBus.Name == "sfx" {
			continue
		}
		for _, param := range otherBus.Params {
			if (param.Name == "out" || param.Name == "bus") && param.Value == target {
				uses = append(uses, fmt.Sprintf("bus %s %s (line %d)", otherBus.Name, param.Name, param.Position.Line))
			}
		}
	}
	for _, scene := range score.Scenes {
		for _, setting := range scene.Settings {
			if strings.HasPrefix(setting.Path, prefix) {
				uses = append(uses, fmt.Sprintf("scene %s setting %s (line %d)", scene.Name, setting.Path, setting.Position.Line))
			}
		}
	}
	for _, lane := range score.Automation {
		if strings.HasPrefix(lane.Path, prefix) {
			uses = append(uses, fmt.Sprintf("automation %s (line %d)", lane.Path, lane.Position.Line))
		}
	}
	for _, route := range score.Routes {
		if strings.HasPrefix(route.Target, prefix) {
			uses = append(uses, fmt.Sprintf("modulation route %s -> %s (line %d)", route.Source, route.Target, route.Position.Line))
		}
	}
	if score.MIDI != nil {
		for _, mapping := range score.MIDI.Mappings {
			if strings.HasPrefix(mapping.Target, prefix) {
				uses = append(uses, fmt.Sprintf("MIDI mapping %s (line %d)", mapping.Target, mapping.Position.Line))
			}
		}
	}
	if score.Live != nil {
		for _, macro := range score.Live.Macros {
			if strings.HasPrefix(macro.Target, prefix) {
				uses = append(uses, fmt.Sprintf("live macro %s (line %d)", macro.Name, macro.Position.Line))
			}
		}
	}
	for _, effect := range score.Effects {
		for _, param := range effect.Params {
			if param.Name == "sidechain" && strings.Trim(param.Value, `"`) == target {
				uses = append(uses, fmt.Sprintf("effect %s sidechain (line %d)", effect.Name, param.Position.Line))
			}
		}
	}
	for _, param := range bus.Params {
		if param.Name != "insert" {
			continue
		}
		for _, name := range insertChain(param.Value) {
			effect := FindNotationEffect(score, name)
			if effect == nil || !effectNeedsInsert[effect.Kind] {
				continue
			}
			if !effectInsertedElsewhere(score, name, target) {
				uses = append(uses, fmt.Sprintf("effect %s insert (line %d)", name, param.Position.Line))
			}
		}
	}
	return uses
}

func effectInsertedElsewhere(score *notation.Score, effectName, excludeBus string) bool {
	if onMaster(score, effectName) {
		return true
	}
	for _, track := range score.Tracks {
		if containsString(insertChain(paramValue(track.Params, "insert")), effectName) {
			return true
		}
	}
	for _, bus := range score.Buses {
		if bus.Name == excludeBus {
			continue
		}
		if containsString(insertChain(paramValue(bus.Params, "insert")), effectName) {
			return true
		}
	}
	return false
}
