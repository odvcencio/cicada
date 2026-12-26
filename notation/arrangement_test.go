package notation

import (
	"bytes"
	"fmt"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

const arrangeFixture = `cicada 2
track bass acid {}
pattern hits { c3 . c4 . }
arrange {
  // Keep this spelling and comment.
  place bass-1 bass hits { at = @2.3.4 length = 1/2 }
  marker chorus { at = @5.1.1 }
}
`

func TestPlacementPhaseValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		valid bool
		song  bool
	}{{"", true, false}, {" phase=local", true, false}, {" phase=song", true, true}, {" phase=later", false, false}, {" phase=song phase=local", false, false}} {
		src := bytes.Replace([]byte(arrangeFixture), []byte("length = 1/2"), []byte("length = 1/2"+tc.field), 1)
		score, ds := Parse(src)
		if parseHasErrors(ds) == tc.valid || tc.valid && score.Arrange.Placements[0].SongPhase() != tc.song {
			t.Errorf("%q: %v", tc.field, ds)
		}
	}
	src := bytes.Replace([]byte(arrangeFixture), []byte("marker chorus {"), []byte("marker chorus { phase=song"), 1)
	if _, ds := Parse(src); !parseHasErrors(ds) {
		t.Fatal("accepted a phase on a marker")
	}
}

func TestArrangementExactSourceAndMusicalTime(t *testing.T) {
	source := []byte(arrangeFixture)
	s, ds := Parse(source)
	if parseHasErrors(ds) {
		t.Fatal(ds)
	}
	p := s.Arrange.Placements[0]
	if p.AtTick != 6480 || p.LengthTicks != 1920 || s.Arrange.Markers[0].AtTick != 15360 {
		t.Fatalf("wrong ticks: %+v", s.Arrange)
	}
	doc, err := ParseDocument(source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(Print(doc), source) {
		t.Fatal("source changed")
	}
	formatted, err := Format(doc)
	if err != nil {
		t.Fatal(err)
	}
	after, ds := Parse(formatted)
	if parseHasErrors(ds) {
		t.Fatal(string(formatted), ds)
	}
	if after.Arrange.Placements[0].AtTick != p.AtTick || after.Arrange.Placements[0].LengthTicks != p.LengthTicks {
		t.Fatal("format changed ticks")
	}
	for _, v := range []string{"1/7", "@0.1.1", "@1.5.1", "9007199254740992ticks"} {
		if _, err := MusicalTicks(seq.MeterMap{}, v, false); err == nil {
			t.Fatalf("accepted %s", v)
		}
	}
}

// TestPhase2ArrangementTicksWaitForTheWholeScore pins that placement and marker
// ticks come from the meter map of the whole score, resolved after every file
// is read, and not from the map known when the arrange block is reached.
// Time-signatures phase 2 adds the meter declaration: declare a meter in
// later.cicada, after the arrange block, and this test must still pass. Today
// every map is 4/4, so it also pins the 4/4 ticks.
func TestPhase2ArrangementTicksWaitForTheWholeScore(t *testing.T) {
	files := []SourceFile{
		{Path: "main.cicada", Source: []byte(arrangeFixture)},
		{Path: "later.cicada", Source: []byte("pattern later { c3 . . . }\n")},
	}
	s, ds := ParseFiles(files, 2)
	if s == nil || parseHasErrors(ds) {
		t.Fatal(ds)
	}
	meterMap := s.MeterMap()
	tick := func(value string, position bool) int64 {
		t.Helper()
		v, err := MusicalTicks(meterMap, value, position)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	p, m := s.Arrange.Placements[0], s.Arrange.Markers[0]
	if p.AtTick != tick("@2.3.4", true) || p.LengthTicks != tick("1/2", false) || m.AtTick != tick("@5.1.1", true) {
		t.Fatalf("arrangement ticks are not on the score's meter map: %+v", s.Arrange)
	}
	if meterMap.BarTicks(0) == seq.TicksPerWhole && meterMap.BeatsInBar(0) == 4 && (p.AtTick != 6480 || p.LengthTicks != 1920 || m.AtTick != 15360) {
		t.Fatalf("4/4 arrangement ticks changed: %+v", s.Arrange)
	}
}

func TestSetPlacementFieldRefusals(t *testing.T) {
	source := []byte(arrangeFixture)
	for _, c := range []struct{ name, field, value, want string }{
		{"bass-1", "color", "1bar", `unknown placement field "color"`},
		{"missing", "at", "@1.1.1", `placement "missing" has no at field`},
		{"bass-1", "length", "@1.1.1", "expected exact ticks, bars, or note division"},
		{"bass-1", "at", "soon", "expected exact ticks, bars, or note division"},
	} {
		if got, err := SetPlacementField(seq.MeterMap{}, source, c.name, c.field, c.value); err == nil || got != nil || !bytes.Contains([]byte(err.Error()), []byte(c.want)) {
			t.Errorf("%s.%s=%s: got %q, %v; want error containing %q", c.name, c.field, c.value, got, err, c.want)
		}
	}
	moved, err := SetPlacementField(seq.MeterMap{}, source, "bass-1", "at", "@1.1.1")
	if err != nil || !bytes.Equal(moved, bytes.Replace(source, []byte("@2.3.4"), []byte("@1.1.1"), 1)) {
		t.Fatalf("moved %q, %v", moved, err)
	}
}

func TestSetPlacementFieldAcceptsBareFileUnderManifestEdition(t *testing.T) {
	// A file without a header relies on its manifest for edition 2.
	source := []byte("track bass acid {}\npattern hits { c3 . c4 . }\narrange {\n  place a bass hits { at = 100ticks length = 1bar }\n}\n")
	got, err := SetPlacementField(seq.MeterMap{}, source, "a", "at", "@1.1.1")
	if err != nil || !bytes.Contains(got, []byte("at = @1.1.1 length")) {
		t.Fatalf("got %q, %v", got, err)
	}
}

// Include comments, marker metadata and enough siblings to catch a
// per-placement restart at the beginning of the arrange block.
func BenchmarkParseArrangement(b *testing.B) {
	for _, count := range []int{256, 4096, 16384} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			src := benchmarkArrangementScore(count)
			b.ReportAllocs()
			b.SetBytes(int64(src.Len()))
			for b.Loop() {
				s, ds := Parse(src.Bytes())
				if parseHasErrors(ds) || s.Arrange == nil || len(s.Arrange.Placements) != count || len(s.Arrange.Markers) != 1 || s.Arrange.Placements[count-1].AtTick != int64((count-1)*240) {
					b.Fatalf("incomplete arrangement with %d placements: %.260v", count, ds[:min(2, len(ds))])
				}
			}
		})
	}
}

func benchmarkArrangementScore(count int) *bytes.Buffer {
	var src bytes.Buffer
	src.WriteString("cicada 2\ntrack bass acid {}\npattern hits { c3 . c4 . }\narrange {\n  marker chorus { at = @1.1.1 }\n")
	for i := range count {
		fmt.Fprintf(&src, "  place cut%d bass hits { at = %dticks length = 240ticks } // keep\n", i, i*240)
	}
	src.WriteString("}\n")
	return &src
}

// An edit to the last cut must traverse the comments and all of its siblings.
func BenchmarkSetLastPlacementField(b *testing.B) {
	for _, count := range []int{256, 4096, 16384} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			src := benchmarkArrangementScore(count)
			last := fmt.Sprintf("cut%d", count-1)
			b.ReportAllocs()
			b.SetBytes(int64(src.Len()))
			for b.Loop() {
				body, err := SetPlacementField(seq.MeterMap{}, src.Bytes(), last, "length", "480ticks")
				if err != nil || !bytes.HasSuffix(body, []byte("length = 480ticks } // keep\n}\n")) {
					b.Fatalf("last placement edit: %v", err)
				}
			}
		})
	}
}
