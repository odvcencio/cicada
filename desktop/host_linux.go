//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"m31labs.dev/gosx/desktop/sidecar"
)

var buildVersion = "dev"

var linuxChromiumCandidates = []string{
	"chromium",
	"chromium-browser",
	"google-chrome",
	"brave-browser",
	"microsoft-edge",
}

type linuxBrowserKind int

const (
	linuxBrowserChromium linuxBrowserKind = iota
	linuxBrowserXDGOpen
)

type linuxBrowser struct {
	Name string
	Path string
	Kind linuxBrowserKind
}

func main() {
	if err := runLinux(); err != nil {
		fmt.Fprintf(os.Stderr, "Cicada Studio could not start: %s\n", err.Error())
		os.Exit(1)
	}
}

func hideConsole(*exec.Cmd) {}

// defaultDataDir resolves the Linux data directory using XDG_DATA_HOME,
// XDG_CONFIG_HOME, or ~/.local/share/Cicada Studio as fallback.
func defaultDataDir() (string, error) {
	return resolveLinuxDataDir("", os.Getenv, os.UserHomeDir)
}

func resolveLinuxDataDir(explicit string, getenv func(string) string, userHome func() (string, error)) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	if dataHome := getenv("XDG_DATA_HOME"); dataHome != "" {
		return filepath.Abs(filepath.Join(dataHome, "Cicada Studio"))
	}
	if configHome := getenv("XDG_CONFIG_HOME"); configHome != "" {
		return filepath.Abs(filepath.Join(configHome, "Cicada Studio"))
	}
	home, err := userHome()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".local", "share", "Cicada Studio"))
}

// discoverLinuxBrowser finds a Chromium-based browser for frameless --app
// windows, honoring CICADA_DESKTOP_BROWSER and falling back to xdg-open.
func discoverLinuxBrowser(getenv func(string) string, lookPath func(string) (string, error)) (linuxBrowser, error) {
	if override := strings.TrimSpace(getenv("CICADA_DESKTOP_BROWSER")); override != "" {
		resolved, err := resolveBrowserExecutable(override, lookPath)
		if err != nil {
			return linuxBrowser{}, fmt.Errorf("CICADA_DESKTOP_BROWSER %q not found: %w", override, err)
		}
		kind := linuxBrowserChromium
		if filepath.Base(resolved) == "xdg-open" {
			kind = linuxBrowserXDGOpen
		}
		return linuxBrowser{Name: filepath.Base(resolved), Path: resolved, Kind: kind}, nil
	}
	for _, candidate := range linuxChromiumCandidates {
		if path, err := lookPath(candidate); err == nil && path != "" {
			return linuxBrowser{Name: candidate, Path: path, Kind: linuxBrowserChromium}, nil
		}
	}
	if path, err := lookPath("xdg-open"); err == nil && path != "" {
		return linuxBrowser{Name: "xdg-open", Path: path, Kind: linuxBrowserXDGOpen}, nil
	}
	return linuxBrowser{}, errors.New("no supported browser found (tried chromium, chromium-browser, google-chrome, brave-browser, microsoft-edge, xdg-open)")
}

func resolveBrowserExecutable(name string, lookPath func(string) (string, error)) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) {
		info, err := os.Stat(name)
		if err != nil {
			return "", err
		}
		if info.IsDir() || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("%q is not executable", name)
		}
		return filepath.Abs(name)
	}
	return lookPath(name)
}

func linuxBrowserArgs(browser linuxBrowser, studioURL, dataDir string) []string {
	if browser.Kind == linuxBrowserXDGOpen {
		return []string{studioURL}
	}
	profileDir := filepath.Join(dataDir, "browser-profile")
	return []string{
		"--app=" + studioURL,
		"--user-data-dir=" + profileDir,
		"--class=CicadaStudio",
	}
}

func linuxStudioArgs(score, audio, listen string) []string {
	args := studioArgs(score, audio)
	if listen == "" || listen == "127.0.0.1:0" {
		return args
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--listen" {
			args[i+1] = listen
			return args
		}
	}
	return append(args, "--listen", listen)
}

func validateLoopbackListen(address string) error {
	if address == "" {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		return fmt.Errorf("--listen address must be loopback host:port")
	}
	return nil
}

type linuxHostConfig struct {
	cicadaPath string
	audio      string
	dataDir    string
	listen     string
	args       []string
	logOut     io.Writer
	getenv     func(string) string
	lookPath   func(string) (string, error)
	userHome   func() (string, error)
}

func runLinux() error {
	flags := flag.NewFlagSet("cicada-studio", flag.ContinueOnError)
	cicadaPath := flags.String("cicada", "", "path to the cicada executable (default: next to this program, then PATH)")
	audio := flags.String("audio", "", "audio backend passed to cicada studio: tymbal, oto, null, or browser")
	dataDir := flags.String("data-dir", "", "folder for settings, logs, and browser profile")
	listen := flags.String("listen", "127.0.0.1:0", "loopback listen address passed to cicada studio")
	showVersion := flags.Bool("version", false, "print Cicada Studio version and exit")
	if err := flags.Parse(os.Args[1:]); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println("Cicada Studio", buildVersion)
		return nil
	}
	if err := validateLoopbackListen(*listen); err != nil {
		return err
	}
	resolvedDataDir, err := resolveLinuxDataDir(*dataDir, os.Getenv, os.UserHomeDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(resolvedDataDir, "logs"), 0o755); err != nil {
		return err
	}
	logFile, err := openLinuxLog(filepath.Join(resolvedDataDir, "logs", "studio.log"))
	if err != nil {
		return err
	}
	defer logFile.Close()

	self, _ := os.Executable()
	cicada, err := findCicada(*cicadaPath, self)
	if err != nil {
		return err
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	return runLinuxHost(ctx, linuxHostConfig{
		cicadaPath: cicada,
		audio:      *audio,
		dataDir:    resolvedDataDir,
		listen:     *listen,
		args:       flags.Args(),
		logOut:     logFile,
		getenv:     os.Getenv,
		lookPath:   exec.LookPath,
		userHome:   os.UserHomeDir,
	})
}

func runLinuxHost(ctx context.Context, cfg linuxHostConfig) error {
	if cfg.logOut == nil {
		cfg.logOut = io.Discard
	}
	if cfg.getenv == nil {
		cfg.getenv = os.Getenv
	}
	if cfg.lookPath == nil {
		cfg.lookPath = exec.LookPath
	}
	if cfg.userHome == nil {
		cfg.userHome = os.UserHomeDir
	}
	browser, err := discoverLinuxBrowser(cfg.getenv, cfg.lookPath)
	if err != nil {
		return err
	}
	statePath := filepath.Join(cfg.dataDir, "state.json")
	state := loadState(statePath)
	score, err := resolveInitialScore(cfg.args, state, cfg.cicadaPath, filepath.Join(linuxDocumentsDir(cfg.userHome), "Cicada"))
	if err != nil {
		return err
	}
	state.remember(score)
	if err := saveState(statePath, state); err != nil {
		fmt.Fprintf(cfg.logOut, "host: save state: %v\n", err)
	}

	args := linuxStudioArgs(score, cfg.audio, cfg.listen)
	fmt.Fprintf(cfg.logOut, "%s host: starting %s %s\n", time.Now().Format(time.RFC3339), cfg.cicadaPath, strings.Join(args, " "))
	proc, err := sidecar.Start(ctx, sidecar.Options{
		Path:         cfg.cicadaPath,
		Args:         args,
		Dir:          filepath.Dir(score),
		Env:          studioEnvironment(statePath),
		Output:       cfg.logOut,
		ReadyLine:    studioReadyLine,
		ReadyTimeout: 30 * time.Second,
	})
	if err != nil {
		return err
	}
	var stopOnce sync.Once
	stopSidecar := func() {
		stopOnce.Do(func() {
			_ = proc.Stop(2 * time.Second)
		})
	}
	defer stopSidecar()

	studioURL := strings.TrimRight(proc.Ready(), "/") + "/studio"
	browserArgs := linuxBrowserArgs(browser, studioURL, cfg.dataDir)
	if browser.Kind == linuxBrowserChromium {
		if err := os.MkdirAll(filepath.Join(cfg.dataDir, "browser-profile"), 0o700); err != nil {
			return err
		}
	}
	browserCmd := exec.Command(browser.Path, browserArgs...)
	browserCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	browserCmd.Stdout = cfg.logOut
	browserCmd.Stderr = cfg.logOut
	if err := browserCmd.Start(); err != nil {
		return fmt.Errorf("launch %s: %w", browser.Name, err)
	}

	browserDone := make(chan error, 1)
	go func() {
		browserDone <- browserCmd.Wait()
	}()
	sidecarDone := make(chan error, 1)
	go func() {
		sidecarDone <- proc.Wait()
	}()

	stopBrowser := func() {
		if browserCmd.Process == nil {
			return
		}
		pgid := browserCmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-browserDone:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-browserDone
		}
	}

	if browser.Kind == linuxBrowserXDGOpen {
		// xdg-open hands off to the system browser and exits immediately; keep
		// the sidecar running until a signal or sidecar exit.
		select {
		case err := <-browserDone:
			if err != nil {
				return fmt.Errorf("open browser with %s: %w", browser.Name, err)
			}
		case err := <-sidecarDone:
			return sidecarExitError(err)
		case <-ctx.Done():
			return nil
		}
		select {
		case err := <-sidecarDone:
			return sidecarExitError(err)
		case <-ctx.Done():
			return nil
		}
	}

	select {
	case err := <-browserDone:
		stopSidecar()
		return err
	case err := <-sidecarDone:
		stopBrowser()
		return sidecarExitError(err)
	case <-ctx.Done():
		stopBrowser()
		stopSidecar()
		return nil
	}
}

func sidecarExitError(err error) error {
	if err == nil {
		return errors.New("cicada studio exited")
	}
	return fmt.Errorf("cicada studio exited: %w", err)
}

func openLinuxLog(path string) (*os.File, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > 5<<20 {
		_ = os.Rename(path, path+".1")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func linuxDocumentsDir(userHome func() (string, error)) string {
	if home, err := userHome(); err == nil && home != "" {
		return filepath.Join(home, "Documents")
	}
	return "."
}
