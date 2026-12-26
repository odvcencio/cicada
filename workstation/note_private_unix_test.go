//go:build !windows

package main

import (
	"os"
	"testing"
)

func assertPrivateNoteFile(t *testing.T, name string) {
	t.Helper()
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("recovery file is not private: %v", info.Mode())
	}
}
