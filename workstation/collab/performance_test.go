package collab

import (
	"strings"
	"testing"
)

func BenchmarkSharedScore(b *testing.B) {
	const line = "// Café 🎙️ incoming vocal take, monitor level and cue mix\n"
	source := strings.Repeat(line, 1200)
	d, err := New(source)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := d.Splice("a", 417, 24, "/* insert */"); err != nil {
		b.Fatal(err)
	}
	if _, err := d.Splice("b", 21573, 0, " 🎚"); err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"visible", "merge", "replace"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(int64(len(source)))
			b.ReportAllocs()
			text, _ := d.Visible()
			for b.Loop() {
				switch mode {
				case "visible":
					if s, ids := d.Visible(); s != text || len(ids) == 0 {
						b.Fatal("empty or stale shared draft")
					}
				case "merge":
					var clone Document
					if err := clone.Merge(d.Operations); err != nil {
						b.Fatal(err)
					}
				case "replace":
					copy := *d
					if _, err := copy.Replace("a", text+"!"); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
