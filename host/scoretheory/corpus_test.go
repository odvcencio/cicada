package scoretheory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The corpus: every score under examples/ that compiles and every
// style starter. Each score is read in profile loop, the default, which is the
// profile a starter has until its card names another; voices
// and modal are read for the log only.
//
// Rules the test enforces (design step 2):
//  1. A starter has no warn, unless the pair (file, code) is in
//     testdata/corpus-allow.json with a sentence of reason; a listed pair
//     that no longer fires fails.
//  2. A warn code fires on at most 5 % of the corpus scores.
//  3. An info code fires on at most 15 % of the corpus scores.
//  4. Every code fires on its own fixture in testdata/findings.
//
// The 5 % and 15 % are this test's choice; the adjusting rule when a code
// fails is design step 3 (thresholds.go lists the steps).

const (
	warnShareMax = 5  // percent of corpus scores
	infoShareMax = 15 // percent of corpus scores
)

type corpusScore struct {
	rel     string
	starter bool
	gen     bool
	reports map[string]*Report
}

// readCorpus reads every corpus score once per profile and returns them with
// the number of files that did not compile (and so are not in the corpus).
func readCorpus(t testing.TB, profiles ...string) (scores []*corpusScore, skipped int) {
	t.Helper()
	root := repoRoot()
	for _, path := range walkScores(t) {
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		starter := strings.HasPrefix(rel, "internal/styles/cards/styles/") && strings.HasSuffix(rel, "/starter.cicada")
		if strings.HasPrefix(rel, "internal/") && !starter {
			continue
		}
		score, p, ok := loadFile(t, path)
		if !ok {
			skipped++
			continue
		}
		cs := &corpusScore{rel: rel, starter: starter, gen: strings.HasPrefix(rel, "examples/gen/"), reports: map[string]*Report{}}
		for _, profile := range profiles {
			r, err := ReadProject(score, p, Options{Profile: profile})
			if err != nil {
				t.Errorf("%s (%s): %v", rel, profile, err)
				continue
			}
			cs.reports[profile] = r
		}
		scores = append(scores, cs)
	}
	return scores, skipped
}

// codeRow is the firing of one code over a group of scores.
type codeRow struct {
	code, severity string
	scores         int // scores where the code fires
	findings       int
	top            []string
}

// codeRows counts, for one profile, the firing of every code the profile
// makes, over the scores that pass keep.
func codeRows(scores []*corpusScore, profile string, keep func(*corpusScore) bool) (rows []codeRow, read int) {
	per := map[string]map[string]int{}
	for _, cs := range scores {
		r := cs.reports[profile]
		if r == nil || !keep(cs) {
			continue
		}
		read++
		for _, f := range r.Findings {
			if per[f.Code] == nil {
				per[f.Code] = map[string]int{}
			}
			per[f.Code][cs.rel]++
		}
	}
	for _, c := range Codes() {
		severity := codeSeverity(c.Code, profile)
		if severity == SeverityOff {
			continue
		}
		row := codeRow{code: c.Code, severity: severity, scores: len(per[c.Code])}
		type kv struct {
			file string
			n    int
		}
		var files []kv
		for file, n := range per[c.Code] {
			row.findings += n
			files = append(files, kv{file, n})
		}
		sort.Slice(files, func(i, j int) bool {
			return files[i].n > files[j].n || files[i].n == files[j].n && files[i].file < files[j].file
		})
		for i := 0; i < len(files) && i < 3; i++ {
			row.top = append(row.top, fmt.Sprintf("%s %d", files[i].file, files[i].n))
		}
		rows = append(rows, row)
	}
	return rows, read
}

func share(n, of int) string {
	if of == 0 {
		return "0"
	}
	tenths := 1000 * n / of
	return fmt.Sprintf("%d.%d %%", tenths/10, tenths%10)
}

// thresholdInForce is the limit a code is held to, as the table of codes says
// it.
func thresholdInForce(code string) string {
	for _, c := range Codes() {
		if c.Code == code {
			return c.Threshold
		}
	}
	return ""
}

func basisOf(code string) string {
	for _, c := range Codes() {
		if c.Code == code {
			return c.Source + ": " + c.SourceRef
		}
	}
	return ""
}

func mostFindings(scores []*corpusScore, profile string, n int, keep func(*corpusScore) bool) []string {
	type kv struct {
		file  string
		count int
	}
	var list []kv
	for _, cs := range scores {
		if r := cs.reports[profile]; r != nil && len(r.Findings) > 0 && keep(cs) {
			list = append(list, kv{cs.rel, len(r.Findings)})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].count > list[j].count || list[i].count == list[j].count && list[i].file < list[j].file
	})
	var out []string
	for i := 0; i < len(list) && i < n; i++ {
		out = append(out, fmt.Sprintf("%s %d", list[i].file, list[i].count))
	}
	return out
}

type allowList struct {
	Allow []struct {
		File   string `json:"file"`
		Code   string `json:"code"`
		Reason string `json:"reason"`
	} `json:"allow"`
}

func loadAllow(t testing.TB) allowList {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "corpus-allow.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list allowList
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	for _, a := range list.Allow {
		if a.File == "" || a.Code == "" || strings.TrimSpace(a.Reason) == "" {
			t.Fatalf("corpus-allow.json: every entry needs file, code and a reason: %+v", a)
		}
	}
	return list
}

func TestCorpusReadsEveryScore(t *testing.T) {
	scores, skipped := readCorpus(t, ProfileLoop, ProfileVoices, ProfileModal, ProfileNone)
	if len(scores) == 0 {
		t.Fatal("the corpus is empty")
	}
	for _, cs := range scores {
		if f := cs.reports[ProfileNone].Findings; len(f) != 0 {
			t.Errorf("%s: profile none made %d findings", cs.rel, len(f))
		}
	}
	t.Logf("%d corpus scores read in four profiles; %d files do not compile and are not in the corpus", len(scores), skipped)
}

// pitchFixture and the rhythm fixtures: the profile and options each code's
// fixture is read with.
func fixtureOptions(code string) Options {
	switch code {
	case "timeline_broken", "timeline_rotated":
		return sonDecl("son-clave-3-2")
	}
	if profile, ok := pitchFixtures[code]; ok {
		return Options{Profile: profile}
	}
	return Options{}
}

func TestCorpusFindingRates(t *testing.T) {
	scores, _ := readCorpus(t, ProfileLoop, ProfileVoices, ProfileModal)
	all := func(*corpusScore) bool { return true }
	rows, read := codeRows(scores, ProfileLoop, all)
	t.Logf("corpus: %d scores read in profile loop", read)
	for _, row := range rows {
		t.Logf("loop %-22s %-4s fires on %3d scores (%s), %4d findings; most: %s", row.code, row.severity, row.scores, share(row.scores, read), row.findings, strings.Join(row.top, "; "))
	}
	t.Logf("loop, most findings: %s", strings.Join(mostFindings(scores, ProfileLoop, 5, all), "; "))

	// Rule 2 and 3.
	for _, row := range rows {
		limit := infoShareMax
		if row.severity == SeverityWarn {
			limit = warnShareMax
		}
		if 100*row.scores > limit*read {
			t.Errorf("%s (%s) fires on %d of %d scores (%s), over %d %%", row.code, row.severity, row.scores, read, share(row.scores, read), limit)
		}
	}

	// Rule 1.
	allow := loadAllow(t)
	listed := map[[2]string]bool{}
	for _, a := range allow.Allow {
		listed[[2]string{a.File, a.Code}] = false
	}
	for _, cs := range scores {
		if !cs.starter {
			continue
		}
		for _, f := range cs.reports[ProfileLoop].Findings {
			if f.Severity != SeverityWarn {
				continue
			}
			key := [2]string{cs.rel, f.Code}
			if _, ok := listed[key]; !ok {
				t.Errorf("starter %s has a warn %s not in testdata/corpus-allow.json: %s", cs.rel, f.Code, f.Message)
				continue
			}
			listed[key] = true
		}
	}
	for key, fired := range listed {
		if !fired {
			t.Errorf("corpus-allow.json lists %s %s, which no longer fires; remove it", key[0], key[1])
		}
	}

	// The other profiles and the generated scores are reported, not enforced.
	for _, profile := range []string{ProfileVoices, ProfileModal} {
		prows, pread := codeRows(scores, profile, all)
		for _, row := range prows {
			t.Logf("%s %-24s %-4s fires on %3d scores (%s), %4d findings", profile, row.code, row.severity, row.scores, share(row.scores, pread), row.findings)
		}
	}
	grows, gread := codeRows(scores, ProfileLoop, func(cs *corpusScore) bool { return cs.gen })
	for _, row := range grows {
		t.Logf("examples/gen (%d scores, loop) %-22s %-4s fires on %3d scores (%s), %4d findings", gread, row.code, row.severity, row.scores, share(row.scores, gread), row.findings)
	}
	t.Logf("examples/gen, most findings: %s", strings.Join(mostFindings(scores, ProfileLoop, 5, func(cs *corpusScore) bool { return cs.gen }), "; "))

	t.Log(measuredTable(scores, read))
}

// measuredTable is the table the manual carries: for the loop profile, every
// code it makes, how many corpus scores it fires on, and the threshold in
// force.
func measuredTable(scores []*corpusScore, read int) string {
	rows, _ := codeRows(scores, ProfileLoop, func(*corpusScore) bool { return true })
	var b strings.Builder
	fmt.Fprintf(&b, "\nMeasured (profile loop, %d scores):\n\n| Code | Severity | Scores where it fires | Share | Threshold in force | Basis |\n| --- | --- | --- | --- | --- | --- |\n", read)
	for _, row := range rows {
		fmt.Fprintf(&b, "| `%s` | %s | %d | %s | %s | %s |\n", row.code, row.severity, row.scores, share(row.scores, read), thresholdInForce(row.code), basisOf(row.code))
	}
	return b.String()
}

// Every code fires on its own fixture (rule 4).
func TestCorpusEveryCodeFiresOnItsFixture(t *testing.T) {
	for _, c := range Codes() {
		if c.Severity == severity(SeverityOff, SeverityOff, SeverityOff) {
			t.Logf("code %s is off in every profile: its measure is a fact, and it is not held to a fixture", c.Code)
			continue
		}
		path := filepath.Join("testdata", "findings", c.Code+".cicada")
		o := fixtureOptions(c.Code)
		r := mustRead(t, path, o)
		fired := false
		for _, f := range r.Findings {
			fired = fired || f.Code == c.Code
		}
		if !fired {
			t.Errorf("code %s does not fire on %s", c.Code, path)
		}
	}
}

// enableJumpFindings turns the voicing_jump finding back on for one test, with
// the first step of its threshold (6): the code is off by the adjusting rule
// (see jumpExcess), and its repairs are still tested.
func enableJumpFindings(t testing.TB) {
	t.Helper()
	row := -1
	for i := range codeTable {
		if codeTable[i].Code == "voicing_jump" {
			row = i
		}
	}
	saved, excess := codeTable[row], jumpExcess
	codeTable[row].Severity = severity("info", "warn", SeverityOff)
	jumpExcess = 6
	t.Cleanup(func() { codeTable[row], jumpExcess = saved, excess })
}

// TestCorpusSweep tries each step of a threshold and logs the table; it runs
// only when CICADA_THEORY_SWEEP is set. The adjusting rule moves one step at
// a time and stops at the first step under the limit.
func TestCorpusSweep(t *testing.T) {
	if os.Getenv("CICADA_THEORY_SWEEP") == "" {
		t.Skip("set CICADA_THEORY_SWEEP=1 to sweep jumpExcess")
	}
	enableJumpFindings(t)
	for _, step := range []int{6, 8, 10, 12} {
		jumpExcess = step
		scores, _ := readCorpus(t, ProfileLoop, ProfileVoices)
		for _, profile := range []string{ProfileLoop, ProfileVoices} {
			rows, read := codeRows(scores, profile, func(*corpusScore) bool { return true })
			for _, row := range rows {
				if row.code == "voicing_jump" {
					t.Logf("jumpExcess %2d %s: voicing_jump %s fires on %d of %d scores (%s), %d findings", step, profile, row.severity, row.scores, read, share(row.scores, read), row.findings)
				}
			}
		}
	}
	_ = strconv.Itoa
}
