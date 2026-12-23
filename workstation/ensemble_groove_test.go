package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/gosx"
)

func TestEnsembleGrooveReview(t *testing.T) {
	v := workspace{Revision: "r", SourceRevision: "s", Generation: "g", Project: ensembleProject(t, []byte(ensembleFixture+`
pattern guide performance length=3840ticks {
 note 42 at=0ticks length=90ticks velocity=67;
 note 42 at=980ticks length=90ticks velocity=110;
}
pattern bass performance length=3840ticks {
 note 36 at=10ticks length=90ticks velocity=67;
}
`))}
	s := new(studioApp)
	r := httptest.NewRequest("POST", ensemblePath, nil)
	f, _ := url.ParseQuery("mode=groove&pattern=phrase&also=bass&guide=guide&swing=58&timing=80&velocity=50&step_ticks=240&action=preview")
	r.PostForm = f
	r.Form = f
	html := gosx.RenderHTML(ensembleView(v, r, "/studio", gosx.Node{}))
	if !strings.Contains(html, "Preview groove") || strings.Contains(html, `value="apply"`) || !strings.Contains(html, "1/16 triplet") {
		t.Fatal(html)
	}
	preview, p, err := s.ensembleSubmission(v, r)
	if err != nil || !preview.DryRun || len(preview.Intents) != 2 || p.Grooves[0].Swing != 0 || p.Grooves[1].Entity != "pattern:bass" {
		t.Fatal(preview, p, err)
	}
	summary, err := grooveSummary(v.Project, p.Grooves)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3 of 3 notes moved", "32 ticks early", "44 ticks late", "1 of 1 notes moved", "3 velocity changes"} {
		if html := gosx.RenderHTML(summary); !strings.Contains(html, want) {
			t.Fatal(want, html)
		}
	}
	data, _ := json.Marshal(p)
	f.Set("action", "apply")
	f.Set("timing", "1")
	f.Set("pattern", "guide")
	f.Del("also")
	for _, tc := range []struct{ kind, owner string }{{"desk-review", ""}, {grooveReviewKind, "elsewhere"}, {grooveReviewKind, ""}} {
		key, err := s.storeDraft(string(data), v.Revision, tc.owner, tc.kind)
		if err != nil {
			t.Fatal(err)
		}
		f.Set("review", key)
		saved, _, err := s.ensembleSubmission(v, r)
		if tc.kind != grooveReviewKind || tc.owner != "" {
			if err == nil {
				t.Fatal("accepted unrelated draft")
			}
			continue
		}
		preview.DryRun = false
		if err != nil || !reflect.DeepEqual(saved, preview) {
			t.Fatal("review changed", saved, err)
		}
	}
	for _, stale := range []workspace{{Revision: "other", SourceRevision: "s", Generation: "g"}, {Revision: "r", SourceRevision: "other", Generation: "g"}, {Revision: "r", SourceRevision: "s", Generation: "other"}} {
		if _, _, err := s.ensembleSubmission(stale, r); err == nil {
			t.Fatal("replayed stale review")
		}
	}
}

func TestEnsembleGrooveGrid(t *testing.T) {
	s := new(studioApp)
	r := httptest.NewRequest("POST", ensemblePath, nil)
	f, _ := url.ParseQuery("mode=groove&action=preview&pattern=phrase&swing=50&timing=100&velocity=50&step_ticks=480")
	r.PostForm = f
	env, _, err := s.ensembleSubmission(workspace{}, r)
	if err != nil || !env.DryRun || len(env.Intents) != 1 {
		t.Fatal(env, err)
	}
	op := env.Intents[0].(*edit.ApplyGroove)
	if op.Velocity != 0 || op.Swing != 50 || op.StepTicks != 480 || op.Timing != 100 {
		t.Fatal(op)
	}
	for _, pair := range [][2]string{{"also", "phrase"}, {"guide", "phrase"}, {"step_ticks", "oops"}, {"timing", "1.1"}, {"swing", ""}} {
		old := f.Get(pair[0])
		f.Set(pair[0], pair[1])
		if _, _, err := s.ensembleSubmission(workspace{}, r); err == nil {
			t.Fatal("accepted", pair)
		}
		if old == "" {
			f.Del(pair[0])
		} else {
			f.Set(pair[0], old)
		}
	}
}
