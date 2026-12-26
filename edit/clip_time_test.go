package edit

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/notation"
)

func TestClipTimeEditsUseCurrentPositions(t *testing.T) {
	const song = "cicada 2\ntrack bass acid {}\npattern hits { c3 . c4 . }\narrange {\n" +
		"  // 🎹 place chorus bass hits { at = 0ticks length = 1bar }\n" +
		"  place intro bass hits { at = 0ticks length = 1bar }\n" +
		"  place chorus bass hits { at\t=\t@2.1.1 length=1/4 } // 1/4\n}\n"
	for _, newline := range []string{"\n", "\r\n"} {
		ctx := &Context{Source: []byte(strings.ReplaceAll(song, "\n", newline)), Options: Options{Path: "song.cicada"}}
		for _, tc := range []struct{ field, value string }{{"at", "240ticks"}, {"length", "2bars"}, {"at", "@3.1.1"}, {"length", "481ticks"}} {
			source, file, err := arrangementFile(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want, err := notation.SetPlacementField(ctx.MeterMap(), source, "chorus", tc.field, tc.value)
			if err != nil {
				t.Fatal(err)
			}
			before := applycount.Snapshot()
			got, err := setClipTime(ctx, source, file, "chorus", tc.field, tc.value)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s=%s: got %q %v, want %q", tc.field, tc.value, got, err, want)
			}
			if work := applycount.Snapshot().Sub(before); work.SyntaxParses != 0 {
				t.Fatalf("parsed a known value %d extra times", work.SyntaxParses)
			}
			if !bytes.Equal(ctx.Source, source) {
				t.Fatal("changed the input buffer")
			}
			ctx.Source = got
		}
	}
}

func TestClipTimeSpanRefusesStaleOffsets(t *testing.T) {
	source := []byte("  length = 240ticks }")
	for _, test := range []struct {
		file         string
		line, column int
		value        string
	}{
		{"other", 1, 12, "240ticks"}, {"part", 1, 13, "40ticks"}, {"part", 1, 12, "240"},
		{"part", 1, 12, "480ticks"}, {"part", 1, 99, "240ticks"}, {"part", 0, 0, "240ticks"},
	} {
		param := notation.Param{Name: "length", Value: test.value, ValuePosition: notation.Position{File: test.file, Line: test.line, Column: test.column}}
		if _, ok := clipTimeSpan(source, "part", param); ok {
			t.Fatalf("accepted stale param %+v", param)
		}
	}
}

// Time just the field change after the edit context has checked the score.
// The separate notation benchmark includes both standalone syntax passes.
func BenchmarkCachedPlacementTime(b *testing.B) {
	for _, n := range []int{256, 4096, 16384} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var src bytes.Buffer
			src.WriteString("cicada 2\ntrack bass acid {}\npattern hits { c3 . c4 . }\narrange {\n  marker chorus { at = @1.1.1 }\n")
			for i := range n {
				fmt.Fprintf(&src, "  place cut%d bass hits { at = %dticks length = 240ticks } // keep\n", i, i*240)
			}
			src.WriteString("}\n")
			ctx := &Context{Source: src.Bytes(), Options: Options{Path: "song.cicada"}}
			source, file, err := arrangementFile(ctx)
			if err != nil {
				b.Fatal(err)
			}
			last := fmt.Sprintf("cut%d", n-1)
			b.ReportAllocs()
			b.SetBytes(int64(len(source)))
			for b.Loop() {
				body, err := setClipTime(ctx, source, file, last, "length", "480ticks")
				if err != nil || !bytes.HasSuffix(body, []byte("length = 480ticks } // keep\n}\n")) {
					b.Fatalf("last placement edit: %v", err)
				}
			}
		})
	}
}
