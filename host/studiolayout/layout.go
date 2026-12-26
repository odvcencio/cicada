// Package studiolayout describes desktop view preferences shared by Studio's
// profile service and shell. A layout contains no song or transport state.
package studiolayout

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const Version = 1

type Layout struct {
	View         string `json:"view"`
	Dock         string `json:"dock"`
	LibraryTab   string `json:"library_tab"`
	LibraryOpen  bool   `json:"library_open"`
	CodeOpen     bool   `json:"code_open"`
	CodeSplit    bool   `json:"code_split,omitempty"`
	DetailOpen   bool   `json:"detail_open"`
	LibraryWidth int    `json:"library_width"`
	CodeWidth    int    `json:"code_width"`
	DetailHeight int    `json:"detail_height"`
}

func (layout Layout) Validate() error {
	if !slices.Contains([]string{"arrange", "session", "mixer", "create"}, layout.View) ||
		!slices.Contains([]string{"clip", "device", "automation", "takes"}, layout.Dock) ||
		!slices.Contains([]string{"sounds", "samples", "takes"}, layout.LibraryTab) {
		return fmt.Errorf("choose valid Studio views for the layout")
	}
	if layout.LibraryWidth < 160 || layout.LibraryWidth > 640 ||
		layout.CodeWidth < 240 || layout.CodeWidth > 720 ||
		layout.DetailHeight < 120 || layout.DetailHeight > 640 {
		return fmt.Errorf("the layout includes a pane size outside Studio's desktop range")
	}
	return nil
}

type Entry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Layout Layout `json:"layout"`
}

type Library struct {
	Version    int     `json:"version"`
	Entries    []Entry `json:"entries"`
	Unreadable int     `json:"unreadable,omitempty"`
}

type Save struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Layout  Layout `json:"layout"`
	Replace bool   `json:"replace,omitempty"`
}

type Preset struct{ ID, Name, Description, Shortcut string }

var Presets = []Preset{
	{"arrange", "Arrange", "Timeline and Library", "Mod+Alt+1"},
	{"piano-roll", "Piano Roll", "Large Clip editor", "Mod+Alt+2"},
	{"mix", "Mix", "Full-height Mixer", "Mod+Alt+3"},
	{"code", "Code", "Full-width score editor", "Mod+Alt+4"},
}

func (save Save) Entry() (Entry, error) {
	name := strings.TrimSpace(save.Name)
	if save.Version != Version {
		return Entry{}, fmt.Errorf("send a version %d layout", Version)
	}
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return Entry{}, fmt.Errorf("enter a layout name of 1 to 40 printable characters")
	}
	for _, preset := range Presets {
		if strings.EqualFold(name, preset.Name) {
			return Entry{}, fmt.Errorf("choose a name other than the built-in layout %s", preset.Name)
		}
	}
	if err := save.Layout.Validate(); err != nil {
		return Entry{}, err
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(name))))
	return Entry{ID: id, Name: name, Layout: save.Layout}, nil
}
