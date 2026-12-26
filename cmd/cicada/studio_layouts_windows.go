package main

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// A reader may still have the destination open without delete sharing.
// Retry just the final rename, for up to 126 ms of backoff. Never delete
// the current layout or truncate it in place.
func replaceLayoutFile(src, dst string) error {
	for delay := 2 * time.Millisecond; ; delay *= 2 {
		err := os.Rename(src, dst)
		if err == nil || delay > 64*time.Millisecond ||
			(!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION)) {
			return err
		}
		time.Sleep(delay)
		if _, err := os.Stat(dst); err != nil {
			return err
		}
	}
}
