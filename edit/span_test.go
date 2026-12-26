package edit

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestPatchSpansAppliesDisjointSpansFromTheEnd(t *testing.T) {
	got, err := PatchSpans([]byte("aaa bbb ccc"), "main.cicada", []Span{{Start: 0, End: 3, Text: "X", File: "main.cicada"}, {Start: 8, End: 11, Text: "ZZZZ", File: "main.cicada"}})
	if err != nil || string(got) != "X bbb ZZZZ" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestPatchSpansRejectsOverlap(t *testing.T) {
	_, err := PatchSpans([]byte("aaa bbb ccc"), "", []Span{{Start: 0, End: 5, Text: "X"}, {Start: 4, End: 6, Text: "Y"}})
	if err == nil || err.Error() != "overlapping or invalid source patches" {
		t.Fatalf("%v", err)
	}
	if _, err := PatchSpans([]byte("abc"), "", []Span{{Start: 2, End: 9, Text: "X"}}); err == nil {
		t.Fatal("out of range accepted")
	}
}

func TestReplaceSpanErrorText(t *testing.T) {
	if _, err := ReplaceSpan([]byte("abc"), "", Span{Start: 2, End: 1}); err == nil || err.Error() != "song source span is invalid" {
		t.Fatalf("%v", err)
	}
}

func TestOffsetCountsRunesNotBytes(t *testing.T) {
	source := []byte("aéb\ncd\n")
	if got, err := Offset(source, "main.cicada", notation.Position{File: "main.cicada", Line: 1, Column: 3}); err != nil || got != 3 { // after a, e-acute (2 bytes)
		t.Fatalf("column offset %d: %v", got, err)
	}
	if got, err := Offset(source, "main.cicada", notation.Position{Line: 2, Column: 2}); err != nil || got != strings.Index(string(source), "d") {
		t.Fatalf("line offset %d: %v", got, err)
	}
}

func TestSourceCoordinatesRefuseForeignFiles(t *testing.T) {
	source := []byte("aéb\ncd\n")
	for _, file := range []string{"part.cicada", "other/main.cicada", ""} {
		if file != "" {
			if _, err := Offset(source, "main.cicada", notation.Position{File: file, Line: 1, Column: 3}); err == nil || !strings.Contains(err.Error(), "another source file") {
				t.Fatalf("foreign offset %q: %v", file, err)
			}
		}
		span := Span{Start: 1, End: 3, Text: "X", File: file}
		if result, err := ReplaceSpan(source, "main.cicada", span); result != nil || err == nil || !strings.Contains(err.Error(), "another source file") {
			t.Fatalf("foreign replacement %q: %q %v", file, result, err)
		}
		if result, err := PatchSpans(source, "main.cicada", []Span{{Start: 4, End: 5, Text: "Y", File: "main.cicada"}, span}); result != nil || err == nil || !strings.Contains(err.Error(), "another source file") {
			t.Fatalf("foreign patch %q: %q %v", file, result, err)
		}
	}
}

func TestNewlinePrefersCRLF(t *testing.T) {
	if Newline([]byte("a\r\nb\r\n")) != "\r\n" || Newline([]byte("a\nb\n")) != "\n" {
		t.Fatal("newline detection")
	}
}

func TestPatchSpansMixedEdits(t *testing.T) {
	source := []byte("abc def\r\nghi")
	spans := []Span{
		{9, 12, "降", "main"}, {3, 3, "1", "main"}, {3, 3, "2", "main"},
		{4, 7, "", "main"}, {0, 3, "音", "main"}, {12, 12, "!", "main"},
	}
	original := slices.Clone(spans)
	got, err := PatchSpans(source, "main", spans)
	if err != nil || string(got) != "音21 \r\n降!" {
		t.Fatalf("mixed edits: %q %v", got, err)
	}
	if !slices.Equal(spans, original) || string(source) != "abc def\r\nghi" {
		t.Fatal("edited caller's inputs")
	}
	for _, edits := range [][]Span{nil, {{1, 1, "", "main"}}, spans} {
		copied, err := PatchSpans(source, "main", edits)
		if err != nil {
			t.Fatal(err)
		}
		copied[0] = 'x'
		if source[0] != 'a' {
			t.Fatal("returned an alias of the score")
		}
	}
}

func BenchmarkPatchSpans(b *testing.B) {
	source := bytes.Repeat([]byte("place take track clip { at = 0ticks length = 3840ticks }\r\n"), 4096)
	for _, n := range []int{1, 8, 64, 128} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			spans := make([]Span, n)
			for i := range spans {
				pos := i * len(source) / n
				spans[i] = Span{pos, pos + 5, "changed", "main"}
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(source)))
			for b.Loop() {
				if out, err := PatchSpans(source, "main", spans); err != nil || len(out) != len(source)+2*n {
					b.Fatal(err, len(out))
				}
			}
		})
	}
}
