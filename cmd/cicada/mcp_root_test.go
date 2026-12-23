package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMCPRootInSymlinkedWorkingDirectory(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "demo"), alias); err != nil {
		t.Skip(err)
	}
	t.Chdir(alias)
	t.Setenv("PWD", alias)
	startMCPIn(t, ".", false)
	doc, bad := mcpDocument(t, "check", `{"score":"main.cicada"}`)
	if bad || doc["valid"] != true {
		t.Fatalf("relative project root: %v", doc)
	}
}
