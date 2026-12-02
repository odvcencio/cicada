package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupScriptRevalidatesItsExactContent(t *testing.T) {
	first := httptest.NewRecorder()
	serveStartupScript(first, httptest.NewRequest(http.MethodGet, "/studio-startup.js", nil))
	if first.Code != http.StatusOK || first.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || first.Body.Len() == 0 {
		t.Fatal("startup helper unavailable")
	}
	request := httptest.NewRequest(http.MethodGet, "/studio-startup.js", nil)
	request.Header.Set("If-None-Match", first.Header().Get("ETag"))
	second := httptest.NewRecorder()
	serveStartupScript(second, request)
	if second.Code != http.StatusNotModified || second.Body.Len() != 0 {
		t.Fatal("unchanged startup helper was not revalidated")
	}
}

func TestWorkstationHasNoHandWrittenAppJS(t *testing.T) {
	entries, err := os.ReadDir("assets")
	if err != nil {
		t.Fatal(err)
	}
	var jsFiles []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".js") {
			jsFiles = append(jsFiles, entry.Name())
		}
	}
	if len(jsFiles) != 1 || jsFiles[0] != "studio-startup.js" {
		t.Fatalf("workstation/assets/*.js = %v; want only [studio-startup.js]", jsFiles)
	}
	startup, err := os.ReadFile(filepath.Join("assets", "studio-startup.js"))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Count(startup, []byte("\n"))
	if len(startup) > 0 && startup[len(startup)-1] != '\n' {
		lines++
	}
	if lines > 85 {
		t.Fatalf("assets/studio-startup.js has %d lines; want <= 85", lines)
	}
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range goFiles {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "ctx.InlineScript(") {
			t.Errorf("%s still calls ctx.InlineScript(", path)
		}
	}
}
