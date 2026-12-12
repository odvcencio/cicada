package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoretheory"
	"m31labs.dev/cicada/project"
)

// The manual page docs/manual/theory.md carries tables and transcripts that
// the binary produces. These tests keep the page equal to the binary:
//
//   - TestTheoryManualListsEveryCode: the table of codes equals
//     cicada theory --codes.
//   - TestTheoryManualListsEveryTimeline: the table of named rhythms equals
//     cicada theory --timelines.
//   - TestTheoryManualTranscripts: every block under a theory-run or gen-run
//     marker is what the command prints.
//   - TestTheoryManualMeasuredTable: the measured tables equal what a read of
//     the repository's own scores gives.
//
// CICADA_UPDATE_THEORY_DOC=1 rewrites the generated blocks (transcripts,
// the table of named rhythms and the measured tables) in place.

const theoryManualPath = "docs/manual/theory.md"

// generatedPages are the pages that carry generated blocks.
var generatedPages = []string{theoryManualPath, "docs/manual/styles.md"}

func pageText(t testing.TB, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func theoryManualText(t testing.TB) string {
	t.Helper()
	return pageText(t, theoryManualPath)
}

// manualTable returns the cells of each row of the first table after the
// heading line, without the header and the rule.
func manualTable(t testing.TB, text, heading string) [][]string {
	t.Helper()
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) != heading {
		i++
	}
	if i == len(lines) {
		t.Fatalf("%s has no heading %q", theoryManualPath, heading)
	}
	for i < len(lines) && !strings.HasPrefix(lines[i], "|") {
		i++
	}
	i += 2 // the header and the rule
	var rows [][]string
	for ; i < len(lines) && strings.HasPrefix(lines[i], "|"); i++ {
		rows = append(rows, tableCells(lines[i]))
	}
	return rows
}

func tableCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(strings.TrimSuffix(line, "|"), "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func unquote(s string) string { return strings.Trim(s, "`") }

func theoryJSON(t testing.TB, v any, args ...string) {
	t.Helper()
	code, out, errs := runTheory(args...)
	if code != 0 {
		t.Fatalf("cicada theory %s: exit %d: %s", strings.Join(args, " "), code, errs)
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatal(err)
	}
}

func TestTheoryManualListsEveryCode(t *testing.T) {
	var document struct {
		Codes []struct {
			Code      string            `json:"code"`
			Severity  map[string]string `json:"severity"`
			Threshold string            `json:"threshold"`
			Source    string            `json:"source"`
		} `json:"codes"`
	}
	theoryJSON(t, &document, "--codes", "--json")
	rows := manualTable(t, theoryManualText(t), "## The finding codes")
	if len(rows) != len(document.Codes) {
		t.Fatalf("the page's table has %d codes, cicada theory --codes has %d", len(rows), len(document.Codes))
	}
	for i, code := range document.Codes {
		row := rows[i]
		if len(row) != 8 {
			t.Fatalf("row %d of the table of codes has %d cells, want 8 (code, tests, loop, voices, modal, threshold, basis, repairs): %v", i+1, len(row), row)
		}
		if unquote(row[0]) != code.Code {
			t.Errorf("row %d is %s, the command's code %d is %s", i+1, row[0], i+1, code.Code)
			continue
		}
		for k, profile := range []string{"loop", "voices", "modal"} {
			if row[2+k] != code.Severity[profile] {
				t.Errorf("%s in profile %s: the page says %q, the command says %q", code.Code, profile, row[2+k], code.Severity[profile])
			}
		}
		if code.Severity["none"] != "off" {
			t.Errorf("%s is %q in profile none; the page says every code is off there", code.Code, code.Severity["none"])
		}
		if row[5] != code.Threshold {
			t.Errorf("%s threshold: the page says %q, the command says %q", code.Code, row[5], code.Threshold)
		}
		if kind, _, _ := strings.Cut(row[6], ":"); kind != code.Source {
			t.Errorf("%s basis: the page starts %q, the command says %q", code.Code, kind, code.Source)
		}
		if strings.TrimSpace(row[7]) == "" {
			t.Errorf("%s has no repairs cell", code.Code)
		}
	}
}

// euclidCell writes how a rhythm relates to its Euclidean rhythm, as the
// command's own listing does.
func euclidCell(is bool, k, n, distance, rotation int) string {
	if is {
		if rotation > 0 {
			return fmt.Sprintf("E(%d,%d) delayed %d", k, n, rotation)
		}
		return fmt.Sprintf("E(%d,%d)", k, n)
	}
	return fmt.Sprintf("not Euclidean, %d from E(%d,%d)", distance, k, n)
}

type timelineEntry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Row       string `json:"row"`
	Source    string `json:"source"`
	SourceRef string `json:"source_ref"`
	Euclid    struct {
		K        int  `json:"k"`
		N        int  `json:"n"`
		Is       bool `json:"is"`
		Distance int  `json:"distance"`
		Rotation int  `json:"rotation"`
	} `json:"euclid"`
}

func timelineRows(t testing.TB) []string {
	t.Helper()
	var document struct {
		Timelines []timelineEntry `json:"timelines"`
	}
	theoryJSON(t, &document, "--timelines", "--json")
	var rows []string
	for _, e := range document.Timelines {
		rows = append(rows, fmt.Sprintf("| `%s` | `%s` | %s | %s | %s | %s |", e.ID, e.Row, e.Name, e.Source, e.SourceRef,
			euclidCell(e.Euclid.Is, e.Euclid.K, e.Euclid.N, e.Euclid.Distance, e.Euclid.Rotation)))
	}
	return rows
}

func TestTheoryManualListsEveryTimeline(t *testing.T) {
	var document struct {
		Timelines []timelineEntry `json:"timelines"`
	}
	theoryJSON(t, &document, "--timelines", "--json")
	rows := manualTable(t, theoryManualText(t), "## The named rhythms")
	if len(rows) != len(document.Timelines) {
		t.Fatalf("the page's table has %d rhythms, cicada theory --timelines has %d", len(rows), len(document.Timelines))
	}
	generated := timelineRows(t)
	for i := range document.Timelines {
		want := tableCells(generated[i])
		if strings.Join(rows[i], " | ") != strings.Join(want, " | ") {
			t.Errorf("row %d: the page has %v, the command gives %v", i+1, rows[i], want)
		}
	}
}

// ---- transcripts ----

var (
	runMarker   = regexp.MustCompile(`^<!-- (theory-run|gen-run): (.*) -->$`)
	tableMarker = regexp.MustCompile(`^<!-- theory-(timelines|measured|jump-sweep)(?:: .*)? -->$`)
	fenceLine   = regexp.MustCompile("^```")
)

// theoryTranscript runs one marker and returns the block's lines. A theory-run
// marker is `<repo path of the score> [flags] [| sections: <names>]`; the
// command runs in the score's folder, as a reader would run it. A gen-run
// marker is the arguments of cicada gen rhythm.
func theoryTranscript(t testing.TB, kind, spec string) []string {
	t.Helper()
	spec = strings.TrimSpace(spec)
	if kind == "gen-run" {
		var out bytes.Buffer
		args := strings.Fields(spec)
		if err := genRhythmCommand(args, &out); err != nil {
			t.Fatalf("gen rhythm %s: %v", spec, err)
		}
		return append([]string{"$ cicada gen rhythm " + spec}, strings.Split(strings.TrimRight(out.String(), "\n"), "\n")...)
	}
	spec, match, _ := strings.Cut(spec, " | match: ")
	spec, sections, _ := strings.Cut(spec, " | sections: ")
	fields := strings.Fields(spec)
	score := filepath.Join(repositoryRoot(), filepath.FromSlash(fields[0]))
	t.Chdir(filepath.Dir(score))
	args := append([]string{filepath.Base(score)}, fields[1:]...)
	code, out, errs := runTheory(args...)
	if code != 0 {
		t.Fatalf("cicada theory %s: exit %d: %s", spec, code, errs)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	block := []string{"$ cicada theory " + strings.Join(args, " ")}
	if sections == "" {
		return append(block, keepMatching(lines, match)...)
	}
	var picked []string
	for _, name := range strings.Fields(sections) {
		if name == "first" {
			picked = append(picked, lines[0])
			continue
		}
		found := false
		for i, line := range lines {
			if line != name {
				continue
			}
			found = true
			picked = append(picked, line)
			for _, next := range lines[i+1:] {
				if !strings.HasPrefix(next, " ") {
					break
				}
				picked = append(picked, next)
			}
			break
		}
		if !found {
			t.Fatalf("cicada theory %s prints no section %q", spec, name)
		}
	}
	return append(block, keepMatching(picked, match)...)
}

// keepMatching keeps the lines that hold match, and the section headings and
// the first line, which hold no indent. With no match it keeps every line.
func keepMatching(lines []string, match string) []string {
	if match == "" {
		return lines
	}
	var out []string
	for _, line := range lines {
		if !strings.HasPrefix(line, " ") || strings.Contains(line, match) {
			out = append(out, line)
		}
	}
	return out
}

// regenerate rebuilds every generated block of the page: the blocks after a
// run marker, the table after a timelines marker and the tables after a
// measured or jump-sweep marker.
func regenerate(t testing.TB, text string) string {
	t.Helper()
	lines := strings.Split(text, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		trimmed := strings.TrimSpace(line)
		if m := runMarker.FindStringSubmatch(trimmed); m != nil {
			block := theoryTranscript(t, m[1], m[2])
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
				out = append(out, lines[j])
				j++
			}
			if j >= len(lines) || !fenceLine.MatchString(lines[j]) {
				t.Fatalf("a run marker (line %d) must be followed by a fenced block", i+1)
			}
			out = append(out, lines[j])
			end := j + 1
			for end < len(lines) && !fenceLine.MatchString(lines[end]) {
				end++
			}
			out = append(out, block...)
			out = append(out, lines[end])
			i = end
			continue
		}
		if m := tableMarker.FindStringSubmatch(trimmed); m != nil {
			var header, body []string
			switch m[1] {
			case "timelines":
				header = []string{"| Id | Row | Name | Basis | Source | Euclidean |", "| --- | --- | --- | --- | --- | --- |"}
				body = timelineRows(t)
			case "measured":
				n, rows := measuredRows(t)
				out[len(out)-1] = fmt.Sprintf("<!-- theory-measured: %d scores -->", n)
				header = []string{"| Code | Severity | Scores where it fires | Share | Threshold in force |", "| --- | --- | --- | --- | --- |"}
				body = rows
			case "jump-sweep":
				_, rows := jumpSweepRows(t)
				header = []string{"| Least excess that counts | Scores where it fires | Share |", "| --- | --- | --- |"}
				body = rows
			}
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
				out = append(out, lines[j])
				j++
			}
			if j >= len(lines) || !strings.HasPrefix(lines[j], "|") {
				t.Fatalf("a table marker (line %d) must be followed by a table", i+1)
			}
			end := j
			for end < len(lines) && strings.HasPrefix(lines[end], "|") {
				end++
			}
			out = append(out, header...)
			out = append(out, body...)
			i = end - 1
		}
	}
	return strings.Join(out, "\n")
}

func updateTheoryDoc() bool { return os.Getenv("CICADA_UPDATE_THEORY_DOC") == "1" }

// checkGenerated fails when the page differs from what regenerate gives, or
// rewrites the page when CICADA_UPDATE_THEORY_DOC=1.
func checkGenerated(t *testing.T) {
	t.Helper()
	for _, page := range generatedPages {
		text := pageText(t, page)
		want := regenerate(t, text)
		if want == text {
			continue
		}
		if updateTheoryDoc() {
			if err := os.WriteFile(filepath.Join(repositoryRoot(), filepath.FromSlash(page)), []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, expect := strings.Split(text, "\n"), strings.Split(want, "\n")
		for i := 0; i < len(got) && i < len(expect); i++ {
			if got[i] != expect[i] {
				t.Fatalf("%s:%d differs from the binary (CICADA_UPDATE_THEORY_DOC=1 go test ./cmd/cicada -run TestTheoryManual rewrites it):\npage:   %s\nbinary: %s", page, i+1, got[i], expect[i])
			}
		}
		t.Fatalf("%s has %d lines, the binary gives %d (CICADA_UPDATE_THEORY_DOC=1 rewrites it)", page, len(got), len(expect))
	}
}

func TestTheoryManualTranscripts(t *testing.T) { checkGenerated(t) }

// ---- the repository's own scores ----

// corpusReport is one score of the repository, read in profile loop.
type corpusReport struct {
	rel    string
	report *scoretheory.Report
}

// readTheoryCorpus reads every score under examples/ and every style
// starter that compiles, in profile loop: the corpus the measured table
// counts (host/scoretheory's TestCorpusFindingRates reads the same set).
func readTheoryCorpus(t testing.TB) []corpusReport {
	t.Helper()
	root := repositoryRoot()
	var paths []string
	for _, dir := range []string{"examples", filepath.Join("internal", "styles", "cards", "styles")} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".cicada") {
				paths = append(paths, path)
			}
			return nil
		})
	}
	sort.Strings(paths)
	var corpus []corpusReport
	for _, path := range paths {
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		starter := strings.HasPrefix(rel, "internal/styles/cards/styles/") && strings.HasSuffix(rel, "/starter.cicada")
		if strings.HasPrefix(rel, "internal/") && !starter {
			continue
		}
		sources, err := project.ReadSources(path, nil)
		if err != nil {
			continue
		}
		score, diagnostics := sources.Parse()
		bad := false
		for _, d := range diagnostics {
			bad = bad || d.Severity == "error"
		}
		if bad {
			continue
		}
		p, _ := project.FromScore(score)
		if p == nil {
			continue
		}
		report, err := scoretheory.ReadProject(score, p, scoretheory.Options{Profile: scoretheory.ProfileLoop})
		if err != nil {
			continue
		}
		corpus = append(corpus, corpusReport{rel, report})
	}
	return corpus
}

func theoryShare(n, of int) string {
	if of == 0 {
		return "0"
	}
	tenths := 1000 * n / of
	return fmt.Sprintf("%d.%d %%", tenths/10, tenths%10)
}

var theoryCorpusCache []corpusReport

func theoryCorpus(t testing.TB) []corpusReport {
	if theoryCorpusCache == nil {
		theoryCorpusCache = readTheoryCorpus(t)
	}
	return theoryCorpusCache
}

// measuredRows counts, for every code that the loop profile makes, how many
// scores have a finding of it.
func measuredRows(t testing.TB) (int, []string) {
	t.Helper()
	corpus := theoryCorpus(t)
	var document struct {
		Codes []struct {
			Code      string            `json:"code"`
			Severity  map[string]string `json:"severity"`
			Threshold string            `json:"threshold"`
		} `json:"codes"`
	}
	theoryJSON(t, &document, "--codes", "--json")
	var rows []string
	for _, code := range document.Codes {
		severity := code.Severity["loop"]
		if severity == "off" {
			continue
		}
		scores := 0
		for _, c := range corpus {
			for _, f := range c.report.Findings {
				if f.Code == code.Code {
					scores++
					break
				}
			}
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s | %d | %s | %s |", code.Code, severity, scores, theoryShare(scores, len(corpus)), code.Threshold))
	}
	return len(corpus), rows
}

// jumpSweepRows counts, for each least excess that voicing_jump was tried at,
// the scores with a connected progression that is not planing and moves that
// far or farther than it needs: the rule of the code, which is now off.
func jumpSweepRows(t testing.TB) (int, []string) {
	t.Helper()
	corpus := theoryCorpus(t)
	var rows []string
	for _, step := range []int{6, 8, 10, 12} {
		scores := 0
		for _, c := range corpus {
			for _, p := range c.report.Progressions {
				if p.Connected && !p.Planing && p.Excess >= step {
					scores++
					break
				}
			}
		}
		rows = append(rows, fmt.Sprintf("| %d semitones | %d | %s |", step, scores, theoryShare(scores, len(corpus))))
	}
	return len(corpus), rows
}

func TestTheoryManualMeasuredTable(t *testing.T) {
	checkGenerated(t)
	// The page's rows hold the numbers of the corpus now; also check the
	// numbers are not empty and the count matches the text of the page.
	n, rows := measuredRows(t)
	if n < 200 {
		t.Fatalf("the corpus has only %d scores", n)
	}
	page := manualTable(t, theoryManualText(t), "## Measured")
	if len(page) != len(rows) {
		t.Fatalf("the page's measured table has %d rows, the corpus gives %d", len(page), len(rows))
	}
	for i := range rows {
		if strings.Join(page[i], " | ") != strings.Join(tableCells(rows[i]), " | ") {
			t.Errorf("measured row %d: the page has %v, the corpus gives %v", i+1, page[i], tableCells(rows[i]))
		}
	}
	if !strings.Contains(theoryManualText(t), fmt.Sprintf("<!-- theory-measured: %d scores -->", n)) {
		t.Errorf("the page does not state that %d scores were read", n)
	}
}
