// Command cicada-studio is the Cicada Studio desktop app. It runs
// `cicada studio` as a sidecar process, which keeps the native Tymbal audio
// engine in Go, and shows the Studio page in a GoSX desktop window with
// native File menus.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// studioReadyLine matches the address line `cicada studio` prints once it
// listens.
var studioReadyLine = regexp.MustCompile(`^Cicada Studio: (http://127\.0\.0\.1:\d+/(?:__local/[A-Za-z0-9_-]{20,128})?)\s*$`)

const maxRecentFiles = 8

// hostState is the small JSON file the host keeps between launches.
type hostState struct {
	LastFile string   `json:"last_file,omitempty"`
	Recent   []string `json:"recent,omitempty"`
}

func loadState(path string) hostState {
	var state hostState
	data, err := os.ReadFile(path)
	if err != nil {
		return state
	}
	if json.Unmarshal(data, &state) != nil {
		return hostState{}
	}
	return state
}

func saveState(path string, state hostState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// remember moves file to the front of the recent list.
func (s *hostState) remember(file string) {
	s.LastFile = file
	recent := []string{file}
	for _, existing := range s.Recent {
		if !samePath(existing, file) && len(recent) < maxRecentFiles {
			recent = append(recent, existing)
		}
	}
	s.Recent = recent
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// findCicada locates the cicada executable: an explicit path first, then
// next to this program (the installed layout), then PATH.
func findCicada(explicit, selfPath string) (string, error) {
	if explicit != "" {
		if isFile(explicit) {
			return explicit, nil
		}
		return "", fmt.Errorf("cicada executable %q not found", explicit)
	}
	name := "cicada"
	if runtime.GOOS == "windows" {
		name = "cicada.exe"
	}
	if selfPath != "" {
		dir := filepath.Dir(selfPath)
		for _, candidate := range []string{filepath.Join(dir, name), filepath.Join(dir, "bin", name)} {
			if isFile(candidate) {
				return candidate, nil
			}
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	return "", errors.New("cicada executable not found next to Cicada Studio or on PATH")
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// studioArgs builds the `cicada studio` command line for a score.
func studioArgs(score, audio string) []string {
	args := []string{"studio"}
	if score != "" {
		args = append(args, score)
	}
	args = append(args, "--listen", "127.0.0.1:0")
	if audio != "" {
		args = append(args, "--audio", audio)
	}
	return args
}

func studioEnvironment(statePath string) []string {
	if statePath == "" {
		return nil
	}
	return []string{"CICADA_STATE_DIR=" + filepath.Dir(statePath), "CICADA_AUDIO_SETTINGS_DIR="}
}

// initialScore picks the score to open at launch: a .cicada argument, then
// the last file if it still exists. Empty means "create a new project".
func initialScore(args []string, state hostState) string {
	for _, arg := range args {
		if strings.EqualFold(filepath.Ext(arg), ".cicada") && isFile(arg) {
			if abs, err := filepath.Abs(arg); err == nil {
				return abs
			}
			return arg
		}
	}
	if state.LastFile != "" && isFile(state.LastFile) {
		return state.LastFile
	}
	return ""
}

// nextProjectName returns the first "untitled-N" name not used in dir. It
// moves on only when a candidate exists; any other Stat error (a parent
// that is a regular file, an unreadable folder, ...) is returned at once
// naming the path, rather than probing candidates forever.
func nextProjectName(dir string) (string, error) {
	for n := 1; ; n++ {
		name := fmt.Sprintf("untitled-%d", n)
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return name, nil
			}
			return "", fmt.Errorf("check %s: %w", path, err)
		}
	}
}

// newProject runs `cicada new <name>` in parent and returns the new score.
func newProject(cicada, parent, name string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	cmd := exec.Command(cicada, "new", name)
	cmd.Dir = parent
	hideConsole(cmd)
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("cicada new %s: %v: %s", name, err, strings.TrimSpace(string(output)))
	}
	return filepath.Join(parent, name, "main.cicada"), nil
}

// saveCopyWithAssets uses the core collector so desktop Save As retains audio,
// historical passes and recovery dependencies before exposing the new score.
func saveCopyWithAssets(cicada, score, target string) error {
	cmd := exec.Command(cicada, "save-as", score, target)
	hideConsole(cmd)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cicada save-as: %v: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func windowTitle(score string) string {
	if score == "" {
		return "Cicada Studio"
	}
	name := strings.TrimSuffix(filepath.Base(score), filepath.Ext(score))
	if name == "main" {
		name = filepath.Base(filepath.Dir(score))
	}
	return name + " - Cicada Studio"
}

// openQueue lets one score switch run at a time and keeps the latest request that
// arrives while a switch is running, so a menu click or a second launch is not lost.
type openQueue struct {
	mu      sync.Mutex
	busy    bool
	current string
	pending string
}

// scorePathKey compares Finder's resolved paths with command-line aliases.
// The requested path itself remains unchanged for project-relative assets.
func scorePathKey(score string) string {
	if score == "" {
		return ""
	}
	if absolute, err := filepath.Abs(score); err == nil {
		score = absolute
	}
	if resolved, err := filepath.EvalSymlinks(score); err == nil {
		score = resolved
	}
	return filepath.Clean(score)
}

// request reports whether the caller may start a switch. A duplicate Finder
// delivery reuses the current attempt or live sidecar, leaving a distinct
// pending request intact. Reload explicitly bypasses both forms of reuse.
// activeKey is empty after a failed launch or unexpected process exit.
func (q *openQueue) request(score, activeKey string, reload bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if score == "" {
		return false
	}
	key := scorePathKey(score)
	if q.busy {
		if !reload && samePath(q.current, key) {
			return false
		}
		q.pending = score
		return false
	}
	if !reload && activeKey != "" && samePath(activeKey, key) {
		return false
	}
	q.busy = true
	q.current = key
	return true
}

// done hands the worker the latest waiting score while keeping its reservation.
// Releasing between switches would let an older queued request overtake a newer
// Finder event. An empty result releases the worker.
func (q *openQueue) done() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	next := q.pending
	q.pending = ""
	q.busy = next != ""
	q.current = scorePathKey(next)
	return next
}

// resolveInitialScore is shared by launch and File > New. A sidecar is never
// started with an empty score argument, even when recent files have vanished.
func resolveInitialScore(args []string, state hostState, cicada, parent string) (string, error) {
	if score := initialScore(args, state); score != "" {
		return score, nil
	}
	name, err := nextProjectName(parent)
	if err != nil {
		return "", err
	}
	return newProject(cicada, parent, name)
}
