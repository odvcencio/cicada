package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// nextProjectNamePromptly runs nextProjectName and fails the test if it
// does not return well under a second, so a hanging probe is a failure
// rather than a stuck test run.
func nextProjectNamePromptly(t *testing.T, dir string) (string, error) {
	t.Helper()
	type result struct {
		name string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		name, err := nextProjectName(dir)
		done <- result{name: name, err: err}
	}()
	select {
	case r := <-done:
		return r.name, r.err
	case <-time.After(time.Second):
		t.Fatalf("nextProjectName(%q) did not return promptly", dir)
		return "", nil
	}
}

func TestNextProjectNameRegularFileParentFailsPromptly(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "Cicada")
	if err := os.WriteFile(parent, []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := nextProjectNamePromptly(t, parent)
	if err == nil {
		t.Fatalf("nextProjectName(%q) = %q, want an error", parent, name)
	}
	if !strings.Contains(err.Error(), parent) {
		t.Fatalf("error %q does not name the path %q", err, parent)
	}
}

func TestNextProjectNameUnreadableParentFailsPromptly(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "unreadable")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	// A privileged user (root) still reads through the mode, so the probe
	// reports the candidate as missing instead of a permission error.
	if _, err := os.Stat(filepath.Join(parent, "untitled-1")); os.IsNotExist(err) {
		t.Skip("parent is readable despite chmod 000 (running as root?)")
	}
	name, err := nextProjectNamePromptly(t, parent)
	if err == nil {
		t.Fatalf("nextProjectName(%q) = %q, want an error", parent, name)
	}
	if !strings.Contains(err.Error(), parent) {
		t.Fatalf("error %q does not name the path %q", err, parent)
	}
}

func TestNextProjectNameSkipsOccupiedNames(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "untitled-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untitled-2"), []byte("taken"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := nextProjectNamePromptly(t, dir)
	if err != nil {
		t.Fatalf("nextProjectName(%q) error: %v", dir, err)
	}
	if name != "untitled-3" {
		t.Fatalf("nextProjectName(%q) = %q, want untitled-3", dir, name)
	}
}

func TestResolveInitialScoreRegularFileParentFailsPromptly(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "Cicada")
	if err := os.WriteFile(parent, []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	type result struct {
		score string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		score, err := resolveInitialScore(nil, hostState{}, filepath.Join(dir, "cicada"), parent)
		done <- result{score: score, err: err}
	}()
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatalf("resolveInitialScore = %q, want an error", r.score)
		}
		if !strings.Contains(r.err.Error(), parent) {
			t.Fatalf("error %q does not name the path %q", r.err, parent)
		}
	case <-time.After(time.Second):
		t.Fatalf("resolveInitialScore with parent %q did not return promptly", parent)
	}
}
