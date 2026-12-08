// Package styles holds the style and technique cards that ship inside the
// binary, checks them, and ranks them against free text.
//
// A card states facts about a style of music or a production technique. Each
// fact carries its basis (sourced, derived or unsourced), so a reader can tell
// what the research backs from what it does not. The package imports the
// standard library only: the recall module builds against it without the
// score parser.
package styles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"sync"
)

// Schema names of the two card formats.
const (
	StyleSchema     = "cicada.style-card.v1"
	TechniqueSchema = "cicada.technique-card.v1"
)

// The three bases a fact can have.
const (
	BasisSourced   = "sourced"
	BasisDerived   = "derived"
	BasisUnsourced = "unsourced"
)

// Source is one entry of sources.json.
type Source struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Fact is one statement on a card. Value is Cicada text that illustrates the
// fact and is not checked; the starter and the snippet files are checked.
type Fact struct {
	Text    string   `json:"text"`
	Value   string   `json:"value,omitempty"`
	Basis   string   `json:"basis"`
	Sources []string `json:"sources,omitempty"`
}

// Tempo is the tempo range of a style.
type Tempo struct {
	MinBPM     int      `json:"min_bpm"`
	MaxBPM     int      `json:"max_bpm"`
	TypicalBPM int      `json:"typical_bpm"`
	Basis      string   `json:"basis"`
	Sources    []string `json:"sources,omitempty"`
	// TypicalBasis and TypicalSources mark typical_bpm on its own: a source
	// that states a range does not always state a typical value.
	TypicalBasis   string   `json:"typical_basis"`
	TypicalSources []string `json:"typical_sources,omitempty"`
}

// Starter describes the starter score of a style. A test proves every field
// against the compiled score.
type Starter struct {
	File             string         `json:"file"`
	TempoBPM         int            `json:"tempo_bpm"`
	Key              string         `json:"key"`
	SwingPercent     int            `json:"swing_percent"`
	LaneSwingPercent map[string]int `json:"lane_swing_percent,omitempty"`
	Bars             int            `json:"bars"`
	NativeOnly       bool           `json:"native_only"`
}

// StyleCard is cicada.style-card.v1.
type StyleCard struct {
	Schema       string   `json:"schema"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Summary      string   `json:"summary"`
	Aliases      []string `json:"aliases"`
	Tempo        Tempo    `json:"tempo"`
	Feel         []Fact   `json:"feel"`
	Harmony      []Fact   `json:"harmony"`
	Drums        []Fact   `json:"drums"`
	Bass         []Fact   `json:"bass"`
	Palette      []Fact   `json:"palette"`
	Form         []Fact   `json:"form"`
	Mix          []Fact   `json:"mix"`
	MixTarget    string   `json:"mix_target"`
	MixTargetFit string   `json:"mix_target_fit,omitempty"`
	Techniques   []string `json:"techniques"`
	Starter      Starter  `json:"starter"`
	// Theory states the rhythm facts the starter is held to, and the timelines
	// that cicada theory --style declares. Cards written before it have none.
	Theory *CardTheory `json:"theory,omitempty"`
}

// CardTheory is the theory block of a style card. Profile is loop, voices or
// modal, the profile cicada theory --style reads with unless --profile is
// given. Rows are facts a proof test holds the starter to. Timelines are
// declarations that --style applies to any score.
type CardTheory struct {
	Profile   string         `json:"profile"`
	Rows      []CardRow      `json:"rows"`
	Timelines []CardTimeline `json:"timelines,omitempty"`
}

// CardRow states what one lane of one pattern is: Pattern and Lane name it
// (Lane is empty for the onsets of a pitched pattern), Is says what it is
// (E(k,n), E(k,n)+r, timeline:<id>, timeline:<id>+r, pulse:<period> or
// pulse:<period>+<offset>), and Basis and Sources mark the claim as every
// other fact is marked.
type CardRow struct {
	Pattern string   `json:"pattern"`
	Lane    string   `json:"lane,omitempty"`
	Is      string   `json:"is"`
	Basis   string   `json:"basis"`
	Sources []string `json:"sources,omitempty"`
}

// CardTimeline declares that a drum lane of the style plays a named timeline.
type CardTimeline struct {
	Lane     string `json:"lane"`
	Timeline string `json:"timeline"`
}

// Setting is one number a technique's snippet uses.
type Setting struct {
	Name    string   `json:"name"`
	Value   string   `json:"value"`
	Basis   string   `json:"basis"`
	Sources []string `json:"sources,omitempty"`
}

// Snippet names one score file of a technique card. Proves is "check" or
// "render".
type Snippet struct {
	File       string   `json:"file"`
	Proves     string   `json:"proves"`
	Imports    []string `json:"imports"`
	NativeOnly bool     `json:"native_only"`
}

// TechniqueCard is cicada.technique-card.v1.
type TechniqueCard struct {
	Schema   string    `json:"schema"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Summary  string    `json:"summary"`
	Aliases  []string  `json:"aliases"`
	When     []Fact    `json:"when"`
	Settings []Setting `json:"settings"`
	Steps    []string  `json:"steps"`
	Snippets []Snippet `json:"snippets"`
	Styles   []string  `json:"styles"`
	Advice   []string  `json:"advice"`
}

// StyleFacts returns the fact lists of a style card in the order a reader
// meets them, each with its heading.
func (c StyleCard) StyleFacts() []FactList {
	return []FactList{
		{"feel", c.Feel}, {"harmony", c.Harmony}, {"drums", c.Drums}, {"bass", c.Bass},
		{"palette", c.Palette}, {"form", c.Form}, {"mix", c.Mix},
	}
}

// FactList is a named list of facts.
type FactList struct {
	Name  string
	Facts []Fact
}

type catalog struct {
	styles     []StyleCard
	techniques []TechniqueCard
	sources    map[string]Source
	loadErr    error
	fsys       fs.FS
}

var (
	loadOnce sync.Once
	loaded   catalog
)

func load() *catalog {
	loadOnce.Do(func() { loaded = readCatalog(cardFS) })
	return &loaded
}

func decodeStrict(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("trailing data after the document")
	}
	return nil
}

func readCatalog(fsys fs.FS) catalog {
	c := catalog{fsys: fsys}
	var errs []error
	data, err := fs.ReadFile(fsys, "cards/sources.json")
	if err != nil {
		errs = append(errs, err)
	} else if err := decodeStrict(data, &c.sources); err != nil {
		errs = append(errs, fmt.Errorf("cards/sources.json: %w", err))
	}
	for _, kind := range []string{"styles", "techniques"} {
		entries, err := fs.ReadDir(fsys, "cards/"+kind)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			file := path.Join("cards", kind, entry.Name(), "card.json")
			data, err := fs.ReadFile(fsys, file)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if kind == "styles" {
				var card StyleCard
				if err := decodeStrict(data, &card); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", file, err))
					continue
				}
				if card.ID != entry.Name() {
					errs = append(errs, fmt.Errorf("%s: id %q must equal the folder name %q", file, card.ID, entry.Name()))
				}
				c.styles = append(c.styles, card)
			} else {
				var card TechniqueCard
				if err := decodeStrict(data, &card); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", file, err))
					continue
				}
				if card.ID != entry.Name() {
					errs = append(errs, fmt.Errorf("%s: id %q must equal the folder name %q", file, card.ID, entry.Name()))
				}
				c.techniques = append(c.techniques, card)
			}
		}
	}
	sort.Slice(c.styles, func(i, j int) bool { return c.styles[i].ID < c.styles[j].ID })
	sort.Slice(c.techniques, func(i, j int) bool { return c.techniques[i].ID < c.techniques[j].ID })
	c.loadErr = errors.Join(errs...)
	return c
}

// Styles returns every style card, sorted by id.
func Styles() []StyleCard {
	return append([]StyleCard(nil), load().styles...)
}

// Techniques returns every technique card, sorted by id.
func Techniques() []TechniqueCard {
	return append([]TechniqueCard(nil), load().techniques...)
}

// Style returns the style card with the id.
func Style(id string) (StyleCard, bool) { return load().style(id) }

// Technique returns the technique card with the id.
func Technique(id string) (TechniqueCard, bool) { return load().technique(id) }

// StarterSource returns the starter score of a style.
func StarterSource(id string) ([]byte, bool) { return load().starterSource(id) }

// SnippetSource returns one snippet file of a technique. The file must be one
// the card lists.
func SnippetSource(id, file string) ([]byte, bool) { return load().snippetSource(id, file) }

func (c *catalog) style(id string) (StyleCard, bool) {
	for _, card := range c.styles {
		if card.ID == id {
			return card, true
		}
	}
	return StyleCard{}, false
}

func (c *catalog) technique(id string) (TechniqueCard, bool) {
	for _, card := range c.techniques {
		if card.ID == id {
			return card, true
		}
	}
	return TechniqueCard{}, false
}

func (c *catalog) starterSource(id string) ([]byte, bool) {
	card, ok := c.style(id)
	if !ok || card.Starter.File == "" || path.Base(card.Starter.File) != card.Starter.File {
		return nil, false
	}
	data, err := fs.ReadFile(c.fsys, path.Join("cards", "styles", id, card.Starter.File))
	return data, err == nil
}

func (c *catalog) snippetSource(id, file string) ([]byte, bool) {
	card, ok := c.technique(id)
	if !ok {
		return nil, false
	}
	for _, snippet := range card.Snippets {
		if snippet.File == file && path.Base(file) == file {
			data, err := fs.ReadFile(c.fsys, path.Join("cards", "techniques", id, file))
			return data, err == nil
		}
	}
	return nil, false
}

// Sources returns a copy of sources.json.
func Sources() map[string]Source {
	out := make(map[string]Source, len(load().sources))
	for key, source := range load().sources {
		out[key] = source
	}
	return out
}

// CardSources returns the source keys a style card names, sorted and unique.
func (c StyleCard) CardSources() []string {
	set := map[string]bool{}
	for _, key := range c.Tempo.Sources {
		set[key] = true
	}
	for _, key := range c.Tempo.TypicalSources {
		set[key] = true
	}
	for _, list := range c.StyleFacts() {
		for _, fact := range list.Facts {
			for _, key := range fact.Sources {
				set[key] = true
			}
		}
	}
	return sortedKeys(set)
}

// CardSources returns the source keys a technique card names, sorted and unique.
func (c TechniqueCard) CardSources() []string {
	set := map[string]bool{}
	for _, fact := range c.When {
		for _, key := range fact.Sources {
			set[key] = true
		}
	}
	for _, setting := range c.Settings {
		for _, key := range setting.Sources {
			set[key] = true
		}
	}
	return sortedKeys(set)
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
