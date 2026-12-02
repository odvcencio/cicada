//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDiscoverLinuxBrowserOrderAndOverride(t *testing.T) {
	t.Run("discovery_order", func(t *testing.T) {
		available := map[string]string{
			"chromium":        "/usr/bin/chromium",
			"chromium-browser": "/usr/bin/chromium-browser",
			"google-chrome":   "/usr/bin/google-chrome",
			"brave-browser":   "/usr/bin/brave-browser",
			"microsoft-edge":  "/usr/bin/microsoft-edge",
			"xdg-open":        "/usr/bin/xdg-open",
		}
		lookPath := func(name string) (string, error) {
			if path, ok := available[name]; ok {
				return path, nil
			}
			return "", errors.New("not found")
		}
		noEnv := func(string) string { return "" }

		expected := []struct {
			drop string
			want string
			kind linuxBrowserKind
		}{
			{want: "chromium", kind: linuxBrowserChromium},
			{drop: "chromium", want: "chromium-browser", kind: linuxBrowserChromium},
			{drop: "chromium-browser", want: "google-chrome", kind: linuxBrowserChromium},
			{drop: "google-chrome", want: "brave-browser", kind: linuxBrowserChromium},
			{drop: "brave-browser", want: "microsoft-edge", kind: linuxBrowserChromium},
			{drop: "microsoft-edge", want: "xdg-open", kind: linuxBrowserXDGOpen},
		}
		for _, step := range expected {
			if step.drop != "" {
				delete(available, step.drop)
			}
			got, err := discoverLinuxBrowser(noEnv, lookPath)
			if err != nil {
				t.Fatalf("discoverLinuxBrowser after dropping %q: %v", step.drop, err)
			}
			if got.Name != step.want || got.Kind != step.kind {
				t.Fatalf("got %+v, want name=%q kind=%v", got, step.want, step.kind)
			}
		}
		delete(available, "xdg-open")
		if _, err := discoverLinuxBrowser(noEnv, lookPath); err == nil {
			t.Fatal("expected error when no browser is available")
		}
	})

	t.Run("env_override_name_and_path", func(t *testing.T) {
		dir := t.TempDir()
		custom := filepath.Join(dir, "my-chromium")
		if err := os.WriteFile(custom, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := discoverLinuxBrowser(
			func(k string) string {
				if k == "CICADA_DESKTOP_BROWSER" {
					return custom
				}
				return ""
			},
			func(string) (string, error) { return "", errors.New("should not call lookPath for explicit path") },
		)
		if err != nil {
			t.Fatalf("discoverLinuxBrowser override path: %v", err)
		}
		if got.Path != custom || got.Kind != linuxBrowserChromium {
			t.Fatalf("got %+v, want path=%q kind=chromium", got, custom)
		}

		gotXDG, err := discoverLinuxBrowser(
			func(k string) string {
				if k == "CICADA_DESKTOP_BROWSER" {
					return "xdg-open"
				}
				return ""
			},
			func(name string) (string, error) {
				if name == "xdg-open" {
					return "/usr/bin/xdg-open", nil
				}
				return "", errors.New("not found")
			},
		)
		if err != nil {
			t.Fatalf("discoverLinuxBrowser xdg-open override: %v", err)
		}
		if gotXDG.Kind != linuxBrowserXDGOpen || gotXDG.Path != "/usr/bin/xdg-open" {
			t.Fatalf("got %+v, want xdg-open", gotXDG)
		}

		if _, err := discoverLinuxBrowser(
			func(k string) string {
				if k == "CICADA_DESKTOP_BROWSER" {
					return "missing-browser"
				}
				return ""
			},
			func(string) (string, error) { return "", errors.New("not found") },
		); err == nil {
			t.Fatal("expected error when CICADA_DESKTOP_BROWSER does not exist")
		}
	})
}

func TestLinuxBrowserAndStudioArgs(t *testing.T) {
	url := "http://127.0.0.1:43210/__local/tok/studio"
	dataDir := "/tmp/cicada-data"

	chromeArgs := linuxBrowserArgs(linuxBrowser{Name: "google-chrome", Path: "/usr/bin/google-chrome", Kind: linuxBrowserChromium}, url, dataDir)
	wantChrome := []string{
		"--app=" + url,
		"--user-data-dir=" + filepath.Join(dataDir, "browser-profile"),
		"--class=CicadaStudio",
	}
	if !slices.Equal(chromeArgs, wantChrome) {
		t.Fatalf("chromium args = %v, want %v", chromeArgs, wantChrome)
	}

	xdgArgs := linuxBrowserArgs(linuxBrowser{Name: "xdg-open", Path: "/usr/bin/xdg-open", Kind: linuxBrowserXDGOpen}, url, dataDir)
	if !slices.Equal(xdgArgs, []string{url}) {
		t.Fatalf("xdg-open args = %v, want [%s]", xdgArgs, url)
	}

	sArgs := linuxStudioArgs("/tmp/song.cicada", "browser", "127.0.0.1:8123")
	wantStudio := []string{"studio", "/tmp/song.cicada", "--listen", "127.0.0.1:8123", "--audio", "browser"}
	if !slices.Equal(sArgs, wantStudio) {
		t.Fatalf("studio args = %v, want %v", sArgs, wantStudio)
	}
}

func TestResolveLinuxDataDir(t *testing.T) {
	home := "/home/tester"
	userHome := func() (string, error) { return home, nil }

	explicit, err := resolveLinuxDataDir("/tmp/custom-data", func(string) string { return "/ignored" }, userHome)
	if err != nil || explicit != "/tmp/custom-data" {
		t.Fatalf("explicit data dir = %q, %v", explicit, err)
	}

	xdgData, err := resolveLinuxDataDir("", func(k string) string {
		if k == "XDG_DATA_HOME" {
			return "/tmp/xdg-data"
		}
		if k == "XDG_CONFIG_HOME" {
			return "/tmp/xdg-config"
		}
		return ""
	}, userHome)
	if err != nil || xdgData != "/tmp/xdg-data/Cicada Studio" {
		t.Fatalf("XDG_DATA_HOME dir = %q, %v", xdgData, err)
	}

	xdgConfig, err := resolveLinuxDataDir("", func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return "/tmp/xdg-config"
		}
		return ""
	}, userHome)
	if err != nil || xdgConfig != "/tmp/xdg-config/Cicada Studio" {
		t.Fatalf("XDG_CONFIG_HOME dir = %q, %v", xdgConfig, err)
	}

	fallback, err := resolveLinuxDataDir("", func(string) string { return "" }, userHome)
	if err != nil || fallback != filepath.Join(home, ".local", "share", "Cicada Studio") {
		t.Fatalf("fallback data dir = %q, %v", fallback, err)
	}
}

func TestLinuxHostLifecycleAndSidecarCleanup(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cancelSignal bool
	}{
		{name: "browser_exit_stops_sidecar", cancelSignal: false},
		{name: "signal_stops_browser_and_sidecar", cancelSignal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			score := filepath.Join(dir, "main.cicada")
			if err := os.WriteFile(score, []byte("cicada 2\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			sidecarPIDFile := filepath.Join(dir, "sidecar.pid")
			sidecarArgsFile := filepath.Join(dir, "sidecar.args")
			fakeCicada := filepath.Join(dir, "cicada")
			cicadaScript := "#!/bin/sh\n" +
				"echo $$ > '" + sidecarPIDFile + "'\n" +
				"printf '%s\\n' \"$@\" > '" + sidecarArgsFile + "'\n" +
				"echo 'Cicada Studio: http://127.0.0.1:45678/__local/abcdefghijklmnopqrstuvwx'\n" +
				"exec sleep 60\n"
			if err := os.WriteFile(fakeCicada, []byte(cicadaScript), 0o755); err != nil {
				t.Fatal(err)
			}

			browserArgsFile := filepath.Join(dir, "browser.args")
			browserPIDFile := filepath.Join(dir, "browser.pid")
			fakeBrowser := filepath.Join(dir, "chromium")
			browserScript := "#!/bin/sh\n" +
				"echo $$ > '" + browserPIDFile + "'\n" +
				"printf '%s\\n' \"$@\" > '" + browserArgsFile + "'\n"
			if tc.cancelSignal {
				browserScript += "exec sleep 60\n"
			} else {
				browserScript += "sleep 0.1\n"
			}
			if err := os.WriteFile(fakeBrowser, []byte(browserScript), 0o755); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan error, 1)
			go func() {
				done <- runLinuxHost(ctx, linuxHostConfig{
					cicadaPath: fakeCicada,
					audio:      "browser",
					dataDir:    dataDir,
					listen:     "127.0.0.1:0",
					args:       []string{score},
					logOut:     io.Discard,
					getenv: func(k string) string {
						if k == "CICADA_DESKTOP_BROWSER" {
							return fakeBrowser
						}
						return ""
					},
					lookPath: func(string) (string, error) { return "", errors.New("unused") },
					userHome: func() (string, error) { return dir, nil },
				})
			}()

			// Wait for the fake browser to start and record its args.
			deadline := time.Now().Add(5 * time.Second)
			var bPID, sPID int
			for time.Now().Before(deadline) {
				bRaw, _ := os.ReadFile(browserPIDFile)
				sRaw, _ := os.ReadFile(sidecarPIDFile)
				bPID, _ = strconv.Atoi(strings.TrimSpace(string(bRaw)))
				sPID, _ = strconv.Atoi(strings.TrimSpace(string(sRaw)))
				if bPID > 0 && sPID > 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if bPID == 0 || sPID == 0 {
				t.Fatalf("processes did not start: browser=%d sidecar=%d", bPID, sPID)
			}

			if tc.cancelSignal {
				cancel()
			}

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("runLinuxHost returned error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("runLinuxHost did not exit promptly")
			}

			// Verify sidecar and browser arguments.
			gotBrowserArgs, err := os.ReadFile(browserArgsFile)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(gotBrowserArgs)), "\n")
			wantBrowserArgs := []string{
				"--app=http://127.0.0.1:45678/__local/abcdefghijklmnopqrstuvwx/studio",
				"--user-data-dir=" + filepath.Join(dataDir, "browser-profile"),
				"--class=CicadaStudio",
			}
			if !slices.Equal(lines, wantBrowserArgs) {
				t.Fatalf("browser args = %v, want %v", lines, wantBrowserArgs)
			}

			gotSidecarArgs, err := os.ReadFile(sidecarArgsFile)
			if err != nil {
				t.Fatal(err)
			}
			sLines := strings.Split(strings.TrimSpace(string(gotSidecarArgs)), "\n")
			wantSidecarArgs := []string{"studio", score, "--listen", "127.0.0.1:0", "--audio", "browser"}
			if !slices.Equal(sLines, wantSidecarArgs) {
				t.Fatalf("sidecar args = %v, want %v", sLines, wantSidecarArgs)
			}

			// Sidecar (and browser on signal) must be terminated cleanly.
			if err := syscall.Kill(sPID, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("sidecar %d survived exit: %v", sPID, err)
			}
			if tc.cancelSignal {
				if err := syscall.Kill(bPID, 0); !errors.Is(err, syscall.ESRCH) {
					t.Fatalf("browser %d survived signal cancellation: %v", bPID, err)
				}
			}
		})
	}
}
