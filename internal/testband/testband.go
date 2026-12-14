// Package testband builds a small marching band for tests: a sampler track that
// plays a chord and single notes, and a kit with a lane bound to a sample pack.
package testband

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/testpack"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Project is a small band: a sampler track that plays a chord and single
// notes from a pack with a soft and a loud layer, and a kit whose snare lane
// is a note of another pack. Notes sound at velocity 100, so the soft layer
// of the lower keys is a recording that pruning may drop.
func Project(t *testing.T) (*project.Project, string) {
	source, dir := Source(t)
	score, ds := notation.Parse([]byte(source))
	p, more := project.FromScore(score)
	if p == nil {
		t.Fatalf("fixture: %+v %+v\n%s", ds, more, source)
	}
	return p, dir
}

// Source writes the packs of the band under a new project folder and returns
// the score that plays them and the folder.
func Source(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	horn := testpack.Write(t, dir, testpack.Options{ID: "horn", Assets: 6, Frames: 2048, Zones: []testpack.Zone{
		{KeyLow: 48, KeyHigh: 59, VelocityLow: 1, VelocityHigh: 63},
		{KeyLow: 48, KeyHigh: 59, VelocityLow: 64, VelocityHigh: 127},
		{KeyLow: 60, KeyHigh: 71, VelocityLow: 1, VelocityHigh: 63},
		{KeyLow: 60, KeyHigh: 71, VelocityLow: 64, VelocityHigh: 127},
		{KeyLow: 72, KeyHigh: 83, VelocityLow: 1, VelocityHigh: 63},
		{KeyLow: 72, KeyHigh: 83, VelocityLow: 64, VelocityHigh: 127},
	}})
	snare := testpack.Write(t, dir, testpack.Options{ID: "snare", Assets: 2, Frames: 1024, Zones: []testpack.Zone{{KeyLow: 60, KeyHigh: 60, OneShot: true}, {KeyLow: 62, KeyHigh: 62, OneShot: true}}})
	var source strings.Builder
	source.WriteString("cicada 2\ntempo 120\n")
	source.WriteString(horn.Sampler("shorn", 6))
	source.WriteString(snare.Sampler("ssn", 4))
	source.WriteString("kit band { sd = ssn.c4 }\n")
	source.WriteString("track lead shorn {}\ntrack drums band {}\n")
	source.WriteString("pattern melody notes steps=8 { [c4 e4 g4] . c5 . g4 . . . }\n")
	source.WriteString("pattern beat drums steps=8 { sd: x.x.x.x. }\n")
	source.WriteString("scene main { lead = melody drums = beat }\nsong { main*2 }\n")
	return source.String(), dir
}
