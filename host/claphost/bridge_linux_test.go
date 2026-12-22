package claphost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWindowsBridgeOptIn(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "Proof.vst3")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0755); err != nil {
		t.Fatal(err)
	}
	win, _ := windowsBundleBinary(bundle, "Proof")
	if win == "" {
		t.Skip("no Windows counterpart")
	}
	if err := os.MkdirAll(filepath.Dir(win), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(win, []byte("MZ"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_WINDOWS_WORKER", "")
	if _, err := ResolvePluginPath(bundle); err == nil {
		t.Fatal("accepted Windows bundle without opt-in")
	}
	if _, _, err := workerForPlugin("native", win); err == nil || !strings.Contains(err.Error(), "CICADA_WINDOWS_WORKER") {
		t.Fatalf("missing bridge guidance: %v", err)
	}
	exe := filepath.Join(root, "worker.exe")
	t.Setenv("CICADA_WINDOWS_WORKER", exe)
	if _, _, err := workerForPlugin("native", win); err == nil {
		t.Fatal("accepted absent bridge worker")
	}
	if err := os.WriteFile(exe, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := DiscoverInDirs(root)
	if err != nil || len(got) != 1 || got[0].Path != win || got[0].Bundle != bundle {
		t.Fatalf("catalog %+v: %v", got, err)
	}
	if worker, alt, err := workerForPlugin("native", win); err != nil || !alt || worker != exe {
		t.Fatalf("route %q %v %v", worker, alt, err)
	}
	linux := filepath.Join(root, "native.clap")
	if err := os.WriteFile(linux, []byte("\x7fELF"), 0600); err != nil {
		t.Fatal(err)
	}
	if worker, alt, err := workerForPlugin("native", linux); err != nil || alt || worker != "native" {
		t.Fatalf("route %q %v %v", worker, alt, err)
	}
}

func TestBridgeConvertsOnlyFileOperands(t *testing.T) {
	for _, tc := range []struct{ args, want []string }{
		{[]string{"-params", "/p", "-in"}, []string{"-params", "W/p", "-in"}},
		{[]string{"/p", "/id", "/score", "/state", "/out", "/save", "-param", "-in=1", "-automation", "/lane", "-transport", "/clock"},
			[]string{"W/p", "/id", "W/score", "W/state", "W/out", "W/save", "-param", "-in=1", "-automation", "W/lane", "-transport", "W/clock"}},
		{[]string{"-effect", "-plugin", "/p", "-id", "-out", "-in", "/in", "-out", "/out", "-state", "/load", "-state-out", "/save", "-transport", "/clock"},
			[]string{"-effect", "-plugin", "W/p", "-id", "-out", "-in", "W/in", "-out", "W/out", "-state", "W/load", "-state-out", "W/save", "-transport", "W/clock"}},
	} {
		if err := mapWorkerPaths(tc.args, func(s string) (string, error) { return "W" + s, nil }); err != nil || !slices.Equal(tc.args, tc.want) {
			t.Fatalf("mapped %q, want %q, err=%v", tc.args, tc.want, err)
		}
	}
}
