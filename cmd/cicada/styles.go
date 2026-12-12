package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/styles"
)

const (
	stylesSchema       = "cicada.styles.v1"
	stylesRecallSchema = "cicada.styles.recall.v1"
	stylesUsage        = "usage: cicada styles [<id>] [--starter] [--json]\n       cicada styles --recall \"<query>\" [--kind style|technique] [--limit N] [--json]"
)

type stylesListStyle struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Summary    string `json:"summary"`
	TempoBPM   [2]int `json:"tempo_bpm"`
	TempoBasis string `json:"tempo_basis"`
	MixTarget  string `json:"mix_target"`
	NativeOnly bool   `json:"native_only"`
}

type stylesListTechnique struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type stylesListDocument struct {
	Schema     string                `json:"schema"`
	OK         bool                  `json:"ok"`
	Styles     []stylesListStyle     `json:"styles"`
	Techniques []stylesListTechnique `json:"techniques"`
}

type stylesCardDocument struct {
	Schema  string         `json:"schema"`
	OK      bool           `json:"ok"`
	Kind    string         `json:"kind"`
	Card    any            `json:"card"`
	Sources []stylesSource `json:"sources"`
}

// stylesSource is one source a card names. It is a list entry, not a map
// member, because keys such as "A:deep-house" are not snake_case.
type stylesSource struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type stylesSnippet struct {
	styles.Snippet
	Source string `json:"source"`
}

// stylesTechniqueCard is a technique card whose snippets carry their text.
type stylesTechniqueCard struct {
	styles.TechniqueCard
	Snippets []stylesSnippet `json:"snippets"`
}

type stylesStarterDocument struct {
	Schema string `json:"schema"`
	OK     bool   `json:"ok"`
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Source string `json:"source"`
}

type stylesRecallDocument struct {
	Schema  string       `json:"schema"`
	OK      bool         `json:"ok"`
	Query   string       `json:"query"`
	Ranker  string       `json:"ranker"`
	Results []styles.Hit `json:"results"`
}

type stylesErrorDocument struct {
	Schema string     `json:"schema"`
	OK     bool       `json:"ok"`
	Error  *jsonError `json:"error"`
}

func writeStylesJSON(w io.Writer, document any) {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(document)
}

// stylesCommand lists the style and technique cards, prints one, or finds
// cards from free text. It returns 0 on success and 2 on a usage error or an
// unknown card.
func stylesCommand(args []string, stdout, stderr io.Writer) int {
	// One early pass finds --json and --recall, so every usage error below
	// prints the schema of the command form it belongs to.
	asJSON, recallSeen := false, false
	for _, arg := range args {
		switch {
		case arg == "--json" || arg == "--json=true":
			asJSON = true
		case arg == "--recall" || strings.HasPrefix(arg, "--recall="):
			recallSeen = true
		}
	}
	schema := stylesSchema
	if recallSeen {
		schema = stylesRecallSchema
	}
	fail := func(code, message string) int {
		if asJSON {
			writeStylesJSON(stdout, stylesErrorDocument{Schema: schema, OK: false, Error: &jsonError{Code: code, Message: message}})
		}
		fmt.Fprintln(stderr, message)
		if code == "usage" {
			fmt.Fprintln(stderr, stylesUsage)
		}
		return 2
	}

	var id, query, kind string
	var hasRecall, starter bool
	limit := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" || arg == "--json=true" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			if id != "" {
				return fail("usage", "styles takes one card id")
			}
			id = arg
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--starter":
			if hasValue {
				return fail("usage", name+" takes no value")
			}
			starter = true
		case "--recall", "--kind", "--limit":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
					return fail("usage", name+" needs a value")
				}
				i++
				value = args[i]
			}
			switch name {
			case "--recall":
				if hasRecall {
					return fail("usage", "--recall is given once")
				}
				hasRecall, query = true, value
			case "--kind":
				if value != "style" && value != "technique" {
					return fail("usage", "--kind must be style or technique")
				}
				kind = value
			case "--limit":
				n, err := strconv.Atoi(value)
				if err != nil || n < 1 || n > 20 {
					return fail("usage", "--limit must be a whole number from 1 to 20")
				}
				limit = n
			}
		default:
			return fail("usage", "unknown flag "+name)
		}
	}
	if hasRecall {
		if id != "" || starter {
			return fail("usage", "--recall does not take a card id or --starter")
		}
		if len(styles.Tokens(query)) == 0 {
			return fail("empty_query", "--recall needs a query with at least one usable word")
		}
		return stylesRecall(stdout, query, kind, limit, asJSON)
	}
	if kind != "" || limit != 0 {
		return fail("usage", "--kind and --limit belong with --recall")
	}
	if id == "" {
		if starter {
			return fail("usage", "--starter needs a style id")
		}
		return stylesList(stdout, asJSON)
	}
	return stylesShow(stdout, id, starter, asJSON, fail)
}

func stylesList(stdout io.Writer, asJSON bool) int {
	document := stylesListDocument{Schema: stylesSchema, OK: true, Styles: []stylesListStyle{}, Techniques: []stylesListTechnique{}}
	for _, card := range styles.Styles() {
		document.Styles = append(document.Styles, stylesListStyle{
			ID: card.ID, Name: card.Name, Summary: card.Summary,
			TempoBPM: [2]int{card.Tempo.MinBPM, card.Tempo.MaxBPM}, TempoBasis: card.Tempo.Basis, MixTarget: card.MixTarget, NativeOnly: card.Starter.NativeOnly,
		})
	}
	for _, card := range styles.Techniques() {
		document.Techniques = append(document.Techniques, stylesListTechnique{ID: card.ID, Name: card.Name, Summary: card.Summary})
	}
	if asJSON {
		writeStylesJSON(stdout, document)
		return 0
	}
	width := 0
	for _, card := range document.Styles {
		width = max(width, len(card.ID))
	}
	for _, card := range document.Techniques {
		width = max(width, len(card.ID))
	}
	fmt.Fprintln(stdout, "Styles")
	for _, card := range document.Styles {
		fmt.Fprintf(stdout, "  %-*s  %d-%d BPM (%s)  %s\n", width, card.ID, card.TempoBPM[0], card.TempoBPM[1], card.TempoBasis, card.Summary)
	}
	fmt.Fprintln(stdout, "Techniques")
	for _, card := range document.Techniques {
		fmt.Fprintf(stdout, "  %-*s  %s\n", width, card.ID, card.Summary)
	}
	fmt.Fprintln(stdout, "Read one with: cicada styles <id>. Find cards from words with: cicada styles --recall \"<words>\".")
	fmt.Fprintln(stdout, "Every fact on a card is marked sourced, derived or unsourced; read a card before relying on a number.")
	return 0
}

func stylesShow(stdout io.Writer, id string, starter, asJSON bool, fail func(code, message string) int) int {
	sources := styles.Sources()
	pick := func(keys []string) []stylesSource {
		out := []stylesSource{}
		for _, key := range keys { // CardSources is sorted
			out = append(out, stylesSource{Key: key, Title: sources[key].Title, URL: sources[key].URL})
		}
		return out
	}
	if style, ok := styles.Style(id); ok {
		if starter {
			data, _ := styles.StarterSource(id)
			if asJSON {
				writeStylesJSON(stdout, stylesStarterDocument{Schema: stylesSchema, OK: true, Kind: "starter", ID: id, Source: string(data)})
				return 0
			}
			_, _ = stdout.Write(data)
			return 0
		}
		if asJSON {
			writeStylesJSON(stdout, stylesCardDocument{Schema: stylesSchema, OK: true, Kind: "style", Card: style, Sources: pick(style.CardSources())})
			return 0
		}
		printStyleCard(stdout, style, sources)
		return 0
	}
	if technique, ok := styles.Technique(id); ok {
		if starter {
			return fail("usage", "--starter applies to style cards; "+id+" is a technique card")
		}
		if asJSON {
			view := stylesTechniqueCard{TechniqueCard: technique, Snippets: []stylesSnippet{}}
			for _, snippet := range technique.Snippets {
				data, _ := styles.SnippetSource(technique.ID, snippet.File)
				view.Snippets = append(view.Snippets, stylesSnippet{Snippet: snippet, Source: string(data)})
			}
			writeStylesJSON(stdout, stylesCardDocument{Schema: stylesSchema, OK: true, Kind: "technique", Card: view, Sources: pick(technique.CardSources())})
			return 0
		}
		printTechniqueCard(stdout, technique, sources)
		return 0
	}
	message := fmt.Sprintf("no style or technique card is named %s", id)
	closest := styles.Closest(id)
	if len(closest) > 0 {
		message += "; closest: " + strings.Join(closest, ", ")
	} else {
		message += "; run cicada styles to list them"
	}
	return fail("unknown_card", message)
}

// factMark is the text that says what stands behind a fact.
func factMark(basis string, keys []string, sources map[string]styles.Source) string {
	if basis == styles.BasisUnsourced {
		return "[unsourced]"
	}
	var parts []string
	for _, key := range keys {
		parts = append(parts, key+" "+sources[key].URL)
	}
	if basis == styles.BasisDerived {
		return "[derived from: " + strings.Join(parts, ", ") + "]"
	}
	return "[sourced: " + strings.Join(parts, ", ") + "]"
}

func printFacts(w io.Writer, heading string, facts []styles.Fact, sources map[string]styles.Source) {
	if len(facts) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s\n", heading)
	for _, fact := range facts {
		fmt.Fprintf(w, "  - %s %s\n", fact.Text, factMark(fact.Basis, fact.Sources, sources))
		if fact.Value != "" {
			fmt.Fprintf(w, "      %s\n", fact.Value)
		}
	}
}

func printStyleCard(w io.Writer, card styles.StyleCard, sources map[string]styles.Source) {
	fmt.Fprintf(w, "%s (style %s)\n%s\n", card.Name, card.ID, card.Summary)
	if len(card.Aliases) > 0 {
		fmt.Fprintf(w, "Also called: %s\n", strings.Join(card.Aliases, ", "))
	}
	t := card.Tempo
	fmt.Fprintf(w, "\nTempo\n  - %d to %d BPM %s; typical %d %s\n", t.MinBPM, t.MaxBPM, factMark(t.Basis, t.Sources, sources), t.TypicalBPM, factMark(t.TypicalBasis, t.TypicalSources, sources))
	for _, list := range card.StyleFacts() {
		printFacts(w, strings.ToUpper(list.Name[:1])+list.Name[1:], list.Facts, sources)
	}
	if card.MixTarget != "" {
		fmt.Fprintf(w, "\nMix target: %s (%s fit); use cicada audition --target %s\n", card.MixTarget, card.MixTargetFit, card.MixTarget)
	}
	if len(card.Techniques) > 0 {
		fmt.Fprintf(w, "Techniques: %s\n", strings.Join(card.Techniques, ", "))
	}
	s := card.Starter
	fmt.Fprintf(w, "\nStarter: %d BPM, %s, swing %d%%", s.TempoBPM, s.Key, s.SwingPercent)
	lanes := make([]string, 0, len(s.LaneSwingPercent))
	for lane := range s.LaneSwingPercent {
		lanes = append(lanes, lane)
	}
	sort.Strings(lanes)
	for _, lane := range lanes {
		fmt.Fprintf(w, ", lane %s swing %d%%", lane, s.LaneSwingPercent[lane])
	}
	fmt.Fprintf(w, ", %d bars; print it with cicada styles %s --starter\n", s.Bars, card.ID)
	if s.NativeOnly {
		fmt.Fprintln(w, "native render only; the browser profile refuses this starter")
	}
}

func printTechniqueCard(w io.Writer, card styles.TechniqueCard, sources map[string]styles.Source) {
	fmt.Fprintf(w, "%s (technique %s)\n%s\n", card.Name, card.ID, card.Summary)
	if len(card.Aliases) > 0 {
		fmt.Fprintf(w, "Also called: %s\n", strings.Join(card.Aliases, ", "))
	}
	printFacts(w, "When", card.When, sources)
	if len(card.Settings) > 0 {
		fmt.Fprintln(w, "\nSettings")
		for _, setting := range card.Settings {
			fmt.Fprintf(w, "  - %s = %s %s\n", setting.Name, setting.Value, factMark(setting.Basis, setting.Sources, sources))
		}
	}
	if len(card.Steps) > 0 {
		fmt.Fprintln(w, "\nSteps")
		for i, step := range card.Steps {
			fmt.Fprintf(w, "  %d. %s\n", i+1, step)
		}
	}
	for _, snippet := range card.Snippets {
		fmt.Fprintf(w, "\nSnippet %s (proved by %s", snippet.File, snippet.Proves)
		if len(snippet.Imports) > 0 {
			fmt.Fprintf(w, "; imports %s", strings.Join(snippet.Imports, ", "))
		}
		fmt.Fprintln(w, ")")
		if data, ok := styles.SnippetSource(card.ID, snippet.File); ok {
			for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
				fmt.Fprintf(w, "    %s\n", line)
			}
		}
		if snippet.NativeOnly {
			fmt.Fprintln(w, "native render only; the browser profile refuses this snippet")
		}
	}
	if len(card.Styles) > 0 {
		fmt.Fprintf(w, "\nStyles: %s\n", strings.Join(card.Styles, ", "))
	}
	if len(card.Advice) > 0 {
		fmt.Fprintf(w, "Audition advice codes: %s\n", strings.Join(card.Advice, ", "))
	}
}

func stylesRecall(stdout io.Writer, query, kind string, limit int, asJSON bool) int {
	document := stylesRecallDocument{
		Schema: stylesRecallSchema, OK: true, Query: query, Ranker: "lexical",
	}
	document.Results = styles.Recall(query, styles.RecallOptions{Kind: kind, Limit: limit})
	if document.Results == nil {
		document.Results = []styles.Hit{}
	}
	if asJSON {
		writeStylesJSON(stdout, document)
		return 0
	}
	if len(document.Results) == 0 {
		fmt.Fprintf(stdout, "no card matches %q\n", query)
		return 0
	}
	for _, hit := range document.Results {
		fmt.Fprintf(stdout, "%d. %s %s (%s)  score %d  matched: %s\n   %s\n", hit.Rank, hit.Kind, hit.ID, hit.Name, hit.Score, strings.Join(hit.Matched, ", "), hit.Summary)
	}
	return 0
}
