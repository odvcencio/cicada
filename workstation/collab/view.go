package collab

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

// View holds the visible pieces of a score at one revision. A piece refers to
// the original insert string. Only a delete or another insertion splits it.
type View struct {
	pieces []piece
	length int
	bytes  int
}

type piece struct {
	first  ID
	text   string
	length int
}

// A run is the chain of runes inserted by one operation. All children anchored
// to a rune have a later clock than the run itself (checked in Merge), so they
// precede its continuation. We need tree edges only at actual edit boundaries.
type run struct {
	op                  *Operation
	children            []int
	hidden              bool
	deleted             []uint64
	length, offset, pos int
}

// View projects the canonical history produced by Merge without mutating it.
func (d *Document) View() View {
	// Index zero is the root. Link edits in canonical order so toggles apply
	// to their own earlier edits, including inserts with no visible text.
	runs := make([]run, len(d.Operations)+1)
	index := make(map[ID]int, len(d.Operations))
	for offset := range d.Operations {
		op := &d.Operations[offset]
		if op.Target != 0 {
			if target := index[key(op.Actor, op.Target)]; target != 0 {
				runs[target].hidden = op.Undo
			}
			continue
		}
		i := offset + 1
		runs[i] = run{op: op, length: utf8.RuneCountInString(op.Insert)}
		index[key(op.Actor, op.Seq)] = i
		if op.Insert != "" {
			parent := index[key(op.After.Actor, op.After.Seq)]
			if op.After == (ID{}) || (parent != 0 && parent < i && op.After.Offset >= 0 && op.After.Offset < runs[parent].length) {
				runs[parent].children = append(runs[parent].children, i)
			}
		}
	}
	for i := range runs {
		r := &runs[i]
		if r.op == nil || r.hidden {
			continue
		}
		for _, id := range r.op.Delete {
			p := &runs[index[key(id.Actor, id.Seq)]]
			if p.hidden || id.Offset < 0 || id.Offset >= p.length {
				continue
			}
			if p.deleted == nil {
				p.deleted = make([]uint64, (p.length+63)/64)
			}
			p.deleted[id.Offset/64] |= 1 << (id.Offset % 64)
		}
	}
	for i := range runs {
		// Merge sorts by clock then actor. At equal offsets visit the
		// latest insert first, breaking concurrent ties by descending actor.
		if len(runs[i].children) > 1 {
			slices.SortFunc(runs[i].children, func(a, b int) int {
				return cmp.Or(cmp.Compare(runs[a].op.After.Offset, runs[b].op.After.Offset), cmp.Compare(b, a))
			})
		}
	}

	// Tombstoned anchors still lead to live descendants. Use an explicit
	// stack since typing at the end can nest an entire history of edits.
	var v View
	stack := []int{0}
	for len(stack) > 0 {
		r := &runs[stack[len(stack)-1]]
		if len(r.children) == 0 {
			r.appendUntil(&v, r.length)
			stack = stack[:len(stack)-1]
			continue
		}
		child := r.children[0]
		r.children = r.children[1:]
		if r.op != nil {
			r.appendUntil(&v, runs[child].op.After.Offset+1)
		}
		stack = append(stack, child)
	}
	return v
}

func (r *run) appendUntil(v *View, end int) {
	if r.hidden || end <= r.offset {
		return
	}
	text := r.op.Insert
	start, first := r.pos, r.offset
	if r.deleted == nil && end == r.length {
		r.pos, r.offset = len(text), end
	}
	for r.offset < end {
		_, size := utf8.DecodeRuneInString(text[r.pos:])
		if r.deleted != nil && (r.deleted[r.offset/64]>>(r.offset%64))&1 != 0 {
			v.add(r.op, text[start:r.pos], first, r.offset)
			start, first = r.pos+size, r.offset+1
		}
		r.pos += size
		r.offset++
	}
	v.add(r.op, text[start:r.pos], first, end)
}

func (v *View) add(op *Operation, text string, first, end int) {
	if first == end {
		return
	}
	v.pieces = append(v.pieces, piece{ID{op.Actor, op.Seq, first}, text, end - first})
	v.length += end - first
	v.bytes += len(text)
}

func (v View) Text() string {
	if len(v.pieces) == 1 {
		return v.pieces[0].text
	}
	var b strings.Builder
	b.Grow(v.bytes)
	for _, p := range v.pieces {
		b.WriteString(p.text)
	}
	return b.String()
}

// IDAt returns the stable ID of a visible rune, or the root outside the score.
func (v View) IDAt(index int) ID {
	if index < 0 {
		return ID{}
	}
	for _, p := range v.pieces {
		if index < p.length {
			id := p.first
			id.Offset += index
			return id
		}
		index -= p.length
	}
	return ID{}
}

// Index returns the rune position of id, or -1 if it is no longer visible.
func (v View) Index(id ID) int {
	n := 0
	for _, p := range v.pieces {
		if id.Seq == p.first.Seq && id.Actor == p.first.Actor && id.Offset >= p.first.Offset && id.Offset-p.first.Offset < p.length {
			return n + id.Offset - p.first.Offset
		}
		n += p.length
	}
	return -1
}

func (v View) ids(start, count int) []ID {
	if count == 0 {
		return nil
	}
	ids := make([]ID, 0, count)
	for _, p := range v.pieces {
		if start < p.length {
			id := p.first
			id.Offset += start
			for range min(p.length-start, count-len(ids)) {
				ids = append(ids, id)
				id.Offset++
			}
			if len(ids) == count {
				break
			}
		}
		start = max(0, start-p.length)
	}
	return ids
}

// Visible materializes the text and the full set of stable rune identities.
func (d *Document) Visible() (string, []ID) {
	v := d.View()
	return v.Text(), v.ids(0, v.length)
}
