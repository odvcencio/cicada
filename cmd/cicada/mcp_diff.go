package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Paging is explicit. Older clients either see a complete diff or receive
// too_large, never an apparently complete first page. Re-run the same checked
// dry run for each page so no private score text lives in the MCP server.
func (p *studioProposeDocument) pageDiff(page string) error {
	diff := p.Diff
	p.DiffBytes = len(diff)
	cursor := func(at int) string {
		h := sha256.New()
		fmt.Fprintf(h, "%d %q %q %q\n", at, p.Revision, p.SourceRevision, p.Generation)
		io.WriteString(h, diff)
		return fmt.Sprintf("%d:%x", at, h.Sum(nil))
	}
	start := 0
	if page != "first" {
		n, _, _ := strings.Cut(page, ":")
		pos, err := strconv.Atoi(n)
		if err != nil || pos <= 0 || pos >= len(diff) || !utf8.RuneStart(diff[pos]) || cursor(pos) != page {
			return fmt.Errorf("diff_page does not match this preview; restart with diff_page set to first")
		}
		start = pos
	}
	// Leave space for the Studio receipt. Size the diff as JSON, including
	// quotes, control characters and HTML escapes. Prefer whole lines, but
	// always make progress even on a single enormous pattern.
	const budget = mcpResultCap - 8192
	end := min(len(diff), start+budget)
	for {
		for end < len(diff) && !utf8.RuneStart(diff[end]) {
			end--
		}
		encoded, err := json.Marshal(diff[start:end])
		if err != nil {
			return err
		}
		if len(encoded) <= budget {
			break
		}
		// Most score lines need only a newline escape. Drop the
		// excess bytes, with a halving fallback for dense escapes.
		end -= min(len(encoded)-budget, (end-start)/2)
	}
	if end < len(diff) {
		if line := strings.LastIndexByte(diff[start:end], '\n') + 1; line >= (end-start)/2 {
			end = start + line
		}
		p.NextDiff = cursor(end)
	}
	p.Diff = diff[start:end]
	return nil
}
