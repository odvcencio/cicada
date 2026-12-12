package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// genRhythmSchema names the format of cicada gen rhythm --json.
const genRhythmSchema = "cicada.gen.rhythm.v1"

const genRhythmUsage = "usage: cicada gen rhythm --onsets <k> --steps <n> [--rotate <r>] [--group <sizes>] [--lane <name>] [--json]\n" +
	"       cicada gen rhythm --timeline <id> [--rotate <r>] [--group <sizes>] [--lane <name>] [--json]\n"

var genRhythmLane = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// genRhythmError is a refusal of cicada gen rhythm: a stable code for --json
// and the text the command prints.
type genRhythmError struct {
	code, message string
}

func (e *genRhythmError) Error() string { return e.message }

func genRhythmParam(format string, args ...any) *genRhythmError {
	return &genRhythmError{code: "param", message: "CICADA-PARAM: " + fmt.Sprintf(format, args...)}
}

func genRhythmUsageError(message string) *genRhythmError {
	return &genRhythmError{code: "usage", message: "CICADA-PARAM: " + message}
}

type genRhythmTimeline struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Basis     string `json:"basis"`
	Source    string `json:"source"`
	SourceRef string `json:"source_ref"`
	SourceURL string `json:"source_url"`
	Tradition string `json:"tradition"`
	Note      string `json:"note"`
}

type genRhythmDocument struct {
	Schema   string             `json:"schema"`
	OK       bool               `json:"ok"`
	Name     string             `json:"name"`
	K        int                `json:"k"`
	N        int                `json:"n"`
	Rotate   int                `json:"rotate"`
	Lane     string             `json:"lane"`
	Row      string             `json:"row"`
	Grouping []int              `json:"grouping"`
	Onsets   []int              `json:"onsets"`
	IOI      []int              `json:"ioi"`
	Necklace string             `json:"necklace"`
	Timeline *genRhythmTimeline `json:"timeline"`
}

type genRhythmErrorDocument struct {
	Schema string    `json:"schema"`
	OK     bool      `json:"ok"`
	Error  jsonError `json:"error"`
}

// genRhythmCommand prints one drum lane for k onsets in n steps, or for a
// named timeline, rotated by r steps. The output needs no seed.
func genRhythmCommand(args []string, stdout io.Writer) error {
	asJSON := hasJSONFlag(args)
	err := genRhythm(args, stdout, asJSON)
	if err == nil {
		return nil
	}
	if asJSON {
		var coded *genRhythmError
		code := "usage"
		if errors.As(err, &coded) {
			code = coded.code
		}
		if writeErr := writeAgentJSON(stdout, genRhythmErrorDocument{Schema: genRhythmSchema, Error: jsonError{Code: code, Message: err.Error()}}); writeErr != nil {
			return writeErr
		}
	}
	return err
}

func genRhythm(args []string, stdout io.Writer, asJSON bool) error {
	flags := flag.NewFlagSet("gen rhythm", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.Usage = func() { fmt.Fprint(flags.Output(), genRhythmUsage) }
	onsets := flags.Int("onsets", 0, "number of onsets (k)")
	steps := flags.Int("steps", 0, "number of steps (n), 1 to 64")
	rotate := flags.Int("rotate", 0, "delay the row by this many steps")
	group := flags.String("group", "", "group sizes: one size that divides n (3), or sizes that add up to n (2+2+3)")
	lane := flags.String("lane", "bd", "drum lane name")
	timeline := flags.String("timeline", "", "id of a named timeline")
	flags.Bool("json", false, "write one JSON document")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return genRhythmUsageError(err.Error())
	}
	if flags.NArg() != 0 {
		return genRhythmUsageError(fmt.Sprintf("gen rhythm takes flags only; got %q", flags.Arg(0)))
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if !genRhythmLane.MatchString(*lane) {
		return genRhythmParam("lane %q is not a lane name; use letters, digits and _, such as bd or rs", *lane)
	}

	var (
		r     musicmath.Rhythm
		name  string
		entry *musicmath.Timeline
	)
	switch {
	case given["timeline"] && !given["onsets"] && !given["steps"]:
		tl, ok := musicmath.TimelineByID(*timeline)
		if !ok {
			return &genRhythmError{code: "unknown_timeline", message: fmt.Sprintf("CICADA-PARAM: unknown timeline %q (closest: %s); cicada theory --timelines lists them", *timeline, strings.Join(genRhythmClosest(*timeline, 3), ", "))}
		}
		entry, name, r = &tl, tl.ID, tl.Rhythm()
	case given["onsets"] && given["steps"] && !given["timeline"]:
		if *steps < 1 || *steps > musicmath.MaxSteps {
			return genRhythmParam("steps must be 1 to %d (got %d)", musicmath.MaxSteps, *steps)
		}
		if *onsets < 0 || *onsets > *steps {
			return genRhythmParam("onsets must be 0 to steps (got %d onsets in %d steps)", *onsets, *steps)
		}
		r, name = musicmath.Euclid(*onsets, *steps), fmt.Sprintf("E(%d,%d)", *onsets, *steps)
	default:
		return genRhythmUsageError("give --onsets with --steps, or --timeline")
	}
	if *rotate < 0 || *rotate >= r.N {
		return genRhythmParam("rotate must be 0 to %d (got %d)", r.N-1, *rotate)
	}
	r = r.Rotate(*rotate)
	var groups []int
	switch {
	case given["group"]:
		g, err := genRhythmParseGroups(*group, r.N)
		if err != nil {
			return err
		}
		groups = g
	case entry != nil:
		groups = entry.Groups()
	default:
		groups = genRhythmDefaultGroups(r.N)
	}

	if !asJSON {
		_, err := fmt.Fprintf(stdout, "%s: %s\n", *lane, genRhythmGroups(r.String(), groups))
		return err
	}
	document := genRhythmDocument{
		Schema: genRhythmSchema, OK: true, Name: name, K: r.K(), N: r.N, Rotate: *rotate, Lane: *lane,
		Row: r.String(), Grouping: groups, Onsets: r.Onsets(), IOI: r.IOI(), Necklace: r.Necklace().String(),
	}
	if document.IOI == nil {
		document.IOI = []int{}
	}
	if entry != nil {
		source := ""
		if entry.SourceRef != "" {
			source = entry.SourceRef + " (" + entry.SourceURL + ")"
		}
		document.Timeline = &genRhythmTimeline{ID: entry.ID, Name: entry.Name, Basis: entry.Basis, Source: source, SourceRef: entry.SourceRef, SourceURL: entry.SourceURL, Tradition: entry.Tradition, Note: entry.Note}
	}
	return writeAgentJSON(stdout, document)
}

// genRhythmDefaultGroups is the grouping of a bare k,n request: fours when 4
// divides n, else threes when 3 divides n, else one group.
func genRhythmDefaultGroups(n int) []int {
	size := n
	switch {
	case n%4 == 0:
		size = 4
	case n%3 == 0:
		size = 3
	}
	return genRhythmRepeat(size, n/size)
}

func genRhythmRepeat(size, count int) []int {
	out := make([]int, count)
	for i := range out {
		out[i] = size
	}
	return out
}

// genRhythmParseGroups reads --group: one size that divides n ("3"), or sizes
// joined by "+" that add up to n ("2+2+3").
func genRhythmParseGroups(text string, n int) ([]int, error) {
	var sizes []int
	sum := 0
	for _, part := range strings.Split(text, "+") {
		v, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || v < 1 {
			return nil, genRhythmParam("group %q must be sizes of 1 or more, such as 3 or 2+2+3", text)
		}
		sizes = append(sizes, v)
		sum += v
	}
	if len(sizes) == 1 {
		if n%sizes[0] != 0 {
			return nil, genRhythmParam("group %d does not divide steps (%d steps); use a size that divides %d or sizes that add up to %d, such as 2+2+3", sizes[0], n, n, n)
		}
		return genRhythmRepeat(sizes[0], n/sizes[0]), nil
	}
	if sum != n {
		return nil, genRhythmParam("group %q adds up to %d, not to steps (%d)", text, sum, n)
	}
	return sizes, nil
}

// genRhythmGroups writes a row cut into the given group sizes, with a space
// between groups. Spaces are cosmetic in a drum row.
func genRhythmGroups(row string, groups []int) string {
	parts := make([]string, 0, len(groups))
	at := 0
	for _, g := range groups {
		parts = append(parts, row[at:at+g])
		at += g
	}
	return strings.Join(parts, " ")
}

// genRhythmClosest lists the n ids nearest to name by edit distance; an id
// that contains name, or that name contains, counts as distance 0.
func genRhythmClosest(name string, n int) []string {
	type scored struct {
		id    string
		score int
	}
	var all []scored
	lower := strings.ToLower(name)
	for _, t := range musicmath.Timelines() {
		d := genRhythmEditDistance(lower, t.ID)
		if lower != "" && (strings.Contains(t.ID, lower) || strings.Contains(lower, t.ID)) {
			d = 0
		}
		all = append(all, scored{t.ID, d})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score < all[j].score
		}
		return all[i].id < all[j].id
	})
	if len(all) > n {
		all = all[:n]
	}
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = s.id
	}
	return out
}

// genRhythmEditDistance is the Levenshtein distance of two strings.
func genRhythmEditDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
