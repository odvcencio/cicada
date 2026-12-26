package main

import (
	"m31labs.dev/cicada/host/studiolayout"
	"m31labs.dev/gosx/command"
)

// shellCommands is the one command table for the Studio shell. Every later
// milestone flips entries from Reserved to live instead of adding chords.
//
// A Reserved entry consumes its chord and shows as unavailable in the shortcuts
// dialog. The B toggle is a pair of commands that differ by their When guard,
// because a command's Value is fixed and the guard reads the signal.
func shellCommands() []command.Command {
	transport := func(action string, extra map[string]any) command.Action {
		value := map[string]any{"op": "transport", "action": action}
		for key, item := range extra {
			value[key] = item
		}
		return command.Action{Signal: "$command", Value: value}
	}
	cmds := []command.Command{
		{ID: "transport.toggle", Title: "Play or pause", Group: "Transport", Keys: []string{"Space"}, Action: transport("toggle", nil)},
		{ID: "transport.resume", Title: "Resume from marker", Group: "Transport", Keys: []string{"Shift+Space"}, Action: transport("resume", nil)},
		{ID: "transport.home", Title: "Return to start", Group: "Transport", Keys: []string{"Home"}, Action: transport("home", nil)},
		{ID: "transport.record", Title: "Record or finish take", Group: "Transport", Keys: []string{"F9", "Mod+Shift+R"}, Action: command.Action{Signal: "$record", Value: "toggle"}},
		{ID: "transport.loop", Title: "Toggle selected placement loop", Group: "Transport", Keys: []string{"Mod+L"}, When: map[string]any{"$view": "arrange", "$placementSelectionActive": true}, Action: transport("loop", nil)},

		// Alt+Shift+digit keeps Tab and Shift+Tab for focus traversal. It avoids
		// the browser tab-switch chords (Ctrl/Alt+digit) and screen-reader keys.
		{ID: "view.arrange", Title: "Show Arrange view", Group: "View", Keys: []string{"Alt+Shift+1"}, Action: command.Action{Signal: "$view", Value: "arrange"}},
		{ID: "view.session", Title: "Show Session view", Group: "View", Keys: []string{"Alt+Shift+2"}, Action: command.Action{Signal: "$view", Value: "session"}},
		{ID: "view.mixer", Title: "Show Mixer view", Group: "View", Keys: []string{"Alt+Shift+3"}, Action: command.Action{Signal: "$view", Value: "mixer"}},
		{ID: "dock.clip", Title: "Show Clip tab", Group: "View", Keys: []string{"Alt+Shift+4"}, Action: command.Action{Signal: "$dock", Value: "clip"}},
		{ID: "dock.device", Title: "Show Device tab", Group: "View", Keys: []string{"Alt+Shift+5"}, Action: command.Action{Signal: "$dock", Value: "device"}},
		{ID: "dock.automation", Title: "Show Automation tab", Group: "View", Keys: []string{"Alt+Shift+6"}, Action: command.Action{Signal: "$dock", Value: "automation"}},
		{ID: "palette.open", Title: "Show keyboard shortcuts", Group: "View", Keys: []string{"Mod+K", "?", "Shift+/"}, Action: command.Action{Open: "#palette"}},
		{ID: "layout.library.show", Title: "Show Library", Group: "View", Action: command.Action{Signal: "$layout.browserOpen", Value: true}},
		{ID: "layout.library.hide", Title: "Hide Library", Group: "View", Action: command.Action{Signal: "$layout.browserOpen", Value: false}},
		{ID: "layout.code.show", Title: "Show Code", Group: "View", Action: command.Action{Signal: "$layout.codeOpen", Value: true}},
		{ID: "layout.code.hide", Title: "Hide Code", Group: "View", Action: command.Action{Signal: "$layout.codeOpen", Value: false}},
		{ID: "layout.code.split", Title: "Show score beside song", Group: "View", Action: command.Action{Signal: "$layout.codeSplit", Value: true}},
		{ID: "layout.code.focus", Title: "Show full-width score", Group: "View", Action: command.Action{Signal: "$layout.codeSplit", Value: false}},
		{ID: "layout.detail.show", Title: "Show Detail", Group: "View", Action: command.Action{Signal: "$layout.detailOpen", Value: true}},
		{ID: "layout.detail.hide", Title: "Hide Detail", Group: "View", Action: command.Action{Signal: "$layout.detailOpen", Value: false}},

		// The shell engine submits the existing managed forms, retaining their
		// CSRF token, displayed revision, file and normal conflict handling.
		{ID: "edit.save", Title: "Save score", Group: "Edit", Keys: []string{"Mod+S"}, AllowEditable: true, Action: command.Action{Signal: "$edit", Value: "save"}},
		{ID: "edit.undo", Title: "Undo", Group: "Edit", Keys: []string{"Mod+Z"}, Action: command.Action{Signal: "$edit", Value: "undo"}},
		{ID: "edit.redo", Title: "Redo", Group: "Edit", Keys: []string{"Mod+Shift+Z"}, Action: command.Action{Signal: "$edit", Value: "redo"}},
		{ID: "edit.duplicate", Title: "Duplicate selected placement", Group: "Edit", Keys: []string{"Mod+D"}, When: map[string]any{"$view": "arrange", "$placementSelectionActive": true}, Action: command.Action{Signal: "$edit", Value: "duplicate"}},
		{ID: "edit.duplicate-selection", Title: "Duplicate selected clips", Group: "Edit", Keys: []string{"Mod+D"}, AllowEditable: true, When: map[string]any{"$view": "arrange", "$placementGroupActive": true}, Action: command.Action{Submit: "#placement-selection-form button[value=duplicate]"}},
		{ID: "edit.split", Title: "Split clip", Group: "Edit", Keys: []string{"Mod+E"}, When: map[string]any{"$view": "arrange", "$placementSelectionActive": true}, Action: command.Action{Signal: "$edit", Value: "split"}},
		{ID: "edit.split.elsewhere", Title: "Split clip", Group: "Edit", Keys: []string{"Mod+E"}, Reserved: true},
		{ID: "edit.rename", Title: "Rename selection", Group: "Edit", Keys: []string{"Mod+R"}, Action: command.Action{Signal: "$command", Value: "edit.rename"}},
		{ID: "edit.delete", Title: "Remove selected placement", Group: "Edit", Keys: []string{"Delete", "Backspace"}, When: map[string]any{"$view": "arrange", "$placementSelectionActive": true}, Action: command.Action{Signal: "$edit", Value: "delete"}},

		{ID: "tool.draw", Title: "Switch between Select and Draw", Group: "Tools", Keys: []string{"B"}, When: map[string]any{"$tool": "select"}, Action: command.Action{Signal: "$tool", Value: "draw"}},
		{ID: "tool.select", Title: "Switch between Select and Draw", Group: "Tools", Keys: []string{"B"}, When: map[string]any{"$tool": "draw"}, Action: command.Action{Signal: "$tool", Value: "select"}},
		{ID: "zoom.selection", Title: "Zoom to selection", Group: "Tools", Keys: []string{"Z"}, When: map[string]any{"$view": "arrange", "$placementSelectionActive": true}, Action: command.Action{Signal: "$command", Value: "zoom.selection"}},
		{ID: "zoom.selection.elsewhere", Title: "Zoom to selection", Group: "Tools", Keys: []string{"Z"}, Reserved: true},
		{ID: "zoom.back", Title: "Zoom back", Group: "Tools", Keys: []string{"X"}, When: map[string]any{"$view": "arrange"}, Action: command.Action{Signal: "$command", Value: "zoom.back"}},
		{ID: "zoom.back.elsewhere", Title: "Zoom back", Group: "Tools", Keys: []string{"X"}, Reserved: true},
		{ID: "grid.narrower", Title: "Narrower grid", Group: "Tools", Keys: []string{"Mod+1"}, When: map[string]any{"$view": "arrange"}, Action: command.Action{Signal: "$command", Value: "grid.narrower"}},
		{ID: "grid.narrower.elsewhere", Title: "Narrower grid", Group: "Tools", Keys: []string{"Mod+1"}, Reserved: true},
		{ID: "grid.wider", Title: "Wider grid", Group: "Tools", Keys: []string{"Mod+2"}, When: map[string]any{"$view": "arrange"}, Action: command.Action{Signal: "$command", Value: "grid.wider"}},
		{ID: "grid.wider.elsewhere", Title: "Wider grid", Group: "Tools", Keys: []string{"Mod+2"}, Reserved: true},
		{ID: "grid.triplet", Title: "Triplet grid", Group: "Tools", Keys: []string{"Mod+3"}, When: map[string]any{"$view": "arrange"}, Action: command.Action{Signal: "$command", Value: "grid.triplet"}},
		{ID: "grid.triplet.elsewhere", Title: "Triplet grid", Group: "Tools", Keys: []string{"Mod+3"}, Reserved: true},
		{ID: "grid.snap", Title: "Snap to grid", Group: "Tools", Keys: []string{"Mod+4"}, When: map[string]any{"$view": "arrange"}, Action: command.Action{Signal: "$command", Value: "grid.snap"}},
		{ID: "grid.snap.elsewhere", Title: "Snap to grid", Group: "Tools", Keys: []string{"Mod+4"}, Reserved: true},
		{ID: "arrange.consolidate", Title: "Consolidate", Group: "Arrange", Keys: []string{"Mod+J"}, When: map[string]any{"$view": "arrange", "$placementGroupActive": true}, Action: command.Action{Signal: "$command", Value: "arrange.consolidate"}},
		{ID: "arrange.consolidate.elsewhere", Title: "Consolidate", Group: "Arrange", Keys: []string{"Mod+J"}, Reserved: true},
		{ID: "arrange.group", Title: "Group", Group: "Arrange", Keys: []string{"Mod+G"}, When: map[string]any{"$view": "arrange", "$placementGroupActive": true}, Action: command.Action{Signal: "$command", Value: "arrange.group"}},
		{ID: "arrange.group.elsewhere", Title: "Group", Group: "Arrange", Keys: []string{"Mod+G"}, Reserved: true},
		// Quantize submits the Clip tab's form, which acts on the whole pattern,
		// only while that tab is on screen ($notesVisible, from the engine the
		// form mounts). Otherwise the reserved mirror consumes the chord. The
		// workbench runs the first available match, so the live command must
		// stay above its mirror (TestQuantizeCommandPrecedesItsMirror).
		{ID: "notes.quantize", Title: "Quantize notes", Group: "Arrange", Keys: []string{"Mod+U"}, When: map[string]any{"$dock": "clip", "$notesVisible": true}, Action: command.Action{Submit: "#notes-quantize button[type=submit]"}},
		{ID: "notes.quantize.elsewhere", Title: "Quantize notes", Group: "Arrange", Keys: []string{"Mod+U"}, Reserved: true},
	}
	for _, preset := range studiolayout.Presets {
		recall := command.Command{ID: "layout.recall." + preset.ID, Title: "Recall " + preset.Name + " layout", Group: "Layouts",
			Keys: []string{preset.Shortcut}, AllowEditable: true, Action: command.Action{Signal: "$layout.recall", Value: preset.ID}}
		if preset.ID == "code" {
			// Code covers the song. The same shortcut takes you back to the
			// existing layout, including while the textarea owns focus.
			recall.Title = "Switch between Code and song"
			recall.When = map[string]any{"$scoreFocused": false}
			back := recall
			back.ID = "layout.code.back"
			back.When = map[string]any{"$scoreFocused": true}
			back.Action = command.Action{Signal: "$layout.codeOpen", Value: false}
			cmds = append(cmds, back)
		}
		cmds = append(cmds, recall)
	}
	// Arrow keys move the selection only while a grid cell or clip is selected;
	// otherwise they keep scrolling and focus movement. The Clip view (S4) sets
	// $selectionActive.
	for _, arrow := range []struct{ name, key string }{{"left", "ArrowLeft"}, {"right", "ArrowRight"}, {"up", "ArrowUp"}, {"down", "ArrowDown"}} {
		cmds = append(cmds, command.Command{
			ID: "select." + arrow.name, Title: "Move selection " + arrow.name, Group: "Selection", Keys: []string{arrow.key},
			When:   map[string]any{"$selectionActive": true},
			Action: command.Action{Signal: "$selection", Value: map[string]any{"move": arrow.name}},
		})
	}
	// Scene shortcuts submit the corresponding launch-matrix header button.
	for scene := 1; scene <= 8; scene++ {
		cmds = append(cmds, command.Command{
			ID: "live.scene." + string(rune('0'+scene)), Title: "Launch scene " + string(rune('0'+scene)), Group: "Session", Keys: []string{"F" + string(rune('0'+scene))},
			When:   map[string]any{"$view": "session"},
			Action: command.Action{Signal: "$command", Value: map[string]any{"op": "transport", "action": "launch", "scene": scene - 1}},
		})
	}
	// Selection signals survive a trip into Code so Back to song can
	// restore the workspace. Ignore shortcuts targeting invisible clips,
	// even while the user has focus on the editor's toolbar.
	for i := range cmds {
		c := &cmds[i]
		if c.Reserved || !targetsSongPane(*c) {
			continue
		}
		if c.When == nil {
			c.When = make(map[string]any)
		}
		c.When["$scoreFocused"] = false
	}
	return cmds
}

func targetsSongPane(c command.Command) bool {
	switch c.Group {
	case "Tools", "Arrange", "Selection":
		return true
	}
	switch c.ID {
	case "transport.loop", "edit.duplicate", "edit.duplicate-selection", "edit.split", "edit.rename", "edit.delete":
		return true
	}
	return false
}

// shellToggleMirrors names the second command of each toggle pair, the
// reserved mirror of a guarded chord, and the keyless pane toggles behind the
// top bar's Library and Code buttons. The shortcuts dialog lists a pair once
// and leaves the pane toggles out.
var shellToggleMirrors = map[string]bool{
	"tool.select":                   true,
	"layout.library.show":           true,
	"layout.library.hide":           true,
	"layout.code.show":              true,
	"layout.code.hide":              true,
	"layout.code.split":             true,
	"layout.code.focus":             true,
	"layout.code.back":              true,
	"layout.detail.show":            true,
	"layout.detail.hide":            true,
	"edit.split.elsewhere":          true,
	"zoom.selection.elsewhere":      true,
	"zoom.back.elsewhere":           true,
	"grid.narrower.elsewhere":       true,
	"grid.wider.elsewhere":          true,
	"grid.triplet.elsewhere":        true,
	"grid.snap.elsewhere":           true,
	"arrange.consolidate.elsewhere": true,
	"arrange.group.elsewhere":       true,
	"notes.quantize.elsewhere":      true,
}
