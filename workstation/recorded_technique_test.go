package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestRecordedTechniqueOptionsFollowThePack(t *testing.T) {
	p := &project.Project{Tracks: []project.Track{{ID: "viola", Kind: "alto"}, {ID: "violin", Kind: "first"}},
		Samplers: []project.Sampler{{Name: "alto", Pack: "alto.json"}, {Name: "first", Pack: "first.json"}}}
	w := workspace{Project: p, PackArticulations: map[string][]string{
		"viola": {"pizzicato"}, "violin": {"spiccato", "tremolo"},
	}}
	names, ok := performanceArticulations(w, "opening", "violin")
	html := gosx.RenderHTML(articulationSelect(nil, "tremolo", names))
	if !ok || !strings.Contains(html, "Tremolo") || !strings.Contains(html, "Spiccato") || strings.Contains(html, "Pizzicato") {
		t.Fatal(html)
	}
	if !strings.Contains(gosx.RenderHTML(articulationSelect(nil, "tremolo", nil)), "Tremolo") {
		t.Fatal("a missing pack hid the saved technique")
	}
}
