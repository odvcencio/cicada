package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStudioDesktopLayoutBusyFile(t *testing.T) {
	dir := t.TempDir()
	dst, src := filepath.Join(dir, "layout.json"), filepath.Join(dir, "new.tmp")
	for file, contents := range map[string]string{dst: "previous", src: "replacement"} {
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A permanent lock returns an error and leaves both versions intact.
	reader, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := replaceLayoutFile(src, dst); err == nil {
		t.Fatal("replaced a file while held by a reader")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "previous" {
		t.Fatalf("lost previous layout: %q, %v", got, err)
	}
	// A short overlap with a reader should not surface a save failure.
	done := make(chan error, 1)
	time.AfterFunc(15*time.Millisecond, func() { done <- reader.Close() })
	err = replaceLayoutFile(src, dst)
	if closeErr := <-done; closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "replacement" {
		t.Fatalf("missing replacement: %q, %v", got, err)
	}
}
