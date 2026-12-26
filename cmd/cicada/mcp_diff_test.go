package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMCPDiffPages(t *testing.T) {
	for _, diff := range []string{"", "one line\n", strings.Repeat("+é🎛\r\n", 42000), strings.Repeat("<>&\n", 47000), strings.Repeat("🟢\t\"&", 50000)} {
		full := studioProposeDocument{Schema: studioProposeSchema, OK: true, DryRun: true, Revision: "a", SourceRevision: "b", Generation: "g", Diff: diff}
		var read strings.Builder
		for page := "first"; page != ""; {
			p := full
			if err := p.pageDiff(page); err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(p)
			if err != nil || len(b) > mcpResultCap || !utf8.ValidString(p.Diff) || p.DiffBytes != len(diff) || p.Diff == "" && diff != "" {
				t.Fatalf("bad page at %d, size %d, error %v", read.Len(), len(b), err)
			}
			read.WriteString(p.Diff)
			if read.Len() > len(diff) {
				t.Fatal("paging did not terminate")
			}
			if page == "first" && p.NextDiff != "" {
				for _, key := range []string{"revision", "source", "generation", "text"} {
					other := full
					switch key {
					case "revision":
						other.Revision += "1"
					case "source":
						other.SourceRevision += "1"
					case "generation":
						other.Generation += "1"
					case "text":
						other.Diff += "1"
					}
					if other.pageDiff(p.NextDiff) == nil {
						t.Fatalf("accepted a continuation after %s changed", key)
					}
				}
			}
			page = p.NextDiff
		}
		if read.String() != diff {
			t.Fatalf("lost diff text: got %d of %d bytes", read.Len(), len(diff))
		}
	}
}

// A linked edit can fit the score and the request but exceed the tool's
// response budget. Review every placement without making separate writes.
func TestMCPClipWideProposal(t *testing.T) {
	const tracks, cuts = 16, 256
	path := seekProject(t, 3, true).path
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var clips, placements strings.Builder
	for i := 2; i < tracks; i++ {
		fmt.Fprintf(&clips, "clip mic%d room-mic { start = 0frames end = 144000frames warp_guide = \"close\" }\ntrack lane%d audio {}\n", i, i)
		fmt.Fprintf(&placements, " place recording%d lane%d mic%d { at = 0ticks length = 32bars }\n", i, i, i)
	}
	original := bytes.Replace(src, []byte("arrange {\n"), []byte(clips.String()+"arrange {\n"+placements.String()), 1)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	server := httptest.NewServer(s.studioRoutes(false))
	defer server.Close()
	startMCPIn(t, filepath.Dir(path), false)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		doc, fail := mcpDocument(t, name, string(mustMarshal(args)))
		if fail {
			t.Fatalf("%s: %.320s", name, mustMarshal(doc))
		}
		return doc
	}
	status := func() map[string]any { return call("studio_status", map[string]any{"studio_url": server.URL}) }
	initial := status()
	var intents []map[string]any
	for i := cuts; i > 0; i-- {
		intents = append(intents, map[string]any{"kind": "splitclip", "entity": "placement:take", "linked": true, "attick": 16 * i})
	}
	args := map[string]any{"studio_url": server.URL, "revision": initial["revision"], "source_revision": initial["source_revision"], "intents": intents}
	refused, failed := mcpDocument(t, "studio_propose", string(mustMarshal(args)))
	if !failed || documentError(refused) != "too_large" || !bytes.Contains(mustMarshal(refused), []byte("diff_page")) {
		t.Fatalf("unpaged review did not report the cap and paging hint: %.400s", mustMarshal(refused))
	}
	s.mu.Lock()
	saved := s.compileCache.splitReview
	s.mu.Unlock()
	if saved == nil || saved.diff == "" {
		t.Fatal("Studio did not keep the large review with its compile snapshot")
	}

	// An unchanged score revision does not guarantee unchanged media.
	// A cached page must revalidate the audio, like a new proposal.
	mic := filepath.Join(filepath.Dir(path), "audio", "room.wav")
	missing := mic + ".missing"
	if err := os.Rename(mic, missing); err != nil {
		t.Fatal(err)
	}
	args["diff_page"] = "first"
	if doc, failed := mcpDocument(t, "studio_propose", string(mustMarshal(args))); !failed || doc["ok"] == true || documentError(doc) == "too_large" {
		t.Fatalf("used a cached review with missing media: %.240s", mustMarshal(doc))
	}
	if err := os.Rename(missing, mic); err != nil {
		t.Fatal(err)
	}

	var result strings.Builder
	total, pages := 0, 0
	for page := "first"; page != ""; {
		args["diff_page"] = page
		part := call("studio_propose", args)
		if part["dry_run"] != true || part["ok"] != true || part["revision"] != initial["revision"] {
			t.Fatal("wrong dry-run receipt")
		}
		total = int(part["diff_bytes"].(float64))
		result.WriteString(part["diff"].(string))
		page, _ = part["next_diff"].(string)
		pages++
		if pages > 10 {
			t.Fatal("preview made no progress")
		}
	}
	if result.String() != saved.diff {
		t.Fatal("reassembled diff differs from the original review")
	}
	if pages < 2 || total != result.Len() || strings.Count(result.String(), "place recording15-") != cuts ||
		strings.Count(result.String(), "place take-") != cuts {
		t.Fatalf("incomplete review: %d pages, %d of %d bytes", pages, result.Len(), total)
	}
	t.Logf("reviewed %d tracks x %d cuts in %d pages, %d bytes", tracks, cuts, pages, total)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatal("dry run changed the score", err)
	}
	// An envelope with a different cut must still run validation.
	intents[0]["attick"] = -1
	args["diff_page"] = "first"
	if doc, failed := mcpDocument(t, "studio_propose", string(mustMarshal(args))); !failed || doc["ok"] == true {
		t.Fatal("reused a review after a cut changed")
	}
	intents[0]["attick"] = 16 * cuts
	delete(args, "diff_page")
	args["generation"], args["request_id"] = initial["generation"], cic24c1ID(t)
	call("studio_apply", args)
	after, err := os.ReadFile(path)
	if err != nil || bytes.Count(after, []byte("place ")) != tracks*(cuts+1) {
		t.Fatal("linked edit is incomplete", err)
	}
	current := status()
	s.mu.Lock()
	committed := s.kept.Notation()
	s.mu.Unlock()
	if saved.notation == nil || committed != saved.notation {
		t.Fatal("the approved placement text was parsed again")
	}
	call("studio_apply", map[string]any{"studio_url": server.URL, "revision": current["revision"], "source_revision": current["source_revision"], "generation": current["generation"], "request_id": cic24c1ID(t), "history": "undo"})
	if restored, err := os.ReadFile(path); err != nil || !bytes.Equal(restored, original) {
		t.Fatal("undo did not restore the whole group", err)
	}
}
