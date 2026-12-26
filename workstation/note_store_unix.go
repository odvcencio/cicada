//go:build !windows

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func createNoteTemp(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}

func lockNoteStore(f *os.File) error     { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }
func unlockNoteStore(f *os.File) error   { return unix.Flock(int(f.Fd()), unix.LOCK_UN) }
func syncNoteDirectory(f *os.File) error { return f.Sync() }
