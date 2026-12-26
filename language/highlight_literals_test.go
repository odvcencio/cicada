package language

import (
	"slices"
	"testing"
)

func TestIndexedHighlightsMatchQuery(t *testing.T) {
	cases := fixtures(t)
	cases["arrangement"] = largeArrangement(48)
	cases["invalid"] = []byte("cicada 2\n// 🎧\npattern start { 1 ^ \\ \xff }\nscene intro { part = ")
	cases["unfinished"] = []byte("cicada 2\ntrack intro acid { cutoff = 45hz\n")
	cases["anonymous"] = []byte("cicada 2\ntitle \"track\" // scene\ntrack instrument acid {}\n")
	for path, src := range cases {
		t.Run(path, func(t *testing.T) {
			checkIndexedHighlights(t, src)
		})
	}
}

func checkIndexedHighlights(t *testing.T, src []byte) {
	t.Helper()
	tree, q, err := parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if len(q.indexed.literals["place"]) == 0 || len(q.indexed.literals["="]) == 0 {
		t.Fatalf("expected indexed keyword and operator, got %d tokens", len(q.indexed.literals))
	}
	want := highlightTree(tree, q, &highlightQuery{query: q.highlights})
	got := highlightTree(tree, q, &q.indexed)
	if !slices.Equal(got, want) {
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Fatalf("span %d got %+v, want %+v", i, got[i], want[i])
			}
		}
		t.Fatalf("got %d spans, want %d", len(got), len(want))
	}
}

func FuzzIndexedHighlights(f *testing.F) {
	f.Add([]byte("cicada 2\npattern pulse { . . . . }"))
	f.Add([]byte("cicada 1\ninstrument hat { voice mono { out = "))
	f.Add([]byte("cicada 2\ntitle \"🎧\"\narrange { place a b c { at = "))
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 4096 {
			t.Skip()
		}
		checkIndexedHighlights(t, src)
	})
}
