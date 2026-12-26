package collab

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// runeTree is the uncompressed reference algorithm. It is deliberately small
// and independent of the production traversal. Merge orders edits by clock
// and actor, so reading each list backwards visits newer children first.
func runeTree(d *Document) (string, []ID) {
	type node struct {
		id    ID
		value rune
	}
	children := map[ID][]node{}
	hidden := map[ID]bool{}
	for _, op := range d.Operations {
		if op.Target != 0 {
			hidden[key(op.Actor, op.Target)] = op.Undo
		}
	}
	for _, op := range d.Operations {
		after := op.After
		for i, r := range []rune(op.Insert) {
			id := ID{op.Actor, op.Seq, i}
			children[after] = append(children[after], node{id, r})
			after = id
		}
	}
	deleted := map[ID]bool{}
	for _, op := range d.Operations {
		if !hidden[key(op.Actor, op.Seq)] {
			for _, id := range op.Delete {
				deleted[id] = true
			}
		}
	}
	var text strings.Builder
	var ids []ID
	var walk func(ID)
	walk = func(parent ID) {
		for _, child := range slices.Backward(children[parent]) {
			id := child.id
			if !hidden[key(id.Actor, id.Seq)] && !deleted[id] {
				text.WriteRune(child.value)
				ids = append(ids, id)
			}
			walk(id)
		}
	}
	walk(ID{})
	return text.String(), ids
}

func TestSharedScoreRunsMatchRuneTree(t *testing.T) {
	base, err := New(strings.Repeat("a♫é🎤\n", 27))
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(512))
	actors := []string{"a", "b", "c"}
	var targets [3][]uint64
	texts := []string{"", "A", "🎤è", "🕛\n🎧", "éC", "🎙️"}
	for round := 0; round < 60; round++ {
		var batch []Operation
		for i, actor := range actors {
			d := base.Clone()
			for range 2 {
				var op Operation
				if len(targets[i]) > 0 && rng.Intn(4) == 0 {
					op, err = d.Toggle(actor, targets[i][rng.Intn(len(targets[i]))], rng.Intn(2) == 0)
				} else {
					_, ids := runeTree(d)
					start := rng.Intn(len(ids) + 1)
					count := rng.Intn(min(5, len(ids)-start) + 1)
					op, err = d.Splice(actor, start, count, texts[rng.Intn(len(texts))])
					if !slices.Equal(op.Delete, ids[start:start+count]) || (start > 0 && op.After != ids[start-1]) {
						t.Fatalf("round %d: splice changed different anchors", round)
					}
					targets[i] = append(targets[i], op.Seq)
				}
				if err != nil {
					t.Fatal(err)
				}
				batch = append(batch, op)
			}
		}
		rng.Shuffle(len(batch), func(i, j int) { batch[i], batch[j] = batch[j], batch[i] })
		if err := base.Merge(batch); err != nil {
			t.Fatal(err)
		}
		want, ids := runeTree(base)
		view := base.View()
		got, actual := base.Visible()
		if got != want || view.Text() != want || !slices.Equal(actual, ids) || view.IDAt(-1) != (ID{}) || view.IDAt(len(ids)) != (ID{}) {
			t.Fatalf("round %d: visible score or identities diverged: %q want %q", round, got, want)
		}
		for i, id := range ids {
			if view.Index(id) != i || view.IDAt(i) != id {
				t.Fatalf("round %d: cursor moved at %d", round, i)
			}
		}
	}
}

func TestSharedScoreReplaceRuneBoundaries(t *testing.T) {
	d, _ := New("🎤résuméé🎧")
	for _, text := range []string{"🎤résuméè🎧", "🎤résuméĩ🎧", "🎤rësuméĩ🎧", "🎤🎧", "🎤🎙️🎧", "", "one\n🎧", "one\n🎧!"} {
		before := d.View()
		old := before.Text()
		if _, err := d.Replace("a", text); err != nil {
			t.Fatal(err)
		}
		requireText(t, d, text)
		if before.Text() != old {
			t.Fatal("edit changed earlier view")
		}
	}
	clone := d.Clone()
	for i, op := range clone.Operations {
		if len(op.Delete) > 0 {
			op.Delete[0] = ID{}
			if d.Operations[i].Delete[0] == (ID{}) {
				t.Fatal("clone shares mutable delete slice")
			}
			return
		}
	}
	t.Fatal("missing deletes")
}

func TestSharedScoreHistoryLimitAndDeepAnchors(t *testing.T) {
	d, err := New(strings.Repeat("a", MaxText))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Splice("a", 63, 1, "é"); err == nil {
		t.Fatal("allowed score over byte limit")
	}
	if _, err := d.Splice("a", 63, 2, "é"); err != nil {
		t.Fatal(err)
	}
	if text := d.View().Text(); len(text) != MaxText || text[63:65] != "é" {
		t.Fatal("wrong visible size")
	}
	var chain Document
	var after ID
	for i := uint64(1); i <= MaxOperations; i++ {
		chain.Operations = append(chain.Operations, Operation{Actor: "a", Seq: i, Clock: i, After: after, Insert: "a"})
		after = key("a", i)
	}
	if got := chain.View().Text(); got != strings.Repeat("a", MaxOperations) {
		t.Fatal("missing deep insert")
	}
}

func TestSharedScoreAllocationCount(t *testing.T) {
	source := strings.Repeat("🎧 take\n", 8000)
	d, err := New(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Splice("b", 8124, 4, "mic"); err != nil {
		t.Fatal(err)
	}
	next := d.View().Text() + "!"
	allocs := testing.AllocsPerRun(5, func() {
		copy := *d
		if _, err := copy.Replace("a", next); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 100 {
		t.Fatalf("typing in a %d byte score took %.0f allocations", len(source), allocs)
	}
}
