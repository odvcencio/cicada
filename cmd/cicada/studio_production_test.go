package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"m31labs.dev/cicada/internal/monitor"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/render"
)

func TestStudioProductionPreview(t *testing.T) {
	isolateState(t)
	const main = "cicada 2\ntempo 124\ntrack keys piano { level = -5dB }\nscene start { keys = riff }\nsong { start*4 }\n"
	const peer = "pattern riff { c4 . e4 . }\n"
	pr := newRenderProposalProject(t, main, peer)
	const path = "/api/production/preview"
	revision, err := capturedScoreRevision(pr.path, []byte(main))
	if err != nil {
		t.Fatal(err)
	}
	in := production.Preview{
		Patch: production.Presets[0], Target: production.Target{Track: "keys", Mode: "voice"}, Bar: 2, Bars: 2,
		Revision: studioRevision([]byte(main)), SourceRevision: revision, Generation: readGenerationBestEffort(pr.path),
	}
	for _, mode := range []string{"voice", "rack"} {
		in.Target.Mode = mode
		resp := studioCall(t, pr.handler, path, in)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", mode, resp.Code, resp.Body)
		}
		var pair monitor.Pair
		if err := json.Unmarshal([]byte(resp.Header().Get(monitor.Header)), &pair); err != nil || !pair.Valid() || pair.MatchedLUFS == nil || pair.Identical || resp.Body.Len() != pair.ABytes+pair.BBytes {
			t.Fatalf("invalid pair %+v %v", pair, err)
		}
		a, b := resp.Body.Bytes()[:pair.ABytes], resp.Body.Bytes()[pair.ABytes:]
		if !bytes.HasPrefix(a, []byte("RIFF")) || !bytes.HasPrefix(b, []byte("RIFF")) || bytes.Equal(a, b) {
			t.Fatal("missing before or after PCM")
		}
		for path, original := range map[string]string{pr.path: main, pr.peer: peer} {
			if data, err := os.ReadFile(path); err != nil || string(data) != original {
				t.Fatalf("preview changed %s: %v", path, err)
			}
		}
		if readGenerationBestEffort(pr.path) != in.Generation {
			t.Fatal("preview advanced generation")
		}

		// Commit to a separate project so the rest of the test can keep
		// checking the original revision. Monitor trims must stay out of B.
		saved := newRenderProposalProject(t, main, peer)
		env, err := production.SessionEdit(in.Patch, in.Target)
		if err != nil {
			t.Fatal(err)
		}
		env.Revision = in.Revision
		if r := studioCall(t, saved.handler, "/api/intents", env); r.Code != http.StatusOK {
			t.Fatalf("%s save: %d %s", mode, r.Code, r.Body)
		}
		score, err := inspectScore(saved.path)
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		opt := render.Options{SampleRate: 48000, Bits: 24, From: 1, Bars: 2}
		if _, err := render.WAV(score.score, opt, &want); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, want.Bytes()) {
			t.Fatalf("%s preview differs from the saved render of bars 2–3", mode)
		}
	}
	for _, tc := range []struct {
		change func(*production.Preview)
		want   int
	}{
		{func(p *production.Preview) { p.Bar = 0 }, 400},
		{func(p *production.Preview) { p.Bars = 5 }, 400},
		{func(p *production.Preview) { p.Target.Mode = "new" }, 400},
		{func(p *production.Preview) { p.Generation = "" }, 409},
		{func(p *production.Preview) { p.SourceRevision = "old" }, 409},
		{func(p *production.Preview) { p.Revision = "old" }, 409},
		{func(p *production.Preview) { p.Target.Track = "master" }, 422},
	} {
		bad := in
		tc.change(&bad)
		if resp := studioCall(t, pr.handler, path, bad); resp.Code != tc.want {
			t.Fatalf("wanted %d, got %d %s", tc.want, resp.Code, resp.Body)
		}
	}
	if err := os.WriteFile(pr.peer, []byte(peer+"// changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if resp := studioCall(t, pr.handler, path, in); resp.Code != 409 {
		t.Fatalf("peer change: %d", resp.Code)
	}
}
