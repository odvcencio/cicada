package main

import (
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestSoundDeskPhraseOptInControl(t *testing.T) {
	p := production.Presets[0]
	v := workspace{Valid: true, Project: &project.Project{Tracks: []project.Track{{ID: "keys", Kind: "piano"}}}}
	unchecked := gosx.RenderHTML(deskDestinations(v, true, url.Values{"destination": {"keys"}}, p))
	if !strings.Contains(unchecked, `name="keepphrase"`) || strings.Contains(unchecked, `name="keepphrase" value="yes" checked`) {
		t.Fatal("phrase transfer must be an explicit opt-in")
	}
	q := deskValues(url.Values{"keepphrase": {"yes"}})
	checked := gosx.RenderHTML(deskDestinations(v, true, url.Values{"destination": {"keys"}, "keepphrase": {q.Get("keepphrase")}}, p))
	if !strings.Contains(checked, `name="keepphrase" value="yes" checked`) {
		t.Fatal("checked phrase opt-in did not survive control redirect")
	}
	if !strings.Contains(unchecked, `name="keepmaster" value="yes"`) || strings.Contains(unchecked, `name="keepmaster" value="yes" checked`) {
		t.Fatal("master transfer must be an explicit opt-in")
	}
	q = deskValues(url.Values{"destination": {"keys"}, "keepmaster": {"yes"}})
	master := gosx.RenderHTML(deskDestinations(v, true, q, p))
	if !strings.Contains(master, `name="keepmaster" value="yes" checked`) {
		t.Fatal("checked master opt-in did not survive control redirect")
	}
	p.Chain = "dry"
	if strings.Contains(gosx.RenderHTML(deskDestinations(v, true, q, p)), `name="keepmaster"`) {
		t.Fatal("a dry patch has no master chain to transfer")
	}
}
