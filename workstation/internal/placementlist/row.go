// Package placementlist defines the columns shared by the arrangement
// renderer and its in-page, read-only list of placement shortcuts.
package placementlist

// A dense arrangement carries one compact array per placement in time
// order. Keep the search fields first. The rest are display strings and
// links resolved by the same server that rendered the timeline.
const (
	ID = iota
	Track
	Content
	Start
	End
	Length
	Source
	Pattern
	columns
)

type Row [columns]string

const PageSize = 32
const MaxInline = 96
