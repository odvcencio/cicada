package language

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func largeArrangement(rows int) []byte {
	var b strings.Builder
	b.WriteString("cicada 2\ntempo 120\n// 🎧 café\ntrack bass fm_bass {}\npattern pulse { . . . . }\narrange {\n")
	for i := range rows {
		fmt.Fprintf(&b, "  place cut%d bass pulse { at = %dticks length = 240ticks }\n", i, i*240)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func TestSpanListingMatchesIndependentPositions(t *testing.T) {
	src := []byte("🎧aé\r\n\n\t// 入声\n\nlast\n\xff")
	// Include positions inside a multibyte character: missing tokens can be
	// a single byte. Public callers can also supply unsorted or repeated spans.
	var spans []Span
	for i := range len(src) {
		spans = append(spans, Span{Start: i, End: i + 1, Capture: "token"})
	}
	spans = append(spans, spans[3], spans[1], spans[1], spans[8], spans[0])
	spans = append(spans, Span{Start: 0, End: len(src), Capture: "耳😀"}, Span{Start: 0, End: 1, Capture: strings.Repeat("耳", 5120)})
	var want, got bytes.Buffer
	for _, span := range spans {
		l, c := position(src, span.Start)
		fmt.Fprintf(&want, "%-8s %-28s %s\n", strconv.Itoa(l)+":"+strconv.Itoa(c), span.Capture, strconv.Quote(string(src[span.Start:span.End])))
	}
	if err := WriteSpans(&got, src, spans); err != nil || !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Fatalf("WriteSpans: %v\ngot:\n%s\nwant:\n%s", err, &got, &want)
	}
}

func TestSpanListingReportsWriteFailures(t *testing.T) {
	for _, n := range []int{1, 8192} {
		src := bytes.Repeat([]byte("a"), n)
		if err := WriteSpans(failedSpanWriter{}, src, []Span{{End: n, Capture: "comment"}}); err != io.ErrClosedPipe {
			t.Errorf("writing %d bytes: got %v, want closed pipe", n, err)
		}
	}
}

type failedSpanWriter struct{}

func (failedSpanWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestSymbolsRespectLocalBindingsInSourceOrder(t *testing.T) {
	src := []byte(`cicada 1
instrument first {
  param cutoff: hz = 900hz;
  voice mono { out = lowpass(saw(pitch), cutoff); }
}
instrument second {
  voice mono {
    let before = cutoff;
    let cutoff = saw(pitch);
    out = cutoff;
  }
}
instrument third {
  param cutoff: hz = 1000hz;
  voice mono { out = lowpass(saw(pitch), cutoff); }
}
`)
	symbols, err := Symbols(src)
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, sym := range symbols {
		if sym.Name == "cutoff" && sym.Role == "reference" {
			refs = append(refs, fmt.Sprintf("%d %s", sym.Position.Line, sym.Kind))
		}
	}
	if want := []string{"4 parameter", "8 binding", "10 binding", "15 parameter"}; !slices.Equal(refs, want) {
		t.Errorf("got %v, want %v", refs, want)
	}
}

func BenchmarkLargeScore(b *testing.B) {
	src := largeArrangement(1024)
	spans, err := Highlight(src)
	if err != nil || len(spans) < 1024 {
		b.Fatalf("highlight: %d spans (%v)", len(spans), err)
	}
	for _, span := range spans {
		if span.Capture == ErrorCapture {
			b.Fatalf("parser error at %d", span.Start)
		}
	}
	b.Run("Highlight", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(src)))
		for b.Loop() {
			if got, err := Highlight(src); err != nil || len(got) != len(spans) {
				b.Fatal("different highlights", err)
			}
		}
	})
	b.Run("List", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(src)))
		for b.Loop() {
			if err := WriteSpans(io.Discard, src, spans); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Symbols", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(src)))
		for b.Loop() {
			if got, err := Symbols(src); err != nil || len(got) < 1024 {
				b.Fatal("missing symbols", len(got), err)
			}
		}
	})
}

// Reference for arbitrary offsets, independent of the streaming cursor.
func position(src []byte, offset int) (int, int) {
	prefix := src[:min(max(offset, 0), len(src))]
	return 1 + bytes.Count(prefix, []byte{'\n'}), 1 + utf8.RuneCount(prefix[bytes.LastIndexByte(prefix, '\n')+1:])
}
