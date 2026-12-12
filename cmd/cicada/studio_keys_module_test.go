package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioKernelEndpointSelectsOptionalKeysModule(t *testing.T) {
	directory := t.TempDir()
	core, keys, vocals := filepath.Join(directory, "core.wasm"), filepath.Join(directory, "keys.wasm"), filepath.Join(directory, "vocals.wasm")
	modular, keysModular := filepath.Join(directory, "modular.wasm"), filepath.Join(directory, "keys-modular.wasm")
	for path, data := range map[string]string{core: "core-module", keys: "keys-module", vocals: "vocals-module", modular: "modular-module", keysModular: "keys-modular-module"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CICADA_KERNEL_WASM", core)
	t.Setenv("CICADA_KEYS_WASM", keys)
	t.Setenv("CICADA_VOCALS_WASM", vocals)
	t.Setenv("CICADA_MODULAR_WASM", modular)
	t.Setenv("CICADA_KEYS_MODULAR_WASM", keysModular)
	// The browser-enabled domain route the workstation fetches flavors from
	// (`kernelWASMURLForFlavor`): ?flavor= selects the module, as does the
	// legacy ?keys=1 flag the domain handler still accepts.
	handler := new(studio).domainRoutes()
	for _, tc := range []struct{ url, data string }{
		{"/_gosx/audio/cicada-kernel.wasm", "core-module"},
		{"/_gosx/audio/cicada-kernel.wasm?flavor=keys", "keys-module"},
		{"/_gosx/audio/cicada-kernel.wasm?keys=1", "keys-module"},
		{"/_gosx/audio/cicada-kernel.wasm?flavor=vocals", "vocals-module"},
		{"/_gosx/audio/cicada-kernel.wasm?flavor=modular", "modular-module"},
		{"/_gosx/audio/cicada-kernel.wasm?flavor=keys-modular", "keys-modular-module"},
	} {
		response := studioCall(t, handler, tc.url, nil)
		if response.Code != 200 || response.Body.String() != tc.data || response.Header().Get("Content-Type") != "application/wasm" || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("url=%s response=%d data=%q headers=%v", tc.url, response.Code, response.Body.String(), response.Header())
		}
	}
	for _, tc := range []struct{ env, url string }{
		{"CICADA_MODULAR_WASM", "/_gosx/audio/cicada-kernel.wasm?flavor=modular"},
		{"CICADA_VOCALS_WASM", "/_gosx/audio/cicada-kernel.wasm?flavor=vocals"},
		{"CICADA_KEYS_WASM", "/_gosx/audio/cicada-kernel.wasm?flavor=keys"},
	} {
		t.Setenv(tc.env, filepath.Join(directory, "missing-"+tc.env+".wasm"))
		response := studioCall(t, handler, tc.url, nil)
		if response.Code != 503 || !strings.Contains(response.Body.String(), tc.env) || !strings.Contains(response.Body.String(), "wasm_unavailable") {
			t.Fatalf("missing %s module silently fell back to core: %d %s", tc.env, response.Code, response.Body.String())
		}
	}
}

func TestStudioKeysModuleSearchUsesSiblingAndBuildAncestors(t *testing.T) {
	directory := t.TempDir()
	working := filepath.Join(directory, "project", "nested")
	sibling := filepath.Join(directory, "bin")
	if err := os.MkdirAll(working, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	ancestor := filepath.Join(directory, "build")
	if err := os.MkdirAll(ancestor, 0700); err != nil {
		t.Fatal(err)
	}
	buildFile := filepath.Join(ancestor, "cicada-keys.wasm")
	if err := os.WriteFile(buildFile, []byte("keys-build"), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(sibling, "studio")
	if got := findAudioWASM("cicada-keys.wasm", executable, working); got != buildFile {
		t.Fatalf("ancestor search returned %q", got)
	}
	siblingFile := filepath.Join(sibling, "cicada-keys.wasm")
	if err := os.WriteFile(siblingFile, []byte("keys-sibling"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := findAudioWASM("cicada-keys.wasm", executable, working); got != siblingFile {
		t.Fatalf("sibling did not take priority: %q", got)
	}
	if got := findAudioWASM("missing.wasm", executable, working); got != "" {
		t.Fatalf("missing module returned %q", got)
	}
}
