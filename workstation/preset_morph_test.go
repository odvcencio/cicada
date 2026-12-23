package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestLivePresetMorph(t *testing.T) {
	v := workspace{Edition: 2, Revision: "rev", SourceRevision: "src", Generation: "4", Project: &project.Project{Edition: 2, Tracks: []project.Track{{ID: "bass", Kind: "acid"}}}, Source: `cicada 2
preset soft { instrument = acid cutoff = 220Hz }
preset hard { instrument = acid cutoff = 3000Hz }
track bass acid {}
`}
	html := gosx.RenderHTML((&studioApp{}).morphControls(v, "token"))
	for _, key := range []string{"Create morph for bass", "Add unassigned macro", "source_revision", "generation", "soft", "hard", "/__actions/preset-morph"} {
		if !strings.Contains(html, key) {
			t.Fatal(key, html)
		}
	}
	payload, err := morphPayload(map[string]string{"track": "bass", "position": "0.75", "smooth_ms": "50"})
	if err != nil || !isCoreWritePOST("/api/sound", payload) || isCoreWritePOST("/api/sound", map[string]string{"action": "status"}) {
		t.Fatal(payload, err)
	}
}
