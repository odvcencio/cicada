package main

import (
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCPWingbeat(t *testing.T) {
	agentProject(t)
	s, _ := openAgentProject(t)
	command := func(fields, code string) visualStatus {
		t.Helper()
		doc, bad := mcpDocument(t, "studio_sound", `{"action":"wingbeat"`+fields+"}")
		if bad != (code != "") || bad && documentError(doc) != code {
			t.Fatalf("%s: expected %s, got %v", fields, code, doc)
		}
		if bad {
			return visualStatus{}
		}
		var out visualStatus
		if err := json.Unmarshal(mustMarshal(doc["result"]), &out); err != nil || out.Schema != "cicada.wingbeat.v1" {
			t.Fatal(err, doc)
		}
		return out
	}
	status := command("", "")
	if status.Score == nil || status.Score.Notes == 0 || status.SourceRevision == "" || len(status.Presets) < 4 {
		t.Fatal(status)
	}
	command(`,"mode":"mix","preset_a":"bad","preset_b":"Iris"`, "mix")
	status = command(`,"mode":"mix","preset_a":"Halo","preset_b":"Tidal","position":0.38`, "")
	if status.Mix.Position != .38 || status.Mix.A != "Halo" {
		t.Fatal(status.Mix)
	}
	if cue := command(`,"mode":"perform"`, "").Cue; cue.ID == 0 || cue.Mode != "perform" {
		t.Fatal(cue)
	}
	routes := s.domainRoutes()
	get := func(path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/api/wingbeat"+path, nil))
		if w.Code != code {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		return w
	}
	get("/frame?tick=-1", 400)
	frame := get("/frame?tick=240", 200)
	if !strings.Contains(frame.Header().Get("X-Wingbeat-Frame"), `"tick":240`) {
		t.Fatal(frame.Header())
	}
	if _, err := jpeg.Decode(frame.Body); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://127.0.0.1/api/wingbeat", strings.NewReader(`{"mode":"close"}`))
	r.Header.Set("Origin", "http://other.example")
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	command(`,"mode":"export","source_revision":"stale"`, "stale_source")
	export := fmt.Sprintf(`,"mode":"export","to":1,"source_revision":%q`, status.SourceRevision)
	job := command(export, "").Movie
	if job.Look.To == nil || *job.Look.To != 1 || job.State != "rendering" {
		t.Fatal(job)
	}
	command(export, "busy")
	command(`,"mode":"cancel","take_id":"other"`, "stale_job")
	command(fmt.Sprintf(`,"mode":"cancel","take_id":%q`, job.ID), "")
	s.wingbeat.mu.Lock()
	done := s.wingbeat.done
	s.wingbeat.mu.Unlock()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("cancel did not finish")
	}
	if out := command("", ""); out.Movie.State != "cancelled" || out.Artifact != nil {
		t.Fatal(out)
	}
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(s.path), "exports"))
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	get("/movie/"+job.ID, 404)
}
