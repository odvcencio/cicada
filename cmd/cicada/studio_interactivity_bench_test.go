package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/project"
)

// interactivityFixture builds a 32-track, 8-group-bus, 4-return, 16-scene
// project split across main.cicada and an imported parts.cicada, with
// insert chains, sends and automation.
func interactivityFixture(t *testing.T) (*studio, string, string) {
	t.Helper()
	dir := t.TempDir()
	trackBlock := func(i int) string {
		level := "-6dB"
		if i == 1 {
			level = "-4dB"
		}
		if i == 17 {
			level = "-5dB"
		}
		send := "dly"
		if i%2 == 0 {
			send = "verb"
		}
		return fmt.Sprintf("track t%02d acid {\n  level = %s\n  mute = off\n  insert = drv_a -> drv_b\n  send %s = 0.25\n  out = grp%02d\n}\n\n",
			i, level, send, (i-1)%8+1)
	}
	patternBlock := func(i int) string {
		return fmt.Sprintf("pattern p%02d acid {\n  1 . 5 .\n}\n\n", i)
	}

	var main strings.Builder
	main.WriteString("cicada 2\n\ntitle \"Interactivity bench\"\n\ntempo 120\n\nkey a minor\n\n")
	main.WriteString("fx drv_a drive {}\n\nfx drv_b drive {}\n\nfx bus_comp comp {}\n\n")
	main.WriteString("fx dly delay {\n  feedback = 0.35\n}\n\nfx shim reverb {}\n\nfx verb reverb {}\n\nfx amb reverb {}\n\n")
	main.WriteString("bus music {\n  insert = bus_comp\n}\n\nbus sfx {}\n\n")
	for g := 1; g <= 8; g++ {
		fmt.Fprintf(&main, "bus grp%02d {\n  insert = bus_comp\n}\n\n", g)
	}
	main.WriteString("master {\n  level = -1dB\n  mute = off\n  solo = off\n  insert = none\n}\n\n")
	for i := 1; i <= 16; i++ {
		main.WriteString(trackBlock(i))
	}
	for i := 1; i <= 16; i++ {
		main.WriteString(patternBlock(i))
	}
	main.WriteString("automate t01.cutoff {\n  @1.1.1 400Hz\n  @5.1.1 2400Hz exponential\n}\n\n")
	main.WriteString("automate t03.pan {\n  @1.1.1 -0.6\n  @3.1.1 0.6 smooth\n  @5.1.1 -0.6 curve -1\n}\n\n")

	var parts strings.Builder
	for i := 17; i <= 32; i++ {
		parts.WriteString(trackBlock(i))
	}
	for i := 17; i <= 32; i++ {
		parts.WriteString(patternBlock(i))
	}

	for s := 1; s <= 16; s++ {
		fmt.Fprintf(&main, "scene s%02d {", s)
		for i := 1; i <= 32; i++ {
			fmt.Fprintf(&main, " t%02d=p%02d", i, i)
		}
		main.WriteString(" }\n\n")
	}
	main.WriteString("song {\n")
	for s := 1; s <= 16; s++ {
		fmt.Fprintf(&main, "  s%02d\n", s)
	}
	main.WriteString("}\n")

	files := map[string]string{
		"cicada.mod":   "project bench\ncicada 2\nentry \"main.cicada\"\nsource \"main.cicada\"\nsource \"parts.cicada\"\n",
		"main.cicada":  main.String(),
		"parts.cicada": parts.String(),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mainPath := filepath.Join(dir, "main.cicada")
	s, err := newStudio(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	return s, mainPath, filepath.Join(dir, "parts.cicada")
}

func interactivityCall(handler http.Handler, path, ifNoneMatch string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:1234"
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestStudioInteractivityWorkspaceCache(t *testing.T) {
	s, mainPath, partsPath := interactivityFixture(t)
	handler := s.routes()

	cold := interactivityCall(handler, "/api/workspace", "")
	if cold.Code != http.StatusOK {
		t.Fatalf("cold workspace: %d %s", cold.Code, cold.Body.String())
	}
	etag := cold.Header().Get("ETag")
	if etag == "" {
		t.Fatal("cold workspace has no ETag")
	}
	if timing := cold.Header().Get("Server-Timing"); !strings.Contains(timing, "compile;dur=") || !strings.Contains(timing, "serialize;dur=") || !strings.Contains(timing, "total;dur=") {
		t.Fatalf("cold workspace Server-Timing %q", timing)
	}
	warm := interactivityCall(handler, "/api/workspace", "")
	if warm.Code != http.StatusOK || !bytes.Equal(cold.Body.Bytes(), warm.Body.Bytes()) {
		t.Fatalf("warm workspace differs: %d\ncold:\n%s\nwarm:\n%s", warm.Code, cold.Body.String(), warm.Body.String())
	}
	if got := warm.Header().Get("ETag"); got != etag {
		t.Fatalf("warm ETag %q != cold %q", got, etag)
	}

	notModified := interactivityCall(handler, "/api/workspace", etag)
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("If-None-Match: %d body %q", notModified.Code, notModified.Body.String())
	}
	if timing := notModified.Header().Get("Server-Timing"); !strings.Contains(timing, "compile;dur=") || !strings.Contains(timing, "total;dur=") {
		t.Fatalf("304 Server-Timing %q", timing)
	}

	// Editing the entry file must miss immediately with a new ETag.
	mainBytes, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	editedMain := bytes.Replace(mainBytes, []byte("-4dB"), []byte("-12dB"), 1)
	if bytes.Equal(editedMain, mainBytes) {
		t.Fatal("main edit did not change the fixture")
	}
	if err := os.WriteFile(mainPath, editedMain, 0o600); err != nil {
		t.Fatal(err)
	}
	afterMain := interactivityCall(handler, "/api/workspace", etag)
	if afterMain.Code != http.StatusOK || afterMain.Header().Get("ETag") == etag {
		t.Fatalf("after main edit: %d ETag %q (was %q)", afterMain.Code, afterMain.Header().Get("ETag"), etag)
	}
	etag = afterMain.Header().Get("ETag")

	// Editing only the imported file must also miss immediately.
	partsBytes, err := os.ReadFile(partsPath)
	if err != nil {
		t.Fatal(err)
	}
	editedParts := bytes.Replace(partsBytes, []byte("-5dB"), []byte("-11dB"), 1)
	if bytes.Equal(editedParts, partsBytes) {
		t.Fatal("parts edit did not change the fixture")
	}
	if err := os.WriteFile(partsPath, editedParts, 0o600); err != nil {
		t.Fatal(err)
	}
	afterParts := interactivityCall(handler, "/api/workspace", etag)
	if afterParts.Code != http.StatusOK || afterParts.Header().Get("ETag") == etag {
		t.Fatalf("after imported edit: %d ETag %q (was %q)", afterParts.Code, afterParts.Header().Get("ETag"), etag)
	}
	if !bytes.Contains(afterParts.Body.Bytes(), []byte("track t17 acid")) || !bytes.Contains(afterParts.Body.Bytes(), []byte("-11dB")) {
		t.Fatal("workspace after imported edit does not carry the new parts source")
	}

	// Warm p95 over the 32-track session.
	const iterations = 50
	durations := make([]time.Duration, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		rec := interactivityCall(handler, "/api/workspace", "")
		durations = append(durations, time.Since(start))
		if rec.Code != http.StatusOK {
			t.Fatalf("warm workspace %d: %s", rec.Code, rec.Body.String())
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 := durations[(95*len(durations)+99)/100-1]
	t.Logf("warm GET /api/workspace p95 over %d calls on 32-track session: %s (median %s)",
		iterations, p95, durations[len(durations)/2])
}

func TestStudioInteractivityMixerCacheAndAddressIndex(t *testing.T) {
	s, mainPath, _ := interactivityFixture(t)
	handler := s.routes()

	cold := interactivityCall(handler, "/api/mixer", "")
	if cold.Code != http.StatusOK {
		t.Fatalf("cold mixer: %d %s", cold.Code, cold.Body.String())
	}
	if timing := cold.Header().Get("Server-Timing"); !strings.Contains(timing, "compile;dur=") || !strings.Contains(timing, "build;dur=") || !strings.Contains(timing, "total;dur=") {
		t.Fatalf("cold mixer Server-Timing %q", timing)
	}
	var view studioMixerView
	if err := json.Unmarshal(cold.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tracks) != 32 {
		t.Fatalf("tracks = %d, want 32", len(view.Tracks))
	}
	groups := 0
	for _, bus := range view.Buses {
		if bus.Name != "music" && bus.Name != "sfx" {
			groups++
		}
	}
	if groups != 8 {
		t.Fatalf("group buses = %d, want 8 (buses %d)", groups, len(view.Buses))
	}
	if len(view.Returns) != 4 {
		t.Fatalf("returns = %d, want 4", len(view.Returns))
	}
	for _, track := range view.Tracks {
		if len(track.Inserts) == 0 {
			t.Fatalf("track %s has no insert chain", track.Name)
		}
	}

	warm := interactivityCall(handler, "/api/mixer", "")
	if warm.Code != http.StatusOK || !bytes.Equal(cold.Body.Bytes(), warm.Body.Bytes()) {
		t.Fatalf("warm mixer differs: %d\ncold:\n%s\nwarm:\n%s", warm.Code, cold.Body.String(), warm.Body.String())
	}
	if timing := warm.Header().Get("Server-Timing"); !strings.Contains(timing, "compile;dur=") || !strings.Contains(timing, "build;dur=") || !strings.Contains(timing, "total;dur=") {
		t.Fatalf("warm mixer Server-Timing %q", timing)
	}

	// The O(1) index must answer exactly like the linear scan, on every
	// address and on absent owners/parameters too.
	source, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	semantic, err := compileStudioSource(mainPath, source)
	if err != nil {
		t.Fatal(err)
	}
	addresses := project.ParamAddresses(semantic)
	index := buildMixerAddressIndex(addresses)
	owners := map[string]bool{"nope": true}
	params := map[string]bool{"nope": true}
	for _, address := range addresses {
		owners[address.Track] = true
		params[address.Param] = true
		if dot := strings.Index(address.Address, "."); dot > 0 {
			owners[address.Address[:dot]] = true
		}
	}
	for owner := range owners {
		for param := range params {
			for _, scope := range []string{"track", "bus", "master"} {
				want := mixerAddressFor(addresses, owner, param, scope)
				if got := mixerAddressFromIndex(index, owner, param, scope); got != want {
					t.Fatalf("index[%q %q %q] = %q, mixerAddressFor = %q", owner, param, scope, got, want)
				}
			}
		}
	}
	// Every scoped address is reachable under its own track/bus/master query.
	for _, address := range addresses {
		scope := "track"
		owner := address.Track
		if owner == "" {
			dot := strings.Index(address.Address, ".")
			if dot <= 0 {
				continue
			}
			scope, owner = "bus", address.Address[:dot]
		}
		if mixerAddressFromIndex(index, owner, address.Param, scope) == "" {
			t.Fatalf("address %+v unreachable via index (%s %q)", address, scope, owner)
		}
	}
}
