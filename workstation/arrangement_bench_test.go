package main

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// Exercise a keyboard arrangement and linked drum edits with independent
// takes, source rates and tempo steps. Rendering includes the Studio links
// a musician receives on navigation and after an arrangement edit.
func benchmarkArrangement(tracks, cuts int, audio bool) workspace {
	p := &project.Project{Edition: 2, TempoMilli: 120000, Arrange: &project.Arrangement{}}
	if !audio {
		p.Patterns = []project.Pattern{{ID: "pulse", Kind: "notes", Steps: 4}}
	}
	for i := range tracks {
		name := fmt.Sprintf("track%d", i)
		kind := "piano"
		if audio {
			kind = "audio"
			rate := []int{44100, 48000}[i%2]
			p.Assets = append(p.Assets, project.Asset{Name: name, RateHz: rate, Frames: int64(rate * cuts), Channels: 1})
		}
		p.Tracks = append(p.Tracks, project.Track{ID: name, Kind: kind})
		for j := range cuts {
			id := fmt.Sprintf("place%d-%d", i, j)
			content := "pulse"
			if audio {
				start := int64(j) * 12000
				content = fmt.Sprintf("clip%d-%d", i, j)
				p.Clips = append(p.Clips, project.Clip{Name: content, Asset: name, StartFrame: start, EndFrame: start + 12000, FadeInFrames: 128, FadeOutFrames: 128})
			}
			p.Arrange.Placements = append(p.Arrange.Placements, project.Placement{ID: id, Track: name, Content: content, AtTick: int64(j) * 240, LengthTicks: 240})
		}
	}
	if audio {
		for j := 1; j < cuts/16; j++ {
			p.Arrange.Tempos = append(p.Arrange.Tempos, project.TempoChange{Bar: j, BPMMilli: 100000 + (j%8)*1000})
		}
	}
	return workspace{Project: p, Valid: true, Revision: "current", SourceRevision: "sources", ProjectRevision: "project", Generation: "7"}
}

func BenchmarkStudioPlacementPage(b *testing.B) {
	for _, fixture := range []struct {
		name         string
		tracks, cuts int
		audio        bool
	}{
		{"Keys1024", 1, 1024, false}, {"Drums16x128", 16, 128, true},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			v := benchmarkArrangement(fixture.tracks, fixture.cuts, fixture.audio)
			ctx := &server.Context{Request: httptest.NewRequest("GET", "/studio?tab=arrange&placement=place0-0", nil)}
			app := &studioApp{}
			b.ReportAllocs()
			var size int
			for b.Loop() {
				body := app.placementArrangement(ctx, v, "csrf", "place0-0")
				page := gosx.RenderHTML(shellPanelLinks(ctx.Request.URL, body, true))
				size = len(page)
			}
			b.ReportMetric(float64(size), "HTML-bytes/op")
		})
	}
}
