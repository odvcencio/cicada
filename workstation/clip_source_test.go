package main

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"

	"m31labs.dev/cicada/project"
)

func TestScoreClipLinkPreservesBlankIndentation(t *testing.T) {
	const prefix = "cicada 2\n// 🎛 pattern echo { 5 }\n \t  \npattern echo { 1 . "
	const text = prefix + "5 . }\n"
	reply := &workspace{
		Revision: "current", Filename: "test.cicada", Valid: true,
		Source: strings.ReplaceAll(text, "\n", "\r\n"),
		Project: &project.Project{Edition: 2, TempoMilli: 120000, Patterns: []project.Pattern{{
			ID: "echo", Kind: "notes", Steps: 4, Data: []*project.Step{{Note: 60}, nil, {Note: 67}, nil},
		}}},
	}
	address, client, edits := testAppWorkspace(t, reply)
	page := getPage(t, client, address+"/studio?region=code&pattern=echo&codePattern=echo&step=3")
	start := len(utf16.Encode([]rune(prefix)))
	for name, offset := range map[string]int{"start": start, "end": start + 1} {
		if !strings.Contains(page, fmt.Sprintf(`data-code-jump-%s="%d"`, name, offset)) {
			t.Fatalf("missing %s at UTF-16 offset %d", name, offset)
		}
	}
	if len(*edits) != 0 {
		t.Fatal("opening a clip in Code wrote the score")
	}
}
