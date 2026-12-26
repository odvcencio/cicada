package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/workstation/internal/enginebuild"
)

// The UI exchanges projections with the native service. Compiler/parser and
// DSP dependencies here doubled the engine payload and delayed Studio startup.
func TestBrowserEngineKeepsHostDependenciesOut(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./engine")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOWORK=off")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser dependency graph: %v\n%s", err, output)
	}
	for _, dep := range strings.Fields(string(output)) {
		if dep == "m31labs.dev/cicada/project" || dep == "m31labs.dev/cicada/notation" || dep == "m31labs.dev/cicada/kernel/engine" {
			t.Errorf("browser engine links host dependency %s", dep)
		}
	}
}

// The engine sends requests through the browser's fetch (engine/fetch_js.go).
// Calling net/http's client linked its js/wasm transport, which misreported
// finished responses, and its TLS, HTTP/2 and certificate code: moving nine
// call sites to fetch took the engine from 16,733,505 to 11,493,199 bytes
// (2026-11-10, make engine-size-report).
//
// What this guarantees: no package in the engine's js/wasm dependency graph
// other than the standard library and GoSX's hub/client imports net/http or
// crypto/tls directly, so a Cicada package (or a new third-party one) cannot
// bring the client back. What it does not: net/http, crypto/tls, crypto/x509
// and mime/multipart are still linked through hub/client, which imports
// net/http for one header type (the linker keeps only its package
// initialization); a new dependency reached through hub/client would pass
// here. TestBrowserEngineStandardLibraryIsKnown catches that case: any
// standard-library package new to the graph fails it. Remove hub/client from
// the list below when GoSX drops that import.
func TestBrowserEngineSendsRequestsThroughFetch(t *testing.T) {
	allowed := map[string]bool{"m31labs.dev/gosx/hub/client": true}
	for _, pkg := range engineGraph(t, enginebuild.Tags) {
		if pkg.standard || allowed[pkg.path] {
			continue
		}
		for _, dep := range pkg.imports {
			if dep == "net/http" || strings.HasPrefix(dep, "net/http/") || dep == "crypto/tls" {
				t.Errorf("%s imports %s; the browser engine sends requests with nativeRequest (engine/native_request.go)", pkg.path, dep)
			}
		}
	}
}

// Every standard-library package in the engine's graph must be listed in
// testdata/engine-std-packages.txt. A new one fails until someone adds it with
// a reason, after checking its size (make engine-size-report).
func TestBrowserEngineStandardLibraryIsKnown(t *testing.T) {
	data, err := os.ReadFile("testdata/engine-std-packages.txt")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	listed := ""
	for _, line := range strings.Split(string(data), "\n") {
		line, comment, _ := strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if strings.TrimSpace(comment) == "go version" {
			listed = line
			continue
		}
		if line != "" {
			known[line] = true
		}
	}
	// The standard library's package graph differs between Go releases, so
	// the list holds for the Go version that produced it.
	cmd := exec.Command("go", "env", "GOVERSION")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOWORK=off")
	version, err := cmd.Output()
	if err != nil {
		t.Fatalf("go env GOVERSION: %v", err)
	}
	if got := strings.TrimSpace(string(version)); got != listed {
		t.Skipf("testdata/engine-std-packages.txt lists %s's packages; this is %s", listed, got)
	}
	seen := map[string]bool{}
	for _, pkg := range engineGraph(t, enginebuild.Tags) {
		if !pkg.standard {
			continue
		}
		seen[pkg.path] = true
		if !known[pkg.path] {
			t.Errorf("the browser engine now links standard-library package %s; add it to testdata/engine-std-packages.txt with a reason, or remove the import that brings it", pkg.path)
		}
	}
	for pkg := range known {
		if !seen[pkg] {
			t.Logf("%s is listed but no longer linked; remove it from testdata/engine-std-packages.txt", pkg)
		}
	}
}

// The UI engine uses the VM for DOM reconciliation. Keep an exact check on
// the files its core build excludes and on the Scene3D stub that replaces them.
func TestEngineBuildTagsOnlyChangeCanvasAndSceneAdapters(t *testing.T) {
	files := func(tags string) map[string][]string {
		out := map[string][]string{}
		for _, pkg := range engineGraph(t, tags) {
			out[pkg.path] = pkg.files
		}
		return out
	}
	plain, tagged := files(""), files(enginebuild.Tags)
	const vm = "m31labs.dev/gosx/client/vm"
	for path, list := range tagged {
		before, ok := plain[path]
		if !ok {
			t.Errorf("the build tags add package %s to the engine", path)
		} else if path != vm && !slices.Equal(list, before) {
			t.Errorf("the build tags change the files of %s:\n without: %v\n with:    %v", path, before, list)
		}
	}
	difference := func(a, b []string) []string {
		var only []string
		for _, name := range a {
			if !slices.Contains(b, name) {
				only = append(only, name)
			}
		}
		slices.Sort(only)
		return only
	}
	removed := []string{
		"canvas_board_adapter.go", "canvas_board_server.go", "clip_motion.go",
		"scene_adapter.go", "scene_group_spin.go", "scene_material_motion.go",
		"scene_motion.go", "scene_render_bundle.go", "scene_resolver.go",
	}
	if got := difference(plain[vm], tagged[vm]); !slices.Equal(got, removed) {
		t.Errorf("core VM excludes %v, want %v", got, removed)
	}
	if got := difference(tagged[vm], plain[vm]); !slices.Equal(got, []string{"scene_adapter_core.go"}) {
		t.Errorf("core VM adds %v, want only the Scene3D stub", got)
	}
	for _, gone := range []string{"m31labs.dev/gosx/render/bundle", "image/jpeg", "image/png", "image/gif"} {
		if _, ok := tagged[gone]; ok {
			t.Errorf("the engine still links %s", gone)
		}
	}
}

type graphPackage struct {
	path     string
	standard bool
	files    []string
	imports  []string
}

// engineGraph lists every package of the js/wasm engine build.
func engineGraph(t *testing.T, tags string) []graphPackage {
	t.Helper()
	cmd := exec.Command("go", "list", "-tags="+tags, "-deps", "-f", "{{.ImportPath}}\t{{.Standard}}\t{{join .GoFiles \",\"}}\t{{join .Imports \",\"}}", "./engine")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOWORK=off")
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("browser dependency graph: %v", err)
	}
	var graph []graphPackage
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			t.Fatalf("unexpected go list line %q", line)
		}
		split := func(s string) []string {
			if s == "" {
				return nil
			}
			return strings.Split(s, ",")
		}
		graph = append(graph, graphPackage{path: f[0], standard: f[1] == "true", files: split(f[2]), imports: split(f[3])})
	}
	return graph
}
