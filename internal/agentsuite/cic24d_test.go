package agentsuite

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// cic24dRule is the contract's three-sentence agent rule, word for word.
const cic24dRule = "Give each write a fresh `request_id` and save the full request. On no reply, `publication_busy`, `recovered`, `read` or `write`, retry unchanged up to three times with backoff. Count `committed` even after Undo, fix `refused` with a new ID and stop on any unresolved outcome."

var cic24dHex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// cic24dID returns a fresh request id (32 lowercase hex characters) for one
// logical write in a test, derived from randomness so ids never collide.
func cic24dID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

// cic24dNextGeneration increments a decimal generation string.
func cic24dNextGeneration(t *testing.T, generation string) string {
	t.Helper()
	n, err := strconv.Atoi(generation)
	if err != nil {
		t.Fatalf("generation %q is not decimal: %v", generation, err)
	}
	return strconv.Itoa(n + 1)
}

// TestCic24dPagesStateTheRequestRule requires the three manual pages each
// carry the contract's rule verbatim, the outcome table, and no instruction
// to infer success from revision_after, score text or operation_id.
func TestCic24dPagesStateTheRequestRule(t *testing.T) {
	pages := []string{"../../docs/manual/agent-quickstart.md", "../../docs/manual/agents.md", "../../docs/manual/editors.md"}
	forbidden := []string{
		"Resend a write that did not return ok unchanged, with the same revision",
		"Never put a new revision on a resend",
		"if it equals the revision_after your preview reported, your edit is in",
		"your edit is in",
		"never takes two Undo steps",
		"Never decide from an `operation_id`",
		"retry it if still wanted",
	}
	for _, page := range pages {
		data, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(strings.Fields(string(data)), " ")
		if !strings.Contains(joined, cic24dRule) {
			t.Errorf("%s does not state the three-sentence rule word for word", page)
		}
		for _, banned := range forbidden {
			if strings.Contains(joined, banned) {
				t.Errorf("%s still says %q", page, banned)
			}
		}
		for _, term := range []string{"`request_id`", "`revision`", "`source_revision`", "`generation`", "`generation_after`", "`replayed`", "`committed`", "`unchanged`", "`refused`", "`unknown`", "`conflict`", "`request_id_conflict`", "`recovery_conflict`", "`revision_mismatch`", "--request-id", "--generation"} {
			if !strings.Contains(string(data), term) {
				t.Errorf("%s does not name %s", page, term)
			}
		}
	}
	// The quick start's edit.json example carries all four write fields.
	quick, err := os.ReadFile(pages[0])
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(quick), "<!-- agent-example-file: edit.json -->")
	if !found {
		t.Fatal("the quick start has no edit.json example")
	}
	fence := strings.Repeat("`", 3)
	_, body, _ := strings.Cut(after, fence)
	body, _, _ = strings.Cut(body, "\n"+fence)
	var envelope map[string]any
	if err := json.Unmarshal([]byte(body[strings.Index(body, "\n")+1:]), &envelope); err != nil {
		t.Fatalf("the quick start's edit.json: %v", err)
	}
	if id, _ := envelope["request_id"].(string); !cic24dHex32.MatchString(id) {
		t.Errorf("the quick start's edit.json request_id %q is not 32 lowercase hex characters", id)
	}
	for _, field := range []string{"revision", "source_revision", "generation"} {
		if value, _ := envelope[field].(string); value == "" {
			t.Errorf("the quick start's edit.json lacks %s", field)
		}
	}
	if !strings.Contains(string(quick), "--undo") || !strings.Contains(string(quick), "--redo") {
		t.Error("the quick start does not name the undo/redo writes and their flags")
	}
}

// cic24dDoc is the write receipt the loop branches on.
type cic24dDoc struct {
	OK                bool   `json:"ok"`
	Outcome           string `json:"outcome"`
	RequestID         string `json:"request_id"`
	Replayed          bool   `json:"replayed"`
	Written           bool   `json:"written"`
	Generation        string `json:"generation"`
	GenerationAfter   string `json:"generation_after"`
	CurrentGeneration string `json:"current_generation"`
	Error             *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type cic24dCheck struct {
	Scores []struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
	} `json:"scores"`
}

// TestCic24dResendReplaysAndStaleRefuses drives the resendable-write rule
// literally against the binary: a fresh id per logical write (the four
// preconditions come from cicada check), an identical resend replays the
// stored receipt and writes nothing (even for undo), and a fresh id carrying
// stale preconditions is refused with revision_mismatch.
func TestCic24dResendReplaysAndStaleRefuses(t *testing.T) {
	bin := os.Getenv("CICADA_BIN")
	if bin == "" {
		if os.Getenv("CICADA_AGENT_SUITE") == "1" {
			t.Fatal("CICADA_AGENT_SUITE=1 needs CICADA_BIN, the built cicada binary")
		}
		t.Skip("set CICADA_BIN to the built binary; make test-agent-surface does")
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	withTelemetry(t)
	dir := t.TempDir()
	if _, code := cicada(t, bin, dir, "new", "demo"); code != 0 {
		t.Fatal("cicada new demo failed")
	}
	dir = filepath.Join(dir, "demo")
	score := "cicada 2\ntempo 120\nkey a minor\ntrack bass acid { cutoff = 700Hz }\ntrack drums drums {}\npattern line { 1 . 1 . 5, . 1 . 1 . 1 . 3 . 5, - }\npattern beat drums {\n  bd: X... .... X... ..x.\n  sd: .... X... .... X...\n}\nscene verse { drums = beat bass = line }\nsong { verse*2 }\n"
	if err := os.WriteFile(filepath.Join(dir, "main.cicada"), []byte(score), 0o644); err != nil {
		t.Fatal(err)
	}
	state := func() (revision, source, generation string) {
		var check cic24dCheck
		stdout, code := cicada(t, bin, dir, "check", "--json", "main.cicada")
		decode(t, "check --json", stdout, &check)
		if code != 0 || len(check.Scores) != 1 || check.Scores[0].Revision == "" || check.Scores[0].SourceRevision == "" || check.Scores[0].Generation == "" {
			t.Fatalf("check --json: exit %d %+v", code, check)
		}
		return check.Scores[0].Revision, check.Scores[0].SourceRevision, check.Scores[0].Generation
	}
	writeEnvelope := func(revision, source, generation, id string) []byte {
		envelope := map[string]any{
			"version":         1,
			"request_id":      id,
			"revision":        revision,
			"source_revision": source,
			"generation":      generation,
			"intents":         []any{map[string]any{"kind": "setparam", "entity": "param:bass.level", "value": "6dB"}},
		}
		data, err := json.Marshal(envelope)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "edit.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		return data
	}
	apply := func(args ...string) (cic24dDoc, int) {
		var doc cic24dDoc
		stdout, code := cicada(t, bin, dir, args...)
		decode(t, "apply --json", stdout, &doc)
		return doc, code
	}
	readScore := func() string {
		data, err := os.ReadFile(filepath.Join(dir, "main.cicada"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	revision, source, generation := state()
	id := cic24dID(t)
	writeEnvelope(revision, source, generation, id)
	// A preview takes no preconditions and writes nothing.
	if doc, code := apply("apply", "main.cicada", "edit.json", "--json"); code != 0 || !doc.OK || doc.Written {
		t.Fatalf("apply preview: exit %d %+v", code, doc)
	}
	doc, code := apply("apply", "main.cicada", "edit.json", "--write", "--json")
	if code != 0 || !doc.OK || doc.Outcome != "committed" || !doc.Written || doc.Replayed || doc.RequestID != id || doc.GenerationAfter != cic24dNextGeneration(t, generation) {
		t.Fatalf("apply --write: exit %d %+v", code, doc)
	}
	afterWrite := readScore()
	afterGeneration := doc.GenerationAfter

	// Resending the identical request replays the receipt: committed counts
	// even though the preconditions are now stale, and nothing is written.
	doc, code = apply("apply", "main.cicada", "edit.json", "--write", "--json")
	if code != 0 || !doc.OK || doc.Outcome != "committed" || !doc.Replayed || doc.Written || doc.GenerationAfter != afterGeneration || readScore() != afterWrite {
		t.Fatalf("resent apply: exit %d %+v", code, doc)
	}
	if doc.CurrentGeneration != "" && doc.CurrentGeneration != afterGeneration {
		t.Fatalf("resent apply: current_generation %q, want %q", doc.CurrentGeneration, afterGeneration)
	}

	// A fresh id carrying the stale preconditions is refused, not replayed.
	writeEnvelope(revision, source, generation, cic24dID(t))
	doc, code = apply("apply", "main.cicada", "edit.json", "--write", "--json")
	if code == 0 || doc.OK || doc.Outcome != "refused" || doc.Error == nil || doc.Error.Code != "revision_mismatch" || readScore() != afterWrite {
		t.Fatalf("stale fresh-id apply: exit %d %+v", code, doc)
	}

	// Undo is a write with its own fresh id; resending it replays instead of
	// taking a second Undo step.
	revision, source, generation = state()
	undoID := cic24dID(t)
	undoArgs := []string{"apply", "main.cicada", "--undo", "--write", "--json", "--request-id", undoID, "--revision", revision, "--source-revision", source, "--generation", generation}
	doc, code = apply(undoArgs...)
	if code != 0 || !doc.OK || doc.Outcome != "committed" || !doc.Written || doc.Replayed || readScore() != score {
		t.Fatalf("undo --write: exit %d %+v; score restored: %v", code, doc, readScore() == score)
	}
	doc, code = apply(undoArgs...)
	if code != 0 || !doc.OK || doc.Outcome != "committed" || !doc.Replayed || doc.Written || readScore() != score {
		t.Fatalf("resent undo: exit %d %+v", code, doc)
	}
}
