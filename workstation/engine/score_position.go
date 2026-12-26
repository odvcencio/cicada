package main

import (
	"sort"
	"unicode/utf16"
)

// A check reports one-based Unicode scalar coordinates. The textarea uses
// UTF-16 offsets. Index once at the first jump, keeping one checkpoint per
// 2 KiB even when the entire score is a single line.
type scorePositions struct {
	text  string
	marks []scorePosition
}

type scorePosition struct {
	start, units, line, column int
}

func (p *scorePosition) advance(r rune) {
	if r == '\n' {
		p.line++
		p.column = 1
	} else {
		p.column++
	}
	p.units += utf16.RuneLen(r)
}

func indexScorePositions(text string) *scorePositions {
	const stride = 2048
	p := scorePosition{line: 1, column: 1}
	marks := make([]scorePosition, 1, 1+len(text)/stride)
	marks[0] = p
	if len(text) > stride {
		for at, r := range text {
			if at-p.start >= stride {
				p.start = at
				marks = append(marks, p)
			}
			p.advance(r)
		}
	}
	return &scorePositions{text: text, marks: marks}
}

func (s *scorePositions) offset(line, column int) (int, bool) {
	if line < 1 || column < 1 {
		return 0, false
	}
	next := sort.Search(len(s.marks), func(i int) bool {
		p := s.marks[i]
		return p.line > line || p.line == line && p.column > column
	})
	p := s.marks[next-1]
	for _, r := range s.text[p.start:] {
		if p.line == line && (p.column == column || r == '\n') {
			return p.units, true
		}
		p.advance(r)
	}
	return p.units, p.line == line
}
