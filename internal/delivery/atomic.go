package delivery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// refuseSameFile returns an error when dst already exists and is the same file
// as src, whatever path form, symbolic link or hard link names it.
func refuseSameFile(src os.FileInfo, srcPath, dstPath string) error {
	dst, err := os.Stat(dstPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if os.SameFile(src, dst) {
		return fmt.Errorf("source %s and destination %s are the same file", srcPath, dstPath)
	}
	return nil
}

// createBeside makes a temporary file in the folder of dst. The caller writes
// it, closes it and passes the name to commitTemp; on failure it calls
// os.Remove on the name and leaves dst as it was.
func createBeside(dst string) (*os.File, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}
