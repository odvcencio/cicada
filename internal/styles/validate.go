package styles

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// MixTargets are the genre targets of cicada audition --target. A test in
// cmd/cicada keeps this list equal to the audition package's.
var MixTargets = []string{"acoustic", "ambient", "house", "jungle", "lofi", "neosoul", "synthpop", "techno", "trap", "ukg"}

// AdviceCodes are the codes cicada audition --json may put in its advice
// array. A technique card may name only these.
var AdviceCodes = []string{
	"density_low_crest", "density_plr", "energy_step_flat", "key_different", "key_relative",
	"low_end_not_mono", "mud_vs_target", "range_flat", "repeat_long_run", "short_term_hot",
	"true_peak_high", "width_narrow", "width_wide",
}

// LaneNames are the drum lanes a starter may give its own swing.
var LaneNames = []string{"bd", "sd", "ch", "oh", "cp", "rs", "lt", "mt", "ht", "cb", "cy"}

// theoryProfiles are the profiles a card's theory block may name.
var theoryProfiles = []string{"loop", "voices", "modal"}

// rowIsPattern is the text of a theory row's "is": E(k,n), E(k,n)+r,
// timeline:<id>, timeline:<id>+r, pulse:<period> or pulse:<period>+<offset>.
var rowIsPattern = regexp.MustCompile(`^(E\([1-9][0-9]*,[1-9][0-9]*\)(\+[0-9]+)?|timeline:[a-z][a-z0-9-]*(\+[0-9]+)?|pulse:[1-9][0-9]*(\+[0-9]+)?)$`)

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// Validate checks every rule of the card schemas and returns all the
// violations it finds, joined.
func Validate() error { return validate(load()) }

func validate(c *catalog) error {
	var errs []error
	if c.loadErr != nil {
		errs = append(errs, c.loadErr)
	}
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	keys := make([]string, 0, len(c.sources))
	for key := range c.sources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		source := c.sources[key]
		parsed, err := url.Parse(source.URL)
		if key == "" || strings.TrimSpace(source.Title) == "" || err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			fail("sources.json: %q needs a title and an https URL", key)
		}
	}
	basis := func(where, basis string, sources []string) {
		switch basis {
		case BasisSourced, BasisDerived:
			if len(sources) == 0 {
				fail("%s: basis %q needs at least one source", where, basis)
			}
		case BasisUnsourced:
			if len(sources) != 0 {
				fail("%s: an unsourced fact must name no source", where)
			}
		default:
			fail("%s: basis %q is not sourced, derived or unsourced", where, basis)
		}
		for _, key := range sources {
			if _, ok := c.sources[key]; !ok {
				fail("%s: source %q is not in sources.json", where, key)
			}
		}
	}
	facts := func(where string, list []Fact) {
		for i, fact := range list {
			at := fmt.Sprintf("%s[%d]", where, i)
			if strings.TrimSpace(fact.Text) == "" {
				fail("%s: empty text", at)
			}
			basis(at, fact.Basis, fact.Sources)
		}
	}
	aliases := func(where string, list []string) {
		for _, alias := range list {
			if strings.TrimSpace(alias) == "" {
				fail("%s: empty alias", where)
			}
		}
	}

	// One id space for both kinds, and one name space for ids, names and
	// aliases: a word that two cards claim would score both with the exact bonus.
	ids := map[string]string{}
	words := map[string]string{}
	claim := func(where, owner, word string) {
		word = normalise(word)
		if word == "" {
			return
		}
		if other, ok := words[word]; ok && other != owner {
			fail("%s: %q is also the id, name or alias of %s", where, word, other)
			return
		}
		words[word] = owner
	}
	identify := func(kind, id, name string, aliases []string) {
		where := kind + " " + id
		if other, ok := ids[id]; ok {
			fail("%s: the id is also a %s", where, other)
		}
		ids[id] = kind
		claim(where, where, id)
		claim(where, where, name)
		for _, alias := range aliases {
			claim(where, where, alias)
		}
	}
	for _, card := range c.styles {
		where := "style " + card.ID
		identify("style", card.ID, card.Name, card.Aliases)
		if card.Schema != StyleSchema {
			fail("%s: schema %q, want %s", where, card.Schema, StyleSchema)
		}
		if !idPattern.MatchString(card.ID) {
			fail("%s: id must match [a-z][a-z0-9-]*", where)
		}
		if strings.TrimSpace(card.Name) == "" || strings.TrimSpace(card.Summary) == "" {
			fail("%s: name and summary are required", where)
		}
		aliases(where, card.Aliases)
		t := card.Tempo
		if t.MinBPM <= 0 || t.MinBPM > t.TypicalBPM || t.TypicalBPM > t.MaxBPM {
			fail("%s: tempo needs 0 < min <= typical <= max, got %d, %d, %d", where, t.MinBPM, t.TypicalBPM, t.MaxBPM)
		}
		basis(where+" tempo", t.Basis, t.Sources)
		basis(where+" typical tempo", t.TypicalBasis, t.TypicalSources)
		for _, list := range card.StyleFacts() {
			facts(where+" "+list.Name, list.Facts)
		}
		if len(card.Feel) == 0 || len(card.Drums) == 0 {
			fail("%s: feel and drums need at least one fact each", where)
		}
		if card.MixTarget != "" && !contains(MixTargets, card.MixTarget) {
			fail("%s: mix_target %q is not one of %s", where, card.MixTarget, strings.Join(MixTargets, ", "))
		}
		switch {
		case card.MixTarget != "" && card.MixTargetFit != "close" && card.MixTargetFit != "loose":
			fail("%s: mix_target_fit must be close or loose when mix_target is set", where)
		case card.MixTarget == "" && card.MixTargetFit != "":
			fail("%s: mix_target_fit needs a mix_target", where)
		}
		for _, id := range card.Techniques {
			if _, ok := c.technique(id); !ok {
				fail("%s: technique %q has no card", where, id)
			}
		}
		s := card.Starter
		if s.TempoBPM < t.MinBPM || s.TempoBPM > t.MaxBPM {
			fail("%s: starter tempo %d is outside %d to %d", where, s.TempoBPM, t.MinBPM, t.MaxBPM)
		}
		if s.TempoBPM != t.TypicalBPM {
			fail("%s: starter tempo %d must equal typical_bpm %d", where, s.TempoBPM, t.TypicalBPM)
		}
		if strings.TrimSpace(s.Key) == "" || s.Bars < 1 {
			fail("%s: starter needs a key and at least one bar", where)
		}
		if s.SwingPercent < 50 || s.SwingPercent > 75 {
			fail("%s: starter swing_percent %d is outside 50 to 75", where, s.SwingPercent)
		}
		for lane, swing := range s.LaneSwingPercent {
			if !contains(LaneNames, lane) {
				fail("%s: starter lane %q is not one of %s", where, lane, strings.Join(LaneNames, " "))
			}
			if swing < 50 || swing > 75 {
				fail("%s: starter lane swing %q=%d is outside 50 to 75", where, lane, swing)
			}
		}
		if th := card.Theory; th != nil {
			if !contains(theoryProfiles, th.Profile) {
				fail("%s theory: profile %q is not one of %s", where, th.Profile, strings.Join(theoryProfiles, ", "))
			}
			seen := map[string]bool{}
			for i, row := range th.Rows {
				at := fmt.Sprintf("%s theory rows[%d]", where, i)
				if row.Pattern == "" {
					fail("%s: pattern is required", at)
				}
				if row.Lane != "" && !contains(LaneNames, row.Lane) {
					fail("%s: lane %q is not one of %s", at, row.Lane, strings.Join(LaneNames, " "))
				}
				if !rowIsPattern.MatchString(row.Is) {
					fail("%s: is %q must be E(k,n), E(k,n)+r, timeline:<id>, timeline:<id>+r, pulse:<period> or pulse:<period>+<offset>", at, row.Is)
				}
				if key := row.Pattern + "/" + row.Lane; seen[key] {
					fail("%s: %s is stated twice", at, key)
				} else {
					seen[key] = true
				}
				basis(at, row.Basis, row.Sources)
			}
			for i, tl := range th.Timelines {
				at := fmt.Sprintf("%s theory timelines[%d]", where, i)
				if !contains(LaneNames, tl.Lane) {
					fail("%s: lane %q is not one of %s", at, tl.Lane, strings.Join(LaneNames, " "))
				}
				if !idPattern.MatchString(tl.Timeline) {
					fail("%s: timeline %q is not an id", at, tl.Timeline)
				}
			}
		}
		if data, ok := c.starterSource(card.ID); !ok || len(strings.TrimSpace(string(data))) == 0 {
			fail("%s: starter file %q is missing or empty", where, s.File)
		}
	}

	for _, card := range c.techniques {
		where := "technique " + card.ID
		identify("technique", card.ID, card.Name, card.Aliases)
		if card.Schema != TechniqueSchema {
			fail("%s: schema %q, want %s", where, card.Schema, TechniqueSchema)
		}
		if !idPattern.MatchString(card.ID) {
			fail("%s: id must match [a-z][a-z0-9-]*", where)
		}
		if strings.TrimSpace(card.Name) == "" || strings.TrimSpace(card.Summary) == "" {
			fail("%s: name and summary are required", where)
		}
		aliases(where, card.Aliases)
		facts(where+" when", card.When)
		for i, setting := range card.Settings {
			at := fmt.Sprintf("%s settings[%d]", where, i)
			if setting.Name == "" || setting.Value == "" {
				fail("%s: name and value are required", at)
			}
			basis(at, setting.Basis, setting.Sources)
		}
		if len(card.Steps) == 0 {
			fail("%s: steps are required", where)
		}
		if len(card.Snippets) == 0 {
			fail("%s: at least one snippet is required", where)
		}
		for _, snippet := range card.Snippets {
			if snippet.Proves != "check" && snippet.Proves != "render" {
				fail("%s: snippet %q proves %q, want check or render", where, snippet.File, snippet.Proves)
			}
			if data, ok := c.snippetSource(card.ID, snippet.File); !ok || len(strings.TrimSpace(string(data))) == 0 {
				fail("%s: snippet file %q is missing or empty", where, snippet.File)
			}
		}
		for _, code := range card.Advice {
			if !contains(AdviceCodes, code) {
				fail("%s: advice code %q is not a known code", where, code)
			}
		}
	}
	return errors.Join(errs...)
}

// CheckLinks requires every style id a technique names to have a card. It is
// separate from Validate because the style cards arrive after the technique
// cards that name them; the shipped-set test calls it once the set is whole.
func CheckLinks() error { return checkLinks(load()) }

func checkLinks(c *catalog) error {
	var errs []error
	for _, card := range c.techniques {
		for _, id := range card.Styles {
			if _, ok := c.style(id); !ok {
				errs = append(errs, fmt.Errorf("technique %s: style %q has no card", card.ID, id))
			}
		}
	}
	return errors.Join(errs...)
}
